# Tools and resources

slurm-mcp exposes nine tools and five resources. Every tool returns:

- **structured content**: a JSON object matching the tool's output schema
  (advertised in `tools/list`);
- **two text blocks**: a one-line summary, then the same JSON, for clients
  that ignore structured content.

When Slurm reports a problem, the tool returns a result with `isError: true`.
Its text says what failed and why, with an excerpt of Slurm's stderr. For
example:

```text
cluster unreachable: squeue could not contact slurmctld while trying to list jobs (stderr: ... | slurm_load_jobs error: Unable to contact slurm controller (connect failure))
```

Invalid arguments are rejected against the input schema before any Slurm
command runs. Lists in outputs are always arrays, never `null`. Times are
RFC 3339 timestamps in UTC.

The examples below come from the server running against output recorded
from the Slurm 24.11 test cluster ([`testdata/slurm-24.11`](../testdata/)).
Long outputs are shortened (`...`).

## Which tools are available

| Tool             | Changes the cluster? | Registered when                              |
|------------------|----------------------|----------------------------------------------|
| `list_nodes`     | no                   | always                                       |
| `get_node`       | no                   | always                                       |
| `list_jobs`      | no                   | always                                       |
| `get_job_status` | no                   | always                                       |
| `cluster_health` | no                   | always                                       |
| `submit_job`     | yes                  | not `--read-only`                            |
| `cancel_job`     | yes (destructive)    | not `--read-only`                            |
| `drain_node`     | yes (destructive)    | `--allow-node-admin` and not `--read-only`   |
| `resume_node`    | yes                  | `--allow-node-admin` and not `--read-only`   |

Tools that are disabled are not registered at all, so clients never see
them. Every tool carries MCP annotations (`readOnlyHint`,
`destructiveHint`, `idempotentHint`, and `openWorldHint: false`).

## Permissions

slurm-mcp runs Slurm commands as the user it runs as, and Slurm decides
what that user may do:

- **Read tools** need no special rights. If the site sets `PrivateData` in
  `slurm.conf`, users see only their own jobs (or nodes, usage and so on),
  and the tools show only what Slurm shows.
- **`submit_job`** needs whatever the site requires to submit jobs, such as
  an association for the account and access to the partition.
- **`cancel_job`** works on the user's own jobs. Cancelling other users'
  jobs needs Slurm operator or administrator rights.
- **`drain_node`** and **`resume_node`** need Slurm operator or administrator
  rights (`AdminLevel` in sacctmgr), or root or the `SlurmUser`. Without
  them the tool returns `permission denied: Slurm refused to let this user
  drain node ...`.

## Slurm commands and parse modes

In **JSON mode** (the default on Slurm 23.02 and later), commands run with
`--json`. In **text mode** (older releases, or `--parse-mode=text`) they
use fixed `|`-separated formats:

```text
sinfo   -o '%N|%R|%T|%C|%m|%e|%O|%n|%o|%f|%G|%u|%H|%E'
squeue  -o '%i|%A|%F|%K|%u|%a|%P|%T|%M|%l|%D|%C|%V|%S|%N|%r|%j'
sacct   -o JobID,JobIDRaw,User,Account,Partition,State,ExitCode,Elapsed,ElapsedRaw,Timelimit,NNodes,NCPUS,NodeList,Submit,Start,End,Reason,JobName
```

The commands below show both forms, written as `JSON form | text form`.
Commands never run through a shell, and every value is passed as one
argument.

---

## `list_nodes`

Lists compute nodes with their state, partitions, CPUs, memory and, for
nodes that are drained or down, the reason.

| Argument    | Type   | Description |
|-------------|--------|-------------|
| `partition` | string | Only nodes in this partition. Pattern `^[A-Za-z0-9][A-Za-z0-9._-]{0,63}$`. |
| `state`     | string | Only nodes in this state, in upper or lower case. A base state (`IDLE`, `MIXED`, `ALLOCATED`, `DOWN`, `ERROR`, `FUTURE`, `UNKNOWN`) or a flag (`DRAIN`, `NOT_RESPONDING`, `COMPLETING`, `MAINTENANCE`, `RESERVED`, `POWERED_DOWN`, `FAIL`, `INVALID_REG`, `REBOOT_REQUESTED`). Also `DRAINED` (drain flag set and no jobs left) and `DRAINING` (drain flag set, jobs still running). |

**Runs:** `scontrol --json show nodes` | `sinfo -N -h [--partition=P] -o FORMAT`.
Filtering happens in slurm-mcp, so the result is the same in both modes.

**Node states:** every node has one `base_state` and zero or more `flags`.
`state` joins them, for example `IDLE+DRAIN`. The fields are the same on
every Slurm release and in both modes: JSON state arrays, compound strings
such as `DOWN*` and sinfo names such as `draining` are all converted to this
form.

**Example** (no arguments):

```text
2 nodes: 1 ALLOCATED+DRAIN, 1 DOWN. With a reason: c1 (ALLOCATED+DRAIN: maintenance: disk | replace); c2 (DOWN: slurmd not running | test).
```

```json
{
  "count": 2,
  "nodes": [
    {
      "name": "c1",
      "state": "ALLOCATED+DRAIN",
      "base_state": "ALLOCATED",
      "flags": ["DRAIN"],
      "partitions": ["debug", "long"],
      "cpus_allocated": 4,
      "cpus_total": 4,
      "memory_mb": 1000,
      "memory_allocated_mb": 0,
      "cpu_load": 0.58,
      "reason": "maintenance: disk | replace",
      "reason_set_by": "root",
      "reason_time": "2026-12-18T03:15:38Z",
      "address": "c1",
      "hostname": "c1",
      "architecture": "x86_64",
      "slurmd_version": "24.11.5",
      "boot_time": "2026-12-18T01:07:07Z"
    },
    {
      "name": "c2",
      "state": "DOWN",
      "base_state": "DOWN",
      "partitions": ["debug", "long"],
      "cpus_allocated": 0,
      "cpus_total": 4,
      "memory_mb": 1000,
      "reason": "slurmd not running | test",
      "...": "..."
    }
  ]
}
```

Other node fields, present when Slurm reports them: `memory_free_mb`,
`features`, `gres`, `operating_system`.

## `get_node`

Shows every field for one node.

| Argument | Type   | Description |
|----------|--------|-------------|
| `name`   | string | **Required.** One node name; hostlist ranges such as `node[1-4]` are not accepted. Pattern `^[A-Za-z0-9][A-Za-z0-9._-]{0,63}$`. |

**Runs:** `scontrol --json show node NAME` | `sinfo -N -h --nodes=NAME -o FORMAT`.

**Example** (`{"name": "c1"}`):

```text
Node c1 is ALLOCATED+DRAIN, 4/4 CPUs allocated, 1000 MB memory, partitions debug,long. Reason: maintenance: disk | replace.
```

```json
{ "node": { "name": "c1", "state": "ALLOCATED+DRAIN", "...": "same fields as list_nodes" } }
```

If the node doesn't exist, the result is the error `node "nosuch" not found`.

## `list_jobs`

Lists jobs with ID, name, user, partition, state, elapsed time, nodes and
pending reason.

| Argument                | Type    | Description |
|-------------------------|---------|-------------|
| `user`                  | string  | Only this user's jobs. Pattern `^[A-Za-z0-9_][A-Za-z0-9._@-]{0,63}$`. |
| `partition`             | string  | Only jobs in this partition. |
| `state`                 | string  | Only jobs in this state: `PENDING`, `RUNNING`, `SUSPENDED`, `COMPLETING`, `COMPLETED`, `CANCELLED`, `FAILED`, `TIMEOUT`, `NODE_FAIL`, `PREEMPTED`, `OUT_OF_MEMORY`, `BOOT_FAIL`, `DEADLINE`, `REQUEUED` (or lower case). |
| `include_finished`      | boolean | Also list jobs that finished recently, from accounting. Default `false`. |
| `finished_within_hours` | integer | With `include_finished`, how far back to look: 1 to 720 hours. Default 24. |

**Runs:**

- `squeue --json --all [--user=U] [--partition=P] [--states=S]` | the same
  with `-h` and `-o FORMAT` instead of `--json`. With no `state` argument,
  only pending and running jobs are kept.
- With `include_finished`, also
  `sacct --json -X --allusers|--user=U [--partition=P] [--state=S] --starttime=T`
  | `sacct -n -P -X ... -o FIELDS`. Jobs found by both commands appear
  once.

If `sacct` fails (slurmdbd is down, accounting isn't configured, or `sacct`
isn't installed), the active jobs are still returned. A warning says why
finished jobs are missing.

**Example** (`{"include_finished": true}`):

```text
10 jobs: 4 RUNNING, 3 PENDING, 1 CANCELLED, 1 COMPLETED, 1 FAILED.
```

```json
{
  "count": 10,
  "jobs": [
    {
      "job_id": "4",
      "raw_job_id": 4,
      "name": "sleeper",
      "user": "testuser",
      "partition": "debug",
      "state": "RUNNING",
      "elapsed": "00:52:36",
      "elapsed_seconds": 3156,
      "time_limit": "1-00:00:00",
      "time_limit_minutes": 1440,
      "node_count": 1,
      "cpus": 1,
      "nodes": "c1",
      "submit_time": "2026-12-18T03:15:33Z",
      "start_time": "2026-12-18T03:15:34Z",
      "work_dir": "/work",
      "stdout": "/work/slurm-4.out",
      "source": "squeue"
    },
    {
      "job_id": "5_1",
      "raw_job_id": 6,
      "array_job_id": 5,
      "array_task_id": 1,
      "name": "array job",
      "state": "RUNNING",
      "...": "..."
    },
    "..."
  ]
}
```

`job_id` is the ID users type: `1234`, an array task `1234_5`, or a
heterogeneous job component `1234+0`. `source` says which command reported
the job (`squeue` or `sacct`). Other fields, present when known: `account`,
`reason` (why a job is pending), `end_time`, `exit_code` (`code:signal`,
for finished jobs).

With slurmdbd down, the same call returns the active jobs and:

```json
"warnings": ["finished jobs omitted: accounting unavailable: sacct could not contact slurmdbd; finished-job history is unavailable (stderr: ...)"]
```

## `get_job_status`

Shows the status of one job: from the active queue if the job is pending
or running, otherwise from accounting.

| Argument | Type   | Description |
|----------|--------|-------------|
| `job_id` | string | **Required.** `1234`, `1234_5` (an array task) or `1234+0` (a heterogeneous job component). Pattern `^[1-9][0-9]{0,9}(_[0-9]{1,10}\|\+[0-9]{1,5})?$`. |

**Runs:** `squeue --json --all --jobs=ID` | `squeue -h --all --jobs=ID -o FORMAT`.
If the job isn't in the queue, or the controller can't be reached, it then
runs `sacct --json -X --jobs=ID` | `sacct -n -P -X --jobs=ID -o FIELDS`. The
ID of a whole job array returns every task.

**Examples:**

```text
Job 4 (sleeper) is RUNNING, elapsed 00:52:36, on c1.
Job 2 (fails) is FAILED, exit code 3:0, on c1.
```

```json
{
  "count": 1,
  "jobs": [
    {
      "job_id": "2",
      "name": "fails",
      "user": "testuser",
      "state": "FAILED",
      "exit_code": "3:0",
      "end_time": "2026-12-18T03:15:31Z",
      "source": "sacct",
      "...": "..."
    }
  ]
}
```

If the controller can't be reached but accounting can, the job still comes
back from `sacct`, with a warning that the active queue was unavailable.
An unknown job gives the error
`job 999999 not found in the queue or in accounting history`.

## `cluster_health`

Reports what the server can do on this machine. It doesn't fail when Slurm
is unhealthy: it reports what it found.

No arguments.

**Runs:** `scontrol ping`, and `sacct` over an empty time window to check
slurmdbd (both run in parallel). The version comes from `sinfo --version`
(or `scontrol --version`), checked at startup.

**Example:**

```text
Slurm 24.11.5, json parsing. Controller: up. Accounting: up. All Slurm commands found.
```

```json
{
  "slurm_version": "24.11.5",
  "parse_mode": "json",
  "parse_mode_reason": "Slurm 24.11.5 supports --json",
  "commands": [
    { "name": "sinfo", "found": true, "path": "/usr/bin/sinfo", "used_for": "version detection and node listing in text mode" },
    { "name": "squeue", "found": true, "path": "/usr/bin/squeue", "used_for": "job listing and job status" },
    { "name": "sacct", "found": true, "path": "/usr/bin/sacct", "used_for": "finished-job history" },
    { "name": "scontrol", "found": true, "path": "/usr/bin/scontrol", "used_for": "node details, node listing in JSON mode, drain/resume and controller ping" },
    { "name": "sbatch", "found": true, "path": "/usr/bin/sbatch", "used_for": "job submission" },
    { "name": "scancel", "found": true, "path": "/usr/bin/scancel", "used_for": "job cancellation" }
  ],
  "controller": { "status": "up", "detail": "primary controller slurmctld is UP" },
  "accounting": { "status": "up", "detail": "sacct queries succeed" },
  "checked_at": "2026-12-18T04:08:10Z"
}
```

`status` is one of:

- `up`;
- `down`: not responding, or did not answer within the timeout;
- `disabled`: accounting isn't configured;
- `unknown`: the command needed to check is missing, or its output wasn't
  understood.

`missing_commands` lists commands that weren't found. `text_fallback_commands`
lists commands that rejected `--json`, so are used in text mode, with the
reason.

## `submit_job`

Submits a batch job with `sbatch` and returns its job ID. The job runs as
the user slurm-mcp runs as.

| Argument            | Type    | Description |
|---------------------|---------|-------------|
| `script`            | string  | The batch script. It must start with an interpreter line such as `#!/bin/bash`. `#SBATCH` lines in it are honoured. At most 1 MiB. |
| `script_path`       | string  | Absolute path of an existing regular file on the machine slurm-mcp runs on. `~` is not expanded. |
| `job_name`          | string  | `--job-name`, at most 200 characters. |
| `partition`         | string  | `--partition`. |
| `nodes`             | integer | `--nodes`, 1 to 100000. |
| `ntasks`            | integer | `--ntasks`, 1 to 10000000. |
| `time_limit`        | string  | `--time`: `MM`, `MM:SS`, `HH:MM:SS`, `D-HH`, `D-HH:MM`, `D-HH:MM:SS` or `UNLIMITED`. |
| `working_directory` | string  | `--chdir`, an absolute path on the compute nodes. |
| `output`            | string  | `--output`. Slurm patterns such as `%j` are allowed. Must not start with `-`. |

Give exactly one of `script` and `script_path`.

**Runs:** `sbatch --parsable [--job-name=N] [--partition=P] [--nodes=N] [--ntasks=N] [--time=T] [--chdir=D] [--output=O] [SCRIPT_PATH]`.
A `script` is passed on stdin and never written to disk by slurm-mcp.
`SBATCH_*` environment variables reach sbatch, so site or user defaults
such as `SBATCH_ACCOUNT` still apply.

**Example** (`{"script": "#!/bin/bash\n#SBATCH --time=5\nhostname\n", "job_name": "hello", "partition": "debug"}`):

```text
Submitted batch job 11
```

```json
{ "job_id": "11" }
```

`cluster` (on federated or multi-cluster setups) and `warnings` (lines
sbatch printed on stderr) appear when present. If sbatch rejects the job,
its message is in the error, for example
`Slurm rejected the request to submit the job (stderr: sbatch: error: invalid partition specified: nosuch ...)`.

## `cancel_job`

Cancels a pending or running job.

| Argument | Type   | Description |
|----------|--------|-------------|
| `job_id` | string | **Required.** As for `get_job_status`. |

**Runs:** the same lookup as `get_job_status`, then `scancel ID`. The
lookup is needed because `scancel` exits successfully, printing nothing,
for job IDs that don't exist (on every release tested). So the tool
reports `not found` itself, or `already finished` for a job that has ended.

**Example** (`{"job_id": "4"}`):

```text
cancellation of job 4 requested (it was RUNNING)
```

```json
{ "job_id": "4", "previous_state": "RUNNING", "message": "cancellation of job 4 requested (it was RUNNING)" }
```

## `drain_node`

Sets a node to DRAIN. Running jobs finish, and no new jobs start on it.
Needs `--allow-node-admin`.

| Argument | Type   | Description |
|----------|--------|-------------|
| `name`   | string | **Required.** One node name. |
| `reason` | string | **Required.** Recorded in Slurm and shown to everyone. 1 to 256 characters, no control characters. |

**Runs:** `scontrol show node` (JSON or sinfo, as for `get_node`), then
`scontrol update NodeName=NAME State=DRAIN Reason=REASON`, then reads the
node again.

**Example** (`{"name": "c1", "reason": "disk replacement"}`):

```text
node c1 set to DRAIN: running jobs will finish, no new jobs will start; state now ALLOCATED+DRAIN
```

```json
{
  "message": "node c1 set to DRAIN: running jobs will finish, no new jobs will start",
  "node": { "name": "c1", "state": "ALLOCATED+DRAIN", "reason": "disk replacement", "...": "..." }
}
```

## `resume_node`

Returns a drained or down node to service. Needs `--allow-node-admin`.

| Argument | Type   | Description |
|----------|--------|-------------|
| `name`   | string | **Required.** One node name. |

**Runs:** `scontrol update NodeName=NAME State=RESUME`, between two reads of
the node, as for `drain_node`.

**Example** (`{"name": "c1"}`):

```text
node c1 resumed; state now IDLE
```

```json
{ "message": "node c1 resumed", "node": { "name": "c1", "state": "IDLE", "base_state": "IDLE", "...": "..." } }
```

---

## Resources

Resources return the same JSON as the matching tools, with MIME type
`application/json`. They're for clients that attach context through
resources instead of calling tools.

| URI                    | Same as                           |
|------------------------|-----------------------------------|
| `slurm://cluster`      | `cluster_health`                  |
| `slurm://nodes`        | `list_nodes` with no arguments    |
| `slurm://nodes/{name}` | `get_node`                        |
| `slurm://jobs`         | `list_jobs` with no arguments     |
| `slurm://jobs/{id}`    | `get_job_status`                  |

An unknown node or job, or an identifier that isn't valid, gives the MCP
"Resource not found" error (JSON-RPC code -32602). Other failures, such as
an unreachable controller, are returned as JSON-RPC errors carrying the
same message the tool would give.
