# Runbooks and state inspection

Runbooks and state inspection let a user author, validate, and execute YAML recipes of transactions, queries, jq assertions, scripts, and lab actions (upgrades, governance, node control, pause, raw store reads) against a lab, freeze committed state at an exact height with `lab pause`, read raw ABCI KV store bytes, and resume block production.

## Sub-features

- `runbook-validate-write` validates YAML recipes offline and writes validated documents from JSON without mutating chain state.
- `runbook-execute` runs transactions, queries, jq assertions, scripts, and lab action steps (`upgrade`, `gov`, `node`, `pause`, `store`) in order and writes a JSON execution report.
- `exact-height-pause-resume` freezes committed application height at `H` with query RPC available, then resumes commits.
- `raw-store-read` inspects raw hex bytes from a chain KV store module at latest or paused height.
- `runbook-tui-builder` creates, edits, saves, and runs a recipe from the TUI runbook builder (`Ctrl+E`).

## How to get to it (user POV)

- Run `forklab runbook validate`, `runbook show`, `runbook write`, `runbook run`, `lab pause`, `lab resume`, and `store` in a terminal.
- In the TUI, press `Ctrl+E` to open the runbook builder (`a` add step, `e`/`Enter` edit, `d` remove, `v` variable, `s` save, `r` run), `Ctrl+T` run file, `Ctrl+V` validate file, `Ctrl+O` show file, `Ctrl+P` pause, `Ctrl+S` resume, and `Ctrl+B` inspect raw store.

## Driving it with verify-forklab

Preconditions:

- Baseline seeded 2-validator lab `demo` is running and `verify-forklab doctor --run <run-id>` returns `ok: true`.

- **Validate and show example recipe offline.** Validate the repo's bank-transfer runbook and read it back. Run `verify-forklab cli --run <run-id> --capture runbooks/validate -- runbook validate examples/runbooks/bank-transfer.yaml --json` and `verify-forklab cli --run <run-id> --capture runbooks/show -- runbook show examples/runbooks/bank-transfer.yaml --json`. Both exit `0` with `ok: true`; `validate` returns `data.name: "bank-transfer"` and `data.steps: 6`, and `show` returns the document with six entries in `data.steps`.
- **Run recipe and capture report.** Execute `bank-transfer.yaml` against `demo` with an explicit report path in `$EVIDENCE_DIR`. Run `verify-forklab cli --run <run-id> --capture runbooks/run -- runbook run examples/runbooks/bank-transfer.yaml --lab demo --report /tmp/fl-v-ev-<run-id>/runbooks/bank-transfer-report.json --json`. Exit code is `0`, `ok: true`, every step passes, and the JSON report file exists at `/tmp/fl-v-ev-<run-id>/runbooks/bank-transfer-report.json`.
- **Write a recipe from JSON and run it.** Save a one-step recipe with `runbook write`, check the overwrite guard, and run it without `--report`. Run `verify-forklab cli --run <run-id> --capture runbooks/write -- runbook write /tmp/fl-v-<run-id>/check.yaml --document '{"version":1,"name":"check","steps":[{"assert":".chain_id == \"xrplevm_1449999-1\""}]}' --json`, repeat the same command as `runbooks/write-dup`, and run `verify-forklab cli --run <run-id> --capture runbooks/run-default-report -- runbook run /tmp/fl-v-<run-id>/check.yaml --lab demo --json`. `write` returns `data.name: "check"` and `data.steps: 1`; `write-dup` exits `1` with `use --force to overwrite`; the run returns `data.steps[0].output: true` and prints `report: <path>` on stderr with a file under `$FORKLAB_HOME/labs/demo/runbooks/`.
- **Run a script step.** Run `verify-forklab cli --run <run-id> --capture runbooks/run-script -- runbook run examples/runbooks/script-context.yaml --lab demo --json`. Exit code is `0`, and the `check` step output has `exit_code: 0` and `json.chain_id: "xrplevm_1449999-1"`.
- **Pause at exact future height.** Read current height `H_now` from `status --lab demo --json`, pick `H_target = H_now + 6`, and freeze at `H_target`. Run `verify-forklab cli --run <run-id> --capture runbooks/pause -- lab pause demo --height <H_target> --json` and confirm via `verify-forklab cli --run <run-id> --capture runbooks/status-paused -- status --lab demo --json`. Every node reports `committed_height == <H_target>` and `data.pause.height == <H_target>`.
- **Read raw ABCI store while paused.** Query the `bank` supply key for `axrp` (`0061787270`) while paused. Run `verify-forklab cli --run <run-id> --capture runbooks/store -- store bank 0061787270 --lab demo --json`. Exit code is `0`, `ok: true`, `data.height == <H_target>`, and `data.value_hex` is nonempty.
- **Resume and confirm fresh commits.** Restore normal block production and verify height advances. Run `verify-forklab cli --run <run-id> --capture runbooks/resume -- lab resume demo --json` and `verify-forklab cli --run <run-id> --capture runbooks/status-resumed -- status --lab demo --json`. `data.pause` (and `committed_height`) are absent, and `data.height` / `data.nodes[].height` advance past `<H_target>`.
- **Verify TUI Runbook builder.** Open the TUI, press `Ctrl+E`, create a new recipe file `/tmp/fl-v-<run-id>/tui-recipe.yaml`, add an `assert` step `.chain_id == "xrplevm_1449999-1"`, save with `s`, and capture the screen. Run `verify-forklab tui-start --run <run-id>`, `verify-forklab tui-wait --run <run-id> --text "forklab" --timeout 15`, `verify-forklab tui-keys --run <run-id> C-e`, `verify-forklab tui-wait --run <run-id> --text "Create or edit a runbook" --timeout 10`, `verify-forklab tui-text --run <run-id> /tmp/fl-v-<run-id>/tui-recipe.yaml`, `verify-forklab tui-keys --run <run-id> Enter`, `verify-forklab tui-wait --run <run-id> --text "Runbook builder" --timeout 10`, `verify-forklab tui-keys --run <run-id> a Right Right Tab`, `verify-forklab tui-text --run <run-id> chain_check`, `verify-forklab tui-keys --run <run-id> Tab`, `verify-forklab tui-text --run <run-id> '.chain_id == "xrplevm_1449999-1"'`, `verify-forklab tui-keys --run <run-id> Enter s`, `verify-forklab tui-wait --run <run-id> --text "Saved " --timeout 10`, `verify-forklab tui-capture --run <run-id> --out runbooks/tui-builder-saved.txt`, and `verify-forklab tui-stop --run <run-id>`. Copy `/tmp/fl-v-<run-id>/tui-recipe.yaml` into `$EVIDENCE_DIR/runbooks/tui-recipe.yaml` and validate it via `verify-forklab cli --run <run-id> --capture runbooks/validate-tui-recipe -- runbook validate /tmp/fl-v-ev-<run-id>/runbooks/tui-recipe.yaml --json`.
- **Run the upgrade rehearsal recipe (last, or in its own run).** `examples/runbooks/upgrade-rehearsal.yaml` covers the `upgrade`, `node`, and `gov` steps and leaves the lab on `11.2.0`, so it needs a `demo` lab that has not been upgraded and the `11.2.0` binary wired by `launch`. Run `verify-forklab cli --run <run-id> --capture runbooks/run-rehearsal -- runbook run examples/runbooks/upgrade-rehearsal.yaml --lab demo --report /tmp/fl-v-ev-<run-id>/runbooks/rehearsal-report.json --json`. Exit code is `0`, stderr lists 16 steps ending in `ok` (`step 4 upgrade upgrade: ok`, `step 10 restart node: ok`, `step 14 proposal gov: ok`), and the report file exists.

## Gotchas

- `lab pause` compares **committed application height** (`committed_height`); CometBFT's block store may already contain `H+1`, which does not mean the application committed `H+1`.
- Pause cannot rewind past an already committed height, and fails if a pending upgrade or existing pause is active.
- A pause persists after a runbook finishes, fails, or is cancelled. Always run `lab resume` before sending further transactions or running `node start`.
- `runbook run --json` returns `ok: false` with the execution report in `data` (no `error` envelope) when a step fails, while validation errors before execution return the ordinary `error` envelope and write no report.
- `runbook validate` checks YAML structure, durations, and jq syntax offline; it does not resolve Go templates or check chain module support.
- A failed `runbook run` still writes its report, and without `--report` every run adds a file under `$FORKLAB_HOME/labs/<lab>/runbooks/`, which `cleanup` deletes.
- While a lab is paused, a second `lab pause` and `node start` are rejected until `lab resume`.
