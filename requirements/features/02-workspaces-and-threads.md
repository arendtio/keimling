# Feature: Workspaces and Threads

## Intent

Keimling work is organized by **workspace** (a filesystem root + side data) and **thread** (a conversation inside a workspace). Workspaces, their threads, and agent instances run in the one process that serves the UI (REQ-WS-6, REQ-WS-7). A session in a workspace starts in that workspace's directory, and tools are still judged inside or outside that directory (REQ-WS-8). Each thread keeps its own working directory after that (REQ-WS-11). A command still runs when that directory was removed; it falls back to the workspace root and says so once (REQ-WS-12).

No backward compatibility with pre-workspace session paths is required.

## Concepts

| Term | Meaning |
| --- | --- |
| **Host** | The process that serves the Web UI and runs the workspaces and agent instances. |
| **Worker** | Retired by REQ-WS-7. A workspace is not its own operating-system process. |
| **Attach** | Which workspace or agent the UI is showing. |
| **Thread** | One journal/charter conversation inside a workspace. |
| **Global workspace** | Built-in workspace `id=global`, root=`$HOME`, always present. |
| **Side data** | Artifacts, thread journals, workspace meta — **not** inside the git repo. |

## Storage (XDG)

```
~/.config/keimling/          # configuration only
  config.json
  gui-prefs.json
  mcp.json

~/.local/share/keimling/
  workspaces/
    <workspace-id>/
      meta.json
      artifacts/
      threads/
        <thread-id>/
          session.jsonl
          thread.json        # title, etc.
```

## Process model

One process. Switching workspace is the same kind of change as switching thread (REQ-WS-6). A run keeps going while the user looks at another thread, including a thread in another workspace (REQ-AG-11). A session starts in that workspace's root (REQ-WS-8). After that, each thread keeps its own working directory (REQ-WS-11).

```
One process (UI + workspaces + threads + agent instances)
Client ──HTTP──► that process
```

## Startup

1. The process ensures `global` and resolves the launch directory to the initial workspace. It does not change the process working directory for that.
2. Opening a workspace builds it in this process and shows it.
3. Opening another workspace does the same. A run already going in the one left behind keeps going.

## GUI

- Sidebar: workspace switcher, thread list, settings.
- Paper: chapters flyout; context + artifacts; composer shows model/mode.
- Workspace switch reloads session/SSE for the new attach — app stays up.

## API

- `GET /api/workspaces` — list + `current` + which are open in this process
- `POST /api/workspaces/open` — `{ "path" }` open that folder in this process
- `POST /api/workspaces/switch` — `{ "id" }` show that workspace
- `POST /api/workspaces/hide` — `{ "id" }` remove from the menu; no files deleted. Opening the path again lists it.

Served by the same process: `/api/session`, `/api/threads*`, `/api/message`, `/events`, `/files/*`, settings, skills, mcp, …

## Non-goals (for now)

- Cross-workspace agent overview dashboard beyond list/running
- Agent role library / inter-agent channels
- Keeping host alive after WebView close as a daemon (optional later)

## Requirements

### REQ-WS-1 Working directory in the prompt

The model is told which workspace it is in and the directory its commands start in.

Origin: user, 2026-10-31. "agents often do not know what their current work directory is. Maybe we can include that information as part of the workspace information?"

Fit: instructions for a workspace rooted at a known directory contain that directory and the workspace id. After a workspace change, the next request names the new directory.

### REQ-WS-2 Remove a workspace from the menu

The user can remove a workspace from the menu. That does not delete files. The home workspace stays. The workspace that is open stays until the user switches away. Opening the folder again puts the entry back.

Origin: user, 2026-10-31. "Now I need a functionality to remove old workspaces from the menu. No Files should be deleted, but the entry from the workspace menu should be removed."

Fit: after remove, the name is gone from the menu, a file in the workspace directory is still there, and Keimling's record of that workspace is still on disk. Opening that folder lists it again. Home cannot be removed.

### REQ-WS-3 Start a thread without a question

Starting a thread in the open workspace does not ask for confirmation. The previous thread stays in the list.

Origin: user, 2026-11-07. "können wir diese confirmation wenn man einen neuen thread öffnet auch ausbauen? Ich meine der schrit ist ja einfach rückgängig zu machen, da brauch man kein confirm."

Fit: the New control creates the thread immediately. The thread that was open is still in the list and can be opened again.

### REQ-WS-4 Name a chat in another workspace

A chat in this workspace can name a chat in any workspace and read that chat's journal. The name is the workspace and the thread. The named journal stays read-only. The files of that workspace are not part of the reference.

Origin: user, 2026-11-14. "dann hätte ich gern eine Möglichkeit, um Chats über Workspaces hinweg zu referenzieren." The same conversation settled that the analysis happens in one workspace and the other chat is named, not copied into the message.

Fit: from one workspace, a read of `chat:<workspace>/<thread>` returns text that is only in the other chat's journal. An edit or overwrite of that journal does not change it. An unknown or ambiguous name says which workspaces or threads match.

### REQ-WS-5 Copy the open chat's address

The Now tab shows the open chat's workspace and thread in a footer that stays at the bottom of that tab. Copy places `chat:` plus the workspace id and the thread id on the clipboard. The ids stay valid after a rename. The footer does not show an agent chat, which has no workspace thread address.

Origin: user, 2026-11-14. "ob es irgendwie 'ne Möglichkeit gibt, wie ich die ID eines Chats kopieren kann" and, agreeing to the footer, "ok, bitte bauen."

Fit: with a workspace thread open, Now shows that workspace's name and that thread's title at the bottom of the tab, and it stays there while the plan is long enough to scroll. Copy puts `chat:<workspace id>/<thread id>` on the clipboard and the button says Copied. An agent chat does not show the footer.

### REQ-WS-6 Switch workspace like a thread

- **Bin:** explicit requirement
- **Statement:** Switching from the open workspace to another known workspace shall be as seamless as switching from one thread to another. The switch shall not wait for a new process to become ready, and it shall not abort because that process never becomes ready.
- **Origin:** User, 2026-11-19 (quote: "wenn ich wechseln möchte, es erstens teilweise sehr lange dauert und zweitens manchmal auch gar nicht dazu kommt, dass der neue Prozess healthy ist und es dann abbricht" and "das ist aus meiner Sicht schon mal, 'ne kleine Katastrophe" and "der Wechsel von einem Workspace zum anderen genauso seamless funktionieren wie der Wechsel zwischen Threads").
- **Rationale:** The pause and the abort are the failure the user hits. A boundary that only keeps the window alive while the switch fails is not a benefit.
- **Fit criterion:** The user selects another workspace that is already in the list. Its chat is shown. When the thread they land in has no messages, that empty thread is shown, not the chat they just left. The switch does not start a process and does not fail with a worker that never became healthy. A run that was already going in the workspace they left is still going.
- **Priority:** shall
- **Status:** confirmed

### REQ-WS-7 One process for the window, the workspaces, and the agents

- **Bin:** explicit constraint
- **Statement:** A workspace shall not be its own operating-system process. An agent instance shall not be its own operating-system process. A run that continues while the user looks elsewhere shall do so inside the process that serves the window.
- **Origin:** User, 2026-11-19 (quote: "was dieses Multiprozess-Geraffel für die einzelnen Workspaces wirklich bringt" and "dafür diese technische Hürde, ich mach einen eigenen Prozess aus, auf eigentlich Overkill" and "im Hintergrund geht es weiter, das ist davon ja auch komplett unabhängig" and "dann brauchen wir auch diesen ganze Geraffel mit dem Multiprozess-Kram alles nicht").
- **Rationale:** Separate processes are what make the switch slow and what let a failed start disappear as an unhealthy child. Continuing in the background is already how two threads share one process. Clean separation belongs in the program, not in a process per workspace.
- **Fit criterion:** Opening a second workspace does not listen on a new port and does not print another "keimling server listening". An agent with a queued message, an alarm, or a watch runs without a second process of this program. The window process is the one that serves the UI and runs those chats.
- **Priority:** shall
- **Status:** confirmed

### REQ-WS-8 A session starts in the workspace directory

- **Bin:** explicit constraint
- **Statement:** At the start of a session in a workspace, the working directory shall be that workspace's root. When a tool runs, the product shall check whether the path is inside that workspace or outside it.
- **Origin:** User, 2026-11-19 (quote: "immer wenn ich in einem Workspace bin, der Agent automatisch im richtigen Arbeitsverzeichnis ist und das muss auch unbedingt so weiter sein" and "das Hauptarbeitsverzeichnis, dass das zum Beginn einer Session das Richtige ist, ist sehr wichtig" and "darauf geprüft wird, wenn Tools ausgeführt werden, ob die im Workspace sind oder außerhalb. Auch das ist sehr wichtig").
- **Rationale:** The directory is the real boundary of a workspace. Removing the process split must not drop it.
- **Fit criterion:** A session opened in a workspace starts with that workspace's root as its working directory. A tool path inside that root is treated as inside. A tool path outside that root is treated as outside. Both stay true after workspaces run in the one window process.
- **Priority:** shall
- **Status:** confirmed

### REQ-WS-9 A failure is shown

- **Bin:** explicit requirement
- **Statement:** A failure shall be shown to the user so it can be fixed. The product shall not hide a failure behind a process boundary so that it looks more stable than it is.
- **Origin:** User, 2026-11-19 (quote: "wenn es Fehler gibt, ich die schnell mitbekomme und dann fixen lassen kann" and "ein System hab, was Fehler irgendwie verschluckt und nicht an die Oberfläche bringt und dann stabiler wirkt, als es eigentlich ist").
- **Rationale:** A window that stays up while the workspace never opens hides the defect. The user would rather see it and have it fixed.
- **Fit criterion:** When a workspace switch cannot complete, the user sees what failed. A crash or a failed start is not only the absence of a healthy child process.
- **Priority:** shall
- **Status:** confirmed

### REQ-WS-10 Threads from different workspaces can sit together

- **Bin:** explicit requirement
- **Statement:** The product should allow a later view in which threads from different workspaces sit beside each other and the user moves between them directly. That view is not required yet. The way a workspace is opened shall not make that view wait on a process.
- **Origin:** User, 2026-11-19 (quote: "es wäre auch denkbar, dass man später mal 'ne Ansicht baut, in der Threads aus verschiedenen Workspaces nebeneinander sind und man direkt hin und her wechseln möchte").
- **Rationale:** A workspace switch is a thread switch one level up. A later side-by-side view only works if opening another workspace is already that cheap.
- **Fit criterion:** Nothing in the way a workspace is opened requires a new process before a thread from that workspace can be shown next to a thread from another workspace. The side-by-side view itself is not built.
- **Priority:** should
- **Status:** confirmed

### REQ-WS-11 Each thread has its own working directory

- **Bin:** explicit requirement
- **Statement:** Each thread shall have its own working directory. A directory change in one thread shall affect later commands of that thread only.
- **Origin:** User, 2026-11-19 (quote: "das jeder thread seinen eigenes work directory hat, also wenn in einem cthread ein cd ausgeführt wird, betrifft dies nur den jeweiligen thread").
- **Rationale:** Two threads in one workspace do different jobs. A `cd` in one of them must not move the other. The workspace root stays the start (REQ-WS-8) and the inside-or-outside check. The thread directory is where that thread's commands start.
- **Fit criterion:** Two threads in one workspace both start at that workspace's root. After a command in thread A changes its directory, the next command in A starts in that directory. The next command in thread B starts in B's directory, which is still the root until B changes its own. A new thread starts at the workspace root.
- **Priority:** shall
- **Status:** confirmed

### REQ-WS-12 A command survives a removed working directory

- **Bin:** explicit requirement
- **Statement:** A command shall still run when the working directory of the instance no longer exists. It runs in the workspace root, and the reply of that call states that switch once. The thread directory shall stay on the workspace root afterwards, so later commands run without a second notice and without a failure. A missing working directory and a shell that cannot be started shall be named as what they are. A path the command itself names stays the command's own error.
- **Origin:** Spec 017, 2026-11-22. A PM instance failed every command for more than two hours after its worktree was removed: "start error: fork/exec /bin/bash: no such file or directory". That text named neither the directory nor the shell as the cause.
- **Rationale:** After every merge the chain removes a worktree, so an instance in one meets this case by default. Failing there leaves the instance able to read files but not to work. A `cd` inside the command names a path the caller chose, so it must not fall back.
- **Fit criterion:** The instance directory is removed, then a command runs in the workspace root and its reply names the switch. The same command again runs there with no notice and no error. A missing directory and a missing shell produce different messages. A command that removes nothing behaves as before. Nothing creates or restores the removed directory.
- **Priority:** shall
- **Status:** confirmed
### REQ-WS-13 A workspace entry dies with its folder

- **Bin:** explicit requirement
- **Statement:** A workspace entry whose folder no longer exists shall be removable. It shall not be removed while an agent instance still lists it, while it is the workspace the user is in, or when it is the home workspace. Remove shall drop the entry and Keimling's copy of that workspace's threads and artifacts, because a workspace without a folder has nothing left to show. A folder that exists shall never be dropped by the cleanup. Deleting an agent instance shall run the same cleanup, so a merged worktree does not leave an entry behind.
- **Origin:** User, 2026-11-22 (quote: "ich habe das Gefühl, dass jetzt jeder Agent immer für sein Feature … noch wieder einen eigenen Workspace kriegt … Ich weiß auch nicht, ob die Workspaces dann wieder weggenommen werden, wenn der Agent beendet wird").
- **Rationale:** A workspace per worktree is the right scope, but it must end when the worktree ends. Otherwise the menu fills with entries after every feature, and none of them can be opened.
- **Fit criterion:** A merged worktree is removed from disk. The entry is still listed. The cleanup drops exactly that entry and keeps a workspace whose folder exists, a workspace an instance still lists, the current workspace, and the home workspace. Deleting an agent instance triggers the same cleanup.
- **Priority:** shall
- **Status:** confirmed

### REQ-WS-14 Instructions for a whole workspace

- **Bin:** explicit requirement
- **Statement:** The user shall save one instruction text per workspace, stored in the workspace metadata. It shall be part of the system prompt of every chat in that workspace, in the next request after saving, in a fresh thread, and with any chat model. Another workspace shall not carry it.
- **Origin:** User, 2026-11-30 (quote: „ich bräuchte eigentlich auch die Möglichkeit, pro Workspace Custom Instructions zu setzen, also dass in einem bestimmten Workspace immer eine bestimmte Anweisung Teil des System Prompts ist").
- **Rationale:** Repository facts belong to the workspace, not to each new thread. Repeating the same paragraph in every thread is work the app can do once.
- **Fit criterion:** The Instructions page offers a field for the open workspace and saves it. The next request's instructions contain a "Workspace instructions from the user" block with that text. A new thread and a thread that switched to another model keep it. Clearing the field removes the block. A chat in another workspace does not show it.
- **Priority:** shall
- **Status:** confirmed

### REQ-WS-15 A run killed by a restart continues

- **Bin:** explicit requirement
- **Statement:** A chat that was running when the process stopped shall continue on its own after the restart, without the human sending the message again. A tool call that the stop cut off shall not be replayed; the run shall be told that its execution state is unknown and shall inspect the live state first.
- **Origin:** User, 2026-11-30 (paraphrase: during a container update the running chat does not resume and has to be started by hand; agent instances already wake after a restart; an interrupted exec shall not be retried blindly but looked at).
- **Rationale:** A container update is not the user's decision to stop the work. A silent stop loses the turn. Replaying a side-effectful command would be worse than continuing carefully.
- **Fit criterion:** A chat that had an open run is woken once after the restart with a text that names the restart and asks for inspection; its open tool call is closed with `INTERRUPTED: … execution state is unknown` before the model is called, and that text is visible in the transcript without a duplicate. A chat that finished its turn, or whose run marker is stale, is not woken. An agent chat keeps waiting for the human.
- **Priority:** shall
- **Status:** confirmed
