# Changelog

All notable changes to this project are documented in this file.

The format is based on [Keep a Changelog](https://keepachangelog.com/en/1.1.0/),
and this project adheres to [Semantic Versioning](https://semver.org/spec/v2.0.0.html).

## [Unreleased]

### Added

- MCP server for Slurm over stdio, built on the official MCP Go SDK.
- Tools:
  - read-only: `list_nodes`, `get_node`, `list_jobs` (with optional
    finished jobs from accounting), `get_job_status` (queue, then
    accounting), `cluster_health`;
  - job management: `submit_job`, `cancel_job`;
  - node administration: `drain_node`, `resume_node`.
- Resources `slurm://cluster`, `slurm://nodes`, `slurm://nodes/{name}`,
  `slurm://jobs`, `slurm://jobs/{id}`.
- Structured tool output with output schemas, plus a one-line text
  summary; Slurm failures returned as tool errors with an actionable
  message.
- Safety flags:
  - `--read-only` removes every mutating tool;
  - node administration needs `--allow-node-admin`.
- Strict input validation in both the JSON Schemas and the Slurm layer.
  Commands run without a shell.
- JSON output parsing from Slurm 23.02, text parsing for older releases,
  and a per-command fallback to text. `--parse-mode` overrides the choice.
- Graceful degradation when Slurm commands are missing, the controller or
  slurmdbd is unreachable, a command hangs (per-command `--timeout`, with
  process-group kill), or output can't be parsed.
- Configuration through flags or `SLURM_MCP_*` environment variables:
  `--timeout`, `--slurm-bin-dir`, `--log-level`, `--parse-mode`.
- Parser fixtures recorded from real Slurm 21.08, 22.05, 23.11, 24.11,
  25.11 and 26.05.
- Tests:
  - unit tests;
  - fuzz tests for every parser and validator;
  - a standalone end-to-end suite with fake Slurm commands written in Go;
  - an opt-in live end-to-end suite.
- A Docker build (`scripts/docker-build.sh`, `make docker-build`) that
  cross-compiles linux/amd64 and linux/arm64 in a pinned Go container, so
  building needs only a Docker engine.
- An install script (`scripts/install.sh`, `make install`) that builds for
  this machine, in Docker or with Go, and installs
  `/usr/local/bin/slurm-mcp` using root for the copy only, or a user
  directory with `PREFIX` and no root.
- A container-based single-node test cluster (for testing only), with a
  smoke test and a script that runs the live suite in it.
- CI (lint, licence headers, tests with race detector and coverage, fuzz,
  e2e, govulncheck, builds), CodeQL, dependency review (vulnerabilities and
  licence allowlist), a manual live e2e workflow, and
  GoReleaser-based releases for linux/amd64 and linux/arm64.

[Unreleased]: https://github.com/nedmchugh/slurmMCP/commits/main
