package service

import (
	"math"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	relaytypes "github.com/QuantumNous/new-api/relaykit/types"
	"github.com/QuantumNous/new-api/service/routeplan"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestSummarizeAutoRouteOperationalComparisonSeparatesAppliedAndControl(t *testing.T) {
	t.Parallel()
	appliedTTFTFast := int64(50)
	appliedTTFTSlow := int64(150)
	fallbackIndex := 1
	appliedRequirements, err := common.Marshal(routeplan.Requirements{
		Tools: true, StructuredOutput: true, CacheRead: true,
	})
	require.NoError(t, err)
	toolRequirements, err := common.Marshal(routeplan.Requirements{Tools: true})
	require.NoError(t, err)
	controlRequirements, err := common.Marshal(routeplan.Requirements{StructuredOutput: true})
	require.NoError(t, err)
	evaluations := []model.AutoRouteEvaluationStatsMetadata{
		{
			RouterStatus: semanticStatusAccepted, RouterDecision: "agent", RouterAdviceVersion: "vsr-data-plane-v1",
			RouterAdviceApplied: true, RouterAdviceApplyReason: "router_dc",
			SuggestedCandidate: "quality", GatewayOutcome: "succeeded", DurationMs: 100, FirstResponseMs: &appliedTTFTFast,
			AttemptCount: 2, SuccessfulAttemptIndex: &fallbackIndex, Attempts: `[{"transport_calls":1},{"transport_calls":1}]`,
			Requirements: string(appliedRequirements),
		},
		{
			RouterStatus: semanticStatusAccepted, RouterDecision: "agent", RouterAdviceVersion: "vsr-data-plane-v1",
			RouterAdviceApplied: true, RouterAdviceApplyReason: "router_dc",
			SuggestedCandidate: "quality", GatewayOutcome: "failed", DurationMs: 300, FirstResponseMs: &appliedTTFTSlow,
			AttemptCount: 1, Attempts: `[{"transport_calls":2}]`, Requirements: string(toolRequirements),
		},
		{
			RouterStatus: semanticStatusAccepted, RouterDecision: "agent", RouterAdviceVersion: "vsr-data-plane-v1",
			RouterAdviceApplyReason: semanticAdviceApplyReasonShadow, SuggestedCandidate: "quality",
			GatewayOutcome: "succeeded", DurationMs: 200, AttemptCount: 1, Attempts: `[{"transport_calls":1}]`,
			Requirements: string(controlRequirements),
		},
		{
			RouterStatus: semanticStatusAccepted, RouterDecision: "agent", RouterAdviceVersion: "vsr-data-plane-v1",
			RouterAdviceApplyReason: "explicit_controls", SuggestedCandidate: "quality",
			GatewayOutcome: "succeeded", DurationMs: 1, AttemptCount: 1, Attempts: "[]", Requirements: `{}`,
		},
	}

	comparison := summarizeAutoRouteOperationalComparison(evaluations)

	assert.Equal(t, autoRouteOperationalEvidenceInconclusive, comparison.CostStatus)
	assert.Equal(t, autoRouteOperationalEvidenceInconclusive, comparison.CacheHitStatus)
	assert.Equal(t, 2, comparison.Applied.Samples)
	assert.Equal(t, 1, comparison.Applied.GatewaySuccesses)
	assert.Equal(t, 0.5, comparison.Applied.GatewaySuccessRate)
	assert.Equal(t, 2, comparison.Applied.DurationSamples)
	assert.Equal(t, int64(100), comparison.Applied.P50DurationMS)
	assert.Equal(t, int64(300), comparison.Applied.P95DurationMS)
	assert.Equal(t, int64(300), comparison.Applied.P99DurationMS)
	assert.Equal(t, 2, comparison.Applied.TTFTSamples)
	assert.Equal(t, int64(50), comparison.Applied.P50TTFTMS)
	assert.Equal(t, int64(150), comparison.Applied.P95TTFTMS)
	assert.Equal(t, 1, comparison.Applied.FallbackRequests)
	assert.Equal(t, 0.5, comparison.Applied.FallbackRate)
	assert.Equal(t, 1, comparison.Applied.AdditionalAttempts)
	assert.Equal(t, 1, comparison.Applied.TransportRetryRequests)
	assert.Equal(t, 0.5, comparison.Applied.TransportRetryRate)
	assert.Equal(t, 2, comparison.Applied.ToolRequestSamples)
	assert.Equal(t, 0.5, comparison.Applied.ToolRequestGatewaySuccessRate)
	assert.Equal(t, 1, comparison.Applied.StructuredRequestSamples)
	assert.Equal(t, 1.0, comparison.Applied.StructuredRequestGatewaySuccessRate)
	assert.Equal(t, 1, comparison.Applied.CacheRequestSamples)
	assert.Equal(t, 1, comparison.Control.Samples)
	assert.Equal(t, 1.0, comparison.Control.GatewaySuccessRate)
	assert.Equal(t, int64(200), comparison.Control.P99DurationMS)
	assert.Zero(t, comparison.Control.TTFTSamples)
}

func TestSummarizeAutoRouteOperationalComparisonMarksMalformedMetadata(t *testing.T) {
	t.Parallel()
	comparison := summarizeAutoRouteOperationalComparison([]model.AutoRouteEvaluationStatsMetadata{{
		RouterStatus: semanticStatusAccepted, RouterDecision: "agent", RouterAdviceVersion: "vsr-data-plane-v1",
		RouterAdviceApplyReason: semanticAdviceApplyReasonShadow, SuggestedCandidate: "quality",
		GatewayOutcome: "succeeded", DurationMs: 10, RouterLatencyMs: -1,
		Attempts: "not-json", Requirements: "not-json",
	}})

	assert.Equal(t, 1, comparison.Control.Samples)
	assert.Equal(t, 1, comparison.Control.MalformedAttempts)
	assert.Equal(t, 1, comparison.Control.MalformedRequirements)
	assert.Equal(t, 1, comparison.Control.RouterEfficiency.AnomalousLatencySamples)
	assert.Zero(t, comparison.Control.ToolRequestSamples)
}

func TestSummarizeAutoRouteOperationalComparisonSegmentsBoundedRequestDimensions(t *testing.T) {
	t.Parallel()
	appliedTTFT := int64(50)
	fallbackIndex := 1
	highRequirements, err := common.Marshal(routeplan.Requirements{
		Tools: true, StructuredOutput: true, CacheRead: true,
		ThinkingMode: "on", ResolvedEffort: "high",
	})
	require.NoError(t, err)
	unknownRequirements, err := common.Marshal(routeplan.Requirements{
		ThinkingMode: "private-thinking-value", ResolvedEffort: "private-effort-value",
	})
	require.NoError(t, err)

	comparison := summarizeAutoRouteOperationalComparison([]model.AutoRouteEvaluationStatsMetadata{
		{RequestId: "applied-high", IngressProtocol: string(relaytypes.RelayFormatOpenAIResponses),
			RouterStatus: semanticStatusAccepted, RouterDecision: "agent",
			RouterAdviceVersion: "vsr-data-plane-v1", SuggestedCandidate: "quality",
			RouterAdviceApplied: true, GatewayOutcome: "succeeded", DurationMs: 100,
			FirstResponseMs: &appliedTTFT, SuccessfulAttemptIndex: &fallbackIndex,
			Attempts: `[{"transport_calls":1}]`, Requirements: string(highRequirements)},
		{RequestId: "control-high", IngressProtocol: string(relaytypes.RelayFormatClaude),
			RouterStatus: semanticStatusAccepted, RouterDecision: "agent",
			RouterAdviceVersion: "vsr-data-plane-v1", SuggestedCandidate: "quality",
			RouterAdviceApplyReason: semanticAdviceApplyReasonShadow, GatewayOutcome: "failed", DurationMs: 200,
			Attempts: `[{"transport_calls":2}]`, Requirements: string(highRequirements)},
		{RequestId: "applied-other", IngressProtocol: "private-protocol-value",
			RouterStatus: semanticStatusAccepted, RouterDecision: "agent",
			RouterAdviceVersion: "vsr-data-plane-v1", SuggestedCandidate: "quality",
			RouterAdviceApplied: true, GatewayOutcome: "succeeded", DurationMs: 300,
			Attempts: `[]`, Requirements: string(unknownRequirements)},
	})

	require.Len(t, comparison.Segments, 13)
	segments := make(map[string]AutoRouteOperationalSegment, len(comparison.Segments))
	for _, segment := range comparison.Segments {
		segments[segment.Dimension+":"+segment.Value] = segment
	}
	high := segments["effort:high"]
	assert.Equal(t, 1, high.Applied.Samples)
	assert.Equal(t, 1.0, high.Applied.GatewaySuccessRate)
	assert.Equal(t, int64(100), high.Applied.P95DurationMS)
	assert.Equal(t, 1, high.Applied.TTFTSamples)
	assert.Equal(t, int64(50), high.Applied.P95TTFTMS)
	assert.Equal(t, 1.0, high.Applied.FallbackRate)
	assert.Equal(t, 1, high.Control.Samples)
	assert.Zero(t, high.Control.GatewaySuccessRate)
	assert.Equal(t, 1.0, high.Control.TransportRetryRate)
	assert.Equal(t, 1, segments["thinking:other"].Applied.Samples)
	assert.Equal(t, 1, segments["cache:none"].Applied.Samples)
	assert.Equal(t, 1, segments["cache:read"].Control.Samples)
	assert.Equal(t, 1, segments["ingress_protocol:openai_responses"].Applied.Samples)
	assert.Equal(t, 1, segments["ingress_protocol:claude"].Control.Samples)
	assert.Equal(t, 1, segments["ingress_protocol:other"].Applied.Samples)

	encoded, err := common.Marshal(comparison.Segments)
	require.NoError(t, err)
	assert.NotContains(t, string(encoded), "private-thinking-value")
	assert.NotContains(t, string(encoded), "private-effort-value")
	assert.NotContains(t, string(encoded), "private-protocol-value")
}

func TestSummarizeAutoRouteOperationalComparisonUsesSettledAndReconciledEvidence(t *testing.T) {
	t.Parallel()
	cacheRequirements, err := common.Marshal(routeplan.Requirements{
		InputTokens: 600, MaxOutputTokens: 400, CacheRead: true, CacheWrite5m: true,
	})
	require.NoError(t, err)
	evaluations := []model.AutoRouteEvaluationStatsMetadata{
		{RequestId: "applied", RouterStatus: semanticStatusAccepted, RouterDecision: "agent",
			RouterAdviceVersion: "vsr-data-plane-v1", SuggestedCandidate: "quality",
			RouterAdviceApplied: true, RouterAdviceApplyReason: "router_dc",
			GatewayOutcome: "succeeded", RouterLatencyMs: 20, DurationMs: 200,
			Attempts: "[]", Requirements: string(cacheRequirements)},
		{RequestId: "control", RouterStatus: semanticStatusAccepted, RouterDecision: "agent",
			RouterAdviceVersion: "vsr-data-plane-v1", SuggestedCandidate: "quality",
			RouterAdviceApplyReason: semanticAdviceApplyReasonShadow,
			GatewayOutcome:          "succeeded", RouterLatencyMs: 10, DurationMs: 100,
			Attempts: "[]", Requirements: string(cacheRequirements)},
	}
	authoritativeOther := `{"input_tokens_total":950,"cache_tokens":40,"cache_write_tokens":999,"cache_creation_tokens":888,"cache_creation_tokens_5m":20,"cache_creation_tokens_1h":30,"admin_info":{"usage_billing_path":"upstream"}}`
	estimatedOther := `{"cache_tokens":10,"admin_info":{"usage_billing_path":"billing-usage-openai-estimated"}}`
	appliedPayload, err := common.Marshal(model.Log{
		RequestId: "applied", PromptTokens: 900, CompletionTokens: 100, Other: authoritativeOther,
	})
	require.NoError(t, err)
	controlPayload, err := common.Marshal(model.Log{RequestId: "control", Other: estimatedOther})
	require.NoError(t, err)
	evidence := autoRouteOperationalEvidence{
		contextWindowTokens: 2000,
		billing: []model.BillingRequestEvidence{
			{RequestId: "applied", ActualQuota: 700, Status: model.BillingLedgerStatusSettled},
			{RequestId: "control", ActualQuota: 500, Status: model.BillingLedgerStatusSettled},
		},
		supplier: []model.SupplierRequestEvidence{
			{RequestId: "applied", AttemptIndex: 0, WasDispatched: true, ReconciledCostMicros: 30,
				Currency: "USD", ReconciliationStatus: model.SupplierReconciliationMatched, ReconciledAt: 1},
			{RequestId: "applied", AttemptIndex: 1, WasDispatched: true, ReconciledCostMicros: 20,
				Currency: "USD", ReconciliationStatus: model.SupplierReconciliationMismatch, ReconciledAt: 1},
			{RequestId: "applied", AttemptIndex: 2, WasDispatched: true, ReconciledCostMicros: 7,
				Currency: "EUR", ReconciliationStatus: model.SupplierReconciliationMatched, ReconciledAt: 1},
			{RequestId: "control", AttemptIndex: 0, WasDispatched: true,
				Currency: "USD", ReconciliationStatus: model.SupplierReconciliationPending},
		},
		usage: []model.BillingLogUsageEvidence{
			{RequestId: "applied", Payload: string(appliedPayload)},
			{RequestId: "control", Payload: string(controlPayload)},
		},
	}

	comparison := summarizeAutoRouteOperationalComparisonWithEvidence(evaluations, evidence)

	assert.Equal(t, autoRouteOperationalEvidencePartial, comparison.CostStatus)
	assert.Equal(t, autoRouteOperationalEvidencePartial, comparison.CacheHitStatus)
	assert.Equal(t, autoRouteOperationalEvidenceMeasured, comparison.Applied.CustomerCharge.Status)
	assert.Equal(t, int64(700), comparison.Applied.CustomerCharge.ActualQuota)
	assert.Equal(t, autoRouteOperationalEvidenceMeasured, comparison.Applied.SupplierCost.Status)
	assert.Equal(t, 1, comparison.Applied.SupplierCost.FullyReconciledRequests)
	assert.Equal(t, 1, comparison.Applied.SupplierCost.MismatchRequests)
	assert.Equal(t, []AutoRouteCostTotal{
		{Currency: "EUR", CostMicros: 7},
		{Currency: "USD", CostMicros: 50},
	}, comparison.Applied.SupplierCost.Totals)
	assert.Equal(t, autoRouteOperationalEvidenceInconclusive, comparison.Control.SupplierCost.Status)
	assert.Equal(t, autoRouteOperationalEvidenceMeasured, comparison.Applied.CacheUsage.Status)
	assert.Equal(t, int64(40), comparison.Applied.CacheUsage.ReadTokens)
	assert.Equal(t, int64(50), comparison.Applied.CacheUsage.WriteTokens)
	assert.Equal(t, 1.0, comparison.Applied.CacheUsage.ReadHitRate)
	assert.Equal(t, autoRouteOperationalEvidenceInconclusive, comparison.Control.CacheUsage.Status)
	assert.Equal(t, 1, comparison.Control.CacheUsage.EstimatedOrLocalSamples)
	assert.Equal(t, autoRouteOperationalEvidenceMeasured, comparison.Applied.ContextEfficiency.Status)
	assert.Equal(t, int64(2000), comparison.Applied.ContextEfficiency.ContractWindowTokens)
	assert.Equal(t, int64(1000), comparison.Applied.ContextEfficiency.PeakReservedTokens)
	assert.Equal(t, 0.5, comparison.Applied.ContextEfficiency.PeakReservationUtilization)
	assert.Equal(t, int64(1050), comparison.Applied.ContextEfficiency.ActualInputTokens+comparison.Applied.ContextEfficiency.ActualOutputTokens)
	assert.Equal(t, 0.525, comparison.Applied.ContextEfficiency.MeanContextUtilization)
	assert.Equal(t, 0.25, comparison.Applied.ContextEfficiency.OutputLimitUtilization)
	assert.Equal(t, 20, int(comparison.Applied.RouterEfficiency.P50LatencyMS))
	assert.Equal(t, 1, comparison.Applied.RouterEfficiency.CriticalPathSamples)
	assert.Equal(t, 0.1, comparison.Applied.RouterEfficiency.MeanCriticalPathShare)
	assert.Zero(t, comparison.Control.RouterEfficiency.CriticalPathSamples)
	assert.Equal(t, autoRouteOperationalEvidenceInconclusive, comparison.Control.ContextEfficiency.Status)
	assert.Equal(t, 1, comparison.Control.ContextEfficiency.EstimatedOrLocalSamples)
}

func TestSummarizeAutoRouteOperationalComparisonRejectsUnknownCacheEvidencePath(t *testing.T) {
	t.Parallel()
	cacheRequirements, err := common.Marshal(routeplan.Requirements{CacheRead: true})
	require.NoError(t, err)
	payload, err := common.Marshal(model.Log{
		RequestId: "applied",
		Other:     `{"cache_tokens":40,"admin_info":{"usage_billing_path":"untrusted-custom-path"}}`,
	})
	require.NoError(t, err)

	comparison := summarizeAutoRouteOperationalComparisonWithEvidence([]model.AutoRouteEvaluationStatsMetadata{{
		RequestId: "applied", RouterStatus: semanticStatusAccepted, RouterDecision: "agent",
		RouterAdviceVersion: "vsr-data-plane-v1", SuggestedCandidate: "quality",
		RouterAdviceApplied: true, Attempts: "[]", Requirements: string(cacheRequirements),
	}}, autoRouteOperationalEvidence{usage: []model.BillingLogUsageEvidence{{
		RequestId: "applied", Payload: string(payload),
	}}})

	assert.Equal(t, autoRouteOperationalEvidenceInconclusive, comparison.Applied.CacheUsage.Status)
	assert.Equal(t, 1, comparison.Applied.CacheUsage.MalformedUsageSnapshots)
	assert.Zero(t, comparison.Applied.CacheUsage.AuthoritativeSamples)
	assert.Equal(t, 1, comparison.Applied.ContextEfficiency.MalformedUsageSnapshots)
}

func TestSummarizeAutoRouteOperationalComparisonReconstructsAnthropicContextUsage(t *testing.T) {
	t.Parallel()
	requirements, err := common.Marshal(routeplan.Requirements{
		InputTokens: 60, MaxOutputTokens: 20, CacheRead: true,
	})
	require.NoError(t, err)
	payload, err := common.Marshal(model.Log{
		RequestId: "applied", PromptTokens: 30, CompletionTokens: 25,
		Other: `{"cache_tokens":20,"cache_creation_tokens":5,"usage_semantic":"anthropic","admin_info":{"usage_billing_path":"billing-usage-anthropic"}}`,
	})
	require.NoError(t, err)

	comparison := summarizeAutoRouteOperationalComparisonWithEvidence([]model.AutoRouteEvaluationStatsMetadata{{
		RequestId: "applied", RouterStatus: semanticStatusAccepted, RouterDecision: "agent",
		RouterAdviceVersion: "vsr-data-plane-v1", SuggestedCandidate: "quality",
		RouterAdviceApplied: true, RouterLatencyMs: 5, DurationMs: 50,
		Attempts: "[]", Requirements: string(requirements),
	}}, autoRouteOperationalEvidence{
		contextWindowTokens: 75,
		usage:               []model.BillingLogUsageEvidence{{RequestId: "applied", Payload: string(payload)}},
	})

	contextEfficiency := comparison.Applied.ContextEfficiency
	assert.Equal(t, autoRouteOperationalEvidenceMeasured, contextEfficiency.Status)
	assert.Equal(t, int64(55), contextEfficiency.ActualInputTokens)
	assert.Equal(t, int64(25), contextEfficiency.ActualOutputTokens)
	assert.Equal(t, 1, contextEfficiency.ReservationLimitViolations)
	assert.Equal(t, 1, contextEfficiency.ContextLimitViolations)
	assert.Equal(t, 1, contextEfficiency.OutputLimitViolations)
	assert.InDelta(t, float64(80)/75, contextEfficiency.MeanContextUtilization, 0.000001)
	assert.Equal(t, 1, comparison.Applied.CacheUsage.ReadHitRequests)
}

func TestSummarizeAutoRouteOperationalComparisonSaturatesSupplierCostEvidence(t *testing.T) {
	t.Parallel()
	evaluations := []model.AutoRouteEvaluationStatsMetadata{
		{RequestId: "one", RouterStatus: semanticStatusAccepted, RouterDecision: "agent",
			RouterAdviceVersion: "vsr-data-plane-v1", SuggestedCandidate: "quality",
			RouterAdviceApplied: true, Attempts: "[]", Requirements: `{}`},
		{RequestId: "two", RouterStatus: semanticStatusAccepted, RouterDecision: "agent",
			RouterAdviceVersion: "vsr-data-plane-v1", SuggestedCandidate: "quality",
			RouterAdviceApplied: true, Attempts: "[]", Requirements: `{}`},
	}
	evidence := autoRouteOperationalEvidence{
		billing: []model.BillingRequestEvidence{
			{RequestId: "one", ActualQuota: math.MaxInt64, Status: model.BillingLedgerStatusSettled},
			{RequestId: "two", ActualQuota: 1, Status: model.BillingLedgerStatusSettled},
		},
		supplier: []model.SupplierRequestEvidence{
			{RequestId: "one", WasDispatched: true, ReconciledCostMicros: math.MaxInt64,
				Currency: "USD", ReconciliationStatus: model.SupplierReconciliationMatched, ReconciledAt: 1},
			{RequestId: "two", WasDispatched: true, ReconciledCostMicros: 1,
				Currency: "USD", ReconciliationStatus: model.SupplierReconciliationMatched, ReconciledAt: 1},
		},
	}

	comparison := summarizeAutoRouteOperationalComparisonWithEvidence(evaluations, evidence)

	assert.Equal(t, autoRouteOperationalEvidencePartial, comparison.Applied.SupplierCost.Status)
	assert.Equal(t, 1, comparison.Applied.SupplierCost.AnomalousAttempts)
	assert.Equal(t, []AutoRouteCostTotal{{Currency: "USD", CostMicros: math.MaxInt64}}, comparison.Applied.SupplierCost.Totals)
	assert.Equal(t, autoRouteOperationalEvidencePartial, comparison.Applied.CustomerCharge.Status)
	assert.Equal(t, int64(math.MaxInt64), comparison.Applied.CustomerCharge.ActualQuota)
	assert.Equal(t, 1, comparison.Applied.CustomerCharge.AnomalousLedgers)
}
