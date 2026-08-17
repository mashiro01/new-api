package service

import (
	"fmt"
	"io"
	"math"
	"net/http"
	"strconv"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/service/routeplan"
	"github.com/gin-gonic/gin"
)

const (
	semanticStatusAccepted          = "accepted"
	semanticStatusLowConfidence     = "low_confidence"
	semanticStatusTimeout           = "timeout"
	semanticStatusUnknownModel      = "unknown_model"
	semanticAdviceApplyReasonShadow = "shadow"
	maxAutoSelectionResponseBytes   = 64 << 10
)

type autoSelectionResponse struct {
	Version             string                   `json:"version"`
	SelectedModel       string                   `json:"selected_model"`
	Candidates          []autoSelectionCandidate `json:"candidates"`
	OperationalDecision *autoOperationalDecision `json:"operational_decision"`
}

type autoSelectionCandidate struct {
	Model string  `json:"model"`
	Score float64 `json:"score"`
}

type autoOperationalDecision struct {
	Applied          bool      `json:"applied"`
	Reason           string    `json:"reason"`
	SemanticWinner   string    `json:"semantic_winner"`
	SelectedModel    string    `json:"selected_model"`
	Margin           float64   `json:"margin"`
	Shortlist        []string  `json:"shortlist"`
	ActiveDimensions *[]string `json:"active_dimensions"`
}

// ApplyAutoRouterControlHeaders carries controls across VSR without asking VSR
// to reinterpret them. VSR owns model selection; new-api owns the virtual-model
// request contract and provider-specific control conversion.
func ApplyAutoRouterControlHeaders(c *gin.Context, header http.Header) {
	if c == nil || header == nil {
		return
	}
	// Only the dedicated selection transport may add this marker, after the
	// shared control headers have been normalized.
	header.Del(routeplan.AutoSelectionOnlyHeader)
	record, ok := common.GetContextKeyType[routeplan.AuditRecord](c, constant.ContextKeyAutoRoutePlan)
	if !ok || record.Plan.Planner != "vllm-semantic-router" {
		header.Del(routeplan.AutoControlMarkerHeader)
		header.Del(routeplan.AutoThinkingModeHeader)
		header.Del(routeplan.AutoReasoningEffortHeader)
		header.Del(routeplan.AutoAllowedModelsHeader)
		header.Del(routeplan.AutoPreferredModelHeader)
		header.Del(routeplan.AutoStateScopeHeader)
		return
	}
	allowedModels := make([]string, 0, len(record.Plan.EligibleCandidates))
	for _, candidate := range record.Plan.EligibleCandidates {
		if candidate.CandidateID != "" {
			allowedModels = append(allowedModels, candidate.CandidateID)
		}
	}
	header.Set(routeplan.AutoControlMarkerHeader, routeplan.AutoControlVersion)
	header.Set(routeplan.AutoThinkingModeHeader, record.Requirements.ThinkingMode)
	header.Set(routeplan.AutoReasoningEffortHeader, record.Requirements.ResolvedEffort)
	header.Set(routeplan.AutoAllowedModelsHeader, strings.Join(allowedModels, ","))
	stateScope := fmt.Sprintf("%d:%s",
		common.GetContextKeyInt(c, constant.ContextKeyUserId),
		record.Plan.VirtualModel,
	)
	header.Set(routeplan.AutoStateScopeHeader, common.GenerateHMAC(stateScope))
	if record.Plan.PreferredCandidate != "" {
		header.Set(routeplan.AutoPreferredModelHeader, record.Plan.PreferredCandidate)
	} else {
		header.Del(routeplan.AutoPreferredModelHeader)
	}
}

// ApplyAutoRouterSelection records the model VSR selected and turns the
// deterministic eligibility result into the executable provider chain. A
// successful selection response without a valid model is rejected: an
// unobservable or out-of-policy selection is not a valid Auto response.
func ApplyAutoRouterSelection(c *gin.Context, statusCode int, header http.Header, body io.Reader) error {
	if c == nil {
		return nil
	}
	record, ok := common.GetContextKeyType[routeplan.AuditRecord](c, constant.ContextKeyAutoRoutePlan)
	if !ok || record.Plan.Planner != "vllm-semantic-router" {
		return nil
	}
	if statusCode < http.StatusOK || statusCode >= http.StatusMultipleChoices {
		return fmt.Errorf("%w: selection request returned HTTP %d", ErrAutoRouterUnavailable, statusCode)
	}
	if header.Get("x-vsr-selection-only") != routeplan.AutoControlVersion {
		return fmt.Errorf("%w: response is missing x-vsr-selection-only", ErrAutoRouterUnavailable)
	}
	routingLatencyMS := int64(0)
	if latencyValue := strings.TrimSpace(header.Get("x-vsr-routing-latency-ms")); latencyValue != "" {
		if parsedLatency, parseErr := strconv.ParseInt(latencyValue, 10, 64); parseErr == nil && parsedLatency >= 0 {
			routingLatencyMS = parsedLatency
			record.RouteTotalLatencyMS = &routingLatencyMS
			common.SetContextKey(c, constant.ContextKeyAutoRoutePlan, record)
		}
	}

	selectedModel := strings.TrimSpace(header.Get("x-vsr-selected-model"))
	if selectedModel == "" {
		return fmt.Errorf("%w: response is missing x-vsr-selected-model", ErrAutoRouterUnavailable)
	}
	if body == nil {
		return fmt.Errorf("%w: selection response body is missing", ErrAutoRouterUnavailable)
	}
	bodyBytes, err := io.ReadAll(io.LimitReader(body, maxAutoSelectionResponseBytes+1))
	if err != nil {
		return fmt.Errorf("%w: read selection response: %v", ErrAutoRouterUnavailable, err)
	}
	if len(bodyBytes) > maxAutoSelectionResponseBytes {
		return fmt.Errorf("%w: selection response exceeds %d bytes", ErrAutoRouterUnavailable, maxAutoSelectionResponseBytes)
	}
	var response autoSelectionResponse
	if err := common.Unmarshal(bodyBytes, &response); err != nil {
		return fmt.Errorf("%w: decode selection response: %v", ErrAutoRouterUnavailable, err)
	}
	if response.Version != routeplan.AutoControlVersion {
		return fmt.Errorf("%w: unsupported selection response version %q", ErrAutoRouterUnavailable, response.Version)
	}
	if strings.TrimSpace(response.SelectedModel) != selectedModel {
		return fmt.Errorf("%w: selection header and body disagree", ErrAutoRouterUnavailable)
	}
	if len(response.Candidates) != len(record.Plan.EligibleCandidates) || len(response.Candidates) == 0 {
		return fmt.Errorf("%w: selection ranking is incomplete", ErrAutoRouterUnavailable)
	}

	eligible := make(map[string]routeplan.Target, len(record.Plan.EligibleCandidates))
	for _, candidate := range record.Plan.EligibleCandidates {
		eligible[candidate.CandidateID] = candidate
	}
	rankedTargets := make([]routeplan.Target, 0, len(response.Candidates))
	rankedScores := make([]routeplan.SemanticCandidateScore, 0, len(response.Candidates))
	seen := make(map[string]struct{}, len(response.Candidates))
	for _, candidate := range response.Candidates {
		candidateID := strings.TrimSpace(candidate.Model)
		target, approved := eligible[candidateID]
		if !approved {
			return fmt.Errorf("%w: VSR ranked unapproved model %q", ErrAutoRouterUnavailable, candidateID)
		}
		if _, duplicate := seen[candidateID]; duplicate {
			return fmt.Errorf("%w: VSR ranked model %q more than once", ErrAutoRouterUnavailable, candidateID)
		}
		if math.IsNaN(candidate.Score) || math.IsInf(candidate.Score, 0) {
			return fmt.Errorf("%w: VSR returned a non-finite score for %q", ErrAutoRouterUnavailable, candidateID)
		}
		seen[candidateID] = struct{}{}
		rankedTargets = append(rankedTargets, target)
		rankedScores = append(rankedScores, routeplan.SemanticCandidateScore{CandidateID: candidateID, Score: candidate.Score})
	}
	if rankedTargets[0].CandidateID != selectedModel {
		return fmt.Errorf("%w: selected model is not first in selection ranking", ErrAutoRouterUnavailable)
	}
	operationalDecision, err := validateOperationalDecision(response.OperationalDecision, eligible, selectedModel)
	if err != nil {
		return err
	}
	previousCandidate := record.Plan.Selected.CandidateID
	selected := rankedTargets[0]
	record.Plan.Selected = selected
	record.Plan.Fallbacks = rankedTargets[1:]
	record.Plan.Switched = selected.CandidateID != previousCandidate

	confidence, _ := strconv.ParseFloat(strings.TrimSpace(header.Get("x-vsr-selected-confidence")), 64)
	record.Plan.Semantic = &routeplan.SemanticShadow{
		Status:              "accepted",
		CandidateID:         selected.CandidateID,
		Decision:            strings.TrimSpace(header.Get("x-vsr-selected-decision")),
		Confidence:          confidence,
		LatencyMS:           routingLatencyMS,
		ReplayID:            strings.TrimSpace(header.Get("x-vsr-replay-id")),
		RankedCandidates:    rankedScores,
		OperationalDecision: operationalDecision,
		Applied:             true,
		ApplyReason:         strings.TrimSpace(header.Get("x-vsr-selected-algorithm")),
	}
	common.SetContextKey(c, constant.ContextKeyAutoRoutePlan, record)
	return nil
}

func validateOperationalDecision(
	decision *autoOperationalDecision,
	eligible map[string]routeplan.Target,
	selectedModel string,
) (*routeplan.OperationalDecision, error) {
	if decision == nil {
		return nil, nil
	}
	const maxOperationalCandidates = 64
	if math.IsNaN(decision.Margin) || math.IsInf(decision.Margin, 0) || decision.Margin < 0 || decision.Margin > 1 {
		return nil, fmt.Errorf("%w: invalid operational tie-break margin", ErrAutoRouterUnavailable)
	}
	if len(decision.Shortlist) == 0 || len(decision.Shortlist) > min(len(eligible), maxOperationalCandidates) {
		return nil, fmt.Errorf("%w: invalid operational shortlist", ErrAutoRouterUnavailable)
	}
	semanticWinner := strings.TrimSpace(decision.SemanticWinner)
	decisionSelected := strings.TrimSpace(decision.SelectedModel)
	if _, ok := eligible[semanticWinner]; !ok || decisionSelected != selectedModel {
		return nil, fmt.Errorf("%w: operational decision contains an unknown candidate", ErrAutoRouterUnavailable)
	}
	shortlist := make([]string, 0, len(decision.Shortlist))
	seenCandidates := make(map[string]struct{}, len(decision.Shortlist))
	for _, candidate := range decision.Shortlist {
		candidate = strings.TrimSpace(candidate)
		if _, ok := eligible[candidate]; !ok {
			return nil, fmt.Errorf("%w: operational shortlist contains an unknown candidate", ErrAutoRouterUnavailable)
		}
		if _, duplicate := seenCandidates[candidate]; duplicate {
			return nil, fmt.Errorf("%w: operational shortlist contains a duplicate candidate", ErrAutoRouterUnavailable)
		}
		seenCandidates[candidate] = struct{}{}
		shortlist = append(shortlist, candidate)
	}
	if _, ok := seenCandidates[semanticWinner]; !ok {
		return nil, fmt.Errorf("%w: operational shortlist omits the semantic winner", ErrAutoRouterUnavailable)
	}
	if _, ok := seenCandidates[selectedModel]; !ok {
		return nil, fmt.Errorf("%w: operational shortlist omits the selected model", ErrAutoRouterUnavailable)
	}
	validReasons := map[string]bool{
		"shortlist_too_small": true, "no_complete_dimensions": true,
		"semantic_winner_not_dominated": true,
		"semantic_winner_dominated":     true,
	}
	reason := strings.TrimSpace(decision.Reason)
	if !validReasons[reason] || decision.Applied != (reason == "semantic_winner_dominated") ||
		(decision.Applied && selectedModel == semanticWinner) || (!decision.Applied && selectedModel != semanticWinner) {
		return nil, fmt.Errorf("%w: inconsistent operational decision", ErrAutoRouterUnavailable)
	}
	if decision.ActiveDimensions == nil {
		return nil, fmt.Errorf("%w: operational dimensions are missing", ErrAutoRouterUnavailable)
	}
	activeDimensions := make([]string, 0, len(*decision.ActiveDimensions))
	seenDimensions := make(map[string]struct{}, len(*decision.ActiveDimensions))
	for _, dimension := range *decision.ActiveDimensions {
		dimension = strings.TrimSpace(dimension)
		if dimension != "observed_p95_tpot_micros" && dimension != "supplier_estimated_cost_microusd" {
			return nil, fmt.Errorf("%w: unsupported operational dimension", ErrAutoRouterUnavailable)
		}
		if _, duplicate := seenDimensions[dimension]; duplicate {
			return nil, fmt.Errorf("%w: duplicate operational dimension", ErrAutoRouterUnavailable)
		}
		seenDimensions[dimension] = struct{}{}
		activeDimensions = append(activeDimensions, dimension)
	}
	switch reason {
	case "shortlist_too_small":
		if len(shortlist) != 1 || len(activeDimensions) != 0 {
			return nil, fmt.Errorf("%w: inconsistent operational decision evidence", ErrAutoRouterUnavailable)
		}
	case "no_complete_dimensions":
		if len(shortlist) < 2 || len(activeDimensions) != 0 {
			return nil, fmt.Errorf("%w: inconsistent operational decision evidence", ErrAutoRouterUnavailable)
		}
	case "semantic_winner_not_dominated", "semantic_winner_dominated":
		if len(shortlist) < 2 || len(activeDimensions) == 0 {
			return nil, fmt.Errorf("%w: inconsistent operational decision evidence", ErrAutoRouterUnavailable)
		}
	}
	return &routeplan.OperationalDecision{
		Applied: decision.Applied, Reason: reason, SemanticWinner: semanticWinner,
		SelectedModel: selectedModel, Margin: decision.Margin, Shortlist: shortlist,
		ActiveDimensions: activeDimensions,
	}, nil
}
