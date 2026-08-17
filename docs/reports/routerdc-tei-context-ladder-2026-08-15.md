# RouterDC TEI context-length ladder

Date: 2026-08-15 Asia/Shanghai

## Environment

- Runtime: Docker on OrbStack, Linux ARM64
- Docker memory: 15.65 GiB
- TEI: 1.9.3, pinned OCI digest
  `sha256:35c50d7494de22deecdb783b8f5b7e1d05765709bd90071b03469b9440d28656`
- Model: `llm-semantic-router/mmbert-embed-32k-2d-matryoshka`
- Model weights: pinned `model.safetensors` SHA-256
  `173eb71beab911ddccf5c23d46129890894f1b741bedbf15e6d0f46084da3391`
- Backend: TEI Candle CPU, float32, mean pooling, one concurrent request

For the 512 through 16K diagnostic tiers, TEI truncation was enabled only so
its startup warmup used that effective input limit. Every successful request
was still constructed through TEI's tokenizer at exactly the target length and
checked through `x-compute-tokens`. The 32K tier kept truncation disabled.

## Results

| Exact tokens | Ready | Contract verified | Request latency (seconds) | Observed memory peak | Result |
| ---: | :---: | :---: | --- | ---: | --- |
| 512 | yes | yes | 0.931, 0.915, 0.931 | 2.87 GiB | usable only as a CPU baseline |
| 2,048 | yes | yes | 6.289, 6.239, 6.267 | 3.13 GiB | too slow for synchronous routing |
| 4,096 | yes | yes | 20.795, 20.681, 20.911 | 6.03 GiB | too slow for synchronous routing |
| 8,192 | no | no | not reached | at least 7.71 GiB | OOM killed, exit 137 |
| 16,384 | no | no | not reached | at least 8.54 GiB | OOM killed, exit 137 |
| 32,768 | no | no | not reached | at least 8.96 GiB | OOM killed, exit 137 |

The OOM peaks are lower bounds from one-second Docker sampling. The transient
allocation that caused the kill can occur between samples. Container state for
all three failed tiers recorded `OOMKilled=true` and exit code 137.

## ONNX layer-6 follow-up

The official layer-6 graph returns `last_hidden_state` as FP16, while TEI 1.9.3
extracts ordinary ORT embeddings as FP32. Adding one standard ONNX
`Cast(FLOAT)` at the graph output made the official graph/data pair compatible
without changing its weights or embedding computation. The patched graph SHA-256
was `e7ddcf81b9fa123f47a0e35bc288890fa6f3671f4370975264c58b67ea49f432`;
the official external data SHA-256 remained
`e5b5de4ac9c610a7e1aa7a4f003e793a4b2facd9e053cd5a6f5ba54858006fdf`.

| Exact tokens | Request latency (seconds) | Observed memory | Result |
| ---: | --- | ---: | --- |
| 512 | 0.163, 0.129, 0.138 | not isolated | passed |
| 2,048 | 0.621, 0.620, 0.591 | not isolated | passed |
| 4,096 | 1.485, 1.421, 1.456 | about 3.52 GiB retained after requests | passed |
| 8,192 | 5.010, 4.268, 4.440 | about 8.13–8.30 GiB during requests | passed |
| 16,384 | not reached | transient peak not captured | OOM killed, exit 137 |
| 32,768 | not reached | transient peak not captured | OOM killed, exit 137 |

Every successful row returned HTTP 200, exactly 768 dimensions, and an
`x-compute-tokens` value equal to the requested tokenizer length. Compared with
the full 22-layer Candle path, layer-6 ONNX reduced 512-token latency from about
0.92 seconds to about 0.14 seconds, 2K from about 6.26 seconds to about 0.61
seconds, and 4K from about 20.8 seconds to about 1.45 seconds.

This establishes a viable performance candidate, not a routing-quality winner.
The model card reports only about 56% relative quality for layer 6, so it must be
compared with layer 11 and the full candidate set through EvalScope before it can
be selected for production routing.

## ONNX layer-11 follow-up

The same output-cast procedure was applied to the official layer-11 graph. The
patched graph SHA-256 was
`60b88927f7ec745885e8449bc6f0ccbd8b5ef07150c82d764a9d82bc0096217f`;
the official external data SHA-256 remained
`65d7373df33fada8144219ee7c651a98b27a29422e7d80218c83c233175c5bbd`.

| Exact tokens | Request latency (seconds) | Observed memory | Result |
| ---: | --- | ---: | --- |
| 512 | 0.280, 0.285, 0.264 | not isolated | passed |
| 2,048 | 1.175, 1.179, 1.094 | not isolated | passed |
| 4,096 | 2.660, 2.634, 2.619 | not isolated | passed |
| 8,192 | 9.933, 8.005, 8.651 | peak about 8.44 GiB | passed |
| 16,384 | not reached | transient peak not captured | startup OOM killed, exit 137 |

Every successful layer-11 row returned HTTP 200, exactly 768 dimensions, and
the requested exact token count in `x-compute-tokens`. Layer 11 costs about
1.8–2.0 times layer 6 at 512 through 4K tokens. Its 8K latency is less stable and
roughly twice layer 6, but it still remains within the host's memory limit. The
model card's roughly 75% relative quality makes layer 11 the more credible
speed/quality candidate; that is a hypothesis for EvalScope to test, not a
production selection.

## Decision

The pinned ARM64 Candle CPU path is not a production RouterDC inference path on
this host. Reducing the semantic unit to 4K makes it fit, but a stable cold
latency around 20.8 seconds defeats request-time routing. Cache reuse can remove
work for unchanged history units, but every new user/tool unit still needs an
embedding and therefore cannot make this backend meet an online latency target.

Do not reduce the virtual model's 256K context contract based on this result.
The contract and the embedding execution unit are separate: RouterDC may retain
the complete request view while embedding stable units independently.

The ONNX measurements narrow the CPU execution unit to at most 8K tokens on this
host. For online routing, 512–2K stable semantic units are the realistic range:
layer 11 takes about 0.28–1.15 seconds there, while an 8K miss takes 8–10 seconds.
This does not reduce the virtual model context; stable history units can be
cached and only changed units embedded again.

The next comparison is routing quality, not another inference microbenchmark.
EvalScope should execute each fixed candidate and `auto` on the same real Agent
requests, join outcomes by stable sample/request ID, then calculate acceptable-
set hit rate and routing regret. Layer 6 versus layer 11 is the first useful
comparison. Layer 16/22 and a supported GPU backend are justified only if layer
11 fails the agreed quality threshold or CPU routing latency remains too high.

## Reproduction

```bash
rtk sh deploy/semantic-router/tei-fixture/benchmark-ladder.sh \
  /tmp/routerdc-tei-ladder
```

The script records `/info`, exact-token request evidence, timing headers,
container logs/state, and one-second memory samples for every tier.
