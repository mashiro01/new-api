# RFC 0002: Auto channel for coding agents

## Status

Implementation in progress. The first production-capable boundary is deterministic; vLLM Semantic Router remains advisory until its recommendations pass shadow evaluation.

## Goal

Expose administrator-defined models such as `coding-auto` to Claude Code, Codex, and OpenCode while selecting one of several configured physical channel/model pairs. The client sees and is billed for the public model. The physical model remains internal.

## Core abstraction

`Auto` is a logical channel type. It has no upstream key or base URL and never sends an upstream request itself.

```text
Auto channel: coding-auto
  primary  -> channel 12 / claude-sonnet
  quality  -> channel 18 / claude-opus
  fallback -> channel 23 / deepseek
```

The public model is governed by an explicit virtual-model contract. That
contract, rather than any one physical candidate, defines the stable client
surface: accepted ingress protocols, context/output envelope, thinking modes,
effort levels and defaults, tools, structured output, streaming, cache
semantics, and minimum ready-candidate redundancy. Requests outside the
published envelope fail as client errors before candidate selection. Requests
inside it fail as service-unavailable only when the configured redundancy
cannot currently fulfill the promise.

Provider differences remain behind this interface. Omitted thinking and effort
controls resolve to the virtual model's defaults before compatibility checks;
explicit client values are never overwritten. Audit metadata records requested
and resolved controls without exposing the physical model.

Each candidate contains only what is needed to decide whether it may serve the request:

- candidate ID, physical channel ID, and upstream model;
- lower-is-better rank and default candidate;
- target protocol and optional dialect;
- context/output limits and tool, structured-output, reasoning, and streaming capabilities;
- privacy mode and whether an explicitly lossy conversion is permitted;
- zero or more normalized semantic categories, such as `coding-complex` or
  `coding-fast`, used to map a router classification onto the eligible pool.

The candidate pool is configuration data, not a fixed four-model topology. An
Auto channel accepts 1–64 candidates, and operators may add, remove, or replace
models without changing the public model name or routing code. The initial four
models are evaluation fixtures only. Save-time validation checks every
advertised thinking/effort request shape against the full configured pool and
requires at least `minimum_ready_candidates` capable candidates; runtime health
and protocol checks then enforce the same minimum against candidates that are
actually ready for each request.

The Auto configuration selects one explicit privacy boundary with `privacy_mode`: `zero-data-retention` for upstreams contractually verified not to retain request data, or `managed-session` for subscription/account-backed providers. Existing configurations default to `zero-data-retention`; a candidate must advertise the selected capability to remain eligible.

Candidate capabilities are immutable, probed profile revisions. Thinking and
effort variants that produce different wire behavior or outcomes are distinct
profiles even when they share one physical model ID. Channel CRUD remains the
operator-facing configuration boundary.

## Request flow

```text
client requests coding-auto
  -> normal token/model authorization
  -> normal public-model token estimation and pricing
  -> load selected Auto channel candidates
  -> reject disabled, recursive, model-mismatched, path-incompatible,
     protocol-incompatible, privacy-incompatible, or undersized candidates
  -> optionally ask vLLM Semantic Router for a semantic category
  -> map that category onto the remaining allowlisted candidates
  -> deterministic fallback if the recommendation is absent or unusable
  -> replace Auto with the selected physical channel
  -> map coding-auto to the selected upstream model
  -> existing conversion, relay, retry, usage, billing, and logging paths
  -> keep the public model identity in the client response
```

The current implementation calls semantic recommendation only in shadow mode after hard filtering. The deterministic result still executes; the semantic candidate, confidence, outcome, latency, and prompt truncation marker are written to administrator-only audit metadata.

The v0.3 classification response also exposes `routing_decision`,
`decision_result.matched_rules`, and bounded `matched_signals`. new-api records
these prompt-free names, including the first matched complexity signal, in the
immutable evaluation ledger and administrator log. The adapter accepts at most
64 signal names and 32 matched rules, with each value limited to 128 bytes.
This prevents an advisory dependency from expanding database or log records
without bound.

## vLLM Semantic Router boundary

Use the vLLM Semantic Router v0.3 HTTP API:

- `POST /api/v1/classify/intent` for a decision without executing generation;
- `POST /api/v1/eval` for evaluation of configured signals.

Do not integrate its `:50051` gRPC endpoint. That endpoint implements Envoy ExtProc rather than a business routing RPC.

The adapter must:

- pin a tested vLLM Semantic Router release and verify `/ready`;
- use a short new-api-controlled deadline;
- treat timeouts, 5xx, malformed results, placeholder results, unknown models, and low confidence as no recommendation;
- treat the returned category as advisory semantic information and map it only
  to already eligible candidates carrying that category;
- keep exact returned-model mapping only as a compatibility fallback while
  existing v0.3 shadow configurations are migrated;
- never allow the classifier to choose credentials, perform billing, or call the generation upstream.

The normal channel Test action performs a content-free `GET /ready` check for an Auto channel's configured semantic router. Scheduled physical-channel tests skip logical Auto channels because they do not own generation credentials and must not be auto-disabled based on an advisory dependency.

An Auto channel opts in by adding `semantic_router` to its JSON configuration:

```json
{
  "url": "http://semantic-router:8080",
  "timeout_ms": 400,
  "minimum_confidence": 0.7,
  "send_prompt": true,
  "mode": "shadow",
  "advice_version": "decision-map-v1",
  "decision_advice": [
    {
      "decision": "agent-hard",
      "candidate_category": "coding-complex",
      "thinking_mode": "on",
      "effort": "high"
    }
  ]
}
```

`send_prompt: true` is an explicit acknowledgement that request text is disclosed to the configured router. new-api sends no credentials or tool definitions, bounds the request text to 64 KiB, and bounds the response to 1 MiB. A category can select only an eligible candidate tagged with that category; unmatched categories and unknown compatibility model references are audit-only failures.

Administrators can inspect each request's deterministic candidate, semantic recommendation, agreement, category, confidence, latency, and degradation status in the usage-log detail view. Prompt content and physical channel IDs are not included in this shadow summary.

For aggregate production acceptance, administrators can call `GET /api/log/auto_route/stat`. It defaults to the latest 24 hours, rejects windows longer than seven days, accepts an optional exact `model_name` filter, and scans at most 10,000 matching consume/error logs. Retry logs are deduplicated by request ID, preferring the final consume log when a request eventually succeeds. The response reports status counts, acceptance and deterministic-agreement rates, confidence, p50/p95 classifier latency, prompt-truncation counts, malformed records, and whether the result was truncated. It groups only by the public virtual model and never returns prompts, candidate IDs, physical channel IDs, or upstream model names.

v0.3 does not accept a per-request candidate pool or tool contract. Semantic
Router owns semantic classification and offline evaluation; it does not own the
commercial execution decision. new-api remains responsible for candidate
allowlisting, protocol conversion, context and output limits, thinking/effort
normalization, tools, cache semantics, session affinity, privacy, health and
capacity, retries, idempotency, billing, and public-model identity.

The apiserver `classify/intent` contract does not return the selected
`modelRef` reasoning mode or `reasoning_effort`, and it does not create a Router
Replay record. new-api therefore does not infer those values from complexity.
A replay ID is recorded only when an intermediary explicitly returns the
documented `x-vsr-replay-id` header. Thinking/effort advice and replay-linked
outcomes require a separately versioned Router advice contract before they can
enter Shadow evaluation.

`decision-map-v1` is that first local contract. It does not invent fields in
the stock VSR response: VSR still returns a named decision, while the Auto
configuration explicitly maps that decision to a candidate category and
optional thinking/effort advice. Save-time validation rejects duplicate or
unknown decisions, categories absent from the configured pool, controls outside
the public virtual-model contract, and categories without a capable candidate.
At runtime the advice may map only to a target that already passed the request's
hard filters and supports the advised controls. `mode` defaults to `active`, so
every request is semantically analyzed and the selected advice may reorder the
executable plan. `mode: "shadow"` is reserved for evaluating a new classifier or
policy without affecting execution. Active advice never overwrites explicit
client controls and retains the virtual model's minimum ready-candidate guarantee.

Router failure does not bypass request capability checks: it preserves the
already-filtered deterministic plan for availability. The policy hash covers
the virtual contract, candidate pool, URL, timeout, confidence and decision map,
and excludes only `mode`, so Active and Shadow observations remain comparable
while any material routing change creates a new evidence population.

Root administrators can inspect the same admission decision through
`GET /api/auto_route/safety/semantic/readiness?channel_id=<id>&model_name=<virtual-model>`.
The response separates policy evidence, live Router health, the automatic
stopline and the global kill switch, and reports stable reason codes for every
failed gate. It returns aggregate measurements and the policy hash only; Router
URLs, physical candidates and channel credentials remain hidden.

The readiness report compares semantic-advice requests that were actually
applied with same-policy Shadow or deterministic observations.
It reports gateway elapsed p50/p95/p99, streaming TTFT p50/p95/p99, fallback and
additional-attempt counts, transport retry rate, and gateway success for tool
and structured-output request cohorts. TTFT is nullable in the immutable ledger:
non-streaming requests and requests without a measured first response do not
become artificial zero-latency samples. The report joins settled customer
charge, consume-log usage snapshots and supplier-attempt reconciliation by
request ID in application code. Customer `actual_quota` remains separate from
supplier cost. Supplier costs are grouped by currency and are measured only
when every dispatched attempt for a request has terminal reconciliation. Cache
hit is measured only from authoritative usage snapshots; local or explicitly
estimated usage is reported separately. Missing coverage remains `partial` or
`inconclusive`, and request capability flags are never treated as proof of a
cache hit or correct tool/schema execution.

The same comparison separates Router service latency from client-visible
critical-path latency. Shadow classification is asynchronous and therefore has
no critical-path samples. An Active request calls the Router synchronously, so
its measured Router latency is reported as critical-path time
and as a share of gateway elapsed time. Context efficiency uses the public
virtual-model window, reports the peak `estimated input + requested output`
reservation, and counts every reservation or actual-usage limit violation.
Actual input/output utilization accepts only authoritative upstream usage;
local and estimated token counts remain separate. Anthropic input usage is
reconstructed from uncached input plus cache-read and cache-write tokens, while
an explicit normalized `input_tokens_total` takes precedence when available.

To prevent aggregate averages from hiding a weak Agent workload, the report
also emits a bounded segment matrix for effective thinking mode, effective
effort, ingress protocol, tools, structured output and cache requirement. Each
segment compares Applied and Control gateway success, p50/p95 elapsed, p50/p95
TTFT, fallback and transport retry. Values are allowlisted: unknown stored
values collapse to `other`, missing values to `unspecified`, and no candidate,
physical model, request ID or user-controlled free text becomes a dimension.

## Billing and identity

- Authorization uses the public Auto model.
- Public pricing and pre-consume use the public Auto model.
- The physical model/channel and actual upstream cost are administrator-only audit data.
- Retry may move only through the already validated candidate fallback list and only before a client-visible response.
- Conversion and quota safety continue through existing new-api paths.

## Delivery stages

1. Auto channel validation, hard filters, deterministic selection, physical channel resolution, and audit logging.
2. vLLM Semantic Router HTTP adapter in shadow mode with explicit latency and decision-quality measurements. Implemented; production measurement remains pending.
3. Apply semantic recommendations to every Active request while retaining Shadow for policy evaluation. Implemented behind `mode: active`.
4. Managed-session affinity now retains the last successful physical candidate
   without bypassing the public Auto channel. Active semantic advice can still
   switch candidates, successful fallback updates the affinity, and an open
   candidate circuit is removed before execution. The immutable supplier-attempt
   ledger now provides cross-instance five-minute and one-hour operational views
   per channel/model/profile revision/protocol variant; process-local state adds
   current in-flight load. Only dispatched terminal evidence contributes success,
   provider/429/5xx failure, response-header latency, TTFT, E2E, per-stream TPOT,
   output throughput, and authoritative cache-read signals. TPOT uses generation
   time divided by output-token intervals and excludes non-streaming or one-token
   responses. Runtime routing stays neutral below 20
   short-window samples; durable switches also require 100 long-window samples on
   both targets, and truncated evidence cannot reorder candidates. Session affinity
   and Active semantic advice retain their higher precedence. These components are
   recorded in administrator-only decision metadata. Reconciled supplier-cost
   ranking remains pending; unknown cost is never treated as zero.
5. Candidate `max_concurrency` provides an explicit capacity envelope shared by
   every variant of the same physical channel and model. Redis sorted-set leases
   implement atomic admission across gateway instances, renew while a request is
   active, and expire after crashes. Planning can move away from a target below
   20% headroom only toward a sufficiently proven target with at least 20 percentage
   points more headroom; execution repeats the admission check to close plan/dispatch
   races. Missing configuration or unavailable Redis remains unknown rather than
   treating process-local in-flight as global capacity.

## Initial evaluation pool

The initial model names are provisional configuration data, not code constants:

- Claude Opus 4.8;
- Claude Sonnet 5;
- Claude Opus 4.6;
- DeepSeek V4 Flash.

Administrators may add or replace candidates without changing router code. Exact provider model IDs and claimed capabilities must be verified before enabling real traffic.

## References

- [Hybrid semantic-routing research](../research/hybrid-semantic-routing.md)
- [Initial coding-model evidence](../research/initial-coding-model-evidence.md)
- [Protocol and prompt-cache correctness](0001-protocol-cache-correctness.md)
- [vLLM Semantic Router v0.3 API routes](https://github.com/vllm-project/semantic-router/blob/v0.3.0/src/semantic-router/pkg/apiserver/routes.go)
- [vLLM Semantic Router v0.3 intent response contract](https://github.com/vllm-project/semantic-router/blob/v0.3.0/src/semantic-router/pkg/services/classification_signal_types.go)
- [vLLM Semantic Router v0.3 intent response builder](https://github.com/vllm-project/semantic-router/blob/v0.3.0/src/semantic-router/pkg/services/classification_signal_response.go)
- [vLLM Semantic Router v0.3 release](https://github.com/vllm-project/semantic-router/releases/tag/v0.3.0)
