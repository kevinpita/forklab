---
name: verify
description: "Drive and verify the real forklab CLI and TUI against isolated local Cosmos SDK labs. Reach for this skill after changing forklab CLI commands, TUI panels/forms, supervisor/runtime lifecycle, governance, upgrades, runbooks, pause/store, or action logging to prove user-facing behavior with captured artifacts."
---

# Verify forklab

`forklab` exposes two coupled surfaces:

- **Primary surface — CLI (`bin/forklab ... --json`):** manages profiles, cached binaries, fresh or forked multi-validator labs, lab checkpoints, node processes/containers, accounts, governance proposals, software upgrades, runbooks, exact-height pause/resume, raw ABCI store reads, and action logs.
- **Secondary surface — TUI (`bin/forklab` / `bin/forklab tui`):** keyboard-driven Bubble Tea terminal UI with 8 numbered panels (`Nodes`, `Consensus`, `Proposals`, `Upgrades`, `Accounts`, `Labs`, `Profiles`, `Binaries`), first-run wizard, forms, command palette (`Ctrl+K`), command preview (`c`), proposal editor, and runbook builder (`Ctrl+E`). Every TUI action runs a `forklab ... --json` command underneath.

Read [the feature map](./features/README.md) before driving a feature. Use [`.agents/skills/verify/scripts/verify-forklab`](./scripts/verify-forklab) for every lifecycle, CLI, TUI, and cleanup step.

## Launch

Build `bin/forklab` once from the repository root (`just build`, which embeds the `git describe` version via ldflags) and start an isolated verification environment:

```sh
.agents/skills/verify/scripts/verify-forklab launch
```

What `launch` creates from an empty state:

1. Builds `bin/forklab` (skip with `--no-build` if already current) and records its exact version from `bin/forklab version --json`.
2. Creates a short scratch directory `/tmp/fl-v-<run-id>` (kept short so supervisor Unix socket paths stay well under Linux's 107-byte limit) with empty `FORKLAB_HOME=/tmp/fl-v-<run-id>/h` and `FORKLAB_CONFIG_DIR=/tmp/fl-v-<run-id>/c`.
3. Creates a separate evidence directory `/tmp/fl-v-ev-<run-id>` (override with `--evidence <dir>`) outside the scratch directory so teardown never deletes proof artifacts.
4. Starts a private Linux user+network namespace (`unshare -rn` with loopback `127.0.0.1` up) so host-runtime labs bind `26656+` without colliding with user labs or concurrent verification runs.
5. Wires local chain binaries into the disposable `FORKLAB_CONFIG_DIR` via `profile edit` (offline namespaces cannot download releases). Discovery order for `xrplevm` (default): `--bin-path` / `--upgrade-bin-path`, then `$FORKLAB_EXRPD_OLD` (or `$FORKLAB_EXRPD`) and `$FORKLAB_EXRPD_NEW`, then host cache `~/.forklab/bin/xrplevm/11.1.1-*/exrpd` and `11.2.0-*/exrpd`. For `--profile simd`: `--bin-path`, then `$FORKLAB_SIMD`, then `~/.forklab/bin/simd/0.53.8-*/simd`.
6. Unless `--no-lab` is passed, creates a 2-validator fresh lab `demo` (`xrplevm` `11.1.1` with `--chain-id xrplevm_1449999-1`, or `simd` `0.53.8`), runs `lab up demo`, and waits until `status --lab demo --json` reports all validators `up: true` and `height >= 2` (usable chain state, not merely live PIDs).

Pass `--no-lab` when verifying clean-slate journeys such as the TUI first-run wizard or fresh `lab create`.

Pass `--host-net` only to drive Docker-runtime labs. It skips step 4, so every command of the run uses the host network, and it implies `--no-lab`: the recipe creates its own Docker lab. `launch` records the Docker endpoint that `DOCKER_HOST` or the active Docker context names at that moment, and every later `cli`, `tui-start`, `doctor`, and `cleanup` of the run uses that endpoint, whatever `DOCKER_HOST` or `DOCKER_CONTEXT` the caller has then.

**Isolation rules:**

- **Host-runtime labs:** fully isolated side by side. Multiple verification runs can run concurrently without touching `~/.forklab`, `~/.config/forklab`, or host ports.
- **Docker-runtime labs (`--runtime docker`):** containers publish ports on host `127.0.0.1` (auto-picking the first free 1000-port block from `26656+`) and use shared host Docker container/network names (`forklab-<lab>-node<i>`, `forklab-<lab>`). They **cannot** run inside `unshare -rn`, so drive them only in a run started with `launch --host-net`. Such a run keeps its own `FORKLAB_HOME` and `FORKLAB_CONFIG_DIR` but shares host ports and the host engine: use a unique lab name and confirm no conflicting `forklab-<lab>-*` container or network exists before you create the lab.

## Doctor

Run the read-only health check before driving any feature and whenever anything looks off:

```sh
.agents/skills/verify/scripts/verify-forklab doctor --run <run-id>
```

`doctor` verifies without modifying state:

- `bin/forklab` exists and `version --json` matches the revision recorded at `launch`.
- The private network namespace holder PID is alive and `127.0.0.1` is up inside it. In a `--host-net` run it checks instead that `docker version` reaches an engine, and reports `host_net: true` and `docker_ok`.
- `FORKLAB_HOME` and `FORKLAB_CONFIG_DIR` resolve inside `/tmp/fl-v-<run-id>`, never `~/.forklab` or `~/.config/forklab`.
- When a seeded lab is configured, `status --lab <lab> --json` confirms all validators report `up: true` and `height >= 1`. A recipe that brings the seeded lab down on purpose (for example offline upgrade recovery) makes `doctor` report `ok: false` with `status --lab <lab> failed` until the lab is up again.

If `doctor` exits non-zero, stop driving, inspect its JSON report, and fix or relaunch instead of guessing.

## Drive

### CLI surface

Run any `forklab` command inside the run's isolated namespace and disposable home:

```sh
.agents/skills/verify/scripts/verify-forklab cli --run <run-id> --capture <artifact-name> -- <forklab args...>
```

- Always pass `--lab <name>` explicitly on lab-scoped commands and `--json` for machine-parseable output.
- `--capture <artifact-name>` writes `<artifact-name>.stdout`, `<artifact-name>.stderr`, and `<artifact-name>.meta.json` (argv, exit code, timestamp) into `$EVIDENCE_DIR` while preserving exact stdout, stderr, and exit status.
- Remember the CLI output exceptions: `status -w`, `consensus -w`, and `node logs` emit NDJSON with `--json`; `exec --json` and `runbook run --json` return `ok: false` with report `data` (no `error` object) on execution failure; `completion` and `shell init` reject `--json`.

### TUI surface

Drive the real TUI inside an isolated `tmux` server (`-L fl-v-<run-id>`, fixed `140x40` terminal) attached to the run's network namespace and disposable home. On NixOS where `tmux` is not on `PATH`, `launch` resolves `nix shell nixpkgs#tmux -c command -v tmux` once and caches the executable path for the run.

```sh
.agents/skills/verify/scripts/verify-forklab tui-start --run <run-id>
.agents/skills/verify/scripts/verify-forklab tui-wait --run <run-id> --text "Logs node0" --timeout 15
.agents/skills/verify/scripts/verify-forklab tui-keys --run <run-id> 2
.agents/skills/verify/scripts/verify-forklab tui-wait --run <run-id> --text "Consensus" --timeout 10
.agents/skills/verify/scripts/verify-forklab tui-capture --run <run-id> --out tui/consensus.txt
.agents/skills/verify/scripts/verify-forklab tui-stop --run <run-id>
```

Prefer stable panel titles (`Nodes`, `Consensus`, `Proposals`, `Upgrades`, `Accounts`, `Labs`, `Profiles`, `Binaries`), form titles (`Schedule upgrade`, `Send tokens`, `New proposal`, `Runbook builder`, `Pause at exact height`), and explicit keybindings (`1`-`8`, `C-k`, `C-e`, `c`, `?`, `q`) over positional guesses or blind sleeps. Always wait for observable text with `tui-wait`.

`tui-keys` takes tmux key names. The escape key is `Escape`: tmux does not know `Esc` and types it as the letters `E`, `s`, `c`, which trigger TUI bindings instead of closing the overlay.

## Evidence

Proof artifacts live in `$EVIDENCE_DIR` (default `/tmp/fl-v-ev-<run-id>`), outside the scratch directory `/tmp/fl-v-<run-id>`.

Proof standards:

- **Real user path only:** drive `bin/forklab` CLI commands or TUI keystrokes, never internal Go functions, hand-edited state files, or test-only endpoints.
- **Action plus resulting state:** capture both the mutating command (or TUI interaction) and a read-only second view proving the persisted outcome (`status`, `node list`, `gov show`, `upgrade status`, `account list`, `store`, or reopening a saved file/draft in the TUI).
- **Side effects:** verify written artifacts alongside visible output — action logs under `$FORKLAB_HOME/logs/<lab>/<day>/<hour>.jsonl`, runbook reports under `$FORKLAB_HOME/labs/<lab>/runbooks/*.json`, exported governance drafts, and committed block height progression.
- **File-only and dry-run paths:** when testing commands that must not touch the chain (`gov write`, `gov submit --template ... --output ...`, `runbook validate`, `runbook write`, TUI draft save), verify both that the file exists with valid content and that chain state (`gov list` count, account balances) did not change.
- **Copy generated reports into `$EVIDENCE_DIR` before cleanup:** files created inside `$FORKLAB_HOME` (action logs, runbook reports, node logs) are deleted by `cleanup`, so copy any required log/report slices into `$EVIDENCE_DIR` before tearing down.

## Cleanup

Tear down every run — including failed runs — with:

```sh
.agents/skills/verify/scripts/verify-forklab cleanup --run <run-id>
```

What `cleanup` does:

1. Stops only this run's `tmux` server (`-L fl-v-<run-id>`).
2. Inside this run's network namespace, stops every lab in `$FORKLAB_HOME/labs` with `lab down` (falling back to `lab delete --force`). In a `--host-net` run it runs `lab delete --force` on every lab instead, against the Docker endpoint recorded at launch, which also removes a Docker lab's containers and network from that engine. If a delete fails, for example because that engine no longer answers, `cleanup` prints `ok: false` with `undeleted_labs`, exits `1`, and keeps `/tmp/fl-v-<run-id>`: bring the engine back and run `cleanup` again.
3. Terminates only exact PIDs recorded in `$FORKLAB_HOME/labs/**/node.pid` (and any `*.pid` file under the run's labs directory) if any survived. Never kills by process name (`pkill forklab`, `pkill exrpd`, etc.).
4. Terminates only this run's network namespace holder PID (`$NETNS_PID`). A `--host-net` run has none.
5. Removes only `/tmp/fl-v-<run-id>` (scratch home, config, symlinks).
6. Leaves `$EVIDENCE_DIR` untouched and prints its path and artifact count so you can confirm proof survived teardown.

## Helpers

All verification primitives live in one executable script:

```sh
.agents/skills/verify/scripts/verify-forklab <subcommand> [options]
```

| Subcommand | Purpose |
|------------|---------|
| `launch [--run-id <id>] [--evidence <dir>] [--lab <name>] [--profile xrplevm\|simd] [--version <v>] [--upgrade-version <v>] [--bin-path <p>] [--upgrade-bin-path <p>] [--validators <n>] [--chain-id <id>] [--no-build] [--no-lab] [--host-net]` | Build `bin/forklab`, create isolated netns + disposable `FORKLAB_HOME`/`FORKLAB_CONFIG_DIR`, wire local binaries, and optionally start seeded lab `demo`; `--host-net` skips the netns for Docker-runtime labs |
| `doctor --run <id>` | Read-only check of binary version, namespace loopback (or the Docker engine in a `--host-net` run), home isolation, and seeded lab health |
| `cli --run <id> [--capture <relpath>] -- <forklab args...>` | Run `bin/forklab` inside the run's isolated env and netns (host network in a `--host-net` run), optionally recording `.stdout`, `.stderr`, and `.meta.json` in `$EVIDENCE_DIR` |
| `tui-start --run <id> [--cols 140] [--rows 40] [-- <extra tui args>]` | Start `bin/forklab tui` inside an isolated `tmux` session attached to the run's netns (host network in a `--host-net` run) |
| `tui-wait --run <id> --text <substr> [--timeout 15]` | Poll `tmux capture-pane` until `<substr>` appears |
| `tui-keys --run <id> [--delay 0.12] <key...>` | Send tmux key names (`1`, `C-k`, `C-e`, `Tab`, `Enter`, `Escape`, `q`) |
| `tui-text --run <id> <literal>` | Send literal text to the active TUI input |
| `tui-capture --run <id> --out <relpath>` | Save current pane screen to `$EVIDENCE_DIR/<relpath>` |
| `tui-stop --run <id>` | Gracefully quit and destroy only this run's `tmux` server |
| `cleanup --run <id>` | Tear down tmux, labs, exact PIDs, netns holder, and scratch dir while preserving `$EVIDENCE_DIR` |
