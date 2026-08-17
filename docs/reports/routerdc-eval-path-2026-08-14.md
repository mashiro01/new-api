# RouterDC evaluation path audit — 2026-08-14

## Outcome

The default stack can run a deterministic **direct provider fixture**, but it is not fixture-only: the active Semantic Router data plane still forwards through a `new-api` database that can contain real-provider channels. An isolated baseline was completed after this audit by using a disposable `/private/tmp` database, temporarily enabling only the fixture abilities, and restoring them afterward. The repository still needs a committed fixture-only stack so that this safety property is automatic and reproducible.

Do not start the routing-quality campaign against the current stack. First add a separate fixture-only data plane in which every candidate model is preserved as a distinct model identity, while all of their backend references converge on the same deterministic fixture. This is the smallest trustworthy baseline for deciding whether RouterDC—not hard-coded application logic—is selecting models.

Current status:

| Question | Answer |
|---|---|
| Can the fixture answer deterministically? | Yes. A direct loopback probe returned the requested model, `ok`, and exact usage `1/1/2`. |
| Can the current semantic-router evaluator run? | Yes, mechanically and sequentially. Isolation must be provided by the stack. |
| Can it capture RouterDC's own latency? | Yes after the post-audit fix: `semantic-router-eval` now requires and records `x-vsr-routing-latency-ms`; `agent-quality-eval` already preserved it. |
| Can the current fixture test Agent quality? | No. It has only non-stream Chat Completions and never emits tool calls. |
| Can EvalScope provide the missing routing evidence? | No. Its current modes test generated-answer quality or serving performance and do not retain selected-model/router headers. |
| Is the deployed router a stable release? | No. The running image is a dated nightly. The current official stable release is `v0.3.0`. |

## Evidence collected safely

### Process and configuration snapshot

- Envoy was running on loopback port `18899`; the Semantic Router control plane was running on loopback port `18081`.
- The active router image was `ghcr.io/vllm-project/semantic-router/vllm-sr:nightly-20260813`, digest `sha256:fcdb2c63e9659befba129d2214a0a56fd66fbad411cb00ba6440c50349a77fa9`.
- The router reported ready, and its active/source/runtime configuration hashes matched the mounted `deploy/semantic-router/config.yaml`: `ec6a959136b3223315c1246e45bef865018829ab97d01e8f65fec0b6b0159474`.
- The direct fixture was already bound to `127.0.0.1:18056`.
- The shell did not contain `SEMANTIC_ROUTER_EVAL_API_KEY`, `NEW_API_QUALITY_TOKEN`, `AUTO_EVAL_API_KEY`, `AUTO_EVAL_TOKENIZER_PATH`, `NEW_API_VSR_INTERNAL_KEY`, or `HF_TOKEN`. No running-container secret values were inspected.
- The active database had four physical-model channels whose bases were live Claude/DeepSeek endpoints, plus the shadow and semantic auto channels. It had no fixture channel.

The `version: v0.3` field in `config.yaml` is the configuration schema identifier, not proof of the running binary version. Upstream's canonical example also begins with `version: v0.3`. The official release page identifies `v0.3.0` as latest, says production images should use the immutable version tag, and publishes `ghcr.io/vllm-project/semantic-router/vllm-sr:v0.3.0`. The deployed dated nightly is newer code but is not a stable release. Sources: [canonical configuration](https://github.com/vllm-project/semantic-router/blob/main/config/config.yaml), [official releases](https://github.com/vllm-project/semantic-router/releases/tag/v0.3.0).

There is also a provenance mismatch inside this repository: `eval/quality/manifest.example.json` names a custom `new-api-vsr-semantic-view:prefix-cache-v13` image digest, while the running container uses the upstream nightly above. `deploy/semantic-router/Dockerfile` describes a patched build from a pinned upstream commit, but that is not the image currently running. Any result manifest must record the image actually executed, not the intended Dockerfile input.

### Validation executed

The evaluator packages passed their tests:

```sh
rtk go test ./cmd/semantic-router-eval ./cmd/semantic-router-fixture ./cmd/agent-quality-eval
```

Result: 30 tests passed across the three packages.

All five EvalScope command constructions passed dry-run validation:

```sh
rtk bash eval/evalscope/run.sh quality --dry-run
rtk bash eval/evalscope/run.sh throughput --dry-run
rtk bash eval/evalscope/run.sh long-context --dry-run
rtk bash eval/evalscope/run.sh multi-turn --dry-run
rtk bash eval/evalscope/run.sh cache --dry-run
```

The fixture itself answered without touching any provider:

```sh
rtk curl --noproxy '*' -i -sS --max-time 5 \
  http://127.0.0.1:18056/v1/chat/completions \
  -H 'Content-Type: application/json' \
  --data '{"model":"fixture-candidate","messages":[{"role":"user","content":"ignored"}],"max_tokens":1}'
```

It echoed `fixture-candidate`, returned content `ok`, finish reason `stop`, and usage `prompt_tokens=1`, `completion_tokens=1`, `total_tokens=2`.

One minimal request was sent through `18899` before the database wiring defect was confirmed. It selected `deepseekv4-flash` with algorithm `router_dc` and returned:

- `x-vsr-routing-latency-ms: 174`
- `x-vsr-request-translation-latency-ms: 0`
- `x-vsr-upstream-response-headers-ms: 800`
- selected decision/recipe `coding-agent-auto`

The body and response headers showed real DeepSeek generation and token usage. This sample is **excluded from the fixture baseline**, and no further live routing probes were made.

## Harness audit

### `cmd/semantic-router-eval`

This is the correct small harness for a first routing-only baseline after isolation:

- sends OpenAI Chat Completions with `stream=false` and `max_tokens=1`;
- accepts either a single `text` or complete `messages` in JSONL;
- records the selected model, decision, algorithm, recipe, confidence, and end-to-end latency;
- preserves full conversation shape, which is important for Agent continuation requests.

Gaps that block a complete RouterDC report:

- routing-latency capture was missing at audit time and has since been added; controlled concurrency remains missing;
- it runs sequentially and has no controlled concurrency option;
- its JSONL scanner caps one record at 1 MiB, which is enough for current fixtures but not a serious 240k-token Agent context;
- it measures routing distribution, not answer quality.

The existing datasets are small enough for the current scanner: 55 total lines and about 22 KiB across `eval/semantic-router/*.jsonl`. They are suitable for a smoke baseline, not a statistically convincing quality claim.

### `cmd/semantic-router-fixture`

The fixture is deliberately safe and deterministic:

- binds only to loopback;
- implements only `POST /v1/chat/completions`;
- validates model and positive `max_tokens`;
- returns a fixed non-stream answer and exact token counts.

That makes it good for measuring RouterDC selection and router overhead. It cannot currently test streaming, Responses requests, tool calls, provider errors, delays, prompt-cache accounting, or variable context/output lengths. Extending those behaviors should happen only when the corresponding measurement is ready; it should not be confused with the first routing baseline.

### `cmd/agent-quality-eval`

This is the correct harness for later generated-answer/Agent-loop evaluation:

- copies a clean code fixture for every task/arm;
- drives a Responses-style tool loop;
- verifies the observable result with `go test ./...`;
- captures `X-Vsr-Routing-Latency-Ms`, request-translation latency, upstream-header latency, usage, and tool outcomes per turn.

Its current example manifest is not executable as a trustworthy experiment:

- semantic auto is named `coding-auto-eval`, but the active router entrypoint is `coding-auto`;
- fixed arms are public physical model names and currently resolve to live provider channels;
- the image digest is stale relative to the running router;
- the candidate config hash has no evident generator or verifier;
- two tasks with one repetition are only a smoke test;
- a 20k total-token cap does not exercise long Agent context;
- the “fixture” is a code workspace fixture, not an upstream-model response fixture.

The one-token provider fixture cannot substitute here: it never requests tools, so every Agent task would fail for fixture-design reasons rather than routing reasons.

### EvalScope

EvalScope is pinned to `1.7.1` and is useful later for model-answer and serving benchmarks:

- quality runs HumanEval/MBPP with streaming and a Docker sandbox;
- throughput covers concurrency `1/4/8/16`;
- long context uses a random single-turn 240k prompt;
- multi-turn uses random 4–12-turn conversations with only 1–4k prompt length;
- cache compares unrelated-prefix traffic with an 8k shared-prefix workload.

It is not the baseline tool for this defect because it does not capture VSR selected-model headers or routing latency. Its serving modes require streaming, while the current fixture returns non-stream JSON. Its `warmup-num 0.1` also does not produce a separately identified cold and warm distribution. The long-context workload is synthetic text, not an Agent transcript containing developer messages, assistant tool calls, tool results, and a weak final continuation such as “continue.”

### Compose wiring

The semantic-router compose profile:

- keeps Envoy and its control plane on loopback host ports;
- routes Envoy upstream to `new-api`;
- configures every candidate model backend to call `new-api:3000` with the internal service credential;
- has no fixture service or fixture-only override.

The current topology therefore cannot promise “all candidate requests went to the fixture.” Adding a high-priority fixture channel to the live database is unsafe because any selection or fallback mistake could still reach a real channel.

## Required isolated topology

Use a separate disposable stack, separate ports, and no shared live database:

```text
evaluation client
      |
      v
fixture Envoy  --->  fixture-only Semantic Router decision
      |
      v
deterministic provider fixture

candidate identities remain distinct:
  claude-opus-4.8  -----\
  claude-sonnet-5  ------+--> same fixture backend
  claude-opus-4.6  ------+
  deepseek-v4-flash -----/
```

The essential invariant is: **different model cards and model names, identical fixture backend**. If all candidates are collapsed into one model before RouterDC, the test no longer observes model selection.

Two safe arrangements are possible:

1. For the immediate routing-only baseline, point a separate Envoy upstream directly at the deterministic Chat Completions fixture. Keep the fixture loopback-only by sharing a network namespace with that Envoy, or package a dedicated fixture listener inside an isolated Docker network. Do not relax the existing fixture's loopback default in the main stack.
2. For a later full gateway-transport baseline, run a separate `new-api` instance with a disposable database containing only one fixture channel that advertises every physical candidate ID. Give the isolated router a short-lived internal credential and the evaluator a separate short-lived client credential. No real provider channel may exist in that database.

The first arrangement answers “did RouterDC select candidates and how much latency did routing add?” The second also checks model-name mapping, protocol translation, authentication, and gateway accounting. Neither arrangement measures candidate answer quality; that requires real candidates and the Agent evaluator under an explicit spend budget.

## Baseline matrix

After fixture-plane isolation and routing-latency capture are in place, run the same frozen dataset under these conditions:

| Condition | How to run | What it establishes |
|---|---|---|
| Cold process | Restart only the isolated Semantic Router; take the first request and first dataset pass separately | startup/model-loading and first-route penalty |
| Warm process | Keep the same process, run and discard one warm-up pass, then collect repeated passes | stable RouterDC distribution and latency |
| Concurrency | fixed worker counts `1, 4, 8, 16`, fixed request order/seed, bounded queue | router saturation, p50/p95/p99, errors, distribution drift |
| Conversation view | paired records with identical final user text but different earlier Agent history | whether RouterDC uses the whole conversation rather than only the last line |
| Long Agent context | frozen realistic developer/user/assistant/tool transcript, progressively lengthened | selection stability and routing overhead as context grows |

Cold and warm here mean RouterDC process/model state. They do **not** prove provider prompt-cache behavior. Prompt-cache testing needs a fixture/protocol that emits cache usage fields and a workload such as A → B → A with a controlled shared prefix.

Every collected record should contain at least:

- request/dataset ID and full condition labels;
- requested virtual model;
- selected model, decision, recipe, algorithm, and confidence;
- `x-vsr-routing-latency-ms`;
- request translation and upstream-header latency;
- total wall latency and HTTP status;
- router image reference plus immutable digest;
- active config hash;
- dataset content hash and evaluator commit;
- attempt/repetition/concurrency worker;
- an explicit `fixture_only=true` attestation generated by the isolated stack.

Report selection counts and rates per model, expected-label agreement where labels exist, pair-consistency for conversation-view records, error rate, and latency p50/p95/p99. Never infer “quality” from selection diversity alone.

## Stop conditions

Abort the run rather than silently falling back if any of these occurs:

- an upstream host is not the fixture;
- a response lacks selected-model or routing-algorithm headers;
- the algorithm is not `router_dc` for an in-scope record;
- the active config hash or image digest changes during the run;
- a candidate is absent from the configured model cards/backend map;
- a credential, provider trace, or non-fixture model identifier appears in a fixture response;
- HTTP errors exceed the predeclared threshold;
- the evaluator output cannot distinguish cold, warm, and concurrent samples.

## Secret handling

- Do not copy any key into a manifest, report, dataset, command history, image layer, or compose file.
- Use environment-variable names only in committed artifacts; inject values at execution time.
- Generate separate short-lived credentials for outer evaluation traffic and router-to-gateway traffic.
- Keep Envoy and fixture-plane ports on loopback. The current outer Envoy accepted an unauthenticated loopback request because the router injects its internal key downstream; this is only acceptable while the listener remains strictly local/internal.
- A provider credential was supplied through the conversation during setup. Treat it as exposed and rotate it before any commercial or shared deployment; this report intentionally does not reproduce it.
- Capture only key presence and a non-secret credential identifier/fingerprint in the experiment manifest, never the value.

## Implementation order

1. Add a fixture-only compose override/topology with no route to the live `new-api` database or public provider endpoints.
2. Make `semantic-router-eval` capture `x-vsr-routing-latency-ms` and the existing translation/upstream timing headers. Completed after this audit.
3. Repair the routing manifest: correct virtual model name, actual image digest, verified config hash, dataset hash, and explicit fixture-only assertion.
4. Run one direct fixture probe, then one RouterDC request for each candidate-selection class. Verify headers and upstream identity before the dataset run.
5. Run sequential cold and warm baselines over the frozen semantic-router datasets.
6. Add controlled concurrency to the routing evaluator and collect `1/4/8/16` runs.
7. Add realistic long Agent conversation records; remove or redesign the 1 MiB input ceiling before testing very large transcripts.
8. Only after routing mechanics are stable, run `agent-quality-eval` against real candidate models under an explicit token/cost cap. Use EvalScope as a separate model-quality/serving benchmark, not as evidence that RouterDC selected correctly.

This order preserves the project goal: Semantic Router makes the intelligent selection; `new-api` supplies the commercial virtual-model contract, protocol handling, authentication, billing, and transport reliability. No application-side hard-coded winner should be reintroduced to make the baseline pass.
