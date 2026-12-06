# Migration plan: from one conversation to a parallel harness

Target: [parallel-harness-design.md](parallel-harness-design.md).
Why: [parallel-harness-assessment.md](parallel-harness-assessment.md).
Requirement coverage: [parallel-harness-requirements-check.md](parallel-harness-requirements-check.md).

This is a plan, not an implementation. Every phase is shippable on its own, keeps
the old clients working, and can be reverted by not merging the next phase. No
phase migrates data destructively: files are added, not moved.

**Status (2026-12-06):** M1 to M8 are implemented and green under `make check`
and the WebUI test suite (80/80). In short: every event carries its chat plus a
per-chat sequence, the hub filters by subscription and replays from a cursor
(`?since=`), a peer message wakes the chat it names with a per-chat brake
(REQ-AG-39), session/context/watches/stop take the chat the client names, every
run has a `Run` record and its own run agent, cwd is persisted per chat,
switching a chat is a view change, the CLI has command verbs, and the legacy
`active_thread` file and the client-side `eventsForThisView` filter are gone.

What is already in the product and only needed verification (2026-12-06):

- Escalations (`escalation.go`, `/api/escalations`, `escalate` tool, Escalations
  tab) and the per-instance spend ceiling (`spend_ledger.go`,
  `/api/agents/instances/access`, escalation on reach). The one gap was
  enforcement: it ran only when a turn started. `agent.go` now checks the
  ceiling before every model round, so a mid-run ceiling stops the calls.
- Gateways (`gateway.go`, `/api/gateways`, Gateways tab): global, per direction,
  held until allowed or blocked, persisted (`gateway_test.go`).
- Definition tests (`definitiontest.go`, `/api/agents/recipes/tests*`): scripted
  parties, simulated tool results, three runs, one chat per run
  (`definition_test_test.go`).

Design-optional, deliberately not built:

- `/api/chats/{chat}` aliases: the existing endpoints already take `?thread=`,
  and a second URL shape would duplicate the contract without a requirement.
- Branch as a separate chat: the requirements keep continuations inside one
  journal (`REQ-CB-*`), and the in-chat branch storage implements them.
- A call pinned to its chat already exists as the hang-up-first rule
  (`REQ-RT-7`); the call records its chat (`realtimeThread`).

What is deliberately left open:

- The WebUI does not send `?thread=` on `/events` yet; it needs every chat of
  its workspace for the lamps and the Now list, which is the whole workspace
  anyway. The server support is in place for a client that wants a narrower set.
- `viewThread` remains as the compatibility fallback for clients that do not
  name their chat. Removing it needs every UI call site to pass an id first.
- `thread_id` is still the wire name; the `chat` alias is added next to it.
- M5's rule: an agent instance keeps its single chat on the server agent; a
  workspace chat always runs through its own run agent.

## Rules for the whole migration

- **Wire field stays `thread_id` until M7.** The concept is the chat; renaming the
  JSON field in M1 would touch every handler and every UI test for nothing. `chat`
  becomes an alias in M7.
- **Additive first, delete last.** Each phase adds a parameter, a field or a
  filter and keeps the old fallback. M8 removes the fallbacks and is the only
  phase that deletes behaviour.
- **One owner per chat.** From M2 on, no code path may start a second run for a
  chat, and no handler may decide work by looking at `viewThread`.
- **Checks:** `make check` after every step (`fmt` + `vet -tags nogui` +
  `test -timeout 400s`), `node --test src/webui/tests/*.test.js` from M1 on, and
  the two-window script at the end of each phase (below).
- **Tests that encode the old model are rewritten, not deleted**: the peer test
  (`appserver_test.go:861`), the stop tests (`:531`, `:542`, `:583`), the SSE test
  (`:132`).

## Manual acceptance script (run at the end of every phase)

1. Two windows on the same server, window A on chat 1, window B on chat 2.
2. Send a long turn in A, then send in B. Both run.
3. In A, open Now: budget and watches describe chat 1 only; approvals show both
   chats with ids.
4. Stop B from A's approval/stop control: only B stops.
5. Restart the server: both chats are listed; A continues per policy, an agent
   chat waits (REQ-WS-15).
6. Peer test: `message_agent` into a chat no window shows → that chat runs.

## Phase overview

| Phase | What it lands | Fixes | Rough size |
| --- | --- | --- | --- |
| M0 | Contract snapshot + inventory | — | ~100 LOC, tests only |
| M1 | Mandatory event subject, filtered stream | cross-chat growth/timings/notices | ~300 LOC |
| M2 | One run registry, no shell special case | shell-only state, stop/health | ~400 LOC |
| M3 | Chat-addressed peer delivery (REQ-AG-39) | peer work waiting for a viewer | ~120 LOC |
| M4 | View as request parameter, declared scopes | Now tab flipping | ~250 LOC |
| M5 | Run agent per chat, conversation split | one journal, one model, one cwd | ~600 LOC |
| M6 | Chat storage, cwd, restart policy | restart restores one chat | ~300 LOC |
| M7 | Subscriptions, cursors, CLI verbs, Now dashboard | client-side mixing, no CLI switching | ~800 LOC |
| M8 | Delete legacy + docs | viewThread, busy, active_thread | ~-800 LOC |

---

## M0 — Contract snapshot and inventory

**Goal:** make the current surface explicit so later changes are visible, and
have a test that fails loudly if an event loses its thread id.

Steps:

1. `src/event_contract_test.go`: build the app server with a stub agent, emit one
   event of every kind the server broadcasts (`message`, `tool`, `thinking`,
   `growth`, `timings`, `artifact`, `compaction`, `approval`, `status`, `line`,
   `thread`, `progress`), and assert for each whether `thread_id` is present.
   Today the table shows the eight kinds that lack it. The test documents the
   gap; M1 flips it to "all present".
2. `docs/parallel-harness-migration.md` (this file) gets the endpoint inventory
   below; it is the checklist for M4 and M8.

Endpoints that read the process view today — every one must lose it or take a
parameter: `/api/session` (`appserver.go:347`), `/api/context` (`:1092`),
`/api/watches` (`:1114`), `/api/stop` (`:3180`), `/api/approve`,
`/api/threads/switch` (`:876`), `/api/newchat` (`:2257`), `/api/threads/deliver`
(peer path `:3725`), `/api/health` (`agentState`, `:573`), `/api/branch` (409 on
busy).

Exit: `make check` green, the snapshot test lists today's gaps.

Rollback: none needed, tests only.

## M1 — Every event has a subject, streams filter server-side

**Goal:** one emit path sets the chat; the transport filters by subscription.
This alone removes the second half of the Now-tab symptom (growth, timings,
notices landing in the focused chat).

Steps:

1. `present`/`timings`/`artifact`/`compaction`: delete the six manual
   `"thread_id": a.Cfg.ThreadID` writes (`present.go:61,81,96,111,125,156`) and
   the untagged kinds (`present.go:173,207,223`, `timings.go:164,180`,
   `artifact.go:122`, `compaction_progress.go:25`, `appserver.go:147ff`).
2. `agent.go:97 emitJSON` becomes the single place: marshal, ensure
   `thread_id`, emit. Map payloads get the key set directly; the one struct
   payload (`artifact.go`) goes through marshal → map. Add
   `func (a *Agent) subject() string` returning `Cfg.ThreadID`.
3. `line` events get the chat (`line` is CLI text; the remote CLI subscribes to
   one chat, so it keeps working). Peer messages keep their existing
   `thread_id` (`appserver.go:3718`).
4. `eventhub.go`: `Subscribe(threads map[string]struct{}, buf int)`; `Broadcast`
   skips subscribers that did not ask for that chat. Empty set keeps today's
   "everything" for clients that send no `?thread=`.
5. `handleEvents` (`appserver.go:4806`): parse repeatable `?thread=`, pass the
   set to `Subscribe`; keep the `ready` frame.
6. `webui/assets/app.js`: handlers stop filtering by `thread_id`
   (`:7112,7128,7186,7798,7957`); `eventsForThisView` (`:4344`) stays only for
   the "is this my run" cases that M7 replaces.

Tests: the M0 table flips to "all kinds carry `thread_id`"; new
`TestEventsFilterByThread` (two subscriptions, two chats, no cross delivery);
`TestGrowthCarriesThread`; existing SSE test (`appserver_test.go:132`) extended.

Exit: two chats produce disjoint streams; `make check` and node tests green; the
manual script's step 3 shows correct growth/timings per chat.

Rollback: revert; no data change.

## M2 — One run registry, no shell special case

**Goal:** every run is a `Run` record; `busy`, lamps, health, stop and queue
drain derive from it. Removes the "shell agent is the session" control plane.

Steps:

1. New `runregistry.go`: `type Run struct { ID, Chat, Workspace string; State
   RunState; Cancel context.CancelFunc; Approval map[string]any; Started
   time.Time }`; `runs map[string]*Run` guarded by `appServer.mu`.
2. Both start paths create a Run and register it: `startAgentRunWake`
   (`appserver.go:3921`) and `startForkedRunWake` (`:4079`). `liveThread`
   (`:3997`) folds into `Run`; `s.busy`, `s.cancel`, `s.stopRequested` and
   `s.agent.Control` are removed from the server (CLI keeps its own
   `activeControl`, `terminal.go:441`).
3. Derive, do not store: `threadBusy` → `runs[id] != nil`; `threadIDsRunning` →
   map keys; `agentState` (`:573`) → `running` when any run exists; stop
   (`:3180`) → resolve the target chat (parameter from M4, else the only running
   run) and cancel its record.
4. Queue: `drainThreadQueue` (`:519`) and `drainThreadQueueFor` (`:4361`) become
   one `pumpChat(chatID)`; no path decides from `viewThread`.
5. Approvals: keep the `map[threadID]` cache but write it only through the Run
   record (`noteApproval`, `:4592`).
6. Rewrite tests that set `srv.busy` directly (`appserver_test.go:531,542,583`)
   to register a Run.

Tests: `TestStopOnlyTheNamedChat`; `TestSecondRunForChatRefused` (invariant I4);
`TestHealthWithTwoRuns`; `TestQueueDrainsWhenChatIsNotViewed`.

Exit: `grep -n "s\.busy"` finds nothing in `appserver.go`; stop/approve work by
id; `make check` green.

Rollback: revert; runs map is additive.

## M3 — Peer messages wake their chat (REQ-AG-39, revised)

**Goal:** remove the `attached` gate. Small change, directly fixes the behaviour
the user reported as a defect.

Steps:

1. `appserver.go:3725` (`if attached { … }`): call
   `wakePeerForChat(ws, threadID, name, text)` unconditionally.
2. Replace `peerWoken bool` (struct field, `:76` and `:3884-3895`) with
   `peerWoken map[string]bool` keyed by chat; `noteUserTurn(threadID)` clears
   that entry. `savePendingLocked`/`restorePending` persist the map.
3. Wake path: chat idle → run (shell chat uses the shell path, any other chat uses
   `startForkedRunWake`); chat running → `enqueueThreadMessage` +
   `queuePendingPeer(chat)` and the post-run pump starts exactly one run with all
   pending peer text. A live call on that chat keeps `injectRealtimeWake`.
4. Rewrite `TestPeerDeliveryWakesTheAttachedThreadOnce`
   (`appserver_test.go:861`) as `TestPeerDeliveryWakesTheNamedChatOnce`; add
   `TestPeerDeliveryWakesUnviewedChat`.
5. `docs/agent-loop.md:200-216`: replace the "current code gates on the attached
   thread" note with the new behaviour once the code matches.

Exit: manual script step 6 passes; one wake per human turn per chat; `make check`
green.

Rollback: revert; the queue format is unchanged.

## M4 — The view is a request parameter

**Goal:** no endpoint answers from "what the process shows". Fixes the reported
Now-tab flipping.

Steps:

1. `s.requestThread(r)` = `?thread=` (or `?chat=`) if present, else
   `s.viewedThread()`. Use it in `handleSession` (`:347`), `handleContext`
   (`:1092`), `handleWatches` (`:1114`), `handleStop` (`:3180`), approve, and
   `realtime.go:502`. Every response already echoes `thread_id`; keep that.
2. Add `"scope": "chat"` to per-chat payloads (`/api/context`, `/api/watches`,
   `/api/session`) and `"scope": "workspace"` to the deliberately cross-chat
   ones (`/api/approvals`, `/api/agents/instances`, escalations, gates). The UI
   labels blocks from this instead of guessing.
3. `webui/assets/app.js`: send `thread` on the four calls above (`:3970`
   refresh path, `:4386` switch, `:8549` budget, `:11408` watches); keep a
   per-chat cache keyed by thread id instead of one global `currentThreadID`.
4. Keep `POST /api/threads/switch` behaving as today (it still moves the shell
   agent when idle) — M5 removes that. It returns the snapshot, and the client
   stops depending on the side effect.
5. `viewThread` remains only as the compatibility fallback.

Tests: `TestSessionRepliesForRequestedThread` (two requests, different `thread`,
different bodies); `TestWatchesFollowRequestedThread`; `TestApprovalsSpanChats`.

Exit: `grep -n "viewedThread()"` shows only the two request helpers and the
fallback; two windows on different chats no longer overwrite each other.

Rollback: revert; parameters are additive.

## M5 — A run agent per chat; the shell agent becomes runtime

**Goal:** no code path mutates "the" journal. This is the structural phase.

Steps:

1. New `conversation.go`: `type Conversation struct { Workspace, Chat string;
   Journal *Journal; History []json.RawMessage; Charter *Charter; Plan *Plan;
   Cwd string }`; `openConversation(ws, chatID)` (read-only) and
   `attachRun(conv, runtime)` building the Agent a run needs.
2. Always run through a run agent — including the foreground chat. That is the
   smallest path: `startForkedRunWake` (`:4079`) already constructs one; the
   shell path becomes identical, so `Agent.Journal/History/Charter/Plan` are
   per-run values, not server state.
3. Delete `SwitchThread` (`agent.go:726`) and `attachThreadJournal`
   (`agent.go:781`) as public operations; `openConversation` replaces them.
   `writeActiveThreadID` on switch goes away (M8 deletes the file).
4. `prewarmThreadPrompt` (`:4148`) takes a Conversation; `prewarmedThreads`
   becomes `map[chatID]…` inside the server, not a package global.
5. `Cfg.ThreadID` stays on the Agent (it is the run's chat), set by
   `attachRun`; `s.agent.Cfg.ThreadID` is no longer meaningful — assert that in a
   test.
6. Tests: `TestTwoChatsKeepTheirCwd` (REQ-WS-11); `TestJournalsDoNotCross`;
   `TestShellAgentHasNoJournal`.

Exit: no `s.agent.Cfg.SessionPath` reads on the request path; two chats'
directories stay independent; `make check` green.

Rollback: this phase is the point of no easy return for `SwitchThread`; keep the
old function behind an unused shim for one release if revert speed matters.

## M6 — Chat storage, cwd and restart policy

**Goal:** every chat exists on disk on its own, and a restart restores all of
them.

Steps:

1. Add `chat.json` beside `session.jsonl` (title, model, agent flag, lineage,
   cwd). Keep the directory name `threads/` — no file moves.
2. Persist `cwd` per chat on every change (replaces the in-memory dir table as
   the source of truth); restore on open. Workspace root stays the policy
   boundary (REQ-WS-8); a missing directory falls back with one notice
   (REQ-WS-12).
3. `resumeInterruptedRuns` (`newAppServer`, `appserver.go:187`) scans all chats with a
   run marker: mark `INTERRUPTED`, close the dangling call, then auto-continue
   workspace chats and leave agent chats waiting (REQ-WS-15).
4. Replace `ensureActiveThread`/`workspaceActiveFile` (`workspace.go:21,
   626`) with "last opened" written to client prefs (`gui-prefs`, CLI
   config). Server no longer reads it.
5. Tests: `TestRestartRestoresTwoChats`; `TestCwdSurvivesRestart`;
   `TestInterruptedCallIsMarked`.

Exit: the manual script step 5 passes; `active_thread` is written by nothing.

Rollback: `chat.json` is additive; the old reader ignores it.

## M7 — Clients: subscriptions, cursors, CLI verbs, Now dashboard

**Goal:** clients hold ids and cursors; switching is local; the CLI can address a
chat, an agent, a run.

Steps:

1. Server: `/api/events?thread=…&thread=…&since=thread:seq,…`; keep a per-chat
   ring and replay from the journal when a cursor predates it. Add the `chat`
   alias next to `thread_id`.
2. `webui/assets/app.js`: transcript state per chat (`messagesByChat`), one
   focused id, `currentThreadID` only for the composer; remove
   `eventsForThisView`; reconnect with cursors instead of the `started_at`
   reload.
3. Now dashboard (`index.html:1318-1346`): render blocks from the declared
   scopes — context (chat), watches (chat), approvals (workspace, rows with chat
   label and Allow/Deny by id), agents (workspace), timings (chat), Escalations
   and Gateways as their own tabs. Badge counts approvals.
4. CLI: verbs from the design (`ls`, `ws`, `chat`, `agent`, `run`, `approvals`,
   `approve`, `send`, `stop`, `wait`, `attach`), ref resolution including
   `chat:<ws>/<thread>`, `--json`; REPL is an attached client (`/open`, `/focus`,
   `/close`, `/new`, `/stop`, `/approve`, `/follow`). Frozen flags keep their
   meaning (`--ui`, `--cli`, `--server`, `--listen`, `--connect`,
   `--access-secret`).
5. Tests: node tests for two chats in the transcript; `TestReconnectWithCursor`;
   a CLI test that starts a run from a second process (`send` + `wait`).

Exit: the manual script's steps 1-4 pass with two windows; a dropped stream
resumes without a reload.

Rollback: the old single-chat path still exists until M8; ship behind the new
`?thread=` parameters, which old clients do not send.

## M8 — Delete the legacy, update the docs

Steps:

1. Remove `viewThread` (`appserver.go:43`), `viewedThread` fallback,
   `withThreadID`/`emitFork` (`:4176-4216`), `threadIDsRunning`/`threadBusy`
   remainders, `active_thread` (`workspace.go:21`), `prewarmedThreads` global,
   `eventsForThisView` and the `currentThreadID` filters (`app.js:4344`), the
   `attached` peer path remnants, and the per-workspace/per-agent `hostWorker`
   wrapper in favour of the chat registry (`host.go:161-196`; it is in-process
   today, so this is a code change, not a process change).
2. Keep `/api/session` and `/api/threads/switch` as thin adapters that require an
   explicit id for one release, then delete.
3. Docs: `technical/02-process-model.md` (drop "worker", keep startup ordering),
   `technical/03-http-api.md` (v2 section, remove the unscoped event types),
   `docs/cli-parity.md` (one client interface), `docs/agent-loop.md` (peer rule),
   requirement statuses for REQ-WR-8/REQ-RT-7 wording.
4. `docs/parallel-harness-assessment.md` gets a closing note that it describes
   the pre-migration state.

Exit: `grep -rn "viewThread\|active_thread\|eventsForThisView\|withThreadID"
src` returns nothing; the design's delete list is empty.

## Risks and how the plan handles them

- **Concurrent file edits in one workspace.** Two chats may edit the same file.
  The architecture cannot fix that; the review gate already asks. Document it, do
  not pretend isolation.
- **Realtime call path.** `realtime.go:502` reads `viewThread`; M4 gives it the
  call's chat, M5 gives it a Conversation. Do not let it keep a shortcut.
- **Test churn.** M2 and M3 rewrite tests that set `srv.busy`/expect the attached
  rule. Rewrite to the new invariant, never delete.
- **`thread_id` rename.** Deferred to M7 on purpose; doing it in M1 doubles the
  diff for no behaviour.
- **Local model capacity.** A local provider still runs one call at a time
  (REQ-WR-3); the registry must not "parallelize" it. The scheduler in M2 reads a
  per-provider limit.
- **Old clients against a new server.** Every new parameter is optional until M8,
  so a stale browser tab keeps working (and keeps the old behaviour).
- **Rollback per phase** is "do not merge the next phase"; only M5/M6 change
  where state lives, and both keep the files readable by the old code.

## What is not in this plan

- A new UI framework or a second frontend. The embedded UI stays.
- A second agent loop for remote clients.
- Rewriting tools, MCP, compaction, artifacts, providers, credentials, skills,
  DataLang, screen/camera. Their data is not chat state; only their scope
  arguments change where they touch a chat (M4/M5).
- Multi-user authorization. One access secret stays (technical/04, G13).
