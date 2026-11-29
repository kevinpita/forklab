# Operate forklab from an agent

forklab runs local Cosmos SDK validator networks with stock chain binaries.
Use this guide to choose the lab, run a command, and verify its result.
The [forklab skill](../.agents/skills/forklab/SKILL.md) provides the workflow.

## Identify the executable and lab

Find the installed `forklab`, or build `bin/forklab` with `just build` in a
checkout. Use that same executable throughout the task. Check `version` and
`--help`, then inspect the requested command's help for its exact flags.
Running forklab without a command opens the TUI.

```sh
forklab version --json
forklab skill
forklab lab list --json
forklab lab show demo --json
forklab status --lab demo --json
```

Replace `demo` with the requested lab name. `lab show` and lab lifecycle
commands take a name as a positional argument. Chain and node commands
use `--lab`, which accepts a name or directory. Supply the target explicitly.
Automatic resolution selects the
lab that runs when exactly one does, then the only lab on disk, and may
differ between sessions. Several labs can run at the same time, each on its
own ports: a command without `--lab` then fails with a usage error, exit
code 2, that names the running labs. `running` in `lab list --json` says
which labs run, and `port_offset` and `nodes[].ports` give the ports of
each. Read the ports from there instead of assuming the defaults: forklab picks
the first 1000-port block unused by existing labs and free on the host, so a lab
does not necessarily have RPC on 26657. forklab connects nothing between labs.
If the request does not identify a target, inspect the lab list and establish
which lab the user means before changing state. Read-only discovery can
continue while that is unresolved.

`FORKLAB_HOME` changes the lab, binary, and snapshot root, normally
`~/.forklab`. Profiles have a separate configuration root described in
[profile locations](profiles.md#where-profiles-live). Labs contain keys and
mnemonics. `lab show --show-mnemonics` explicitly reveals the mnemonics.

## Parse results

Use `--json` for machine output. Ordinary commands write one envelope to
stdout, such as `{"ok":true,"data":{...}}` or
`{"ok":false,"error":{"code":"usage","message":"..."}}`.
Read both `ok` and the exit status. Progress and warnings go to stderr.

The output contract has these exceptions:

- `status -w`, `consensus -w`, and `node logs` emit NDJSON with `--json`.
  Each line is a result object without an envelope. Watch failures can emit
  `{"error":{"code":"...","message":"..."}}` and continue. Setup
  failures can return the ordinary error envelope.
- `exec --json -- <args>` captures the child process's `stdout`, `stderr`,
  `args`, and `exit_code` inside `data`. Child failure sets `ok: false` with
  `data`, without an `error` field, and passes through the child's exit code.
  Without `--json`, child output and exit status pass through directly.
- `runbook run --json` also returns `ok: false` with report `data` on execution
  failure. Validation and lab setup errors use the ordinary error envelope.
- Help is text even with `--json`. The TUI does not support JSON output.
  `completion` and `shell init` print executable scripts and reject `--json`.
  See [shell integration](shell.md) for completions and helpers.

Ordinary exit codes are 0 for success, 1 for failure, 2 for usage errors, and
3 when the lab is not running. `exec` can return other child exit codes.
Commands report missing input as errors instead of prompting. A chain binary
started through `exec` can have its own interaction requirements.

## Choose the operation

For a chain without a profile, `profile import <chain> --json` writes one from
the chain's cosmos/chain-registry entry. Read `fields`, `todo`, and
`upgrade_names` in its `data`: a `guess` source and every `todo` entry are
not registry data, and a version with `match: false` needs
`upgrade schedule --name`. See
[import from the chain registry](profiles.md#import-from-the-chain-registry).

For a new lab, inspect the profile and binary source before `lab create`.
A fresh lab builds genesis. `lab create --fork` imports snapshot state and
replaces the validator set. Follow [profiles](profiles.md) and
[fork mode](fork-mode.md) for chain IDs, snapshots, genesis corrections, and
memory limits. On Linux, forklab sets `GOMEMLIMIT` for itself, export,
validation, and nodes unless `GOMEMLIMIT` is already in the environment. It
warns on stderr when a fork snapshot may not fit in memory and reports
`exit_hint` in `node list --json` when a node is killed outside forklab.

`--fork-method in-place` avoids the genesis export for a profile that
declares `in_place`. Read [fork in place](fork-mode.md#fork-in-place) and
let the user choose the method. An in-place fork has `fork.method` set to
`in-place` in `lab show --json`, one validator with nearly all the voting
power, and no `lab reset`.

For a four-validator XRPL EVM testnet fork, use the
[rehearsal method](fork-mode.md#xrpl-evm-testnet-rehearsal). Ask the
[fork planning questions](../.agents/skills/forklab/SKILL.md#operate-forklab)
before choosing the source height, first local block time, or clock rate.

A lab created with `--runtime docker` runs each node in a container named
`forklab-<lab>-node<i>` instead of a host process. Its nodes have a
`container` and no `pid` in `node list --json`, and `runtime` in
`lab show --json` is `docker`. Use forklab commands to control them, not
`docker stop` or `docker rm`. Read [docker runtime](docker.md) before you
run commands inside a container.

For governance, inspect `gov --help` and distinguish these operations:

- `gov draft <id>` clones a live proposal into an editable submission
  document on stdout. With `--json`, the document is inside `data`.
- `gov export <id> <file.json>` saves a proposal record with its tally.
  That record is not a submission document.
- `gov write <file.json> --document '<json>'` validates and saves a submission
  document without contacting the chain.
- `gov submit --template <type> --output <file.json>` saves a template without
  submitting or voting. It still reads defaults from the live lab.
- `gov submit <file.json>` broadcasts the proposal. `--auto-vote` also votes.

File writes require `--force` to replace an existing destination. After
submission, use `gov show <id> --lab <lab> --json` to check the actual status
and tally. Successful submission or voting does not mean the proposal passed.
See [CLI reference](cli.md) and [governance in the TUI](tui.md).

For upgrades, read [upgrades](upgrades.md). `upgrade schedule` normally waits
for blocks beyond the upgrade height. `--no-wait` returns after registration,
and `--no-auto-swap` leaves the binary changes to the operator.
`upgrade status --lab <lab> --json` can inspect persisted recovery state even
when the chain is down. `upgrade recover` also supports a stopped chain:
`--previous` switches binaries and skips the failed height, while `--version`
retries with a profile version. Recovery restarts validators and verifies
fresh blocks. It does not restore a database checkpoint: only
`lab checkpoint restore <lab> <name>` returns to an earlier state, one that
`lab checkpoint save <lab> <name>` copied before. In a lab created
with `--cosmovisor`, cosmovisor swaps the binary and the node keeps its pid,
or its container on the docker runtime, where a node has no pid.
forklab only puts the binary where cosmovisor looks. It puts nothing there
with `--no-auto-swap`, until you run `node restart <i> --binary <version>`,
and nothing in a lab created with `--cosmovisor-download`, where cosmovisor
fetches it.
Check `cosmovisor` in `lab show --json` before you reason about pids or
binary paths, and read [cosmovisor mode](upgrades.md#cosmovisor-mode).

For repeatable transactions and assertions, read [runbooks](runbooks.md).
A recipe can also hold a whole upgrade rehearsal: its `upgrade`, `gov`, and
`node` steps run the same code as `upgrade schedule`, `gov submit`,
`gov vote`, and the `node` commands, and later steps read their output,
such as `.steps.<id>.proposal_id`. Use one recipe instead of shell around
those commands when the run must be unattended, for example
[in CI](runbooks.md#run-a-rehearsal-in-ci).
Validate the recipe before `runbook run`, then inspect its saved report,
including on failure. Validation checks structure, not chain support or
resolved template values. Script steps execute local programs.

For exact-height inspection, use `lab pause <lab> --height <H>`, then `store`
or queries. Compare committed application heights, since the block store may
already contain H+1. Pause cannot rewind. A pause survives recipe completion,
failure, or cancellation. Resume explicitly with `lab resume <lab>` when the
task calls for blocks to continue. Historical store reads depend on pruning.

To repeat an upgrade from identical state, save a checkpoint before it and
restore it afterwards: `lab checkpoint save <lab> <name>`, then
`lab checkpoint restore <lab> <name>`. Both need the lab down and refuse a
running one unless `--force` brings it down, and both leave it down. On
`save`, `--force` also replaces a checkpoint of the same name. A restore
discards every block and transaction made after the save, and brings back
the pending upgrade plan, node binaries, and pause of that moment. Check
`lab checkpoint list <lab> --json` for the `height`, node versions, pending
`upgrade`, and `pause_height` of each checkpoint before you restore one. After
restore, start the lab with `lab up` (or `lab resume` when `pause_height` is
set, because `lab up` refuses a paused lab) and verify with `status` and
`upgrade status`. Read
[checkpoints](upgrades.md#checkpoints).

## Verify the requested outcome

After a change, query the state that proves the user's result. Use `status`
for committed heights, `node list` for processes and binaries, `gov show`
for proposals, `upgrade status` for upgrade state, or a runbook assertion for
chain-specific state. Check fresh blocks after a restart or recovery.
A successful command alone does not prove the intended chain state.

Report the lab, action, observed result, and any remaining pause or pending
upgrade. Preserve useful report paths and command errors in the handoff.

Each forklab command appends one JSON record to
`~/.forklab/logs/<lab>/<day>/<hour>.jsonl`, or to `logs/_global/` when it has
no lab. The record holds the arguments, exit code, and duration, but not the
output. Read it to see which commands ran against a lab and how they ended.
See the [action log](cli.md#action-log) for the format.

## Documentation map

- [Documentation index](README.md): overview and topic entry points.
- [CLI reference](cli.md): commands, output, lab resolution, and local files.
- [Shell integration](shell.md): completions and shell helpers.
- [Profiles](profiles.md): configuration, binaries, denoms, and genesis patches.
- [Fork mode](fork-mode.md): snapshot discovery, export, and validator takeover.
- [Upgrades](upgrades.md): schedule, swap, cancel, recover, and reset.
- [Docker runtime](docker.md): containers per validator, `docker exec`, image, ports, and limits.
- [Runbooks](runbooks.md): transactions, assertions, upgrade, gov, and node steps, pause, stores, scripts, reports, and CI.
- [TUI](tui.md): forms, governance, runbook builder, keys, and command previews.
- [Development](development.md): toolchain, checks, extensions, and end-to-end tests.
- [Project README](../README.md): installation and first lab.
