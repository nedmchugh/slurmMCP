// This Source Code Form is subject to the terms of the Mozilla Public
// License, v. 2.0. If a copy of the MPL was not distributed with this
// file, You can obtain one at https://mozilla.org/MPL/2.0/.

// Package config turns command-line flags and SLURM_MCP_* environment
// variables into a validated Config.
//
// Precedence is: command-line flag, then environment variable, then the
// built-in default.
package config

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// Environment variable names. Each mirrors a command-line flag.
const (
	EnvReadOnly       = "SLURM_MCP_READ_ONLY"
	EnvAllowNodeAdmin = "SLURM_MCP_ALLOW_NODE_ADMIN"
	EnvTimeout        = "SLURM_MCP_TIMEOUT"
	EnvSlurmBinDir    = "SLURM_MCP_SLURM_BIN_DIR"
	EnvLogLevel       = "SLURM_MCP_LOG_LEVEL"
	EnvParseMode      = "SLURM_MCP_PARSE_MODE"
)

// DefaultTimeout is the per-command timeout used when none is configured.
const DefaultTimeout = 30 * time.Second

// Parse modes accepted by --parse-mode.
const (
	ParseModeAuto = "auto"
	ParseModeJSON = "json"
	ParseModeText = "text"
)

// ErrHelp is returned by Load when -h or --help was given. The usage text
// has already been written to the output writer.
var ErrHelp = flag.ErrHelp

// Config is the complete runtime configuration of the server.
type Config struct {
	// ReadOnly disables every tool that changes cluster state.
	ReadOnly bool
	// AllowNodeAdmin enables drain_node and resume_node.
	AllowNodeAdmin bool
	// Timeout bounds each Slurm command invocation.
	Timeout time.Duration
	// SlurmBinDir, if set, is the only directory searched for Slurm
	// binaries. If empty, PATH is searched.
	SlurmBinDir string
	// LogLevel is the minimum level written to stderr.
	LogLevel slog.Level
	// ParseMode forces JSON or text parsing, or lets the server decide.
	ParseMode string
	// ShowVersion asks main to print the version and exit.
	ShowVersion bool
}

// Load parses args (without the program name) and reads the environment
// through getenv. Usage and parse errors are written to out.
func Load(args []string, getenv func(string) string, out io.Writer) (Config, error) {
	cfg := Config{
		Timeout:   DefaultTimeout,
		LogLevel:  slog.LevelInfo,
		ParseMode: ParseModeAuto,
	}
	if err := applyEnv(&cfg, getenv); err != nil {
		return Config{}, err
	}

	fs := flag.NewFlagSet("slurm-mcp", flag.ContinueOnError)
	fs.SetOutput(out)
	fs.BoolVar(&cfg.ReadOnly, "read-only", cfg.ReadOnly,
		"register only read-only tools (env "+EnvReadOnly+")")
	fs.BoolVar(&cfg.AllowNodeAdmin, "allow-node-admin", cfg.AllowNodeAdmin,
		"register drain_node and resume_node; needs Slurm admin rights (env "+EnvAllowNodeAdmin+")")
	fs.DurationVar(&cfg.Timeout, "timeout", cfg.Timeout,
		"timeout for each Slurm command (env "+EnvTimeout+")")
	fs.StringVar(&cfg.SlurmBinDir, "slurm-bin-dir", cfg.SlurmBinDir,
		"directory containing the Slurm commands; default is to search PATH (env "+EnvSlurmBinDir+")")
	logLevel := levelName(cfg.LogLevel)
	fs.StringVar(&logLevel, "log-level", logLevel,
		"log level: debug, info, warn or error (env "+EnvLogLevel+")")
	fs.StringVar(&cfg.ParseMode, "parse-mode", cfg.ParseMode,
		"Slurm output parsing: auto, json or text (env "+EnvParseMode+")")
	fs.BoolVar(&cfg.ShowVersion, "version", false, "print the version and exit")

	if err := fs.Parse(args); err != nil {
		return Config{}, err
	}
	if fs.NArg() > 0 {
		return Config{}, fmt.Errorf("unexpected arguments: %q", fs.Args())
	}
	lvl, err := parseLevel(logLevel)
	if err != nil {
		return Config{}, fmt.Errorf("-log-level: %w", err)
	}
	cfg.LogLevel = lvl
	if err := cfg.validate(); err != nil {
		return Config{}, err
	}
	return cfg, nil
}

func applyEnv(cfg *Config, getenv func(string) string) error {
	var errs []error
	if v := getenv(EnvReadOnly); v != "" {
		b, err := strconv.ParseBool(v)
		errs = append(errs, wrapEnv(EnvReadOnly, err))
		cfg.ReadOnly = b
	}
	if v := getenv(EnvAllowNodeAdmin); v != "" {
		b, err := strconv.ParseBool(v)
		errs = append(errs, wrapEnv(EnvAllowNodeAdmin, err))
		cfg.AllowNodeAdmin = b
	}
	if v := getenv(EnvTimeout); v != "" {
		d, err := time.ParseDuration(v)
		errs = append(errs, wrapEnv(EnvTimeout, err))
		cfg.Timeout = d
	}
	if v := getenv(EnvLogLevel); v != "" {
		l, err := parseLevel(v)
		errs = append(errs, wrapEnv(EnvLogLevel, err))
		cfg.LogLevel = l
	}
	if v := getenv(EnvSlurmBinDir); v != "" {
		cfg.SlurmBinDir = v
	}
	if v := getenv(EnvParseMode); v != "" {
		cfg.ParseMode = v
	}
	return errors.Join(errs...)
}

func wrapEnv(name string, err error) error {
	if err == nil {
		return nil
	}
	return fmt.Errorf("%s: %w", name, err)
}

func (c *Config) validate() error {
	if c.Timeout <= 0 {
		return fmt.Errorf("timeout must be positive, got %s", c.Timeout)
	}
	switch c.ParseMode {
	case ParseModeAuto, ParseModeJSON, ParseModeText:
	default:
		return fmt.Errorf("parse mode must be auto, json or text, got %q", c.ParseMode)
	}
	if c.SlurmBinDir != "" {
		if !filepath.IsAbs(c.SlurmBinDir) {
			return fmt.Errorf("slurm bin dir must be an absolute path, got %q", c.SlurmBinDir)
		}
		c.SlurmBinDir = filepath.Clean(c.SlurmBinDir)
	}
	return nil
}

func parseLevel(s string) (slog.Level, error) {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "debug":
		return slog.LevelDebug, nil
	case "info", "":
		return slog.LevelInfo, nil
	case "warn", "warning":
		return slog.LevelWarn, nil
	case "error":
		return slog.LevelError, nil
	}
	return 0, fmt.Errorf("unknown log level %q (want debug, info, warn or error)", s)
}

func levelName(l slog.Level) string {
	return strings.ToLower(l.String())
}
