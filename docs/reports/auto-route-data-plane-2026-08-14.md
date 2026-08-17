# Auto route data-plane report — 2026-08-14

## Outcome

Auto now delegates semantic model selection to the vLLM Semantic Router data
plane. new-api no longer hardcodes Sonnet or calls the obsolete classification
control API. A successful response is accepted only when VSR reports a selected
candidate that belongs to the configured virtual-model pool.

Current status: the first real-provider Agent matrix passes end to end, but the
task set is still far too small for commercial production. Routing regret,
Auto-path latency, long-context behavior, cross-model failure recovery, and
sustained-load gates remain open.

## Verified behavior

- VSR RouterDC selected different models for different coding requests:
  `opus48`, `sonnet5`, and `deepseekv4-flash` were observed in isolated probes.
- Response headers exposed the selected recipe, decision, algorithm, confidence,
  and stable candidate ID without exposing provider model IDs to API clients.
- Missing, unknown, or unapproved VSR selections become
  `503 auto_router_unavailable`; there is no static emergency model.
- The 128 MiB streamed request path works through Envoy ExtProc without the
  buffered 4 MiB gRPC-message ceiling.
- Client-explicit and virtual-default thinking/effort controls cross VSR through
  internal transport headers and are restored by the inner new-api request.
  VSR cannot overwrite them.
- Every candidate must satisfy every advertised virtual-model request shape.
  `minimum_ready_candidates` remains an availability threshold, not a way to
  admit weaker candidates into the semantic pool.
- The routing evaluator now exercises `/v1/chat/completions` through the real
  Envoy/VSR data plane and reads the actual `x-vsr-*` selection headers.
- The evaluator accepts complete multi-turn conversations, and the checked-in
  continuation suite exposes whether VSR ignores decisive earlier Agent turns.
- A pinned VSR patch now converts the immutable canonical request body into an
  ordered semantic view. It includes every role, tool call/result, thinking,
  effort, cache, and protocol value without JSON punctuation, embeds long input
  in deterministic UTF-8-safe chunks, and pools every chunk instead of
  truncating the overall view.
- VSR's Responses API service is enabled with an in-memory state store. Live
  probes through Envoy pass both `/v1/responses` and Anthropic `/v1/messages`,
  including protocol translation and semantic-selection headers. Public model
  identity rewriting remains the outer new-api Auto channel's responsibility;
  direct Envoy is an internal evaluation path.
- The custom VSR image is reproducible from the checked-in Dockerfile: it pins
  the upstream commit and nightly runtime ABI, verifies the patch, runs focused
  selection/ExtProc tests, and replaces only the Go router binary.
- The pinned Responses patch preserves OpenAI function-tool shorthand, full
  `function_call` / `function_call_output` turns, explicit
  `parallel_tool_calls`, and provider cache/billing usage extensions. Before
  this patch VSR silently dropped tools on the first turn, forgot tool history
  on later turns, and discarded cache accounting while returning HTTP 200.
- A pinned EvalScope 1.7.1 runner now covers executable coding quality,
  concurrency, 240k long context, multi-turn load, and shared-prefix cache
  comparisons without exposing its evaluation token in process arguments or
  result configuration.
- Root Go suite: 1536 passing tests in 93 packages.
- relaykit independent test/build checks pass with `GOWORK=off`.

### Live provider probe

The latest pinned VSR image and current config were started against an isolated
local new-api database. RouterDC selected `opus48` in 58-92ms and the full
Envoy → VSR → new-api → Claude subscription path returned a real 200 response
with the expected selection headers.

The Claude upstream is not contract-safe yet. Wire capture proves VSR/new-api sent
Anthropic `max_tokens: 1`, but the subscription endpoint reported 6672
completion tokens; another request with `max_tokens: 32` reported 455. The
routing evaluator now classifies such a 200 response as
`output_limit_violation`.

DeepSeek has been switched to the official `https://api.deepseek.com` source.
The source advertises `deepseek-v4-flash` and `deepseek-v4-pro`; direct Responses
and Chat Completions probes both returned 200. The official
[model documentation](https://api-docs.deepseek.com/quick_start/pricing/) advertises
a 1M context window, so the Flash candidate now safely participates in the virtual
model's conservative 256k contract.

Routing calibration also remains open. The previously reported 15/20 (75%)
expected-set result is invalid: those broad model sets were manually guessed,
internally inconsistent, and not established by candidate execution. The
audited 20-case route probe accepted 20/20 requests with p50 204 ms and p95
292 ms. Its class distribution was more informative: quick edits selected
`deepseekv4-flash` 4/5 and `sonnet5` 1/5; formal reasoning selected `opus46`
2/2; complex Agent work selected `opus48` 7/7; general coding split across
three candidates. A separate 30-case public-task seed accepted 30/30, but chose
`opus48` for 3/5 nominal quick edits and 11/13 complex tasks. These are routing
behavior observations, not answer-quality scores. RouterDC's similarities still
cluster around 0.999, so candidate execution and regret measurement are required
before the selection can be called good. The dataset audit and corrected scoring
contract are documented separately.

The complete request is now normalized into an ordered semantic view before
embedding. It preserves every JSON value—including roles, tool schemas,
thinking/effort, and cache controls—but removes punctuation that was polluting
the embedding. The identical-`Continue` paired regression now separates
correctly: the localized rename routes to `deepseekv4-flash`, while the billing
audit routes to `opus48`. Availability remains 20/20 on the calibration seed and
30/30 on the public-task seed; calibration p50/p95 improved to 196/285 ms. The
single-turn public seed is unchanged, as expected, and still shows 3/5 nominal
quick edits selecting `opus48`; execution evidence is required to decide whether
those are wasteful or justified by task details.

### First executable Agent matrix

The VSR v4 image
`new-api-vsr-semantic-view:responses-tools-v4@sha256:aa19f93e...` completed the
10-run matrix: two deterministic Go tasks across four fixed arms and Semantic
Auto. All 10 runs passed the executable verifier. This is a plumbing and basic
Agent-loop result, not a statistically useful quality score.

Semantic Auto made genuine per-turn decisions. The localized add fix used
`deepseekv4-flash` for all four turns. The general implementation used `opus48`
for repository inspection and then switched to `deepseekv4-flash` for the code
write and test. The virtual response model remained `coding-auto-eval` while the
redacted evaluator recorded VSR candidate IDs separately.

The first matrix also caught a real dataset defect: the empty-slice preservation
assertion compared a non-nil empty slice with a nil clone and therefore failed
every correct implementation. After correcting the invariant, all fixed arms
and Auto passed. This confirms that verifier fixtures must themselves be
validated before their failures are treated as model-quality evidence.

Cache accounting now survives the Responses translation boundary. The two Auto
runs reported 4,699 cache-read tokens in total. The run was already warm and
reported no cache-write tokens, so cold-prefix creation and cross-model cache
economics still need a dedicated controlled experiment.

Efficiency is not yet acceptable. Auto took 18.1s for the quick edit and 21.9s
for the general task. The same fixed DeepSeek arm took 5.1s and 7.6s; fixed
Claude arms ranged from 11.3s to 19.8s. Semantic selection is working, but the
nested new-api → Envoy/VSR → new-api path currently costs far more than the
embedding decision alone should. The next performance work must split routing,
protocol conversion, upstream time, and repeated-prefix processing per turn.

### Phase-attributed latency

The reproducible VSR v10 image
`new-api-vsr-semantic-view:prefix-cache-v10@sha256:775d02e1...` now emits three
measured data-plane timings: routing decision latency, Responses request
translation latency, and ingress-to-upstream-response-headers latency. The quality
harness records those values and derives upstream and post-upstream residuals per
turn without storing request or response content.

The new measurement changes the diagnosis. Both Auto cases passed. For the
four-turn quick edit, 13.901s elapsed before response headers: 8.693s was semantic
routing, about 5.072s was inferred upstream execution, request translation was
2ms, and only 136ms remained after upstream headers. For general coding, the
corresponding totals were 18.794s, 9.025s, 9.664s, 1ms, and 105ms. Request and
response protocol translation are therefore not material bottlenecks in these
runs.

Router latency grows with the complete Agent trajectory. Quick-edit turns rose
from 0.732s to 3.756s; general-coding rose from 0.708s to 4.046s. The current
complete semantic view preserves correctness but repeatedly embeds an expanding
prefix. Incremental chunk-embedding reuse is now the first performance target.

V10 adds a bounded SHA-256-keyed embedding cache for unchanged 24KiB semantic
chunks. It preserves the existing complete-view chunking and therefore does not
change selection semantics; it targets repeated prefixes in long Agent contexts.
A 2KiB experiment reduced the fourth-turn routing time in one run from roughly
4.0s to 1.4s, but it also changed the pooled embedding and selected Opus instead
of DeepSeek on the write/test turns. That experiment was rejected and reverted:
latency work cannot silently redefine routing behavior. Short-context speedups
now require a selector/embedding design that exposes reusable stable units, not
an arbitrary smaller chunk size.

The full v6 matrix passed 9/10. Both Auto cases passed; fixed Opus 4.6 timed out
at 45s on the last quick-edit turn. A preceding v4 matrix passed 10/10, so this is
provider-variance evidence, not a routing regression conclusion.

### Official DeepSeek and cross-model reasoning history

The reproducible VSR v13 image
`new-api-vsr-semantic-view:prefix-cache-v13@sha256:189686ed...` fixes two strict
cross-model protocol failures exposed by the official DeepSeek API. Consecutive
Responses `function_call` items are now translated into one Chat assistant message
with parallel `tool_calls`, followed by all matching tool messages. VSR also maps
provider `reasoning_content` to a standard Responses reasoning item and restores it
when translating later turns back to Chat.

DeepSeek thinking defaults to enabled and requires reasoning replay after tool
calls. A Claude-generated tool turn cannot manufacture DeepSeek reasoning content,
so the candidate configuration now explicitly emits DeepSeek's official
`thinking.type=disabled` control when RouterDC selects it in the current non-thinking
recipe. The explicit dialect is model configuration, not a hardcoded model name,
so future pools can enable thinking/effort deliberately when their conversation
history satisfies the provider contract.

After the fix, the general-coding Auto/DeepSeek comparison passed 6/6 across three
repetitions. The final 10-case matrix passed 9/10: both Auto cases passed; the only
failure was a fixed Opus 4.6 turn timeout. Auto selected DeepSeek for every quick-edit
turn, and selected Opus 4.8 for inspection then DeepSeek for write/test on the
general task. Request translation totaled 7ms on general-coding; RouterDC still
cost about 9.2s, so routing computation remains the dominant controllable overhead.

## Important findings

### Explicit thinking and effort

The pinned VSR build removes top-level `reasoning_effort` while rewriting the
OpenAI request and can replace it with recipe defaults when reasoning is enabled.
Leaving reasoning configuration empty still removes the field. new-api therefore
owns these controls end to end and transports the resolved values in reserved
headers across VSR. Ordinary non-Auto requests delete these headers before
calling an upstream provider.

### Full semantic view and remaining selection gap

The stock VSR request pipeline selected before parsed chat history was available,
so RouterDC embedded only the last user message. A paired test with identical
final `Continue.` turns proved the failure: both requests selected the same
model regardless of whether the earlier task was a billing audit or a rename.

The checked-in patch fixes that boundary by passing the complete canonical body
and aggregating all bounded embedding chunks. Selection-layer tests, an ExtProc
contract test, and the live data plane pass. The paired requests now produce
different similarity distributions, proving that earlier content reaches the
selector. They now choose different candidates (`deepseekv4-flash` for the
rename and `opus48` for the billing audit), but RouterDC similarities remain too
tightly clustered to claim calibrated model separation. The next routing
improvement must therefore use calibrated semantic
complexity/structure/conversation signals or a trained selector, not more
hand-written description tuning.

## Next gates

1. Add stable semantic-chunk identities and reuse cached embeddings for unchanged
   Agent prefixes, then benchmark beginning/middle/end 256k holdouts and parallel
   encoding. The semantic view must remain complete; only duplicate computation
   should disappear.
2. Freeze a new data-plane routing holdout and run the checked-in evaluator;
   the removed v0.3 classification baseline is not comparable.
3. Replace description-only RouterDC selection with calibrated VSR semantic
   signals plus execution-derived model profiles, then require holdout gains
   before accepting the change.
4. Expand the executable matrix beyond two synthetic tasks, freeze a holdout,
   and run EvalScope plus external-Agent clients against Auto and each fixed
   candidate. Record quality regret, cost, per-turn selections, protocol
   correctness, cache behavior, and concurrency gradients.
5. Define and test VSR-owned cross-model rerouting on pre-output failures without
   introducing a static gateway fallback or retrying after output begins.
6. Generate VSR provider/model-card/recipe configuration from the same candidate
   source used by new-api, then reject configuration-hash drift at readiness.
