# Keimling documentation

This directory describes what Keimling is meant to be, how it works, and which
rules its tools follow. It is derived from the consolidated product and
architecture concept and uses the current project name throughout; the project
was previously called *tinyagent*.

## Contents

| Document | Topic |
| --- | --- |
| [concept.md](concept.md) | Product vision, guiding principles, platform, provider integration, reliability |
| [agent-loop.md](agent-loop.md) | Terminal REPL, slash commands, approval modes, autopilot |
| [tools-and-editing.md](tools-and-editing.md) | Tool surface, file reading, `edit_file`, `write_file` |
| [context-and-history.md](context-and-history.md) | JSONL journal, model switching, semantic compaction, context estimation |
| [spend-ledger.md](spend-ledger.md) | Cost and provider balance history: where the ledger lives and how to delete it |
| [security-and-quality.md](security-and-quality.md) | Safety rules, deferred work, acceptance criteria |
| [camera-share.md](camera-share.md) | Live camera share beside the chat and the `camera_snapshot` tool |
| [watches.md](watches.md) | Watch lifecycle: active vs inactive, which runner arms what, cleanup rules, sidebar controls |
| [model-trace.md](model-trace.md) | Recording the exact model request: switch, match expression, reading a chat's dump |
| [cli-parity.md](cli-parity.md) | Web-UI vs CLI feature parity: per-feature matrix, gaps, ambiguities |
| [agents-as-files.md](agents-as-files.md) | Agent definitions in `.agents/`: file format, precedence, mode override, export |
| [provider-support-matrix.md](provider-support-matrix.md) | Provider/API-family support matrix, OpenRouter gaps, and audit maintenance rules |

## Related documents

- [`../README.md`](../README.md) — what it is, how it runs, flags, configuration, and build
- [`../src`](../src) — implementation

## Status conventions

These documents mix agreed design and verified behaviour. Statements that
describe something not implemented yet are marked as *planned* or *deferred*.
Configuration paths, flags, and commands match the current implementation:

- configuration: `~/.config/keimling/config.json`
- session data: `~/.local/state/keimling/`
- binary: `./keimling`, built from `src/` with `make`

## Language

The documentation is English to match the source code, tool descriptions, and
prompts. Conversations with the agent can happen in any language.
