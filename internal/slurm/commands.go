// This Source Code Form is subject to the terms of the Mozilla Public
// License, v. 2.0. If a copy of the MPL was not distributed with this
// file, You can obtain one at https://mozilla.org/MPL/2.0/.

package slurm

import (
	"strconv"
	"strings"
	"time"
)

// Parsing modes.
const (
	ModeJSON = "json"
	ModeText = "text"
)

// Text-mode output formats. Fields are separated by "|"; the one free-text
// field that may itself contain "|" (node reason, job name) is always last,
// and lines are split with a field limit so it stays intact.
//
// deploy/test-cluster/capture-fixtures.sh uses the same strings; a test
// checks they agree.
const (
	// sinfo -N -o: node, partition, long state, CPUs A/I/O/T, memory, free
	// memory, CPU load, hostname, address, features, gres, reason user,
	// reason time, reason.
	nodeFormat       = "%N|%R|%T|%C|%m|%e|%O|%n|%o|%f|%G|%u|%H|%E"
	nodeFormatFields = 14

	// squeue -o: job ID, raw job ID, array job ID, array task ID, user,
	// account, partition, state, elapsed, time limit, node count, CPUs,
	// submit time, start time, nodes, reason, name.
	jobFormat       = "%i|%A|%F|%K|%u|%a|%P|%T|%M|%l|%D|%C|%V|%S|%N|%r|%j"
	jobFormatFields = 17

	// sacct -o (with -P, which separates fields with "|").
	sacctFields      = "JobID,JobIDRaw,User,Account,Partition,State,ExitCode,Elapsed,ElapsedRaw,Timelimit,NNodes,NCPUS,NodeList,Submit,Start,End,Reason,JobName"
	sacctFieldsCount = 18
)

// sacctTimeLayout formats -S/-E arguments for sacct.
const sacctTimeLayout = "2006-01-02T15:04:05"

// NodeFilter selects nodes in ListNodes. Empty fields match everything.
type NodeFilter struct {
	Partition string
	// State matches the base state, a flag, or DRAINED/DRAINING; see
	// NodeStateFilters.
	State string
}

// JobFilter selects jobs in ListJobs. Empty fields match everything.
type JobFilter struct {
	User      string
	Partition string
	State     string
	// IncludeFinished adds jobs that finished within Since, from sacct.
	IncludeFinished bool
	// Since is how far back to look for finished jobs; zero means
	// DefaultFinishedWindow.
	Since time.Duration
}

// DefaultFinishedWindow is how far back ListJobs looks for finished jobs
// when JobFilter.Since is zero.
const DefaultFinishedWindow = 24 * time.Hour

func versionCmd() Command { return Command{Name: cmdSinfo, Args: []string{"--version"}} }

func pingCmd() Command { return Command{Name: cmdScontrol, Args: []string{"ping"}} }

func listNodesCmd(mode string, f NodeFilter) Command {
	if mode == ModeJSON {
		// scontrol's "nodes" array has the same shape in every release with
		// --json; sinfo --json changed shape (to grouped "sinfo" records)
		// between releases. Filters are applied after parsing.
		return Command{Name: cmdScontrol, Args: []string{"--json", "show", "nodes"}}
	}
	args := []string{"-N", "-h"}
	if f.Partition != "" {
		args = append(args, "--partition="+f.Partition)
	}
	return Command{Name: cmdSinfo, Args: append(args, "-o", nodeFormat)}
}

func getNodeCmd(mode, name string) Command {
	if mode == ModeJSON {
		return Command{Name: cmdScontrol, Args: []string{"--json", "show", "node", name}}
	}
	return Command{Name: cmdSinfo, Args: []string{"-N", "-h", "--nodes=" + name, "-o", nodeFormat}}
}

func listJobsCmd(mode string, f JobFilter) Command {
	args := []string{}
	if mode == ModeJSON {
		args = append(args, "--json")
	} else {
		args = append(args, "-h")
	}
	args = append(args, "--all")
	if f.User != "" {
		args = append(args, "--user="+f.User)
	}
	if f.Partition != "" {
		args = append(args, "--partition="+f.Partition)
	}
	if f.State != "" {
		args = append(args, "--states="+f.State)
	}
	if mode != ModeJSON {
		args = append(args, "-o", jobFormat)
	}
	return Command{Name: cmdSqueue, Args: args}
}

func getJobCmd(mode, id string) Command {
	if mode == ModeJSON {
		return Command{Name: cmdSqueue, Args: []string{"--json", "--all", "--jobs=" + id}}
	}
	return Command{Name: cmdSqueue, Args: []string{"-h", "--all", "--jobs=" + id, "-o", jobFormat}}
}

func sacctListCmd(mode string, f JobFilter, since time.Time) Command {
	args := []string{}
	if mode == ModeJSON {
		args = append(args, "--json")
	} else {
		args = append(args, "-n", "-P")
	}
	args = append(args, "-X")
	if f.User != "" {
		args = append(args, "--user="+f.User)
	} else {
		args = append(args, "--allusers")
	}
	if f.Partition != "" {
		args = append(args, "--partition="+f.Partition)
	}
	if f.State != "" {
		args = append(args, "--state="+f.State)
	}
	args = append(args, "--starttime="+since.Format(sacctTimeLayout))
	if mode != ModeJSON {
		args = append(args, "-o", sacctFields)
	}
	return Command{Name: cmdSacct, Args: args}
}

func sacctJobCmd(mode, id string) Command {
	if mode == ModeJSON {
		return Command{Name: cmdSacct, Args: []string{"--json", "-X", "--jobs=" + id}}
	}
	return Command{Name: cmdSacct, Args: []string{"-n", "-P", "-X", "--jobs=" + id, "-o", sacctFields}}
}

// sacctHealthCmd is a cheap query (an empty time window) that still needs
// slurmdbd, used to check accounting is up.
func sacctHealthCmd(now time.Time) Command {
	t := now.Format(sacctTimeLayout)
	return Command{Name: cmdSacct, Args: []string{"-n", "-P", "-X", "--allusers", "--starttime=" + t, "--endtime=" + t, "-o", "JobID"}}
}

// sbatchCmd builds the sbatch invocation. Options are passed as single
// "--name=value" arguments so a value can never be taken as another option.
func sbatchCmd(r SubmitRequest) Command {
	args := []string{"--parsable"}
	if r.JobName != "" {
		args = append(args, "--job-name="+r.JobName)
	}
	if r.Partition != "" {
		args = append(args, "--partition="+r.Partition)
	}
	if r.Nodes > 0 {
		args = append(args, "--nodes="+strconv.Itoa(r.Nodes))
	}
	if r.NTasks > 0 {
		args = append(args, "--ntasks="+strconv.Itoa(r.NTasks))
	}
	if r.TimeLimit != "" {
		args = append(args, "--time="+r.TimeLimit)
	}
	if r.WorkDir != "" {
		args = append(args, "--chdir="+r.WorkDir)
	}
	if r.Output != "" {
		args = append(args, "--output="+r.Output)
	}
	cmd := Command{Name: cmdSbatch}
	if r.ScriptPath != "" {
		args = append(args, r.ScriptPath)
	} else {
		// With no script argument sbatch reads the script from stdin.
		cmd.Stdin = []byte(r.Script)
	}
	cmd.Args = args
	return cmd
}

func scancelCmd(id string) Command { return Command{Name: cmdScancel, Args: []string{id}} }

func drainCmd(node, reason string) Command {
	return Command{Name: cmdScontrol, Args: []string{"update", "NodeName=" + node, "State=DRAIN", "Reason=" + reason}}
}

func resumeCmd(node string) Command {
	return Command{Name: cmdScontrol, Args: []string{"update", "NodeName=" + node, "State=RESUME"}}
}

// splitFields splits one text-mode line into exactly n fields, or returns
// ok=false. The last field keeps any further separators.
func splitFields(line string, n int) ([]string, bool) {
	f := strings.SplitN(line, "|", n)
	return f, len(f) == n
}
