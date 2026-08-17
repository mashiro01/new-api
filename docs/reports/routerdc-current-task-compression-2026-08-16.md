# RouterDC current-task compression validation

Date: 2026-08-16

The fixture-only `coding-auto-compressed-v1` arm now carries compression config
through YAML, decision-scoped config, and `selection.RouterDCConfig`. It uses the
official pinned `promptcompression` package, the `multi_turn` profile, a 512-token
extraction target, an exact 1024-token/4KiB final gate, and a separate
embedding-cache revision. The exact counter uses the same pinned mmBERT
`tokenizer.json` as the encoder and validates its revision and SHA-256 at startup.
Canonical and upstream request content remain unchanged.

The cold and immediately repeated warm runs used
`agent-context-ladder.jsonl` at 2/8/24/32/96KiB with the evaluator's
`current-task-v1` projection. Both runs accepted 5/5 requests and preserved the
fixture-only attestation.

| Phase | Routing p50 | Routing p95 | Accepted | Selection |
| --- | ---: | ---: | ---: | --- |
| Original approximate-token cold | 8.849s | 9.570s | 5/5 | opus48 5/5 |
| Original approximate-token warm | 33ms | 43ms | 5/5 | opus48 5/5 |
| Exact-token deterministic cold | 5.013s | 5.786s | 5/5 | opus48 5/5 |
| Exact-token first replay | 43ms | 62ms | 5/5 | opus48 5/5 |
| Exact-token second replay | 33ms | 61ms | 5/5 | opus48 5/5 |

The same uncompressed current-task ladder previously reached 128.487s at 96KiB,
so compression bounds the long-input failure mode. The exact-token run also
fixed two correctness failures found during validation: iterative compression
now converges when approximate and exact token counts disagree, and equivalent
sentence scores use source position as a deterministic tie-break. Before the
tie-break fix, the 8KiB case produced a new embedding miss on the first replay;
after it, both replay passes were complete cache hits.

Across the final 15 requests, RouterDC recorded 10 cold misses, 20 L1 hits, five
embedding-provider batches, 10 embedding input items, and 27,843 embedding input
bytes. The provider counters did not increase during either replay. The five cold
provider batches consumed 24.234s; semantic-view construction consumed 452ms
across all 15 requests, while cache lookup, pooling, and candidate scoring stayed
below 5ms in aggregate. The remaining cold cost is therefore the 22-layer Candle
encoder, not compression. RouterDC does not yet export exact input-token or
compressed-byte counters; those observability fields remain open rather than
being inferred from byte metrics.

The next layer now consumes typed canonical task units instead of the flattened
protocol request. It embeds complete instructions, turns, tools, thinking intent,
and tool observations independently, excludes state revision and random call IDs,
and performs deterministic `segment -> unit -> view -> request` exact-token
weighted pooling. Cache identity binds tenant, canonical schema, compression,
tokenizer, backend, dimension, unit kind, and original canonical unit bytes. It
does not bind the whole-state revision or unit position, so appending a turn does
not invalidate completed units. It also does not cache view/request vectors or
the final winner.

The cache key uses original unit bytes plus the deterministic compression
revision. L1/L2 lookup therefore happens before TextRank; compression and
embedding run only on a miss, without storing compressed customer text. On the
canonical 2/8/24/32/96KiB ladder, cold routing p50/p95 fell to 2.962/3.156s.
The immediate replay reached 9/29ms. After recreating RouterDC while retaining
only embedding Redis, process-cold routing remained 11/29ms: 16 unique units hit
L2, 24 repeated unit references then hit L1, and provider input stayed at zero.

The original 5/5 Opus observation is not a five-class collapse: all five rows are
the same billing-settlement incident at different lengths and directly match the
Opus profile. A canonical paired probe with the same final `Continue.` now sends
the billing task to Opus and the rename task to DeepSeek. Across the 20-row seed,
the legacy exact-compressed distribution was Opus/DeepSeek/Opus46/Sonnet
11/7/2/0; typed stable units produced 7/10/3/0. Across the 30-row holdout it moved
from 18/7/3/2 to 15/10/3/2. This is better task separation, but it is routing
evidence rather than answer-quality evidence. The frozen EvalScope verifier
matrix remains the release gate and is evaluated below without making any new
provider calls.

The current stable-unit selector was replayed over the frozen fixed-candidate
EvalScope outcomes. HumanEval accepted 20/20 routes and selected an acceptable
candidate for all 20: DeepSeek 8 and Opus 4.6 12, with cold routing p50/p95 of
366/479ms. MBPP likewise accepted and matched 20/20, but selected Opus 4.6 for
all 20; cold p50/p95 was 2.069/2.369s and an exact warm replay was 1/1ms. The
quality gate is therefore green for this frozen sample, while the MBPP
distribution is still commercially inefficient and must not be described as a
finished quality/cost balance.

No Claude generation was performed for this replay. Candidate acceptability
came only from the already frozen fixed-arm verifier results. A cost regret
number is intentionally not manufactured: the current route plan has no
populated supplier price profile, and customer billing ratios are not supplier
cost. The next policy layer needs versioned per-candidate quality and supplier
cost evidence before a low-margin Pareto tie-break can be enabled.

Patch 0029 now exports each eligible candidate's calibrated score and raw cosine
score separately in the structured `routing_decision` event. The EvalScope join
retains the complete ranking, verifies that the selected candidate is first, and
records SHA-256 provenance for the suite, manifest, route log join, and every
review file. A clean fixed-commit Docker build passed with image digest
`sha256:c047e0585dcf92ac5c5a623392497a350967f93a6456cd9e161b510688f35fdc`.
The frozen manifest declares suite hash `95e4d703...`, while the current suite is
`1499b6f7...`; the report now exposes `matches_manifest=false`. Candidate IDs
used by this join were checked unchanged, but the missing original suite snapshot
remains a provenance limitation and must be retained with future frozen runs.

The raw top-two margin p50/p95 is 0.000262/0.000649 for HumanEval and
0.001214/0.001443 for the MBPP full prompt. These values are calibration
evidence, not a chosen cost threshold. No cost-aware selection is enabled.

Patch 0030 adds a versioned `_auto_selection_facts/v1` sideband beside, not
inside, `_auto_routing_views`. The final hard-eligible CandidateID set is the
only join key. Profile ID/revision, pricing version, and request-level supplier
cost are nullable; production currently emits null because no trustworthy
supplier estimator exists. VSR validates exact candidate-set equality, duplicate
IDs, schema fields, integer bounds, profile pairing, and pricing/cost consistency
before affinity or fast-response exits. Unknown cost therefore remains unknown
and cannot act as a free zero-cost candidate. RouterDC does not consume these
facts yet, so winner selection remains purely semantic.

Responses-to-Chat translation now preserves both canonical routing views and
selection facts. Runtime probes against the 0030 image returned 200 for matching
Chat and Responses envelopes and 503 for an incomplete candidate facts set. A
local fixed-source image passed the full VSR build/test gate with image ID
`sha256:4d550503bff989e679f42e47f4d4c16d1f27d0effd42b7dde4230f29a4d532c7`.
The repository Dockerfile now shallow-fetches the pinned VSR commit with bounded
retry; the remote clone validation was blocked by a GitHub HTTP/2 early EOF, so
the successful image was built from the already verified local fixed-commit tree.

Frozen verifier replay after 0030 remained unchanged: HumanEval 20/20 acceptable
set, zero regret, DeepSeek 8 / Opus 4.6 12, p50/p95 360/501ms; MBPP 20/20,
zero regret, Opus 4.6 20, p50/p95 2076/2466ms. No provider generation was called.

Patch 0031 raises the facts transport to v2 and adds nullable
`observed_p95_tpot_micros`. New-api emits a value only from durable,
untruncated evidence with at least 20 short and 100 long TPOT samples, positive
short/long p95 values, and no percentile overflow. VSR rejects zero, negative,
overflowing, missing, and extra facts fields. Within a configured close-score
margin, it activates only dimensions complete for the whole shortlist and only
compares supplier costs with the same pricing revision. The semantic winner can
change only when another candidate Pareto-dominates it. Production and fixture
configuration keep the margin at zero, so only exact semantic-score ties can be
eligible until a holdout calibration chooses a nonzero value.

At the 0031 boundary, the runtime key and durable ledger query included profile
revision and revision-isolation tests passed, but normal Auto candidates still
supplied profile ID/revision as `0/0` and did not populate pricing or cost.
Durable runtime collection was also disabled by default, so operational
dimensions remained inactive unless explicit qualified facts were supplied.
Patch 0032 below changes only the pricing/cost part of that status.

The 0031 fixture image `sha256:b84a09b8fbe8139050591a00404df95d22b7b14d5a76361313f845e458988497`
replayed the same frozen outputs without any provider generation. All 40 rows
were fixture-attested and accepted. HumanEval remained acceptable-set 20/20,
zero regret, DeepSeek 8 / Opus 4.6 12, with routing p50/p95 373/504ms. MBPP
remained 20/20, zero regret, Opus 4.6 20, with routing p50/p95 2113/2516ms.
These timings are fresh environment measurements, not deterministic policy
outputs. The known provenance gap remains: current suite SHA `1499b6f7...`
does not match manifest-declared `95e4d703...`, and the original suite snapshot
was not retained.

Patch 0032 connects request-level base-price estimates to normal Auto candidates
without adding another pricing store. It reuses tiered billing expressions,
fixed `ModelPrice`, and `ModelRatio + CompletionRatio`; request-aware expressions
receive the captured raw body and headers. The estimate is integer micro-USD,
uses the existing 8192-token missing-output policy and conservative ceiling, and
keeps unknown, invalid, non-finite, negative, or greater-than-1e12 results null.
One quote-set pricing version binds every candidate definition plus the unit,
full-input/cache-miss assumption, output fallback, rounding rule, and bound.
Group/user ratios, subscriptions, discounts, quota conversion, free-model policy,
and other customer billing multipliers are deliberately excluded. This is a
configured base-price estimate, not a reconciled supplier invoice.

The production selection request now carries those facts end to end while still
exposing only CandidateID, nullable profile, pricing version, cost, and qualified
TPOT; controller coverage confirms that physical model names and channel keys are
absent. Production operational margin remains zero, so this change supplies the
evidence plane but does not yet enable a nonzero close-score cost tradeoff. The
frozen EvalScope verifier matrix was replayed without provider generation:
HumanEval remained 20/20 acceptable with zero regret and DeepSeek 8 / Opus 4.6
12; MBPP remained 20/20 with zero regret and Opus 4.6 20. The 0032 report hashes
are `716737353a7690b058b6f4a7678a12365c4dc04df3e41bf3659de6170f211cac`
and `aa726877809653c616c06d9cbbc72f0050da5ca988877e1e12777c22657e6852`,
identical to the corresponding 0031 quality reports. The existing suite
provenance mismatch remains unchanged.

All four configured candidates now have default base-price coverage: Opus 4.8
and Opus 4.6 estimate $5/M input plus $25/M output, Sonnet 5 estimates $2/M
plus $10/M, and DeepSeek V4 Flash estimates $0.14/M cache-miss input plus
$0.28/M output. A protocol-only JSONL probe carried `max_tokens=2048`, the four
candidate facts, and one common pricing version through the evaluator's real
selection-only controls. VSR accepted the request and returned Opus 4.6, the
canonical semantic winner, with margin zero; no provider generation ran. The
dataset SHA is `940a526e671f7e36635e44fd1e8eb70729db669466e38cf61bf8a187fa31df`.

The operational selector also received a correctness fix: the final replacement
must itself directly Pareto-dominate the semantic winner. A candidate that only
belongs to the wider frontier can no longer win merely because another candidate
dominates the semantic winner. Patches 0001-0031 apply cleanly to fixed VSR commit
`dcfe31d59a3211c3eae09737c779de09d7af921d`; focused `go test ./pkg/selection`
passes. The corrected current 0031 patch SHA is
`c3ca5be7fe8d3580acbb8a9f724c52dbdcccbdc6d49ad1940720dcd0e84570c0`.
This is new source evidence and must not be attributed to the older fixture image,
whose recorded patch SHA remains `1e97406b...`. A remote Docker build was blocked
by repeated GitHub partial-file/early-EOF failures; the fixed-commit local test is
the available verification for this source revision.

Margin sensitivity on the already-used HumanEval/MBPP 40 rows is calibration
only. Margins 0.0001, 0.00025, 0.0005, 0.001, and 0.002 produced HumanEval
19/20, 18/20, 17/20, 17/20, and 17/20; MBPP produced 20/20, 20/20, 20/20,
20/20, and 18/20. The first observed cheap safe HumanEval switch gap was about
`5.7426e-6`, while the first harmful switch appeared near `4.775e-5`; the raw
p50 margin `0.000262` is therefore not a safe threshold. The routing-only
holdout30 has no four-arm verifier outcomes, so it cannot close this gate.
Production margin stays zero until a new immutable verifier holdout is frozen
and swept through VSR itself.

Replaying the unchanged 0031 routes against the frozen fixed-arm verifier matrix
again produced HumanEval 20/20 with DeepSeek 8 / Opus 4.6 12 and MBPP 20/20
with Opus 4.6 20; both routing regrets are zero. The regenerated quality files
retain SHA-256 `716737353a7690b058b6f4a7678a12365c4dc04df3e41bf3659de6170f211cac`
and `aa726877809653c616c06d9cbbc72f0050da5ca988877e1e12777c22657e6852`.
This was an offline join only and made no provider calls.

Strict fixture probes covered both Chat Completions and Responses. Null,
qualified positive, and incomplete nullable TPOT facts returned 200; operational
arrays remained JSON arrays, including `active_dimensions: []`. Explicit zero
TPOT, a missing required candidate field, and a missing eligible candidate all
failed closed with 503. A temporary fixture-only margin of 0.01 and complete
synthetic TPOT facts produced an observable Pareto switch from DeepSeek V4 Flash
to Opus 4.8. The temporary field was then removed, the stack restarted, and a
final probe reconfirmed margin 0 and the semantic winner. The repository fixture
config contains no operational margin override. Patch 0031 SHA-256 is
`1e97406b1b9e5e3b318998b3c7e8f1b3729f80da51b3bf233273be26cb6c0c61`.

MBPP's EvalScope request is a standard 3-shot prompt: three completed examples
and the active target are flattened into one user message. A routing-only
ablation preserved the original canonical message byte-for-byte and changed
only an independently hashed `routing_messages` projection:

| Routing projection | Avg routing source/query bytes | Candidate distribution | Cold p50/p95 | Warm p50/p95 | Raw margin p50/p95 |
| --- | ---: | --- | ---: | ---: | ---: |
| Active target only | 356.95 / 450.55 | DeepSeek 8, Opus 4.6 12 | 305/522ms | 0/3ms | 0.000329/0.000988 |
| Latest completed example + target | 931.95 / 1039.55 | Opus 4.6 20 | 870/1258ms | 0/1ms | 0.001639/0.002050 |
| Full 3-shot prompt | 1854.95 / 1999.55 | Opus 4.6 20 | 2070/2393ms | 1/2ms | 0.001214/0.001443 |

Every arm remained acceptable-set 20/20 with zero frozen routing regret. A
completed example is not current-task execution evidence; even one unrelated
example restores model collapse and increases false confidence. The production
default should route on the active target and only add typed observations that
belong to that task. Demonstrations remain in the authoritative canonical
request sent upstream.

Artifacts:

- `/private/tmp/routerdc-context-compressed-current-task-v1-target512-max1024-retry8-cold.jsonl`
- `/private/tmp/routerdc-context-compressed-current-task-v1-target512-max1024-retry8-warm.jsonl`
- `/private/tmp/routerdc-exact-tokenizer-deterministic-cold.jsonl`
- `/private/tmp/routerdc-exact-tokenizer-deterministic-warm.jsonl`
- `/private/tmp/routerdc-exact-tokenizer-deterministic-warm2.jsonl`
- `/private/tmp/routerdc-stable-units-canonical-paired.jsonl`
- `/private/tmp/routerdc-stable-units-canonical-seed20.jsonl`
- `/private/tmp/routerdc-stable-units-canonical-holdout30.jsonl`
- `/private/tmp/routerdc-stable-units-lazy-compression-cold.jsonl`
- `/private/tmp/routerdc-stable-units-lazy-compression-warm.jsonl`
- `/private/tmp/routerdc-stable-units-process-cold-l2-warm.jsonl`
- `/private/tmp/routerdc-stable-units-evalscope-humaneval-routes.jsonl`
- `/private/tmp/routerdc-stable-units-evalscope-mbpp-routes.jsonl`
- `/private/tmp/routerdc-stable-units-evalscope-mbpp-routes-warm.jsonl`
- `/private/tmp/routerdc-raw-ranking-humaneval-quality.json`
- `/private/tmp/routerdc-raw-ranking-mbpp-quality-cold.json`
- `/private/tmp/routerdc-mbpp-routing-view-ablation-0029/`
- `/private/tmp/routerdc-0030-humaneval-quality.json`
- `/private/tmp/routerdc-0030-mbpp-quality.json`
- `/private/tmp/routerdc-0031-humaneval-vsr-routes.jsonl`
- `/private/tmp/routerdc-0031-humaneval-quality.json`
- `/private/tmp/routerdc-0031-mbpp-vsr-routes.jsonl`
- `/private/tmp/routerdc-0031-mbpp-quality.json`
- `/private/tmp/routerdc-post-direct-dominator-humaneval-quality.json`
- `/private/tmp/routerdc-post-direct-dominator-mbpp-quality.json`

The final 0031 route/quality SHA-256 values are, respectively,
`570e6aa0891b4170b2052bc4a3740b157d2a65c0e52025eb1d67fdfe73242bbd`,
`716737353a7690b058b6f4a7678a12365c4dc04df3e41bf3659de6170f211cac`,
`f3ef550bc720973c5ab63bccd41b575dc38a535c637a99688f70330f78587d40`,
and `aa726877809653c616c06d9cbbc72f0050da5ca988877e1e12777c22657e6852`.
