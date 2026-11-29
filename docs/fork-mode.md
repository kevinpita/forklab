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
refuse, because the estimates can be off by a factor of two. A process that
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

## Chain id

A forked lab keeps the profile's chain id, which for `xrplevm` is the mainnet
id. Keep it for a faithful rehearsal, because upgrade handlers can branch on
the chain id. Pass `--chain-id` only when you want to change that.
