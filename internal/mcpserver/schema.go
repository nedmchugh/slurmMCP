// This Source Code Form is subject to the terms of the Mozilla Public
// License, v. 2.0. If a copy of the MPL was not distributed with this
// file, You can obtain one at https://mozilla.org/MPL/2.0/.

package mcpserver

import (
	"strings"

	"github.com/google/jsonschema-go/jsonschema"

	"github.com/nedmchugh/slurmMCP/internal/slurm"
)

// Input schemas are written out by hand rather than derived from the input
// structs, so they can carry patterns, enums and bounds. The SDK validates
// every call against them before a handler runs, and the Slurm layer
// validates again with the same patterns. Patterns stay within the subset
// shared by Go's RE2 and ECMA-262 (which JSON Schema specifies): no inline
// flags such as (?i).

func objectSchema(props map[string]*jsonschema.Schema, required ...string) *jsonschema.Schema {
	return &jsonschema.Schema{
		Type:                 "object",
		Properties:           props,
		Required:             required,
		AdditionalProperties: &jsonschema.Schema{Not: &jsonschema.Schema{}},
	}
}

func stringProp(desc, pattern string, maxLen int) *jsonschema.Schema {
	s := &jsonschema.Schema{Type: "string", Description: desc, Pattern: pattern}
	if maxLen > 0 {
		s.MaxLength = &maxLen
	}
	return s
}

func enumProp(desc string, values []string) *jsonschema.Schema {
	enum := make([]any, 0, len(values)*2)
	// Accept lower case as well: models often write states that way.
	for _, v := range values {
		enum = append(enum, v)
	}
	for _, v := range values {
		enum = append(enum, strings.ToLower(v))
	}
	return &jsonschema.Schema{Type: "string", Description: desc, Enum: enum}
}

func intProp(desc string, minimum, maximum int) *jsonschema.Schema {
	lo, hi := float64(minimum), float64(maximum)
	return &jsonschema.Schema{Type: "integer", Description: desc, Minimum: &lo, Maximum: &hi}
}

func boolProp(desc string) *jsonschema.Schema {
	return &jsonschema.Schema{Type: "boolean", Description: desc}
}

var (
	jobIDProp = stringProp("Slurm job ID, for example 1234, an array task 1234_5, or a heterogeneous job component 1234+0.",
		slurm.JobIDPattern, 22)
	nodeNameProp = stringProp("Name of a single node (no hostlist ranges such as node[1-4]).",
		slurm.NodeNamePattern, 64)
	partitionProp = stringProp("Partition name.", slurm.PartitionPattern, 64)
	userProp      = stringProp("User name.", slurm.UserPattern, 64)
)

func listNodesSchema() *jsonschema.Schema {
	return objectSchema(map[string]*jsonschema.Schema{
		"partition": partitionProp,
		"state": enumProp("Only nodes in this state. Matches the base state (IDLE, MIXED, ALLOCATED, DOWN, ...), "+
			"a flag (DRAIN, NOT_RESPONDING, ...), DRAINED (drain flag set and no jobs left) or "+
			"DRAINING (drain flag set, jobs still running).", slurm.NodeStateFilters),
	})
}

func getNodeSchema() *jsonschema.Schema {
	return objectSchema(map[string]*jsonschema.Schema{"name": nodeNameProp}, "name")
}

func listJobsSchema() *jsonschema.Schema {
	return objectSchema(map[string]*jsonschema.Schema{
		"user":      userProp,
		"partition": partitionProp,
		"state":     enumProp("Only jobs in this state.", slurm.JobStateFilters),
		"include_finished": boolProp("Also list jobs that finished recently, from the accounting database " +
			"(sacct). Default false: only pending and running jobs (squeue)."),
		"finished_within_hours": intProp("With include_finished, how far back to look, in hours. Default 24.",
			1, maxFinishedHours),
	})
}

func jobIDSchema() *jsonschema.Schema {
	return objectSchema(map[string]*jsonschema.Schema{"job_id": jobIDProp}, "job_id")
}

func emptySchema() *jsonschema.Schema {
	return objectSchema(map[string]*jsonschema.Schema{})
}

func submitJobSchema() *jsonschema.Schema {
	maxScript := slurm.MaxScriptBytes
	return objectSchema(map[string]*jsonschema.Schema{
		"script": {Type: "string", MaxLength: &maxScript, Description: "The batch script contents. Must start with an " +
			"interpreter line such as #!/bin/bash; #SBATCH lines in it are honoured. Give either script or script_path."},
		"script_path": stringProp("Absolute path to an existing batch script on the machine this server runs on. "+
			"Give either script or script_path.", `^/`, slurm.MaxPathLength),
		"job_name":  stringProp("Job name (--job-name).", "", slurm.MaxJobNameLength),
		"partition": partitionProp,
		"nodes":     intProp("Number of nodes (--nodes).", 1, slurm.MaxNodeCount),
		"ntasks":    intProp("Number of tasks (--ntasks).", 1, slurm.MaxTaskCount),
		"time_limit": stringProp("Time limit (--time): minutes, MM:SS, HH:MM:SS, D-HH, D-HH:MM, D-HH:MM:SS or UNLIMITED.",
			strings.Replace(slurm.TimeLimitPattern, "UNLIMITED|INFINITE", "UNLIMITED|INFINITE|unlimited|infinite", 1), 20),
		"working_directory": stringProp("Absolute path of the job's working directory (--chdir) on the compute nodes.",
			`^/`, slurm.MaxPathLength),
		"output": stringProp("Path for the job's standard output (--output). May use Slurm patterns such as %j; "+
			"relative paths are relative to the working directory.", `^[^-]`, slurm.MaxPathLength),
	})
}

func drainNodeSchema() *jsonschema.Schema {
	return objectSchema(map[string]*jsonschema.Schema{
		"name": nodeNameProp,
		"reason": stringProp("Why the node is being drained, recorded in Slurm and shown to other users. Required.",
			`\S`, slurm.MaxReasonLength),
	}, "name", "reason")
}
