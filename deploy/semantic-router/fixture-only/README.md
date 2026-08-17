# RouterDC fixture-only stack

This stack measures routing without contacting new-api, SQL, or a real
model provider. It preserves the four current candidate identities, but both
RouterDC provider backends and Envoy's inference upstream terminate at the same
deterministic one-token fixture. A private no-eviction Redis instance persists
VSR Responses state. A separate, non-persistent Redis instance holds RouterDC's
reconstructible embedding L2 with a bounded `allkeys-lfu` policy, so cache
pressure cannot evict conversation state.

VSR, Envoy, and the fixture share one network namespace. The fixture listens only on
`127.0.0.1:18056`, and the VSR and Envoy configs refer only to loopback
addresses. Their sole Docker network is `internal: true`, so none of them has
an external route. A keyless, read-only, capability-free `socat` ingress
publishes only the routing port; it has no provider configuration and cannot
enter the shared network namespace. Its listen backlog is explicitly sized for
the routing concurrency fixture so simultaneous connections do not wait for a
TCP SYN retransmission.
Only the optional, one-shot model loader otherwise has egress; it cannot join
the runtime namespace and exits before the stack starts.

## Prepare the embedding model

No provider key or customer token is used. On a clean machine, populate the
dedicated model volume from the public Hugging Face repository:

```bash
rtk docker compose -f deploy/semantic-router/fixture-only/docker-compose.yml \
  --profile model-download run --rm model-loader
```

## Start and probe

```bash
rtk docker compose -f deploy/semantic-router/fixture-only/docker-compose.yml up -d --build redis embedding-cache semantic-router fixture envoy ingress

rtk curl -i http://127.0.0.1:18999/v1/chat/completions \
  -H 'Authorization: Bearer fixture-only-not-a-secret' \
  -H 'Content-Type: application/json' \
  -d '{"model":"coding-auto","max_tokens":1,"messages":[{"role":"user","content":"Fix a localized nil check."}]}'
```

A successful response must include `x-fixture-only: true`, exactly one
completion token, and the VSR selection headers. The routing data plane is
`18999`; the VSR control port and Redis remain unexposed inside the isolated
namespace.

The same stack exposes `coding-auto-compressed-v1` as a routing-only evaluation
entrypoint. It uses the same four candidates but a separate recipe and embedding
cache revision, with official VSR `promptcompression` at the pinned source
commit, `multi_turn` profile, a 512-token extraction target, and a temporary
1024-unit conservative hard limit (equivalent to a 4KiB byte guard). Use it only with
the evaluator's `current-task-v1` projection. Compression never changes the
fixture response or canonical/upstream request content, and an input that cannot
be reduced to the estimate budget fails closed.

To verify durable response state, keep Redis running and recreate the shared
runtime namespace. Keep both Redis services running while recreating it. A continuation with the same state scope and
`previous_response_id` must retain its `conversation_id`; another scope must
receive HTTP 400. Recreate all namespace-sharing services together:

```bash
rtk docker compose -f deploy/semantic-router/fixture-only/docker-compose.yml \
  up -d --force-recreate semantic-router fixture envoy ingress
```

Stop without deleting the downloaded model:

```bash
rtk docker compose -f deploy/semantic-router/fixture-only/docker-compose.yml down
```

## Two-replica cache-stampede probe

The optional compose overlay starts a second independent VSR, fixture, Envoy,
and ingress while sharing the response-state Redis, embedding-cache Redis, and
the read-only model volume. Replica A
remains on `18999`; replica B is exposed on `18998`.

```bash
rtk docker compose \
  -f deploy/semantic-router/fixture-only/docker-compose.yml \
  -f deploy/semantic-router/fixture-only/docker-compose.multi-replica.yml \
  up -d redis embedding-cache semantic-router fixture envoy ingress \
  semantic-router-b fixture-b envoy-b ingress-b
```

Send the same cold request to both ports concurrently. Exactly one replica must
record actual semantic-chunk embedding work; the other must record
`result="l2_shared"`. This overlay measures cross-process coordination only and
does not represent production answer throughput.

The VSR metrics port remains internal. Inspect the bounded RouterDC stage and
byte metrics from its container namespace:

```bash
rtk docker exec new-api-routerdc-fixture-only-semantic-router-1 \
  /opt/vllm-sr-venv/bin/python3 -c \
  "import urllib.request; print(urllib.request.urlopen('http://127.0.0.1:9190/metrics').read().decode())"
```

Relevant metric prefixes are `llm_model_routerdc_stage_duration_seconds`,
`llm_model_routerdc_semantic_chunk_cache_bytes_total`, and
`llm_model_routerdc_semantic_chunk_embedding_input_*`.

## Fixture-only attestation

Before every routing-only run, retain the following evidence with the result:

```bash
rtk docker compose -f deploy/semantic-router/fixture-only/docker-compose.yml config > /tmp/routerdc-fixture-only.compose.yaml
rtk sha256sum \
  deploy/semantic-router/fixture-only/config.yaml \
  deploy/semantic-router/fixture-only/envoy.yaml \
  /tmp/routerdc-fixture-only.compose.yaml
rtk docker inspect new-api-routerdc-fixture-only-semantic-router-1 \
  --format '{{json .NetworkSettings.Networks}}'
```

The attestation is valid only when all of these hold:

- every `base_url` in `config.yaml` is exactly
  `http://127.0.0.1:18056/v1`;
- both Envoy clusters use `127.0.0.1`, with no DNS cluster;
- the rendered compose file contains no new-api or SQL service, and both Redis
  services are attached only to `fixture-runtime`;
- the semantic-router container is attached only to the internal
  `fixture-runtime` network; the keyless ingress is the only service also
  attached to `fixture-ingress`;
- every successful probe contains `x-fixture-only: true`.

Do not use this stack to claim answer quality, billing correctness,
protocol-conversion correctness, provider latency, or provider cache behavior.
It is only for RouterDC selection, selection latency, distribution,
repeatability, and VSR response-state mechanics.
