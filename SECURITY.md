# Security policy

## Reporting a vulnerability

Please **don't report security problems in public issues.**

Report them privately through GitHub's
[private vulnerability reporting](https://github.com/nedmchugh/slurmMCP/security/advisories/new)
(the **Security** tab, then **Report a vulnerability**). Include:

- what an attacker can do;
- the version, flags and Slurm release involved;
- steps or a proof of concept to reproduce it.

We aim to acknowledge reports within 5 working days and to agree on a fix
and disclosure timeline with you. We credit reporters in the advisory
unless you prefer otherwise.

## Supported versions

Security fixes are made for the latest release. Until 1.0, that is the
only supported version.

## Security model

slurm-mcp is a local tool. Its security rests on a few properties.

**It acts as the user who runs it.** It runs the standard Slurm commands
(`sinfo`, `squeue`, `sacct`, `scontrol`, `sbatch`, `scancel`) as the user
that started it, so it has exactly that user's Slurm permissions, no more
and no fewer. Slurm, not slurm-mcp, decides whether that user may see a
job, submit to a partition, cancel a job or drain a node. Run it as an
administrator or root, and an MCP client can do whatever an administrator
can do with the enabled tools.

**It has no network listener.** It speaks MCP only over stdio, to the
process that started it. There is no authentication, because there is no
remote access to authenticate. Anyone who can talk to its stdin is already
running processes as that user.

**The MCP client is trusted, the input is checked.** The host (and the
model it runs) is the party slurm-mcp works for. But model output isn't
trusted to be well-formed or benign, so every tool argument is checked:

- against a strict schema (patterns, enums, bounds, no unknown fields);
- then again in the Slurm layer, before any command runs.

Commands run with `exec` and an argument list, never through a shell.
Values can't be read as options or add `Key=value` pairs to `scontrol
update`, and control characters are rejected. The set of commands and
options slurm-mcp can run is fixed in the code. There is no tool for
running arbitrary commands, and no `srun`.

**You choose what it may change.**

- `--read-only` removes every tool that changes cluster state.
- Node administration (`drain_node`, `resume_node`) is off unless you pass
  `--allow-node-admin`.
- `submit_job` runs batch scripts on the cluster as the user. A script
  given as `script_path` must be an absolute path to an existing regular
  file, which slurm-mcp doesn't read. Its contents go to `sbatch`
  unchanged.

**It contains resource use.** Each Slurm command has a timeout (default
30 s). The command and anything it started are killed when it runs out.
Captured output is capped, and very long lines are rejected.

**It is careful with logs.** It logs to stderr only. Mutating actions are
logged with their arguments, but submitted script contents are never
logged. Slurm's stderr, which can name hosts and users, appears in error
messages and debug logs, so treat logs as you would Slurm's own output.

### Out of scope

- Anything the user could already do with the Slurm commands directly.
- A malicious or compromised MCP host. It runs as the same user and could
  run the Slurm commands itself.
- Weaknesses of the test cluster in `deploy/test-cluster/`, which is
  deliberately insecure (fixed munge key, default passwords) and for
  testing only.
- Prompt injection that convinces a model to call an enabled tool with
  valid arguments. Use `--read-only`, keep node administration off, and
  use your MCP host's tool approval settings to limit the impact.

## Hardening checklist

- Run slurm-mcp as an ordinary user unless you need administrator tools.
- Use `--read-only` where you only need to inspect the cluster.
- Enable `--allow-node-admin` only for administrators who want it, and
  keep the MCP host's per-call approval for `drain_node`, `resume_node`
  and `cancel_job`.
- Use `--slurm-bin-dir` to pin the directory the Slurm commands come
  from, instead of searching `PATH`.
- Release binaries come with SHA-256 checksums: verify them.
