package model

import (
	"context"
	"errors"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"gorm.io/gorm"
)

const requestEvidenceBatchSize = 500

const supplierRuntimeEvidenceMaxRows = 50_000

const (
	SupplierAttemptStatusPrepared   = "prepared"
	SupplierAttemptStatusDispatched = "dispatched"
	SupplierAttemptStatusSucceeded  = "succeeded"
	SupplierAttemptStatusCanceled   = "canceled"
	SupplierAttemptStatusFailed     = "failed"
	SupplierAttemptStatusIneligible = "ineligible"

	SupplierReconciliationPending       = "pending"
	SupplierReconciliationMatched       = "matched"
	SupplierReconciliationMismatch      = "mismatch"
	SupplierReconciliationNotDispatched = "not_dispatched"
)

var (
	ErrSupplierAttemptConflict     = errors.New("supplier request attempt conflict")
	ErrSupplierAttemptInvalidState = errors.New("supplier request attempt invalid state")
)

// SupplierRequestAttempt is the durable supplier-side unit of work. A row is
// created before transport and becomes immutable after its terminal update.
type SupplierRequestAttempt struct {
	Id                   int64  `json:"id"`
	RequestId            string `json:"request_id" gorm:"type:varchar(64);uniqueIndex:idx_supplier_attempt_identity,priority:1;not null"`
	AttemptIndex         int    `json:"attempt_index" gorm:"uniqueIndex:idx_supplier_attempt_identity,priority:2;not null"`
	CandidateId          string `json:"candidate_id" gorm:"type:varchar(128);index;not null"`
	ChannelId            int    `json:"channel_id" gorm:"index:idx_supplier_attempt_runtime,priority:1;not null"`
	PhysicalModel        string `json:"physical_model" gorm:"type:varchar(191);index;not null"`
	ProfileId            int64  `json:"profile_id" gorm:"index;not null"`
	ProviderFamily       string `json:"provider_family" gorm:"type:varchar(32);not null"`
	IngressProtocol      string `json:"ingress_protocol" gorm:"type:varchar(32);not null"`
	TargetProtocol       string `json:"target_protocol" gorm:"type:varchar(32);not null"`
	TargetDialect        string `json:"target_dialect" gorm:"type:varchar(32);not null"`
	ProfileVersion       int64  `json:"profile_version" gorm:"type:bigint;not null"`
	PriceVersion         string `json:"price_version" gorm:"type:varchar(64);not null"`
	Status               string `json:"status" gorm:"type:varchar(24);index;not null"`
	IsStream             bool   `json:"is_stream" gorm:"not null"`
	DispatchedAtMs       int64  `json:"dispatched_at_ms" gorm:"type:bigint;not null"`
	WasDispatched        bool   `json:"was_dispatched" gorm:"not null"`
	ResponseHeadersAtMs  int64  `json:"response_headers_at_ms" gorm:"type:bigint;not null"`
	RetryAfterUntilMs    int64  `json:"retry_after_until_ms" gorm:"type:bigint;not null"`
	FirstByteAtMs        int64  `json:"first_byte_at_ms" gorm:"type:bigint;not null"`
	EndedAtMs            int64  `json:"ended_at_ms" gorm:"type:bigint;index:idx_supplier_attempt_runtime,priority:2;not null"`
	OutputStarted        bool   `json:"output_started" gorm:"not null"`
	UpstreamRequestId    string `json:"upstream_request_id" gorm:"type:varchar(128);index;not null"`
	ErrorCode            string `json:"error_code" gorm:"type:varchar(64);not null"`
	HttpStatus           int    `json:"http_status" gorm:"not null"`
	PromptTokens         int64  `json:"prompt_tokens" gorm:"type:bigint;not null"`
	CompletionTokens     int64  `json:"completion_tokens" gorm:"type:bigint;not null"`
	ReasoningTokens      int64  `json:"reasoning_tokens" gorm:"type:bigint;not null"`
	CacheReadTokens      int64  `json:"cache_read_tokens" gorm:"type:bigint;not null"`
	CacheWriteTokens5m   int64  `json:"cache_write_tokens_5m" gorm:"column:cache_write_tokens_5m;type:bigint;not null"`
	CacheWriteTokens1h   int64  `json:"cache_write_tokens_1h" gorm:"column:cache_write_tokens_1h;type:bigint;not null"`
	EstimatedCostMicros  int64  `json:"estimated_cost_micros" gorm:"type:bigint;not null"`
	ReconciledCostMicros int64  `json:"reconciled_cost_micros" gorm:"type:bigint;not null"`
	Currency             string `json:"currency" gorm:"type:varchar(8);not null"`
	ReconciliationStatus string `json:"reconciliation_status" gorm:"type:varchar(24);index;not null"`
	ReconciledAt         int64  `json:"reconciled_at" gorm:"type:bigint;not null"`
	CreatedAt            int64  `json:"created_at" gorm:"type:bigint;not null"`
	UpdatedAt            int64  `json:"updated_at" gorm:"type:bigint;not null"`
}

// SupplierRequestEvidence is the privacy-safe projection used to correlate
// routing outcomes with supplier usage and invoice reconciliation by request.
type SupplierRequestEvidence struct {
	RequestId            string
	AttemptIndex         int
	Status               string
	WasDispatched        bool
	PromptTokens         int64
	CacheReadTokens      int64
	CacheWriteTokens5m   int64
	CacheWriteTokens1h   int64
	ReconciledCostMicros int64
	Currency             string
	ReconciliationStatus string
	ReconciledAt         int64
}

type SupplierRuntimeTarget struct {
	ChannelId      int
	PhysicalModel  string
	ProfileId      int64
	ProfileVersion int64
	TargetProtocol string
	TargetDialect  string
}

type SupplierRuntimeEvidence struct {
	ChannelId           int
	PhysicalModel       string
	ProfileId           int64
	ProfileVersion      int64
	TargetProtocol      string
	TargetDialect       string
	Status              string
	IsStream            bool
	DispatchedAtMs      int64
	ResponseHeadersAtMs int64
	RetryAfterUntilMs   int64
	FirstByteAtMs       int64
	EndedAtMs           int64
	OutputStarted       bool
	HttpStatus          int
	CompletionTokens    int64
	CacheReadTokens     int64
}

// GetSupplierRuntimeEvidence returns a bounded, newest-first projection for
// exact supplier target identities. Only terminal attempts that crossed the
// transport boundary are eligible for runtime routing evidence.
func GetSupplierRuntimeEvidence(ctx context.Context, targets []SupplierRuntimeTarget, sinceMs int64, limit int) ([]SupplierRuntimeEvidence, bool, error) {
	if ctx == nil {
		return nil, false, errors.New("supplier runtime evidence context is nil")
	}
	if sinceMs <= 0 || limit <= 0 || limit > supplierRuntimeEvidenceMaxRows {
		return nil, false, errors.New("invalid supplier runtime evidence bounds")
	}

	seen := make(map[SupplierRuntimeTarget]struct{}, len(targets))
	clauses := make([]string, 0, len(targets))
	args := make([]interface{}, 0, len(targets)*6)
	for _, target := range targets {
		target.PhysicalModel = strings.TrimSpace(target.PhysicalModel)
		target.TargetProtocol = strings.TrimSpace(target.TargetProtocol)
		target.TargetDialect = strings.TrimSpace(target.TargetDialect)
		if target.ChannelId <= 0 || target.PhysicalModel == "" || target.ProfileId < 0 || target.ProfileVersion < 0 || target.TargetProtocol == "" {
			continue
		}
		if _, exists := seen[target]; exists {
			continue
		}
		seen[target] = struct{}{}
		clauses = append(clauses, "(channel_id = ? AND physical_model = ? AND profile_id = ? AND profile_version = ? AND target_protocol = ? AND target_dialect = ?)")
		args = append(args, target.ChannelId, target.PhysicalModel, target.ProfileId, target.ProfileVersion, target.TargetProtocol, target.TargetDialect)
	}
	if len(clauses) == 0 {
		return []SupplierRuntimeEvidence{}, false, nil
	}

	rows := make([]SupplierRuntimeEvidence, 0, min(limit+1, supplierRuntimeEvidenceMaxRows))
	err := DB.WithContext(ctx).Model(&SupplierRequestAttempt{}).
		Select("channel_id, physical_model, profile_id, profile_version, target_protocol, target_dialect, status, is_stream, dispatched_at_ms, response_headers_at_ms, retry_after_until_ms, first_byte_at_ms, ended_at_ms, output_started, http_status, completion_tokens, cache_read_tokens").
		Where("was_dispatched = ? AND status IN ? AND ended_at_ms >= ?", true,
			[]string{SupplierAttemptStatusSucceeded, SupplierAttemptStatusFailed}, sinceMs).
		Where("("+strings.Join(clauses, " OR ")+")", args...).
		Order("ended_at_ms DESC").Limit(limit + 1).Find(&rows).Error
	if err != nil {
		return nil, false, err
	}
	truncated := len(rows) > limit
	if truncated {
		rows = rows[:limit]
	}
	return rows, truncated, nil
}

func GetSupplierRequestEvidence(ctx context.Context, requestIds []string) ([]SupplierRequestEvidence, error) {
	unique := validUniqueRequestIDs(requestIds)
	rows := make([]SupplierRequestEvidence, 0)
	for start := 0; start < len(unique); start += requestEvidenceBatchSize {
		end := min(start+requestEvidenceBatchSize, len(unique))
		var batch []SupplierRequestEvidence
		if err := DB.WithContext(ctx).Model(&SupplierRequestAttempt{}).
			Select("request_id, attempt_index, status, was_dispatched, prompt_tokens, cache_read_tokens, cache_write_tokens_5m, cache_write_tokens_1h, reconciled_cost_micros, currency, reconciliation_status, reconciled_at").
			Where("request_id IN ?", unique[start:end]).
			Order("request_id ASC, attempt_index ASC").Find(&batch).Error; err != nil {
			return nil, err
		}
		rows = append(rows, batch...)
	}
	return rows, nil
}

func (a *SupplierRequestAttempt) BeforeCreate(*gorm.DB) error {
	now := common.GetTimestamp()
	a.CreatedAt = now
	a.UpdatedAt = now
	return nil
}

func CreateSupplierRequestAttempt(attempt *SupplierRequestAttempt) error {
	if attempt == nil || strings.TrimSpace(attempt.RequestId) == "" || len(attempt.RequestId) > 64 ||
		attempt.AttemptIndex < 0 || attempt.ChannelId <= 0 || strings.TrimSpace(attempt.PhysicalModel) == "" ||
		attempt.DispatchedAtMs != 0 || attempt.WasDispatched {
		return errors.New("invalid supplier request attempt")
	}
	attempt.Status = SupplierAttemptStatusPrepared
	attempt.ReconciliationStatus = SupplierReconciliationPending
	err := DB.Create(attempt).Error
	if err == nil {
		return nil
	}
	var existing SupplierRequestAttempt
	if loadErr := DB.Where("request_id = ? AND attempt_index = ?", attempt.RequestId, attempt.AttemptIndex).First(&existing).Error; loadErr != nil {
		return err
	}
	if supplierAttemptIdentityMatches(existing, *attempt) {
		*attempt = existing
		return nil
	}
	return ErrSupplierAttemptConflict
}

func MarkSupplierRequestAttemptDispatched(requestId string, attemptIndex int, dispatchedAtMs int64) error {
	if strings.TrimSpace(requestId) == "" || attemptIndex < 0 || dispatchedAtMs <= 0 {
		return errors.New("invalid supplier dispatch")
	}
	updated := DB.Model(&SupplierRequestAttempt{}).
		Where("request_id = ? AND attempt_index = ? AND status = ?", requestId, attemptIndex, SupplierAttemptStatusPrepared).
		Updates(map[string]interface{}{
			"status": SupplierAttemptStatusDispatched, "dispatched_at_ms": dispatchedAtMs,
			"was_dispatched": true, "updated_at": common.GetTimestamp(),
		})
	if updated.Error != nil {
		return updated.Error
	}
	if updated.RowsAffected == 1 {
		return nil
	}
	var existing SupplierRequestAttempt
	if err := DB.Where("request_id = ? AND attempt_index = ?", requestId, attemptIndex).First(&existing).Error; err != nil {
		return err
	}
	if existing.Status == SupplierAttemptStatusDispatched {
		return nil
	}
	return ErrSupplierAttemptInvalidState
}

func RecordSupplierRequestAttemptResponse(requestId string, attemptIndex int, responseHeadersAtMs, retryAfterUntilMs int64, upstreamRequestId string) error {
	if strings.TrimSpace(requestId) == "" || attemptIndex < 0 || responseHeadersAtMs <= 0 || retryAfterUntilMs < 0 {
		return errors.New("invalid supplier response metadata")
	}
	result := DB.Model(&SupplierRequestAttempt{}).
		Where("request_id = ? AND attempt_index = ? AND status = ?", requestId, attemptIndex, SupplierAttemptStatusDispatched).
		Updates(map[string]interface{}{
			"response_headers_at_ms": responseHeadersAtMs,
			"retry_after_until_ms":   retryAfterUntilMs,
			"upstream_request_id":    strings.TrimSpace(upstreamRequestId), "updated_at": common.GetTimestamp(),
		})
	if result.Error != nil {
		return result.Error
	}
	if result.RowsAffected == 1 {
		return nil
	}
	var existing SupplierRequestAttempt
	if err := DB.Where("request_id = ? AND attempt_index = ?", requestId, attemptIndex).First(&existing).Error; err != nil {
		return err
	}
	if existing.ResponseHeadersAtMs == responseHeadersAtMs && existing.RetryAfterUntilMs == retryAfterUntilMs &&
		existing.UpstreamRequestId == strings.TrimSpace(upstreamRequestId) {
		return nil
	}
	return ErrSupplierAttemptInvalidState
}

type SupplierAttemptResult struct {
	Status             string
	FirstByteAtMs      int64
	EndedAtMs          int64
	OutputStarted      bool
	UpstreamRequestId  string
	ErrorCode          string
	HttpStatus         int
	ProviderFamily     string
	PromptTokens       int64
	CompletionTokens   int64
	ReasoningTokens    int64
	CacheReadTokens    int64
	CacheWriteTokens5m int64
	CacheWriteTokens1h int64
}

func FinishSupplierRequestAttempt(requestId string, attemptIndex int, result SupplierAttemptResult) error {
	if strings.TrimSpace(requestId) == "" || attemptIndex < 0 || !supplierAttemptTerminalStatus(result.Status) || result.EndedAtMs <= 0 {
		return errors.New("invalid supplier request attempt result")
	}
	updates := map[string]interface{}{
		"status": result.Status, "first_byte_at_ms": result.FirstByteAtMs, "ended_at_ms": result.EndedAtMs,
		"output_started": result.OutputStarted,
		"error_code":     strings.TrimSpace(result.ErrorCode), "http_status": result.HttpStatus,
		"provider_family": strings.TrimSpace(result.ProviderFamily), "prompt_tokens": result.PromptTokens,
		"completion_tokens": result.CompletionTokens, "reasoning_tokens": result.ReasoningTokens,
		"cache_read_tokens": result.CacheReadTokens, "cache_write_tokens_5m": result.CacheWriteTokens5m,
		"cache_write_tokens_1h": result.CacheWriteTokens1h, "updated_at": common.GetTimestamp(),
	}
	var current SupplierRequestAttempt
	if err := DB.Where("request_id = ? AND attempt_index = ?", requestId, attemptIndex).First(&current).Error; err != nil {
		return err
	}
	if !current.WasDispatched {
		updates["reconciliation_status"] = SupplierReconciliationNotDispatched
	}
	if upstreamRequestId := strings.TrimSpace(result.UpstreamRequestId); upstreamRequestId != "" {
		updates["upstream_request_id"] = upstreamRequestId
	}
	updated := DB.Model(&SupplierRequestAttempt{}).
		Where("request_id = ? AND attempt_index = ? AND status IN ?", requestId, attemptIndex,
			[]string{SupplierAttemptStatusPrepared, SupplierAttemptStatusDispatched}).
		Updates(updates)
	if updated.Error != nil {
		return updated.Error
	}
	if updated.RowsAffected == 1 {
		return nil
	}
	var existing SupplierRequestAttempt
	if err := DB.Where("request_id = ? AND attempt_index = ?", requestId, attemptIndex).First(&existing).Error; err != nil {
		return err
	}
	if supplierAttemptResultMatches(existing, result) {
		return nil
	}
	return ErrSupplierAttemptInvalidState
}

func ReconcileSupplierRequestAttempt(requestId string, attemptIndex int, costMicros int64, currency, reconciliationStatus string, reconciledAt int64) error {
	currency = strings.ToUpper(strings.TrimSpace(currency))
	if strings.TrimSpace(requestId) == "" || attemptIndex < 0 || costMicros < 0 || len(currency) != 3 || reconciledAt <= 0 ||
		(reconciliationStatus != SupplierReconciliationMatched && reconciliationStatus != SupplierReconciliationMismatch) {
		return errors.New("invalid supplier reconciliation")
	}
	updated := DB.Model(&SupplierRequestAttempt{}).
		Where("request_id = ? AND attempt_index = ? AND status IN ? AND reconciliation_status = ?", requestId, attemptIndex,
			[]string{SupplierAttemptStatusSucceeded, SupplierAttemptStatusCanceled, SupplierAttemptStatusFailed}, SupplierReconciliationPending).
		Updates(map[string]interface{}{
			"reconciled_cost_micros": costMicros, "currency": currency,
			"reconciliation_status": reconciliationStatus, "reconciled_at": reconciledAt, "updated_at": common.GetTimestamp(),
		})
	if updated.Error != nil {
		return updated.Error
	}
	if updated.RowsAffected == 1 {
		return nil
	}
	var existing SupplierRequestAttempt
	if err := DB.Where("request_id = ? AND attempt_index = ?", requestId, attemptIndex).First(&existing).Error; err != nil {
		return err
	}
	if existing.ReconciliationStatus == reconciliationStatus && existing.ReconciledCostMicros == costMicros &&
		existing.Currency == currency {
		return nil
	}
	return ErrSupplierAttemptInvalidState
}

func supplierAttemptTerminalStatus(status string) bool {
	return status == SupplierAttemptStatusSucceeded || status == SupplierAttemptStatusCanceled ||
		status == SupplierAttemptStatusFailed || status == SupplierAttemptStatusIneligible
}

func supplierAttemptIdentityMatches(left, right SupplierRequestAttempt) bool {
	return left.RequestId == right.RequestId && left.AttemptIndex == right.AttemptIndex &&
		left.ChannelId == right.ChannelId && left.CandidateId == right.CandidateId && left.PhysicalModel == right.PhysicalModel &&
		left.ProfileId == right.ProfileId && left.ProfileVersion == right.ProfileVersion && left.PriceVersion == right.PriceVersion &&
		left.IngressProtocol == right.IngressProtocol && left.TargetProtocol == right.TargetProtocol && left.TargetDialect == right.TargetDialect &&
		left.IsStream == right.IsStream
}

func supplierAttemptResultMatches(existing SupplierRequestAttempt, result SupplierAttemptResult) bool {
	return existing.Status == result.Status && existing.FirstByteAtMs == result.FirstByteAtMs && existing.EndedAtMs == result.EndedAtMs &&
		existing.OutputStarted == result.OutputStarted && existing.ErrorCode == strings.TrimSpace(result.ErrorCode) && existing.HttpStatus == result.HttpStatus &&
		existing.ProviderFamily == strings.TrimSpace(result.ProviderFamily) && existing.PromptTokens == result.PromptTokens &&
		existing.CompletionTokens == result.CompletionTokens && existing.ReasoningTokens == result.ReasoningTokens &&
		existing.CacheReadTokens == result.CacheReadTokens && existing.CacheWriteTokens5m == result.CacheWriteTokens5m &&
		existing.CacheWriteTokens1h == result.CacheWriteTokens1h &&
		(strings.TrimSpace(result.UpstreamRequestId) == "" || existing.UpstreamRequestId == strings.TrimSpace(result.UpstreamRequestId))
}
