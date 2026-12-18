// This Source Code Form is subject to the terms of the Mozilla Public
// License, v. 2.0. If a copy of the MPL was not distributed with this
// file, You can obtain one at https://mozilla.org/MPL/2.0/.

package slurm

import (
	"bytes"
	"slices"
	"testing"
	"time"
)

func TestCommandBuilders(t *testing.T) {
	since := time.Date(2026, 12, 16, 19, 0, 0, 0, time.UTC)
	tests := []struct {
		name string
		got  Command
		want Command
	}{
		{"version", versionCmd(), Command{Name: "sinfo", Args: []string{"--version"}}},
		{"ping", pingCmd(), Command{Name: "scontrol", Args: []string{"ping"}}},
		{"nodes json", listNodesCmd(ModeJSON, NodeFilter{Partition: "debug", State: "IDLE"}),
			Command{Name: "scontrol", Args: []string{"--json", "show", "nodes"}}},
		{"nodes text", listNodesCmd(ModeText, NodeFilter{}),
			Command{Name: "sinfo", Args: []string{"-N", "-h", "-o", nodeFormat}}},
		{"nodes text partition", listNodesCmd(ModeText, NodeFilter{Partition: "debug"}),
			Command{Name: "sinfo", Args: []string{"-N", "-h", "--partition=debug", "-o", nodeFormat}}},
		{"node json", getNodeCmd(ModeJSON, "c1"), Command{Name: "scontrol", Args: []string{"--json", "show", "node", "c1"}}},
		{"node text", getNodeCmd(ModeText, "c1"), Command{Name: "sinfo", Args: []string{"-N", "-h", "--nodes=c1", "-o", nodeFormat}}},
		{"jobs json", listJobsCmd(ModeJSON, JobFilter{}), Command{Name: "squeue", Args: []string{"--json", "--all"}}},
		{"jobs text filtered", listJobsCmd(ModeText, JobFilter{User: "alice", Partition: "gpu", State: "RUNNING"}),
			Command{Name: "squeue", Args: []string{"-h", "--all", "--user=alice", "--partition=gpu", "--states=RUNNING", "-o", jobFormat}}},
		{"job json", getJobCmd(ModeJSON, "12_3"), Command{Name: "squeue", Args: []string{"--json", "--all", "--jobs=12_3"}}},
		{"job text", getJobCmd(ModeText, "12"), Command{Name: "squeue", Args: []string{"-h", "--all", "--jobs=12", "-o", jobFormat}}},
		{"sacct list json", sacctListCmd(ModeJSON, JobFilter{}, since),
			Command{Name: "sacct", Args: []string{"--json", "-X", "--allusers", "--starttime=2026-12-16T19:00:00"}}},
		{"sacct list text user", sacctListCmd(ModeText, JobFilter{User: "bob", Partition: "p", State: "FAILED"}, since),
			Command{Name: "sacct", Args: []string{"-n", "-P", "-X", "--user=bob", "--partition=p", "--state=FAILED", "--starttime=2026-12-16T19:00:00", "-o", sacctFields}}},
		{"sacct job json", sacctJobCmd(ModeJSON, "7"), Command{Name: "sacct", Args: []string{"--json", "-X", "--jobs=7"}}},
		{"sacct job text", sacctJobCmd(ModeText, "7"), Command{Name: "sacct", Args: []string{"-n", "-P", "-X", "--jobs=7", "-o", sacctFields}}},
		{"sacct health", sacctHealthCmd(since), Command{Name: "sacct", Args: []string{"-n", "-P", "-X", "--allusers",
			"--starttime=2026-12-16T19:00:00", "--endtime=2026-12-16T19:00:00", "-o", "JobID"}}},
		{"sbatch script", sbatchCmd(SubmitRequest{Script: "#!/bin/sh\nid\n"}),
			Command{Name: "sbatch", Args: []string{"--parsable"}, Stdin: []byte("#!/bin/sh\nid\n")}},
		{"sbatch full", sbatchCmd(SubmitRequest{ScriptPath: "/home/u/job.sh", JobName: "a b", Partition: "debug",
			Nodes: 2, NTasks: 8, TimeLimit: "1:00:00", WorkDir: "/home/u", Output: "out-%j.log"}),
			Command{Name: "sbatch", Args: []string{"--parsable", "--job-name=a b", "--partition=debug", "--nodes=2",
				"--ntasks=8", "--time=1:00:00", "--chdir=/home/u", "--output=out-%j.log", "/home/u/job.sh"}}},
		{"scancel", scancelCmd("12_3"), Command{Name: "scancel", Args: []string{"12_3"}}},
		{"drain", drainCmd("c1", "disk | replace"),
			Command{Name: "scontrol", Args: []string{"update", "NodeName=c1", "State=DRAIN", "Reason=disk | replace"}}},
		{"resume", resumeCmd("c1"), Command{Name: "scontrol", Args: []string{"update", "NodeName=c1", "State=RESUME"}}},
	}
	for _, tt := range tests {
		if tt.got.Name != tt.want.Name || !slices.Equal(tt.got.Args, tt.want.Args) || !bytes.Equal(tt.got.Stdin, tt.want.Stdin) {
			t.Errorf("%s:\n got  %s (stdin %q)\n want %s (stdin %q)", tt.name, tt.got, tt.got.Stdin, tt.want, tt.want.Stdin)
		}
	}
}

func TestSplitFields(t *testing.T) {
	f, ok := splitFields("a|b|c|d", 3)
	if !ok || !slices.Equal(f, []string{"a", "b", "c|d"}) {
		t.Errorf("got %q %v", f, ok)
	}
	if _, ok := splitFields("a|b", 3); ok {
		t.Error("too few fields accepted")
	}
}
