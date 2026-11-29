# forklab verification map

This directory is the maintained source for verifying user-facing behavior in `forklab`. Read this index before driving the app, then follow the matching feature file as the recipe.

## Baseline preconditions

- Launch an isolated verification run with `.agents/skills/verify/scripts/verify-forklab launch` (builds `bin/forklab`, starts a private network namespace, sets disposable `FORKLAB_HOME` and `FORKLAB_CONFIG_DIR` under `/tmp/fl-v-<run-id>`, wires local chain binaries, and seeds a 2-validator `xrplevm` `11.1.1` lab named `demo` with chain ID `xrplevm_1449999-1`).
- Run `.agents/skills/verify/scripts/verify-forklab doctor --run <run-id>` and require `ok: true`, the expected build version, isolated home paths, and `demo` healthy (`height >= 1`, `nodes_up == 2`).
- Never drive a user lab in `~/.forklab` or reuse an active Docker lab name (`forklab-<lab>-*`) on the host engine.
- Docker-runtime recipes need a run started with `verify-forklab launch --host-net`, which has no private namespace and no seeded lab; its `doctor` requires `host_net: true` and `docker_ok: true`.

## Driving conventions

- Start every recipe from the baseline state unless its preconditions explicitly call for `--no-lab` or a custom flag.
- Treat every command as literal and pass `--lab <name>` and `--json` explicitly on CLI calls.
- Run CLI actions through `verify-forklab cli --run <run-id> [--capture <relpath>] -- <args...>`.
- Run TUI actions through `verify-forklab tui-start`, `tui-wait`, `tui-keys`, `tui-text`, `tui-capture`, and `tui-stop`.
- Wait for observable state (RPC height, proposal status, swap state, TUI text) rather than fixed sleeps.
- Always run `verify-forklab cleanup --run <run-id>` after the journey, including after failures. Do not remove `$EVIDENCE_DIR` during cleanup.

## Proof and skip reporting

- Capture both the action and the resulting state, not only the final screen.
- CLI proof captures command argv, stdout, stderr, and exit code via `--capture <feature>/<step>`.
- TUI proof captures `tui-capture` pane snapshots showing the `forklab` header, active panel or overlay, and expected state.
- Mutation proof includes a read-only second view of the changed chain or disk state (for example `status`, `node list`, `gov show`, `upgrade status`, `account list`, or reopening a saved file).
- Copy any required files from `$FORKLAB_HOME` (such as action logs or runbook reports) into `$EVIDENCE_DIR` before running `cleanup`.
- Report an unreachable path with the attempted command and the unmet precondition (for example a missing upgrade binary or unavailable Docker engine).
- Never report a skipped entry point as verified through a different path.

## Feature entry contract

Each feature file starts with an H1 title and one paragraph describing the user-visible behavior. It then uses exactly four H2 sections in this order:

1. `Sub-features` lists short IDs with one line for each behavior.
2. `How to get to it (user POV)` lists every user entry point.
3. `Driving it with verify-forklab` starts with `Preconditions:` and uses labeled bullets that pair each user action with an exact command and observable result.
4. `Gotchas` lists traps that can waste or invalidate a verification run.

Keep implementation details out of the map. Name only user paths, stable handles, required state, commands, and observable proof.

## Features

- [Lab lifecycle](./lab-lifecycle.md) covers creating, starting, inspecting, checkpointing, resetting, stopping, deleting labs, running several labs, the action log, the first-run wizard, and the TUI `Labs` panel.
- [Node control and consensus](./node-control.md) covers listing, stopping, killing, starting, restarting validators, reading logs, and observing live consensus from CLI and TUI.
- [Governance and accounts](./governance-accounts.md) covers balances, token transfers, proposal templates/drafts/exports, voting, tally verification, and TUI `Accounts`/`Proposals` panels.
- [Upgrades and recovery](./upgrades.md) covers scheduling auto-swap and manual-swap upgrades, cancelling, recovering, inspecting persisted upgrade state, cosmovisor mode, and the TUI `Upgrades` panel.
- [Runbooks and state inspection](./runbooks-inspection.md) covers validating, authoring, and executing YAML runbooks, exact-height pause/resume, raw ABCI store reads, and the TUI runbook builder.
- [Profiles and binaries](./profiles-binaries.md) covers listing, creating, editing, importing, validating, and deleting profiles, listing and fetching chain binaries, and the TUI `Profiles` and `Binaries` panels.
- [Docker runtime](./docker-runtime.md) covers creating, starting, and deleting a `--runtime docker` lab, controlling a node's container, and the container view in the TUI `Nodes` panel.
- [Command tools](./command-tools.md) covers `exec`, `version`, `completion`, `shell init`, `skill`, and the TUI help overlay, command palette, command line, command preview, exec form, and version key.
