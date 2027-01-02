# History, model switching, and context compaction

## The journal

- The full conversation, all tool calls, and all results are persisted as a
  JSONL journal under `~/.local/state/keimling/`; existing sessions resume
  automatically (`--resume=true` by default).
- Compaction never overwrites or deletes original session data.
- Section indexes, summaries, working state, and checkpoints live in separate,
  reconstructible sidecar files.
- Historical content stays reachable through `search_history` (section names,
  titles, summaries, and one verbatim excerpt per hit) and `read_history`
  (targeted retrieval of original events).
- `search_history` takes a `scope`: `chat` (default, this chat only),
  `workspace` (every chat of this workspace, labelled `chat:<workspace>/<thread>`),
  or `global` (every workspace of the data directory, capped at 200 chats and
  slow on a large history).
- The harness adds one `[RECALL — …]` note at turn start and once more after
  twelve model rounds: a pointer to the chats of this workspace that mention the
  task. It carries no content and costs no model call, so the agent still
  decides whether to search; the note is an internal label and opens no chapter.
- The charter and the index are pointers, not replacements: an entry should
  name its source (`path:line`, event id, section id) so the original is one hop
  away. Compression at write time guesses the future question; the verbatim
  event answers it.
- Another workspace's chat is named `chat:<workspace>/<thread>`, by the
  workspace name or id and the thread title or id. `read_file`,
  `data_processing`, and `delegate` read that journal. They do not write it.
  The Now tab shows the open chat's workspace and thread and copies that
  address with the two ids.
- The Now tab repeats the context fill that the Context tab shows at its top
  (used, limit, percentage, remaining, source, and the bar), from the same
  answer, so the meter stays visible beside the performance and the plan.

## Switching models and providers

- Encrypted reasoning stays in the active context. A chat call includes a blob
  only when the chat model is the provider and model that produced it. Readable
  reasoning text is still sent. Switching back includes the blob again, unless
  that span has already left the active context.
- The thread says so at the moment of the switch, when a blob will be left out.
- An optional semantic model handoff (turning the previous model's knowledge into
  portable text) was discussed but is neither required nor able to reconstruct
  hidden reasoning completely.

## Semantic compaction

### Goal

Reduce context while keeping the agent able to act and retaining essential
information. The rule is **not** to rewrite everything more briefly: first
segment by meaning and assess relevance, then distill or hide selected content.

### Section tree

- A chapter is a storyline. A later user message stays in the open chapter
  when it continues that storyline. A new chapter starts when the storyline
  was closed, or when the new message opens a different one. A watch report
  is not a user message and does not open a chapter.
- The model identifies semantic section and subsection boundaries using event
  IDs, not line numbers or fixed-size blocks.
- The tree is recursive with **at most three levels** (often one or two); depth
  follows the content.
- Parent and child nodes are evaluated independently, so an important overall
  topic can stay active while completed subtopics are distilled or collapsed.
- Original events are assigned to leaf ranges completely and without overlap;
  parents aggregate their children without duplicating events.
- Compaction runs in two phases: a fast **index** (ranges, titles, actions) and
  a **render** of leaf bodies (optionally parallel via `--compact-parallel`).
- Distill/summarize leaves receive story-arc context (objective, siblings, outline)
  and, near the top of the tree, an `[intro]` / body / `[conclusion]` frame.
- When occupancy stays high after compact (~70%+), an automatic **denser** pass
  may merge top-level chapters; superseded chapters are hidden in the GUI.

### Treatment modes

| Mode | Meaning |
| --- | --- |
| `keep` / `verbatim` | The exact original wording is genuinely necessary |
| `distill` | Essential findings, precise technical facts, and open tasks in highly condensed form |
| `summarize` | Briefly retain enduringly relevant results and connections |
| `collapse` | Keep only a minimal archive reference in the active context |

A good distillation prioritises decisions, confirmed results, technical names,
paths, versions, root causes, open problems, and rejected hypotheses with their
rationale. Repetitive logs and process narratives may go if the consequential
findings survive. Facts, hypotheses, and unverified claims are never conflated.

### Procedure

1. **Index:** outline the (raw or already-compact) window into a ≤3-level tree
   with actions only — no chapter bodies yet.
2. Validate the tree (contiguous ranges, depth, actions).
3. **Render:** process leaves (`keep` / `distill` / `summarize` / `collapse`)
   with arc context; optional parallel leaf calls; frame summarize/distill near
   the top with intro/conclusion.
4. Review for a concise global `working_state`.
5. Adaptive densify if under the 30% reduction target; if occupancy remains
   ~70%+, run denser merge on the compact memory.
6. Checkpoint the model-facing view; update the chapter index (hide superseded
   chapters, expose merged compact chapters). Journal untouched.
7. Report before/after estimates, passes, and section treatments.

### Adaptive acceptance

- The quality target is **at least 30 % reduction** (at most 70 % of the original
  context remaining).
- This target is not a hard rejection threshold. A valid result between 10 % and
  30 % reduction gets up to two additional distillation passes, and the best valid
  result wins.
- 30 % or more is accepted immediately; below 10 % is rejected only after those
  additional attempts.
- Further passes work on the already condensed candidate, not on the original
  history again.
- Fixed output limits such as 8192 tokens for every compaction request are
  avoided in favour of dynamic budgets informed by input size and provider
  constraints; `incomplete_details.reason` is inspected and `max_output_tokens`
  retried appropriately.
- Empty or invalid semantic JSON is diagnosed, corrected when possible, and
  validated again. Structured outputs are preferred where the provider supports
  them.
- Valid intermediate candidates are preserved so a later failed pass does not
  discard earlier progress.

## Editing the charter

The charter (Goal, Plan, Findings, Open questions, Constraints, Recent) is a
durable index, not a transcript: every entry should name its source (path:line,
event id, section id).

- **`update_charter` tool** (grant group "Plan"): sets or replaces the fields
  `goal`, `findings`, `constraints`, `open_questions` field-by-field. Each
  provided field is replaced wholesale with `{text, source}` entries; `null`
  leaves a field unchanged, an empty array is a deliberate clear. `recent`
  (compression territory) and `plan` (plan tools) are rejected. Invalid
  payloads are rejected before any write, so the charter is never half-updated.
- **Explicit markers:** fields set via the tool or the user are recorded in
  the charter's `explicit` map (`tool`/`user`) and persist in the charter JSON
  file. Old charter files without the key load unchanged.
- **Compression respects explicit fields:** the next `refreshCharter` folds
  new material only into the fields nobody set explicitly; explicit fields and
  their markers survive untouched.
- **User override:** `POST /api/context` with `{"field": ..., "value": ...}`
  sets one field (string for `goal`, entry array for the list fields) or
  resets it with `null`. User writes are validated, marked `user`, and saved
  atomically like the tool path. This is the escape hatch against charter
  poisoning: anything a tool wrote stays overridable by the user, and user
  overrides have priority.

## Background compaction

- Automatic compaction starts before the limit is reached (around 70 % usage)
  and guarantees safe continuation at high usage (around 90 %).
- Background compaction has a session-scoped context: it does not fail with
  `context canceled` merely because an individual agent task finished or was
  stopped, and it is cancelled cleanly when switching sessions or exiting.
- Snapshots are taken only at complete tool-call/result boundaries. Orphaned tool
  calls are diagnosed without rerunning commands of uncertain execution state;
  calls still in flight are protected.
- If no background snapshot is available at the critical threshold, a controlled
  foreground recovery attempt runs.
- Failed background compaction backs off instead of retrying immediately.
- Manual and automatic compaction use the same semantic criteria; only snapshot
  timing and execution flow differ.
- On rejection or fallback, concrete token estimates, achieved savings, and the
  reason are shown.

## Context estimation

- A raw JSON-byte heuristic is too inaccurate and can overestimate real usage
  several times over.
- Actual `usage.input_tokens` from the Responses API calibrates the estimate;
  history growth since the measurement is added, plus a safety margin (currently
  15 %).
- Calibration is invalidated or re-evaluated when switching model or provider,
  starting a new chat, or changing input parameters.
- `/status` distinguishes measured API values, `usage-calibrated` estimates, and
  uncalibrated `heuristic` estimates, and reports `cached_tokens` and
  `reasoning_tokens` separately. Cached input tokens still occupy context even
  when billing is cheaper.
