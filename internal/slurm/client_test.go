// This Source Code Form is subject to the terms of the Mozilla Public
// License, v. 2.0. If a copy of the MPL was not distributed with this
// file, You can obtain one at https://mozilla.org/MPL/2.0/.

package slurm

import (
	"bytes"
	"context"
	"errors"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"testing/fstest"
	"time"
)

// fakeExec is an Executor that answers from rules and records every call.
type fakeExec struct {
	mu    sync.Mutex
	calls []Command
	rules []rule
}

type rule struct {
	match func(Command) bool
	res   Result
	err   error
}

func (f *fakeExec) Run(_ context.Context, cmd Command) (Result, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, cmd)
	for _, r := range f.rules {
		if r.match(cmd) {
			return r.res, r.err
		}
	}
	return Result{ExitCode: 1, Stderr: []byte("fakeExec: no rule for " + cmd.String())}, nil
}

// on adds a rule matching the command name and, if given, an argument
// prefix (each element of prefix must equal the corresponding argument, or
// be "*").
func (f *fakeExec) on(name string, prefix []string, res Result, err error) *fakeExec {
	f.rules = append(f.rules, rule{
		match: func(c Command) bool {
			if c.Name != name || len(c.Args) < len(prefix) {
				return false
			}
			for i, p := range prefix {
				if p != "*" && c.Args[i] != p {
					return false
				}
			}
			return true
		},
		res: res, err: err,
	})
	return f
}

func (f *fakeExec) callsTo(name string) []Command {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []Command
	for _, c := range f.calls {
		if c.Name == name {
			out = append(out, c)
		}
	}
	return out
}

// fixture loads a recorded command result from testdata/slurm-<version>.
func fixture(t *testing.T, version, name string) Result {
	t.Helper()
	dir := filepath.Join("..", "..", "testdata", "slurm-"+version)
	out, err := os.ReadFile(filepath.Join(dir, name+".out"))
	if err != nil {
		t.Fatalf("fixture %s/%s: %v", version, name, err)
	}
	res := Result{Stdout: out}
	res.Stderr, _ = os.ReadFile(filepath.Join(dir, name+".err"))
	if rc, err := os.ReadFile(filepath.Join(dir, name+".rc")); err == nil {
		res.ExitCode, _ = strconv.Atoi(strings.TrimSpace(string(rc)))
	}
	return res
}

var allBinaries = map[string]string{
	"sinfo": "/usr/bin/sinfo", "squeue": "/usr/bin/squeue", "sacct": "/usr/bin/sacct",
	"scontrol": "/usr/bin/scontrol", "sbatch": "/usr/bin/sbatch", "scancel": "/usr/bin/scancel",
}

// fixedNow is shortly after the 24.11 fixtures were recorded.
var fixedNow = time.Date(2026, 12, 18, 3, 16, 0, 0, time.UTC)

func newTestClient(t *testing.T, fe *fakeExec, mode string, bins map[string]string) (*Client, *bytes.Buffer) {
	t.Helper()
	if bins == nil {
		bins = allBinaries
	}
	logs := &bytes.Buffer{}
	c := New(Options{
		Executor:  fe,
		Binaries:  NewBinaries(bins),
		Logger:    slog.New(slog.NewTextHandler(logs, &slog.HandlerOptions{Level: slog.LevelDebug})),
		ParseMode: mode,
		Now:       func() time.Time { return fixedNow },
		Location:  time.UTC,
		Stat: mapStat(fstest.MapFS{
			"home/u/job.sh": &fstest.MapFile{Data: []byte("#!/bin/sh\n")},
			"home/u/dir":    &fstest.MapFile{Mode: fs.ModeDir},
		}),
	})
	return c, logs
}

// mapStat adapts an fstest.MapFS (whose paths have no leading slash) to
// the absolute paths the client checks.
func mapStat(m fstest.MapFS) func(string) (fs.FileInfo, error) {
	return func(p string) (fs.FileInfo, error) { return m.Stat(strings.TrimPrefix(p, "/")) }
}

func TestDetect(t *testing.T) {
	tests := []struct {
		name, mode, versionOut string
		versionErr             bool
		wantMode               string
		wantReason             string
	}{
		{"new release", "", "slurm 24.11.5\n", false, ModeJSON, "supports --json"},
		{"old release", "", "slurm 20.11.9\n", false, ModeText, "predates complete JSON"},
		{"22.05 uses text", "", "slurm-wlm 22.05.8\n", false, ModeText, "predates complete JSON"},
		{"23.02 uses json", "", "slurm 23.02.7\n", false, ModeJSON, "supports --json"},
		{"version fails", "", "", true, ModeJSON, "version unknown"},
		{"forced text", ModeText, "slurm 24.11.5\n", false, ModeText, "set by configuration"},
		{"forced json", ModeJSON, "slurm 20.11.9\n", false, ModeJSON, "set by configuration"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			fe := &fakeExec{}
			if tt.versionErr {
				fe.on("sinfo", []string{"--version"}, Result{ExitCode: 1, Stderr: []byte("boom")}, nil)
			} else {
				fe.on("sinfo", []string{"--version"}, Result{Stdout: []byte(tt.versionOut)}, nil)
			}
			c, _ := newTestClient(t, fe, tt.mode, nil)
			c.Detect(context.Background())
			mode, reason := c.Mode()
			if mode != tt.wantMode || !strings.Contains(reason, tt.wantReason) {
				t.Errorf("mode %s (%s), want %s (%s)", mode, reason, tt.wantMode, tt.wantReason)
			}
		})
	}
}

func TestDetectUsesScontrolWithoutSinfo(t *testing.T) {
	fe := (&fakeExec{}).on("scontrol", []string{"--version"}, Result{Stdout: []byte("slurm 23.11.4\n")}, nil)
	bins := map[string]string{"scontrol": "/usr/bin/scontrol"}
	c, _ := newTestClient(t, fe, "", bins)
	c.Detect(context.Background())
	if h := c.Health(context.Background()); h.SlurmVersion != "23.11.4" {
		t.Errorf("version %q", h.SlurmVersion)
	}
}

func TestListNodes(t *testing.T) {
	for _, mode := range []string{ModeJSON, ModeText} {
		t.Run(mode, func(t *testing.T) {
			fe := (&fakeExec{}).
				on("scontrol", []string{"--json", "show", "nodes"}, fixture(t, "24.11", "nodes-json"), nil).
				on("sinfo", []string{"-N", "-h"}, fixture(t, "24.11", "nodes-text"), nil)
			c, _ := newTestClient(t, fe, mode, nil)
			ctx := context.Background()

			all, err := c.ListNodes(ctx, NodeFilter{})
			if err != nil || len(all) != 2 {
				t.Fatalf("all: %v %+v", err, all)
			}
			draining, err := c.ListNodes(ctx, NodeFilter{State: "draining"})
			if err != nil || len(draining) != 1 || draining[0].Name != "c1" {
				t.Errorf("draining: %v %+v", err, draining)
			}
			down, err := c.ListNodes(ctx, NodeFilter{State: "DOWN", Partition: "long"})
			if err != nil || len(down) != 1 || down[0].Name != "c2" {
				t.Errorf("down in long: %v %+v", err, down)
			}
			none, err := c.ListNodes(ctx, NodeFilter{Partition: "gpu"})
			if err != nil || len(none) != 0 {
				t.Errorf("gpu: %v %+v", err, none)
			}
			if mode == ModeText {
				last := fe.callsTo("sinfo")[len(fe.callsTo("sinfo"))-1]
				if !slices.Contains(last.Args, "--partition=gpu") {
					t.Errorf("partition filter not passed to sinfo: %s", last)
				}
			}
		})
	}
}

func TestListNodesValidation(t *testing.T) {
	fe := &fakeExec{}
	c, _ := newTestClient(t, fe, "", nil)
	for _, f := range []NodeFilter{{Partition: "a;b"}, {State: "sleepy"}} {
		if _, err := c.ListNodes(context.Background(), f); !IsKind(err, KindInvalidInput) {
			t.Errorf("%+v: got %v", f, err)
		}
	}
	if len(fe.calls) != 0 {
		t.Errorf("commands ran despite invalid input: %v", fe.calls)
	}
}

func TestJSONUnsupportedFallsBackPerCommand(t *testing.T) {
	fe := (&fakeExec{}).
		on("scontrol", []string{"--json"}, fixture(t, "21.08", "nodes-json"), nil).
		on("sinfo", []string{"-N", "-h"}, fixture(t, "21.08", "nodes-text"), nil).
		on("squeue", []string{"--json"}, fixture(t, "24.11", "jobs-json"), nil).
		on("scontrol", []string{"ping"}, fixture(t, "24.11", "ping"), nil).
		on("sacct", nil, Result{}, nil)
	c, logs := newTestClient(t, fe, "", nil)
	ctx := context.Background()

	nodes, err := c.ListNodes(ctx, NodeFilter{})
	if err != nil || len(nodes) != 2 {
		t.Fatalf("ListNodes: %v %+v", err, nodes)
	}
	if _, err := c.ListNodes(ctx, NodeFilter{}); err != nil {
		t.Fatal(err)
	}
	if n := len(fe.callsTo("scontrol")); n != 1 {
		t.Errorf("scontrol --json tried %d times; should be remembered as unsupported", n)
	}
	if _, err := c.ListJobs(ctx, JobFilter{}); err != nil {
		t.Fatal(err)
	}
	if got := fe.callsTo("squeue")[0].Args[0]; got != "--json" {
		t.Errorf("squeue should stay in JSON mode, ran with %q", got)
	}
	h := c.Health(ctx)
	if h.ParseMode != ModeJSON || len(h.TextFallbacks) != 1 || !strings.HasPrefix(h.TextFallbacks[0], "scontrol: no --json support") {
		t.Errorf("health: mode %s fallbacks %q", h.ParseMode, h.TextFallbacks)
	}
	if !strings.Contains(logs.String(), "command lacks JSON output") {
		t.Error("fallback not logged")
	}
}

func TestForcedJSONDoesNotFallBack(t *testing.T) {
	fe := (&fakeExec{}).on("scontrol", []string{"--json"}, fixture(t, "21.08", "nodes-json"), nil)
	c, _ := newTestClient(t, fe, ModeJSON, nil)
	if _, err := c.ListNodes(context.Background(), NodeFilter{}); !IsKind(err, KindJSONUnsupported) {
		t.Errorf("got %v", err)
	}
}

func TestGetNode(t *testing.T) {
	ctx := context.Background()
	t.Run("json found", func(t *testing.T) {
		fe := (&fakeExec{}).on("scontrol", []string{"--json", "show", "node", "c1"}, fixture(t, "24.11", "node-c1-json"), nil)
		c, _ := newTestClient(t, fe, ModeJSON, nil)
		n, err := c.GetNode(ctx, "c1")
		if err != nil || n.Name != "c1" || n.SlurmdVersion != "24.11.5" {
			t.Errorf("%v %+v", err, n)
		}
	})
	t.Run("json not found", func(t *testing.T) {
		fe := (&fakeExec{}).on("scontrol", []string{"--json"}, fixture(t, "24.11", "err-scontrol-badnode"), nil)
		c, _ := newTestClient(t, fe, ModeJSON, nil)
		_, err := c.GetNode(ctx, "nosuch")
		if !IsKind(err, KindNotFound) || !strings.Contains(err.Error(), `node "nosuch" not found`) {
			t.Errorf("got %v", err)
		}
	})
	t.Run("text not found", func(t *testing.T) {
		fe := (&fakeExec{}).on("sinfo", nil, fixture(t, "24.11", "err-sinfo-badnode"), nil)
		c, _ := newTestClient(t, fe, ModeText, nil)
		if _, err := c.GetNode(ctx, "nosuch"); !IsKind(err, KindNotFound) {
			t.Errorf("got %v", err)
		}
	})
	t.Run("unreachable", func(t *testing.T) {
		fe := (&fakeExec{}).on("scontrol", nil, fixture(t, "24.11", "err-ctld-hung-scontrol-json"), nil)
		c, _ := newTestClient(t, fe, ModeJSON, nil)
		_, err := c.GetNode(ctx, "c1")
		if !IsKind(err, KindUnreachable) || !strings.Contains(err.Error(), "cluster unreachable") ||
			!strings.Contains(err.Error(), "Socket timed out") {
			t.Errorf("got %v", err)
		}
	})
	t.Run("invalid name", func(t *testing.T) {
		fe := &fakeExec{}
		c, _ := newTestClient(t, fe, ModeJSON, nil)
		if _, err := c.GetNode(ctx, "c1; reboot"); !IsKind(err, KindInvalidInput) || len(fe.calls) != 0 {
			t.Errorf("got %v, calls %v", err, fe.calls)
		}
	})
}

func TestListJobs(t *testing.T) {
	ctx := context.Background()
	for _, mode := range []string{ModeJSON, ModeText} {
		t.Run(mode, func(t *testing.T) {
			fe := (&fakeExec{}).
				on("squeue", []string{"--json"}, fixture(t, "24.11", "jobs-json"), nil).
				on("squeue", []string{"-h"}, fixture(t, "24.11", "jobs-text"), nil).
				on("sacct", []string{"--json"}, fixture(t, "24.11", "sacct-json"), nil).
				on("sacct", []string{"-n"}, fixture(t, "24.11", "sacct-text"), nil)
			c, _ := newTestClient(t, fe, mode, nil)

			list, err := c.ListJobs(ctx, JobFilter{})
			if err != nil || len(list.Jobs) != 7 || len(list.Warnings) != 0 {
				t.Fatalf("active: %v %d jobs %q", err, len(list.Jobs), list.Warnings)
			}
			running, err := c.ListJobs(ctx, JobFilter{State: "running", Partition: "debug", User: "testuser"})
			if err != nil || len(running.Jobs) != 4 {
				t.Errorf("running: %v %d", err, len(running.Jobs))
			}
			withDone, err := c.ListJobs(ctx, JobFilter{IncludeFinished: true, Since: 2 * time.Hour})
			if err != nil || len(withDone.Jobs) != 10 {
				t.Fatalf("with finished: %v %d", err, len(withDone.Jobs))
			}
			sources := map[string]int{}
			for _, j := range withDone.Jobs {
				sources[j.Source]++
			}
			if sources["squeue"] != 7 || sources["sacct"] != 3 {
				t.Errorf("sources %v", sources)
			}
			sacctCall := fe.callsTo("sacct")[0]
			if !slices.Contains(sacctCall.Args, "--starttime=2026-12-18T01:16:00") || !slices.Contains(sacctCall.Args, "--allusers") {
				t.Errorf("sacct args %q", sacctCall.Args)
			}
		})
	}
}

func TestListJobsDegradesWhenAccountingFails(t *testing.T) {
	ctx := context.Background()
	t.Run("slurmdbd down", func(t *testing.T) {
		fe := (&fakeExec{}).
			on("squeue", nil, fixture(t, "24.11", "jobs-json"), nil).
			on("sacct", nil, fixture(t, "24.11", "err-sacct-dbd-down-json"), nil)
		c, _ := newTestClient(t, fe, ModeJSON, nil)
		list, err := c.ListJobs(ctx, JobFilter{IncludeFinished: true})
		if err != nil || len(list.Jobs) != 7 || len(list.Warnings) != 1 ||
			!strings.Contains(list.Warnings[0], "finished-job history is unavailable") {
			t.Errorf("%v %d %q", err, len(list.Jobs), list.Warnings)
		}
	})
	// sacct before 23.02 exits 0 with slurmdbd down; every release must
	// still report the history as unavailable rather than empty.
	for _, v := range []string{"21.08", "22.05", "23.11", "24.11", "25.11", "26.05"} {
		t.Run("slurmdbd down, text, "+v, func(t *testing.T) {
			fe := (&fakeExec{}).
				on("squeue", nil, fixture(t, "24.11", "jobs-text"), nil).
				on("sacct", nil, fixture(t, v, "err-sacct-dbd-down"), nil)
			c, _ := newTestClient(t, fe, ModeText, nil)
			list, err := c.ListJobs(ctx, JobFilter{IncludeFinished: true})
			if err != nil || len(list.Warnings) != 1 || !strings.Contains(list.Warnings[0], "accounting unavailable") {
				t.Errorf("%v %q", err, list.Warnings)
			}
			if h := c.Health(ctx); h.Accounting.Status != StatusDown {
				t.Errorf("accounting %+v", h.Accounting)
			}
		})
	}
	t.Run("sacct missing", func(t *testing.T) {
		fe := (&fakeExec{}).on("squeue", nil, fixture(t, "24.11", "jobs-json"), nil)
		bins := map[string]string{"squeue": "/usr/bin/squeue"}
		c, _ := newTestClient(t, fe, ModeJSON, bins)
		list, err := c.ListJobs(ctx, JobFilter{IncludeFinished: true})
		if err != nil || len(list.Warnings) != 1 || !strings.Contains(list.Warnings[0], "sacct not found on PATH") {
			t.Errorf("%v %q", err, list.Warnings)
		}
	})
	t.Run("squeue failure is an error", func(t *testing.T) {
		fe := (&fakeExec{}).on("squeue", nil, fixture(t, "24.11", "err-ctld-down-squeue-json"), nil)
		c, _ := newTestClient(t, fe, ModeJSON, nil)
		if _, err := c.ListJobs(ctx, JobFilter{}); !IsKind(err, KindUnreachable) {
			t.Errorf("got %v", err)
		}
	})
}

func TestListJobsValidation(t *testing.T) {
	fe := &fakeExec{}
	c, _ := newTestClient(t, fe, "", nil)
	for _, f := range []JobFilter{{User: "--all"}, {Partition: "x y"}, {State: "DONE"}, {Since: -time.Hour}} {
		if _, err := c.ListJobs(context.Background(), f); !IsKind(err, KindInvalidInput) {
			t.Errorf("%+v: got %v", f, err)
		}
	}
	if len(fe.calls) != 0 {
		t.Errorf("commands ran: %v", fe.calls)
	}
}

func TestGetJob(t *testing.T) {
	ctx := context.Background()
	notFound := fixture(t, "24.11", "err-squeue-badjob")
	tests := []struct {
		name       string
		id         string
		squeue     Result
		sacct      Result
		wantErr    Kind
		wantIDs    []string
		wantSource string
		wantWarn   bool
	}{
		{"active", "4", fixture(t, "24.11", "job-running-json"), Result{}, -1, []string{"4"}, "squeue", false},
		{"array task", "5_2", fixture(t, "24.11", "job-arraytask-json"), Result{}, -1, []string{"5_2"}, "squeue", false},
		{"whole array", "5", fixture(t, "24.11", "jobs-json"), Result{}, -1, []string{"5_1", "5_2", "5_3"}, "squeue", false},
		{"finished", "2", notFound, fixture(t, "24.11", "sacct-job-json"), -1, []string{"2"}, "sacct", false},
		{"unknown", "999999", notFound, fixture(t, "24.11", "err-sacct-badjob"), KindNotFound, nil, "", false},
		{"unknown, accounting down", "999999", notFound, fixture(t, "24.11", "err-sacct-dbd-down"), KindNotFound, nil, "", false},
		{"controller down, accounting up", "2", fixture(t, "24.11", "err-ctld-down-squeue-json"), fixture(t, "24.11", "sacct-job-json"), -1, []string{"2"}, "sacct", true},
		{"controller and accounting down", "2", fixture(t, "24.11", "err-ctld-down-squeue-json"), fixture(t, "24.11", "err-sacct-dbd-down"), KindUnreachable, nil, "", false},
		{"squeue garbage", "4", Result{Stdout: []byte("<html>")}, Result{}, KindParse, nil, "", false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			fe := (&fakeExec{}).on("squeue", nil, tt.squeue, nil).on("sacct", nil, tt.sacct, nil)
			c, _ := newTestClient(t, fe, ModeJSON, nil)
			list, err := c.GetJob(ctx, tt.id)
			if tt.wantErr >= 0 {
				if !IsKind(err, tt.wantErr) {
					t.Fatalf("got %v, want kind %v", err, tt.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			var ids []string
			for _, j := range list.Jobs {
				ids = append(ids, j.JobID)
				if j.Source != tt.wantSource {
					t.Errorf("job %s source %s", j.JobID, j.Source)
				}
			}
			slices.Sort(ids)
			if !slices.Equal(ids, tt.wantIDs) {
				t.Errorf("ids %q, want %q", ids, tt.wantIDs)
			}
			if (len(list.Warnings) > 0) != tt.wantWarn {
				t.Errorf("warnings %q", list.Warnings)
			}
		})
	}
	c, _ := newTestClient(t, &fakeExec{}, "", nil)
	if _, err := c.GetJob(ctx, "1; scancel -u root"); !IsKind(err, KindInvalidInput) {
		t.Errorf("invalid id: %v", err)
	}
}

func TestHealth(t *testing.T) {
	ctx := context.Background()
	t.Run("all up", func(t *testing.T) {
		fe := (&fakeExec{}).
			on("sinfo", []string{"--version"}, fixture(t, "24.11", "version"), nil).
			on("scontrol", []string{"ping"}, fixture(t, "24.11", "ping"), nil).
			on("sacct", nil, fixture(t, "24.11", "sacct-health"), nil)
		c, _ := newTestClient(t, fe, "", nil)
		h := c.Health(ctx)
		if h.SlurmVersion != "24.11.5" || h.ParseMode != ModeJSON || h.Controller.Status != StatusUp ||
			h.Accounting.Status != StatusUp || len(h.MissingCommands) != 0 || len(h.Commands) != 6 || h.CheckedAt != fixedNow {
			t.Errorf("%+v", h)
		}
	})
	t.Run("controller down", func(t *testing.T) {
		fe := (&fakeExec{}).
			on("sinfo", []string{"--version"}, fixture(t, "24.11", "version"), nil).
			on("scontrol", []string{"ping"}, fixture(t, "24.11", "err-ctld-down-ping"), nil).
			on("sacct", nil, fixture(t, "24.11", "sacct-health"), nil)
		c, _ := newTestClient(t, fe, "", nil)
		h := c.Health(ctx)
		if h.Controller.Status != StatusDown || !strings.Contains(h.Controller.Detail, "is DOWN") || h.Accounting.Status != StatusUp {
			t.Errorf("%+v", h)
		}
	})
	t.Run("ping garbage and failures", func(t *testing.T) {
		for _, tc := range []struct {
			res  Result
			err  error
			want string
		}{
			{Result{Stdout: []byte("???")}, nil, StatusUnknown},
			{Result{ExitCode: 1, Stderr: []byte("Unable to contact slurm controller")}, nil, StatusDown},
			{Result{}, &Error{Kind: KindTimeout, Msg: "timed out"}, StatusDown},
		} {
			fe := (&fakeExec{}).
				on("sinfo", nil, fixture(t, "24.11", "version"), nil).
				on("scontrol", nil, tc.res, tc.err).
				on("sacct", nil, Result{}, nil)
			c, _ := newTestClient(t, fe, "", nil)
			if got := c.Health(ctx).Controller.Status; got != tc.want {
				t.Errorf("%+v: status %s, want %s", tc.res, got, tc.want)
			}
		}
	})
	t.Run("accounting down and disabled", func(t *testing.T) {
		for res, want := range map[*Result]string{
			ptr(fixture(t, "24.11", "err-sacct-dbd-down")):                                      StatusDown,
			{ExitCode: 1, Stderr: []byte("sacct: error: Slurm accounting storage is disabled")}: StatusDisabled,
		} {
			fe := (&fakeExec{}).
				on("sinfo", nil, fixture(t, "24.11", "version"), nil).
				on("scontrol", nil, fixture(t, "24.11", "ping"), nil).
				on("sacct", nil, *res, nil)
			c, _ := newTestClient(t, fe, "", nil)
			if got := c.Health(ctx).Accounting.Status; got != want {
				t.Errorf("accounting %s, want %s", got, want)
			}
		}
	})
	t.Run("missing binaries", func(t *testing.T) {
		fe := (&fakeExec{}).on("squeue", nil, Result{}, nil)
		c, _ := newTestClient(t, fe, "", map[string]string{"squeue": "/usr/bin/squeue"})
		h := c.Health(ctx)
		if !slices.Equal(h.MissingCommands, []string{"sinfo", "sacct", "scontrol", "sbatch", "scancel"}) ||
			h.Controller.Status != StatusUnknown || h.Accounting.Status != StatusUnknown || h.SlurmVersion != "" {
			t.Errorf("%+v", h)
		}
		if !strings.Contains(h.ParseModeReason, "version unknown") {
			t.Errorf("reason %q", h.ParseModeReason)
		}
	})
}

func ptr[T any](v T) *T { return &v }

func TestSubmitJob(t *testing.T) {
	ctx := context.Background()
	t.Run("script on stdin", func(t *testing.T) {
		fe := (&fakeExec{}).on("sbatch", nil, Result{Stdout: []byte("42\n"), Stderr: []byte("sbatch: warning: x\n")}, nil)
		c, logs := newTestClient(t, fe, "", nil)
		res, err := c.SubmitJob(ctx, SubmitRequest{Script: "#!/bin/sh\nhostname\n", JobName: "hn", Partition: "debug"})
		if err != nil || res.JobID != "42" || len(res.Warnings) != 1 {
			t.Fatalf("%v %+v", err, res)
		}
		call := fe.callsTo("sbatch")[0]
		if !slices.Equal(call.Args, []string{"--parsable", "--job-name=hn", "--partition=debug"}) || string(call.Stdin) != "#!/bin/sh\nhostname\n" {
			t.Errorf("call %s stdin %q", call, call.Stdin)
		}
		if !strings.Contains(logs.String(), "slurm action succeeded") || !strings.Contains(logs.String(), "job_id=42") {
			t.Errorf("action not logged: %s", logs)
		}
		if strings.Contains(logs.String(), "hostname") {
			t.Error("script contents logged")
		}
	})
	t.Run("federated cluster suffix", func(t *testing.T) {
		fe := (&fakeExec{}).on("sbatch", nil, Result{Stdout: []byte("43;cluster2\n")}, nil)
		c, _ := newTestClient(t, fe, "", nil)
		res, err := c.SubmitJob(ctx, SubmitRequest{ScriptPath: "/home/u/job.sh"})
		if err != nil || res.JobID != "43" || res.Cluster != "cluster2" {
			t.Errorf("%v %+v", err, res)
		}
		if args := fe.callsTo("sbatch")[0].Args; args[len(args)-1] != "/home/u/job.sh" {
			t.Errorf("args %q", args)
		}
	})
	t.Run("script path problems", func(t *testing.T) {
		fe := &fakeExec{}
		c, _ := newTestClient(t, fe, "", nil)
		for _, p := range []string{"/home/u/missing.sh", "/home/u/dir"} {
			if _, err := c.SubmitJob(ctx, SubmitRequest{ScriptPath: p}); !IsKind(err, KindInvalidInput) {
				t.Errorf("%s: got %v", p, err)
			}
		}
		if len(fe.calls) != 0 {
			t.Errorf("sbatch ran: %v", fe.calls)
		}
	})
	t.Run("sbatch rejects partition", func(t *testing.T) {
		fe := (&fakeExec{}).on("sbatch", nil, fixture(t, "24.11", "err-sbatch-badpart"), nil)
		c, logs := newTestClient(t, fe, "", nil)
		_, err := c.SubmitJob(ctx, SubmitRequest{Script: "#!/bin/sh\n", Partition: "nosuch"})
		if !IsKind(err, KindInvalidRequest) || !strings.Contains(err.Error(), "Invalid partition name") {
			t.Errorf("got %v", err)
		}
		if !strings.Contains(logs.String(), "slurm action failed") {
			t.Error("failure not logged")
		}
	})
	t.Run("unparseable output", func(t *testing.T) {
		fe := (&fakeExec{}).on("sbatch", nil, Result{Stdout: []byte("Submitted batch job 7\n")}, nil)
		c, _ := newTestClient(t, fe, "", nil)
		if _, err := c.SubmitJob(ctx, SubmitRequest{Script: "#!/bin/sh\n"}); !IsKind(err, KindParse) {
			t.Errorf("got %v", err)
		}
	})
	t.Run("sbatch missing", func(t *testing.T) {
		c, _ := newTestClient(t, &fakeExec{}, "", map[string]string{"squeue": "/x"})
		_, err := c.SubmitJob(ctx, SubmitRequest{Script: "#!/bin/sh\n"})
		if !IsKind(err, KindCommandNotFound) || err.Error() != "sbatch not found on PATH; job submission unavailable" {
			t.Errorf("got %v", err)
		}
	})
}

func TestCancelJob(t *testing.T) {
	ctx := context.Background()
	t.Run("running job", func(t *testing.T) {
		fe := (&fakeExec{}).
			on("squeue", nil, fixture(t, "24.11", "job-running-json"), nil).
			on("scancel", []string{"4"}, fixture(t, "24.11", "scancel-ok"), nil)
		c, logs := newTestClient(t, fe, ModeJSON, nil)
		res, err := c.CancelJob(ctx, "4")
		if err != nil || res.PreviousState != "RUNNING" || len(fe.callsTo("scancel")) != 1 {
			t.Fatalf("%v %+v", err, res)
		}
		if !strings.Contains(logs.String(), "action=cancel_job") {
			t.Error("not logged")
		}
	})
	t.Run("finished job", func(t *testing.T) {
		fe := (&fakeExec{}).
			on("squeue", nil, fixture(t, "24.11", "err-squeue-badjob"), nil).
			on("sacct", nil, fixture(t, "24.11", "sacct-job-json"), nil)
		c, _ := newTestClient(t, fe, ModeJSON, nil)
		_, err := c.CancelJob(ctx, "2")
		if !IsKind(err, KindInvalidRequest) || !strings.Contains(err.Error(), "already finished (state FAILED)") {
			t.Errorf("got %v", err)
		}
		if len(fe.callsTo("scancel")) != 0 {
			t.Error("scancel ran for a finished job")
		}
	})
	t.Run("unknown job", func(t *testing.T) {
		fe := (&fakeExec{}).
			on("squeue", nil, fixture(t, "24.11", "err-squeue-badjob"), nil).
			on("sacct", nil, fixture(t, "24.11", "err-sacct-badjob"), nil)
		c, _ := newTestClient(t, fe, ModeJSON, nil)
		if _, err := c.CancelJob(ctx, "999999"); !IsKind(err, KindNotFound) {
			t.Errorf("got %v", err)
		}
	})
	t.Run("permission denied", func(t *testing.T) {
		fe := (&fakeExec{}).
			on("squeue", nil, fixture(t, "24.11", "job-running-json"), nil).
			on("scancel", nil, Result{ExitCode: 1, Stderr: []byte("scancel: error: Kill job error on job id 4: Access/permission denied\n")}, nil)
		c, _ := newTestClient(t, fe, ModeJSON, nil)
		if _, err := c.CancelJob(ctx, "4"); !IsKind(err, KindPermissionDenied) {
			t.Errorf("got %v", err)
		}
	})
	t.Run("controller unreachable", func(t *testing.T) {
		fe := (&fakeExec{}).on("squeue", nil, fixture(t, "24.11", "err-ctld-hung-squeue"), nil)
		c, _ := newTestClient(t, fe, ModeText, nil)
		if _, err := c.CancelJob(ctx, "4"); !IsKind(err, KindUnreachable) {
			t.Errorf("got %v", err)
		}
	})
	t.Run("invalid id", func(t *testing.T) {
		fe := &fakeExec{}
		c, _ := newTestClient(t, fe, ModeJSON, nil)
		if _, err := c.CancelJob(ctx, "--signal=KILL"); !IsKind(err, KindInvalidInput) || len(fe.calls) != 0 {
			t.Errorf("got %v %v", err, fe.calls)
		}
	})
}

func TestDrainAndResume(t *testing.T) {
	ctx := context.Background()
	t.Run("drain", func(t *testing.T) {
		fe := (&fakeExec{}).
			on("scontrol", []string{"--json", "show", "node", "c1"}, fixture(t, "24.11", "node-c1-json"), nil).
			on("scontrol", []string{"update"}, Result{}, nil)
		c, logs := newTestClient(t, fe, ModeJSON, nil)
		res, err := c.DrainNode(ctx, "c1", "  disk | replace  ")
		if err != nil || res.Node.Name != "c1" || !strings.Contains(res.Message, "DRAIN") {
			t.Fatalf("%v %+v", err, res)
		}
		var update Command
		for _, call := range fe.callsTo("scontrol") {
			if call.Args[0] == "update" {
				update = call
			}
		}
		if !slices.Equal(update.Args, []string{"update", "NodeName=c1", "State=DRAIN", "Reason=disk | replace"}) {
			t.Errorf("update %s", update)
		}
		if !strings.Contains(logs.String(), "action=drain_node") {
			t.Error("not logged")
		}
	})
	t.Run("resume", func(t *testing.T) {
		fe := (&fakeExec{}).
			on("sinfo", nil, fixture(t, "24.11", "node-c1-text"), nil).
			on("scontrol", []string{"update", "NodeName=c1", "State=RESUME"}, fixture(t, "24.11", "resume-ok"), nil)
		c, _ := newTestClient(t, fe, ModeText, nil)
		if res, err := c.ResumeNode(ctx, "c1"); err != nil || res.Node.Name != "c1" {
			t.Errorf("%v %+v", err, res)
		}
	})
	t.Run("permission denied", func(t *testing.T) {
		fe := (&fakeExec{}).
			on("scontrol", []string{"--json"}, fixture(t, "24.11", "node-c1-json"), nil).
			on("scontrol", []string{"update"}, fixture(t, "24.11", "err-drain-perm"), nil)
		c, _ := newTestClient(t, fe, ModeJSON, nil)
		if _, err := c.DrainNode(ctx, "c1", "x"); !IsKind(err, KindPermissionDenied) {
			t.Errorf("drain: %v", err)
		}
		if _, err := c.ResumeNode(ctx, "c1"); !IsKind(err, KindPermissionDenied) {
			t.Errorf("resume: %v", err)
		}
	})
	t.Run("unknown node is not updated", func(t *testing.T) {
		fe := (&fakeExec{}).on("scontrol", []string{"--json"}, fixture(t, "24.11", "err-scontrol-badnode"), nil)
		c, _ := newTestClient(t, fe, ModeJSON, nil)
		if _, err := c.DrainNode(ctx, "nosuch", "x"); !IsKind(err, KindNotFound) {
			t.Errorf("got %v", err)
		}
		if _, err := c.ResumeNode(ctx, "nosuch"); !IsKind(err, KindNotFound) {
			t.Errorf("got %v", err)
		}
		for _, call := range fe.calls {
			if call.Args[0] == "update" {
				t.Errorf("update ran: %s", call)
			}
		}
	})
	t.Run("validation", func(t *testing.T) {
		fe := &fakeExec{}
		c, _ := newTestClient(t, fe, ModeJSON, nil)
		for _, tc := range [][2]string{{"c1", ""}, {"c1", "a\nState=DOWN"}, {"c1 State=DOWN", "x"}} {
			if _, err := c.DrainNode(ctx, tc[0], tc[1]); !IsKind(err, KindInvalidInput) {
				t.Errorf("%q: got %v", tc, err)
			}
		}
		if _, err := c.ResumeNode(ctx, "-n"); !IsKind(err, KindInvalidInput) {
			t.Errorf("resume: got %v", err)
		}
		if len(fe.calls) != 0 {
			t.Errorf("commands ran: %v", fe.calls)
		}
	})
	t.Run("re-read fails after update", func(t *testing.T) {
		calls := 0
		fe := &fakeExec{}
		fe.rules = append(fe.rules, rule{match: func(c Command) bool {
			if c.Args[0] == "--json" {
				calls++
				return calls == 1
			}
			return false
		}, res: fixture(t, "24.11", "node-c1-json")})
		fe.on("scontrol", []string{"update"}, Result{}, nil)
		fe.on("scontrol", []string{"--json"}, Result{ExitCode: 1, Stderr: []byte("Socket timed out on send/recv operation")}, nil)
		c, _ := newTestClient(t, fe, ModeJSON, nil)
		res, err := c.ResumeNode(ctx, "c1")
		if err != nil || !strings.Contains(res.Message, "could not read the new state") {
			t.Errorf("%v %+v", err, res)
		}
	})
}

func TestExecutorErrorsPassThrough(t *testing.T) {
	timeout := &Error{Kind: KindTimeout, Command: "squeue", Msg: "squeue did not finish within 30s and was killed"}
	fe := (&fakeExec{}).on("squeue", nil, Result{}, timeout)
	c, _ := newTestClient(t, fe, ModeJSON, nil)
	_, err := c.ListJobs(context.Background(), JobFilter{})
	if !errors.Is(err, timeout) || !IsKind(err, KindTimeout) {
		t.Errorf("got %v", err)
	}
}

func TestGarbageOutputIsAParseError(t *testing.T) {
	garbage := Result{Stdout: []byte("Segmentation fault (core dumped)\x00\x01")}
	for _, mode := range []string{ModeJSON, ModeText} {
		fe := (&fakeExec{}).on("squeue", nil, garbage, nil).on("scontrol", nil, garbage, nil).on("sinfo", nil, garbage, nil)
		c, _ := newTestClient(t, fe, mode, nil)
		_, err := c.ListJobs(context.Background(), JobFilter{})
		var e *Error
		if !errors.As(err, &e) || e.Kind != KindParse || e.Mode != mode || e.Command != "squeue" || !strings.Contains(e.Output, "Segmentation") {
			t.Errorf("%s jobs: %#v", mode, err)
		}
		if _, err := c.ListNodes(context.Background(), NodeFilter{}); !IsKind(err, KindParse) {
			t.Errorf("%s nodes: %v", mode, err)
		}
	}
}

func TestJSONReportedErrors(t *testing.T) {
	out := `{"jobs": [], "errors": [{"description": "Unable to contact slurm controller", "error": "Connection refused"}]}`
	fe := (&fakeExec{}).on("sacct", nil, Result{Stdout: []byte(`{"errors":[{"description":"boom"}]}`)}, nil).
		on("squeue", nil, Result{Stdout: []byte(out)}, nil)
	c, _ := newTestClient(t, fe, ModeJSON, nil)
	// A document with a jobs array is accepted even if it lists errors.
	if _, err := c.ListJobs(context.Background(), JobFilter{}); err != nil {
		t.Errorf("got %v", err)
	}
	// One without the expected array reports Slurm's errors.
	list, err := c.ListJobs(context.Background(), JobFilter{IncludeFinished: true})
	if err != nil || len(list.Warnings) != 1 || !strings.Contains(list.Warnings[0], "boom") {
		t.Errorf("%v %q", err, list.Warnings)
	}
}

func TestNodesWithoutScontrolUseSinfo(t *testing.T) {
	fe := (&fakeExec{}).
		on("sinfo", []string{"-N", "-h"}, fixture(t, "24.11", "nodes-text"), nil)
	bins := map[string]string{"sinfo": "/usr/bin/sinfo", "squeue": "/usr/bin/squeue"}
	c, _ := newTestClient(t, fe, "", bins)
	nodes, err := c.ListNodes(context.Background(), NodeFilter{})
	if err != nil || len(nodes) != 2 {
		t.Fatalf("ListNodes: %v %v", nodes, err)
	}
	if len(fe.callsTo("scontrol")) != 0 {
		t.Error("scontrol run although missing")
	}

	// A forced JSON mode is honoured: the error names the missing command.
	c, _ = newTestClient(t, fe, ModeJSON, bins)
	if _, err := c.ListNodes(context.Background(), NodeFilter{}); !IsKind(err, KindCommandNotFound) {
		t.Errorf("forced JSON: %v", err)
	}
}
