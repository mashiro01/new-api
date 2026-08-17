package service

import (
	"context"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	relaytypes "github.com/QuantumNous/new-api/relaykit/types"
	"github.com/QuantumNous/new-api/service/routeplan"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestRecordAutoRouteEvaluationUsesActualFallback(t *testing.T) {
	db := setupAutoChannelTestDB(t)
	require.NoError(t, db.AutoMigrate(&model.AutoRouteEvaluation{}))
	ctx, _ := gin.CreateTestContext(httptest.NewRecorder())
	ctx.Request = httptest.NewRequest("POST", "/v1/responses", nil)
	ctx.Request.Header.Set(common.EvaluationExperimentIdKey, "gate-c.codex:10-rounds")
	common.SetContextKey(ctx, constant.ContextKeyAutoRoutePlan, routeplan.AuditRecord{Plan: routeplan.Plan{
		VirtualModel: "coding-auto", Planner: routeplan.DeterministicPlannerVersion,
		Selected:  routeplan.Target{CandidateID: "primary"},
		Fallbacks: []routeplan.Target{{CandidateID: "fallback"}},
	}})
	now := time.Now()
	info := &relaycommon.RelayInfo{
		RequestId: "evaluation-fallback", RelayFormat: relaytypes.RelayFormatOpenAIResponses,
		StartTime: now.Add(-time.Second), FirstResponseTime: now.Add(-500 * time.Millisecond), IsStream: true,
		RequestAttempts: []relaycommon.RequestAttempt{
			{AttemptIndex: 0, CandidateID: "primary", Outcome: relaycommon.RequestAttemptOutcomeTransportFailure},
			{AttemptIndex: 1, CandidateID: "fallback", Outcome: relaycommon.RequestAttemptOutcomeSuccess, OutputStarted: true},
		},
	}
	require.NoError(t, RecordAutoRouteEvaluation(ctx, info, nil))
	var stored model.AutoRouteEvaluation
	require.NoError(t, db.Where("request_id = ?", info.RequestId).First(&stored).Error)
	assert.Equal(t, "primary", stored.PlannedCandidate)
	assert.Equal(t, "gate-c.codex:10-rounds", stored.ExperimentId)
	assert.Equal(t, "fallback", stored.ActualCandidate)
	require.NotNil(t, stored.SuccessfulAttemptIndex)
	assert.Equal(t, 1, *stored.SuccessfulAttemptIndex)
	assert.Equal(t, "succeeded", stored.GatewayOutcome)
	assert.True(t, stored.OutputStarted)
	require.NotNil(t, stored.FirstResponseMs)
	assert.Equal(t, int64(500), *stored.FirstResponseMs)
}

func TestRecordAutoRouteEvaluationIgnoresInvalidExperimentId(t *testing.T) {
	db := setupAutoChannelTestDB(t)
	require.NoError(t, db.AutoMigrate(&model.AutoRouteEvaluation{}))
	ctx, _ := gin.CreateTestContext(httptest.NewRecorder())
	ctx.Request = httptest.NewRequest("POST", "/v1/responses", nil)
	ctx.Request.Header.Set(common.EvaluationExperimentIdKey, "invalid experiment\nmetadata")
	common.SetContextKey(ctx, constant.ContextKeyAutoRoutePlan, routeplan.AuditRecord{Plan: routeplan.Plan{
		VirtualModel: "coding-auto", Planner: routeplan.DeterministicPlannerVersion,
		Selected: routeplan.Target{CandidateID: "primary"},
	}})
	info := &relaycommon.RelayInfo{
		RequestId: "evaluation-invalid-experiment", RelayFormat: relaytypes.RelayFormatOpenAIResponses,
		StartTime: time.Now(),
	}

	require.NoError(t, RecordAutoRouteEvaluation(ctx, info, nil))
	var stored model.AutoRouteEvaluation
	require.NoError(t, db.Where("request_id = ?", info.RequestId).First(&stored).Error)
	assert.Empty(t, stored.ExperimentId)
}

func TestRecordAutoRouteEvaluationKeepsSemanticChoiceSeparateFromFallbackResult(t *testing.T) {
	db := setupAutoChannelTestDB(t)
	require.NoError(t, db.AutoMigrate(&model.AutoRouteEvaluation{}))
	ctx, _ := gin.CreateTestContext(httptest.NewRecorder())
	ctx.Request = httptest.NewRequest("POST", "/v1/responses", nil)
	common.SetContextKey(ctx, constant.ContextKeyAutoRoutePlan, routeplan.AuditRecord{Plan: routeplan.Plan{
		VirtualModel: "coding-auto", Planner: "vllm-semantic-router",
		Selected: routeplan.Target{CandidateID: "semantic-choice"},
		Semantic: &routeplan.SemanticShadow{Status: "accepted", CandidateID: "semantic-choice", Applied: true},
	}})
	info := &relaycommon.RelayInfo{
		RequestId: "semantic-fallback", RelayFormat: relaytypes.RelayFormatOpenAIResponses, StartTime: time.Now(),
		RequestAttempts: []relaycommon.RequestAttempt{
			{AttemptIndex: 0, CandidateID: "semantic-choice", Outcome: relaycommon.RequestAttemptOutcomeTransportFailure},
			{AttemptIndex: 1, CandidateID: "fallback", Outcome: relaycommon.RequestAttemptOutcomeSuccess},
		},
	}

	require.NoError(t, RecordAutoRouteEvaluation(ctx, info, nil))
	var stored model.AutoRouteEvaluation
	require.NoError(t, db.Where("request_id = ?", info.RequestId).First(&stored).Error)
	assert.Equal(t, "semantic-choice", stored.SuggestedCandidate)
	assert.Equal(t, "semantic-choice", stored.PlannedCandidate)
	assert.Equal(t, "fallback", stored.ActualCandidate)
}

func TestRecordAutoRouteEvaluationPersistsPlanningFailure(t *testing.T) {
	db := setupAutoChannelTestDB(t)
	require.NoError(t, db.AutoMigrate(&model.AutoRouteEvaluation{}))
	ctx, _ := gin.CreateTestContext(httptest.NewRecorder())
	ctx.Request = httptest.NewRequest("POST", "/v1/responses", nil)
	common.SetContextKey(ctx, constant.ContextKeyAutoRoutePlan, routeplan.AuditRecord{
		Plan: routeplan.Plan{VirtualModel: "coding-auto"}, ErrorCode: "kill_switch",
	})
	info := &relaycommon.RelayInfo{RequestId: "planning-failure", RelayFormat: relaytypes.RelayFormatOpenAIResponses, StartTime: time.Now()}
	relayErr := relaytypes.NewOpenAIError(assert.AnError, relaytypes.ErrorCodeNoCompatibleChannel, 503)

	require.NoError(t, RecordAutoRouteEvaluation(ctx, info, relayErr))

	var stored model.AutoRouteEvaluation
	require.NoError(t, db.Where("request_id = ?", info.RequestId).First(&stored).Error)
	assert.Equal(t, "coding-auto", stored.VirtualModel)
	assert.Equal(t, "failed", stored.GatewayOutcome)
	assert.Zero(t, stored.AttemptCount)
	assert.Equal(t, 503, stored.HttpStatus)
}

func TestRecordAutoRouteEvaluationClassifiesClientCancellation(t *testing.T) {
	db := setupAutoChannelTestDB(t)
	require.NoError(t, db.AutoMigrate(&model.AutoRouteEvaluation{}))
	ctx, _ := gin.CreateTestContext(httptest.NewRecorder())
	ctx.Request = httptest.NewRequest("POST", "/v1/messages", nil)
	common.SetContextKey(ctx, constant.ContextKeyAutoRoutePlan, routeplan.AuditRecord{Plan: routeplan.Plan{
		VirtualModel: "coding-auto", Planner: routeplan.DeterministicPlannerVersion,
		Selected: routeplan.Target{CandidateID: "primary"},
	}})
	info := &relaycommon.RelayInfo{
		RequestId: "evaluation-client-canceled", RelayFormat: relaytypes.RelayFormatClaude, StartTime: time.Now(),
		RequestAttempts: []relaycommon.RequestAttempt{{
			AttemptIndex: 0, CandidateID: "primary", Outcome: relaycommon.RequestAttemptOutcomeCanceled, TransportCalls: 1,
		}},
	}
	relayErr := relaytypes.NewErrorWithStatusCode(context.Canceled, relaytypes.ErrorCodeClientCanceled, 499)

	require.NoError(t, RecordAutoRouteEvaluation(ctx, info, relayErr))

	var stored model.AutoRouteEvaluation
	require.NoError(t, db.Where("request_id = ?", info.RequestId).First(&stored).Error)
	assert.Equal(t, "canceled", stored.GatewayOutcome)
	assert.Equal(t, string(relaytypes.ErrorCodeClientCanceled), stored.ErrorCode)
	assert.Equal(t, 499, stored.HttpStatus)
	assert.Empty(t, stored.ActualCandidate)
	assert.Nil(t, stored.SuccessfulAttemptIndex)
}

func TestRecordAutoRouteEvaluationCollectsConcurrentSemanticShadow(t *testing.T) {
	db := setupAutoChannelTestDB(t)
	require.NoError(t, db.AutoMigrate(&model.AutoRouteEvaluation{}))
	ctx, _ := gin.CreateTestContext(httptest.NewRecorder())
	ctx.Request = httptest.NewRequest("POST", "/v1/responses", nil)
	common.SetContextKey(ctx, constant.ContextKeyAutoRoutePlan, routeplan.AuditRecord{Plan: routeplan.Plan{
		VirtualModel: "coding-auto", Planner: routeplan.DeterministicPlannerVersion,
		SemanticConfigHash: "router-policy",
		Selected:           routeplan.Target{CandidateID: "primary"},
		Semantic: &routeplan.SemanticShadow{
			Status: semanticStatusAccepted, CandidateID: "quality", Category: "coding", Decision: "coding-agent",
			Complexity: "needs_reasoning:hard", Confidence: 0.9, ReplayID: "replay-1",
			AdviceVersion: "vsr-data-plane-v1", AdviceCategory: "coding-complex",
			SuggestedThinkingMode: "on", SuggestedEffort: "high", Applied: true, ApplyReason: "router_dc",
			Signals: []routeplan.SemanticSignal{{Type: "domain", Name: "coding"}}, MatchedRules: []string{"coding-rule"},
		},
	}})
	info := &relaycommon.RelayInfo{RequestId: "semantic-concurrent", RelayFormat: relaytypes.RelayFormatOpenAIResponses, StartTime: time.Now()}

	require.NoError(t, RecordAutoRouteEvaluation(ctx, info, nil))
	var stored model.AutoRouteEvaluation
	require.NoError(t, db.Where("request_id = ?", info.RequestId).First(&stored).Error)
	assert.Equal(t, semanticStatusAccepted, stored.RouterStatus)
	assert.Equal(t, "quality", stored.SuggestedCandidate)
	assert.Equal(t, "coding-agent", stored.RouterDecision)
	assert.Equal(t, "needs_reasoning:hard", stored.RouterComplexity)
	assert.Equal(t, "vsr-data-plane-v1", stored.RouterAdviceVersion)
	assert.Equal(t, "coding-complex", stored.RouterAdviceCategory)
	assert.Equal(t, "on", stored.RouterSuggestedThinking)
	assert.Equal(t, "high", stored.RouterSuggestedEffort)
	assert.Equal(t, "router-policy", stored.RouterConfigHash)
	assert.True(t, stored.RouterAdviceApplied)
	assert.Equal(t, "router_dc", stored.RouterAdviceApplyReason)
	assert.Equal(t, "replay-1", stored.RouterReplayId)
	assert.JSONEq(t, `[{"type":"domain","name":"coding"}]`, stored.RouterSignals)
	assert.JSONEq(t, `["coding-rule"]`, stored.RouterMatchedRules)
	assert.Equal(t, int64(900_000), stored.RouterConfidenceMicros)
}

func TestRetryAfterOutputTripsAndResetRearmsAutomaticStopline(t *testing.T) {
	db := setupAutoChannelTestDB(t)
	require.NoError(t, db.AutoMigrate(&model.AutoRouteEvaluation{}, &model.AutoRouteSafetyState{}))
	ctx, _ := gin.CreateTestContext(httptest.NewRecorder())
	ctx.Request = httptest.NewRequest("POST", "/v1/responses", nil)
	common.SetContextKey(ctx, constant.ContextKeyAutoRoutePlan, routeplan.AuditRecord{Plan: routeplan.Plan{
		VirtualModel: "coding-auto", Planner: routeplan.DeterministicPlannerVersion,
		Selected: routeplan.Target{CandidateID: "primary"},
	}})
	info := &relaycommon.RelayInfo{
		RequestId: "retry-after-output", RelayFormat: relaytypes.RelayFormatOpenAIResponses, StartTime: time.Now(),
		RequestAttempts: []relaycommon.RequestAttempt{
			{AttemptIndex: 0, CandidateID: "primary", Outcome: relaycommon.RequestAttemptOutcomeTransportFailure, OutputStarted: true},
			{AttemptIndex: 1, CandidateID: "fallback", Outcome: relaycommon.RequestAttemptOutcomeSuccess, OutputStarted: true},
		},
	}
	require.NoError(t, RecordAutoRouteEvaluation(ctx, info, nil))

	state, err := model.GetAutoRouteSafetyState(context.Background(), "coding-auto")
	require.NoError(t, err)
	require.NotNil(t, state)
	assert.Equal(t, model.AutoRouteSafetyTripped, state.Status)
	assert.Equal(t, "retry_after_output", state.Reason)

	previous := common.AutoRouteAutoStopEnabled
	common.AutoRouteAutoStopEnabled = true
	t.Cleanup(func() { common.AutoRouteAutoStopEnabled = previous })
	_, err = PlanAutoChannel(context.Background(), nil, "coding-auto", "/v1/responses", nil, "", routeplan.Requirements{})
	assert.ErrorIs(t, err, ErrAutoRouteSafetyTripped)

	require.NoError(t, model.ResetAutoRouteSafetyState(context.Background(), "coding-auto"))
	state, err = model.GetAutoRouteSafetyState(context.Background(), "coding-auto")
	require.NoError(t, err)
	assert.Equal(t, model.AutoRouteSafetyArmed, state.Status)
}
