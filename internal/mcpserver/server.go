// This Source Code Form is subject to the terms of the Mozilla Public
// License, v. 2.0. If a copy of the MPL was not distributed with this
// file, You can obtain one at https://mozilla.org/MPL/2.0/.

// Package mcpserver exposes the Slurm client as MCP tools and resources.
package mcpserver

import (
	"log/slog"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// ServerName is the implementation name reported during initialize.
const ServerName = "slurm-mcp"

// Options configures New.
type Options struct {
	// Version is reported to clients during initialize.
	Version string
	// Logger receives server logs. It must not write to stdout.
	Logger *slog.Logger
}

// New builds an MCP server.
func New(opts Options) *mcp.Server {
	logger := opts.Logger
	if logger == nil {
		logger = slog.New(slog.DiscardHandler)
	}
	return mcp.NewServer(&mcp.Implementation{
		Name:    ServerName,
		Title:   "Slurm cluster",
		Version: opts.Version,
	}, &mcp.ServerOptions{
		Logger:       logger,
		Instructions: instructions,
	})
}

const instructions = `Tools for inspecting and managing a Slurm cluster through the standard
Slurm client commands. Start with cluster_health to see which commands are
available and whether the controller and accounting database respond.`
