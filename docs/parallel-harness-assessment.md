# Assessment: does the architecture model a parallel harness?

Scope: read-only review of the current worktree. No code was changed.

The recommendations here are incremental. For the model as it would be designed
today, with parallelism as the normal case, see
[parallel-harness-design.md](parallel-harness-design.md).

## Verdict

**No.** The process models *one conversation* (one `Agent`) and treats parallel
threads as a retrofit around it. Every symptom of a "Now" panel that alternates
between two chats has the same cause: state that belongs to one chat (or one
client) lives once per process, in the same object that also answers "what is on
screen".

The retrofit is consistent enough to work for one user in one window, but the
model leaks at every consumer that asks for "the chat": the view pointer, the
event filter, the run/busy flag, the queue, the watch pump, the approvals cache.

## The model as built

```
Host (one process)
 └─ worker per workspace / per agent instance      host.go:62-63, 161-196
     └─ appServer                                  appserver.go:32-60
         ├─ agent    *Agent      <- "the conversation" (shell)
         ├─ viewThread string    <- "the screen"
         ├─ busy/cancel          <- "the run"
         ├─ runs map[threadID]*liveThread  <- extra runs (forked clones)
         └─ hub *eventHub        <- one broadcast, all clients
```

- A thread is a journal on disk plus a charter; it is not a first-class object.
  Entering a thread means mutating the one `Agent`: `Journal`, `History`,
  `Cfg.ThreadID`, `Charter`, `Plan`, branch state (`agent.go:726-770`, same for
  forks via `attachThreadJournal`, `agent.go:781-806`).
- "Which chat is open" is a single server field `viewThread`
  (`appserver.go:43`, fallback `agent.Cfg.ThreadID` at `appserver.go:507-516`).
- Parallel work is a *copy of the shell agent* with a shallow-copied `Cfg` and
  shared pointers (`appserver.go:4073-4120`).
- Events are one global hub broadcast to every connected client
  (`eventhub.go:13-65`, `appserver.go:4806-4845`); the client filters by an
  *optional* `thread_id` in the payload (`webui/assets/app.js:7111-7130`).

## Findings

### F1 — The view is process state, and the protocol has no client identity

`headers()` sends only `Authorization` (`app.js:479-484`). No request carries
"which chat I am showing". `viewThread` is written by every client's
`POST /api/threads/switch` (`appserver.go:935-947`, also `:811`, `:2276`,
`:3595`) and read by `GET /api/session` (`appserver.go:364-372`),
`GET /api/context` (`appserver.go:1218-1243`) and `GET /api/watches`
(`appserver.go:1164-1191`).

Two windows on two threads in the same workspace therefore overwrite one
another's view. Each refresh answers from whichever client switched last — and
the Now panel is built exactly from those three endpoints
(`app.js:3990-3991`, blocks in `index.html:1318-1346`). This is the reported
alternation, and it is one line of cause, not a UI bug.

### F2 — "Viewing" and "running" are the same object when idle

`handleThreadSwitch` moves the shell agent when nothing runs
(`appserver.go:935-947`). Consequences are encoded as special cases:
`threadBusy` (`appserver.go:4003-4011`), `threadIDsRunning`
(`appserver.go:4015-4030`), `agentState` (`appserver.go:573-578`), `handleStop`
resolving its target through the view (`appserver.go:3189-3211`). Opening a chat
is thus a write operation on the session, not a read.

### F3 — Parallelism is a clone, not a model

`startForkedRunWake` copies `Cfg` and reuses `Client`, `Skills`, `MCP`,
`Shares`, `Artifacts` by pointer (`appserver.go:4073-4090`). Any conversation
state added to `Agent` later silently belongs to whichever run copied it, and
any runtime resource added later is shared by accident. Runs are identified by
thread id in a map, but nothing else about a run is first class (no per-run
status record beyond `busy` + map entry).

### F4 — The event envelope is optional where it must be mandatory

`thread_id` is written at six call sites (`present.go:61,81,96,111,125,156`)
and omitted by others:

| event | site | `thread_id` |
| --- | --- | --- |
| `line` | `appserver.go:147,154,161,168,170,2291,3957` | no |
| peer `message` | `appserver.go:3961` | no |
| `note` / finish `message` | `present.go:173,207` | no |
| `growth` | `present.go:223` | no |
| `timings` | `timings.go:164,180` | no |
| `artifact` | `artifact.go:122` | no |
| `compaction` | `compaction_progress.go:25` | no |
| `tool` | `present.go:61ff` | yes |
| `status` | `appserver.go:123`, `emitFork` `:4180` | yes |

The client compensates with `eventsForThisView()` (`app.js:4344-4348`), whose
only evidence is one global `runningThreadID`. Untagged output of a background
run is applied to the visible chat: growth/plant, timings, notices, artifact
preview. That is the second half of the Now-tab symptom.

### F5 — One unscoped hub; correctness lives in each handler

Every subscriber receives every event; each handler filters itself
(`app.js:7112, 7128, 7186, 7798, 7957, 8040`). Any new event kind, or one
handler that forgets the guard, reopens the mixing. This is why the same class
of bug "turns up in several places": there is no single place that enforces the
contract.

### F6 — The control plane is single-run

`busy` + `cancel` + `Control` are single values (`appserver.go:3947-3970`,
`:1397-1406`). Stop, steer and queue drain are defined relative to that one run
and the view: `drainThreadQueue` drains the *viewed* thread
(`appserver.go:519-530`), while the wake pump drains *all* threads
(`appserver.go:4284-4310`). Two scheduling lanes for the same job, one of them
view-dependent.

### F7 — Persistence still names one active conversation per workspace

`active_thread` file (`workspace.go:21, 618-624`, read by
`ensureActiveThread` `workspace.go:626`, written from `SwitchThread`
`agent.go:756`). Plus process-wide caches keyed to "the" prompt/agent:
`prewarmedThreads` (`appserver.go:4148`), realtime call slot
(`realtime.go:502`), spend ledger, provider budget cache.

### F8 — The Now panel mixes three scopes with no scope marker

- thread-scoped: budget, watches, plan (charter), growth;
- workspace-scoped: approvals (`appserver.go:4725-4742`), agent board;
- run/view-scoped: timings.

With one global view, the panel cannot be simultaneously right for two chats.
Even with a per-client view it would still mix "this chat" and "this workspace"
under one heading.

## Symptom → cause

| Symptom | Cause |
| --- | --- |
| Now tab budget/watches/plan flip between two chats | F1 (single `viewThread`, no client id) |
| Growth/plant, timings, notices from the other run | F4 (untagged events) + F5 (guarded per handler) |
| Sidebar lamp / health state wrong while a fork runs | F2/F6 (`busy` describes the shell only) |
| Stop hits the wrong thread | F2 (`handleStop` uses the view) |
| Queued message waits until the thread is opened | F6 (view-dependent drain) |
| Restart restores only one chat | F7 (`active_thread`) |

## Recommendations (no implementation yet)

Ordered by ratio of symptom removed to change size. R1-R3 remove the reported
class of bugs; R4 is the structural repair.

1. **R1 — Make `thread_id` mandatory and enforce it once.** Set it in
   `Agent.emitJSON` from the run's thread (one place), not at six call sites.
   Add a contract test: no `hub.Broadcast` payload without `thread_id`. Then the
   client filter becomes an assertion instead of a heuristic.
2. **R2 — Scope subscriptions, not payloads.** `hub.Subscribe(threadSet)` (or
   per-thread channels) so a client never receives another thread's events.
   This turns F5 from "every handler must remember" into "the transport cannot
   deliver it".
3. **R3 — Make the view a request parameter.** `thread_id` on
   `/api/session`, `/api/context`, `/api/watches`, `/api/stop`,
   `/api/threads/switch`; the server keeps no "current" beyond a compatibility
   default. Optionally per-client view (`clientID → threadID`) if the Web UI
   keeps a local notion at all.
4. **R4 — One run registry, no shell special case.** A record per thread
   (state, cancel, approval, started-at) including the foreground run;
   `busy`, `agentState`, lamps, stop and queue drain derived from it. Delete
   `threadBusy`/`threadIDsRunning`/`drainThreadQueue` special paths.
5. **R5 — Split conversation from runtime.** A `Session` per thread (journal,
   history, charter, plan, branch, timings) looked up by the run; `Agent` keeps
   only runtime (client, MCP, skills, shares). Forks then stop being copies.
6. **R6 — Give the Now panel a declared scope.** Either "this chat" for every
   block (thread parameter, consistent) or a workspace overview where each row
   names its thread. Not both in one column.
7. **R7 — Tests that would have caught this.** Two threads running
   concurrently in one workspace: every event arrives exactly once with the
   right `thread_id`. Two clients on different threads: each sees only its own
   view and its own budget/watches. A restart test with two active threads.

## Not checked

- The realtime/voice path beyond `realtime.go:502` (uses `viewThread`).
- Host proxying of per-client SSE streams (`host.go`), i.e. whether a remote
  client adds another shared-view layer.
- Whether the WebView shell adds its own per-window state.
- The existing test suite was not run; no build was performed.
