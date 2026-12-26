# Spend ledger: cost and balance history

Keimling records what each model call cost and how a provider balance moved
over time. The records are for the operator: they make the cost of a long
thread visible without putting anything into the chat or the workspace.

## Where the data lives

Everything sits in the Keimling config directory, beside `config.json`:

- Linux and macOS: `~/.config/keimling/spend/` (or `$XDG_CONFIG_HOME/keimling/spend/`)
- Windows: `%AppData%\keimling\spend\`

There is one directory per process config: `--config /path/settings.json` still
writes to `~/.config/keimling/spend/`. Nothing is written into the Git
repository or the workspace, so a running chat cannot dirty `git status`.

## Files and format

Two prefixes, one JSONL file per month, one JSON object per line:

| File | Written when | Content |
| --- | --- | --- |
| `spend-YYYY-MM.jsonl` | A model response arrives | `time`, `provider`, `model`, `call`, `requests`, `input_tokens`, `output_tokens`, detailed token buckets, `provider_cost_usd`, `usd`, `priced`, `cost_source` |
| `budget-YYYY-MM.jsonl` | A provider budget fetch really happens | `time`, `provider`, `kind`, `remaining_usd`, `limit_usd`, `usage_usd`, `account_remaining_usd` |

Example spend line:

```json
{"time":"2026-11-21T18:04:12Z","provider":"openrouter","model":"vendor/model","call":"chat","requests":1,"input_tokens":18342,"output_tokens":911,"cached_read_tokens":12000,"reasoning_tokens":40,"provider_cost_usd":0.0412,"usd":0.0412,"priced":true,"cost_source":"provider"}
```

Rules:

- `time` is UTC in RFC3339. `call` is `chat`, `compaction`, `filter`, `search`, `delegate`, `generation`, `review`, `speech`, `speech_rewrite`, or `autopilot`.
- Approval review calls record their usage/cost as `review` on the Responses path; other wire formats share the normal response accounting.
- Text-to-speech calls write a `speech` record with `input_tokens` equal to the spoken character count and cost estimated from the model's prompt price, or the provider-reported cost from a streaming `speech.audio.done` event when present; a server-chunked fallback writes one record per chunk. `thread_id` attributes each record to the calling chat.
- Speech script rewrites write one `speech_rewrite` record on the side-task model before synthesis; it is attributed to the same chat thread.
- Image, video, and audio generation calls write one `generation` record per
  completed call. A provider-reported `usage` block (`cost`, token buckets) on
  the image response, chat-audio stream, or video poll response is recorded;
  otherwise `requests: 1` lets configured request prices estimate the call,
  and a model without usable prices stays unpriced.
- Detailed token buckets are optional and recorded when the provider reports
  them: `cached_read_tokens`, `cache_write_tokens` (5m/default), `cache_write_1h_tokens`,
  `audio_cache_tokens`, `image_input_tokens`, `audio_input_tokens`,
  `image_output_tokens`, `audio_output_tokens`, `reasoning_tokens`, and
  `web_search_requests`.
- `usd` prefers provider-reported cost (`usage.cost`, recorded in
  `provider_cost_usd`, `cost_source: "provider"`). Otherwise it is estimated
  from the full model pricing saved under Settings → Models
  (`cost_source: "estimated"`): per-request fee, prompt/completion tokens,
  cache read/write/1h/audio cache, image/audio input and output tokens,
  internal reasoning, web search, and conditional pricing overrides
  (`min_prompt_tokens` and UTC time windows). A model without usable prices
  still gets a record, with `"priced": false` and no `usd` field — there are no
  invented numbers.
- A request-only model (for example a fixed price per call with zero tokens)
  still gets a record because every response carries `requests: 1`.
- Budget lines are written only on a real provider fetch: OpenRouter
  `/api/v1/key` and `/api/v1/credits`, LiteLLM `/key/info`. A cache hit within
  the 90 s TTL writes nothing, and a provider without a budget endpoint
  (OpenAI) writes nothing.
- Appends are one line under a process-wide mutex, so parallel writers do not
  interleave. A write error is logged and never fails the chat.
- The ledger is append-only. Compaction, delegate, autopilot, and background
  jobs use the same model clients, so their calls are recorded too.

## Viewing it

Settings → **Spend** shows three things for the selected window (30 days daily,
3 days hourly):

1. a bar chart of priced cost per hour or day,
2. a table per model with provider, calls, tokens, and cost,
3. the balance history from the budget snapshots, when there are any.

The view reads `GET /api/spend?granularity=day|hour&days=N`, which returns
hourly or daily buckets plus per-model rows. A single call is never shown; it
stays in the raw JSONL file.

## Deleting the history

Stop Keimling first if you want a clean cut, then delete the files:

```sh
rm ~/.config/keimling/spend/spend-*.jsonl
rm ~/.config/keimling/spend/budget-*.jsonl
```

Deleting the whole `spend/` directory resets cost and balance history. The
directory is recreated on the next model call.
