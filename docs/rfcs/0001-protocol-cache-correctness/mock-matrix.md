# RFC 0001 mock conformance matrix

## Purpose

Until real traffic samples are available, fixed request fixtures and observable mock upstreams can prove the gateway's own behavior:

1. which URL, headers, and body were sent;
2. whether each controlled cache field was preserved, translated, dropped, or rejected;
3. whether direct, multi-hop, pass-through, and retry paths independently compile from the original request.

Mocks cannot prove that a real provider accepts an extension field. Provider compatibility remains a later evidence layer.

## Fixed input fixtures

### Claude cache fixture

```json
{
  "model": "claude-test",
  "max_tokens": 128,
  "cache_control": {"type": "ephemeral"},
  "system": [
    {"type": "text", "text": "stable system", "cache_control": {"type": "ephemeral"}}
  ],
  "messages": [
    {"role": "user", "content": [
      {"type": "text", "text": "stable prefix", "cache_control": {"type": "ephemeral"}},
      {"type": "text", "text": "question"}
    ]}
  ]
}
```

### Chat cache fixture

```json
{
  "model": "chat-test",
  "cache_control": {"type": "ephemeral"},
  "messages": [
    {"role": "system", "content": [
      {"type": "text", "text": "stable system", "cache_control": {"type": "ephemeral"}}
    ]},
    {"role": "user", "content": "question"}
  ],
  "prompt_cache_key": "mock-cache-key",
  "prompt_cache_retention": "24h"
}
```

### Responses cache fixture

```json
{
  "model": "responses-test",
  "input": "question",
  "prompt_cache_key": "mock-cache-key",
  "prompt_cache_options": {"mode": "explicit"},
  "prompt_cache_retention": "24h"
}
```

### Gemini cache fixture

```json
{
  "cachedContent": "cachedContents/mock-prefix",
  "contents": [
    {"role": "user", "parts": [{"text": "question"}]}
  ]
}
```

Cache keys and resource names are fixed fake values. Production observations must never record their values.

## Controlled-field route inventory

This is the canonical request-route scope for RFC 0001. OpenAI-compatible target dialects are split when they produce different cache behavior.

| Source | Native target | Converted targets | Dialect variants in scope |
| --- | --- | --- | --- |
| Chat | Chat | Responses, Claude, Gemini | OpenAI/Azure-compatible, OpenRouter, other OpenAI-compatible |
| Responses | Responses | Chat, Claude, Gemini | Chat target dialect applies after conversion |
| Claude | Claude | Chat; Responses and Gemini through registered multi-hop routes | Anthropic, OpenRouter Chat, ordinary OpenAI-compatible |
| Gemini | Gemini | Chat; Claude and Responses through registered routes | Gemini native versus non-Gemini targets |

For every controlled field, the conformance suite must cover its native route and every converted target family above. A field may be `preserve`, `translate`, `drop`, or `reject`; inclusion in this inventory does not imply lossless support.

Canonical converter IDs:

| Edge | Converter ID |
| --- | --- |
| Claude→Chat | `anthropic_messages_to_openai_chat_completions` |
| Claude→Responses | `claude_messages_to_openai_responses` |
| Claude→Gemini | `claude_messages_to_gemini_generate_content` |
| Chat→Claude | `openai_chat_completions_to_anthropic_messages` |
| Chat→Responses | `openai_chat_completions_to_openai_responses` |
| Chat→Gemini | `openai_chat_completions_to_gemini_generate_content` |
| Responses→Chat | `openai_responses_to_openai_chat_completions` |
| Responses→Claude | `openai_responses_to_claude_messages` |
| Responses→Gemini | `openai_responses_to_gemini_generate_content` |
| Gemini→Chat | `gemini_generate_content_to_openai_chat_completions` |
| Gemini→Claude | `gemini_generate_content_to_claude_messages` |
| Gemini→Responses | `gemini_generate_content_to_openai_responses` |

Multi-hop outer IDs remain the authoritative scenario ID; the attempt trace additionally lists each direct edge executed in order.

## Presence variants

Each field/route row must have:

- an omitted-field fixture;
- a fixture with a documented valid explicit value;
- serialized-key assertions distinguishing omission from presence.

`null`, empty string, zero, and false fixtures are required only where the provider wire schema documents them as legal and semantically distinct. Until that evidence is cited, the matrix must mark the variant `not applicable` rather than invent a value merely to exercise JSON zero-value behavior.

Two additional fixtures own invalid-value semantics:

```json
{"cache_control":{"type":"not-a-supported-directive"}}
```

- Cross-format conversion drops this field with `invalid_source_value`, does not leak its value upstream or into logs, and continues processing.
- Same-format pass-through preserves the JSON value for native upstream validation.

Fixed explicit-policy fixtures:

```json
{"operations":[{"path":"cache_control","mode":"delete"}]}
```

```json
{"operations":[{"path":"prompt_cache_retention","mode":"set","value":"in_memory"}]}
```

The first is MC-26's channel-policy deletion after conversion. The second is MC-27's valid Responses retention override. Tests assert staged and final actions, while the public trace omits both old and new values.

## Normative field-disposition ledger

All rows include omitted and documented-valid-present variants. `—` means no destination field. Existing golden artifact names are under `relaykit/relayconvert/testdata/golden/request/` and identify independently maintained expected wire bodies that must be updated before converter implementation.

Path names in the ledger expand exactly as follows:

- Claude top/system/message: `$.cache_control`, `$.system[*].cache_control`, `$.messages[*].content[*].cache_control`;
- Chat top/content-block: `$.cache_control`, `$.messages[*].content[*].cache_control`;
- Chat key/retention: `$.prompt_cache_key`, `$.prompt_cache_retention`;
- Responses key/options/retention: `$.prompt_cache_key`, `$.prompt_cache_options`, `$.prompt_cache_retention`;
- Gemini cached content: `$.cachedContent`.

| Source fields | Target/dialect | Destination | Action / reason | Accepted loss | Owning scenario / artifact | Translation evidence |
| --- | --- | --- | --- | --- | --- | --- |
| Claude top/system/message `cache_control` | Claude | Same paths | preserve / `same_wire_contract` | None | MC-01 / native fixture | Anthropic official schema |
| Claude top/system/message `cache_control` | OpenRouter Chat | Chat top/content-block `cache_control` | translate / `documented_equivalent` | None at gateway wire boundary | MC-02 / `claude_to_openai.golden.json` | OpenRouter Chat schema; directive must validate |
| Claude top/system/message `cache_control` | ordinary Chat | — | drop / `no_proven_equivalent` | All breakpoints/TTL | MC-03 / `claude_to_openai.golden.json` | No target-provider evidence |
| Claude top/system/message `cache_control` | Responses | — | drop / `no_proven_equivalent` | All breakpoints/TTL | MC-16 / `claude_to_openai_responses.golden.json` | Anthropic and OpenAI schemas differ |
| Claude top/system/message `cache_control` | Gemini | — | drop / `requires_stateful_emulation` | All breakpoints/TTL | MC-17 / `claude_to_gemini.golden.json` | Gemini cached-resource API |
| Chat top/content-block `cache_control`, key, retention | Chat | Same paths | preserve / `same_wire_contract` | None | MC-07 / native fixture | OpenRouter/OpenAI wire schemas as applicable |
| Chat top/content-block `cache_control` | Claude | Claude top/content-block `cache_control` | translate / `documented_equivalent` | None for valid directives | MC-04 / `openai_to_claude.golden.json` | Anthropic and OpenRouter official schemas |
| Chat key/retention | Claude | — | drop / `no_proven_equivalent` | Grouping/retention | MC-04 / `openai_to_claude.golden.json` | No breakpoint equivalence |
| Chat key/retention | Responses | Same-named fields | preserve / `same_wire_contract` | None | MC-05 / `openai_to_openai_responses.golden.json` | OpenAI schemas; rosetta implementation precedent |
| Chat top/content-block `cache_control` | Responses | — | drop / `no_proven_equivalent` | Automatic/block controls | MC-05 / same golden | No reviewed Responses destination mapping |
| Chat all controlled fields | Gemini | — | drop / `requires_stateful_emulation` | Cache intent | MC-06 / `openai_to_gemini.golden.json` | Gemini cached-resource API |
| Responses key/options/retention | Responses | Same paths | preserve / `same_wire_contract` | None | MC-11 / native fixture | OpenAI Responses schema |
| Responses key/retention | Chat | Same-named fields | preserve / `same_wire_contract` | None | MC-08 / `openai_responses_to_openai.golden.json` | OpenAI-family schemas |
| Responses options | ordinary/capability-absent Chat | — | drop / `target_capability_unavailable` | Explicit-breakpoint mode | MC-08 / same golden | Target capability absent |
| Responses options | capability-declared OpenRouter Chat | `$.prompt_cache_options` | preserve / `documented_equivalent` | None | MC-23 / same golden variant | OpenRouter Chat schema; eligible capability required |
| Responses key/options/retention | Claude | — | drop / `no_proven_equivalent` | Grouping/options/retention | MC-09 / `openai_responses_to_claude.golden.json` | No breakpoint equivalence |
| Responses key/options/retention | Gemini | — | drop / `requires_stateful_emulation` | Cache intent | MC-10 / `openai_responses_to_gemini.golden.json` | Gemini cached-resource API |
| Gemini `cachedContent` | Gemini | Same path | preserve / `same_wire_contract` | None | MC-12 / native fixture | Gemini cached-resource API |
| Gemini `cachedContent` | Chat | — | drop / `requires_stateful_emulation` | Referenced cached prefix | MC-13 / `gemini_to_openai.golden.json` | Resource must be resolved, not copied |
| Gemini `cachedContent` | Claude | — | drop / `requires_stateful_emulation` | Referenced cached prefix | MC-14 / `gemini_to_claude.golden.json` | Resource must be resolved, not copied |
| Gemini `cachedContent` | Responses | — | drop / `requires_stateful_emulation` | Referenced cached prefix | MC-15 / `gemini_to_openai_responses.golden.json` | Resource must be resolved, not copied |

## Scenario matrix

`Baseline` records behavior observed when the proposal was drafted. `Target contract` is the approved first-phase, stateless policy; baseline behavior is not automatically the desired behavior.

| ID | Source | Target or dialect | Mode | Path | Baseline | Target contract | Required assertion |
| --- | --- | --- | --- | --- | --- | --- | --- |
| MC-01 | Claude | Anthropic | native pass-through | direct | Top-level, system, and message annotations survive | Preserve all three locations (`same_wire_contract`) | JSON-semantic preservation, unknown key retention, explicit policy applied last |
| MC-02 | Claude | OpenRouter Chat | convert | direct | System control survives only behind the model guard; message controls are emitted broadly; top-level is lost | Translate all three locations (`documented_equivalent`) | OpenRouter dialect, valid directives, official schema, and three separate dispositions |
| MC-03 | Claude | ordinary OpenAI-compatible | convert | direct | System/top-level are lost; message annotation is still emitted | Drop all three locations (`no_proven_equivalent`) | No Anthropic annotation reaches the wire without provider evidence |
| MC-04 | Chat | Anthropic | convert | direct | Top-level/media annotations and OpenAI cache fields are not mapped | Translate valid top-level/block `cache_control` (`documented_equivalent`); drop key/retention (`no_proven_equivalent`) | Separate disposition and destination path for every field |
| MC-05 | Chat | Responses | convert | direct | Key and retention are not copied; cache controls are not mapped | Preserve key/retention; drop top/block `cache_control` (`no_proven_equivalent`) | Fix silent losses and assert every controlled field |
| MC-06 | Chat | Gemini | convert | direct | Chat cache fields are not mapped | Drop key/retention/top/block controls (`requires_stateful_emulation`) | Do not synthesize `cachedContent` |
| MC-07 | Chat | Chat | native pass-through | direct | Known fields survive ordinary serialization subject to filtering | Preserve key/retention/top/block controls and unknown JSON keys (`same_wire_contract`) | Explicit policy stages and omitted variants |
| MC-08 | Responses | capability-absent Chat | convert | direct | Key and retention survive; options do not | Preserve key/retention; drop options (`target_capability_unavailable`) | Assert all three, target capability, and omitted variants |
| MC-09 | Responses | Anthropic | convert | direct | Cache fields are not mapped | Drop key/options/retention (`no_proven_equivalent`) | Do not create Claude `cache_control` |
| MC-10 | Responses | Gemini | convert | direct | Cache fields are not mapped | Drop key/options/retention (`requires_stateful_emulation`) | Do not synthesize `cachedContent` |
| MC-11 | Responses | Responses | native pass-through | direct | Known fields survive serialization/filtering | Preserve key/options/retention and unknown JSON keys (`same_wire_contract`) | Explicit policy stages and omitted variants |
| MC-12 | Gemini | Gemini | native pass-through | direct | `cachedContent` survives | Preserve resource reference and unknown JSON keys (`same_wire_contract`) | Resource value stays on wire but never enters logs |
| MC-13 | Gemini | Chat | convert | direct | `cachedContent` is not mapped | Drop resource reference (`requires_stateful_emulation`) | Do not copy it into `prompt_cache_key` |
| MC-14 | Gemini | Anthropic | convert | multi-hop | `cachedContent` is lost before the final body | Drop resource reference (`requires_stateful_emulation`) | Every edge and final disposition; no resource value in trace |
| MC-15 | Gemini | Responses | convert | multi-hop | `cachedContent` is not mapped | Drop resource reference (`requires_stateful_emulation`) | Do not copy it into Responses cache fields |
| MC-16 | Claude | Responses | convert | multi-hop | Result depends on the Claude-to-Chat first step | Drop all three Claude locations (`no_proven_equivalent`) | Loss is attributed at the first edge and propagated to final action |
| MC-17 | Claude | Gemini | convert | multi-hop | Cache annotations are not represented in Gemini output | Drop all three Claude locations (`requires_stateful_emulation`) | Every edge and final disposition; no synthetic resource |
| MC-18 | Claude | ordinary OpenAI-compatible | protocol-aware pass-through | direct | Source body is currently sent to a Chat URL | Convert first, then apply MC-03 and explicit policy | Target wire body is Chat JSON; source Claude body is never sent |
| MC-19 | Chat | Anthropic | protocol-aware pass-through | direct | Source body is currently sent to a Messages URL | Convert first, then apply MC-04 and explicit policy | Target wire body is Messages JSON; unknown cross-format fields are not copied |
| MC-20 | Claude | OpenRouter failure, then ordinary OpenAI | convert | retry | Each attempt reconverts with refreshed dialect options | Attempt 1 applies MC-02; attempt 2 independently applies MC-03 | Independent source compilation, bodies, dispositions, and outcomes |
| MC-21 | Claude | ordinary OpenAI failure, then Anthropic | convert/native | retry | Conversion chain accumulates across attempts | Attempt 1 applies MC-03; attempt 2 independently applies MC-01 | Attempt trace is authoritative; deprecated chain derives from final success |
| MC-22 | Responses | Chat failure, then Claude | convert | retry | Candidates should be built from the original Responses request | Attempt 1 applies MC-08; attempt 2 independently applies MC-09 | Second attempt never uses the first Chat DTO as source |
| MC-23 | Responses | capability-declared OpenRouter Chat | convert | direct | Target DTO currently omits options | Preserve key/retention/options; options require declared eligible capability | Capability is explicit; no model-name guessing |
| MC-24 | Chat with invalid top-level cache directive | Claude | convert | direct | No explicit contract | Drop only invalid directive (`invalid_source_value`) and continue | One transport call; invalid value absent from wire/logs |
| MC-25 | Chat with invalid top-level cache directive | Chat | native pass-through | direct | Raw path preserves it | Preserve for native validation (`same_wire_contract`) | Wire contains value; safe logs contain path/action only |
| MC-26 | Claude | OpenRouter Chat with top-level `cache_control` delete operation | convert + policy | direct | No staged cache audit | Translate all controls, then policy-drop top-level (`channel_policy`); blocks remain, top-level final absent | Exact operation fixture, both stages/final action, no values |
| MC-27 | Responses | Responses with retention set to `in_memory` | native + policy | direct | Override audit is separate | Preserve, then policy-override retention (`channel_policy`); final present | Exact operation fixture; wire asserts `in_memory`, logs omit old/new values |

## Implementation validation coverage

The implemented first-phase contract is currently validated as a layered suite rather than a single table-driven runner keyed one-to-one by every MC/MF identifier:

- relaykit rich golden fixtures cover the registered direct and multi-hop request routes;
- `relaykit/relayconvert/request_cache_conformance_test.go` covers cache-field wire outcomes, per-edge dispositions, media blocks, capability gates, invalid directives, omitted fields, and stateful-emulation drops;
- `relaykit/relayconvert/conversion_failure_test.go` covers request- and route-scoped pre-transport failures;
- `relay/common/outbound_request_test.go` covers native/cross-format outbound selection, unknown-field and large-integer behavior, explicit policy ordering, and value-free provenance;
- `middleware/utils_protocol_test.go` covers exact source-protocol 400 and 503 HTTP envelopes;
- `relay/common/request_attempt_test.go` and `service/log_info_generate_request_attempt_test.go` cover retry isolation, failure provenance, privacy, and compatibility projection.

These tests use no real provider network calls. Maintainer acceptance must decide whether this layered evidence satisfies the P3 scenario-oracle requirement or whether a dedicated MC/MF mock-upstream runner remains mandatory before the RFC may move from `accepted` to `implemented`.

## Mock upstream observation

Each mock call records a test-only structure:

```text
AttemptObservation
- attempt_index
- channel_type and dialect
- request_url
- content_type
- body_sha256
- decoded_body
- converter_ids
- source_format
- target_format
- cache_field_paths_present
- disposition_stages: path, stage, action, reason_code
- final_dispositions: path, action, reason_code
- transport_outcome
```

Production exposes a safe projection:

```text
RequestAttempt
- attempt_id (parent request_id is inherited from the containing usage log)
- attempt_index
- provider_family and dialect
- source_format and target_format
- mode, failure_scope, and converter_ids
- cache_field_paths_present
- disposition_stages: path, stage, action, reason_code
- final_dispositions: path, action, reason_code
- transport_calls, outcome, and final_request_format
```

Rules:

- Tests may inspect `decoded_body`, hashes, mock URL, and channel instance; production logs must not contain them.
- The safe projection is visible to usage-log consumers but contains no channel instance ID, upstream URL, body/hash/content, cache value, credential, or complete header.
- A converter result followed by explicit channel policy records both stages and the final action.
- Retry tests retain an independent test-only body hash per attempt.
- `request_attempts` is authoritative. Deprecated `request_conversion: string[]` is temporarily derived from the final successful attempt and is omitted when no attempt succeeds.
- Every evaluated candidate counts as an attempt even when it is route-ineligible and makes zero transport calls.
- Connection-before-send is injected and observed by a client-side `http.RoundTripper` spy, not a server-side mock. The spy captures the serialized request before returning the injected transport error.
- Mock outcomes are deterministic: fixed success, fixed status, or injected connection-before-send failure; no random inputs, sleeps, or timing assertions.

## Route and failure oracle

Each scenario uses a scenario-level result containing zero or more scalar attempt records:

```text
ScenarioOracle
- attempts: []AttemptOracle
- final_failure_scope: none | request | route | internal
- expected_transport_calls: integer
- expected_http_status
- expected_error_code
- expected_client_envelope: openai | claude | gemini
- candidate_continuation_performed: true | false
- expected_provenance: ordered attempt IDs and final disposition result

AttemptOracle
- attempt_id and attempt_index
- route_outcome: native | convert | ineligible | none
- failure_scope: none | request | route | internal
- upstream_outcome: not_called | success | fixed_status | connection_before_send
- transport_calls: integer
- source, target, dialect, converter_ids
- staged and final dispositions
```

A pre-routing request validation error such as MF-01 has `attempts: []` and `final_failure_scope: request`. Multi-candidate and retry scenarios contain one `AttemptOracle` per evaluated candidate in order; their scenario-level field records the final outcome scope independently of per-attempt scopes.

### Success/retry scenario oracles

| Scenarios | Outcome / failure scope | Calls | HTTP/code | Envelope | Candidate continuation / attempts | Provenance |
| --- | --- | ---: | --- | --- | --- | --- |
| MC-01–MC-19, MC-23–MC-27 | success / none | 1 | 200 / none | Source protocol | false / 1 | Exact scenario row plus ledger-owned paths/artifact |
| MC-20 | connection-before-send then success / none | 2 | 200 / none | Claude | true / 2 | MC-02 then MC-03 |
| MC-21 | connection-before-send then success / none | 2 | 200 / none | Claude | true / 2 | MC-03 then MC-01 |
| MC-22 | connection-before-send then success / none | 2 | 200 / none | OpenAI | true / 2 | MC-08 then MC-09 |

### Required failure variants

| ID | Concrete trigger | Route outcome / failure scope | Calls | HTTP/code | Envelope | Continuation / attempts | Required provenance |
| --- | --- | --- | ---: | --- | --- | --- | --- |
| MF-01 | Inbound source JSON is malformed before routing (fixed truncated-JSON fixture) | none / request | 0 | 400 / `invalid_request` | Source protocol | false / 0 | Validation failure on parent request; no attempt trace or deprecated projection |
| MF-02 | Valid Responses request: first candidate cannot represent a source feature; second is a Responses-native mock | ineligible then native / route then none | 1 | 200 / none | OpenAI | true / 2 | First attempt has zero calls; second compiles from original source |
| MF-03 | Two candidate routes are evaluated and both are unavailable/ineligible | ineligible, ineligible / route | 0 | 503 / `no_compatible_channel` | Source protocol | true / 2 | Both reasons; deprecated projection omitted |
| MF-04 | Test converter stub returns a typed internal failure before serialization | none / internal | 0 | 500 / `convert_request_failed` | Source protocol | false / 1 | Internal scope without body/cache values; deprecated projection omitted |
| MF-05 | Upstream returns fixed `invalid_request_error` 400 | native/convert / none | 1 | 400 / upstream `invalid_request_error` | Source protocol | false / 1 | Completed path plus transport outcome; deprecated projection omitted because no success |
| MF-06 | RoundTripper spy returns connection-before-send, then next candidate succeeds | native/convert then native/convert / none | 2 | 200 / none | Source protocol | true / 2 | Independent serialized bodies and dispositions |
| MF-07 | BodyPassThrough=true and the sole cross-format candidate cannot represent a valid source feature | ineligible / route | 0 | 503 / `no_compatible_channel` | Source protocol | false / 1 | Proves pass-through does not bypass conversion; projection omitted |
| MF-08 | Second edge of a multi-hop path returns route-scoped ineligible and no candidate remains | ineligible / route | 0 | 503 / `no_compatible_channel` | Source protocol | false / 1 | Both converter steps, failing edge, zero wire body; projection omitted |

“Stable client-facing error” fixes the HTTP status, error code, source-protocol response envelope, candidate-continuation behavior, transport-call count, attempt count, and provenance result. Two implementations that differ on any of those values do not satisfy the same oracle.

Error envelopes have the following exact templates. `<request-id>` is inserted by the existing request-correlation suffix.

### 400 `invalid_request`

OpenAI Chat/Responses:

```json
{"error":{"message":"invalid request (request id: <request-id>)","type":"invalid_request","param":"","code":"invalid_request"}}
```

Anthropic Messages:

```json
{"type":"error","error":{"type":"invalid_request","message":"invalid request (request id: <request-id>)"}}
```

Gemini:

```json
{"error":{"code":400,"status":"INVALID_ARGUMENT","message":"invalid request (request id: <request-id>)","details":[{"reason":"invalid_request"}]}}
```

### 503 `no_compatible_channel`

OpenAI Chat/Responses:

```json
{"error":{"message":"no compatible channel is available for this request (request id: <request-id>)","type":"no_compatible_channel","param":"","code":"no_compatible_channel"}}
```

Anthropic Messages:

```json
{"type":"error","error":{"type":"no_compatible_channel","message":"no compatible channel is available for this request (request id: <request-id>)"}}
```

Gemini:

```json
{"error":{"code":503,"status":"UNAVAILABLE","message":"no compatible channel is available for this request (request id: <request-id>)","details":[{"reason":"no_compatible_channel"}]}}
```

### 500 `convert_request_failed`

OpenAI Chat/Responses:

```json
{"error":{"message":"request conversion failed due to an internal gateway error (request id: <request-id>)","type":"convert_request_failed","param":"","code":"convert_request_failed"}}
```

Anthropic Messages:

```json
{"type":"error","error":{"type":"convert_request_failed","message":"request conversion failed due to an internal gateway error (request id: <request-id>)"}}
```

Gemini:

```json
{"error":{"code":500,"status":"INTERNAL","message":"request conversion failed due to an internal gateway error (request id: <request-id>)","details":[{"reason":"convert_request_failed"}]}}
```

## Oracle layers

1. **Wire oracle**: URL, headers, and JSON shape.
2. **Field-disposition oracle**: action and reason for each controlled field.
3. **Path oracle**: converter, dialect, and attempt path.
4. **Isolation oracle**: multi-hop and retry compilation starts from the original request.

Expected output must be maintained independently; the converter under test must not generate its own expected fixtures.

## Exit criteria before implementation

- Every target contract and scenario/failure oracle has an explicit result.
- Every controlled field covers the canonical route inventory, required presence variants, and ledger-owned expected wire artifact.
- MC-24/MC-25 prove cross-format invalid-value drop versus same-format preservation.
- MC-26/MC-27 prove staged converter/policy actions and the final disposition.
- Direct, multi-hop, pass-through, and retry paths each have the required success and failure cases.
- All silent cache-field losses are detectable.
- Expected fixtures are independently reviewed.
- Tests require no network, real credential, random data, or timing comparison.
