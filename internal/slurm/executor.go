// This Source Code Form is subject to the terms of the Mozilla Public
// License, v. 2.0. If a copy of the MPL was not distributed with this
// file, You can obtain one at https://mozilla.org/MPL/2.0/.

package slurm

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os/exec"
	"strings"
	"time"
)

// Command is one invocation of a Slurm client command.
type Command struct {
	// Name is the command name, for example "squeue". The Executor resolves
	// it to a path.
	Name string
	// Args are passed to the program as-is. They never pass through a shell.
	Args []string
	// Stdin, if non-nil, is written to the command's standard input.
	Stdin []byte
}

// String renders the command for logs and diagnostics.
func (c Command) String() string {
	if len(c.Args) == 0 {
		return c.Name
	}
	return c.Name + " " + strings.Join(c.Args, " ")
}

// Result is what a command produced. A non-zero ExitCode is not an error at
// this level: the client decides what it means.
type Result struct {
	Stdout   []byte
	Stderr   []byte
	ExitCode int
}

// Executor runs Slurm commands. All Slurm access goes through it, so the
// client can be tested with a fake.
//
// Run returns an error only when the command could not be run to completion:
// the binary is missing (KindCommandNotFound), the timeout expired
// (KindTimeout), or ctx was cancelled.
type Executor interface {
	Run(ctx context.Context, cmd Command) (Result, error)
}

// DefaultMaxOutput caps captured stdout and stderr per command. A busy
// cluster's squeue --json can be tens of megabytes; this leaves headroom
// while keeping a runaway command from exhausting memory.
const DefaultMaxOutput = 256 << 20

// killGrace is how long Run waits for output pipes to close after the
// process group has been killed, in case a grandchild escaped the group.
const killGrace = 2 * time.Second

// ExecRunner is the real Executor, built on os/exec.
type ExecRunner struct {
	// Binaries resolves command names to paths.
	Binaries *Binaries
	// Timeout bounds each command. Zero means no timeout beyond ctx.
	Timeout time.Duration
	// Env is the environment for commands, usually from SanitizeEnv.
	Env []string
	// MaxOutput caps captured stdout and stderr; zero means
	// DefaultMaxOutput.
	MaxOutput int
}

// Run implements Executor.
func (r *ExecRunner) Run(ctx context.Context, cmd Command) (Result, error) {
	path, ok := r.Binaries.Path(cmd.Name)
	if !ok {
		return Result{}, r.Binaries.NotFoundError(cmd.Name)
	}
	parent := ctx
	if r.Timeout > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, r.Timeout)
		defer cancel()
	}
	limit := r.MaxOutput
	if limit <= 0 {
		limit = DefaultMaxOutput
	}

	c := exec.CommandContext(ctx, path, cmd.Args...)
	c.Env = r.Env
	if cmd.Stdin != nil {
		c.Stdin = bytes.NewReader(cmd.Stdin)
	}
	stdout := &cappedBuffer{limit: limit}
	stderr := &cappedBuffer{limit: limit}
	c.Stdout, c.Stderr = stdout, stderr
	// Run the command in its own process group and kill the whole group on
	// timeout, so helpers it spawned do not outlive it.
	setProcessGroup(c)
	c.WaitDelay = killGrace

	err := c.Run()
	res := Result{Stdout: stdout.Bytes(), Stderr: stderr.Bytes(), ExitCode: c.ProcessState.ExitCode()}
	if res.ExitCode < 0 {
		res.ExitCode = -1
	}

	if ctxErr := ctx.Err(); ctxErr != nil {
		// Our own timeout fired only if the caller's context is still live.
		if parent.Err() == nil && errors.Is(ctxErr, context.DeadlineExceeded) {
			return res, &Error{
				Kind:     KindTimeout,
				Command:  cmd.Name,
				Args:     cmd.Args,
				ExitCode: -1,
				Stderr:   stderrExcerpt(res.Stderr),
				Msg:      fmt.Sprintf("%s did not finish within %s and was killed", cmd.Name, r.Timeout),
			}
		}
		return res, fmt.Errorf("%s: %w", cmd.Name, parent.Err())
	}
	var exitErr *exec.ExitError
	switch {
	case err == nil, errors.As(err, &exitErr):
		if stdout.truncated || stderr.truncated {
			return res, &Error{
				Kind: KindCommandFailed, Command: cmd.Name, Args: cmd.Args, ExitCode: res.ExitCode,
				Msg: fmt.Sprintf("%s produced more than %d bytes of output", cmd.Name, limit),
			}
		}
		return res, nil
	case errors.Is(err, exec.ErrNotFound):
		return res, r.Binaries.NotFoundError(cmd.Name)
	default:
		return res, &Error{
			Kind: KindCommandFailed, Command: cmd.Name, Args: cmd.Args, ExitCode: -1,
			Msg: "could not run " + cmd.Name, Err: err,
		}
	}
}

// cappedBuffer is an io.Writer that keeps at most limit bytes and records
// whether anything was dropped. It accepts (and discards) the excess, so the
// child never blocks on a full pipe.
type cappedBuffer struct {
	buf       bytes.Buffer
	limit     int
	truncated bool
}

func (b *cappedBuffer) Write(p []byte) (int, error) {
	if room := b.limit - b.buf.Len(); room < len(p) {
		b.truncated = true
		if room > 0 {
			b.buf.Write(p[:room])
		}
		return len(p), nil
	}
	return b.buf.Write(p)
}

func (b *cappedBuffer) Bytes() []byte { return b.buf.Bytes() }

// envDropPrefixes lists environment variables that change what Slurm
// commands print or which records they select (for example SQUEUE_FORMAT,
// SQUEUE_USERS, SINFO_SORT, SACCT_FORMAT) or make them interactive
// (SCANCEL_INTERACTIVE). They are removed so output always matches what
// the parsers expect. SBATCH_* variables are kept: they carry site or user
// submission defaults (such as an account) that sbatch should honour.
var envDropPrefixes = []string{"SQUEUE_", "SINFO_", "SACCT_", "SCANCEL_", "SCONTROL_", "SLURM_TIME_FORMAT="}

// SanitizeEnv returns environ without variables that would change Slurm's
// output format, plus SLURM_TIME_FORMAT=standard so timestamps are
// ISO 8601 in text mode.
func SanitizeEnv(environ []string) []string {
	out := make([]string, 0, len(environ)+1)
	for _, kv := range environ {
		drop := false
		for _, p := range envDropPrefixes {
			if strings.HasPrefix(kv, p) {
				drop = true
				break
			}
		}
		if !drop {
			out = append(out, kv)
		}
	}
	return append(out, "SLURM_TIME_FORMAT=standard")
}
