// This Source Code Form is subject to the terms of the Mozilla Public
// License, v. 2.0. If a copy of the MPL was not distributed with this
// file, You can obtain one at https://mozilla.org/MPL/2.0/.

package slurm

import (
	"errors"
	"strings"
	"testing"
	"time"
)

func TestParseJSONMalformed(t *testing.T) {
	tests := []struct {
		name, in, wantErr string
	}{
		{"empty", "", "empty output"},
		{"whitespace", "  \n ", "empty output"},
		{"not an object", "[1,2]", "not a JSON object"},
		{"text", "slurm_load_jobs error: boom", "not a JSON object"},
		{"truncated", `{"jobs": [{"job_id": 1`, "invalid JSON"},
		{"wrong type", `{"jobs": 5, "nodes": "x"}`, "invalid JSON"},
		{"missing array", `{"meta": {}}`, "no "},
		{"reported errors", `{"errors": [{"description": "Invalid job id", "error": "x"}]}`, "Invalid job id"},
	}
	parsers := map[string]func([]byte) error{
		"nodes": func(b []byte) error { _, err := ParseNodesJSON(b); return err },
		"jobs":  func(b []byte) error { _, err := ParseJobsJSON(b, time.Now()); return err },
		"sacct": func(b []byte) error { _, err := ParseSacctJSON(b); return err },
	}
	for pname, parse := range parsers {
		for _, tt := range tests {
			err := parse([]byte(tt.in))
			if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
				t.Errorf("%s/%s: got %v, want %q", pname, tt.name, err, tt.wantErr)
			}
		}
	}
	if _, err := ParseJobsJSON([]byte(`{"errors":[{"error":"boom"}]}`), time.Now()); !errors.Is(err, errSlurmReported) {
		t.Errorf("reported errors not wrapped: %v", err)
	}
}

func TestParseJSONRecordProblems(t *testing.T) {
	if _, err := ParseNodesJSON([]byte(`{"nodes": [{"state": "IDLE"}]}`)); err == nil || !strings.Contains(err.Error(), "no name") {
		t.Errorf("nameless node: %v", err)
	}
	if _, err := ParseNodesJSON([]byte(`{"nodes": [5]}`)); err == nil {
		t.Error("non-object node accepted")
	}
	if _, err := ParseJobsJSON([]byte(`{"jobs": [{"name": "x"}]}`), time.Now()); err == nil || !strings.Contains(err.Error(), "no job_id") {
		t.Errorf("job without id: %v", err)
	}
	if _, err := ParseJobsJSON([]byte(`{"jobs": ["x"]}`), time.Now()); err == nil {
		t.Error("non-object job accepted")
	}
	if _, err := ParseSacctJSON([]byte(`{"jobs": [{}]}`)); err == nil {
		t.Error("sacct job without id accepted")
	}
	if _, err := ParseSacctJSON([]byte(`{"jobs": [null, 1]}`)); err == nil {
		t.Error("non-object sacct job accepted")
	}
}

func TestParseJSONMinimalAndOddValues(t *testing.T) {
	// Unknown fields, strings for numbers, missing optional fields and
	// objects where strings are expected must not break parsing.
	nodes, err := ParseNodesJSON([]byte(`{"nodes": [{"name": "n1", "state": "mixed", "state_flags": ["DRAIN"],
		"partitions": "a,b", "cpus": "8", "alloc_cpus": 2, "real_memory": {"set": true, "number": 64000},
		"free_memory": 1000, "reason": {"unexpected": "object"}, "future_field": [1, 2, 3]}]}`))
	if err != nil || len(nodes) != 1 {
		t.Fatalf("%v %+v", err, nodes)
	}
	n := nodes[0]
	if n.State != "MIXED+DRAIN" || n.CPUsTotal != 8 || n.CPUsAllocated != 2 || n.MemoryMB != 64000 ||
		*n.MemoryFreeMB != 1000 || n.Reason != "" || len(n.Partitions) != 2 {
		t.Errorf("%+v", n)
	}
	jobs, err := ParseJobsJSON([]byte(`{"jobs": [{"job_id": 9, "array_job_id": 8, "array_task_string": "1-5%2",
		"job_state": "PENDING", "time_limit": 4294967295}, {"job_id": 20, "het_job_id": 20, "het_job_offset": 1,
		"job_state": ["COMPLETED"], "start_time": 100, "end_time": 160, "exit_code": 256}]}`), time.Unix(1000, 0))
	if err != nil || len(jobs) != 2 {
		t.Fatalf("%v %+v", err, jobs)
	}
	if jobs[0].JobID != "8_[1-5%2]" || jobs[0].TimeLimit != "UNLIMITED" || jobs[0].ArrayTaskID != nil {
		t.Errorf("pending array: %+v", jobs[0])
	}
	if jobs[1].JobID != "20+1" || jobs[1].ElapsedSeconds != 60 || jobs[1].ExitCode != "1:0" {
		t.Errorf("het job: %+v", jobs[1])
	}
	empty, err := ParseJobsJSON([]byte(`{"jobs": []}`), time.Now())
	if err != nil || len(empty) != 0 {
		t.Errorf("empty: %v %v", err, empty)
	}
}

func TestParseTextMalformed(t *testing.T) {
	tests := []struct {
		name  string
		parse func([]byte) error
		in    string
		want  string
	}{
		{"nodes too few fields", nodesText, "c1|debug|idle", "expected 14 fields"},
		{"nodes empty name", nodesText, " |debug|idle|0/4/0/4|1000|1|0.1|c1|c1|(null)|(null)|root|Unknown|none", "empty node name"},
		{"nodes bad cpus", nodesText, "c1|debug|idle|0/4/0|1000|1|0.1|c1|c1|(null)|(null)|root|Unknown|none", "CPU state"},
		{"nodes cpus not numbers", nodesText, "c1|debug|idle|a/b/c/d|1000|1|0.1|c1|c1|(null)|(null)|root|Unknown|none", "not numbers"},
		{"nodes bad memory", nodesText, "c1|debug|idle|0/4/0/4|lots|1|0.1|c1|c1|(null)|(null)|root|Unknown|none", "memory"},
		{"jobs too few fields", jobsText, "1|1|1", "expected 17 fields"},
		{"jobs empty id", jobsText, "|1|1|N/A|u|(null)|p|RUNNING|0:01|UNLIMITED|1|1|N/A|N/A|c1|None|n", "empty job ID"},
		{"jobs bad raw id", jobsText, "1|x|1|N/A|u|(null)|p|RUNNING|0:01|UNLIMITED|1|1|N/A|N/A|c1|None|n", "raw job ID"},
		{"jobs bad node count", jobsText, "1|1|1|N/A|u|(null)|p|RUNNING|0:01|UNLIMITED|x|1|N/A|N/A|c1|None|n", "node count"},
		{"jobs bad cpus", jobsText, "1|1|1|N/A|u|(null)|p|RUNNING|0:01|UNLIMITED|1|x|N/A|N/A|c1|None|n", "CPUs"},
		{"sacct too few fields", sacctText, "1|1|u", "expected 18 fields"},
		{"sacct empty id", sacctText, "|1|u||p|COMPLETED|0:0|00:00:01|1|UNLIMITED|1|1|c1|N/A|N/A|N/A|None|n", "empty job ID"},
		{"sacct bad raw", sacctText, "1|x|u||p|COMPLETED|0:0|00:00:01|1|UNLIMITED|1|1|c1|N/A|N/A|N/A|None|n", "raw job ID"},
		{"sacct bad elapsed", sacctText, "1|1|u||p|COMPLETED|0:0|00:00:01|x|UNLIMITED|1|1|c1|N/A|N/A|N/A|None|n", "elapsed"},
		{"sacct bad nodes", sacctText, "1|1|u||p|COMPLETED|0:0|00:00:01|1|UNLIMITED|x|1|c1|N/A|N/A|N/A|None|n", "node count"},
		{"sacct bad cpus", sacctText, "1|1|u||p|COMPLETED|0:0|00:00:01|1|UNLIMITED|1|x|c1|N/A|N/A|N/A|None|n", "CPUs"},
		{"line too long", jobsText, strings.Repeat("x", maxLineLength+10), "reading output"},
	}
	for _, tt := range tests {
		err := tt.parse([]byte(tt.in))
		if err == nil || !strings.Contains(err.Error(), tt.want) {
			t.Errorf("%s: got %v, want %q", tt.name, err, tt.want)
		}
	}
}

func nodesText(b []byte) error { _, err := ParseNodesText(b, time.UTC); return err }
func jobsText(b []byte) error  { _, err := ParseJobsText(b, time.UTC); return err }
func sacctText(b []byte) error { _, err := ParseSacctText(b, time.UTC); return err }

func TestParseTextEmptyAndBlank(t *testing.T) {
	for _, in := range []string{"", "\n\n", "  \r\n"} {
		nodes, err := ParseNodesText([]byte(in), time.UTC)
		if err != nil || nodes == nil || len(nodes) != 0 {
			t.Errorf("nodes %q: %v %v", in, nodes, err)
		}
		jobs, err := ParseJobsText([]byte(in), time.UTC)
		if err != nil || jobs == nil || len(jobs) != 0 {
			t.Errorf("jobs %q: %v %v", in, jobs, err)
		}
		sj, err := ParseSacctText([]byte(in), time.UTC)
		if err != nil || sj == nil || len(sj) != 0 {
			t.Errorf("sacct %q: %v %v", in, sj, err)
		}
	}
}

func TestParseTextOddValues(t *testing.T) {
	// CRLF line endings, a default-partition star, "+" memory, N/A load.
	in := "n1|gpu*|mixed+drain|2/2/0/4|1000+|N/A|N/A|n1|10.0.0.1|a100,ib|gpu:4|alice|2026-12-18T03:15:29|reason|with|pipes\r\n"
	nodes, err := ParseNodesText([]byte(in), time.UTC)
	if err != nil || len(nodes) != 1 {
		t.Fatalf("%v %+v", err, nodes)
	}
	n := nodes[0]
	if n.State != "MIXED+DRAIN" || n.Partitions[0] != "gpu" || n.MemoryMB != 1000 || n.MemoryFreeMB != nil ||
		n.CPULoad != nil || n.Reason != "reason|with|pipes" || len(n.Features) != 2 || n.Gres != "gpu:4" {
		t.Errorf("%+v", n)
	}
	// Pending array tasks show a range in %K.
	jobs, err := ParseJobsText([]byte("7_[1-3]|7|7|[1-3]|u|acct|p|PENDING|0:00|5|1|1|2026-12-18T03:15:35|N/A||Priority|n\n"), time.UTC)
	if err != nil || jobs[0].ArrayJobID != 7 || jobs[0].ArrayTaskID != nil || jobs[0].TimeLimit != "00:05:00" || jobs[0].Account != "acct" {
		t.Errorf("%v %+v", err, jobs)
	}
}

func TestParseVersion(t *testing.T) {
	tests := map[string]string{
		"slurm 24.11.5\n":        "24.11.5",
		"slurm-wlm 21.08.5":      "21.08.5",
		"slurm 25.05.0-0rc1\n":   "25.05.0",
		"slurm 23.02\n":          "23.02",
		"slurm 20.11.9\nextra\n": "20.11.9",
	}
	for in, want := range tests {
		v, err := ParseVersion([]byte(in))
		if err != nil || v.Raw != want || v.String() != want {
			t.Errorf("ParseVersion(%q) = %+v, %v", in, v, err)
		}
	}
	for _, bad := range []string{"", "slurm", "version x.y", "99999999999999999999.1"} {
		if _, err := ParseVersion([]byte(bad)); err == nil {
			t.Errorf("ParseVersion(%q) accepted", bad)
		}
	}
	v := Version{Major: 23, Minor: 2}
	if !v.AtLeast(23, 2) || !v.AtLeast(22, 11) || v.AtLeast(23, 11) || v.AtLeast(24, 0) {
		t.Error("AtLeast wrong")
	}
}

func TestParsePing(t *testing.T) {
	up, sum, err := ParsePing([]byte("Slurmctld(primary) at ctl1 is DOWN\nSlurmctld(backup) at ctl2 is UP\n"))
	if err != nil || !up || sum != "primary controller ctl1 is DOWN; backup controller ctl2 is UP" {
		t.Errorf("%v %q %v", up, sum, err)
	}
	if _, _, err := ParsePing([]byte("garbage")); err == nil {
		t.Error("garbage accepted")
	}
}

func TestParseSbatch(t *testing.T) {
	for in, want := range map[string][2]string{"42\n": {"42", ""}, "43;c2": {"43", "c2"}, "noise\n44\n": {"44", ""}} {
		id, cl, err := ParseSbatch([]byte(in))
		if err != nil || id != want[0] || cl != want[1] {
			t.Errorf("%q: %q %q %v", in, id, cl, err)
		}
	}
	for _, bad := range []string{"", "\n", "Submitted batch job 5", "-1", "abc;x"} {
		if _, _, err := ParseSbatch([]byte(bad)); err == nil {
			t.Errorf("%q accepted", bad)
		}
	}
}
