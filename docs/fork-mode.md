# Fork mode

A forked lab takes over mainnet state. forklab downloads and extracts a
snapshot, exports its state with the chain binary, and rewrites the export.
The rewrite gives your local validators about 90% of the voting power,
creates a `gov` account with a delegation so that you can pass proposals, and
funds test accounts.

```sh
forklab lab create xrp-fork --profile xrplevm --version 11.2.0 --validators 2 --fork polkachu
```

## Snapshots

`--fork` takes one of these:

- A snapshot name from the profile's `snapshots` map, such as `polkachu`.
- A Polkachu snapshot page URL, or a direct URL to a `.tar`, `.tar.lz4`,
  `.tar.gz`, or `.tar.zst` archive.
- A local archive file in one of those formats.

`--version` must be a binary version that can run the snapshot's state.

The built-in `polkachu` source resolves the archive link from Polkachu's
XRPL EVM snapshot page each time you create a lab. The cache uses that
dated archive URL, so a new daily snapshot does not reuse yesterday's
export. Polkachu's displayed node version can be stale; choose the binary
version currently running the chain.

The stock XRPL EVM 11.2.0 binary successfully exported Polkachu's snapshot
at height 7925443 and started a two-validator fork. XRPL EVM's export needs
the profile's genesis corrections, including matching ERC20 allowance
contract addresses to their token pairs. Fork mode replaces existing
validators' consensus keys and keeps `gen_txs` empty, avoiding the conflicting
validator updates produced by adding gentxs to an exported staking state.
No SDK changes or custom chain build are needed for this tested restore.

After the rewrite, the profile's `fork_patches` fix what the takeover leaves
inconsistent for that chain. See
[fresh_patches and fork_patches](profiles.md#fresh_patches-and-fork_patches).

## Disk space and the cache

> [!WARNING]
> Snapshots of a real chain are large. The disk must hold the archive, its
> extracted data, and the JSON export at the same time.

forklab caches the download and the export under `~/.forklab/snapshots/`, so
a failed or repeated `lab create` does not download again. It deletes the
extracted data after the export unless you pass `--keep-snapshot-work`.

## Memory

> [!WARNING]
> A fork needs many times the size of its exported genesis in memory, and
> every validator needs it at the same time when the lab first starts.

Three steps use memory in proportion to the state. These factors were
measured with `exrpd` 11.1.1 and `simd` 0.53.8 on synthetic states that
export to between 61 MB and 464 MB. They are multiples of the size of the
exported genesis JSON, which `lab create` leaves in
`~/.forklab/snapshots/work/<snapshot>/exported-<version>.json`.

| Step | Process | Peak memory |
|------|---------|-------------|
| Export | the chain binary's `export` | 11 to 17 times the export |
| Rewrite and validation | forklab, then the chain binary's `genesis validate` | 7 to 10 times the export |
| First start | every node, all at once | 20 to 39 times the export, per node |

- The first start is the largest step. Each node loads the whole genesis and
  keeps the whole state in memory until the first block is committed, and
  that block needs more than two thirds of the voting power. So a lab of N
  validators needs N times the memory of one node: this was measured for one,
  two, and three nodes.
- Account balances cost the most per byte of export (35 to 39 times at the
  first start). Contract code and storage cost 20 to 24 times.
- A later start of the same lab does not replay the genesis. It was measured
  at 16 times the export for one node.

What that means for the largest export that fits, as an estimate from these
factors, with mixed content and two validators: about 330 MB on a machine
with 16 GB of free memory, and about 690 MB with 32 GB. With one validator
the numbers double. Nothing larger than 464 MB was measured, so every number
beyond that is an extrapolation.

After the export, `lab create` compares these estimates with the available
memory and prints a warning when the fork probably does not fit. It does not
refuse, because the estimates can be off by a factor of two. When the
profile can [fork in place](#fork-in-place), the warning says so. A process that
runs out of memory is killed by the kernel: forklab then reports
`killed (SIGKILL), probably out of memory` and names the step. For a node,
`forklab lab up` and `forklab node list` show it, and the JSON status has it
in `exit_hint`.

### Go memory limit

forklab runs the export, the genesis validation, and every node with the Go
runtime's soft memory limit (`GOMEMLIMIT`) set to a share of the available
memory: 80% of it, divided by the number of nodes that start together.
forklab's own rewrite gets the same limit. Available memory is the kernel's
`MemAvailable`, capped by the cgroup v2 limit of the process when there is
one. Other systems than Linux get no limit.

Far below the limit this changes nothing. Near it, the garbage collector
runs more often instead of letting the heap double, which trades time for
memory. In the measurement, two nodes that needed 3.4 GB each without a
limit started in a 6 GB cgroup with 2.6 GB each, 3 seconds slower. The limit
does not make a state fit that is far too large.

A `GOMEMLIMIT` that you set in the environment of `forklab` wins: forklab
then sets none. `GOMEMLIMIT=off` disables the limit. The lab's `app.toml`
and `config.toml` are not changed for this.

## XRPL EVM testnet rehearsal

Use `--fork-method rehearsal` to run the official `exrpd` 11.3.0 with four
local validators of equal voting power. This method takes an XRPL EVM
testnet database snapshot, not a genesis export. It runs host processes and
requires the `forklab-rehearsal` companion beside `forklab`.

```sh
forklab lab create rehearsal --profile xrplevm --version 11.3.0 \
  --fork "$SNAPSHOT" --fork-method rehearsal
```

| Choice | Default | When to change it |
|---|---|---|
| Last source block | Snapshot height | To reproduce a later state, set `--fork-height H --fork-rpc URL`. The archive must serve signed history through H+1. Replay keeps the original transactions and timestamps. |
| First local block time | Two seconds after the last source block | Set `--start-time 2026-11-16T08:35:00Z` to test a deadline. The time must be later than the private handoff at source time plus one second. |
| Local clock rate | `--clock-rate 8` | Use 8x to shorten waits for contract deadlines or voting periods. Use `--clock-rate 1` when comparing elapsed chain time with elapsed real time. Neither setting speeds up transaction execution or external services. |

For a source height H, H+1 is a private handoff, not a testnet block.
The four validators produce their first block at H+2. `lab show --json`
records the last source height and its application hash. Use
`lab pause <lab> --height N` to inspect a later **local** block. This
does not reproduce testnet transactions after H.

The local keys sign consensus votes. They do not control the original
operator accounts or supply funds to a new `gov` account. To repeat a run,
save a stopped-lab checkpoint. Restore it to rewind the four validators
and their clock together. `lab reset` cannot replay this fork from genesis.

## Fork in place

The method above exports the whole state to a genesis file that every node
loads, which needs the [memory](#memory) of a machine far larger than the one
that runs the chain. `--fork-method in-place` avoids the export: the chain's
own binary rewrites the snapshot's databases, and the lab's nodes start from
them as any node of the chain does.

```sh
forklab lab create xrp-fork --profile xrplevm --version 11.2.0 --validators 2 \
  --fork <snapshot> --fork-method in-place --chain-id <the snapshot's chain id>
```

forklab never picks this method itself, because it gives a different lab:

| | Export (default) | In place |
|---|---|---|
| Memory | many times the exported state, per node | what a node of the chain needs |
| Voting power | the lab's validators share about 90% evenly | node0 holds nearly all of it: the lab stops when node0 stops |
| The chain's own validators | stay in the set, offline | are deleted |
| Proposals | pass on the `gov` key's injected delegations | pass on the `gov` key, which operates node0's validator |
| `fork_patches` and the gov settings of the profile | applied | not applied: the chain command sets the gov periods |
| Chain id | the profile's, or `--chain-id` | always the snapshot's: pass it with `--chain-id` |
| `lab reset` | replays the genesis | refused: there is no genesis to replay. Delete the lab and create it again |
| Runtime | host or docker | host only |

What forklab does:

1. It extracts the snapshot into `node0`.
2. It runs the command the profile declares in
   [`in_place`](profiles.md#in_place) on `node0`. The command replaces the
   validator set with one validator that uses `node0`'s key and has the `gov`
   key as its operator, funds the `gov` and test accounts, and runs the node.
3. Once the node has committed blocks, the rewrite is on disk.
4. For more than one validator, the `gov` key submits and passes one
   proposal with the profile's `add_validator` message for every other node.
5. It stops the node and copies `node0`'s `data` directory to the other
   nodes. So the disk must hold the extracted snapshot once per validator.

After that the lab is a lab like any other: `lab up`, `status`, `gov`,
`account`, and `upgrade schedule` work as usual. `lab show` names the method.

For `xrplevm` the command is `exrpd unsafe-start-local-validator`, and
validators are added through x/poa, which gives each of them a voting power
of 1 next to node0's 1000000000. The command sets a 20s voting period.

Measured with `exrpd` 11.1.1 and two validators on two synthetic states,
each restored from a local state-sync snapshot so that, like a real
snapshot, it carries the chain's small genesis:

| State (size of its export) | Method | Peak while creating the lab | Peak of the two nodes at `lab up` |
|---|---|---|---|
| 240,000 accounts and 22,000 contracts (122 MB) | export | 1.4 GB | 6.7 GB |
| | in place | 0.2 GB | 0.25 GB |
| 236,000 contracts (232 MB) | export | 2.9 GB | 8.5 GB |
| | in place | 0.2 GB | 0.25 GB |

In place, memory did not grow with the state between these two sizes.

> [!WARNING]
> This method was tested with `exrpd` 11.1.1 and 11.2.0 on local chains of
> those sizes only, never on the state of a real network. Whether the chain
> command handles that state, how long it takes, and how much memory a node
> then needs are not known.

Known limits:

- A proposal passes only when node0's validator outweighs what the
  snapshot's bonded pool holds, since the tally counts against the pool.
  The command gives the validator a fixed stake. On a proof-of-authority
  chain such as `xrplevm`, where every validator stakes the same small
  amount, it does. On a chain with a large bonded pool, proposals fail for
  lack of quorum, and adding validators fails with them.
- A snapshot whose node was started from a large genesis keeps that genesis
  in its databases, and every node then loads it at each start. On such a
  synthetic snapshot each node used 10 to 16 times the genesis size. Network
  snapshots carry the chain's launch genesis, which is small.
- A profile must declare the command. `simd` 0.53.8 has none.

## Chain id

A forked lab keeps the profile's chain id, which for `xrplevm` is the mainnet
id. Keep it for a faithful rehearsal, because upgrade handlers can branch on
the chain id. Pass `--chain-id` only when you want to change that.
