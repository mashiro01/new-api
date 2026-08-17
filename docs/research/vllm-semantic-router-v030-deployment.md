# vLLM Semantic Router v0.3.0 deployment findings

Date checked: 2026-08-12

This note records the official-source facts used by the new-api shadow setup.
It is intentionally limited to v0.3.0 so later upstream behavior is not assumed.

## Findings

- Pin `ghcr.io/vllm-project/semantic-router/vllm-sr:v0.3.0`. The release also
  publishes `extproc`, but the standalone CLI/router role uses `vllm-sr`.
- The image entrypoint starts the router with its gRPC service on 50051 and its
  classification/control HTTP API on 8080. `/ready` and
  `/api/v1/classify/intent` therefore use 8080. A configured listener such as
  8899 is the request-proxy traffic listener, not the classification API.
- `/ready` returns 503 until startup state is ready and 200 afterward. `/health`
  is only a liveness check and is insufficient as an experiment gate.
- The canonical schema is `version`, `listeners`, `providers`, `routing`, and
  optional `global`. Provider names, model-card names, and decision model refs
  must agree.
- `recommended_model` is the first `modelRefs` entry of the matched decision
  (or its LoRA name), rather than a weighted sample. The shadow config therefore
  uses exactly one model ref per decision and leaves final eligibility and
  fallback selection in new-api.
- A classifier that is unavailable can produce an HTTP 200 placeholder decision.
  new-api and the evaluation CLI explicitly reject `placeholder_response` and
  `general-model`.

## Primary sources

- [v0.3.0 release and immutable container tags](https://github.com/vllm-project/semantic-router/releases/tag/v0.3.0)
- [v0.3.0 router image entrypoint](https://github.com/vllm-project/semantic-router/blob/v0.3.0/src/vllm-sr/start-router.sh#L25-L31)
- [v0.3.0 readiness implementation](https://github.com/vllm-project/semantic-router/blob/v0.3.0/src/semantic-router/pkg/apiserver/server.go#L256-L300)
- [v0.3.0 API route catalog](https://github.com/vllm-project/semantic-router/blob/v0.3.0/src/semantic-router/pkg/apiserver/routes.go)
- [v0.3 canonical configuration guide](https://github.com/vllm-project/semantic-router/blob/v0.3.0/website/versioned_docs/version-v0.3/installation/configuration.md)
- [Decision and model-ref schema](https://github.com/vllm-project/semantic-router/blob/v0.3.0/src/semantic-router/pkg/config/decision_config.go#L3-L18)
- [Intent response selection](https://github.com/vllm-project/semantic-router/blob/v0.3.0/src/semantic-router/pkg/services/classification_signal_response.go#L57-L72)
