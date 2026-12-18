// This Source Code Form is subject to the terms of the Mozilla Public
// License, v. 2.0. If a copy of the MPL was not distributed with this
// file, You can obtain one at https://mozilla.org/MPL/2.0/.

package mcpserver

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/jsonrpc"
	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/nedmchugh/slurmMCP/internal/slurm"
)

func (h *harness) read(uri string) (*mcp.ReadResourceResult, error) {
	return h.cs.ReadResource(context.Background(), &mcp.ReadResourceParams{URI: uri})
}

func TestResourceListing(t *testing.T) {
	h := newHarness(t, sampleClient(), Options{ReadOnly: true})
	ctx := context.Background()
	res, err := h.cs.ListResources(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	var uris []string
	for _, r := range res.Resources {
		uris = append(uris, r.URI)
		if r.MIMEType != jsonMIME || r.Description == "" {
			t.Errorf("%s: MIME %q, description %q", r.URI, r.MIMEType, r.Description)
		}
	}
	slices.Sort(uris)
	if want := []string{ResourceCluster, ResourceJobs, ResourceNodes}; !slices.Equal(uris, want) {
		t.Errorf("resources %v, want %v", uris, want)
	}
	tres, err := h.cs.ListResourceTemplates(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	var templates []string
	for _, r := range tres.ResourceTemplates {
		templates = append(templates, r.URITemplate)
	}
	slices.Sort(templates)
	if want := []string{ResourceJobTemplate, ResourceNodeTemplate}; !slices.Equal(templates, want) {
		t.Errorf("templates %v, want %v", templates, want)
	}
}

func TestReadResources(t *testing.T) {
	fc := sampleClient()
	h := newHarness(t, fc, Options{})
	tests := []struct {
		uri  string
		want string // a substring of the JSON
	}{
		{ResourceCluster, `"slurm_version": "24.11.5"`},
		{ResourceNodes, `"count": 2`},
		{"slurm://nodes/c2", `"reason": "slurmd not running"`},
		{ResourceJobs, `"count": 3`},
		{"slurm://jobs/7", `"name": "sim"`},
		{"slurm://jobs/5", `"job_id": "5_1"`},
	}
	for _, tt := range tests {
		res, err := h.read(tt.uri)
		if err != nil {
			t.Errorf("%s: %v", tt.uri, err)
			continue
		}
		c := res.Contents[0]
		if c.URI != tt.uri || c.MIMEType != jsonMIME || !json.Valid([]byte(c.Text)) || !strings.Contains(c.Text, tt.want) {
			t.Errorf("%s: %+v", tt.uri, c)
		}
	}
	if fc.lastJobFilter != (slurm.JobFilter{}) || fc.lastNodeFilter != (slurm.NodeFilter{}) {
		t.Errorf("resources should not filter: %+v %+v", fc.lastJobFilter, fc.lastNodeFilter)
	}
}

func TestReadResourceNotFound(t *testing.T) {
	fc := sampleClient()
	h := newHarness(t, fc, Options{})
	for _, uri := range []string{
		"slurm://nodes/nosuch", // not found
		"slurm://jobs/999",
		"slurm://nodes/c%5B1-2%5D", // invalid name, percent-encoded
		"slurm://jobs/abc",
		"slurm://jobs/7/extra",
		"slurm://jobs/7?x=1",
		"slurm://nodes/",
		"slurm://other",
	} {
		_, err := h.read(uri)
		var rpcErr *jsonrpc.Error
		if !errors.As(err, &rpcErr) || rpcErr.Code != jsonrpc.CodeInvalidParams || rpcErr.Message != "Resource not found" {
			t.Errorf("%s: err = %v, want resource not found", uri, err)
		}
	}
}

func TestReadResourceFailures(t *testing.T) {
	fc := sampleClient()
	unreachable := &slurm.Error{Kind: slurm.KindUnreachable, Msg: "cluster unreachable: squeue could not contact slurmctld"}
	fc.nodesErr = unreachable
	fc.jobsErr = unreachable
	h := newHarness(t, fc, Options{})
	for _, uri := range []string{ResourceNodes, "slurm://nodes/c1", ResourceJobs, "slurm://jobs/7"} {
		_, err := h.read(uri)
		if err == nil || !strings.Contains(err.Error(), "cluster unreachable") {
			t.Errorf("%s: err = %v", uri, err)
		}
	}
	if !strings.Contains(h.logs.String(), "request failed") {
		t.Errorf("failure not logged: %s", h.logs.String())
	}
}

func TestLoggingMiddleware(t *testing.T) {
	h := newHarness(t, sampleClient(), Options{})
	h.call(ToolListNodes, nil)
	if _, err := h.read(ResourceCluster); err != nil {
		t.Fatal(err)
	}
	logs := h.logs.String()
	for _, want := range []string{"tool=list_nodes", "uri=slurm://cluster", "request handled"} {
		if !strings.Contains(logs, want) {
			t.Errorf("logs lack %q:\n%s", want, logs)
		}
	}
	if toolErrorText(&mcp.CallToolResult{}) != "" {
		t.Error("toolErrorText of empty result")
	}
}
