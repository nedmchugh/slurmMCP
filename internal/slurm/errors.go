// This Source Code Form is subject to the terms of the Mozilla Public
// License, v. 2.0. If a copy of the MPL was not distributed with this
// file, You can obtain one at https://mozilla.org/MPL/2.0/.

package slurm

import (
	"errors"
	"fmt"
	"strings"
	"unicode/utf8"
)

// Kind classifies an Error so callers can react without parsing messages.
type Kind int

// Error kinds.
const (
	// KindCommandFailed is a non-zero exit that matched no known pattern.
	KindCommandFailed Kind = iota
	// KindInvalidInput means a value was rejected before running anything.
	KindInvalidInput
	// KindCommandNotFound means the Slurm binary is not installed.
	KindCommandNotFound
	// KindTimeout means the command exceeded its timeout and was killed.
	KindTimeout
	// KindUnreachable means the command could not contact slurmctld.
	KindUnreachable
	// KindAccountingUnavailable means sacct could not use slurmdbd, or
	// accounting storage is not configured.
	KindAccountingUnavailable
	// KindNotFound means the job or node does not exist.
	KindNotFound
	// KindPermissionDenied means Slurm refused the operation for this user.
	KindPermissionDenied
	// KindInvalidRequest means Slurm rejected a value (for example an
	// unknown partition) that passed local validation.
	KindInvalidRequest
	// KindParse means the command's output could not be understood.
	KindParse
	// KindJSONUnsupported means this Slurm build lacks --json support.
	KindJSONUnsupported
)

var kindNames = map[Kind]string{
	KindCommandFailed:         "command_failed",
	KindInvalidInput:          "invalid_input",
	KindCommandNotFound:       "command_not_found",
	KindTimeout:               "timeout",
	KindUnreachable:           "cluster_unreachable",
	KindAccountingUnavailable: "accounting_unavailable",
	KindNotFound:              "not_found",
	KindPermissionDenied:      "permission_denied",
	KindInvalidRequest:        "invalid_request",
	KindParse:                 "parse_error",
	KindJSONUnsupported:       "json_unsupported",
}

// String returns a stable snake_case name for the kind.
func (k Kind) String() string {
	if s, ok := kindNames[k]; ok {
		return s
	}
	return fmt.Sprintf("kind(%d)", int(k))
}

// Limits on the diagnostic excerpts kept in errors, so a huge or binary
// output cannot flood the client.
const (
	maxStderrExcerpt = 600
	maxOutputExcerpt = 400
	stderrTailLines  = 4
)

// Error is the error type returned by the Slurm client for every failure.
type Error struct {
	Kind Kind
	// Command is the Slurm command involved, for example "squeue".
	Command string
	// Args are the command's arguments, for diagnosis.
	Args []string
	// ExitCode is the command's exit status, or -1 if it did not exit.
	ExitCode int
	// Stderr is a trimmed excerpt of the command's standard error.
	Stderr string
	// Mode is the parsing mode in use ("json" or "text") for parse errors.
	Mode string
	// Output is a size-limited excerpt of unparseable output.
	Output string
	// Msg is a human-readable description of the failure.
	Msg string
	// Err is the underlying error, if any.
	Err error
}

// Error implements error. The message is meant to be shown to the model
// as-is, so it says what failed and, where possible, what to do.
func (e *Error) Error() string {
	var b strings.Builder
	b.WriteString(e.Msg)
	if e.Err != nil {
		if e.Msg != "" {
			b.WriteString(": ")
		}
		b.WriteString(e.Err.Error())
	}
	if e.Stderr != "" {
		fmt.Fprintf(&b, " (stderr: %s)", e.Stderr)
	}
	if e.Output != "" {
		fmt.Fprintf(&b, " (output begins: %q)", e.Output)
	}
	return b.String()
}

// Unwrap returns the underlying error.
func (e *Error) Unwrap() error { return e.Err }

// Is reports whether target is an *Error of the same Kind, so that
// errors.Is(err, &Error{Kind: KindNotFound}) works.
func (e *Error) Is(target error) bool {
	var t *Error
	if errors.As(target, &t) {
		return t.Kind == e.Kind && t.Command == "" && t.Msg == ""
	}
	return false
}

// KindOf returns the Kind of err, or KindCommandFailed if err is not an
// *Error.
func KindOf(err error) Kind {
	var e *Error
	if errors.As(err, &e) {
		return e.Kind
	}
	return KindCommandFailed
}

// IsKind reports whether err is an *Error of kind k.
func IsKind(err error, k Kind) bool {
	var e *Error
	return errors.As(err, &e) && e.Kind == k
}

func invalidInput(format string, args ...any) *Error {
	return &Error{Kind: KindInvalidInput, ExitCode: -1, Msg: fmt.Sprintf(format, args...)}
}

// stderr patterns, matched case-insensitively against the whole stderr.
var (
	unreachablePatterns = []string{
		"unable to contact slurm controller",
		"socket timed out on send/recv",
		"communication connection failure",
		"zero bytes were transmitted or received",
		"unable to establish controller machine",
		"unable to establish control machine",
		"connection refused",
		"getaddrinfo() failed",
		"unable to resolve",
		// Seen from 23.11 clients when slurmctld accepts the connection but
		// never answers (a hung or paused controller).
		"unexpected message received",
		"slurm_get_port: address family",
		"error connecting, bad data",
		"no route to host",
	}
	accountingPatterns = []string{
		"slurmdbd",
		"persistinit",
		"persist_conn",
		"dbd_get_jobs_cond",
		"problem talking to the database",
		"unable to contact slurmdbd",
	}
	accountingDisabledPatterns = []string{
		"accounting storage is disabled",
		"slurm accounting storage is disabled",
		"accounting_storage/none",
	}
	jobNotFoundPatterns  = []string{"invalid job id specified", "invalid job id"}
	nodeNotFoundPatterns = []string{"invalid node name specified", "node not found", "no nodes to dump"}
	permissionPatterns   = []string{
		"access/permission denied",
		"permission denied",
		"access denied",
		"invalid user id",
		"user not authorized",
		"only root",
		"not authorized",
	}
	invalidRequestPatterns = []string{
		"invalid partition name specified",
		"invalid user:",
		"invalid node state transition",
		"invalid node state specified",
		"invalid partition specified",
		"invalid account",
		"requested time limit is invalid",
		"invalid time limit",
		"node count specification invalid",
		"requested node configuration is not available",
		"batch script contains dos line breaks",
		"invalid job name",
		"unable to open file",
	}
	jsonUnsupportedPatterns = []string{
		"unrecognized option '--json'",
		"unrecognized option `--json'",
		"invalid option -- json",
		"--json is not supported",
		"serializer/json",
		"data_parser plugin",
		"unable to find plugin: serializer",
		"no serializer",
	}
)

func containsAny(haystack string, needles []string) bool {
	for _, n := range needles {
		if strings.Contains(haystack, n) {
			return true
		}
	}
	return false
}

// classify maps a failed command's stderr to an Error Kind.
func classify(command, stderr string) Kind {
	s := strings.ToLower(stderr)
	switch {
	case containsAny(s, jsonUnsupportedPatterns):
		return KindJSONUnsupported
	case command == cmdSacct && (containsAny(s, accountingDisabledPatterns) ||
		containsAny(s, accountingPatterns) || containsAny(s, unreachablePatterns)):
		// For sacct, connection problems are slurmdbd problems: sacct talks
		// to slurmdbd, not slurmctld.
		return KindAccountingUnavailable
	case containsAny(s, unreachablePatterns):
		return KindUnreachable
	case containsAny(s, jobNotFoundPatterns), containsAny(s, nodeNotFoundPatterns):
		return KindNotFound
	case containsAny(s, permissionPatterns):
		return KindPermissionDenied
	case containsAny(s, invalidRequestPatterns):
		return KindInvalidRequest
	}
	return KindCommandFailed
}

// commandError builds the Error for a command that exited non-zero (or
// reported errors in its JSON output).
func commandError(command string, args []string, res Result, op string) *Error {
	kind := classify(command, string(res.Stderr))
	e := &Error{
		Kind:     kind,
		Command:  command,
		Args:     args,
		ExitCode: res.ExitCode,
		Stderr:   stderrExcerpt(res.Stderr),
	}
	switch kind {
	case KindUnreachable:
		e.Msg = fmt.Sprintf("cluster unreachable: %s could not contact slurmctld while trying to %s", command, op)
	case KindAccountingUnavailable:
		if containsAny(strings.ToLower(string(res.Stderr)), accountingDisabledPatterns) {
			e.Msg = "accounting storage is disabled on this cluster; finished-job history is unavailable"
		} else {
			e.Msg = "accounting unavailable: sacct could not contact slurmdbd; finished-job history is unavailable"
		}
	case KindNotFound:
		e.Msg = fmt.Sprintf("%s failed to %s: not found", command, op)
	case KindPermissionDenied:
		e.Msg = fmt.Sprintf("permission denied: Slurm refused to let this user %s", op)
	case KindInvalidRequest:
		e.Msg = fmt.Sprintf("Slurm rejected the request to %s", op)
	case KindJSONUnsupported:
		e.Msg = fmt.Sprintf("%s does not support --json on this installation", command)
	default:
		e.Msg = fmt.Sprintf("%s failed to %s (exit code %d)", command, op, res.ExitCode)
	}
	return e
}

// parseError builds the Error for output that could not be parsed.
func parseError(command string, args []string, mode string, output []byte, err error) *Error {
	return &Error{
		Kind:     KindParse,
		Command:  command,
		Args:     args,
		Mode:     mode,
		Output:   excerpt(output, maxOutputExcerpt),
		Msg:      fmt.Sprintf("could not parse %s output (%s mode)", command, mode),
		Err:      err,
		ExitCode: 0,
	}
}

// stderrExcerpt keeps the last few non-empty lines of stderr, which is where
// Slurm puts the final error after any retry noise, limited in size.
func stderrExcerpt(stderr []byte) string {
	lines := strings.Split(strings.TrimSpace(string(stderr)), "\n")
	var kept []string
	for i := len(lines) - 1; i >= 0 && len(kept) < stderrTailLines; i-- {
		if l := strings.TrimSpace(lines[i]); l != "" {
			kept = append(kept, l)
		}
	}
	for i, j := 0, len(kept)-1; i < j; i, j = i+1, j-1 {
		kept[i], kept[j] = kept[j], kept[i]
	}
	s := strings.Join(kept, " | ")
	if len(s) > maxStderrExcerpt {
		s = "..." + truncateUTF8(s[len(s)-maxStderrExcerpt:], maxStderrExcerpt)
	}
	return sanitizeText(s)
}

// excerpt returns at most n bytes from the start of b, as valid UTF-8.
func excerpt(b []byte, n int) string {
	s := string(b)
	if len(s) > n {
		s = truncateUTF8(s, n) + "..."
	}
	return sanitizeText(s)
}

func truncateUTF8(s string, n int) string {
	if len(s) <= n {
		return strings.ToValidUTF8(s, "?")
	}
	s = s[:n]
	for s != "" && !utf8.ValidString(s) {
		s = s[:len(s)-1]
	}
	return s
}

// sanitizeText replaces invalid UTF-8 and control characters (other than
// tab) so excerpts are safe to embed in messages.
func sanitizeText(s string) string {
	s = strings.ToValidUTF8(s, "?")
	return strings.Map(func(r rune) rune {
		if r == '\t' {
			return ' '
		}
		if r < 0x20 || r == 0x7f {
			return '?'
		}
		return r
	}, s)
}
