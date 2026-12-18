// This Source Code Form is subject to the terms of the Mozilla Public
// License, v. 2.0. If a copy of the MPL was not distributed with this
// file, You can obtain one at https://mozilla.org/MPL/2.0/.

// Package mcpserver exposes the Slurm client as MCP tools and resources.
//
// Handlers translate between MCP and the Slurm client: they never build
// command lines or parse Slurm output themselves.
package mcpserver

import (
	"context"
	"log/slog"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/nedmchugh/slurmMCP/internal/slurm"
)

// ServerName is the implementation name reported during initialize.
const ServerName = "slurm-mcp"

// SlurmClient is the part of *slurm.Client the handlers use. Tests
// substitute a fake.
type SlurmClient interface {
	ListNodes(ctx context.Context, f slurm.NodeFilter) ([]slurm.Node, error)
	GetNode(ctx context.Context, name string) (slurm.Node, error)
	ListJobs(ctx context.Context, f slurm.JobFilter) (slurm.JobList, error)
	GetJob(ctx context.Context, id string) (slurm.JobList, error)
	Health(ctx context.Context) slurm.Health
	SubmitJob(ctx context.Context, r slurm.SubmitRequest) (slurm.SubmitResult, error)
	CancelJob(ctx context.Context, id string) (slurm.CancelResult, error)
	DrainNode(ctx context.Context, name, reason string) (slurm.NodeActionResult, error)
	ResumeNode(ctx context.Context, name string) (slurm.NodeActionResult, error)
}

var _ SlurmClient = (*slurm.Client)(nil)

// Options configures New.
type Options struct {
	// Version is reported to clients during initialize.
	Version string
	// Logger receives server logs. It must not write to stdout.
	Logger *slog.Logger
	// Client runs the Slurm operations. Required.
	Client SlurmClient
	// ReadOnly leaves out every tool that changes cluster state.
	ReadOnly bool
	// AllowNodeAdmin adds drain_node and resume_node (unless ReadOnly).
	AllowNodeAdmin bool
}

// New builds an MCP server with the tools and resources allowed by opts.
func New(opts Options) *mcp.Server {
	logger := opts.Logger
	if logger == nil {
		logger = slog.New(slog.DiscardHandler)
	}
	s := mcp.NewServer(&mcp.Implementation{
		Name:    ServerName,
		Title:   "Slurm cluster",
		Version: opts.Version,
	}, &mcp.ServerOptions{
		Logger:       logger,
		Instructions: instructions(opts),
	})
	s.AddReceivingMiddleware(loggingMiddleware(logger))
	registerTools(s, opts.Client, opts)
	registerResources(s, opts.Client)
	return s
}

func instructions(opts Options) string {
	s := `Tools for inspecting and managing a Slurm cluster through the standard
Slurm client commands, with the Slurm permissions of the user this server
runs as. Start with cluster_health to see which commands are available and
whether the controller (slurmctld) and accounting database (slurmdbd)
respond. Errors are returned as tool results; their text says what failed.`
	switch {
	case opts.ReadOnly:
		s += "\nThis server is read-only: job submission, cancellation and node administration are disabled."
	case !opts.AllowNodeAdmin:
		s += "\nNode administration (drain_node, resume_node) is disabled on this server."
	}
	return s
}
