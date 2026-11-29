# Profiles

A profile describes the binary, network, and genesis settings for one chain.
forklab rejects unknown fields. The [XRPL EVM rehearsal](fork-mode.md#xrpl-evm-testnet-rehearsal)
also requires a companion built for that chain's database format.

```sh
forklab profile list
forklab profile show xrplevm
forklab profile create mychain --from simd --chain-id mychain-1
forklab profile import cosmoshub
forklab profile edit mychain --binary "1.0.0=path:/usr/local/bin/simd"
forklab profile validate ./mychain.yaml
```

`profile create` and `profile edit` set every field with a flag. Run
`forklab profile create --help` for the list.

## Where profiles live

User profiles live in `~/.config/forklab/profiles/` (or
`$XDG_CONFIG_HOME/forklab/profiles`, or `$FORKLAB_CONFIG_DIR/profiles`). A
user profile with the name of a built-in profile shadows it, and editing a
built-in profile saves a user copy.

## Built-in profiles

- `simd` is the Cosmos SDK example chain. It builds cosmos-sdk v0.53.8 from
  source (see [Binary sources](#binary-sources)).
- `xrplevm` downloads official `exrpd` releases. Its `polkachu` snapshot
  and default chain ID `xrplevm_1440000-1` are for mainnet. For a testnet
  rehearsal, supply a testnet snapshot. See also [`in_place`](#in_place).

Both set a 30s voting period and a 20s expedited voting period. Run
`forklab profile show <name>` to read one in full.

## Import from the chain registry

`profile import <chain>` reads a chain's entry in
[cosmos/chain-registry](https://github.com/cosmos/chain-registry) and saves a
user profile. `<chain>` is the registry directory, such as `cosmoshub` or
`testnets/osmosistestnet`. A bare name that is not a mainnet directory is
looked up under `testnets`.

```sh
forklab profile import cosmoshub
forklab profile import osmosistestnet --name osmo-test
forklab profile import noble --bond-denom ustake
forklab profile import osmosis --registry ~/code/chain-registry
```

| Flag | Meaning |
|------|---------|
| `--name` | Profile name. The default is the registry directory name. |
| `--registry` | Base URL or local checkout directory. The default is `https://raw.githubusercontent.com/cosmos/chain-registry/master`. |
| `--force` | Replace a user profile of that name, or shadow a built-in one. Without it both are errors. |
| field flags | Every field flag of `profile create`. A flag overrides the registry or fills a field that the registry lacks. |

The import reads `chain.json` and, when the chain has one, `versions.json`:

| Profile field | Registry data |
|---------------|---------------|
| `binary_name`, `chain_id`, `bech32_prefix` | `daemon_name`, `chain_id`, `bech32_prefix` |
| `key_algo` | The first of `key_algos`, with `ethsecp256k1` written as `eth_secp256k1`. `secp256k1` when the list is absent. |
| `bond_denom` | `staking.staking_tokens[0].denom` |
| `fee_denom`, `gas_prices` | The first of `fees.fee_tokens`: its `denom`, and its `average_gas_price`, else `low_gas_price`, else `fixed_min_gas_price` |
| `binaries` | One version per `versions.json` entry and for the `codebase` block. The version is `recommended_version` (or `tag` when empty) without a path and without the leading `v`. |
| `upgrade_name` | `v{version}` or `{version}`, the one that gives more of the `name` values in `versions.json` |
| `snapshots` | Each of `snapshots` that is a page forklab can discover an archive on, under its provider name, such as `polkachu` |
| `block_time`, `gov` | Not in the registry. The import sets `1s`, a 30s voting period, and a 20s expedited voting period. |

A version becomes a `url` binary when the registry has a release binary for
this machine's system and architecture. `{version}` replaces the version in
the URL when the version contains a dot. `{os}`, `{Os}`, and `{arch}` replace the system and the architecture
only when the registry lists at least two of them and the template gives
every URL that the registry lists. Otherwise the URL is literal and the
profile works on this platform only. When the current version has no release
binary for this platform, the import writes a `git` binary from `git_repo` and
the tag, with the build command `make build` and the output
`build/<binary_name>`. These two are guesses. Check them against the
repository before you fetch the binary. Older versions without a release
binary are not imported.

The result, as text and in `--json`, lists:

- `fields`: every field of the saved profile with its `source`. `registry` is
  registry data, `default` is a forklab setting that the registry does not
  describe, `guess` is the build of a `git` binary, and `flag` is a value
  from a flag.
- `upgrade_names`: for each version, the upgrade name in the registry and the
  name that `upgrade_name` gives. Many chains name an upgrade `v31` and
  release it as `31.0.0`, which one template cannot give. When `match` is
  false, pass the registry name to `upgrade schedule --name`.
- `skipped_versions`: the registry versions that were not imported.
- `todo`: what the registry cannot tell. `fresh_patches`, `fork_patches`,
  `export_args`, and `extra_ports` are never in the registry; `snapshots`
  appears when none of the registry's snapshots is a discoverable page, and
  `binaries[<version>]` appears when a `git` build command and output were
  guessed.

> [!IMPORTANT]
> An imported profile is valid, but the registry does not say what a fresh
> genesis of the chain needs. For example, a `cosmoshub` import starts a
> fresh lab of `gaiad` 28.0.0 that makes blocks, and every transaction fails
> until `fresh_patches` set the fee denom and the gas price of the chain's
> `feemarket` module. When the registry lacks a required field, such as the
> staking token of `noble` and `xrplevm`, the import fails and names the flag
> that sets it.

## Fields

| Field | Meaning |
|-------|---------|
| `name` | Profile name |
| `binary_name` | Chain binary, such as `simd` or `exrpd` |
| `chain_id` | Chain id for fresh labs and for forks without `--chain-id` |
| `bech32_prefix` | Account address prefix, such as `cosmos` |
| `key_algo` | Keyring algorithm, such as `secp256k1` or `eth_secp256k1` |
| `bond_denom` | Staking denom for fresh labs |
| `fee_denom` | Fee denom, and the denom of a bare number amount in `account send` |
| `gas_prices` | Gas price for lab transactions, such as `0.025stake` |
| `block_time` | Target block time, such as `1s` |
| `export_args` | Extra arguments for `<bin> export` in fork mode |
| `extra_ports` | Additional config keys that need a port per node, by file |
| `gov` | `voting_period` and `expedited_voting_period` for the lab |
| `upgrade_name` | Upgrade plan name template, such as `v{version}` |
| `binaries` | Binary source per version (see below) |
| `snapshots` | Snapshot name to URL, for `--fork <name>` |
| `patches_file` | Optional YAML file containing fresh and fork corrections |
| `fresh_patches` | gojq expressions applied last to a fresh genesis |
| `fork_patches` | gojq expressions applied last to a forked genesis |
| `in_place` | How the chain's binary forks a snapshot in place (see [in_place](#in_place)) |

Templates can use `{version}`, `{os}` (`linux`), `{Os}` (`Linux`), `{arch}`,
and `{chain_id}`.

Node ports start at the CometBFT and SDK defaults (26656, 26657, 1317, 9090,
9091 for gRPC-web when present, and the `extra_ports` values, plus pprof on
6060) and add 100 per node. A
lab created next to other labs adds one offset to all of them, `extra_ports`
included, so that labs can run at the same time. See
[ports of a lab](cli.md#ports-of-a-lab).

## fresh_patches and fork_patches

A fresh genesis comes from the chain's own `init` and `genesis` commands, so it
lacks chain setup that mainnet has, such as denom metadata or module params.
`fresh_patches` add that setup. A forked genesis already has it from mainnet
state, and `fork_patches` fix export defects or what the takeover rewrite
leaves inconsistent for that chain. forklab applies the patches in order,
after its own rewrite and the gov patch.

Keep a chain's corrections together in a separate YAML file and select it
explicitly in the profile:

```yaml
# mychain.yaml
patches_file: patches/mychain.yaml
```

```yaml
# patches/mychain.yaml
fresh_patches:
  - '.app_state.staking.params.bond_denom = "umy"'
fork_patches:
  - '.app_state.custom.params.example = "corrected-value"'
```

Relative file paths are resolved beside the profile; absolute paths also
work. File filters run first, followed by inline profile filters, so inline
filters can override a shared correction. Missing files, unknown fields,
invalid jq, and multiple YAML documents fail validation before lab creation.
`profile create` and `profile edit` accept `--patches-file`; passing an empty
value removes the reference.
`--no-fork-patches` and `--no-fresh-patches` also clear that mode's file
filters, preserving the other mode's resolved filters inline.

XRPL EVM selects `patches_file: builtin:xrplevm.yaml`, which loads its
bundled corrections from `internal/profile/builtin/patches/xrplevm.yaml`.
That file contains its IBC metadata, ratelimit, and ERC20 corrections.
Those fixes are opt-in for XRPL EVM, not applied to every IBC chain. Profiles
without a patch file or inline filters run with no custom corrections.

Each lab stores the resolved filters in its own profile copy, so moving,
editing, or deleting the original patch file does not change an existing lab.

## in_place

Some chain binaries have a command that turns a node home holding mainnet
state into a local chain with one validator. `in_place` declares it, which
enables [`lab create --fork-method in-place`](fork-mode.md#fork-in-place). A
profile without it gets an error when that method is requested.

```yaml
in_place:
  start: ["unsafe-start-local-validator", "--validator-operator", "{operator}", "--validator-pubkey", "{validator_pubkey}", "--validator-privkey", "{validator_privkey}", "--accounts-to-fund", "{accounts}"]
  add_validator: '{"@type": "/poa.MsgAddValidator", "authority": "{authority}", "validator_address": "{operator_address}", "description": {"moniker": "{moniker}"}, "pubkey": {consensus_pubkey}}'
```

`start` is the command, as arguments of the chain binary. It must rewrite the
state for one local validator and then run the node. forklab adds `--home`,
waits until the node has committed blocks, and stops it with SIGTERM. Besides
the profile variables, the arguments can use:

| Variable | Value |
|----------|-------|
| `{operator}` | Validator operator address of the lab's `gov` key |
| `{validator_pubkey}`, `{validator_privkey}` | Base64 consensus key pair of `node0` |
| `{accounts}` | Addresses of the `gov` and test accounts, separated by commas |

`add_validator` is optional. It is one governance message, as JSON, that
makes one more node a validator. Without it the method only builds labs with
one validator. forklab puts one such message per extra node into a single
proposal, which the `gov` key submits and votes for. Its variables:

| Variable | Value |
|----------|-------|
| `{authority}` | Address of the gov module account |
| `{operator_address}` | Account address of the new validator's operator key, `val1`, `val2`, ... |
| `{moniker}` | The node's name |
| `{consensus_pubkey}` | The node's consensus public key as the JSON object `comet show-validator` prints |

Set the section with `--in-place-arg` (repeat it for each argument) and
`--in-place-add-validator`, and remove it with `--no-in-place`.

## Binary sources

Each entry in `binaries` has exactly one source:

| Source | Behavior |
|--------|----------|
| `url` | Download, unpack the archive if needed, and find `binary_name`. Cached. |
| `path` | Use an existing binary. |
| `git` | Clone the repository at `ref`, run `build` unmodified, and take `out`. Cached. |
| `src` | Build from a local checkout with `build` and take `out`. Rebuild with `forklab binary build`. |

`git` and `src` take an optional `env` map for the build. The built-in `simd`
profile uses it to build cosmos-sdk v0.53.8 with `GOTOOLCHAIN=go1.23.6` and
`CGO_ENABLED=0`:

```yaml
binaries:
  "0.53.8":
    git: https://github.com/cosmos/cosmos-sdk
    ref: v{version}
    build: cd simapp && go build -o build/simd ./simd
    out: simapp/build/simd
    env: { GOTOOLCHAIN: go1.23.6, CGO_ENABLED: "0" }
  dev:
    src: /home/me/code/cosmos-sdk
    build: cd simapp && go build -o build/simd ./simd
    out: simapp/build/simd
```

> [!NOTE]
> `git` and `src` sources need `git` and Go on the machine.

forklab runs `<bin> version` on every resolved binary and fails if the output
differs from the requested version. `binary fetch --no-verify` and
`binary build --no-verify` accept such
a binary. A binary that prints no version is accepted and listed as
`unknown`. forklab records the reported version of a `src` build instead of
checking it. Binaries are cached under `~/.forklab/bin/<profile>/<version>-<sha256>/`.
