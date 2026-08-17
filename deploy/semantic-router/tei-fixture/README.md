# RouterDC TEI isolation fixture

This profile validates the one TEI path that RouterDC is allowed to use. It
does not contact new-api or a model provider, contains no credential, and does
not mount the mmBERT volume into VSR. If TEI is unavailable, VSR initialization
must fail instead of selecting a local embedding implementation.

The fixture reuses the public model volume populated by `fixture-only`:

```text
new-api-routerdc-fixture-only_fixture_only_models
```

The ARM64 TEI image is pinned to OCI index digest
`sha256:35c50d7494de22deecdb783b8f5b7e1d05765709bd90071b03469b9440d28656`.
The documented `cpu-arm64-1.9` tag did not exist in GHCR when this fixture was
created, so the runnable `cpu-arm64-latest` manifest was resolved once and its
digest was recorded instead of leaving a floating tag.

## Static attestation

```bash
rtk zsh deploy/semantic-router/tei-fixture/static-check.sh
rtk docker compose --profile tei \
  -f deploy/semantic-router/tei-fixture/docker-compose.yml config
```

The static check proves that the digest is fixed, truncation is disabled, VSR
uses only `openai_compatible`, the model volume exists, and neither config
contains a key/token/secret.

## Start and attest TEI

```bash
rtk docker compose --profile tei \
  -f deploy/semantic-router/tei-fixture/docker-compose.yml up -d tei

rtk python3 deploy/semantic-router/tei-fixture/verify_tei.py \
  --evidence-dir /tmp/routerdc-tei-evidence
```

The checker retains `/health`, the raw `/info`, a two-input batch result, and
both boundary results. `/info` must independently attest a 32,768-token input
limit, disabled truncation, a 16-input client/request limit, and a 262,176-token
batch budget. That budget matches RouterDC's 16-item/256KiB dispatch contract:
at most one token per byte plus two special tokens per input. The checker first
requires a two-input OpenAI-compatible batch to return two 768-dimensional
vectors. It then asks TEI's own `/tokenize` endpoint to construct inputs of
exactly 32,768 and 32,769 tokens. The 32,769-token request must return a 4xx;
the 32,768-token request must return exactly one 768-dimensional vector. The
oversized request runs first so its evidence survives if dense 32K CPU
attention later runs out of memory or exceeds the deadline.

For an identity and small-batch check that does not run 32K inference:

```bash
rtk python3 deploy/semantic-router/tei-fixture/verify_tei.py \
  --skip-boundary --evidence-dir /tmp/routerdc-tei-evidence
```

## Measure the context-length memory curve

Run the repeatable startup/request ladder before changing the RouterDC semantic
unit size or selecting deployment hardware:

```bash
rtk sh deploy/semantic-router/tei-fixture/benchmark-ladder.sh \
  /tmp/routerdc-tei-ladder
```

The ladder tests 512, 2,048, 4,096, 8,192, 16,384, and 32,768 tokens. The
first five startup runs deliberately enable TEI truncation so its effective
input limit equals the diagnostic tier; each generated request is nevertheless
constructed at exactly that tier and checked through `x-compute-tokens`. These
runs locate the CPU backend's memory/latency boundary and are not production
no-truncation attestations. Only the 32,768-token run keeps truncation disabled.

Each tier retains container state and logs, one-second Docker memory samples,
`/info`, and three request measurements by default. Set
`TEI_LADDER_REQUEST_REPEAT` to change the repetition count, or
`TEI_LADDER_TOKENS="512 2048"` for a shorter diagnostic subset. The production
fixture defaults remain 32,768 input tokens, disabled truncation, and the full
RouterDC batch budget when no diagnostic environment variables are set.
The ladder temporarily attaches its credential-free TEI container to Docker's
default bridge because some runtimes do not publish localhost ports from an
internal-only network; removing the tier container removes that attachment.

## Prepare an ONNX early-exit layer

The official mmBERT ONNX graphs currently return FP16 hidden states, while TEI
1.9.3's ORT backend extracts ordinary embedding outputs as FP32. Prepare a
complete local layer directory and add a standard FP16-to-FP32 output `Cast`:

```bash
rtk sh deploy/semantic-router/tei-fixture/prepare-onnx-layer.sh \
  6 /tmp/routerdc-mmbert-onnx-layer-6
```

The preparation script fixes the upstream model revision, downloads the
official graph/data pair, copies the existing pinned tokenizer and pooling
assets, omits `model.safetensors` to forbid Candle fallback, verifies the
patched graph with ONNX's checker, and prints all graph/data hashes. Layers 6,
11, 16, and 22 are accepted. The inserted node changes only the returned tensor
dtype; embedding computation and weights remain the official graph.

On this ARM64 host, layers 6 and 11 with the output cast passed exact
512/2K/4K/8K requests. Their 16K warmups remained above the 15.65 GiB Docker
limit; layer 6 also failed its 32K warmup. These performance results are recorded
in the RouterDC TEI context report. Neither layer is a default until the same
Agent workload passes routing-quality evaluation.

Record the mounted model identity alongside `/info` because a local model path
has no Hub revision in TEI's response:

```bash
rtk docker compose --profile tei \
  -f deploy/semantic-router/tei-fixture/docker-compose.yml exec -T tei \
  sha256sum \
  /models/mmbert-embed-32k-2d-matryoshka/config.json \
  /models/mmbert-embed-32k-2d-matryoshka/tokenizer.json \
  /models/mmbert-embed-32k-2d-matryoshka/model.safetensors
```

## Prove VSR fails closed

Build and start the patched VSR, then stop TEI and restart VSR without its
dependency:

```bash
rtk docker compose --profile tei \
  -f deploy/semantic-router/tei-fixture/docker-compose.yml up -d --build tei semantic-router

rtk zsh deploy/semantic-router/tei-fixture/verify-readiness-fail-closed.sh
```

The check first requires a positive `/ready`, then proves that VSR exits and
cannot report ready when TEI is absent. It restores the fixture at exit and
writes raw container state/logs under `/tmp/routerdc-tei-evidence` by default.

This fixture is intentionally ARM64-only because that is the current validation
host. A different architecture must resolve and pin its own official TEI digest
and rerun the same attestation; it must not replace the digest with `latest`.

## Run the complete Auto data plane

The same fixture can run the real RouterDC request path instead of testing TEI
in isolation. It includes separate Redis instances for durable Responses state
and bounded embedding cache, the patched Semantic Router, deterministic provider
fixture, Envoy, and a keyless local ingress:

```bash
rtk docker compose --profile tei \
  -f deploy/semantic-router/tei-fixture/docker-compose.yml up -d --build

rtk go run ./cmd/semantic-router-eval \
  -url http://127.0.0.1:18082 \
  -model coding-auto \
  -dataset eval/semantic-router/coding-agent-holdout.jsonl \
  -concurrency 1 \
  -require-fixture-only \
  -out /tmp/tei-holdout-routing.jsonl
```

Port `18082` is the client-visible inference endpoint; `18081` is VSR's control
endpoint and `18080` is TEI's diagnostic endpoint. Provider traffic terminates
at the deterministic fixture, so this profile measures routing and protocol
behavior without calling a billable model.

For a short-input CPU diagnostic on this host, the recorded run used
`TEI_AUTO_TRUNCATE=true TEI_MAX_BATCH_TOKENS=4096`. That mode is deliberately
not a production configuration: it silently limits the embedding service below
RouterDC's 32K semantic-unit contract and therefore cannot attest the virtual
model's 256K request contract. The default remains no truncation with the full
batch budget.

Keep `TEI_MAX_CONCURRENT_REQUESTS` at least `4` for this composed data plane.
With a single permit, TEI's health/readiness traffic can race with the first
embedding request and return HTTP 429 `Model is overloaded`; four permits
removed that false overload in repeated cold-path runs. The standalone memory
ladder still sets one permit explicitly to isolate peak-memory measurements.
