# Feature: Hierarchical plan tracking

## Intent

A plan is durable intent and progress memory for the agent: what it meant to do,
where it is, and what remains when something unexpected happens. It is not
context management or task decomposition across agents. Plans can be nested so
the agent can keep a small top-level list and break a task down into subtasks
while working on it.

## Requirements

### REQ-PLAN-1 Tree and lazy expansion

- **Bin:** explicit requirement (user, 2026-12-27: "so einen Plan auch mehrschichtig bauen zu können").
- **Statement:** A plan is a tree of tasks with stable IDs, text, and status
  (`pending`, `in_progress`, `done`, `blocked`, `dropped`). The model decides how
  many top-level tasks a plan needs; no fixed size range is prescribed. While
  working, a task can be broken down further into subtasks; an upfront full
  breakdown is not required. Depth is capped (3 levels) and total nodes are capped
  (40).
- **Fit criterion:** `replace_plan` accepts nested tasks; `update_plan op=expand`
  adds subtasks under an existing task with IDs `parent.1`, `parent.2`, ...; the
  rendered plan, charter markdown, CLI, and side panel show the tree.

### REQ-PLAN-2 Incremental updates and explicit replacement

- **Bin:** explicit requirement (user: "einen Update-Plan würde ich jetzt nicht als
  Vollersatz eigentlich vorsehen, weil das führt genau dazu, wie es heute ist,
  dass der Plan häufig einfach vergessen wird").
- **Statement:** `update_plan` operates incrementally by task ID (`start`,
  `complete`, `block`, `drop`, `expand`) and never replaces the whole plan.
  `replace_plan` is the only way to rewrite a plan; on an existing plan it
  requires a reason, archives the previous plan (revision history in the
  charter), rejects unchanged no-op replacements, and stores a revision counter.
- **Fit criterion:** progress updates leave revision and history untouched;
  replacing an existing plan without a reason fails; a successful replacement
  creates a new revision with the old plan archived and the reason recorded.

### REQ-PLAN-3 Plan following

- **Bin:** explicit requirement (user: "bessere Instruktionen, damit wirklich
  dieses Plan Following passiert" and "Tooling ... dass man eben seinen Plan
  abarbeitet und nicht einfach alle fünf Minuten einen neuen Plan vergibt").
- **Statement:** Exactly one leaf task is active at a time. `start` refuses a
  second active task from another branch; `complete` marks a task done only when
  its subtasks are terminal, and auto-completes ancestors when their children
  are all terminal. The model instructions tell the agent to use the plan as its
  reference when something unexpected happens (reread goal and active task, then
  continue, adjust subtasks, or replace with a reason). Tooling adds a plan check
  nudge after a failed tool and after a long streak of calls without plan
  updates.
- **Fit criterion:** a second `start` is refused naming the active task;
  `finish_task(done)` refuses while any task is pending, in_progress, or blocked;
  dropped tasks do not block completion; failure and idle-streak nudges include
  the active task and remaining open count; no nudge is added without a plan or
  once the plan is closed.
