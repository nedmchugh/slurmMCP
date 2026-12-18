// This Source Code Form is subject to the terms of the Mozilla Public
// License, v. 2.0. If a copy of the MPL was not distributed with this
// file, You can obtain one at https://mozilla.org/MPL/2.0/.

package mcpserver

import (
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/nedmchugh/slurmMCP/internal/slurm"
)

// The summaries are short, human-readable one-liners that precede the JSON
// in each tool result. They highlight what usually matters (problem nodes,
// pending jobs, warnings) without repeating the whole structure.

// maxListed bounds how many items a summary names explicitly.
const maxListed = 5

func plural(n int, one, many string) string {
	if n == 1 {
		return "1 " + one
	}
	return fmt.Sprintf("%d %s", n, many)
}

// countBy formats counts of each key, most frequent first, for example
// "3 IDLE, 1 DOWN".
func countBy[T any](items []T, key func(T) string) string {
	counts := map[string]int{}
	for _, it := range items {
		counts[key(it)]++
	}
	keys := slices.Collect(maps.Keys(counts))
	slices.SortFunc(keys, func(a, b string) int {
		if counts[a] != counts[b] {
			return counts[b] - counts[a]
		}
		return strings.Compare(a, b)
	})
	parts := make([]string, len(keys))
	for i, k := range keys {
		parts[i] = fmt.Sprintf("%d %s", counts[k], k)
	}
	return strings.Join(parts, ", ")
}

func summarizeNodes(nodes []slurm.Node) string {
	if len(nodes) == 0 {
		return "No nodes match."
	}
	var b strings.Builder
	fmt.Fprintf(&b, "%s: %s.", plural(len(nodes), "node", "nodes"), countBy(nodes, func(n slurm.Node) string { return n.State }))
	var problems []string
	for _, n := range nodes {
		if n.Reason != "" && len(problems) < maxListed {
			problems = append(problems, fmt.Sprintf("%s (%s: %s)", n.Name, n.State, n.Reason))
		}
	}
	if len(problems) > 0 {
		b.WriteString(" With a reason: " + strings.Join(problems, "; ") + ".")
	}
	return b.String()
}

func describeNode(n slurm.Node) string {
	s := fmt.Sprintf("Node %s is %s, %d/%d CPUs allocated, %d MB memory, partitions %s.",
		n.Name, n.State, n.CPUsAllocated, n.CPUsTotal, n.MemoryMB, strings.Join(n.Partitions, ","))
	if n.Reason != "" {
		s += " Reason: " + n.Reason + "."
	}
	return s
}

func summarizeJobs(l slurm.JobList) string {
	var b strings.Builder
	if len(l.Jobs) == 0 {
		b.WriteString("No jobs match.")
	} else {
		fmt.Fprintf(&b, "%s: %s.", plural(len(l.Jobs), "job", "jobs"), countBy(l.Jobs, func(j slurm.Job) string { return j.State }))
	}
	for _, w := range l.Warnings {
		b.WriteString(" Warning: " + w)
	}
	return b.String()
}

func describeJobs(l slurm.JobList) string {
	var b strings.Builder
	for i, j := range l.Jobs {
		if i == maxListed {
			fmt.Fprintf(&b, " ...and %d more.", len(l.Jobs)-maxListed)
			break
		}
		if i > 0 {
			b.WriteString(" ")
		}
		fmt.Fprintf(&b, "Job %s (%s) is %s", j.JobID, j.Name, j.State)
		switch {
		case j.Reason != "" && j.State == "PENDING":
			fmt.Fprintf(&b, " (%s)", j.Reason)
		case j.ExitCode != "" && !strings.HasPrefix(j.State, "RUN"):
			fmt.Fprintf(&b, ", exit code %s", j.ExitCode)
		}
		if j.Elapsed != "" && j.ElapsedSeconds > 0 {
			fmt.Fprintf(&b, ", elapsed %s", j.Elapsed)
		}
		if j.Nodes != "" {
			fmt.Fprintf(&b, ", on %s", j.Nodes)
		}
		b.WriteString(".")
	}
	for _, w := range l.Warnings {
		b.WriteString(" Warning: " + w)
	}
	return b.String()
}

func summarizeHealth(h slurm.Health) string {
	var b strings.Builder
	version := h.SlurmVersion
	if version == "" {
		version = "unknown version"
	}
	fmt.Fprintf(&b, "Slurm %s, %s parsing. Controller: %s. Accounting: %s.", version, h.ParseMode, h.Controller.Status, h.Accounting.Status)
	if len(h.MissingCommands) > 0 {
		b.WriteString(" Missing commands: " + strings.Join(h.MissingCommands, ", ") + ".")
	} else {
		b.WriteString(" All Slurm commands found.")
	}
	return b.String()
}
