// This Source Code Form is subject to the terms of the Mozilla Public
// License, v. 2.0. If a copy of the MPL was not distributed with this
// file, You can obtain one at https://mozilla.org/MPL/2.0/.

//go:build !unix

package slurm

import "os/exec"

// setProcessGroup is a no-op where process groups are unavailable. Slurm
// client tools only run on Unix-like systems; this keeps the package
// buildable elsewhere for development.
func setProcessGroup(*exec.Cmd) {}
