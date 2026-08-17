# Client E2E harness

This directory turns Auto routing checks into reproducible, redacted artifacts.
It never records response text, prompts, tool payloads, credentials, upstream
URLs, physical channels or physical model names.

Each result records request bytes, response-header latency, first-byte latency,
total duration, response bytes, tool calls, public model identity and available
usage/cache-token counters. The default matrix covers all three Agent protocols,
streaming, tools, parallel tools, continuations, explicit cache controls and a
synthetic 64 KiB context without persisting its content.

Run the HTTP baseline:

    NEW_API_E2E_TOKEN=... go run ./eval/client-e2e/runner \
      -base-url http://127.0.0.1:3000 \
      -model newapi-auto \
      -experiment-id local-2026-08-13 \
      -candidate-config-hash sha256:... \
      -router-image ghcr.io/vllm-project/semantic-router@sha256:... \
      -router-config-hash sha256:... \
      -router-threshold shadow-v1 \
	  -scenario-class core \
      -out /tmp/new-api-client-e2e.jsonl

The token is read only from the environment. Output files use mode 0600. A
non-zero exit means a scenario failed or was inconclusive. Client-specific
runners live under **clients/** and use isolated configuration directories,
separate tokens and disposable Git fixtures. Set `NEW_API_PUBLIC_MODEL` for
those runners; the model is required explicitly so a result cannot silently
reuse an old virtual alias.

Every fixture declares one of `core`, `cache`, `context`, or `error`. Use
`-scenario-class` to run a capability-homogeneous gate. Omitting the flag runs
all classes and is intended only when every required capability is certified.

## Concurrent multi-client run

The same runner can execute the protocol matrix with a bounded worker pool. A
worker represents one virtual user and keeps a stable token slot for its
lifetime. `NEW_API_E2E_TOKENS` is a comma-separated list read only from the
environment; token values are never written to artifacts.

```sh
NEW_API_E2E_TOKENS=token-a,token-b,token-c go run ./eval/client-e2e/runner \
  -base-url http://127.0.0.1:3000 \
  -model newapi-auto \
  -experiment-id normal-c25-r10 \
  -candidate-config-hash sha256:... \
  -router-image ghcr.io/vllm-project/semantic-router@sha256:... \
  -router-config-hash sha256:... \
  -router-threshold production-v1 \
  -concurrency 25 \
  -repetitions 10 \
  -out /tmp/new-api-c25.jsonl
```

`-repetitions` repeats the entire deterministic scenario matrix. The runner
caps concurrency at 1000 and total jobs at 1,000,000, propagates cancellation
to every HTTP request, and writes results in deterministic sequence order.
Using one token with several workers measures same-tenant concurrency; it is
not evidence of tenant isolation. Cross-tenant gates require distinct tokens
and `-min-token-slots` equal to the expected token count.

The default matrix maps Anthropic Messages to `claude-code`, OpenAI Chat to
`opencode`, and OpenAI Responses to `codex`. This is the gateway protocol arm;
the real CLI behavior arm remains under `clients/` and must also pass before
Gate C can close.

Generate the redacted load report and enforce the initial normal-load gates:

```sh
go run ./eval/client-e2e/load-report \
  -results /tmp/new-api-c25.jsonl \
  -out /tmp/new-api-c25-report.json \
  -min-success-rate 0.999 \
  -min-virtual-users 25 \
  -min-token-slots 3
```

The report includes status counts, client/protocol distribution, distinct
virtual users and token slots, duplicate/missing request-ID counts, and
passing-request duration/response-header/first-byte p50/p95/p99. It rejects
mixed experiment, model, candidate, router or taxonomy revisions and invalid
result sequences. Any protocol assertion failure, duplicate request ID, or
passing result without a request ID is a hard failure even when the aggregate
success-rate threshold is met. Set `-max-duration-p99-ms` only after the
fixed-model baseline is frozen.

Finally run `audit/` against the isolated log database. The load report proves
transport and public protocol behavior; the billing audit independently proves
one consume log, non-negative usage/quota, and attempt ordering. User charging
uses new-api's billing path; supplier invoice data is not an evaluation gate.
Neither report substitutes for the other.

## Synthetic local ladder

`scenarios-load.json` and `scenarios-load-stream.json` are the independent
non-stream and SSE workloads used by the process-level 1/4/8/16 concurrency
gate. Each workload/rung runs 64 requests through a real gateway process and
local synthetic upstream, then applies `load-report` with a 100% success
threshold. The fixture separately proves achieved concurrency with a barrier
and checks every request against the supplier attempt, settled billing ledger,
consume log, outbox, user balance and token balance. SSE also requires the
protocol terminal marker and authoritative usage before it can pass.

These measurements describe local gateway overhead and accounting behavior
only. They are not provider latency, provider capacity, routing-quality,
production-throughput or model-quality evidence. No latency release threshold
is applied until a repeatable fixed-model baseline is frozen.

The process fixture also samples the gateway child process around every rung at
250ms intervals. It records elapsed time, requests per second, CPU peak, RSS baseline/peak/post,
and FD/TCP baseline/peak/post, then requires FD and TCP counts to recover within
the rung's bounded connection allowance. Linux uses native process counters;
macOS uses a process-scoped `lsof` estimate when the bundled gopsutil version
does not implement those counters. CPU and RSS remain descriptive until a
repeatable baseline is frozen.

The same sampler reads the root-authenticated performance endpoint for main and
log database pools, shared Redis, and virtual-cache Redis. The local gate rejects
new database waits, non-zero post-load database use, and new virtual-cache Redis
timeouts. It also runs explicit Router-off, normal, and upstream-504 arms. Off is
the supported single-candidate deterministic baseline because multi-candidate
Auto configurations require a Router. The expected-error scenario validates the
timeout arm's 503 `auto_router_unavailable` envelope; it is not a provider or
semantic-quality result.

An opt-in stability soak (`NEW_API_RUN_SOAK=1`) runs each workload for 1024
requests at concurrency 16. It applies the same accounting and pool-recovery
gates as the ladder and is intentionally excluded from ordinary unit/integration
runs because it is a longer local experiment.
