# Design decisions

Each significant decision, with the reasoning behind it.

## MCP library: the official Go SDK

The server uses `github.com/modelcontextprotocol/go-sdk` (pinned in
`go.mod`), the SDK maintained by the MCP project together with Google. It
provides stdio and in-memory transports, typed tool handlers with JSON
Schema generation and input validation, resource templates, and a client
used by the tests. There was no reason to prefer a third-party library.

## WORKAROUNDs

None yet. Every `// WORKAROUND:` marker in the code must be listed here;
`make workarounds` lists them and CI checks this file mentions each one.
