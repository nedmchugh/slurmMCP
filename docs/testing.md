# Testing

| Kind            | Command                  | Needs                   | In CI                  |
|-----------------|--------------------------|-------------------------|------------------------|
| Unit            | `make test`              | Go                      | yes, with `-race` and coverage |
| Fuzz            | `make fuzz`              | Go                      | yes, 15 s per target   |
| Standalone e2e  | `make e2e`               | Go, a Unix system       | yes                    |
| Live e2e        | `make e2e-live`          | working Slurm commands  | by hand (`e2e-live`)   |
| Live e2e in the test cluster | `make e2e-live-cluster` | Go, Docker   | by hand (`e2e-live`)   |
| Lint            | `make lint`              | golangci-lint v2        | yes                    |

No test needs a live cluster unless you opt in. `make all` runs lint, the
unit tests with the race detector, and the build.

## Unit tests

```sh
make test         # go test ./...
make test-race    # with the race detector
make cover        # coverage of internal/, written to coverage.out
```

- **Parsers** (`internal/slurm/parse_*_test.go`) are table-driven over every
  recorded release in `testdata/`, in both JSON and text mode. They cover:
  - compound node states, drained nodes, down nodes;
  - job arrays, pending reasons, held jobs;
  - a node reason and a job name containing `|`;
  - empty clusters, and failure output.

  For releases whose JSON is complete, a test checks that JSON and text
  agree. Malformed output (truncated JSON, wrong field counts, odd
  values) has its own tests.
- **The Slurm client** (`client_test.go`) runs against a fake `Executor`.
  This checks the exact command and arguments built for each operation,
  the version and mode detection, the per-command JSON fallback, and the
  error mapping for every failure mode, using recorded stderr where there
  is some. The failure modes are: missing binary, timeout, non-zero exit,
  unreachable controller, accounting down, permission denied and garbage
  output.
- **The real `ExecRunner`** (`executor_test.go`) runs the test binary as
  a stand-in command. This tests timeouts that kill the process group,
  the output cap, stdin, and environment sanitising.
- **Input validation** (`validate_test.go`) covers valid and invalid job
  IDs, node, partition and user names, reasons and submissions, including
  injection attempts such as `node1; rm -rf /`, `--help` and
  `c1 State=RESUME`.
- **MCP handlers** (`internal/mcpserver/*_test.go`) call every tool and
  resource through the SDK's in-memory transport, against a fake Slurm
  client. They check which tools each combination of `--read-only` and
  `--allow-node-admin` registers, annotations, structured content and
  summaries, error results, resource-not-found, logging, and that the
  input schemas reject hostile input before the client is called.

Coverage of `internal/` is above 95%. CI uploads `coverage.out` and an
HTML report as artifacts and prints the total in the job summary.

## Fuzz tests

```sh
make fuzz                 # every target, 10 s each
make fuzz FUZZTIME=5m     # longer
go test ./internal/slurm -run '^$' -fuzz '^FuzzParseNodesJSON$' -fuzztime 1m
```

There is a target for each parser (nodes, jobs and sacct, each in JSON
and text), for version, ping and sbatch output, for node-state
normalisation, for duration parsing, and for the validators. The validator
target checks that any accepted value can't be read as an option and
contains no whitespace, shell metacharacters or `=`. Every target is
seeded with all the recorded output. Failing inputs that Go saves under
`internal/slurm/testdata/fuzz/` should be committed with the fix, so they
become regression tests.

## Standalone end-to-end tests

```sh
make e2e      # go test -tags e2e -race ./test/e2e/
```

The suite builds the real `slurm-mcp` binary, starts it as a subprocess,
and drives it over stdio with the MCP Go SDK's client: initialize, list
tools, call every tool, read every resource.

The Slurm commands are fakes. [`test/fakeslurm`](../test/fakeslurm/main.go)
is one small Go program, linked into a temporary directory under the names
`sinfo`, `squeue`, `sacct`, `scontrol`, `sbatch` and `scancel`. The tests
put that directory first on `PATH` (or pass it as `-slurm-bin-dir`). The
fake acts as the command it was invoked as: it recognises the options
slurm-mcp uses and replays the matching recorded output, including stderr
and exit code. Anything it doesn't recognise makes it fail loudly, and a
test checks that this never happened.

The fakes are in Go rather than shell scripts for three reasons. They need
no particular shell or utilities. They are linted and reviewed like the
rest of the code. And they share the fixture files with the unit tests.

Environment variables select the behaviour:

| Variable                      | Meaning |
|-------------------------------|---------|
| `FAKESLURM_FIXTURES`          | the `testdata/slurm-<release>` directory to replay |
| `FAKESLURM_SCENARIO`          | `healthy` (default), `unreachable` (recorded "controller stopped" output), `dbd-down` (recorded "slurmdbd stopped" output from sacct), `malformed` (truncated JSON, text without separators), or `hang` (sleep, after starting a child process) |
| `FAKESLURM_SCENARIO_COMMANDS` | the commands the scenario applies to, comma-separated; the others stay healthy |
| `FAKESLURM_VERSION`           | override the `--version` output; `fail` makes it fail |
| `FAKESLURM_LOG`               | a file to which each invocation is appended as JSON: arguments, stdin length, PIDs and environment |

The scenarios in `test/e2e/standalone_test.go`:

- **A healthy cluster, for each recorded release** (21.08, 22.05, 23.11,
  24.11, 25.11, 26.05): every tool, with successes and errors, and every resource. It
  also checks, from the fake's log, that the environment was sanitised,
  that `SBATCH_*` was kept, and that scripts reached sbatch on stdin or by
  path.
- **`--read-only`** and the default flags: which tools exist.
- **Missing binaries**: some missing (node queries fall back to `sinfo`,
  and sacct warnings appear), and all missing with `-slurm-bin-dir`
  pointing at an empty directory while `PATH` has every fake.
- **Unreachable controller**: errors, `cluster_health` reporting the
  controller down, and job status from accounting.
- **slurmdbd down**: warnings instead of failures, and accounting reported
  down.
- **Malformed output**: parse errors, and the server keeps working.
- **A command that hangs**: a timeout error within the limit, the hung
  process and its child killed, and other tools unaffected.
- **Parse modes**: forced JSON (strict), forced text (no `--json` ever),
  auto on an old release (text), and an unknown version (per-command
  fallback).
- **Hostile input**: rejected, and no Slurm command runs.
- **stdout carries only JSON-RPC**, even with debug logging. `-version`
  prints to stderr.

## Live end-to-end tests

Live mode runs the same suite's `TestLive*` tests against the real Slurm
commands on the current machine. It is opt-in:

```sh
SLURM_MCP_E2E_LIVE=1 go test -tags e2e -v -run '^TestLive' ./test/e2e/
make e2e-live     # the same
```

| Variable | Effect |
|----------|--------|
| `SLURM_MCP_E2E_LIVE=1` | Turns live mode on. The read-only checks always run: `cluster_health` (the controller must be up), `list_nodes`, `get_node`, `list_jobs` (with finished jobs, if accounting is up), and the resources. |
| `SLURM_MCP_E2E_PARTITION=<name>` | Turns on the job tests in that partition. They submit `sleep 300`, poll until it's pending or running, cancel it and confirm it ends CANCELLED. They submit `hostname` and wait for COMPLETED with exit code 0:0 (only if accounting is up). They check that a submission to a partition that doesn't exist is rejected. Jobs write to `/dev/null` and are cancelled in cleanup if a test fails. |
| `SLURM_MCP_E2E_NODE=<name>` and `SLURM_MCP_E2E_ALLOW_NODE_ADMIN=1` | Turns on the node admin tests, which are destructive and need Slurm admin rights. They drain the node with a reason naming the test and a timestamp, check it's drained (with the reason, and under `state=drain`), resume it, and check it's back. A node that is already drained or down is skipped, so an admin's drain is never undone. Cleanup always tries to resume the node, and if that fails, prints the command to do it by hand. |
| `SLURM_MCP_E2E_BINARY=<path>` | Tests this slurm-mcp binary instead of building one. |
| `SLURM_MCP_E2E_ARGS="<flags>"` | Extra slurm-mcp flags, for example `-slurm-bin-dir=/opt/slurm/bin -parse-mode=text`. |

The server runs with `-log-level=debug`. When a test fails, its stderr is
printed. That shows every Slurm command run, with its arguments, exit code
and stderr, which is usually what you need to diagnose a problem on a real
cluster.

### Against the test cluster

```sh
make e2e-live-cluster   # deploy/test-cluster/run-live-e2e.sh
```

This builds both binaries, starts the container cluster, runs its smoke
test (`sinfo`, `srun -N1 hostname`), and runs the whole live suite inside
the `slurmctld` container: job tests in `debug`, node admin tests on `c1`.
Choose the Slurm release with `SLURM_BASE_IMAGE` and `SLURM_IMAGE_TAG`. See
[deploy/test-cluster/README.md](../deploy/test-cluster/README.md), which
also covers running the suite on a real cluster's login node without a Go
toolchain.

### In GitHub Actions

The `e2e-live` workflow runs only by hand: Actions, then e2e-live, then
**Run workflow**.

- **`target: test-cluster`** runs `run-live-e2e.sh` on a GitHub-hosted
  runner, for the Slurm release you choose.
- **`target: self-hosted`** runs `make e2e-live` on a self-hosted runner
  attached to a real cluster.

To set up the self-hosted runner:

1. Install a [self-hosted runner](https://docs.github.com/actions/hosting-your-own-runners)
   on a login node, or another machine with working Slurm commands. Run it
   as a dedicated service account, not as a person.
2. Give the runner the labels `self-hosted`, `linux` and `slurm`. The job
   uses `runs-on: [self-hosted, linux, slurm]`.
3. Install Go (or let `actions/setup-go` download it) and `make`.
4. Set **repository variables** (Settings, then Secrets and variables, then
   Actions, then Variables) for the tests you want:
   `SLURM_MCP_E2E_PARTITION`; `SLURM_MCP_E2E_NODE` and
   `SLURM_MCP_E2E_ALLOW_NODE_ADMIN=1` (only if the service account is a
   Slurm admin and draining that node is acceptable); and optionally
   `SLURM_MCP_E2E_ARGS`. Unset variables skip the tests they enable.

Self-hosted runners execute code from the repository. Restrict them to
trusted branches and workflows, and don't use them on public repositories
that accept pull requests from forks.

## Adding fixtures for a new Slurm release

1. Find a container image whose distribution packages the release, or
   extend `deploy/test-cluster/Dockerfile` to build it.
2. Run `deploy/test-cluster/capture-fixtures.sh <image>`. It starts the
   cluster with an extra broken node, runs a fixed scenario of jobs, drains
   and failures, and writes `testdata/slurm-<major.minor>/`. If slurmd
   doesn't start, look at the cgroup WORKAROUND in
   `deploy/test-cluster/entrypoint.sh`.
3. Run `make test e2e`. The fixture tests and the standalone e2e suite
   iterate over every `testdata/slurm-*` directory automatically.
4. Fix the parsers where they fail. Document any new behaviour in
   `testdata/README.md`, and add a `WORKAROUND:` marker plus a
   `docs/design-decisions.md` entry if the fix works around Slurm.

## Lint and other checks

```sh
make lint          # gofmt/goimports check, go vet, licence headers, golangci-lint
make workarounds   # lists WORKAROUND markers; fails if one isn't in docs/design-decisions.md
make vuln          # govulncheck
make tidy-check    # go.mod and go.sum are tidy
```
