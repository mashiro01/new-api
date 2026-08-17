# Agent quality matrix

This harness measures executed coding outcomes, not classifier-label agreement.
Every configured fixed-model arm and the Semantic Auto arm
receives the same synthetic task in a fresh temporary workspace. The model can
only list files, read/write regular files, and run the fixed `go test ./...`
verifier. Raw prompts, responses, file contents, and tool outputs are never
written to the result artifact.

Configure private gateway aliases for the five example arms in
`manifest.example.json`. Fixed aliases must each resolve to one physical target;
the semantic alias must use the same candidates and hard constraints. These
aliases and the test token are for an isolated evaluation tenant,
not public model discovery.

Run the first matrix after starting new-api:

    NEW_API_QUALITY_TOKEN=... go run ./cmd/agent-quality-eval \
      -base-url http://127.0.0.1:3000 \
      -manifest eval/quality/manifest.example.json \
      -out /tmp/agent-quality-v2.jsonl

The JSONL file is mode `0600` and contains arm IDs, task IDs, fixture/prompt
hashes, gateway request IDs, verifier outcome, the Auto candidate ID reported by
VSR, and redacted per-turn measurements: response-header/read latency, RouterDC
latency, Responses request-translation latency, ingress-to-upstream-header latency,
derived upstream/post-upstream residuals,
input/output/cache tokens, HTTP status, sanitized provider error type/code, and
harness tool names. This makes late
Agent turns diagnosable without storing their content. It does not contain model
credentials, upstream provider model IDs, prompts, responses, or source patches.
`blocked` and `inconclusive` make the aggregate incomplete;
an ordinary task failure remains valid quality evidence.

Version or replace the manifest before changing task prompts, fixtures, route
configuration, models, reasoning effort, or Semantic Router policy. Do not tune
the router on the same task version later used as a holdout.
