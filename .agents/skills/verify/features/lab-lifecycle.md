# Lab lifecycle

Lab lifecycle lets a user create a fresh or forked local validator network, bring it up to producing blocks, inspect its config and keys, save and restore checkpoints of its chain state, reset chain state back to genesis, stop it, delete it, run several labs side by side, and audit executed CLI commands in the action log.

## Sub-features

- `lab-create-up` creates a multi-validator lab and starts it until blocks commit.
- `lab-create-rehearsal` replays a historical XRPL EVM snapshot to a chosen height, then runs four equal validators on a virtual clock.
- `lab-inspect` shows lab metadata, ports, accounts, and optional mnemonics.
- `lab-action-log` records CLI invocations under `$FORKLAB_HOME/logs/<lab>/<day>/<hour>.jsonl`.
- `lab-reset` wipes chain data so the next `lab up` replays from genesis on the creation binary.
- `lab-checkpoint` saves a stopped lab's chain state under a name, lists and deletes checkpoints, and restores one later.
- `lab-several` runs more than one lab at a time on separate port blocks and requires `--lab` on chain commands.
- `lab-down-delete` stops nodes and supervisor cleanly and removes the lab directory.
- `lab-tui-view` displays the lab list, selected lab details, and keys in the TUI `Labs` panel, and creates the first lab from the first-run wizard.

## How to get to it (user POV)

- Run `forklab lab create`, `lab list`, `lab show`, `lab up`, `status`, `lab checkpoint save|list|restore|delete`, `lab reset`, `lab down`, and `lab delete` in a terminal.
- Run `forklab lab create --fork <snapshot> --fork-method rehearsal` to create a historical XRPL EVM rehearsal.
- Open `forklab` with no lab on disk to use the first-run wizard (`Create your first lab`), or press `6` to focus the `Labs` panel (`n` new, `u` up, `d` down, `R` reset, `D` delete, `m` keys and mnemonics, `s` save checkpoint, `r` restore checkpoint, `C` list checkpoints, `X` delete checkpoint, `f` show the selected running lab in the chain panels).
- Inspect `$FORKLAB_HOME/logs/<lab>/<YYYY-MM-DD>/<HH>.jsonl` for recorded CLI actions.

## Driving it with verify-forklab

Preconditions:

- Start an isolated run with `.agents/skills/verify/scripts/verify-forklab launch --no-lab` so the lab creation path runs with no lab on disk.
- Confirm `.agents/skills/verify/scripts/verify-forklab doctor --run <run-id>` returns `ok: true`.
- A local `xrplevm` `11.1.1` binary is wired into the run's profile.

- **Create the first lab from the wizard.** Open the TUI with no lab on disk, pick profile `xrplevm`, accept the other defaults, and leave the new lab stopped. Run `verify-forklab tui-start --run <run-id>`, `verify-forklab tui-wait --run <run-id> --text "Create your first lab" --timeout 15`, `verify-forklab tui-keys --run <run-id> Down`, `verify-forklab tui-keys --run <run-id> Enter Enter Enter Enter Enter Enter Enter Enter`, `verify-forklab tui-wait --run <run-id> --text "Lab devnet is ready. Bring it up now?" --timeout 60`, `verify-forklab tui-capture --run <run-id> --out lab-lifecycle/tui-wizard-created.txt`, `verify-forklab tui-keys --run <run-id> Escape`, and `verify-forklab tui-stop --run <run-id>`. Then run `verify-forklab cli --run <run-id> --capture lab-lifecycle/wizard-show -- lab show devnet --json` and `verify-forklab cli --run <run-id> --capture lab-lifecycle/wizard-delete -- lab delete devnet --json`. The wizard shows 8 steps ending in `Review`; `lab show` reports `running: false` with `node0` and `node1`; `lab delete` exits `0`.
- **Create fresh lab.** Create a 2-validator lab named `demo`. Run `verify-forklab cli --run <run-id> --capture lab-lifecycle/create -- lab create demo --profile xrplevm --version 11.1.1 --validators 2 --chain-id xrplevm_1449999-1 --json`. Exit code is `0`, `ok: true`, and `data.nodes` lists `node0` and `node1`.
- **Start lab.** Bring `demo` up. Run `verify-forklab cli --run <run-id> --capture lab-lifecycle/up -- lab up demo --json`. Exit code is `0` and `ok: true`.
- **Confirm committed blocks.** Query live status as a read-only second view. Run `verify-forklab cli --run <run-id> --capture lab-lifecycle/status -- status --lab demo --json`. Exit code is `0`, `data.height >= 1`, and both `node0` and `node1` report `up: true`.
- **Inspect lab details.** Read lab config and keys. Run `verify-forklab cli --run <run-id> --capture lab-lifecycle/show -- lab show demo --json`. Exit code is `0`, `data.running` is `true`, and `data.accounts` includes `val0`, `val1`, `gov`, `test0`, and `test1` without mnemonics.
- **Verify TUI Labs panel.** Launch the TUI, jump to panel `6`, and capture the screen. Run `verify-forklab tui-start --run <run-id>`, `verify-forklab tui-wait --run <run-id> --text "forklab" --timeout 15`, `verify-forklab tui-keys --run <run-id> 6`, `verify-forklab tui-wait --run <run-id> --text "Lab demo" --timeout 10`, `verify-forklab tui-capture --run <run-id> --out lab-lifecycle/tui-labs.txt`, and `verify-forklab tui-stop --run <run-id>`. The captured screen shows `forklab`, `Labs`, `Lab demo`, and `running`.
- **Verify action log.** Concatenate the generated action log files `$FORKLAB_HOME/logs/demo/*/*.jsonl` into `$EVIDENCE_DIR/lab-lifecycle/action-log.jsonl` and inspect the result with `jq`. The JSONL file contains records for `lab create`, `lab up`, `status`, and `lab show` with `exit: 0`, and no records from the internal TUI commands.
- **Save and restore a checkpoint.** Stop the lab, save checkpoint `cp1`, let the chain advance, and restore. Run `verify-forklab cli --run <run-id> --capture lab-lifecycle/cp-save-running -- lab checkpoint save demo cp1 --json` (exit `1`, `lab is running`), `verify-forklab cli --run <run-id> --capture lab-lifecycle/down -- lab down demo --json`, `verify-forklab cli --run <run-id> --capture lab-lifecycle/cp-save -- lab checkpoint save demo cp1 --json`, and `verify-forklab cli --run <run-id> --capture lab-lifecycle/cp-list -- lab checkpoint list demo --json`. `cp-save` returns `data.name: "cp1"` and a `data.height`; `cp-list` lists `cp1` at that height. Then run `lab up demo --json`, wait until `status --lab demo --json` reports a height above the checkpoint height, and run `verify-forklab cli --run <run-id> --capture lab-lifecycle/cp-restore -- lab checkpoint restore demo cp1 --force --json` followed by `lab show demo --json`, `lab up demo --json`, and `verify-forklab cli --run <run-id> --capture lab-lifecycle/status-after-restore -- status --lab demo --json`. `lab show` reports `running: false` after the restore, and `status-after-restore` height is below the height read before the restore. Finish with `verify-forklab cli --run <run-id> --capture lab-lifecycle/cp-delete -- lab checkpoint delete demo cp1 --json` and confirm `lab checkpoint list demo --json` returns `[]`.
- **Run a second lab.** Create and start `demo2` next to the running `demo`. Run `verify-forklab cli --run <run-id> --capture lab-lifecycle/create2 -- lab create demo2 --profile xrplevm --version 11.1.1 --validators 2 --chain-id xrplevm_1449999-1 --json`, `verify-forklab cli --run <run-id> --capture lab-lifecycle/up2 -- lab up demo2 --json`, and `verify-forklab cli --run <run-id> --capture lab-lifecycle/status-ambiguous -- status --json`. `create2` reports `data.port_offset: 1000`; `status-ambiguous` exits `2` with `--lab is required when several labs are running: demo, demo2`. Then point the TUI chain panels at the second lab: run `verify-forklab tui-start --run <run-id>`, `verify-forklab tui-wait --run <run-id> --text "lab demo" --timeout 15`, `verify-forklab tui-keys --run <run-id> 6 j f`, `verify-forklab tui-wait --run <run-id> --text "lab demo2" --timeout 10`, `verify-forklab tui-capture --run <run-id> --out lab-lifecycle/tui-two-labs.txt`, and `verify-forklab tui-stop --run <run-id>`. The header switches from `lab demo` to `lab demo2`. Remove the second lab with `verify-forklab cli --run <run-id> --capture lab-lifecycle/delete2 -- lab delete demo2 --force --json`.
- **Stop and reset.** Bring the lab down and reset it. Run `verify-forklab cli --run <run-id> --capture lab-lifecycle/down-final -- lab down demo --json` followed by `verify-forklab cli --run <run-id> --capture lab-lifecycle/reset -- lab reset demo --json`. Both exit `0` with `ok: true`, and `lab show demo --json` reports `running: false`.
- **Delete lab.** Remove the stopped lab and confirm via `lab list`. Run `verify-forklab cli --run <run-id> --capture lab-lifecycle/delete -- lab delete demo --json` and `verify-forklab cli --run <run-id> --capture lab-lifecycle/list-after -- lab list --json`. Exit code is `0` and `data` is `[]`.
- **Fork from a local snapshot archive.** Needs an `xrplevm` snapshot archive on disk, for example one that an earlier fork left in `~/.forklab/snapshots/` (reading the archive does not touch the labs there). Run `verify-forklab cli --run <run-id> --capture lab-lifecycle/fork-create -- lab create forked --profile xrplevm --version 11.1.1 --validators 2 --fork <snapshot.tar.lz4> --json`, `verify-forklab cli --run <run-id> --capture lab-lifecycle/fork-up -- lab up forked --json`, `verify-forklab cli --run <run-id> --capture lab-lifecycle/fork-status -- status --lab forked --json`, and `verify-forklab cli --run <run-id> --capture lab-lifecycle/fork-send -- account send test0 test1 1000 --lab forked --json`. `fork-create` returns `data.mode: "fork"` and the profile chain ID `xrplevm_1440000-1`; `fork-status` reports both nodes `up: true` at a height above the snapshot height, with the snapshot's validators listed and `node0` and `node1` holding most of the voting power; `fork-send` returns `code: 0`. Remove the lab with `lab delete forked --force --json`.
- **Rehearse a historical XRPL EVM fork with four validators.** Build both executables with `just build build-rehearsal`. Supply the official `exrpd` 11.3.0 binary, a local XRPL EVM testnet snapshot at height `9556515`, and a Comet archive RPC with blocks and signed commits through `9556520`.

  ```sh
  .agents/skills/verify/scripts/verify-xrpl-rehearsal \
    --snapshot /path/to/xrp_9556515.tar.lz4 \
    --exrpd /path/to/exrpd \
    --archive-rpc https://cosmos-rpc.testnet.xrplevm.org
  ```

  The recipe uses GET requests to cache the archive responses before it starts the lab in a private network namespace. Pass `--archive-cache` to reuse the raw responses in a prior run's `archive/` evidence directory. On success, the evidence records the canonical application hash at `9556519`, four equal voting powers and their commit signatures, and the first local block at `9556521` at `2026-11-16T08:35:00Z`. It also records the rate of both Comet block time and the EVM `TIMESTAMP` opcode, signer restart continuity, and two checkpoint branches starting with the same captured time. The recipe removes the disposable lab and leaves its evidence directory in `/tmp`.

## Gotchas

- Fresh `xrplevm` labs should pass `--chain-id xrplevm_1449999-1`; keeping mainnet `xrplevm_1440000-1` causes v11.2.0 upgrade handlers to fail on missing mainnet escrow state.
- `lab delete`, `lab reset`, `lab checkpoint save`, and `lab checkpoint restore` refuse while a lab is running unless `--force` is passed. `lab checkpoint save --force` also replaces a checkpoint of the same name.
- `lab reset` and `lab checkpoint restore` leave the lab down; run `lab up` to produce blocks again.
- The first-run wizard keeps the profile chain ID (`xrplevm_1440000-1`) unless you type another at its `Chain ID` step, so do not use a lab created with the wizard defaults for an upgrade rehearsal.
- Action logs live outside `labs/<lab>/` under `$FORKLAB_HOME/logs/<lab>/`, so `lab delete` keeps them, while `verify-forklab cleanup` deletes `$FORKLAB_HOME`. Copy log proofs into `$EVIDENCE_DIR` before cleanup.
- A TUI session writes one record under `$FORKLAB_HOME/logs/_global/` when it exits (`"cmd": "tui"` for `forklab tui`, or `"cmd": ""` for bare `forklab`), while commands executed inside the TUI run with `FORKLAB_ACTION_LOG=off` and write none. `launch` also leaves a `profile edit` record there.
- Fork mode (`--fork <source>`) requires a profile snapshot name, URL, or regular snapshot archive file (`.tar`, `.tar.gz`, `.tar.lz4`, `.tar.zst`) — directories are rejected — and significant disk space. The private namespace cannot download one, so look for a local archive before you report the fork path as unreachable on the missing snapshot. An archive packed from a fresh forklab lab is not a usable source: the fork stops at `takeover` on the governance quorum check.
- The historical rehearsal needs disk space for four copies of the snapshot state and its checkpoint. Use a filesystem with reflink support to reduce the space needed by the checkpoint.
