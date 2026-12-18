// This Source Code Form is subject to the terms of the Mozilla Public
// License, v. 2.0. If a copy of the MPL was not distributed with this
// file, You can obtain one at https://mozilla.org/MPL/2.0/.

package slurm

import (
	"path/filepath"
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"
)

// Validation happens in this package, where values become command-line
// arguments, so that every caller is protected. Arguments never go through
// a shell, but they are still checked so that a value cannot be mistaken for
// an option ("--flag"), cannot smuggle a second "Key=value" pair into
// scontrol, and cannot carry control characters into logs.

// Regular expressions for identifiers. The JSON Schemas published by the
// MCP layer use the same patterns.
const (
	// JobIDPattern matches "1234", an array task "1234_5", or a
	// heterogeneous job component "1234+0".
	JobIDPattern = `^[1-9][0-9]{0,9}(_[0-9]{1,10}|\+[0-9]{1,5})?$`
	// NodeNamePattern matches a single node name (no hostlist ranges).
	NodeNamePattern = `^[A-Za-z0-9][A-Za-z0-9._-]{0,63}$`
	// PartitionPattern matches a partition name.
	PartitionPattern = `^[A-Za-z0-9][A-Za-z0-9._-]{0,63}$`
	// UserPattern matches a user name, including directory-service names
	// such as "jane.doe" and "jdoe@example.org".
	UserPattern = `^[A-Za-z0-9_][A-Za-z0-9._@-]{0,63}$`
	// TimeLimitPattern matches the time formats sbatch --time accepts.
	TimeLimitPattern = `^([0-9]{1,7}(:[0-9]{1,2}){0,2}|[0-9]{1,5}-[0-9]{1,2}(:[0-9]{1,2}){0,2}|UNLIMITED|INFINITE)$`
)

var (
	jobIDRE     = regexp.MustCompile(JobIDPattern)
	nodeNameRE  = regexp.MustCompile(NodeNamePattern)
	partitionRE = regexp.MustCompile(PartitionPattern)
	userRE      = regexp.MustCompile(UserPattern)
	timeLimitRE = regexp.MustCompile(TimeLimitPattern)
)

// Size limits for free-form inputs.
const (
	MaxReasonLength  = 256
	MaxJobNameLength = 200
	MaxPathLength    = 4096
	MaxScriptBytes   = 1 << 20
	MaxNodeCount     = 100000
	MaxTaskCount     = 10000000
)

// NodeStateFilters are the values accepted by NodeFilter.State.
var NodeStateFilters = []string{
	"IDLE", "MIXED", "ALLOCATED", "DOWN", "ERROR", "FUTURE", "UNKNOWN",
	"DRAIN", "DRAINED", "DRAINING", "NOT_RESPONDING", "COMPLETING",
	"MAINTENANCE", "RESERVED", "POWERED_DOWN", "FAIL", "INVALID_REG",
	"REBOOT_REQUESTED",
}

// JobStateFilters are the values accepted by JobFilter.State.
var JobStateFilters = []string{
	"PENDING", "RUNNING", "SUSPENDED", "COMPLETING", "COMPLETED", "CANCELLED",
	"FAILED", "TIMEOUT", "NODE_FAIL", "PREEMPTED", "OUT_OF_MEMORY",
	"BOOT_FAIL", "DEADLINE", "REQUEUED",
}

// ValidateJobID checks a job ID.
func ValidateJobID(id string) error {
	if !jobIDRE.MatchString(id) {
		return invalidInput("invalid job ID %q: expected digits, optionally followed by _<task> or +<component> (for example 1234 or 1234_5)", clip(id))
	}
	return nil
}

// ValidateNodeName checks a single node name.
func ValidateNodeName(name string) error {
	if !nodeNameRE.MatchString(name) {
		return invalidInput("invalid node name %q: expected letters, digits, '.', '_' or '-' (one node, no ranges), at most 64 characters", clip(name))
	}
	return nil
}

// ValidatePartition checks a partition name.
func ValidatePartition(name string) error {
	if !partitionRE.MatchString(name) {
		return invalidInput("invalid partition name %q: expected letters, digits, '.', '_' or '-', at most 64 characters", clip(name))
	}
	return nil
}

// ValidateUser checks a user name.
func ValidateUser(name string) error {
	if !userRE.MatchString(name) {
		return invalidInput("invalid user name %q", clip(name))
	}
	return nil
}

// ValidateNodeStateFilter checks a node state filter; it returns the
// canonical (upper-case) form.
func ValidateNodeStateFilter(s string) (string, error) {
	return oneOf("node state", s, NodeStateFilters)
}

// ValidateJobStateFilter checks a job state filter; it returns the
// canonical (upper-case) form.
func ValidateJobStateFilter(s string) (string, error) {
	return oneOf("job state", s, JobStateFilters)
}

func oneOf(what, s string, allowed []string) (string, error) {
	u := strings.ToUpper(strings.TrimSpace(s))
	for _, a := range allowed {
		if u == a {
			return a, nil
		}
	}
	return "", invalidInput("invalid %s %q: expected one of %s", what, clip(s), strings.Join(allowed, ", "))
}

// ValidateReason checks a drain reason: required, single line, printable.
func ValidateReason(reason string) (string, error) {
	r := strings.TrimSpace(reason)
	if r == "" {
		return "", invalidInput("a non-empty reason is required to drain a node")
	}
	if utf8.RuneCountInString(r) > MaxReasonLength {
		return "", invalidInput("reason is too long: at most %d characters", MaxReasonLength)
	}
	if err := checkPrintable("reason", r); err != nil {
		return "", err
	}
	return r, nil
}

// ValidateSubmit checks a submission request apart from the script file's
// existence, which the client checks.
func ValidateSubmit(r SubmitRequest) error {
	switch {
	case r.Script == "" && r.ScriptPath == "":
		return invalidInput("either script (the batch script contents) or script_path is required")
	case r.Script != "" && r.ScriptPath != "":
		return invalidInput("give either script or script_path, not both")
	}
	if r.Script != "" {
		if len(r.Script) > MaxScriptBytes {
			return invalidInput("script is too large: at most %d bytes", MaxScriptBytes)
		}
		if !strings.HasPrefix(r.Script, "#!") {
			return invalidInput(`script must start with an interpreter line such as "#!/bin/bash"`)
		}
		if strings.ContainsRune(r.Script, 0) || !utf8.ValidString(r.Script) {
			return invalidInput("script must be valid UTF-8 text without NUL bytes")
		}
	}
	if r.ScriptPath != "" {
		if err := checkPath("script_path", r.ScriptPath, true); err != nil {
			return err
		}
	}
	if r.JobName != "" {
		if utf8.RuneCountInString(r.JobName) > MaxJobNameLength {
			return invalidInput("job name is too long: at most %d characters", MaxJobNameLength)
		}
		if err := checkPrintable("job name", r.JobName); err != nil {
			return err
		}
	}
	if r.Partition != "" {
		if err := ValidatePartition(r.Partition); err != nil {
			return err
		}
	}
	if r.Nodes < 0 || r.Nodes > MaxNodeCount {
		return invalidInput("nodes must be between 1 and %d", MaxNodeCount)
	}
	if r.NTasks < 0 || r.NTasks > MaxTaskCount {
		return invalidInput("ntasks must be between 1 and %d", MaxTaskCount)
	}
	if r.TimeLimit != "" && !timeLimitRE.MatchString(strings.ToUpper(r.TimeLimit)) {
		return invalidInput("invalid time limit %q: use minutes, MM:SS, HH:MM:SS, D-HH, D-HH:MM, D-HH:MM:SS or UNLIMITED", clip(r.TimeLimit))
	}
	if r.WorkDir != "" {
		if err := checkPath("working_directory", r.WorkDir, true); err != nil {
			return err
		}
	}
	if r.Output != "" {
		if err := checkPath("output", r.Output, false); err != nil {
			return err
		}
	}
	return nil
}

// checkPath validates a file system path argument. Relative paths (allowed
// only when mustBeAbs is false) are resolved by sbatch against the job's
// working directory.
func checkPath(what, p string, mustBeAbs bool) error {
	if len(p) > MaxPathLength {
		return invalidInput("%s is too long: at most %d bytes", what, MaxPathLength)
	}
	if err := checkPrintable(what, p); err != nil {
		return err
	}
	if strings.HasPrefix(p, "-") {
		return invalidInput("%s must not start with '-'", what)
	}
	if mustBeAbs && !filepath.IsAbs(p) {
		return invalidInput("%s must be an absolute path, got %q", what, clip(p))
	}
	return nil
}

// checkPrintable rejects invalid UTF-8 and control characters, including
// newlines, which could forge log lines or confuse Slurm's own parsers.
func checkPrintable(what, s string) error {
	if !utf8.ValidString(s) {
		return invalidInput("%s must be valid UTF-8", what)
	}
	for _, r := range s {
		if unicode.IsControl(r) {
			return invalidInput("%s must not contain control characters such as newlines", what)
		}
	}
	return nil
}

// clip shortens a rejected value for inclusion in an error message.
func clip(s string) string {
	const n = 80
	s = strings.ToValidUTF8(s, "?")
	if len(s) > n {
		return truncateUTF8(s, n) + "..."
	}
	return s
}
