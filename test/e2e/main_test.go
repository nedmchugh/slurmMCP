// This Source Code Form is subject to the terms of the Mozilla Public
// License, v. 2.0. If a copy of the MPL was not distributed with this
// file, You can obtain one at https://mozilla.org/MPL/2.0/.

//go:build e2e

package e2e

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"testing"
)

var (
	// serverBin is the slurm-mcp binary under test.
	serverBin string
	// fakeBin is the fake Slurm program (standalone mode only).
	fakeBin string
	// repoRoot is the repository root, for testdata.
	repoRoot string
	// live is true in live mode (SLURM_MCP_E2E_LIVE=1).
	live = os.Getenv("SLURM_MCP_E2E_LIVE") == "1"
)

// TestMain builds the binaries once. SLURM_MCP_E2E_BINARY names a prebuilt
// slurm-mcp instead (for example a release build, or one copied to a
// cluster login node that has no Go toolchain).
func TestMain(m *testing.M) {
	os.Exit(setup(m))
}

func setup(m *testing.M) int {
	if runtime.GOOS == "windows" {
		fmt.Fprintln(os.Stderr, "e2e tests need a Unix system; skipping")
		return 0
	}
	wd, err := os.Getwd()
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	repoRoot = filepath.Join(wd, "..", "..")

	tmp, err := os.MkdirTemp("", "slurm-mcp-e2e-")
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	defer func() { _ = os.RemoveAll(tmp) }()

	serverBin = os.Getenv("SLURM_MCP_E2E_BINARY")
	if serverBin == "" {
		serverBin = filepath.Join(tmp, "slurm-mcp")
		if err := goBuild(serverBin, "./cmd/slurm-mcp"); err != nil {
			fmt.Fprintln(os.Stderr, err)
			return 1
		}
	} else if serverBin, err = filepath.Abs(serverBin); err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	if !live {
		fakeBin = filepath.Join(tmp, "fakeslurm")
		if err := goBuild(fakeBin, "./test/fakeslurm"); err != nil {
			fmt.Fprintln(os.Stderr, err)
			return 1
		}
	}
	return m.Run()
}

func goBuild(out, pkg string) error {
	cmd := exec.Command("go", "build", "-o", out, pkg)
	cmd.Dir = repoRoot
	cmd.Env = append(os.Environ(), "CGO_ENABLED=0")
	if b, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("building %s: %w\n%s", pkg, err, b)
	}
	return nil
}
