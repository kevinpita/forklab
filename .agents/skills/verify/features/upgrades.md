# Upgrades and recovery

Upgrades and recovery let a user schedule a governance software upgrade, watch nodes halt at the plan height and swap to the new binary automatically or manually, cancel a pending plan, recover from a failed upgrade, or run upgrades under cosmovisor.

## Sub-features

- `upgrade-schedule-auto` submits and votes an upgrade proposal, waits for the halt height, swaps binaries, and verifies blocks resume past the plan height.
- `upgrade-manual-swap` schedules with `--no-auto-swap`, confirms halted nodes, and restarts each validator with `node restart --binary`.
- `upgrade-cancel` cancels a scheduled upgrade plan before the halt height via governance.
- `upgrade-status-recover` reads persisted upgrade state (even when down) and recovers via `--previous` or `--version`.
- `upgrade-tui` displays the upgrade plan, node versions, and swap state in the TUI `Upgrades` panel.

## How to get to it (user POV)

- Run `forklab upgrade schedule`, `upgrade status`, `upgrade cancel`, `upgrade recover`, and `node restart --binary` in a terminal.
- In the TUI, press `4` for `Upgrades` (`u` schedule, `X` cancel, `U` recovery form when an upgrade needs attention).

## Driving it with verify-forklab

Preconditions:

- Baseline seeded 2-validator `xrplevm` `11.1.1` lab `demo` with `--chain-id xrplevm_1449999-1` is running and `verify-forklab doctor --run <run-id>` returns `ok: true`.
- Both `xrplevm` `11.1.1` and `11.2.0` local binaries are wired into the run's profile (`launch` prints `"upgrade_version": "11.2.0"` and `$RUN_DIR/links/exrpd-11.2.0` exists). If `11.2.0` is absent, report the journey failed/unmet on that precondition rather than weakening it.

- **Schedule and cancel first (non-destructive check).** Schedule `11.2.0` far enough ahead with `--no-wait` and `--expedited` (which waits for the expedited vote to pass, then returns before the halt height), confirm the pending plan, then cancel it. Run `verify-forklab cli --run <run-id> --capture upgrades/schedule-cancelable -- upgrade schedule 11.2.0 --in 120 --expedited --no-wait --lab demo --json`, run `verify-forklab cli --run <run-id> --capture upgrades/status-pending -- upgrade status --lab demo --json` (confirm `data.plan != null`), then cancel with `verify-forklab cli --run <run-id> --capture upgrades/cancel -- upgrade cancel --expedited --lab demo --json` (waits for the cancel proposal to pass and clears the supervisor plan). Confirm `upgrade status --lab demo --json` shows `data.plan == null`.
- **Schedule auto-swap upgrade.** Run the full rehearsal to `11.2.0`. Run `verify-forklab cli --run <run-id> --capture upgrades/schedule-auto -- upgrade schedule 11.2.0 --in 45 --expedited --lab demo --json`. Exit code is `0` and `ok: true` once nodes halt at the plan height, restart on `11.2.0`, and commit fresh blocks beyond it.
- **Verify completed state and fresh blocks.** Inspect `upgrade status`, `node list`, and `status`. Run `verify-forklab cli --run <run-id> --capture upgrades/status-completed -- upgrade status --lab demo --json`, `verify-forklab cli --run <run-id> --capture upgrades/nodes-swapped -- node list --lab demo --json`, and `verify-forklab cli --run <run-id> --capture upgrades/chain-status-swapped -- status --lab demo --json`. `upgrade status` reports `pending: null` and `completed` for `11.2.0`, and every node reports version `11.2.0`, `state: "running"`, `up: true`, and `height` strictly above the upgrade plan height.
- **Verify TUI Upgrades panel.** Open the TUI and inspect panel `4`. Run `verify-forklab tui-start --run <run-id>`, `verify-forklab tui-wait --run <run-id> --text "forklab" --timeout 15`, `verify-forklab tui-keys --run <run-id> 4`, `verify-forklab tui-wait --run <run-id> --text "11.2.0" --timeout 10`, `verify-forklab tui-capture --run <run-id> --out upgrades/tui-upgrades.txt`, and `verify-forklab tui-stop --run <run-id>`. The captured screen shows `Upgrades` with both validators on `11.2.0`.

## Gotchas

- Fresh `xrplevm` labs MUST use `--chain-id xrplevm_1449999-1`. On mainnet chain ID `xrplevm_1440000-1`, the `v11.2.0` upgrade handler expects mainnet escrow state and fails on a fresh genesis.
- `--in` must cover the voting period in blocks plus margin (typically `--in 45` for 20s expedited or `--in 60` for 30s standard); forklab rejects heights that are too close.
- Upgrade plan names `.` and `..` are rejected in every lab.
- Cosmovisor verification (`lab create --cosmovisor`) requires either a prebuilt pinned cosmovisor binary passed via `--cosmovisor-bin $FORKLAB_COSMOVISOR` (commit `58bf3aad3787` from `internal/binary/cosmovisor.go`) or network access to build it; in an offline netns without `--cosmovisor-bin`, report that sub-path as blocked on the missing binary precondition.
- After an upgrade completes, `lab reset <name> --force` returns all nodes to the creation binary so the rehearsal can run again.
