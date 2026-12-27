# Provider checklist: OpenRouter (`openrouter`)

Use this checklist together with the main `provider-api-audit` workflow and
`docs/provider-support-matrix.md`. Realtime is **alpha**; expect changes and
re-verify more often than stable providers.

## Scope and detection

- `kind=openrouter`, or URL contains `openrouter`.
- Standard base URL: `https://openrouter.ai/api/v1`.
- Origin for alpha/budget endpoints is derived by stripping `/v1` and `/api`.
- `GET /api/alpha/realtime/models` requires `Authorization: Bearer <key>`; without
  a key the public endpoint returns HTTP 401 (observed 2026-12-27Z).

## External sources to check

- Models API reference: `https://openrouter.ai/docs/api_reference/models.md`
- Models query parameters: `https://openrouter.ai/docs/guides/overview/models.md`
- Realtime alpha: `https://openrouter.ai/docs/guides/overview/multimodal/realtime.md`
- Public probes without secrets: `/api/v1/models`, `/api/v1/models?output_modalities=all`,
  `/api/v1/models/{author}/{slug}/endpoints`, `/api/v1/audio/speech/models`,
  `/api/v1/images/models`, `/api/v1/videos/models`, `/api/v1/embeddings/models`,
  `/api/v1/rerank/models`.
- Record URL, retrieval time, status, and which probes needed a key.

## Catalog and prefill

- [ ] `/api/v1/models?output_modalities=all` still returns all output modalities;
      bare `/models` remains text-only.
- [ ] `/api/alpha/realtime/models` and
      `/api/alpha/realtime/models/{author}/{slug}`: verify V2 typed
      `input_modalities`/`output_modalities`, `endpoints[]` fields (`provider_slug`,
      `protocol`, `event_schema`, `delegation_modes`), voices, and pricing units.
- [ ] Confirm realtime alpha models are still absent from `/api/v1/models` and are
      merged from the alpha catalog; keep the optional-failure behavior documented.
- [ ] Check per-minute realtime prices are not mapped into token price fields.
- [ ] Audit unused sources: `GET /api/v1/models/user` (key-filtered),
      `GET /api/v1/model/{author}/{slug}` (aliases/variants),
      `GET /api/v1/models/{author}/{slug}/endpoints`, dedicated modality catalogs
      (speech, transcriptions, images, videos, embeddings, rerank), `/models/count`,
      `/endpoints/zdr`, `/providers`, RSS (`?use_rss=true`), and server-side query
      filters (`q`, `supported_parameters`, `limit`, `offset`, `sort`).
- [ ] `/api/v1/audio/speech/models` still supplies voices; check per-model speech
      endpoint and any new voice/parameter fields.
- [ ] Check whether catalog fields or included model kinds changed (audio/video/image/
      embeddings/rerank/decisions); update prefill only from declared fields.

## Chat, models, and routing

- [ ] Default OpenAI-compatible family routing (`/responses`, Chat Completions base
      URLs, etc.) still works with OpenRouter's supported endpoints.
- [ ] Check model id variants/routing suffixes (`:floor`, `:nitro`, `:exacto`, `:free`)
      and whether the catalog/check logic needs new suffixes.
- [ ] Verify streaming, tool calls, usage/cost fields, and error/rate-limit shapes.

## Media and speech

- [ ] Images: `/chat/completions` with `modalities:["image","text"]`, then `/images`
      fallback; check input reference format and response decoding.
- [ ] Video: JSON `/videos` with `input_references`, status polling and content
      download; compare with `/api/v1/videos/models` metadata.
- [ ] Audio generation: endpoint metadata decides `/audio/speech` vs chat; verify
      what happens when catalog metadata is missing (must error clearly).
- [ ] Transcription: standard `/audio/transcriptions` behavior and any provider
      quirks in the OpenRouter docs.
- [ ] Check dedicated modality catalogs for newly required parameters (resolution,
      aspect ratio, duration, diarization, keyterms, etc.).

## Realtime and live

- [ ] Endpoint is still WebSocket-only at
      `wss://openrouter.ai/api/alpha/realtime?model=…` with Bearer auth; no
      client-secret/WebRTC flow unless docs say otherwise.
- [ ] Confirm the alpha WebSocket still handles classic Realtime and
      `openai/gpt-live-1` / `openai/gpt-live-1.2` through the same endpoint.
- [ ] Confirm `/api/realtime/sdp` remains a clear conflict for OpenRouter and the
      call setup returns `transport: "websocket"`.
- [ ] Check session compatibility: GA field names only (no beta keys), `server_vad`
      mapping, ElevenLabs `audio.input.transcription: {}`, OpenAI
      `{model:"gpt-transcribe"}`, and off/null handling for qwen/azure/fish/voxtral.
- [ ] Check voice rules: custom voice strings allowed for OpenRouter; catalog voices
      attached when present; input field suggestions still usable.
- [ ] GPT-Live: confirm `session.start` omits `model` (selected by query), client
      delegation events still match, and video is not advertised on this endpoint.
- [ ] Check alpha limits, spend hold, keepalive/extension events, guardrails and
      provider query parameters; decide whether any need support or clear refusal.

## Budget / usage

- [ ] `GET {root}/api/v1/key` with chat key still returns `limit_remaining`/`limit`/`usage`.
- [ ] `GET {root}/api/v1/credits` with management key still returns credits/usage and
      missing `total_credits` errors clearly.
- [ ] Verify key vs management-key separation; never log either value.

## Code and tests to inspect

- `src/provider_catalog.go`, `src/provider_budget.go`, `src/endpoint.go`
- `src/chat_api.go`, `src/generation.go`, `src/speech.go`
- `src/realtime.go`, `src/realtime_ws.go`, `src/live.go`
- `src/appserver_settings.go`, `src/webui/assets/app.js`, `src/webui/index.html`
- Tests: `provider_catalog_test.go`, `provider_budget_test.go`,
  `realtime_test.go`, `realtime_ws_test.go`, `live_test.go`, `generation_test.go`,
  `speech_test.go`, `provider_checks_test.go`

## Patch checklist

- [ ] Add a fixture test for the new/changed shape and a counter-case for the
      existing behavior (OpenAI/LiteLLM routes must stay unchanged).
- [ ] Update the known-gaps table and rotated sources in `docs/provider-support-matrix.md`.
- [ ] Run affected tests and `make check`; no push/merge without request.
