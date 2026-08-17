# RFC 0001: Protocol and prompt-cache correctness

- Status: proposed
- Authors: TBD
- Created: 2026-08-04
- Updated: 2026-08-05
- Related: [evidence](0001-protocol-cache-correctness/evidence.md), [mock matrix](0001-protocol-cache-correctness/mock-matrix.md)

## 1. Summary

This RFC defines how new-api should make request-protocol and prompt-cache behavior explicit and testable across OpenAI Chat Completions, OpenAI Responses, Anthropic Messages, Google Gemini, and channel-specific dialects such as OpenRouter.

The work is split into four independently reviewable modules:

1. route and protocol-aware pass-through behavior;
2. cache-field disposition contracts;
3. conversion conformance fixtures and mock upstreams;
4. attempt-scoped provenance without cache values or request bodies.

This RFC does not assume that provider cache features are semantically equivalent. A field may be preserved, translated, intentionally dropped, or rejected, but the action and reason must be explicit and testable.

The P1/P2 policy decisions, detailed scenario oracles, independently maintained fixtures, and first-phase implementation have been reviewed as a complete deterministic contract. The RFC is now `proposed` for maintainer approval; it does not skip the repository's required `accepted` step before it can be marked `implemented`.

### 1.1 Implementation and validation status

The first-phase implementation is complete in the current working tree:

- protocol-aware outbound compilation preserves source JSON only for a proven native route and always converts cross-format requests first;
- cache-field dispositions are recorded per conversion edge and explicit channel-policy stage, with a final path-only action;
- request, route, and internal conversion failures have distinct 400, 503, and 500 behavior with OpenAI, Anthropic, and Gemini response envelopes;
- candidate retries compile independently, route-ineligible attempts make zero transport calls, and a real upstream error is not overwritten by later route exhaustion;
- `request_attempts` is the authoritative safe provenance record, while `request_conversion` is derived only from the final successful attempt;
- the admin usage-log view renders attempts, conversion/policy stages, final dispositions, and transport outcomes without request or cache values.

Deterministic runtime-effect tests exercise observable HTTP envelopes and outbound JSON behavior in addition to converter fixtures. They prove gateway behavior without external network access:

- `middleware/utils_protocol_test.go` asserts exact 400 and 503 JSON envelopes for OpenAI, Anthropic, and Gemini routes;
- `relay/common/outbound_request_test.go` asserts native unknown-field and large-integer preservation, explicit policy mutation, and value-free attempt provenance;
- `relaykit/relayconvert/request_cache_conformance_test.go` asserts direct and multi-hop cache dispositions, media-block preservation, capability gates, invalid directives, and stateful-emulation drops;
- `relaykit/relayconvert/conversion_failure_test.go` asserts request-, route-, and missing-route failure classification;
- `relay/common/request_attempt_test.go` and `service/log_info_generate_request_attempt_test.go` assert retry isolation, privacy, and compatibility projection.

Verified commands:

```text
go test ./middleware ./relay/common ./relay ./controller ./service ./model -count=1
cd relaykit && GOWORK=off go test ./...
cd relaykit && GOWORK=off go build ./...
cd web && bun run typecheck
```

Targeted frontend format/lint checks, i18n synchronization, and `git diff --check` also pass. Full root `go test ./...` still requires the generated `web/dist` embed output; full frontend lint has unrelated pre-existing failures outside the changed files. Real-provider certification remains deferred and is not implied by these mock/runtime-effect results.

Before this RFC can become `implemented`, maintainers must first approve it as `accepted`. The acceptance review should also decide whether the layered golden/conformance/runtime-effect suite is sufficient for P3 or whether every MC/MF row must additionally be materialized in a single scenario-oracle runner. This document does not claim that such a one-to-one runner or real-provider certification already exists.

## 2. Motivation and problem statement

The current conversion registry records which format route ran and assigns a route-level quality such as `good`, `fair`, or `discouraged`. That is useful routing metadata, but it does not answer field-level questions:

- Was a Claude `cache_control` block preserved for this target dialect?
- Did Responses `prompt_cache_options` disappear because the target cannot express it or because the converter omitted it accidentally?
- Is a Gemini `cachedContent` resource name meaningful outside Gemini?
- Did raw pass-through send a body encoded for one protocol to another protocol's URL?
- During a heterogeneous retry, was each attempt compiled independently from the original request?

Static inspection already shows asymmetric cache behavior and cross-protocol raw pass-through paths. It does not show that every omission is a bug, because these providers expose different caching models. Without an explicit contract and independent fixtures, both intentional loss and accidental loss appear as silent field disappearance.

Real traffic samples are not currently available. Deterministic request fixtures and mock upstreams are therefore the first evidence layer. They prove gateway behavior, not real-provider acceptance.

## 3. Evidence and confidence

The detailed evidence table is maintained in [evidence.md](0001-protocol-cache-correctness/evidence.md).

### 3.1 Confirmed from the proposal baseline

- Raw body pass-through skips request conversion.
- A cross-protocol channel can therefore receive the source protocol body at the target protocol URL.
- Claude system and message `cache_control` blocks follow different dialect guards when converted to OpenAI Chat.
- OpenAI-to-Claude conversion does not copy OpenRouter-style media `cache_control`.
- Chat-to-Responses does not copy `prompt_cache_key` or `prompt_cache_retention`.
- Responses-to-Chat preserves `prompt_cache_key` and `prompt_cache_retention`, but not `prompt_cache_options`.
- Responses-to-Claude/Gemini does not read `prompt_cache_*`.
- Gemini `cachedContent` is not consumed by cross-format converters.
- Channel retry refreshes dialect-dependent converter options, while the request conversion chain is not attempt-scoped.
- Existing request golden fixtures do not cover these cache fields.

### 3.2 External primary-source reference

[ZenMux/rosetta-ai at commit `860f5ebe…`](https://github.com/ZenMux/rosetta-ai/tree/860f5ebef847c16979a3ce58fe403ff63efb7c27) provides a useful documentation and testing precedent:

- twelve explicit pairwise converters;
- a public field-by-field conversion reference;
- explicit `Not converted` lists;
- direct tests for Responses-to-Chat prompt-cache key and retention preservation;
- explicit non-conversion of Gemini `cachedContent` across protocols.

It does not provide an implementation precedent for Anthropic `cache_control`, Responses `prompt_cache_options`, raw-body pass-through, or gateway retry. It is a TypeScript converter library and is not proposed as a new runtime dependency.

### 3.3 External facts established during decision review

- Anthropic Messages officially supports top-level `cache_control` for automatic caching, in addition to block-level breakpoints.
- OpenRouter Chat officially accepts top-level and block-level `cache_control` and translates supported directives for routed providers.
- This evidence does not extend OpenRouter behavior to ordinary OpenAI-compatible providers.
- OpenAI prompt-cache grouping/retention, Anthropic breakpoints/TTL, and Gemini cached-content resources do not establish pairwise semantic equivalence merely because all affect caching.

Still unproven:

- whether an ordinary OpenAI-compatible provider accepts Anthropic-style cache annotations without provider-specific evidence;
- whether stateful cross-provider cache emulation is operationally safe or cost-effective;
- which external consumers, if any, rely on the existing `request_conversion` log field.

## 4. Goals and non-goals

### 4.1 Goals

- Define protocol-aware pass-through as minimal gateway mutation without skipping required protocol conversion.
- Give every controlled cache field an explicit, reviewable disposition.
- Detect silent loss in direct, multi-hop, and retry paths.
- Preserve omission versus explicit values according to each protocol's wire contract, including zero/false only where those values are valid and semantically distinct.
- Produce attempt-scoped diagnostics without logging request content or cache identifiers.
- Keep `relaykit/` independently buildable.
- Build fixtures that can later be replayed against real providers without making real-provider access part of unit tests.

### 4.2 Non-goals

- No universal protocol IR or full protocol rewrite.
- No assumption that Anthropic, OpenAI, and Gemini cache features are interchangeable.
- No implementation of general routing policy, billing changes, response streaming changes, or production cutover discipline in this RFC.
- No stateful creation, lookup, renewal, or deletion of provider cache resources in the first phase.
- No strict cache-loss rejection mode in the first phase.
- No new TypeScript/Python service or additional network hop.
- No dependency on rosetta-ai at runtime.
- No storage or logging of complete request bodies, cache keys, or cached-content resource names.
- No claim that mocks prove provider compatibility.

## 5. Proposed module boundaries

### P1. Route and protocol-aware pass-through

#### Responsibility

For each request attempt, determine the source wire format, target wire format/dialect, required conversion path, and mutation policy before an upstream request is created.

The route decision is one of:

- `native`: source and target share an approved wire contract;
- `convert`: an explicit converter edge is selected;
- `ineligible`: this candidate cannot carry the request, so it receives no transport call.

Failure scope is recorded independently as `request`, `route`, or `internal`; it is not overloaded into the route outcome.

#### Target rule

Pass-through is defined relative to the outbound request sent by the gateway; it does not mean “skip protocol conversion.” The ordered pipeline is:

1. identify the inbound format;
2. perform required protocol conversion;
3. apply required upstream adaptation such as endpoint, authentication, and model mapping;
4. apply explicit administrator policy such as disabled fields and parameter overrides;
5. skip only implicit optional normalization or rewriting, then send.

For a same-format path, pass-through preserves every JSON key/value not touched by explicit policy, including unknown fields. This is JSON-semantic preservation, not a byte-for-byte guarantee: key order, whitespace, and equivalent encoding may change. The native upstream remains responsible for validating values that the gateway does not interpret.

For a cross-format path, the converter handles only fields covered by its contract. Unknown fields are not copied speculatively. A cache value the converter cannot legally interpret is dropped with `invalid_source_value`; it is not silently inserted into the target format.

The existing `BodyPassThrough` setting adopts this definition in place. Cross-protocol requests that currently skip conversion will instead convert before minimal mutation. This is a correctness fix and requires release notes, but the implicit legacy behavior will not remain as a separate mode.

#### Inputs

- inbound relay format;
- selected channel API type, endpoint type, and dialect;
- global and channel pass-through settings;
- converter route, when selected;
- explicit disabled-field, parameter-override, and model-mapping policy.

#### Output

A request-path decision containing source format, target format, mode, converter IDs, mutation policy, and typed failure scope.

Conversion failures are classified as:

- `request`: the source request is invalid under its own inbound protocol contract; stop with 400 `invalid_request` before candidate selection;
- `route`: a valid source request cannot be carried by this candidate; record a zero-transport attempt and continue selection;
- `internal`: the gateway failed independently of request/route compatibility; stop with a 500 error.

If all otherwise valid candidates are unavailable or route-ineligible, return a 503 no-compatible-channel error.

#### Does not own

- field-level cache semantics;
- response conversion;
- general provider transport retry policy.

### P2. Cache-field disposition contract

#### Responsibility

Maintain an explicit contract for controlled request fields. Each contract row is keyed by source field, target format/dialect, and relevant context.

Allowed actions:

- `preserve`: same semantics and compatible wire representation;
- `translate`: different representation with documented equivalent semantics;
- `drop`: target cannot use it and loss is explicitly accepted;
- `reject`: continuing would violate the selected strictness or request contract.

Every action has a stable reason code. Listed controlled fields must not disappear without a disposition result. Initial reason codes include:

- `same_wire_contract`;
- `documented_equivalent`;
- `no_proven_equivalent`;
- `requires_stateful_emulation`;
- `invalid_source_value`;
- `channel_policy`;
- `target_capability_unavailable`.

#### Initial controlled fields

- Claude request/system/message `cache_control`;
- Chat/OpenRouter top-level and content-block `cache_control`;
- Chat and Responses `prompt_cache_key`;
- Responses `prompt_cache_options`;
- Chat and Responses `prompt_cache_retention`;
- Gemini `cachedContent`;
- cache-related fields introduced by future provider SDK updates.

Request cache controls remain separate from response usage fields such as cached token counts.

#### Contract record

Each row must state:

- source field path and presence rule;
- destination field path, if any;
- target format and dialect;
- action and reason;
- information loss, if any;
- owning test case;
- provider or SDK source supporting a translation claim.

#### Ownership boundary

`relaykit/` owns protocol-edge dispositions that depend only on wire formats. The root module owns host-specific dialect and channel-policy decisions, such as OpenRouter support. Attempt provenance merges both layers and records each stage plus the final action.

#### Does not own

- route selection;
- token billing normalization;
- provider cache lifecycle APIs.

### P3. Conversion conformance fixtures

#### Responsibility

Provide independently reviewed fixtures and deterministic mock upstreams for request conversion behavior.

The initial matrix is in [mock-matrix.md](0001-protocol-cache-correctness/mock-matrix.md) and covers:

- direct native and converted paths;
- direct dialect differences;
- multi-hop routes;
- protocol-aware pass-through;
- heterogeneous channel retries;
- field presence and explicit disposition.

#### Testing principles

- Expected output is not generated by the converter under test.
- Each controlled field is asserted separately.
- A final JSON snapshot alone is insufficient for multi-hop loss; step-level disposition must be visible.
- Retry attempts must have independent bodies derived from the original request.
- No random input, sleep, timing comparison, real credential, or network dependency.
- `relaykit/` tests run with `GOWORK=off` when its behavior or public API changes.

#### Does not own

- the target policy in P1/P2;
- real-provider certification.

### P4. Attempt-scoped provenance

#### Responsibility

Record enough structured information to explain which request contract ran and what happened to controlled fields for each attempt.

Minimum fields:

- the parent request identifier and an attempt identifier;
- attempt index;
- source and target formats;
- provider family and target dialect;
- native/convert/ineligible/reject mode;
- converter IDs;
- controlled field paths that were present;
- ordered conversion/policy disposition stages;
- final action and reason code;
- transport outcome and final request format.

#### Privacy boundary

The safe attempt trace is visible to usage-log consumers so they can explain protocol conversion and field loss. It may expose protocol formats, provider family/dialect, converter IDs, field paths, actions, reasons, and outcomes.

Production logs must not contain:

- channel instance IDs or upstream URLs;
- request bodies, body hashes, or content text;
- cache key values or Gemini cached-content resource names;
- credentials or complete headers.

The structured attempt trace becomes authoritative. For migration, existing `request_conversion: string[]` remains temporarily and is derived from the final successful attempt; when no attempt succeeds it is omitted. It is deprecated and must not be treated as a second source of truth. Removal occurs only after consumer inventory and a separately announced compatibility step.

#### Does not own

- raw request capture;
- billing audit details;
- response-stream state.

## 6. Dependencies and delivery order

```text
P1 route legality ──→ P2 field dispositions ──→ P3 conformance fixtures
         │                     │
         └─────────────────────┴──────────────→ P4 provenance
```

Recommended implementation sequence:

1. encode the approved P1 route/failure rows;
2. encode the approved P2 field rows;
3. independently review the completed scenario oracles;
4. implement tests before changing converters;
5. change request behavior in narrow converter/path-specific steps;
6. add P4 diagnostics and the compatibility projection without logging values.

P1/P2 policy is resolved in this draft. P3 fixtures and oracle review remain the gate before implementation.

## 7. Compatibility and failure behavior

### 7.1 Protocol-aware pass-through migration

Existing configurations keep the same setting but receive the corrected semantics defined in P1. Same-format requests remain minimally mutated. Cross-format requests perform the required conversion instead of sending source JSON to a target-protocol URL. Release notes must identify this observable behavior change.

Explicit channel policies continue to win over pass-through. A field may therefore be preserved or translated by a converter and later dropped or overridden by policy; provenance records both stages and the final result.

### 7.2 Field loss

An explicit `drop` is the first-phase default for a legal controlled field that the target cannot represent safely. It is acceptable only when:

- the target lacks a proven stateless equivalent or requires stateful emulation;
- the contract names the lost semantic and reason;
- a test owns the behavior;
- the safe attempt trace reports the field path but never its value.

The first phase has no strict loss-rejection mode. Invalid cache values are preserved on same-format pass-through paths for native validation, but a cross-format converter drops values it cannot legally interpret.

### 7.3 Provider compatibility

Unit mocks establish gateway behavior. Provider acceptance should later use opt-in integration fixtures with fixed credentials and models, but real-provider testing is not a prerequisite for documenting an intentional non-conversion.

## 8. Test and acceptance plan

### P1 acceptance

- The canonical source/target/dialect inventory in the mock matrix defines “supported”; every candidate evaluation has a native, convert, or ineligible outcome.
- Cross-protocol pass-through performs required conversion before minimal mutation.
- Route-scoped conversion failure makes only that candidate ineligible, records zero transport calls, and permits the next candidate.
- Invalid inbound requests return 400 `invalid_request`; when every evaluated candidate is unavailable or route-ineligible before transport, return 503 `no_compatible_channel`; internal conversion failure returns 500 `convert_request_failed`. A compatible upstream's returned HTTP error, such as MF-05's 400, is not reclassified as route exhaustion.
- Every error uses the inbound protocol's response envelope and has explicit candidate-continuation behavior, transport-call count, attempt count, and provenance result.
- Same-format paths preserve unknown JSON fields except for declared filtering/override behavior.

### P2 acceptance

- Every initial controlled field has a disposition for every route in the canonical inventory.
- Translation rows cite provider/SDK evidence.
- Every row has omitted and valid-present fixtures with serialized-key assertions.
- Null, empty, zero, and false are tested only when cited wire semantics make them legal and distinct; otherwise the contract marks them not applicable.
- Request cache-control decisions are not inferred from response cached-token support.

### P3 acceptance

- All scenarios in the mock matrix have approved target contracts and complete `ScenarioOracle` records.
- Each path class has the required success and failure variants.
- Direct, multi-hop, pass-through, and retry fixtures fail when a controlled field changes silently.
- Expected fixtures are independently maintained.
- Focused root-module tests pass.
- If `relaykit/` changes: `cd relaykit && GOWORK=off go build ./...` and focused relaykit tests pass.

### P4 acceptance

- Each attempt has an independent authoritative path record.
- Conversion and explicit-policy stages plus the final field action are queryable without values.
- Safe traces expose no channel instance, upstream URL, body/hash, cache value, credential, or complete header.
- Usage-log consumers can read the safe trace; tests also prove the privacy boundary.
- Deprecated `request_conversion` is derived only from the final successful attempt and cannot misrepresent the full retry sequence as authoritative.

## 9. Alternatives considered

### Patch the known fields directly

This is smaller initially, but it would encode unreviewed assumptions about semantic equivalence and would not address pass-through or retry isolation.

### Treat route-level quality as sufficient

`good`/`fair`/`discouraged` cannot explain which field was lost or why. It is useful summary metadata, not a field contract.

### Adopt a universal intermediate representation

A universal IR would enlarge the scope and can itself erase protocol-specific presence and cache semantics. This RFC only requires explicit edge contracts and independent evidence.

### Adopt rosetta-ai as a runtime converter

Rejected for this proposal. It would add a TypeScript runtime/dependency boundary, does not cover the missing cache semantics, and does not solve new-api pass-through or retry behavior. Its field-reference discipline is still useful.

### Wait for production samples

Production samples would improve confidence but are not required to expose deterministic gateway behavior. Mock fixtures can establish the first contract now; real samples can be added later as regression cases after redaction.

## 10. Risks

- A field-disposition table can become stale as provider SDKs evolve.
- Explicit drop behavior may be mistaken for semantic equivalence unless reason codes remain precise.
- Correcting pass-through may break custom channels that depended on sending a source-protocol body to a different protocol endpoint.
- Public safe provenance can leak routing infrastructure unless the no-channel-instance/no-URL boundary is enforced structurally.
- Large snapshot fixtures can hide individual field regressions unless assertions remain field-specific.
- Multi-hop support can make a discouraged route appear safe merely because all steps are registered.

## 11. Resolved decisions and deferred work

Resolved for the first phase:

1. pass-through means protocol-aware minimal mutation, not skipping required conversion;
2. explicit channel policy overrides pass-through;
3. unsupported legal cache fields default to explicit `drop`, not rejection or guessed mapping;
4. same-format native paths preserve unknown JSON fields and leave native validation upstream;
5. translation requires official semantic evidence plus a field-level fixture;
6. route-scoped conversion failures continue candidate selection, while request/internal failures stop with typed errors;
7. provenance is attempt-scoped and authoritative, with a staged migration from `request_conversion`;
8. base protocol contracts live in `relaykit/`, while host dialect policy remains in the root module;
9. multi-hop routes require both per-edge contracts and an end-to-end fixture.

Deferred beyond the first phase:

- stateful emulation of Gemini cached-content resources and any cross-provider cache lifecycle;
- a strict mode that rejects any lossy cache conversion;
- removal timing for the deprecated `request_conversion` field;
- opt-in real-provider certification;
- extraction of accepted long-lived decisions into ADRs.

## 12. References

- [Current-code and external evidence](0001-protocol-cache-correctness/evidence.md)
- [Mock conformance matrix](0001-protocol-cache-correctness/mock-matrix.md)
- [OpenAI Responses API](https://platform.openai.com/docs/api-reference/responses/create)
- [Anthropic prompt caching](https://platform.claude.com/docs/en/build-with-claude/prompt-caching)
- [OpenRouter prompt caching](https://openrouter.ai/docs/guides/best-practices/prompt-caching)
- [Gemini cached-content API](https://ai.google.dev/api/caching)
- [rosetta-ai pinned source](https://github.com/ZenMux/rosetta-ai/tree/860f5ebef847c16979a3ce58fe403ff63efb7c27)
- [rosetta-ai field conversion reference](https://github.com/ZenMux/rosetta-ai/blob/860f5ebef847c16979a3ce58fe403ff63efb7c27/docs/field-conversions.md)
- `relaykit/relayconvert/text_converter_registry.go`
- `relaykit/relayconvert/internal/claude_messages/to_oai_chat_req.go`
- `relaykit/relayconvert/internal/oai_chat/to_claude_messages_req.go`
- `relaykit/relayconvert/internal/oai_responses/to_oai_chat_req.go`
- `relay/common/relay_info.go`
- `controller/relay.go`
