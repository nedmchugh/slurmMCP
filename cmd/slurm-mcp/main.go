// This Source Code Form is subject to the terms of the Mozilla Public
// License, v. 2.0. If a copy of the MPL was not distributed with this
// file, You can obtain one at https://mozilla.org/MPL/2.0/.

// Command slurm-mcp is a Model Context Protocol server for Slurm clusters.
//
// It speaks MCP over stdio: stdout carries only protocol messages and all
// logging goes to stderr.
package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/signal"
	"runtime/debug"
	"syscall"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/OWNER/slurm-mcp/internal/config"
	"github.com/OWNER/slurm-mcp/internal/mcpserver"
)

// version is set at build time with -ldflags "-X main.version=...".
var version = ""

func main() {
	os.Exit(run(os.Args[1:], os.Getenv, os.Stderr))
}

// run is main without the process exit, so the startup path can be tested.
func run(args []string, getenv func(string) string, stderr io.Writer) int {
	cfg, err := config.Load(args, getenv, stderr)
	if errors.Is(err, config.ErrHelp) {
		return 0
	}
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "slurm-mcp: %v\n", err)
		return 2
	}
	if cfg.ShowVersion {
		// Printed to stderr: stdout is reserved for the protocol, even here.
		_, _ = fmt.Fprintln(stderr, "slurm-mcp", buildVersion())
		return 0
	}

	logger := slog.New(slog.NewTextHandler(stderr, &slog.HandlerOptions{Level: cfg.LogLevel}))
	logger.Info("starting slurm-mcp",
		"version", buildVersion(),
		"read_only", cfg.ReadOnly,
		"allow_node_admin", cfg.AllowNodeAdmin,
		"timeout", cfg.Timeout,
		"parse_mode", cfg.ParseMode,
	)

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	server := mcpserver.New(mcpserver.Options{Version: buildVersion(), Logger: logger})
	if err := server.Run(ctx, &mcp.StdioTransport{}); err != nil && !errors.Is(err, context.Canceled) {
		logger.Error("server stopped", "error", err)
		return 1
	}
	logger.Info("server stopped")
	return 0
}

// buildVersion returns the ldflags version, else the module version recorded
// by `go install`, else "dev".
func buildVersion() string {
	if version != "" {
		return version
	}
	if bi, ok := debug.ReadBuildInfo(); ok && bi.Main.Version != "" && bi.Main.Version != "(devel)" {
		return bi.Main.Version
	}
	return "dev"
}
