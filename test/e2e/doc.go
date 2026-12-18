// This Source Code Form is subject to the terms of the Mozilla Public
// License, v. 2.0. If a copy of the MPL was not distributed with this
// file, You can obtain one at https://mozilla.org/MPL/2.0/.

// Package e2e holds the end-to-end tests. They build the slurm-mcp binary,
// start it as a subprocess and drive it over stdio with the MCP Go SDK's
// client, as an MCP host would.
//
// The tests are behind the e2e build tag:
//
//	go test -tags e2e ./test/e2e/            # standalone: fake Slurm binaries
//	SLURM_MCP_E2E_LIVE=1 go test -tags e2e ./test/e2e/   # real Slurm commands
//
// See docs/testing.md.
package e2e
