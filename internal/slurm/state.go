// This Source Code Form is subject to the terms of the Mozilla Public
// License, v. 2.0. If a copy of the MPL was not distributed with this
// file, You can obtain one at https://mozilla.org/MPL/2.0/.

package slurm

import (
	"fmt"
	"strconv"
	"strings"
	"time"
)

// Base node states. Every node has exactly one.
const (
	NodeIdle      = "IDLE"
	NodeMixed     = "MIXED"
	NodeAllocated = "ALLOCATED"
	NodeDown      = "DOWN"
	NodeError     = "ERROR"
	NodeFuture    = "FUTURE"
	NodeUnknown   = "UNKNOWN"
)

// Node state flags referred to by name in the code.
const (
	FlagDrain         = "DRAIN"
	FlagNotResponding = "NOT_RESPONDING"
)

var baseStates = map[string]bool{
	NodeIdle: true, NodeMixed: true, NodeAllocated: true, NodeDown: true,
	NodeError: true, NodeFuture: true, NodeUnknown: true,
}

// sinfo appends one of these characters to the state name to signal a flag
// (see "NODE STATE CODES" in sinfo(1)).
var stateSuffixFlags = map[byte]string{
	'*': FlagNotResponding,
	'~': "POWERED_DOWN",
	'#': "POWERING_UP",
	'%': "POWERING_DOWN",
	'!': "POWER_DOWN",
	'$': "MAINTENANCE",
	'@': "REBOOT_REQUESTED",
	'^': "REBOOT_ISSUED",
	'-': "PLANNED",
}

// sinfo's long state names (%T) that combine a base state and a flag, or use
// a different word from the JSON flag name. "draining" is resolved
// separately because its base state depends on the CPU allocation.
var sinfoStateAliases = map[string][]string{
	"ALLOC":            {NodeAllocated},
	"DRAINED":          {NodeIdle, FlagDrain},
	"DRAIN":            {NodeIdle, FlagDrain},
	"COMPLETING":       {NodeAllocated, "COMPLETING"},
	"FAIL":             {NodeDown, "FAIL"},
	"FAILING":          {NodeAllocated, "FAIL"},
	"MAINT":            {NodeIdle, "MAINTENANCE"},
	"RESV":             {NodeIdle, "RESERVED"},
	"RESERVED":         {NodeIdle, "RESERVED"},
	"PLANNED":          {NodeIdle, "PLANNED"},
	"POWER_DOWN":       {NodeIdle, "POWER_DOWN"},
	"POWERED_DOWN":     {NodeIdle, "POWERED_DOWN"},
	"POWERING_DOWN":    {NodeIdle, "POWERING_DOWN"},
	"POWERING_UP":      {NodeIdle, "POWERING_UP"},
	"REBOOT_ISSUED":    {"REBOOT_ISSUED"},
	"REBOOT_REQUESTED": {"REBOOT_REQUESTED"},
	"INVAL":            {NodeUnknown, "INVALID_REG"},
	"BLOCKED":          {NodeIdle, "BLOCKED"},
	"UNK":              {NodeUnknown},
	"NPC":              {NodeAllocated, "PERFCTRS"},
	"PERFCTRS":         {NodeAllocated, "PERFCTRS"},
}

// normalizeNodeState turns the state tokens Slurm reports into a base state
// and an ordered, de-duplicated list of flags.
//
// It accepts the JSON forms (["IDLE","DRAIN"], or "idle" plus a separate
// state_flags list in older releases), scontrol's compound strings
// ("MIXED+DRAIN", "DOWN*") and sinfo's long names ("drained", "draining",
// "idle~"). allocCPUs and totalCPUs decide whether a "draining" node is
// MIXED or ALLOCATED, since sinfo does not say.
func normalizeNodeState(tokens []string, allocCPUs, totalCPUs int) (base string, flags []string) {
	seen := map[string]bool{}
	addFlag := func(f string) {
		if f != "" && !seen[f] && !baseStates[f] {
			seen[f] = true
			flags = append(flags, f)
		}
	}
	// An explicit base state ("ALLOCATED" in ["ALLOCATED","DRAIN"]) takes
	// precedence over one implied by a sinfo alias ("drained" implies IDLE),
	// whatever order the tokens come in.
	var explicitBase, impliedBase string
	setBase := func(b string) {
		if explicitBase == "" {
			explicitBase = b
		}
	}
	implyBase := func(b string) {
		if impliedBase == "" {
			impliedBase = b
		}
	}

	for _, tok := range tokens {
		for _, part := range strings.Split(tok, "+") {
			part = strings.ToUpper(strings.TrimSpace(part))
			// Peel off sinfo's flag suffix characters ("DOWN*", "IDLE~").
			for part != "" {
				f, ok := stateSuffixFlags[part[len(part)-1]]
				if !ok {
					break
				}
				addFlag(f)
				part = part[:len(part)-1]
			}
			switch {
			case part == "":
			case baseStates[part]:
				setBase(part)
			case part == "DRAINING":
				if totalCPUs > 0 && allocCPUs > 0 && allocCPUs < totalCPUs {
					implyBase(NodeMixed)
				} else {
					implyBase(NodeAllocated)
				}
				addFlag(FlagDrain)
			default:
				if alias, ok := sinfoStateAliases[part]; ok {
					for _, a := range alias {
						if baseStates[a] {
							implyBase(a)
						} else {
							addFlag(a)
						}
					}
				} else {
					addFlag(part)
				}
			}
		}
	}
	switch {
	case explicitBase != "":
		base = explicitBase
	case impliedBase != "":
		base = impliedBase
	default:
		base = NodeUnknown
	}
	return base, flags
}

// joinState formats a base state and flags as "BASE+FLAG1+FLAG2".
func joinState(base string, flags []string) string {
	if len(flags) == 0 {
		return base
	}
	return base + "+" + strings.Join(flags, "+")
}

// nodeMatchesState reports whether n matches a list_nodes state filter. The
// filter matches the base state, any flag, or one of the composite names
// "DRAINED" (drain flag set, no jobs left) and "DRAINING" (drain flag set,
// jobs still running).
func nodeMatchesState(n Node, filter string) bool {
	f := strings.ToUpper(filter)
	switch f {
	case "":
		return true
	case "DRAINED":
		return n.HasFlag(FlagDrain) && n.BaseState != NodeMixed && n.BaseState != NodeAllocated
	case "DRAINING":
		return n.HasFlag(FlagDrain) && (n.BaseState == NodeMixed || n.BaseState == NodeAllocated)
	case "ALLOC":
		f = NodeAllocated
	}
	return n.BaseState == f || n.HasFlag(f)
}

// normalizeJobState returns the main job state from Slurm's state tokens:
// "RUNNING" from ["RUNNING","COMPLETING"], "CANCELLED" from sacct's
// "CANCELLED by 1000".
func normalizeJobState(tokens []string) string {
	for _, t := range tokens {
		t = strings.TrimSpace(t)
		if t == "" {
			continue
		}
		if i := strings.IndexAny(t, " +"); i > 0 {
			t = t[:i]
		}
		return strings.ToUpper(t)
	}
	return ""
}

// activeJobStates are the states squeue reports by default. A sacct record
// in one of these states is superseded by the squeue record.
var activeJobStates = map[string]bool{
	"PENDING": true, "RUNNING": true, "SUSPENDED": true, "COMPLETING": true,
	"CONFIGURING": true, "REQUEUED": true, "REQUEUE_HOLD": true,
	"REQUEUE_FED": true, "RESIZING": true, "SIGNALING": true, "STAGE_OUT": true,
	"STOPPED": true,
}

// formatDuration formats seconds as Slurm does: [D-]HH:MM:SS.
func formatDuration(secs int64) string {
	if secs < 0 {
		secs = 0
	}
	d := secs / 86400
	h := (secs % 86400) / 3600
	m := (secs % 3600) / 60
	s := secs % 60
	if d > 0 {
		return fmt.Sprintf("%d-%02d:%02d:%02d", d, h, m, s)
	}
	return fmt.Sprintf("%02d:%02d:%02d", h, m, s)
}

// parseDuration parses the durations Slurm prints and accepts: minutes,
// MM:SS, HH:MM:SS, D-HH, D-HH:MM and D-HH:MM:SS, each optionally with
// fractional seconds (sacct prints "00:00:00.123"). UNLIMITED and INFINITE
// give ok=true with infinite=true.
func parseDuration(s string) (secs int64, infinite, ok bool) {
	s = strings.TrimSpace(s)
	switch strings.ToUpper(s) {
	case "UNLIMITED", "INFINITE":
		return 0, true, true
	case "", "N/A", "INVALID", "NONE", "UNKNOWN":
		return 0, false, false
	}
	var days int64
	rest := s
	hasDays := false
	if i := strings.IndexByte(s, '-'); i >= 0 {
		d, err := strconv.ParseInt(s[:i], 10, 64)
		if err != nil || d < 0 {
			return 0, false, false
		}
		days, rest, hasDays = d, s[i+1:], true
	}
	if i := strings.IndexByte(rest, '.'); i >= 0 {
		rest = rest[:i]
	}
	parts := strings.Split(rest, ":")
	if len(parts) > 3 {
		return 0, false, false
	}
	nums := make([]int64, len(parts))
	for i, p := range parts {
		n, err := strconv.ParseInt(p, 10, 64)
		if err != nil || n < 0 {
			return 0, false, false
		}
		nums[i] = n
	}
	var h, m, sec int64
	switch {
	case hasDays && len(nums) == 1: // D-HH
		h = nums[0]
	case hasDays && len(nums) == 2: // D-HH:MM
		h, m = nums[0], nums[1]
	case len(nums) == 3: // [D-]HH:MM:SS
		h, m, sec = nums[0], nums[1], nums[2]
	case len(nums) == 2: // MM:SS
		m, sec = nums[0], nums[1]
	case len(nums) == 1: // minutes
		m = nums[0]
	}
	const maxDays = 1 << 20 // keeps the arithmetic far from overflow
	if days > maxDays || h > maxDays || m > maxDays*24 {
		return 0, false, false
	}
	return days*86400 + h*3600 + m*60 + sec, false, true
}

// timeLimit converts a limit in minutes (or infinite) to the Job fields.
func timeLimit(n flexNum) (text string, minutes *int64) {
	switch {
	case n.Infinite:
		return "UNLIMITED", nil
	case n.Set:
		v := n.Int()
		return formatDuration(v * 60), &v
	}
	return "", nil
}

// parseTextTimeLimit converts a squeue/sacct time limit column.
func parseTextTimeLimit(s string) (text string, minutes *int64) {
	secs, inf, ok := parseDuration(s)
	switch {
	case inf:
		return "UNLIMITED", nil
	case ok:
		m := secs / 60
		return formatDuration(secs), &m
	}
	if s = textValue(s); s == "" {
		return "", nil
	}
	return s, nil
}

// textTimeLayout is the format of timestamps when SLURM_TIME_FORMAT is
// "standard", which the Executor always sets.
const textTimeLayout = "2006-01-02T15:04:05"

// parseTextTime parses a timestamp column; placeholders give nil.
func parseTextTime(s string, loc *time.Location) *time.Time {
	s = textValue(s)
	if s == "" {
		return nil
	}
	t, err := time.ParseInLocation(textTimeLayout, s, loc)
	if err != nil {
		return nil
	}
	t = t.UTC()
	return &t
}

// textValue maps Slurm's placeholders for "no value" to "".
func textValue(s string) string {
	s = strings.TrimSpace(s)
	switch s {
	case "(null)", "N/A", "n/a", "None", "none", "Unknown", "None assigned", "(none)":
		return ""
	}
	return s
}
