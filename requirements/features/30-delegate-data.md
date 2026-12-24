# Feature: Ask a delegate about data

## REQ-DD-1 A delegate can read a named source

- **Bin:** explicit requirement
- **Statement:** The user shall be able to ask a question about a file, a stored tool result, or a section of this chat through a delegate. The bytes shall be sent only on that delegate call. The main conversation shall keep the question and the answer. A source larger than one delegate call shall be split by its records, the same question asked of each part, and the answers combined. The main conversation shall still be one question and one answer.
- **Origin:** User, 2026-11-13 (quote: "ich hab beispielsweise irgend 'ne unbekannte Datei, ich schmeiß die gegen ein LLM mit irgend 'ner Fragestellung und ich krieg irgend 'ne sinnvolle Antwort zurück" and "ich kann damit einen relativ großen Datei relativ schnell analysieren" and "in meinem Hauptthread, also da, wo ich meine Unterhaltung führe, diesen ganzen Kontextmüll gar nicht drin habe"). Same day, confirming the shape: "klingt gut, bitte umsetzen" after the proposal that the harness loads a path, a reference, or a section, and splits a larger source by records.
- **Rationale:** Pasting the file into the conversation spends the main context on bytes the question does not need to keep, and a file the model cannot see the shape of cannot be queried exactly.
- **Fit criterion:** A delegate call that names a file path sends that file's text on the delegate request and the tool result is the answer, not the file. A list larger than one delegate call is sent as more than one part, each part smaller than the call budget, and the tool result is one combined answer. The tool arguments do not contain the file text.
- **Priority:** shall
- **Status:** confirmed

## REQ-DD-2 One call follows the current model's context

- **Bin:** explicit constraint
- **Statement:** The amount of source text placed in one delegate call shall follow the context size of the current model. There shall be no fixed byte ceiling on that amount.
- **Origin:** User, 2026-11-13 (quote: "ich find das gut, das an die Kontextgröße des aktuellen Modells zu hängen" and "ein hartes Limit will ich eigentlich gar nicht. Weil das ist ja auch nicht besonders zukunftsträchtig, wenn's demnächst Modelle gibt, die vielleicht noch größere Kontexte verarbeiten können").
- **Rationale:** A fixed ceiling stays small after models with larger windows exist, so a file that would fit in the current model is split or dropped for a number that no longer matches the model.
- **Fit criterion:** With the current model configured for 1,000,000 tokens, one delegate call can carry a source larger than 400 KiB. With the current model configured for a smaller window, a source larger than that window is split, and each part stays within the window. Raising the configured window raises the bytes one call can carry, without a second constant cap.
- **Priority:** shall
- **Status:** confirmed

## REQ-DD-3 A lookup or a projection is not a delegate task

- **Bin:** explicit requirement
- **Statement:** A named file or chat shall be opened directly. A lookup, a projection, or a short quote shall use a data program or a file read. A delegate shall be used for a judgment, a summary, or a second opinion. A data result that comes back as a reference shall be treated as complete.
- **Origin:** User, 2026-11-14 (quote: "ok, mache die korrekturen"), accepting the reading of the scenario runs from that day: a named path was searched for first, a single cell and a short chat were sent to a delegate, and a finished projection was split into inline slices.
- **Rationale:** Each of those steps is another model call. The data program already returns the cell, the quote, and the projection.
- **Fit criterion:** The work instructions tell the model to open a path the user already named, to use a data program or a file read for a lookup, a projection, or a short quote, and to stop when a data result comes back as a reference. The delegate tool description reserves the delegate for a judgment, a summary, or a second opinion.
- **Priority:** shall
- **Status:** confirmed

## REQ-DD-4 A delegate can use the caller's tools on request

- **Bin:** explicit requirement
- **Statement:** A delegate call with `tools: "all"` shall run a nested agent loop with exactly the tools the caller is granted, under the caller's approvals. The default `tools: "none"` shall stay one model call without tools. The nested loop shall not offer `delegate` or `finish_task`, shall return only its final answer, and shall stop at the configured `max_steps` (default 200).
- **Origin:** User, 2026-11-26 (quote: "Ich hätte jetzt gedacht, dass Delegate grundsätzlich alle Tools hat, die der aufrufende Agent oder das aufrufende Thread-Chat zur Verfügung hat, also dass das qualifiziert wird von der Berechtigung her").
- **Rationale:** A subagent that can read, run, and filter with the caller's own permissions can do bounded work without spending the parent transcript on every tool result; making it opt-in keeps the cheap tool-less call as the default.
- **Fit criterion:** A caller with an `exec` grant can ask `tools: "all"` for a task that runs `exec`; a caller without that grant cannot. A call that would ask the user asks the same user. A `tools: "all"` request does not expose `delegate` or `finish_task` to the subagent, and the parent receives one answer rather than the subagent's tool transcript.
- **Priority:** shall
- **Status:** confirmed

## Delegate model selection, generation, and media inputs

- `delegate` accepts optional `model`, `modality`, `voice`, and `audio` fields.
  `model` must name a configured model available to delegate; `modality` and
  `voice` require `model`.
- A generation model (`generates_images`, `generates_video`, or
  `generates_audio`) writes its result to `<workspace>/generated/` and returns
  the saved path plus metadata; binary data does not enter the chat context.
  Missing capability or endpoint metadata is a clear error (and a Settings
  warning), not a guessed fallback. Image, video, and audio generation are
  supported in the first slice. Generated files appear inline in the chat
  transcript: images as column-width previews with a focus overlay/download
  button, audio and video with small players and download links.
- Generated images and audio can be passed to later delegate calls via `image`
  and `audio` on models with `sees_images` / `hears_audio`; generated video
  model input remains a later step.
- The `generate_image`, `generate_video`, and `generate_audio` tools use the
  purpose model choices `image_generation_model`, `video_generation_model`, and
  `audio_generation_model` in Settings (with their provider ids). Empty disables
  the tool until a model is chosen. Optional `image` and `audio` paths are
  reference inputs when the model declares `sees_images` / `hears_audio`.
  Generation models called through `delegate` accept the same media inputs.
  Local image references are sent as provider image inputs: OpenRouter video
  uses `input_references`, OpenRouter image chat uses image content parts, and
  OpenAI-compatible providers (OpenAI, LiteLLM, local) use multipart
  `/images/edits` for image input and multipart `input_reference` on `/videos`
  for video input. Unsupported media or providers give a clear error instead of
  silently ignoring the input.
- The Settings purposes section keeps each purpose compact, with explanations
  behind info buttons rather than inline paragraphs.
- **Priority:** shall
- **Status:** confirmed
