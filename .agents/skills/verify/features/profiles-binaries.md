# Profiles and binaries

Profiles and binaries let a user list, read, validate, create, edit, import, and delete the chain profiles that labs are created from, and list, fetch, or build the chain binaries that a profile's versions resolve to.

## Sub-features

- `profile-list-show` lists built-in and user profiles and prints one as YAML or JSON.
- `profile-create-edit-delete` creates a user profile from another one, changes its fields, validates it, and deletes it.
- `profile-import` creates a user profile from a cosmos/chain-registry entry.
- `binary-list-fetch` lists resolved binaries and resolves a profile version on demand.
- `profile-binary-tui` shows profiles and binaries in the TUI `Profiles` and `Binaries` panels and opens their forms.

## How to get to it (user POV)

- Run `forklab profile list`, `profile show`, `profile validate`, `profile create`, `profile edit`, `profile import`, `profile delete`, `binary list`, `binary fetch`, and `binary build` in a terminal.
- In the TUI, press `7` for `Profiles` (`n` new, `i` import from the chain registry, `e` edit, `v` validate, `D` delete a user profile) and `8` for `Binaries` (`f` fetch, `b` build).

## Driving it with verify-forklab

Preconditions:

- Baseline run from `.agents/skills/verify/scripts/verify-forklab launch` (with or without `--no-lab`) and `verify-forklab doctor --run <run-id>` returns `ok: true`.
- Both `xrplevm` `11.1.1` and `11.2.0` local binaries are wired into the run's profile.
- Run the commands from the repository root: the import step reads the registry directory `internal/registry/testdata`.

- **List and show profiles.** Run `verify-forklab cli --run <run-id> --capture profiles-binaries/list -- profile list --json`, `verify-forklab cli --run <run-id> --capture profiles-binaries/show -- profile show xrplevm`, and `verify-forklab cli --run <run-id> --capture profiles-binaries/show-json -- profile show simd --json`. `list` returns `simd` with `origin: "builtin"` and `xrplevm` with `origin: "user"` and `shadows_builtin: true` (the copy `launch` saved); `show` prints YAML starting with `name: xrplevm`; `show-json` returns the profile under `data.profile`.
- **Create, edit, validate, and delete a user profile.** Run `verify-forklab cli --run <run-id> --capture profiles-binaries/create -- profile create mychain --from simd --chain-id mychain-1 --json`, `verify-forklab cli --run <run-id> --capture profiles-binaries/edit -- profile edit mychain --block-time 2s --json`, `verify-forklab cli --run <run-id> --capture profiles-binaries/validate -- profile validate mychain --json`, and `verify-forklab cli --run <run-id> --capture profiles-binaries/delete -- profile delete mychain --json`. `create` returns `origin: "user"` with a `path` under `$FORKLAB_CONFIG_DIR/profiles/`; `edit` returns `data.profile.block_time: "2s"`; all four exit `0`. `verify-forklab cli --run <run-id> --capture profiles-binaries/delete-builtin -- profile delete simd --json` exits `1` with `is built in and cannot be deleted`.
- **Import a profile from a local registry directory.** Run `verify-forklab cli --run <run-id> --capture profiles-binaries/import -- profile import osmosis --registry "$PWD/internal/registry/testdata" --json` and repeat it as `profiles-binaries/import-dup`. `import` exits `0` with `data.profile.chain_id: "osmosis-1"` and `binary_name: "osmosisd"`; `import-dup` exits `1` with `already exists; use --force to overwrite it or --name`; `profile list --json` now includes `osmosis` with `origin: "user"`.
- **List and fetch binaries.** Run `verify-forklab cli --run <run-id> --capture profiles-binaries/fetch -- binary fetch 11.2.0 --profile xrplevm --json` and `verify-forklab cli --run <run-id> --capture profiles-binaries/binary-list -- binary list --profile xrplevm --json`. `fetch` exits `0` with `kind: "path"`, `reported_version: "11.2.0"`, and `version_check: "matched"`; `binary-list` includes version `11.2.0`. `verify-forklab cli --run <run-id> --capture profiles-binaries/build -- binary build 11.2.0 --profile xrplevm --json` exits `2` with `binary build applies to git and src binaries`.
- **Verify TUI Profiles and Binaries panels.** Run `verify-forklab tui-start --run <run-id>`, `verify-forklab tui-wait --run <run-id> --text "forklab" --timeout 15`, `verify-forklab tui-keys --run <run-id> Escape 7`, `verify-forklab tui-wait --run <run-id> --text "Profile osmosis" --timeout 10`, `verify-forklab tui-capture --run <run-id> --out profiles-binaries/tui-profiles.txt`, `verify-forklab tui-keys --run <run-id> i`, `verify-forklab tui-wait --run <run-id> --text "Import profile" --timeout 10`, `verify-forklab tui-keys --run <run-id> Escape 8`, `verify-forklab tui-wait --run <run-id> --text "Binary 11" --timeout 10`, `verify-forklab tui-keys --run <run-id> f`, `verify-forklab tui-wait --run <run-id> --text "Fetch binary" --timeout 10`, `verify-forklab tui-capture --run <run-id> --out profiles-binaries/tui-binaries-fetch.txt`, `verify-forklab tui-keys --run <run-id> Escape`, and `verify-forklab tui-stop --run <run-id>`. The `Profiles` capture shows the selected profile's YAML and the footer `n new  e edit  v validate  D delete  i import`; the `Import profile` form previews `forklab profile import CHAIN --json`; the `Fetch binary` form previews a `forklab binary fetch` command.

## Gotchas

- The private namespace has no network: `profile import` needs `--registry <local directory>`, and `binary fetch` only resolves versions whose source is a local `path`.
- `profile edit` on a built-in profile saves a user copy that shadows it. `launch` does this for the profile it wires, so that profile lists as `user` in every run.
- `binary list` shows only binaries that were resolved at least once (by `lab create`, an upgrade, or `binary fetch`); in a `--no-lab` run it is `[]` until the first fetch.
- With no lab on disk the first-run wizard covers the TUI at start: close it with `Escape` before pressing `7` or `8`. With a lab the leading `Escape` does nothing.
- User profiles live in `$FORKLAB_CONFIG_DIR/profiles/`, which `cleanup` deletes.
