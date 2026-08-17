package main

import (
	"bufio"
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"math"
	"net/url"
	"os"
	"path/filepath"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/glebarez/sqlite"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

const (
	consumeLog    = 2
	maxResultLine = 1 << 20
)

var errAuditChecks = errors.New("one or more audit checks failed")

var checkNames = []string{
	"result_status_pass",
	"request_id_unique",
	"runner_public_model",
	"runner_usage_non_negative",
	"single_consume_log",
	"log_public_model",
	"log_usage_non_negative",
	"log_quota_non_negative",
	"admin_auto_route_present",
	"admin_usage_billing_path_present",
	"attempt_chain_present",
	"retry_after_output_zero",
}

type runnerResult struct {
	RequestID      string         `json:"request_id"`
	RequestedModel string         `json:"requested_model"`
	Status         string         `json:"status"`
	PublicModels   []string       `json:"public_models"`
	Usage          map[string]int `json:"usage"`
}

type logRow struct {
	Type             int    `gorm:"column:type"`
	ModelName        string `gorm:"column:model_name"`
	Quota            int    `gorm:"column:quota"`
	PromptTokens     int    `gorm:"column:prompt_tokens"`
	CompletionTokens int    `gorm:"column:completion_tokens"`
	Other            string `gorm:"column:other"`
}

type checkCount struct {
	Passed int `json:"passed"`
	Failed int `json:"failed"`
}

type auditFailure struct {
	RequestID string   `json:"request_id"`
	Checks    []string `json:"checks"`
}

type auditReport struct {
	Status                 string                        `json:"status"`
	AuditedRequests        int                           `json:"audited_requests"`
	PassedRequests         int                           `json:"passed_requests"`
	FailedRequests         int                           `json:"failed_requests"`
	Checks                 map[string]checkCount         `json:"checks"`
	Failures               []auditFailure                `json:"failures"`
	SupplierReconciliation supplierReconciliationSummary `json:"supplier_reconciliation"`
}

// supplierReconciliationSummary deliberately separates the final user charge
// from supplier evidence. A consume-log quota is not proof of what a provider
// invoiced, especially when Auto retried a failed physical attempt.
type supplierReconciliationSummary struct {
	Status                    string   `json:"status"`
	PhysicalTransportAttempts int      `json:"physical_transport_attempts"`
	FailedPhysicalAttempts    int      `json:"failed_physical_attempts"`
	AttemptsWithSupplierUsage int      `json:"attempts_with_supplier_usage"`
	AttemptsWithSupplierCost  int      `json:"attempts_with_supplier_cost"`
	FinalUserCharges          int      `json:"final_user_charges"`
	MissingEvidence           []string `json:"missing_evidence"`
}

type consumeEvidence struct {
	RequestID string
	Quota     int
}

type supplierAttemptEvidence struct {
	RequestID            string `gorm:"column:request_id"`
	AttemptIndex         int    `gorm:"column:attempt_index"`
	Status               string `gorm:"column:status"`
	WasDispatched        bool   `gorm:"column:was_dispatched"`
	PromptTokens         int64  `gorm:"column:prompt_tokens"`
	CompletionTokens     int64  `gorm:"column:completion_tokens"`
	ReasoningTokens      int64  `gorm:"column:reasoning_tokens"`
	CacheReadTokens      int64  `gorm:"column:cache_read_tokens"`
	CacheWriteTokens5m   int64  `gorm:"column:cache_write_tokens_5m"`
	CacheWriteTokens1h   int64  `gorm:"column:cache_write_tokens_1h"`
	EstimatedCostMicros  int64  `gorm:"column:estimated_cost_micros"`
	ReconciledCostMicros int64  `gorm:"column:reconciled_cost_micros"`
	ReconciliationStatus string `gorm:"column:reconciliation_status"`
	ReconciledAt         int64  `gorm:"column:reconciled_at"`
}

func main() {
	if err := run(context.Background(), os.Args[1:], os.Stdout); err != nil {
		fmt.Fprintln(os.Stderr, "audit failed:", err)
		if errors.Is(err, errAuditChecks) {
			os.Exit(1)
		}
		os.Exit(2)
	}
}

func run(ctx context.Context, args []string, stdout io.Writer) error {
	flags := flag.NewFlagSet("client-e2e-audit", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	resultsPath := flags.String("results", "", "redacted client E2E JSONL")
	logDBPath := flags.String("log-db", "", "isolated SQLite log database")
	publicModel := flags.String("model", "", "public Auto model under audit")
	outPath := flags.String("out", "", "redacted report path; defaults to stdout")
	requireSupplierReconciliation := flags.Bool("require-supplier-reconciliation", false, "fail unless every physical attempt has supplier usage and cost evidence")
	if err := flags.Parse(args); err != nil {
		return fmt.Errorf("parse flags: %w", err)
	}
	if strings.TrimSpace(*resultsPath) == "" || strings.TrimSpace(*logDBPath) == "" || strings.TrimSpace(*publicModel) == "" {
		return errors.New("-results, -log-db and -model are required")
	}

	results, duplicateIDs, err := loadRunnerResults(*resultsPath)
	if err != nil {
		return err
	}
	db, err := openReadOnlyLogDB(*logDBPath)
	if err != nil {
		return err
	}
	sqlDB, err := db.DB()
	if err != nil {
		return fmt.Errorf("get log database connection: %w", err)
	}

	report, auditErr := audit(ctx, db, results, duplicateIDs, *publicModel)
	closeErr := sqlDB.Close()
	if auditErr != nil {
		return auditErr
	}
	if *requireSupplierReconciliation && report.SupplierReconciliation.Status != "observable" {
		report.Status = "fail"
	}
	if closeErr != nil {
		return fmt.Errorf("close log database: %w", closeErr)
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
	} else {
		file, err := os.OpenFile(filepath.Clean(*outPath), os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
		if err != nil {
			return fmt.Errorf("open redacted report file: %w", err)
		}
		if err := file.Chmod(0o600); err != nil {
			return fmt.Errorf("restrict redacted report permissions: %w", errors.Join(err, file.Close()))
		}
		if _, err := file.Write(raw); err != nil {
			return fmt.Errorf("write redacted report file: %w", errors.Join(err, file.Close()))
		}
		if err := file.Close(); err != nil {
			return fmt.Errorf("close redacted report file: %w", err)
		}
	}
	if report.Status != "pass" {
		return errAuditChecks
	}
	return nil
}

func loadRunnerResults(path string) (results []runnerResult, duplicates map[string]bool, err error) {
	file, err := os.Open(filepath.Clean(path))
	if err != nil {
		return nil, nil, fmt.Errorf("open result JSONL: %w", err)
	}
	defer func() {
		if closeErr := file.Close(); closeErr != nil {
			err = errors.Join(err, fmt.Errorf("close result JSONL: %w", closeErr))
		}
	}()

	results = make([]runnerResult, 0)
	seen := make(map[string]bool)
	duplicates = make(map[string]bool)
	scanner := bufio.NewScanner(file)
	scanner.Buffer(make([]byte, 64*1024), maxResultLine)
	for line := 1; scanner.Scan(); line++ {
		if len(strings.TrimSpace(scanner.Text())) == 0 {
			continue
		}
		var result runnerResult
		if err := common.Unmarshal([]byte(scanner.Text()), &result); err != nil {
			return nil, nil, fmt.Errorf("decode result line %d: %w", line, err)
		}
		result.RequestID = strings.TrimSpace(result.RequestID)
		if result.RequestID == "" {
			return nil, nil, fmt.Errorf("result line %d has no request_id", line)
		}
		if seen[result.RequestID] {
			duplicates[result.RequestID] = true
			continue
		}
		seen[result.RequestID] = true
		results = append(results, result)
	}
	if err := scanner.Err(); err != nil {
		return nil, nil, fmt.Errorf("scan result JSONL: %w", err)
	}
	if len(results) == 0 {
		return nil, nil, errors.New("result JSONL is empty")
	}
	return results, duplicates, nil
}

func openReadOnlyLogDB(path string) (*gorm.DB, error) {
	absolute, err := filepath.Abs(filepath.Clean(path))
	if err != nil {
		return nil, fmt.Errorf("resolve log database path: %w", err)
	}
	info, err := os.Stat(absolute)
	if err != nil {
		return nil, fmt.Errorf("stat log database: %w", err)
	}
	if !info.Mode().IsRegular() {
		return nil, errors.New("log database must be a regular file")
	}

	dsn := url.URL{Scheme: "file", Path: absolute}
	query := dsn.Query()
	query.Set("mode", "ro")
	query.Add("_pragma", "query_only(1)")
	dsn.RawQuery = query.Encode()
	db, err := gorm.Open(sqlite.Open(dsn.String()), &gorm.Config{
		Logger: logger.Default.LogMode(logger.Silent),
	})
	if err != nil {
		return nil, fmt.Errorf("open isolated log database read-only: %w", err)
	}
	return db, nil
}

func audit(ctx context.Context, db *gorm.DB, results []runnerResult, duplicateIDs map[string]bool, publicModel string) (auditReport, error) {
	report := auditReport{
		Status:          "pass",
		AuditedRequests: len(results),
		Checks:          make(map[string]checkCount, len(checkNames)),
		Failures:        make([]auditFailure, 0),
	}
	consumeEvidenceRows := make([]consumeEvidence, 0, len(results))
	for _, name := range checkNames {
		report.Checks[name] = checkCount{}
	}

	for _, result := range results {
		failed := make(map[string]bool)
		failed["result_status_pass"] = result.Status != "pass"
		failed["request_id_unique"] = duplicateIDs[result.RequestID]
		failed["runner_public_model"] = result.RequestedModel != publicModel || !onlyPublicModel(result.PublicModels, publicModel)
		failed["runner_usage_non_negative"] = !usageNonNegative(result.Usage)

		var rows []logRow
		err := db.WithContext(ctx).
			Table("logs").
			Select("type, model_name, quota, prompt_tokens, completion_tokens, other").
			Where("request_id = ?", result.RequestID).
			Find(&rows).Error
		if err != nil {
			return auditReport{}, fmt.Errorf("query logs by request_id: %w", err)
		}
		consumeRows := make([]logRow, 0, 1)
		for _, row := range rows {
			if row.Type == consumeLog {
				consumeRows = append(consumeRows, row)
			}
		}
		validConsumeLog := len(consumeRows) == 1
		failed["single_consume_log"] = !validConsumeLog
		if validConsumeLog {
			row := consumeRows[0]
			failed["log_public_model"] = row.ModelName != publicModel
			failed["log_quota_non_negative"] = row.Quota < 0
			failed["log_usage_non_negative"] = row.PromptTokens < 0 || row.CompletionTokens < 0

			var other map[string]any
			if err := common.Unmarshal([]byte(row.Other), &other); err != nil {
				failed["log_usage_non_negative"] = true
				failed["admin_auto_route_present"] = true
				failed["admin_usage_billing_path_present"] = true
				failed["attempt_chain_present"] = true
				failed["retry_after_output_zero"] = true
			} else {
				consumeEvidenceRows = append(consumeEvidenceRows, consumeEvidence{RequestID: result.RequestID, Quota: row.Quota})
				if !tokenFieldsNonNegative(other) {
					failed["log_usage_non_negative"] = true
				}
				autoRoute, billingPath := adminAuditFields(other, publicModel)
				failed["admin_auto_route_present"] = !autoRoute
				failed["admin_usage_billing_path_present"] = !billingPath
				attemptsPresent, retrySafe := requestAttemptInvariant(other)
				failed["attempt_chain_present"] = !attemptsPresent
				failed["retry_after_output_zero"] = !retrySafe
			}
		} else {
			for _, name := range []string{
				"log_public_model",
				"log_usage_non_negative",
				"log_quota_non_negative",
				"admin_auto_route_present",
				"admin_usage_billing_path_present",
				"attempt_chain_present",
				"retry_after_output_zero",
			} {
				failed[name] = true
			}
		}

		failure := auditFailure{RequestID: result.RequestID, Checks: make([]string, 0)}
		for _, name := range checkNames {
			count := report.Checks[name]
			if failed[name] {
				count.Failed++
				failure.Checks = append(failure.Checks, name)
			} else {
				count.Passed++
			}
			report.Checks[name] = count
		}
		if len(failure.Checks) == 0 {
			report.PassedRequests++
		} else {
			report.Status = "fail"
			report.FailedRequests++
			report.Failures = append(report.Failures, failure)
		}
	}
	supplierReconciliation, err := summarizeSupplierReconciliation(ctx, db, consumeEvidenceRows)
	if err != nil {
		return auditReport{}, err
	}
	report.SupplierReconciliation = supplierReconciliation
	return report, nil
}

func summarizeSupplierReconciliation(ctx context.Context, db *gorm.DB, evidence []consumeEvidence) (supplierReconciliationSummary, error) {
	summary := supplierReconciliationSummary{Status: "not_applicable", MissingEvidence: []string{}}
	requestIDs := make([]string, 0, len(evidence))
	seenRequestIDs := make(map[string]struct{}, len(evidence))
	for _, row := range evidence {
		if row.Quota >= 0 {
			summary.FinalUserCharges++
		}
		if _, exists := seenRequestIDs[row.RequestID]; exists {
			continue
		}
		seenRequestIDs[row.RequestID] = struct{}{}
		requestIDs = append(requestIDs, row.RequestID)
	}

	if len(requestIDs) == 0 {
		return summary, nil
	}
	var attempts []supplierAttemptEvidence
	if err := db.WithContext(ctx).
		Table("supplier_request_attempts").
		Select("request_id, attempt_index, status, was_dispatched, prompt_tokens, completion_tokens, reasoning_tokens, cache_read_tokens, cache_write_tokens_5m, cache_write_tokens_1h, estimated_cost_micros, reconciled_cost_micros, reconciliation_status, reconciled_at").
		Where("request_id IN ?", requestIDs).
		Order("request_id, attempt_index").
		Find(&attempts).Error; err != nil {
		return supplierReconciliationSummary{}, fmt.Errorf("query supplier attempts by request_id: %w", err)
	}
	for _, attempt := range attempts {
		if !attempt.WasDispatched {
			continue
		}
		summary.PhysicalTransportAttempts++
		if attempt.Status != "succeeded" {
			summary.FailedPhysicalAttempts++
		}
		terminal := attempt.Status == "succeeded" || attempt.Status == "failed"
		tokensNonNegative := attempt.PromptTokens >= 0 && attempt.CompletionTokens >= 0 && attempt.ReasoningTokens >= 0 &&
			attempt.CacheReadTokens >= 0 && attempt.CacheWriteTokens5m >= 0 && attempt.CacheWriteTokens1h >= 0
		hasTokens := attempt.PromptTokens > 0 || attempt.CompletionTokens > 0 || attempt.ReasoningTokens > 0 ||
			attempt.CacheReadTokens > 0 || attempt.CacheWriteTokens5m > 0 || attempt.CacheWriteTokens1h > 0
		if terminal && tokensNonNegative && hasTokens {
			summary.AttemptsWithSupplierUsage++
		}
		costsNonNegative := attempt.EstimatedCostMicros >= 0 && attempt.ReconciledCostMicros >= 0
		hasEstimatedCost := attempt.EstimatedCostMicros > 0
		hasReconciledCost := (attempt.ReconciliationStatus == "matched" || attempt.ReconciliationStatus == "mismatch") && attempt.ReconciledAt > 0
		if costsNonNegative && (hasEstimatedCost || hasReconciledCost) {
			summary.AttemptsWithSupplierCost++
		}
	}

	if summary.PhysicalTransportAttempts == 0 {
		return summary, nil
	}
	summary.Status = "observable"
	if summary.AttemptsWithSupplierUsage < summary.PhysicalTransportAttempts {
		summary.MissingEvidence = append(summary.MissingEvidence, "physical_attempt_supplier_usage_missing")
	}
	if summary.AttemptsWithSupplierCost < summary.PhysicalTransportAttempts {
		summary.MissingEvidence = append(summary.MissingEvidence, "physical_attempt_supplier_cost_missing")
	}
	if summary.FailedPhysicalAttempts > 0 && summary.AttemptsWithSupplierCost < summary.PhysicalTransportAttempts {
		summary.MissingEvidence = append(summary.MissingEvidence, "failed_attempt_supplier_cost_unobservable")
	}
	if len(summary.MissingEvidence) > 0 {
		summary.Status = "inconclusive"
	}
	return summary, nil
}

func requestAttemptInvariant(other map[string]any) (bool, bool) {
	attempts := adminRequestAttempts(other)
	if len(attempts) == 0 {
		return false, false
	}
	for index, value := range attempts {
		attempt, ok := value.(map[string]any)
		if !ok {
			return true, false
		}
		outputStarted, _ := attempt["output_started"].(bool)
		if outputStarted && index != len(attempts)-1 {
			return true, false
		}
	}
	return true, true
}

func adminRequestAttempts(other map[string]any) []any {
	adminInfo, ok := other["admin_info"].(map[string]any)
	if !ok {
		return nil
	}
	attempts, _ := adminInfo["request_attempts"].([]any)
	return attempts
}

func onlyPublicModel(models []string, publicModel string) bool {
	if len(models) == 0 {
		return false
	}
	for _, model := range models {
		if model != publicModel {
			return false
		}
	}
	return true
}

func usageNonNegative(usage map[string]int) bool {
	for _, value := range usage {
		if value < 0 {
			return false
		}
	}
	return true
}

func tokenFieldsNonNegative(value any) bool {
	switch typed := value.(type) {
	case map[string]any:
		for key, child := range typed {
			if strings.HasSuffix(key, "_tokens") {
				number, ok := child.(float64)
				if !ok || number < 0 || math.IsNaN(number) || math.IsInf(number, 0) {
					return false
				}
			}
			if !tokenFieldsNonNegative(child) {
				return false
			}
		}
	case []any:
		for _, child := range typed {
			if !tokenFieldsNonNegative(child) {
				return false
			}
		}
	}
	return true
}

func adminAuditFields(other map[string]any, publicModel string) (bool, bool) {
	adminInfo, ok := other["admin_info"].(map[string]any)
	if !ok {
		return false, false
	}
	autoRoute, ok := adminInfo["auto_route"].(map[string]any)
	autoRouteOK := ok && autoRoute["virtual_model"] == publicModel
	billingPath, ok := adminInfo["usage_billing_path"].(string)
	return autoRouteOK, ok && strings.TrimSpace(billingPath) != ""
}
