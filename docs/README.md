# forklab documentation

forklab runs a local network of N validators for any Cosmos SDK chain. A lab
starts from a fresh genesis or from mainnet state forked out of a snapshot.
forklab then gives you node control, governance, and software upgrades from
one command line, so you can rehearse a chain upgrade on your machine before
it happens for real.

forklab runs stock chain binaries and never patches the chain. It does its
work by rewriting genesis JSON and by driving the chain binary and the
CometBFT RPC. Chain differences live in profiles, so the core has no chain
specific code.

Several labs can run at the same time, each on its own ports. forklab
connects nothing between them: it sets up no relayer and no IBC channel.

## Pages

- [Agent guide](agents.md). CLI workflow, output handling, recovery, and the
  [repository skill](../.agents/skills/forklab/SKILL.md).
- [Shell integration](shell.md). Completions and shell helpers.

- [TUI](tui.md). The terminal UI: panels, keys, forms, the first-lab wizard,
  themes, the command palette, and the command preview.
- [CLI reference](cli.md). Every command, the `--json` envelope, NDJSON
  streams, exit codes, `--lab` resolution, and the files forklab writes.
- [Profiles](profiles.md). The profile format, `fresh_patches` and
  `fork_patches`, binary sources, and the built-in `simd` and `xrplevm`
  profiles.
- [Fork mode](fork-mode.md). Labs that take over mainnet state from a
  snapshot.
- [Upgrades](upgrades.md). Scheduling an upgrade, automatic and manual binary
  swaps, cancelling, checkpoints to run an upgrade again, and resetting a lab
  after an upgrade.
- [Docker runtime](docker.md). Labs that run each validator in its own
  container: logging in, names and ports, the image, file ownership, and
  limits.
- [Runbooks](runbooks.md). Reusable recipes, assertions, upgrade, gov, and
  node steps, exact-height pause, raw stores, execution reports, and a
  rehearsal in CI.
- [Development](development.md). The toolchain, `just` recipes, end-to-end
  tests, and rendering the screenshots.

Back to the [project README](../README.md).
