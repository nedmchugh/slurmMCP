// This Source Code Form is subject to the terms of the Mozilla Public
// License, v. 2.0. If a copy of the MPL was not distributed with this
// file, You can obtain one at https://mozilla.org/MPL/2.0/.

package slurm

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func writeExecutable(t *testing.T, dir, name string, mode os.FileMode) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, name), []byte("#!/bin/sh\n"), mode); err != nil {
		t.Fatal(err)
	}
}

func TestDiscoverBinariesInDir(t *testing.T) {
	dir := t.TempDir()
	writeExecutable(t, dir, "sinfo", 0o755)
	writeExecutable(t, dir, "squeue", 0o644) // not executable
	if err := os.Mkdir(filepath.Join(dir, "sacct"), 0o755); err != nil {
		t.Fatal(err)
	}
	b := DiscoverBinaries(dir)
	if p, ok := b.Path("sinfo"); !ok || p != filepath.Join(dir, "sinfo") {
		t.Errorf("sinfo: %q %v", p, ok)
	}
	for _, missing := range []string{"squeue", "sacct", "sbatch"} {
		if b.Has(missing) {
			t.Errorf("%s should be missing", missing)
		}
	}
	err := b.NotFoundError("sbatch")
	if err.Error() != "sbatch not found in "+dir+"; job submission unavailable" {
		t.Errorf("message %q", err.Error())
	}
	info := b.Info()
	if len(info) != len(CommandNames) || !info[0].Found || info[1].Found || info[0].UsedFor == "" {
		t.Errorf("info %+v", info)
	}
}

func TestDiscoverBinariesOnPath(t *testing.T) {
	dir := t.TempDir()
	writeExecutable(t, dir, "scontrol", 0o755)
	t.Setenv("PATH", dir)
	b := DiscoverBinaries("")
	if p, ok := b.Path("scontrol"); !ok || !filepath.IsAbs(p) {
		t.Errorf("scontrol: %q %v", p, ok)
	}
	if b.Has("sinfo") {
		t.Error("sinfo found on a PATH without it")
	}
	if msg := b.NotFoundError("sinfo").Error(); !strings.Contains(msg, "not found on PATH") {
		t.Errorf("message %q", msg)
	}
}

func TestBinariesNilAndUnknown(t *testing.T) {
	var b *Binaries
	if b.Has("sinfo") {
		t.Error("nil Binaries has sinfo")
	}
	if msg := b.NotFoundError("srun").Error(); msg != "srun not found on PATH; this operation unavailable" {
		t.Errorf("message %q", msg)
	}
}

func TestNewDefaults(t *testing.T) {
	c := New(Options{Executor: &fakeExec{}, Binaries: NewBinaries(nil)})
	if c.logger == nil || c.now == nil || c.loc == nil || c.stat == nil {
		t.Error("defaults not set")
	}
	if mode, reason := c.Mode(); mode != ModeJSON || !strings.Contains(reason, "not yet detected") {
		t.Errorf("mode %s %q", mode, reason)
	}
}
