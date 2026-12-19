# Contributing to slurm-mcp

Thanks for helping. Bug reports, fixes, Slurm output from releases we
haven't tested, documentation and new tools are all welcome.

By contributing, you agree that your contributions are licensed under the
[Mozilla Public License 2.0](LICENSE), and you agree to follow the
[Code of Conduct](CODE_OF_CONDUCT.md). Report security problems privately,
as described in [SECURITY.md](SECURITY.md), not in public issues.

## Getting started

You need Go (the version in `go.mod` or later), `make`, and
[golangci-lint v2](https://golangci-lint.run/) for `make lint`. Docker is
needed only for the test cluster and the Docker build.

To build without installing any of that, `./scripts/docker-build.sh` (or
`make docker-build`) cross-compiles linux/amd64 and linux/arm64 in a
container and writes the binaries to `dist/docker/`; only a Docker engine is needed. See
[Install](README.md#install) for the options. If you change the
`Dockerfile` or the script, run it before opening the pull request.

```sh
make all          # lint, unit tests with the race detector, build
make e2e          # end-to-end tests against fake Slurm commands
make help         # every target
```

[docs/testing.md](docs/testing.md) explains each kind of test, and
[docs/architecture.md](docs/architecture.md) explains how the code fits
together.

## Making a change

1. For anything bigger than a small fix, open an issue first, so we can
   agree on the approach.
2. Keep Slurm knowledge in `internal/slurm` (commands, parsing, validation,
   errors), and MCP concerns in `internal/mcpserver`. Handlers don't build
   command lines or parse output.
3. Never run Slurm commands through a shell. Add new commands as builders
   in `internal/slurm/commands.go`, with every value passed as one
   argument, and validate every input in `internal/slurm/validate.go`.
4. Nothing may write to stdout except the MCP transport. Log with `slog`;
   the logger writes to stderr.
5. Add tests:
   - a parser change needs fixture or table tests;
   - a new failure mode needs an error-mapping test, and an e2e scenario
     if it is a degradation;
   - a new tool needs handler tests and an e2e call.
6. Every `.go` file starts with the MPL-2.0 header (`make license-check`):

   ```go
   // This Source Code Form is subject to the terms of the Mozilla Public
   // License, v. 2.0. If a copy of the MPL was not distributed with this
   // file, You can obtain one at https://mozilla.org/MPL/2.0/.
   ```

7. If code works around a Slurm quirk, mark it with a `// WORKAROUND:`
   comment (`# WORKAROUND:` in scripts and YAML) that explains the quirk.
   Then add it to the WORKAROUNDs list in
   [docs/design-decisions.md](docs/design-decisions.md). `make workarounds`
   fails if a marker isn't listed.
8. Update the docs (`README.md`, `docs/tools.md`, `docs/design-decisions.md`)
   when behaviour changes, and add a line under "Unreleased" in
   [CHANGELOG.md](CHANGELOG.md).

### Output from new Slurm releases

Fixtures are always recorded from real Slurm, never written by hand. To
add a release, run `deploy/test-cluster/capture-fixtures.sh <image>`; see
[docs/testing.md](docs/testing.md#adding-fixtures-for-a-new-slurm-release).
If you can only share output from your own cluster, open an issue with the
command and its output, with anything sensitive removed.

## Required checks

Every pull request must pass the required status checks before it is
merged, and `main` accepts changes only through pull requests. The checks,
what each one runs, and the branch protection settings are listed in
[docs/branch-protection.md](docs/branch-protection.md).

The live end-to-end workflow (`e2e-live.yml`) is run by hand and isn't a
required check. Run it, or `make e2e-live-cluster` locally, for changes
to command building, parsing or Slurm interaction.

## Commit messages and pull requests

Write commit messages that say what changed and why. Keep pull requests
focused: one change per pull request is easier to review and revert. Fill
in the pull request template, including how you tested and any safety
impact.

## Releasing (maintainers)

1. Move the "Unreleased" entries in `CHANGELOG.md` to a new
   `## [X.Y.Z] - YYYY-MM-DD` section, and update the links at the bottom.
2. Commit, then tag and push: `git tag vX.Y.Z && git push origin vX.Y.Z`.
3. `release.yml` runs the tests and builds linux/amd64 and linux/arm64
   archives with SHA-256 checksums (GoReleaser). It then publishes a GitHub
   release whose notes are that version's CHANGELOG section.
