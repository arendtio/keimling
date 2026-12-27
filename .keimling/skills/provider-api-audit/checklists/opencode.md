# Provider checklist: opencode (`opencode`)

Use this checklist together with the main `provider-api-audit` workflow and
`docs/provider-support-matrix.md`.

## Scope and detection

- `kind=opencode`, or URL contains `opencode.ai` (LiteLLM management probes are
  skipped).
- Family base URLs live under `/inference/...`, for example
  `/inference/openai/v1`, `/inference/anthropic/v1`, `/inference/google/v1beta`.
- Go subscription prefix: `/inference/go/...`; `openCodeGoURL` derives
  `{origin+prefix}/inference/go/v1/...`.

## External sources to check

- opencode inference/Go catalog docs, model catalog endpoints, usage API, and
  provider family docs.
- Verify the exact public endpoints (models, Go models, usage) and auth headers.
- Record URL, retrieval time, status, and confidence.

## Catalog and prefill

- [ ] `GET {base}/models` returns the family model list.
- [ ] `GET {go root}/inference/go/v1/models` returns the Go catalog; models covered
      by Go get `go` and monthly allowance (`$100/mo` on plain Go at time of
      writing; verify current value).
- [ ] Go-only models are appended; Go endpoint replaces the plain endpoint when
      the subscription pays.
- [ ] `fillOpenCodeModelBases` on save reads catalog `api` metadata and fills a
      missing model base URL; verify `catalogAPIBase` preference order
      (responses, chat-completions, messages, generate-content).
- [ ] Check price/context fields and whether catalog shape differs from
      `/v1/models`.
- [ ] Check model ids and family prefixes (`/inference/openai/v1`,
      `/inference/anthropic/v1`, `/inference/google/v1beta`, `/inference/go/...`).

## Chat, streaming, tools

- [ ] Base URL selects family; `x-opencode-session` header is sent only on
      opencode hosts when a session id exists.
- [ ] Responses/Chat/Messages/Gemini translation and streaming still match docs.
- [ ] Tool calls, reasoning fields, usage/cost fields and errors match docs.
- [ ] Confirm no separate opencode-specific wire format was added.

## Media and speech

- [ ] Standard family media/speech paths still work; check if Go subscription
      covers media routes and whether base URL selection handles it.
- [ ] `/audio/transcriptions` and `/audio/speech` behavior with opencode base URLs.
- [ ] Check for catalog `api` entries for images/videos/audio if exposed.

## Realtime and live

- [ ] Do opencode-hosted models have realtime/live endpoints or catalog fields?
      Verify and report if none; do not invent support.
- [ ] If realtime is exposed through family paths, verify transport (WebRTC/WS)
      and that shared OpenAI/LiteLLM/OpenRouter behavior is untouched.

## Budget / usage and errors

- [ ] `GET {go root}/v1/usage`: rolling (5 h), weekly, monthly meters with
      `status`, `percent`, `resetsAt`.
- [ ] 403 for a key without Go subscription is reported clearly in the budget line.
- [ ] No dollar balance endpoint exists; check for any new usage API.
- [ ] Errors show endpoint/status and do not silently fall back.

## Code and tests to inspect

- `src/provider_catalog.go`, `src/provider_budget.go`, `src/provider_model.go`
- `src/chat_api.go`, `src/endpoint.go`, `src/model_providers.go`
- Tests: `provider_catalog_test.go`, `provider_budget_test.go`,
  `chat_api_test.go`, `provider_model_test.go`,
  `model_providers_test.go`

## Patch checklist

- [ ] Add fixture test for the new/changed opencode shape and a counter-case for
      plain/LiteLLM/OpenAI-compatible behavior.
- [ ] Update `docs/provider-support-matrix.md` with verified date/source.
- [ ] Run affected tests and `make check`; no push/merge without request.
