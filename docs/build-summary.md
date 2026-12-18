# slurm-mcp build summary

The build is finished: all six phases are done and committed, one commit per
phase. Lint, unit tests with the race detector, the end-to-end suite, the
WORKAROUND check, `go mod tidy` and govulncheck all pass. The live suite also
passed inside the container cluster on Slurm 21.08, 22.05, 23.11 and 24.11,
and no containers are left running.

## What was built

**slurm-mcp** is a single static Go binary that speaks MCP over stdio, using
the official Go SDK. It has the nine tools and five `slurm://` resources from
the spec.

- **Output:** each tool returns structured JSON plus a one-line summary. Slurm
  failures come back as readable tool errors.
- **Safety:** `--read-only` hides every tool that changes the cluster. Drain
  and resume only exist with `--allow-node-admin`. Inputs are checked twice
  and commands never run through a shell.
- **Parsing:** auto mode uses JSON from Slurm 23.02 and text output before
  that. The recorded 21.08 and 22.05 JSON turned out to be incomplete, so the
  threshold isn't 21.08.
- **Degradation:** the server keeps working with missing commands, a down
  controller or slurmdbd, hanging commands, or unreadable output, and says
  what is unavailable.
- **Fixtures:** recorded from real Slurm 21.08, 22.05, 23.11 and 24.11 in
  containers, none written by hand.

## How to run it

```sh
make build                                  # writes bin/slurm-mcp
claude mcp add slurm -- slurm-mcp --read-only
```

The README has Claude Code and Claude Desktop config examples, including
running it on a login node over SSH.

## Running the tests

- **Unit:** `make test`, `make test-race`, `make cover` (98.5% coverage of
  `internal/`)
- **Fuzz:** `make fuzz`
- **Standalone end-to-end:** `make e2e`, which runs the real binary against
  fake Slurm commands written in Go
- **Live:** `make e2e-live` (set `SLURM_MCP_E2E_PARTITION` / `_NODE` /
  `_ALLOW_NODE_ADMIN=1` to enable job and node tests), or
  `make e2e-live-cluster` to run it in the throwaway container cluster
- **Lint:** `make lint`

## WORKAROUNDs

All three are listed in `docs/design-decisions.md`:

1. **Test cluster cgroup setting** (`deploy/test-cluster/entrypoint.sh`):
   slurmd fails to start in containers without it.
2. **sacct exits 0 when slurmdbd is down on Slurm before 23.02**: the
   end-to-end suite found this. The server was silently reporting "no
   finished jobs"; it now reports accounting as unavailable.
3. **Old `squeue --json` lists finished jobs** among active ones on releases
   before 23.02; the server drops them.

## Not verified

- **GitHub workflows have never run on GitHub.** They pass actionlint, the
  release config built a local snapshot, and the live workflow's script ran
  locally.
- **No real multi-node cluster was tested.** Site setups such as
  `PrivateData`, federation and heterogeneous jobs are untested.
- **Slurm 23.02, 24.05 and 25.x have no recorded output**, so their behaviour
  is inferred.
- **Real Claude Code and Claude Desktop sessions weren't tried**, including
  the SSH setup. The protocol was tested with the SDK's client and with raw
  JSON-RPC.

## Things to do

- **Replace `OWNER`** in the module path, imports and URLs once the
  repository exists.
- **Set a Code of Conduct contact.** It currently points to GitHub's private
  reporting form.
- **Turn on the required checks** listed in CONTRIBUTING.md in GitHub's
  settings. CodeQL on a private repository needs GitHub Advanced Security;
  without it, leave that check out.
- **`prompt/` is untracked** on purpose.

One change beyond the spec: govulncheck flagged standard-library
vulnerabilities in Go 1.27.4, fixed in 1.27.5. `go.mod` pins
`toolchain go1.27.5`, so builds and `go install` pick up the fixed version.

## Suggested next steps

1. Push to GitHub and run the `e2e-live` workflow by hand.
2. Run `make e2e-live` against a real cluster.
3. Record output from newer Slurm releases with `capture-fixtures.sh`.
4. Tag `v0.1.0` to try the release workflow.
