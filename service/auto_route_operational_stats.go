package service

import (
	"math"
	"sort"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	relaytypes "github.com/QuantumNous/new-api/relaykit/types"
	"github.com/QuantumNous/new-api/service/routeplan"
)

const (
	autoRouteOperationalEvidenceInconclusive = "inconclusive"
	autoRouteOperationalEvidencePartial      = "partial"
	autoRouteOperationalEvidenceMeasured     = "measured"
)

// AutoRouteOperationalComparison compares requests actually routed by semantic
// advice with same-policy requests that stayed on the deterministic control.
// It contains aggregate outcomes only and never exposes physical candidates.
type AutoRouteOperationalComparison struct {
	Applied        AutoRouteOperationalCohort    `json:"applied"`
	Control        AutoRouteOperationalCohort    `json:"control"`
	CostStatus     string                        `json:"cost_status"`
	CacheHitStatus string                        `json:"cache_hit_status"`
	Segments       []AutoRouteOperationalSegment `json:"segments"`
}

type AutoRouteOperationalSegment struct {
	Dimension string                           `json:"dimension"`
	Value     string                           `json:"value"`
	Applied   AutoRouteOperationalSegmentStats `json:"applied"`
	Control   AutoRouteOperationalSegmentStats `json:"control"`
}

type AutoRouteOperationalSegmentStats struct {
	Samples                int     `json:"samples"`
	GatewaySuccesses       int     `json:"gateway_successes"`
	GatewaySuccessRate     float64 `json:"gateway_success_rate"`
	DurationSamples        int     `json:"duration_samples"`
	P50DurationMS          int64   `json:"p50_duration_ms"`
	P95DurationMS          int64   `json:"p95_duration_ms"`
	TTFTSamples            int     `json:"ttft_samples"`
	P50TTFTMS              int64   `json:"p50_ttft_ms"`
	P95TTFTMS              int64   `json:"p95_ttft_ms"`
	FallbackRequests       int     `json:"fallback_requests"`
	FallbackRate           float64 `json:"fallback_rate"`
	TransportRetryRequests int     `json:"transport_retry_requests"`
	TransportRetryRate     float64 `json:"transport_retry_rate"`
}

type AutoRouteOperationalCohort struct {
	Samples                             int                             `json:"samples"`
	GatewaySuccesses                    int                             `json:"gateway_successes"`
	GatewaySuccessRate                  float64                         `json:"gateway_success_rate"`
	DurationSamples                     int                             `json:"duration_samples"`
	P50DurationMS                       int64                           `json:"p50_duration_ms"`
	P95DurationMS                       int64                           `json:"p95_duration_ms"`
	P99DurationMS                       int64                           `json:"p99_duration_ms"`
	TTFTSamples                         int                             `json:"ttft_samples"`
	P50TTFTMS                           int64                           `json:"p50_ttft_ms"`
	P95TTFTMS                           int64                           `json:"p95_ttft_ms"`
	P99TTFTMS                           int64                           `json:"p99_ttft_ms"`
	FallbackRequests                    int                             `json:"fallback_requests"`
	FallbackRate                        float64                         `json:"fallback_rate"`
	AdditionalAttempts                  int                             `json:"additional_attempts"`
	TransportRetryRequests              int                             `json:"transport_retry_requests"`
	TransportRetryRate                  float64                         `json:"transport_retry_rate"`
	ToolRequestSamples                  int                             `json:"tool_request_samples"`
	ToolRequestGatewaySuccesses         int                             `json:"tool_request_gateway_successes"`
	ToolRequestGatewaySuccessRate       float64                         `json:"tool_request_gateway_success_rate"`
	StructuredRequestSamples            int                             `json:"structured_request_samples"`
	StructuredRequestGatewaySuccesses   int                             `json:"structured_request_gateway_successes"`
	StructuredRequestGatewaySuccessRate float64                         `json:"structured_request_gateway_success_rate"`
	CacheRequestSamples                 int                             `json:"cache_request_samples"`
	MalformedRequirements               int                             `json:"malformed_requirements"`
	MalformedAttempts                   int                             `json:"malformed_attempts"`
	CustomerCharge                      AutoRouteCustomerChargeEvidence `json:"customer_charge"`
	SupplierCost                        AutoRouteSupplierCostEvidence   `json:"supplier_cost"`
	CacheUsage                          AutoRouteCacheUsageEvidence     `json:"cache_usage"`
	ContextEfficiency                   AutoRouteContextEfficiency      `json:"context_efficiency"`
	RouterEfficiency                    AutoRouteRouterEfficiency       `json:"router_efficiency"`
}

type AutoRouteCustomerChargeEvidence struct {
	Status           string `json:"status"`
	SettledRequests  int    `json:"settled_requests"`
	ActualQuota      int64  `json:"actual_quota"`
	AnomalousLedgers int    `json:"anomalous_ledgers"`
}

type AutoRouteSupplierCostEvidence struct {
	Status                  string               `json:"status"`
	DispatchedRequests      int                  `json:"dispatched_requests"`
	FullyReconciledRequests int                  `json:"fully_reconciled_requests"`
	MismatchRequests        int                  `json:"mismatch_requests"`
	AnomalousAttempts       int                  `json:"anomalous_attempts"`
	Totals                  []AutoRouteCostTotal `json:"totals"`
}

type AutoRouteCostTotal struct {
	Currency   string `json:"currency"`
	CostMicros int64  `json:"cost_micros"`
}

type AutoRouteCacheUsageEvidence struct {
	Status                  string  `json:"status"`
	AuthoritativeSamples    int     `json:"authoritative_samples"`
	EstimatedOrLocalSamples int     `json:"estimated_or_local_samples"`
	ReadHitRequests         int     `json:"read_hit_requests"`
	ReadHitRate             float64 `json:"read_hit_rate"`
	ReadTokens              int64   `json:"read_tokens"`
	WriteTokens             int64   `json:"write_tokens"`
	MalformedUsageSnapshots int     `json:"malformed_usage_snapshots"`
	AnomalousUsageSnapshots int     `json:"anomalous_usage_snapshots"`
}

type AutoRouteContextEfficiency struct {
	Status                      string  `json:"status"`
	ContractWindowTokens        int64   `json:"contract_window_tokens"`
	ReservationSamples          int     `json:"reservation_samples"`
	PeakReservedTokens          int64   `json:"peak_reserved_tokens"`
	PeakReservationUtilization  float64 `json:"peak_reservation_utilization"`
	HighReservationRequests     int     `json:"high_reservation_requests"`
	ReservationLimitViolations  int     `json:"reservation_limit_violations"`
	AnomalousReservationSamples int     `json:"anomalous_reservation_samples"`
	AuthoritativeUsageSamples   int     `json:"authoritative_usage_samples"`
	EstimatedOrLocalSamples     int     `json:"estimated_or_local_samples"`
	ActualInputTokens           int64   `json:"actual_input_tokens"`
	ActualOutputTokens          int64   `json:"actual_output_tokens"`
	MeanContextUtilization      float64 `json:"mean_context_utilization"`
	OutputLimitSamples          int     `json:"output_limit_samples"`
	OutputLimitUtilization      float64 `json:"output_limit_utilization"`
	ContextLimitViolations      int     `json:"context_limit_violations"`
	OutputLimitViolations       int     `json:"output_limit_violations"`
	MalformedUsageSnapshots     int     `json:"malformed_usage_snapshots"`
	AnomalousUsageSnapshots     int     `json:"anomalous_usage_snapshots"`
}

type AutoRouteRouterEfficiency struct {
	LatencySamples           int     `json:"latency_samples"`
	P50LatencyMS             int64   `json:"p50_latency_ms"`
	P95LatencyMS             int64   `json:"p95_latency_ms"`
	P99LatencyMS             int64   `json:"p99_latency_ms"`
	CriticalPathSamples      int     `json:"critical_path_samples"`
	P50CriticalPathMS        int64   `json:"p50_critical_path_ms"`
	P95CriticalPathMS        int64   `json:"p95_critical_path_ms"`
	P99CriticalPathMS        int64   `json:"p99_critical_path_ms"`
	CriticalPathShareSamples int     `json:"critical_path_share_samples"`
	MeanCriticalPathShare    float64 `json:"mean_critical_path_share"`
	AnomalousLatencySamples  int     `json:"anomalous_latency_samples"`
}

type autoRouteOperationalAccumulator struct {
	cohort                     AutoRouteOperationalCohort
	durations                  []int64
	ttfts                      []int64
	routerLatencies            []int64
	routerCriticalPath         []int64
	routerCriticalPathShare    float64
	contextActualTokens        int64
	outputLimitOutputTokens    int64
	outputLimitRequestedTokens int64
}

type autoRouteOperationalObservation struct {
	succeeded       bool
	ingressProtocol string
	durationMS      int64
	durationKnown   bool
	ttftMS          int64
	ttftKnown       bool
	fallback        bool
	transportRetry  bool
}

type autoRouteOperationalSegmentAccumulator struct {
	stats     AutoRouteOperationalSegmentStats
	durations []int64
	ttfts     []int64
}

type autoRouteOperationalSegmentPair struct {
	dimension string
	value     string
	applied   autoRouteOperationalSegmentAccumulator
	control   autoRouteOperationalSegmentAccumulator
}

type autoRouteOperationalSegmentValue struct {
	dimension string
	value     string
}

type autoRouteOperationalEvidence struct {
	billing             []model.BillingRequestEvidence
	supplier            []model.SupplierRequestEvidence
	usage               []model.BillingLogUsageEvidence
	contextWindowTokens int64
}

func summarizeAutoRouteOperationalComparison(evaluations []model.AutoRouteEvaluationStatsMetadata) AutoRouteOperationalComparison {
	return summarizeAutoRouteOperationalComparisonWithEvidence(evaluations, autoRouteOperationalEvidence{})
}

func summarizeAutoRouteOperationalComparisonWithEvidence(
	evaluations []model.AutoRouteEvaluationStatsMetadata,
	evidence autoRouteOperationalEvidence,
) AutoRouteOperationalComparison {
	applied := autoRouteOperationalAccumulator{}
	control := autoRouteOperationalAccumulator{}
	segments := make(map[string]*autoRouteOperationalSegmentPair)
	cohortByRequest := make(map[string]*autoRouteOperationalAccumulator, len(evaluations))
	requirementsByRequest := make(map[string]routeplan.Requirements, len(evaluations))
	for _, evaluation := range evaluations {
		executable := evaluation.RouterStatus == semanticStatusAccepted &&
			evaluation.RouterDecision != "" && evaluation.RouterAdviceVersion != "" && evaluation.SuggestedCandidate != ""
		if !executable {
			continue
		}
		var accumulator *autoRouteOperationalAccumulator
		switch {
		case evaluation.RouterAdviceApplied:
			accumulator = &applied
		case evaluation.RouterAdviceApplyReason == "" || evaluation.RouterAdviceApplyReason == semanticAdviceApplyReasonShadow:
			accumulator = &control
		default:
			continue
		}
		requirements, observation, requirementsOK := accumulateAutoRouteOperationalEvaluation(
			accumulator,
			evaluation,
			evidence.contextWindowTokens,
		)
		cohortByRequest[evaluation.RequestId] = accumulator
		if requirementsOK {
			requirementsByRequest[evaluation.RequestId] = requirements
			accumulateAutoRouteOperationalSegments(
				segments,
				requirements,
				observation,
				evaluation.RouterAdviceApplied,
			)
		}
	}
	attachAutoRouteBillingEvidence(cohortByRequest, evidence.billing)
	attachAutoRouteSupplierEvidence(cohortByRequest, evidence.supplier)
	attachAutoRouteUsageEvidence(cohortByRequest, requirementsByRequest, evidence.usage)
	appliedCohort := applied.finalize()
	controlCohort := control.finalize()
	return AutoRouteOperationalComparison{
		Applied: appliedCohort, Control: controlCohort,
		CostStatus:     combinedAutoRouteEvidenceStatus(appliedCohort.SupplierCost.Status, controlCohort.SupplierCost.Status),
		CacheHitStatus: combinedAutoRouteEvidenceStatus(appliedCohort.CacheUsage.Status, controlCohort.CacheUsage.Status),
		Segments:       finalizeAutoRouteOperationalSegments(segments),
	}
}

func accumulateAutoRouteOperationalEvaluation(
	accumulator *autoRouteOperationalAccumulator,
	evaluation model.AutoRouteEvaluationStatsMetadata,
	contextWindowTokens int64,
) (routeplan.Requirements, autoRouteOperationalObservation, bool) {
	cohort := &accumulator.cohort
	observation := autoRouteOperationalObservation{ingressProtocol: evaluation.IngressProtocol}
	cohort.Samples++
	succeeded := evaluation.GatewayOutcome == "succeeded"
	observation.succeeded = succeeded
	if succeeded {
		cohort.GatewaySuccesses++
	}
	if evaluation.DurationMs >= 0 {
		accumulator.durations = append(accumulator.durations, evaluation.DurationMs)
		observation.durationMS = evaluation.DurationMs
		observation.durationKnown = true
	}
	if evaluation.FirstResponseMs != nil && *evaluation.FirstResponseMs >= 0 {
		accumulator.ttfts = append(accumulator.ttfts, *evaluation.FirstResponseMs)
		observation.ttftMS = *evaluation.FirstResponseMs
		observation.ttftKnown = true
	}
	if evaluation.RouterLatencyMs < 0 {
		cohort.RouterEfficiency.AnomalousLatencySamples++
	} else {
		accumulator.routerLatencies = append(accumulator.routerLatencies, evaluation.RouterLatencyMs)
		if evaluation.RouterAdviceApplied {
			accumulator.routerCriticalPath = append(accumulator.routerCriticalPath, evaluation.RouterLatencyMs)
			if evaluation.DurationMs > 0 && evaluation.RouterLatencyMs <= evaluation.DurationMs {
				cohort.RouterEfficiency.CriticalPathShareSamples++
				accumulator.routerCriticalPathShare += float64(evaluation.RouterLatencyMs) / float64(evaluation.DurationMs)
			} else if evaluation.RouterLatencyMs > 0 && evaluation.DurationMs >= 0 {
				cohort.RouterEfficiency.AnomalousLatencySamples++
			}
		}
	}
	if evaluation.SuccessfulAttemptIndex != nil && *evaluation.SuccessfulAttemptIndex > 0 {
		cohort.FallbackRequests++
		observation.fallback = true
	}
	if evaluation.AttemptCount > 1 {
		cohort.AdditionalAttempts += evaluation.AttemptCount - 1
	}
	type attempt struct {
		TransportCalls int `json:"transport_calls"`
	}
	attempts := make([]attempt, 0)
	if common.UnmarshalJsonStr(evaluation.Attempts, &attempts) != nil {
		cohort.MalformedAttempts++
	} else {
		for _, current := range attempts {
			if current.TransportCalls > 1 {
				cohort.TransportRetryRequests++
				observation.transportRetry = true
				break
			}
		}
	}
	var requirements routeplan.Requirements
	if common.UnmarshalJsonStr(evaluation.Requirements, &requirements) != nil {
		cohort.MalformedRequirements++
		return routeplan.Requirements{}, observation, false
	}
	contextEfficiency := &cohort.ContextEfficiency
	contextEfficiency.ContractWindowTokens = contextWindowTokens
	if contextWindowTokens > 0 {
		if requirements.InputTokens < 0 || requirements.MaxOutputTokens < 0 ||
			requirements.InputTokens > math.MaxInt64-requirements.MaxOutputTokens {
			contextEfficiency.AnomalousReservationSamples++
		} else {
			reservedTokens := requirements.InputTokens + requirements.MaxOutputTokens
			contextEfficiency.ReservationSamples++
			contextEfficiency.PeakReservedTokens = max(contextEfficiency.PeakReservedTokens, reservedTokens)
			utilization := float64(reservedTokens) / float64(contextWindowTokens)
			contextEfficiency.PeakReservationUtilization = max(contextEfficiency.PeakReservationUtilization, utilization)
			if utilization >= 0.9 {
				contextEfficiency.HighReservationRequests++
			}
			if reservedTokens > contextWindowTokens {
				contextEfficiency.ReservationLimitViolations++
			}
		}
	}
	if requirements.Tools {
		cohort.ToolRequestSamples++
		if succeeded {
			cohort.ToolRequestGatewaySuccesses++
		}
	}
	if requirements.StructuredOutput {
		cohort.StructuredRequestSamples++
		if succeeded {
			cohort.StructuredRequestGatewaySuccesses++
		}
	}
	if requirements.CacheRead || requirements.CacheWrite5m || requirements.CacheWrite1h {
		cohort.CacheRequestSamples++
	}
	return requirements, observation, true
}

func accumulateAutoRouteOperationalSegments(
	segments map[string]*autoRouteOperationalSegmentPair,
	requirements routeplan.Requirements,
	observation autoRouteOperationalObservation,
	isApplied bool,
) {
	thinking := strings.ToLower(strings.TrimSpace(requirements.ThinkingMode))
	switch thinking {
	case "on", "off", "auto":
	case "":
		if requirements.Reasoning {
			thinking = "on"
		} else {
			thinking = "unspecified"
		}
	default:
		thinking = "other"
	}
	effort := strings.ToLower(strings.TrimSpace(requirements.ResolvedEffort))
	if effort == "" {
		effort = strings.ToLower(strings.TrimSpace(requirements.RequestedEffort))
	}
	switch effort {
	case "none", "minimal", "low", "medium", "high", "xhigh", "max":
	case "":
		effort = "unspecified"
	default:
		effort = "other"
	}
	tools := "not_required"
	if requirements.Tools {
		tools = "required"
	}
	structuredOutput := "not_required"
	if requirements.StructuredOutput {
		structuredOutput = "required"
	}
	cache := "none"
	switch {
	case requirements.CacheWrite5m && requirements.CacheWrite1h:
		cache = "write_5m_1h"
	case requirements.CacheWrite1h:
		cache = "write_1h"
	case requirements.CacheWrite5m:
		cache = "write_5m"
	case requirements.CacheRead:
		cache = "read"
	}
	ingressProtocol := strings.ToLower(strings.TrimSpace(observation.ingressProtocol))
	switch relaytypes.RelayFormat(ingressProtocol) {
	case relaytypes.RelayFormatOpenAI, relaytypes.RelayFormatOpenAIResponses,
		relaytypes.RelayFormatClaude, relaytypes.RelayFormatGemini:
	case "":
		ingressProtocol = "unspecified"
	default:
		ingressProtocol = "other"
	}
	values := [...]autoRouteOperationalSegmentValue{
		{dimension: "thinking", value: thinking},
		{dimension: "effort", value: effort},
		{dimension: "tools", value: tools},
		{dimension: "structured_output", value: structuredOutput},
		{dimension: "cache", value: cache},
		{dimension: "ingress_protocol", value: ingressProtocol},
	}
	for _, current := range values {
		key := current.dimension + ":" + current.value
		pair := segments[key]
		if pair == nil {
			pair = &autoRouteOperationalSegmentPair{dimension: current.dimension, value: current.value}
			segments[key] = pair
		}
		if isApplied {
			pair.applied.accumulate(observation)
		} else {
			pair.control.accumulate(observation)
		}
	}
}

func (accumulator *autoRouteOperationalSegmentAccumulator) accumulate(observation autoRouteOperationalObservation) {
	accumulator.stats.Samples++
	if observation.succeeded {
		accumulator.stats.GatewaySuccesses++
	}
	if observation.durationKnown {
		accumulator.durations = append(accumulator.durations, observation.durationMS)
	}
	if observation.ttftKnown {
		accumulator.ttfts = append(accumulator.ttfts, observation.ttftMS)
	}
	if observation.fallback {
		accumulator.stats.FallbackRequests++
	}
	if observation.transportRetry {
		accumulator.stats.TransportRetryRequests++
	}
}

func finalizeAutoRouteOperationalSegments(segments map[string]*autoRouteOperationalSegmentPair) []AutoRouteOperationalSegment {
	result := make([]AutoRouteOperationalSegment, 0, len(segments))
	for _, pair := range segments {
		result = append(result, AutoRouteOperationalSegment{
			Dimension: pair.dimension,
			Value:     pair.value,
			Applied:   pair.applied.finalize(),
			Control:   pair.control.finalize(),
		})
	}
	sort.Slice(result, func(i, j int) bool {
		if result[i].Dimension == result[j].Dimension {
			return result[i].Value < result[j].Value
		}
		return result[i].Dimension < result[j].Dimension
	})
	return result
}

func (accumulator *autoRouteOperationalSegmentAccumulator) finalize() AutoRouteOperationalSegmentStats {
	stats := accumulator.stats
	if stats.Samples > 0 {
		stats.GatewaySuccessRate = float64(stats.GatewaySuccesses) / float64(stats.Samples)
		stats.FallbackRate = float64(stats.FallbackRequests) / float64(stats.Samples)
		stats.TransportRetryRate = float64(stats.TransportRetryRequests) / float64(stats.Samples)
	}
	if len(accumulator.durations) > 0 {
		sort.Slice(accumulator.durations, func(i, j int) bool {
			return accumulator.durations[i] < accumulator.durations[j]
		})
		stats.DurationSamples = len(accumulator.durations)
		stats.P50DurationMS = percentileLatency(accumulator.durations, 0.50)
		stats.P95DurationMS = percentileLatency(accumulator.durations, 0.95)
	}
	if len(accumulator.ttfts) > 0 {
		sort.Slice(accumulator.ttfts, func(i, j int) bool {
			return accumulator.ttfts[i] < accumulator.ttfts[j]
		})
		stats.TTFTSamples = len(accumulator.ttfts)
		stats.P50TTFTMS = percentileLatency(accumulator.ttfts, 0.50)
		stats.P95TTFTMS = percentileLatency(accumulator.ttfts, 0.95)
	}
	return stats
}

func attachAutoRouteBillingEvidence(
	cohortByRequest map[string]*autoRouteOperationalAccumulator,
	rows []model.BillingRequestEvidence,
) {
	for _, row := range rows {
		accumulator := cohortByRequest[row.RequestId]
		if accumulator == nil || row.Status != model.BillingLedgerStatusSettled {
			continue
		}
		chargeEvidence := &accumulator.cohort.CustomerCharge
		if row.ActualQuota < 0 {
			chargeEvidence.AnomalousLedgers++
			continue
		}
		chargeEvidence.SettledRequests++
		chargeEvidence.ActualQuota = saturatingAutoRouteEvidenceAdd(
			chargeEvidence.ActualQuota,
			row.ActualQuota,
			&chargeEvidence.AnomalousLedgers,
		)
	}
}

func attachAutoRouteSupplierEvidence(
	cohortByRequest map[string]*autoRouteOperationalAccumulator,
	rows []model.SupplierRequestEvidence,
) {
	byRequest := make(map[string][]model.SupplierRequestEvidence)
	for _, row := range rows {
		if cohortByRequest[row.RequestId] != nil {
			byRequest[row.RequestId] = append(byRequest[row.RequestId], row)
		}
	}
	for requestId, attempts := range byRequest {
		accumulator := cohortByRequest[requestId]
		dispatched := false
		fullyReconciled := true
		mismatch := false
		costs := make(map[string]int64)
		for _, attempt := range attempts {
			if !attempt.WasDispatched {
				continue
			}
			dispatched = true
			terminal := (attempt.ReconciliationStatus == model.SupplierReconciliationMatched ||
				attempt.ReconciliationStatus == model.SupplierReconciliationMismatch) &&
				attempt.ReconciledAt > 0 && len(attempt.Currency) == 3
			if !terminal {
				fullyReconciled = false
				continue
			}
			if attempt.ReconciledCostMicros < 0 {
				costEvidence := &accumulator.cohort.SupplierCost
				costEvidence.AnomalousAttempts++
				fullyReconciled = false
				continue
			}
			mismatch = mismatch || attempt.ReconciliationStatus == model.SupplierReconciliationMismatch
			current := costs[attempt.Currency]
			if attempt.ReconciledCostMicros > math.MaxInt64-current {
				accumulator.cohort.SupplierCost.AnomalousAttempts++
				costs[attempt.Currency] = math.MaxInt64
				fullyReconciled = false
				continue
			}
			costs[attempt.Currency] = current + attempt.ReconciledCostMicros
		}
		if !dispatched {
			continue
		}
		costEvidence := &accumulator.cohort.SupplierCost
		costEvidence.DispatchedRequests++
		if !fullyReconciled {
			continue
		}
		costEvidence.FullyReconciledRequests++
		if mismatch {
			costEvidence.MismatchRequests++
		}
		for currency, cost := range costs {
			if addAutoRouteCostTotal(&costEvidence.Totals, currency, cost) {
				costEvidence.AnomalousAttempts++
			}
		}
	}
}

func attachAutoRouteUsageEvidence(
	cohortByRequest map[string]*autoRouteOperationalAccumulator,
	requirementsByRequest map[string]routeplan.Requirements,
	rows []model.BillingLogUsageEvidence,
) {
	for _, row := range rows {
		accumulator := cohortByRequest[row.RequestId]
		requirements, requirementsOK := requirementsByRequest[row.RequestId]
		if accumulator == nil || !requirementsOK {
			continue
		}
		cacheRequested := requirements.CacheRead || requirements.CacheWrite5m || requirements.CacheWrite1h
		var log model.Log
		if common.UnmarshalJsonStr(row.Payload, &log) != nil {
			accumulator.cohort.ContextEfficiency.MalformedUsageSnapshots++
			if cacheRequested {
				accumulator.cohort.CacheUsage.MalformedUsageSnapshots++
			}
			continue
		}
		var other struct {
			CacheTokens           int64  `json:"cache_tokens"`
			CacheWriteTokens      int64  `json:"cache_write_tokens"`
			CacheCreationTokens   int64  `json:"cache_creation_tokens"`
			CacheCreationTokens5m int64  `json:"cache_creation_tokens_5m"`
			CacheCreationTokens1h int64  `json:"cache_creation_tokens_1h"`
			InputTokensTotal      int64  `json:"input_tokens_total"`
			UsageSemantic         string `json:"usage_semantic"`
			AdminInfo             struct {
				UsageBillingPath string `json:"usage_billing_path"`
			} `json:"admin_info"`
		}
		if common.UnmarshalJsonStr(log.Other, &other) != nil {
			accumulator.cohort.ContextEfficiency.MalformedUsageSnapshots++
			if cacheRequested {
				accumulator.cohort.CacheUsage.MalformedUsageSnapshots++
			}
			continue
		}
		path := strings.ToLower(strings.TrimSpace(other.AdminInfo.UsageBillingPath))
		if path == usageBillingPathLocal || strings.HasSuffix(path, "-estimated") || path == "" {
			accumulator.cohort.ContextEfficiency.EstimatedOrLocalSamples++
			if cacheRequested {
				accumulator.cohort.CacheUsage.EstimatedOrLocalSamples++
			}
			continue
		}
		if !isAuthoritativeUsageBillingPath(path) {
			accumulator.cohort.ContextEfficiency.MalformedUsageSnapshots++
			if cacheRequested {
				accumulator.cohort.CacheUsage.MalformedUsageSnapshots++
			}
			continue
		}
		contextEvidence := &accumulator.cohort.ContextEfficiency
		if log.PromptTokens < 0 || log.CompletionTokens < 0 || other.InputTokensTotal < 0 ||
			other.CacheTokens < 0 || other.CacheWriteTokens < 0 || other.CacheCreationTokens < 0 ||
			other.CacheCreationTokens5m < 0 || other.CacheCreationTokens1h < 0 {
			contextEvidence.AnomalousUsageSnapshots++
			if cacheRequested {
				accumulator.cohort.CacheUsage.AnomalousUsageSnapshots++
			}
			continue
		}
		writeTokens := other.CacheCreationTokens
		if other.CacheCreationTokens5m > 0 || other.CacheCreationTokens1h > 0 {
			writeAnomalies := 0
			writeTokens = saturatingAutoRouteEvidenceAdd(
				other.CacheCreationTokens5m,
				other.CacheCreationTokens1h,
				&writeAnomalies,
			)
			contextEvidence.AnomalousUsageSnapshots += writeAnomalies
			if cacheRequested {
				accumulator.cohort.CacheUsage.AnomalousUsageSnapshots += writeAnomalies
			}
		} else if other.CacheWriteTokens > 0 {
			writeTokens = other.CacheWriteTokens
		}
		inputTokens := int64(log.PromptTokens)
		if other.InputTokensTotal > 0 {
			inputTokens = other.InputTokensTotal
		} else if strings.EqualFold(strings.TrimSpace(other.UsageSemantic), "anthropic") {
			inputTokens = saturatingAutoRouteEvidenceAdd(inputTokens, other.CacheTokens, &contextEvidence.AnomalousUsageSnapshots)
			inputTokens = saturatingAutoRouteEvidenceAdd(inputTokens, writeTokens, &contextEvidence.AnomalousUsageSnapshots)
		}
		outputTokens := int64(log.CompletionTokens)
		contextEvidence.AuthoritativeUsageSamples++
		contextEvidence.ActualInputTokens = saturatingAutoRouteEvidenceAdd(
			contextEvidence.ActualInputTokens,
			inputTokens,
			&contextEvidence.AnomalousUsageSnapshots,
		)
		contextEvidence.ActualOutputTokens = saturatingAutoRouteEvidenceAdd(
			contextEvidence.ActualOutputTokens,
			outputTokens,
			&contextEvidence.AnomalousUsageSnapshots,
		)
		actualContextTokens := saturatingAutoRouteEvidenceAdd(inputTokens, outputTokens, &contextEvidence.AnomalousUsageSnapshots)
		accumulator.contextActualTokens = saturatingAutoRouteEvidenceAdd(
			accumulator.contextActualTokens,
			actualContextTokens,
			&contextEvidence.AnomalousUsageSnapshots,
		)
		if contextEvidence.ContractWindowTokens > 0 && actualContextTokens > contextEvidence.ContractWindowTokens {
			contextEvidence.ContextLimitViolations++
		}
		if requirements.MaxOutputTokens > 0 {
			contextEvidence.OutputLimitSamples++
			accumulator.outputLimitOutputTokens = saturatingAutoRouteEvidenceAdd(
				accumulator.outputLimitOutputTokens,
				outputTokens,
				&contextEvidence.AnomalousUsageSnapshots,
			)
			accumulator.outputLimitRequestedTokens = saturatingAutoRouteEvidenceAdd(
				accumulator.outputLimitRequestedTokens,
				requirements.MaxOutputTokens,
				&contextEvidence.AnomalousUsageSnapshots,
			)
			if outputTokens > requirements.MaxOutputTokens {
				contextEvidence.OutputLimitViolations++
			}
		}
		if cacheRequested {
			cacheEvidence := &accumulator.cohort.CacheUsage
			cacheEvidence.AuthoritativeSamples++
			cacheEvidence.ReadTokens = saturatingAutoRouteEvidenceAdd(
				cacheEvidence.ReadTokens,
				other.CacheTokens,
				&cacheEvidence.AnomalousUsageSnapshots,
			)
			if other.CacheTokens > 0 {
				cacheEvidence.ReadHitRequests++
			}
			cacheEvidence.WriteTokens = saturatingAutoRouteEvidenceAdd(
				cacheEvidence.WriteTokens,
				writeTokens,
				&cacheEvidence.AnomalousUsageSnapshots,
			)
		}
	}
}

func isAuthoritativeUsageBillingPath(path string) bool {
	switch path {
	case usageBillingPathUpstream, usageBillingPathOpenAI, usageBillingPathAnthropic, usageBillingPathGemini:
		return true
	default:
		return false
	}
}

func addAutoRouteCostTotal(totals *[]AutoRouteCostTotal, currency string, cost int64) bool {
	for index := range *totals {
		if (*totals)[index].Currency == currency {
			if cost > math.MaxInt64-(*totals)[index].CostMicros {
				(*totals)[index].CostMicros = math.MaxInt64
				return true
			} else {
				(*totals)[index].CostMicros += cost
			}
			return false
		}
	}
	*totals = append(*totals, AutoRouteCostTotal{Currency: currency, CostMicros: cost})
	return false
}

func saturatingAutoRouteEvidenceAdd(left, right int64, anomalies *int) int64 {
	if right > math.MaxInt64-left {
		(*anomalies)++
		return math.MaxInt64
	}
	return left + right
}

func combinedAutoRouteEvidenceStatus(left, right string) string {
	if left == autoRouteOperationalEvidenceMeasured && right == autoRouteOperationalEvidenceMeasured {
		return autoRouteOperationalEvidenceMeasured
	}
	if left != autoRouteOperationalEvidenceInconclusive || right != autoRouteOperationalEvidenceInconclusive {
		return autoRouteOperationalEvidencePartial
	}
	return autoRouteOperationalEvidenceInconclusive
}

func autoRouteEvidenceStatus(known, expected int) string {
	if known <= 0 || expected <= 0 {
		return autoRouteOperationalEvidenceInconclusive
	}
	if known < expected {
		return autoRouteOperationalEvidencePartial
	}
	return autoRouteOperationalEvidenceMeasured
}

func (accumulator *autoRouteOperationalAccumulator) finalize() AutoRouteOperationalCohort {
	cohort := accumulator.cohort
	cohort.CustomerCharge.Status = autoRouteEvidenceStatus(cohort.CustomerCharge.SettledRequests, cohort.Samples)
	cohort.SupplierCost.Status = autoRouteEvidenceStatus(cohort.SupplierCost.FullyReconciledRequests, cohort.Samples)
	cohort.CacheUsage.Status = autoRouteEvidenceStatus(cohort.CacheUsage.AuthoritativeSamples, cohort.CacheRequestSamples)
	if cohort.CustomerCharge.AnomalousLedgers > 0 && cohort.CustomerCharge.Status == autoRouteOperationalEvidenceMeasured {
		cohort.CustomerCharge.Status = autoRouteOperationalEvidencePartial
	}
	cohort.ContextEfficiency.Status = autoRouteOperationalEvidenceInconclusive
	if cohort.ContextEfficiency.ContractWindowTokens > 0 {
		cohort.ContextEfficiency.Status = autoRouteEvidenceStatus(
			cohort.ContextEfficiency.AuthoritativeUsageSamples,
			cohort.Samples,
		)
	}
	if cohort.SupplierCost.AnomalousAttempts > 0 && cohort.SupplierCost.Status == autoRouteOperationalEvidenceMeasured {
		cohort.SupplierCost.Status = autoRouteOperationalEvidencePartial
	}
	if cohort.CacheUsage.AnomalousUsageSnapshots > 0 && cohort.CacheUsage.Status == autoRouteOperationalEvidenceMeasured {
		cohort.CacheUsage.Status = autoRouteOperationalEvidencePartial
	}
	if (cohort.ContextEfficiency.AnomalousUsageSnapshots > 0 ||
		cohort.ContextEfficiency.AnomalousReservationSamples > 0) &&
		cohort.ContextEfficiency.Status == autoRouteOperationalEvidenceMeasured {
		cohort.ContextEfficiency.Status = autoRouteOperationalEvidencePartial
	}
	if cohort.CacheUsage.AuthoritativeSamples > 0 {
		cohort.CacheUsage.ReadHitRate = float64(cohort.CacheUsage.ReadHitRequests) / float64(cohort.CacheUsage.AuthoritativeSamples)
	}
	if cohort.ContextEfficiency.AuthoritativeUsageSamples > 0 && cohort.ContextEfficiency.ContractWindowTokens > 0 {
		cohort.ContextEfficiency.MeanContextUtilization = float64(accumulator.contextActualTokens) /
			float64(cohort.ContextEfficiency.ContractWindowTokens) /
			float64(cohort.ContextEfficiency.AuthoritativeUsageSamples)
	}
	if accumulator.outputLimitRequestedTokens > 0 {
		cohort.ContextEfficiency.OutputLimitUtilization = float64(accumulator.outputLimitOutputTokens) /
			float64(accumulator.outputLimitRequestedTokens)
	}
	if len(accumulator.routerLatencies) > 0 {
		sort.Slice(accumulator.routerLatencies, func(i, j int) bool {
			return accumulator.routerLatencies[i] < accumulator.routerLatencies[j]
		})
		cohort.RouterEfficiency.LatencySamples = len(accumulator.routerLatencies)
		cohort.RouterEfficiency.P50LatencyMS = percentileLatency(accumulator.routerLatencies, 0.50)
		cohort.RouterEfficiency.P95LatencyMS = percentileLatency(accumulator.routerLatencies, 0.95)
		cohort.RouterEfficiency.P99LatencyMS = percentileLatency(accumulator.routerLatencies, 0.99)
	}
	if len(accumulator.routerCriticalPath) > 0 {
		sort.Slice(accumulator.routerCriticalPath, func(i, j int) bool {
			return accumulator.routerCriticalPath[i] < accumulator.routerCriticalPath[j]
		})
		cohort.RouterEfficiency.CriticalPathSamples = len(accumulator.routerCriticalPath)
		cohort.RouterEfficiency.P50CriticalPathMS = percentileLatency(accumulator.routerCriticalPath, 0.50)
		cohort.RouterEfficiency.P95CriticalPathMS = percentileLatency(accumulator.routerCriticalPath, 0.95)
		cohort.RouterEfficiency.P99CriticalPathMS = percentileLatency(accumulator.routerCriticalPath, 0.99)
	}
	if cohort.RouterEfficiency.CriticalPathShareSamples > 0 {
		cohort.RouterEfficiency.MeanCriticalPathShare = accumulator.routerCriticalPathShare /
			float64(cohort.RouterEfficiency.CriticalPathShareSamples)
	}
	sort.Slice(cohort.SupplierCost.Totals, func(i, j int) bool {
		return cohort.SupplierCost.Totals[i].Currency < cohort.SupplierCost.Totals[j].Currency
	})
	if cohort.Samples > 0 {
		cohort.GatewaySuccessRate = float64(cohort.GatewaySuccesses) / float64(cohort.Samples)
		cohort.FallbackRate = float64(cohort.FallbackRequests) / float64(cohort.Samples)
		cohort.TransportRetryRate = float64(cohort.TransportRetryRequests) / float64(cohort.Samples)
	}
	if cohort.ToolRequestSamples > 0 {
		cohort.ToolRequestGatewaySuccessRate = float64(cohort.ToolRequestGatewaySuccesses) / float64(cohort.ToolRequestSamples)
	}
	if cohort.StructuredRequestSamples > 0 {
		cohort.StructuredRequestGatewaySuccessRate = float64(cohort.StructuredRequestGatewaySuccesses) / float64(cohort.StructuredRequestSamples)
	}
	if len(accumulator.durations) > 0 {
		sort.Slice(accumulator.durations, func(i, j int) bool { return accumulator.durations[i] < accumulator.durations[j] })
		cohort.DurationSamples = len(accumulator.durations)
		cohort.P50DurationMS = percentileLatency(accumulator.durations, 0.50)
		cohort.P95DurationMS = percentileLatency(accumulator.durations, 0.95)
		cohort.P99DurationMS = percentileLatency(accumulator.durations, 0.99)
	}
	if len(accumulator.ttfts) > 0 {
		sort.Slice(accumulator.ttfts, func(i, j int) bool { return accumulator.ttfts[i] < accumulator.ttfts[j] })
		cohort.TTFTSamples = len(accumulator.ttfts)
		cohort.P50TTFTMS = percentileLatency(accumulator.ttfts, 0.50)
		cohort.P95TTFTMS = percentileLatency(accumulator.ttfts, 0.95)
		cohort.P99TTFTMS = percentileLatency(accumulator.ttfts, 0.99)
	}
	return cohort
}
