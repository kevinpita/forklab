# Docker runtime

The Docker runtime lets a user create a lab whose validators each run in a container on the host's Docker engine, and then use the same forklab commands and TUI as on a host-runtime lab.

## Sub-features

- `docker-create-up` creates a lab with `--runtime docker` and starts one container per validator on the lab's own network.
- `docker-node-control` stops and starts a node's container and reports the container name where a host lab reports a PID.
- `docker-tui` shows the container name of the selected node in the TUI `Nodes` panel.
- `docker-delete` removes the lab's containers and network from the engine.

## How to get to it (user POV)

- Run `forklab lab create <name> --runtime docker ...`, then `lab up`, `status`, `node list`, `node stop`, `node start`, `lab show`, and `lab delete` in a terminal, and `docker ps` to see the containers.
- Open the TUI: the `Nodes` panel names the container of the selected node.

## Driving it with verify-forklab

Preconditions:

- The `docker` command reaches an engine: `docker version` exits `0`.
- Start a host-network run with `.agents/skills/verify/scripts/verify-forklab launch --host-net` and confirm `verify-forklab doctor --run <run-id>` returns `ok: true` with `host_net: true` and `docker_ok: true`.
- Use the lab name `dk<run-id>` in lower case, and confirm that `docker ps -a --format '{{.Names}}'` and `docker network ls --format '{{.Name}}'` list nothing that starts with `forklab-dk<run-id>`.

- **Create and start a Docker lab.** Run `verify-forklab cli --run <run-id> --capture docker-runtime/create -- lab create dk<run-id> --profile xrplevm --version 11.1.1 --validators 2 --chain-id xrplevm_1449999-1 --runtime docker --json`, `verify-forklab cli --run <run-id> --capture docker-runtime/up -- lab up dk<run-id> --json`, and `verify-forklab cli --run <run-id> --capture docker-runtime/status -- status --lab dk<run-id> --json`. `create` returns `data.runtime: "docker"`; `up` lists each node `running` with `container: "forklab-dk<run-id>-node<i>"` and no `pid`; `status` reports both nodes `up: true`.
- **Confirm the engine's view.** Run `verify-forklab cli --run <run-id> --capture docker-runtime/show -- lab show dk<run-id> --json`, `docker ps --format '{{.Names}} {{.Status}}'`, and `docker network ls --format '{{.Name}}'`. `show` reports `runtime: "docker"` and `running: true`; `docker ps` lists `forklab-dk<run-id>-node0` and `forklab-dk<run-id>-node1` as `Up`; the network list has `forklab-dk<run-id>`.
- **Stop and start a node's container.** Run `verify-forklab cli --run <run-id> --capture docker-runtime/stop-1 -- node stop 1 --lab dk<run-id> --json` and `verify-forklab cli --run <run-id> --capture docker-runtime/start-1 -- node start 1 --lab dk<run-id> --json`, then poll `status --lab dk<run-id> --json` until both nodes report `up: true`. `stop-1` shows node `1` `state: "exited"` and `docker ps` then lists one container; `start-1` shows both nodes `running` with their container names.
- **Verify the TUI Nodes panel.** Run `verify-forklab tui-start --run <run-id>`, `verify-forklab tui-wait --run <run-id> --text "lab dk<run-id>" --timeout 20`, `verify-forklab tui-wait --run <run-id> --text "container forklab-dk<run-id>-node0" --timeout 10`, `verify-forklab tui-capture --run <run-id> --out docker-runtime/tui-nodes.txt`, and `verify-forklab tui-stop --run <run-id>`. The capture shows `Logs node0` with `running  container forklab-dk<run-id>-node0`.
- **Clean up and confirm the engine is clean.** Run `verify-forklab cleanup --run <run-id>`, then `docker ps -a --format '{{.Names}}'` and `docker network ls --format '{{.Name}}'`. Nothing that starts with `forklab-dk<run-id>` is left.

## Gotchas

- A host-network run is not isolated from the host: the lab publishes its ports on host `127.0.0.1` and its containers and network use host-wide names. Use it only for Docker labs, one unique lab name per run.
- `lab down` keeps the lab's network on the engine; only `lab delete` removes it. `cleanup` of a host-network run therefore deletes every lab of the run.
- `launch --host-net` pins the run to the Docker endpoint that `DOCKER_HOST` or the active context names at launch. A stale `DOCKER_HOST` at launch pins a dead endpoint, and `doctor` then reports `docker_ok: false`: clean up and launch again with a live endpoint.
- `docker exec` into a node's container failed from a sandboxed agent shell on rootless Podman with `crun: write to /proc/self/oom_score_adj: Permission denied`. That is the shell's limit, not the lab's: report the login path as not driven, not as broken.
