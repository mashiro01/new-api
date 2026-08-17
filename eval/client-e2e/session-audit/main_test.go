package main

import (
	"bytes"
	"context"
	"fmt"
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

const (
	testModel      = "newapi-auto"
	testExperiment = "gate-c.codex.10"
)

func TestAuditAcceptsCompleteNativeSessionEvidence(t *testing.T) {
	t.Parallel()
	mainDB, logDB := newAuditFixture(t, 10)
	summary := validClientSummary()

	got, err := audit(context.Background(), mainDB, logDB, summary, testModel, testExperiment, 10)

	require.NoError(t, err)
	assert.Equal(t, "pass", got.Status)
	assert.Empty(t, got.FailedChecks)
	assert.Equal(t, 10, got.Evaluations)
	assert.Equal(t, 10, got.BillingLedgers)
	assert.Equal(t, 10, got.SupplierAttempts)
	assert.Equal(t, 10, got.ConsumeLogs)
	assert.Equal(t, 1, got.VirtualCacheMisses)
	assert.Equal(t, 9, got.VirtualCacheHits)
	assert.Equal(t, "required", got.CacheExpectation)
}

func TestAuditAcceptsSingleClaudeAuxiliaryRequest(t *testing.T) {
	tests := []struct {
		name           string
		gatewayOutcome string
		billingStatus  string
		supplierStatus string
		wantConsumeLog bool
		wantCanceled   int
		outputStarted  bool
	}{
		{
			name: "successful auxiliary request", gatewayOutcome: "succeeded", billingStatus: "settled",
			supplierStatus: "succeeded", wantConsumeLog: true,
		},
		{
			name: "client canceled auxiliary request", gatewayOutcome: "canceled", billingStatus: "refunded",
			supplierStatus: "canceled", wantCanceled: 1,
		},
		{
			name: "client canceled after auxiliary output", gatewayOutcome: "canceled", billingStatus: "settled",
			supplierStatus: "canceled", wantConsumeLog: true, wantCanceled: 1, outputStarted: true,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			mainDB, logDB := newAuditFixture(t, 10)
			appendClaudeAuxiliaryFixture(t, mainDB, logDB, 11, tt.gatewayOutcome, tt.billingStatus, tt.supplierStatus, tt.wantConsumeLog, tt.outputStarted)
			summary := validClientSummary()
			summary.Client = "claude-code"
			summary.ClientVersion = "2.1.220"
			summary.RequestedTurns = 10
			summary.CompletedTurns = 10
			summary.TurnsRequested = 0
			summary.TurnsCompleted = 0
			summary.SessionIDObservable = nil
			summary.SessionContinuity = nil
			summary.SameSession = boolPtr(true)

			got, err := audit(context.Background(), mainDB, logDB, summary, testModel, testExperiment, 10)

			require.NoError(t, err)
			assert.Equal(t, "pass", got.Status)
			assert.Empty(t, got.FailedChecks)
			assert.Equal(t, 11, got.Evaluations)
			assert.Equal(t, 10, got.PrimaryRequests)
			assert.Equal(t, 1, got.AuxiliaryRequests)
			assert.Equal(t, tt.wantCanceled, got.CanceledRequests)
		})
	}
}

func TestAuditRejectsMultipleClaudeAuxiliaryRequests(t *testing.T) {
	t.Parallel()
	mainDB, logDB := newAuditFixture(t, 10)
	appendClaudeAuxiliaryFixture(t, mainDB, logDB, 11, "succeeded", "settled", "succeeded", true, false)
	appendClaudeAuxiliaryFixture(t, mainDB, logDB, 12, "succeeded", "settled", "succeeded", true, false)
	summary := validClientSummary()
	summary.Client = "claude-code"
	summary.ClientVersion = "2.1.220"
	summary.RequestedTurns = 10
	summary.CompletedTurns = 10
	summary.TurnsRequested = 0
	summary.TurnsCompleted = 0
	summary.SessionIDObservable = nil
	summary.SessionContinuity = nil
	summary.SameSession = boolPtr(true)

	got, err := audit(context.Background(), mainDB, logDB, summary, testModel, testExperiment, 10)

	require.NoError(t, err)
	assert.Equal(t, "fail", got.Status)
	assert.Equal(t, 2, got.AuxiliaryRequests)
	assert.Contains(t, got.FailedChecks, "evaluation_count")
}

func TestAuditRejectsRefundedClaudeCancellationAfterOutput(t *testing.T) {
	t.Parallel()
	mainDB, logDB := newAuditFixture(t, 10)
	appendClaudeAuxiliaryFixture(t, mainDB, logDB, 11, "canceled", "refunded", "canceled", false, true)
	summary := validClientSummary()
	summary.Client = "claude-code"
	summary.ClientVersion = "2.1.220"
	summary.RequestedTurns = 10
	summary.CompletedTurns = 10
	summary.TurnsRequested = 0
	summary.TurnsCompleted = 0
	summary.SessionIDObservable = nil
	summary.SessionContinuity = nil
	summary.SameSession = boolPtr(true)

	got, err := audit(context.Background(), mainDB, logDB, summary, testModel, testExperiment, 10)

	require.NoError(t, err)
	assert.Equal(t, "fail", got.Status)
	assert.Contains(t, got.FailedChecks, "billing_exact_once")
	assert.Contains(t, got.FailedChecks, "consume_logs")
}

func TestAuditMarksCacheNotRequestedWithoutClaimingColdWarmPass(t *testing.T) {
	t.Parallel()
	mainDB, logDB := newAuditFixture(t, 10)
	require.NoError(t, mainDB.Table("billing_ledgers").Where("1 = 1").Updates(map[string]any{
		"virtual_cache_status": "", "virtual_cache_read_tokens": 0, "virtual_cache_write_tokens": 0,
		"provider_cache_read_tokens": 0, "provider_cache_write_tokens": 0,
	}).Error)
	summary := validClientSummary()
	summary.Client = "opencode"
	summary.ClientVersion = "1.18.9"
	summary.ContextCheckPassed = boolPtr(true)
	summary.CacheExpectation = "not_requested"

	got, err := audit(context.Background(), mainDB, logDB, summary, testModel, testExperiment, 10)

	require.NoError(t, err)
	assert.Equal(t, "pass", got.Status)
	assert.Equal(t, "not_requested", got.CacheExpectation)
	assert.Zero(t, got.VirtualCacheMisses)
	assert.Zero(t, got.VirtualCacheHits)
	assert.Equal(t, checkCount{Skipped: 1}, got.Checks["virtual_cache_cold_warm"])
	assert.Equal(t, checkCount{Passed: 1}, got.Checks["cache_evidence_independent"])
}

func TestAuditRejectsProviderCacheEvidenceWhenCacheWasNotRequested(t *testing.T) {
	t.Parallel()
	mainDB, logDB := newAuditFixture(t, 10)
	require.NoError(t, mainDB.Table("billing_ledgers").Where("1 = 1").Updates(map[string]any{
		"virtual_cache_status": "", "virtual_cache_read_tokens": 0, "virtual_cache_write_tokens": 0,
		"provider_cache_read_tokens": 0, "provider_cache_write_tokens": 0,
	}).Error)
	require.NoError(t, mainDB.Table("billing_ledgers").Where("request_id = ?", "sensitive-request-05").Update("provider_cache_read_tokens", 1).Error)
	summary := validClientSummary()
	summary.Client = "opencode"
	summary.ClientVersion = "1.18.9"
	summary.ContextCheckPassed = boolPtr(true)
	summary.CacheExpectation = "not_requested"

	got, err := audit(context.Background(), mainDB, logDB, summary, testModel, testExperiment, 10)

	require.NoError(t, err)
	assert.Equal(t, "fail", got.Status)
	assert.Equal(t, []string{"cache_evidence_independent"}, got.FailedChecks)
	assert.Equal(t, checkCount{Skipped: 1}, got.Checks["virtual_cache_cold_warm"])
}

func TestValidSummarySupportsPinnedNativeClients(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name    string
		summary clientSummary
		valid   bool
	}{
		{
			name: "codex aliases",
			summary: clientSummary{
				Status: "pass", Client: "codex", ClientVersion: "0.147.0", PublicModel: testModel, ExperimentID: testExperiment,
				TurnsRequested: 10, TurnsCompleted: 10, ParseOK: boolPtr(true), PhysicalModelLeak: boolPtr(false), SessionIDObservable: boolPtr(true), SessionContinuity: boolPtr(true), CacheExpectation: "required",
			},
			valid: true,
		},
		{
			name: "opencode context continuity",
			summary: clientSummary{
				Status: "pass", Client: "opencode", ClientVersion: "1.18.9", PublicModel: testModel, ExperimentID: testExperiment,
				TurnsRequested: 10, TurnsCompleted: 10, ParseOK: boolPtr(true), PhysicalModelLeak: boolPtr(false), SessionIDObservable: boolPtr(true), SessionContinuity: boolPtr(true), ContextCheckPassed: boolPtr(true), CacheExpectation: "not_requested",
			},
			valid: true,
		},
		{
			name: "claude event summary",
			summary: clientSummary{
				Status: "pass", Client: "claude-code", ClientVersion: "2.1.220", PublicModel: testModel, ExperimentID: testExperiment,
				RequestedTurns: 10, CompletedTurns: 10, ParseOK: boolPtr(true), PhysicalModelLeak: boolPtr(false), SameSession: boolPtr(true), CacheExpectation: "required",
			},
			valid: true,
		},
		{
			name: "rejects opencode without remembered context",
			summary: clientSummary{
				Status: "pass", Client: "opencode", ClientVersion: "1.18.9", PublicModel: testModel, ExperimentID: testExperiment,
				TurnsRequested: 10, TurnsCompleted: 10, ParseOK: boolPtr(true), PhysicalModelLeak: boolPtr(false), SessionIDObservable: boolPtr(true), SessionContinuity: boolPtr(true), CacheExpectation: "not_requested",
			},
		},
		{
			name: "rejects physical model leak",
			summary: clientSummary{
				Status: "pass", Client: "codex", ClientVersion: "0.147.0", PublicModel: testModel, ExperimentID: testExperiment,
				TurnsRequested: 10, TurnsCompleted: 10, ParseOK: boolPtr(true), SessionIDObservable: boolPtr(true), SessionContinuity: boolPtr(true), PhysicalModelLeak: boolPtr(true), CacheExpectation: "required",
			},
		},
		{
			name: "rejects missing cache expectation",
			summary: clientSummary{
				Status: "pass", Client: "codex", ClientVersion: "0.147.0", PublicModel: testModel, ExperimentID: testExperiment,
				TurnsRequested: 10, TurnsCompleted: 10, ParseOK: boolPtr(true), PhysicalModelLeak: boolPtr(false), SessionIDObservable: boolPtr(true), SessionContinuity: boolPtr(true),
			},
		},
		{
			name: "rejects client cache expectation mismatch",
			summary: clientSummary{
				Status: "pass", Client: "codex", ClientVersion: "0.147.0", PublicModel: testModel, ExperimentID: testExperiment,
				TurnsRequested: 10, TurnsCompleted: 10, ParseOK: boolPtr(true), PhysicalModelLeak: boolPtr(false), SessionIDObservable: boolPtr(true), SessionContinuity: boolPtr(true), CacheExpectation: "not_requested",
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, tt.valid, validSummary(tt.summary, testModel, testExperiment, 10))
		})
	}
}

func TestAuditFailsClosedAcrossSessionAndDatabaseContracts(t *testing.T) {
	t.Parallel()
	mainDB, logDB := newAuditFixture(t, 10)
	summary := validClientSummary()
	summary.ClientVersion = "unversioned"
	require.NoError(t, mainDB.Table("auto_route_evaluations").Where("request_id = ?", "sensitive-request-02").Update("retry_after_output", true).Error)
	require.NoError(t, mainDB.Table("billing_ledgers").Where("request_id = ?", "sensitive-request-03").Update("actual_quota", -1).Error)
	require.NoError(t, mainDB.Table("supplier_request_attempts").Where("request_id = ?", "sensitive-request-04").Update("status", "failed").Error)
	require.NoError(t, logDB.Table("logs").Where("request_id = ?", "sensitive-request-05").Update("model_name", "private-physical-model").Error)

	got, err := audit(context.Background(), mainDB, logDB, summary, testModel, testExperiment, 10)

	require.NoError(t, err)
	assert.Equal(t, "fail", got.Status)
	assert.ElementsMatch(t, []string{
		"summary_contract",
		"retry_after_output",
		"billing_non_negative",
		"supplier_attempts",
		"consume_logs",
	}, got.FailedChecks)
}

func TestRunOutputIsAggregateAndRedacted(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	mainPath := filepath.Join(dir, "main.db")
	logPath := filepath.Join(dir, "log.db")
	summaryPath := filepath.Join(dir, "summary.json")
	mainDB, logDB := openFixtureDatabases(t, mainPath, logPath)
	populateFixture(t, mainDB, logDB, 10)
	closeDB(t, mainDB)
	closeDB(t, logDB)
	raw, err := common.Marshal(validClientSummary())
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(summaryPath, raw, 0o600))

	var output bytes.Buffer
	err = run(context.Background(), []string{
		"-summary", summaryPath,
		"-main-db", mainPath,
		"-log-db", logPath,
		"-model", testModel,
		"-experiment-id", testExperiment,
		"-expected-turns", "10",
	}, &output)

	require.NoError(t, err)
	assert.Contains(t, output.String(), `"status":"pass"`)
	for _, secret := range []string{
		"sensitive-request", testExperiment, testModel, "private", "channel", "session", "prompt", "https://",
	} {
		assert.NotContains(t, output.String(), secret)
	}
}

func TestOpenReadOnlySQLiteRejectsWrites(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "main.db")
	db, _ := openFixtureDatabases(t, path, filepath.Join(t.TempDir(), "log.db"))
	closeDB(t, db)

	readOnly, closer, err := openReadOnlySQLite(path, "main")
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, closer.Close()) })
	assert.Error(t, readOnly.Exec("INSERT INTO auto_route_evaluations (request_id) VALUES ('write')").Error)
}

func validClientSummary() clientSummary {
	return clientSummary{
		Status: "pass", Client: "codex", ClientVersion: "0.147.0", PublicModel: testModel,
		ExperimentID: testExperiment, TurnsRequested: 10, TurnsCompleted: 10,
		SessionIDObservable: boolPtr(true), SessionContinuity: boolPtr(true), ParseOK: boolPtr(true), PhysicalModelLeak: boolPtr(false),
		CacheExpectation: "required",
	}
}

func boolPtr(value bool) *bool {
	return &value
}

func newAuditFixture(t *testing.T, turns int) (*gorm.DB, *gorm.DB) {
	t.Helper()
	dir := t.TempDir()
	mainDB, logDB := openFixtureDatabases(t, filepath.Join(dir, "main.db"), filepath.Join(dir, "log.db"))
	populateFixture(t, mainDB, logDB, turns)
	return mainDB, logDB
}

func openFixtureDatabases(t *testing.T, mainPath, logPath string) (*gorm.DB, *gorm.DB) {
	t.Helper()
	mainDB, err := gorm.Open(sqlite.Open(mainPath), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
	require.NoError(t, err)
	logDB, err := gorm.Open(sqlite.Open(logPath), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
	require.NoError(t, err)
	t.Cleanup(func() {
		closeDBIfOpen(t, mainDB)
		closeDBIfOpen(t, logDB)
	})
	statements := []string{
		`CREATE TABLE auto_route_evaluations (id INTEGER PRIMARY KEY, request_id TEXT, experiment_id TEXT, virtual_model TEXT, attempt_count INTEGER, attempts TEXT, gateway_outcome TEXT, successful_attempt_index INTEGER, output_started INTEGER, retry_after_output INTEGER, requirements TEXT, created_at INTEGER)`,
		`CREATE TABLE billing_ledgers (request_id TEXT, initial_reserved INTEGER, funding_reserved INTEGER, token_reserved INTEGER, actual_quota INTEGER, status TEXT, cache_policy_revision TEXT, tokenizer_revision TEXT, virtual_prefix_hash TEXT, virtual_cache_status TEXT, virtual_cache_read_tokens INTEGER, virtual_cache_write_tokens INTEGER, provider_cache_read_tokens INTEGER, provider_cache_write_tokens INTEGER)`,
		`CREATE TABLE supplier_request_attempts (request_id TEXT, attempt_index INTEGER, status TEXT, was_dispatched INTEGER, output_started INTEGER)`,
	}
	for _, statement := range statements {
		require.NoError(t, mainDB.Exec(statement).Error)
	}
	require.NoError(t, logDB.Exec(`CREATE TABLE logs (request_id TEXT, type INTEGER, model_name TEXT, quota INTEGER, prompt_tokens INTEGER, completion_tokens INTEGER, content TEXT, channel_id INTEGER)`).Error)
	return mainDB, logDB
}

func populateFixture(t *testing.T, mainDB, logDB *gorm.DB, turns int) {
	t.Helper()
	for index := 0; index < turns; index++ {
		requestID := fmt.Sprintf("sensitive-request-%02d", index)
		attempts, err := common.Marshal([]evaluationAttempt{{Index: 0, Outcome: "success"}})
		require.NoError(t, err)
		require.NoError(t, mainDB.Exec(`INSERT INTO auto_route_evaluations
				(id, request_id, experiment_id, virtual_model, attempt_count, attempts, gateway_outcome, successful_attempt_index, output_started, retry_after_output, requirements, created_at)
				VALUES (?, ?, ?, ?, 1, ?, 'succeeded', 0, 1, 0, ?, ?)`, index+1, requestID, testExperiment, testModel, string(attempts),
			`{"IngressProtocol":"openai-responses","CacheRead":true,"CacheWrite5m":true,"VirtualCache":true}`, index+1).Error)
		cacheStatus := "hit"
		cacheRead := 100
		cacheWrite := 10
		if index == 0 {
			cacheStatus = "miss"
			cacheRead = 0
			cacheWrite = 110
		}
		require.NoError(t, mainDB.Exec(`INSERT INTO billing_ledgers
			(request_id, initial_reserved, funding_reserved, token_reserved, actual_quota, status, cache_policy_revision, tokenizer_revision, virtual_prefix_hash, virtual_cache_status, virtual_cache_read_tokens, virtual_cache_write_tokens, provider_cache_read_tokens, provider_cache_write_tokens)
			VALUES (?, 20, 20, 20, 15, 'settled', 'policy-v1', 'tokenizer-v1', ?, ?, ?, ?, 0, 0)`, requestID, fmt.Sprintf("private-prefix-%02d", index), cacheStatus, cacheRead, cacheWrite).Error)
		require.NoError(t, mainDB.Exec(`INSERT INTO supplier_request_attempts (request_id, attempt_index, status, was_dispatched, output_started) VALUES (?, 0, 'succeeded', 1, 1)`, requestID).Error)
		require.NoError(t, logDB.Exec(`INSERT INTO logs (request_id, type, model_name, quota, prompt_tokens, completion_tokens, content, channel_id) VALUES (?, 2, ?, 15, 100, 10, 'sensitive prompt', 99)`, requestID, testModel).Error)
	}
}

func appendClaudeAuxiliaryFixture(t *testing.T, mainDB, logDB *gorm.DB, index int, gatewayOutcome, billingStatus, supplierStatus string, consumeLog, outputStarted bool) {
	t.Helper()
	requestID := fmt.Sprintf("sensitive-request-auxiliary-%02d", index)
	attemptOutcome := "success"
	var successfulAttemptIndex any = 0
	if gatewayOutcome == "canceled" {
		attemptOutcome = "canceled"
		successfulAttemptIndex = nil
	}
	attempts, err := common.Marshal([]evaluationAttempt{{Index: 0, Outcome: attemptOutcome, OutputStarted: outputStarted}})
	require.NoError(t, err)
	require.NoError(t, mainDB.Exec(`INSERT INTO auto_route_evaluations
			(id, request_id, experiment_id, virtual_model, attempt_count, attempts, gateway_outcome, successful_attempt_index, output_started, retry_after_output, requirements, created_at)
			VALUES (?, ?, ?, ?, 1, ?, ?, ?, ?, 0, ?, ?)`, index, requestID, testExperiment, testModel, string(attempts), gatewayOutcome,
		successfulAttemptIndex, outputStarted, `{"IngressProtocol":"anthropic-messages","VirtualCache":true}`, index).Error)
	actualQuota := 0
	if outputStarted {
		actualQuota = 20
	}
	require.NoError(t, mainDB.Exec(`INSERT INTO billing_ledgers
		(request_id, initial_reserved, funding_reserved, token_reserved, actual_quota, status, cache_policy_revision, tokenizer_revision, virtual_prefix_hash, virtual_cache_status, virtual_cache_read_tokens, virtual_cache_write_tokens, provider_cache_read_tokens, provider_cache_write_tokens)
		VALUES (?, 20, 20, 20, ?, ?, '', '', '', '', 0, 0, 0, 0)`, requestID, actualQuota, billingStatus).Error)
	require.NoError(t, mainDB.Exec(`INSERT INTO supplier_request_attempts (request_id, attempt_index, status, was_dispatched, output_started) VALUES (?, 0, ?, 1, ?)`, requestID, supplierStatus, outputStarted).Error)
	if consumeLog {
		require.NoError(t, logDB.Exec(`INSERT INTO logs (request_id, type, model_name, quota, prompt_tokens, completion_tokens, content, channel_id) VALUES (?, 2, ?, ?, 0, 0, '', 99)`, requestID, testModel, actualQuota).Error)
	}
}

func closeDB(t *testing.T, db *gorm.DB) {
	t.Helper()
	sqlDB, err := db.DB()
	require.NoError(t, err)
	require.NoError(t, sqlDB.Close())
}

func closeDBIfOpen(t *testing.T, db *gorm.DB) {
	t.Helper()
	sqlDB, err := db.DB()
	if err == nil {
		_ = sqlDB.Close()
	}
}
