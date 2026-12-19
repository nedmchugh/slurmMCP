# Design decisions

Each significant decision, with the reasoning behind it. Later phases add
to this file; the WORKAROUND list at the end must stay complete (`make
workarounds` checks it).

## MCP library: the official Go SDK

The server uses `github.com/modelcontextprotocol/go-sdk` (pinned in
`go.mod`), the SDK maintained by the MCP project together with Google. It
provides stdio and in-memory transports, typed tool handlers with JSON
Schema generation and input validation, resource templates, and a client
used by the tests. There was no reason to prefer a third-party library.

## stdio transport only

slurm-mcp speaks MCP only over stdio. The host starts it as a subprocess,
on a machine where the Slurm commands work, as the user whose Slurm
permissions it should have. This keeps the security model simple: there
is no network listener to protect, no authentication to get right, and
no question of which user a request runs as. It is whoever started the
process, and Slurm enforces that user's permissions. An HTTP transport
would need authentication, authorisation and a decision about
impersonation (one service account acting for many users is exactly what
Slurm's permission model avoids). It can be added later if there is a
need, behind its own design.

Since stdout is the protocol channel, everything else goes to stderr,
including `-version` and `-help`. A linter rule (forbidigo) bans
`fmt.Print*` and `os.Stdout` in the server's code.

## No srun (or salloc) tool

The server submits batch jobs (`sbatch`) but has no tool to run
interactive or blocking commands with `srun` or `salloc`. Those commands:

- hold a terminal and a process for the whole run;
- stream output that doesn't fit a request/response tool call;
- can hang indefinitely waiting for resources;
- give a model a direct way to run arbitrary commands on compute nodes,
  which is a much bigger capability than queueing a script that the
  scheduler, limits and accounting all see.

`submit_job` plus `get_job_status` covers the same need asynchronously,
within the scheduler's controls. The test cluster's smoke test uses
`srun`, but only as a test of the cluster.

## Few, specific tools

The tools map to the questions people ask about a cluster: what state
are the nodes in, where is my job, why is it pending, is Slurm healthy.
There is no generic "run this Slurm command" tool. Each tool's inputs are
validated against a narrow schema, and the set of commands and options
slurm-mcp can run is fixed in `internal/slurm/commands.go`.

## Real fixtures from containerised Slurm releases

Parser fixtures are recorded from real Slurm (21.08, 22.05, 23.11, 24.11, 25.11, 26.05)
running in containers built from distribution packages, by a script that
drives each cluster through the same scenario. Recording rather than
writing fixtures from documentation found several behaviours the
documentation does not mention (see `testdata/README.md`), each of which
changed the code: the JSON version threshold, the per-command fallback,
the `scancel` pre-check and several stderr patterns.

## JSON first, from Slurm 23.02

JSON output is preferred because it is unambiguous, but auto mode uses it
only from 23.02. `--json` exists from 21.08, but the recorded 21.08 and
22.05 output (OpenAPI plugins v0.0.37/v0.0.38) loses information that the
text output has (no user and wrong exit codes in sacct, null time limits,
finished jobs in squeue's default listing), and their `scontrol` has no
`--json`. 23.02 replaced those renderers with the data_parser plugins,
whose output is complete in the 23.11 and 24.11 recordings. There was no
packaged 23.02 to record, so 23.02 itself is untested; its data_parser
(v0.0.39) has the same structure as 23.11's v0.0.40.

`--parse-mode=json|text` overrides the choice.

## Per-command fallback to text

If a command rejects `--json` (stderr says the option or serializer is
missing), that command switches to text mode for the rest of the process,
and only that command: on 21.08 and 22.05 `squeue`, `sinfo` and `sacct`
have `--json` but `scontrol` does not. Cluster health lists such commands.

## `scontrol --json show nodes` for node listings in JSON mode

`sinfo --json` changed shape between releases (a flat `nodes` array, later
grouped `sinfo` records), while `scontrol --json show nodes` returns the
same `nodes` array in every release that has it. Text mode uses
`sinfo -N -o`, whose output is stable and documented.

## Text formats: `|`-separated, free text last

Text mode uses explicit `-o` formats with `|` between fields. The one
field that may contain `|` itself (node reason, job name) is always the
last, and lines are split with a field limit, so a `|` inside it cannot
shift columns. The fixtures include a reason and a job name containing
`|` to prove it.

## Normalised node states

Slurm reports node states as JSON arrays (`["IDLE","DRAIN"]`), compound
strings (`IDLE+DRAIN`, `DOWN*`) or sinfo's long names (`drained`,
`draining`, `idle~`). All are normalised to one base state (IDLE, MIXED,
ALLOCATED, DOWN, ERROR, FUTURE, UNKNOWN) plus flags, so clients see the
same value whatever the release or mode. sinfo's suffix characters become
flags (`*` is NOT_RESPONDING). For `draining`, which does not say whether
the node is fully or partly allocated, the CPU counts decide between
ALLOCATED and MIXED.

## A sanitised environment for Slurm commands

Environment variables such as `SQUEUE_FORMAT`, `SQUEUE_USERS`,
`SINFO_SORT`, `SACCT_FORMAT` and `SLURM_TIME_FORMAT` change what Slurm
prints or selects, and `SCANCEL_INTERACTIVE` makes scancel prompt. They
are removed from the commands' environment, and
`SLURM_TIME_FORMAT=standard` is set so timestamps are ISO 8601. `SBATCH_*`
variables are kept: they carry submission defaults a site or user wants.

## Validation in the Slurm layer

Inputs are validated where they become command-line arguments
(`internal/slurm/validate.go`), so every caller is protected. Arguments
never pass through a shell; validation additionally guarantees a value
cannot be taken as an option, cannot add a `Key=value` pair to `scontrol
update`, and contains no control characters. Options are passed as single
`--name=value` arguments. The MCP layer publishes the same patterns in its
JSON Schemas.

## Commands run in their own process group

Each command starts in a new process group; on timeout the whole group is
killed with SIGKILL, and `WaitDelay` bounds how long the server waits for
output pipes held open by anything that escaped the group. Captured
output is capped (256 MiB per stream) so a runaway command cannot exhaust
memory.

## Cancel checks the job first

`scancel` exits 0 without a message for a job ID that does not exist
(recorded on every release), so `cancel_job` first looks the job up and
reports "not found" or "already finished" itself.

## Tool results: summary, JSON and structured content

Every tool returns a typed object as structured content (with an output
schema generated from the Go type) and two text blocks: a one-line
summary that names what usually matters (problem nodes, pending reasons,
warnings) and the same JSON as the structured content, for clients that
ignore structured content. List outputs are always arrays, never null.

## Failures are tool results, not protocol errors

A Slurm failure (unreachable controller, permission denied, unknown job,
...) is returned as a tool result with `isError` set and a message that
says what failed and why, including an excerpt of Slurm's stderr, so the
model can read it and react. Protocol errors are reserved for protocol
problems: unknown tools, and resources that do not exist (the
resource-not-found error, also used for malformed identifiers in resource
URIs).

## Hand-written input schemas

Input schemas are written out in `internal/mcpserver/schema.go` rather than
derived from the input structs, so they carry the validation patterns,
enums, bounds and `additionalProperties: false`. The SDK rejects
non-conforming calls before a handler runs; the Slurm layer validates
again, and a test checks the two agree. Patterns use only syntax common to
Go's RE2 and ECMA-262. State enums accept upper and lower case.

## Disabled tools are not registered

`--read-only` leaves out `submit_job`, `cancel_job`, `drain_node` and
`resume_node`; node administration additionally needs
`--allow-node-admin`. Unregistered tools cannot be called and do not
clutter the model's tool list, and the server instructions say which are
disabled. `--read-only` wins if both flags are given.

## Resources mirror the read-only tools

`slurm://cluster`, `slurm://nodes`, `slurm://nodes/{name}`, `slurm://jobs`
and `slurm://jobs/{id}` return the same JSON as `cluster_health`,
`list_nodes`, `get_node`, `list_jobs` and `get_job_status`, for clients
that attach context through resources rather than tool calls.

## Fake Slurm commands written in Go

The standalone end-to-end tests run the real slurm-mcp binary against
fake Slurm commands: one small Go program (`test/fakeslurm`) installed
under each command's name, which acts as the command it was invoked as and
replays the output recorded from real Slurm in `testdata/`. Writing it in
Go rather than as shell scripts keeps it portable (no dependency on a
particular shell or on utilities that differ between systems), reviewable
and lint-checked, and lets it share the fixtures with the unit tests. It
interprets the options slurm-mcp uses, not Slurm's full syntax, and fails
loudly (and the tests fail) on anything else. Scenarios (unreachable
controller, slurmdbd down, malformed output, hanging commands) are chosen
through environment variables; missing commands are simulated by not
installing them.

## A controller that does not answer in time is down

`cluster_health` reports the controller (or accounting) as `down` when
`scontrol ping` (or the `sacct` probe) does not finish within the
timeout, with the timeout in the detail. Slurm's own ping reports an
unresponsive controller as DOWN, after its own, longer timeout.

## Forced parse modes are strict

`--parse-mode=json` uses `--json` for every command and reports an error
if one lacks it, instead of switching to text; this makes the flag useful
for checking what a cluster supports. In auto mode a command that rejects
`--json` falls back to text, and node queries fall back from `scontrol`
to `sinfo` when only `sinfo` is installed.

## Docker build

`scripts/docker-build.sh` (also `make docker-build`) builds linux/amd64 and
linux/arm64 inside Docker and copies the binaries, `SHA256SUMS` and `LICENSE` to
`dist/docker/`, so a developer needs only a Docker engine, not Go, `make`
or the linters. It follows the same design as the Transporter project's
Docker build:

- The Go image, `golang:1.27.5-bookworm`, matches `go.mod`'s toolchain line
  and is pinned by digest. Dependabot proposes updates.
  `GOTOOLCHAIN=local` keeps the go command from fetching another
  toolchain, so the pinned image is what builds.
- The builder runs on the host's architecture (`--platform=$BUILDPLATFORM`)
  and cross-compiles with `CGO_ENABLED=0`, so no emulation is needed.
- `go mod verify` checks the module downloads against `go.sum`.
- `.dockerignore` is an allowlist (`go.mod`, `go.sum`, `cmd/`, `internal/`,
  `LICENSE`): nothing else, `.git` included, enters the build context. The
  version is therefore computed on the host (`git describe`) and passed in
  as a build argument.
- The final stage is an empty (`scratch`) image holding only the
  artifacts. The script creates a container from it without starting it
  and copies them out with `docker cp`. The build needs BuildKit (the
  default builder in current Docker), which sets `BUILDPLATFORM`.
- Only Linux is built, on amd64 and arm64, the same pair as the GoReleaser
  releases (maintainer decision). The code compiles for macOS and Windows,
  but slurm-mcp needs the Slurm client commands, which run on Linux; from
  a Mac or Windows desktop it is run on a login node over SSH. `PLATFORMS`
  limits the build further.
- The `docker build` CI job runs the script, verifies the
  checksums and runs the Linux binary, so the build keeps working.

## Install script

`scripts/install.sh` (also `make install`) builds the binary for the host's
architecture and installs it as `$PREFIX/bin/slurm-mcp`, by default
`/usr/local/bin/slurm-mcp`. It is a port of the Transporter project's
install script, with these differences:

- Linux only, on amd64 and arm64, like the builds. On another OS it exits
  with a pointer to installing on the cluster's login node.
- `PREFIX` (default `/usr/local`) chooses the directory. slurm-mcp usually
  runs on login nodes, where users rarely have root, so a target directory
  the user can write (for example `PREFIX=$HOME/.local`) is installed
  without elevation. Transporter installs only to `/usr/local/bin`.
- The Docker build is limited to the host's architecture
  (`PLATFORMS=linux/<arch>`), so only the binary it installs is built.

As in Transporter:

- The Docker build (see "Docker build") is the default; `--local` runs
  `make build` with `GOOS` and `GOARCH` set to the host, so a stray `GOOS`
  in the environment cannot install a binary for another platform. The
  Docker binary is checked against `SHA256SUMS`, and either binary must run
  (`-version`) before it is installed.
- When root is needed, it is checked before the build (`sudo -v`, else
  `doas true`), so a user without it finds out before waiting for a build.
  Only `mkdir -p` and `install -m 0755` run elevated. Invoked under sudo or
  doas (`SUDO_USER`/`DOAS_USER` set) the script refuses, since the build
  would run as root and leave root-owned files in the checkout; a plain
  root shell runs everything without elevation.
- The `install` CI job runs the script for real on Ubuntu runners, which
  have passwordless sudo, once with the Docker build and once with the
  local build. It checks that a run under sudo is refused before
  building, that the installed binary is root-owned and runs, that no build
  output is root-owned, that a second run replaces the installed binary,
  and that `PREFIX` installs into a user directory without root. There is
  no macOS entry, unlike Transporter's, because slurm-mcp isn't built for
  macOS.

## WORKAROUNDs

Every `WORKAROUND:` marker in the repository (Go, shell, Dockerfile, YAML)
is listed here. `make workarounds` lists them and fails if one is missing
from this section.

1. **cgroup plugin in the test cluster** —
   `deploy/test-cluster/entrypoint.sh`. slurmd 22.05 and later initialise
   a cgroup plugin at startup even when no configured plugin uses cgroups,
   and containers have neither systemd nor a writable cgroup tree. 24.05
   and later accept `CgroupPlugin=disabled`; for 22.05 to 24.04 the
   entrypoint names `cgroup/v1`, which loads without a v1 hierarchy and is
   never used (`proctrack/linuxproc`, `task/none`). Rejected alternative:
   privileged containers with a delegated cgroup tree, which would make
   the test cluster harder to run (rootless Docker, CI runners).
2. **finished jobs in old squeue JSON** — `internal/slurm/client.go`
   (`ListJobs`). Before 23.02, `squeue --json` includes recently finished
   jobs in its default listing; they are dropped so every mode and release
   agrees. Only reachable with `--parse-mode=json` on those releases.
   Rejected alternative: relying on squeue's default filter, which those
   releases' JSON output ignores.
3. **sacct exits 0 with slurmdbd down** — `internal/slurm/client.go`
   (`run`). Before 23.02, `sacct` prints its connection errors on stderr
   and exits 0 with empty output when it cannot reach slurmdbd, which
   would read as "no finished jobs". A successful `sacct` whose stderr
   matches the accounting-unavailable patterns is treated as a failure.
   Found by the standalone e2e suite replaying the 21.08 and 22.05
   recordings. Rejected alternative: treating any stderr from sacct as
   failure, which would break on harmless warnings.
