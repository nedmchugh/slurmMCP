// This Source Code Form is subject to the terms of the Mozilla Public
// License, v. 2.0. If a copy of the MPL was not distributed with this
// file, You can obtain one at https://mozilla.org/MPL/2.0/.

package mcpserver

import (
	"regexp"
	"strings"
	"testing"

	"github.com/nedmchugh/slurmMCP/internal/slurm"
)

// TestSchemaRejectsBadInput checks that the input schemas stop invalid and
// hostile arguments before the Slurm client is called.
func TestSchemaRejectsBadInput(t *testing.T) {
	tests := []struct {
		tool string
		args map[string]any
	}{
		{ToolGetJobStatus, map[string]any{}},
		{ToolGetJobStatus, map[string]any{"job_id": "abc"}},
		{ToolGetJobStatus, map[string]any{"job_id": "0"}},
		{ToolGetJobStatus, map[string]any{"job_id": "--help"}},
		{ToolGetJobStatus, map[string]any{"job_id": "1; rm -rf /"}},
		{ToolGetJobStatus, map[string]any{"job_id": 7}},
		{ToolGetJobStatus, map[string]any{"job_id": "7", "extra": true}},
		{ToolCancelJob, map[string]any{"job_id": "1,2"}},
		{ToolCancelJob, map[string]any{"job_id": "7 8"}},
		{ToolGetNode, map[string]any{"name": "c[1-4]"}},
		{ToolGetNode, map[string]any{"name": "-c1"}},
		{ToolGetNode, map[string]any{"name": "c1 State=RESUME"}},
		{ToolGetNode, map[string]any{"name": strings.Repeat("a", 65)}},
		{ToolListNodes, map[string]any{"state": "sleepy"}},
		{ToolListNodes, map[string]any{"partition": "$(id)"}},
		{ToolListJobs, map[string]any{"user": "a b"}},
		{ToolListJobs, map[string]any{"state": "RUNNING,PENDING"}},
		{ToolListJobs, map[string]any{"finished_within_hours": 0}},
		{ToolListJobs, map[string]any{"finished_within_hours": 10000}},
		{ToolListJobs, map[string]any{"include_finished": "yes"}},
		{ToolSubmitJob, map[string]any{"script_path": "relative/job.sh"}},
		{ToolSubmitJob, map[string]any{"script": "#!/bin/sh\n", "nodes": 0}},
		{ToolSubmitJob, map[string]any{"script": "#!/bin/sh\n", "ntasks": -1}},
		{ToolSubmitJob, map[string]any{"script": "#!/bin/sh\n", "time_limit": "1 hour"}},
		{ToolSubmitJob, map[string]any{"script": "#!/bin/sh\n", "output": "--wrap=x"}},
		{ToolSubmitJob, map[string]any{"script": "#!/bin/sh\n", "working_directory": "tmp"}},
		{ToolSubmitJob, map[string]any{"script": "#!/bin/sh\n", "partition": "a=b"}},
		{ToolSubmitJob, map[string]any{"script": strings.Repeat("x", slurm.MaxScriptBytes+1)}},
		{ToolDrainNode, map[string]any{"name": "c1"}},
		{ToolDrainNode, map[string]any{"name": "c1", "reason": "   "}},
		{ToolDrainNode, map[string]any{"name": "c1", "reason": strings.Repeat("r", slurm.MaxReasonLength+1)}},
		{ToolResumeNode, map[string]any{"name": "c1 c2"}},
	}
	fc := sampleClient()
	h := newHarness(t, fc, Options{AllowNodeAdmin: true})
	for _, tt := range tests {
		res := h.call(tt.tool, tt.args)
		if !res.IsError {
			t.Errorf("%s %v: accepted", tt.tool, tt.args)
		} else if !strings.Contains(text(res), "validating") {
			t.Errorf("%s %v: unexpected error %q", tt.tool, tt.args, text(res))
		}
	}
	if len(fc.calls) != 0 {
		t.Errorf("client called with invalid input: %v", fc.calls)
	}
}

func TestSchemaAcceptsValidInput(t *testing.T) {
	tests := []struct {
		tool string
		args map[string]any
	}{
		{ToolGetJobStatus, map[string]any{"job_id": "1234_5"}},
		{ToolGetJobStatus, map[string]any{"job_id": "1234+1"}},
		{ToolListNodes, map[string]any{"state": "DRAINED"}},
		{ToolListNodes, map[string]any{"state": "idle"}},
		{ToolListJobs, map[string]any{"state": "pending", "user": "first.last@example"}},
		{ToolSubmitJob, map[string]any{"script": "#!/bin/sh\n", "time_limit": "unlimited"}},
		{ToolSubmitJob, map[string]any{"script": "#!/bin/sh\n", "time_limit": "90"}},
		{ToolSubmitJob, map[string]any{"script": "#!/bin/sh\n", "time_limit": "2-12"}},
	}
	h := newHarness(t, sampleClient(), Options{})
	for _, tt := range tests {
		res := h.call(tt.tool, tt.args)
		if res.IsError && strings.Contains(text(res), "validating") {
			t.Errorf("%s %v: rejected: %s", tt.tool, tt.args, text(res))
		}
	}
}

// TestSchemaPatternsMatchSlurmValidation checks that the published
// patterns compile and agree with the Slurm layer on a set of values, so
// the schema never accepts what the client rejects or the reverse.
func TestSchemaPatternsMatchSlurmValidation(t *testing.T) {
	values := []string{"1", "1234_5", "1+0", "0", "-1", "a", "c1", "node-01.x", "-x", "a b", "a=b", "user@x", "_svc", ""}
	check := func(name string, prop string, validate func(string) error) {
		re := regexp.MustCompile(prop)
		for _, v := range values {
			if re.MatchString(v) != (validate(v) == nil) {
				t.Errorf("%s: schema and validator disagree on %q", name, v)
			}
		}
	}
	check("job_id", jobIDProp.Pattern, slurm.ValidateJobID)
	check("node", nodeNameProp.Pattern, slurm.ValidateNodeName)
	check("partition", partitionProp.Pattern, slurm.ValidatePartition)
	check("user", userProp.Pattern, slurm.ValidateUser)

	timeRE := regexp.MustCompile(submitJobSchema().Properties["time_limit"].Pattern)
	for _, v := range []string{"5", "10:30", "1:00:00", "1-0", "1-00:00", "1-00:00:00", "UNLIMITED", "unlimited", "infinite"} {
		if !timeRE.MatchString(v) {
			t.Errorf("time_limit pattern rejects %q", v)
		}
		if err := slurm.ValidateSubmit(slurm.SubmitRequest{Script: "#!/bin/sh\n", TimeLimit: v}); err != nil {
			t.Errorf("ValidateSubmit rejects %q: %v", v, err)
		}
	}
	for _, v := range []string{"1h", "1-", "-1", "1:2:3:4"} {
		if timeRE.MatchString(v) {
			t.Errorf("time_limit pattern accepts %q", v)
		}
	}
}
