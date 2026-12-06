# Design: Keimling as a parallel harness (greenfield)

Written as if the system were designed today, with the requirement that **several
tasks run at the same time** and **several clients watch different things**. The
single-chat, single-client case is the degenerate case, not the base case.

This supersedes the recommendation list in
[parallel-harness-assessment.md](parallel-harness-assessment.md); that document
describes the current model and why it leaks.

## Stance

Today the process *is* the conversation: one `Agent`, one `viewThread`, one
`busy` flag, one broadcast hub (`appserver.go:32-60`, `:43`, `:507-516`,
`eventhub.go:13-65`). Parallel threads were added later as journals plus forked
agent clones (`appserver.go:4073-4120`).

Greenfield, the inversion is: **the supervisor is a registry of subjects, and a
conversation is one kind of subject.** The server has no "current" anything. A
request always names its subject; an event always carries its subject; a client
holds a subscription set and cursors. Nothing in the server records what a human
is looking at.

Consequence: the class of bug behind the Now tab (two chats filling one panel)
cannot be expressed, because there is no object that both chats would share.

## Domain model

```
Workspace ──< Chat ──< Turn ──< Run
                  └── Watches, Approvals, Charter, Plan, Timings
Agent = Chat + wake sources + lineage + budget policy
Client = lease: subscription set + cursors + presentation prefs
```

- **Workspace** — a root directory, an id, limits. Not a process, not a
  "session". A workspace can hold many chats; a chat belongs to exactly one.
- **Chat** — the durable conversation and the unit of parallelism. One writer, one
  journal, one charter, one queue, one budget, at most one active run.
- **Turn** — one input (user, peer, watch, alarm, autopilot) plus the work it
  causes. The unit of timing, retry and accounting.
- **Run** — the live execution of a turn: state machine, cancel, tool processes,
  stream, approval slots. Addressable by id.
- **Agent** — a chat that wakes itself and can be addressed by name. Not a
  separate worker, not a fixed "main" thread. `autonomous: true` plus wake
  sources, lineage and a spend policy.
- **Client** — a connection lease with subscriptions and per-chat cursors.
  Reconnect = resume, not reload. Presentation prefs stay on the client.
- **Approval** — an object with id, chat, run, call, question and options.
  Decided by id, idempotent, persisted across restarts.
- **Gate** — the same shape as an approval, for a peer-message direction the
  user holds (REQ-AG-45). Persisted until decided.
- **Escalation** — a durable note an agent raises for the human: instance, name,
  text, time (REQ-AG-43). Not a chat message.
- **Spend ceiling** — a per-agent-instance lifetime budget (tokens, dollars or
  both) that stops its model calls when reached (REQ-AG-46, AG-47).


Go sketch (types only, no implementation):

```go
type WorkspaceID, ChatID, RunID, ApprovalID, ClientID string

type Chat struct {
    ID        ChatID
    Workspace WorkspaceID
    Journal   *Journal        // single writer, source of truth
    Charter   *Charter        // includes plan
    Cwd       string          // working directory of this chat (REQ-WS-11)
    Queue     []Turn          // durable, survives restart
    Watches   []Watch
    Approvals map[ApprovalID]*Approval
    Budget    ContextBudget
    Model     ModelRef        // zero means: resolve from definition/Settings
    Lineage   Lineage         // set only for agents
}

type Run struct {
    ID       RunID
    Chat     ChatID
    Turn     TurnID
    State    RunState         // queued|running|waiting_approval|waiting_input|done|failed|stopped
    Model    ModelRef         // resolved at start; later changes apply to the next turn
    Tools    ToolGrant        // resolved at start from definition + instance (REQ-AG-5)
    Mode     ApprovalMode     // definition mode for agents, conversation mode otherwise
    Cancel   context.CancelFunc
    Tools_   *ToolSet         // processes owned by this run
    Timing   *TurnTiming
    Started  time.Time
}


type Supervisor struct {
    mu     sync.Mutex
    chats  map[ChatID]*Chat
    runs   map[RunID]*Run
    events *EventLog          // per-chat seq + filtered fanout
    sched  *Scheduler
    limits Limits
}
```

Every supervisor method takes ids:

```go
func (s *Supervisor) Start(chat ChatID, t Turn) (RunID, error) // enqueue; scheduler starts
func (s *Supervisor) Steer(run RunID, text string) error
func (s *Supervisor) Stop(run RunID) error
func (s *Supervisor) Decide(a ApprovalID, allow bool) error
func (s *Supervisor) Snapshot(chat ChatID, since uint64) (Snapshot, error)
func (s *Supervisor) Log(chats []ChatID, since map[ChatID]uint64) (<-chan Event, error)
```

No method without a subject. There is no `Current()`, no `View()`, no
`SetActive()`. That is the design rule; the compiler keeps it.

## Invariants

| # | Invariant |
| --- | --- |
| I1 | No ambient subject. Every operation names workspace, chat, run or approval. |
| I2 | Every event carries `chat`; live events carry `run`; `seq` is gap-free per chat. |
| I3 | Transport filters by subscription. Handlers never filter events. |
| I4 | One chat = at most one active run. Parallelism is across chats, not inside one. |
| I5 | A client may subscribe to N chats, reconnect with cursors, and never reload. |
| I6 | Stop, steer and approve address an id. "The current one" does not exist. |
| I7 | Restart rebuilds every chat and marks every interrupted run, not one. |
| I8 | A run owns its tool processes, approvals and timings. Shared runtime (model client, MCP, skills, shares) is read-mostly and never run-mutated. |
| I9 | Ordering is per chat only. No code assumes a global order across chats. |
| I10 | A client-local default (last workspace, focused chat) lives in client config and is never read by the supervisor. |

I4 is the deliberate limit: two runs in one journal would interleave a
conversation and make the transcript unreadable. A fork is a new chat
(branching), not a second run.

## Constraints from the requirements set

The full pass is [parallel-harness-requirements-check.md](parallel-harness-requirements-check.md)
(302 requirement IDs). These rules shape the model and are not optional:

- **Working directory per chat** (REQ-WS-11). Only that chat's run mutates it.
  The workspace root is the inside/outside policy boundary (REQ-WS-8); a removed
  directory falls back to the root with one notice (REQ-WS-12).
- **Restart policy per chat kind** (REQ-WS-15). A workspace chat continues on its
  own; an agent chat waits for a human. An interrupted tool call is closed as
  `INTERRUPTED` and never replayed.
- **Model precedence** (REQ-TM-1..5, REQ-AG-24, AG-25). Workspace chat: thread
  choice over Settings. Agent chat: instance over definition over Settings, with
  no picker there. A run keeps the model it started with; changing another
  chat's model is allowed while a run continues.
- **Approval mode source** (REQ-AG-27, AG-29, AG-40). Definition mode for
  agents, conversation mode for workspace chats. Auto refuses instead of asking;
  a reviewer outage asks a human *who is present*. Presence means a subscribed,
  attentive client, never "the view" (REQ-IA-1 uses the same signal).
- **Tool grant per run** (REQ-AG-5, AG-7, AG-8). Resolved at start from
  definition and instance, because two parallel runs hold different grants.
- **Escalations and spend ceilings** (REQ-AG-43, AG-46, AG-47): durable objects
  per instance, children excluded from the parent ceiling, human chats uncapped.
- **Peer gates per direction** (REQ-AG-45): persisted, global, decided by id.
- **Peer wake per chat** (REQ-AG-39, revised 2026-12-06): a peer message is
  delivered to the chat it names and wakes it whether or not a client shows it;
  a chat that already runs picks it up in its next run; one peer wake until a
  human writes there. Loop protection, never a view rule.
- **Branch = new chat with lineage** and the charter revision of that point
  (REQ-CB-1..5). Force-fork on an agent chat means stop, then branch
  (REQ-CB-6). Files are never rolled back (REQ-CB-3).
- **A live call is pinned to its chat** (REQ-RT-4, RT-7); text during the call
  steers the call and the text model stays quiet.
- **Local provider, one call at a time** (REQ-WR-3); cloud providers are not
  serialized.
- **MCP tool sets are per chat** and leave with that chat's compaction
  (REQ-MCP-1); the scheduler and its limit are global (REQ-MCP-2..4).
- **Definition tests are a run profile** (REQ-ADT-2, ADT-5, ADT-7..9): temporary
  instance, scripted parties, simulated tool results.
- **Frozen presentation flags** (technical/02, 03): `--ui`, `--cli`,
  `--server`, `--listen`, `--connect`, `--access-secret` keep their meaning; the
  new verbs are additive.
- **`chat:<workspace>/<thread>` stays the canonical chat address** (REQ-WS-4,
  REQ-WS-5), read-only across workspaces, ambiguity names the candidates.

## Runtime

**Per-chat executor.** One goroutine owns a chat: it assigns `seq`, runs turns in
order, and is the only writer of the journal. No locking dance across handlers,
and the queue cannot be drained by two paths.

**Scheduler.** Ready chats are served round-robin under a semaphore
(`max_runs` global, optionally per workspace), so one long chat cannot starve
the others. Wake sources (watches, alarms, peer messages, autopilot) append
turns to a chat's queue; a single pump over all chats — never "the viewed one".

**Event log.** An append-only in-memory ring per chat plus the journal as the
cold store. `Event{Chat, Run, Seq, Kind, TS, Data}`. Subscribers get exactly
their chats' events from their cursor; if a cursor predates the ring, the
server replays from the journal. This replaces today's unordered broadcast that
every handler has to filter (`app.js:7111-7130`, `:4344-4348`).

**Transport independence.** One client interface, two transports:

```go
type Client interface {
    Snapshot(chat ChatID) (Snapshot, error)
    Start(chat ChatID, text string, mode Mode) (RunID, error)
    Steer(run RunID, text string) error
    Stop(run RunID) error
    Decide(a ApprovalID, allow bool) error
    Log(chats []ChatID, since map[ChatID]uint64) (<-chan Event, error)
}
```

`localClient` calls the supervisor in-process; `httpClient` speaks the API. The
REPL, the Web UI and the verbs are clients of the same interface, so there is no
second behaviour for "local vs remote" (`docs/cli-parity.md` currently
distinguishes two CLI surfaces).

## Wire contract

SSE frames are multiplexed, one stream per client:

```
event: chat
data: {"chat":"c3f2a","run":"r9c1","seq":118,"kind":"tool","ts":"…","data":{…}}
```

```http
GET /api/events?chat=c3f2a&chat=c8b07&since=c3f2a:118,c8b07:41
→ event: hello {client, subs, cursors, started_at}
→ event: chat  (frames, filtered server-side)
→ event: ping  (keepalive)
```

## API (resource-oriented, id-keyed)

```
GET    /api/workspaces                     POST /api/workspaces
GET    /api/workspaces/{ws}/chats          POST /api/workspaces/{ws}/chats
GET    /api/chats/{chat}                   DELETE /api/chats/{chat}
GET    /api/chats/{chat}/transcript?since= GET /api/chats/{chat}/charter
POST   /api/chats/{chat}/turns             {text, mode:"queue"|"steer"}
POST   /api/chats/{chat}/model             POST /api/chats/{chat}/watches
GET    /api/runs?chat={chat}               GET /api/runs/{run}
POST   /api/runs/{run}/stop                POST /api/runs/{run}/steer
POST   /api/approvals/{id}                 {allow: bool}
GET    /api/gates                          POST /api/gates/{id}      {allow: bool}
GET    /api/escalations                    POST /api/escalations/{id}/seen
GET    /api/agents                         POST /api/agents
POST   /api/agents/{id}/turns              GET/PUT /api/agents/{id}/ceiling
GET    /api/chats/{chat}/branches          POST /api/chats/{chat}/branches
GET    /api/clients/{id}                   PUT /api/clients/{id}/subscriptions
```

Removed by design: `/api/threads/switch`, `/api/session` (no implicit subject),
`/api/approve` keyed by thread, `/api/newchat` (parked-thread trick), `/api/stop`
(no view), `/api/context` and `/api/watches` (become `/api/chats/{chat}/…`).

Settings, skills, MCP and credentials stay workspace- or process-scoped; they are
not chat state and need no subject.

## Storage

```
~/.local/state/keimling/
  workspaces/<ws>/workspace.json
  workspaces/<ws>/chats/<chat>/chat.json        # title, model, lineage, agent flag
                                /journal.jsonl
                                /charter.json
                                /timings.jsonl
                                /watches.json
                                /approvals.json
  runtime/runs.json                              # crash markers, rebuilt on start
```

No `active_thread` file (`workspace.go:21`). "Last opened" is a client
preference (`gui-prefs`, CLI config). If a human wants "resume where I left off",
that is a client restarting with its stored subscription set — not server state.

## CLI

The CLI is a first-class client. `--connect` selects HTTP; without it the
supervisor starts in-process and the same client talks to it. One command set,
one output discipline, no `--cli` vs `--connect` behaviour split.

### Verbs (scriptable, `--json` on every read)

```
keimling serve [--listen addr]
keimling ls [-w ws] [--json]          # workspaces, chats, runs, what needs you
keimling ws  ls|new <path>|rm <ws>
keimling chat ls [-w ws]|new [-w ws] [--title t]|show <ref>|rm <ref>
              model <ref> <model>|log <ref> [-f] [--json]
keimling send <ref> "text" [--steer]
keimling stop <ref>
keimling approvals [--json]
keimling approve <ref> [--deny]
keimling run ls [--chat ref]|show <run>|stop <run>
keimling agent ls|new --name n [--recipe r]|send <ref> "text"|inbox <ref>|rm <ref>
keimling watch ls|add <chat> <kind> …|rm <id>
keimling wait <ref> [--timeout 600]   # exit code follows run state
keimling attach <ref>... [--follow]
```

**References.** Ids are short and stable (`c3f2a`). Resolution rules, in order:
the canonical address `chat:<workspace>/<thread>` (REQ-WS-4/5), exact id, unique
prefix, `@name` for agents, `#title` for chats, then a default from *client*
config. Ambiguity is an error that lists candidates — never a guess. `-w ws`
narrows before resolution. `chat:` refs stay readable across workspaces and
read-only there (REQ-WS-4).

The frozen presentation flags keep working unchanged (technical/02, 03):
`--ui`, `--cli`, `--server`, `--listen`, `--connect`, `--access-secret`. With
`--cli` the supervisor starts in-process and the REPL is its client; with
`--connect` the same client speaks HTTP; `--server` runs the supervisor with no
interactive client.

**`keimling ls`** is the operational view the Now tab is trying to be:

```
WORKSPACE  CHAT   TITLE               STATE    RUN   NEEDS
work       c3f2a  Fix the SSE leak    running  r9c1  —
work       c8b07  Nightly notes       waiting  r1de  approve: rm -rf build
home       c1ac3  Refactor CLI        idle     —     —
```

**Approvals** are listed with ids across all chats (`keimling approvals`),
decided by id (`keimling approve r1de --deny`), and listed in `--json` for
scripts and for an editor/agent wrapper.

**`keimling send`** from a second process starts or steers a run without any
terminal being attached. This is the property the current model lacks: sending
text is bound to "the session that is running".

### REPL = attached client

```
$ keimling attach c3f2a c8b07
work › c3f2a [2 running, 1 needs you]
work/c3f2a>
```

- The prompt shows workspace, focused chat and a badge for other subscribed
  chats. Typed text goes to the focused chat.
- `/ls`, `/open <ref>`, `/close <ref>`, `/focus <ref>`, `/new [--title]`,
  `/attach <ref>`, `/detach <ref>`, `/ws <ref>`, `/agent <ref>`, `/send <ref>`,
  `/stop [ref]`, `/approve <ref>`, `/deny <ref>`, `/follow`, `/json`, `/exit`.
- Switching is **client-local**: no journal move, no server call, no run
  interruption. This is the visible difference to today's
  `POST /api/threads/switch`, which mutates the session (`appserver.go:935-947`).
- Output from more than one chat is prefixed (`[c8b07] tool exec …`), so
  interleaved streams stay readable; `/follow <ref>` pins one chat.
- A foreign approval shows as one notice line with its id, never as a screen
  takeover. This mirrors the sidebar rule in the Web UI instead of inventing a
  second convention.

Tab completion completes refs (ids, `@names`, `#titles`) and slash commands, and
lists candidates on ambiguity.

## Web UI mapping

- A chat pane is a subscription. Opening a chat changes client state and adds a
  subscription; it sends nothing to the server except a snapshot read.
- Reconnect uses cursors, so a dropped stream costs frames, not a page reload
  (today: `started_at` mismatch forces a reload).
- **Now** becomes a workspace dashboard: one row per chat with its state, run,
  budget and watches, and the approvals queue with ids. Scope is explicit —
  either "this chat" or "all chats" — and each block declares its scope. The
  current mix of thread-scoped budget/watches/plan with workspace-scoped
  approvals/agents under one heading (`index.html:1318-1346`) disappears.
- The existing blocks keep their scopes, which the requirements already fix:
  context meter (REQ-SB-13, one answer shared with the Context tab), working
  agents (SB-14), approvals from every agent and every workspace thread of the
  open workspace (SB-15, deliberately cross-chat), watches of the chat on screen
  (SB-17), Timings (SB-16). Escalations (REQ-AG-43) and Gateways (REQ-AG-45)
  stay their own tabs, because both are global and both outlive a chat.
- Timings and growth events come with `chat` and `seq`, so they cannot land in
  the focused chat by accident (REQ-GL-1).

## Failure and restart

- A run crash leaves `state: failed` plus a notice row in the *chat's* journal;
  its tool children are reaped by run ownership. The queue stays intact.
- On start the supervisor rebuilds the registry from disk and marks every chat
  with an unfinished run. A workspace chat continues on its own; an agent chat
  waits for a human (REQ-WS-15). The open tool call is closed as `INTERRUPTED`
  and never replayed.
- Approvals are persisted per chat and stay decidable after a restart, by id.

## Limits, fairness, cost

- Concurrency: `max_runs` (global) and optionally per workspace; per chat
  always 1. Queue order is per chat; scheduling is round-robin. A provider that
  runs the model locally admits one call at a time; cloud providers do not
  (REQ-WR-3).
- Budget: context budget per chat; spend recorded per chat and globally, both
  readable, both addressable. An agent instance additionally carries a lifetime
  ceiling in tokens or dollars (REQ-AG-46).
- Model: resolved per chat from its kind — thread choice over Settings for a
  workspace chat, instance over definition over Settings for an agent chat
  (REQ-TM-1..5, REQ-AG-24/25) — and frozen into the run that started.

## What this deletes / keeps

Delete: `viewThread` (`appserver.go:43`), `busy`/`cancel`/`Control` (`:3947-3970`),
`threadIDsRunning`/`threadBusy` (`:3997-4030`), the shell-agent special cases,
`withThreadID`/`emitFork` (`:4176-4216`), `eventHub.Broadcast` as broadcast,
`active_thread` (`workspace.go:21`), `prewarmedThreads` (`:4148`), per-agent
worker and fixed "main" thread (`host.go:126-196`, `appserver.go:866`),
`eventsForThisView` and `currentThreadID` filtering (`app.js:4344-4348`).

Keep: journals as source of truth, charter/plan, watch files (moved under the
chat), approval persistence, the embedded Web UI, one binary with modes.

## Acceptance tests (the design's own criteria)

| # | Test |
| --- | --- |
| T1 | Two chats in one workspace run concurrently: each stream carries only its own `chat`/`seq`; snapshots match their journals. |
| T2 | No event without a subject — guaranteed by the emit type, asserted by a test over the log. |
| T3 | Two clients on different chats: each sees only its own subscription; the dashboard shows both, labelled. |
| T4 | Approve and stop by id while another chat runs. |
| T5 | Reconnect with cursors yields exactly the missed frames; no reload, no duplicates. |
| T6 | Restart with two running chats: both marked, both queues preserved. |
| T7 | CLI only: `chat new`, `send`, `wait`, `log` from a second process against a running server. |
| T8 | Steer into chat A while chat B starts a turn: no cross-delivery. |
| T9 | Supervisor refuses a second run for a chat (I4) — invariant, not convention. |

## Staged path (each stage shippable, no big bang)

1. **Contract.** Emit takes a subject; transport filters per subscription;
   `/api/events?chat=…&since=…`; client stops filtering. *Symptoms gone.*
2. **Registry.** One `Run` type for every chat, including the foreground;
   `busy`, lamps, stop and queue drain derive from it. *No shell specials.*
3. **Chats own their state.** `Chat` object with journal/charter/plan/queue;
   `Agent` keeps runtime only; stop cloning `Cfg`.
4. **Clients.** Subscription set + cursors; remove `viewThread`; old endpoints
   become thin adapters that require an explicit id.
5. **CLI.** Verbs and attached REPL land on the new API; `--cli`/`--connect`
   converge on one client interface.
6. **Delete** the adapters and the legacy fields listed above.

## Open decisions

- Naming: user-visible "chat" vs internal "thread". Pick one word in the API and
  UI; the journal format can keep `thread_id` for file compatibility.
- Whether a client may subscribe across workspaces (recommended: yes, the
  dashboard wants it; authorization stays per workspace).
- Whether agent definitions keep their own chat or reuse a workspace chat
  (recommended: an agent *is* a chat with lineage, so definitions are recipes,
  not objects).
- Retention of the event ring vs journal replay watermarks.
