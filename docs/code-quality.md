# Code quality and performance architecture

This note tracks the server-side quality work and the rules future changes must keep.
It is not a CI policy; it explains how the current caches and invalidation work so a
new write path does not silently serve stale state.

## Standards orientation

Useful external references for wording and metrics:

- ISO/IEC 25010: product quality model, especially maintainability and performance efficiency.
- ISO/IEC 5055: automated structural measures (security, reliability, performance, maintainability).
- SIG/TÜV maintainability model: volume, duplication, unit size, complexity, coupling.
- CK/package metrics and dependency-structure matrices for coupling, instability and cycles.
- Fitness functions / architecture tests as an option when a rule should be enforced, not as
  a large CI rule catalogue.

## Current server-side structure

- `appserver.go` is split by domain within the same Go package:
  `appserver_views.go`, `appserver_threads.go`, `appserver_workspace.go`,
  `appserver_skills.go`, `appserver_mcp.go`, `appserver_settings.go`,
  `appserver_runs.go`, `appserver_runtime.go`.
- `session_view_cache.go` caches the expensive session tail (`messages`, total count,
  transcript lines, chapters, timings, working state) by path and limit. Invalidation is a
  process-wide revision counter (`bumpSessionViewRevision`), bumped by journal, branch,
  charter and history-index writes.
- `list_cache.go` caches agent, thread and workspace lists by path and a revision counter.
  Any new create/update/delete path for those objects must bump the matching revision
  (`bumpAgentListRevision`, `bumpThreadListRevision`, `bumpWorkspaceListRevision`).
- `threadSpend` caches per-thread ledger aggregates keyed by the ledger file signature.
- Pending state (`pending.json`) is snapshotted under `s.mu` and written outside the lock via
  `persistPending` for the hot paths. Background wake paths may still use the synchronous
  wrapper.
- The host evicts idle, unattached workers above `maxCachedWorkers` while protecting
  attached, busy, in-use and watched workers.

## How to check locally

- `make check`: gofmt, `go vet -tags nogui`, full test suite.
- `make test`: tests only.
- Targeted race check for the new concurrent parts:
  `CGO_ENABLED=1 go test -race -tags nogui -run 'Test(AgentListCache|ThreadListCache|WorkspaceListCache|HostWorkerEviction|ServeWorkerRejectsClosed|SessionViewCache)' .`
- Benchmarks:
  `CGO_ENABLED=0 go test -tags nogui -run '^$' -bench . -benchmem .`

## Known next steps

- Real switch/send latency is still not instrumented end-to-end; measure first vs. repeated
  workspace switches and idle vs. loaded runs before deeper changes.
- Remaining large functions: `main()`, `Agent.Run`, `terminal.readInteractiveLine`,
  `appserver.applySettings`.
- Web UI is still a large `assets/app.js`; splitting it needs a deliberate asset/module decision.
- The switch path still fans out to several list/sidebar endpoints; a combined view endpoint
  and lazy secondary sidebar loading are the next architectural step.
- `openRuntimeAgent` still builds the full runtime synchronously; splitting cheap metadata
  from lazy services remains open.
