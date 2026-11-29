# Governance and accounts

Governance and accounts let a user inspect funded lab keys, transfer tokens between accounts, save or clone editable proposal submission documents without touching the chain, submit proposals, vote, and verify on-chain tallies and status.

## Sub-features

- `account-balances-send` lists lab keys with balances and broadcasts a bank transfer.
- `gov-file-drafts` saves a template or validated submission document locally without submitting on chain.
- `gov-submit-vote` submits a governance proposal, casts votes, and confirms passage after the voting period.
- `gov-export-clone` exports a proposal record with tally and clones a live proposal into an editable draft.
- `gov-tui` views balances and proposals in the TUI `Accounts` and `Proposals` panels.

## How to get to it (user POV)

- Run `forklab account list`, `account send`, `gov submit`, `gov vote`, `gov list`, `gov show`, `gov draft`, `gov export`, and `gov write` in a terminal.
- In the TUI, press `5` for `Accounts` (`s` send) and `3` for `Proposals` (`n` new proposal, `v` vote, `s` export record, `C` clone into JSON editor, `E` reopen draft, `S` submit saved file).

## Driving it with verify-forklab

Preconditions:

- Baseline seeded 2-validator lab `demo` is running and `verify-forklab doctor --run <run-id>` returns `ok: true`.

- **Read initial balances.** Query accounts before mutating. Run `verify-forklab cli --run <run-id> --capture gov-accounts/accounts-before -- account list --lab demo --json`. Exit code is `0`, `ok: true`, and `test0` and `test1` appear with positive balances.
- **Send tokens and verify second view.** Transfer `1000` in the fee denom from `test0` to `test1` and re-read balances. Run `verify-forklab cli --run <run-id> --capture gov-accounts/send -- account send test0 test1 1000 --lab demo --json` and `verify-forklab cli --run <run-id> --capture gov-accounts/accounts-after -- account list --lab demo --json`. `send` returns `ok: true` with `code: 0` and positive `height`; `accounts-after` shows `test1`'s `axrp` balance increased by `1000`.
- **Save proposal template without broadcasting.** Generate a template file and verify no proposal was submitted on chain. Run `verify-forklab cli --run <run-id> --capture gov-accounts/template -- gov submit --template text --title "Draft only" --output /tmp/fl-v-<run-id>/draft.json --lab demo --json` and `verify-forklab cli --run <run-id> --capture gov-accounts/list-before-submit -- gov list --lab demo --json`. `/tmp/fl-v-<run-id>/draft.json` exists with `"title": "Draft only"`, and `gov list` still returns an empty proposal list `[]`.
- **Verify overwrite guard.** Repeat the `--output` command without `--force`. Run `verify-forklab cli --run <run-id> --capture gov-accounts/template-no-force -- gov submit --template text --title "Overwrite test" --output /tmp/fl-v-<run-id>/draft.json --lab demo --json`. Exit code is non-zero (`ok: false`) and the existing file is unchanged.
- **Submit saved proposal and vote.** Broadcast the saved file with `--auto-vote`, then inspect it with `gov show`. Run `verify-forklab cli --run <run-id> --capture gov-accounts/submit -- gov submit /tmp/fl-v-<run-id>/draft.json --auto-vote --lab demo --json` and `verify-forklab cli --run <run-id> --capture gov-accounts/show-voting -- gov show 1 --lab demo --json`. `submit` returns `proposal_id: 1` and vote transactions with `code: 0`; `gov show 1` reports proposal `1` with title `Draft only`.
- **Export record, clone draft, and save it offline.** Export proposal `1`, clone it into a submission document, and save the clone with `gov write`. Run `verify-forklab cli --run <run-id> --capture gov-accounts/export -- gov export 1 /tmp/fl-v-<run-id>/exported.json --lab demo --json`, `verify-forklab cli --run <run-id> --capture gov-accounts/draft -- gov draft 1 --lab demo --json`, and `verify-forklab cli --run <run-id> --capture gov-accounts/write -- gov write /tmp/fl-v-<run-id>/clone.json --document "$(jq -c .data "$EVIDENCE_DIR/gov-accounts/draft.stdout")" --json`. All exit `0`; `draft` prints the submission document in `data` (title, summary, metadata, deposit, messages, no status or tally) and writes no file; `write` returns `data.path` and `clone.json` holds the same document. Copy `/tmp/fl-v-<run-id>/exported.json` into `$EVIDENCE_DIR/gov-accounts/exported.json`, and confirm `gov list --lab demo --json` still lists only proposal `1`.
- **Verify proposal passes after voting period.** Poll `gov show 1 --lab demo --json` until the 30s voting period finishes (up to 45s), then capture the final state with `verify-forklab cli --run <run-id> --capture gov-accounts/show-passed -- gov show 1 --lab demo --json`. Status is `PASSED`.
- **Verify TUI Proposals and Accounts panels.** Open the TUI and inspect panels `3` and `5`. Run `verify-forklab tui-start --run <run-id>`, `verify-forklab tui-wait --run <run-id> --text "forklab" --timeout 15`, `verify-forklab tui-keys --run <run-id> 3`, `verify-forklab tui-wait --run <run-id> --text "Proposal #1" --timeout 10`, `verify-forklab tui-capture --run <run-id> --out gov-accounts/tui-proposals.txt`, `verify-forklab tui-keys --run <run-id> 5`, `verify-forklab tui-wait --run <run-id> --text "BALANCES" --timeout 10`, `verify-forklab tui-capture --run <run-id> --out gov-accounts/tui-accounts.txt`, and `verify-forklab tui-stop --run <run-id>`. Both captures show `forklab`; the first shows `Proposal #1`, and the second shows the `NAME`, `ADDRESS`, and `BALANCES` columns with the funded lab accounts.
- **Vote explicitly.** Submit a second proposal without `--auto-vote` and vote from two validators. Run `verify-forklab cli --run <run-id> --capture gov-accounts/manual-submit -- gov submit --template text --title "Manual vote" --lab demo --json` and `verify-forklab cli --run <run-id> --capture gov-accounts/manual-vote -- gov vote 2 yes --from val0,val1 --lab demo --json`. `manual-submit` returns `proposal_id: 2` with no `votes`; `manual-vote` returns two entries with `option: "yes"` and `code: 0`.

## Gotchas

- `gov export` writes a proposal record including tally, which is **not** a submission document; `gov draft` produces an editable submission document.
- `gov write` validates and saves a document without contacting the chain, whereas `gov submit --template ... --output ...` still queries the live lab for minimum deposit defaults.
- Built-in profiles use a 30s voting period (20s with `--expedited`). A successful `gov submit --auto-vote` does not prove passage; always re-check `gov show` after voting ends.
- File-writing commands (`--output`, `gov export`, `gov write`) refuse to overwrite an existing path unless `--force` is passed.
- The `Proposals` panel selects the newest proposal, so the `Proposal #1` wait only holds while proposal `1` is the only one. The `[5] Accounts` title is always on screen; wait for `BALANCES` to know the balances loaded.
- `$EVIDENCE_DIR` is not set in your shell: take it from `evidence_dir` in the `launch` or `doctor` output.
