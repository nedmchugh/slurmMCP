// This Source Code Form is subject to the terms of the Mozilla Public
// License, v. 2.0. If a copy of the MPL was not distributed with this
// file, You can obtain one at https://mozilla.org/MPL/2.0/.

//go:build e2e

package e2e

import (
	"bufio"
	"encoding/json"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

// Standalone mode: the real slurm-mcp binary runs against fake Slurm
// commands (test/fakeslurm) that replay output recorded from real Slurm
// releases. These tests are skipped in live mode.

var allCommands = []string{"sinfo", "squeue", "sacct", "scontrol", "sbatch", "scancel"}

// fakeCluster is a directory of fake Slurm commands and the settings that
// select their behaviour.
type fakeCluster struct {
	t        *testing.T
	binDir   string
	fixtures string
	scenario string
	only     string // FAKESLURM_SCENARIO_COMMANDS
	logPath  string
	jobs     map[string]string // scenario job name -> job ID
}

// newFakeCluster installs the fake under each of the given command names
// (all of them if none are given) and selects the recorded release.
func newFakeCluster(t *testing.T, version string, commands ...string) *fakeCluster {
	t.Helper()
	if live {
		t.Skip("standalone test; skipped in live mode")
	}
	if commands == nil {
		commands = allCommands
	}
	dir := t.TempDir()
	binDir := filepath.Join(dir, "bin")
	if err := os.Mkdir(binDir, 0o755); err != nil {
		t.Fatal(err)
	}
	for _, c := range commands {
		if err := os.Symlink(fakeBin, filepath.Join(binDir, c)); err != nil {
			t.Fatal(err)
		}
	}
	fc := &fakeCluster{
		t:        t,
		binDir:   binDir,
		fixtures: filepath.Join(repoRoot, "testdata", "slurm-"+version),
		logPath:  filepath.Join(dir, "fakeslurm.log"),
	}
	fc.jobs = recordedJobs(t, fc.fixtures)
	return fc
}

// recordedJobs reads the "jobs:" line of COMMANDS.txt.
func recordedJobs(t *testing.T, dir string) map[string]string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(dir, "COMMANDS.txt"))
	if err != nil {
		t.Fatal(err)
	}
	jobs := map[string]string{}
	for _, line := range strings.Split(string(b), "\n") {
		if rest, ok := strings.CutPrefix(line, "jobs: "); ok {
			for _, kv := range strings.Fields(rest) {
				k, v, _ := strings.Cut(kv, "=")
				jobs[k] = v
			}
		}
	}
	if jobs["running"] == "" || jobs["fail"] == "" {
		t.Fatalf("no jobs: line in %s/COMMANDS.txt", dir)
	}
	return jobs
}

// env returns the server's environment. Variables that would change Slurm's
// output are set on purpose: the server must remove them.
func (fc *fakeCluster) env(extra ...string) []string {
	return append([]string{
		"PATH=" + fc.binDir,
		"HOME=" + fc.t.TempDir(),
		"FAKESLURM_FIXTURES=" + fc.fixtures,
		"FAKESLURM_SCENARIO=" + fc.scenario,
		"FAKESLURM_SCENARIO_COMMANDS=" + fc.only,
		"FAKESLURM_LOG=" + fc.logPath,
		"SQUEUE_FORMAT=%i %j",
		"SINFO_FORMAT=%N",
		"SACCT_FORMAT=JobID",
		"SLURM_TIME_FORMAT=relative",
		"SBATCH_ACCOUNT=e2e-account",
	}, extra...)
}

func (fc *fakeCluster) start(args ...string) *server {
	fc.t.Helper()
	return startServer(fc.t, fc.env(), append([]string{"-log-level=debug"}, args...)...)
}

// fakeInvocation mirrors the fake's log lines.
type fakeInvocation struct {
	Command  string            `json:"command"`
	Args     []string          `json:"args"`
	StdinLen int               `json:"stdin_len"`
	PID      int               `json:"pid"`
	ChildPID int               `json:"child_pid"`
	Fixture  string            `json:"fixture"`
	Env      map[string]string `json:"env"`
}

func (fc *fakeCluster) invocations() []fakeInvocation {
	fc.t.Helper()
	f, err := os.Open(fc.logPath)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		fc.t.Fatal(err)
	}
	defer func() { _ = f.Close() }()
	var out []fakeInvocation
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		var inv fakeInvocation
		if err := json.Unmarshal(sc.Bytes(), &inv); err != nil {
			fc.t.Fatalf("bad fake log line %q: %v", sc.Text(), err)
		}
		out = append(out, inv)
	}
	return out
}

// recordedVersions lists the Slurm releases in testdata/.
func recordedVersions(t *testing.T) []string {
	t.Helper()
	dirs, err := filepath.Glob(filepath.Join(repoRoot, "testdata", "slurm-*"))
	if err != nil || len(dirs) == 0 {
		t.Fatalf("no recorded releases in testdata: %v", err)
	}
	var out []string
	for _, d := range dirs {
		out = append(out, strings.TrimPrefix(filepath.Base(d), "slurm-"))
	}
	return out
}

// TestHealthyCluster drives every tool and resource against each recorded
// Slurm release.
func TestHealthyCluster(t *testing.T) {
	for _, version := range recordedVersions(t) {
		t.Run(version, func(t *testing.T) {
			t.Parallel()
			fc := newFakeCluster(t, version)
			s := fc.start("-allow-node-admin")
			jobs := fc.jobs

			if got := s.toolNames(); len(got) != 9 {
				t.Errorf("tools = %v", got)
			}

			var h healthOut
			s.mustCall("cluster_health", nil, &h)
			wantMode := "text"
			if version >= "23.02" {
				wantMode = "json"
			}
			if !strings.HasPrefix(h.SlurmVersion, version) || h.ParseMode != wantMode ||
				h.Controller.Status != "up" || h.Accounting.Status != "up" || len(h.MissingCommands) != 0 {
				t.Errorf("health %+v", h)
			}

			var nodes nodesOut
			s.mustCall("list_nodes", nil, &nodes)
			c1, ok1 := nodes.find("c1")
			c2, ok2 := nodes.find("c2")
			if nodes.Count != 2 || !ok1 || !ok2 {
				t.Fatalf("nodes %+v", nodes)
			}
			if !slices.Contains(c1.Flags, "DRAIN") || c1.Reason != "maintenance: disk | replace" || c2.BaseState != "DOWN" {
				t.Errorf("c1 %+v, c2 %+v", c1, c2)
			}
			s.mustCall("list_nodes", map[string]any{"state": "down"}, &nodes)
			if nodes.Count != 1 || nodes.Nodes[0].Name != "c2" {
				t.Errorf("down nodes %+v", nodes)
			}

			var one nodeOut
			s.mustCall("get_node", map[string]any{"name": "c1"}, &one)
			if one.Node.Reason != c1.Reason || one.Node.State != c1.State {
				t.Errorf("get_node c1 %+v, list_nodes %+v", one.Node, c1)
			}
			s.mustFail("get_node", map[string]any{"name": "nosuch"}, "not found")

			var active jobsOut
			s.mustCall("list_jobs", nil, &active)
			if j, ok := active.find(jobs["running"]); !ok || j.State != "RUNNING" || j.User != "testuser" {
				t.Errorf("running job %s missing or wrong in %+v", jobs["running"], active)
			}
			if _, ok := active.find(jobs["ok"]); ok {
				t.Errorf("finished job %s listed without include_finished", jobs["ok"])
			}

			var all jobsOut
			s.mustCall("list_jobs", map[string]any{"include_finished": true}, &all)
			if j, ok := all.find(jobs["fail"]); !ok || j.State != "FAILED" || j.Source != "sacct" {
				t.Errorf("failed job %s missing or wrong in %+v", jobs["fail"], all)
			}
			if len(all.Warnings) != 0 {
				t.Errorf("warnings %v", all.Warnings)
			}

			var status jobsOut
			s.mustCall("get_job_status", map[string]any{"job_id": jobs["running"]}, &status)
			if status.Count != 1 || status.Jobs[0].State != "RUNNING" {
				t.Errorf("running job status %+v", status)
			}
			s.mustCall("get_job_status", map[string]any{"job_id": jobs["fail"]}, &status)
			if status.Count != 1 || status.Jobs[0].State != "FAILED" || status.Jobs[0].ExitCode != "3:0" {
				t.Errorf("failed job status %+v", status)
			}
			s.mustCall("get_job_status", map[string]any{"job_id": jobs["array"] + "_2"}, &status)
			if status.Count != 1 || status.Jobs[0].JobID != jobs["array"]+"_2" {
				t.Errorf("array task status %+v", status)
			}
			s.mustFail("get_job_status", map[string]any{"job_id": "999999"}, "not found")

			var sub submitOut
			s.mustCall("submit_job", map[string]any{
				"script": "#!/bin/bash\nhostname\n", "job_name": "e2e", "partition": "debug",
				"nodes": 1, "ntasks": 1, "time_limit": "5", "working_directory": "/work",
			}, &sub)
			if sub.JobID != "11" {
				t.Errorf("submitted job ID %q", sub.JobID)
			}
			script := writeScript(t, t.TempDir(), "#!/bin/sh\ntrue\n")
			s.mustCall("submit_job", map[string]any{"script_path": script}, &sub)
			s.mustFail("submit_job", map[string]any{"script_path": "/nonexistent/job.sh"}, "script_path")
			s.mustFail("submit_job", map[string]any{"script": "#!/bin/sh\n", "partition": "nosuch"}, "invalid partition")

			var cancel cancelOut
			s.mustCall("cancel_job", map[string]any{"job_id": jobs["running"]}, &cancel)
			if cancel.PreviousState != "RUNNING" {
				t.Errorf("cancel %+v", cancel)
			}
			s.mustFail("cancel_job", map[string]any{"job_id": jobs["fail"]}, "already finished")
			s.mustFail("cancel_job", map[string]any{"job_id": "999999"}, "not found")

			var action nodeActionOut
			s.mustCall("drain_node", map[string]any{"name": "c1", "reason": "e2e test"}, &action)
			if action.Node.Name != "c1" || action.Message == "" {
				t.Errorf("drain %+v", action)
			}
			s.mustCall("resume_node", map[string]any{"name": "c1"}, &action)
			s.mustFail("drain_node", map[string]any{"name": "nosuch", "reason": "x"}, "not found")

			for _, uri := range []string{"slurm://cluster", "slurm://nodes", "slurm://nodes/c1", "slurm://jobs",
				"slurm://jobs/" + jobs["running"]} {
				text, err := s.read(uri)
				if err != nil || !json.Valid([]byte(text)) {
					t.Errorf("read %s: %v %q", uri, err, text)
				}
			}
			if _, err := s.read("slurm://nodes/nosuch"); err == nil {
				t.Error("slurm://nodes/nosuch: no error")
			}

			fc.checkInvocations(t)
		})
	}
}

// checkInvocations verifies what the server passed to the Slurm commands.
func (fc *fakeCluster) checkInvocations(t *testing.T) {
	t.Helper()
	invs := fc.invocations()
	if len(invs) == 0 {
		t.Fatal("no Slurm commands were run")
	}
	sawStdinScript, sawPathScript := false, false
	for _, inv := range invs {
		if strings.HasPrefix(inv.Fixture, "error:") {
			t.Errorf("fake could not answer %s %v: %s", inv.Command, inv.Args, inv.Fixture)
		}
		if inv.Env["SLURM_TIME_FORMAT"] != "standard" {
			t.Errorf("%s ran with SLURM_TIME_FORMAT=%q", inv.Command, inv.Env["SLURM_TIME_FORMAT"])
		}
		for _, k := range []string{"SQUEUE_FORMAT", "SINFO_FORMAT", "SACCT_FORMAT"} {
			if v, ok := inv.Env[k]; ok {
				t.Errorf("%s ran with %s=%q", inv.Command, k, v)
			}
		}
		if inv.Command == "sbatch" {
			if inv.Env["SBATCH_ACCOUNT"] != "e2e-account" {
				t.Errorf("sbatch lost SBATCH_ACCOUNT: %v", inv.Env)
			}
			if inv.StdinLen > 0 {
				sawStdinScript = true
			}
			if strings.HasPrefix(inv.Args[len(inv.Args)-1], "/") {
				sawPathScript = true
			}
		}
	}
	if !sawStdinScript || !sawPathScript {
		t.Errorf("sbatch never received a script on stdin (%v) or by path (%v)", sawStdinScript, sawPathScript)
	}
}

func TestReadOnly(t *testing.T) {
	fc := newFakeCluster(t, "24.11")
	s := fc.start("-read-only", "-allow-node-admin")
	want := []string{"cluster_health", "get_job_status", "get_node", "list_jobs", "list_nodes"}
	if got := s.toolNames(); !slices.Equal(got, want) {
		t.Errorf("tools = %v, want %v", got, want)
	}
	for _, inv := range fc.invocations() {
		if inv.Command == "sbatch" || inv.Command == "scancel" || slices.Contains(inv.Args, "update") {
			t.Errorf("read-only server ran %s %v", inv.Command, inv.Args)
		}
	}
}

func TestDefaultHasNoNodeAdmin(t *testing.T) {
	fc := newFakeCluster(t, "24.11")
	s := fc.start()
	got := s.toolNames()
	if slices.Contains(got, "drain_node") || slices.Contains(got, "resume_node") || !slices.Contains(got, "submit_job") {
		t.Errorf("tools = %v", got)
	}
}

func TestMissingBinaries(t *testing.T) {
	t.Run("some", func(t *testing.T) {
		fc := newFakeCluster(t, "24.11", "sinfo", "squeue")
		s := fc.start()
		var h healthOut
		s.mustCall("cluster_health", nil, &h)
		if want := []string{"sacct", "scontrol", "sbatch", "scancel"}; !slices.Equal(h.MissingCommands, want) {
			t.Errorf("missing %v, want %v", h.MissingCommands, want)
		}
		if h.Controller.Status != "unknown" || h.Accounting.Status != "unknown" || h.SlurmVersion == "" {
			t.Errorf("health %+v", h)
		}

		// Node queries fall back from scontrol (JSON) to sinfo (text).
		var nodes nodesOut
		s.mustCall("list_nodes", nil, &nodes)
		if nodes.Count != 2 {
			t.Errorf("nodes %+v", nodes)
		}
		s.mustCall("get_node", map[string]any{"name": "c2"}, nil)

		var jobs jobsOut
		s.mustCall("list_jobs", map[string]any{"include_finished": true}, &jobs)
		if len(jobs.Warnings) != 1 || !strings.Contains(jobs.Warnings[0], "sacct not found") || jobs.Count == 0 {
			t.Errorf("jobs %+v", jobs)
		}
		s.mustFail("get_job_status", map[string]any{"job_id": fc.jobs["fail"]}, "sacct not found")
		s.mustFail("submit_job", map[string]any{"script": "#!/bin/sh\n"}, "sbatch not found", "job submission unavailable")
		s.mustFail("cancel_job", map[string]any{"job_id": fc.jobs["running"]}, "scancel not found")
	})

	t.Run("none, with -slurm-bin-dir", func(t *testing.T) {
		fc := newFakeCluster(t, "24.11", []string{}...)
		// PATH has every fake; the flag must restrict discovery to the
		// empty directory.
		full := newFakeCluster(t, "24.11")
		empty := t.TempDir()
		s := startServer(t, fc.env("PATH="+full.binDir), "-slurm-bin-dir="+empty)
		var h healthOut
		s.mustCall("cluster_health", nil, &h)
		if !slices.Equal(h.MissingCommands, allCommands) || h.SlurmVersion != "" {
			t.Errorf("health %+v", h)
		}
		s.mustFail("list_nodes", nil, "not found in "+empty)
		s.mustFail("list_jobs", nil, "squeue not found")
		if invs := full.invocations(); len(invs) != 0 {
			t.Errorf("commands on PATH were run: %+v", invs)
		}
	})
}

func TestUnreachableController(t *testing.T) {
	for _, version := range []string{"21.08", "24.11"} {
		t.Run(version, func(t *testing.T) {
			t.Parallel()
			fc := newFakeCluster(t, version)
			fc.scenario = "unreachable"
			s := fc.start("-allow-node-admin")

			var h healthOut
			s.mustCall("cluster_health", nil, &h)
			if h.Controller.Status != "down" || h.Accounting.Status != "up" {
				t.Errorf("health %+v", h)
			}
			s.mustFail("list_nodes", nil, "cluster unreachable", "slurmctld")
			s.mustFail("get_node", map[string]any{"name": "c1"}, "cluster unreachable")
			s.mustFail("list_jobs", nil, "cluster unreachable")

			// Finished jobs are still available from accounting.
			var status jobsOut
			s.mustCall("get_job_status", map[string]any{"job_id": fc.jobs["fail"]}, &status)
			if status.Count != 1 || status.Jobs[0].State != "FAILED" || len(status.Warnings) != 1 ||
				!strings.Contains(status.Warnings[0], "unreachable") {
				t.Errorf("status %+v", status)
			}
			s.mustFail("submit_job", map[string]any{"script": "#!/bin/sh\n"}, "cluster unreachable")
			s.mustFail("cancel_job", map[string]any{"job_id": fc.jobs["running"]}, "unreachable")
			s.mustFail("drain_node", map[string]any{"name": "c1", "reason": "x"}, "cluster unreachable")
			if _, err := s.read("slurm://nodes"); err == nil || !strings.Contains(err.Error(), "unreachable") {
				t.Errorf("slurm://nodes: %v", err)
			}
		})
	}
}

func TestAccountingDown(t *testing.T) {
	for _, version := range []string{"22.05", "24.11"} {
		t.Run(version, func(t *testing.T) {
			t.Parallel()
			fc := newFakeCluster(t, version)
			fc.scenario = "dbd-down"
			s := fc.start()

			var h healthOut
			s.mustCall("cluster_health", nil, &h)
			if h.Controller.Status != "up" || h.Accounting.Status != "down" {
				t.Errorf("health %+v", h)
			}
			var jobs jobsOut
			s.mustCall("list_jobs", map[string]any{"include_finished": true}, &jobs)
			if _, ok := jobs.find(fc.jobs["running"]); !ok || len(jobs.Warnings) != 1 ||
				!strings.Contains(jobs.Warnings[0], "accounting unavailable") {
				t.Errorf("jobs %+v", jobs)
			}
			s.mustCall("get_job_status", map[string]any{"job_id": fc.jobs["running"]}, nil)
			s.mustFail("get_job_status", map[string]any{"job_id": fc.jobs["fail"]}, "could not be checked", "accounting unavailable")
		})
	}
}

func TestMalformedOutput(t *testing.T) {
	for _, version := range []string{"21.08", "24.11"} {
		t.Run(version, func(t *testing.T) {
			t.Parallel()
			fc := newFakeCluster(t, version)
			fc.scenario = "malformed"
			s := fc.start()
			s.mustFail("list_nodes", nil, "could not parse")
			s.mustFail("list_jobs", nil, "could not parse")
			s.mustFail("get_job_status", map[string]any{"job_id": fc.jobs["running"]}, "could not parse")
			// The server keeps working.
			var h healthOut
			s.mustCall("cluster_health", nil, &h)
			if h.SlurmVersion == "" {
				t.Errorf("health %+v", h)
			}
		})
	}
}

func TestHangingCommand(t *testing.T) {
	fc := newFakeCluster(t, "24.11")
	fc.scenario = "hang"
	fc.only = "squeue"
	s := fc.start("-timeout=2s")

	start := time.Now()
	s.mustFail("list_jobs", nil, "squeue did not finish within 2s and was killed")
	if d := time.Since(start); d > 15*time.Second {
		t.Errorf("timeout took %s", d)
	}
	// Other commands are unaffected, and the server still answers.
	s.mustCall("list_nodes", nil, nil)
	s.mustCall("cluster_health", nil, nil)

	// The hung command and the child it started were killed.
	var pids []int
	for _, inv := range fc.invocations() {
		if inv.Command == "squeue" {
			pids = append(pids, inv.PID, inv.ChildPID)
		}
	}
	if len(pids) != 2 || pids[1] == 0 {
		t.Fatalf("hang invocations: %v", pids)
	}
	deadline := time.Now().Add(10 * time.Second)
	for _, pid := range pids {
		for processExists(pid) {
			if time.Now().After(deadline) {
				t.Fatalf("process %d still running after the timeout", pid)
			}
			time.Sleep(100 * time.Millisecond)
		}
	}
}

// processExists reports whether pid is running (and not a zombie).
func processExists(pid int) bool {
	if err := syscall.Kill(pid, 0); err != nil {
		return false
	}
	stat, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/stat")
	if err != nil {
		// No /proc (not Linux): kill(0) succeeding is all we know.
		return runtime.GOOS != "linux"
	}
	// Field 3 is the state; Z is a zombie awaiting its parent.
	fields := strings.Fields(string(stat[strings.LastIndexByte(string(stat), ')')+1:]))
	return len(fields) == 0 || fields[0] != "Z"
}

func TestEverythingHangs(t *testing.T) {
	fc := newFakeCluster(t, "24.11")
	fc.scenario = "hang"
	s := fc.start("-timeout=1s")
	start := time.Now()
	var h healthOut
	s.mustCall("cluster_health", nil, &h)
	// A controller that does not answer within the timeout counts as down.
	if h.Controller.Status != "down" || !strings.Contains(h.Controller.Detail, "did not finish") ||
		h.Accounting.Status != "down" {
		t.Errorf("health %+v", h)
	}
	// ping and sacct run in parallel: about one timeout, not two.
	if d := time.Since(start); d > 10*time.Second {
		t.Errorf("health took %s", d)
	}
}

func TestForcedJSONOnOldSlurm(t *testing.T) {
	fc := newFakeCluster(t, "22.05")
	s := fc.start("-parse-mode=json")
	// A forced mode is honoured strictly: scontrol on 22.05 has no --json,
	// and the error says so rather than silently switching to text.
	s.mustFail("list_nodes", nil, "scontrol does not support --json")
	// squeue on 22.05 does have --json.
	s.mustCall("list_jobs", nil, nil)
}

// TestUnknownVersionFallsBackPerCommand checks auto mode when the version
// cannot be detected: JSON is tried first, and a command that rejects
// --json (scontrol on 22.05) switches to text on its own.
func TestUnknownVersionFallsBackPerCommand(t *testing.T) {
	fc := newFakeCluster(t, "22.05")
	s := startServer(t, fc.env("FAKESLURM_VERSION=fail"))
	var nodes nodesOut
	s.mustCall("list_nodes", nil, &nodes)
	if nodes.Count != 2 {
		t.Errorf("nodes %+v", nodes)
	}
	s.mustCall("list_nodes", nil, &nodes) // second call goes straight to text
	var h healthOut
	s.mustCall("cluster_health", nil, &h)
	if h.ParseMode != "json" || h.SlurmVersion != "" || len(h.TextFallbacks) != 1 ||
		!strings.HasPrefix(h.TextFallbacks[0], "scontrol: no --json support") {
		t.Errorf("health %+v", h)
	}
	jsonTries := 0
	for _, inv := range fc.invocations() {
		if inv.Command == "scontrol" && slices.Contains(inv.Args, "--json") {
			jsonTries++
		}
	}
	if jsonTries != 1 {
		t.Errorf("scontrol --json tried %d times, want 1", jsonTries)
	}
}

// TestOldSlurmTextMode checks that auto mode never uses --json on releases
// before 23.02, whose JSON output is incomplete.
func TestOldSlurmTextMode(t *testing.T) {
	fc := newFakeCluster(t, "21.08")
	s := fc.start()
	s.mustCall("list_nodes", nil, nil)
	s.mustCall("list_jobs", map[string]any{"include_finished": true}, nil)
	for _, inv := range fc.invocations() {
		if slices.Contains(inv.Args, "--json") {
			t.Errorf("auto mode on 21.08 ran %s %v", inv.Command, inv.Args)
		}
	}
}

func TestForcedTextOnNewSlurm(t *testing.T) {
	fc := newFakeCluster(t, "24.11")
	s := fc.start("-parse-mode=text")
	s.mustCall("list_nodes", nil, nil)
	s.mustCall("list_jobs", map[string]any{"include_finished": true}, nil)
	for _, inv := range fc.invocations() {
		if slices.Contains(inv.Args, "--json") {
			t.Errorf("text mode ran %s %v", inv.Command, inv.Args)
		}
	}
}

// TestInvalidInputNeverReachesSlurm checks that hostile arguments are
// rejected before any Slurm command runs.
func TestInvalidInputNeverReachesSlurm(t *testing.T) {
	fc := newFakeCluster(t, "24.11")
	s := fc.start("-allow-node-admin")
	before := len(fc.invocations())
	s.mustFail("get_node", map[string]any{"name": "c1; rm -rf /"})
	s.mustFail("get_job_status", map[string]any{"job_id": "--help"})
	s.mustFail("list_jobs", map[string]any{"user": "$(id)"})
	s.mustFail("cancel_job", map[string]any{"job_id": "1 2"})
	s.mustFail("drain_node", map[string]any{"name": "c1", "reason": "ok\nState=RESUME"}, "control characters")
	s.mustFail("submit_job", map[string]any{"script": "hostname"}, "interpreter line")
	s.mustFail("submit_job", map[string]any{"script": "#!/bin/sh\n", "script_path": "/bin/true"}, "not both")
	if after := fc.invocations(); len(after) != before {
		t.Errorf("Slurm commands ran for invalid input: %+v", after[before:])
	}
}

// TestStdoutIsProtocolOnly runs the server with raw pipes and debug
// logging, and checks that every line it writes to stdout is a JSON-RPC
// message.
func TestStdoutIsProtocolOnly(t *testing.T) {
	fc := newFakeCluster(t, "24.11")
	cmd := exec.Command(serverBin, "-log-level=debug")
	cmd.Env = fc.env()
	stdin, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	stderr := &syncBuffer{}
	cmd.Stderr = stderr
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	requests := []string{
		`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18","capabilities":{},"clientInfo":{"name":"raw","version":"0"}}}`,
		`{"jsonrpc":"2.0","method":"notifications/initialized"}`,
		`{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"list_nodes","arguments":{}}}`,
		`{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"get_node","arguments":{"name":"nosuch"}}}`,
		`{"jsonrpc":"2.0","id":4,"method":"resources/read","params":{"uri":"slurm://cluster"}}`,
	}
	for _, r := range requests {
		if _, err := io.WriteString(stdin, r+"\n"); err != nil {
			t.Fatal(err)
		}
	}
	sc := bufio.NewScanner(stdout)
	sc.Buffer(make([]byte, 1<<20), 16<<20)
	responses := 0
	done := make(chan struct{})
	go func() {
		defer close(done)
		for responses < 4 && sc.Scan() {
			var msg struct {
				JSONRPC string          `json:"jsonrpc"`
				ID      json.RawMessage `json:"id"`
			}
			if err := json.Unmarshal(sc.Bytes(), &msg); err != nil || msg.JSONRPC != "2.0" {
				t.Errorf("non-protocol line on stdout: %q", sc.Text())
				continue
			}
			if msg.ID != nil {
				responses++
			}
		}
	}()
	select {
	case <-done:
	case <-time.After(callTimeout):
		t.Error("timed out waiting for responses")
	}
	_ = stdin.Close()
	_ = cmd.Wait()
	if responses != 4 {
		t.Errorf("got %d responses, want 4\nstderr:\n%s", responses, stderr.String())
	}
	if !strings.Contains(stderr.String(), "level=DEBUG") {
		t.Errorf("no debug logging on stderr:\n%s", stderr.String())
	}
}

func TestVersionFlagWritesStderr(t *testing.T) {
	if live {
		t.Skip("standalone test")
	}
	cmd := exec.Command(serverBin, "-version")
	var stdout, stderr strings.Builder
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	if err := cmd.Run(); err != nil {
		t.Fatal(err)
	}
	if stdout.Len() != 0 || !strings.HasPrefix(stderr.String(), "slurm-mcp ") {
		t.Errorf("stdout %q, stderr %q", stdout.String(), stderr.String())
	}
}
