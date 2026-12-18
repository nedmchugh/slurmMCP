// This Source Code Form is subject to the terms of the Mozilla Public
// License, v. 2.0. If a copy of the MPL was not distributed with this
// file, You can obtain one at https://mozilla.org/MPL/2.0/.

package slurm

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
)

// helperEnv selects the behaviour when the test binary is re-executed as a
// stand-in for a Slurm command.
const helperEnv = "SLURM_MCP_TEST_HELPER"

func TestMain(m *testing.M) {
	if mode := os.Getenv(helperEnv); mode != "" {
		os.Exit(runHelper(mode, os.Args[1:]))
	}
	os.Exit(m.Run())
}

// runHelper implements the helper behaviours. It writes to stdout because it
// stands in for a Slurm command.
func runHelper(mode string, args []string) int {
	switch mode {
	case "echo":
		_, _ = os.Stdout.WriteString(strings.Join(args, "\n"))
	case "fail":
		_, _ = os.Stderr.WriteString("slurm_load_jobs error: Invalid job id specified\n")
		return 1
	case "cat":
		_, _ = io.Copy(os.Stdout, os.Stdin)
	case "env":
		_, _ = os.Stdout.WriteString(strings.Join(os.Environ(), "\n"))
	case "sleep":
		time.Sleep(time.Minute)
	case "spawn":
		// Start a grandchild that keeps stdout open, then hang. Only killing
		// the process group (and WaitDelay) lets Run return promptly.
		child := exec.Command(os.Args[0])
		child.Env = append(os.Environ(), helperEnv+"=sleep")
		child.Stdout = os.Stdout
		if err := child.Start(); err != nil {
			return 3
		}
		_, _ = fmt.Fprintf(os.Stderr, "grandchild %d\n", child.Process.Pid)
		time.Sleep(time.Minute)
	case "flood":
		chunk := bytes.Repeat([]byte("x"), 64*1024)
		for range 64 {
			_, _ = os.Stdout.Write(chunk)
		}
	default:
		return 2
	}
	return 0
}

func helperRunner(t *testing.T, mode string, timeout time.Duration) *ExecRunner {
	t.Helper()
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	return &ExecRunner{
		Binaries: NewBinaries(map[string]string{"squeue": self}),
		Timeout:  timeout,
		Env:      append(SanitizeEnv(os.Environ()), helperEnv+"="+mode),
	}
}

func TestExecRunnerArgsAreNotShellInterpreted(t *testing.T) {
	r := helperRunner(t, "echo", 10*time.Second)
	args := []string{"node1; rm -rf /", "$(id)", "`id`", "a b", "--json"}
	res, err := r.Run(context.Background(), Command{Name: "squeue", Args: args})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if got := strings.Split(string(res.Stdout), "\n"); !slices.Equal(got, args) {
		t.Errorf("args arrived as %q", got)
	}
}

func TestExecRunnerExitCode(t *testing.T) {
	r := helperRunner(t, "fail", 10*time.Second)
	res, err := r.Run(context.Background(), Command{Name: "squeue"})
	if err != nil {
		t.Fatalf("non-zero exit must not be an executor error: %v", err)
	}
	if res.ExitCode != 1 || !strings.Contains(string(res.Stderr), "Invalid job id") {
		t.Errorf("got %+v", res)
	}
}

func TestExecRunnerStdin(t *testing.T) {
	r := helperRunner(t, "cat", 10*time.Second)
	script := "#!/bin/bash\necho hi\n"
	res, err := r.Run(context.Background(), Command{Name: "squeue", Stdin: []byte(script)})
	if err != nil || string(res.Stdout) != script {
		t.Errorf("got %q, %v", res.Stdout, err)
	}
}

func TestExecRunnerTimeoutKillsProcessGroup(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("process groups are Unix-only")
	}
	r := helperRunner(t, "spawn", 500*time.Millisecond)
	start := time.Now()
	res, err := r.Run(context.Background(), Command{Name: "squeue", Args: []string{"--json"}})
	elapsed := time.Since(start)
	if !IsKind(err, KindTimeout) {
		t.Fatalf("got error %v, want timeout", err)
	}
	if elapsed > killGrace+5*time.Second {
		t.Errorf("Run took %s; the process group was not killed", elapsed)
	}
	if !strings.Contains(err.Error(), "did not finish within 500ms") {
		t.Errorf("message: %v", err)
	}
	// The grandchild must be gone too.
	var pid int
	if _, scanErr := fmt.Sscanf(string(res.Stderr), "grandchild %d", &pid); scanErr == nil && pid > 0 {
		deadline := time.Now().Add(3 * time.Second)
		for {
			if _, statErr := os.Stat("/proc/" + strconv.Itoa(pid)); errors.Is(statErr, os.ErrNotExist) {
				break
			}
			if b, _ := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/stat"); bytes.Contains(b, []byte(") Z ")) {
				break // zombie: dead, waiting to be reaped by init
			}
			if time.Now().After(deadline) {
				t.Errorf("grandchild %d still running after timeout", pid)
				break
			}
			time.Sleep(50 * time.Millisecond)
		}
	}
}

func TestExecRunnerParentContextCancel(t *testing.T) {
	r := helperRunner(t, "sleep", time.Minute)
	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()
	_, err := r.Run(ctx, Command{Name: "squeue"})
	if err == nil || IsKind(err, KindTimeout) || !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("got %v, want the caller's context error", err)
	}
}

func TestExecRunnerOutputCap(t *testing.T) {
	r := helperRunner(t, "flood", 10*time.Second)
	r.MaxOutput = 1024
	res, err := r.Run(context.Background(), Command{Name: "squeue"})
	if !IsKind(err, KindCommandFailed) || !strings.Contains(err.Error(), "more than 1024 bytes") {
		t.Errorf("got %v", err)
	}
	if len(res.Stdout) != 1024 {
		t.Errorf("kept %d bytes", len(res.Stdout))
	}
}

func TestExecRunnerMissingBinary(t *testing.T) {
	r := &ExecRunner{Binaries: NewBinaries(nil)}
	_, err := r.Run(context.Background(), Command{Name: "sbatch"})
	if !IsKind(err, KindCommandNotFound) || !strings.Contains(err.Error(), "sbatch not found on PATH; job submission unavailable") {
		t.Errorf("got %v", err)
	}
	// A path that vanished after discovery.
	r = &ExecRunner{Binaries: NewBinaries(map[string]string{"sbatch": filepath.Join(t.TempDir(), "gone")})}
	if _, err := r.Run(context.Background(), Command{Name: "sbatch"}); !IsKind(err, KindCommandFailed) {
		t.Errorf("vanished binary: got %v", err)
	}
}

func TestExecRunnerEnv(t *testing.T) {
	r := helperRunner(t, "env", 10*time.Second)
	r.Env = append(SanitizeEnv([]string{"PATH=/usr/bin", "SQUEUE_FORMAT=%i", "SLURM_TIME_FORMAT=relative", "SBATCH_ACCOUNT=proj"}), helperEnv+"=env")
	res, err := r.Run(context.Background(), Command{Name: "squeue"})
	if err != nil {
		t.Fatal(err)
	}
	env := string(res.Stdout)
	for _, want := range []string{"PATH=/usr/bin", "SBATCH_ACCOUNT=proj", "SLURM_TIME_FORMAT=standard"} {
		if !strings.Contains(env, want) {
			t.Errorf("env lacks %s", want)
		}
	}
	for _, unwanted := range []string{"SQUEUE_FORMAT", "SLURM_TIME_FORMAT=relative"} {
		if strings.Contains(env, unwanted) {
			t.Errorf("env still has %s", unwanted)
		}
	}
}

func TestSanitizeEnv(t *testing.T) {
	in := []string{"HOME=/root", "SINFO_SORT=x", "SACCT_FORMAT=y", "SCANCEL_INTERACTIVE=1", "SCONTROL_ALL=1", "SQUEUE_USERS=bob", "SLURM_CONF=/etc/slurm.conf", "SBATCH_PARTITION=p"}
	got := SanitizeEnv(in)
	want := []string{"HOME=/root", "SLURM_CONF=/etc/slurm.conf", "SBATCH_PARTITION=p", "SLURM_TIME_FORMAT=standard"}
	if !slices.Equal(got, want) {
		t.Errorf("got %q, want %q", got, want)
	}
}

func TestCommandString(t *testing.T) {
	if s := (Command{Name: "sinfo"}).String(); s != "sinfo" {
		t.Errorf("got %q", s)
	}
	if s := (Command{Name: "sinfo", Args: []string{"-N", "-h"}}).String(); s != "sinfo -N -h" {
		t.Errorf("got %q", s)
	}
}
