# Provider checklist: local (`local`)

Use this checklist together with the main `provider-api-audit` workflow and
`docs/provider-support-matrix.md`.

## Scope and detection

- `kind=local`, or `auto` with `127.0.0.1`, `localhost`, or `::1` in the base URL.
- Local servers are treated as OpenAI-compatible HTTP endpoints; the base URL still
  selects the wire family if it matches a known family path.

## External sources to check

- Documentation of the specific local server implementation (for example
  llama.cpp server, vLLM, Ollama's OpenAI-compatible endpoint, LM Studio, or a
  custom proxy) and its version.
- Prefer an OpenAPI/spec or server docs page; verify by public or local probe when
  the user allows it.
- Record URL/version, retrieval time, status, and confidence.

## Catalog and prefill

- [ ] `GET {base}/models` shape: `data[].id` present; capability/modality/pricing
      fields may be absent. Prefill must leave unknown checkboxes alone.
- [ ] Startup `CheckModel` against `/models` behaves with local server latency and
      auth (usually no key).
- [ ] Check whether the local server reports context length, modalities, pricing,
      or tool support in another endpoint.
- [ ] Check model names/aliases and whether a typed model id can be validated.

## Chat, streaming, tools

- [ ] Default Responses endpoint `{base}/responses` compatibility (many local
      servers speak only Chat Completions; user should use a `/chat/completions`
      base URL or wrapper).
- [ ] Chat Completions streaming/tool/usage behavior and SSE quirks.
- [ ] Tool call format, reasoning fields, context limits, and error bodies.
- [ ] Confirm missing supported endpoints produce clear errors instead of silent
      fallback.

## Media and speech

- [ ] Check which standard routes exist locally: `/images/generations`,
      `/images/edits`, `/videos`, `/audio/speech`, `/audio/transcriptions`.
- [ ] Check audio/speech format support and whether local server requires
      different fields or returns different content types.
- [ ] Report unsupported modalities explicitly; do not add hard-coded workarounds
      unless the server documents them.

## Realtime and live

- [ ] Check whether the local server offers any Realtime/WebSocket/Live endpoint;
      usually none. Report if unsupported rather than assuming cloud behavior.
- [ ] If it does expose a compatible endpoint, verify transport, auth, session
      schema, and voices; keep existing provider behavior unchanged.

## Budget / usage and errors

- [ ] Budget is unsupported for `local` (`fetchProviderBudget` default); confirm
      the UI omits it and errors are clear.
- [ ] Auth failures (if a local server requires a key) and connection errors are
      surfaced with endpoint/status.
- [ ] Check timeouts and retry behavior with local servers.

## Code and tests to inspect

- `src/provider_model.go`, `src/provider_catalog.go`, `src/provider_checks.go`
- `src/chat_api.go`, `src/chat_completions.go`, `src/openai.go`
- `src/realtime.go`, `src/realtime_ws.go`, `src/live.go`
- `src/generation.go`, `src/speech.go`, `src/provider_budget.go`
- Tests: `provider_catalog_test.go`, `provider_checks_test.go`,
  `provider_budget_test.go`, `chat_api_test.go`, `realtime_test.go`,
  `live_test.go`, `generation_test.go`, `speech_test.go`

## Patch checklist

- [ ] Add fixture test for the local-specific shape and a counter-case for cloud
      OpenAI-compatible behavior.
- [ ] Update `docs/provider-support-matrix.md` with verified date/source.
- [ ] Run affected tests and `make check`; no push/merge without request.
