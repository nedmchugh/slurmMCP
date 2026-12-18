# Architecture

slurm-mcp is a single Go binary. An MCP host (Claude Code, Claude Desktop,
...) starts it as a subprocess and talks to it over stdin and stdout. The
binary answers by running the standard Slurm client commands on the
machine where it runs.

```mermaid
flowchart LR
    host["MCP host<br/>(Claude Code, Claude Desktop)"]
    subgraph proc["slurm-mcp process"]
        direction TB
        main["cmd/slurm-mcp<br/>flags, logging, wiring"]
        mcp["internal/mcpserver<br/>tools, resources, schemas"]
        client["internal/slurm.Client<br/>operations, validation,<br/>version and mode, degradation"]
        parse["parsers<br/>JSON and text"]
        exec["Executor<br/>(ExecRunner: os/exec, no shell)"]
        main --> mcp --> client
        client --> parse
        client --> exec
    end
    host <-- "JSON-RPC over stdio" --> mcp
    exec --> cmds["sinfo, squeue, sacct,<br/>scontrol, sbatch, scancel"]
    cmds --> ctld[("slurmctld")]
    cmds --> dbd[("slurmdbd")]
    main -. "logs (slog)" .-> stderr["stderr"]
```

## Layers

**`cmd/slurm-mcp`** parses configuration from flags and environment
variables (`internal/config`; flags take precedence over the environment,
which takes precedence over defaults). It sets up `slog` logging to
**stderr**, finds the Slurm commands, detects the Slurm version, builds
the MCP server and runs it on the stdio transport until stdin closes or a
signal arrives. stdout carries only protocol messages. A linter rule bans
`fmt.Print*` and `os.Stdout` outside the fake Slurm commands, so code that
writes to stdout fails CI.

**`internal/mcpserver`** turns MCP requests into Slurm client calls and back.
It owns:

- the tool and resource definitions and the hand-written input schemas
  (patterns, enums, bounds, no unknown properties);
- the one-line summaries;
- which tools are registered, according to `--read-only` and
  `--allow-node-admin`;
- a middleware that logs every tool call and resource read.

Handlers never build command lines or parse Slurm output. They depend on a
`SlurmClient` interface, so the tests can use a fake.

**`internal/slurm`** is all of the Slurm knowledge:

- **`Client`** has one method per operation: `ListNodes`, `GetNode`,
  `ListJobs`, `GetJob`, `Health`, `SubmitJob`, `CancelJob`, `DrainNode`,
  `ResumeNode`. Each validates its inputs, builds the commands, runs them,
  parses the output, and maps failures to typed errors.
- **Command builders** (`commands.go`) are pure functions from a request to
  a `Command{Name, Args, Stdin}`. Unit tests check them argument by
  argument.
- **Parsers** (`parse_json.go`, `parse_text.go`) turn output into the
  typed models in `models.go`.
- **Validation** (`validate.go`) is the single source of the input rules.
  The MCP schemas publish the same patterns, and a test checks they agree.
- **Errors** (`errors.go`) classify a failure by exit status and stderr into
  kinds:

  | Kind                     | Meaning                                        |
  |--------------------------|------------------------------------------------|
  | `unreachable`            | slurmctld can't be reached                     |
  | `accounting_unavailable` | slurmdbd can't be reached                      |
  | `not_found`              | the job or node doesn't exist                  |
  | `permission_denied`      | Slurm refused this user                        |
  | `invalid_request`        | Slurm rejected the request                     |
  | `invalid_input`          | slurm-mcp rejected the input before running anything |
  | `command_not_found`      | the Slurm command isn't installed              |
  | `timeout`                | the command didn't finish in time              |
  | `parse`                  | the output wasn't understood                   |
  | `json_unsupported`       | the command doesn't support `--json`           |
  | `command_failed`         | any other failure                              |

  Each kind has a message written for the person (or model) reading it.

## The Executor

```go
type Executor interface {
    Run(ctx context.Context, cmd Command) (Result, error)
}
```

All command execution goes through this one interface. The production
implementation, `ExecRunner`:

- runs the binary found at startup with `exec.CommandContext` and an
  argument list, never through a shell;
- applies the per-command timeout (`--timeout`, default 30 s);
- starts the command in its own process group and kills the whole group
  if it runs past the timeout, so a stuck command can't leave children
  behind;
- caps captured output at 256 MiB per stream;
- passes an environment with the variables that change Slurm's output
  removed (`SQUEUE_FORMAT`, `SINFO_SORT`, `SACCT_FORMAT`, `SLURM_TIME_FORMAT`,
  `SCANCEL_*`, ...), and sets `SLURM_TIME_FORMAT=standard`;
- returns a non-zero exit as a `Result`, not an error, so the client can
  read stderr and classify the failure.

Unit tests use a fake `Executor`, which checks the exact commands and
replays recorded output. The end-to-end tests replace the Slurm binaries
themselves (see [testing.md](testing.md)).

## Parsing strategy and versions

At startup the client runs `sinfo --version` (or `scontrol --version` if
`sinfo` is missing) and chooses a parse mode:

```mermaid
flowchart TD
    start([startup]) --> forced{"--parse-mode<br/>json or text?"}
    forced -- yes --> useForced["use it for every command<br/>(strict: no fallback)"]
    forced -- "no (auto)" --> v{"version detected?"}
    v -- ">= 23.02" --> json["JSON mode"]
    v -- "< 23.02" --> text["text mode"]
    v -- "unknown" --> json
    json --> run["run with --json"]
    run -- "rejected: option or<br/>serializer missing" --> mark["remember: this command uses text"]
    mark --> textcmd["run with the -o format"]
```

- **JSON first.** JSON output is unambiguous, so it's preferred. Auto mode
  uses it only from Slurm 23.02. Before that, the recorded JSON output
  loses information (users, exit codes, time limits), and `scontrol` has
  no `--json`. See [design-decisions.md](design-decisions.md).
- **Per-command fallback.** If a command rejects `--json`, that command
  switches to text mode for the rest of the process. The others keep
  using JSON.
- **Tolerant decoding.** The JSON structs accept both encodings Slurm has
  used:
  - numbers as plain values or as `{"set", "infinite", "number"}` objects;
  - states as strings or arrays;
  - exit codes as raw wait statuses or as objects.

  `NO_VAL` and `INFINITE` sentinels are recognised.
- **Explicit text formats.** Text mode uses `-o` formats with `|` between
  fields. The one free-text field (node reason, job name) is last, and
  lines are split with a field limit, so a `|` inside it is safe.
- **One model.** Both modes produce the same `Node` and `Job` values. Node
  states are normalised to one base state plus flags. Filters are applied
  by slurm-mcp after parsing, so results don't depend on how a release
  filters.

The fixture tests parse every recorded release in both modes. They check
that JSON and text agree wherever the JSON output is complete.

## Degradation

slurm-mcp keeps working with whatever part of Slurm is available. It
reports what is missing instead of failing outright.

| Situation | Behaviour |
|-----------|-----------|
| A Slurm command isn't installed | The server starts. Tools that need the command return `X not found on PATH; <feature> unavailable`. `cluster_health` lists it. Node queries use `sinfo` if `scontrol` is missing. |
| No Slurm commands at all | The server starts. `cluster_health` reports every command missing, the version unknown, and the services `unknown`. |
| slurmctld unreachable | Queue and node tools return `cluster unreachable: ...`. `cluster_health` reports the controller `down`. `get_job_status` still answers from accounting, with a warning. |
| slurmdbd unreachable, or accounting not configured | Active jobs are still listed, with a warning that finished jobs are omitted. `get_job_status` for a finished job explains that history couldn't be checked. `cluster_health` reports accounting `down` or `disabled`. |
| A command hangs | It is killed with its process group after `--timeout`. The tool returns a timeout error, and other tools are unaffected. |
| Output isn't understood | The tool returns `could not parse X output (json mode)` with the start of the output. The server keeps running. |
| The version can't be detected | JSON is tried first, with the per-command fallback to text. |

Every mutating action (`submit_job`, `cancel_job`, `drain_node`,
`resume_node`) is logged at info level, with its arguments and outcome. A
submitted script's contents are never logged. Set `--log-level=debug` to
log every Slurm command with its arguments, exit code and duration, plus
stderr when it fails.

## Repository layout

```text
cmd/slurm-mcp/          main: configuration, logging, wiring
internal/config/        flags and environment variables
internal/mcpserver/     MCP tools, resources, schemas, summaries
internal/slurm/         Slurm client, commands, parsers, validation, errors
test/fakeslurm/         fake Slurm commands for the standalone e2e tests
test/e2e/               end-to-end tests (build tag e2e)
testdata/slurm-*/       output recorded from real Slurm releases
deploy/test-cluster/    container cluster for live tests and recordings
scripts/                licence-header check, WORKAROUND list, fuzz runner
```
