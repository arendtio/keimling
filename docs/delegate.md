# Delegate and subagents

`delegate` has two modes.

`tools: "none"` (the default) is one model call. It has no tools, no MCP, no
file access, and no main conversation history; `source`, `context`, `image`,
and `audio` are the only inputs. This is the bounded second opinion.

`tools: "all"` runs a nested agent loop with the caller's tools. It takes a
task and context only; a source, media, or model belongs to the tool-less mode.

## Model selection and generation

- `model` selects a configured model that is not removed from the delegate
  allow-list in Settings. Older saved models without the field remain
  available; unchecking **Available to delegate** removes a model. An omitted
  model keeps today's behavior (chat model, or the image-analysis model when
  an image is passed).
- Generation models carry `generates_images`, `generates_video`, or
  `generates_audio`. Delegate calls the matching provider endpoint and writes
  the result to `<workspace>/generated/` with a unique filename, returning the
  absolute path instead of binary bytes in the context. `speaks` does not
  imply `generates_audio`; a model saved without flags gets a Settings warning
  and a clear delegate error.
- `modality` resolves a model that declares several generation capabilities
  and `voice` selects the audio voice; both require an explicit `model` and
  are rejected otherwise. An empty `voice` is omitted from the request rather
  than defaulting to a provider-specific value. Generation calls reject
  `source`, `image`, and `audio` inputs.
- Errors for a disabled/unknown model list the models currently available to
  delegate so the caller can retry with an enabled id.
- Generated images and audio feed later calls through `image: <path>` and
  `audio: <path>` on a model that sees/hears them. Generated video is saved
  for now; model video input is a later step.
- In the chat transcript, generated images show as a column-width inline
  preview; clicking opens a focus overlay with a top-right download button.
  Generated audio and video show a small inline player with a Download link.
  The UI reads them through the authenticated `/api/workspace-file` endpoint
  (Range requests supported), so previews survive a reload.
- Provider adapters currently use OpenAI-compatible `/images/generations`,
  `/audio/speech`, and `/videos` (create, poll, content). OpenRouter image
  generation first tries `/chat/completions` with `modalities: ["image","text"]`
  (needed by models such as Gemini Nano Banana) and falls back to `/images`.
  Audio transport comes from the OpenRouter catalog `endpoints` metadata saved
  on the model: `/audio/speech` models use speech, while chat-audio models
  such as Lyria 4 use streaming `/chat/completions` with
  `modalities: ["audio","text"]` and `stream: true`. Missing endpoint metadata
  is an explicit Settings warning/error instead of a blind fallback. Live
  provider response shapes should be verified when adding a new provider.
- OpenRouter routing variants (`:floor`, `:nitro`, …) are model-id suffixes,
  not separate catalog entries. Lookup and catalog prefill match the base id
  and send the saved variant id to the provider.
- Older saved models without generation flags are not inferred from their model
  names. Settings warns that capability flags are missing, and delegate returns
  an explicit error naming the missing flags.

## The nested loop

- It uses the caller's model profile, workspace, credentials, MCP manager, and
  approval channel.
- The tool list is `filterGrantedTools(caller.chatExtraTools(),
  caller.instanceToolGrant())`, with `delegate` and `finish_task` removed.
  `delegate` would recurse; `finish_task` belongs to the parent task. A caller
  that grants nothing still grants nothing.
- Every tool call goes through the normal approval gate. A subagent cannot
  approve an action; a call that would ask the user asks the same user.
- The subagent writes a temporary journal. Only its final answer returns to the
  parent, so its tool results do not flood the parent transcript.
- Model calls use the caller's client and spend hook, so their cost (and any
  generated image/video/audio usage) lands in the parent chat's spend thread.
- The loop stops after the configured `max_steps` (default 200), the same
  global limit as the parent. A missing final answer is an error, not a
  half-finished transcript.
- Tool findings are skipped inside the subagent: the raw result is already in
  its temporary transcript, and a finding would cost one more model call per
  tool.

## Why not always `all`

The tool-less call is cheaper, predictable, and has no side effects. A
subagent that can edit files or run commands should be a deliberate choice.
