# slurm-mcp

slurm-mcp is a [Model Context Protocol](https://modelcontextprotocol.io) (MCP)
server for [Slurm](https://slurm.schedmd.com/) clusters. It lets an AI
assistant such as Claude answer questions like these, and act on the
answers:

- "Which nodes are down, and why?"
- "Why is my job still pending?"
- "Did last night's run fail?"

It works through the standard Slurm client commands, with the permissions
of the user who runs it.

It is a single static Go binary. It speaks MCP over stdio and needs no
daemon, database or network port.

## What it provides

| Tool | What it does |
|------|--------------|
| `list_nodes` | Nodes with state, partitions, CPUs, memory and drain/down reason. Can filter by partition or state. |
| `get_node` | Every detail of one node. |
| `list_jobs` | Pending and running jobs, and optionally recently finished ones from accounting. Can filter by user, partition or state. |
| `get_job_status` | One job's state, reason, exit code and times: from the queue, or from accounting once it has finished. |
| `cluster_health` | Slurm version, which commands are installed, and whether slurmctld and slurmdbd respond. |
| `submit_job` | Submit a batch script with `sbatch`. *Not with `--read-only`.* |
| `cancel_job` | Cancel a pending or running job. *Not with `--read-only`.* |
| `drain_node` | Drain a node, with a reason. *Only with `--allow-node-admin`.* |
| `resume_node` | Return a node to service. *Only with `--allow-node-admin`.* |

| Resource | Contents |
|----------|----------|
| `slurm://cluster` | Same as `cluster_health` |
| `slurm://nodes`, `slurm://nodes/{name}` | All nodes, or one node |
| `slurm://jobs`, `slurm://jobs/{id}` | Active jobs, or one job |

Every tool returns structured JSON (with an output schema) and a one-line
summary. Failures come back as tool errors that say what went wrong, for
example `cluster unreachable: squeue could not contact slurmctld while
trying to list jobs`. [docs/tools.md](docs/tools.md) has every input,
output and Slurm command.

## Requirements and assumptions

- **Slurm client commands** (`sinfo`, `squeue`, `sacct`, `scontrol`,
  `sbatch`, `scancel`) installed and working for the user on the machine
  where slurm-mcp runs. This is usually a login node, or any host
  configured as a Slurm client. If running `sinfo` works for you there,
  slurm-mcp will work too. The commands are found on `PATH`, or in
  `--slurm-bin-dir`.
- **Authentication handled by Slurm**, normally munge: `munged` running and
  the cluster's key in place. slurm-mcp doesn't deal with authentication;
  the commands do.
- **Accounting (slurmdbd)** is optional. Without it, everything works
  except history of finished jobs, and slurm-mcp tells you so.
- **Slurm 21.08 or later.** Tested against 21.08, 22.05, 23.11, 24.11, 25.11 and 26.05.
  JSON output is used from 23.02 and text output before that.
- Linux on amd64 or arm64. It should build on other Unix systems.

If some commands are missing, slurm-mcp still starts. The tools that need
them report what is unavailable, and `cluster_health` lists them.

## Install

**From a release:** download the archive for your architecture from the
releases page, check it against `slurm-mcp_<version>_checksums.txt`, and
put `slurm-mcp` on your `PATH`:

```sh
sha256sum --check --ignore-missing slurm-mcp_*_checksums.txt
tar xzf slurm-mcp_*_linux_amd64.tar.gz slurm-mcp
install -m 0755 slurm-mcp ~/.local/bin/
```

**With Go** (the version in `go.mod` or later):

```sh
go install github.com/nedmchugh/slurmMCP/cmd/slurm-mcp@latest
```

**From source:**

```sh
git clone https://github.com/nedmchugh/slurmMCP && cd slurmMCP
make build        # writes bin/slurm-mcp (static, CGO_ENABLED=0)
```

**From source, with only Docker:** no Go, `make` or other tools needed on
the machine. The build runs in a pinned Go container and cross-compiles
for Linux on amd64 and arm64:

```sh
git clone https://github.com/nedmchugh/slurmMCP && cd slurmMCP
./scripts/docker-build.sh      # or: make docker-build
```

This writes `dist/docker/` with two static binaries,
`slurm-mcp-linux-amd64` and `slurm-mcp-linux-arm64`, plus `SHA256SUMS` and
`LICENSE`. Docker can run on any OS, including a Mac. Copy the binary for
the architecture of the machine where Slurm runs to that machine, as
`slurm-mcp`, for example:

```sh
install -m 0755 dist/docker/slurm-mcp-linux-amd64 ~/.local/bin/slurm-mcp
```

Only Linux is built, because slurm-mcp needs the Slurm client commands.
To use it from a Mac or Windows desktop, run it on a login node over SSH
(see [Claude Desktop](#claude-desktop)).

Options, as environment variables: `PLATFORMS="linux/amd64"` builds only
that platform, `VERSION` sets the version stamped into the binaries
(default: `git describe`), and `DOCKER` names the engine's CLI (default
`docker`; only Docker has been tried). An optional first argument changes
the output directory.

**With the install script,** on the Linux machine where Slurm runs: it
builds for that machine's architecture and installs the binary in one
step.

```sh
git clone https://github.com/nedmchugh/slurmMCP && cd slurmMCP
./scripts/install.sh                        # /usr/local/bin/slurm-mcp, Docker build
./scripts/install.sh --local                # the same, built with Go and make
PREFIX=$HOME/.local ./scripts/install.sh    # ~/.local/bin/slurm-mcp, no root needed
```

The build runs as you, never as root. Root is used only to copy the binary
into a directory you can't write, through `sudo` (or `doas`), and the
script checks that it can get root before building. Don't run it with
`sudo`: it refuses, because the build would then leave root-owned files in
the checkout. On a login node without root, use `PREFIX`. `make install`
runs the script with the defaults.

Check it: `slurm-mcp -version` prints the version on stderr.

## Quick start

On a machine where the Slurm commands work, with
[Claude Code](https://docs.claude.com/en/docs/claude-code):

```sh
claude mcp add slurm -- slurm-mcp --read-only
claude
> Which nodes are drained or down, and why?
> Show my jobs that failed in the last 24 hours.
```

Once you're happy with it, drop `--read-only` so Claude can submit and
cancel jobs. Add `--allow-node-admin` if you're a Slurm administrator and
want it to drain and resume nodes.

## Configuring MCP hosts

slurm-mcp is a stdio server. The host starts it as a subprocess, so it
must run where the Slurm commands are.

### Claude Code

```sh
# Just for you, in the current project:
claude mcp add slurm -- /usr/local/bin/slurm-mcp --read-only

# For everyone working in this project (writes .mcp.json):
claude mcp add --scope project slurm -- slurm-mcp
```

Or write `.mcp.json` in the project root by hand:

```json
{
  "mcpServers": {
    "slurm": {
      "command": "slurm-mcp",
      "args": ["--read-only"],
      "env": {
        "SLURM_MCP_TIMEOUT": "60s"
      }
    }
  }
}
```

### Claude Desktop

Claude Desktop runs on your own computer. Usually the Slurm commands are
on a login node, so run slurm-mcp there over SSH: stdio works through
`ssh` unchanged. Edit `claude_desktop_config.json`, which you can open
from Claude Desktop's **Settings, then Developer, then Edit Config**:

```json
{
  "mcpServers": {
    "slurm": {
      "command": "ssh",
      "args": ["-T", "-o", "BatchMode=yes", "login.cluster.example.org", "slurm-mcp", "--read-only"]
    }
  }
}
```

This needs non-interactive SSH login (a key, or an SSH agent, with the
host key already known). slurm-mcp must be installed on the login node.
`-T` keeps SSH from allocating a terminal, which would corrupt the
protocol stream.

If Claude Desktop runs on a machine with the Slurm commands, point it at
the binary directly:

```json
{
  "mcpServers": {
    "slurm": {
      "command": "/usr/local/bin/slurm-mcp",
      "args": ["--allow-node-admin"]
    }
  }
}
```

Restart Claude Desktop after editing the file.

## Configuration

Every flag can also be set with an environment variable. A flag takes
precedence over its variable.

| Flag | Environment variable | Default | Meaning |
|------|----------------------|---------|---------|
| `--read-only` | `SLURM_MCP_READ_ONLY` | `false` | Register only the read-only tools. |
| `--allow-node-admin` | `SLURM_MCP_ALLOW_NODE_ADMIN` | `false` | Register `drain_node` and `resume_node`. Ignored with `--read-only`. |
| `--timeout` | `SLURM_MCP_TIMEOUT` | `30s` | Timeout for each Slurm command. The command and its children are killed when it runs out. |
| `--slurm-bin-dir` | `SLURM_MCP_SLURM_BIN_DIR` | search `PATH` | Absolute path of the directory with the Slurm commands. When set, only this directory is used. |
| `--log-level` | `SLURM_MCP_LOG_LEVEL` | `info` | `debug`, `info`, `warn` or `error`. `debug` logs every Slurm command with its arguments, exit code and duration. |
| `--parse-mode` | `SLURM_MCP_PARSE_MODE` | `auto` | `auto` (JSON from Slurm 23.02, text before), `json` or `text`. |
| `--version` | | | Print the version and exit. |

Boolean variables take `true`/`false` or `1`/`0`. Logs go to **stderr**,
which MCP hosts usually record in their logs, because stdout carries
the protocol.

## Safety

- **slurm-mcp acts as the user who runs it.** Slurm decides what that user
  may see and do; slurm-mcp adds no privileges. Run it as an ordinary
  user unless you need administrator tools.
- **`--read-only`** removes `submit_job`, `cancel_job`, `drain_node` and
  `resume_node`. Removed tools aren't registered at all, so the model never
  sees them.
- **Node administration is off by default.** `drain_node` and
  `resume_node` exist only with `--allow-node-admin`, and need Slurm
  operator or administrator rights.
- **Inputs are validated** twice: by strict JSON Schemas (patterns,
  enums, bounds), then in the Slurm layer before anything runs. Commands
  run without a shell, with each value as a single argument. There is no
  generic "run a command" tool and no `srun`.
- **Each command has a timeout**, and captured output is capped.
- Mutating actions are logged at `info` with their arguments. Submitted
  script contents are never logged.
- MCP hosts can ask before each tool call. Keep that on for
  `cancel_job`, `drain_node` and `resume_node`.

See [SECURITY.md](SECURITY.md) for the security model and how to report
vulnerabilities.

## Running the tests

```sh
make test              # unit tests
make test-race         # with the race detector
make cover             # coverage report (coverage.out)
make fuzz              # every fuzz target, briefly (FUZZTIME=10s)
make e2e               # the real binary against fake Slurm commands (Go)
make lint              # gofmt/goimports, vet, licence headers, golangci-lint

# Live tests against the Slurm commands on this machine (opt-in):
make e2e-live
SLURM_MCP_E2E_PARTITION=debug make e2e-live          # plus submit/cancel jobs
SLURM_MCP_E2E_PARTITION=debug SLURM_MCP_E2E_NODE=node01 \
  SLURM_MCP_E2E_ALLOW_NODE_ADMIN=1 make e2e-live     # plus drain/resume (destructive)

# Live tests in a throwaway container cluster (Docker; FOR TESTING ONLY):
make e2e-live-cluster
```

[docs/testing.md](docs/testing.md) explains each kind of test, the fake
Slurm commands, and how to record output from a new Slurm release.
[deploy/test-cluster/](deploy/test-cluster/README.md) is the single-node
test cluster.

## Documentation

- [docs/tools.md](docs/tools.md): every tool and resource, with inputs,
  example output, the Slurm commands run and the permissions needed.
- [docs/architecture.md](docs/architecture.md): the layers, command
  execution, parsing and version handling, and degradation.
- [docs/testing.md](docs/testing.md): unit, fuzz, standalone and live
  end-to-end tests.
- [docs/design-decisions.md](docs/design-decisions.md): why things are the
  way they are, including every workaround for Slurm behaviour.
- [docs/dependencies.md](docs/dependencies.md): dependencies and their
  licences.
- [docs/branch-protection.md](docs/branch-protection.md): the required
  checks and branch protection settings for `main`.
- [CONTRIBUTING.md](CONTRIBUTING.md), [SECURITY.md](SECURITY.md),
  [CHANGELOG.md](CHANGELOG.md), [CODE_OF_CONDUCT.md](CODE_OF_CONDUCT.md).

## License

slurm-mcp is licensed under the [Mozilla Public License 2.0](LICENSE).
Slurm is a trademark of SchedMD LLC. This project isn't affiliated with or
endorsed by SchedMD.
