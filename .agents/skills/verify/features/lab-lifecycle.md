# Lab lifecycle

Lab lifecycle lets a user create a fresh or forked local validator network, bring it up to producing blocks, inspect its config and keys, reset chain state back to genesis, stop it, delete it, and audit executed CLI commands in the action log.

## Sub-features

- `lab-create-up` creates a multi-validator lab and starts it until blocks commit.
- `lab-inspect` shows lab metadata, ports, accounts, and optional mnemonics.
- `lab-action-log` records CLI invocations under `$FORKLAB_HOME/logs/<lab>/<day>/<hour>.jsonl`.
- `lab-reset` wipes chain data and replays from genesis on the creation binary.
- `lab-down-delete` stops nodes and supervisor cleanly and removes the lab directory.
- `lab-tui-view` displays the lab list, selected lab details, and keys in the TUI `Labs` panel.

## How to get to it (user POV)

- Run `forklab lab create`, `lab list`, `lab show`, `lab up`, `status`, `lab reset`, `lab down`, and `lab delete` in a terminal.
- Open `forklab` with no lab on disk to use the first-run wizard, or press `6` to focus the `Labs` panel (`n` new, `u` up, `d` down, `R` reset, `D` delete, `m` keys and mnemonics).
- Inspect `$FORKLAB_HOME/logs/<lab>/<YYYY-MM-DD>/<HH>.jsonl` for recorded CLI actions.

## Driving it with verify-forklab

Preconditions:

- Start an isolated run with `.agents/skills/verify/scripts/verify-forklab launch --no-lab` so the lab creation path runs from an empty `FORKLAB_HOME`.
- Confirm `.agents/skills/verify/scripts/verify-forklab doctor --run <run-id>` returns `ok: true`.
- A local `xrplevm` `11.1.1` binary is wired into the run's profile.

- **Create fresh lab.** Create a 2-validator lab named `demo`. Run `verify-forklab cli --run <run-id> --capture lab-lifecycle/create -- lab create demo --profile xrplevm --version 11.1.1 --validators 2 --chain-id xrplevm_1449999-1 --json`. Exit code is `0`, `ok: true`, and `data.nodes` lists `node0` and `node1`.
- **Start lab.** Bring `demo` up. Run `verify-forklab cli --run <run-id> --capture lab-lifecycle/up -- lab up demo --json`. Exit code is `0` and `ok: true`.
- **Confirm committed blocks.** Query live status as a read-only second view. Run `verify-forklab cli --run <run-id> --capture lab-lifecycle/status -- status --lab demo --json`. Exit code is `0`, `data.height >= 1`, and both `node0` and `node1` report `up: true`.
- **Inspect lab details.** Read lab config and keys. Run `verify-forklab cli --run <run-id> --capture lab-lifecycle/show -- lab show demo --json`. Exit code is `0`, `data.running` is `true`, and `data.accounts` includes `val0`, `val1`, `gov`, `test0`, and `test1` without mnemonics.
- **Verify TUI Labs panel.** Launch the TUI, jump to panel `6`, and capture the screen. Run `verify-forklab tui-start --run <run-id>`, `verify-forklab tui-wait --run <run-id> --text "forklab" --timeout 15`, `verify-forklab tui-keys --run <run-id> 6`, `verify-forklab tui-wait --run <run-id> --text "Lab demo" --timeout 10`, `verify-forklab tui-capture --run <run-id> --out lab-lifecycle/tui-labs.txt`, and `verify-forklab tui-stop --run <run-id>`. The captured screen shows `forklab`, `Labs`, `Lab demo`, and `running`.
- **Verify action log.** Copy the generated action log from `$FORKLAB_HOME/logs/demo/` into `$EVIDENCE_DIR/lab-lifecycle/action-log.jsonl` and inspect it with `jq`. The JSONL file contains records for `lab create`, `lab up`, `status`, and `lab show` with `exit: 0`, and no records from the internal TUI commands.
- **Stop and reset.** Bring the lab down and reset it. Run `verify-forklab cli --run <run-id> --capture lab-lifecycle/down -- lab down demo --json` followed by `verify-forklab cli --run <run-id> --capture lab-lifecycle/reset -- lab reset demo --json`. Both exit `0` with `ok: true`, and `lab show demo --json` reports `running: false`.
- **Delete lab.** Remove the stopped lab and confirm via `lab list`. Run `verify-forklab cli --run <run-id> --capture lab-lifecycle/delete -- lab delete demo --json` and `verify-forklab cli --run <run-id> --capture lab-lifecycle/list-after -- lab list --json`. Exit code is `0` and `data` is `[]`.

## Gotchas

- Fresh `xrplevm` labs should pass `--chain-id xrplevm_1449999-1`; keeping mainnet `xrplevm_1440000-1` causes v11.2.0 upgrade handlers to fail on missing mainnet escrow state.
- `lab delete` refuses while a lab is running unless `--force` is passed.
- Action logs live outside `labs/<lab>/` under `$FORKLAB_HOME/logs/<lab>/`, so `lab delete` keeps them, while `verify-forklab cleanup` deletes `$FORKLAB_HOME`. Copy log proofs into `$EVIDENCE_DIR` before cleanup.
- Opening the TUI writes one record under `$FORKLAB_HOME/logs/_global/` (`"cmd": "tui"` for `forklab tui`, or `"cmd": ""` for bare `forklab`), while commands executed inside the TUI run with `FORKLAB_ACTION_LOG=off` and write none.
- Fork mode (`--fork <source>`) requires a profile snapshot name, URL, or regular snapshot archive file (`.tar`, `.tar.gz`, `.tar.lz4`, `.tar.zst`) — directories are rejected — and significant disk space; report it as skipped with the missing snapshot precondition if no local snapshot archive is available in an offline run.
