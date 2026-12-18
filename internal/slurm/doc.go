// This Source Code Form is subject to the terms of the Mozilla Public
// License, v. 2.0. If a copy of the MPL was not distributed with this
// file, You can obtain one at https://mozilla.org/MPL/2.0/.

// Package slurm runs the Slurm client commands and turns their output into
// typed values.
//
// Layers, from the bottom:
//
//   - Executor runs one command (never through a shell) with a timeout,
//     killing its whole process group on expiry. ExecRunner is the real
//     implementation; tests substitute fakes.
//   - Command builders (commands.go) turn validated requests into argument
//     lists for the current parsing mode.
//   - Parsers (parse_json.go, parse_text.go) turn output into Node and Job
//     values. They tolerate fields that differ between Slurm releases and
//     return errors, never panic, on bad input.
//   - Client combines them: it validates input, chooses JSON or text mode
//     from the Slurm version, maps failures to *Error with a Kind, and
//     degrades gracefully when slurmdbd or a binary is missing.
package slurm
