// This Source Code Form is subject to the terms of the Mozilla Public
// License, v. 2.0. If a copy of the MPL was not distributed with this
// file, You can obtain one at https://mozilla.org/MPL/2.0/.

package main

import (
	"bytes"
	"context"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/nedmchugh/slurmMCP/internal/config"
	"github.com/nedmchugh/slurmMCP/internal/slurm"
)

func noEnv(string) string { return "" }

func TestRunVersion(t *testing.T) {
	var stderr strings.Builder
	if code := run([]string{"-version"}, noEnv, &stderr, nil); code != 0 {
		t.Fatalf("exit code %d", code)
	}
	if !strings.HasPrefix(stderr.String(), "slurm-mcp ") {
		t.Errorf("stderr = %q", stderr.String())
	}
}

func TestRunHelp(t *testing.T) {
	var stderr strings.Builder
	if code := run([]string{"-h"}, noEnv, &stderr, nil); code != 0 {
		t.Fatalf("exit code %d", code)
	}
	if !strings.Contains(stderr.String(), "-read-only") {
		t.Errorf("usage missing from stderr: %q", stderr.String())
	}
}

func TestRunBadConfig(t *testing.T) {
	var stderr strings.Builder
	if code := run([]string{"-timeout=0s"}, noEnv, &stderr, nil); code != 2 {
		t.Fatalf("exit code %d, want 2", code)
	}
	if !strings.Contains(stderr.String(), "timeout must be positive") {
		t.Errorf("stderr = %q", stderr.String())
	}
}

func TestBuildVersion(t *testing.T) {
	old := version
	t.Cleanup(func() { version = old })
	version = "v9.9.9"
	if got := buildVersion(); got != "v9.9.9" {
		t.Errorf("buildVersion() = %q", got)
	}
	version = ""
	if got := buildVersion(); got == "" {
		t.Error("buildVersion() is empty")
	}
}

func TestNewSlurmClient(t *testing.T) {
	dir := t.TempDir()
	// A stand-in sinfo that reports a version: enough for detection.
	if err := os.WriteFile(filepath.Join(dir, "sinfo"), []byte("#!/bin/sh\necho 'slurm 24.11.5'\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	var logs bytes.Buffer
	logger := slog.New(slog.NewTextHandler(&logs, &slog.HandlerOptions{Level: slog.LevelDebug}))
	cfg := config.Config{SlurmBinDir: dir, Timeout: 10 * time.Second, ParseMode: "auto"}
	client := newSlurmClient(context.Background(), cfg, logger, []string{"PATH=/usr/bin:/bin", "SQUEUE_FORMAT=%i"})

	if mode, reason := client.Mode(); mode != slurm.ModeJSON || !strings.Contains(reason, "24.11") {
		t.Errorf("mode %s (%s)", mode, reason)
	}
	h := client.Health(context.Background())
	if h.SlurmVersion != "24.11.5" || !slices.Equal(h.MissingCommands, []string{"squeue", "sacct", "scontrol", "sbatch", "scancel"}) {
		t.Errorf("health %+v", h)
	}
	for _, want := range []string{"found Slurm command", "Slurm commands not found", "missing=\"[squeue sacct scontrol sbatch scancel]\""} {
		if !strings.Contains(logs.String(), want) {
			t.Errorf("logs lack %q:\n%s", want, logs.String())
		}
	}
}
