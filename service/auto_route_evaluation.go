package service

import (
	"math"
	"regexp"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/observability"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/QuantumNous/new-api/service/routeplan"
	"github.com/gin-gonic/gin"
)

var evaluationExperimentIdPattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._:-]{0,63}$`)

func RecordAutoRouteEvaluation(c *gin.Context, info *relaycommon.RelayInfo, relayErr *types.NewAPIError) error {
	if c == nil || info == nil {
		return nil
	}
	record, ok := common.GetContextKeyType[routeplan.AuditRecord](c, constant.ContextKeyAutoRoutePlan)
	if !ok || record.Plan.VirtualModel == "" {
		return nil
	}
	requirements, err := common.Marshal(record.Requirements)
	if err != nil {
		return err
	}
	type evaluationAttempt struct {
		Index          int                               `json:"index"`
		Candidate      string                            `json:"candidate"`
		ProfileID      int64                             `json:"profile_id,omitempty"`
		ProfileVersion int64                             `json:"profile_version,omitempty"`
		Outcome        relaycommon.RequestAttemptOutcome `json:"outcome"`
		FailureScope   relaycommon.RequestFailureScope   `json:"failure_scope"`
		TransportCalls int                               `json:"transport_calls"`
		OutputStarted  bool                              `json:"output_started"`
	}
	attemptSnapshots := make([]evaluationAttempt, 0, len(info.RequestAttempts))
	for _, attempt := range info.RequestAttempts {
		attemptSnapshots = append(attemptSnapshots, evaluationAttempt{
			Index: attempt.AttemptIndex, Candidate: attempt.CandidateID, ProfileID: attempt.ProfileID,
			ProfileVersion: attempt.ProfileVersion, Outcome: attempt.Outcome, FailureScope: attempt.FailureScope,
			TransportCalls: attempt.TransportCalls, OutputStarted: attempt.OutputStarted,
		})
	}
	attempts, err := common.Marshal(attemptSnapshots)
	if err != nil {
		return err
	}
	durationMS := time.Since(info.StartTime).Milliseconds()
	if durationMS < 0 {
		durationMS = 0
	}
	evaluation := model.AutoRouteEvaluation{
		RequestId: info.RequestId, ExperimentId: evaluationExperimentId(c),
		VirtualModel: record.Plan.VirtualModel, IngressProtocol: string(info.RelayFormat),
		PlannerVersion: record.Plan.Planner, CandidateConfigHash: record.Plan.ConfigHash,
		RouterConfigHash: record.Plan.SemanticConfigHash,
		Requirements:     string(requirements), PlannedCandidate: record.Plan.Selected.CandidateID,
		AttemptCount: len(info.RequestAttempts), Attempts: string(attempts), GatewayOutcome: "failed",
		EvaluationStatus: "inconclusive", DurationMs: durationMS,
	}
	if record.Plan.Semantic != nil && record.Plan.Semantic.CandidateID != "" {
		evaluation.PlannedCandidate = record.Plan.Semantic.CandidateID
	}
	if info.IsStream && !info.StartTime.IsZero() && info.HasSendResponse() {
		firstResponseMS := info.FirstResponseTime.Sub(info.StartTime).Milliseconds()
		if firstResponseMS < 0 {
			firstResponseMS = 0
		}
		evaluation.FirstResponseMs = &firstResponseMS
	}
	if record.Plan.Semantic != nil {
		if err := applySemanticShadowToEvaluation(&evaluation, *record.Plan.Semantic); err != nil {
			return err
		}
	}
	priorOutputStarted := false
	for i := range info.RequestAttempts {
		attempt := &info.RequestAttempts[i]
		evaluation.OutputStarted = evaluation.OutputStarted || attempt.OutputStarted
		evaluation.RetryAfterOutput = evaluation.RetryAfterOutput || priorOutputStarted
		priorOutputStarted = priorOutputStarted || attempt.OutputStarted
		if attempt.Outcome == relaycommon.RequestAttemptOutcomeSuccess {
			evaluation.GatewayOutcome = "succeeded"
			evaluation.ActualCandidate = attempt.CandidateID
			index := attempt.AttemptIndex
			evaluation.SuccessfulAttemptIndex = &index
		} else if attempt.Outcome == relaycommon.RequestAttemptOutcomeCanceled {
			evaluation.GatewayOutcome = "canceled"
		}
	}
	if relayErr != nil {
		evaluation.ErrorCode = string(relayErr.GetErrorCode())
		evaluation.HttpStatus = relayErr.StatusCode
	}
	if err := model.CreateAutoRouteEvaluation(&evaluation); err != nil {
		return err
	}
	var firstResponse *time.Duration
	if evaluation.FirstResponseMs != nil {
		duration := time.Duration(*evaluation.FirstResponseMs) * time.Millisecond
		firstResponse = &duration
	}
	observability.RecordAutoRoute(c.Request.Context(), observability.AutoRouteTrace{
		RequestID: evaluation.RequestId, VirtualModel: evaluation.VirtualModel,
		IngressProtocol: evaluation.IngressProtocol, Planner: evaluation.PlannerVersion,
		CandidateConfigHash: evaluation.CandidateConfigHash, RouterConfigHash: evaluation.RouterConfigHash,
		PlannedCandidate: evaluation.PlannedCandidate, ActualCandidate: evaluation.ActualCandidate,
		RouterCategory: evaluation.RouterCategory, RouterDecision: evaluation.RouterDecision,
		RouterSuggestedEffort:   evaluation.RouterSuggestedEffort,
		RouterSuggestedThinking: evaluation.RouterSuggestedThinking,
		GatewayOutcome:          evaluation.GatewayOutcome, ErrorCode: evaluation.ErrorCode,
		RequirementsJSON: evaluation.Requirements, AttemptsJSON: evaluation.Attempts,
		AttemptCount:     evaluation.AttemptCount,
		RouterConfidence: float64(evaluation.RouterConfidenceMicros) / 1_000_000,
		RouterLatency:    time.Duration(evaluation.RouterLatencyMs) * time.Millisecond,
		Duration:         time.Duration(evaluation.DurationMs) * time.Millisecond,
		FirstResponse:    firstResponse, StartedAt: info.StartTime,
	})
	return nil
}

func evaluationExperimentId(c *gin.Context) string {
	if c == nil {
		return ""
	}
	experimentId := strings.TrimSpace(c.GetHeader(common.EvaluationExperimentIdKey))
	if !evaluationExperimentIdPattern.MatchString(experimentId) {
		return ""
	}
	return experimentId
}

func applySemanticShadowToEvaluation(evaluation *model.AutoRouteEvaluation, semantic routeplan.SemanticShadow) error {
	signals, err := common.Marshal(semantic.Signals)
	if err != nil {
		return err
	}
	matchedRules, err := common.Marshal(semantic.MatchedRules)
	if err != nil {
		return err
	}
	evaluation.RouterStatus = semantic.Status
	evaluation.SuggestedCandidate = semantic.CandidateID
	evaluation.RouterCategory = semantic.Category
	evaluation.RouterDecision = semantic.Decision
	evaluation.RouterComplexity = semantic.Complexity
	evaluation.RouterAdviceVersion = semantic.AdviceVersion
	evaluation.RouterAdviceCategory = semantic.AdviceCategory
	evaluation.RouterSuggestedThinking = semantic.SuggestedThinkingMode
	evaluation.RouterSuggestedEffort = semantic.SuggestedEffort
	evaluation.RouterAdviceApplied = semantic.Applied
	evaluation.RouterAdviceApplyReason = semantic.ApplyReason
	evaluation.RouterReplayId = semantic.ReplayID
	evaluation.RouterSignals = string(signals)
	evaluation.RouterMatchedRules = string(matchedRules)
	evaluation.RouterConfidenceMicros = int64(math.Round(semantic.Confidence * 1_000_000))
	evaluation.RouterLatencyMs = semantic.LatencyMS
	evaluation.RouterPromptTruncated = semantic.PromptTruncated
	return nil
}
