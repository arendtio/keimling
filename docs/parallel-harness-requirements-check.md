# Requirements check against the parallel-harness design

Question that triggered this: were the existing requirements actually tested
against [parallel-harness-design.md](parallel-harness-design.md)? Not before
this pass. This is the pass.

Method: every requirements file was read. 28 of 45 files were read in full
(client/server, workspaces, agents, thread model, run events, workspace runs,
realtime call, sidebar, branches, composer, idle attention, agent overview,
autopilot, watches, scenarios, definition tests, artifact panel, parallel tools,
MCP context, background tools, growth logo, compaction, process model, HTTP API,
auth, modes/attach, agent user stories). The remaining 17 (providers, credentials,
skills, plugins, DataLang, themes, screen, camera, file preview, encrypted
reasoning, platform, low-context, chat files, delegate, exec, settings dialog,
remaining user stories) were swept for the concepts this design changes —
session, thread/chat switch, view/attachment, event stream, CLI, process/worker,
parallelism — and checked for incidental conflicts.

Total: **302 requirement IDs** in 45 files. Result:

| Verdict | Meaning | Count |
| --- | --- | --- |
| Supported | The design satisfies it as written | 282 |
| Design gap | Requirement is fine, the design was missing it | 18 |
| Conflict | The requirement encodes the old single-view model | 0 (+2 wording) |

REQ-AG-39 was revised on 2026-12-06 at the user's request, so the one conflict
this pass found is closed (see below).

The 18 gaps are now part of the design (section "Constraints from the
requirements set"). One requirement conflicts behaviourally and needs a revision
by the owner; two more need wording updates in requirement/technical docs.

## Requirement groups and verdicts

| Group | IDs | Verdict |
| --- | --- | --- |
| Client/server, process model, flags | REQ-CS-1, PLAT-*, US-01..06 | Supported. The one-process rule (REQ-WS-7) is what the design builds on. Frozen flags stay; the new verbs are additive. |
| Workspaces and threads | REQ-WS-1..15 | 4 gaps (G1 chat reference, G2 per-chat cwd, G3 restart policy, G4 workspace instructions are workspace-scoped). |
| Agent definitions and instances | REQ-AG-1..47 | 6 gaps (G5 approval-mode source, G6 escalations + spend ceiling, G7 gateways, G8 peer wake bound, G17 tool grants per run, G18 definition tests). Else supported. |
| Thread model | REQ-TM-1..5 | 1 gap (G4 model precedence; changing a chat's model while another runs). |
| Visible run outcomes | REQ-VE-1..16 | Supported; the design's mandatory event subject is what makes the collapsed-row state reloadable per chat. |
| Workspace runs | REQ-WR-1..9 | 1 gap (G10 local model runs one call at a time). REQ-WR-8 mentions a workspace worker; wording only. |
| Realtime call | REQ-RT-1..8 | 1 gap (G9 call pinned to its chat, text steers the call). REQ-RT-7's "nothing else opens" needs wording. |
| Sidebar / Now | REQ-SB-1..17, REQ-AG-43, AG-45 | 1 gap (G14 keep the blocks and their scopes). The requirements already demand explicit scopes: SB-15 cross-chat approvals, SB-17 chat-scoped watches, SB-13 shared context answer. |
| Chat branches | REQ-CB-1..6, technical/08 | 1 gap (G11 branch = new chat with lineage; force-fork = stop then branch). |
| Composer / drafts | REQ-CW-1..11 | Supported; REQ-CW-10 (draft per chat) is client state, as the design says. |
| Idle attention | REQ-IA-1..2 | Supported; needs the per-chat idle event (G20). |
| Agent overview | REQ-AO-1 | Supported. |
| Autopilot | REQ-AP-1..8 | Supported; per-chat text fits the Chat object. |
| Watches | REQ-WC-1..11 | Supported; watches already belong to a chat and the design keeps that. REQ-WC-11's active/inactive predicate stays. |
| Definition tests | REQ-ADT-1..16 | 1 gap (G18 test run = run profile with scripted parties and simulated tool results). |
| Scenarios | REQ-SC-1..21 | Supported; SC-20 (parallel scenario runs) lives outside the server. |
| MCP | REQ-MCP-1..9 | 1 gap (G16 loaded tool sets per chat, scheduler global, per-server stdio serialization). |
| Parallel tools, background tools | REQ-PT-1..2, REQ-BG-1 | Supported; concurrency is per run. |
| Growth logo | REQ-GL-1..2 | Supported; needs the per-chat growth event (G15). |
| Compaction | technical/05 | Supported; charter and compaction belong to the Chat. |
| Artifacts, files, screen, camera, themes, skills, plugins, DataLang, providers, credentials, settings, encrypted reasoning, file preview, delegate, exec | REQ-AR, CF, SS, CAM, TH, SK, PL, DL, PM, CB(cred), SET, ER, RF, DD, EX | Supported, no change. These are settings, tools or panels; the design changes neither their data nor their APIs, only that workspace/process scope is not chat scope. |

## The 18 design gaps (now in the design)

- **G1** Canonical chat address `chat:<workspace>/<thread>` (REQ-WS-4, REQ-WS-5)
  is kept; cross-workspace reads stay read-only and ambiguity names candidates.
- **G2** Working directory belongs to the Chat; only its run mutates it
  (REQ-WS-11). Workspace root is the policy boundary (REQ-WS-8); a removed
  directory falls back to the root with one notice (REQ-WS-12).
- **G3** Restart: a workspace chat continues on its own, an agent chat waits for
  a human; the open tool call is closed as `INTERRUPTED` and not replayed
  (REQ-WS-15).
- **G4** Model resolution: workspace chat = thread choice over Settings
  (REQ-TM-1..5); agent chat = instance over definition over Settings, no picker
  (REQ-AG-24, AG-25). A run keeps the model it started with; another chat's run
  does not block the change.
- **G5** Approval mode source: conversation mode for workspace chats, definition
  mode for agents (REQ-AG-27); auto refuses instead of asking and the run
  continues (REQ-AG-29); a reviewer outage asks a human who is present
  (REQ-AG-40) — presence is explicit, not "the view".
- **G6** Escalations are durable objects with their own tab (REQ-AG-43), and
  every agent instance has a spend ceiling for its lifetime, children excluded,
  human chats uncapped (REQ-AG-46, AG-47).
- **G7** Gateways: per-direction peer inspection with persisted held messages
  (REQ-AG-45) — a second kind of gate beside tool approval.
- **G8** Peer wake is per chat, not per view: a peer message wakes the chat it
  names whether or not a client shows it; one wake per chat until a human writes
  (REQ-AG-39, revised 2026-12-06).
- **G9** A live call is pinned to its chat; text during the call steers the call
  and the text model stays quiet (REQ-RT-4, RT-7).
- **G10** A local provider runs one call at a time; cloud providers are not
  serialized (REQ-WR-3). Limits are per provider, with a global cap.
- **G11** A branch is a new chat with lineage and the charter revision of that
  point (REQ-CB-1..5); force-fork on an agent chat = stop, then branch
  (REQ-CB-6); files are never rolled back (REQ-CB-3).
- **G12** Frozen presentation flags stay: `--ui`, `--cli`, `--server`,
  `--listen`, `--connect`, `--access-secret` (technical/02, 03, REQ-CS-1).
- **G13** Auth stays one shared access secret with no roles (technical/04).
  Client identities are for subscriptions and presence, not authorization.
- **G14** The Now view keeps its blocks and their declared scopes: context meter
  (SB-13), working agents (SB-14), cross-chat approvals (SB-15), chat watches
  (SB-17), Timings (SB-16), Escalations (AG-43), Gateways (AG-45).
- **G15** Growth events carry the chat (REQ-GL-1).
- **G16** MCP tool sets are per chat and leave with that chat's compaction
  (REQ-MCP-1); the scheduler and its limit are global (REQ-MCP-3), one stdio
  server serialized (REQ-MCP-4), a tool program approved once before it starts
  (REQ-MCP-2).
- **G17** Tool grants are resolved per run from definition and instance
  (REQ-AG-5, AG-7, AG-8), because two runs in parallel can hold different grants.
- **G18** A definition test is a run profile: temporary instance, scripted
  parties, simulated tool results (REQ-ADT-2, ADT-5, ADT-7..9).
- **G19** Scenario runs keep their own configuration copies and run in parallel
  outside the server (REQ-SC-19, SC-20).
- **G20** The idle transition is an event with a subject, so the client can
  notify per chat (REQ-IA-1).

## Resolved: REQ-AG-39 revised (2026-12-06)

The one behavioural conflict found in this pass is closed. At the user's request,
`requirements/features/03-agents.md:479-487` now says that a peer message is
delivered to the chat it names and wakes that chat whether or not any client
shows it; a chat that is already running carries the message into its next run;
one peer wake per chat until a human writes; never a second concurrent run; no
view change; the sender still gets success.

What this removes: the `attached` gate before `wakeAttachedThreadForPeer`
(`appserver.go:3725-3730`) and the process-wide `s.peerWoken` flag
(`appserver.go:3884-3895`). Both become per chat when the design is built.

Why it is safe: the dropped view gate was an implicit spend brake. The explicit
brakes remain in the requirement set — per-direction gates (REQ-AG-45),
per-instance spend ceilings (REQ-AG-46), and the one-per-human-turn bound.

## Wording revisions (no behaviour change)

- **REQ-RT-7** says another thread, agent or workspace "opens only after hang
  up". The call is pinned to its chat and pane; a second client or pane showing
  another chat is not the failure the requirement describes. Revise to "the call
  stays bound to its chat; that pane does not switch until hang up".
- **REQ-WR-8** and `technical/02-process-model.md` still speak of a workspace
  *worker* that starts after the window. REQ-WS-7 already retired the process
  per workspace; the design removes the worker too. Keep the startup ordering
  rule ("the window exists before the UI attaches"), drop "worker".
- **`technical/03-http-api.md`** documents `/api/session`, `/api/threads/switch`,
  `/events` and unscoped SSE event types. The design replaces them; that
  document needs a v2 section plus the adapter note, or it will contradict the
  implementation.

## What is still unverified

- I did not run the test suite; this is a reading of the requirement text, not
  of the product's behaviour against it.
- 17 files were swept by concept, not read line by line (listed above). A
  conflict hiding in one of them would most likely be about settings scope, and
  those are workspace- or process-scoped by both design and requirements.
- The fit criteria were checked as claims about behaviour. Where a requirement
  names a control (a button, a footer), the design only fixes the data behind
  it; the control itself stays a UI decision.
