# EvalScope virtual-model evaluation

This directory compares the public virtual model with the same four fixed-model
arms. Every arm receives the same public datasets and performance inputs through
the outer new-api endpoint. The measured path therefore includes authentication,
virtual-model contract handling, protocol conversion, provider execution,
streaming, usage, and cache behavior. The semantic arm additionally includes
semantic routing.

The suite pins EvalScope 1.8.0 on Python 3.12 and uses official datasets rather than locally
invented labels:

- HumanEval, MBPP, and LiveCodeBench for executable coding correctness;
- BFCL v4 for native function/tool-call and multi-turn protocol correctness;
- SWE-bench Verified Mini Agentic and TerminalBench 2.1 for full agent loops;
- EvalScope Perf for TTFT, TPOT, end-to-end latency, throughput, long context,
  multi-turn load, and a paired cache replay.

The forced-candidate virtual aliases are `coding-auto-eval-opus48`,
`coding-auto-eval-sonnet5`, `coding-auto-eval-opus46`, and
`coding-auto-eval-deepseekv4-flash`. Each is an ordinary one-candidate Auto
channel with the same virtual contract as `coding-auto-eval`, but without a
semantic router: its only candidate is selected deterministically. It is not a
physical provider alias. The current suite
deliberately contains these four candidates, but the runner accepts any future
pool with one semantic Auto and one or more forced-candidate arms.
Edit [suite.json](suite.json) to replace, add, or remove fixed candidates.

## Validate and inspect

These commands do not access the network and need no credentials:

```bash
eval/evalscope/run.sh validate
eval/evalscope/run.sh plan --profile smoke
eval/evalscope/run.sh plan --profile smoke --arm semantic-auto --benchmark bfcl_v4
python3 -m unittest eval/evalscope/test_runner.py
```

`plan` writes a mode-`0600` manifest under `/tmp/new-api-evalscope` and prints
the exact commands. It never includes an API key. Use `--output` to select a
different artifact root.

## Run

```bash
export AUTO_EVAL_FIXED_API_URL='https://new-api.example/v1/chat/completions'
export AUTO_EVAL_FIXED_API_KEY='dedicated-fixed-arm-evaluation-token'
export AUTO_EVAL_AUTO_API_URL='https://new-api.example/v1/chat/completions'
export AUTO_EVAL_AUTO_API_KEY='dedicated-virtual-model-evaluation-token'
export AUTO_EVAL_TOKENIZER_PATH='/models/pinned-evaluation-tokenizer'

eval/evalscope/run.sh run --profile smoke --suite eval/evalscope/suite.json \
  --public-model coding-auto-eval --allow-generation
eval/evalscope/run.sh run --profile formal --suite eval/evalscope/suite.json \
  --public-model coding-auto-eval --allow-generation
```

Live execution is intentionally gated twice. `run` also requires the explicit
`--allow-generation` switch, so credentials alone cannot start paid provider
calls:

```bash
eval/evalscope/run.sh run --profile smoke --suite eval/evalscope/suite.json \
  --public-model coding-auto-eval --allow-generation
```

## Pre-generation immutable holdout readiness gate

The dedicated `newapi-auto` verifier assets are
[newapi-auto-suite.json](newapi-auto-suite.json) and
[newapi-auto-holdout.json](newapi-auto-holdout.json). The suite reuses the
baseline's benchmark and fixed-arm structure, but its semantic public model is
exactly `newapi-auto`. The holdout has a new identity and explicitly prohibits
reuse of baseline reviews, routes, or scores. It remains `reserved_blocked`:
renaming the already calibrated HumanEval/MBPP artifacts would not create an
independent verifier holdout.

Prepare the offline execution manifest and auditable blocker report with:

```bash
rtk python3 eval/evalscope/prepare_newapi_auto.py \
  --profile smoke \
  --dataset-evidence /tmp/newapi-auto-all-dataset-evidence.json \
  --output /tmp/newapi-auto-verifier-v1
```

Exit code `3` means preparation succeeded but live readiness is blocked. The
generated manifest contains only planned commands with `.invalid` endpoints,
sets `generation_authorized=false`, and carries no credentials. Supplying ready
dataset evidence binds every scoring command and the manifest to its exact
content hash, and removes only the immutable-dataset blocker. The blocked
result conforms to [preparation.schema.json](preparation.schema.json) and names
the outstanding evidence without fabricating it: exact upstream dataset
revision/sample IDs, eligible profile certifications, and claimed-window
context-capacity evidence. Reviews and routes are generation outputs and are
checked only by the post-generation quality gate. Exit code `2`
means the checked-in identity or one of its frozen hashes is invalid.

Before a `newapi-auto` live verifier run, create a readiness manifest conforming
to [readiness.schema.json](readiness.schema.json). It freezes the suite,
planned execution manifest, exact dataset evidence, current candidate profile
evidence, context-capacity evidence, and production semantic-router config by
SHA-256. It intentionally contains no generated reviews or routes. Its data
classification must explicitly attest `immutable_verifier_holdout`,
`immutable=true`, and `used_for_calibration=false`; hashes listed as calibration
artifacts may not overlap any verifier input.

Dataset evidence conforms to
[dataset-evidence.schema.json](dataset-evidence.schema.json) and is generated
offline from a small JSON freeze specification:

```bash
rtk python3 eval/evalscope/freeze_dataset_evidence.py \
  --spec /path/to/dataset-freeze-spec.json \
  --dataset-root /path/to/frozen-evalscope-datasets \
  --output /path/to/dataset-evidence.json
```

Each dataset entry in the input specification names `benchmark_id`, `dataset`,
`config`, `split`, `source_path`, `sample_id_field`, `upstream_uri`, an exact
`upstream_revision`, and whether that revision is immutable. It may also name
explicit `verifier_sample_ids` and known `calibration_sample_ids`; omitting the
verifier list freezes every source row in source order. Setting
`exclude_calibration=true` freezes the remaining rows in source order. JSONL is supported with
no extra dependency. Reading EvalScope's local Arrow caches requires `pyarrow`.
The output freezes the source bytes, complete ordered sample IDs, verifier IDs,
and both ID-list hashes. Exit code `3` means the artifact was written but is
blocked because a revision is mutable or verifier IDs overlap calibration.
The readiness gate independently rechecks the source hash, hashes and order,
requires exact coverage of every executed scoring benchmark, and requires every
manifest command to use the generated local dataset and frozen profile limit.
The runner accepts that artifact through `--dataset-evidence`; a live
`newapi-auto` run cannot start without ready evidence. A local Arrow hash under an `@master` source is useful
content evidence but is not immutable upstream revision evidence.

Profile evidence uses `schema_version: 2` and binds the complete advertised
thinking/effort contract, defaults, frozen evaluation time, and exact fixed
candidate set. Its `profiles` matrix contains disabled thinking and every
advertised enabled-effort combination. Eligible candidate records carry positive
`profile_id`/`profile_revision`, SHA-256 `identity_hash`/`revision_hash`, output
capacity, and a valid `checked_at <= evaluation_time < expires_at` window.

Capacity evidence is a separate schema-versioned JSON artifact bound to the same
contract, evaluation time, and fixed candidate set. Ready records carry `capacity_identity_hash`,
`capacity_revision_hash`, positive `claimed_context_tokens` and
`verified_context_tokens`, `verification_level` (`lower_bound` or
`claimed_window`), and its own validity window. The readiness manifest's
`advertised_contract` explicitly names the target `public_model`, required
`context_window_tokens`, `max_output_tokens`, `minimum_ready_candidates`, thinking
modes, effort levels, and defaults. For every public thinking/effort profile, the
gate independently recomputes the intersection of fresh eligible profile
evidence, sufficient output capacity, and fresh full-window capacity evidence.
That exact intersection must match `ready_candidates` and contain at least the
configured minimum. A `claimed_window` measurement may exceed the claim slightly
because of tokenizer boundary overshoot, but may never be below it; lower-bound
evidence cannot authorize the public contract.

Trigger the existing root-managed channel test task until its certification
summary reports no deferred profiles, then export the current exact snapshot:

```bash
export AUTO_EVAL_ADMIN_TOKEN='root-access-token'
rtk python3 eval/evalscope/export_candidate_evidence.py \
  --api-url http://127.0.0.1:3002/api/channel/auto-evidence \
  --public-model newapi-auto \
  --output /tmp/newapi-auto-candidate-evidence
```

The API is root-only. The token is read from the environment and never placed in
the command line. Exit code `3` writes a diagnostic snapshot but means at least
one advertised profile lacks the minimum full-contract candidate intersection;
those partial files cannot pass the readiness gate.

Run the offline gate with no API credentials present:

```bash
env -u AUTO_EVAL_FIXED_API_KEY -u AUTO_EVAL_AUTO_API_KEY \
  rtk python3 eval/evalscope/readiness_gate.py \
  --gate-manifest /path/to/frozen-readiness.json \
  --out /path/to/readiness-result.json
```

The gate fails closed unless all declared hashes match, the immutable dataset is
bound to every planned scoring command, the candidate profile matrix and exact
fixed candidate set match the advertised contract, every profile has enough
fresh full-contract candidates, and the checked production config has
`operational_tie_break_margin` absent (default zero) or explicitly zero. A
successful result records `generation_invoked: false` and prints the subsequent
live command containing the frozen `--suite`, explicit `--public-model`, and
`--allow-generation`; the gate itself never opens a network connection or
invokes EvalScope. Readiness authorizes generation only. It is not a quality or
routing result.

Use `--limit 1` with scoring benchmarks for a live wiring probe before paying
for the complete smoke matrix. The override is recorded in the manifest command
and is rejected for performance/cache workloads.

Use dedicated low-quota evaluation tenants. Every arm calls new-api. The fixed
arms use evaluation-only, one-candidate Auto aliases; the semantic-auto arm uses
`coding-auto-eval`. They therefore share the same virtual contract, billing,
state, identity, and provider conversion. Only the semantic-auto arm traverses
VSR; each fixed arm uses deterministic planning to isolate one candidate's
outcome from router selection and latency. Calling Envoy or a physical provider alias directly is a
provider diagnostic, not a comparable virtual-model evaluation. Physical models
remain internal.
Keys are read only from the environment and injected after the EvalScope Python
process starts; they are not placed in process arguments or the manifest. HTTP
is accepted only for loopback endpoints. `uv` acquires Python 3.12 and each benchmark's isolated optional
dependencies when absent; this separation is required because BFCL and
TerminalBench extras conflict with each other in one environment. Docker is
required by executable and agent benchmarks. The agent
benchmarks are expensive even in the smoke profile, so filters are useful while
checking infrastructure.

The execution manifest records the suite hash, pinned EvalScope version, public aliases,
commands, output locations, run state, and cold/warm cache grouping. Raw outputs
are retained beneath each benchmark and arm. The runner also creates a
`results-<profile>.json` template conforming to
[result.schema.json](result.schema.json), which preserves correctness, tool
protocol, agent success, latency, token/cache usage, new-api pricing estimate,
and source artifact fields without inventing missing values. The estimate is
not a supplier invoice. The template is created only
when absent, so reruns never erase scores filled by a collector or reviewer.

Scoring runs set EvalScope 1.8.0's model attempt count to one and use
`--ignore-errors`. In this version the `retries` field counts total attempts,
so one means zero retries; zero would skip the HTTP call entirely. The OpenAI
client also receives `max_retries=0` to disable its separate SDK retry layer.
A failed gateway call is therefore retained as a failed
sample without aborting the remaining arm, and is never replaced by a hidden
harness retry. Retries and cross-candidate fallback performed inside new-api
remain part of the virtual model being measured.

BFCL's own OpenAI handler expects a base URL and appends
`/chat/completions`; the runner derives that base from the configured endpoint
only for BFCL. Other benchmarks continue to receive the complete endpoint. The
BFCL environment also pins its audio runtime because its scorer imports every
supported model handler during initialization. BFCL creates a separate OpenAI
client instead of using EvalScope's model arguments, so the secure launcher also
sets that client's `max_retries` to zero.

## Cache interpretation

`cache-cold` and `cache-warm` use the exact same seed, dataset offset, prompt
length, prefix, concurrency, and request count. Cold is the first pass and warm
is its immediate replay. This isolates a reusable-prefix benefit without using
EvalScope's answer cache. It does **not** claim that a commercial upstream cache
was physically flushed. Run the pair in a fresh evaluation tenant/cache namespace
when a strict cold start is required, and compare provider-reported cache-read and
cache-creation tokens as well as TTFT and the same new-api pricing estimate.

The separate `eval/semantic-router` harness remains responsible for routing-label
agreement, selected-model evidence, route distribution, and router-only latency.
EvalScope answers a different question: whether the complete virtual model is
correct, protocol-valid, efficient, and stable for coding and agent clients.

For live-run diagnosis, enable the gateway's optional Langfuse OTLP exporter with
`LANGFUSE_BASE_URL`, `LANGFUSE_PUBLIC_KEY`, and `LANGFUSE_SECRET_KEY`. Each completed
Auto request is recorded as one generation under the public virtual-model name,
with request ID, actual internal candidate, semantic decision, effort/thinking
advice, attempts, TTFT, router latency, and end-to-end latency. Langfuse export is
batched asynchronously and is not part of routing or request success.

## Post-generation quality and route gate

After the readiness-approved live command completes all arms for the same text
quality benchmark, export the reviewed samples and captured routes in their
original dataset order. The acceptable model set is derived from the fixed
candidates' measured scores; it is not written by hand. Candidate aliases in
`suite.json` explicitly map the public fixed-model arms to RouterDC's internal
evaluation names.

Because Auto routes over the complete canonical request, generation controls
such as `max_tokens`, `stream`, `temperature`, thinking, tools, and cache fields
are part of the semantic view. A second one-token request is therefore not the
same route observation as the EvalScope request. Capture the `routing_decision`
events emitted during an isolated EvalScope Auto run and join them by source
order instead. The log window must contain exactly one decision per exported
single-request sample; the exporter fails closed on a count mismatch.

```bash
rtk python3 eval/evalscope/export_route_dataset.py \
  --manifest /tmp/new-api-evalscope/manifest-smoke.json \
  --tolerance 0 \
  --out /tmp/evalscope-route-probe.jsonl

rtk proxy docker logs \
  --since 2026-08-15T19:29:57+08:00 \
  --until 2026-08-15T19:31:02+08:00 \
  new-api-vsr 2>&1 | \
rtk python3 eval/evalscope/export_vsr_routes.py \
  --dataset /tmp/evalscope-route-probe.jsonl \
  --out /tmp/evalscope-generation-routes.jsonl

rtk python3 eval/evalscope/quality_report.py \
  --manifest /tmp/new-api-evalscope/manifest-smoke.json \
  --routes /tmp/evalscope-generation-routes.jsonl \
  --tolerance 0 \
  --out /tmp/evalscope-route-quality.json
```

`quality_report.py` is the post-generation hard gate. It requires completed
review evidence for every scoring arm and a complete, zero-tolerance route join.
Missing arm scores, missing or failed routes, and unknown candidates produce a
non-zero exit after the diagnostic report is written. Only exit code `0`
completes the verifier flow.

The report contains acceptable-set hit rate, mean/p50/p95 routing regret,
Router latency mean/p50/p95/p99,
fixed-oracle gap, candidate distribution, and explicit counts for missing routes,
unknown candidates, failed routes, and incomplete candidate matrices. Route
inputs are compared across every arm before export, and generated answers are
removed. Non-text content and tool-call fields fail export instead of being
flattened or silently discarded. The separate `semantic-router-eval` one-token
probe remains useful for selection latency, repeatability, and output-limit
conformance, but it must not be joined to a differently shaped EvalScope request.
When a JSONL case includes `_auto_selection_facts`, that evaluator preserves the
case's `max_tokens`, derives the internal allowed-candidate set from CandidateID,
uses VSR selection-only transport, and validates the returned winner and complete
ranking without invoking generation. This is suitable for protocol checks and
offline policy replay, but synthetic facts or prompts still cannot replace the
original EvalScope request controls or an independent frozen verifier holdout.

For completed-example prompts such as EvalScope's standard MBPP 3-shot input,
build routing-only task-boundary arms without changing the canonical messages:

```bash
rtk python3 eval/evalscope/build_routing_view_ablation.py \
  --input /tmp/mbpp-route-dataset.jsonl \
  --out-dir /tmp/mbpp-routing-view-ablation
```

Each output keeps the original `messages` and adds independently hashed
`routing_messages` plus projection provenance. The semantic-router evaluator
accepts this override only with `canonical-current-task-v1`; complete and legacy
current-task modes fail closed. The outputs are active target only, active target
plus the latest completed example, and the unchanged full prompt. This is an
evaluation parser for standalone `[BEGIN]`/`[DONE]` blocks, not benchmark parsing
in the production canonical layer. A completed example is not a substitute for
typed execution evidence from the active task.

This route-probe join currently applies only to single-request text quality
benchmarks such as HumanEval, MBPP, and LiveCodeBench. BFCL and multi-turn Agent
tasks can make several routing decisions within one scored task. Their end-to-end
task score remains valid in EvalScope, but attributing that score to one selected
model would be false; they require per-turn route capture and sequence-level
analysis before routing regret is reported.
