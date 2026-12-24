# Feature: Devcontainers

A project that ships a devcontainer config runs its commands in that container.

## REQ-DC-1 The project config decides where commands run

- **Bin:** explicit requirement
- **Statement:** When the workspace root contains `.devcontainer/devcontainer.json` or `.devcontainer.json`, the `exec` tool shall run the command in the container described by that file instead of on the host.
- **Origin:** User, 2026-12-11 (quote: "Wenn ein Projekt welches ich mit keimling weiterentwickel, bereits eine config besitzt, soll diese genutzt werden, um die befehle des projekts im container auszuführen").
- **Rationale:** The project already declares the toolchain it expects; running its commands on the host contradicts that declaration.
- **Fit criterion:** In a workspace with a devcontainer config, `exec` reaches the container (a marker file written by the command exists inside the container) and its result names the container. In a workspace without a config nothing changes.
- **Priority:** shall
- **Status:** confirmed

## REQ-DC-2 A running container is reused before anything is built

- **Bin:** engineering judgement
- **Statement:** If a container already runs for this folder (label `devcontainer.local_folder`), keimling shall use it and start nothing.
- **Rationale:** VS Code and the devcontainer CLI create such containers; a second copy would run a second toolchain.
- **Fit criterion:** With such a container running, `exec` issues no `docker build` and no `docker run`.
- **Priority:** shall
- **Status:** confirmed

## REQ-DC-3 The config is read by the CLI when it is installed, else by keimling

- **Bin:** explicit constraint
- **Statement:** When no container runs, keimling shall start one with the `devcontainer` CLI if it is installed, and otherwise build and run it from `image` or `build` plus `containerEnv` and `postCreateCommand`.
- **Rationale:** The CLI understands the whole config (`features`, `mounts`, `runArgs`); reimplementing it is not worth it, but the common image-based config must work without it.
- **Fit criterion:** A config with `features` works when the CLI is installed. A config with only `image` works without it, and `postCreateCommand` runs once at creation.
- **Priority:** shall
- **Status:** confirmed

## REQ-DC-4 Without a container the command still runs, and the result says why

- **Bin:** engineering judgement
- **Statement:** If docker is missing or the container cannot be started, `exec` shall run the command on the host and name the reason in its result.
- **Rationale:** A toolchain problem must not make the agent unusable; a silent switch back to the host would hide it.
- **Fit criterion:** Without docker in `PATH`, the command output appears and the result contains `docker not found`.
- **Priority:** shall
- **Status:** confirmed

## REQ-DC-5 The feature can be switched off, and is on by default

- **Bin:** explicit requirement
- **Statement:** Settings shall offer a switch that keeps every command on the host even when the workspace has a devcontainer config. The switch shall be on unless the user turns it off, and the choice shall survive a restart.
- **Origin:** User, 2026-12-11 (quote: "dann gerne in den Einstellungen noch eine Option anbieten, um das Feature zu deaktivieren. Standardmäßig soll das aktiviert sein").
- **Rationale:** Docker may be unwanted or unavailable on a machine, and a project config should not force it.
- **Fit criterion:** With the switch off, `exec` in a workspace with a devcontainer config runs on the host and starts no container. After a restart the switch still shows the saved state. The key is `features.devcontainer` in the config file.
- **Priority:** shall
- **Status:** confirmed

## REQ-DC-6 Git works in a linked worktree

- **Bin:** engineering judgement
- **Statement:** When the workspace root is a linked git worktree whose `.git` file points outside the workspace (for example main repo → `worktrees/branch`), the container shall see the git common dir and the directory holding the worktree at the same absolute path.
- **Origin:** User, 2026-12-20 (quote: "worktree quasi als Unterverzeichnis von dem Hauptrepo … führt alle Befehle in diesem Dev-Container aus. Aber er kann dann keine Git-Befehle mehr ausführen, weil das eigentliche Git-Repo ja zwei Verzeichnisse weiter oben stattfindet").
- **Rationale:** Only the workspace root is mounted, so gitdir, commondir and `worktrees/` point at paths the container cannot see. Mounting at the same path keeps git's own pointers valid without rewriting them; no host `git` is needed (the `.git` file and `commondir` are read directly).
- **Fit criterion:** In a project nested at `main/worktrees/wt`, `docker run` includes `-v <main>/.git:<main>/.git` and `-v <main>/worktrees:<main>/worktrees`; git commands work inside that container, and `git worktree add <main>/worktrees/<name>` lands on the host. A running container without those mounts is not reused for a worktree; keimling starts its own container from the config, or stays on the host with a notice when the config cannot be built by keimling.
- **Priority:** shall
- **Status:** confirmed
