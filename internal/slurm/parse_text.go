// This Source Code Form is subject to the terms of the Mozilla Public
// License, v. 2.0. If a copy of the MPL was not distributed with this
// file, You can obtain one at https://mozilla.org/MPL/2.0/.

package slurm

import (
	"bufio"
	"bytes"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
)

// maxLineLength bounds a single line of text output. Slurm lines are short;
// a longer line means the output is not what the parser expects.
const maxLineLength = 1 << 20

// forEachLine calls fn for every non-blank line, with its 1-based number.
func forEachLine(data []byte, fn func(n int, line string) error) error {
	sc := bufio.NewScanner(bytes.NewReader(data))
	sc.Buffer(make([]byte, 0, 64*1024), maxLineLength)
	n := 0
	for sc.Scan() {
		n++
		line := strings.TrimRight(sc.Text(), "\r")
		if strings.TrimSpace(line) == "" {
			continue
		}
		if err := fn(n, line); err != nil {
			return err
		}
	}
	if err := sc.Err(); err != nil {
		return fmt.Errorf("reading output: %w", err)
	}
	return nil
}

// ParseNodesText parses `sinfo -N -h -o nodeFormat`. sinfo prints one line
// per node per partition; lines for the same node are merged. Timestamps
// are interpreted in loc.
func ParseNodesText(data []byte, loc *time.Location) ([]Node, error) {
	var nodes []Node
	index := map[string]int{}
	err := forEachLine(data, func(n int, line string) error {
		f, ok := splitFields(line, nodeFormatFields)
		if !ok {
			return fmt.Errorf("line %d: expected %d fields, got %d", n, nodeFormatFields, len(f))
		}
		name := strings.TrimSpace(f[0])
		if name == "" {
			return fmt.Errorf("line %d: empty node name", n)
		}
		partition := strings.TrimSuffix(textValue(f[1]), "*")
		if i, seen := index[name]; seen {
			if partition != "" {
				nodes[i].Partitions = append(nodes[i].Partitions, partition)
			}
			return nil
		}
		node, err := nodeFromFields(f, loc)
		if err != nil {
			return fmt.Errorf("line %d: %w", n, err)
		}
		if partition != "" {
			node.Partitions = append(node.Partitions, partition)
		}
		index[name] = len(nodes)
		nodes = append(nodes, node)
		return nil
	})
	if err != nil {
		return nil, err
	}
	if nodes == nil {
		nodes = []Node{}
	}
	for i := range nodes {
		slices.Sort(nodes[i].Partitions)
	}
	return nodes, nil
}

func nodeFromFields(f []string, loc *time.Location) (Node, error) {
	alloc, total, err := parseCPUState(f[3])
	if err != nil {
		return Node{}, err
	}
	mem, err := parseTextInt(f[4])
	if err != nil {
		return Node{}, fmt.Errorf("memory: %w", err)
	}
	base, flags := normalizeNodeState([]string{f[2]}, alloc, total)
	node := Node{
		Name:          strings.TrimSpace(f[0]),
		State:         joinState(base, flags),
		BaseState:     base,
		Flags:         flags,
		Partitions:    []string{},
		CPUsAllocated: alloc,
		CPUsTotal:     total,
		MemoryMB:      mem,
		Hostname:      textValue(f[7]),
		Address:       textValue(f[8]),
		Features:      splitList(textValue(f[9])),
		Gres:          textValue(f[10]),
		ReasonSetBy:   textValue(f[11]),
		ReasonTime:    parseTextTime(f[12], loc),
		Reason:        textValue(f[13]),
	}
	if v, err := parseTextInt(f[5]); err == nil && textValue(f[5]) != "" {
		node.MemoryFreeMB = &v
	}
	if v, err := strconv.ParseFloat(textValue(f[6]), 64); err == nil {
		node.CPULoad = &v
	}
	return node, nil
}

// parseCPUState parses sinfo's %C, "allocated/idle/other/total".
func parseCPUState(s string) (alloc, total int, err error) {
	p := strings.Split(strings.TrimSpace(s), "/")
	if len(p) != 4 {
		return 0, 0, fmt.Errorf("CPU state %q: want A/I/O/T", s)
	}
	a, err1 := strconv.Atoi(p[0])
	t, err2 := strconv.Atoi(p[3])
	if err1 != nil || err2 != nil || a < 0 || t < 0 {
		return 0, 0, fmt.Errorf("CPU state %q: not numbers", s)
	}
	return a, t, nil
}

// parseTextInt parses an integer column. Placeholders give 0. A trailing
// "+" (sinfo's "at least" marker for grouped nodes) is ignored.
func parseTextInt(s string) (int64, error) {
	s = strings.TrimSuffix(textValue(s), "+")
	if s == "" {
		return 0, nil
	}
	return strconv.ParseInt(s, 10, 64)
}

// ParseJobsText parses `squeue -h -o jobFormat`. Timestamps are interpreted
// in loc.
func ParseJobsText(data []byte, loc *time.Location) ([]Job, error) {
	jobs := []Job{}
	err := forEachLine(data, func(n int, line string) error {
		f, ok := splitFields(line, jobFormatFields)
		if !ok {
			return fmt.Errorf("line %d: expected %d fields, got %d", n, jobFormatFields, len(f))
		}
		job, err := jobFromSqueueFields(f, loc)
		if err != nil {
			return fmt.Errorf("line %d: %w", n, err)
		}
		jobs = append(jobs, job)
		return nil
	})
	if err != nil {
		return nil, err
	}
	return jobs, nil
}

func jobFromSqueueFields(f []string, loc *time.Location) (Job, error) {
	id := strings.TrimSpace(f[0])
	if id == "" {
		return Job{}, errors.New("empty job ID")
	}
	raw, err := parseTextInt(f[1])
	if err != nil {
		return Job{}, fmt.Errorf("raw job ID: %w", err)
	}
	nodeCount, err := parseTextInt(f[10])
	if err != nil {
		return Job{}, fmt.Errorf("node count: %w", err)
	}
	cpus, err := parseTextInt(f[11])
	if err != nil {
		return Job{}, fmt.Errorf("CPUs: %w", err)
	}
	job := Job{
		JobID:      id,
		RawJobID:   raw,
		User:       textValue(f[4]),
		Account:    textValue(f[5]),
		Partition:  textValue(f[6]),
		State:      normalizeJobState([]string{f[7]}),
		NodeCount:  int(nodeCount),
		CPUs:       int(cpus),
		SubmitTime: parseTextTime(f[12], loc),
		StartTime:  parseTextTime(f[13], loc),
		Nodes:      textValue(f[14]),
		Reason:     textValue(f[15]),
		Name:       f[16],
		Source:     cmdSqueue,
	}
	setArrayFields(&job, f[2], f[3])
	if secs, _, ok := parseDuration(f[8]); ok {
		job.ElapsedSeconds = secs
	}
	job.Elapsed = formatDuration(job.ElapsedSeconds)
	job.TimeLimit, job.TimeLimitMinutes = parseTextTimeLimit(f[9])
	return job, nil
}

// setArrayFields fills the array fields from squeue's %F (array job ID)
// and %K (array task ID: "N/A", an index, or a range for pending tasks).
func setArrayFields(job *Job, arrayJob, arrayTask string) {
	task := textValue(arrayTask)
	if task == "" {
		return
	}
	if a, err := strconv.ParseInt(textValue(arrayJob), 10, 64); err == nil && a > 0 {
		job.ArrayJobID = a
	}
	if t, err := strconv.ParseInt(task, 10, 64); err == nil {
		job.ArrayTaskID = &t
	}
}

// ParseSacctText parses `sacct -n -P -o sacctFields`. Timestamps are
// interpreted in loc.
func ParseSacctText(data []byte, loc *time.Location) ([]Job, error) {
	jobs := []Job{}
	err := forEachLine(data, func(n int, line string) error {
		f, ok := splitFields(line, sacctFieldsCount)
		if !ok {
			return fmt.Errorf("line %d: expected %d fields, got %d", n, sacctFieldsCount, len(f))
		}
		job, err := jobFromSacctFields(f, loc)
		if err != nil {
			return fmt.Errorf("line %d: %w", n, err)
		}
		jobs = append(jobs, job)
		return nil
	})
	if err != nil {
		return nil, err
	}
	return jobs, nil
}

var sacctArrayID = regexp.MustCompile(`^(\d+)_(\d+)$`)

func jobFromSacctFields(f []string, loc *time.Location) (Job, error) {
	id := strings.TrimSpace(f[0])
	if id == "" {
		return Job{}, errors.New("empty job ID")
	}
	raw, err := parseTextInt(f[1])
	if err != nil {
		return Job{}, fmt.Errorf("raw job ID: %w", err)
	}
	elapsed, err := parseTextInt(f[8])
	if err != nil {
		return Job{}, fmt.Errorf("elapsed: %w", err)
	}
	nodes, err := parseTextInt(f[10])
	if err != nil {
		return Job{}, fmt.Errorf("node count: %w", err)
	}
	cpus, err := parseTextInt(f[11])
	if err != nil {
		return Job{}, fmt.Errorf("CPUs: %w", err)
	}
	job := Job{
		JobID:          id,
		RawJobID:       raw,
		User:           textValue(f[2]),
		Account:        textValue(f[3]),
		Partition:      textValue(f[4]),
		State:          normalizeJobState([]string{f[5]}),
		ExitCode:       textValue(f[6]),
		ElapsedSeconds: elapsed,
		Elapsed:        formatDuration(elapsed),
		NodeCount:      int(nodes),
		CPUs:           int(cpus),
		Nodes:          textValue(f[12]),
		SubmitTime:     parseTextTime(f[13], loc),
		StartTime:      parseTextTime(f[14], loc),
		EndTime:        parseTextTime(f[15], loc),
		Reason:         textValue(f[16]),
		Name:           f[17],
		Source:         cmdSacct,
	}
	if m := sacctArrayID.FindStringSubmatch(id); m != nil {
		job.ArrayJobID, _ = strconv.ParseInt(m[1], 10, 64)
		t, _ := strconv.ParseInt(m[2], 10, 64)
		job.ArrayTaskID = &t
	}
	job.TimeLimit, job.TimeLimitMinutes = parseTextTimeLimit(f[9])
	return job, nil
}

// Version is a Slurm release version.
type Version struct {
	Major, Minor, Patch int
	// Raw is the version as printed, for example "24.11.5".
	Raw string
}

// String returns the raw version.
func (v Version) String() string { return v.Raw }

// AtLeast reports whether v is major.minor or newer.
func (v Version) AtLeast(major, minor int) bool {
	return v.Major > major || (v.Major == major && v.Minor >= minor)
}

var versionRE = regexp.MustCompile(`(\d+)\.(\d+)(?:\.(\d+))?`)

// ParseVersion parses `sinfo --version`, for example "slurm 24.11.5" or
// "slurm-wlm 21.08.5".
func ParseVersion(data []byte) (Version, error) {
	line := strings.TrimSpace(string(data))
	if i := strings.IndexByte(line, '\n'); i >= 0 {
		line = line[:i]
	}
	m := versionRE.FindStringSubmatch(line)
	if m == nil {
		return Version{}, fmt.Errorf("no version number in %q", excerpt([]byte(line), 80))
	}
	v := Version{Raw: m[0]}
	var err1, err2 error
	v.Major, err1 = strconv.Atoi(m[1])
	v.Minor, err2 = strconv.Atoi(m[2])
	if err1 != nil || err2 != nil {
		return Version{}, fmt.Errorf("bad version number %q", m[0])
	}
	if m[3] != "" {
		v.Patch, _ = strconv.Atoi(m[3])
	}
	return v, nil
}

var pingRE = regexp.MustCompile(`^Slurmctld\((\w+)\) at (\S+) is (\w+)`)

// ParsePing parses `scontrol ping`. It returns up=true if any controller
// (primary or backup) reports UP, and a one-line summary of all of them.
func ParsePing(data []byte) (up bool, summary string, err error) {
	var parts []string
	_ = forEachLine(data, func(_ int, line string) error {
		if m := pingRE.FindStringSubmatch(strings.TrimSpace(line)); m != nil {
			parts = append(parts, fmt.Sprintf("%s controller %s is %s", m[1], m[2], m[3]))
			if strings.EqualFold(m[3], "UP") {
				up = true
			}
		}
		return nil
	})
	if len(parts) == 0 {
		return false, "", errors.New("no controller status in scontrol ping output")
	}
	return up, strings.Join(parts, "; "), nil
}

// ParseSbatch parses `sbatch --parsable` output: "jobid" or
// "jobid;cluster".
func ParseSbatch(data []byte) (jobID, cluster string, err error) {
	var last string
	_ = forEachLine(data, func(_ int, line string) error {
		last = strings.TrimSpace(line)
		return nil
	})
	if last == "" {
		return "", "", errors.New("sbatch printed no job ID")
	}
	jobID, cluster, _ = strings.Cut(last, ";")
	if _, err := strconv.ParseUint(jobID, 10, 64); err != nil {
		return "", "", fmt.Errorf("sbatch printed %q, not a job ID", excerpt([]byte(last), 80))
	}
	return jobID, cluster, nil
}
