package main

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

const testPublicModel = "newapi-auto"

func TestAudit(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name         string
		results      []runnerResult
		duplicateIDs map[string]bool
		logs         []testLog
		wantStatus   string
		wantChecks   []string
	}{
		{
			name: "valid correlated consume log",
			results: []runnerResult{{
				RequestID:      "req-pass",
				Status:         "pass",
				RequestedModel: testPublicModel, PublicModels: []string{testPublicModel},
				Usage: map[string]int{"input_tokens": 10, "output_tokens": 2},
			}},
			logs: []testLog{{
				Type: consumeLog, RequestID: "req-pass", ModelName: testPublicModel,
				Quota: 3, PromptTokens: 10, CompletionTokens: 2,
				Other: validOther(t, 4),
			}},
			wantStatus: "pass",
		},
		{
			name: "rejects duplicate billing evidence and negative values",
			results: []runnerResult{{
				RequestID:      "req-fail",
				Status:         "pass",
				RequestedModel: testPublicModel, PublicModels: []string{testPublicModel},
				Usage: map[string]int{"input_tokens": -1},
			}},
			duplicateIDs: map[string]bool{"req-fail": true},
			logs: []testLog{
				{Type: consumeLog, RequestID: "req-fail", ModelName: testPublicModel, Other: validOther(t, 1)},
				{Type: consumeLog, RequestID: "req-fail", ModelName: testPublicModel, Other: validOther(t, 1)},
			},
			wantStatus: "fail",
			wantChecks: []string{
				"request_id_unique",
				"runner_usage_non_negative",
				"single_consume_log",
				"log_public_model",
				"log_usage_non_negative",
				"log_quota_non_negative",
				"admin_auto_route_present",
				"admin_usage_billing_path_present",
				"attempt_chain_present",
				"retry_after_output_zero",
			},
		},
		{
			name: "rejects retry after client-visible output",
			results: []runnerResult{{
				RequestID: "req-retried-output", Status: "pass", RequestedModel: testPublicModel, PublicModels: []string{testPublicModel},
			}},
			logs: []testLog{{
				Type: consumeLog, RequestID: "req-retried-output", ModelName: testPublicModel,
				Other: otherWithAttempts(t, []map[string]any{{"attempt_id": "attempt-0", "output_started": true}, {"attempt_id": "attempt-1"}}),
			}},
			wantStatus: "fail",
			wantChecks: []string{"retry_after_output_zero"},
		},
		{
			name: "correlates failed attempt logs with one final consume charge",
			results: []runnerResult{{
				RequestID: "req-fallback", Status: "pass", RequestedModel: testPublicModel, PublicModels: []string{testPublicModel},
			}},
			logs: []testLog{
				{
					Type: 5, RequestID: "req-fallback", ModelName: testPublicModel,
					Other: otherWithAttempts(t, []map[string]any{{
						"attempt_id": "attempt-0", "outcome": "transport_failure", "transport_calls": 1,
					}}),
				},
				{
					Type: consumeLog, RequestID: "req-fallback", ModelName: testPublicModel, Quota: 3,
					Other: otherWithAttempts(t, []map[string]any{
						{"attempt_id": "attempt-0", "outcome": "transport_failure", "transport_calls": 1},
						{"attempt_id": "attempt-1", "outcome": "success", "transport_calls": 1},
					}),
				},
			},
			wantStatus: "pass",
		},
		{
			name: "rejects hidden model negative billing and missing admin audit",
			results: []runnerResult{{
				RequestID:      "req-private",
				Status:         "pass",
				RequestedModel: testPublicModel, PublicModels: []string{testPublicModel},
				Usage: map[string]int{},
			}},
			logs: []testLog{{
				Type: consumeLog, RequestID: "req-private", ModelName: "private-model",
				Quota: -1, PromptTokens: -2, CompletionTokens: 0,
				Other: `{"cache_creation_tokens":-3,"admin_info":{}}`,
			}},
			wantStatus: "fail",
			wantChecks: []string{
				"log_public_model",
				"log_usage_non_negative",
				"log_quota_non_negative",
				"admin_auto_route_present",
				"admin_usage_billing_path_present",
				"attempt_chain_present",
				"retry_after_output_zero",
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			db := newTestLogDB(t, tt.logs)
			report, err := audit(context.Background(), db, tt.results, tt.duplicateIDs, testPublicModel)
			require.NoError(t, err)
			assert.Equal(t, tt.wantStatus, report.Status)
			if len(tt.wantChecks) == 0 {
				assert.Empty(t, report.Failures)
				assert.Equal(t, 1, report.PassedRequests)
				return
			}
			require.Len(t, report.Failures, 1)
			assert.Equal(t, tt.wantChecks, report.Failures[0].Checks)
		})
	}
}

func TestSupplierReconciliationReportsUnobservableFailedAttemptCost(t *testing.T) {
	t.Parallel()
	other := map[string]any{
		"request_attempts": []any{
			map[string]any{"attempt_id": "attempt-0", "outcome": "transport_failure", "transport_calls": float64(1)},
			map[string]any{"attempt_id": "attempt-1", "outcome": "success", "transport_calls": float64(1)},
		},
	}

	got := summarizeSupplierReconciliation([]consumeEvidence{{Quota: 7, Other: other}})

	assert.Equal(t, "inconclusive", got.Status)
	assert.Equal(t, 2, got.PhysicalTransportAttempts)
	assert.Equal(t, 1, got.FailedPhysicalAttempts)
	assert.Equal(t, 0, got.AttemptsWithSupplierUsage)
	assert.Equal(t, 0, got.AttemptsWithSupplierCost)
	assert.Equal(t, 1, got.FinalUserCharges)
	assert.Equal(t, []string{"physical_attempt_supplier_usage_missing", "physical_attempt_supplier_cost_missing", "failed_attempt_supplier_cost_unobservable"}, got.MissingEvidence)
}

func TestRunWritesOnlyRedactedEvidence(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	resultsPath := filepath.Join(dir, "results.jsonl")
	dbPath := filepath.Join(dir, "logs.db")
	result := runnerResult{
		RequestID:      "req-redacted",
		Status:         "pass",
		RequestedModel: testPublicModel, PublicModels: []string{testPublicModel},
		Usage: map[string]int{"input_tokens": 1},
	}
	raw, err := common.Marshal(result)
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(resultsPath, append(raw, '\n'), 0o600))

	db := openTestLogDB(t, dbPath)
	insertTestLogs(t, db, []testLog{{
		Type: consumeLog, RequestID: "req-redacted", ModelName: "private-model",
		Quota: 1, PromptTokens: 1, Other: validOther(t, 0),
		Content: "sensitive prompt", UpstreamRequestID: "upstream-secret",
	}})
	sqlDB, err := db.DB()
	require.NoError(t, err)
	require.NoError(t, sqlDB.Close())

	var output bytes.Buffer
	err = run(context.Background(), []string{"-results", resultsPath, "-log-db", dbPath, "-model", testPublicModel}, &output)
	require.ErrorIs(t, err, errAuditChecks)
	assert.Contains(t, output.String(), "req-redacted")
	assert.NotContains(t, output.String(), "sensitive prompt")
	assert.NotContains(t, output.String(), "upstream-secret")
	assert.NotContains(t, output.String(), "private-model")
	assert.NotContains(t, output.String(), "model_name")
	assert.NotContains(t, output.String(), "content")
}

func TestRunCanRequireSupplierReconciliation(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	resultsPath := filepath.Join(dir, "results.jsonl")
	dbPath := filepath.Join(dir, "logs.db")
	result := runnerResult{RequestID: "req-supplier-gap", Status: "pass", RequestedModel: testPublicModel, PublicModels: []string{testPublicModel}}
	raw, err := common.Marshal(result)
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(resultsPath, append(raw, '\n'), 0o600))

	db := openTestLogDB(t, dbPath)
	insertTestLogs(t, db, []testLog{{
		Type: consumeLog, RequestID: result.RequestID, ModelName: testPublicModel, Quota: 1,
		Other: otherWithAttempts(t, []map[string]any{{
			"attempt_id": "attempt-0", "outcome": "success", "transport_calls": 1,
		}}),
	}})
	sqlDB, err := db.DB()
	require.NoError(t, err)
	require.NoError(t, sqlDB.Close())

	var output bytes.Buffer
	err = run(context.Background(), []string{
		"-results", resultsPath,
		"-log-db", dbPath,
		"-model", testPublicModel,
		"-require-supplier-reconciliation",
	}, &output)

	require.ErrorIs(t, err, errAuditChecks)
	assert.Contains(t, output.String(), `"status":"inconclusive"`)
	assert.Contains(t, output.String(), "physical_attempt_supplier_cost_missing")
}

func TestOpenReadOnlyLogDBRejectsWrites(t *testing.T) {
	t.Parallel()

	path := filepath.Join(t.TempDir(), "logs.db")
	db := openTestLogDB(t, path)
	sqlDB, err := db.DB()
	require.NoError(t, err)
	require.NoError(t, sqlDB.Close())

	readOnly, err := openReadOnlyLogDB(path)
	require.NoError(t, err)
	assert.Error(t, readOnly.Exec("INSERT INTO logs (type, request_id, model_name, quota, prompt_tokens, completion_tokens, other) VALUES (2, 'write', 'coding-auto', 0, 0, 0, '{}')").Error)
	readOnlySQL, err := readOnly.DB()
	require.NoError(t, err)
	require.NoError(t, readOnlySQL.Close())
}

type testLog struct {
	Type              int    `gorm:"column:type"`
	RequestID         string `gorm:"column:request_id"`
	UpstreamRequestID string `gorm:"column:upstream_request_id"`
	ModelName         string `gorm:"column:model_name"`
	Quota             int    `gorm:"column:quota"`
	PromptTokens      int    `gorm:"column:prompt_tokens"`
	CompletionTokens  int    `gorm:"column:completion_tokens"`
	Other             string `gorm:"column:other"`
	Content           string `gorm:"column:content"`
}

func newTestLogDB(t *testing.T, logs []testLog) *gorm.DB {
	t.Helper()
	db := openTestLogDB(t, filepath.Join(t.TempDir(), "logs.db"))
	insertTestLogs(t, db, logs)
	return db
}

func openTestLogDB(t *testing.T, path string) *gorm.DB {
	t.Helper()
	db, err := gorm.Open(sqlite.Open(path), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
	require.NoError(t, err)
	t.Cleanup(func() {
		sqlDB, err := db.DB()
		if err == nil {
			require.NoError(t, sqlDB.Close())
		}
	})
	require.NoError(t, db.Exec(`CREATE TABLE logs (
		type INTEGER NOT NULL,
		request_id TEXT NOT NULL,
		upstream_request_id TEXT NOT NULL DEFAULT '',
		model_name TEXT NOT NULL,
		quota INTEGER NOT NULL,
		prompt_tokens INTEGER NOT NULL,
		completion_tokens INTEGER NOT NULL,
		other TEXT NOT NULL,
		content TEXT NOT NULL DEFAULT ''
	)`).Error)
	return db
}

func insertTestLogs(t *testing.T, db *gorm.DB, logs []testLog) {
	t.Helper()
	for _, log := range logs {
		require.NoError(t, db.Table("logs").Create(&log).Error)
	}
}

func validOther(t *testing.T, cacheTokens int) string {
	t.Helper()
	other := map[string]any{
		"cache_tokens":     cacheTokens,
		"request_attempts": []map[string]any{{"attempt_id": "attempt-0"}},
		"admin_info": map[string]any{
			"auto_route": map[string]any{
				"virtual_model":      testPublicModel,
				"selected_candidate": "private-candidate",
			},
			"usage_billing_path": "billing-usage-openai",
		},
	}
	raw, err := common.Marshal(other)
	require.NoError(t, err)
	return string(raw)
}

func otherWithAttempts(t *testing.T, attempts []map[string]any) string {
	t.Helper()
	var other map[string]any
	require.NoError(t, common.Unmarshal([]byte(validOther(t, 0)), &other))
	other["request_attempts"] = attempts
	raw, err := common.Marshal(other)
	require.NoError(t, err)
	return string(raw)
}
