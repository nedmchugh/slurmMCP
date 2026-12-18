// This Source Code Form is subject to the terms of the Mozilla Public
// License, v. 2.0. If a copy of the MPL was not distributed with this
// file, You can obtain one at https://mozilla.org/MPL/2.0/.

package mcpserver

import (
	"bytes"
	"context"
	"encoding/json"
	"log/slog"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/nedmchugh/slurmMCP/internal/slurm"
)

// fakeClient records calls and returns canned results. A nil error field
// means success.
type fakeClient struct {
	mu    sync.Mutex
	calls []string

	nodes     []slurm.Node
	nodesErr  error
	jobs      slurm.JobList
	jobsErr   error
	health    slurm.Health
	submitErr error
	actionErr error

	lastNodeFilter slurm.NodeFilter
	lastJobFilter  slurm.JobFilter
	lastSubmit     slurm.SubmitRequest
	lastReason     string
}

func (f *fakeClient) record(call string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, call)
}

func (f *fakeClient) ListNodes(_ context.Context, fl slurm.NodeFilter) ([]slurm.Node, error) {
	f.record("ListNodes")
	f.lastNodeFilter = fl
	return f.nodes, f.nodesErr
}

func (f *fakeClient) GetNode(_ context.Context, name string) (slurm.Node, error) {
	f.record("GetNode " + name)
	if f.nodesErr != nil {
		return slurm.Node{}, f.nodesErr
	}
	for _, n := range f.nodes {
		if n.Name == name {
			return n, nil
		}
	}
	return slurm.Node{}, &slurm.Error{Kind: slurm.KindNotFound, Msg: "node " + name + " not found"}
}

func (f *fakeClient) ListJobs(_ context.Context, fl slurm.JobFilter) (slurm.JobList, error) {
	f.record("ListJobs")
	f.lastJobFilter = fl
	return f.jobs, f.jobsErr
}

func (f *fakeClient) GetJob(_ context.Context, id string) (slurm.JobList, error) {
	f.record("GetJob " + id)
	if f.jobsErr != nil {
		return slurm.JobList{}, f.jobsErr
	}
	var out slurm.JobList
	for _, j := range f.jobs.Jobs {
		if j.JobID == id || strconv.FormatInt(j.ArrayJobID, 10) == id {
			out.Jobs = append(out.Jobs, j)
		}
	}
	if len(out.Jobs) == 0 {
		return out, &slurm.Error{Kind: slurm.KindNotFound, Msg: "job " + id + " not found"}
	}
	out.Warnings = f.jobs.Warnings
	return out, nil
}

func (f *fakeClient) Health(context.Context) slurm.Health {
	f.record("Health")
	return f.health
}

func (f *fakeClient) SubmitJob(_ context.Context, r slurm.SubmitRequest) (slurm.SubmitResult, error) {
	f.record("SubmitJob")
	f.lastSubmit = r
	if f.submitErr != nil {
		return slurm.SubmitResult{}, f.submitErr
	}
	return slurm.SubmitResult{JobID: "42", Warnings: []string{"sbatch: warning: x"}}, nil
}

func (f *fakeClient) CancelJob(_ context.Context, id string) (slurm.CancelResult, error) {
	f.record("CancelJob " + id)
	if f.actionErr != nil {
		return slurm.CancelResult{}, f.actionErr
	}
	return slurm.CancelResult{JobID: id, PreviousState: "RUNNING", Message: "cancelled job " + id}, nil
}

func (f *fakeClient) DrainNode(_ context.Context, name, reason string) (slurm.NodeActionResult, error) {
	f.record("DrainNode " + name)
	f.lastReason = reason
	if f.actionErr != nil {
		return slurm.NodeActionResult{}, f.actionErr
	}
	return slurm.NodeActionResult{Node: slurm.Node{Name: name, State: "IDLE+DRAIN"}, Message: "drained node " + name}, nil
}

func (f *fakeClient) ResumeNode(_ context.Context, name string) (slurm.NodeActionResult, error) {
	f.record("ResumeNode " + name)
	if f.actionErr != nil {
		return slurm.NodeActionResult{}, f.actionErr
	}
	return slurm.NodeActionResult{Node: slurm.Node{Name: name, State: "IDLE"}, Message: "resumed node " + name}, nil
}

func sampleClient() *fakeClient {
	return &fakeClient{
		nodes: []slurm.Node{
			{Name: "c1", State: "IDLE", BaseState: "IDLE", Partitions: []string{"debug"}, CPUsTotal: 4, MemoryMB: 1000},
			{Name: "c2", State: "DOWN+NOT_RESPONDING", BaseState: "DOWN", Partitions: []string{"debug", "long"},
				CPUsTotal: 4, Reason: "slurmd not running"},
		},
		jobs: slurm.JobList{Jobs: []slurm.Job{
			{JobID: "7", Name: "sim", User: "alice", State: "RUNNING", Elapsed: "00:05:00", ElapsedSeconds: 300, Nodes: "c1"},
			{JobID: "8", Name: "wait", User: "alice", State: "PENDING", Reason: "Resources"},
			{JobID: "5_1", ArrayJobID: 5, Name: "arr", State: "FAILED", ExitCode: "3:0", Elapsed: "00:00:01", ElapsedSeconds: 1},
		}},
		health: slurm.Health{
			SlurmVersion: "24.11.5", ParseMode: "json",
			Controller: slurm.ServiceStatus{Status: slurm.StatusUp},
			Accounting: slurm.ServiceStatus{Status: slurm.StatusDown, Detail: "slurmdbd unreachable"},
		},
	}
}

type harness struct {
	t      *testing.T
	client *fakeClient
	cs     *mcp.ClientSession
	logs   *bytes.Buffer
}

func newHarness(t *testing.T, fc *fakeClient, opts Options) *harness {
	t.Helper()
	ctx := context.Background()
	logs := &bytes.Buffer{}
	opts.Client = fc
	opts.Version = "v0.0.0-test"
	opts.Logger = slog.New(slog.NewTextHandler(&syncWriter{w: logs}, &slog.HandlerOptions{Level: slog.LevelDebug}))
	server := New(opts)
	st, ct := mcp.NewInMemoryTransports()
	ss, err := server.Connect(ctx, st, nil)
	if err != nil {
		t.Fatalf("server connect: %v", err)
	}
	t.Cleanup(func() { _ = ss.Close() })
	client := mcp.NewClient(&mcp.Implementation{Name: "test", Version: "v0"}, nil)
	cs, err := client.Connect(ctx, ct, nil)
	if err != nil {
		t.Fatalf("client connect: %v", err)
	}
	t.Cleanup(func() { _ = cs.Close() })
	return &harness{t: t, client: fc, cs: cs, logs: logs}
}

type syncWriter struct {
	mu sync.Mutex
	w  *bytes.Buffer
}

func (s *syncWriter) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.w.Write(p)
}

func (s *syncWriter) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.w.String()
}

// call invokes a tool and returns the result, failing on protocol errors.
func (h *harness) call(name string, args map[string]any) *mcp.CallToolResult {
	h.t.Helper()
	res, err := h.cs.CallTool(context.Background(), &mcp.CallToolParams{Name: name, Arguments: args})
	if err != nil {
		h.t.Fatalf("CallTool(%s): %v", name, err)
	}
	return res
}

func text(res *mcp.CallToolResult) string {
	var parts []string
	for _, c := range res.Content {
		if t, ok := c.(*mcp.TextContent); ok {
			parts = append(parts, t.Text)
		}
	}
	return strings.Join(parts, "\n")
}

// structured decodes the structured content into v.
func structured(t *testing.T, res *mcp.CallToolResult, v any) {
	t.Helper()
	b, err := json.Marshal(res.StructuredContent)
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(b, v); err != nil {
		t.Fatalf("decoding %s: %v", b, err)
	}
}

func (h *harness) toolNames() []string {
	h.t.Helper()
	res, err := h.cs.ListTools(context.Background(), nil)
	if err != nil {
		h.t.Fatal(err)
	}
	var names []string
	for _, tl := range res.Tools {
		names = append(names, tl.Name)
	}
	slices.Sort(names)
	return names
}

func TestInitialize(t *testing.T) {
	h := newHarness(t, sampleClient(), Options{})
	info := h.cs.InitializeResult().ServerInfo
	if info.Name != ServerName || info.Version != "v0.0.0-test" {
		t.Errorf("server info = %+v", info)
	}
	if !strings.Contains(h.cs.InitializeResult().Instructions, "drain_node, resume_node) is disabled") {
		t.Errorf("instructions: %s", h.cs.InitializeResult().Instructions)
	}
}

func TestNewWithoutLogger(t *testing.T) {
	if New(Options{Client: sampleClient()}) == nil {
		t.Fatal("nil server")
	}
}

func TestToolRegistration(t *testing.T) {
	readTools := []string{ToolClusterHealth, ToolGetJobStatus, ToolGetNode, ToolListJobs, ToolListNodes}
	jobTools := []string{ToolCancelJob, ToolSubmitJob}
	adminTools := []string{ToolDrainNode, ToolResumeNode}
	sorted := func(lists ...[]string) []string {
		out := slices.Concat(lists...)
		slices.Sort(out)
		return out
	}
	tests := []struct {
		name         string
		opts         Options
		want         []string
		instructions string
	}{
		{"default", Options{}, sorted(readTools, jobTools), "Node administration"},
		{"read-only", Options{ReadOnly: true}, sorted(readTools), "read-only"},
		{"node admin", Options{AllowNodeAdmin: true}, sorted(readTools, jobTools, adminTools), ""},
		{"read-only wins over node admin", Options{ReadOnly: true, AllowNodeAdmin: true}, sorted(readTools), "read-only"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			h := newHarness(t, sampleClient(), tt.opts)
			if got := h.toolNames(); !slices.Equal(got, tt.want) {
				t.Errorf("tools = %v, want %v", got, tt.want)
			}
			instr := h.cs.InitializeResult().Instructions
			if tt.instructions != "" && !strings.Contains(instr, tt.instructions) {
				t.Errorf("instructions lack %q: %s", tt.instructions, instr)
			}
			if tt.instructions == "" && strings.Contains(instr, "disabled") {
				t.Errorf("instructions mention disabled tools: %s", instr)
			}
		})
	}
}

func TestDisabledToolIsUnknown(t *testing.T) {
	h := newHarness(t, sampleClient(), Options{ReadOnly: true})
	_, err := h.cs.CallTool(context.Background(), &mcp.CallToolParams{Name: ToolCancelJob, Arguments: map[string]any{"job_id": "7"}})
	if err == nil {
		t.Fatal("cancel_job callable on a read-only server")
	}
	if len(h.client.calls) != 0 {
		t.Errorf("client called: %v", h.client.calls)
	}
}

func TestToolAnnotationsAndSchemas(t *testing.T) {
	h := newHarness(t, sampleClient(), Options{AllowNodeAdmin: true})
	res, err := h.cs.ListTools(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	destructive := map[string]bool{ToolCancelJob: true, ToolDrainNode: true}
	for _, tl := range res.Tools {
		a := tl.Annotations
		if a == nil || tl.Title == "" || tl.Description == "" {
			t.Errorf("%s: missing annotations, title or description", tl.Name)
			continue
		}
		readOnly := slices.Contains([]string{ToolClusterHealth, ToolGetJobStatus, ToolGetNode, ToolListJobs, ToolListNodes}, tl.Name)
		if a.ReadOnlyHint != readOnly {
			t.Errorf("%s: ReadOnlyHint = %v", tl.Name, a.ReadOnlyHint)
		}
		if !readOnly && (a.DestructiveHint == nil || *a.DestructiveHint != destructive[tl.Name]) {
			t.Errorf("%s: DestructiveHint = %v", tl.Name, a.DestructiveHint)
		}
		if a.OpenWorldHint == nil || *a.OpenWorldHint {
			t.Errorf("%s: OpenWorldHint should be false", tl.Name)
		}
		if tl.OutputSchema == nil {
			t.Errorf("%s: no output schema", tl.Name)
		}
		schema, _ := json.Marshal(tl.InputSchema)
		if !strings.Contains(string(schema), `"additionalProperties":false`) {
			t.Errorf("%s: input schema allows unknown properties: %s", tl.Name, schema)
		}
	}
}

func TestListNodes(t *testing.T) {
	h := newHarness(t, sampleClient(), Options{})
	res := h.call(ToolListNodes, map[string]any{"partition": "debug", "state": "down"})
	if res.IsError {
		t.Fatalf("error: %s", text(res))
	}
	var out NodesOutput
	structured(t, res, &out)
	if out.Count != 2 || len(out.Nodes) != 2 || out.Nodes[1].Reason != "slurmd not running" {
		t.Errorf("output %+v", out)
	}
	if h.client.lastNodeFilter != (slurm.NodeFilter{Partition: "debug", State: "down"}) {
		t.Errorf("filter %+v", h.client.lastNodeFilter)
	}
	summary := res.Content[0].(*mcp.TextContent).Text
	for _, want := range []string{"2 nodes", "1 IDLE", "1 DOWN+NOT_RESPONDING", "c2 (DOWN+NOT_RESPONDING: slurmd not running)"} {
		if !strings.Contains(summary, want) {
			t.Errorf("summary %q lacks %q", summary, want)
		}
	}
	if len(res.Content) != 2 || !json.Valid([]byte(res.Content[1].(*mcp.TextContent).Text)) {
		t.Errorf("second content block should be the JSON: %v", res.Content)
	}
}

func TestListNodesEmpty(t *testing.T) {
	fc := sampleClient()
	fc.nodes = nil
	h := newHarness(t, fc, Options{})
	res := h.call(ToolListNodes, nil)
	var out NodesOutput
	structured(t, res, &out)
	if out.Count != 0 || out.Nodes == nil || !strings.HasPrefix(text(res), "No nodes match.") {
		t.Errorf("output %+v, text %q", out, text(res))
	}
}

func TestGetNode(t *testing.T) {
	h := newHarness(t, sampleClient(), Options{})
	res := h.call(ToolGetNode, map[string]any{"name": "c2"})
	var out NodeOutput
	structured(t, res, &out)
	if out.Node.Name != "c2" || !strings.Contains(text(res), "Reason: slurmd not running") {
		t.Errorf("output %+v, text %q", out, text(res))
	}

	res = h.call(ToolGetNode, map[string]any{"name": "nosuch"})
	if !res.IsError || !strings.Contains(text(res), "node nosuch not found") {
		t.Errorf("missing node: isError=%v %q", res.IsError, text(res))
	}
}

func TestListJobs(t *testing.T) {
	fc := sampleClient()
	fc.jobs.Warnings = []string{"finished jobs omitted: accounting unavailable"}
	h := newHarness(t, fc, Options{})
	res := h.call(ToolListJobs, map[string]any{
		"user": "alice", "partition": "debug", "state": "running", "include_finished": true, "finished_within_hours": 48,
	})
	var out JobsOutput
	structured(t, res, &out)
	if out.Count != 3 || len(out.Warnings) != 1 {
		t.Errorf("output %+v", out)
	}
	want := slurm.JobFilter{User: "alice", Partition: "debug", State: "running", IncludeFinished: true, Since: 48 * time.Hour}
	if h.client.lastJobFilter != want {
		t.Errorf("filter %+v", h.client.lastJobFilter)
	}
	if s := text(res); !strings.Contains(s, "3 jobs") || !strings.Contains(s, "Warning: finished jobs omitted") {
		t.Errorf("summary %q", s)
	}
}

func TestListJobsDefaultsAndEmpty(t *testing.T) {
	fc := sampleClient()
	fc.jobs = slurm.JobList{}
	h := newHarness(t, fc, Options{})
	res := h.call(ToolListJobs, map[string]any{})
	var out JobsOutput
	structured(t, res, &out)
	if out.Count != 0 || out.Jobs == nil || h.client.lastJobFilter != (slurm.JobFilter{}) {
		t.Errorf("output %+v filter %+v", out, h.client.lastJobFilter)
	}
	if !strings.HasPrefix(text(res), "No jobs match.") {
		t.Errorf("text %q", text(res))
	}
}

func TestGetJobStatus(t *testing.T) {
	h := newHarness(t, sampleClient(), Options{})
	tests := []struct {
		id   string
		want []string
	}{
		{"7", []string{"Job 7 (sim) is RUNNING", "elapsed 00:05:00", "on c1"}},
		{"8", []string{"Job 8 (wait) is PENDING (Resources)"}},
		{"5", []string{"Job 5_1 (arr) is FAILED, exit code 3:0"}},
	}
	for _, tt := range tests {
		res := h.call(ToolGetJobStatus, map[string]any{"job_id": tt.id})
		if res.IsError {
			t.Errorf("%s: %s", tt.id, text(res))
			continue
		}
		for _, w := range tt.want {
			if !strings.Contains(text(res), w) {
				t.Errorf("%s: %q lacks %q", tt.id, text(res), w)
			}
		}
	}
	res := h.call(ToolGetJobStatus, map[string]any{"job_id": "999"})
	if !res.IsError || !strings.Contains(text(res), "job 999 not found") {
		t.Errorf("missing job: %v %q", res.IsError, text(res))
	}
}

func TestDescribeJobsTruncates(t *testing.T) {
	var l slurm.JobList
	for i := range 8 {
		l.Jobs = append(l.Jobs, slurm.Job{JobID: string(rune('a' + i)), State: "RUNNING"})
	}
	l.Warnings = []string{"w"}
	s := describeJobs(l)
	if !strings.Contains(s, "...and 3 more.") || !strings.HasSuffix(s, "Warning: w") {
		t.Errorf("%q", s)
	}
}

func TestClusterHealth(t *testing.T) {
	fc := sampleClient()
	h := newHarness(t, fc, Options{})
	res := h.call(ToolClusterHealth, nil)
	var out slurm.Health
	structured(t, res, &out)
	if out.SlurmVersion != "24.11.5" || out.Accounting.Status != slurm.StatusDown {
		t.Errorf("output %+v", out)
	}
	want := "Slurm 24.11.5, json parsing. Controller: up. Accounting: down. All Slurm commands found."
	if s := res.Content[0].(*mcp.TextContent).Text; s != want {
		t.Errorf("summary %q", s)
	}

	fc.health = slurm.Health{ParseMode: "text", MissingCommands: []string{"sacct", "sbatch"},
		Controller: slurm.ServiceStatus{Status: slurm.StatusUnknown}, Accounting: slurm.ServiceStatus{Status: slurm.StatusUnknown}}
	res = h.call(ToolClusterHealth, nil)
	if s := text(res); !strings.Contains(s, "Slurm unknown version") || !strings.Contains(s, "Missing commands: sacct, sbatch.") {
		t.Errorf("summary %q", s)
	}
}

func TestSubmitJob(t *testing.T) {
	h := newHarness(t, sampleClient(), Options{})
	res := h.call(ToolSubmitJob, map[string]any{
		"script": "#!/bin/bash\nhostname\n", "job_name": "test", "partition": "debug", "nodes": 2, "ntasks": 4,
		"time_limit": "1-00:00:00", "working_directory": "/work", "output": "out-%j.txt",
	})
	if res.IsError {
		t.Fatalf("error: %s", text(res))
	}
	var out slurm.SubmitResult
	structured(t, res, &out)
	if out.JobID != "42" || !strings.Contains(text(res), "Submitted batch job 42 (sbatch warnings: sbatch: warning: x)") {
		t.Errorf("output %+v, text %q", out, text(res))
	}
	want := slurm.SubmitRequest{Script: "#!/bin/bash\nhostname\n", JobName: "test", Partition: "debug", Nodes: 2,
		NTasks: 4, TimeLimit: "1-00:00:00", WorkDir: "/work", Output: "out-%j.txt"}
	if h.client.lastSubmit != want {
		t.Errorf("request %+v", h.client.lastSubmit)
	}
}

func TestSubmitJobError(t *testing.T) {
	fc := sampleClient()
	fc.submitErr = &slurm.Error{Kind: slurm.KindInvalidRequest, Msg: "sbatch rejected the job",
		Stderr: "sbatch: error: invalid partition specified: nope"}
	h := newHarness(t, fc, Options{})
	res := h.call(ToolSubmitJob, map[string]any{"script_path": "/home/a/job.sh"})
	if !res.IsError || !strings.Contains(text(res), "invalid partition specified: nope") {
		t.Errorf("isError=%v %q", res.IsError, text(res))
	}
	if res.StructuredContent != nil {
		t.Errorf("error result has structured content: %v", res.StructuredContent)
	}
	if !strings.Contains(h.logs.String(), "tool returned an error") {
		t.Errorf("error not logged: %s", h.logs.String())
	}
}

func TestCancelJob(t *testing.T) {
	fc := sampleClient()
	h := newHarness(t, fc, Options{})
	res := h.call(ToolCancelJob, map[string]any{"job_id": "7"})
	var out slurm.CancelResult
	structured(t, res, &out)
	if out.PreviousState != "RUNNING" || !strings.HasPrefix(text(res), "cancelled job 7") {
		t.Errorf("output %+v, text %q", out, text(res))
	}
	fc.actionErr = &slurm.Error{Kind: slurm.KindInvalidRequest, Msg: "job 7 has already finished (state COMPLETED)"}
	res = h.call(ToolCancelJob, map[string]any{"job_id": "7"})
	if !res.IsError || !strings.Contains(text(res), "already finished") {
		t.Errorf("isError=%v %q", res.IsError, text(res))
	}
}

func TestNodeAdmin(t *testing.T) {
	fc := sampleClient()
	h := newHarness(t, fc, Options{AllowNodeAdmin: true})
	res := h.call(ToolDrainNode, map[string]any{"name": "c1", "reason": "disk replacement"})
	var out slurm.NodeActionResult
	structured(t, res, &out)
	if out.Node.State != "IDLE+DRAIN" || text(res) == "" || fc.lastReason != "disk replacement" {
		t.Errorf("output %+v, reason %q", out, fc.lastReason)
	}
	if !strings.HasPrefix(text(res), "drained node c1; state now IDLE+DRAIN") {
		t.Errorf("text %q", text(res))
	}
	res = h.call(ToolResumeNode, map[string]any{"name": "c1"})
	if !strings.HasPrefix(text(res), "resumed node c1; state now IDLE") {
		t.Errorf("text %q", text(res))
	}

	fc.actionErr = &slurm.Error{Kind: slurm.KindPermissionDenied, Msg: "permission denied: Slurm refused to let this user drain node c1"}
	res = h.call(ToolDrainNode, map[string]any{"name": "c1", "reason": "x"})
	if !res.IsError || !strings.Contains(text(res), "permission denied") {
		t.Errorf("drain: isError=%v %q", res.IsError, text(res))
	}
	res = h.call(ToolResumeNode, map[string]any{"name": "c1"})
	if !res.IsError || !strings.Contains(text(res), "permission denied") {
		t.Errorf("resume: isError=%v %q", res.IsError, text(res))
	}
}
