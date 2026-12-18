## What this changes

<!-- What does this pull request do, and why? Link the issue it fixes, if any. -->

## How it was tested

<!-- Which tests did you add or run? For changes to parsing or Slurm behaviour,
     say which Slurm releases (fixtures, test cluster or a real cluster). -->

- [ ] `make lint test-race e2e` passes
- [ ] New behaviour has tests (unit, fuzz seed, fixture or e2e scenario as appropriate)
- [ ] New `.go` files carry the MPL-2.0 header
- [ ] Docs updated (README, docs/tools.md, docs/design-decisions.md) if behaviour changed
- [ ] Any workaround for Slurm behaviour is marked `WORKAROUND:` and listed in docs/design-decisions.md
- [ ] CHANGELOG.md has an entry under "Unreleased"

## Safety

<!-- Does this add or change a tool that modifies the cluster, the commands
     run, input validation, or what --read-only / --allow-node-admin allow?
     If so, explain the impact. -->
