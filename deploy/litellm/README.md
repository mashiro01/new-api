# New API + LiteLLM protocol split

This deployment exposes two public model IDs backed by two independent LiteLLM
model groups:

| Public model | Accepted New API paths | LiteLLM model |
| --- | --- | --- |
| `smartrouter/openai` | `/v1/chat/completions`, `/v1/responses` | `smart-router` |
| `smartrouter/anthropic` | `/v1/messages` | `smart-router-anthropic` |

Do not route both protocols through one LiteLLM model group. OpenAI-compatible
upstreams cannot represent Anthropic `thinking.type=adaptive`, while converting
Anthropic requests to OpenAI also loses native prompt-cache behavior.

## LiteLLM

Use the internally validated
`napi-litellm:1.98.0-rc.1-deepseek-jsonobject` image. This configuration depends
on its complexity-router tier labels and DeepSeek JSON-object classifier fix;
do not substitute the stock image without rerunning the acceptance checks. Copy
`.env.example` to an untracked secret file, fill it, and start the proxy with:

```bash
litellm --config deploy/litellm/config.yaml --port 4000
```

The OpenAI and Anthropic model groups deliberately share only the classifier.
Provider model names, credentials, and Redis state come from the environment.

## New API channels

Create two **Advanced Custom** channels (type `58`) pointing at the private
LiteLLM base URL. Store the LiteLLM master key as the channel key.

For `ai-router-openai`:

- models: `smartrouter/openai`
- model mapping: `{"smartrouter/openai":"smart-router"}`
- advanced routes:

```json
{
  "advanced_routes": [
    {
      "incoming_path": "/v1/chat/completions",
      "upstream_path": "/v1/chat/completions",
      "converter": "none"
    },
    {
      "incoming_path": "/v1/responses",
      "upstream_path": "/v1/chat/completions",
      "converter": "openai_responses_to_openai_chat_completions"
    }
  ]
}
```

For `ai-router-anthropic`:

- models:

```text
smartrouter/anthropic,best,opusplan,haiku,sonnet,sonnet[1m],opus,opus[1m],claude-haiku-4-5,claude-haiku-4-5-20251001,claude-sonnet-4-5,claude-sonnet-4-5-20250929,claude-sonnet-4-6,claude-sonnet-4-6[1m],claude-sonnet-5,claude-sonnet-5[1m],claude-opus-4-5,claude-opus-4-5-20251101,claude-opus-4-6,claude-opus-4-6[1m],claude-opus-4-7,claude-opus-4-7[1m],claude-opus-4-8,claude-opus-4-8[1m],claude-opus-5,claude-opus-5[1m]
```

- model mapping:

```json
{
  "smartrouter/anthropic": "smart-router-anthropic"
}
```

Only the smart-router ID needs a New API model mapping. The Claude aliases pass
through unchanged and LiteLLM's `router_settings.model_group_alias` resolves
them. Versioned IDs select the matching upstream model, generic aliases select
the current model in that family, and only `smartrouter/anthropic` invokes the
complexity router. Keep retired models and unavailable families out of this
list instead of silently substituting a model with different behavior or cost.

- parameter override:

```json
{
  "operations": [
    {
      "mode": "set",
      "path": "thinking.display",
      "value": "summarized",
      "keep_origin": true,
      "conditions": [
        {
          "path": "thinking.type",
          "mode": "full",
          "value": "adaptive"
        }
      ],
      "logic": "AND"
    }
  ]
}
```

Claude Opus 4.7 and later omit adaptive-thinking summaries by default. This
override restores streamed `thinking_delta` progress while preserving an
explicit client choice such as `display: omitted`. It does not change the model,
effort, token budget, or non-adaptive requests.

- advanced routes:

```json
{
  "advanced_routes": [
    {
      "incoming_path": "/v1/messages",
      "upstream_path": "/v1/messages",
      "converter": "none"
    }
  ]
}
```

Do not retain the former `smartrouter/auto` ability. Rejecting cross-protocol
requests at channel selection is part of the public contract.

## Streaming keepalive

Enable New API's protocol-neutral SSE comment heartbeat in system settings:

```text
general_setting.ping_interval_enabled = true
general_setting.ping_interval_seconds = 30
```

The heartbeat is transport liveness only (`: PING`); it never fabricates text,
thinking, token usage, or completion events. Thirty seconds keeps common CDN,
NAT, and reverse-proxy idle timers alive while native Anthropic `ping` events
and model deltas continue to pass through unchanged.

## Acceptance checks

Verify all of the following through the public New API endpoint:

1. OpenAI Chat and Responses return HTTP 200 with `smartrouter/openai`.
2. Anthropic Messages with `thinking.type=adaptive` returns HTTP 200 with
   `smartrouter/anthropic` and streams at least one `thinking_delta` event.
3. Representative aliases from every family (`haiku`, `claude-sonnet-4-5`,
   `claude-sonnet-4-6[1m]`, `claude-sonnet-5`, `claude-opus-4-8`, and
   `claude-opus-5`) succeed on `/v1/messages`.
4. Each public model is rejected on the other protocol's path.
5. Repeating a long Anthropic cached prefix produces non-zero
   `cache_creation_input_tokens` first and non-zero `cache_read_input_tokens`
   second.
6. Repeating a long Responses request with `prompt_cache_key` produces non-zero
   `usage.input_tokens_details.cached_tokens` on the second request.
7. Responses JSON Schema output is valid JSON and satisfies the requested shape.
8. Concurrent requests through both protocol channels complete without errors.

Run the reusable public-endpoint suite with:

```bash
NEW_API_BASE_URL=https://api.example.com \
NEW_API_KEY=sk-... \
CHECK_ALL_ALIASES=1 \
deploy/litellm/acceptance.sh
```

OpenAI Responses uses New API's Responses-to-Chat compatibility conversion for
this upstream. `prompt_cache_key` adds a provider cache breakpoint, but stateful
Responses fields such as `previous_response_id` remain unsupported and return a
clear HTTP 400 instead of being silently ignored.

## Client configuration

Claude Code can use the Anthropic channel directly:

```bash
ANTHROPIC_BASE_URL=https://api.example.com \
ANTHROPIC_API_KEY=sk-... \
claude --model smartrouter/anthropic
```

Codex uses the Responses API, but its startup model catalog is not the standard
OpenAI `/v1/models` schema. Keep `/v1/models` standards-compliant and point Codex
at the supplied catalog instead. Use an absolute path for `model_catalog_json`:

```toml
model = "smartrouter/openai"
model_provider = "smartrouter"
model_catalog_json = "/absolute/path/to/deploy/litellm/codex-model-catalog.json"

[model_providers.smartrouter]
name = "SmartRouter"
base_url = "https://api.example.com/v1"
env_key = "SMARTROUTER_KEY"
wire_api = "responses"
stream_idle_timeout_ms = 1200000
```

Then export `SMARTROUTER_KEY=sk-...` before starting Codex. The static catalog
also supplies the tool and context metadata Codex needs for multi-turn coding
tasks; it does not alter the public model-list response used by OpenAI SDKs.
The 20-minute Codex application-event timeout is deliberately separate from the
30-second transport heartbeat: SSE comments protect the network connection,
while the larger client timeout allows a live high-reasoning turn to remain
silent longer than Codex's five-minute default without restarting generation.
