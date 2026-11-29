<div align="center">

# forklab

**Rehearse Cosmos SDK chain upgrades on your own machine.**

[![CI](https://github.com/kevinpita/forklab/actions/workflows/ci.yml/badge.svg)](https://github.com/kevinpita/forklab/actions/workflows/ci.yml)
[![Release](https://img.shields.io/github/v/release/kevinpita/forklab)](https://github.com/kevinpita/forklab/releases)
[![Go](https://img.shields.io/badge/go-1.27+-00ADD8?logo=go&logoColor=white)](go.mod)
[![License: MIT](https://img.shields.io/badge/license-MIT-blue)](LICENSE)

[Features](#features) · [Install](#install) · [Quick start](#quick-start) · [Screenshots](#screenshots) · [Documentation](docs/README.md) · [Releases](https://github.com/kevinpita/forklab/releases)

</div>

![forklab TUI on a live two-validator lab: a node stops and starts while the consensus view tracks the missing votes](.github/assets/hero.gif)

forklab runs a local network of N validators for any Cosmos SDK chain, from a
fresh genesis or from mainnet state forked out of a snapshot. Stop nodes, pass
proposals, and swap binaries at the upgrade height from one CLI or a live
terminal UI, so you can rehearse a chain upgrade before it happens for real.

It runs stock chain binaries and never patches the chain. Chain differences
live in [profiles](docs/profiles.md), and two ship built in: `simd` (the
Cosmos SDK example chain) and `xrplevm` (XRPL EVM, binary `exrpd`). For
another chain, `forklab profile import <chain>` writes a profile from its
[chain registry](https://github.com/cosmos/chain-registry) entry.

## Features

- **Fresh or forked labs.** Start from the chain's own genesis, or take over
  mainnet state with your validators holding about 90% of the voting power.
- **N validators.** Each node gets its own home, ports, and log. Stop one, kill
  one with SIGKILL, or restart one on another binary.
- **Upgrade rehearsal with auto swap.** `upgrade schedule` submits and votes the
  proposal, then restarts every halted node on the new binary at the plan
  height.
- **Cosmovisor and containers when you want them.** Run the nodes under
  cosmovisor so it swaps the binary as on a real validator, or give every
  validator its own Docker container and log in with `docker exec`.
- **Consensus you can see.** Height, round, step, proposer, and each
  validator's prevote and precommit, live or as JSON.
- **Agent-first CLI.** Data commands take `--json`, never prompt, and exit
  with a typed code.
- **A TUI on top of the CLI.** Every screen, form, and action is a
  `forklab ... --json` command, and the TUI shows it before it runs.

## Install

With Go 1.27.3 or later:

```sh
go install github.com/kevinpita/forklab/cmd/forklab@latest
```

The optional `forklab-rehearsal` helper is required for in-place XRPL EVM
forks. To build it from a checkout, use `just build-rehearsal`, then place
`bin/forklab-rehearsal` beside the installed `forklab` executable.

Or download a release archive for Linux or macOS (amd64 or arm64) from the
[releases page](https://github.com/kevinpita/forklab/releases), check it
against `checksums.txt`, and put both binaries on your `PATH`:

```sh
tar xzf forklab_0.2.0_linux_amd64.tar.gz
install forklab forklab-rehearsal ~/.local/bin/
forklab version
```

With Nix, run `nix run github:kevinpita/forklab`. The flake also exports
`overlays.default`, which adds `pkgs.forklab`. The package installs the
helper beside `forklab`, shell completions, and the agent skill at
`share/forklab/.agents/skills/forklab`. The reported version is the commit hash.

> [!NOTE]
> A `go install` build reports its module version, for example `v0.2.0`.

Profiles with `git` or `src` binaries build the chain from source, so they need
`git` and Go on the machine.

## Quick start

### In the TUI

```sh
forklab
```

With no lab on disk, `forklab` opens a wizard that builds the `lab create`
command as you answer, then offers to bring the lab up. From there, `1`-`8`
switch panels, `Ctrl+K` opens the command palette, `c` shows the commands
behind the current panel, and `?` lists the keys. See the [TUI guide](docs/tui.md).

### From the CLI

```sh
forklab lab create demo --profile simd --version 0.53.8 --validators 2
forklab lab up demo
forklab status
forklab node stop 1
forklab gov submit --template text --title "hello" --auto-vote
```

The `simd` profile builds `simd` v0.53.8 from the cosmos-sdk repository the
first time you use it. To rehearse an upgrade, start an `xrplevm` lab on
11.1.1 and schedule 11.2.0:

```sh
forklab lab create xrp --profile xrplevm --version 11.1.1 --validators 2 --chain-id xrplevm_1449999-1
forklab lab up xrp
forklab upgrade schedule 11.2.0 --in 45
forklab upgrade status
```

> [!TIP]
> Data commands accept `--json` and print one `{"ok":...}` envelope on
> stdout (with NDJSON streams for `-w` and `node logs`), so scripts and agents
> drive forklab the same way you do. See the [CLI reference](docs/cli.md).

## Screenshots

**First run.** A guided wizard creates your first lab.

![The first-run wizard on its profile step](.github/assets/wizard.png)

**Nodes and live logs.** The left column holds every panel. The main pane
follows the selected node's log.

![Nodes panel with the live log of node0](.github/assets/tui-main.png)

**Consensus.** The round in progress, vote bars against the 2/3 mark, each
validator's votes, and the peer map.

![Consensus view with prevotes, precommits, and the last commit](.github/assets/tui-consensus.png)

**Automatic swap.** Both `exrpd` nodes halted at the plan height, and the
supervisor restarted them on 11.2.0.

![Upgrades panel with both nodes swapped to 11.2.0](.github/assets/upgrade-swap.png)

## Documentation

| Page | Covers |
|------|--------|
| [Agent guide](docs/agents.md) | Agent CLI workflow, output handling, recovery, and the bundled skill |
| [Shell integration](docs/shell.md) | Tab completions and the `fl`, `flab`, and `flogs` helpers |
| [TUI](docs/tui.md) | Panels, keys, forms, the wizard, themes, the palette, and the command preview |
| [CLI reference](docs/cli.md) | Every command, the `--json` envelope, streams, exit codes, and files |
| [Profiles](docs/profiles.md) | Profile fields, chain-registry import, genesis patches, and binary sources |
| [Fork mode](docs/fork-mode.md) | Labs forked from mainnet snapshots and memory limits |
| [Upgrades](docs/upgrades.md) | Scheduling, automatic and manual swaps, cancelling, recovery, and checkpoints |
| [Docker runtime](docs/docker.md) | One container per validator, `docker exec`, the image, ports, and limits |
| [Runbooks](docs/runbooks.md) | Reusable recipes, assertions, upgrade/gov/node steps, pause, raw stores, and CI |
| [Development](docs/development.md) | Toolchain, recipes, end-to-end tests, and screenshots |
