# Agent loop, terminal, and supervision

## Terminal REPL

- Keimling runs as a direct interactive REPL: readable status output, stable
  input editing, Unicode and ANSI support, multiline input, and reliable cursor
  handling.
- Tab completion for slash commands completes unique prefixes, extends the
  shared prefix of several matches, and lists suggestions.
- Model output streams over SSE. Tool calls run only after a complete, valid
  model response has arrived. Independent reads and non-interactive commands
  from that response run together. A call that changes files, takes the
  terminal, or needs a decision still runs on its own. MCP calls share a
  scheduler with a saved cap and one-at-a-time stdio; see
  [mcp-calls.md](mcp-calls.md).
- A `Working…` status line shows elapsed time and estimated tokens per second
  where measurable; the final line reports actual usage and average rate. Hidden
  reasoning tokens are never presented as measured live throughput.
- Interactive shell commands run through a PTY with exclusive terminal
  ownership: the REPL and subprocesses never read `stdin` at the same time.
  Cancellation and return to the prompt are reliable.
- Approval prompts never swallow keyboard input and default to `[Y/n]`.

## Slash commands

| Command | Purpose |
| --- | --- |
| `/help` | Show help |
| `/status` | Model, provider, review and compaction models, context usage, actual token usage, runtime information, autopilot state, session details |
| `/mode`, `/mode ask\|auto\|yolo` | Show or switch the approval mode |
| `/compact`, `/compact <text>` | Run semantic compaction now, optionally with extra guidance |
| `/stop` | Interrupt active work while keeping plan and session |
| `/newchat` | Archive the conversation and start fresh |
| `/resume`, `/continue` | Resume unfinished work |
| `/autopilot on\|off` | Enable or disable supervision |
| `/voice` | Record audio; the transcript becomes an editable draft |
| `/exit`, `/quit` | Quit |

`/resume` and `/continue` resume unfinished work **without** adding an artificial
user message to the history. After an interruption, potentially non-idempotent
tool operations are not blindly retried; an unknown execution state is recorded
explicitly.

A run does not continue itself. When a model answer contains neither text nor a
tool call, the run ends there, even if the plan is still open. Keeping a task
going is the autopilot's job, and only when it is switched on.

A chat call sends an encrypted reasoning blob only to the provider and model
that produced it. Readable reasoning text still goes out. Switching back to
that model includes the blob again, unless that part of the active context was
already compacted away. When the switch leaves such a blob behind, the thread
shows that immediately. Historical Responses objects are normalised into valid
input items before resubmission — response-level metadata that the API rejects
is removed while tool-call relationships and valid reasoning content stay intact.

## Run outcomes in the chat

A run that stops, a failed tool, an autopilot decision, and a failed compaction
leave a line in the same transcript as messages and tool cards. Short lines stay
open. Long internal instructions stay collapsed. Reloading the thread shows them
again, and the next model call sees the same note. Token-rate progress stays on
the status line while the run is going. The CLI text stream is not copied into
the chat.

When the run goes idle, the Thinking rows and tool cards of that run close, so
what stays open is what the agent wrote to the user. Rows the user already had
open before the run keep their state, and a closed row opens again on a click.

A failed tool card is labeled Failed and stays collapsed. A tool interrupted by
Stop is labeled Stopped. The run itself adds the line `Stopped` or
`Run stopped: …`. In a chapter, those rows stay outside the “messages in
between” fold.

## Approval modes

| Mode | Behaviour |
| --- | --- |
| `ask` | Confirm write operations and system changes; protected paths and writes outside the workspace still ask |
| `auto` | Routine development work runs directly; everything else is judged by a separate review model; critical actions stay protected |
| `yolo` | No approval gate and no path check in the tool bodies; every tool may reach anywhere. Only for isolated environments |

The approval review asks the human before creating files outside the working
directory, including shell output redirection.

The same rules apply to every tool, not just to the file tools. A shell command
that names a protected path (`~/.ssh`, `~/.aws`, the gcloud credentials, the
keyrings, `/proc/self/environ`) forces approval exactly like `read_file` on that
path does, so `exec` is not the cheaper way around a rule.

In `auto` mode these run without asking, as long as they stay inside the
working directory and are not critical commands: reads, ordinary file edits
(`edit_file`, `write_file`), and formatters, linters, build, vet and
test runs such as `gofmt -w .`, `go vet ./...`, `go test ./...`, `golangci-lint run`,
`prettier --write .` or `git diff`. Redirections other than to `/dev/null`,
command substitution, pipes into shells, `cd ..`, deletions, `git commit`,
`git push`, `make install` and similar remain subject to review. The hard floor in
`forceApproval` still applies to every call before anything is auto-approved.

Before any approval question, Keimling prints what would happen: the tool line
names the affected path, and file edits show the old/new preview above the
`Approve? [Y/n]` prompt. Approval reasons are specific, for example
`modifying existing file` or `write outside working directory`.

While the review model decides, the tool card reads `Reviewing`, and the card
shows the measured review time once the gate is done, so review time and run
time stay apart. A call waiting for a human reads `Awaiting approval`.

A failed review call is retried twice with a short pause before it counts as an
outage. On an outage the call becomes a question to the user. A live realtime
call and a run with nobody to answer refuse instead, so an unattended run still
ends safely.

## Autopilot

- Autopilot monitors task progress, makes intermediate decisions, and can restart
  unfinished work without ever bypassing safety approvals.
- `--max-steps` (default 200) limits API rounds **per agent block**, not per
  whole autopilot task. After the limit, autopilot may start another block of the
  same size after supervision.
- Up to 200 supervision decisions are allowed in total across automatically
  started blocks; `/stop` stays effective at all times.
- Repeated identical results and repeated identical failures stop supervision
  and hand control back to the human.
- The supervisor is an AI, not the user. Its instructions can steer strategy but
  never grant approvals or authorize sensitive actions. The approval mode
  (`ask` / `auto` / `yolo`) is separate from the supervisor prompt.
- Settings can replace the whole supervisor prompt. A thread can replace that
  again. An empty text cannot be saved. Reset in Settings returns to the
  built-in prompt. Reset on the thread (Sidebar → Instructions) drops
  the thread text so later global edits apply again. A thread with no saved
  text follows the global prompt live.

## A restart continues the run

A running chat writes `running.json` next to its journal. The next process finds
that marker, closes the tool calls the stop left open with
`INTERRUPTED: … execution state is unknown`, and queues one wake for the thread.
The wake names the restart and asks for inspection, so a side-effectful command
is not replayed blind. A marker whose journal shows a finished task is stale and
only gets removed. An agent instance keeps its own queue and wake loop.

## Workspace instructions

Sidebar → Instructions also holds one text per workspace, stored in that
workspace's `meta.json`. It is part of the system prompt of every chat in the
workspace — a fresh thread, another model, a restarted process — and appears
there as a "Workspace instructions from the user" block after the working
directory. It is not per thread, so editing it changes every chat in that
workspace on its next request. Clearing the field removes the block. A chat in
another workspace never sees it. Settings → a model's Instructions are separate:
that note is added only when that model answers a call.

## Thread chat model

The composer model is the main chat model for the open thread. A thread with no
saved choice uses the Settings default (active provider and its active model),
including after that default changes. Choosing any other saved model keeps that
pair when Settings change. Choosing the pair Settings currently use clears the
thread choice. Reasoning and context limit come from the model in effect; a
model with no context limit still uses the global fallback. A run already
started keeps the model it started with. The next sent message uses the new
choice. Compaction and the balanced and deep delegates stay on their Settings
models. Approval review, the output filter, autopilot supervision, the fast
delegate, and the external web search follow the auxiliary model or this chat
model (next section). A delegate call that looks at an attached image uses the
chat model that can see, and that call does not include the conversation.

## Auxiliary model for side tasks

Approval review, output filtering, autopilot supervision, the fast delegate, and
the external web search share one model: the *auxiliary model*. Settings → Side
tasks offers a saved provider's models plus the empty choice "Use the chat
model"; the value is stored as `auxiliary_model` in `config.json` and can also be
set with `--auxiliary-model`.

- Empty means each of those tasks uses the chat model of its run: the model the
  open thread chatted with when the run started, otherwise the Settings model.
  A chat on a cheap or local model therefore keeps its side tasks on that same
  endpoint.
- A saved value applies to the next side task without a restart and to later
  runs. It does not rewrite a chat call.
- Precedence is explicit flag first (`--review-model`, `--autopilot-model`,
  `--delegate-fast-model`), then `auxiliary_model`, then the chat model. One
  field serves all five tasks: the approval review has no separate saved model,
  and the only per-task overrides are those flags. The balanced and deep
  delegates keep `--delegate-balanced-model` and `--delegate-deep-model`.
- A saved auxiliary model that no configured provider offers never stops
  startup or a run: the task falls back to the chat model and the transcript
  says so once.
- Agent instances and workspace threads read the same setting from
  `config.json`; a worker has no flags, so its side tasks use the auxiliary
  model or that worker's chat model.
- The model decides the endpoint, not the process. Each side task resolves the
  client for the model it names (`sideClient`), then speaks that endpoint's wire
  format (`respondFamily` for a chat call, `oneShot` for an instruction with one
  answer). A side model on a provider with a different URL or format is
  therefore reached at its own URL in its own format. Voice transcription is
  the one exception: it uses the vendor's `/audio/transcriptions` path, chosen
  by the voice provider profile.

## Peer messages

An agent talks to another agent or to a workspace thread with `message_agent`.
The text lands as a `keimling_peer` item in the target's journal. A peer
message wakes the chat it names, whether or not any client shows that chat
(REQ-AG-39). An idle chat starts one run with the text `[From <name>] <body>`,
so the run and the transcript show a peer message and not user text. A chat
that is already running stores the message for the run in flight; when that run
ends, one run carries every message stored meanwhile, each in the same
`[From <name>] <body>` form, so nothing waits for the user to type. Queued
watches and job-finish wakes are not held until the run ends: `Agent.Run` pulls
them through the `TakeWakes` hook after the current model round and adds them to
the transcript before the next request, while the transcript still shows their
role (`[Watch]`, peer message, and so on). A live
realtime call keeps its own delivery, and stored messages wait for it to end.
One peer message wakes a chat at most once until the human writes in that chat,
so two agents cannot answer each other forever; the brake is per chat, and a
human turn in one chat does not re-arm another. A wake that cannot start leaves
the stored message in place and does not report an error to the sender, so the
sender does not retry.

## Delegation

`delegate` solves one bounded, self-contained reasoning task with an independent
model that has no tools and no access to the main conversation. It is meant for
isolated reviews, extraction, synthesis, and second opinions. Results are
unverified evidence, not approvals, and no secrets are passed to it. An attached
image stays as a path in the conversation. Interpreting it is a delegate call
with that path and the user's question in the user's words, plus earlier
conversation that question depends on. The picture is sent only on that call,
and the conversation keeps the text answer. Another question uses the same path
again.

## Starting an agent in the background

`spawn_agent` and `spawn_team` start instances without taking the view. The host
creates the instance and leaves its attached target as it was, so the user stays
in the chat they were reading. The new instance shows up in the sidebar and
opens on a click. The tool result says so as well, because the calling model
would otherwise describe a switch that did not happen. A task passed to the
start is queued on the new instance, and the host wake loop starts the worker
for it, so nothing waits for a click. A start may also name the
directory the new instance works in (`path`), which is how a developer agent
gets its own git worktree; the workspace the call came from stays in its ACL, so
the sidebar entry and contact discovery keep working. Messaging the instance
works the same way: `message_agent` starts its worker when a line is waiting.

## Unit activity state

A **unit** is a chat thread or an agent instance. One computation,
`unitActivityState` in `src/activity_state.go`, decides what it is doing, with
three values and the precedence active > waiting > inactive:

- **active** — a run/turn executes a model or tool step for the unit, **or** a
  background exec job started by that unit is still running (even after the turn
  that started it ended). A job of another unit does not count.
- **waiting** — nothing executes, but something will wake the unit: a queued
  message, a due alarm, a wake-capable watch, or a pending approval
  (Needs-you). `unitWaitKind` names the reason in that order
  (`message`, `alarm`, `watch`, `approval`).
- **inactive** — neither. Wakes held (`paused`) is not a fourth state: the
  agent board phase keeps "paused", and a paused unit is inactive because
  nothing will wake it until it is resumed.

Every consumer derives from that one function instead of keeping its own busy
flag: `/api/health` (`state`, plus additive `activity` and `waiting`),
`/api/session` (`state`, `busy` = active, `background_busy` = another chat is
active, plus `activity` and `waiting`), `/api/threads` (`state` and the
`waiting` map, worker, host and agent-instance paths), `/api/agents/instances`
(`busy`, `running`, `phase`, `waiting` and the additive `state` field), the
host `workerPulse` / `workersBusy`, the overview and the web UI lamps and
labels. An agent worker reports its own three-way state in `/api/health` so the
host reads the worker's computation instead of re-deriving it. The older `state`
fields keep their `running` / `idle` wire values (running only while active);
the new `state` field on `/api/agents/instances` carries `active`, `waiting` or
`inactive` and is what the supervisor reconciler can read instead of `busy`.
`running_threads` still lists only threads a run holds, so the sidebar lamp is
green only while a run holds the thread and yellow while it waits.
