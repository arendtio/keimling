# Model-request tracing

A wrong tool call is diagnosed by reading the request that produced it. Keimling
can record that request.

## What is recorded

One JSONL line per model call, holding byte for byte the JSON body the transport
received, plus the text the model produced and thread/agent ids. The body is
taken from what `Respond` marshaled (`builtChatBody`), so every wire family —
Responses, Chat Completions, Messages, Gemini — is covered by the same record.

Each chat or agent instance owns a directory named after it, with one record
file per model call, so a chat keeps its records across restarts and the first
request after a restart sits beside the later ones. That comparison is the
point: process state differs right after a start.

```
~/.local/share/keimling/trace/<workspace>__<thread>/<timestamp>-<pid>.jsonl
~/.local/share/keimling/trace/agent-<instance>/<timestamp>-<pid>.jsonl
```

## Turning it on

Settings → Behaviour → *Trace model requests* (off by default), or the `tracing`
tool. It is one global setting: a chat in any workspace is recorded once it is
on. The directory, a match expression, and the per-chat keep count are settable;
an empty expression records every request, and a keep count of 0 (default) keeps
every record.

## The match expression

A Go (RE2) regular expression, tested against what the model produced:

- the visible answer text,
- the reasoning text,
- every tool call as its name followed by its raw JSON arguments,
- joined by newlines.

It is an unanchored substring match, case-sensitive unless the expression says
`(?i)`, and `.` does not cross a newline unless it says `(?s)`. A request that
failed without an answer matches nothing and is not recorded. With a match set,
a request is recorded only when its own answer matches — the earlier turns that
led there are not, so record one turn before the failure when the history
matters.

## Reading it

`trace_log` takes `chat:workspace/thread` (or nothing for the current chat) and
names the trace directory. `entry=0` lists the newest requests, `entry=1` returns
the newest in full. A record longer than the reply allows is named by the path of
its record file; `read_file` or `data_processing` scans it.

## Limits

- Trace keep sets how many newest recorded calls each chat retains. 0 (the
  default) keeps every record; a positive N removes older record files after a
  write, so the cost per request is one file write plus listing the directory,
  not rewriting a growing file.
- Each record is capped at 8 MiB and a capped record is flagged `truncated`.
- Attachments and file contents travel in the body, so the dumps hold whatever
  the prompt held.
- Side calls (review, filtering, compaction, titles) go through their own paths
  and are not part of the chat trace.
- Older single-file `<chat>.jsonl` dumps are still readable by `trace_log`, but
  new records go into the per-chat directory.
