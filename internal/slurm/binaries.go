// This Source Code Form is subject to the terms of the Mozilla Public
// License, v. 2.0. If a copy of the MPL was not distributed with this
// file, You can obtain one at https://mozilla.org/MPL/2.0/.

package slurm

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
)

// Slurm commands used by the server.
const (
	cmdSinfo    = "sinfo"
	cmdSqueue   = "squeue"
	cmdSacct    = "sacct"
	cmdScontrol = "scontrol"
	cmdSbatch   = "sbatch"
	cmdScancel  = "scancel"
)

// CommandNames lists every Slurm command the server may run, in the order
// cluster health reports them.
var CommandNames = []string{cmdSinfo, cmdSqueue, cmdSacct, cmdScontrol, cmdSbatch, cmdScancel}

// commandUses says what each command is needed for, for health reports and
// "not found" errors.
var commandUses = map[string]string{
	cmdSinfo:    "version detection and node listing in text mode",
	cmdSqueue:   "job listing and job status",
	cmdSacct:    "finished-job history",
	cmdScontrol: "node details, node listing in JSON mode, drain/resume and controller ping",
	cmdSbatch:   "job submission",
	cmdScancel:  "job cancellation",
}

// Binaries records where each Slurm command was found at startup.
type Binaries struct {
	dir   string
	paths map[string]string
}

// DiscoverBinaries looks up every command in CommandNames. If dir is
// non-empty only that directory is searched; otherwise PATH is.
func DiscoverBinaries(dir string) *Binaries {
	b := &Binaries{dir: dir, paths: map[string]string{}}
	for _, name := range CommandNames {
		if p, err := lookup(dir, name); err == nil {
			b.paths[name] = p
		}
	}
	return b
}

// NewBinaries returns a Binaries with fixed paths, for tests and fakes.
func NewBinaries(paths map[string]string) *Binaries {
	b := &Binaries{paths: map[string]string{}}
	for k, v := range paths {
		b.paths[k] = v
	}
	return b
}

func lookup(dir, name string) (string, error) {
	if dir == "" {
		p, err := exec.LookPath(name)
		if err != nil {
			return "", err
		}
		return filepath.Abs(p)
	}
	p := filepath.Join(dir, name)
	fi, err := os.Stat(p)
	if err != nil {
		return "", err
	}
	if fi.IsDir() || fi.Mode().Perm()&0o111 == 0 {
		return "", fmt.Errorf("%s is not an executable file", p)
	}
	return p, nil
}

// Path returns the resolved path of a command.
func (b *Binaries) Path(name string) (string, bool) {
	if b == nil {
		return "", false
	}
	p, ok := b.paths[name]
	return p, ok
}

// Has reports whether a command was found.
func (b *Binaries) Has(name string) bool {
	_, ok := b.Path(name)
	return ok
}

// NotFoundError returns the error for a missing command, naming the feature
// that is unavailable as a result.
func (b *Binaries) NotFoundError(name string) *Error {
	where := "on PATH"
	if b != nil && b.dir != "" {
		where = "in " + b.dir
	}
	use := commandUses[name]
	if use == "" {
		use = "this operation"
	}
	return &Error{
		Kind:     KindCommandNotFound,
		Command:  name,
		ExitCode: -1,
		Msg:      fmt.Sprintf("%s not found %s; %s unavailable", name, where, use),
	}
}

// Info reports every command and whether it was found.
func (b *Binaries) Info() []CommandInfo {
	out := make([]CommandInfo, 0, len(CommandNames))
	for _, name := range CommandNames {
		p, ok := b.Path(name)
		out = append(out, CommandInfo{Name: name, Found: ok, Path: p, UsedFor: commandUses[name]})
	}
	return out
}
