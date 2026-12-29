# Tools and file editing

## Tool surface

Keimling deliberately ships few, language-agnostic tools: `exec`, `read_file`,
`edit_file`, `write_file`, `replace_plan`, `update_plan`, `finish_task`, `search_history`,
`read_history`, `delegate`, `job_status`, `job_stop`, and optionally `web_search`.

`exec` runs shell commands for the operating system and shell named in the instructions. `interactive=true` always takes the interactive path; the command text does not turn that flag off. Non-interactive commands run in the foreground for up to 30 seconds; one still running then moves to a background job for up to its `timeout_seconds` (default 120, no upper limit). The tool result names the `background_job` id, output so far and a finish watch that wakes the chat when the job ends with its final status and output; the model should end the turn and wait for that wake rather than poll `job_status`. `job_status` (optional wait up to 30 seconds) and `job_stop` remain for on-demand checks and cancellation, and later requests list still-running jobs. Background job output keeps credential redaction. The agent is expected to state the specific question
a command should answer through `output_focus`; the output filter answers that
question briefly and accurately while the raw output stays visible to the user.
Filtering preserves exact error codes, numbers, paths, and other decisive facts,
never invents anything, and is skipped for short outputs, `raw_output=true`, and
interactive commands. It is off by default: Settings → "Filter long exec output"
(`features.output_filter`) turns it on, and only then does the `exec` schema carry
`output_focus` and `raw_output`.

Failed tools are rendered as errors (red `✗`), never as a green checkmark.

A command does not fail only because the working directory of the instance was
removed. It runs in the workspace root instead, the reply names that switch
once, and the thread stays on the workspace root for later commands
(REQ-WS-12). Nothing recreates the removed directory, and a path the command
itself names — `cd missing && …` — stays the command's own error.

## Devcontainers

When the workspace root holds `.devcontainer/devcontainer.json` (or
`.devcontainer.json`), `exec` runs the project's commands inside that
container instead of on the host; the tool result then starts with a
`devcontainer: <id>` notice. Three routes are tried, cheapest first:
a container already running for this folder (VS Code, devcontainer CLI), then
the `devcontainer` CLI itself, then `docker build`/`docker run` from the parts
of the config keimling reads on its own (`image` or `build`, `containerEnv`,
`postCreateCommand`). Everything else — `features`, `mounts`, `runArgs`,
`remoteEnv` — needs the CLI.

The workspace is mounted at the same absolute path inside the container, so
`read_file`, `write_file` and `edit_file` keep working on host paths. Without
docker, or when no container can be started, commands stay on the host and the
notice says why. Inside a container there is no host-side working-directory
tracking: `cd` affects one command, not the thread.

`devcontainer.json` is read as JSON with comments: `//` and `/* */` comments,
trailing commas and a byte order mark are accepted (`stripJSONC`). `image`,
`build`, `containerEnv` and `postCreateCommand` (string, array or object) are
honoured. `features` needs the devcontainer CLI; without it they are skipped
with a notice. `dockerComposeFile` needs the CLI too — without it the command
stays on the host with a notice.

Linked git worktrees (`.git` is a file pointing outside the workspace root) get
the git common dir and the directory holding the worktree mounted at the same
absolute path, so git works inside the container. A running container that does
not show those paths is not reused; keimling starts its own container with the
mounts instead.

Settings → "Run commands in the project's devcontainer"
(`features.devcontainer`) turns the whole route off and keeps every command on
the host; it is on by default.

## Reading files

`read_file` reads a whole file (`start_line` and `end_line` both `0`) or an
**inclusive** line range such as 50–75. An end line past the last line is
shortened to the last line, and the header names the lines returned. A start
line past the last line is refused. A whole file of 4 KiB or less, and a
named line range, returns the exact bytes. A larger whole file
returns the path, the size, and a short preview. JSON, XML, and CSV return the shape instead of the first bytes: field names, list lengths, and one element's fields, without the values. A binary file returns the path, the size, and a short readable sample. A line range is at most 64 KiB
and the file itself at most 8 MiB. UTF-8 only. The path can be passed to
`data_processing`.

## Editing files

`edit_file` performs exact string replacement (Claude Code / Cursor style):

- `path` — existing file inside the working directory
- `old_string` — exact bytes to find (including whitespace)
- `new_string` — replacement (must differ from `old_string`)
- `replace_all` — if false, require exactly one match; if true, replace every match

On zero or (when not `replace_all`) multiple matches the file is left untouched
and the model should re-read with more context. Writes are atomic (temp file +
rename) and keep permissions.

## Writing files

`write_file` creates or overwrites an entire file with `content`. Parent
directories are created when needed. Prefer `edit_file` for targeted changes.
Deletes go through `exec`.

## Safety properties

- Paths must stay inside the working directory and may not touch protected
  locations such as `~/.ssh` or credentials files. The temp directory and this
  workspace's artifact directory under the data home count as part of the working
  directory; symlinks are resolved before the check, so they cannot point out.
- Failed edits never partially apply.

## Plans and completion

`replace_plan` creates or explicitly replaces a hierarchical plan (tasks with stable IDs and
`pending`, `in_progress`, `done`, `blocked`, or `dropped` statuses). Replacing an existing plan
requires a reason and archives the previous plan; a task can be expanded into subtasks while
working. `update_plan` advances it incrementally (`start`, `complete`, `block`, `drop`,
`expand`), with one active leaf at a time and no full-list rewrite. Nudges after failures or long
stretches without plan updates remind the model to use the plan as its reference. `finish_task`
ends an autonomous task with `done` or `blocked` and a concise summary; `blocked` must state the
exact question a human has to answer, and `done` is refused while plan tasks are open.

## Deliberately excluded

No `code_symbols`, `get_symbol`, or `replace_symbol` tools and no embedded
Tree-sitter parser: an experimental branch grew the binary roughly sevenfold.
Where language-aware analysis is missing, the agent uses `rg`/`grep` patterns.
Such capabilities may later live in an optional external MCP server. Unified-diff
`apply_patch` and hash-gated `replace_lines` were removed in favour of the
industry-standard edit/write surface; there is no backward-compatibility
requirement for those names.

## Skills and project instructions

Skills use progressive disclosure: catalog names/descriptions in context, full
`SKILL.md` via `activate_skill`, further files via `read_skill_file`. `name` selects the skill directory. `path` is a file inside it, such as `scripts/helper.sh`, and must not repeat `skills/` or the skill name. Locations:
`~/.config/keimling/skills/` and project-local skill roots. Skill instructions
can never override approval or safety rules.

`search_skills` looks up the public [skills.sh](https://skills.sh) directory
(`GET /api/search`). `preview_skill` downloads one hit (`owner/repo` plus skill
name) into the preview cache and returns its `SKILL.md`, its file list and the
advisory AI review, so the user can read it in the chat. `install_skill` takes
that `preview_id`, installs the bundle like a URL install, and always leaves the
skill **off**: only the user turns it on in Settings → Skills. Activation is
never the model's decision, even with `auto_enable_new` on.

Settings → Behaviour has one switch, *Skills from skills.sh*
(`features.skills_sh`). Off drops `search_skills`, `preview_skill` and
`install_skill` from the tool list, so the model cannot reach the directory at
all; the installed skills keep working.

**AGENTS.md** (agents.md convention) is loaded into model instructions on each
turn:

1. Optional global file in the config directory (`AGENTS.override.md` or
   `AGENTS.md` next to `config.json`, typically `~/.config/keimling/`).
2. From the Git project root down to the process working directory, at most one
   file per directory (`AGENTS.override.md` preferred over `AGENTS.md`).
3. Concatenated broad→narrow (later wins on conflict). Combined body capped at
   32 KiB. User instructions and Keimling safety/approval rules outrank
   AGENTS.md.
