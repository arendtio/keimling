# Decision proposal: decision purpose and generation models

Status: implemented for the first slice, plus dedicated generation tools and
purpose model choices. Video input for models remains step 2.

## Agreed decisions

- The decision purpose is a normal purpose model selector in Settings. Any
  configured model can be chosen, whether a dedicated cheap decision model or
  a normal text/chat model. No capability flag or model restriction.
- `delegate` supports all generation modalities directly in the first slice:
  image, video, and audio generation.
- Dedicated `generate_image`, `generate_video`, and `generate_audio` tools use
  purpose model choices (`image_generation_model`, `video_generation_model`,
  `audio_generation_model`). `delegate` keeps flexible per-call generation
  model selection. Generation calls accept one optional image or audio reference
  when the model declares that input capability; image references map to
  OpenRouter `input_references`/chat content and OpenAI-compatible multipart
  `/images/edits` and `input_reference`; unsupported adapter/media combinations
  return an explicit error.
- Model readability of generated video is step 2, not part of the first
  slice. OpenAI live/realtime models may already support video input; verify
  that in step 2.

## Current state (facts from the code)

- Side-task models are individual config fields, not a generic purpose registry:
  `main.go:19` (`Config`), `main.go:116` (`fileConfig`). Existing roles include
  `AuxiliaryModel` (review, output filter, autopilot), `VisionModel`,
  `SpeechModel`, `RealtimeModel`, compaction, and legacy delegate fields.
- Model resolution for side tasks lives in `auxiliary_model.go:27-71`:
  task flag first, then `auxiliary_model`, then the run/chat model. A saved
  model that no configured provider offers falls back to the chat model with
  one warning. This is the existing pattern a decision purpose should reuse.
- Auto-mode approval review already runs as a side task on `auxReview`
  (`auxiliary_model.go:31,125`), using `Client.Review`
  (`policy.go:636`) with a strict JSON verdict schema `approve`/`ask`
  (`policy.go:793`). Output filtering and autopilot supervision also use
  `AuxiliaryModel`; thread titles use the legacy `--delegate-fast-model`.
- Providers and models separate endpoint/credentials from curated model entries
  (`provider_model.go:9-30`). Model capabilities are currently input/speech
  flags: `sees_images`, `hears_audio`, `transcribes`, `speaks`, `realtime`.
  There are no generation capability flags.
- `delegate` is text-only:
  - arguments are `task`, `context`, `profile`, `image`, `source`, `tools`
    (`delegate.go:14-24`);
  - `profile` only selects reasoning effort and always uses the caller's chat
    model (`delegate.go:32-48`);
  - tool-less mode calls the chat endpoint (`delegate.go:52`) and can attach
    one image (`delegate.go:26-30,316`);
  - tools mode runs a nested agent loop.
- Multimodal input:
  - Images: newest user picture goes straight into the chat as `input_image`
    when the model can see (`chat_files.go`, recent commit "Send pictures
    straight into the chat"); otherwise the model is told to call `delegate`
    with `image` or reads a path.
  - Audio: native audio input exists for models with `hears_audio`; audio
    upload limit is 8 MB (`chat_files.go:36-38`).
  - Video: no video input capability or model path exists yet.
  - Text to speech: `SpeechModel` gives the dedicated purpose for Read aloud;
    assistant messages are synthesized through `/api/speech` and played as they
    arrive. Tool events are not read aloud.
- Files produced by tools are plain paths in the workspace; share/artifact
  mechanisms exist (`share_file`, `show_artifact`, `artifact.go`) and chat
  attachments carry paths.

## Idea 1: dedicated Decision Model purpose

### Problem

Auto-mode approval review and similar small verdict/classification calls use
the auxiliary model or the chat model. A dedicated model could do them
quicker and cheaper, but any normal text/chat model must remain selectable.
Leaving the purpose empty must keep today's behavior.

### Proposed design

1. Add a `decision_model` purpose (config field plus optional provider id),
   resolved through the same helper pattern as `auxiliary_model.go`:
   `decision_model` -> `auxiliary_model` -> chat model. The Settings selector
   accepts any configured model. If unset, nothing changes. If the saved
   model is not offered by a configured provider, fall back and warn once, as
   today.
2. Route the auto-mode approval review (`approvalReview` -> `auxReview`) to
   the decision purpose first. Reuse `Client.Review` and its strict JSON
   verdict schema; no new review prompt is needed.
3. Candidate second call sites, only if cost/latency shows a real win:
   output-filter classification, autopilot supervision decisions, or other
   binary verdicts. Thread titles are not decisions and should stay on their
   current path. Start with approval review only, measure, then expand; do
   not bulk-switch all auxiliary tasks.
4. Settings UI/API: expose one model selector for Decision Model beside the
   existing auxiliary/vision/speech selectors (`appserver.go:2337-2346` and
   the corresponding web UI settings block). Persist through `fileConfig` so
   it survives restart.

### Options

- A (recommended): dedicated purpose with fallback chain and one call site
  first. Small, local, optional.
- B: treat "Decision Model" as a UI alias for `auxiliary_model`. Less code,
  but mixes review/filter/autopilot and title flags under one label.
- C: generic purpose registry replacing all per-purpose fields. Cleaner
  long-term, but a much larger refactor not needed for this request.

### Risks / checks

- The decision model must reliably follow strict structured output and the
  approval policy; keep the existing ask-on-mismatch behavior.
- Reasoning effort/JSON-schema support differs by provider/model; a bad
  verdict must fail toward asking the user, never auto-approve.
- Keep the normal model usable: empty setting = exact current behavior.
- Verify with unit tests for resolution/fallback and an approval-policy test
  where the decision model returns approve/ask.

## Idea 2: generation models (image / video / audio) via delegate

### Problem

Generation models (image, video, audio) are not represented in the model
catalog or delegate. If added, generated files must be usable by other
models afterwards: e.g. image model produces a concept image, then a normal
vision chat/delegate model inspects it and builds an SVG. Delegate should be
the flexible entry point and admins should choose which models are available
to it.

### Proposed design

1. Model catalog: extend `providerModel` with generation capabilities, e.g.
   `generates_images`, `generates_video`, `generates_audio` (or an explicit
   model role/kind). Keep input capabilities as separate flags. Video input
   (`sees_video`) is a step-2 item; today only images/audio are inputs.
2. Delegate model selection:
   - add an optional `model` argument (or purpose selector) to `DelegateArgs`
     so callers can pick a model; when omitted keep the current chat-model
     behavior and profiles;
   - expose a Settings allow-list of models available to delegate, so
     generation models are opt-in and regular models remain available;
   - validate that a chosen model is configured and enabled for delegate.
3. Generation call adapter:
   - detect generation capability and call the provider's generation API
     instead of the chat completion path (image generation, video generation,
     audio generation have different endpoints, request formats, sync/async
     job handling and response encodings; provider-specific adapters are
     needed, plus polling for long-running video jobs);
   - write the resulting bytes to a workspace file with a deterministic,
     unique name (and optionally register/share it);
   - return the saved path plus short metadata in the delegate result, not
     raw bytes in the model context.
4. Chaining generated files into other models:
   - image -> existing `delegate` with `image: <path>` on a vision model (or
     direct chat input) already works; the path from the generation result is
     enough;
   - audio -> existing native-audio input path for models with `hears_audio`
     (and later playback if speech/audio playback is finished);
   - video -> step 2. In the first slice a generated video is saved/shared as
     a workspace file; model readability follows later (check whether OpenAI
     live/realtime models already accept video input).
5. Preserve approval and spend visibility: generation calls are side effects
   and should follow the normal approval/tool policy and spend/usage logging
   where the provider reports cost. Completed generation calls write a
   `generation` ledger record under the calling chat's thread, with provider
   usage/cost when returned or configured request pricing as the fallback.

### Options

- A (agreed): capabilities on `providerModel` + optional delegate model
  argument + settings allow-list; delegate supports image, video, and audio
  generation directly in the first slice. Video model input is step 2.
- B: separate dedicated tool(s) instead of `delegate`. Less flexible than the
  requested "delegate should choose among configured models", but simpler tool
  schema.

### Risks / checks

- Provider differences and exact API support (including OpenRouter) must be
  verified per provider before coding; do not assume one common endpoint.
- Model id/pricing/capability flags are manual in Settings, so wrong flags
  cause failed calls; return a clear error when a non-generation model is
  asked to generate or vice versa.
- Large binary outputs: keep them on disk, cap sizes, and avoid sending bytes
  through chat context/tool results.
- Video input remains a gap; generated video can be saved and shared but not
  yet "looked at" by a model unless video input/frame extraction is added.
- Playback for generated audio/speech is currently not built.

## Implemented in the first slice

- Decision purpose: `decision_model` config setting, `--decision-model` flag,
  Settings selector (all configured models), fallback
  `decision_model` -> `auxiliary_model` -> chat model, and approval review
  routed through it (`auxiliary_model.go`, `main.go`, `appserver.go`, web UI).
- Generation models: `generates_images`, `generates_video`, `generates_audio`,
  and `delegate` (allow-list opt-out; an older model without the field stays
  available) flags on saved provider models, catalog prefill, and Settings
  checkboxes. `speaks` marks the speech-synthesis purpose, while
  `generates_audio` covers speech and music/audio generators; they are
  separate flags, and a saved model without explicit generation flags gets a
  warning in Settings instead of a guessed fallback.
- Delegate: optional `model`, `modality`, `voice`, and `audio` arguments;
  selected models must be enabled for delegate; `modality`/`voice` without a
  model is an error instead of a silent chat fallback; generation calls save
  output files under `<workspace>/generated/` and return the path
  (`delegate.go`, `generation.go`). An empty `voice` is omitted so
  provider-specific voices (e.g. Bella for ElevenLabs) are not replaced by a
  bogus default.
- Providers: OpenAI-compatible `/images/generations`, `/audio/speech`, and
  `/videos` (create, poll, content); OpenRouter image-capable chat models use
  `/chat/completions` with `modalities: ["image","text"]` (falling back to
  `/images`); OpenRouter audio transport is chosen from the saved catalog
  `endpoints` metadata: `/audio/speech` uses speech, while chat-audio models
  (Lyria 4) stream `/chat/completions` with `modalities: ["audio","text"]` and
  `stream: true`, accumulating `delta.audio.data` base64 chunks. Missing
  endpoint metadata yields an explicit error/Settings warning, not a guess.
  Exact OpenRouter/video response shapes should still be verified against live
  provider docs before relying on them.
- OpenRouter routing variants such as `:floor` and `:nitro` are suffixes on
  the model id, not separate catalog entries. Model lookup and catalog prefill
  match the base id against a saved variant, and the configured variant id is
  sent to the provider.
- Older saved models without the new capability flags are not guessed from
  their names; Settings shows a warning and the delegate error names the missing
  flags so the user can set them there.
- Text to speech: catalog voice metadata and default voice are saved on speech
  models; Settings shows the Text-to-speech voice choice and sends `speech_voice`
  plus an optional `speech_speed` multiplier (0 plays at normal speed). The
  browser applies the multiplier as `playbackRate` with pitch preserved
  (`preservesPitch`) to both blob-chunk and MediaSource stream playback, so it
  works with models that do not accept a provider speed parameter (for example
  ElevenLabs v4). The provider request does not carry a `speed` field.
  `/api/speech` resolves configured voice -> model default -> first catalog voice
  -> fallback, and records `speech` ledger records under the calling chat's
  thread using spoken characters and prompt price. When `speech_rewrite` is on
  (default), the side-task model rewrites the full message once before synthesis
  (naming model versions, slash alternatives, paths, code, and symbols) and
  records a `speech_rewrite` ledger call; with rewrite off the raw text goes to
  synthesis. The client detects `MediaSource` + `audio/mpeg` + `ReadableStream`
  support and sends `stream: true`; the server then makes one TTS request with
  `stream_format: "sse"` and `output_delivery: "stream"`, forwards decoded audio
  frames, and the client plays them continuously through Media Source Extensions.
  Without that capability the server splits the rewritten text into sentence or
  paragraph chunks and returns complete MP3 chunks that the client plays in
  order; a streaming request answered without an event stream is an error.
  Turning Read aloud off aborts pending requests and playback. Delegate/subagent,
  approval review, and media generation calls share the calling chat's client and
  ledger thread (`generation_spend_test.go`), so their costs appear in that
  chat's spend.
- Chaining: generated images work as delegate image input; generated audio
  works as delegate audio input for models with `hears_audio` (converted for
  Responses, Chat Completions, and Gemini; Anthropic Messages skips audio).
  Generated video is saved/shared but model input remains step 2.

## Open questions (post first slice)

- Should the decision purpose also control output filtering / autopilot
  supervision, or stay on approval review first?
- Should generated files be registered automatically as artifacts or left under
  `<workspace>/generated/`?
- Provider-specific verification for OpenRouter media endpoints and OpenAI
  live/realtime video input (step 2).
