# RFC 0001 evidence: current code and external primary sources

This note separates directly observed facts from risks and unresolved semantics. It does not claim production failures without runtime evidence.

## Evidence levels

- **Observed code behavior**: follows directly from a branch, assignment, serialization path, or existing test.
- **Coverage gap**: behavior exists but no test or written contract explains it.
- **Runtime risk**: a code path can be constructed, but no mock or production sample has yet shown the upstream result.
- **Unknown semantics**: provider features have not been shown to be equivalent and must not be translated by assumption.

## Current new-api behavior

| ID | Input condition | Observed behavior | Classification | Evidence |
| --- | --- | --- | --- | --- |
| E-01 | Claude input to a Claude adaptor without raw pass-through | `ConvertClaudeRequest` returns the request object; DTO-carried `cache_control` fields survive re-serialization | Observed | `relay/claude_handler.go`, `relay/channel/claude/adaptor.go`, `relaykit/dto/claude.go` |
| E-02 | Global or channel body pass-through is enabled | The handler reads the original `BodyStorage` and skips request conversion | Observed | `relay/claude_handler.go`, `relay/compatible_handler.go` |
| E-03 | Claude input selects an OpenAI-compatible channel with pass-through enabled | The original Claude body can be sent to the OpenAI adaptor's `/v1/chat/completions` URL | Observed path; upstream result unverified | `relay/claude_handler.go`, `relay/channel/openai/adaptor.go` |
| E-04 | OpenAI Chat input selects a Claude channel with pass-through enabled | The original Chat body can be sent to `/v1/messages` | Observed path; upstream result unverified | `relay/compatible_handler.go`, `relay/channel/claude/adaptor.go` |
| E-05 | Claude system is a block array targeting OpenRouter with an Anthropic Claude model | System text and block `cache_control` are emitted as OpenAI media content | Observed | `relaykit/relayconvert/internal/claude_messages/to_oai_chat_req.go` |
| E-06 | The same system targets another OpenAI-compatible dialect | System blocks are flattened to a string and their `cache_control` is omitted | Observed; intent unknown | Same converter |
| E-07 | A Claude message text block has `cache_control` and targets any OpenAI-compatible channel | The converter writes it to OpenAI `MediaContent` without the system branch's dialect guard | Observed; compatibility unverified | Same converter, `relaykit/dto/openai_request.go` |
| E-08 | OpenAI/OpenRouter media content has `cache_control` and targets Claude | The OpenAI-to-Claude converter does not copy it | Observed; intent unknown | `relaykit/relayconvert/internal/oai_chat/to_claude_messages_req.go` |
| E-09 | Chat carries `prompt_cache_key` and `prompt_cache_retention` and targets Responses | The Chat-to-Responses output constructor does not copy either field | Observed; intent unknown | `relaykit/dto/openai_request.go`, `relaykit/relayconvert/internal/oai_chat/to_oai_responses_req.go` |
| E-10 | Responses carries `prompt_cache_key` and `prompt_cache_retention` and targets Chat | Both are copied to `GeneralOpenAIRequest` | Observed; partially tested | `relaykit/relayconvert/internal/oai_responses/to_oai_chat_req.go` and test |
| E-11 | Responses carries `prompt_cache_options` and targets Chat | The target Chat DTO has no corresponding field and the converter does not copy it | Observed; intent unknown | `relaykit/dto/openai_request.go`, `relaykit/relayconvert/internal/oai_responses/to_oai_chat_req.go` |
| E-12 | Responses cache fields target Claude or Gemini | Those converters do not read `prompt_cache_*` | Observed; equivalence unknown | `relaykit/relayconvert/internal/oai_responses/to_claude_messages_req.go`, `relaykit/relayconvert/internal/oai_responses/to_gemini_chat_req.go` |
| E-13 | Gemini carries `cachedContent` on a Gemini-native path | The DTO can carry the name and the native path can preserve it | Observed | `relaykit/dto/gemini.go`, `relay/gemini_handler.go` |
| E-14 | Gemini `cachedContent` crosses protocol formats | Request converters do not read it | Observed; equivalence unknown | `relaykit/relayconvert/internal/gemini_chat/to_oai_chat_req.go` and downstream registered routes |
| E-15 | A request retries across different channel dialects | `InitChannelMeta` clears cached converter options so the next conversion recomputes OpenRouter dialect state | Observed protection | `relay/common/relay_info.go`, `controller/relay.go` |
| E-16 | A request retries across heterogeneous formats | `RequestConversionChain` only removes adjacent duplicates and is not reset per attempt | Observed; log meaning ambiguous | `relay/common/relay_info.go`, `service/log_info_generate.go` |
| E-17 | Consume-log `other.request_conversion` is emitted | The field is a top-level `string[]` consumed by the frontend usage-log type and detail dialog | Observed compatibility surface; external consumers unknown | `service/log_info_generate.go`, `web/src/features/usage-logs/types.ts`, `web/src/features/usage-logs/components/dialogs/details-dialog.tsx` |

## Current test gaps

The request golden matrix exercises all registered format routes but its fixtures do not contain Claude `cache_control`, Responses `prompt_cache_options`, or Gemini `cachedContent`. Existing cache-heavy tests primarily cover response usage and billing. Request-side cache semantics are therefore not proven by the current matrix.

Unimplemented conformance coverage includes:

- Claude system, message, and top-level cache annotations across dialects;
- Chat/OpenRouter top-level and block cache annotations;
- Chat-to-Responses `prompt_cache_key` and `prompt_cache_retention`;
- Responses `prompt_cache_options`;
- Gemini `cachedContent` across formats;
- protocol-aware pass-through conversion before minimal mutation;
- OpenRouter versus ordinary OpenAI-compatible output;
- per-attempt bodies during heterogeneous retries;
- staged and final reasons for preserving, dropping, translating, or overriding a field.

## Provider primary-source findings

| Finding | Primary evidence | Contract consequence |
| --- | --- | --- |
| OpenAI Responses defines `prompt_cache_key`, `prompt_cache_options {mode, ttl}`, and deprecated `prompt_cache_retention`; `mode: "explicit"` is documented for supported models. | [OpenAI Responses create](https://platform.openai.com/docs/api-reference/responses/create) | The fixed Responses options fixture is a valid wire shape. Capability-gated Chat targets may preserve options only when their own schema declares support. |
| Anthropic Messages supports top-level `cache_control` for automatic caching; explicit block breakpoints use `type: "ephemeral"` and documented TTL values. | [Anthropic prompt caching](https://platform.claude.com/docs/en/build-with-claude/prompt-caching), [Messages API](https://platform.claude.com/docs/en/api/messages) | Native Claude paths preserve top-level and block controls. The DTO's top-level field reflects an official contract rather than only permissive parsing. |
| OpenRouter Chat accepts top-level and block-level `cache_control`; it also documents capability/model-constrained `prompt_cache_options.mode: "explicit"`. | [OpenRouter prompt caching](https://openrouter.ai/docs/guides/best-practices/prompt-caching), [Chat API](https://openrouter.ai/docs/api/api-reference/chat/create-a-chat-completion) | Valid Claude/Chat cache directives can translate at the OpenRouter wire boundary. Prompt-cache options require an explicit target capability; neither claim extends to every OpenAI-compatible endpoint. Provider cache realization remains outside mock scope. |
| Gemini explicit caching creates, reads, updates, and deletes `CachedContent` resources; `cachedContents/{id}` is a resource name tied to the model for which it was created. | [Gemini caching API](https://ai.google.dev/api/caching), [context caching guide](https://ai.google.dev/gemini-api/docs/caching) | A resource reference cannot be reproduced by copying an OpenAI key or Claude directive. Cross-protocol support requires stateful resource creation/resolution and is deferred. |
| Provider-specific caching controls have different scopes: automatic/grouping controls, explicit breakpoints/TTL, and references to pre-created cached-content resources. | The official OpenAI, Anthropic, OpenRouter, and Gemini sources above | A shared “cache” purpose is insufficient evidence for field equivalence. Stateful resource creation or resolution is deferred rather than disguised as field copying. |

## rosetta-ai primary-source findings

Inspected repository: [ZenMux/rosetta-ai](https://github.com/ZenMux/rosetta-ai) at commit [`860f5ebef847c16979a3ce58fe403ff63efb7c27`](https://github.com/ZenMux/rosetta-ai/tree/860f5ebef847c16979a3ce58fe403ff63efb7c27).

| Finding | Primary evidence | Applicability here |
| --- | --- | --- |
| It implements 12 explicit pairwise converters among Chat Completions, Responses, Messages, and Gemini. A converter owns forward request conversion and backward response/stream conversion for one route. | [README](https://github.com/ZenMux/rosetta-ai/blob/860f5ebef847c16979a3ce58fe403ff63efb7c27/README.md), [`src/index.ts`](https://github.com/ZenMux/rosetta-ai/blob/860f5ebef847c16979a3ce58fe403ff63efb7c27/src/index.ts) | Supports documenting and testing each conversion edge explicitly. It does not prove new-api should replace its registry or adopt TypeScript. |
| It publishes a field-by-field mapping reference and lists fields that are not converted for each edge. | [`docs/field-conversions.md`](https://github.com/ZenMux/rosetta-ai/blob/860f5ebef847c16979a3ce58fe403ff63efb7c27/docs/field-conversions.md) | Directly supports RFC 0001's field-disposition table instead of a single route-level quality label. |
| Chat Completions and Responses implement `prompt_cache_key` and `prompt_cache_retention` preservation in both request directions; the inspected direct unit assertions cover Responses-to-Chat. | [`src/chat-completions/responses.ts`](https://github.com/ZenMux/rosetta-ai/blob/860f5ebef847c16979a3ce58fe403ff63efb7c27/src/chat-completions/responses.ts), [`src/responses/chat-completions.ts`](https://github.com/ZenMux/rosetta-ai/blob/860f5ebef847c16979a3ce58fe403ff63efb7c27/src/responses/chat-completions.ts), [Responses-to-Chat test](https://github.com/ZenMux/rosetta-ai/blob/860f5ebef847c16979a3ce58fe403ff63efb7c27/src/responses/__tests__/chat-completions.test.ts) | A useful concrete contract for the same OpenAI-family fields. The missing opposite-direction assertion is itself a coverage caution, and this does not establish `prompt_cache_options` support. |
| Responses-to-Messages and Responses-to-Gemini explicitly document `prompt_cache_key` and `prompt_cache_retention` as not converted. | [`docs/field-conversions.md`](https://github.com/ZenMux/rosetta-ai/blob/860f5ebef847c16979a3ce58fe403ff63efb7c27/docs/field-conversions.md) | Confirms that explicit non-conversion is a viable documented outcome; it does not prove that outcome is correct for new-api. |
| Gemini `config.cachedContent` is explicitly not converted to Chat, Messages, or Responses. | Same field reference, sections 10-12 | Reinforces that Gemini cached-content resource names must not be assumed equivalent to OpenAI or Anthropic cache controls. |
| No `cache_control` or `prompt_cache_options` request handling exists in the inspected source. | Exact source search at the pinned commit; field reference's cross-protocol cache matrix | Do not cite rosetta-ai as an implementation reference for Anthropic cache breakpoints or Responses cache options. |
| Cached-token usage is mapped across response protocols even where request cache controls are not. | Field reference and Gemini converter sources | Supports keeping request cache policy separate from response usage normalization and billing. |
| The library is a converter package, not a transport gateway; it does not define new-api-style raw-body pass-through or retry policy. | Package API and converter sources | It offers no direct precedent for deciding cross-protocol pass-through legality or attempt isolation. |

## What to reuse and what not to reuse

Reuse as process guidance:

- an explicit field mapping/non-mapping table per conversion edge;
- direct assertions for fields that should survive;
- separate request, response, and streaming claims;
- provider cache-resource fields treated as protocol-specific unless equivalence is proven.

Do not copy as architecture:

- a TypeScript runtime or external gateway hop;
- the assumption that 12 direct implementations are the right internal shape for Go;
- any undocumented cache behavior;
- response cached-token mapping as evidence of request cache-control compatibility.

## Conclusions that remain unsupported

- That every missing cache mapping is a bug.
- That ordinary OpenAI-compatible providers accept or reject Anthropic-style cache annotations without their own provider evidence.
- That provider cache resource identifiers can be translated across vendors by copying strings.
- That stateful Gemini cache emulation is safe, cost-effective, or correctly scoped without a separate lifecycle design.
- That rosetta-ai's non-conversion choices alone determine new-api policy; they are supporting evidence, not governance.
pi