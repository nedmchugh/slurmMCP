// This Source Code Form is subject to the terms of the Mozilla Public
// License, v. 2.0. If a copy of the MPL was not distributed with this
// file, You can obtain one at https://mozilla.org/MPL/2.0/.

package mcpserver

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/nedmchugh/slurmMCP/internal/slurm"
)

// Resource URIs.
const (
	ResourceCluster      = "slurm://cluster"
	ResourceNodes        = "slurm://nodes"
	ResourceNodeTemplate = "slurm://nodes/{name}"
	ResourceJobs         = "slurm://jobs"
	ResourceJobTemplate  = "slurm://jobs/{id}"
)

const jsonMIME = "application/json"

// registerResources adds the read-only resources. They return the same
// JSON as the corresponding tools.
func registerResources(s *mcp.Server, c SlurmClient) {
	s.AddResource(&mcp.Resource{
		URI: ResourceCluster, Name: "cluster", Title: "Cluster health", MIMEType: jsonMIME,
		Description: "Slurm version, parsing mode, installed commands, and whether slurmctld and slurmdbd respond (same as cluster_health).",
	}, func(ctx context.Context, req *mcp.ReadResourceRequest) (*mcp.ReadResourceResult, error) {
		return jsonResource(req.Params.URI, c.Health(ctx))
	})

	s.AddResource(&mcp.Resource{
		URI: ResourceNodes, Name: "nodes", Title: "Nodes", MIMEType: jsonMIME,
		Description: "Every node with its state, partitions, CPUs, memory and reason (same as list_nodes).",
	}, func(ctx context.Context, req *mcp.ReadResourceRequest) (*mcp.ReadResourceResult, error) {
		nodes, err := c.ListNodes(ctx, slurm.NodeFilter{})
		if err != nil {
			return nil, err
		}
		return jsonResource(req.Params.URI, NodesOutput{Count: len(nodes), Nodes: nonNil(nodes)})
	})

	s.AddResourceTemplate(&mcp.ResourceTemplate{
		URITemplate: ResourceNodeTemplate, Name: "node", Title: "Node", MIMEType: jsonMIME,
		Description: "Full details for one node (same as get_node).",
	}, func(ctx context.Context, req *mcp.ReadResourceRequest) (*mcp.ReadResourceResult, error) {
		name, err := uriParam(req.Params.URI, ResourceNodes+"/")
		if err != nil {
			return nil, err
		}
		n, err := c.GetNode(ctx, name)
		if err != nil {
			return nil, resourceError(req.Params.URI, err)
		}
		return jsonResource(req.Params.URI, NodeOutput{Node: n})
	})

	s.AddResource(&mcp.Resource{
		URI: ResourceJobs, Name: "jobs", Title: "Active jobs", MIMEType: jsonMIME,
		Description: "Pending and running jobs (same as list_jobs with no filters).",
	}, func(ctx context.Context, req *mcp.ReadResourceRequest) (*mcp.ReadResourceResult, error) {
		list, err := c.ListJobs(ctx, slurm.JobFilter{})
		if err != nil {
			return nil, err
		}
		return jsonResource(req.Params.URI, jobsOutput(list))
	})

	s.AddResourceTemplate(&mcp.ResourceTemplate{
		URITemplate: ResourceJobTemplate, Name: "job", Title: "Job", MIMEType: jsonMIME,
		Description: "Status of one job, from the queue or accounting (same as get_job_status).",
	}, func(ctx context.Context, req *mcp.ReadResourceRequest) (*mcp.ReadResourceResult, error) {
		id, err := uriParam(req.Params.URI, ResourceJobs+"/")
		if err != nil {
			return nil, err
		}
		list, err := c.GetJob(ctx, id)
		if err != nil {
			return nil, resourceError(req.Params.URI, err)
		}
		return jsonResource(req.Params.URI, jobsOutput(list))
	})
}

// uriParam extracts the single path segment after prefix. Values are
// validated by the Slurm client; here we only reject extra segments, query
// strings and fragments.
func uriParam(uri, prefix string) (string, error) {
	v, ok := strings.CutPrefix(uri, prefix)
	if !ok || v == "" || strings.ContainsAny(v, "/?#") {
		return "", mcp.ResourceNotFoundError(uri)
	}
	return v, nil
}

// resourceError maps "not found" and invalid identifiers to the protocol's
// resource-not-found error; other failures are returned as they are.
func resourceError(uri string, err error) error {
	if slurm.IsKind(err, slurm.KindNotFound) || slurm.IsKind(err, slurm.KindInvalidInput) {
		return mcp.ResourceNotFoundError(uri)
	}
	return err
}

func jsonResource(uri string, v any) (*mcp.ReadResourceResult, error) {
	b, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return nil, fmt.Errorf("encoding %s: %w", uri, err)
	}
	return &mcp.ReadResourceResult{Contents: []*mcp.ResourceContents{{URI: uri, MIMEType: jsonMIME, Text: string(b)}}}, nil
}
