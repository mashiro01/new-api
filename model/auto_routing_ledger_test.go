package model

import (
	"context"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestSupplierRequestAttemptLifecycleIsIdempotentAndTerminal(t *testing.T) {
	db := openBillingLedgerSQLite(t, filepath.Join(t.TempDir(), "supplier-attempt.db"))
	installBillingLedgerTestDB(t, db)
	require.NoError(t, db.AutoMigrate(&SupplierRequestAttempt{}))

	attempt := SupplierRequestAttempt{
		RequestId: "req-attempt", AttemptIndex: 0, CandidateId: "primary", ChannelId: 7,
		PhysicalModel: "model-a", IngressProtocol: "openai", TargetProtocol: "openai-responses", Currency: "USD",
	}
	require.NoError(t, CreateSupplierRequestAttempt(&attempt))
	assert.Equal(t, SupplierAttemptStatusPrepared, attempt.Status)
	replayed := attempt
	replayed.Id = 0
	require.NoError(t, CreateSupplierRequestAttempt(&replayed))
	assert.Equal(t, attempt.Id, replayed.Id)

	conflict := attempt
	conflict.Id = 0
	conflict.ChannelId = 8
	assert.ErrorIs(t, CreateSupplierRequestAttempt(&conflict), ErrSupplierAttemptConflict)
	require.NoError(t, MarkSupplierRequestAttemptDispatched(attempt.RequestId, attempt.AttemptIndex, 110))
	require.NoError(t, RecordSupplierRequestAttemptResponse(attempt.RequestId, attempt.AttemptIndex, 120, 180, "upstream-id"))
	result := SupplierAttemptResult{Status: SupplierAttemptStatusSucceeded, EndedAtMs: 200, PromptTokens: 12, CompletionTokens: 3}
	require.NoError(t, FinishSupplierRequestAttempt(attempt.RequestId, attempt.AttemptIndex, result))
	require.NoError(t, FinishSupplierRequestAttempt(attempt.RequestId, attempt.AttemptIndex, result))
	result.EndedAtMs++
	assert.ErrorIs(t, FinishSupplierRequestAttempt(attempt.RequestId, attempt.AttemptIndex, result), ErrSupplierAttemptInvalidState)

	var stored SupplierRequestAttempt
	require.NoError(t, db.First(&stored, attempt.Id).Error)
	assert.Equal(t, SupplierAttemptStatusSucceeded, stored.Status)
	assert.EqualValues(t, 12, stored.PromptTokens)
	assert.EqualValues(t, 3, stored.CompletionTokens)
	assert.Equal(t, "upstream-id", stored.UpstreamRequestId)
	assert.Equal(t, "openai-responses", stored.TargetProtocol)
	assert.EqualValues(t, 120, stored.ResponseHeadersAtMs)
	assert.EqualValues(t, 180, stored.RetryAfterUntilMs)
	require.NoError(t, ReconcileSupplierRequestAttempt(attempt.RequestId, attempt.AttemptIndex, 42, "usd", SupplierReconciliationMatched, 300))
	require.NoError(t, ReconcileSupplierRequestAttempt(attempt.RequestId, attempt.AttemptIndex, 42, "USD", SupplierReconciliationMatched, 300))
	assert.ErrorIs(t, ReconcileSupplierRequestAttempt(attempt.RequestId, attempt.AttemptIndex, 43, "USD", SupplierReconciliationMatched, 300), ErrSupplierAttemptInvalidState)
}

func TestSupplierRequestAttemptLocalFailureIsNotMarkedDispatched(t *testing.T) {
	db := openBillingLedgerSQLite(t, filepath.Join(t.TempDir(), "supplier-local-failure.db"))
	installBillingLedgerTestDB(t, db)
	require.NoError(t, db.AutoMigrate(&SupplierRequestAttempt{}))
	attempt := SupplierRequestAttempt{RequestId: "local-failure", AttemptIndex: 0, CandidateId: "primary",
		ChannelId: 7, PhysicalModel: "model-a", IngressProtocol: "openai", Currency: "USD"}
	require.NoError(t, CreateSupplierRequestAttempt(&attempt))
	require.NoError(t, FinishSupplierRequestAttempt(attempt.RequestId, 0, SupplierAttemptResult{
		Status: SupplierAttemptStatusIneligible, EndedAtMs: 200, ErrorCode: "convert_failed",
	}))
	var stored SupplierRequestAttempt
	require.NoError(t, db.First(&stored, attempt.Id).Error)
	assert.False(t, stored.WasDispatched)
	assert.Zero(t, stored.DispatchedAtMs)
	assert.Equal(t, SupplierReconciliationNotDispatched, stored.ReconciliationStatus)
	assert.ErrorIs(t, ReconcileSupplierRequestAttempt(attempt.RequestId, 0, 10, "USD", SupplierReconciliationMatched, 300), ErrSupplierAttemptInvalidState)
}

func TestGetSupplierRuntimeEvidenceFiltersExactDispatchedTerminalTargets(t *testing.T) {
	db := openBillingLedgerSQLite(t, filepath.Join(t.TempDir(), "supplier-runtime.db"))
	installBillingLedgerTestDB(t, db)
	require.NoError(t, db.AutoMigrate(&SupplierRequestAttempt{}))

	rows := []SupplierRequestAttempt{
		{RequestId: "success", CandidateId: "primary", ChannelId: 7, PhysicalModel: "model-a", ProfileId: 9,
			ProfileVersion: 2, TargetProtocol: "openai-responses", Status: SupplierAttemptStatusSucceeded,
			IsStream: true, WasDispatched: true, DispatchedAtMs: 100, EndedAtMs: 200},
		{RequestId: "failed", CandidateId: "primary", ChannelId: 7, PhysicalModel: "model-a", ProfileId: 9,
			ProfileVersion: 2, TargetProtocol: "openai-responses", Status: SupplierAttemptStatusFailed,
			WasDispatched: true, DispatchedAtMs: 110, EndedAtMs: 210, HttpStatus: 429},
		{RequestId: "canceled", CandidateId: "primary", ChannelId: 7, PhysicalModel: "model-a", ProfileId: 9,
			ProfileVersion: 2, TargetProtocol: "openai-responses", Status: SupplierAttemptStatusCanceled,
			WasDispatched: true, DispatchedAtMs: 115, EndedAtMs: 215, HttpStatus: 499},
		{RequestId: "not-dispatched", CandidateId: "primary", ChannelId: 7, PhysicalModel: "model-a", ProfileId: 9,
			ProfileVersion: 2, TargetProtocol: "openai-responses", Status: SupplierAttemptStatusIneligible, EndedAtMs: 220},
		{RequestId: "other-variant", CandidateId: "other", ChannelId: 7, PhysicalModel: "model-a", ProfileId: 10,
			ProfileVersion: 2, TargetProtocol: "openai-responses", Status: SupplierAttemptStatusSucceeded,
			WasDispatched: true, DispatchedAtMs: 120, EndedAtMs: 230},
		{RequestId: "outside-window", CandidateId: "primary", ChannelId: 7, PhysicalModel: "model-a", ProfileId: 9,
			ProfileVersion: 2, TargetProtocol: "openai-responses", Status: SupplierAttemptStatusSucceeded,
			WasDispatched: true, DispatchedAtMs: 1, EndedAtMs: 50},
	}
	require.NoError(t, db.Create(&rows).Error)

	evidence, truncated, err := GetSupplierRuntimeEvidence(context.Background(), []SupplierRuntimeTarget{{
		ChannelId: 7, PhysicalModel: "model-a", ProfileId: 9, ProfileVersion: 2, TargetProtocol: "openai-responses",
	}}, 100, 10)
	require.NoError(t, err)
	assert.False(t, truncated)
	require.Len(t, evidence, 2)
	assert.Equal(t, SupplierAttemptStatusFailed, evidence[0].Status)
	assert.Equal(t, 429, evidence[0].HttpStatus)
	assert.Equal(t, SupplierAttemptStatusSucceeded, evidence[1].Status)
	assert.True(t, evidence[1].IsStream)

	evidence, truncated, err = GetSupplierRuntimeEvidence(context.Background(), []SupplierRuntimeTarget{{
		ChannelId: 7, PhysicalModel: "model-a", ProfileId: 9, ProfileVersion: 2, TargetProtocol: "openai-responses",
	}}, 100, 1)
	require.NoError(t, err)
	assert.True(t, truncated)
	require.Len(t, evidence, 1)
}

func TestAutoRouteEvaluationIsIdempotentAndDetectsConflict(t *testing.T) {
	db := openBillingLedgerSQLite(t, filepath.Join(t.TempDir(), "route-evaluation.db"))
	installBillingLedgerTestDB(t, db)
	require.NoError(t, db.AutoMigrate(&AutoRouteEvaluation{}))
	evaluation := AutoRouteEvaluation{
		RequestId: "route-eval", VirtualModel: "coding-auto", IngressProtocol: "openai",
		CandidateConfigHash: "candidate-hash", PlannedCandidate: "primary", ActualCandidate: "fallback",
		RouterAdviceVersion: "decision-map-v1", RouterAdviceCategory: "coding-complex", RouterSuggestedEffort: "high",
		AttemptCount: 2, Attempts: "[]", GatewayOutcome: "succeeded", EvaluationStatus: "inconclusive",
	}
	require.NoError(t, CreateAutoRouteEvaluation(&evaluation))
	replayed := evaluation
	replayed.Id = 0
	require.NoError(t, CreateAutoRouteEvaluation(&replayed))
	assert.Equal(t, evaluation.Id, replayed.Id)
	conflict := evaluation
	conflict.Id = 0
	conflict.RouterSuggestedEffort = "low"
	assert.ErrorIs(t, CreateAutoRouteEvaluation(&conflict), ErrAutoRouteEvaluationConflict)
}

func TestGetAutoRouteEvaluationStatsMetadataIncludesDeterministicOnlyRoutesAndTruncates(t *testing.T) {
	db := openBillingLedgerSQLite(t, filepath.Join(t.TempDir(), "route-evaluation-stats.db"))
	installBillingLedgerTestDB(t, db)
	require.NoError(t, db.AutoMigrate(&AutoRouteEvaluation{}))
	firstResponseMS := int64(120)
	rows := []AutoRouteEvaluation{
		{RequestId: "one", VirtualModel: "coding-auto", IngressProtocol: "openai_responses",
			RouterStatus: "accepted", RouterDecision: "agentic-coding",
			RouterAdviceVersion: "decision-map-v1", RouterSuggestedThinking: "on", RouterSuggestedEffort: "high",
			RouterConfigHash: "router-policy", RouterAdviceApplied: true, RouterAdviceApplyReason: "applied",
			SuggestedCandidate: "recommended", ActualCandidate: "recommended", GatewayOutcome: "succeeded", Attempts: "[]",
			DurationMs: 400, FirstResponseMs: &firstResponseMS, Requirements: `{"Tools":true}`},
		{RequestId: "two", VirtualModel: "coding-auto", RouterStatus: "timeout", GatewayOutcome: "failed", Attempts: "[]"},
		{RequestId: "no-router", VirtualModel: "coding-auto", GatewayOutcome: "succeeded", Attempts: "[]"},
		{RequestId: "other", VirtualModel: "agent-auto", RouterStatus: "accepted", GatewayOutcome: "succeeded", Attempts: "[]"},
	}
	for i := range rows {
		require.NoError(t, CreateAutoRouteEvaluation(&rows[i]))
		require.NoError(t, db.Model(&rows[i]).UpdateColumn("created_at", int64(110+i*10)).Error)
	}

	records, truncated, err := GetAutoRouteEvaluationStatsMetadata(context.Background(), 100, 200, "coding-auto", 10)
	require.NoError(t, err)
	assert.False(t, truncated)
	require.Len(t, records, 3)
	assert.Equal(t, "no-router", records[0].RequestId)
	assert.Equal(t, "agentic-coding", records[2].RouterDecision)
	assert.Equal(t, "openai_responses", records[2].IngressProtocol)
	assert.Equal(t, "decision-map-v1", records[2].RouterAdviceVersion)
	assert.Equal(t, "on", records[2].RouterSuggestedThinking)
	assert.Equal(t, "high", records[2].RouterSuggestedEffort)
	assert.Equal(t, "router-policy", records[2].RouterConfigHash)
	assert.True(t, records[2].RouterAdviceApplied)
	assert.Equal(t, "applied", records[2].RouterAdviceApplyReason)
	assert.Equal(t, "recommended", records[2].SuggestedCandidate)
	assert.Equal(t, "recommended", records[2].ActualCandidate)
	assert.Equal(t, int64(400), records[2].DurationMs)
	require.NotNil(t, records[2].FirstResponseMs)
	assert.Equal(t, firstResponseMS, *records[2].FirstResponseMs)
	assert.JSONEq(t, `{"Tools":true}`, records[2].Requirements)

	policyRecords, policyTruncated, err := GetAutoRouteEvaluationStatsMetadataForPolicy(
		context.Background(), 100, 200, "coding-auto", "router-policy", 1,
	)
	require.NoError(t, err)
	assert.False(t, policyTruncated)
	require.Len(t, policyRecords, 1)
	assert.Equal(t, "one", policyRecords[0].RequestId)

	records, truncated, err = GetAutoRouteEvaluationStatsMetadata(context.Background(), 100, 200, "coding-auto", 1)
	require.NoError(t, err)
	assert.True(t, truncated)
	require.Len(t, records, 1)
	assert.Equal(t, "no-router", records[0].RequestId)
}
