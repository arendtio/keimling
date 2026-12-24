# Watches: lifecycle, states, and cleanup

A watch is a durable wake that belongs to one *place*: an agent instance
(`agents/<id>/watches.json`) or a workspace chat (`threads/<thread>/watches.json`).
Both places use the same file format, the same tools, and the same runners
(`src/agent_alarms.go`, `src/agent_watch.go`, `src/agent_watch_run.go`).

This document defines which watches are **active**, which are **inactive**, what
each runner does with them, and how stale entries leave the file.

## Kinds

| Kind | Trigger | Notes |
| --- | --- | --- |
| `time` (or empty) | `fire_at` on the clock | one shot, unless `every` is set |
| `interval` | `every`, runs a step chain | repeating; never removes itself |
| `file` | fsnotify on `path` | one live watcher per watch |
| `command` | a long-running shell command, one result per stdout line | one live process per watch |

Every kind may carry a step chain (`steps`) and a condition (`condition`,
`value`). A wake is queued only when the condition matches.

## Active and inactive

A watch is **active** when it can still fire:

- it is not switched off by the user (`disabled` unset), and
- for `file`/`command`: its process has not ended (`exited` empty), and
- for a one-shot `time`: its fire time is not older than the replay window
  (`missedWakeMaxAge`, 24h), or its wake is already queued (`fired_at` set).

A watch is **inactive** in exactly these cases:

| Case | Marker | Meaning |
| --- | --- | --- |
| switched off by hand | `disabled: true` | the user paused it; reversible |
| process ended | `exited: "command ended"` (or the start error) | a `command` watch will not be restarted |
| expired one shot | `fire_at` older than 24h, `fired_at` empty | nothing to wake for any more |

`interval` watches never fall into "expired": they move on to the next interval
instead (`dueWatches`/`fireDueThreadWatches`). They only leave through a cancel.

One predicate decides "off": `watchOff(w)` (disabled or ended). The sidebar and
any outside reader use `watchActive(w, now)`, which adds the one-shot expiry.
No caller re-implements either test.

## What a runner does

| Runner | Active | Inactive |
| --- | --- | --- |
| `fireDueThreadWatches` (thread time watches) | queues the wake, sets `fired_at` | left untouched; expired one shots are dropped |
| `dueWatches` (agent instance time watches) | queues the wake | left untouched; expired one shots are dropped |
| `runDueIntervalWatchesAt` | runs the chain, schedules the next interval | skipped |
| `ensureLiveWatchesAt` | arms file watcher / command process | skipped, and a running process is stopped |
| `agentWatchNeedsProcess` / `threadWakeDue` | keeps a worker alive | does not |
| sidebar (`GET /api/watches` → Now view) | one row | not shown by default |

## Why rows stayed in the sidebar

The Now view rendered the raw file (`handleWatches` → `viewedWatches` in
`src/appserver.go`, `renderNowWatches` in `src/webui/assets/app.js`). Only one
case ever removed itself: a handled one-shot time watch of a workspace chat
(`dropThreadWatch`). Everything else stayed forever:

- an `interval` watch is only rescheduled, by design (REQ-WC-4);
- a `command` watch got `exited: "command ended"` and stayed a row that could
  never fire again — the runner skips it, so it is a zombie;
- an agent instance's expired one-shot left the file only on the next pump, and
  a disabled or ended watch had no marker the UI could use at all.

On top of that the UI set `class="now-watch exited"` while `app.css` had no
`.exited` rule, so an inactive row looked exactly like an active one.

## Cleanup rules

- **R1 One predicate.** `watchOff` decides "switched off or ended" for every
  runner and the arming step; `watchActive` adds the one-shot expiry for
  readers outside a runner. No caller re-implements either test.
- **R2 Inactive stays in the file.** A disabled or ended watch is data, not
  garbage: the user may switch it on again. Files therefore keep inactive
  entries; nothing is deleted behind the user's back except an expired one shot.
- **R3 Inactive is never armed.** No process, no fsnotify watcher, no queued
  wake. On disable the running process is killed, the watcher closed, and the
  queued wakes of that watch removed (`takeWatchWakes`), so an off watch cannot
  wake the chat once more.
- **R4 Expired one shots are dropped** on the next pump, as before.
- **R5 Removal is explicit.** The user or the agent cancels a watch
  (`cancel_watch`, sidebar remove). Deleting the place removes its file
  (`stopPlaceWatches`).
- **R6 No new timers.** Cleanup happens inside the existing 2s wake pump and on
  request; there is no separate sweeper.

## Sidebar

- The Now view lists active watches only ("I only want to see what will wake
  this chat").
- Each row has one small **Off** button. It calls the watch API and disappears
  from the list because the watch is now inactive.
- Below the list one line says how many inactive watches this chat holds, and
  toggles them. An inactive row offers **On** (make it active again) and **×**
  (delete); a watch whose process ended offers **Start**, which clears `exited`
  so its process starts on the next pump. An expired one-shot offers only **×**,
  because its moment is gone. With no inactive watch the line is hidden.

## HTTP

`GET /api/watches` returns every watch of the chat on screen, active or not,
with `disabled` and `exited` set. The UI decides what to draw.

`POST /api/watches` takes `{ "id": "...", "enabled": false }` to switch a watch
off or on, and `{ "id": "...", "remove": true }` to delete it. The response is
`{ "ok": true, "id": "...", "enabled": bool, "removed": bool }`.

## Tool surface

`list_watches` keeps returning every watch, but marks an inactive one
(`exited`, `off`), so an agent can see what it turned off instead of silently
losing it. `create_watch` behavior is unchanged; its description and the agent,
thread, and workspace prompts now steer the model to condition-filtered watches
(run the check in steps, wake only on a match), to keep very few watches, and
to list/cancel stale or duplicate watches before adding one because every wake
interrupts thinking.
