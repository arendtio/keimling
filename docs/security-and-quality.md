# Security, integrity, and quality standards

## Safety rules

- Shell commands and file mutations, as well as external services, remain subject
  to the configured approval rules. Neither autopilot nor skills may bypass them.
- Non-idempotent operations with uncertain execution state are not restarted.
- Static and model-generated input is structurally validated before writes. On
  match failures or history conflicts, rejection wins over silent corruption.
- The original JSONL journal is preserved; checkpoints are written only after
  complete, successful validation.
- Terminal errors look like errors. A failed edit never shows a green checkmark.
- `edit_file` / `write_file` confine targets to the working directory, reject
  protected paths, and write atomically (temp file + rename), keeping permissions.
  The temp directory and this workspace's artifact directory count as part of the
  workspace. Both sides are canonicalised before the check, so a symlink cannot
  carry a write past the boundary.
- Every tool obeys the same rule, `exec` included: a command that names a
  protected path forces approval like `read_file` on that path, and `auto` does
  not run it directly. Only `yolo` skips both the gate and these body checks.

## Observability

- `/status` reports model and provider, review and compaction models, context
  usage, actual token usage, runtime information, autopilot status, and session
  details.
- Compaction ends with a useful report (before/after estimates, savings, node
  count and depth, treatment modes, section titles) rather than a bare "success".
- Output filtering states when it was skipped and why.

## Deliberately deferred or undecided

- No built-in Tree-sitter, ctags, LSP, or custom language-parser stack. Optional
  external MCP integration may come later.
- No bundled `systematic-debugging` skill; a general problem-solving methodology
  was discussed but not finalised.
- No fixed summary-token budget and no hard reduction threshold that discards
  useful compaction results.
- No automatic replay of possibly executed shell commands when resuming.
- No mandatory vector index or embedding service for history search.
- A global, durable section tree with stable IDs and fully semantic incremental
  restructuring remains future work.
- Complete, provider-independent discovery of context-window sizes remains
  unresolved.
- Nested AGENTS.md progressive disclosure beyond the 32 KiB instruction budget
  (on-demand load when editing a deep path) remains optional future work; the
  root→CWD chain is already injected each turn.
- A general Chat Completions adapter and an automatic IPv4 fallback are not
  mandatory core features.

## Acceptance criteria for further development

A change counts as sufficiently validated only when:

1. The Linux-amd64 binary builds without new mandatory runtime services, and its
   size is deliberately checked.
2. `go test ./...`, `go vet ./...`, and the relevant regression tests pass.
3. The feature is exercised against realistic, large persisted sessions —
   especially across model changes, tool-call boundaries, and compaction.
4. Interruptions, network errors, and partial API responses neither corrupt
   sessions nor trigger uncontrolled tool retries.
5. Context reduction is judged together with semantic fidelity, never by
   percentage alone.
6. Status and error messages clearly state what succeeded and what failed.

## Summary

Keimling stays a robust, small, model-agnostic terminal agent. The main
investments are precise text-based file editing, lightweight extensible skills,
reliable agent and autopilot orchestration, and semantically structured,
reversible context management. Powerful but heavyweight specialist capabilities
belong in optional external integrations rather than in the core.

## Host secret and caller identity (2027-01-01)

- The host access secret lives only in the host process (and the operator's own configuration). `publishLoopback()` exports only `KEIMLING_HOST`; it does not write `KEIMLING_SECRET` into the process environment. `commandEnv` strips `KEIMLING_SECRET`, `KEIMLING_ACCESS_SECRET` and `KEIMLING_AGENT_TOKEN` from every child process (exec, interactive exec, devcontainer CLI, plugin hooks).
- Every agent instance and workspace worker holds its own random credential issued by the host (`X-Keimling-Agent-Token`). The host resolves it per request to the instance's identity (instance id, definition, team, workspaces) or the workspace, and authorizes the route by looking up its capability in `apiCapabilityTable()` (`src/agent_access.go`) and checking it against the effective instance tool grant. Unknown or missing tokens get 401; valid tokens without the capability, or routes not in the table, get 403. The human/UI access secret is unchanged and keeps full rights.
- The `host_api` tool executes in-process through the same host handler and the same authorization path.
- **Honest limit:** a same-UID `exec` child can still inspect process memory (`/proc/<pid>/mem`), the host CLI arguments, or files the host can read. The isolation is not an OS sandbox; the goal is that an agent no longer needs the host secret and cannot read it from its environment.
- `/run/secrets/keimling_secret`: the repository documents it as the Compose secret path for `KEIMLING_SECRET_FILE` (`Dockerfile` header comment, `commands.md`), and `envOrFile` (`src/envfile.go`) reads it. Nothing in the repository creates that file or sets its mode; a mode of 0644 comes from the external container/deployment setup and is not fixed here. Setting it to 0400/0600 belongs to the deployment owner.
