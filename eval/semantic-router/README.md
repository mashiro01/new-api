# Semantic Router data-plane evaluation

This harness sends real OpenAI Chat requests through Envoy and vLLM Semantic
Router. It records the model VSR actually selected from the `x-vsr-*` response
headers, RouterDC decision latency separately from end-to-end/provider latency,
HTTP failures, evidence-backed label
match, and per-class/tag/model distributions. It does not call the obsolete classification
control API and new-api does not preselect a semantic model.

The model names in the datasets are stable Auto candidate IDs. Provider model
IDs and channel IDs remain internal. The checked-in four-model pool is only the
current test pool; the evaluator accepts any candidate IDs present in a dataset.

## Start the data plane

Set an internal service token that can call the four concrete models without
charging the outer customer request, then start new-api, VSR, and Envoy:

```bash
export NEW_API_VSR_INTERNAL_KEY='replace-with-internal-service-token'
rtk docker compose -f docker-compose.dev.yml --profile semantic-router up -d
```

The API under test is Envoy on `http://127.0.0.1:18899`. Port `18080` is VSR's
control API and is intentionally not used by this evaluator.

## Run routing quality evaluation

If the outer Envoy endpoint requires a bearer token, place it in the named
environment variable. Secrets are read from the environment and never passed
as command-line arguments:

```bash
export SEMANTIC_ROUTER_EVAL_API_KEY='replace-if-required'
rtk go run ./cmd/semantic-router-eval \
  -url http://127.0.0.1:18899 \
  -model coding-auto \
  -dataset eval/semantic-router/coding-agent.jsonl \
  -concurrency 1 \
  -out /tmp/semantic-router-coding-agent-results.jsonl
```

For a low-cost live probe, add `-limit 1`. A formal routing run must omit the
limit and use a provider pool that has already passed output-limit conformance.
The default `-concurrency 1` keeps baseline runs serial. Increase it only for a
controlled load run; requests are bounded by that worker count and result JSONL
always remains in dataset order. The summary records the configured concurrency
and reports routing and end-to-end p50, p95, and p99 latency.

For routing-only calibration, start `rtk go run ./cmd/semantic-router-fixture` and
point an isolated highest-priority OpenAI channel for all candidate provider
model IDs at `http://127.0.0.1:18056`. This keeps Envoy, VSR, new-api, candidate
mapping, and response headers in the path while replacing paid generation with
an exact one-token response. Use the routing header for RouterDC timing; never
use the fixture for answer quality, real-provider latency, protocol conversion,
billing, or provider prompt-cache conclusions.

Fixture-backed runs must add `-require-fixture-only`. In this mode every
successful response must attest `X-Fixture-Only: true`; a missing or different
value is recorded as `invalid_response`. Each result records `fixture_only`, so
fixture evidence cannot be silently mixed with provider traffic:

```bash
rtk go run ./cmd/semantic-router-eval \
  -url http://127.0.0.1:18899 \
  -model coding-auto \
  -dataset eval/semantic-router/coding-agent.jsonl \
  -concurrency 4 \
  -require-fixture-only \
  -out /tmp/semantic-router-fixture-results.jsonl
```

Each case requests only one output token. The harness therefore measures real
route selection and data-plane availability without pretending to measure full
answer quality. Full coding/Agent quality, cache behavior, context limits, and
load behavior belong in the EvalScope matrix layered on top of this gate.

## Embedding cold/warm stability

`gpu-embedding-stability.manifest.example.json` is the reproducible run plan for
the embedding path. It does not name a particular serving implementation: record
the real backend, profile, runtime/version, device, immutable model and tokenizer
revisions, layer count, dtype, pooling, normalization, dimensions, input boundary,
truncation policy, batch bounds, and queue capacity in an environment file.
`metal-environment.example.json` is the local
Apple Metal entry point. Copy it outside the repository, replace every
`replace-with-*` value with observed identity, and retain that file with the
private result artifacts. Do not compare or aggregate measurements with a
different identity tuple; an embedding model or revision change is not an
equivalent rerun.

The evaluator records this identity, dataset SHA-256, p50/p95/p99 latency,
throughput, HTTP status, and a failure class for every phase. It treats 429 as
`overload`, deadline expiration as `timeout`, transport failure separately, and
retains other HTTP and response-contract errors. The evaluator only observes the
data plane: clearing caches and restarting a process remain explicit operator
actions so the artifact does not falsely claim a cold state.

Run each entry in the manifest as its own process and use the same non-secret
experiment ID. For the Metal environment example, a cold run is:

```bash
rtk go run ./cmd/semantic-router-eval \
  -url http://127.0.0.1:18082 \
  -model coding-auto \
  -dataset eval/semantic-router/coding-agent-holdout.jsonl \
  -phase cold \
  -experiment-id metal-stability-001 \
  -environment-file /private/tmp/metal-environment.json \
  -require-fixture-only \
  -out /private/tmp/metal-cold-results.jsonl \
  -summary-out /private/tmp/metal-cold-summary.json
```

Before `cold`, clear both router L1 and L2 and use fresh deterministic request
markers. Before `process-cold-l2-warm`, restart only the router process while
preserving L2, then use the exact cold dataset. `warm` is that dataset's
immediate exact replay. `partial-hit` uses the complete cumulative turn ladder;
compare each fixed-prefix step separately. `concurrency-burst` and `overload`
use the same-key burst dataset but differ in the declared acceptance objective.
For the timeout arm set `-timeout` to the manifest value and retain timed-out
rows; never discard them before calculating failure counts.

Every case declares a `task_class` and routing `objective`. Cases are unscored by
default: a public task description or a reviewer's intuition does not establish
which candidate would execute it best. `expected_models` may be added only after
an execution evaluation establishes an acceptable set, and then `label_basis`
must identify that evidence. Match-rate denominators include only accepted,
evidence-labeled cases; unscored seed cases remain useful for availability,
latency, selection-distribution, and collapse analysis.

The dataset may provide either a `text` shorthand or the complete OpenAI
`messages` array. Use `conversation-view.jsonl` to verify that the deployed
full-conversation RouterDC patch sees decisive context from earlier turns when
the final user message is only an Agent continuation. This checks the routing
view and selection distribution, not answer quality.

## Routing-only Agent performance matrix

Two generated, checked-in datasets provide deterministic RouterDC workloads
without declaring which candidate should win:

- `agent-turn-ladder.jsonl` contains one cumulative four-turn billing trace and
  one cumulative eight-turn cache-debugging trace. Each row is the complete
  active conversation at that turn. The traces include explicit tool-call and
  tool-result text, a deterministic test failure and recovery sequence, and weak
  continuation requests such as `Continue.`, `Proceed.`, and `Retry.`.
- `agent-context-ladder.jsonl` contains 2/8/24/32/96KiB deterministic repository
  evidence followed by a tool result, error-recovery request, and weak
  continuation. The bucket size is the exact byte length of the large user
  content, not tokenizer tokens or final JSON request bytes.

The tool events are semantic transcript content, not native Chat tool-call
objects. They measure whether the routing view accounts for tool activity and
results; protocol-level tool conformance belongs in the client and EvalScope
matrices. Every row is below the evaluator's 1MiB scanner limit. Regenerate both
files deterministically from the repository root with:

```bash
rtk go run ./eval/semantic-router/generate-traces
```

Run the turn and context ladders separately so their distributions and latency
percentiles are not mixed:

```bash
rtk go run ./cmd/semantic-router-eval \
  -url http://127.0.0.1:18899 \
  -model coding-auto \
  -dataset eval/semantic-router/agent-turn-ladder.jsonl \
  -out /tmp/semantic-router-agent-turn-ladder-results.jsonl

rtk go run ./cmd/semantic-router-eval \
  -url http://127.0.0.1:18899 \
  -model coding-auto \
  -dataset eval/semantic-router/agent-context-ladder.jsonl \
  -out /tmp/semantic-router-agent-context-ladder-results.jsonl
```

To isolate the effect of routing on current task state instead of cumulative
history, repeat the turn-ladder run with `-view-mode current-task-v1`. This
deterministic evaluation projection keeps the first system constraint, initial
user objective, latest textual `TOOL_RESULT`, and current step, with duplicate
roles removed by source position. It serializes those parts into one versioned
user message so RouterDC receives the complete projected task as its high-weight
query; leaving them as separate messages would incorrectly give the final
`Continue.`-style step all query weight. The default `complete` mode remains the
comparison arm. Results attest the selected `view_mode`, source/projected message
counts, and source/projected content bytes.

`current-task-v1` bounds the number of messages, not their byte or token length.
Do not use it as evidence for long-context compression; the 2-96KiB context
ladder requires a separately versioned extractive-compression arm. Neither arm
establishes answer quality until its states are executed and verifier-graded.

The fixture-only stack also exposes `coding-auto-compressed-v1`. Use it only with
`current-task-v1`; it applies the official VSR `promptcompression` implementation
from commit `93c15dd2ffe5603510fde2d3450c89a979653bc9`, profile `multi_turn`, and a
512 estimated-token budget before RouterDC embedding. It has a distinct recipe,
view revision, and embedding-cache revision. Inputs that remain over the estimate
budget fail closed. This arm is not production-ready until the exact mmBERT
tokenizer validates the final budget and frozen execution EvalScope shows no
critical quality regression.

```bash
rtk go run ./cmd/semantic-router-eval \
  -url http://127.0.0.1:18999 \
  -model coding-auto-compressed-v1 \
  -dataset eval/semantic-router/agent-context-ladder.jsonl \
  -view-mode current-task-v1 \
  -require-fixture-only \
  -out /private/tmp/semantic-router-context-compressed-v1.jsonl
```

For the turn ladder, report every row's routing latency and the cumulative sum
for the `four-turn-billing-*` and `eight-turn-cache-*` groups. For the context
ladder, report each size independently. Run a fresh-marker or memo-cold pass and
an exact replay pass separately; a warm replay is not a substitute for the
append-only turn ladder. Do not treat candidate distribution or winner changes
as quality evidence until the same states have been executed and graded by the
professional evaluation layer.

Use `-view-mode canonical-current-task-v1` for the production RouterDC input
path. The evaluator parses the original OpenAI messages with the same canonical
module as the gateway, derives `RoutingViews` and `CurrentTaskView`, and sends
both the high-weight query and `_auto_routing_views` envelope. This mode exercises
typed stable-unit embedding, hierarchical exact-token pooling, and unit cache
identity; `current-task-v1` remains the legacy flattened comparison arm.

An accepted result requires:

- a successful upstream HTTP response;
- completion usage no greater than the evaluator's one-token route probe;
- non-empty selected-model, decision, and algorithm VSR headers;
- a valid non-negative `x-vsr-routing-latency-ms` header;
- when `-require-fixture-only` is set, `X-Fixture-Only: true`;
- for evidence-labeled cases only, a selected candidate in the measured
  acceptable set (mismatches remain accepted transport decisions but fail the
  labeled routing-quality check).

Confidence is recorded when VSR emits it, but it is not used as a rejection
threshold: RouterDC's catch-all decision confidence is not a calibrated model
quality probability.

## Gates before commercial use

- 100% valid VSR decision headers and zero unknown candidates;
- at least 99.9% successful data-plane requests excluding client cancellation;
- no single-model collapse across task classes unless execution evidence shows
  that model is actually dominant;
- routing regret and acceptable-set rate measured from a frozen execution-eval
  holdout, not manually guessed model labels;
- routing p95 and p99 measured independently from provider generation latency;
- every configured candidate passes the full virtual contract for context,
  protocols, tools, streaming, cache, thinking, and effort;
- EvalScope cold/warm/cache-switch, long-context, tool-loop, protocol matrix,
  concurrency, disconnect, and upstream-failure suites all pass.

`coding-agent.jsonl` and `coding-agent-holdout.jsonl` are public-task seeds,
not answer-quality ground truth. The old 75% expected-set result was based on
subjective, broad, and internally inconsistent labels and is invalidated. Freeze
a scored holdout and config hash only after each candidate has executed the same
tasks under the same protocol, effort, context, and grading rules.
