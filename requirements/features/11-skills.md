# Skills in the prompt

Keimling lists installed Agent Skills, including ones discovered from another harness, in the model request.

## REQ-SK-1 Turn a skill off

- **Bin:** explicit requirement
- **Statement:** The user shall be able to turn each discovered skill on or off. A skill that is off shall not be listed in the model request and shall not be loaded when the model asks for it.
- **Origin:** User, 2026-10-31 (quote: "we also make use of the SKILLs from other harnesses like Cursor. I would like to be able to activate and deactivate those skill" and "for my lokal model the pollute the context very much and do not match my use-cases").
- **Rationale:** A local model pays for every skill name and description in the prompt. Skills written for another harness are not always wanted.
- **Fit criterion:** A discovered skill can be turned off. The next model request does not list it. Turning it on lists it again. Asking to load a skill that is off does not put its text into the request.
- **Priority:** shall
- **Status:** confirmed

## REQ-SK-2 Choose whether a new skill starts on

- **Bin:** explicit requirement
- **Statement:** The user shall choose whether a skill that appears later starts included in the prompt or stays out until the user turns it on. The choice shall be changeable later.
- **Origin:** User, 2026-10-31 (quote: "I would like to have an option if new skill must be enabled or are enabled automatically, because currently I want to enabled them manuelly but in the future the opposite might be the case").
- **Rationale:** The same person may want new skills held back now and included automatically later. Changing the choice must not silently turn back on a skill they already turned off.
- **Fit criterion:** With the option off, a skill that appears after that stays out of the prompt until the user turns it on. With the option on, a skill that appears after that is in the prompt. A skill the user has turned off stays off when the option changes.
- **Priority:** shall
- **Status:** confirmed

## REQ-SK-3 Skills are managed in the Skills tab

- **Bin:** explicit requirement
- **Statement:** The Skills settings tab shall show the installed skills and the controls to search, preview, and install. That job shall not sit behind a separate dialog.
- **Origin:** User, 2026-11-19 (quote: "wenn ich in Tab Skills gehe, dann sehe ich da einen Button Manage Skills. Aber ich wundere mich so ein bisschen, warum können wir nicht einfach das, was in Manage Skills in diesem Pop-up-Dialog steht, einfach direkt in die Liste in den Tab reintun" and "ähnlich wie wir es beim MCP-Server gemacht haben, da war früher auch so ein Button und da haben wir jetzt auch einfach die MCP-Server direkt drin").
- **Rationale:** The button adds a step to a job the tab already names. The MCP tab already shows its servers in place.
- **Fit criterion:** Settings → Skills shows the installed list, the search, the preview, and the local path add. There is no Manage skills button and no skills dialog.
- **Priority:** shall
- **Status:** confirmed

## REQ-SK-4 Find and install a skill from the chat

- **Bin:** explicit requirement
- **Statement:** The agent shall be able to search the public skills.sh directory, show the user a found skill's content before anything is installed, and install it only after approval. An installed skill shall stay turned off until the user turns it on.
- **Origin:** User, 2026-12-03 (quote: "Can we add support for skills.sh? So that I can search skills from a chat and let the agent install them (if I approve)?" and "am Ende sollte vor der aktivierung der User sich den skill ansehen, dafür sind die dinger sonst zu gefährlich").
- **Rationale:** Finding a skill today means leaving the chat, copying a URL, and pasting it into the Skills tab. A skill is instructions the model follows, so its text decides what the agent does next.
- **Fit criterion:** `search_skills` returns `owner/repo@skill` lines without asking. `preview_skill` returns the staged `SKILL.md`, the file list and the AI review without writing into a skill directory. `install_skill` asks in ask and auto (also for an agent), installs only a staged preview, and leaves the skill off even when `auto_enable_new` is on. `activate_skill` on it then fails until the user enables it. Settings → Behaviour carries one switch for the whole feature; with it off none of the three tools is offered, and installed skills keep working.
- **Priority:** shall
- **Status:** confirmed

## REQ-SK-5 Project skills come from the workspace

- **Bin:** explicit requirement
- **Statement:** Project skills shall be discovered under the root of the workspace that owns the chat, not under the directory the process was started in. Two workspaces served by the same process shall not see each other's project skills. An agent instance that changes workspace shall use the project skills of the workspace it moved to. User skills, skills of another harness, and plugin skills stay global.
- **Origin:** User, 2026-12-06 (quote: "Skills [können] nicht aus dem workspace geladen werden […] weil das cwd global gilt und nicht je workspace" and, on the fix, "workspace cwd reicht denke ich").
- **Rationale:** One process serves several workspaces, and its working directory is the launch directory and is deliberately never changed. Reading project skills from it means a workspace's skills are missing, and in a container no project skill is found at all. The workspace root is the directory that owns them.
- **Fit criterion:** A workspace with `.keimling/skills/<name>/SKILL.md` lists that skill in its chats. A second workspace in the same process does not list it and lists its own. An agent instance that changes workspace lists the new workspace's skill and no longer the old one. Installing with scope project writes under the workspace root. A chat run by an agent instance whose workspace root is set sees that workspace's skills.
- **Priority:** shall
- **Status:** confirmed

## Design notes (not requirements)

Skills already present when this choice is first saved stay as they are, which today means included, until the user turns one off. The option applies to a skill the first time it is seen after that. `auto_enable_new` defaults off.
