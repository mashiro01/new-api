package service

import (
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relaykit/relayconvert/canonical"
	relaytypes "github.com/QuantumNous/new-api/relaykit/types"
	"github.com/QuantumNous/new-api/service/routeplan"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestAppendAutoRoutePlanKeepsPhysicalDetailsAdminOnly(t *testing.T) {
	t.Parallel()

	ctx, _ := gin.CreateTestContext(nil)
	agrees := false
	routeTotalMS := int64(12)
	selectionLatencyMS := int64(18)
	common.SetContextKey(ctx, constant.ContextKeyAutoRoutePlan, routeplan.AuditRecord{
		Plan: routeplan.Plan{
			VirtualModel: "coding-auto",
			Planner:      routeplan.DeterministicPlannerVersion,
			Selected: routeplan.Target{
				CandidateID: "primary",
				Model:       "secret-upstream-model",
				ChannelID:   10,
			},
			Runtime: map[string]routeplan.RuntimeSnapshot{
				"fallback": {Samples: 40, SuccessRateBPS: 9_800, P95E2EMS: 2_000},
			},
			Reason: routeplan.ReasonDefaultCandidate,
			Semantic: &routeplan.SemanticShadow{
				Status:                semanticStatusAccepted,
				CandidateID:           "fallback",
				Agrees:                &agrees,
				Category:              "coding",
				Decision:              "coding-agent",
				Complexity:            "needs_reasoning:hard",
				AdviceVersion:         "vsr-data-plane-v1",
				AdviceCategory:        "coding-complex",
				SuggestedThinkingMode: "on",
				SuggestedEffort:       "high",
				Applied:               true,
				ApplyReason:           "router_dc",
				Confidence:            0.91,
				LatencyMS:             12,
				ReplayID:              "replay-1",
				RankedCandidates: []routeplan.SemanticCandidateScore{
					{CandidateID: "fallback", Score: 0.91},
					{CandidateID: "primary", Score: 0.42},
				},
				OperationalDecision: &routeplan.OperationalDecision{
					Applied: true, Reason: "semantic_winner_dominated", SemanticWinner: "primary",
					SelectedModel: "fallback", Margin: 0.01, Shortlist: []string{"primary", "fallback"},
					ActiveDimensions: []string{"observed_p95_tpot_micros"},
				},
				Signals:      []routeplan.SemanticSignal{{Type: "domain", Name: "coding"}},
				MatchedRules: []string{"coding-rule"},
			},
			Rejections: []routeplan.Rejection{{
				CandidateID: "fallback",
				Reasons:     []routeplan.ReasonCode{routeplan.ReasonPrivacyUnsupported},
			}},
		},
		Requirements: routeplan.Requirements{
			InputTokens: 1_000, Tools: true, CacheRead: true, CacheWrite5m: true, VirtualCache: true,
		},
		RouteTotalLatencyMS: &routeTotalMS,
		SelectionLatencyMS:  &selectionLatencyMS,
	})
	adminInfo := map[string]interface{}{}

	AppendAutoRoutePlanAdminInfo(ctx, adminInfo)

	autoRoute, ok := adminInfo["auto_route"].(map[string]interface{})
	require.True(t, ok)
	assert.Equal(t, "coding-auto", autoRoute["virtual_model"])
	assert.Equal(t, "fallback", autoRoute["selected_candidate"])
	assert.Equal(t, routeplan.DeterministicPlannerVersion, autoRoute["planner"])
	assert.Equal(t, int64(12), autoRoute["route_total_ms"])
	assert.Equal(t, int64(18), autoRoute["selection_latency_ms"])
	assert.NotContains(t, autoRoute, "model")
	assert.NotContains(t, autoRoute, "channel_id")
	requirements, ok := autoRoute["requirements"].(map[string]interface{})
	require.True(t, ok)
	assert.Equal(t, true, requirements["cache_read"])
	assert.Equal(t, true, requirements["cache_write_5m"])
	assert.Equal(t, false, requirements["cache_write_1h"])
	assert.Equal(t, true, requirements["virtual_cache"])
	runtime, ok := autoRoute["selected_runtime"].(map[string]interface{})
	require.True(t, ok)
	assert.Equal(t, int64(40), runtime["samples"])
	assert.Equal(t, int64(9_800), runtime["success_rate_bps"])
	assert.Equal(t, int64(2_000), runtime["p95_e2e_ms"])
	semantic, ok := autoRoute["semantic_shadow"].(map[string]interface{})
	require.True(t, ok)
	assert.Equal(t, semanticStatusAccepted, semantic["status"])
	assert.Equal(t, "fallback", semantic["candidate"])
	assert.Equal(t, &agrees, semantic["agrees"])
	assert.Equal(t, "coding-agent", semantic["decision"])
	assert.Equal(t, "needs_reasoning:hard", semantic["complexity"])
	assert.Equal(t, "vsr-data-plane-v1", semantic["advice_version"])
	assert.Equal(t, "coding-complex", semantic["advice_category"])
	assert.Equal(t, "on", semantic["suggested_thinking_mode"])
	assert.Equal(t, "high", semantic["suggested_effort"])
	assert.Equal(t, true, semantic["advice_applied"])
	assert.Equal(t, "router_dc", semantic["advice_apply_reason"])
	assert.Equal(t, "replay-1", semantic["replay_id"])
	assert.Equal(t, int64(12), semantic["latency_ms"])
	assert.Equal(t, []routeplan.SemanticCandidateScore{
		{CandidateID: "fallback", Score: 0.91},
		{CandidateID: "primary", Score: 0.42},
	}, semantic["ranked_candidates"])
	assert.Equal(t, []routeplan.SemanticSignal{{Type: "domain", Name: "coding"}}, semantic["signals"])
	assert.Equal(t, []string{"coding-rule"}, semantic["matched_rules"])
	assert.Equal(t, &routeplan.OperationalDecision{
		Applied: true, Reason: "semantic_winner_dominated", SemanticWinner: "primary",
		SelectedModel: "fallback", Margin: 0.01, Shortlist: []string{"primary", "fallback"},
		ActiveDimensions: []string{"observed_p95_tpot_micros"},
	}, semantic["operational_decision"])
}

func TestAppendAutoRoutePlanOmitsUnavailableLatencyStages(t *testing.T) {
	t.Parallel()

	ctx, _ := gin.CreateTestContext(nil)
	common.SetContextKey(ctx, constant.ContextKeyAutoRoutePlan, routeplan.AuditRecord{Plan: routeplan.Plan{
		VirtualModel: "coding-auto",
		Semantic:     &routeplan.SemanticShadow{Status: semanticStatusAccepted},
	}})
	adminInfo := map[string]interface{}{}

	AppendAutoRoutePlanAdminInfo(ctx, adminInfo)

	autoRoute, ok := adminInfo["auto_route"].(map[string]interface{})
	require.True(t, ok)
	assert.NotContains(t, autoRoute, "route_total_ms")
	assert.NotContains(t, autoRoute, "selection_latency_ms")
	semantic, ok := autoRoute["semantic_shadow"].(map[string]interface{})
	require.True(t, ok)
	assert.NotContains(t, semantic, "latency_ms")
}

func TestGenerateTextOtherInfoKeepsAutoPhysicalDetailsAdminOnly(t *testing.T) {
	ctx, _ := gin.CreateTestContext(nil)
	common.SetContextKey(ctx, constant.ContextKeyAutoRoutePlan, routeplan.AuditRecord{Plan: routeplan.Plan{
		VirtualModel: "coding-auto", Planner: routeplan.DeterministicPlannerVersion,
	}})
	info := &relaycommon.RelayInfo{
		StartTime: time.Now(), FirstResponseTime: time.Now(),
		ChannelMeta:             &relaycommon.ChannelMeta{IsModelMapped: true, UpstreamModelName: "secret-physical-model"},
		RelayFormat:             relaytypes.RelayFormatOpenAIResponses,
		FinalRequestRelayFormat: relaytypes.RelayFormatClaude,
		RequestAttempts:         []relaycommon.RequestAttempt{{ProviderFamily: "anthropic", Dialect: "standard_claude"}},
	}
	other := GenerateTextOtherInfo(ctx, info, 1, 1, 1, 0, 0, 0, 1)
	assert.NotContains(t, other, "upstream_model_name")
	assert.NotContains(t, other, "request_attempts")
	assert.NotContains(t, other, "request_conversion")
	assert.NotContains(t, other, "claude")
	admin, ok := other["admin_info"].(map[string]interface{})
	require.True(t, ok)
	assert.Equal(t, "secret-physical-model", admin["upstream_model_name"])
	assert.Contains(t, admin, "request_attempts")
}

func TestGenerateTextOtherInfoAddsVirtualCacheEvidenceAdminOnly(t *testing.T) {
	ctx, _ := gin.CreateTestContext(nil)
	common.SetContextKey(ctx, constant.ContextKeyAutoRoutePlan, routeplan.AuditRecord{})
	now := time.Now()
	info := &relaycommon.RelayInfo{
		StartTime: now, FirstResponseTime: now, ChannelMeta: &relaycommon.ChannelMeta{},
		VirtualCacheDegraded: true,
		VirtualCacheQuote: &canonical.CacheQuote{
			PrefixHash: "tenant-hmac-prefix", Status: "degraded", TotalTokens: 2048,
		},
		RequestAttempts: []relaycommon.RequestAttempt{{
			Outcome: relaycommon.RequestAttemptOutcomeSuccess, CacheReadTokens: 512, CacheWriteTokens5m: 256,
		}},
	}

	other := GenerateTextOtherInfo(ctx, info, 1, 1, 1, 0, 0, 0, 1)
	assert.NotContains(t, other, "virtual_cache")
	admin, ok := other["admin_info"].(map[string]interface{})
	require.True(t, ok)
	evidence, ok := admin["virtual_cache"].(map[string]interface{})
	require.True(t, ok)
	assert.Equal(t, "degraded", evidence["status"])
	assert.EqualValues(t, 2048, evidence["total_tokens"])
	assert.Equal(t, true, evidence["degraded"])
	assert.EqualValues(t, 512, evidence["provider_read_tokens"])
	assert.EqualValues(t, 256, evidence["provider_write_tokens"])
}
