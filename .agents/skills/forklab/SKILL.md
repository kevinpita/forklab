---
name: forklab
description: "Use for any localnet or local chain work on Cosmos SDK chains: start a lab from a fresh genesis or a fork snapshot, with a release binary or one built from a local checkout, test an upgrade path, submit governance proposals, rehearse or recover upgrades, and run state-verification recipes."
---

# Operate forklab

1. When checkout or release documentation is available, read
   [the agent guide](../../../docs/agents.md), relative to this skill's
   directory. Otherwise, use the workflow below and command `--help`.
2. Identify the executable with `command -v forklab`, or use the checkout's
   `bin/forklab` after building it as described in the development guide.
   Run its `version` and command help. Finish this step with a known
   executable and the exact flags for the requested operation.
3. Identify the requested lab with `lab list --json` and `lab show <lab>
   --json`. Establish the user's intended lab before changing state if the
   target is ambiguous. Use an explicit positional lab or `--lab` on each
   lab operation. When several labs run, a command that needs a lab cannot
   pick one for you. Read the lab's ports from `nodes[].ports`.
   For lab creation, establish the destination name and profile.
   Before creating a fork, ask one short question covering the choices the
   test still leaves open: "Is the snapshot height fine, or do you need a
   particular source block? Does the first local block need a specific UTC
   time? Use a faster chain clock, or keep real time?" Skip choices the user
   already made. Accept "no preference" without asking again.
   For an [XRPL EVM rehearsal](../../../docs/fork-mode.md#xrpl-evm-testnet-rehearsal),
   recommend the snapshot height, the default first block time, and 8x for
   local development. Recommend 1x when comparing on-chain time with a
   relayer, a wallet deadline, or another real clock. A faster chain clock
   shortens on-chain waits, not the time to execute a block. If the requested
   method cannot supply a required setting, say so before creating the lab.
   When the chain has no profile, `profile import <chain> --json` writes one
   from the cosmos/chain-registry entry. Read `todo`, `upgrade_names`, and
   each `guess` source in its result before `lab create`.
4. Read the guide's linked topic for the task when available. Inspect current
   state and choose the operation that matches the request, including whether a
   proposal needs a draft, an export, or submission. For recovery, read
   persisted upgrade state even when RPC is unavailable. To return a lab to
   an earlier state, use `lab checkpoint restore` with a checkpoint that
   `lab checkpoint save` made; `upgrade recover` does not go back. Before an
   upgrade or a binary change, read `cosmovisor` and `runtime` in `lab show <lab>
   --json`: with `cosmovisor` set, cosmovisor switches the binaries and
   forklab only delivers them; with `runtime` `docker`, each node is a
   container and has no pid. With `fork.method` `in-place`, node0 holds
   nearly all the voting power and `lab reset` is not available.
   Finish with the target, operation, and relevant current state established.
5. Execute the requested work using `--json` where supported. Parse the
   output as specified below, and inspect the process exit status. On a fork
   warning or an unexpected kill, check stderr and `exit_hint` in `node list
   --json` for memory pressure (`GOMEMLIMIT` and fork memory guidance live in
   the fork mode doc). For
   runbooks, validate first and retain the execution report. For an
   unattended upgrade rehearsal, write one runbook with `upgrade`, `gov`,
   and `node` steps and assertions around them instead of chaining commands.
   Consult command help when an error identifies missing or invalid input.
6. Verify the requested result against lab or chain state. Check `status`
   for heights, `gov show` for proposal status and tally, or `upgrade status`
   for upgrade state. Check fresh blocks after restart or recovery. Report
   the target lab, observed outcome, useful artifact paths, and any pause or
   upgrade that remains pending.

## Output contract

Ordinary `--json` commands return one envelope with `ok` and `data` on
success, or `ok` and `error` on failure. `status -w`, `consensus -w`, and
`node logs` emit NDJSON records without envelopes; setup errors can use an
envelope. Failed `exec` and `runbook run` execution can return `ok: false`
with report `data` instead of `error`. Read the exit status as well as `ok`.
Help is text; `completion` and `shell init` reject `--json`.
