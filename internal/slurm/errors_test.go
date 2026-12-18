// This Source Code Form is subject to the terms of the Mozilla Public
// License, v. 2.0. If a copy of the MPL was not distributed with this
// file, You can obtain one at https://mozilla.org/MPL/2.0/.

package slurm

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestClassifyRecordedStderr checks error mapping against stderr recorded
// from real Slurm releases (testdata/slurm-*/err-*.err).
func TestClassifyRecordedStderr(t *testing.T) {
	cases := []struct {
		fixture string
		command string
		want    Kind
	}{
		{"err-squeue-badjob", cmdSqueue, KindNotFound},
		{"err-squeue-badjob-json", cmdSqueue, KindNotFound},
		{"err-sbatch-badpart", cmdSbatch, KindInvalidRequest},
		{"err-drain-perm", cmdScontrol, KindPermissionDenied},
		{"err-update-badnode", cmdScontrol, KindNotFound},
		{"err-sacct-dbd-down", cmdSacct, KindAccountingUnavailable},
		{"err-sacct-dbd-down-json", cmdSacct, KindAccountingUnavailable},
		{"err-ctld-hung-squeue", cmdSqueue, KindUnreachable},
		{"err-ctld-hung-squeue-json", cmdSqueue, KindUnreachable},
		{"err-ctld-hung-sinfo", cmdSinfo, KindUnreachable},
		{"err-ctld-hung-scontrol-json", cmdScontrol, KindUnreachable},
		{"err-ctld-down-squeue", cmdSqueue, KindUnreachable},
		{"err-ctld-down-squeue-json", cmdSqueue, KindUnreachable},
		{"err-ctld-down-sinfo", cmdSinfo, KindUnreachable},
		{"err-ctld-down-ping", cmdScontrol, KindUnreachable},
		{"err-ctld-down-scontrol-json", cmdScontrol, KindUnreachable},
		{"nodes-json", cmdScontrol, KindJSONUnsupported}, // only fails where scontrol lacks --json
	}
	for _, dir := range fixtureDirs(t) {
		for _, tc := range cases {
			stderr, err := os.ReadFile(filepath.Join(dir, tc.fixture+".err"))
			if err != nil {
				continue // not every release produces every failure
			}
			name := filepath.Base(dir) + "/" + tc.fixture
			want := tc.want
			if strings.Contains(string(stderr), "unrecognized option '--json'") {
				// Releases whose scontrol lacks --json fail with that first.
				want = KindJSONUnsupported
			}
			t.Run(name, func(t *testing.T) {
				if got := classify(tc.command, string(stderr)); got != want {
					t.Errorf("classify = %v, want %v\nstderr: %s", got, want, stderr)
				}
			})
		}
	}
}

func TestClassifyPatterns(t *testing.T) {
	tests := []struct {
		command, stderr string
		want            Kind
	}{
		{cmdSqueue, "squeue: unrecognized option '--json'", KindJSONUnsupported},
		{cmdSqueue, "slurm_load_jobs error: Unable to contact slurm controller (connect failure)", KindUnreachable},
		{cmdSqueue, "Connection refused", KindUnreachable},
		{cmdSacct, "sacct: error: Problem talking to the database: Connection refused", KindAccountingUnavailable},
		{cmdSacct, "sacct: error: Slurm accounting storage is disabled", KindAccountingUnavailable},
		{cmdSacct, "Connection refused", KindAccountingUnavailable},
		{cmdScancel, "scancel: error: Kill job error on job id 1: Access/permission denied", KindPermissionDenied},
		{cmdScontrol, "slurm_update error: Invalid node name specified", KindNotFound},
		{cmdScontrol, "slurm_update error: Invalid node state specified", KindInvalidRequest},
		{cmdSqueue, "squeue: error: Invalid user: nobodyhere", KindInvalidRequest},
		{cmdSbatch, "sbatch: error: Batch job submission failed: Requested time limit is invalid (missing or exceeds some limit)", KindInvalidRequest},
		{cmdSbatch, "something unexpected", KindCommandFailed},
		{cmdSbatch, "", KindCommandFailed},
	}
	for _, tt := range tests {
		if got := classify(tt.command, tt.stderr); got != tt.want {
			t.Errorf("classify(%s, %q) = %v, want %v", tt.command, tt.stderr, got, tt.want)
		}
	}
}

func TestCommandErrorMessages(t *testing.T) {
	tests := []struct {
		command, stderr string
		wantKind        Kind
		wantMsg         string
	}{
		{cmdSqueue, "slurm_load_jobs error: Socket timed out on send/recv operation", KindUnreachable, "cluster unreachable: squeue could not contact slurmctld while trying to list jobs"},
		{cmdSacct, "sacct: error: Slurm accounting storage is disabled", KindAccountingUnavailable, "accounting storage is disabled"},
		{cmdSacct, "sacct: error: DBD_GET_JOBS_COND failure: Unspecified error", KindAccountingUnavailable, "sacct could not contact slurmdbd"},
		{cmdSqueue, "slurm_load_jobs error: Invalid job id specified", KindNotFound, "not found"},
		{cmdScontrol, "slurm_update error: Invalid user id", KindPermissionDenied, "permission denied"},
		{cmdSbatch, "sbatch: error: invalid partition specified: x", KindInvalidRequest, "Slurm rejected the request"},
		{cmdScontrol, "scontrol: unrecognized option '--json'", KindJSONUnsupported, "does not support --json"},
		{cmdSqueue, "boom", KindCommandFailed, "squeue failed to list jobs (exit code 1)"},
	}
	for _, tt := range tests {
		e := commandError(tt.command, []string{"-x"}, Result{Stderr: []byte(tt.stderr), ExitCode: 1}, "list jobs")
		if e.Kind != tt.wantKind || !strings.Contains(e.Error(), tt.wantMsg) {
			t.Errorf("%s %q: got %v %q", tt.command, tt.stderr, e.Kind, e.Error())
		}
		if !strings.Contains(e.Error(), "stderr:") {
			t.Errorf("message lacks stderr excerpt: %q", e.Error())
		}
	}
}

func TestErrorIsAndKind(t *testing.T) {
	inner := errors.New("inner")
	e := &Error{Kind: KindNotFound, Msg: "job 1 not found", Err: inner}
	wrapped := fmt.Errorf("context: %w", e)
	if !errors.Is(wrapped, &Error{Kind: KindNotFound}) {
		t.Error("errors.Is by kind failed")
	}
	if errors.Is(wrapped, &Error{Kind: KindTimeout}) {
		t.Error("errors.Is matched the wrong kind")
	}
	if !errors.Is(wrapped, inner) {
		t.Error("Unwrap chain broken")
	}
	if KindOf(wrapped) != KindNotFound || !IsKind(wrapped, KindNotFound) {
		t.Error("KindOf/IsKind failed")
	}
	if KindOf(inner) != KindCommandFailed || IsKind(inner, KindNotFound) {
		t.Error("KindOf on a plain error")
	}
	if e.Error() != "job 1 not found: inner" {
		t.Errorf("Error() = %q", e.Error())
	}
	if (&Error{Err: inner}).Error() != "inner" {
		t.Error("Error() without Msg")
	}
	for k := KindCommandFailed; k <= KindJSONUnsupported; k++ {
		if strings.HasPrefix(k.String(), "kind(") {
			t.Errorf("kind %d has no name", k)
		}
	}
	if Kind(99).String() != "kind(99)" {
		t.Error("unknown kind name")
	}
}

func TestParseErrorExcerpt(t *testing.T) {
	out := []byte(strings.Repeat("garbage\x01", 200))
	e := parseError(cmdSqueue, []string{"--json"}, ModeJSON, out, errors.New("invalid JSON"))
	if e.Kind != KindParse || e.Mode != ModeJSON || e.Command != cmdSqueue {
		t.Errorf("got %+v", e)
	}
	if len(e.Output) > maxOutputExcerpt+10 || strings.ContainsRune(e.Output, 1) {
		t.Errorf("excerpt not limited/sanitized: %q", e.Output)
	}
	if msg := e.Error(); !strings.Contains(msg, "could not parse squeue output (json mode)") || !strings.Contains(msg, "output begins") {
		t.Errorf("message %q", msg)
	}
}

func TestStderrExcerpt(t *testing.T) {
	stderr := []byte("retry 1\n\nretry 2\nretry 3\nretry 4\nfinal: Unable to contact slurm controller\n")
	got := stderrExcerpt(stderr)
	if got != "retry 2 | retry 3 | retry 4 | final: Unable to contact slurm controller" {
		t.Errorf("got %q", got)
	}
	long := []byte(strings.Repeat("é", 1000))
	if got := stderrExcerpt(long); len(got) > maxStderrExcerpt+5 || !strings.HasPrefix(got, "...") {
		t.Errorf("long excerpt %d bytes: %q", len(got), got[:20])
	}
	if got := stderrExcerpt([]byte("bad\xffbyte\ttab")); got != "bad?byte tab" {
		t.Errorf("got %q", got)
	}
}

// fixtureDirs returns every testdata/slurm-* directory.
func fixtureDirs(t testing.TB) []string {
	t.Helper()
	dirs, err := filepath.Glob(filepath.Join("..", "..", "testdata", "slurm-*"))
	if err != nil || len(dirs) == 0 {
		t.Fatalf("no fixture directories found: %v", err)
	}
	return dirs
}
