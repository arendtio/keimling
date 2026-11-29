# Agent definitions as files

A team of agents can live in the repository instead of the user config
directory. That makes a definition reviewable as a diff and lets a team grow
with the project it belongs to.

## Layout

```
.agents/<role>/AGENT.md      YAML frontmatter, Markdown body = instructions
.agents/<role>/tests.json    optional, a JSON array of definition tests
```

The directory name is the definition id and the role name, so `peers` and
teams can refer to `developer` without a generated id. Both files are read from
the workspace root of the instance or thread that asks.

## Frontmatter

| Key | Meaning |
| --- | --- |
| `name` | Display name. Defaults to the role directory name. |
| `description` | Free text for readers; not used by the loader. |
| `model` | Model id for this definition. Empty follows the settings. |
| `mode` | `ask`, `auto`, or `yolo`. Empty means `auto`. Invalid values are an error. A definition keeps its own mode. |
| `review_prompt` | Replaces the factory approval review prompt. |
| `spend_limit_usd` | Daily cap for one instance. |
| `tools` | Tool names the definition grants. Absent keeps the definition without a saved choice, so an instance gets no tools. |
| `peers` | Definition ids or unique names this kind may contact. |
| `skills` | Skill names available to the definition. |
| `mcp_servers` | MCP servers available to the definition. |

```markdown
---
name: Developer
model: deepseek/deepseek-v4.1-flash-1017:floor
mode: auto
tools:
  - exec
  - read_file
  - edit_file
  - write_file
peers:
  - refiner
---

You write the code. Read the plan before touching a file.
```

## Three places

| Stored in | Lives in | Visible in |
| --- | --- | --- |
| Workspace file | `<workspace>/.agents/<role>/AGENT.md` | that workspace, versioned with the project |
| This workspace only | the config directory, marked with `workspace_id` | that workspace |
| Global | the config directory | every workspace |

The GUI has a *Stored in* dropdown in the definition editor and in the new-team
form. Changing it moves the definition: the new place is written and the old
copy is removed. Moving into `.agents/` names the role after the definition
name, so the id becomes the role name.

## Teams as files

```
.agents/<team>/TEAM.md      frontmatter: name, definitions; body: free text
```

A directory holds either `AGENT.md` (a role) or `TEAM.md` (a team), so the two
never collide. Teams use the same three places and the same dropdown.

## Precedence

- A definition under `.agents/` wins over one with the same id in
  `~/.config/keimling/agents/`.
- Both scopes appear in the agent list; a role that exists only in the
  repository is usable like any other.
- A repository definition is read at spawn time and at run time, so an edit
  reaches instances that already exist. Definitions loaded from files are not
  written back by the GUI.

## Mode override

A definition carries its approval mode, including `yolo`. The setting
*Override agent mode* (`override_agent_mode` in `config.json`, off by default)
makes the user's own mode win over the definition's mode.

## Exporting existing definitions

```sh
./keimling --export-agents .agents
```

Writes every saved definition as `.agents/<role>/AGENT.md` and does not
overwrite an existing file, so an exported team can be edited and re-exported.
