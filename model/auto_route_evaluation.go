package model

import (
	"context"
	"errors"
	"sort"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"gorm.io/gorm"
)

const AutoRouteEvaluationQueryLimit = 10_000

var ErrAutoRouteEvaluationConflict = errors.New("auto route evaluation conflict")

// AutoRouteEvaluation links an immutable routing decision to the route that
// actually ran. Prompts and credentials are deliberately excluded.
type AutoRouteEvaluation struct {
	Id                      int64  `json:"id" gorm:"index:idx_auto_route_evaluation_created,priority:2;index:idx_auto_route_evaluation_model_created,priority:3"`
	RequestId               string `json:"request_id" gorm:"type:varchar(64);uniqueIndex;not null"`
	ExperimentId            string `json:"experiment_id" gorm:"type:varchar(64);index;not null"`
	VirtualModel            string `json:"virtual_model" gorm:"type:varchar(191);index;index:idx_auto_route_evaluation_model_created,priority:1;not null"`
	IngressProtocol         string `json:"ingress_protocol" gorm:"type:varchar(32);not null"`
	PlannerVersion          string `json:"planner_version" gorm:"type:varchar(64);not null"`
	CandidateConfigHash     string `json:"candidate_config_hash" gorm:"type:varchar(64);not null"`
	RouterVersion           string `json:"router_version" gorm:"type:varchar(128);not null"`
	RouterConfigHash        string `json:"router_config_hash" gorm:"type:varchar(64);not null"`
	TaxonomyVersion         string `json:"taxonomy_version" gorm:"type:varchar(64);not null"`
	Requirements            string `json:"requirements" gorm:"type:text;not null"`
	RouterStatus            string `json:"router_status" gorm:"type:varchar(32);not null"`
	SuggestedCandidate      string `json:"suggested_candidate" gorm:"type:varchar(128);not null"`
	RouterCategory          string `json:"router_category" gorm:"type:varchar(128);not null"`
	RouterDecision          string `json:"router_decision" gorm:"type:varchar(128)"`
	RouterComplexity        string `json:"router_complexity" gorm:"type:varchar(128)"`
	RouterAdviceVersion     string `json:"router_advice_version" gorm:"type:varchar(64)"`
	RouterAdviceCategory    string `json:"router_advice_category" gorm:"type:varchar(64)"`
	RouterSuggestedThinking string `json:"router_suggested_thinking" gorm:"type:varchar(16)"`
	RouterSuggestedEffort   string `json:"router_suggested_effort" gorm:"type:varchar(16)"`
	RouterAdviceApplied     bool   `json:"router_advice_applied" gorm:"not null"`
	RouterAdviceApplyReason string `json:"router_advice_apply_reason" gorm:"type:varchar(32)"`
	RouterReplayId          string `json:"router_replay_id" gorm:"type:varchar(128)"`
	RouterSignals           string `json:"router_signals" gorm:"type:text"`
	RouterMatchedRules      string `json:"router_matched_rules" gorm:"type:text"`
	RouterConfidenceMicros  int64  `json:"router_confidence_micros" gorm:"type:bigint;not null"`
	RouterLatencyMs         int64  `json:"router_latency_ms" gorm:"type:bigint;not null"`
	RouterPromptTruncated   bool   `json:"router_prompt_truncated" gorm:"not null"`
	PlannedCandidate        string `json:"planned_candidate" gorm:"type:varchar(128);not null"`
	ActualCandidate         string `json:"actual_candidate" gorm:"type:varchar(128);index;not null"`
	SuccessfulAttemptIndex  *int   `json:"successful_attempt_index"`
	AttemptCount            int    `json:"attempt_count" gorm:"not null"`
	Attempts                string `json:"attempts" gorm:"type:text;not null"`
	GatewayOutcome          string `json:"gateway_outcome" gorm:"type:varchar(24);index;not null"`
	ErrorCode               string `json:"error_code" gorm:"type:varchar(64);not null"`
	HttpStatus              int    `json:"http_status" gorm:"not null"`
	OutputStarted           bool   `json:"output_started" gorm:"not null"`
	RetryAfterOutput        bool   `json:"retry_after_output" gorm:"index;not null"`
	DurationMs              int64  `json:"duration_ms" gorm:"type:bigint;not null"`
	FirstResponseMs         *int64 `json:"first_response_ms,omitempty" gorm:"type:bigint"`
	EvaluationStatus        string `json:"evaluation_status" gorm:"type:varchar(24);index;not null"`
	CreatedAt               int64  `json:"created_at" gorm:"type:bigint;index:idx_auto_route_evaluation_created,priority:1;index:idx_auto_route_evaluation_model_created,priority:2;not null"`
}

type AutoRouteEvaluationStatsMetadata struct {
	Id                      int64
	RequestId               string
	CreatedAt               int64
	VirtualModel            string
	IngressProtocol         string
	RouterStatus            string
	RouterConfigHash        string
	RouterDecision          string
	RouterAdviceVersion     string
	RouterSuggestedThinking string
	RouterSuggestedEffort   string
	RouterAdviceApplied     bool
	RouterAdviceApplyReason string
	SuggestedCandidate      string
	PlannedCandidate        string
	ActualCandidate         string
	RouterConfidenceMicros  int64
	RouterLatencyMs         int64
	RouterPromptTruncated   bool
	SuccessfulAttemptIndex  *int
	AttemptCount            int
	Attempts                string
	GatewayOutcome          string
	ErrorCode               string
	OutputStarted           bool
	RetryAfterOutput        bool
	DurationMs              int64
	FirstResponseMs         *int64
	Requirements            string
}

func (e *AutoRouteEvaluation) BeforeCreate(*gorm.DB) error {
	e.CreatedAt = common.GetTimestamp()
	return nil
}

func CreateAutoRouteEvaluation(evaluation *AutoRouteEvaluation) error {
	if evaluation == nil || strings.TrimSpace(evaluation.RequestId) == "" || len(evaluation.RequestId) > 64 ||
		strings.TrimSpace(evaluation.VirtualModel) == "" || strings.TrimSpace(evaluation.GatewayOutcome) == "" {
		return errors.New("invalid auto route evaluation")
	}
	var existing AutoRouteEvaluation
	if err := DB.Where("request_id = ?", evaluation.RequestId).First(&existing).Error; err == nil {
		if !autoRouteEvaluationMatches(existing, *evaluation) {
			return ErrAutoRouteEvaluationConflict
		}
		*evaluation = existing
		return nil
	} else if !errors.Is(err, gorm.ErrRecordNotFound) {
		return err
	}
	err := DB.Transaction(func(tx *gorm.DB) error {
		if err := tx.Create(evaluation).Error; err != nil {
			return err
		}
		if evaluation.RetryAfterOutput {
			return tripAutoRouteSafetyState(tx, evaluation.VirtualModel, "retry_after_output", evaluation.RequestId)
		}
		return nil
	})
	if err != nil {
		// A concurrent creator may win the unique request_id race. PostgreSQL
		// aborts the failed transaction, so compare against the committed winner
		// only after this transaction has rolled back.
		if loadErr := DB.Where("request_id = ?", evaluation.RequestId).First(&existing).Error; loadErr == nil {
			if !autoRouteEvaluationMatches(existing, *evaluation) {
				return ErrAutoRouteEvaluationConflict
			}
			*evaluation = existing
			return nil
		}
		return err
	}
	if !common.AutoRouteAutoStopEnabled || evaluation.RetryAfterOutput {
		return nil
	}
	return evaluateAutoRouteWindowStopline(evaluation.VirtualModel, evaluation.RequestId)
}

func evaluateAutoRouteWindowStopline(virtualModel, triggerRequestID string) error {
	type sample struct {
		GatewayOutcome string
		DurationMs     int64
	}
	var samples []sample
	start := common.GetTimestamp() - int64(common.AutoRouteAutoStopWindowSeconds)
	if err := DB.Model(&AutoRouteEvaluation{}).
		Select("gateway_outcome, duration_ms").
		Where("virtual_model = ? AND created_at >= ? AND attempt_count > 0", virtualModel, start).
		Order("created_at DESC, id DESC").Limit(AutoRouteEvaluationQueryLimit).Find(&samples).Error; err != nil {
		return err
	}
	if len(samples) < common.AutoRouteAutoStopMinSamples {
		return nil
	}
	failures := 0
	durations := make([]int64, 0, len(samples))
	for _, current := range samples {
		if current.GatewayOutcome != "succeeded" {
			failures++
		}
		durations = append(durations, current.DurationMs)
	}
	failureRateBPS := failures * 10_000 / len(samples)
	if failureRateBPS >= common.AutoRouteAutoStopFailureRateBPS {
		return DB.Transaction(func(tx *gorm.DB) error {
			return tripAutoRouteSafetyState(tx, virtualModel, "failure_rate", triggerRequestID)
		})
	}
	sort.Slice(durations, func(i, j int) bool { return durations[i] < durations[j] })
	p99Index := (99*len(durations)+99)/100 - 1
	if durations[p99Index] >= int64(common.AutoRouteAutoStopP99LatencyMS) {
		return DB.Transaction(func(tx *gorm.DB) error {
			return tripAutoRouteSafetyState(tx, virtualModel, "p99_latency", triggerRequestID)
		})
	}
	return nil
}

// GetAutoRouteEvaluations returns the immutable routing ledger for reporting.
// Fetching one extra row makes truncation explicit without a separate COUNT.
func GetAutoRouteEvaluationStatsMetadata(ctx context.Context, startTimestamp, endTimestamp int64, virtualModel string, limit int) (evaluations []AutoRouteEvaluationStatsMetadata, truncated bool, err error) {
	return getAutoRouteEvaluationStatsMetadata(ctx, startTimestamp, endTimestamp, virtualModel, "", limit)
}

// GetAutoRouteEvaluationStatsMetadataForPolicy applies the policy filter before
// LIMIT so evidence for the active policy cannot be displaced by newer rows
// from a stale or concurrently running policy.
func GetAutoRouteEvaluationStatsMetadataForPolicy(ctx context.Context, startTimestamp, endTimestamp int64, virtualModel, routerConfigHash string, limit int) (evaluations []AutoRouteEvaluationStatsMetadata, truncated bool, err error) {
	return getAutoRouteEvaluationStatsMetadata(ctx, startTimestamp, endTimestamp, virtualModel, strings.TrimSpace(routerConfigHash), limit)
}

func getAutoRouteEvaluationStatsMetadata(ctx context.Context, startTimestamp, endTimestamp int64, virtualModel, routerConfigHash string, limit int) (evaluations []AutoRouteEvaluationStatsMetadata, truncated bool, err error) {
	if limit <= 0 {
		return evaluations, false, nil
	}
	query := DB.WithContext(ctx).Model(&AutoRouteEvaluation{}).
		Select("id, request_id, created_at, virtual_model, ingress_protocol, router_status, router_config_hash, router_decision, router_advice_version, router_suggested_thinking, router_suggested_effort, router_advice_applied, router_advice_apply_reason, suggested_candidate, planned_candidate, actual_candidate, router_confidence_micros, router_latency_ms, router_prompt_truncated, successful_attempt_index, attempt_count, attempts, gateway_outcome, error_code, output_started, retry_after_output, duration_ms, first_response_ms, requirements").
		Where("created_at >= ? AND created_at <= ?", startTimestamp, endTimestamp)
	if virtualModel != "" {
		query = query.Where("virtual_model = ?", virtualModel)
	}
	if routerConfigHash != "" {
		query = query.Where("router_config_hash = ?", routerConfigHash)
	}
	if err := query.Order("created_at DESC, id DESC").Limit(limit + 1).Find(&evaluations).Error; err != nil {
		return nil, false, err
	}
	if len(evaluations) > limit {
		evaluations = evaluations[:limit]
		truncated = true
	}
	return evaluations, truncated, nil
}

func autoRouteEvaluationMatches(left, right AutoRouteEvaluation) bool {
	return left.RequestId == right.RequestId && left.ExperimentId == right.ExperimentId && left.VirtualModel == right.VirtualModel &&
		left.IngressProtocol == right.IngressProtocol && left.PlannerVersion == right.PlannerVersion &&
		left.CandidateConfigHash == right.CandidateConfigHash && left.RouterVersion == right.RouterVersion &&
		left.RouterConfigHash == right.RouterConfigHash && left.TaxonomyVersion == right.TaxonomyVersion &&
		left.Requirements == right.Requirements && left.RouterStatus == right.RouterStatus &&
		left.SuggestedCandidate == right.SuggestedCandidate && left.RouterCategory == right.RouterCategory &&
		left.RouterDecision == right.RouterDecision && left.RouterComplexity == right.RouterComplexity &&
		left.RouterAdviceVersion == right.RouterAdviceVersion && left.RouterAdviceCategory == right.RouterAdviceCategory &&
		left.RouterSuggestedThinking == right.RouterSuggestedThinking && left.RouterSuggestedEffort == right.RouterSuggestedEffort &&
		left.RouterAdviceApplied == right.RouterAdviceApplied && left.RouterAdviceApplyReason == right.RouterAdviceApplyReason &&
		left.RouterReplayId == right.RouterReplayId && left.RouterSignals == right.RouterSignals &&
		left.RouterMatchedRules == right.RouterMatchedRules &&
		left.RouterConfidenceMicros == right.RouterConfidenceMicros && left.RouterLatencyMs == right.RouterLatencyMs &&
		left.RouterPromptTruncated == right.RouterPromptTruncated && left.PlannedCandidate == right.PlannedCandidate &&
		left.ActualCandidate == right.ActualCandidate && nullableIntEqual(left.SuccessfulAttemptIndex, right.SuccessfulAttemptIndex) &&
		left.AttemptCount == right.AttemptCount && left.Attempts == right.Attempts && left.GatewayOutcome == right.GatewayOutcome &&
		left.ErrorCode == right.ErrorCode && left.HttpStatus == right.HttpStatus && left.OutputStarted == right.OutputStarted &&
		left.RetryAfterOutput == right.RetryAfterOutput &&
		left.DurationMs == right.DurationMs && nullableInt64Equal(left.FirstResponseMs, right.FirstResponseMs) &&
		left.EvaluationStatus == right.EvaluationStatus
}

func nullableIntEqual(left, right *int) bool {
	if left == nil || right == nil {
		return left == nil && right == nil
	}
	return *left == *right
}

func nullableInt64Equal(left, right *int64) bool {
	if left == nil || right == nil {
		return left == nil && right == nil
	}
	return *left == *right
}
