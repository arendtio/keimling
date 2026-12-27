# Provider checklist: OpenAI (`openai`)

Use this checklist together with the main `provider-api-audit` workflow and
`docs/provider-support-matrix.md`.

## Scope and detection

- `kind=openai`, or `auto` with a URL that matches no other vendor.
- Default base URL: `https://api.openai.com/v1`.
- Wire format is selected by base URL: Responses by default, Chat Completions if
  the URL ends in `/chat/completions` (or `/completions`), Anthropic Messages if
  the URL contains `anthropic` or ends in `/messages`, Gemini if it contains
  `google` or `generativelanguage`, Decisions/System One by suffix.

## External sources to check

- Official OpenAI API reference and OpenAPI/spec for Responses, Chat Completions,
  Realtime, Live, Images, Videos, Audio, and Models.
- Official auth/header and streaming documentation.
- Record URL, retrieval time, status, and confidence in the report.

## Catalog and prefill

- [ ] `GET {base}/models` response shape still includes the expected `data[].id`
      list and optional metadata.
- [ ] Startup `CheckModel` behavior still validates a model id against `/models`.
- [ ] Capability fields: does `/models` report modalities/limits/pricing today? If
      it stays empty, prefill must leave checkboxes alone instead of guessing.
- [ ] Does `/models` include new model families (realtime/live/image/video/audio)
      or are they only in other endpoints?
- [ ] Check model parameter defaults and pricing units for any newly prefilled field.

## Chat, streaming, tools

- [ ] Responses endpoint `{base}/responses`: request shape, stream events, tool
      calls, usage fields, retries.
- [ ] Chat Completions translation (`/chat/completions`) remains compatible with
      current streaming/tool/usage expectations.
- [ ] Messages/Gemini/Decisions/SystemOne routing by base URL still matches docs;
      check auth headers (`anthropic-version`, `x-api-key`) where applicable.
- [ ] Context limits, reasoning fields, and multimodal input parts are handled or
      clearly refused.

## Media and speech

- [ ] Image: `/images/generations`, `/images/edits` (multipart) response formats.
- [ ] Video: `/videos` (multipart/JSON), polling `/videos/{id}`, `/videos/{id}/content`.
- [ ] Speech: `/audio/speech` request/response and voices metadata.
- [ ] Transcription: `/audio/transcriptions` multipart fields and response shape.
- [ ] Check whether new SDK-only/async endpoints or required parameters appeared.

## Realtime and live

- [ ] WebRTC flow: `POST realtime/client_secrets` then `POST realtime/calls`; session
      fields, auth, SDP exchange, and returned secret shape.
- [ ] WebSocket flow: `{ws_base}/realtime?model=…`; Authorization header and event schema.
- [ ] GPT-Live flow: WebSocket `{ws_base}/live/sessions`, WebRTC `POST live/sessions`,
      `session.start` and delegation events.
- [ ] Transcription default (`gpt-4o-mini-transcribe`), fixed OpenAI voices, and
      turn detection (`semantic_vad`) still match docs.
- [ ] Check for new transports or changed session fields; keep existing OpenAI
      behavior as the counter-case when touching shared code.

## Budget / usage and errors

- [ ] Budget is intentionally unsupported for `openai`; confirm no endpoint was added
      or that unsupported state is clear.
- [ ] Errors name the failing endpoint/status and do not silently fall back.
- [ ] Rate limits/retry guidance and streaming error events are documented.

## Code and tests to inspect

- `src/chat_api.go`, `src/openai.go`, `src/messages_api.go`, `src/chat_completions.go`
- `src/realtime.go`, `src/realtime_ws.go`, `src/live.go`
- `src/generation.go`, `src/speech.go`, `src/provider_catalog.go`, `src/provider_checks.go`
- `src/provider_budget.go`, `src/model_providers.go`
- Tests: `chat_api_test.go`, `messages_api_test.go`, `realtime_test.go`,
  `realtime_ws_test.go`, `live_test.go`, `generation_test.go`, `speech_test.go`,
  `provider_catalog_test.go`, `provider_checks_test.go`, `provider_budget_test.go`

## Patch checklist

- [ ] Add a fixture test for the new API shape and a counter-case for existing behavior.
- [ ] Update `docs/provider-support-matrix.md` with verified date/source.
- [ ] Run affected tests and `make check`; no push/merge without request.
