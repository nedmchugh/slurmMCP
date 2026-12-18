// This Source Code Form is subject to the terms of the Mozilla Public
// License, v. 2.0. If a copy of the MPL was not distributed with this
// file, You can obtain one at https://mozilla.org/MPL/2.0/.

// Command fakeslurm stands in for the Slurm client commands in the
// standalone end-to-end tests. It is one program, installed under the
// names sinfo, squeue, sacct, scontrol, sbatch and scancel (as links or
// copies), and acts as the command it was invoked as.
//
// It replays output recorded from real Slurm (testdata/slurm-<version>/):
// for each invocation it picks the recorded capture that answers the same
// question (the node list, one job, the accounting history, ...) and writes
// that capture's stdout, stderr and exit code. It understands the options
// slurm-mcp uses, not Slurm's full syntax; anything else fails loudly.
//
// Environment:
//
//	FAKESLURM_FIXTURES           directory of recorded output (required)
//	FAKESLURM_SCENARIO           healthy (default), unreachable, dbd-down,
//	                             malformed or hang
//	FAKESLURM_SCENARIO_COMMANDS  comma-separated commands the scenario
//	                             applies to (default: all); the others
//	                             behave as healthy
//	FAKESLURM_LOG                if set, a file to which each invocation is
//	                             appended as one JSON line
//	FAKESLURM_VERSION            if set, overrides the recorded --version
//	                             output: "fail" makes --version exit 1, any
//	                             other value is printed as "slurm <value>"
//
// Writing the fakes in Go rather than as shell scripts keeps them portable
// (no dependency on a particular shell or utilities), testable and easy to
// review, and lets them share the fixture files with the unit tests.
package main

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

// Scenarios.
const (
	scenarioHealthy     = "healthy"
	scenarioUnreachable = "unreachable"
	scenarioDBDDown     = "dbd-down"
	scenarioMalformed   = "malformed"
	scenarioHang        = "hang"
)

// reply is what the fake writes. A fixture name is resolved to files; a
// literal reply sets the fields directly.
type reply struct {
	fixture string
	stdout  []byte
	stderr  []byte
	code    int
}

// invocation is one run of the fake, as logged to FAKESLURM_LOG.
type invocation struct {
	Command  string            `json:"command"`
	Args     []string          `json:"args"`
	StdinLen int               `json:"stdin_len"`
	PID      int               `json:"pid"`
	ChildPID int               `json:"child_pid,omitempty"`
	Fixture  string            `json:"fixture,omitempty"`
	Env      map[string]string `json:"env"`
}

// loggedEnv are the variables recorded in the log, so tests can check what
// environment slurm-mcp passes to Slurm.
var loggedEnv = []string{"SLURM_TIME_FORMAT", "SQUEUE_FORMAT", "SINFO_FORMAT", "SACCT_FORMAT", "SBATCH_ACCOUNT", "PATH"}

func main() {
	if os.Getenv("FAKESLURM_CHILD") == "1" {
		// A grandchild left behind by the hang scenario: it must be killed
		// with the fake's process group.
		time.Sleep(time.Hour)
		return
	}
	os.Exit(run(filepath.Base(os.Args[0]), os.Args[1:]))
}

func run(name string, args []string) int {
	name = strings.TrimSuffix(name, ".exe")
	inv := invocation{Command: name, Args: args, PID: os.Getpid(), Env: map[string]string{}}
	for _, k := range loggedEnv {
		if v, ok := os.LookupEnv(k); ok {
			inv.Env[k] = v
		}
	}
	if name == "sbatch" && !slices.ContainsFunc(args, isScriptPath) {
		stdin, _ := io.ReadAll(os.Stdin)
		inv.StdinLen = len(stdin)
	}

	dir := os.Getenv("FAKESLURM_FIXTURES")
	if dir == "" {
		return fail(&inv, "FAKESLURM_FIXTURES is not set")
	}
	scenario := os.Getenv("FAKESLURM_SCENARIO")
	if scenario == "" {
		scenario = scenarioHealthy
	}
	if only := os.Getenv("FAKESLURM_SCENARIO_COMMANDS"); only != "" && !slices.Contains(strings.Split(only, ","), name) {
		scenario = scenarioHealthy
	}
	isVersion := slices.Contains(args, "--version") || slices.Contains(args, "-V")

	if scenario == scenarioHang && !isVersion {
		child := exec.Command(os.Args[0])
		child.Env = append(os.Environ(), "FAKESLURM_CHILD=1")
		if err := child.Start(); err == nil {
			inv.ChildPID = child.Process.Pid
		}
		logInvocation(&inv)
		time.Sleep(time.Hour)
		return 0
	}

	f := &fixtures{dir: dir}
	r, err := respond(f, name, args, scenario, isVersion)
	if err != nil {
		return fail(&inv, err.Error())
	}
	if r.fixture != "" {
		inv.Fixture = r.fixture
		if r, err = f.load(r.fixture); err != nil {
			return fail(&inv, err.Error())
		}
	}
	if scenario == scenarioMalformed && !isVersion {
		r.stdout = corrupt(r.stdout)
	}
	logInvocation(&inv)
	_, _ = os.Stdout.Write(r.stdout)
	_, _ = os.Stderr.Write(r.stderr)
	return r.code
}

func isScriptPath(a string) bool { return strings.HasPrefix(a, "/") }

// respond chooses the reply for one invocation.
func respond(f *fixtures, name string, args []string, scenario string, isVersion bool) (reply, error) {
	if isVersion {
		switch v := os.Getenv("FAKESLURM_VERSION"); v {
		case "":
			return reply{fixture: "version"}, nil
		case "fail":
			return reply{stderr: []byte(name + ": error: version unavailable\n"), code: 1}, nil
		default:
			return reply{stdout: []byte("slurm " + v + "\n")}, nil
		}
	}
	jsonOut := slices.Contains(args, "--json")
	pick := func(jsonName, textName string) reply {
		if jsonOut {
			return reply{fixture: jsonName}
		}
		return reply{fixture: textName}
	}

	switch scenario {
	case scenarioUnreachable:
		// Every command that talks to slurmctld fails as recorded with the
		// controller stopped. sacct talks to slurmdbd and still works.
		switch name {
		case "sinfo":
			return reply{fixture: "err-ctld-down-sinfo"}, nil
		case "squeue":
			return pick("err-ctld-down-squeue-json", "err-ctld-down-squeue"), nil
		case "scontrol":
			if len(args) > 0 && args[0] == "ping" {
				return reply{fixture: "err-ctld-down-ping"}, nil
			}
			return reply{fixture: "err-ctld-down-scontrol-json"}, nil
		case "sbatch", "scancel":
			// Not recorded: reuse squeue's stderr under this command's name.
			r, err := f.load("err-ctld-down-squeue")
			if err != nil {
				return r, err
			}
			r.stdout = nil
			r.stderr = []byte(strings.ReplaceAll(string(r.stderr), "squeue:", name+":"))
			return r, nil
		}
	case scenarioDBDDown:
		if name == "sacct" {
			return pick("err-sacct-dbd-down-json", "err-sacct-dbd-down"), nil
		}
	}

	switch name {
	case "sinfo":
		if node, ok := optionValue(args, "--nodes"); ok {
			return f.nodeOr("node-"+node+"-text", "err-sinfo-badnode"), nil
		}
		if jsonOut {
			return reply{fixture: "sinfo-json"}, nil
		}
		if slices.Contains(args, "-N") {
			return reply{fixture: "nodes-text"}, nil
		}
	case "squeue":
		if id, ok := optionValue(args, "--jobs"); ok {
			if capture := f.recorded("squeue", jsonOut, "-j", id); capture != "" {
				return reply{fixture: capture}, nil
			}
			return pick("err-squeue-badjob-json", "err-squeue-badjob"), nil
		}
		return pick("jobs-json", "jobs-text"), nil
	case "sacct":
		if _, ok := optionValue(args, "--endtime"); ok {
			return reply{fixture: "sacct-health"}, nil
		}
		if id, ok := optionValue(args, "--jobs"); ok {
			if capture := f.recorded("sacct", jsonOut, "-j", id); capture != "" {
				return reply{fixture: capture}, nil
			}
			if jsonOut {
				// Not recorded: what sacct --json prints for an unknown job.
				return reply{stdout: []byte(`{"jobs":[],"warnings":[],"errors":[]}` + "\n")}, nil
			}
			return reply{fixture: "err-sacct-badjob"}, nil
		}
		return pick("sacct-json", "sacct-text"), nil
	case "scontrol":
		switch {
		case len(args) > 0 && args[0] == "ping":
			return reply{fixture: "ping"}, nil
		case len(args) > 0 && args[0] == "update":
			node, _ := optionValue(args, "NodeName")
			return f.nodeOr("resume-ok", "err-update-badnode", node), nil
		case jsonOut && len(args) == 3 && args[1] == "show" && args[2] == "nodes":
			return reply{fixture: "nodes-json"}, nil
		case jsonOut && len(args) == 4 && args[1] == "show" && args[2] == "node":
			return f.nodeOr("node-"+args[3]+"-json", "err-scontrol-badnode"), nil
		case jsonOut && len(args) == 4 && args[1] == "show" && args[2] == "job":
			return reply{fixture: "scontrol-job-json"}, nil
		}
	case "sbatch":
		if p, _ := optionValue(args, "--partition"); p == "nosuch" {
			return reply{fixture: "err-sbatch-badpart"}, nil
		}
		if slices.Contains(args, "--parsable") {
			return reply{fixture: "sbatch-ok"}, nil
		}
	case "scancel":
		if len(args) == 1 {
			return reply{fixture: "scancel-ok"}, nil
		}
	}
	return reply{}, fmt.Errorf("unsupported invocation: %s %s", name, strings.Join(args, " "))
}

// optionValue returns the value of a --name=value or Name=value argument.
func optionValue(args []string, name string) (string, bool) {
	for _, a := range args {
		if v, ok := strings.CutPrefix(a, name+"="); ok {
			return v, true
		}
	}
	return "", false
}

// corrupt turns valid output into output a parser must reject: JSON is
// truncated, and text loses its field separators.
func corrupt(out []byte) []byte {
	s := strings.TrimSpace(string(out))
	if strings.HasPrefix(s, "{") {
		return []byte(s[:len(s)/2])
	}
	return []byte(strings.ReplaceAll(string(out), "|", " "))
}

type fixtures struct {
	dir      string
	commands []string // COMMANDS.txt lines, read on first use
}

// load reads a capture's stdout, stderr and exit code.
func (f *fixtures) load(name string) (reply, error) {
	base := filepath.Join(f.dir, name)
	out, err := os.ReadFile(base + ".out")
	if err != nil {
		return reply{}, fmt.Errorf("no recorded output %s in %s", name, f.dir)
	}
	r := reply{stdout: out}
	r.stderr, _ = os.ReadFile(base + ".err")
	if rc, err := os.ReadFile(base + ".rc"); err == nil {
		if _, err := fmt.Sscan(string(rc), &r.code); err != nil {
			return reply{}, fmt.Errorf("bad exit code in %s.rc", base)
		}
	}
	return r, nil
}

// nodeOr returns the named capture if it exists, else the fallback. With a
// node name, it checks for that node's capture instead (used by scontrol
// update, whose output does not depend on the node).
func (f *fixtures) nodeOr(capture, fallback string, node ...string) reply {
	check := capture
	if len(node) > 0 {
		check = "node-" + node[0] + "-text"
	}
	if _, err := os.Stat(filepath.Join(f.dir, check+".out")); err == nil {
		return reply{fixture: capture}
	}
	return reply{fixture: fallback}
}

// recorded finds a capture of command, with or without --json, whose
// recorded command line contains option followed by value (for example
// "-j 4"). Failure captures (err-*) are skipped.
func (f *fixtures) recorded(command string, jsonOut bool, option, value string) string {
	if f.commands == nil {
		file, err := os.Open(filepath.Join(f.dir, "COMMANDS.txt"))
		if err != nil {
			return ""
		}
		defer func() { _ = file.Close() }()
		sc := bufio.NewScanner(file)
		for sc.Scan() {
			f.commands = append(f.commands, sc.Text())
		}
	}
	for _, line := range f.commands {
		fields := strings.Fields(line)
		// name rc=N command args...
		if len(fields) < 3 || !strings.HasPrefix(fields[1], "rc=") || strings.HasPrefix(fields[0], "err-") {
			continue
		}
		cmdline := fields[2:]
		if cmdline[0] != command || slices.Contains(cmdline, "--json") != jsonOut {
			continue
		}
		for i := 1; i+1 < len(cmdline); i++ {
			if cmdline[i] == option && cmdline[i+1] == value {
				return fields[0]
			}
		}
	}
	return ""
}

func fail(inv *invocation, msg string) int {
	inv.Fixture = "error: " + msg
	logInvocation(inv)
	_, _ = fmt.Fprintf(os.Stderr, "fakeslurm: %s\n", msg)
	return 3
}

func logInvocation(inv *invocation) {
	path := os.Getenv("FAKESLURM_LOG")
	if path == "" {
		return
	}
	b, err := json.Marshal(inv)
	if err != nil {
		return
	}
	file, err := os.OpenFile(path, os.O_WRONLY|os.O_APPEND|os.O_CREATE, 0o600)
	if err != nil {
		return
	}
	defer func() { _ = file.Close() }()
	// One write per line: O_APPEND keeps concurrent invocations' lines whole.
	_, _ = file.Write(append(b, '\n'))
}
