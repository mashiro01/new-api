package main

import (
	"context"
	"database/sql"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/glebarez/sqlite"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

const maxSummaryBytes = 1 << 20

var (
	errChecksFailed = errors.New("one or more session audit checks failed")
	experimentIDRE  = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._:-]{0,63}$`)
	publicModelRE   = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._:/-]{0,190}$`)
	pinnedVersions  = map[string]string{
		"claude-code": "2.1.220",
		"codex":       "0.147.0",
		"opencode":    "1.18.9",
	}
	expectedCacheExpectations = map[string]string{
		"claude-code": "required",
		"codex":       "required",
		"opencode":    "not_requested",
	}
	checkNames = []string{
		"summary_contract",
		"evaluation_count",
		"evaluation_request_ids",
		"evaluation_outcomes",
		"evaluation_attempts",
		"billing_exact_once",
		"billing_non_negative",
		"supplier_attempts",
		"retry_after_output",
		"consume_logs",
		"virtual_cache_cold_warm",
		"cache_evidence_independent",
	}
)

type clientSummary struct {
	Status              string `json:"status"`
	Client              string `json:"client"`
	ClientVersion       string `json:"client_version"`
	PublicModel         string `json:"public_model"`
	ExperimentID        string `json:"experiment_id"`
	RequestedTurns      int    `json:"requested_turns"`
	TurnsRequested      int    `json:"turns_requested"`
	CompletedTurns      int    `json:"completed_turns"`
	TurnsCompleted      int    `json:"turns_completed"`
	ParseOK             *bool  `json:"parse_ok"`
	PhysicalModelLeak   *bool  `json:"physical_model_leak"`
	SessionIDObservable *bool  `json:"session_id_observable"`
	SessionContinuity   *bool  `json:"session_continuity"`
	SameSession         *bool  `json:"same_session"`
	ContextCheckPassed  *bool  `json:"context_check_passed"`
	CacheExpectation    string `json:"cache_expectation"`
}

type evaluationRow struct {
	ID                     int64  `gorm:"column:id"`
	RequestID              string `gorm:"column:request_id"`
	VirtualModel           string `gorm:"column:virtual_model"`
	AttemptCount           int    `gorm:"column:attempt_count"`
	Attempts               string `gorm:"column:attempts"`
	GatewayOutcome         string `gorm:"column:gateway_outcome"`
	SuccessfulAttemptIndex *int   `gorm:"column:successful_attempt_index"`
	OutputStarted          bool   `gorm:"column:output_started"`
	RetryAfterOutput       bool   `gorm:"column:retry_after_output"`
	Requirements           string `gorm:"column:requirements"`
	CreatedAt              int64  `gorm:"column:created_at"`
}

type evaluationAttempt struct {
	Index         int    `json:"index"`
	Outcome       string `json:"outcome"`
	OutputStarted bool   `json:"output_started"`
}

type billingRow struct {
	RequestID                string `gorm:"column:request_id"`
	InitialReserved          int64  `gorm:"column:initial_reserved"`
	FundingReserved          int64  `gorm:"column:funding_reserved"`
	TokenReserved            int64  `gorm:"column:token_reserved"`
	ActualQuota              int64  `gorm:"column:actual_quota"`
	Status                   string `gorm:"column:status"`
	CachePolicyRevision      string `gorm:"column:cache_policy_revision"`
	TokenizerRevision        string `gorm:"column:tokenizer_revision"`
	VirtualPrefixHash        string `gorm:"column:virtual_prefix_hash"`
	VirtualCacheStatus       string `gorm:"column:virtual_cache_status"`
	VirtualCacheReadTokens   int64  `gorm:"column:virtual_cache_read_tokens"`
	VirtualCacheWriteTokens  int64  `gorm:"column:virtual_cache_write_tokens"`
	ProviderCacheReadTokens  int64  `gorm:"column:provider_cache_read_tokens"`
	ProviderCacheWriteTokens int64  `gorm:"column:provider_cache_write_tokens"`
}

type supplierAttempt struct {
	RequestID     string `gorm:"column:request_id"`
	AttemptIndex  int    `gorm:"column:attempt_index"`
	Status        string `gorm:"column:status"`
	WasDispatched bool   `gorm:"column:was_dispatched"`
	OutputStarted bool   `gorm:"column:output_started"`
}

type logRow struct {
	RequestID        string `gorm:"column:request_id"`
	Type             int    `gorm:"column:type"`
	ModelName        string `gorm:"column:model_name"`
	Quota            int    `gorm:"column:quota"`
	PromptTokens     int    `gorm:"column:prompt_tokens"`
	CompletionTokens int    `gorm:"column:completion_tokens"`
}

type checkCount struct {
	Passed  int `json:"passed"`
	Failed  int `json:"failed"`
	Skipped int `json:"skipped"`
}

type report struct {
	Status             string                `json:"status"`
	CacheExpectation   string                `json:"cache_expectation"`
	ExpectedTurns      int                   `json:"expected_turns"`
	PrimaryRequests    int                   `json:"primary_requests"`
	AuxiliaryRequests  int                   `json:"auxiliary_requests"`
	CanceledRequests   int                   `json:"canceled_requests"`
	Evaluations        int                   `json:"evaluations"`
	BillingLedgers     int                   `json:"billing_ledgers"`
	SupplierAttempts   int                   `json:"supplier_attempts"`
	ConsumeLogs        int                   `json:"consume_logs"`
	VirtualCacheMisses int                   `json:"virtual_cache_misses"`
	VirtualCacheHits   int                   `json:"virtual_cache_hits"`
	Checks             map[string]checkCount `json:"checks"`
	FailedChecks       []string              `json:"failed_checks"`
}

func main() {
	if err := run(context.Background(), os.Args[1:], os.Stdout); err != nil {
		fmt.Fprintln(os.Stderr, "session audit failed:", err)
		if errors.Is(err, errChecksFailed) {
			os.Exit(1)
		}
		os.Exit(2)
	}
}

func run(ctx context.Context, args []string, stdout io.Writer) error {
	flags := flag.NewFlagSet("session-audit", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	summaryPath := flags.String("summary", "", "redacted native-client summary JSON")
	mainDBPath := flags.String("main-db", "", "isolated SQLite main database")
	logDBPath := flags.String("log-db", "", "isolated SQLite log database")
	publicModel := flags.String("model", "", "public virtual model")
	experimentID := flags.String("experiment-id", "", "evaluation experiment ID")
	expectedTurns := flags.Int("expected-turns", 0, "expected native-session turns (10, 50, or 100)")
	outPath := flags.String("out", "", "redacted report path; defaults to stdout")
	if err := flags.Parse(args); err != nil {
		return fmt.Errorf("parse flags: %w", err)
	}
	if strings.TrimSpace(*summaryPath) == "" || strings.TrimSpace(*mainDBPath) == "" || strings.TrimSpace(*logDBPath) == "" ||
		!publicModelRE.MatchString(strings.TrimSpace(*publicModel)) || !experimentIDRE.MatchString(strings.TrimSpace(*experimentID)) {
		return errors.New("valid -summary, -main-db, -log-db, -model and -experiment-id are required")
	}
	if *expectedTurns != 10 && *expectedTurns != 50 && *expectedTurns != 100 {
		return errors.New("-expected-turns must be 10, 50, or 100")
	}

	summary, err := loadSummary(*summaryPath)
	if err != nil {
		return err
	}
	mainDB, mainSQL, err := openReadOnlySQLite(*mainDBPath, "main")
	if err != nil {
		return err
	}
	logDB, logSQL, err := openReadOnlySQLite(*logDBPath, "log")
	if err != nil {
		_ = mainSQL.Close()
		return err
	}

	report, auditErr := audit(ctx, mainDB, logDB, summary, strings.TrimSpace(*publicModel), strings.TrimSpace(*experimentID), *expectedTurns)
	closeErr := errors.Join(mainSQL.Close(), logSQL.Close())
	if auditErr != nil || closeErr != nil {
		return errors.Join(auditErr, closeErr)
	}
	raw, err := common.Marshal(report)
	if err != nil {
		return fmt.Errorf("marshal redacted report: %w", err)
	}
	raw = append(raw, '\n')
	if strings.TrimSpace(*outPath) == "" {
		if _, err := stdout.Write(raw); err != nil {
			return fmt.Errorf("write redacted report: %w", err)
		}
	} else if err := writePrivateFile(*outPath, raw); err != nil {
		return err
	}
	if report.Status != "pass" {
		return errChecksFailed
	}
	return nil
}

func loadSummary(path string) (clientSummary, error) {
	file, err := os.Open(filepath.Clean(path))
	if err != nil {
		return clientSummary{}, fmt.Errorf("open summary: %w", err)
	}
	info, err := file.Stat()
	if err != nil {
		return clientSummary{}, fmt.Errorf("stat summary: %w", errors.Join(err, file.Close()))
	}
	if !info.Mode().IsRegular() || info.Size() <= 0 || info.Size() > maxSummaryBytes {
		_ = file.Close()
		return clientSummary{}, errors.New("summary must be a non-empty regular file no larger than 1 MiB")
	}
	raw, err := io.ReadAll(io.LimitReader(file, maxSummaryBytes+1))
	closeErr := file.Close()
	if err != nil || closeErr != nil {
		return clientSummary{}, fmt.Errorf("read summary: %w", errors.Join(err, closeErr))
	}
	var summary clientSummary
	if err := common.Unmarshal(raw, &summary); err != nil {
		return clientSummary{}, fmt.Errorf("decode summary: %w", err)
	}
	return summary, nil
}

func openReadOnlySQLite(path, label string) (*gorm.DB, *sql.DB, error) {
	absolute, err := filepath.Abs(filepath.Clean(path))
	if err != nil {
		return nil, nil, fmt.Errorf("resolve %s database path: %w", label, err)
	}
	info, err := os.Stat(absolute)
	if err != nil {
		return nil, nil, fmt.Errorf("stat %s database: %w", label, err)
	}
	if !info.Mode().IsRegular() {
		return nil, nil, fmt.Errorf("%s database must be a regular file", label)
	}
	dsn := url.URL{Scheme: "file", Path: absolute}
	query := dsn.Query()
	query.Set("mode", "ro")
	query.Add("_pragma", "query_only(1)")
	dsn.RawQuery = query.Encode()
	db, err := gorm.Open(sqlite.Open(dsn.String()), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
	if err != nil {
		return nil, nil, fmt.Errorf("open isolated %s database read-only: %w", label, err)
	}
	sqlDB, err := db.DB()
	if err != nil {
		return nil, nil, fmt.Errorf("get %s database connection: %w", label, err)
	}
	return db, sqlDB, nil
}

func audit(ctx context.Context, mainDB, logDB *gorm.DB, summary clientSummary, publicModel, experimentID string, expectedTurns int) (report, error) {
	r := report{
		Status: "pass", CacheExpectation: summary.CacheExpectation, ExpectedTurns: expectedTurns,
		Checks: make(map[string]checkCount, len(checkNames)), FailedChecks: []string{},
	}
	failed := make(map[string]bool, len(checkNames))
	failed["summary_contract"] = !validSummary(summary, publicModel, experimentID, expectedTurns)

	var evaluations []evaluationRow
	if err := mainDB.WithContext(ctx).Table("auto_route_evaluations").
		Select("id, request_id, virtual_model, attempt_count, attempts, gateway_outcome, successful_attempt_index, output_started, retry_after_output, requirements, created_at").
		Where("experiment_id = ?", experimentID).Order("created_at ASC, id ASC").Find(&evaluations).Error; err != nil {
		return report{}, fmt.Errorf("query evaluations: %w", err)
	}
	r.Evaluations = len(evaluations)
	requestIDs := make([]string, 0, len(evaluations))
	seenRequests := make(map[string]bool, len(evaluations))
	for _, evaluation := range evaluations {
		requestID := strings.TrimSpace(evaluation.RequestID)
		if requestID == "" || seenRequests[requestID] {
			failed["evaluation_request_ids"] = true
		}
		seenRequests[requestID] = true
		requestIDs = append(requestIDs, requestID)
		if evaluation.VirtualModel != publicModel ||
			(evaluation.GatewayOutcome != "succeeded" && evaluation.GatewayOutcome != "canceled") {
			failed["evaluation_outcomes"] = true
		}
		if evaluation.GatewayOutcome == "canceled" {
			r.CanceledRequests++
		}
		if evaluation.RetryAfterOutput {
			failed["retry_after_output"] = true
		}
		if !validEvaluationAttempts(evaluation) {
			failed["evaluation_attempts"] = true
		}
	}

	var ledgers []billingRow
	if len(requestIDs) > 0 {
		if err := mainDB.WithContext(ctx).Table("billing_ledgers").
			Select("request_id, initial_reserved, funding_reserved, token_reserved, actual_quota, status, cache_policy_revision, tokenizer_revision, virtual_prefix_hash, virtual_cache_status, virtual_cache_read_tokens, virtual_cache_write_tokens, provider_cache_read_tokens, provider_cache_write_tokens").
			Where("request_id IN ?", requestIDs).Find(&ledgers).Error; err != nil {
			return report{}, fmt.Errorf("query billing ledgers: %w", err)
		}
	}
	r.BillingLedgers = len(ledgers)
	ledgerByRequest := make(map[string][]billingRow, len(ledgers))
	for _, ledger := range ledgers {
		ledgerByRequest[ledger.RequestID] = append(ledgerByRequest[ledger.RequestID], ledger)
	}
	seenSessionCacheRequest := false
	for _, evaluation := range evaluations {
		rows := ledgerByRequest[evaluation.RequestID]
		if len(rows) != 1 {
			failed["billing_exact_once"] = true
			failed["cache_evidence_independent"] = true
			if summary.CacheExpectation == "required" {
				failed["virtual_cache_cold_warm"] = true
			}
			continue
		}
		ledger := rows[0]
		expectedBillingStatus := "settled"
		if evaluation.GatewayOutcome == "canceled" && !evaluation.OutputStarted {
			expectedBillingStatus = "refunded"
		}
		if ledger.Status != expectedBillingStatus {
			failed["billing_exact_once"] = true
		}
		if evaluation.GatewayOutcome == "canceled" && !evaluation.OutputStarted && ledger.ActualQuota != 0 {
			failed["billing_exact_once"] = true
		}
		if ledger.InitialReserved < 0 || ledger.FundingReserved < 0 || ledger.TokenReserved < 0 || ledger.ActualQuota < 0 {
			failed["billing_non_negative"] = true
		}
		switch summary.CacheExpectation {
		case "required":
			validCache := strings.TrimSpace(ledger.CachePolicyRevision) != "" && strings.TrimSpace(ledger.TokenizerRevision) != "" &&
				strings.TrimSpace(ledger.VirtualPrefixHash) != "" && (ledger.VirtualCacheStatus == "miss" || ledger.VirtualCacheStatus == "hit")
			if ledger.VirtualCacheReadTokens < 0 || ledger.VirtualCacheWriteTokens < 0 ||
				ledger.ProviderCacheReadTokens < 0 || ledger.ProviderCacheWriteTokens < 0 {
				failed["cache_evidence_independent"] = true
			}
			cacheRequested, claudeAuxiliary := classifyCacheRequirements(evaluation.Requirements, summary.Client)
			if cacheRequested && validCache && evaluation.GatewayOutcome == "succeeded" {
				r.PrimaryRequests++
				if !seenSessionCacheRequest && ledger.VirtualCacheStatus != "miss" {
					failed["virtual_cache_cold_warm"] = true
				}
				seenSessionCacheRequest = true
			} else if claudeAuxiliary && cacheEvidenceEmpty(ledger) {
				r.AuxiliaryRequests++
			} else {
				failed["cache_evidence_independent"] = true
			}
			if validCache && ledger.VirtualCacheStatus == "miss" {
				r.VirtualCacheMisses++
			}
			if validCache && ledger.VirtualCacheStatus == "hit" {
				r.VirtualCacheHits++
			}
		case "not_requested":
			r.PrimaryRequests++
			if ledger.VirtualCacheStatus != "" || ledger.VirtualCacheReadTokens != 0 || ledger.VirtualCacheWriteTokens != 0 ||
				ledger.ProviderCacheReadTokens != 0 || ledger.ProviderCacheWriteTokens != 0 {
				failed["cache_evidence_independent"] = true
			}
		default:
			failed["cache_evidence_independent"] = true
			failed["virtual_cache_cold_warm"] = true
		}
	}
	if r.PrimaryRequests != expectedTurns || r.PrimaryRequests+r.AuxiliaryRequests != len(evaluations) ||
		(summary.Client == "claude-code" && r.AuxiliaryRequests > 1) ||
		(summary.Client != "claude-code" && r.AuxiliaryRequests != 0) {
		failed["evaluation_count"] = true
	}
	if summary.CacheExpectation == "required" && len(evaluations) > 1 && r.VirtualCacheHits == 0 {
		failed["virtual_cache_cold_warm"] = true
	}

	var attempts []supplierAttempt
	if len(requestIDs) > 0 {
		if err := mainDB.WithContext(ctx).Table("supplier_request_attempts").
			Select("request_id, attempt_index, status, was_dispatched, output_started").
			Where("request_id IN ?", requestIDs).Order("request_id ASC, attempt_index ASC").Find(&attempts).Error; err != nil {
			return report{}, fmt.Errorf("query supplier attempts: %w", err)
		}
	}
	r.SupplierAttempts = len(attempts)
	attemptsByRequest := make(map[string][]supplierAttempt, len(evaluations))
	for _, attempt := range attempts {
		attemptsByRequest[attempt.RequestID] = append(attemptsByRequest[attempt.RequestID], attempt)
	}
	for _, evaluation := range evaluations {
		rows := attemptsByRequest[evaluation.RequestID]
		if !validSupplierAttempts(rows, evaluation.AttemptCount, evaluation.GatewayOutcome) {
			failed["supplier_attempts"] = true
		}
		if hasRetryAfterOutput(rows) {
			failed["retry_after_output"] = true
		}
	}

	var logs []logRow
	if len(requestIDs) > 0 {
		if err := logDB.WithContext(ctx).Table("logs").
			Select("request_id, type, model_name, quota, prompt_tokens, completion_tokens").
			Where("request_id IN ?", requestIDs).Find(&logs).Error; err != nil {
			return report{}, fmt.Errorf("query logs: %w", err)
		}
	}
	consumeByRequest := make(map[string][]logRow, len(evaluations))
	for _, row := range logs {
		if row.Type == 2 {
			r.ConsumeLogs++
			consumeByRequest[row.RequestID] = append(consumeByRequest[row.RequestID], row)
		}
	}
	for _, evaluation := range evaluations {
		rows := consumeByRequest[evaluation.RequestID]
		if evaluation.GatewayOutcome == "canceled" && !evaluation.OutputStarted {
			if len(rows) != 0 {
				failed["consume_logs"] = true
			}
			continue
		}
		if len(rows) != 1 || rows[0].ModelName != publicModel || rows[0].Quota < 0 || rows[0].PromptTokens < 0 || rows[0].CompletionTokens < 0 {
			failed["consume_logs"] = true
		}
	}

	for _, name := range checkNames {
		if name == "virtual_cache_cold_warm" && summary.CacheExpectation == "not_requested" {
			r.Checks[name] = checkCount{Skipped: 1}
			continue
		}
		if failed[name] {
			r.Status = "fail"
			r.Checks[name] = checkCount{Failed: 1}
			r.FailedChecks = append(r.FailedChecks, name)
		} else {
			r.Checks[name] = checkCount{Passed: 1}
		}
	}
	return r, nil
}

func validSummary(summary clientSummary, publicModel, experimentID string, expectedTurns int) bool {
	requestedValid := turnAliasesMatch(summary.RequestedTurns, summary.TurnsRequested, expectedTurns)
	completedValid := turnAliasesMatch(summary.CompletedTurns, summary.TurnsCompleted, expectedTurns)
	continuity := boolValue(summary.SessionContinuity) || boolValue(summary.SameSession)
	sessionObservable := boolValue(summary.SessionIDObservable) || boolValue(summary.SameSession)
	version, knownClient := pinnedVersions[summary.Client]
	contextValid := summary.Client != "opencode" || boolValue(summary.ContextCheckPassed)
	cacheExpectationValid := summary.CacheExpectation == expectedCacheExpectations[summary.Client]
	return summary.Status == "pass" && knownClient && summary.ClientVersion == version && summary.PublicModel == publicModel &&
		summary.ExperimentID == experimentID && requestedValid && completedValid && boolValue(summary.ParseOK) &&
		summary.PhysicalModelLeak != nil && !*summary.PhysicalModelLeak && sessionObservable && continuity && contextValid && cacheExpectationValid
}

func turnAliasesMatch(first, second, expected int) bool {
	if first == 0 && second == 0 {
		return false
	}
	if first != 0 && second != 0 && first != second {
		return false
	}
	return first == expected || second == expected
}

func boolValue(value *bool) bool {
	return value != nil && *value
}

func validEvaluationAttempts(evaluation evaluationRow) bool {
	if evaluation.AttemptCount <= 0 {
		return false
	}
	if evaluation.GatewayOutcome == "succeeded" && (evaluation.SuccessfulAttemptIndex == nil ||
		*evaluation.SuccessfulAttemptIndex < 0 || *evaluation.SuccessfulAttemptIndex >= evaluation.AttemptCount) {
		return false
	}
	if evaluation.GatewayOutcome == "canceled" && evaluation.SuccessfulAttemptIndex != nil {
		return false
	}
	var attempts []evaluationAttempt
	if err := common.Unmarshal([]byte(evaluation.Attempts), &attempts); err != nil || len(attempts) != evaluation.AttemptCount {
		return false
	}
	seen := make(map[int]bool, len(attempts))
	matchedTerminalOutcome := false
	for _, attempt := range attempts {
		if attempt.Index < 0 || attempt.Index >= evaluation.AttemptCount || seen[attempt.Index] {
			return false
		}
		seen[attempt.Index] = true
		if evaluation.GatewayOutcome == "succeeded" && attempt.Index == *evaluation.SuccessfulAttemptIndex && attempt.Outcome == "success" {
			matchedTerminalOutcome = true
		}
		if evaluation.GatewayOutcome == "canceled" && attempt.Outcome == "canceled" {
			matchedTerminalOutcome = true
		}
	}
	return matchedTerminalOutcome
}

func validSupplierAttempts(attempts []supplierAttempt, expected int, gatewayOutcome string) bool {
	if expected <= 0 || len(attempts) != expected {
		return false
	}
	seen := make(map[int]bool, len(attempts))
	matchedTerminalOutcome := false
	for _, attempt := range attempts {
		if attempt.AttemptIndex < 0 || attempt.AttemptIndex >= expected || seen[attempt.AttemptIndex] {
			return false
		}
		seen[attempt.AttemptIndex] = true
		if attempt.WasDispatched && gatewayOutcome == "succeeded" && attempt.Status == "succeeded" {
			matchedTerminalOutcome = true
		}
		if attempt.WasDispatched && gatewayOutcome == "canceled" && attempt.Status == "canceled" {
			matchedTerminalOutcome = true
		}
	}
	return matchedTerminalOutcome
}

func cacheEvidenceEmpty(ledger billingRow) bool {
	return strings.TrimSpace(ledger.CachePolicyRevision) == "" && strings.TrimSpace(ledger.TokenizerRevision) == "" &&
		strings.TrimSpace(ledger.VirtualPrefixHash) == "" && ledger.VirtualCacheStatus == "" &&
		ledger.VirtualCacheReadTokens == 0 && ledger.VirtualCacheWriteTokens == 0 &&
		ledger.ProviderCacheReadTokens == 0 && ledger.ProviderCacheWriteTokens == 0
}

func classifyCacheRequirements(raw, client string) (cacheRequested, claudeAuxiliary bool) {
	var requirements struct {
		IngressProtocol string
		CacheRead       bool
		CacheWrite5m    bool
		CacheWrite1h    bool
		VirtualCache    bool
	}
	if common.UnmarshalJsonStr(raw, &requirements) != nil || !requirements.VirtualCache {
		return false, false
	}
	cacheRequested = requirements.CacheRead || requirements.CacheWrite5m || requirements.CacheWrite1h
	claudeAuxiliary = client == "claude-code" && requirements.IngressProtocol == "anthropic-messages" && !cacheRequested
	return cacheRequested, claudeAuxiliary
}

func hasRetryAfterOutput(attempts []supplierAttempt) bool {
	sort.Slice(attempts, func(i, j int) bool { return attempts[i].AttemptIndex < attempts[j].AttemptIndex })
	for index, attempt := range attempts {
		if attempt.OutputStarted && index < len(attempts)-1 {
			return true
		}
	}
	return false
}

func writePrivateFile(path string, raw []byte) error {
	file, err := os.OpenFile(filepath.Clean(path), os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return fmt.Errorf("open redacted report: %w", err)
	}
	if err := file.Chmod(0o600); err != nil {
		return fmt.Errorf("restrict redacted report permissions: %w", errors.Join(err, file.Close()))
	}
	if _, err := file.Write(raw); err != nil {
		return fmt.Errorf("write redacted report: %w", errors.Join(err, file.Close()))
	}
	if err := file.Close(); err != nil {
		return fmt.Errorf("close redacted report: %w", err)
	}
	return nil
}
