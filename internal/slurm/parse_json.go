// This Source Code Form is subject to the terms of the Mozilla Public
// License, v. 2.0. If a copy of the MPL was not distributed with this
// file, You can obtain one at https://mozilla.org/MPL/2.0/.

package slurm

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"
)

// jsonMessage is an entry of the "errors" or "warnings" arrays that Slurm
// includes in JSON output.
type jsonMessage struct {
	Description flexString `json:"description"`
	Error       flexString `json:"error"`
}

func (m jsonMessage) text() string {
	switch {
	case m.Description != "" && m.Error != "":
		return string(m.Description) + ": " + string(m.Error)
	case m.Description != "":
		return string(m.Description)
	}
	return string(m.Error)
}

// jsonEnvelope holds the parts of every Slurm JSON document the parsers
// look at. Unknown fields are ignored by encoding/json.
type jsonEnvelope struct {
	Nodes  *[]json.RawMessage `json:"nodes"`
	Jobs   *[]json.RawMessage `json:"jobs"`
	Errors []jsonMessage      `json:"errors"`
}

// errSlurmReported wraps errors listed in a JSON document's "errors" array.
var errSlurmReported = errors.New("slurm reported errors")

func decodeEnvelope(data []byte) (jsonEnvelope, error) {
	var env jsonEnvelope
	data = bytes.TrimSpace(data)
	if len(data) == 0 {
		return env, errors.New("empty output")
	}
	if data[0] != '{' {
		return env, errors.New("output is not a JSON object")
	}
	if err := json.Unmarshal(data, &env); err != nil {
		return env, fmt.Errorf("invalid JSON: %w", err)
	}
	return env, nil
}

// envelopeErrors returns the document's reported errors, if any.
func envelopeErrors(env jsonEnvelope) error {
	var msgs []string
	for _, m := range env.Errors {
		if t := m.text(); t != "" {
			msgs = append(msgs, t)
		}
	}
	if len(msgs) == 0 {
		return nil
	}
	return fmt.Errorf("%w: %s", errSlurmReported, strings.Join(msgs, "; "))
}

type jsonNode struct {
	Name            flexString  `json:"name"`
	State           flexStrings `json:"state"`
	StateFlags      flexStrings `json:"state_flags"`
	Partitions      flexStrings `json:"partitions"`
	CPUs            flexNum     `json:"cpus"`
	AllocCPUs       flexNum     `json:"alloc_cpus"`
	RealMemory      flexNum     `json:"real_memory"`
	AllocMemory     flexNum     `json:"alloc_memory"`
	FreeMem         flexNum     `json:"free_mem"`
	FreeMemory      flexNum     `json:"free_memory"`
	CPULoad         flexNum     `json:"cpu_load"`
	Reason          flexString  `json:"reason"`
	ReasonSetBy     flexString  `json:"reason_set_by_user"`
	ReasonChangedAt flexNum     `json:"reason_changed_at"`
	Features        flexStrings `json:"features"`
	ActiveFeatures  flexStrings `json:"active_features"`
	Gres            flexString  `json:"gres"`
	Address         flexString  `json:"address"`
	Hostname        flexString  `json:"hostname"`
	Architecture    flexString  `json:"architecture"`
	OperatingSystem flexString  `json:"operating_system"`
	Version         flexString  `json:"version"`
	BootTime        flexNum     `json:"boot_time"`
}

func (j jsonNode) toNode() Node {
	alloc, total := int(j.AllocCPUs.Int()), int(j.CPUs.Int())
	tokens := append(append([]string{}, j.State...), j.StateFlags...)
	base, flags := normalizeNodeState(tokens, alloc, total)
	n := Node{
		Name:            string(j.Name),
		State:           joinState(base, flags),
		BaseState:       base,
		Flags:           flags,
		Partitions:      sortedCopy(j.Partitions),
		CPUsAllocated:   alloc,
		CPUsTotal:       total,
		MemoryMB:        j.RealMemory.Int(),
		Reason:          string(j.Reason),
		ReasonSetBy:     string(j.ReasonSetBy),
		ReasonTime:      j.ReasonChangedAt.Time(),
		Features:        j.Features,
		Gres:            textValue(string(j.Gres)),
		Address:         string(j.Address),
		Hostname:        string(j.Hostname),
		Architecture:    string(j.Architecture),
		OperatingSystem: string(j.OperatingSystem),
		SlurmdVersion:   string(j.Version),
		BootTime:        j.BootTime.Time(),
	}
	if len(n.Features) == 0 {
		n.Features = j.ActiveFeatures
	}
	if j.AllocMemory.Set {
		n.MemoryAllocatedMB = j.AllocMemory.IntPtr()
	}
	if j.FreeMem.Set {
		n.MemoryFreeMB = j.FreeMem.IntPtr()
	} else if j.FreeMemory.Set {
		n.MemoryFreeMB = j.FreeMemory.IntPtr()
	}
	if j.CPULoad.Set {
		// Slurm reports load multiplied by 100 as an integer.
		load := j.CPULoad.Value / 100
		n.CPULoad = &load
	}
	return n
}

// ParseNodesJSON parses `scontrol --json show nodes` (or `show node X`).
func ParseNodesJSON(data []byte) ([]Node, error) {
	env, err := decodeEnvelope(data)
	if err != nil {
		return nil, err
	}
	if env.Nodes == nil {
		if rerr := envelopeErrors(env); rerr != nil {
			return nil, rerr
		}
		return nil, errors.New(`no "nodes" array in output`)
	}
	nodes := make([]Node, 0, len(*env.Nodes))
	for i, raw := range *env.Nodes {
		var jn jsonNode
		if err := json.Unmarshal(raw, &jn); err != nil {
			return nil, fmt.Errorf("node %d: %w", i, err)
		}
		if jn.Name == "" {
			return nil, fmt.Errorf("node %d has no name", i)
		}
		nodes = append(nodes, jn.toNode())
	}
	return nodes, nil
}

type jsonJob struct {
	JobID           flexNum      `json:"job_id"`
	ArrayJobID      flexNum      `json:"array_job_id"`
	ArrayTaskID     flexNum      `json:"array_task_id"`
	ArrayTaskString flexString   `json:"array_task_string"`
	HetJobID        flexNum      `json:"het_job_id"`
	HetJobOffset    flexNum      `json:"het_job_offset"`
	Name            flexString   `json:"name"`
	UserName        flexString   `json:"user_name"`
	Account         flexString   `json:"account"`
	Partition       flexString   `json:"partition"`
	JobState        flexStrings  `json:"job_state"`
	StateReason     flexString   `json:"state_reason"`
	Nodes           flexString   `json:"nodes"`
	NodeCount       flexNum      `json:"node_count"`
	CPUs            flexNum      `json:"cpus"`
	TimeLimit       flexNum      `json:"time_limit"`
	SubmitTime      flexNum      `json:"submit_time"`
	StartTime       flexNum      `json:"start_time"`
	EndTime         flexNum      `json:"end_time"`
	WorkDir         flexString   `json:"current_working_directory"`
	StdOut          flexString   `json:"standard_output"`
	ExitCode        flexExitCode `json:"exit_code"`
}

// displayJobID builds the user-facing job ID from Slurm's ID fields.
func displayJobID(jobID, arrayJobID int64, taskID flexNum, taskString string, hetJobID int64, hetOffset flexNum) string {
	switch {
	case arrayJobID > 0 && taskID.Set && !taskID.Infinite:
		return strconv.FormatInt(arrayJobID, 10) + "_" + strconv.FormatInt(taskID.Int(), 10)
	case arrayJobID > 0 && taskString != "":
		return strconv.FormatInt(arrayJobID, 10) + "_[" + taskString + "]"
	case hetJobID > 0 && hetOffset.Set:
		return strconv.FormatInt(hetJobID, 10) + "+" + strconv.FormatInt(hetOffset.Int(), 10)
	}
	return strconv.FormatInt(jobID, 10)
}

func (j jsonJob) toJob(now time.Time) Job {
	job := Job{
		JobID: displayJobID(j.JobID.Int(), j.ArrayJobID.Int(), j.ArrayTaskID,
			string(j.ArrayTaskString), j.HetJobID.Int(), j.HetJobOffset),
		RawJobID:   j.JobID.Int(),
		Name:       string(j.Name),
		User:       string(j.UserName),
		Account:    string(j.Account),
		Partition:  string(j.Partition),
		State:      normalizeJobState(j.JobState),
		Reason:     textValue(string(j.StateReason)),
		NodeCount:  int(j.NodeCount.Int()),
		CPUs:       int(j.CPUs.Int()),
		Nodes:      string(j.Nodes),
		SubmitTime: j.SubmitTime.Time(),
		StartTime:  j.StartTime.Time(),
		WorkDir:    string(j.WorkDir),
		StdOut:     string(j.StdOut),
		Source:     cmdSqueue,
	}
	if job.ArrayJobID = j.ArrayJobID.Int(); job.ArrayJobID > 0 && j.ArrayTaskID.Set {
		job.ArrayTaskID = j.ArrayTaskID.IntPtr()
	}
	job.TimeLimit, job.TimeLimitMinutes = timeLimit(j.TimeLimit)
	// For running jobs end_time is the projected end (start + limit), not a
	// fact; report it only once the job has ended.
	if !activeJobStates[job.State] {
		job.EndTime = j.EndTime.Time()
		job.ExitCode = j.ExitCode.String()
	}
	// squeue's JSON has no elapsed time: derive it as squeue does for its
	// %M column. (Time spent suspended is not subtracted.)
	if job.StartTime != nil && job.State != "PENDING" {
		end := now
		if job.EndTime != nil {
			end = *job.EndTime
		}
		job.ElapsedSeconds = max(int64(end.Sub(*job.StartTime)/time.Second), 0)
	}
	job.Elapsed = formatDuration(job.ElapsedSeconds)
	return job
}

// ParseJobsJSON parses `squeue --json` or `scontrol --json show job`.
// now is used to compute the elapsed time of running jobs.
func ParseJobsJSON(data []byte, now time.Time) ([]Job, error) {
	env, err := decodeEnvelope(data)
	if err != nil {
		return nil, err
	}
	if env.Jobs == nil {
		if rerr := envelopeErrors(env); rerr != nil {
			return nil, rerr
		}
		return nil, errors.New(`no "jobs" array in output`)
	}
	jobs := make([]Job, 0, len(*env.Jobs))
	for i, raw := range *env.Jobs {
		var jj jsonJob
		if err := json.Unmarshal(raw, &jj); err != nil {
			return nil, fmt.Errorf("job %d: %w", i, err)
		}
		if !jj.JobID.Set {
			return nil, fmt.Errorf("job %d has no job_id", i)
		}
		jobs = append(jobs, jj.toJob(now))
	}
	return jobs, nil
}

type jsonSacctJob struct {
	JobID flexNum `json:"job_id"`
	Array struct {
		JobID  flexNum    `json:"job_id"`
		TaskID flexNum    `json:"task_id"`
		Task   flexString `json:"task"`
	} `json:"array"`
	Het struct {
		JobID     flexNum `json:"job_id"`
		JobOffset flexNum `json:"job_offset"`
	} `json:"het"`
	Name      flexString `json:"name"`
	User      flexString `json:"user"`
	Account   flexString `json:"account"`
	Partition flexString `json:"partition"`
	State     struct {
		Current flexStrings `json:"current"`
		Reason  flexString  `json:"reason"`
	} `json:"state"`
	ExitCode        flexExitCode `json:"exit_code"`
	Nodes           flexString   `json:"nodes"`
	AllocationNodes flexNum      `json:"allocation_nodes"`
	Required        struct {
		CPUs flexNum `json:"CPUs"`
	} `json:"required"`
	Time struct {
		Elapsed    flexNum `json:"elapsed"`
		Start      flexNum `json:"start"`
		End        flexNum `json:"end"`
		Submission flexNum `json:"submission"`
		Limit      flexNum `json:"limit"`
	} `json:"time"`
	WorkDir        flexString `json:"working_directory"`
	StdOutExpanded flexString `json:"stdout_expanded"`
	StdOut         flexString `json:"stdout"`
}

func (j jsonSacctJob) toJob() Job {
	job := Job{
		JobID: displayJobID(j.JobID.Int(), j.Array.JobID.Int(), j.Array.TaskID,
			string(j.Array.Task), j.Het.JobID.Int(), j.Het.JobOffset),
		RawJobID:       j.JobID.Int(),
		Name:           string(j.Name),
		User:           string(j.User),
		Account:        string(j.Account),
		Partition:      string(j.Partition),
		State:          normalizeJobState(j.State.Current),
		Reason:         textValue(string(j.State.Reason)),
		ElapsedSeconds: j.Time.Elapsed.Int(),
		NodeCount:      int(j.AllocationNodes.Int()),
		CPUs:           int(j.Required.CPUs.Int()),
		Nodes:          textValue(string(j.Nodes)),
		SubmitTime:     j.Time.Submission.Time(),
		StartTime:      j.Time.Start.Time(),
		EndTime:        j.Time.End.Time(),
		ExitCode:       j.ExitCode.String(),
		WorkDir:        string(j.WorkDir),
		StdOut:         string(j.StdOutExpanded),
		Source:         cmdSacct,
	}
	if job.StdOut == "" {
		job.StdOut = string(j.StdOut)
	}
	if job.ArrayJobID = j.Array.JobID.Int(); job.ArrayJobID > 0 && j.Array.TaskID.Set {
		job.ArrayTaskID = j.Array.TaskID.IntPtr()
	}
	job.TimeLimit, job.TimeLimitMinutes = timeLimit(j.Time.Limit)
	job.Elapsed = formatDuration(job.ElapsedSeconds)
	return job
}

// ParseSacctJSON parses `sacct --json`. Job steps are ignored.
func ParseSacctJSON(data []byte) ([]Job, error) {
	env, err := decodeEnvelope(data)
	if err != nil {
		return nil, err
	}
	if env.Jobs == nil {
		if rerr := envelopeErrors(env); rerr != nil {
			return nil, rerr
		}
		return nil, errors.New(`no "jobs" array in output`)
	}
	jobs := make([]Job, 0, len(*env.Jobs))
	for i, raw := range *env.Jobs {
		var sj jsonSacctJob
		if err := json.Unmarshal(raw, &sj); err != nil {
			return nil, fmt.Errorf("job %d: %w", i, err)
		}
		if !sj.JobID.Set {
			return nil, fmt.Errorf("job %d has no job_id", i)
		}
		jobs = append(jobs, sj.toJob())
	}
	return jobs, nil
}

// sortedCopy returns a sorted copy of s, never nil. Partition lists are
// sorted because scontrol and sinfo report them in different orders.
func sortedCopy(s []string) []string {
	out := append([]string{}, s...)
	slices.Sort(out)
	return out
}
