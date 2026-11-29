# Runbooks

A runbook is a versioned YAML recipe for transactions, queries, assertions,
upgrades, governance, and chain and node control. Steps run in file order
against the lab selected by `--lab` (or the [default lab](cli.md#choosing-the-lab)
when omitted). Only one runbook can run against a given lab at a time (guarded
by `runbook.lock`). The engine stops at the first failed
step.

The [bank transfer example](../examples/runbooks/bank-transfer.yaml) uses
funded `test0` and `test1` lab keys and the profile's fee denom. Module
commands, response fields, and transaction codes depend on the chain.
Amounts are strings in native token units, without decimal conversion.
The [upgrade rehearsal example](../examples/runbooks/upgrade-rehearsal.yaml)
runs pre-checks, an upgrade, and post-checks as one recipe.

## Commands

| Command | Behavior |
|---------|----------|
| `runbook validate <file.yaml>` | Checks YAML fields, step structure, IDs, durations, literal store, upgrade, gov, and node fields, and jq syntax without contacting a chain |
| `runbook show <file.yaml>` | Prints the validated document as YAML, or as JSON with `--json` |
| `runbook write <file.yaml> --document '<json>'` | Validates a JSON document and saves YAML, with `--force` required to replace a file |
| `runbook run <file.yaml> --lab <name>` | Executes the recipe and saves a JSON report |
| `lab pause <name> --height <H>` | Freezes committed application state at height H and keeps query RPC available |
| `lab resume <name>` | Restores the original node arguments and verifies that commits resume |
| `store <module> <hex-key> --lab <name>` | Reads raw KV store bytes through ABCI |

For example, these commands validate and execute the bank transfer recipe:

```sh
forklab runbook validate examples/runbooks/bank-transfer.yaml
forklab runbook run examples/runbooks/bank-transfer.yaml --lab demo --report ./report.json
```

Validation does not resolve templates or check whether a chain supports the
module commands. `runbook write` requires the destination directory to exist.
The [TUI builder](tui.md#create-a-runbook) creates and edits the same YAML.

## Document and step fields

The document has `version: 1`, an optional `name`, an optional `vars` map,
and a nonempty `steps` list. Unknown fields and multiple YAML documents are
errors. Each step has exactly one action.

| Field | Meaning |
|-------|---------|
| `id` | Optional unique name for the output. Starts with a letter or underscore, followed by letters, numbers, or underscores |
| `at_height` | Minimum committed application height before the action starts |
| `timeout` | Positive duration such as `30s` or `2m`, covering the height wait and the action |
| `tx` | Signing key in `from`, command argv in `args`, and optional `expect_code` |
| `query` | Chain query argv, with JSON output stored as the step result |
| `assert` | jq expression over the execution context, required to produce exactly one `true` |
| `wait_height` | Positive committed application height to wait for |
| `pause` | Positive committed application height to freeze |
| `hold: true` | Waits until another command resumes the lab |
| `resume: true` | Removes the pause and waits for new commits |
| `store` | Raw KV lookup with `name`, `key_hex`, optional `height`, and optional `prefix` |
| `script` | Local executable and arguments as an argv list |
| `upgrade` | Upgrade to the profile version in `version`, at `height` or `in` blocks, with the options of `upgrade schedule` |
| `gov` | `submit` a proposal from a `file` or a `template`, or `vote` on a `proposal` |
| `node` | `action` `stop`, `start`, `kill`, or `restart` on `target`, a node index or `all` |

Ordinary steps default to one minute. `runbook run --step-timeout` changes
that default, and a step's `timeout` overrides it. A `hold` without an
explicit YAML `timeout` waits indefinitely until manual resume or cancellation.
An `upgrade` step without a `timeout` defaults to ten minutes, or to
`--step-timeout` when that is longer.

`at_height: H` waits for at least H before starting a step. It does not
guarantee transaction inclusion in block H. Waiting for an already reached
height returns immediately. A lab paused below the requested height returns
an error instead of waiting for blocks that cannot arrive.

### Transactions and assertions

`tx.args` starts with the module and message, such as `bank send`.
`query` starts with the module query, such as `bank balances`.
forklab supplies the chain binary, home, RPC address, and JSON output flags.
For transactions, it also supplies the signing key, chain ID, keyring, gas,
and gas prices from the lab. Explicit `--gas`, `--gas-adjustment`, and
`--gas-prices` override those defaults; `--fees` replaces default gas prices.
For an expected execution failure, supply a fixed `--gas` so gas simulation
does not reject the transaction before broadcast.

An accepted transaction waits for its committed result before the next step.
The output contains `hash`, `height`, and `code`, with `codespace` and `log`
when present. `expect_code` defaults to `0`. An expected nonzero code can
match a CheckTx rejection or a committed execution failure. A CheckTx
rejection has no committed height. Signing and transport errors still fail
the step.

Assertions see the whole context, including named step outputs. For example,
`assert: '.steps.send.code == 0'` checks a transaction result. False, empty,
multiple, or nonboolean results fail. jq runs inside forklab and does not
require a separate `jq` executable.

## Template context

Go templates render transaction signing keys and command arguments, query
arguments, script arguments, store names, and store keys. In `upgrade`,
`gov`, and `node` steps they render every string field except `template`
and `action`. Missing template values fail the step. Numeric height fields,
booleans, and assertions are not templates.

| Value | Example |
|-------|---------|
| Recipe variables | `{{ .vars.amount }}` |
| Lab account address | `{{ .accounts.val0.address }}` |
| Chain ID | `{{ .chain_id }}` |
| Profile denoms | `{{ .fee_denom }}` and `{{ .bond_denom }}` |
| Earlier named output | `{{ .steps.send.hash }}` |

An account is available only if that key exists in the lab. Forked labs do
not have validator operator keys. `test0` and `test1` are suitable for the
bank example. In assertions, the same values use jq syntax, such as
`.steps.send.code` or `.accounts.test0.address`.

## Exact-height inspection

The [pause and inspect example](../examples/runbooks/pause-inspect.yaml)
pauses at H, reads state, and holds for manual debugging. Its H is `20`, so
the example applies only while no node has committed beyond that height.

The pause strategy supports stock Cosmos SDK 0.50 and 0.53 binaries that
expose `--halt-height`. forklab restarts the nodes with a halt at H+1,
before block execution, and verifies that every node's committed application
height is H. CometBFT's block store may already contain block H+1. That
block store height does not mean the application committed H+1.

An unsupported SDK or missing halt capability returns a clear error.
Ordinary transaction and query steps remain usable without pause support.
Pause also rejects a pending upgrade, existing halt arguments, an existing
pause, or a target that a node has already passed. It does not rewind state.

Queries and raw store reads remain available while paused. Transactions
require resume. A pause remains after a recipe ends, fails, or is cancelled.
An interrupted pause retains recovery state once armed. `lab resume` restores
the original node arguments and checks that block production resumes.

`hold: true` lets another terminal or the TUI issue `lab resume`. The recipe
then continues. Without a retained pause, `hold` returns immediately.
`lab pause` and `lab resume` each default to a two-minute command timeout.

## Raw stores and optional scripts

`store` returns `height`, `key_hex`, `value_hex`, and `value_base64`.
Keys are nonempty hexadecimal bytes. Store names and key layouts depend on
the chain. Values remain bytes without chain-specific protobuf decoding.
`height: 0`, or an omitted height, reads the latest committed state.
Historical reads depend on pruning. `prefix: true`, or CLI `--prefix`,
requires the chain's ABCI subspace query support.

Scripts are optional local checks. The
[script context example](../examples/runbooks/script-context.yaml) requires
Python 3 and reads the execution context as JSON on stdin. A script runs in
the recipe's directory, so `script: ["python3", "./check.py"]` refers to a
file beside the YAML. argv lists have no implicit shell parsing.

The script inherits the environment and receives `FORKLAB_LAB_DIR`,
`FORKLAB_CHAIN_ID`, and `FORKLAB_BINARY`. Its output contains `stdout`,
`stderr`, and `exit_code`. If stdout is valid JSON, `json` contains the
decoded value. A nonzero exit fails the step and preserves its captured
output in the report.

## Upgrades, governance, and node control

These steps run the same code as the `upgrade schedule`, `gov submit`,
`gov vote`, and `node` commands. The output of `upgrade`, `gov` `submit`,
and `node` is the `data` those commands print with `--json`.
[Upgrades](upgrades.md) describes the rules, such as the smallest plan
height that works.

```yaml
- id: upgrade
  upgrade:
    version: "{{ .vars.target }}"
    in: 45
- assert: '.steps.upgrade.upgraded and all(.steps.upgrade.nodes[]; .version == "11.2.0")'
- id: proposal
  gov:
    submit:
      template: text
      title: after the upgrade
- gov:
    vote:
      proposal: "{{ .steps.proposal.proposal_id }}"
      option: "yes"
      from: [val0, val1]
- node:
    action: restart
    target: "1"
```

| `upgrade` field | Meaning |
|-----------------|---------|
| `version` | Profile version to upgrade to (required) |
| `height` or `in` | Plan height, or blocks from the current height. Exactly one |
| `name` | Plan name. The default is the profile's `upgrade_name` for the version |
| `expedited` | Submit an expedited proposal |
| `no_auto_swap` | Leave the halted nodes for `node` steps with `action: restart` and `binary` |
| `no_wait` | Continue once the proposal passed and the plan is registered |

An `upgrade` step submits the proposal, votes it through, and waits until
every node runs the new binary and the chain is three blocks past the plan
height. Later steps use the new binary, including `FORKLAB_BINARY` in
scripts. The output has `plan` (`name`, `height`, `version`, `binary`),
`proposal_id`, `votes`, `upgraded`, the chain `height` after the upgrade,
and `nodes` with each node's `name`, `version`, `binary`, and `state`.
With `no_auto_swap` or `no_wait` the step returns before the halt, and
`upgraded` is `false`. The default time limit is ten minutes. It must cover
a download or build of the binary when the binary is not cached, so in CI
fetch it first with `binary fetch`.

| `gov` field | Meaning |
|-------------|---------|
| `submit.file` | Submission document, as for `gov submit <file.json>`. A relative path starts at the recipe's directory |
| `submit.template` | `text`, `upgrade`, or `params`, instead of `file` |
| `submit.title`, `summary`, `metadata`, `deposit`, `expedited` | Proposal fields of a template, with the defaults of `gov submit` |
| `submit.name`, `height`, `info` | Plan of the `upgrade` template. `name` and `height` are required |
| `submit.module`, `set`, `msg_type` | Module and `key=value` list of the `params` template. `module` and `set` are required |
| `submit.auto_vote` | Vote yes from every lab key that can pass the proposal |
| `vote.proposal` | Proposal ID, usually `"{{ .steps.<id>.proposal_id }}"` |
| `vote.option` | `yes`, `no`, `abstain`, `veto`, or `no_with_veto` |
| `vote.from` | Lab keys that vote. The default is `gov` |

A `gov` step has exactly one of `submit` and `vote`. The `submit` output has
`proposal_id`, `tx`, `votes`, and `warnings`. The `vote` output has
`proposal_id` and `votes`. Neither waits for the voting period to end, so
a passed proposal is something a later `query` and `assert` check. A
`submit` with the `upgrade` template only submits a proposal. forklab swaps
binaries only for a plan that an `upgrade` step or `upgrade schedule`
registered.

| `node` field | Meaning |
|--------------|---------|
| `action` | `stop` (SIGTERM), `start`, `kill` (SIGKILL), or `restart` |
| `target` | Node index as a string, such as `"1"`, or `all` |
| `binary` | With `restart`: the profile version, or a path with a slash, to run from now on |
| `version` | With `restart`: the profile version of a `binary` path |

The `node` output is the list of nodes with their `state`, `binary`, and
`pid` (or `container` on the docker runtime), as `node list --json` prints it. `stop` and
`restart` wait up to 30 seconds for a node to exit. `start` and `restart`
return once the process runs, not once it produces blocks, and a lab with a
pause refuses them. While another node is up, later steps use that node.

## Reports

The default report path is `<lab directory>/runbooks/<timestamp>.json`.
`--report <path>` selects a different file. forklab checks that the directory
is writable before executing steps and saves the report even when execution
fails. Validation or lab setup errors occur before execution and produce no
execution report.

Each report records the recipe name and each attempted step's index, ID,
action, duration, output, and error. A failure also sets the report's `error`.
A failed `upgrade`, `gov`, or `node` step keeps what happened before the
error as its output, such as the registered plan, the proposal ID, the
votes, and the state of each node.
With `--json`, an execution failure returns `ok: false` with the report in
`data` and exits with code `1`. Progress and the report path go to stderr.

## Run a rehearsal in CI

A recipe with an `upgrade` step holds a whole rehearsal, so a CI job only
creates a lab, runs the recipe, and keeps the report. `runbook run` exits
with code `1` when a step fails, and the report names the step.

This GitHub Actions workflow is an example for a chain repository. It
builds the release candidate, starts a two-validator lab on the released
version, and runs a copy of the
[upgrade rehearsal example](../examples/runbooks/upgrade-rehearsal.yaml)
that the repository keeps in `rehearsal/upgrade.yaml`:

```yaml
name: upgrade-rehearsal
on:
  workflow_dispatch:
  pull_request:
    paths: ["app/upgrades/**", "rehearsal/**"]
jobs:
  rehearsal:
    runs-on: ubuntu-latest
    timeout-minutes: 30
    env:
      FROM_VERSION: "11.1.1"
      # The same value as vars.target in rehearsal/upgrade.yaml.
      TO_VERSION: "11.2.0"
    steps:
      - uses: actions/checkout@v7
      - uses: actions/setup-go@v7
        with:
          go-version: 1.27.x
      - name: Install forklab
        run: go install github.com/kevinpita/forklab/cmd/forklab@latest
      - name: Build the release candidate
        run: make build
      - name: Point the profile at the candidate
        run: |
          forklab profile edit xrplevm --binary "$TO_VERSION=path:$PWD/bin/exrpd"
          forklab binary fetch "$FROM_VERSION" --profile xrplevm
          forklab binary fetch "$TO_VERSION" --profile xrplevm
      - name: Start the lab on the released version
        run: |
          forklab lab create rehearsal --profile xrplevm --version "$FROM_VERSION" --validators 2 --chain-id xrplevm_1449999-1
          forklab lab up rehearsal
      - name: Run the rehearsal
        run: |
          forklab runbook validate rehearsal/upgrade.yaml
          forklab runbook run rehearsal/upgrade.yaml --lab rehearsal --report report.json
      - name: Save the upgrade state and the node logs
        if: always()
        run: |
          forklab upgrade status --lab rehearsal --json > upgrade-status.json || true
          forklab node logs 0 --lab rehearsal --tail 500 > node0.log || true
          forklab node logs 1 --lab rehearsal --tail 500 > node1.log || true
          forklab lab down rehearsal || true
      - uses: actions/upload-artifact@v7
        if: always()
        with:
          name: upgrade-rehearsal
          path: |
            report.json
            upgrade-status.json
            node*.log
```

Adapt the build command, the binary path, the profile, and the versions.
forklab runs `<binary> version` on a binary it resolves, so the candidate
must report the version in `TO_VERSION`. The `--chain-id` is the one a fresh
XRPL EVM lab needs for this upgrade (see [upgrades](upgrades.md)). To
rehearse on mainnet state, create the lab with `--fork` as
[fork mode](fork-mode.md) describes. The recipe stays the same, except that
a forked lab has no validator operator keys.
