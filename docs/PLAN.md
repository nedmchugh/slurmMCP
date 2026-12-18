# slurm-mcp implementation plan

This plan was written before implementation began and is kept up to date as
the work proceeds. The checklist below records progress, so that an
interrupted build can be resumed from the first unchecked item.

## Progress

- [x] Phase 1: repo skeleton, licence check, linter, ci.yml, codeql.yml,
      minimal stdio server, this plan
- [x] Phase 2: Slurm layer (Executor, models, JSON and text parsers, fixtures,
      error mapping, version detection) with unit and fuzz tests
- [x] Phase 3: MCP tools and resources, input validation, safety flags,
      handler tests
- [x] Phase 4: fake Slurm binaries and standalone e2e suite (all degradation
      scenarios)
- [x] Phase 5: live e2e mode, single-node test cluster, e2e-live.yml
- [ ] Phase 6: documentation, release.yml, dependabot, templates, final
      quality pass

Each phase ends with `make lint test-race` (plus the e2e targets once they
exist) passing, and a git commit.

## Package layout

```
cmd/slurm-mcp/          main: flags, config, logging, server startup
internal/config/        flag + SLURM_MCP_* environment handling
internal/slurm/         Executor, command runner, binary discovery, typed
                        models, JSON and text parsers, error mapping,
                        version detection, input validation, Client
internal/mcpserver/     MCP tool/resource registration and handlers
testdata/               recorded Slurm output, per version (fixtures)
test/fakeslurm/         one Go program that acts as sinfo/squeue/... by argv[0]
test/e2e/               end-to-end suite (build tag `e2e`)
deploy/test-cluster/    docker compose single-node cluster (testing only)
scripts/                licence check, WORKAROUND listing, fuzz runner
docs/                   design and user documentation
```

This is the suggested layout with one change: input validation lives in
`internal/slurm` (validate.go), not in the MCP layer. The Slurm client is the
layer that turns values into command-line arguments, so it is the layer that
must refuse unsafe values; doing it there means every caller (MCP handler,
future CLI, tests) is protected, not only the handlers. The MCP layer also
declares JSON Schema patterns so that clients see the constraints up front.

## MCP surface

Tools (snake_case, annotations in brackets: RO=readOnly, D=destructive,
I=idempotent):

| Tool             | Annotations | Registered when                 |
|------------------|-------------|---------------------------------|
| `list_nodes`     | RO, I       | always                          |
| `get_node`       | RO, I       | always                          |
| `list_jobs`      | RO, I       | always                          |
| `get_job_status` | RO, I       | always                          |
| `cluster_health` | RO, I       | always                          |
| `submit_job`     | not D, not I| not `--read-only`               |
| `cancel_job`     | D, I        | not `--read-only`               |
| `drain_node`     | D, I        | `--allow-node-admin` and not RO |
| `resume_node`    | not D, I    | `--allow-node-admin` and not RO |

Resources: `slurm://cluster`, `slurm://nodes`, `slurm://nodes/{name}`
(template), `slurm://jobs`, `slurm://jobs/{id}` (template). All return
`application/json` of the same typed structs the tools return.

Every tool returns structured content (the typed struct) plus a short text
summary. Failures are tool results with `isError: true`.

## Slurm client layer

- `Executor` interface: `Run(ctx, Command) (Result, error)` where `Command`
  holds the binary name, argument list and optional stdin (needed to pass a
  batch script to `sbatch` without a temporary file) and `Result` holds
  stdout, stderr and exit code. The real implementation uses
  `exec.CommandContext` with an argument list (never a shell), its own
  process group, SIGKILL to the group on timeout, `WaitDelay` so orphaned
  grandchildren cannot hold pipes open, and a cap on captured output.
- Binary discovery at startup: `--slurm-bin-dir` if given, else `PATH`.
  Missing binaries give a typed error naming the feature that is unavailable.
- `Client` (concrete type behind a small interface used by the MCP layer)
  offers ListNodes, GetNode, ListJobs, GetJob, Health, SubmitJob, CancelJob,
  DrainNode, ResumeNode.

## Parsing strategy

- At startup run `sinfo --version`, record the version, and choose the
  parsing mode: `json` for Slurm >= 21.08, otherwise `text`. A
  `--parse-mode=auto|json|text` override exists for odd builds and tests.
- If a JSON call fails because the build lacks JSON support (stderr mentions
  the missing serializer/data_parser plugin or an unrecognised `--json`
  option), the client switches to text mode for the rest of the process,
  retries once, and reports the switch in cluster health.
- JSON commands: `scontrol --json show nodes|node X`, `squeue --json`,
  `sacct --json`, `scontrol --json show job X`. `scontrol` is used for node
  listings in JSON mode because its `nodes` array is stable across versions,
  whereas `sinfo --json` changed shape between releases.
- Text commands: `sinfo -N -h -o <fields joined by |>`, `squeue -h -o ...`,
  `sacct -n -P -o ...`, `scontrol -o show node X` (key=value). Free-text
  fields (reason, job name) are always placed last and the line is split
  with a limit, so a `|` inside them cannot shift columns.
- Tolerant decoding: unknown fields ignored; numbers accepted as plain
  numbers, strings, or the `{"set","infinite","number"}` objects used by
  data_parser v0.0.39+; states accepted as a string or an array of strings.
  Compound states (`IDLE+DRAIN`, `MIXED+DRAIN`, `DOWN*`, sinfo's `drained`,
  `draining`, `idle~`) are normalised to a base state plus flags.
- Parse errors are typed: command, mode, and a size-limited excerpt of raw
  output. Parsers never panic (fuzz tested).

## Degradation

Typed error kinds: binary missing, timeout, controller unreachable,
accounting unavailable/disabled, invalid job id, invalid node, invalid
partition, permission denied, parse failure, generic command failure.
`stderr` is pattern matched to choose the kind and an excerpt is kept.
`sacct` problems never affect the squeue/sinfo/scontrol paths.

## Test strategy

- Unit: table-driven parser tests over every fixture (both modes, two or
  more Slurm versions); fake Executor tests asserting exact argv for every
  operation and every error mapping; validation tests including injection
  strings; handler tests over the SDK in-memory transport with a fake
  client, including flag-dependent tool registration. Race detector on.
  Target >= 80% coverage of `internal/`.
- Fuzz: native Go fuzz targets per parser and for validators.
- Standalone e2e (`-tags e2e`): build `slurm-mcp` and `fakeslurm`, symlink
  fakeslurm as each Slurm command into a temp bin dir, drive the server
  with the SDK `CommandTransport` client. Scenarios: healthy, missing
  binaries, controller unreachable, slurmdbd down, malformed output, hang.
- Live e2e (`SLURM_MCP_E2E_LIVE=1`): same suite against real commands, with
  opt-in job and node-admin tests, run in CI against the docker compose
  cluster via `e2e-live.yml`.

## Fixtures

Real output is captured from Slurm running in containers (one image per
distribution release, giving different Slurm versions) by
`deploy/test-cluster/capture-fixtures.sh`. Four releases are recorded:
21.08, 22.05, 23.11 and 24.11 (see `testdata/README.md`). The container
cluster in `deploy/test-cluster/` was therefore started in phase 2, for
fixture capture; phase 5 finishes it (README, smoke test, live e2e).

Phase 2 changed two plan decisions, based on the recordings: auto mode uses
JSON only from Slurm 23.02 (earlier JSON output loses data), and the
JSON-to-text fallback is per command (scontrol lacks --json before 23.02
while the other commands have it).
