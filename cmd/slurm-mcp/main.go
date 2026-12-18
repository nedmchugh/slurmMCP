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

	"github.com/nedmchugh/slurmMCP/internal/config"
	"github.com/nedmchugh/slurmMCP/internal/mcpserver"
	"github.com/nedmchugh/slurmMCP/internal/slurm"
)

// version is set at build time with -ldflags "-X main.version=...".
var version = ""

func main() {
	os.Exit(run(os.Args[1:], os.Getenv, os.Stderr, os.Environ()))
}

// run is main without the process exit, so the startup path can be tested.
// environ is the environment passed on (sanitised) to Slurm commands.
func run(args []string, getenv func(string) string, stderr io.Writer, environ []string) int {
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

	client := newSlurmClient(ctx, cfg, logger, environ)
	server := mcpserver.New(mcpserver.Options{
		Version:        buildVersion(),
		Logger:         logger,
		Client:         client,
		ReadOnly:       cfg.ReadOnly,
		AllowNodeAdmin: cfg.AllowNodeAdmin,
	})
	if err := server.Run(ctx, &mcp.StdioTransport{}); err != nil && !errors.Is(err, context.Canceled) {
		logger.Error("server stopped", "error", err)
		return 1
	}
	logger.Info("server stopped")
	return 0
}

// newSlurmClient finds the Slurm commands and detects the Slurm version.
// Missing commands and an undetectable version are logged, not fatal: the
// tools that need them report the problem, and cluster_health shows it.
func newSlurmClient(ctx context.Context, cfg config.Config, logger *slog.Logger, environ []string) *slurm.Client {
	bins := slurm.DiscoverBinaries(cfg.SlurmBinDir)
	var missing []string
	for _, info := range bins.Info() {
		if info.Found {
			logger.Debug("found Slurm command", "command", info.Name, "path", info.Path)
		} else {
			missing = append(missing, info.Name)
		}
	}
	if len(missing) > 0 {
		logger.Warn("Slurm commands not found; the tools that need them are unavailable",
			"missing", missing, "slurm_bin_dir", cfg.SlurmBinDir)
	}

	client := slurm.New(slurm.Options{
		Executor: &slurm.ExecRunner{
			Binaries: bins,
			Timeout:  cfg.Timeout,
			Env:      slurm.SanitizeEnv(environ),
		},
		Binaries:  bins,
		Logger:    logger,
		ParseMode: cfg.ParseMode,
	})
	client.Detect(ctx) // logs the version and parsing mode chosen
	return client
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
