# Dependencies

slurm-mcp is licensed under the [Mozilla Public License 2.0](../LICENSE).
It keeps its dependencies to a minimum: the official MCP SDK and the JSON
Schema package the SDK is built on. Everything else is the Go standard
library.

## Direct dependencies

| Module | Version | License | Purpose |
|--------|---------|---------|---------|
| [`github.com/modelcontextprotocol/go-sdk`](https://github.com/modelcontextprotocol/go-sdk) | v1.9.1 | Apache-2.0 and MIT (see below) | MCP protocol, stdio transport, typed tools, resources; the in-memory and command transports and the client used by the tests |
| [`github.com/google/jsonschema-go`](https://github.com/google/jsonschema-go) | v0.4.4 | MIT | the JSON Schema types for the hand-written tool input schemas (the SDK uses it to validate tool calls) |

The SDK's LICENSE file says the MCP project is moving from MIT to
Apache-2.0. New contributions are Apache-2.0, and contributions whose
authors haven't consented to relicensing remain MIT. Both are permissive
licences compatible with MPL-2.0.

## Modules linked into the binary through the SDK

These are the modules `go list -deps ./cmd/slurm-mcp` reports, with their
licences checked against each module's LICENSE file.

| Module | Version | License |
|--------|---------|---------|
| `github.com/segmentio/encoding` | v0.5.4 | MIT |
| `github.com/segmentio/asm` | v1.1.3 | MIT |
| `github.com/yosida95/uritemplate/v3` | v3.0.2 | BSD-3-Clause |
| `golang.org/x/oauth2` | v0.35.0 | BSD-3-Clause |
| `golang.org/x/sync` | v0.20.0 | BSD-3-Clause |
| `golang.org/x/sys` | v0.41.0 | BSD-3-Clause |
| `golang.org/x/time` | v0.15.0 | BSD-3-Clause |

`go.sum` also lists modules that appear in the SDK's module graph but are
not compiled into slurm-mcp: `github.com/golang-jwt/jwt/v5` (MIT),
`github.com/google/go-cmp` (BSD-3-Clause),
`cloud.google.com/go/compute/metadata` (Apache-2.0) and `golang.org/x/tools`
(BSD-3-Clause).

## Development tools (not linked)

| Tool | Used for | License |
|------|----------|---------|
| [golangci-lint](https://github.com/golangci/golangci-lint) v2 | linting and formatting checks | GPL-3.0 (run as a tool; it doesn't affect slurm-mcp's licence) |
| [govulncheck](https://pkg.go.dev/golang.org/x/vuln/cmd/govulncheck) | known-vulnerability scan | BSD-3-Clause |
| [GoReleaser](https://goreleaser.com/) | release builds | MIT |
| [actionlint](https://github.com/rhysd/actionlint) (optional) | checking workflow files | MIT |

The test cluster in `deploy/test-cluster/` uses distribution packages of
Slurm (GPL-2.0-or-later with an OpenSSL exception), munge (GPL-3.0 /
LGPL-3.0) and the `mariadb` image (GPL-2.0). These run only in containers
for testing. slurm-mcp doesn't link against them, and calls the Slurm
commands only as separate programs.

## Updating

Dependabot opens weekly pull requests for Go modules, GitHub Actions and
the Docker build's Go image (`.github/dependabot.yml`). The
`dependency-review` check fails a pull request that adds a dependency with
a known vulnerability or a licence outside the allowlist in
`.github/workflows/dependency-review.yml`; that list holds only permissive
licences compatible with MPL-2.0. When the module graph changes, check the
licences of any new modules and update this file. `go list -deps
-f '{{if not .Standard}}{{.Module}}{{end}}' ./cmd/slurm-mcp | sort -u`
lists what is linked.
