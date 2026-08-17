//go:build integration

package model

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestAutoRoutingLedgerDialectContract(t *testing.T) {
	tests := []struct {
		name   string
		dsn    string
		dbType common.DatabaseType
	}{
		{name: "sqlite", dsn: filepath.Join(t.TempDir(), "auto-routing-ledgers.db"), dbType: common.DatabaseTypeSQLite},
		{name: "mysql", dsn: os.Getenv("TEST_AUTO_MYSQL_DSN"), dbType: common.DatabaseTypeMySQL},
		{name: "postgres", dsn: os.Getenv("TEST_AUTO_POSTGRES_DSN"), dbType: common.DatabaseTypePostgreSQL},
	}
	previousDB := DB
	previousType := common.MainDatabaseType()
	t.Cleanup(func() {
		DB = previousDB
		common.SetMainDatabaseType(previousType)
	})
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if tt.dsn == "" {
				t.Skipf("set TEST_AUTO_%s_DSN to run this dialect", strings.ToUpper(tt.name))
			}
			db := openBillingLedgerDialectDB(t, tt.name, tt.dsn)
			DB = db
			common.SetMainDatabaseType(tt.dbType)
			require.NoError(t, db.Migrator().DropTable(&SupplierRequestAttempt{}, &AutoRouteEvaluation{}, &AutoRouteSafetyState{}, &AutoCandidateHealthState{}))
			require.NoError(t, db.AutoMigrate(&SupplierRequestAttempt{}, &AutoRouteEvaluation{}, &AutoRouteSafetyState{}, &AutoCandidateHealthState{}))
			t.Cleanup(func() {
				assert.NoError(t, db.Migrator().DropTable(&SupplierRequestAttempt{}, &AutoRouteEvaluation{}, &AutoRouteSafetyState{}, &AutoCandidateHealthState{}))
			})

			attempt := SupplierRequestAttempt{RequestId: "dialect-attempt", AttemptIndex: 0, CandidateId: "primary",
				ChannelId: 7, PhysicalModel: "model-a", IngressProtocol: "openai", Currency: "USD"}
			require.NoError(t, CreateSupplierRequestAttempt(&attempt))
			require.NoError(t, MarkSupplierRequestAttemptDispatched(attempt.RequestId, 0, 110))
			require.NoError(t, FinishSupplierRequestAttempt(attempt.RequestId, 0, SupplierAttemptResult{Status: SupplierAttemptStatusSucceeded, EndedAtMs: 200}))
			require.NoError(t, ReconcileSupplierRequestAttempt(attempt.RequestId, 0, 12, "USD", SupplierReconciliationMatched, 300))
			supplierEvidence, err := GetSupplierRequestEvidence(context.Background(), []string{attempt.RequestId})
			require.NoError(t, err)
			require.Len(t, supplierEvidence, 1)
			assert.EqualValues(t, 12, supplierEvidence[0].ReconciledCostMicros)
			assert.EqualValues(t, 300, supplierEvidence[0].ReconciledAt)

			firstResponseMS := int64(120)
			evaluation := AutoRouteEvaluation{
				RequestId: "dialect-evaluation", VirtualModel: "auto", IngressProtocol: "openai_responses",
				GatewayOutcome: "succeeded", Attempts: "[]",
				DurationMs: 400, FirstResponseMs: &firstResponseMS, Requirements: `{"Tools":true}`,
				RouterDecision: "coding-agent", RouterComplexity: "needs_reasoning:hard",
				RouterAdviceVersion: "decision-map-v1", RouterAdviceCategory: "coding-complex",
				RouterSuggestedThinking: "on", RouterSuggestedEffort: "high",
				RouterConfigHash: "router-policy", RouterAdviceApplied: true, RouterAdviceApplyReason: "applied",
				RouterReplayId: "replay-1", RouterSignals: `[{"type":"domain","name":"coding"}]`,
				RouterMatchedRules: `["coding-rule"]`,
			}
			require.NoError(t, CreateAutoRouteEvaluation(&evaluation))
			require.NoError(t, CreateAutoRouteEvaluation(&evaluation))
			var storedEvaluation AutoRouteEvaluation
			require.NoError(t, db.Where("request_id = ?", evaluation.RequestId).First(&storedEvaluation).Error)
			assert.Equal(t, evaluation.RouterDecision, storedEvaluation.RouterDecision)
			assert.Equal(t, evaluation.RouterAdviceVersion, storedEvaluation.RouterAdviceVersion)
			assert.Equal(t, evaluation.RouterSuggestedEffort, storedEvaluation.RouterSuggestedEffort)
			assert.Equal(t, evaluation.RouterConfigHash, storedEvaluation.RouterConfigHash)
			assert.Equal(t, evaluation.RouterAdviceApplied, storedEvaluation.RouterAdviceApplied)
			assert.Equal(t, evaluation.RouterAdviceApplyReason, storedEvaluation.RouterAdviceApplyReason)
			assert.Equal(t, evaluation.RouterSignals, storedEvaluation.RouterSignals)
			assert.Equal(t, evaluation.DurationMs, storedEvaluation.DurationMs)
			require.NotNil(t, storedEvaluation.FirstResponseMs)
			assert.Equal(t, firstResponseMS, *storedEvaluation.FirstResponseMs)
			assert.JSONEq(t, evaluation.Requirements, storedEvaluation.Requirements)
			stats, truncated, err := GetAutoRouteEvaluationStatsMetadataForPolicy(
				context.Background(), 0, common.GetTimestamp()+1, "auto", "router-policy", 10,
			)
			require.NoError(t, err)
			assert.False(t, truncated)
			require.Len(t, stats, 1)
			assert.Equal(t, "openai_responses", stats[0].IngressProtocol)
			unsafeEvaluation := AutoRouteEvaluation{RequestId: "dialect-unsafe-evaluation", VirtualModel: "auto", GatewayOutcome: "failed", Attempts: "[]", RetryAfterOutput: true}
			require.NoError(t, CreateAutoRouteEvaluation(&unsafeEvaluation))
			state, err := GetAutoRouteSafetyState(context.Background(), "auto")
			require.NoError(t, err)
			require.NotNil(t, state)
			assert.Equal(t, AutoRouteSafetyTripped, state.Status)
			require.NoError(t, ResetAutoRouteSafetyState(context.Background(), "auto"))

			lease, err := BeginAutoCandidateHealthAttempt(context.Background(), 7, "dialect-health:0", 30)
			require.NoError(t, err)
			require.NoError(t, FinishAutoCandidateHealthAttempt(context.Background(), lease, false, false, true, "upstream_error", 1, 30))
			_, err = BeginAutoCandidateHealthAttempt(context.Background(), 7, "dialect-health:1", 30)
			assert.ErrorIs(t, err, ErrAutoCandidateCircuitOpen)
		})
	}
}
