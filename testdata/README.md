# Slurm output fixtures

Recorded output of the Slurm client commands, used by the parser and client
unit tests (`internal/slurm/*_test.go`), the fuzz seeds, and the fake Slurm
binaries of the standalone end-to-end tests (`test/fakeslurm`).

**All of it is real output** from Slurm running in containers, captured by
[`deploy/test-cluster/capture-fixtures.sh`](../deploy/test-cluster/capture-fixtures.sh).
Nothing here was written by hand or reconstructed from documentation.

| Directory      | Slurm   | Source image     | JSON renderer            |
|----------------|---------|------------------|--------------------------|
| `slurm-21.08/` | 21.08.5 | `ubuntu:22.04`   | OpenAPI v0.0.37          |
| `slurm-22.05/` | 22.05.8 | `debian:bookworm`| OpenAPI v0.0.38          |
| `slurm-23.11/` | 23.11.4 | `ubuntu:24.04`   | data_parser v0.0.40      |
| `slurm-24.11/` | 24.11.5 | `debian:trixie`  | data_parser v0.0.42      |
| `slurm-25.11/` | 25.11.2 | `ubuntu:resolute`| data_parser v0.0.44      |
| `slurm-26.05/` | 26.05.5 | `debian:testing` | data_parser v0.0.45      |

## Layout

For each command run, `<name>.out` holds stdout, `<name>.err` stderr (only
if non-empty) and `<name>.rc` the exit code (only if non-zero).
`COMMANDS.txt` lists every capture with its exact command line and exit
code, and a `jobs:` line mapping scenario names to the job IDs Slurm
assigned; the tests read that line instead of hard-coding IDs.

## Scenario

The cluster has node `c1` (4 CPUs, running `slurmd`) and node `c2`
(configured, never running `slurmd`, set DOWN), and partitions `debug`
(default) and `long`, both containing both nodes. User `testuser` submits:

| Name        | Job                                     | State when captured        |
|-------------|-----------------------------------------|----------------------------|
| `ok`        | `hostname`                              | COMPLETED (sacct)          |
| `fail`      | `exit 3`                                | FAILED, exit code 3:0      |
| `cancelled` | `sleep`, then `scancel`                 | CANCELLED                  |
| `running`   | `sleep`, 1-day limit                    | RUNNING                    |
| `array`     | three-task array (`_1`..`_3`)           | RUNNING                    |
| `weird`     | named `weird \| name` (a `\|` in it)    | PENDING (Resources)        |
| `held`      | `--hold`                                | PENDING (JobHeldUser)      |
| `twonode`   | `-N2` in `long`                         | PENDING                    |

`c1` is then drained with the reason `maintenance: disk | replace` while
busy (`nodes-*`: ALLOCATED+DRAIN), the jobs are cancelled (`nodes-drained-*`:
IDLE+DRAIN) and it is resumed (`nodes-idle-*`, `jobs-empty-*`).

Failure captures (`err-*`) cover an unknown job and node, permission
denied (drain as a normal user), an invalid partition, slurmdbd stopped
(`err-sacct-dbd-down*`), slurmctld paused so connections hang
(`err-ctld-hung-*`) and slurmctld stopped (`err-ctld-down-*`, run from
`c1`).

The `*-text` captures use exactly the `-o` formats in
`internal/slurm/commands.go`; `TestCaptureScriptFormats` fails if the
script and the code drift apart.

## Known differences between releases

These are real Slurm behaviours the parsers and client handle; the tests
assert them.

- `scontrol --json` does not exist before 23.02 (the 21.08 and 22.05
  `*-json` node captures fail with `unrecognized option '--json'`). The
  client falls back to text mode for that one command.
- Before 23.02 the JSON output is incomplete: sacct has no user and
  reports exit code 0:0 for the job that exited with 3; squeue's default
  listing includes finished jobs and unlimited time limits are `null`;
  21.08's squeue leaves `user_name` empty. Auto mode therefore uses JSON
  only from 23.02 (see `minJSONVersion` in `internal/slurm/client.go`).
- With slurmdbd stopped, `sacct` exits 0 on 21.08 and 22.05 (errors on
  stderr, nothing on stdout) and 1 from 23.11 on. The client treats
  the first case as a failure too.
- `scancel` exits 0 silently for an unknown job ID on every release
  (`scancel-unknown-job`), so `cancel_job` checks the job first.
- With the controller stopped, 21.08 and 22.05 fail name resolution
  (`get_addr_info`) while 23.11 and later report `_xgetaddrinfo` and
  "Unable to contact slurm controller"; with it hung, 23.11 reports
  "Unexpected message received" where 24.11 and later report "Socket timed out".

## Adding a new Slurm release

1. Find a container image whose distribution packages that release (or
   build one) and run `deploy/test-cluster/capture-fixtures.sh <image>`.
   It writes `testdata/slurm-<major.minor>/`.
2. Run `make test`. The fixture tests iterate over every directory, so the
   new release is covered automatically; fix the parsers where it fails.
3. Add the release to the table above and note any new differences.
