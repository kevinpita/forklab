# Node control and consensus

Node control lets a user inspect validator process or container state, stop a node gracefully, crash it with SIGKILL, restart it, read its logs, and watch live CometBFT consensus rounds and votes.

## Sub-features

- `node-list` reports each validator's state, PID or container name, uptime, and binary path.
- `node-stop-start` stops one validator with SIGTERM and starts it again while tracking state transitions.
- `node-kill` simulates a crash with SIGKILL and records the signal exit state.
- `node-logs` returns log output for a chosen node as text or NDJSON.
- `consensus-view` reports current height, round, step, proposer, and per-validator votes.
- `node-tui` reflects node state, live logs, and consensus bars in the TUI `Nodes` and `Consensus` panels, and queues node commands issued while `lab up` is still running.

## How to get to it (user POV)

- Run `forklab node list`, `node stop`, `node start`, `node kill`, `node restart`, `node logs`, and `consensus` in a terminal.
- In the TUI, press `1` for `Nodes` (`j`/`k` select node, `s` stop, `S` start, `K` kill, `r` restart, `R` restart on version, `l` follow logs, `w` wrap) and `2` for `Consensus`.

## Driving it with verify-forklab

Preconditions:

- Baseline seeded 2-validator lab `demo` is running and `verify-forklab doctor --run <run-id>` returns `ok: true`.

- **Inspect running nodes.** Query initial node state. Run `verify-forklab cli --run <run-id> --capture node-control/list-initial -- node list --lab demo --json`. Exit code is `0`, `ok: true`, and both index `0` and index `1` have `state: "running"` and positive `pid` values.
- **Stop validator 1.** Gracefully stop `node1`. Run `verify-forklab cli --run <run-id> --capture node-control/stop-1 -- node stop 1 --lab demo --json`. Exit code is `0` and node `1` reports `state: "exited"`.
- **Confirm halted consensus on 2-validator lab.** Read live status and consensus while node `1` is down. Run `verify-forklab cli --run <run-id> --capture node-control/status-degraded -- status --lab demo --json` and `verify-forklab cli --run <run-id> --capture node-control/consensus-degraded -- consensus --lab demo --json`. `status` shows `node0` `up: true` and `node1` `up: false`; `consensus` reports active round state with missing vote from the stopped validator.
- **Verify TUI Nodes and Consensus panels.** Open the TUI and inspect both panels while degraded. Run `verify-forklab tui-start --run <run-id>`, `verify-forklab tui-wait --run <run-id> --text "Logs node0" --timeout 15`, `verify-forklab tui-capture --run <run-id> --out node-control/tui-nodes.txt`, `verify-forklab tui-keys --run <run-id> 2`, `verify-forklab tui-wait --run <run-id> --text "PREVOTE" --timeout 10`, `verify-forklab tui-capture --run <run-id> --out node-control/tui-consensus.txt`, and `verify-forklab tui-stop --run <run-id>`. The `Nodes` capture shows `node0` `running` and `node1` `exited`; the `Consensus` capture renders the round, vote bars, and peer status.
- **Start validator 1 and prove block recovery.** Restart `node1` and confirm height increases. Run `verify-forklab cli --run <run-id> --capture node-control/start-1 -- node start 1 --lab demo --json`, then poll `verify-forklab cli --run <run-id> --capture node-control/status-after -- status --lab demo --json` until both nodes report `up: true` and `data.height` is strictly greater than the `status-degraded` height. `node start` returns as soon as the process runs, so the first `status` can still show `node1` `up: false`.
- **Simulate crash and read logs.** Crash `node1` with SIGKILL, confirm exited state, read its logs, and restore it. Run `verify-forklab cli --run <run-id> --capture node-control/kill-1 -- node kill 1 --lab demo --json`, `verify-forklab cli --run <run-id> --capture node-control/logs-1 -- node logs 1 --lab demo --tail 20 --json`, and `verify-forklab cli --run <run-id> --capture node-control/restart-1 -- node start 1 --lab demo --json`. `kill-1` shows node `1` `state: "exited"` with `signal: "killed"`; `logs-1` emits NDJSON log lines without an outer envelope; after `start 1`, both nodes are running again.
- **Queue a node command behind lab startup in the TUI.** Stop the lab with `verify-forklab cli --run <run-id> --capture node-control/down-for-queue -- lab down demo --json`, open the TUI, start the lab with `u`, and submit a node command from the `:` command line before startup ends. Run `verify-forklab tui-start --run <run-id>`, `verify-forklab tui-wait --run <run-id> --text "is stopped" --timeout 15`, `verify-forklab tui-keys --run <run-id> --delay 0.05 u :`, `verify-forklab tui-text --run <run-id> "node restart 1 --lab demo"`, `verify-forklab tui-keys --run <run-id> --delay 0.02 Enter`, `verify-forklab tui-capture --run <run-id> --out node-control/tui-queued.txt`, `verify-forklab tui-wait --run <run-id> --text "node restart 1 --lab demo --json" --timeout 30`, `verify-forklab tui-wait --run <run-id> --text "✓ ok" --timeout 30`, `verify-forklab tui-capture --run <run-id> --out node-control/tui-queue-done.txt`, and `verify-forklab tui-stop --run <run-id>`. `tui-queued.txt` shows `forklab lab up demo --json` with `1 queued` on the status line; `tui-queue-done.txt` shows `forklab node restart 1 --lab demo --json` with `✓ ok` on the status line. Afterwards poll `verify-forklab doctor --run <run-id>` until it returns `ok: true`: right after the restart it reports `nodes_up: 1` until `node1` answers RPC again.

## Gotchas

- In a 2-validator lab with equal voting power, stopping 1 validator drops power below the 2/3 threshold, so new blocks pause until the node starts again. Do not expect height to advance while node `1` is stopped.
- `node logs --json` emits one JSON object per line (NDJSON) rather than a single `{"ok":true,"data":...}` envelope.
- `node start`, `node restart`, and `lab up` are rejected while a lab is paused (`lab pause`); resume first.
- In a `--cosmovisor` lab, `node list` reports cosmovisor's PID with `cosmovisor: true`; in a `--runtime docker` lab, `container` is populated and `pid` is absent.
