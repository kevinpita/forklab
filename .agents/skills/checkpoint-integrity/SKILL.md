---
name: checkpoint-integrity
description: Check the refusal of damaged chain state when changing the checkpoint manifest, save, staging checks, or restore swap.
---

# Checkpoint integrity

A restore must reject changed checkpoint data with `ErrCheckpointDamaged` before it changes the lab ([restore contract](../../../docs/upgrades.md#checkpoints)). Otherwise a rehearsal can start from bytes the lab never saved.

From the repository root, in the development shell, run:

```sh
GOTOOLCHAIN=go1.27.3 go test -tags=formal -count=1 -run '^TestCheckpointChainStateIntegrity$' ./internal/lab
```

This is bounded exhaustive execution of the real Go save and restore, not a simulation of the filesystem or a proof for all checkpoints. Each case saves `A` and `B` in the two nodes' `data/application.db/000001.log`, advances the stopped lab's fixture state, then restores from a checkpoint in which each file contains any string of length 0 through 2 over `{A,B}`. Empty means an empty file, not a missing file. Of the 49 pairs, the intact pair must restore the saved tree. Each other pair must return the damage error and leave the pre-restore lab tree unchanged. The oracle compares file paths, bytes and link targets, apart from checkpoints and lock files. It does not check modes, empty directories, database semantics, concurrent writes, crashes, or a modified manifest. No chain process runs.

## Read a failure

Read the subtest name as the two checkpoint files, in node order. Compare the reported error and live bytes with the saved pair. If restore accepted a changed pair, check which manifest field could distinguish the saved and staged bytes. If a correct refusal changed the lab, inspect the first live write relative to `checkStaged`. A fixture, toolchain, or filesystem setup error is not a counterexample. Report it separately.

All 49 cases must pass. `chainStateDigest` covers paths, file bytes, and link targets across the copied node homes. `stateDigests` separately checks the top-level state files. Neither check authenticates the manifest.

## Coverage and maintenance

Last synchronized product commit: `ba5d88f45ec3bc1bc4d960e05e94da1bad139c42`.

- `internal/lab/checkpoint.go`: `SaveCheckpoint` records `chainStateDigest` from the copied node homes. `RestoreCheckpoint` refuses manifests without this digest. `checkStaged` recomputes it before `swapHome` and `moveState` replace live files.
- `internal/lab/checkpoint_integrity_test.go`: bounded input space and oracle. `internal/lab/checkpoint_test.go`: `checkpointLab`, `runLab`, `labTree`, and the tree helpers define the two-node fixture and observations.

Compare those paths and `docs/upgrades.md` against the recorded baseline, including uncommitted changes. If the contract changes intentionally, update the oracle and bounds to match it. Otherwise retain the oracle. In a scratch copy, remove the `digest != cp.ChainStateSHA256` rejection in `checkStaged` while keeping the byte-count check. The 11 damaged pairs with unchanged combined length must fail. Drop the scratch change and rerun all 49. Advance the sync commit only after checking the mapping and results at the new commit. Use `/maintain-formal-verification-skill` after a change that skipped this check.
