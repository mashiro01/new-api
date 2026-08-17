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
      -out /tmp/new-api-client-e2e.jsonl

The token is read only from the environment. Output files use mode 0600. A
non-zero exit means a scenario failed or was inconclusive. Client-specific
runners live under **clients/** and use isolated configuration directories,
separate tokens and disposable Git fixtures. Set `NEW_API_PUBLIC_MODEL` for
those runners; the model is required explicitly so a result cannot silently
reuse an old virtual alias.
