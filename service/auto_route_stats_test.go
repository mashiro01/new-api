package service

import (
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestSummarizeAutoRouteShadowLogs(t *testing.T) {
	t.Parallel()

	records := []model.AutoRouteShadowLogMetadata{
		{Other: `{"admin_info":{"auto_route":{"virtual_model":"coding-auto","selected_candidate":"private-primary","semantic_shadow":{"status":"accepted","candidate":"private-primary","agrees":true,"category":"coding","decision":"agentic-coding","advice_version":"decision-map-v1","suggested_thinking_mode":"on","suggested_effort":"high","confidence":0.9,"latency_ms":10,"prompt_truncated":false}}}}`},
		{Other: `{"admin_info":{"auto_route":{"virtual_model":"coding-auto","semantic_shadow":{"status":"accepted","agrees":false,"confidence":0.7,"latency_ms":20,"prompt_truncated":true}}}}`},
		{Other: `{"admin_info":{"auto_route":{"virtual_model":"agent-auto","semantic_shadow":{"status":"timeout","agrees":null,"confidence":0,"latency_ms":30,"prompt_truncated":false}}}}`},
		{Other: `not-json`},
		{Other: `{"admin_info":{"auto_route":{"virtual_model":"coding-auto"}}}`},
		{Type: model.LogTypeError, RequestId: "retried-request", Other: `{"admin_info":{"auto_route":{"virtual_model":"coding-auto","semantic_shadow":{"status":"timeout","agrees":null,"confidence":0,"latency_ms":99,"prompt_truncated":false}}}}`},
		{Type: model.LogTypeConsume, RequestId: "retried-request", Other: `{"admin_info":{"auto_route":{"virtual_model":"coding-auto","semantic_shadow":{"status":"accepted","agrees":true,"confidence":0.8,"latency_ms":40,"prompt_truncated":false}}}}`},
	}

	stats := summarizeAutoRouteShadowLogs(records)

	assert.Equal(t, 7, stats.ScannedRecords)
	assert.Equal(t, 2, stats.MalformedRecords)
	assert.Equal(t, 4, stats.Total.Requests)
	assert.Equal(t, map[string]int{"accepted": 3, "timeout": 1}, stats.Total.StatusCounts)
	assert.Equal(t, 3, stats.Total.Accepted)
	assert.Equal(t, 0.75, stats.Total.AcceptanceRate)
	assert.Equal(t, 3, stats.Total.AgreementKnown)
	assert.Equal(t, 2, stats.Total.Agreements)
	assert.InDelta(t, 2.0/3.0, stats.Total.AgreementRate, 0.000001)
	assert.Equal(t, 3, stats.Total.ConfidenceSamples)
	assert.InDelta(t, 0.8, stats.Total.AverageConfidence, 0.000001)
	assert.Equal(t, 4, stats.Total.LatencySamples)
	assert.Equal(t, int64(20), stats.Total.P50LatencyMS)
	assert.Equal(t, int64(40), stats.Total.P95LatencyMS)
	assert.Equal(t, 1, stats.Total.PromptTruncated)
	assert.Equal(t, 1, stats.Total.Advice.Total.DecisionSamples)
	assert.Equal(t, 1, stats.Total.Advice.Total.Covered)
	assert.Equal(t, 1, stats.Total.Advice.Total.Executable)
	assert.Zero(t, stats.Total.Advice.Total.GatewaySamples, "legacy log fallback has no immutable gateway outcome")

	coding, ok := stats.ByVirtualModel["coding-auto"]
	require.True(t, ok)
	assert.Equal(t, 3, coding.Requests)
	assert.Equal(t, 1.0, coding.AcceptanceRate)

	encoded, err := common.Marshal(stats)
	require.NoError(t, err)
	assert.False(t, strings.Contains(string(encoded), "private-primary"))
	assert.False(t, strings.Contains(string(encoded), "candidate"))
	assert.False(t, strings.Contains(string(encoded), "channel_id"))
}

func TestSummarizeAutoRouteEvaluationsUsesImmutableLedgerFields(t *testing.T) {
	t.Parallel()
	evaluations := []model.AutoRouteEvaluationStatsMetadata{
		{VirtualModel: "coding-auto", RouterStatus: semanticStatusAccepted, SuggestedCandidate: "strong", PlannedCandidate: "strong", RouterConfidenceMicros: 900_000, RouterLatencyMs: 10},
		{VirtualModel: "coding-auto", RouterStatus: semanticStatusAccepted, SuggestedCandidate: "strong", PlannedCandidate: "cheap", RouterConfidenceMicros: 700_000, RouterLatencyMs: 20, RouterPromptTruncated: true},
		{VirtualModel: "agent-auto", RouterStatus: semanticStatusTimeout, RouterLatencyMs: 30},
	}

	stats, truncated := summarizeAutoRouteStats(evaluations, nil, 10)

	assert.False(t, truncated)
	assert.Equal(t, 3, stats.ScannedRecords)
	assert.Equal(t, 3, stats.Total.Requests)
	assert.Equal(t, 2, stats.Total.Accepted)
	assert.Equal(t, 2, stats.Total.AgreementKnown)
	assert.Equal(t, 1, stats.Total.Agreements)
	assert.Equal(t, int64(20), stats.Total.P50LatencyMS)
	assert.Equal(t, 1, stats.Total.PromptTruncated)
}

func TestSummarizeAutoRouteStatsEvaluationOverridesLogAndLogFillsGaps(t *testing.T) {
	t.Parallel()
	evaluations := []model.AutoRouteEvaluationStatsMetadata{
		{Id: 1, CreatedAt: 110, RequestId: "shared", VirtualModel: "coding-auto", RouterStatus: semanticStatusAccepted, SuggestedCandidate: "strong", PlannedCandidate: "strong", RouterConfidenceMicros: 900_000},
	}
	logs := []model.AutoRouteShadowLogMetadata{
		{Id: 2, CreatedAt: 120, Type: model.LogTypeConsume, RequestId: "shared", Other: `{"admin_info":{"auto_route":{"virtual_model":"coding-auto","semantic_shadow":{"status":"timeout","latency_ms":99}}}}`},
		{Id: 3, CreatedAt: 100, Type: model.LogTypeConsume, RequestId: "legacy", Other: `{"admin_info":{"auto_route":{"virtual_model":"agent-auto","semantic_shadow":{"status":"accepted","agrees":false,"confidence":0.6,"latency_ms":12}}}}`},
	}

	stats, truncated := summarizeAutoRouteStats(evaluations, logs, 10)

	assert.False(t, truncated)
	assert.Equal(t, 2, stats.ScannedRecords)
	assert.Equal(t, map[string]int{"accepted": 2}, stats.Total.StatusCounts)
	assert.Equal(t, 2, stats.Total.AgreementKnown)
	assert.Equal(t, 1, stats.Total.Agreements)
}

func TestSummarizeAutoRouteStatsReportsReliabilityStopLines(t *testing.T) {
	t.Parallel()
	fallbackIndex := 1
	evaluations := []model.AutoRouteEvaluationStatsMetadata{
		{Id: 1, CreatedAt: 100, RequestId: "fallback", VirtualModel: "coding-auto", GatewayOutcome: "succeeded",
			SuccessfulAttemptIndex: &fallbackIndex, AttemptCount: 2, Attempts: `[{"output_started":false},{"output_started":true}]`},
		{Id: 2, CreatedAt: 110, RequestId: "partial", VirtualModel: "coding-auto", GatewayOutcome: "failed", OutputStarted: true,
			AttemptCount: 1, Attempts: `[{"output_started":true}]`},
		{Id: 3, CreatedAt: 120, RequestId: "violation", VirtualModel: "coding-auto", GatewayOutcome: "failed", OutputStarted: true,
			AttemptCount: 2, Attempts: `[{"output_started":true},{"output_started":false}]`},
	}

	stats, truncated := summarizeAutoRouteStats(evaluations, nil, 10)

	assert.False(t, truncated)
	assert.Equal(t, 3, stats.Total.GatewaySamples)
	assert.Equal(t, 1, stats.Total.GatewaySuccesses)
	assert.Equal(t, 1, stats.Total.FallbackSuccesses)
	assert.Equal(t, 2, stats.Total.FailuresAfterOutput)
	assert.Equal(t, 1, stats.Total.RetryAfterOutput)
	assert.Zero(t, stats.Total.Requests, "deterministic-only routes are gateway samples, not semantic shadow samples")
}

func TestSummarizeAutoRouteStatsReportsAdviceReadinessWithoutPhysicalRoutes(t *testing.T) {
	t.Parallel()
	evaluations := []model.AutoRouteEvaluationStatsMetadata{
		{Id: 1, RequestId: "match", VirtualModel: "coding-auto", RouterStatus: semanticStatusAccepted,
			RouterDecision: "agentic-coding", RouterAdviceVersion: "decision-map-v1", RouterSuggestedThinking: "on", RouterSuggestedEffort: "high",
			RouterAdviceApplied: true, RouterAdviceApplyReason: "router_dc",
			SuggestedCandidate: "physical-a", ActualCandidate: "physical-a", GatewayOutcome: "succeeded"},
		{Id: 2, RequestId: "different", VirtualModel: "coding-auto", RouterStatus: semanticStatusAccepted,
			RouterDecision: "agentic-coding", RouterAdviceVersion: "decision-map-v1", RouterSuggestedThinking: "off", RouterSuggestedEffort: "low",
			SuggestedCandidate: "physical-a", ActualCandidate: "physical-b", GatewayOutcome: "succeeded"},
		{Id: 3, RequestId: "not-executable", VirtualModel: "coding-auto", RouterStatus: semanticStatusUnknownModel,
			RouterDecision: "long-context", RouterAdviceVersion: "decision-map-v1", RouterSuggestedThinking: "on", RouterSuggestedEffort: "high",
			GatewayOutcome: "succeeded"},
		{Id: 4, RequestId: "not-covered", VirtualModel: "coding-auto", RouterStatus: semanticStatusAccepted,
			RouterDecision: "simple-chat", SuggestedCandidate: "physical-c", ActualCandidate: "physical-c", GatewayOutcome: "succeeded"},
		{Id: 5, RequestId: "timeout", VirtualModel: "coding-auto", RouterStatus: semanticStatusTimeout,
			RouterDecision: "ignored", GatewayOutcome: "failed"},
	}

	stats, truncated := summarizeAutoRouteStats(evaluations, nil, 10)

	require.False(t, truncated)
	advice := stats.Total.Advice
	assert.Equal(t, 4, advice.Total.DecisionSamples)
	assert.Equal(t, 3, advice.Total.Covered)
	assert.InDelta(t, 0.75, advice.Total.CoverageRate, 0.000001)
	assert.Equal(t, 2, advice.Total.Executable)
	assert.InDelta(t, 2.0/3.0, advice.Total.ExecutableRate, 0.000001)
	assert.Equal(t, 1, advice.Total.Applied)
	assert.InDelta(t, 0.5, advice.Total.AppliedRate, 0.000001)
	assert.Equal(t, 2, advice.Total.GatewaySamples)
	assert.Equal(t, 2, advice.Total.GatewaySuccesses)
	assert.Equal(t, 1, advice.Total.AppliedGatewaySamples)
	assert.Equal(t, 1, advice.Total.AppliedSuccesses)
	assert.Equal(t, 1.0, advice.Total.AppliedSuccessRate)
	assert.Equal(t, 1, advice.Total.AppliedRouteKnown)
	assert.Equal(t, 1, advice.Total.AppliedRouteMatches)
	assert.Equal(t, 1.0, advice.Total.AppliedRouteMatchRate)
	assert.Equal(t, 2, advice.Total.ActualRouteKnown)
	assert.Equal(t, 1, advice.Total.ActualRouteMatches)
	assert.InDelta(t, 0.5, advice.Total.ActualRouteMatchRate, 0.000001)

	agentic := advice.ByDecision["agentic-coding"]
	assert.Equal(t, 2, agentic.DecisionSamples)
	assert.Equal(t, 2, agentic.Executable)
	assert.Equal(t, 1.0, agentic.GatewaySuccessRate)
	assert.Equal(t, 2, advice.ByThinkingMode["on"].DecisionSamples)
	assert.Equal(t, 2, advice.ByEffort["high"].DecisionSamples)

	encoded, err := common.Marshal(stats)
	require.NoError(t, err)
	assert.NotContains(t, string(encoded), "physical-a")
	assert.NotContains(t, string(encoded), "physical-b")
	assert.NotContains(t, string(encoded), "physical-c")
}
