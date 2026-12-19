# Branch protection

`main` is protected with GitHub's classic branch protection (no rulesets),
with the same settings as the Transporter project: every change goes
through a pull request and green CI, but no approving review is required,
because GitHub does not let an author approve their own pull request.
This suits a project worked on by the maintainer alone or with an AI
coding agent.

This page records the settings and the `gh` command that applies them. If
you change the settings, update this page in the same change, and the
other way round.

## Required status checks

These are the exact check names produced by the workflows. Keep this list
in sync with the job names in `.github/workflows/`: a required check whose
job is renamed never reports, and blocks every pull request.

| Workflow | Check name | What it runs |
| --- | --- | --- |
| ci | `lint` | `go mod tidy` check, licence headers, WORKAROUND list, `go vet`, golangci-lint (with the gofmt and goimports formatters) |
| ci | `unit tests (race, coverage)` | `make cover`: unit tests with `-race`, coverage report uploaded as an artifact |
| ci | `fuzz (short)` | every fuzz target for 15 seconds |
| ci | `e2e (standalone)` | `make e2e`: the real binary against fake Slurm commands |
| ci | `govulncheck` | known vulnerabilities in the code paths used |
| ci | `build (amd64)` | `make build` for linux/amd64 |
| ci | `build (arm64)` | `make build` for linux/arm64 |
| ci | `install (ubuntu-latest, docker)` | `scripts/install.sh --docker`: refuses under sudo, installs `/usr/local/bin/slurm-mcp` with root for the copy only, reinstalls, installs to a user `PREFIX` without root |
| ci | `install (ubuntu-latest, local)` | the same with `--local` (Go and make on the runner) |
| ci | `docker build` | `scripts/docker-build.sh`: linux/amd64 and linux/arm64 built in Docker, checksums verified |
| codeql | `CodeQL (go)` | CodeQL security-and-quality queries |
| dependency-review | `dependency-review` | fails if the pull request adds or changes a dependency with a known vulnerability (moderate or worse) or a licence outside the allowlist in `dependency-review.yml` |

Not required:

- `e2e-live.yml` runs only by hand (it needs a Slurm cluster), so it never
  reports on a pull request. Run it, or `make e2e-live-cluster` locally,
  for changes to command building, parsing or Slurm interaction.
- `release.yml` runs only for version tags.
- The separate `CodeQL` check that GitHub code scanning adds is not
  required; the `CodeQL (go)` job is.

The repository is public, so CodeQL and dependency review always run. On
a private repository, both need GitHub Advanced Security (GitHub Code
Security). Without it, leave `CodeQL (go)` out of the required checks;
the `dependency-review` job is skipped unless the repository variable
`ENABLE_CODE_SCANNING` is `true`, and a skipped job still satisfies a
required check.

## Settings for `main`

| Setting | Value |
| --- | --- |
| Require a pull request before merging | yes |
| Required approving reviews | 0 |
| Dismiss stale approvals when new commits are pushed | yes |
| Require review from code owners | no |
| Require approval of the most recent push | no |
| Require status checks to pass | yes, the checks above |
| Require branches to be up to date before merging | yes (`strict`) |
| Require conversation resolution before merging | yes |
| Require signed commits | no |
| Require linear history | yes |
| Allow force pushes | no |
| Allow deletions | no |
| Apply the rules to administrators | yes (`enforce_admins`) |
| Restrict who can push | no |
| Lock branch | no |

What this means in practice:

- Nobody, the maintainer included, can push to `main` directly. Every
  change is a branch and a pull request, and is merged once the required
  checks pass and every review conversation is resolved.
- A branch that has fallen behind `main` must be updated (merged or
  rebased) before it can be merged, and its checks run again.
- Linear history allows squash and rebase merges only. Pull requests are
  squash-merged, so the commit title is the pull request title with its
  number, for example `deps: bump github.com/google/jsonschema-go (#1)`.
- When there are other regular contributors, require one approving review
  (and add a `.github/CODEOWNERS` file if code owner review is wanted).

## Repository settings

| Setting | Value |
| --- | --- |
| Visibility | public |
| Merge methods allowed | merge commit, squash, rebase (linear history blocks merge commits on `main`) |
| Automatically delete head branches | no |
| Allow auto-merge | no |
| Private vulnerability reporting | enabled (used by `SECURITY.md` and `CODE_OF_CONDUCT.md`) |
| Dependency graph | enabled (needed by dependency review) |
| Dependabot alerts | enabled |
| Dependabot security updates | enabled (version updates run from `.github/dependabot.yml`) |
| Code scanning | enabled (CodeQL, from `codeql.yml`) |
| Secret scanning and push protection | disabled |

## Applying with `gh`

Run, as a repository administrator:

```sh
gh api -X PUT repos/nedmchugh/slurmMCP/branches/main/protection \
  -H "Accept: application/vnd.github+json" --input - <<'JSON'
{
  "required_status_checks": {
    "strict": true,
    "checks": [
      {"context": "lint"},
      {"context": "unit tests (race, coverage)"},
      {"context": "fuzz (short)"},
      {"context": "e2e (standalone)"},
      {"context": "govulncheck"},
      {"context": "build (amd64)"},
      {"context": "build (arm64)"},
      {"context": "docker build"},
      {"context": "install (ubuntu-latest, docker)"},
      {"context": "install (ubuntu-latest, local)"},
      {"context": "CodeQL (go)"},
      {"context": "dependency-review"}
    ]
  },
  "enforce_admins": true,
  "required_pull_request_reviews": {
    "required_approving_review_count": 0,
    "dismiss_stale_reviews": true,
    "require_code_owner_reviews": false,
    "require_last_push_approval": false
  },
  "restrictions": null,
  "required_linear_history": true,
  "required_conversation_resolution": true,
  "allow_force_pushes": false,
  "allow_deletions": false
}
JSON
```

Private vulnerability reporting is enabled with:

```sh
gh api -X PUT repos/nedmchugh/slurmMCP/private-vulnerability-reporting
```

To check the live settings against this page:

```sh
gh api repos/nedmchugh/slurmMCP/branches/main/protection
```
