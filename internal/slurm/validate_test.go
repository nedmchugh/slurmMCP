// This Source Code Form is subject to the terms of the Mozilla Public
// License, v. 2.0. If a copy of the MPL was not distributed with this
// file, You can obtain one at https://mozilla.org/MPL/2.0/.

package slurm

import (
	"strings"
	"testing"
)

// injection holds hostile values that must be rejected wherever an
// identifier is expected.
var injection = []string{
	"",
	"node1; rm -rf /",
	"--flag",
	"-h",
	"$(reboot)",
	"`id`",
	"a b",
	"a\nb",
	"a\x00b",
	"node1|node2",
	"node[1-4]",
	"node1,node2",
	"../etc/passwd",
	"Reason=x",
	"name=value State=DOWN",
	"x'y",
	`x"y`,
	"ünïcode",
	strings.Repeat("a", 65),
}

func TestValidateJobID(t *testing.T) {
	for _, ok := range []string{"1", "1234", "1234_5", "1234_0", "99+0", "4294967294"} {
		if err := ValidateJobID(ok); err != nil {
			t.Errorf("ValidateJobID(%q) = %v", ok, err)
		}
	}
	bad := append([]string{"0", "01", "1234_", "_5", "1234_[1-3]", "1234_5_6", "12345678901", "1.5", "-1", "1234+", "1+2+3"}, injection...)
	for _, b := range bad {
		err := ValidateJobID(b)
		if err == nil {
			t.Errorf("ValidateJobID(%q) accepted", b)
		} else if !IsKind(err, KindInvalidInput) {
			t.Errorf("ValidateJobID(%q) kind = %v", b, KindOf(err))
		}
	}
}

func TestValidateNodeName(t *testing.T) {
	for _, ok := range []string{"c1", "node-001", "gpu.rack3_n7", "N1", strings.Repeat("a", 64)} {
		if err := ValidateNodeName(ok); err != nil {
			t.Errorf("ValidateNodeName(%q) = %v", ok, err)
		}
	}
	for _, b := range append([]string{"-node", ".hidden", "_x"}, injection...) {
		if err := ValidateNodeName(b); err == nil {
			t.Errorf("ValidateNodeName(%q) accepted", b)
		}
	}
}

func TestValidatePartition(t *testing.T) {
	for _, ok := range []string{"debug", "gpu-long", "p.1"} {
		if err := ValidatePartition(ok); err != nil {
			t.Errorf("ValidatePartition(%q) = %v", ok, err)
		}
	}
	for _, b := range append([]string{"debug*"}, injection...) {
		if err := ValidatePartition(b); err == nil {
			t.Errorf("ValidatePartition(%q) accepted", b)
		}
	}
}

func TestValidateUser(t *testing.T) {
	for _, ok := range []string{"alice", "jane.doe", "jdoe@example.org", "_svc", "u1001", "a-b"} {
		if err := ValidateUser(ok); err != nil {
			t.Errorf("ValidateUser(%q) = %v", ok, err)
		}
	}
	for _, b := range append([]string{"-alice", "@x"}, injection...) {
		if err := ValidateUser(b); err == nil {
			t.Errorf("ValidateUser(%q) accepted", b)
		}
	}
}

func TestStateFilters(t *testing.T) {
	if s, err := ValidateNodeStateFilter(" drained "); err != nil || s != "DRAINED" {
		t.Errorf("node filter: %q %v", s, err)
	}
	if s, err := ValidateJobStateFilter("running"); err != nil || s != "RUNNING" {
		t.Errorf("job filter: %q %v", s, err)
	}
	for _, b := range append([]string{"sleepy", "RUNNING,PENDING"}, injection[1:]...) {
		if _, err := ValidateNodeStateFilter(b); err == nil {
			t.Errorf("node filter %q accepted", b)
		}
		if _, err := ValidateJobStateFilter(b); err == nil {
			t.Errorf("job filter %q accepted", b)
		}
	}
}

func TestValidateReason(t *testing.T) {
	if r, err := ValidateReason("  disk | replace; ticket=123  "); err != nil || r != "disk | replace; ticket=123" {
		t.Errorf("got %q %v", r, err)
	}
	for _, b := range []string{"", "   ", "a\nb", "a\rb", "x\x00", "\xff\xfe", strings.Repeat("r", MaxReasonLength+1)} {
		if _, err := ValidateReason(b); err == nil {
			t.Errorf("ValidateReason(%q) accepted", b)
		}
	}
	if _, err := ValidateReason(strings.Repeat("r", MaxReasonLength)); err != nil {
		t.Errorf("max-length reason rejected: %v", err)
	}
}

func TestValidateSubmit(t *testing.T) {
	valid := SubmitRequest{
		Script: "#!/bin/bash\nhostname\n", JobName: "my job", Partition: "debug",
		Nodes: 1, NTasks: 4, TimeLimit: "1-00:00:00", WorkDir: "/home/u", Output: "out-%j.txt",
	}
	if err := ValidateSubmit(valid); err != nil {
		t.Fatalf("valid request rejected: %v", err)
	}
	for _, tl := range []string{"5", "10:00", "01:00:00", "2-12", "2-12:30", "2-12:30:00", "UNLIMITED", "infinite"} {
		r := valid
		r.TimeLimit = tl
		if err := ValidateSubmit(r); err != nil {
			t.Errorf("time limit %q rejected: %v", tl, err)
		}
	}
	if err := ValidateSubmit(SubmitRequest{ScriptPath: "/home/u/job.sh"}); err != nil {
		t.Errorf("script path rejected: %v", err)
	}

	mod := func(f func(*SubmitRequest)) SubmitRequest {
		r := valid
		f(&r)
		return r
	}
	bad := map[string]SubmitRequest{
		"neither script":    {},
		"both scripts":      mod(func(r *SubmitRequest) { r.ScriptPath = "/x.sh" }),
		"no shebang":        mod(func(r *SubmitRequest) { r.Script = "hostname" }),
		"nul in script":     mod(func(r *SubmitRequest) { r.Script = "#!/bin/sh\x00" }),
		"invalid utf8":      mod(func(r *SubmitRequest) { r.Script = "#!/bin/sh\n\xff" }),
		"huge script":       mod(func(r *SubmitRequest) { r.Script = "#!" + strings.Repeat("x", MaxScriptBytes) }),
		"relative path":     {ScriptPath: "job.sh"},
		"dash path":         {ScriptPath: "-job.sh"},
		"newline path":      {ScriptPath: "/a\nb"},
		"name newline":      mod(func(r *SubmitRequest) { r.JobName = "a\nb" }),
		"long name":         mod(func(r *SubmitRequest) { r.JobName = strings.Repeat("n", MaxJobNameLength+1) }),
		"bad partition":     mod(func(r *SubmitRequest) { r.Partition = "debug; rm -rf /" }),
		"negative nodes":    mod(func(r *SubmitRequest) { r.Nodes = -1 }),
		"too many nodes":    mod(func(r *SubmitRequest) { r.Nodes = MaxNodeCount + 1 }),
		"negative tasks":    mod(func(r *SubmitRequest) { r.NTasks = -2 }),
		"bad time":          mod(func(r *SubmitRequest) { r.TimeLimit = "1 hour" }),
		"flag time":         mod(func(r *SubmitRequest) { r.TimeLimit = "--wrap=id" }),
		"relative workdir":  mod(func(r *SubmitRequest) { r.WorkDir = "tmp" }),
		"dash output":       mod(func(r *SubmitRequest) { r.Output = "--wrap" }),
		"control in output": mod(func(r *SubmitRequest) { r.Output = "a\tb" }),
		"long workdir":      mod(func(r *SubmitRequest) { r.WorkDir = "/" + strings.Repeat("d", MaxPathLength) }),
	}
	for name, r := range bad {
		if err := ValidateSubmit(r); err == nil {
			t.Errorf("%s: accepted", name)
		} else if !IsKind(err, KindInvalidInput) {
			t.Errorf("%s: kind %v", name, KindOf(err))
		}
	}
}

func TestClip(t *testing.T) {
	long := strings.Repeat("é", 100)
	if c := clip(long); len(c) > 90 || !strings.HasSuffix(c, "...") {
		t.Errorf("clip = %q", c)
	}
	if clip("short") != "short" {
		t.Error("clip changed a short string")
	}
}
