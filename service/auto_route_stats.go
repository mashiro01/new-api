package service

import (
	"context"
	"math"
	"sort"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
)

const (
	autoRouteShadowStatsRecordLimit = 10_000
	autoRouteAdviceGroupLimit       = 256
	autoRouteAdviceOtherGroup       = "__other__"
)

type AutoRouteShadowStats struct {
	DataSource       string                                `json:"data_source"`
	StartTimestamp   int64                                 `json:"start_timestamp"`
	EndTimestamp     int64                                 `json:"end_timestamp"`
	ScannedRecords   int                                   `json:"scanned_records"`
	MalformedRecords int                                   `json:"malformed_records"`
	Truncated        bool                                  `json:"truncated"`
	Total            AutoRouteShadowStatsBucket            `json:"total"`
	ByVirtualModel   map[string]AutoRouteShadowStatsBucket `json:"by_virtual_model"`
}

type AutoRouteShadowStatsBucket struct {
	Requests            int                  `json:"requests"`
	StatusCounts        map[string]int       `json:"status_counts"`
	Accepted            int                  `json:"accepted"`
	AcceptanceRate      float64              `json:"acceptance_rate"`
	AgreementKnown      int                  `json:"agreement_known"`
	Agreements          int                  `json:"agreements"`
	AgreementRate       float64              `json:"agreement_rate"`
	ConfidenceSamples   int                  `json:"confidence_samples"`
	AverageConfidence   float64              `json:"average_confidence"`
	LatencySamples      int                  `json:"latency_samples"`
	P50LatencyMS        int64                `json:"p50_latency_ms"`
	P95LatencyMS        int64                `json:"p95_latency_ms"`
	PromptTruncated     int                  `json:"prompt_truncated"`
	GatewaySamples      int                  `json:"gateway_samples"`
	GatewaySuccesses    int                  `json:"gateway_successes"`
	FallbackSuccesses   int                  `json:"fallback_successes"`
	FailuresAfterOutput int                  `json:"failures_after_output"`
	RetryAfterOutput    int                  `json:"retry_after_output"`
	Advice              AutoRouteAdviceStats `json:"advice"`
}

// AutoRouteAdviceStats measures whether semantic-router advice can be applied
// safely. It deliberately exposes no physical candidate or channel identity.
type AutoRouteAdviceStats struct {
	Total          AutoRouteAdviceStatsBucket            `json:"total"`
	ByDecision     map[string]AutoRouteAdviceStatsBucket `json:"by_decision"`
	ByThinkingMode map[string]AutoRouteAdviceStatsBucket `json:"by_thinking_mode"`
	ByEffort       map[string]AutoRouteAdviceStatsBucket `json:"by_effort"`
}

type AutoRouteAdviceStatsBucket struct {
	DecisionSamples       int     `json:"decision_samples"`
	Covered               int     `json:"covered"`
	CoverageRate          float64 `json:"coverage_rate"`
	Executable            int     `json:"executable"`
	ExecutableRate        float64 `json:"executable_rate"`
	Applied               int     `json:"applied"`
	AppliedRate           float64 `json:"applied_rate"`
	GatewaySamples        int     `json:"gateway_samples"`
	GatewaySuccesses      int     `json:"gateway_successes"`
	GatewaySuccessRate    float64 `json:"gateway_success_rate"`
	AppliedGatewaySamples int     `json:"applied_gateway_samples"`
	AppliedSuccesses      int     `json:"applied_successes"`
	AppliedSuccessRate    float64 `json:"applied_success_rate"`
	AppliedRouteKnown     int     `json:"applied_route_known"`
	AppliedRouteMatches   int     `json:"applied_route_matches"`
	AppliedRouteMatchRate float64 `json:"applied_route_match_rate"`
	ActualRouteKnown      int     `json:"actual_route_known"`
	ActualRouteMatches    int     `json:"actual_route_matches"`
	ActualRouteMatchRate  float64 `json:"actual_route_match_rate"`
}

type autoRouteShadowStatsEnvelope struct {
	LogType   int `json:"-"`
	AdminInfo struct {
		AutoRoute *struct {
			VirtualModel   string                      `json:"virtual_model"`
			SemanticShadow *autoRouteShadowStatsRecord `json:"semantic_shadow"`
		} `json:"auto_route"`
	} `json:"admin_info"`
}

type autoRouteShadowStatsRecord struct {
	Status                string  `json:"status"`
	Candidate             string  `json:"candidate"`
	Agrees                *bool   `json:"agrees"`
	Confidence            float64 `json:"confidence"`
	LatencyMS             int64   `json:"latency_ms"`
	PromptTruncated       bool    `json:"prompt_truncated"`
	Decision              string  `json:"decision"`
	AdviceVersion         string  `json:"advice_version"`
	SuggestedThinkingMode string  `json:"suggested_thinking_mode"`
	SuggestedEffort       string  `json:"suggested_effort"`
	AdviceApplied         bool    `json:"advice_applied"`
	AdviceApplyReason     string  `json:"advice_apply_reason"`
}

type autoRouteShadowStatsAccumulator struct {
	bucket        AutoRouteShadowStatsBucket
	confidenceSum float64
	latencies     []int64
	advice        autoRouteAdviceStatsAccumulator
}

type autoRouteAdviceStatsAccumulator struct {
	total          AutoRouteAdviceStatsBucket
	byDecision     map[string]*AutoRouteAdviceStatsBucket
	byThinkingMode map[string]*AutoRouteAdviceStatsBucket
	byEffort       map[string]*AutoRouteAdviceStatsBucket
}

func GetAutoRouteShadowStats(ctx context.Context, startTimestamp int64, endTimestamp int64, modelName string) (AutoRouteShadowStats, error) {
	evaluations, evaluationTruncated, err := model.GetAutoRouteEvaluationStatsMetadata(
		ctx, startTimestamp, endTimestamp, modelName, model.AutoRouteEvaluationQueryLimit,
	)
	if err != nil {
		return AutoRouteShadowStats{}, err
	}
	records, truncated, err := model.GetAutoRouteShadowLogMetadata(
		ctx,
		startTimestamp,
		endTimestamp,
		modelName,
		autoRouteShadowStatsRecordLimit,
	)
	if err != nil {
		return AutoRouteShadowStats{}, err
	}
	stats, mergeTruncated := summarizeAutoRouteStats(evaluations, records, autoRouteShadowStatsRecordLimit)
	stats.DataSource = "evaluation_ledger_with_log_fallback"
	stats.StartTimestamp = startTimestamp
	stats.EndTimestamp = endTimestamp
	stats.Truncated = evaluationTruncated || truncated || mergeTruncated
	return stats, nil
}

type autoRouteStatsSample struct {
	id                     int64
	createdAt              int64
	requestID              string
	virtualModel           string
	logType                int
	evaluation             bool
	malformed              bool
	shadow                 autoRouteShadowStatsRecord
	gatewayOutcome         string
	successfulAttemptIndex *int
	outputStarted          bool
	retryAfterOutput       bool
	shadowAvailable        bool
	actualCandidate        string
}

func summarizeAutoRouteShadowLogs(records []model.AutoRouteShadowLogMetadata) AutoRouteShadowStats {
	stats, _ := summarizeAutoRouteStats(nil, records, len(records))
	// Preserve the legacy helper contract: this count described source rows,
	// including duplicate request logs later collapsed for aggregation.
	stats.ScannedRecords = len(records)
	return stats
}

func summarizeAutoRouteStats(evaluations []model.AutoRouteEvaluationStatsMetadata, records []model.AutoRouteShadowLogMetadata, limit int) (AutoRouteShadowStats, bool) {
	samples := make([]autoRouteStatsSample, 0, len(evaluations)+len(records))
	for _, evaluation := range evaluations {
		var agrees *bool
		if evaluation.RouterStatus == semanticStatusAccepted && evaluation.SuggestedCandidate != "" && evaluation.PlannedCandidate != "" {
			value := evaluation.SuggestedCandidate == evaluation.PlannedCandidate
			agrees = &value
		}
		type attemptOutput struct {
			OutputStarted bool `json:"output_started"`
		}
		attemptOutputs := make([]attemptOutput, 0)
		_ = common.UnmarshalJsonStr(evaluation.Attempts, &attemptOutputs)
		retryAfterOutput := false
		for i := 0; i+1 < len(attemptOutputs); i++ {
			if attemptOutputs[i].OutputStarted {
				retryAfterOutput = true
				break
			}
		}
		samples = append(samples, autoRouteStatsSample{
			id: evaluation.Id, createdAt: evaluation.CreatedAt, requestID: evaluation.RequestId,
			virtualModel: evaluation.VirtualModel, evaluation: true,
			gatewayOutcome: evaluation.GatewayOutcome, successfulAttemptIndex: evaluation.SuccessfulAttemptIndex,
			outputStarted: evaluation.OutputStarted, retryAfterOutput: retryAfterOutput,
			shadowAvailable: evaluation.RouterStatus != "", actualCandidate: evaluation.ActualCandidate,
			shadow: autoRouteShadowStatsRecord{Status: evaluation.RouterStatus, Candidate: evaluation.SuggestedCandidate, Agrees: agrees,
				Confidence: float64(evaluation.RouterConfidenceMicros) / 1_000_000,
				LatencyMS:  evaluation.RouterLatencyMs, PromptTruncated: evaluation.RouterPromptTruncated,
				Decision: evaluation.RouterDecision, AdviceVersion: evaluation.RouterAdviceVersion,
				SuggestedThinkingMode: evaluation.RouterSuggestedThinking, SuggestedEffort: evaluation.RouterSuggestedEffort,
				AdviceApplied: evaluation.RouterAdviceApplied, AdviceApplyReason: evaluation.RouterAdviceApplyReason},
		})
	}
	for _, record := range records {
		var envelope autoRouteShadowStatsEnvelope
		malformed := common.UnmarshalJsonStr(record.Other, &envelope) != nil ||
			envelope.AdminInfo.AutoRoute == nil || envelope.AdminInfo.AutoRoute.SemanticShadow == nil
		sample := autoRouteStatsSample{id: record.Id, createdAt: record.CreatedAt, requestID: record.RequestId, logType: record.Type, malformed: malformed}
		if !malformed {
			sample.virtualModel = envelope.AdminInfo.AutoRoute.VirtualModel
			sample.shadow = *envelope.AdminInfo.AutoRoute.SemanticShadow
			sample.malformed = sample.virtualModel == "" || sample.shadow.Status == ""
			sample.shadowAvailable = !sample.malformed
		}
		samples = append(samples, sample)
	}

	uniqueRequests := make(map[string]autoRouteStatsSample)
	selected := make([]autoRouteStatsSample, 0, len(samples))
	for _, sample := range samples {
		if sample.requestID == "" {
			selected = append(selected, sample)
			continue
		}
		current, exists := uniqueRequests[sample.requestID]
		if !exists || (sample.evaluation && !current.evaluation) ||
			(sample.evaluation == current.evaluation && !sample.evaluation && sample.logType == model.LogTypeConsume && current.logType != model.LogTypeConsume) {
			uniqueRequests[sample.requestID] = sample
		}
	}
	for _, sample := range uniqueRequests {
		selected = append(selected, sample)
	}
	sort.Slice(selected, func(i, j int) bool {
		if selected[i].createdAt != selected[j].createdAt {
			return selected[i].createdAt > selected[j].createdAt
		}
		return selected[i].id > selected[j].id
	})
	truncated := limit >= 0 && len(selected) > limit
	if truncated {
		selected = selected[:limit]
	}

	total := newAutoRouteShadowStatsAccumulator()
	byModel := make(map[string]*autoRouteShadowStatsAccumulator)
	malformed := 0
	for _, sample := range selected {
		if sample.malformed {
			malformed++
			continue
		}
		modelAccumulator := byModel[sample.virtualModel]
		if modelAccumulator == nil {
			modelAccumulator = newAutoRouteShadowStatsAccumulator()
			byModel[sample.virtualModel] = modelAccumulator
		}
		if sample.evaluation {
			accumulateAutoRouteGateway(total, sample)
			accumulateAutoRouteGateway(modelAccumulator, sample)
		}
		if sample.shadowAvailable {
			accumulateAutoRouteShadow(total, &sample.shadow)
			accumulateAutoRouteShadow(modelAccumulator, &sample.shadow)
			accumulateAutoRouteAdvice(&total.advice, sample)
			accumulateAutoRouteAdvice(&modelAccumulator.advice, sample)
		}
	}

	stats := AutoRouteShadowStats{
		ScannedRecords:   len(selected),
		MalformedRecords: malformed,
		Total:            finalizeAutoRouteShadowStats(total),
		ByVirtualModel:   make(map[string]AutoRouteShadowStatsBucket, len(byModel)),
	}
	for virtualModel, accumulator := range byModel {
		stats.ByVirtualModel[virtualModel] = finalizeAutoRouteShadowStats(accumulator)
	}
	return stats, truncated
}

func accumulateAutoRouteGateway(accumulator *autoRouteShadowStatsAccumulator, sample autoRouteStatsSample) {
	accumulator.bucket.GatewaySamples++
	if sample.gatewayOutcome == "succeeded" {
		accumulator.bucket.GatewaySuccesses++
		if sample.successfulAttemptIndex != nil && *sample.successfulAttemptIndex > 0 {
			accumulator.bucket.FallbackSuccesses++
		}
	} else if sample.outputStarted {
		accumulator.bucket.FailuresAfterOutput++
	}
	if sample.retryAfterOutput {
		accumulator.bucket.RetryAfterOutput++
	}
}

func newAutoRouteShadowStatsAccumulator() *autoRouteShadowStatsAccumulator {
	return &autoRouteShadowStatsAccumulator{
		bucket: AutoRouteShadowStatsBucket{StatusCounts: map[string]int{}},
		advice: autoRouteAdviceStatsAccumulator{
			byDecision:     map[string]*AutoRouteAdviceStatsBucket{},
			byThinkingMode: map[string]*AutoRouteAdviceStatsBucket{},
			byEffort:       map[string]*AutoRouteAdviceStatsBucket{},
		},
	}
}

func accumulateAutoRouteAdvice(accumulator *autoRouteAdviceStatsAccumulator, sample autoRouteStatsSample) {
	shadow := sample.shadow
	eligible := shadow.Decision != "" &&
		(shadow.Status == semanticStatusAccepted || shadow.Status == semanticStatusUnknownModel)
	if !eligible {
		return
	}
	covered := shadow.AdviceVersion != ""
	executable := covered && shadow.Status == semanticStatusAccepted && shadow.Candidate != ""
	accumulateAutoRouteAdviceBucket(&accumulator.total, sample, covered, executable)
	accumulateAutoRouteAdviceBucket(adviceGroup(accumulator.byDecision, shadow.Decision), sample, covered, executable)
	if covered && shadow.SuggestedThinkingMode != "" {
		accumulateAutoRouteAdviceBucket(adviceGroup(accumulator.byThinkingMode, shadow.SuggestedThinkingMode), sample, true, executable)
	}
	if covered && shadow.SuggestedEffort != "" {
		accumulateAutoRouteAdviceBucket(adviceGroup(accumulator.byEffort, shadow.SuggestedEffort), sample, true, executable)
	}
}

func accumulateAutoRouteAdviceBucket(bucket *AutoRouteAdviceStatsBucket, sample autoRouteStatsSample, covered, executable bool) {
	bucket.DecisionSamples++
	if covered {
		bucket.Covered++
	}
	if !executable {
		return
	}
	bucket.Executable++
	if sample.shadow.AdviceApplied {
		bucket.Applied++
	}
	if sample.gatewayOutcome == "" {
		return
	}
	bucket.GatewaySamples++
	if sample.shadow.AdviceApplied {
		bucket.AppliedGatewaySamples++
	}
	if sample.gatewayOutcome != "succeeded" {
		return
	}
	bucket.GatewaySuccesses++
	if sample.shadow.AdviceApplied {
		bucket.AppliedSuccesses++
	}
	if sample.actualCandidate == "" {
		return
	}
	bucket.ActualRouteKnown++
	if sample.actualCandidate == sample.shadow.Candidate {
		bucket.ActualRouteMatches++
	}
	if sample.shadow.AdviceApplied {
		bucket.AppliedRouteKnown++
		if sample.actualCandidate == sample.shadow.Candidate {
			bucket.AppliedRouteMatches++
		}
	}
}

func adviceGroup(groups map[string]*AutoRouteAdviceStatsBucket, key string) *AutoRouteAdviceStatsBucket {
	if bucket := groups[key]; bucket != nil {
		return bucket
	}
	if len(groups) >= autoRouteAdviceGroupLimit-1 {
		key = autoRouteAdviceOtherGroup
		if bucket := groups[key]; bucket != nil {
			return bucket
		}
	}
	bucket := &AutoRouteAdviceStatsBucket{}
	groups[key] = bucket
	return bucket
}

func accumulateAutoRouteShadow(accumulator *autoRouteShadowStatsAccumulator, shadow *autoRouteShadowStatsRecord) {
	accumulator.bucket.Requests++
	accumulator.bucket.StatusCounts[shadow.Status]++
	if shadow.Agrees != nil {
		accumulator.bucket.AgreementKnown++
		if *shadow.Agrees {
			accumulator.bucket.Agreements++
		}
	}
	if shadow.Status == semanticStatusAccepted {
		accumulator.bucket.Accepted++
	}
	if shadow.Confidence >= 0 && shadow.Confidence <= 1 &&
		(shadow.Status == semanticStatusAccepted || shadow.Status == semanticStatusLowConfidence || shadow.Status == semanticStatusUnknownModel) {
		accumulator.bucket.ConfidenceSamples++
		accumulator.confidenceSum += shadow.Confidence
	}
	if shadow.LatencyMS >= 0 {
		accumulator.latencies = append(accumulator.latencies, shadow.LatencyMS)
	}
	if shadow.PromptTruncated {
		accumulator.bucket.PromptTruncated++
	}
}

func finalizeAutoRouteShadowStats(accumulator *autoRouteShadowStatsAccumulator) AutoRouteShadowStatsBucket {
	bucket := accumulator.bucket
	bucket.Advice = finalizeAutoRouteAdviceStats(&accumulator.advice)
	if bucket.Requests > 0 {
		bucket.AcceptanceRate = float64(bucket.Accepted) / float64(bucket.Requests)
	}
	if bucket.AgreementKnown > 0 {
		bucket.AgreementRate = float64(bucket.Agreements) / float64(bucket.AgreementKnown)
	}
	if bucket.ConfidenceSamples > 0 {
		bucket.AverageConfidence = accumulator.confidenceSum / float64(bucket.ConfidenceSamples)
	}
	if len(accumulator.latencies) > 0 {
		sort.Slice(accumulator.latencies, func(i, j int) bool {
			return accumulator.latencies[i] < accumulator.latencies[j]
		})
		bucket.LatencySamples = len(accumulator.latencies)
		bucket.P50LatencyMS = percentileLatency(accumulator.latencies, 0.50)
		bucket.P95LatencyMS = percentileLatency(accumulator.latencies, 0.95)
	}
	return bucket
}

func finalizeAutoRouteAdviceStats(accumulator *autoRouteAdviceStatsAccumulator) AutoRouteAdviceStats {
	return AutoRouteAdviceStats{
		Total:          finalizeAutoRouteAdviceBucket(accumulator.total),
		ByDecision:     finalizeAutoRouteAdviceGroups(accumulator.byDecision),
		ByThinkingMode: finalizeAutoRouteAdviceGroups(accumulator.byThinkingMode),
		ByEffort:       finalizeAutoRouteAdviceGroups(accumulator.byEffort),
	}
}

func finalizeAutoRouteAdviceGroups(groups map[string]*AutoRouteAdviceStatsBucket) map[string]AutoRouteAdviceStatsBucket {
	result := make(map[string]AutoRouteAdviceStatsBucket, len(groups))
	for key, bucket := range groups {
		result[key] = finalizeAutoRouteAdviceBucket(*bucket)
	}
	return result
}

func finalizeAutoRouteAdviceBucket(bucket AutoRouteAdviceStatsBucket) AutoRouteAdviceStatsBucket {
	if bucket.DecisionSamples > 0 {
		bucket.CoverageRate = float64(bucket.Covered) / float64(bucket.DecisionSamples)
	}
	if bucket.Covered > 0 {
		bucket.ExecutableRate = float64(bucket.Executable) / float64(bucket.Covered)
	}
	if bucket.Executable > 0 {
		bucket.AppliedRate = float64(bucket.Applied) / float64(bucket.Executable)
	}
	if bucket.GatewaySamples > 0 {
		bucket.GatewaySuccessRate = float64(bucket.GatewaySuccesses) / float64(bucket.GatewaySamples)
	}
	if bucket.AppliedGatewaySamples > 0 {
		bucket.AppliedSuccessRate = float64(bucket.AppliedSuccesses) / float64(bucket.AppliedGatewaySamples)
	}
	if bucket.AppliedRouteKnown > 0 {
		bucket.AppliedRouteMatchRate = float64(bucket.AppliedRouteMatches) / float64(bucket.AppliedRouteKnown)
	}
	if bucket.ActualRouteKnown > 0 {
		bucket.ActualRouteMatchRate = float64(bucket.ActualRouteMatches) / float64(bucket.ActualRouteKnown)
	}
	return bucket
}

func percentileLatency(sortedValues []int64, percentile float64) int64 {
	index := int(math.Ceil(percentile*float64(len(sortedValues)))) - 1
	if index < 0 {
		index = 0
	}
	return sortedValues[index]
}
