ARG VSR_RUNTIME_IMAGE=ghcr.io/vllm-project/semantic-router/vllm-sr:nightly-20260813

FROM ${VSR_RUNTIME_IMAGE} AS runtime

FROM golang:1.25-bookworm AS builder
ARG VSR_COMMIT=dcfe31d59a3211c3eae09737c779de09d7af921d
ARG TARGETARCH
WORKDIR /src

RUN git init && \
    git remote add origin https://github.com/vllm-project/semantic-router.git && \
    for attempt in 1 2 3; do \
      git fetch --depth=1 origin "${VSR_COMMIT}" && break; \
      test "${attempt}" -lt 3; \
    done && \
    git checkout --detach FETCH_HEAD && \
    test "$(git rev-parse HEAD)" = "${VSR_COMMIT}"

ARG TOKENIZERS_VERSION=v1.27.0
RUN curl --fail --location --retry 3 \
      "https://github.com/daulet/tokenizers/releases/download/${TOKENIZERS_VERSION}/libtokenizers.linux-${TARGETARCH}.tar.gz" \
      --output /tmp/libtokenizers.tar.gz && \
    tar -xzf /tmp/libtokenizers.tar.gz -C /usr/local/lib
# Both tokenizers and Valkey Glide are Rust static libraries. GNU ld otherwise
# rejects their identical Rust runtime personality symbol during final linking.
ENV CGO_LDFLAGS="-L/usr/local/lib -Wl,--allow-multiple-definition"

ARG VSR_PROMPT_COMPRESSION_COMMIT=93c15dd2ffe5603510fde2d3450c89a979653bc9
RUN mkdir -p src/semantic-router/pkg/promptcompression && \
    for file in compressor.go novelty.go position.go profile.go sentence.go textrank.go tfidf.go; do \
      curl --fail --location --retry 3 \
        "https://raw.githubusercontent.com/vllm-project/semantic-router/${VSR_PROMPT_COMPRESSION_COMMIT}/src/semantic-router/pkg/promptcompression/${file}" \
        --output "src/semantic-router/pkg/promptcompression/${file}"; \
    done

COPY deploy/semantic-router/patches/0001-router-dc-full-conversation.patch /tmp/router-dc-full-conversation.patch
RUN git apply --check /tmp/router-dc-full-conversation.patch && \
    git apply /tmp/router-dc-full-conversation.patch

COPY deploy/semantic-router/patches/0002-responses-function-tools.patch /tmp/responses-function-tools.patch
RUN git apply --check /tmp/responses-function-tools.patch && \
    git apply /tmp/responses-function-tools.patch

COPY deploy/semantic-router/patches/0003-routing-latency-header.patch /tmp/routing-latency-header.patch
RUN git apply --check /tmp/routing-latency-header.patch && \
    git apply /tmp/routing-latency-header.patch

COPY deploy/semantic-router/patches/0004-responses-parallel-tool-history.patch /tmp/responses-parallel-tool-history.patch
RUN git apply --check /tmp/responses-parallel-tool-history.patch && \
    git apply /tmp/responses-parallel-tool-history.patch

COPY deploy/semantic-router/patches/0005-responses-reasoning-history.patch /tmp/responses-reasoning-history.patch
RUN git apply --check /tmp/responses-reasoning-history.patch && \
    git apply /tmp/responses-reasoning-history.patch

COPY deploy/semantic-router/patches/0006-explicit-deepseek-reasoning-dialect.patch /tmp/explicit-deepseek-reasoning-dialect.patch
RUN git apply --check /tmp/explicit-deepseek-reasoning-dialect.patch && \
    git apply /tmp/explicit-deepseek-reasoning-dialect.patch

COPY deploy/semantic-router/patches/0007-router-dc-singleflight.patch /tmp/router-dc-singleflight.patch
RUN git apply --check /tmp/router-dc-singleflight.patch && \
    git apply /tmp/router-dc-singleflight.patch

COPY deploy/semantic-router/patches/0008-router-dc-semantic-chunk-metrics.patch /tmp/router-dc-semantic-chunk-metrics.patch
RUN git apply --check /tmp/router-dc-semantic-chunk-metrics.patch && \
    git apply /tmp/router-dc-semantic-chunk-metrics.patch

COPY deploy/semantic-router/patches/0009-router-dc-embedding-context.patch /tmp/router-dc-embedding-context.patch
RUN git apply --check /tmp/router-dc-embedding-context.patch && \
    git apply /tmp/router-dc-embedding-context.patch

COPY deploy/semantic-router/patches/0010-remote-embedding-readiness-fail-closed.patch /tmp/remote-embedding-readiness-fail-closed.patch
RUN git apply --check /tmp/remote-embedding-readiness-fail-closed.patch && \
    git apply /tmp/remote-embedding-readiness-fail-closed.patch

COPY deploy/semantic-router/patches/0011-router-dc-batch-flight.patch /tmp/router-dc-batch-flight.patch
RUN git apply --check /tmp/router-dc-batch-flight.patch && \
    git apply /tmp/router-dc-batch-flight.patch

COPY deploy/semantic-router/patches/0012-router-dc-fail-closed.patch /tmp/router-dc-fail-closed.patch
RUN git apply --check /tmp/router-dc-fail-closed.patch && \
    git apply /tmp/router-dc-fail-closed.patch

COPY deploy/semantic-router/patches/0013-auto-route-decision-fail-closed.patch /tmp/auto-route-decision-fail-closed.patch
RUN git apply --check /tmp/auto-route-decision-fail-closed.patch && \
    git apply /tmp/auto-route-decision-fail-closed.patch

COPY deploy/semantic-router/patches/0014-request-eligible-models.patch /tmp/request-eligible-models.patch
RUN git apply --check /tmp/request-eligible-models.patch && \
    git apply /tmp/request-eligible-models.patch

COPY deploy/semantic-router/patches/0015-request-preferred-model.patch /tmp/request-preferred-model.patch
RUN git apply --check /tmp/request-preferred-model.patch && \
    git apply /tmp/request-preferred-model.patch

COPY deploy/semantic-router/patches/0016-response-state-scope.patch /tmp/response-state-scope.patch
RUN git apply --check /tmp/response-state-scope.patch && \
    git apply /tmp/response-state-scope.patch

COPY deploy/semantic-router/patches/0017-router-dc-current-turn-weight.patch /tmp/router-dc-current-turn-weight.patch
RUN git apply --check /tmp/router-dc-current-turn-weight.patch && \
    git apply /tmp/router-dc-current-turn-weight.patch

COPY deploy/semantic-router/patches/0018-router-dc-redis-embedding-cache.patch /tmp/router-dc-redis-embedding-cache.patch
RUN git apply --check /tmp/router-dc-redis-embedding-cache.patch && \
    git apply /tmp/router-dc-redis-embedding-cache.patch

COPY deploy/semantic-router/patches/0019-router-dc-distributed-singleflight.patch /tmp/router-dc-distributed-singleflight.patch
RUN git apply --check /tmp/router-dc-distributed-singleflight.patch && \
    git apply /tmp/router-dc-distributed-singleflight.patch

COPY deploy/semantic-router/patches/0020-router-dc-stage-metrics.patch /tmp/router-dc-stage-metrics.patch
RUN git apply --check /tmp/router-dc-stage-metrics.patch && \
    git apply /tmp/router-dc-stage-metrics.patch

COPY deploy/semantic-router/patches/0021-auto-selection-only.patch /tmp/auto-selection-only.patch
RUN git apply --check /tmp/auto-selection-only.patch && \
    git apply /tmp/auto-selection-only.patch

COPY deploy/semantic-router/patches/0022-selection-ranking.patch /tmp/selection-ranking.patch
RUN git apply --check /tmp/selection-ranking.patch && \
    git apply /tmp/selection-ranking.patch

COPY deploy/semantic-router/patches/0023-canonical-routing-views.patch /tmp/canonical-routing-views.patch
RUN git apply --check /tmp/canonical-routing-views.patch && \
    git apply /tmp/canonical-routing-views.patch

COPY deploy/semantic-router/patches/0024-router-dc-semantic-view-compression.patch /tmp/router-dc-semantic-view-compression.patch
RUN git apply --check /tmp/router-dc-semantic-view-compression.patch && \
    git apply /tmp/router-dc-semantic-view-compression.patch

COPY deploy/semantic-router/patches/0025-router-dc-exact-token-budget.patch /tmp/router-dc-exact-token-budget.patch
RUN git apply --check /tmp/router-dc-exact-token-budget.patch && \
    git apply /tmp/router-dc-exact-token-budget.patch

COPY deploy/semantic-router/patches/0026-router-dc-compression-budget-convergence.patch /tmp/router-dc-compression-budget-convergence.patch
RUN git apply --check /tmp/router-dc-compression-budget-convergence.patch && \
    git apply /tmp/router-dc-compression-budget-convergence.patch

COPY deploy/semantic-router/patches/0027-prompt-compression-deterministic-ties.patch /tmp/prompt-compression-deterministic-ties.patch
RUN git apply --check /tmp/prompt-compression-deterministic-ties.patch && \
    git apply /tmp/prompt-compression-deterministic-ties.patch

COPY deploy/semantic-router/patches/0028-router-dc-stable-semantic-units.patch /tmp/router-dc-stable-semantic-units.patch
RUN git apply --check /tmp/router-dc-stable-semantic-units.patch && \
    git apply /tmp/router-dc-stable-semantic-units.patch

COPY deploy/semantic-router/patches/0029-router-dc-raw-ranking-evidence.patch /tmp/router-dc-raw-ranking-evidence.patch
RUN git apply --check /tmp/router-dc-raw-ranking-evidence.patch && \
    git apply /tmp/router-dc-raw-ranking-evidence.patch

COPY deploy/semantic-router/patches/0030-candidate-selection-facts.patch /tmp/candidate-selection-facts.patch
RUN git apply --check /tmp/candidate-selection-facts.patch && \
    git apply /tmp/candidate-selection-facts.patch

COPY deploy/semantic-router/patches/0031-router-dc-operational-tiebreak.patch /tmp/router-dc-operational-tiebreak.patch
RUN git apply --check /tmp/router-dc-operational-tiebreak.patch && \
    git apply /tmp/router-dc-operational-tiebreak.patch

COPY --from=runtime /usr/local/lib/libcandle_semantic_router.so /usr/local/lib/
COPY --from=runtime /usr/local/lib/libml_semantic_router.so /usr/local/lib/
COPY --from=runtime /usr/local/lib/libnlp_binding.so /usr/local/lib/
ENV LD_LIBRARY_PATH=/usr/local/lib

RUN mkdir -p candle-binding/target/release ml-binding/target/release nlp-binding/target/release && \
    cp /usr/local/lib/libcandle_semantic_router.so candle-binding/target/release/ && \
    cp /usr/local/lib/libml_semantic_router.so ml-binding/target/release/ && \
    cp /usr/local/lib/libnlp_binding.so nlp-binding/target/release/ && \
    rm -rf openvino-binding && \
    mkdir -p openvino-binding && \
    printf 'module github.com/vllm-project/semantic-router/openvino-binding\n\ngo 1.25.0\n' > openvino-binding/go.mod && \
    printf 'package openvino_binding\n' > openvino-binding/stub.go

WORKDIR /src/src/semantic-router
RUN --mount=type=cache,target=/go/pkg/mod \
    --mount=type=cache,target=/root/.cache/go-build \
	go test ./pkg/embedding && \
	go test ./pkg/promptcompression && \
	go test ./pkg/selection && \
    go test ./pkg/extproc -run 'TestBuildRouterDCSelectionConfig(PropagatesSemanticViewCompressionFromYAML|PropagatesOperationalTieBreakMargin|AllowsExplicitZeroDecisionMargin)' -count=1 && \
    go test ./pkg/extproc -run 'Test(BuildSelectionContextUsesCompleteCanonicalRequestForSemanticRouting|BuildSelectionContextUsesValidatedAutoScopeForSemanticCache|SemanticRoutingView)' -count=1 && \
    go test ./pkg/extproc -run TestResolveSelectionEmbeddingProviderUsesRemoteBackend -count=1 && \
    go test ./pkg/extproc -run 'Test(RouterDCSelectionFailuresDoNotChooseDefaultCandidate|RouterDCUnavailableSelectorDoesNotChooseDefaultCandidate|RouterDCInvalidOrMissingCandidatesDoNotChooseDefault|RouterDCDecisionWithoutModelRefsDoesNotUseGlobalDefault|DecisionEvaluationErrorResponseMapsRouterDCFailures)' -count=1 && \
    go test ./pkg/extproc -run 'Test(AutoRouteRejectsRequestsWithoutRoutingSemantics|AutoRouteWithoutSelectedRecipeFailsUnavailable|ExplicitPhysicalModelWithoutRoutingSemanticsRemainsPassthrough|RouterDCFastResponseWithoutValidModelDoesNotUseGlobalDefault|PerformDecisionEvaluationSelectsRecipeByEntrypoint|PerformDecisionEvaluationRecipesOnlyConfig|DecisionlessRecipeStaysIsolatedFromDefaultDecisions)' -count=1 && \
    go test ./pkg/extproc -run 'Test(FilterAutoAllowedModelRefs|PreferredAutoModel)' -count=1 && \
    go test ./pkg/extproc -run 'Test(WithAutoResponseStateScope|ResponseAPIStateScope)' -count=1 && \
    go test ./pkg/modelruntime -run 'Test(EmbeddingRuntimeTasksUseOnlyRemoteProviderWhenConfigured|PrepareRouterRuntimeFailsWhenRemoteEmbeddingProbeFails)' -count=1 && \
    go test ./pkg/extproc -run TestBuildResponseHeaderMutation_EmitsZeroDecisionConfidence -count=1 && \
    go test ./pkg/extproc -run 'Test(AutoSelectionOnlyRequiresInternalControls|CreateAutoSelectionResponseReturnsDecisionWithoutUpstreamBody|RecordSelectionRanking)' -count=1 && \
    go test ./pkg/extproc -run 'Test(ParseAutoSelectionFacts|SelectionFactsDoNotChangeSemanticRoutingInput|RouterLearningCannotOverwriteSelectionOnlyResult)' -count=1 && \
    go test ./pkg/extproc -run TestDeepSeekOfficial -count=1 && \
    go test ./pkg/responseapi && \
    go test ./pkg/responsestore && \
    go build -buildvcs=false -ldflags="-w -s" -o /router ./cmd

FROM runtime
COPY --from=builder /router /usr/local/bin/router
