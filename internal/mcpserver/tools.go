// This Source Code Form is subject to the terms of the Mozilla Public
// License, v. 2.0. If a copy of the MPL was not distributed with this
// file, You can obtain one at https://mozilla.org/MPL/2.0/.

package mcpserver

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/nedmchugh/slurmMCP/internal/slurm"
)

// maxFinishedHours bounds list_jobs' finished_within_hours (30 days).
const maxFinishedHours = 720

// Tool names.
const (
	ToolListNodes     = "list_nodes"
	ToolGetNode       = "get_node"
	ToolListJobs      = "list_jobs"
	ToolGetJobStatus  = "get_job_status"
	ToolClusterHealth = "cluster_health"
	ToolSubmitJob     = "submit_job"
	ToolCancelJob     = "cancel_job"
	ToolDrainNode     = "drain_node"
	ToolResumeNode    = "resume_node"
)

// Tool inputs. Field names match the JSON Schemas in schema.go.
type (
	listNodesInput struct {
		Partition string `json:"partition,omitempty"`
		State     string `json:"state,omitempty"`
	}
	getNodeInput struct {
		Name string `json:"name"`
	}
	listJobsInput struct {
		User                string `json:"user,omitempty"`
		Partition           string `json:"partition,omitempty"`
		State               string `json:"state,omitempty"`
		IncludeFinished     bool   `json:"include_finished,omitempty"`
		FinishedWithinHours int    `json:"finished_within_hours,omitempty"`
	}
	jobIDInput struct {
		JobID string `json:"job_id"`
	}
	emptyInput  struct{}
	submitInput struct {
		Script           string `json:"script,omitempty"`
		ScriptPath       string `json:"script_path,omitempty"`
		JobName          string `json:"job_name,omitempty"`
		Partition        string `json:"partition,omitempty"`
		Nodes            int    `json:"nodes,omitempty"`
		NTasks           int    `json:"ntasks,omitempty"`
		TimeLimit        string `json:"time_limit,omitempty"`
		WorkingDirectory string `json:"working_directory,omitempty"`
		Output           string `json:"output,omitempty"`
	}
	drainInput struct {
		Name   string `json:"name"`
		Reason string `json:"reason"`
	}
)

// Tool outputs that wrap the Slurm types, so every tool returns an object.
type (
	// NodesOutput is the result of list_nodes.
	NodesOutput struct {
		Count int          `json:"count"`
		Nodes []slurm.Node `json:"nodes"`
	}
	// NodeOutput is the result of get_node.
	NodeOutput struct {
		Node slurm.Node `json:"node"`
	}
	// JobsOutput is the result of list_jobs and get_job_status.
	JobsOutput struct {
		Count    int         `json:"count"`
		Jobs     []slurm.Job `json:"jobs"`
		Warnings []string    `json:"warnings,omitempty"`
	}
)

func boolPtr(b bool) *bool { return &b }

// registerTools adds the tools allowed by the options.
func registerTools(s *mcp.Server, c SlurmClient, opts Options) {
	readOnly := &mcp.ToolAnnotations{ReadOnlyHint: true, IdempotentHint: true, OpenWorldHint: boolPtr(false)}

	mcp.AddTool(s, &mcp.Tool{
		Name:  ToolListNodes,
		Title: "List nodes",
		Description: "List the cluster's compute nodes with their state, partitions, CPUs (allocated/total), " +
			"memory and, for drained or down nodes, the reason. Optionally filter by partition or state.",
		InputSchema: listNodesSchema(),
		Annotations: readOnly,
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in listNodesInput) (*mcp.CallToolResult, NodesOutput, error) {
		nodes, err := c.ListNodes(ctx, slurm.NodeFilter{Partition: in.Partition, State: in.State})
		if err != nil {
			return nil, NodesOutput{}, err
		}
		out := NodesOutput{Count: len(nodes), Nodes: nonNil(nodes)}
		return result(summarizeNodes(nodes), out)
	})

	mcp.AddTool(s, &mcp.Tool{
		Name:        ToolGetNode,
		Title:       "Get node",
		Description: "Show full details for one node: state and flags, partitions, CPUs, memory, load, features, reason, and more.",
		InputSchema: getNodeSchema(),
		Annotations: readOnly,
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in getNodeInput) (*mcp.CallToolResult, NodeOutput, error) {
		n, err := c.GetNode(ctx, in.Name)
		if err != nil {
			return nil, NodeOutput{}, err
		}
		return result(describeNode(n), NodeOutput{Node: n})
	})

	mcp.AddTool(s, &mcp.Tool{
		Name:  ToolListJobs,
		Title: "List jobs",
		Description: "List jobs with ID, name, user, partition, state, elapsed time, nodes and pending reason. " +
			"By default lists pending and running jobs; set include_finished to add jobs that finished recently " +
			"(needs the accounting database, slurmdbd). Optionally filter by user, partition or state.",
		InputSchema: listJobsSchema(),
		Annotations: readOnly,
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in listJobsInput) (*mcp.CallToolResult, JobsOutput, error) {
		list, err := c.ListJobs(ctx, slurm.JobFilter{
			User: in.User, Partition: in.Partition, State: in.State,
			IncludeFinished: in.IncludeFinished,
			Since:           time.Duration(in.FinishedWithinHours) * time.Hour,
		})
		if err != nil {
			return nil, JobsOutput{}, err
		}
		return result(summarizeJobs(list), jobsOutput(list))
	})

	mcp.AddTool(s, &mcp.Tool{
		Name:  ToolGetJobStatus,
		Title: "Get job status",
		Description: "Show the status of one job. Checks the active queue (squeue) first, then the accounting " +
			"database (sacct) for finished jobs. A whole job array's ID returns every task.",
		InputSchema: jobIDSchema(),
		Annotations: readOnly,
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in jobIDInput) (*mcp.CallToolResult, JobsOutput, error) {
		list, err := c.GetJob(ctx, in.JobID)
		if err != nil {
			return nil, JobsOutput{}, err
		}
		return result(describeJobs(list), jobsOutput(list))
	})

	mcp.AddTool(s, &mcp.Tool{
		Name:  ToolClusterHealth,
		Title: "Cluster health",
		Description: "Report which Slurm commands are installed, the Slurm version, the output parsing mode in " +
			"use, and whether the controller (slurmctld) and the accounting database (slurmdbd) respond. " +
			"Use this first when other tools fail.",
		InputSchema: emptySchema(),
		Annotations: readOnly,
	}, func(ctx context.Context, _ *mcp.CallToolRequest, _ emptyInput) (*mcp.CallToolResult, slurm.Health, error) {
		h := c.Health(ctx)
		return result(summarizeHealth(h), h)
	})

	if opts.ReadOnly {
		return
	}

	mcp.AddTool(s, &mcp.Tool{
		Name:  ToolSubmitJob,
		Title: "Submit batch job",
		Description: "Submit a batch job with sbatch and return its job ID. Give the script contents (script) or " +
			"the absolute path of an existing script on this machine (script_path), plus optional job name, " +
			"partition, nodes, ntasks, time limit, working directory and output path. The job runs as the " +
			"user this server runs as.",
		InputSchema: submitJobSchema(),
		Annotations: &mcp.ToolAnnotations{DestructiveHint: boolPtr(false), OpenWorldHint: boolPtr(false)},
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in submitInput) (*mcp.CallToolResult, slurm.SubmitResult, error) {
		res, err := c.SubmitJob(ctx, slurm.SubmitRequest{
			Script: in.Script, ScriptPath: in.ScriptPath, JobName: in.JobName, Partition: in.Partition,
			Nodes: in.Nodes, NTasks: in.NTasks, TimeLimit: in.TimeLimit, WorkDir: in.WorkingDirectory, Output: in.Output,
		})
		if err != nil {
			return nil, slurm.SubmitResult{}, err
		}
		text := "Submitted batch job " + res.JobID
		if len(res.Warnings) > 0 {
			text += " (sbatch warnings: " + strings.Join(res.Warnings, "; ") + ")"
		}
		return result(text, res)
	})

	mcp.AddTool(s, &mcp.Tool{
		Name:  ToolCancelJob,
		Title: "Cancel job",
		Description: "Cancel (stop) a pending or running job with scancel. Running work is lost. Fails if the " +
			"job has already finished or does not exist.",
		InputSchema: jobIDSchema(),
		Annotations: &mcp.ToolAnnotations{DestructiveHint: boolPtr(true), IdempotentHint: true, OpenWorldHint: boolPtr(false)},
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in jobIDInput) (*mcp.CallToolResult, slurm.CancelResult, error) {
		res, err := c.CancelJob(ctx, in.JobID)
		if err != nil {
			return nil, slurm.CancelResult{}, err
		}
		return result(res.Message, res)
	})

	if !opts.AllowNodeAdmin {
		return
	}

	mcp.AddTool(s, &mcp.Tool{
		Name:  ToolDrainNode,
		Title: "Drain node",
		Description: "Set a node to DRAIN so it can be taken out of service safely: running jobs finish, no new " +
			"jobs start on it. A reason is required and is visible to all users. Needs Slurm administrator " +
			"rights and affects everyone on the cluster.",
		InputSchema: drainNodeSchema(),
		Annotations: &mcp.ToolAnnotations{DestructiveHint: boolPtr(true), IdempotentHint: true, OpenWorldHint: boolPtr(false)},
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in drainInput) (*mcp.CallToolResult, slurm.NodeActionResult, error) {
		res, err := c.DrainNode(ctx, in.Name, in.Reason)
		if err != nil {
			return nil, slurm.NodeActionResult{}, err
		}
		return result(res.Message+"; state now "+res.Node.State, res)
	})

	mcp.AddTool(s, &mcp.Tool{
		Name:  ToolResumeNode,
		Title: "Resume node",
		Description: "Return a drained or down node to service (State=RESUME) so jobs can run on it again. " +
			"Needs Slurm administrator rights.",
		InputSchema: getNodeSchema(),
		Annotations: &mcp.ToolAnnotations{DestructiveHint: boolPtr(false), IdempotentHint: true, OpenWorldHint: boolPtr(false)},
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in getNodeInput) (*mcp.CallToolResult, slurm.NodeActionResult, error) {
		res, err := c.ResumeNode(ctx, in.Name)
		if err != nil {
			return nil, slurm.NodeActionResult{}, err
		}
		return result(res.Message+"; state now "+res.Node.State, res)
	})
}

// result returns a tool result whose content is the summary followed by the
// JSON of out (for clients that ignore structured content). The SDK sets
// StructuredContent from out.
func result[T any](summary string, out T) (*mcp.CallToolResult, T, error) {
	b, err := json.Marshal(out)
	if err != nil {
		var zero T
		return nil, zero, fmt.Errorf("encoding result: %w", err)
	}
	return &mcp.CallToolResult{Content: []mcp.Content{
		&mcp.TextContent{Text: summary},
		&mcp.TextContent{Text: string(b)},
	}}, out, nil
}

func jobsOutput(l slurm.JobList) JobsOutput {
	return JobsOutput{Count: len(l.Jobs), Jobs: nonNil(l.Jobs), Warnings: l.Warnings}
}

func nonNil[T any](s []T) []T {
	if s == nil {
		return []T{}
	}
	return s
}
