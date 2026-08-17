# Virtual model infrastructure: open-source foundations

Date: 2026-08-14

## Decision

Keep `auto` as one externally visible virtual model. Reuse open-source components behind that identity instead of inserting another public gateway or exposing the selected provider.

The smallest sound stack is:

1. reuse VSR's native RouterDC and Response API store;
2. prototype stable-unit RouterDC embeddings by porting VSR's own memoization patterns and using its existing `x/sync/singleflight` dependency;
3. run VSR's native Redis Response store against Valkey for durable multi-instance state;
4. build a lossless canonical turn format in Go, borrowing Bifrost's adapter organization and Vercel AI SDK's provider-metadata pattern, with official provider payloads as the contract oracle.

Do not use semantic **response** caching for Agent requests in this phase. The cache discussed below stores deterministic routing embeddings and conversation state, not generated answers.

## Component choices

| Need | Reuse / donor | License | Recommendation and tradeoff |
|---|---|---|---|
| Duplicate embedding suppression | [`golang.org/x/sync/singleflight`](https://pkg.go.dev/golang.org/x/sync/singleflight) | BSD-3-Clause | Use directly. It is already in VSR's `go.mod`, so no new dependency. It suppresses concurrent work for one content key; it is not an eviction cache. |
| Bounded embedding memo | VSR [`embeddingMemo`](https://github.com/vllm-project/semantic-router/blob/main/src/semantic-router/pkg/cache/inmemory_embedding_memo.go) and request-scoped [`requestImageEmbeddingCache`](https://github.com/vllm-project/semantic-router/blob/main/src/semantic-router/pkg/classification/request_image_embedding_cache.go) | Apache-2.0 | Port/refactor these small existing VSR patterns into the RouterDC path. They already encode the desired rules: bounded memoization, retry after compute errors, and concurrent duplicate suppression (`sync.Once` for request-local image work). The current RouterDC FIFO patch should not become a second cache framework. |
| Higher-quality local eviction, if measurements require it | [Ristretto v2](https://github.com/dgraph-io/ristretto) | Apache-2.0 | Optional second step only. It provides cost-based eviction, TinyLFU admission, concurrency, TTL and metrics. Its buffered/eventually-consistent writes can be dropped, so it is inappropriate for conversation state but acceptable for recomputable embeddings. |
| Distributed Responses/conversation state | VSR [`responsestore`](https://pkg.go.dev/github.com/vllm-project/semantic-router/src/semantic-router/pkg/responsestore) with its Redis implementation | Apache-2.0 | Use, do not rebuild in new-api. It already implements response CRUD, `previous_response_id` chains, conversations, TTL, standalone/cluster mode, TLS and connection pooling. Current deployment still selects `store_backend: memory`; the production move is primarily configuration and integration testing. |
| Open-source server for that state | [Valkey](https://github.com/valkey-io/valkey) | BSD-3-Clause | Prefer Valkey as the server. VSR's store uses `go-redis` and ordinary Redis-protocol data structures, so validate it against Valkey in integration tests before declaring support. Avoid tying the product architecture to Redis server licensing. |
| Go provider-adapter layout and reasoning schema donor | [Bifrost](https://github.com/maximhq/bifrost), especially its [reasoning contract](https://docs.getbifrost.ai/providers/reasoning) | Apache-2.0 | Best implementation donor because it is Go and separates provider conversions. Borrow structure, stream accumulation and fixtures; do not embed it as a second gateway. Its generic `signature` representation is not rich enough for every positional/opaque continuation rule. |
| Canonical content-part design | [Vercel AI SDK](https://github.com/vercel/ai) and its [`convert-to-model-messages`](https://github.com/vercel/ai/blob/main/packages/ai/src/ui/convert-to-model-messages.ts) | Apache-2.0 | Borrow the idea of typed text/reasoning/tool parts carrying provider metadata. Do not port TypeScript or rely on unknown-field passthrough. |
| Cross-provider behavior/fixture donor | [LiteLLM architecture](https://github.com/BerriAI/litellm/blob/litellm_internal_staging/ARCHITECTURE.md) and [reasoning mapping](https://docs.litellm.ai/docs/reasoning_content) | MIT for the OSS core; separately licensed enterprise directory | Use as a compatibility oracle and source of cases, not a Python sidecar or authority. Its normalization can be intentionally lossy, which is unacceptable for virtual-model continuation state. |
| Additional canonical-message reference | [Pydantic AI messages/providers](https://github.com/pydantic/pydantic-ai/blob/main/pydantic_ai_slim/pydantic_ai/models/openai.py) | MIT | Useful evidence for typed `ThinkingPart`, `ToolCallPart`, `ToolReturnPart`, model profiles and provider details. Python runtime integration would add complexity without helping VSR's Go data path. |

VSR itself is [Apache-2.0](https://github.com/vllm-project/semantic-router/blob/main/LICENSE). At the inspected revision it already depends on `go-redis`, Prometheus and `golang.org/x/sync`; it also contains cache hit/miss/latency/singleflight metrics that can be reused rather than creating a second observability vocabulary.

## RouterDC stable-unit demo

The existing 24 KiB byte chunk cache is safe but poorly matched to short Agent turns: every append changes the final chunk. The demo should answer one question before production work: can stable-unit aggregation retain routing quality while reducing embedding work?

Use the virtual model's canonical turn parts as stable units:

- system/instructions;
- each user or assistant content item;
- a complete assistant tool-call batch;
- each tool result;
- the current request.

Key each embedding by:

```text
sha256(virtual_model_revision || encoder_id || encoder_revision ||
       normalization_revision || unit_kind || canonical_unit_bytes)
```

On a miss, one `singleflight.Group` leader computes the vector and writes the bounded memo. On later turns, only new or changed units are encoded. Pool cached vectors into three explicit views—task/instructions, completed trajectory, current step—and feed their deterministic weighted aggregate to the existing RouterDC scoring code.

This is deliberately a RouterDC-v2 experiment: independent-unit embedding plus pooling is not mathematically identical to embedding the concatenated conversation. Run v1 and v2 in shadow on the same request and report:

- selected model and full candidate scores;
- task success / executable eval result;
- encoded units, bytes and milliseconds;
- memo hit/miss and singleflight waiters;
- cold and warm p50/p95 routing latency;
- memory cost and eviction count.

Expected effect for an append-only four-step Agent trace: after the first request, stable prior units should be cache hits and work should grow with the new turn rather than the full conversation. This expectation must be demonstrated; no fixed speedup or routing-equivalence claim should be made beforehand.

Start with VSR's own bounded memo implementation. Introduce Ristretto only if the demo shows that FIFO eviction or lock contention materially harms hit rate/latency.

## Durable virtual-model state

Switching VSR's Response API service from memory to its native Redis backend preserves `previous_response_id` and conversation chains across router restarts and replicas. Use a dedicated Valkey namespace and include the virtual model ID/revision in stored metadata.

The state belongs to the virtual model, not to the chosen upstream. A conversation record should retain:

- public model identity and contract revision;
- canonical turns and tool-call/result pairing;
- provider-opaque continuation artifacts;
- selected upstream per call as internal trace data;
- usage, cache accounting and expiry;
- optimistic revision/idempotency information needed to reject concurrent history corruption.

VSR's store is the starting component, but its current response object must be checked for atomic append/concurrent continuation behavior before production. Valkey durability, backup and multi-AZ policy remain deployment responsibilities rather than protocol-adapter logic.

## Lossless protocol and continuation normalization

Provider reasoning state cannot be reduced to one normalized string. Official contracts demonstrate why:

- [OpenAI Responses reasoning items](https://platform.openai.com/docs/api-reference/responses-streaming/response/refusal/delta) can include opaque `encrypted_content` and must be replayed when context is managed manually.
- [Anthropic extended thinking](https://platform.claude.com/docs/en/build-with-claude/extended-thinking) requires complete, unmodified thinking/redacted-thinking blocks during tool-use continuation; signatures are opaque and block ordering matters.
- [Gemini thought signatures](https://ai.google.dev/gemini-api/docs/thought-signatures) must be returned on the exact part where received, with special rules for parallel and sequential function calls.
- [DeepSeek thinking mode](https://api-docs.deepseek.com/guides/thinking_mode) requires the full `reasoning_content` from tool-call turns in subsequent requests or returns HTTP 400.

The virtual model therefore needs typed canonical parts plus an opaque artifact envelope:

```text
Artifact {
  provider_family
  provider_protocol_revision
  kind
  turn/item/block position
  raw payload
  replay policy
}
```

Adapters may derive normalized visible reasoning, effort and tool data for routing and client output, but must preserve opaque artifacts byte-for-byte for same-provider continuation. Cross-provider selection must run a compatibility check before routing: replay losslessly, transform under an explicit provider rule, or reject that candidate for the current step. Never invent signatures or silently drop artifacts.

Use Bifrost as the Go adapter donor, LiteLLM and Pydantic AI as fixture sources, and Vercel's part-plus-provider-metadata shape as a design reference. Final golden tests must come from official SDK/schema payloads: [OpenAI Go](https://github.com/openai/openai-go) (Apache-2.0), [Anthropic Go](https://github.com/anthropics/anthropic-sdk-go) (MIT), and [Google Gen AI Go](https://github.com/googleapis/go-genai) (Apache-2.0), plus DeepSeek's documented OpenAI-compatible payloads.

## Keeping the virtual-model identity

All three facilities are subordinate to one product object:

```text
VirtualModel(auto)
  contract: context, modalities, tools, streaming, thinking/effort, errors
  router: RouterDC policy and model pool
  protocol: canonical turns and provider adapters
  state: conversation/Responses store
  cache: routing embeddings and provider cache accounting
  telemetry: virtual-model SLOs plus internal route trace
```

Clients continue to send and receive `model: auto`. The response, errors, context limit, effort semantics, billing and SLOs belong to `auto`; selected-provider names and artifacts remain internal unless an explicitly privileged diagnostic surface requests them. Adding or removing candidate models changes the virtual model's pool/revision, not its public identity.

## Proposed sequence

1. Build the stable-unit RouterDC demo with VSR's memo pattern and `x/sync/singleflight`; compare it with the frozen current baseline, then update the single implementation in place.
2. Enable VSR's native Redis Response store against Valkey and run restart, two-replica and concurrent-continuation tests.
3. Define the canonical typed parts + opaque artifact envelope and port only the necessary Bifrost-style Go adapters.
4. Add official-payload golden round trips for OpenAI, Anthropic, Gemini and DeepSeek, including streaming, parallel tools and model switches.
5. Only after those pass, expose the combined behavior as the production `auto` virtual-model contract.
