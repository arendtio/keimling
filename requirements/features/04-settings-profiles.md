# Feature: Settings profiles (connections & model providers)

## Intent

Settings keep separate catalogs for **how the UI reaches Keimling** and **how Keimling calls LLM APIs**.

Per-thread model picking is [REQ-TM-1](08-thread-model.md). This file only covers the Settings catalogs and the global default.

## Connection catalogs (hybrid)

Three layers in Settings → Backend:

1. **Currently connected** — this page’s Keimling (session status). Continue resumes here.
2. **My connections (this machine)** — client address book in `~/.config/keimling/connections.json` (same file for GUI + CLI). Editable; Continue navigates/reloads to that endpoint.
3. **On this server** — profiles stored on the **connected process** (`gui-prefs.json` `connections[]`). Editable; Continue may navigate to them. **Adopt into the client book only when the user actually connects** (not bulk copy).

Switching always uses the existing Continue path (navigate or local resume/relaunch). No parallel multi-server UI.

### Client book (`connections.json`)

- Path: next to `config.json` under the config directory (default `~/.config/keimling/connections.json`).
- Fields: `id`, `name`, `kind` (`remote` for saved servers; optional local desktop target via UI action), `url`, `access_secret`, plus `active_id` for last chosen remote.
- Desktop WebView reads/writes this file via native bridge even when the page origin is a remote agent.
- Browser without bridge: `localStorage` fallback (not shared with CLI).
- Local agent HTTP: `GET`/`PUT` `/api/client-connections` against the process whose config dir owns the file.
- CLI: `--connect <url|name|id>` resolves names/ids from this file; legacy `gui-prefs` `connect` still seeds/migrates.

### Server book (`gui-prefs`)

- Process-local `connections[]` + `active_connection_id`, with legacy `connect` / `access_secret` mirrored for compatibility.

## Model providers

Stored in process `config.json`:

- List of providers: id, name, base_url, api_key (optional), model, reasoning.
- `active_model_provider_id` selects the live provider.
- Active provider is **mirrored** into legacy `api.base_url` / `api.key` / model so workers and CLI keep working.
- On load, if the list is empty, synthesize one provider from legacy `api` fields.

## Settings UI

| Tab | Content |
| --- | --- |
| Backend | Current + client book + server book; Appearance |
| Models | Provider list + edit; OpenAI services; Behaviour |
| Skills / MCP | Unchanged |

Save on Models applies providers + behaviour to the attached agent process.

## REQ-SET-1 Settings can be closed from the corner, and saving leaves the dialog

- **Bin:** explicit requirement
- **Statement:** When Settings is open, a close control in the top-right of the dialog shall dismiss it without saving. A successful save of the model settings shall close the dialog. A failed save shall leave it open and show the error.
- **Origin:** User, 2026-11-04 (quote: "wenn ich die Settings öffne, ich da eigentlich nur über den Cancel-Button rauskomme" and "irgendwo in der Region oben rechts noch 'n Button zum Schließen" and "wenn man auf Speichern klickt, er den Dialog nicht schließt").
- **Rationale:** The dialog is a temporary layer over the chat. Leaving it should be visible at the corner, and a finished save should return to the chat.
- **Fit criterion:** Opening Settings shows Close at the top right. Close returns to the chat and does not write model settings. Save model settings returns to the chat after the server accepts them. A rejected save stays on Settings and shows the error.
- **Priority:** shall
- **Status:** confirmed

## REQ-SET-2 The settings dialog stays inside its width

- **Bin:** explicit requirement
- **Statement:** The settings section that lists where this UI connects shall be named Backend. The settings dialog shall be wide enough for its sections, and a long entry in a section shall stay inside the dialog.
- **Origin:** User, 2026-11-12 (quote: "den würde ich, glaube ich, in Backend umbenennen wollen, weil die Models sind ja auch häufig 'ne Connection nach außen" and "den Settings-Dialog können wir in Summe einfach 'n Tick breiter machen" and "hatte ich 'n Plugin drin und dann war das Plugin inhaltlich so breit, dass es einfach den Dialog überschrieben hat" and "der Dialog sich in seiner Breite anpasst und nicht aus der Breite ausbricht").
- **Rationale:** Backend names the place that reaches a Keimling and, beside it, the models that reach outward. A long plugin path is content of the dialog, not a reason for the dialog to leave the screen.
- **Fit criterion:** The first settings section is labeled Backend and still lists the current connection, this machine's connections, and the server bookmarks. The dialog is wider than before and stays within the window. A plugin row whose command is a very long path wraps or scrolls inside the dialog, and the dialog's box does not grow past its width.
- **Priority:** shall
- **Status:** confirmed

## REQ-SET-3 Settings covers the page

- **Bin:** explicit requirement
- **Statement:** The settings dialog shall cover the whole page, including the header.
- **Origin:** User, 2026-11-21 (paraphrase: the settings dialog should lie over the entire page, because it currently sits behind the header).
- **Rationale:** A dialog that leaves the header in front looks like part of the page is still the chat, and the header controls stay reachable while settings is open.
- **Fit criterion:** With Settings open on a narrow window, the dialog's backdrop covers the header. A point on the header hits the dialog, not the header button underneath. Closing Settings shows the header again.
- **Priority:** shall
- **Status:** confirmed

## REQ-SET-4 Model-request tracing is one global switch

- **Bin:** explicit requirement
- **Statement:** Keimling shall offer one tracing setting, off by default, that writes the exact JSON request body sent to a model provider, and it shall apply to every workspace and agent instance rather than to the open chat. The setting shall name a directory for the dumps, defaulting to `~/.local/share/keimling/trace`, and an optional match expression.
- **Origin:** User, 2026-12-04 (quote: "dann hätte ich gerne tools, damit ich über einen Chat, global einen hoch einrichten kann, der alle workspaces betrifft" and "ich würde das feature gerne in settings aktivieren können (default off). Und das Verzeichnis mit den dumps sollte aber irgendwo in .local/share/keimling oder so sein").
- **Rationale:** A wrong tool call is diagnosed by comparing what was sent, not by trusting what the process believes it built. Because a restart changes the process state, the record has to come from the transport, and it has to exist for chats in other workspaces too.
- **Fit criterion:** With tracing off, no file appears in the trace directory. With it on, the next chat request writes one JSONL record into a directory named after the chat, holding byte for byte the body the provider received and the text the model produced. The switch flipped in one workspace applies to a chat in another, and to a running agent instance. The directory and the match expression are settable and survive a restart.
- **Priority:** shall
- **Status:** implemented (src/trace.go, src/thread_model.go)

## REQ-SET-7 Tracing keep count is configurable in Settings

- **Bin:** explicit requirement
- **Statement:** The tracing setting shall include a per-chat keep count, defaulting to 0, settable in Settings (and the `tracing` tool). Zero shall keep every record; a positive number N shall keep only the newest N recorded calls per chat, dropping older records after a write.
- **Origin:** User, 2027-01-01 (quote: "und ich hätte das gerne eine stellbar in den settings, also per default auf 0 aber man sollte eine zahl eintragen können die sagt wie viele traces behalten bleiben sollen").
- **Rationale:** A tool loop is visible only in the calls that led to it, and an always-on trace must stay bounded without forcing a hard-coded limit; 0 preserves full history for diagnosis, a positive value bounds disk use.
- **Fit criterion:** The Settings snapshot and saved config report `trace_keep` (default 0), a negative value is refused and changes nothing, and zero is an accepted save. With keep 100, after 105 recorded calls `trace_log` reports 100 entries, entry 1 is call 105 and entry 100 is call 6, and the trace directory holds 100 record files. With keep 0, all 105 calls remain.
- **Priority:** shall
- **Status:** implemented (src/trace.go, src/appserver_settings.go, src/webui/index.html, src/webui/assets/app.js, src/trace_test.go)

## REQ-SET-5 The match expression says what it matches against

- **Bin:** explicit requirement
- **Statement:** The trace match expression shall be a Go (RE2) regular expression, and the settings text and the tool description shall state that it is tested against the text the model produced — the visible answer, the reasoning text, and every tool call as its name followed by its raw JSON arguments, joined by newlines — that it is an unanchored substring match, case-sensitive unless the expression says `(?i)`, and that `.` does not cross a newline unless it says `(?s)`. An empty expression shall record every request; with an expression, a request shall be recorded only when its own answer matches, and a request that failed without an answer shall not be recorded at all. An invalid expression shall be refused and not saved.
- **Origin:** User, 2026-12-04 (quote: "Wichtig ist, dass wenn ich sage ich möchte für das tracing einen match expression einbauen, dass dann die beschreibung ausreichend präzise ist, dass der expression auch wirlich dann matched").
- **Rationale:** An expression the reader and the writer disagree about records nothing, which is worse than recording too much: the failure is silent.
- **Fit criterion:** A saved expression `project_update` records a call `mcp__Operations__project_update_status {...}` even though the name is only part of the line, and drops an answer whose text does not contain it. `Project_Update` drops the same call. `([unclosed` is refused with the compile error and leaves the saved value unchanged.
- **Priority:** shall
- **Status:** implemented (src/trace.go, src/trace_test.go)

## REQ-SET-6 A recorded request is found from a chat reference

- **Bin:** explicit requirement
- **Statement:** A tool shall list and return the recorded requests of a chat named as `chat:workspace/thread`, or of the current chat when no reference is given, so that "something went wrong there" leads to the request that was sent.
- **Origin:** User, 2026-12-04 (quote: "dann soll es über Tools möglich sein, dass wenn ich auf einen Chat verweise und sage dort ist etwas schiefgelaufen, dass dann das richtige log gefunden werden kann").
- **Rationale:** The dump is useless if finding the right file needs the workspace id and thread id by hand.
- **Fit criterion:** `chat:keimling/Review` resolves through the workspace and thread name to the same file the chat writes, and the reply names that path. Entry 1 is the newest request and returns the body in full. An unknown workspace or thread names the choices instead of returning an empty file.
- **Priority:** shall
- **Status:** implemented (src/trace.go, src/trace_test.go)
