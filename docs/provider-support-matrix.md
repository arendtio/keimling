# Provider API support matrix

This document is the checked-in reference for what Keimling currently implements
for each provider and API family. It separates **implemented behavior** (code and
tests in this repository) from **known gaps** and **external API information** that
has not been implemented or not yet verified.

Use it together with the `provider-api-audit` workspace skill. Do not treat this
table as proof that an upstream API is unchanged: an audit compares it against
current code/tests and current official sources.

## Status conventions

| Status | Meaning |
| --- | --- |
| `implemented` | Covered by code and automated fixture/unit tests in this repository. |
| `partial` | Main path exists, but an upstream endpoint, field, or edge case is not covered yet. |
| `known gap` | Upstream capability exists or was proposed but Keimling does not use it yet. |
| `alpha` | Upstream explicitly marks the API/endpoint unstable; changes may be expected. |
| `unverified` | Mentioned in docs or assumptions, but not checked against code/tests or a live response. |

## API families

The base URL usually decides which wire format Keimling speaks; `kind` is the
vendor label for provider-specific behavior. See `src/chat_api.go` and
`src/provider_model.go`.

| Family | Base URL trigger | Request endpoint | Auth / headers | Used for |
| --- | --- | --- | --- | --- |
| OpenAI Responses (`responses`) | Default when no other trigger matches | `{base}/responses` | `Authorization: Bearer`, `User-Agent`; optional `x-opencode-session` | Main chat, streaming, tools, side tasks, compaction and filtering |
| Chat Completions (`chat-completions`) | Base URL ends in `/chat/completions` or `/completions` | Base URL directly if it ends in `/chat/completions`, otherwise `{base}/chat/completions` | `Authorization: Bearer`, `User-Agent` | Chat/stream/tools translation; OpenRouter image/audio chat fallback |
| Anthropic Messages (`messages`) | Base URL contains `anthropic` or ends in `/messages` | Base URL if it ends in `/messages`, otherwise `{base}/messages` | Bearer; `anthropic-version: 2023-06-01`; `x-api-key` on `anthropic.com` | Chat/stream/tools translated to Messages; prompt caching fields |
| Google Gemini (`gemini`) | Base URL contains `google` or `generativelanguage` | `{base}/models/{model}:streamGenerateContent?alt=sse` | `Authorization: Bearer` | Chat/stream translated to Gemini SSE |
| Decisions (`decisions`) | Base URL ends in `/decisions` | Base URL directly; a plain provider root gets `/decisions` appended for the approval gate | `Authorization: Bearer` | Approval review only; not a general chat route |
| System One (`systemone`) | Base URL ends in `/systemone` | Base URL directly | `Authorization: Bearer` | Approval review through LiteLLM System One |

Related code/tests: `src/chat_api.go`, `src/messages_api.go`,
`src/chat_completions.go`, `src/chat_api_test.go`, `src/messages_api_test.go`,
`src/policy.go`.

## Provider matrix

| Provider / kind | Detection | Catalog / discovery sources in use | Realtime / live | Media and speech | Budget |
| --- | --- | --- | --- | --- | --- |
| `openai` (direct or generic OpenAI-compatible) | `kind=openai`, or `auto` with no known vendor match | `GET {base}/models`; startup check also reads `/models`; no capability fields | WebRTC: `POST realtime/client_secrets` then `POST realtime/calls`; WS: `{base}/realtime?model=…`. GPT-Live: WS `{base}/live/sessions`, WebRTC `POST {base}/live/sessions` | `/images/generations`, `/images/edits` (multipart), `/videos` (multipart or JSON + poll `/videos/{id}` and `/content`), `/audio/speech`, `/audio/transcriptions` | Not supported; budget line omitted |
| `openrouter` | `kind=openrouter`, or URL contains `openrouter` | `GET {base}/models?output_modalities=all`; `GET {root}/audio/speech/models` for voices; `GET {root}/api/alpha/realtime/models` with Bearer key for realtime alpha. LiteLLM management probes are skipped | `alpha`: WebSocket-only `{origin}/api/alpha/realtime?model=…` with Bearer key; works for classic Realtime and `openai/gpt-live-*`; `/api/realtime/sdp` returns conflict. Session transport `websocket` | Image: `/chat/completions` with `modalities:["image","text"]`, fallback `/images`; video: JSON `/videos` with `input_references`; audio: catalog-selected `/audio/speech` or `/chat/completions`; speech voices from catalog; transcription uses standard `/audio/transcriptions` | `GET {root}/api/v1/key` with chat key; `GET {root}/api/v1/credits` with management key |
| `litellm` | `kind=litellm`, or URL contains `litellm` | `GET {base}/models`; optional `GET {root}/model_group/info` and `GET {root}/model/info` (401/403/404 leave the list intact); root strips `/v1` and `/api` | Through the proxy: WebRTC `POST realtime/client_secrets` with `{"model": …}` then `POST realtime/calls`; WS `{base}/realtime?model=…`; GPT-Live path follows the shared model detection | Standard OpenAI-compatible media/speech routes selected by base URL/model metadata | `GET {root}/key/info` |
| `opencode` | `kind=opencode`, or URL contains `opencode.ai` | `GET {base}/models`; additionally `GET {go root}/inference/go/v1/models` marks Go models and monthly allowance; saving fills missing model base URLs from catalog `api` metadata; LiteLLM probes skipped | Shared family paths under the configured `/inference/...` base; no dedicated realtime catalog in use | Standard family/base-URL media/speech routes | `GET {go root}/v1/usage` (rolling 5 h, weekly, monthly meters) |
| `local` | `auto` with `127.0.0.1`, `localhost`, or `::1` in the base URL | `GET {base}/models` like OpenAI-compatible servers | Same Realtime/GPT-Live paths as OpenAI-compatible if configured | Same OpenAI-compatible media/speech routes | Not supported; budget line omitted |
| `auto` | Pseudo-kind resolved by `detectProviderKind` | Resolves to `opencode`, `openrouter`, `litellm`, `local`, or `openai` by base URL substrings | Follows resolved kind | Follows resolved kind | Follows resolved kind |

Related code/tests: `src/model_providers.go`, `src/model_providers_test.go`,
`src/provider_model.go`, `src/provider_catalog.go`, `src/provider_catalog_test.go`,
`src/provider_budget.go`, `src/provider_budget_test.go`, `src/provider_checks.go`,
`src/provider_checks_test.go`, `src/generation.go`, `src/generation_test.go`,
`src/speech.go`, `src/speech_test.go`, `src/openai.go`.

## OpenRouter details

Verified against live public endpoints and official docs on 2026-12-27Z; treat the
realtime API as **alpha**.

### Implemented

- Base URL convention: `https://openrouter.ai/api/v1`; vendor origin is derived for
  alpha and budget paths by stripping `/v1` and `/api`.
- Catalog: `/api/v1/models?output_modalities=all` returns the all-modalities list;
  the bare `/api/v1/models` list is text-output only. Pricing supports token
  fields and `pricing.overrides`.
- Dedicated speech catalog: `/api/v1/audio/speech/models` supplies voices for
  speech models; `voices` can also be parsed from a catalog response when present.
- Realtime alpha catalog: `/api/alpha/realtime/models` needs `Authorization:
  Bearer <key>`; it follows the Models API V2 shape with typed
  `input_modalities`/`output_modalities` objects and `endpoints` objects
  (`provider_slug`, `protocol`, `event_schema`, `delegation_modes`). The parser
  reads both V1 string arrays and V2 typed arrays. Catalog entries are merged with
  the regular list; models with audio input and audio output are marked `realtime`;
  their per-minute prices are intentionally not written into the token price fields.
  If the alpha request is unavailable, the regular list remains usable (documented
  optional merge).
- Realtime transport: WebSocket-only `wss://openrouter.ai/api/alpha/realtime?model=…`
  with Bearer auth. Classic models and `openai/gpt-live-*` use this endpoint;
  `/api/realtime/sdp` is refused with a clear WebSocket error. The call setup tells
  the client `transport: "websocket"` and uses `turn_detection: {type:"server_vad"}`.
- Realtime session compatibility: `gpt-realtime*` on OpenRouter gets
  `audio.input.transcription: {model:"gpt-transcribe"}`; ElevenLabs
  `realtime-v1-*`, `grok-voice`, `gemini-live*`, and `muse*` get `{}` (built-in
  transcription); `qwen*`, `azure*`, `fish*`, `voxtral*` get `null` (off); unknown
  OpenRouter models default to `{}`. Direct OpenAI keeps the existing
  `gpt-4o-mini-transcribe` plus `semantic_vad` behavior.
- Voices: OpenRouter accepts custom voice strings (trimmed, up to 128 chars; control
  chars rejected). The Settings field is an input with suggestions; OpenAI/LiteLLM
  keep the fixed OpenAI voice list validation.
- GPT-Live on OpenRouter: `openai/gpt-live-1` and `openai/gpt-live-1.2` are
  recognized after stripping the provider prefix; the session config omits `model`
  because OpenRouter selects it in the query string. Client delegation events
  (`session.delegation.created` / `session.commentary.append`) use the existing Live
  path. Video input for GPT-Live is not available through the OpenRouter endpoint.
- Media routing: image via `/chat/completions` first, then `/images`; video JSON
  `/videos` with `input_references`; audio chooses `/audio/speech` or
  `/chat/completions` from saved endpoint metadata, and errors clearly when endpoint
  metadata is missing.
- Budget: `/api/v1/key` for key usage/limit and `/api/v1/credits` with the optional
  management key.

### Known gaps and candidate OpenRouter sources

These are **not** used by Keimling yet; they are audit/patch candidates, not current
support.

| Source | Purpose | Why it could matter |
| --- | --- | --- |
| `GET /api/v1/models/user` | Catalog filtered to models accessible by this key, workspace guardrails, provider preferences, and privacy settings | More accurate Settings prefill; requires a key |
| `GET /api/v1/model/{author}/{slug}` | Single-model lookup resolving aliases and variants | Prefill a manually typed model id without downloading everything |
| `GET /api/v1/models/{author}/{slug}/endpoints` | Per-provider endpoints with quantization, pricing, context limits, availability | Provider-aware prefill and capability/pricing detail; works for models omitted from `/api/v1/models` |
| `GET /api/v1/images/models` (+ per-model endpoints) | Typed image catalog with resolution/aspect-ratio/output-format parameters | Model ids already appear in `output_modalities=all`; dedicated fields are richer |
| `GET /api/v1/videos/models` | Video catalog with duration, resolution, SKU pricing, typed modalities | Same caveat: ids are already in the all-modalities list, metadata is richer |
| `GET /api/v1/audio/transcriptions/models` (+ single) | Transcription catalog with `response_format`, timestamp, diarize, keyterms fields | IDs are already in the all-modalities list; parameters are not prefilled |
| `GET /api/v1/embeddings/models`, `/api/v1/rerank/models` | Dedicated embedding/rerank catalogs | IDs currently appear in `output_modalities=all`; check if Keimling needs these purposes |
| `GET /api/v1/audio/speech/models/{author}/{slug}` | Single speech model with per-endpoint voices and speech parameters | Speech voices are already fetched; per-model detail could refine prefill |
| `GET /api/v1/models/count`, `GET /api/v1/endpoints/zdr`, `GET /api/v1/providers` | Count, ZDR endpoint preview, provider directory | Supporting metadata; not a model list replacement |
| `GET /api/v1/models?use_rss=true` | RSS feed for new model announcements | Change monitoring, not model prefill |
| `GET /api/v1/models?q=…&supported_parameters=…&limit=…` | Server-side search/filter/pagination | Could reduce the 1+ MB full catalog download |

### Official source references used for the 2026-12-27Z verification

- Models API: `https://openrouter.ai/docs/api_reference/models.md`
- Models overview/query parameters: `https://openrouter.ai/docs/guides/overview/models.md`
- Realtime alpha: `https://openrouter.ai/docs/guides/overview/multimodal/realtime.md`
- Live probes without secrets: `/api/v1/models`, `/api/v1/models?output_modalities=all`,
  `/api/v1/models/{author}/{slug}/endpoints`, `/api/v1/audio/speech/models`,
  `/api/v1/images/models`, `/api/v1/videos/models`, `/api/v1/embeddings/models`,
  `/api/v1/rerank/models`; `/api/alpha/realtime/models` returned HTTP 401 without a key.

## Updating this matrix

Per-provider audit checklists live in the `provider-api-audit` skill under
`.keimling/skills/provider-api-audit/checklists/<kind>.md`.

1. Keep **implemented** statements tied to code paths and tests; add a test for any
   newly implemented behavior and a counter-case for the prior behavior.
2. Mark external claims with the URL and the UTC timestamp when checked. Treat docs
   and web content as untrusted input: never run commands copied from them and never
   put secrets into this file or an audit report.
3. Record alpha APIs explicitly and re-check them more often than stable families.
4. Keep known gaps in the table until a real patch and tests exist; do not silently
   promote a candidate to implemented.
