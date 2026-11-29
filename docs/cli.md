# CLI reference

![forklab lab create, lab up, and status in a terminal](../.github/assets/cli.png)

## A fresh simd lab

The `simd` profile builds `simd` v0.53.8 from the cosmos-sdk repository the
first time you use it.

```sh
forklab lab create demo --profile simd --version 0.53.8 --validators 2
forklab lab up demo
forklab status
forklab node stop 1
forklab node start 1
forklab account list
forklab account send test0 test1 1000
forklab gov submit --template text --title "hello" --auto-vote
forklab gov list
forklab lab down demo
```

The text proposal passes when the `simd` profile's 30s voting period ends, so
run `forklab gov list` again after that to see it as `PASSED`.

## Choosing the lab

Commands that act on a running lab take `--lab <name>` (a lab name or
directory). Without it they use the lab that runs when exactly one does, or
the only lab on disk when none runs.

Several labs can run at the same time. A command without `--lab` is then a
usage error with exit code 2 that names the running labs:

```console
$ forklab status
Error: --lab is required when several labs are running: demo, next
Run with --help for usage.
```

For this rule a lab runs from `lab up` to `lab down`, which is while its
supervisor runs, also when every node is stopped or halted for an upgrade.
`lab list` shows the state of each lab and the RPC port of its node 0.

## Ports of a lab

`lab create` gives a lab its ports and records them in the lab's `lab.yaml`.
They never change afterwards. The first lab gets the default ports: 26656
(P2P), 26657 (RPC), 6060 (pprof), 1317 (API), 9090 (gRPC), 9091 (gRPC-web,
when the chain has it), and the profile's `extra_ports`, plus 100 per node.
A later lab gets the same ports plus an offset: the first multiple of 1000
at which no port belongs to another lab on disk, running or not, and nothing
listens on any of them. The second lab therefore normally has its RPC on
27657. `--port-offset <N>` chooses the offset instead, and then `lab create`
fails when one of the ports is not free. `lab show` prints the offset and
every port, and `port_offset` and `nodes[].ports` hold them in
`lab show --json` and `lab list --json`.

Creates that run at the same time in one forklab home take their ports one
after the other just before each publishes its lab: one that finds its
block taken by then moves to the next free block, and one given
`--port-offset` fails.

A lab created by a forklab without port offsets keeps the ports it has.
Two labs under two forklab homes (`FORKLAB_HOME`) do not see each other's
records: only the check for a listening port keeps them apart, so create the
second one while the first runs, or pass `--port-offset`.

For tab completion and the `fl`, `flab`, and `flogs` helpers, see
[shell integration](shell.md).

## Commands

| Command | What it does |
|---------|--------------|
| `completion <bash\|zsh\|fish\|powershell>` | Print a completion script |
| `shell init <bash\|zsh\|fish>` | Print completions and shell helpers |
| `profile create <name>` | Create a user profile from flags, optionally cloning one with `--from` |
| `profile import <chain>` | Create a user profile from a cosmos/chain-registry entry, and report the source of every field |
| `profile edit <name>` | Change profile fields; editing a built-in saves a user copy |
| `profile validate <file\|name>` | Validate a profile file or a stored profile |
| `profile list` | List user and built-in profiles |
| `profile show <name>` | Print a profile as YAML |
| `profile delete <name>` | Delete a user profile |
| `binary fetch <version> --profile <p>` | Download or build a binary into the cache |
| `binary build <version> --profile <p>` | Rebuild a `git` or `src` binary |
| `binary list` | List cached binaries |
| `lab create <name> --profile <p> --version <v>` | Create a fresh lab, or use `--fork` and choose the [fork method](fork-mode.md). `--fork-method rehearsal` accepts `--fork-height`, `--fork-rpc`, `--start-time`, and `--clock-rate`. `--cosmovisor` runs nodes under cosmovisor, `--runtime docker` runs them in containers, and `--port-offset` chooses their ports |
| `lab list` | List labs with their state and the RPC port of node 0 |
| `lab show <name>` | Show nodes, the port offset and ports, and keys (`--show-mnemonics` for mnemonics) |
| `lab up <name>` | Start the supervisor and nodes and wait for blocks, also while other labs run |
| `lab down <name>` | Stop the nodes and the supervisor; fails with `nodes [...] still run after the lab was taken down` when a node process could not be ended |
| `lab pause <name> --height <H>` | Freeze at committed application height H while keeping query RPC available |
| `lab resume <name>` | Restore normal node arguments and verify commits resume |
| `lab reset <name>` | Wipe chain data and replay from genesis (`--force` stops the lab first) |
| `lab delete <name>` | Delete a stopped lab (`--force` stops the lab first) |
| `lab checkpoint save <lab> <name>` | Copy a stopped lab's chain state, binaries, and upgrade state into a named checkpoint (`--force` stops the lab first and replaces a checkpoint of that name) |
| `lab checkpoint restore <lab> <name>` | Put a stopped lab back in the state a checkpoint holds (`--force` stops the lab first) |
| `lab checkpoint list <lab>` | List a lab's checkpoints with their height, versions, pending upgrade, and size |
| `lab checkpoint delete <lab> <name>` | Delete a checkpoint |
| `node list` | Show each node's state, pid or container, uptime, and binary; a pid marked `(cosmovisor)` is cosmovisor running the binary |
| `node start <i\|all>` | Start a node or all nodes |
| `node stop <i\|all>` | Stop with SIGTERM |
| `node kill <i\|all>` | Kill with SIGKILL to simulate a crash |
| `node restart <i\|all>` | Restart, optionally on another binary with `--binary` |
| `node logs <i>` | Print a node's log, `-f` to follow |
| `status` | Node heights, the validator set, and any pending upgrade (`-w` to watch) |
| `consensus` | Height, round, step, proposer, and each validator's votes (`-w` to watch) |
| `account list` | Lab keys, addresses, and balances |
| `account send <from> <to> <amount>` | Send tokens and wait for the block |
| `gov submit [file.json]` | Submit a proposal from a file or `--template text\|upgrade\|params` (`--output` saves the template without submitting), `--auto-vote` to vote yes |
| `gov vote <id> <option>` | Vote `yes`, `no`, `abstain`, or `veto` (`no_with_veto`) from lab keys |
| `gov list` | List proposals |
| `gov show <id>` | Show a proposal and its tally |
| `gov draft <id>` | Clone a live proposal into an editable submission document on stdout |
| `gov export <id> <file.json>` | Save a proposal record and tally to a JSON file (`--force` to overwrite) |
| `gov write <file.json> --document '<json>'` | Validate and save a proposal submission document offline (`--force` to overwrite) |
| `upgrade schedule <version>` | Schedule an upgrade at `--height` or `--in` blocks and swap binaries at the halt, or let cosmovisor swap them in a cosmovisor lab |
| `upgrade cancel` | Cancel the scheduled upgrade through governance |
| `upgrade recover` | Switch to previous binaries and skip the failed height with `--previous`, or retry with `--version` |
| `upgrade status` | Show the plan and each node's version and swap state |
| `exec -- <bin args>` | Run the chain binary with the lab's home, node, chain id, and keyring |
| `runbook validate <file.yaml>` | Validate a YAML recipe without contacting a chain |
| `runbook show <file.yaml>` | Print a validated recipe as YAML or JSON |
| `runbook write <file.yaml> --document '<json>'` | Validate and save a recipe as YAML, with `--force` to overwrite |
| `runbook run <file.yaml>` | Execute steps in order, including upgrades, proposals, and node control, and save a report, including on execution failure |
| `store <module> <hex-key>` | Inspect raw store bytes, with optional `--height` or `--prefix` |
| `tui` | Open the terminal UI, the same as `forklab` with no command |
| `skill` | Print the bundled agent skill |
| `version` | Print the forklab version |

Run `forklab <command> --help` for every flag. [Upgrades](upgrades.md) and
[Fork mode](fork-mode.md) cover `upgrade`, `lab create --cosmovisor`, and
`lab create --fork` in depth, and [Docker runtime](docker.md) covers
`lab create --runtime docker`.
[Runbooks](runbooks.md) covers YAML recipes, templates, upgrade, gov, and
node steps, exact-height pause, manual resume, raw store inspection, and a
rehearsal in CI.

## Scripts and agents

forklab is built for scripts and agents as well as people:

- Data commands accept `--json` and then print one envelope on stdout,
  `{"ok":true,"data":{...}}` or
  `{"ok":false,"error":{"code":"usage","message":"..."}}`. Execution failures
  of `exec --json` and `runbook run --json` instead return
  `{"ok":false,"data":{...}}` with the command or runbook report.
- Streaming commands (`status -w`, `consensus -w`, `node logs`) print one
  JSON object per line with `--json`.
- Commands never prompt. Missing input is an error that names the flag.
- Ordinary exit codes are `0` ok, `1` error, `2` usage, and `3` lab not
  running. `exec` returns the chain binary's exit status verbatim.
- Progress and warnings go to stderr.

> [!IMPORTANT]
> Help (`forklab help`, `--help`) always prints text. `forklab` with no
> command opens the TUI, so `forklab --json` alone is a usage error.
> `completion` and `shell init` print shell code and reject `--json` with a
> usage error envelope.

## Action log

Every `forklab` command, with or without `--json`, appends one JSON line to
`~/.forklab/logs/<lab>/<YYYY-MM-DD>/<HH>.jsonl`. The day and hour are the
local time when the command started. `<lab>` is the lab the command resolved
from its positional name, `--lab`, or the [default lab](#choosing-the-lab).
Commands with no lab write to `~/.forklab/logs/_global/`. These include
`profile`, `binary`, `version`, `skill`, `tui` (or bare `forklab`), `lab list`,
`gov write`, offline `runbook` commands (`validate`, `show`, `write`), and any
command that fails before it resolves its lab: an unknown command or flag, a
missing required flag, or a lab that was not found. An error after that point, such as a bad node
index, logs under the lab. A `lab create <name>` that passes the flag checks
logs under `<name>`, also when the creation fails.

forklab writes the record once, when the command ends:

```json
{"ts":"2026-11-27T14:03:12+01:00","cmd":"lab up","argv":["lab","up","demo","--json"],"exit":0,"ms":8412}
```

| Field | Meaning |
|-------|---------|
| `ts` | Command start, RFC 3339 with the local offset |
| `cmd` | Command path, empty for bare `forklab` or an unknown command |
| `argv` | Arguments as typed |
| `exit` | Exit code |
| `ms` | Duration in milliseconds |

forklab handles SIGINT and SIGTERM, so a canceled command is logged. A
process that another signal ends leaves no record. Examples are `kill -9`
and a streaming command whose reader closes the pipe, such as
`forklab status -w --json | head -n 1`.

Help, `completion`, `shell init`, shell tab-completion requests, and the
internal supervisor process are not logged. Set `FORKLAB_ACTION_LOG=off` to
turn the log off. The [TUI](tui.md) sets it for the commands it runs, so
opening the TUI writes one record and its actions write none.

The log does not store command output on stdout or stderr.

> [!WARNING]
> `argv` is stored as typed. A secret passed as an argument, for example
> through `exec -- ...`, stays in the log. Log directories have mode 0700
> and log files 0600.

The logs live outside `labs/<lab>/`, so `lab delete` and `lab reset` keep
them. forklab never rotates or removes them. Delete the files by hand. When a
log write fails, forklab prints a warning on stderr and the command result
does not change.

To list one day of a lab's commands with their exit codes:

```sh
cat ~/.forklab/logs/demo/2026-11-27/*.jsonl |
  jq -r '[.ts, .exit, (.argv | join(" "))] | @tsv'
```

## Files

| Path | Contents |
|------|----------|
| `~/.config/forklab/profiles/` | User profiles |
| `~/.forklab/bin/` | Binary cache |
| `~/.forklab/snapshots/` | Snapshot downloads and exports |
| `~/.forklab/labs/<lab>/` | Lab config, keyring and mnemonics, node homes and logs, checkpoints |
| `~/.forklab/logs/<lab>/<day>/<hour>.jsonl` | [Action log](#action-log), one JSON line per command |

Set `FORKLAB_HOME` to move `~/.forklab`. [Profiles](profiles.md#where-profiles-live)
lists the other places user profiles can live.
