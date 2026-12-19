# Single-node Slurm test cluster

> [!WARNING]
> **FOR TESTING ONLY. DO NOT USE THIS FOR ANYTHING REAL.**
>
> This cluster is deliberately insecure so that it starts with no setup:
>
> - **The munge key is fixed and public**: it is generated from a constant
>   in the [`Dockerfile`](Dockerfile). Anyone who has this repository can
>   authenticate to the cluster as any user, including root.
> - **The database passwords are `password`** (MariaDB root and the `slurm`
>   user), in [`compose.yaml`](compose.yaml) and
>   [`config/slurmdbd.conf`](config/slurmdbd.conf).
> - slurmd and the tests run as root, and jobs are not confined with cgroups.
>
> Run it only on your own machine or a throwaway CI runner, and don't
> publish its ports.

It's a complete Slurm installation in containers, built from distribution
packages. It's used to run slurm-mcp's live end-to-end tests and to record
the parser fixtures in [`testdata/`](../../testdata/README.md).

| Service     | Role                                                      |
|-------------|-----------------------------------------------------------|
| `mariadb`   | accounting database                                       |
| `slurmdbd`  | accounting daemon                                         |
| `slurmctld` | controller; also where commands and the e2e suite run     |
| `c1`        | the compute node (`slurmd`, 4 CPUs, 1000 MB)              |

There is one partition, `debug`, containing `c1`. munge runs in every Slurm
container. `/work` is a volume shared by `slurmctld` and `c1`, so job output
written on the node can be seen where jobs are submitted. A user `testuser`
(uid 1001) exists for running jobs as someone other than root.

## Starting it

You need Docker with the Compose plugin. From this directory:

```sh
docker compose up -d --build --wait   # or: make cluster-up (from the repo root)
./smoke-test.sh                       # or: make cluster-smoke
```

`smoke-test.sh` waits for `c1` to become idle, then runs `sinfo` and
`srun -N1 hostname` inside the cluster. It fails if either fails.

To run Slurm commands yourself:

```sh
docker compose exec slurmctld sinfo
docker compose exec slurmctld bash      # a shell with every Slurm command
docker compose exec slurmctld runuser -u testuser -- sbatch --wrap hostname
```

To stop it and delete its data: `docker compose down -v` (`make cluster-down`).

### Choosing the Slurm release

Each base image provides a different Slurm release from its packages:

| `SLURM_BASE_IMAGE`         | Slurm   |
|----------------------------|---------|
| `debian:testing`           | 26.05   |
| `ubuntu:resolute`          | 25.11   |
| `debian:trixie` (default)  | 24.11   |
| `ubuntu:24.04`             | 23.11   |
| `debian:bookworm`          | 22.05   |
| `ubuntu:22.04`             | 21.08   |

Give each one its own image tag, so that images for different releases
don't replace each other:

```sh
SLURM_BASE_IMAGE=ubuntu:22.04 SLURM_IMAGE_TAG=ubuntu-22-04 docker compose up -d --build --wait
```

Use the same variables for every later `docker compose` command (or
export them). Otherwise Compose uses the default image.

## Running the live end-to-end suite against it

```sh
./run-live-e2e.sh        # or: make e2e-live-cluster (from the repo root)
```

This script:

1. builds slurm-mcp and the e2e test binary on the host;
2. starts the cluster and runs the smoke test;
3. copies both binaries into the `slurmctld` container;
4. runs the live suite there as root, with job tests in partition
   `debug` and node admin tests on `c1`.

The cluster is removed afterwards unless `KEEP_CLUSTER=1` is set. Set
`SLURM_BASE_IMAGE` and `SLURM_IMAGE_TAG` as above to test another
release. Any extra arguments go to the test binary, for example
`./run-live-e2e.sh -test.run TestLiveJobs`.

The `e2e-live` GitHub Actions workflow (run by hand) does the same on a
GitHub-hosted runner.

## Running the live suite against a real cluster

On a login node, or any machine where the Slurm commands work for your
user, from a checkout of the repository:

```sh
# Read-only checks: cluster health, list nodes, list jobs, resources.
make e2e-live

# Also submit, poll and cancel small jobs in a partition you may use.
SLURM_MCP_E2E_PARTITION=debug make e2e-live

# Also drain and resume a node. DESTRUCTIVE: needs Slurm admin rights,
# and the node stops accepting jobs while the test runs. The test skips
# a node that is already drained or down, and always tries to resume the
# node at the end.
SLURM_MCP_E2E_PARTITION=debug SLURM_MCP_E2E_NODE=node042 \
  SLURM_MCP_E2E_ALLOW_NODE_ADMIN=1 make e2e-live
```

If the login node has no Go toolchain, build both binaries elsewhere for
the same OS and architecture, copy them over, and run:

```sh
CGO_ENABLED=0 GOOS=linux go build -o slurm-mcp ./cmd/slurm-mcp
CGO_ENABLED=0 GOOS=linux go test -c -tags e2e -o e2e.test ./test/e2e
# on the cluster:
SLURM_MCP_E2E_LIVE=1 SLURM_MCP_E2E_BINARY=$PWD/slurm-mcp ./e2e.test -test.v -test.run '^TestLive'
```

`SLURM_MCP_E2E_ARGS` passes extra flags to slurm-mcp, such as
`-slurm-bin-dir=/opt/slurm/bin` or `-parse-mode=text`. When a test fails,
it prints slurm-mcp's debug log, which includes each Slurm command with its
arguments, exit code and stderr. See [docs/testing.md](../../docs/testing.md)
for details, including self-hosted CI runners.

## Recording fixtures

`capture-fixtures.sh <base image>` starts the cluster with a second,
deliberately broken node (`c2`) and a second partition, takes it through a
fixed scenario, records each command's output into
`testdata/slurm-<release>/`, and removes the cluster. See
[testdata/README.md](../../testdata/README.md).

## How it works, and its one workaround

[`entrypoint.sh`](entrypoint.sh) starts munge, waits for the services each
role depends on, and runs `slurmdbd`, `slurmctld` (after registering the
cluster with accounting) or `slurmd` in the foreground. Configuration is
in [`config/`](config/).

Containers have neither systemd nor a writable cgroup tree, but slurmd
22.05 and later load a cgroup plugin at startup anyway. The entrypoint
writes a `cgroup.conf` that avoids the failure: `CgroupPlugin=disabled` on
24.05 and later, `cgroup/v1` (loaded but never used) on 22.05 to 24.04. This
is marked `WORKAROUND` in the script and explained in
[docs/design-decisions.md](../../docs/design-decisions.md).

## Troubleshooting

- `docker compose logs c1 slurmctld` shows why a node isn't idle.
- `docker compose exec slurmctld scontrol show node c1` shows the node's
  state and reason.
- If the cluster was started with a different base image, remove it with
  `docker compose down -v` before changing `SLURM_BASE_IMAGE`.
