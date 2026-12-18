// This Source Code Form is subject to the terms of the Mozilla Public
// License, v. 2.0. If a copy of the MPL was not distributed with this
// file, You can obtain one at https://mozilla.org/MPL/2.0/.

//go:build e2e

package e2e

import (
	"fmt"
	"os"
	"slices"
	"strings"
	"testing"
	"time"
)

// Live mode runs against the real Slurm commands on this machine. It is
// opt-in (SLURM_MCP_E2E_LIVE=1) and controlled by:
//
//	SLURM_MCP_E2E_PARTITION         enables job tests: submit, poll, cancel
//	SLURM_MCP_E2E_NODE              with SLURM_MCP_E2E_ALLOW_NODE_ADMIN=1,
//	SLURM_MCP_E2E_ALLOW_NODE_ADMIN  enables drain/resume tests on that node
//	SLURM_MCP_E2E_BINARY            a prebuilt slurm-mcp to test
//	SLURM_MCP_E2E_ARGS              extra slurm-mcp flags, space-separated
//
// The server runs with debug logging; when a test fails, its stderr is
// printed, which includes every Slurm command run with its arguments, exit
// code and stderr.

// livePoll bounds how long the job tests wait for state changes.
const livePoll = 3 * time.Minute

func requireLive(t *testing.T) {
	t.Helper()
	if !live {
		t.Skip("live test; set SLURM_MCP_E2E_LIVE=1 to run against the real Slurm commands")
	}
}

func startLive(t *testing.T, args ...string) *server {
	t.Helper()
	args = append([]string{"-log-level=debug"}, args...)
	args = append(args, strings.Fields(os.Getenv("SLURM_MCP_E2E_ARGS"))...)
	return startServer(t, os.Environ(), args...)
}

func TestLiveReadOnly(t *testing.T) {
	requireLive(t)
	s := startLive(t, "-read-only")

	var h healthOut
	s.mustCall("cluster_health", nil, &h)
	t.Logf("Slurm %s, %s parsing, controller %s (%s), accounting %s (%s), missing %v, text fallbacks %v",
		h.SlurmVersion, h.ParseMode, h.Controller.Status, h.Controller.Detail,
		h.Accounting.Status, h.Accounting.Detail, h.MissingCommands, h.TextFallbacks)
	if h.SlurmVersion == "" || h.Controller.Status != "up" {
		t.Fatalf("cluster not usable: %+v", h)
	}
	for _, c := range []string{"sinfo", "squeue", "scontrol"} {
		if slices.Contains(h.MissingCommands, c) {
			t.Errorf("%s not found", c)
		}
	}

	var nodes nodesOut
	s.mustCall("list_nodes", nil, &nodes)
	if nodes.Count == 0 {
		t.Fatal("no nodes")
	}
	for _, n := range nodes.Nodes {
		if n.Name == "" || n.BaseState == "" || n.State == "" {
			t.Errorf("incomplete node %+v", n)
		}
	}
	var one nodeOut
	s.mustCall("get_node", map[string]any{"name": nodes.Nodes[0].Name}, &one)
	if one.Node.Name != nodes.Nodes[0].Name {
		t.Errorf("get_node %+v", one.Node)
	}
	s.mustFail("get_node", map[string]any{"name": "slurm-mcp-no-such-node"}, "not found")

	var jobs jobsOut
	s.mustCall("list_jobs", nil, &jobs)
	t.Logf("%d nodes, %d active jobs", nodes.Count, jobs.Count)
	if h.Accounting.Status == "up" {
		var all jobsOut
		s.mustCall("list_jobs", map[string]any{"include_finished": true}, &all)
		if len(all.Warnings) != 0 {
			t.Errorf("warnings with accounting up: %v", all.Warnings)
		}
	}
	s.mustFail("get_job_status", map[string]any{"job_id": "4294967290"}, "not found")

	for _, uri := range []string{"slurm://cluster", "slurm://nodes", "slurm://nodes/" + nodes.Nodes[0].Name, "slurm://jobs"} {
		if _, err := s.read(uri); err != nil {
			t.Errorf("read %s: %v", uri, err)
		}
	}
}

func TestLiveJobs(t *testing.T) {
	requireLive(t)
	partition := os.Getenv("SLURM_MCP_E2E_PARTITION")
	if partition == "" {
		t.Skip("set SLURM_MCP_E2E_PARTITION to run job tests")
	}
	s := startLive(t)
	var h healthOut
	s.mustCall("cluster_health", nil, &h)
	accounting := h.Accounting.Status == "up"

	t.Run("submit, poll, cancel", func(t *testing.T) {
		var sub submitOut
		s.mustCall("submit_job", map[string]any{
			"script":     "#!/bin/sh\nsleep 300\n",
			"job_name":   "slurm-mcp-e2e-cancel",
			"partition":  partition,
			"nodes":      1,
			"ntasks":     1,
			"time_limit": "5",
			"output":     "/dev/null",
		}, &sub)
		if sub.JobID == "" {
			t.Fatal("no job ID")
		}
		t.Logf("submitted job %s", sub.JobID)
		cancelled := false
		t.Cleanup(func() {
			if !cancelled {
				s.call("cancel_job", map[string]any{"job_id": sub.JobID})
			}
		})

		st := waitForState(t, s, sub.JobID, "PENDING", "RUNNING")
		if st.Name != "slurm-mcp-e2e-cancel" {
			t.Errorf("job name %q", st.Name)
		}
		var c cancelOut
		s.mustCall("cancel_job", map[string]any{"job_id": sub.JobID}, &c)
		cancelled = true
		if c.PreviousState != "PENDING" && c.PreviousState != "RUNNING" {
			t.Errorf("cancel %+v", c)
		}
		if accounting {
			waitForState(t, s, sub.JobID, "CANCELLED")
		} else {
			waitForGone(t, s, sub.JobID)
		}
	})

	t.Run("run to completion", func(t *testing.T) {
		if !accounting {
			t.Skip("accounting (slurmdbd) is not available, so finished jobs cannot be checked")
		}
		var sub submitOut
		s.mustCall("submit_job", map[string]any{
			"script":     "#!/bin/sh\nhostname\n",
			"job_name":   "slurm-mcp-e2e-complete",
			"partition":  partition,
			"time_limit": "2",
			"output":     "/dev/null",
		}, &sub)
		t.Logf("submitted job %s", sub.JobID)
		t.Cleanup(func() { s.call("cancel_job", map[string]any{"job_id": sub.JobID}) })
		j := waitForState(t, s, sub.JobID, "COMPLETED")
		if j.ExitCode != "0:0" {
			t.Errorf("exit code %q", j.ExitCode)
		}
	})

	t.Run("rejected submission", func(t *testing.T) {
		s.mustFail("submit_job", map[string]any{
			"script": "#!/bin/sh\ntrue\n", "partition": "slurm-mcp-no-such-partition", "output": "/dev/null",
		}, "partition")
	})
}

// waitForState polls get_job_status until the job reaches one of states.
func waitForState(t *testing.T, s *server, id string, states ...string) job {
	t.Helper()
	deadline := time.Now().Add(livePoll)
	var last string
	for time.Now().Before(deadline) {
		res := s.call("get_job_status", map[string]any{"job_id": id})
		if res.IsError {
			last = resultText(res)
		} else {
			var out jobsOut
			decode(t, res.StructuredContent, &out)
			if len(out.Jobs) > 0 {
				last = out.Jobs[0].State
				if slices.Contains(states, out.Jobs[0].State) {
					return out.Jobs[0]
				}
			}
		}
		time.Sleep(2 * time.Second)
	}
	t.Fatalf("job %s did not reach %v within %s; last seen: %s", id, states, livePoll, last)
	return job{}
}

// waitForGone polls until the job has left the queue (without accounting
// there is no record of it afterwards).
func waitForGone(t *testing.T, s *server, id string) {
	t.Helper()
	deadline := time.Now().Add(livePoll)
	for time.Now().Before(deadline) {
		res := s.call("get_job_status", map[string]any{"job_id": id})
		if res.IsError && strings.Contains(resultText(res), "not") {
			return
		}
		if !res.IsError {
			var out jobsOut
			decode(t, res.StructuredContent, &out)
			if len(out.Jobs) > 0 && out.Jobs[0].State == "CANCELLED" {
				return
			}
		}
		time.Sleep(2 * time.Second)
	}
	t.Fatalf("job %s still active %s after cancelling", id, livePoll)
}

func TestLiveNodeAdmin(t *testing.T) {
	requireLive(t)
	name := os.Getenv("SLURM_MCP_E2E_NODE")
	if name == "" || os.Getenv("SLURM_MCP_E2E_ALLOW_NODE_ADMIN") != "1" {
		t.Skip("set SLURM_MCP_E2E_NODE and SLURM_MCP_E2E_ALLOW_NODE_ADMIN=1 to run the (destructive) node admin tests")
	}
	s := startLive(t, "-allow-node-admin")

	var before nodeOut
	s.mustCall("get_node", map[string]any{"name": name}, &before)
	// Never touch a node someone else took out of service: resuming it at
	// the end would undo their work.
	if slices.Contains(before.Node.Flags, "DRAIN") || before.Node.BaseState == "DOWN" {
		t.Skipf("node %s is already %s (reason %q); not touching it", name, before.Node.State, before.Node.Reason)
	}

	reason := fmt.Sprintf("slurm-mcp e2e test %s", time.Now().UTC().Format(time.RFC3339))
	drained := false
	t.Cleanup(func() {
		if !drained {
			return
		}
		// Always try to return the node to service, even after a failure.
		res := s.call("resume_node", map[string]any{"name": name})
		if res.IsError {
			t.Errorf("CLEANUP FAILED: node %s may still be drained (reason %q): %s\nresume it with: scontrol update NodeName=%s State=RESUME",
				name, reason, resultText(res), name)
		}
	})

	var action nodeActionOut
	s.mustCall("drain_node", map[string]any{"name": name, "reason": reason}, &action)
	drained = true
	if !slices.Contains(action.Node.Flags, "DRAIN") {
		t.Errorf("after drain_node: %+v", action.Node)
	}
	var after nodeOut
	s.mustCall("get_node", map[string]any{"name": name}, &after)
	if !slices.Contains(after.Node.Flags, "DRAIN") || after.Node.Reason != reason {
		t.Errorf("node not drained: %+v", after.Node)
	}
	var drainedNodes nodesOut
	s.mustCall("list_nodes", map[string]any{"state": "drain"}, &drainedNodes)
	if _, ok := drainedNodes.find(name); !ok {
		t.Errorf("node %s not listed with state=drain: %+v", name, drainedNodes)
	}

	s.mustCall("resume_node", map[string]any{"name": name}, &action)
	drained = false
	s.mustCall("get_node", map[string]any{"name": name}, &after)
	if slices.Contains(after.Node.Flags, "DRAIN") {
		t.Errorf("node still drained after resume: %+v", after.Node)
	}
}
