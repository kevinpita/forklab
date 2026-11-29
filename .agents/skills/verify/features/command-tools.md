# Command tools

Command tools let a user run the lab's chain binary against a live node, print the forklab version, completions, shell helpers, and agent skill, and reach every forklab command from inside the TUI through the help overlay, the command palette, the command line, and the command preview.

## Sub-features

- `exec-passthrough` runs the chain binary of `node0` with the lab's home, node, and keyring flags filled in.
- `version-print` prints the forklab version, Go version, and platform.
- `shell-output` prints completion scripts, the shell helpers, and the agent skill.
- `tui-help-preview` shows the key bindings of the focused panel and the command behind each one.
- `tui-palette-command-line` finds an action by name or runs a typed forklab command and shows its result.
- `tui-exec-version` runs the chain binary and the version command from the TUI.

## How to get to it (user POV)

- Run `forklab exec -- <chain binary args>`, `version`, `completion <bash|zsh|fish|powershell>`, `shell init <bash|zsh|fish>`, and `skill` in a terminal.
- In the TUI, press `?` for help on the focused panel, `Ctrl+K` for the command palette, `:` to type a forklab command, `c` for the command preview, `x` to run the chain binary, and `V` to show the version.

## Driving it with verify-forklab

Preconditions:

- Baseline seeded 2-validator lab `demo` is running and `verify-forklab doctor --run <run-id>` returns `ok: true`.

- **Print the version.** Run `verify-forklab cli --run <run-id> --capture command-tools/version-json -- version --json` and `verify-forklab cli --run <run-id> --capture command-tools/version -- version`. The first returns `data.version`, `data.go`, and `data.platform`; the second prints one line `forklab <version> (<go> <platform>)` with the version `launch` recorded.
- **Run the chain binary.** Run `verify-forklab cli --run <run-id> --capture command-tools/exec-status -- exec --lab demo -- status` and `verify-forklab cli --run <run-id> --capture command-tools/exec-json -- exec --lab demo --json -- q bank total --output json`. `exec-status` prints the node's own status JSON with `"network":"xrplevm_1449999-1"`; `exec-json` returns `ok: true` with `data.exit_code: 0`, `data.args` ending in `--home <node0 home> --node tcp://127.0.0.1:26657`, and the supply in `data.stdout`.
- **Pass a chain binary failure through.** Run `verify-forklab cli --run <run-id> --capture command-tools/exec-fail -- exec --lab demo --json -- q nope`. Exit code is `1` and the envelope is `ok: false` with `data.exit_code: 1` and the binary's message in `data.stderr`, with no `error` object.
- **Print shell code and the agent skill.** Run `verify-forklab cli --run <run-id> --capture command-tools/completion -- completion bash`, `verify-forklab cli --run <run-id> --capture command-tools/completion-json -- completion bash --json`, `verify-forklab cli --run <run-id> --capture command-tools/shell-init -- shell init zsh`, `verify-forklab cli --run <run-id> --capture command-tools/shell-init-json -- shell init zsh --json`, and `verify-forklab cli --run <run-id> --capture command-tools/skill -- skill`. `completion` starts with `# bash completion V2 for forklab`; `shell-init` starts with `#compdef forklab`; both `--json` forms exit `2` with `does not support --json`; `skill` prints a document whose front matter has `name: forklab`.
- **Verify the help overlay and the command preview.** Run `verify-forklab tui-start --run <run-id>`, `verify-forklab tui-wait --run <run-id> --text "lab demo" --timeout 15`, `verify-forklab tui-keys --run <run-id> '?'`, `verify-forklab tui-wait --run <run-id> --text "Help · Nodes" --timeout 10`, `verify-forklab tui-capture --run <run-id> --out command-tools/tui-help.txt`, `verify-forklab tui-keys --run <run-id> Escape c`, `verify-forklab tui-wait --run <run-id> --text "forklab commands" --timeout 10`, `verify-forklab tui-capture --run <run-id> --out command-tools/tui-preview.txt`, and `verify-forklab tui-keys --run <run-id> Escape`. The help capture lists the `Nodes` keys (`s` `Stop node`, `K` `Kill node`); the preview capture lists `$ forklab status -w --json` and `$ forklab node stop 0 --lab demo --json`.
- **Verify the palette and the command line.** In the same TUI run `verify-forklab tui-keys --run <run-id> C-k`, `verify-forklab tui-wait --run <run-id> --text "Command palette" --timeout 10`, `verify-forklab tui-text --run <run-id> "Go to Labs"`, `verify-forklab tui-keys --run <run-id> Enter`, `verify-forklab tui-wait --run <run-id> --text "Lab demo" --timeout 10`, `verify-forklab tui-keys --run <run-id> :`, `verify-forklab tui-wait --run <run-id> --text "› forklab" --timeout 10`, `verify-forklab tui-text --run <run-id> "lab list"`, `verify-forklab tui-keys --run <run-id> Enter`, `verify-forklab tui-wait --run <run-id> --text "$ forklab lab list --json" --timeout 10`, `verify-forklab tui-capture --run <run-id> --out command-tools/tui-command-line.txt`, and `verify-forklab tui-keys --run <run-id> Escape`. The palette action moves the focus to the `Labs` panel; the capture shows the result pane titled `$ forklab lab list --json` and `✓ ok` on the status line.
- **Verify version and exec from the TUI.** In the same TUI run `verify-forklab tui-keys --run <run-id> V`, `verify-forklab tui-wait --run <run-id> --text '"version":' --timeout 10`, `verify-forklab tui-capture --run <run-id> --out command-tools/tui-version.txt`, `verify-forklab tui-keys --run <run-id> Escape x`, `verify-forklab tui-wait --run <run-id> --text "Run the chain binary" --timeout 10`, `verify-forklab tui-text --run <run-id> "status"`, `verify-forklab tui-keys --run <run-id> Enter`, `verify-forklab tui-wait --run <run-id> --text "forklab exec --lab demo --json -- status" --timeout 10`, `verify-forklab tui-wait --run <run-id> --text "✓ ok" --timeout 10`, `verify-forklab tui-capture --run <run-id> --out command-tools/tui-exec.txt`, and `verify-forklab tui-stop --run <run-id>`. The version capture shows the result pane `$ forklab version --json`; the exec capture shows `forklab exec --lab demo --json -- status` with `✓ ok`.

## Gotchas

- `exec --json` wraps the chain binary's output: `ok` follows the binary's exit code, and a failure has report `data` and no `error` object. Without `--json` the binary's own output and exit code pass through.
- `completion` and `shell init` print shell code and reject `--json` with exit `2`; `skill --json` is accepted and returns the document in `data.content`.
- The palette runs the first match of the typed text: `version` selects `Nodes: Restart node on a version`, not the version command. Type enough of an action name to leave one match.
- `:` opens the palette with `forklab ` already typed; the text after it runs as a command with `--json` added.
