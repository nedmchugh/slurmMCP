// This Source Code Form is subject to the terms of the Mozilla Public
// License, v. 2.0. If a copy of the MPL was not distributed with this
// file, You can obtain one at https://mozilla.org/MPL/2.0/.

package slurm

import "time"

// Node is one compute node as reported by Slurm.
type Node struct {
	Name string `json:"name"`
	// State is the full state: the base state followed by any flags, joined
	// with "+", for example "IDLE+DRAIN" or "DOWN+NOT_RESPONDING".
	State string `json:"state"`
	// BaseState is one of IDLE, MIXED, ALLOCATED, DOWN, ERROR, FUTURE or
	// UNKNOWN.
	BaseState string `json:"base_state"`
	// Flags qualify the base state, for example DRAIN or NOT_RESPONDING.
	Flags      []string `json:"flags,omitempty"`
	Partitions []string `json:"partitions"`

	CPUsAllocated int `json:"cpus_allocated"`
	CPUsTotal     int `json:"cpus_total"`
	// MemoryMB is the configured (RealMemory) memory in megabytes.
	MemoryMB int64 `json:"memory_mb"`
	// MemoryAllocatedMB is unknown (nil) in text parsing mode.
	MemoryAllocatedMB *int64   `json:"memory_allocated_mb,omitempty"`
	MemoryFreeMB      *int64   `json:"memory_free_mb,omitempty"`
	CPULoad           *float64 `json:"cpu_load,omitempty"`

	Reason      string     `json:"reason,omitempty"`
	ReasonSetBy string     `json:"reason_set_by,omitempty"`
	ReasonTime  *time.Time `json:"reason_time,omitempty"`

	Features        []string   `json:"features,omitempty"`
	Gres            string     `json:"gres,omitempty"`
	Address         string     `json:"address,omitempty"`
	Hostname        string     `json:"hostname,omitempty"`
	Architecture    string     `json:"architecture,omitempty"`
	OperatingSystem string     `json:"operating_system,omitempty"`
	SlurmdVersion   string     `json:"slurmd_version,omitempty"`
	BootTime        *time.Time `json:"boot_time,omitempty"`
}

// HasFlag reports whether the node state carries flag (for example DRAIN).
func (n Node) HasFlag(flag string) bool {
	for _, f := range n.Flags {
		if f == flag {
			return true
		}
	}
	return false
}

// Job is one job, from squeue (active jobs) or sacct (finished jobs).
type Job struct {
	// JobID is the ID as users write it: "1234", "1234_5" for an array
	// task, "1234_[1-3]" for pending array tasks, "1234+0" for a
	// heterogeneous job component.
	JobID string `json:"job_id"`
	// RawJobID is Slurm's internal unique ID, which differs from JobID for
	// array tasks.
	RawJobID    int64  `json:"raw_job_id,omitempty"`
	ArrayJobID  int64  `json:"array_job_id,omitempty"`
	ArrayTaskID *int64 `json:"array_task_id,omitempty"`

	Name      string `json:"name"`
	User      string `json:"user"`
	Account   string `json:"account,omitempty"`
	Partition string `json:"partition"`
	// State is the job state, for example PENDING, RUNNING, COMPLETED or
	// CANCELLED.
	State  string `json:"state"`
	Reason string `json:"reason,omitempty"`

	ElapsedSeconds int64  `json:"elapsed_seconds"`
	Elapsed        string `json:"elapsed"`
	// TimeLimit is "UNLIMITED", a D-HH:MM:SS duration, or as Slurm printed
	// it (for example "Partition_Limit") when it cannot be decoded.
	TimeLimit        string `json:"time_limit,omitempty"`
	TimeLimitMinutes *int64 `json:"time_limit_minutes,omitempty"`

	NodeCount int    `json:"node_count"`
	CPUs      int    `json:"cpus"`
	Nodes     string `json:"nodes,omitempty"`

	SubmitTime *time.Time `json:"submit_time,omitempty"`
	StartTime  *time.Time `json:"start_time,omitempty"`
	EndTime    *time.Time `json:"end_time,omitempty"`
	// ExitCode is "code:signal", as sacct prints it. Set for finished jobs.
	ExitCode string `json:"exit_code,omitempty"`

	WorkDir string `json:"work_dir,omitempty"`
	StdOut  string `json:"stdout,omitempty"`
	// Source is the command the record came from: "squeue" or "sacct".
	Source string `json:"source"`
}

// JobList is the result of listing jobs.
type JobList struct {
	Jobs []Job `json:"jobs"`
	// Warnings describe partial results, for example finished-job history
	// being unavailable because slurmdbd does not respond.
	Warnings []string `json:"warnings,omitempty"`
}

// Health summarises what the server can do on this machine.
type Health struct {
	SlurmVersion string `json:"slurm_version,omitempty"`
	// ParseMode is "json" or "text".
	ParseMode       string `json:"parse_mode"`
	ParseModeReason string `json:"parse_mode_reason,omitempty"`
	// TextFallbacks lists commands parsed as text, with the reason, because
	// they lack --json support while the overall mode is JSON.
	TextFallbacks   []string      `json:"text_fallback_commands,omitempty"`
	Commands        []CommandInfo `json:"commands"`
	MissingCommands []string      `json:"missing_commands,omitempty"`
	Controller      ServiceStatus `json:"controller"`
	Accounting      ServiceStatus `json:"accounting"`
	CheckedAt       time.Time     `json:"checked_at"`
}

// CommandInfo describes one Slurm client command.
type CommandInfo struct {
	Name  string `json:"name"`
	Found bool   `json:"found"`
	Path  string `json:"path,omitempty"`
	// UsedFor says which features depend on the command.
	UsedFor string `json:"used_for"`
}

// Service states reported in ServiceStatus.Status.
const (
	StatusUp       = "up"
	StatusDown     = "down"
	StatusDisabled = "disabled"
	StatusUnknown  = "unknown"
)

// ServiceStatus is the reachability of slurmctld or slurmdbd.
type ServiceStatus struct {
	// Status is up, down, disabled (accounting not configured) or unknown
	// (the command needed to check is missing).
	Status string `json:"status"`
	Detail string `json:"detail,omitempty"`
}

// SubmitRequest describes a batch job to submit. Exactly one of Script and
// ScriptPath must be set.
type SubmitRequest struct {
	// Script is the batch script contents, starting with "#!".
	Script string
	// ScriptPath is an absolute path to an existing script on this host.
	ScriptPath string
	JobName    string
	Partition  string
	Nodes      int
	NTasks     int
	TimeLimit  string
	WorkDir    string
	Output     string
}

// SubmitResult is the outcome of a successful submission.
type SubmitResult struct {
	JobID    string   `json:"job_id"`
	Cluster  string   `json:"cluster,omitempty"`
	Warnings []string `json:"warnings,omitempty"`
}

// CancelResult is the outcome of a cancel request.
type CancelResult struct {
	JobID string `json:"job_id"`
	// PreviousState is the job state before cancellation.
	PreviousState string `json:"previous_state"`
	Message       string `json:"message"`
}

// NodeActionResult is the outcome of draining or resuming a node.
type NodeActionResult struct {
	Node    Node   `json:"node"`
	Message string `json:"message"`
}
