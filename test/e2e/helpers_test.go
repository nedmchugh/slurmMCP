// This Source Code Form is subject to the terms of the Mozilla Public
// License, v. 2.0. If a copy of the MPL was not distributed with this
// file, You can obtain one at https://mozilla.org/MPL/2.0/.

//go:build e2e

package e2e

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// callTimeout bounds each MCP request, so a hung server fails the test
// instead of stalling the suite.
const callTimeout = 60 * time.Second

// server is a running slurm-mcp subprocess with a connected MCP client.
type server struct {
	t      *testing.T
	cs     *mcp.ClientSession
	stderr *syncBuffer
}

type syncBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *syncBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *syncBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

// startServer runs slurm-mcp with the given environment (added to a
// minimal base) and flags, and connects a client. The server's stderr is
// printed if the test fails.
func startServer(t *testing.T, env []string, args ...string) *server {
	t.Helper()
	cmd := exec.Command(serverBin, args...)
	cmd.Env = env
	stderr := &syncBuffer{}
	cmd.Stderr = stderr

	client := mcp.NewClient(&mcp.Implementation{Name: "slurm-mcp-e2e", Version: "v0"}, nil)
	ctx, cancel := context.WithTimeout(context.Background(), callTimeout)
	defer cancel()
	cs, err := client.Connect(ctx, &mcp.CommandTransport{Command: cmd}, nil)
	if err != nil {
		t.Fatalf("starting slurm-mcp: %v\nstderr:\n%s", err, stderr.String())
	}
	s := &server{t: t, cs: cs, stderr: stderr}
	t.Cleanup(func() {
		_ = cs.Close()
		if t.Failed() {
			t.Logf("slurm-mcp stderr:\n%s", stderr.String())
		}
	})
	return s
}

// call invokes a tool; protocol errors fail the test, tool errors are
// returned in the result.
func (s *server) call(tool string, args map[string]any) *mcp.CallToolResult {
	s.t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), callTimeout)
	defer cancel()
	res, err := s.cs.CallTool(ctx, &mcp.CallToolParams{Name: tool, Arguments: args})
	if err != nil {
		s.t.Fatalf("%s: %v", tool, err)
	}
	return res
}

// mustCall invokes a tool that must succeed and decodes its structured
// content into out (if non-nil).
func (s *server) mustCall(tool string, args map[string]any, out any) {
	s.t.Helper()
	res := s.call(tool, args)
	if res.IsError {
		s.t.Fatalf("%s %v failed: %s", tool, args, resultText(res))
	}
	if out != nil {
		decode(s.t, res.StructuredContent, out)
	}
}

// mustFail invokes a tool that must return a tool error containing every
// one of wants.
func (s *server) mustFail(tool string, args map[string]any, wants ...string) {
	s.t.Helper()
	res := s.call(tool, args)
	text := resultText(res)
	if !res.IsError {
		s.t.Fatalf("%s %v succeeded, want an error: %s", tool, args, text)
	}
	for _, w := range wants {
		if !strings.Contains(text, w) {
			s.t.Errorf("%s %v: error %q does not contain %q", tool, args, text, w)
		}
	}
}

func (s *server) read(uri string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), callTimeout)
	defer cancel()
	res, err := s.cs.ReadResource(ctx, &mcp.ReadResourceParams{URI: uri})
	if err != nil {
		return "", err
	}
	return res.Contents[0].Text, nil
}

func (s *server) toolNames() []string {
	s.t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), callTimeout)
	defer cancel()
	res, err := s.cs.ListTools(ctx, nil)
	if err != nil {
		s.t.Fatal(err)
	}
	var names []string
	for _, tl := range res.Tools {
		names = append(names, tl.Name)
	}
	slices.Sort(names)
	return names
}

func resultText(res *mcp.CallToolResult) string {
	var parts []string
	for _, c := range res.Content {
		if tc, ok := c.(*mcp.TextContent); ok {
			parts = append(parts, tc.Text)
		}
	}
	return strings.Join(parts, "\n")
}

func decode(t *testing.T, v, out any) {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(b, out); err != nil {
		t.Fatalf("decoding %s: %v", b, err)
	}
}

// Minimal views of the tool outputs. They are decoded from JSON rather
// than imported from internal/, so the tests check the wire format.
type (
	node struct {
		Name       string   `json:"name"`
		State      string   `json:"state"`
		BaseState  string   `json:"base_state"`
		Flags      []string `json:"flags"`
		Partitions []string `json:"partitions"`
		Reason     string   `json:"reason"`
	}
	nodesOut struct {
		Count int    `json:"count"`
		Nodes []node `json:"nodes"`
	}
	nodeOut struct {
		Node node `json:"node"`
	}
	job struct {
		JobID    string `json:"job_id"`
		Name     string `json:"name"`
		User     string `json:"user"`
		State    string `json:"state"`
		ExitCode string `json:"exit_code"`
		Source   string `json:"source"`
	}
	jobsOut struct {
		Count    int      `json:"count"`
		Jobs     []job    `json:"jobs"`
		Warnings []string `json:"warnings"`
	}
	service struct {
		Status string `json:"status"`
		Detail string `json:"detail"`
	}
	healthOut struct {
		SlurmVersion    string   `json:"slurm_version"`
		ParseMode       string   `json:"parse_mode"`
		TextFallbacks   []string `json:"text_fallback_commands"`
		MissingCommands []string `json:"missing_commands"`
		Controller      service  `json:"controller"`
		Accounting      service  `json:"accounting"`
	}
	submitOut struct {
		JobID string `json:"job_id"`
	}
	cancelOut struct {
		JobID         string `json:"job_id"`
		PreviousState string `json:"previous_state"`
	}
	nodeActionOut struct {
		Node    node   `json:"node"`
		Message string `json:"message"`
	}
)

func (o jobsOut) find(id string) (job, bool) {
	for _, j := range o.Jobs {
		if j.JobID == id {
			return j, true
		}
	}
	return job{}, false
}

func (o nodesOut) find(name string) (node, bool) {
	for _, n := range o.Nodes {
		if n.Name == name {
			return n, true
		}
	}
	return node{}, false
}

// writeScript writes an executable batch script for submit tests.
func writeScript(t *testing.T, dir, body string) string {
	t.Helper()
	f, err := os.CreateTemp(dir, "job-*.sh")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.WriteString(body); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	return f.Name()
}
