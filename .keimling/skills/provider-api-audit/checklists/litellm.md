# Provider checklist: LiteLLM (`litellm`)

Use this checklist together with the main `provider-api-audit` workflow and
`docs/provider-support-matrix.md`.

## Scope and detection

- `kind=litellm`, or URL contains `litellm`.
- Provider root for management routes is derived by stripping trailing `/v1` and
  `/api` (`providerRootURL`).
- LiteLLM is a proxy: verify the proxy version/spec plus the upstream families it
  exposes; do not assume every proxy implements realtime or media routes.

## External sources to check

- LiteLLM proxy API docs/openapi for `/models`, `/model_group/info`,
  `/model/info`, `/key/info`, `/user/info`, chat/Responses/Messages/Gemini/
  Decisions routes, and realtime routes.
- Record URL, retrieval time, status, and confidence.

## Catalog and prefill

- [ ] `GET {base}/models` still returns the model list expected by prefill.
- [ ] `GET {root}/model_group/info`: verify fields (context, price, vision,
      modalities, audio input) and optional-route behavior.
- [ ] `GET {root}/model/info`: verify deployment fields under `model_info`
      (limits, prices, `supports_vision`, `supports_audio_input`), including
      placeholders/zero prices that `model_info` should override.
- [ ] Confirm 401/403/404 from management routes still leave the plain `/models`
      list usable and are documented as optional.
- [ ] Check that model info merging keeps the more specific price/capability and
      does not mark unknown capabilities as known.
- [ ] Check `/user/info` is not mistaken for key budget; key budget uses `/key/info`.

## Chat, streaming, tools

- [ ] Family routing by base URL (Responses, Chat Completions, Anthropic Messages,
      Gemini, Decisions, System One) matches what the proxy serves.
- [ ] Auth headers, tool calls, streaming events, usage/cost fields, and errors are
      handled without silent fallbacks.
- [ ] Decision routing: plain root gets `/decisions` appended; `/systemone` is
      recognized for approval review.

## Media and speech

- [ ] Standard media paths (`/images/generations`, `/images/edits`, `/videos`,
      `/audio/speech`, `/audio/transcriptions`) match proxy support.
- [ ] Check whether LiteLLM exposes additional OpenAI-only or provider-specific
      media routes or model metadata.

## Realtime and live

- [ ] WebRTC flow: `POST realtime/client_secrets` with `{"model": …}` then
      `POST realtime/calls`; check proxy request/response shape and auth.
- [ ] WebSocket flow: `{ws_base}/realtime?model=…`; check proxy auth and event schema.
- [ ] Check whether GPT-Live `/live/sessions` is supported by the proxy or must be
      refused clearly; keep shared live detection from affecting other providers.
- [ ] Check voice validation: LiteLLM currently uses the fixed OpenAI voice list;
      decide whether proxy-specific voices require a documented change.

## Budget / usage and errors

- [ ] `GET {root}/key/info`: `max_budget`, `spend`, nested `info` vs top-level
      fields; remaining amount and zero floor.
- [ ] Verify missing `max_budget` behavior and clear errors on non-200.
- [ ] Check `/user/info` for user-level usage if needed, but keep it distinct from
      key budget.
- [ ] Confirm errors show endpoint/status and no fallback hides failures.

## Code and tests to inspect

- `src/provider_catalog.go`, `src/provider_budget.go`, `src/provider_model.go`
- `src/chat_api.go`, `src/realtime.go`, `src/realtime_ws.go`, `src/live.go`
- `src/generation.go`, `src/speech.go`, `src/model_providers.go`
- Tests: `provider_catalog_test.go`, `provider_budget_test.go`,
  `realtime_test.go`, `realtime_ws_test.go`, `live_test.go`, `chat_api_test.go`,
  `generation_test.go`, `speech_test.go`

## Patch checklist

- [ ] Add fixture test for the new/changed proxy shape and a counter-case for the
      existing behavior.
- [ ] Update `docs/provider-support-matrix.md` with verified date/source.
- [ ] Run affected tests and `make check`; no push/merge without request.
