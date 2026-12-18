// This Source Code Form is subject to the terms of the Mozilla Public
// License, v. 2.0. If a copy of the MPL was not distributed with this
// file, You can obtain one at https://mozilla.org/MPL/2.0/.

package slurm

import (
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"
)

// These tests run every parser over the output recorded from each Slurm
// release in testdata/ (see deploy/test-cluster/capture-fixtures.sh for the
// scenario that produced it). The scenario is the same for every release, so
// the same facts must hold for each, in both JSON and text mode.

type fixtureSet struct {
	dir     string
	version string
	jobIDs  map[string]string // scenario name -> job ID, from COMMANDS.txt
}

func (f fixtureSet) read(t *testing.T, name string) ([]byte, bool) {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(f.dir, name+".out"))
	if err != nil {
		return nil, false
	}
	if _, err := os.Stat(filepath.Join(f.dir, name+".rc")); err == nil {
		return nil, false // the command failed on this release
	}
	return b, true
}

var jobsLineRE = regexp.MustCompile(`(\w+)=(\d+)`)

func loadFixtureSets(t *testing.T) []fixtureSet {
	t.Helper()
	var sets []fixtureSet
	for _, dir := range fixtureDirs(t) {
		cmds, err := os.ReadFile(filepath.Join(dir, "COMMANDS.txt"))
		if err != nil {
			t.Fatalf("%s: %v", dir, err)
		}
		fs := fixtureSet{dir: dir, version: strings.TrimPrefix(filepath.Base(dir), "slurm-"), jobIDs: map[string]string{}}
		for _, line := range strings.Split(string(cmds), "\n") {
			if strings.HasPrefix(line, "jobs: ") {
				for _, m := range jobsLineRE.FindAllStringSubmatch(line, -1) {
					fs.jobIDs[m[1]] = m[2]
				}
			}
		}
		if len(fs.jobIDs) == 0 {
			t.Fatalf("%s: no jobs line in COMMANDS.txt", dir)
		}
		sets = append(sets, fs)
	}
	return sets
}

// nodeParsers parses a nodes fixture in the mode its name says.
func parseNodeFixture(t *testing.T, fs fixtureSet, name string) ([]Node, bool) {
	t.Helper()
	b, ok := fs.read(t, name)
	if !ok {
		return nil, false
	}
	var nodes []Node
	var err error
	if strings.HasSuffix(name, "-json") {
		nodes, err = ParseNodesJSON(b)
	} else {
		nodes, err = ParseNodesText(b, time.UTC)
	}
	if err != nil {
		t.Fatalf("%s/%s: %v", fs.version, name, err)
	}
	return nodes, true
}

func parseJobFixture(t *testing.T, fs fixtureSet, name string) ([]Job, bool) {
	t.Helper()
	b, ok := fs.read(t, name)
	if !ok {
		return nil, false
	}
	var jobs []Job
	var err error
	switch {
	case strings.HasPrefix(name, "sacct") && strings.HasSuffix(name, "-json"):
		jobs, err = ParseSacctJSON(b)
	case strings.HasPrefix(name, "sacct"):
		jobs, err = ParseSacctText(b, time.UTC)
	case strings.HasSuffix(name, "-json"):
		jobs, err = ParseJobsJSON(b, time.Now())
	default:
		jobs, err = ParseJobsText(b, time.UTC)
	}
	if err != nil {
		t.Fatalf("%s/%s: %v", fs.version, name, err)
	}
	return jobs, true
}

func findNode(nodes []Node, name string) *Node {
	for i := range nodes {
		if nodes[i].Name == name {
			return &nodes[i]
		}
	}
	return nil
}

func findJob(jobs []Job, id string) *Job {
	for i := range jobs {
		if jobs[i].JobID == id {
			return &jobs[i]
		}
	}
	return nil
}

func TestFixtureVersion(t *testing.T) {
	for _, fs := range loadFixtureSets(t) {
		b, _ := fs.read(t, "version")
		v, err := ParseVersion(b)
		if err != nil || v.Major == 0 || !strings.HasPrefix(v.Raw, fs.version) {
			t.Errorf("%s: ParseVersion(%q) = %+v, %v", fs.version, b, v, err)
		}
	}
}

func TestFixtureNodes(t *testing.T) {
	for _, fs := range loadFixtureSets(t) {
		for _, mode := range []string{"json", "text"} {
			t.Run(fs.version+"/"+mode, func(t *testing.T) {
				// Busy: c1 drained while running jobs, c2 down.
				if nodes, ok := parseNodeFixture(t, fs, "nodes-"+mode); ok {
					if len(nodes) != 2 {
						t.Fatalf("got %d nodes, want 2", len(nodes))
					}
					c1, c2 := findNode(nodes, "c1"), findNode(nodes, "c2")
					if c1 == nil || c2 == nil {
						t.Fatalf("missing c1 or c2: %+v", nodes)
					}
					checkNode(t, "busy c1", c1, NodeAllocated, true)
					if c1.CPUsAllocated != 4 || c1.CPUsTotal != 4 || c1.MemoryMB != 1000 {
						t.Errorf("busy c1 resources: %+v", c1)
					}
					if !slices.Equal(c1.Partitions, []string{"debug", "long"}) {
						t.Errorf("c1 partitions %q", c1.Partitions)
					}
					if c1.Reason != "maintenance: disk | replace" || c1.ReasonSetBy != "root" || c1.ReasonTime == nil {
						t.Errorf("c1 reason: %q by %q at %v", c1.Reason, c1.ReasonSetBy, c1.ReasonTime)
					}
					if c2.BaseState != NodeDown || c2.Reason != "slurmd not running | test" {
						t.Errorf("c2: %+v", c2)
					}
				}
				// Drained: jobs gone, drain flag still set.
				if nodes, ok := parseNodeFixture(t, fs, "nodes-drained-"+mode); ok {
					c1 := findNode(nodes, "c1")
					checkNode(t, "drained c1", c1, NodeIdle, true)
					if c1 != nil && (c1.CPUsAllocated != 0 || !nodeMatchesState(*c1, "DRAINED")) {
						t.Errorf("drained c1: %+v", c1)
					}
					if c2 := findNode(nodes, "c2"); c2 == nil || c2.State != "DOWN+NOT_RESPONDING" {
						t.Errorf("drained-phase c2: %+v", c2)
					}
				}
				// Idle: resumed.
				if nodes, ok := parseNodeFixture(t, fs, "nodes-idle-"+mode); ok {
					c1 := findNode(nodes, "c1")
					checkNode(t, "idle c1", c1, NodeIdle, false)
					if c1 != nil && c1.Reason != "" {
						t.Errorf("idle c1 still has reason %q", c1.Reason)
					}
				}
				// Single-node queries.
				if nodes, ok := parseNodeFixture(t, fs, "node-c1-"+mode); ok {
					if len(nodes) != 1 {
						t.Fatalf("node-c1: %d nodes", len(nodes))
					}
					checkNode(t, "node-c1", &nodes[0], NodeAllocated, true)
				}
				if nodes, ok := parseNodeFixture(t, fs, "node-c2-"+mode); ok {
					if len(nodes) != 1 || nodes[0].BaseState != NodeDown {
						t.Errorf("node-c2: %+v", nodes)
					}
				}
			})
		}
	}
}

func checkNode(t *testing.T, what string, n *Node, base string, drain bool) {
	t.Helper()
	if n == nil {
		t.Errorf("%s: missing", what)
		return
	}
	if n.BaseState != base || n.HasFlag(FlagDrain) != drain {
		t.Errorf("%s: state %s (base %s, flags %q), want base %s drain=%v", what, n.State, n.BaseState, n.Flags, base, drain)
	}
}

// TestFixtureNodesJSONMatchesText checks both modes agree on the fields
// both can report.
func TestFixtureNodesJSONMatchesText(t *testing.T) {
	for _, fs := range loadFixtureSets(t) {
		for _, snap := range []string{"nodes", "nodes-drained", "nodes-idle"} {
			j, ok1 := parseNodeFixture(t, fs, snap+"-json")
			x, ok2 := parseNodeFixture(t, fs, snap+"-text")
			if !ok1 || !ok2 {
				continue
			}
			if len(j) != len(x) {
				t.Errorf("%s/%s: %d JSON nodes vs %d text nodes", fs.version, snap, len(j), len(x))
				continue
			}
			for i := range j {
				a, b := j[i], *findNode(x, j[i].Name)
				// NOT_RESPONDING can appear between the two captures, so
				// compare base state and drain only.
				if a.BaseState != b.BaseState || a.HasFlag(FlagDrain) != b.HasFlag(FlagDrain) ||
					!slices.Equal(a.Partitions, b.Partitions) || a.CPUsTotal != b.CPUsTotal ||
					a.CPUsAllocated != b.CPUsAllocated || a.MemoryMB != b.MemoryMB || a.Reason != b.Reason {
					t.Errorf("%s/%s %s:\n json %+v\n text %+v", fs.version, snap, a.Name, a, b)
				}
			}
		}
	}
}

func TestFixtureJobs(t *testing.T) {
	for _, fs := range loadFixtureSets(t) {
		ids := fs.jobIDs
		for _, mode := range []string{"json", "text"} {
			t.Run(fs.version+"/"+mode, func(t *testing.T) {
				jobs, ok := parseJobFixture(t, fs, "jobs-"+mode)
				if !ok {
					t.Skip("no fixture")
				}
				running := findJob(jobs, ids["running"])
				if running == nil || running.State != "RUNNING" || running.Name != "sleeper" ||
					running.Partition != "debug" || running.Nodes != "c1" || running.StartTime == nil {
					t.Fatalf("running job: %+v", running)
				}
				if running.TimeLimit != "1-00:00:00" || running.TimeLimitMinutes == nil || *running.TimeLimitMinutes != 1440 {
					t.Errorf("running job time limit %q %v", running.TimeLimit, running.TimeLimitMinutes)
				}
				if running.Source != "squeue" || running.EndTime != nil || running.ExitCode != "" {
					t.Errorf("running job end/exit/source: %+v", running)
				}
				for task := 1; task <= 3; task++ {
					id := ids["array"] + "_" + string(rune('0'+task))
					j := findJob(jobs, id)
					if j == nil || j.State != "RUNNING" || j.Name != "array job" ||
						j.ArrayJobID == 0 || j.ArrayTaskID == nil || *j.ArrayTaskID != int64(task) {
						t.Errorf("array task %s: %+v", id, j)
					}
				}
				weird := findJob(jobs, ids["weird"])
				if weird == nil || weird.Name != "weird | name" || weird.State != "PENDING" || weird.StartTime != nil {
					t.Errorf("pending job with | in name: %+v", weird)
				}
				held := findJob(jobs, ids["held"])
				if held == nil || held.Reason != "JobHeldUser" {
					t.Errorf("held job: %+v", held)
				}
				two := findJob(jobs, ids["twonode"])
				if two == nil || two.Partition != "long" || two.NodeCount != 2 || two.TimeLimit != "7-00:00:00" {
					t.Errorf("two-node job: %+v", two)
				}
				for _, j := range jobs {
					// 21.08's squeue --json leaves user_name empty.
					if j.User != "testuser" && (mode != "json" || fs.usesJSON(t)) && j.User != "" {
						t.Errorf("job %s user %q", j.JobID, j.User)
					}
				}
			})
		}
	}
}

// usesJSON reports whether auto mode uses JSON for this fixture's release.
// Older releases' JSON is parsed (it must not break the parsers) but is
// known to differ from text; see minJSONVersion.
func (f fixtureSet) usesJSON(t *testing.T) bool {
	b, _ := f.read(t, "version")
	v, err := ParseVersion(b)
	return err == nil && v.AtLeast(minJSONVersion.Major, minJSONVersion.Minor)
}

func TestFixtureJobsJSONMatchesText(t *testing.T) {
	for _, fs := range loadFixtureSets(t) {
		if !fs.usesJSON(t) {
			continue
		}
		j, ok1 := parseJobFixture(t, fs, "jobs-json")
		x, ok2 := parseJobFixture(t, fs, "jobs-text")
		if !ok1 || !ok2 {
			continue
		}
		active := func(jobs []Job) map[string]Job {
			m := map[string]Job{}
			for _, job := range jobs {
				if activeJobStates[job.State] {
					m[job.JobID] = job
				}
			}
			return m
		}
		aj, ax := active(j), active(x)
		if len(aj) != len(ax) {
			t.Errorf("%s: %d active JSON jobs vs %d text jobs", fs.version, len(aj), len(ax))
		}
		for id, a := range aj {
			b, ok := ax[id]
			if !ok {
				t.Errorf("%s: job %s only in JSON", fs.version, id)
				continue
			}
			if a.State != b.State || a.Name != b.Name || a.Partition != b.Partition ||
				a.NodeCount != b.NodeCount || a.CPUs != b.CPUs || a.RawJobID != b.RawJobID ||
				a.ArrayJobID != b.ArrayJobID || a.TimeLimit != b.TimeLimit || a.Nodes != b.Nodes {
				t.Errorf("%s job %s:\n json %+v\n text %+v", fs.version, id, a, b)
			}
		}
	}
}

func TestFixtureSingleJobs(t *testing.T) {
	for _, fs := range loadFixtureSets(t) {
		for _, mode := range []string{"json", "text"} {
			for fixture, wantID := range map[string]string{
				"job-running-":   fs.jobIDs["running"],
				"job-arraytask-": fs.jobIDs["array"] + "_2",
				"job-pending-":   fs.jobIDs["weird"],
			} {
				jobs, ok := parseJobFixture(t, fs, fixture+mode)
				if !ok {
					continue
				}
				if m := matchJobs(jobs, wantID); len(m) != 1 {
					t.Errorf("%s/%s%s: matched %d jobs for %s in %+v", fs.version, fixture, mode, len(m), wantID, jobs)
				}
			}
		}
	}
}

func TestFixtureEmptyQueue(t *testing.T) {
	for _, fs := range loadFixtureSets(t) {
		for _, mode := range []string{"json", "text"} {
			jobs, ok := parseJobFixture(t, fs, "jobs-empty-"+mode)
			if !ok {
				continue
			}
			for _, j := range jobs {
				if activeJobStates[j.State] {
					t.Errorf("%s/%s: active job in empty queue: %+v", fs.version, mode, j)
				}
			}
		}
	}
}

func TestFixtureSacct(t *testing.T) {
	for _, fs := range loadFixtureSets(t) {
		ids := fs.jobIDs
		for _, mode := range []string{"json", "text"} {
			t.Run(fs.version+"/"+mode, func(t *testing.T) {
				jobs, ok := parseJobFixture(t, fs, "sacct-"+mode)
				if !ok {
					t.Skip("no fixture")
				}
				for _, want := range []struct{ key, state, exit, name string }{
					{"ok", "COMPLETED", "0:0", "ok"},
					{"fail", "FAILED", "3:0", "fails"},
					{"cancelled", "CANCELLED", "", "cancelme"},
				} {
					j := findJob(jobs, ids[want.key])
					if j == nil {
						t.Errorf("job %s (%s) missing", ids[want.key], want.key)
						continue
					}
					if j.State != want.state || j.Name != want.name || j.Source != "sacct" || j.EndTime == nil {
						t.Errorf("%s: %+v", want.key, j)
					}
					if want.exit != "" && j.ExitCode != want.exit && !knownSacctExitCodeQuirk(t, fs, mode) {
						t.Errorf("%s exit code %q, want %q", want.key, j.ExitCode, want.exit)
					}
				}
				if j := findJob(jobs, ids["array"]+"_1"); j == nil || j.ArrayTaskID == nil || *j.ArrayTaskID != 1 {
					t.Errorf("array task in sacct: %+v", j)
				}
				if j := findJob(jobs, ids["weird"]); j == nil || j.Name != "weird | name" {
					t.Errorf("pipe in sacct job name: %+v", j)
				}
			})
		}
	}
}

// knownSacctExitCodeQuirk reports releases whose sacct --json gives the
// wrong exit code for failed jobs (before 23.02 it reports 0:0 for a job
// that exited with 3). Text mode is correct on every release.
func knownSacctExitCodeQuirk(t *testing.T, fs fixtureSet, mode string) bool {
	return mode == "json" && !fs.usesJSON(t)
}

func TestFixtureSacctSingleJob(t *testing.T) {
	for _, fs := range loadFixtureSets(t) {
		for _, mode := range []string{"json", "text"} {
			jobs, ok := parseJobFixture(t, fs, "sacct-job-"+mode)
			if !ok {
				continue
			}
			if m := matchJobs(jobs, fs.jobIDs["fail"]); len(m) != 1 || m[0].State != "FAILED" {
				t.Errorf("%s/%s: %+v", fs.version, mode, jobs)
			}
		}
	}
}

func TestFixturePingAndSbatch(t *testing.T) {
	for _, fs := range loadFixtureSets(t) {
		if b, ok := fs.read(t, "ping"); ok {
			if up, summary, err := ParsePing(b); err != nil || !up || !strings.Contains(summary, "is UP") {
				t.Errorf("%s ping: %v %q %v", fs.version, up, summary, err)
			}
		}
		for _, name := range []string{"err-ctld-down-ping", "err-ctld-hung-ping"} {
			b, err := os.ReadFile(filepath.Join(fs.dir, name+".out"))
			if err != nil || len(b) == 0 {
				continue
			}
			if up, _, err := ParsePing(b); err != nil || up {
				t.Errorf("%s %s: up=%v err=%v", fs.version, name, up, err)
			}
		}
		if b, ok := fs.read(t, "sbatch-ok"); ok {
			if id, _, err := ParseSbatch(b); err != nil || id == "" {
				t.Errorf("%s sbatch: %q %v", fs.version, id, err)
			}
		}
	}
}

// TestCaptureScriptFormats checks the capture script records output with
// exactly the formats the client uses, so the fixtures stay representative.
func TestCaptureScriptFormats(t *testing.T) {
	b, err := os.ReadFile(filepath.Join("..", "..", "deploy", "test-cluster", "capture-fixtures.sh"))
	if err != nil {
		t.Fatal(err)
	}
	script := string(b)
	for name, want := range map[string]string{"NODE_FORMAT": nodeFormat, "JOB_FORMAT": jobFormat, "SACCT_FIELDS": sacctFields} {
		if !strings.Contains(script, name+"='"+want+"'") {
			t.Errorf("capture-fixtures.sh %s does not match commands.go (%s)", name, want)
		}
	}
	if got := strings.Count(nodeFormat, "|") + 1; got != nodeFormatFields {
		t.Errorf("nodeFormat has %d fields, constant says %d", got, nodeFormatFields)
	}
	if got := strings.Count(jobFormat, "|") + 1; got != jobFormatFields {
		t.Errorf("jobFormat has %d fields, constant says %d", got, jobFormatFields)
	}
	if got := strings.Count(sacctFields, ",") + 1; got != sacctFieldsCount {
		t.Errorf("sacctFields has %d fields, constant says %d", got, sacctFieldsCount)
	}
}
