package routeplan

import (
	"context"
	"fmt"
	"slices"
	"sort"
)

type DeterministicPlanner struct{}

var _ Planner = (*DeterministicPlanner)(nil)

func NewDeterministicPlanner() *DeterministicPlanner {
	return &DeterministicPlanner{}
}

func ResolveContractDefaults(contract *VirtualModelContract, requirements Requirements) Requirements {
	if contract == nil {
		return requirements
	}
	if requirements.RequestedThinkingMode == "" {
		requirements.RequestedThinkingMode = requirements.ThinkingMode
	}
	if requirements.ResolvedEffort == "" {
		requirements.ResolvedEffort = requirements.RequestedEffort
	}
	if requirements.ThinkingMode == "" {
		if contract != nil && contract.DefaultThinkingMode != "" {
			requirements.ThinkingMode = contract.DefaultThinkingMode
		} else {
			requirements.ThinkingMode = ThinkingEnabled
		}
	}
	if requirements.ThinkingMode == ThinkingDisabled {
		requirements.ResolvedEffort = ""
	} else if requirements.ResolvedEffort == "" {
		if contract != nil && contract.DefaultEffort != "" {
			requirements.ResolvedEffort = contract.DefaultEffort
		} else {
			requirements.ResolvedEffort = EffortHigh
		}
	}
	requirements.Reasoning = requirements.ThinkingMode == ThinkingEnabled
	return requirements
}

func (p *DeterministicPlanner) Plan(ctx context.Context, request Request) (Plan, error) {
	if ctx == nil {
		return Plan{}, fmt.Errorf("%w: context is nil", ErrInvalidRequest)
	}
	if err := ctx.Err(); err != nil {
		return Plan{}, err
	}
	if request.Contract == nil {
		return Plan{VirtualModel: request.Route.Model, Planner: DeterministicPlannerVersion},
			fmt.Errorf("%w: contract is required", ErrContractViolation)
	}
	request.Requirements = ResolveContractDefaults(request.Contract, request.Requirements)
	if err := validateRequest(request); err != nil {
		return Plan{}, err
	}
	if err := validateContract(request.Contract, request.Requirements); err != nil {
		return Plan{VirtualModel: request.Route.Model, Planner: DeterministicPlannerVersion}, err
	}

	plan := Plan{VirtualModel: request.Route.Model, Planner: DeterministicPlannerVersion, Runtime: request.Runtime}
	eligible := make([]Candidate, 0, len(request.Route.Candidates))
	for _, candidate := range request.Route.Candidates {
		if candidate.ObservedEligibilityFailure != "" {
			plan.Observations = append(plan.Observations, Rejection{
				CandidateID: candidate.ID, Reasons: []ReasonCode{candidate.ObservedEligibilityFailure},
			})
		}
		reasons := rejectionReasons(request, candidate)
		if len(reasons) == 0 {
			eligible = append(eligible, candidate)
			continue
		}
		plan.Rejections = append(plan.Rejections, Rejection{CandidateID: candidate.ID, Reasons: reasons})
	}
	if len(eligible) == 0 {
		return plan, ErrNoEligibleCandidate
	}
	if request.Contract != nil && request.Contract.MinimumReadyCandidates > 0 &&
		len(eligible) < request.Contract.MinimumReadyCandidates {
		return plan, ErrNoEligibleCandidate
	}

	sort.SliceStable(eligible, func(i, j int) bool {
		if eligible[i].Rank != eligible[j].Rank {
			return eligible[i].Rank < eligible[j].Rank
		}
		return eligible[i].ID < eligible[j].ID
	})

	selectedIndex, reason := selectCandidate(eligible, request.Runtime, request.AffinityCandidate, request.Route.DefaultCandidate)
	selected := eligible[selectedIndex]
	plan.Selected = target(selected)
	plan.Reason = reason
	plan.Switched = request.AffinityCandidate != "" && request.AffinityCandidate != selected.ID
	fallbacks := make([]Target, 0, len(eligible)-1)
	for index, candidate := range eligible {
		if index != selectedIndex {
			fallbacks = append(fallbacks, target(candidate))
		}
	}
	plan.Fallbacks = OrderFallbacks(plan.Selected, fallbacks)
	return plan, nil
}

// OrderFallbacks keeps same-model provider failover ahead of cross-model
// fallback while preserving the planner's order inside each group.
func OrderFallbacks(selected Target, candidates []Target) []Target {
	ordered := make([]Target, 0, len(candidates))
	for _, candidate := range candidates {
		if candidate.Model == selected.Model {
			ordered = append(ordered, candidate)
		}
	}
	for _, candidate := range candidates {
		if candidate.Model != selected.Model {
			ordered = append(ordered, candidate)
		}
	}
	return ordered
}

func validateContract(contract *VirtualModelContract, requirements Requirements) error {
	if contract == nil {
		return fmt.Errorf("%w: contract is required", ErrContractViolation)
	}
	if len(contract.IngressProtocols) > 0 && !slices.Contains(contract.IngressProtocols, requirements.IngressProtocol) {
		return fmt.Errorf("%w: protocol %q is not supported", ErrContractViolation, requirements.IngressProtocol)
	}
	if requirements.InputTokens > contract.ContextWindowTokens ||
		requirements.MaxOutputTokens > contract.MaxOutputTokens ||
		exceedsContextWindow(requirements, contract.ContextWindowTokens) {
		return fmt.Errorf("%w: token limits exceed the virtual model envelope", ErrContractViolation)
	}
	if requirements.Tools && !contract.Tools {
		return fmt.Errorf("%w: tools are not supported", ErrContractViolation)
	}
	if requirements.RequiredToolChoice && !contract.RequiredToolChoice {
		return fmt.Errorf("%w: required tool choice is not supported", ErrContractViolation)
	}
	if requirements.ParallelTools && !contract.ParallelTools {
		return fmt.Errorf("%w: parallel tools are not supported", ErrContractViolation)
	}
	if requirements.StructuredOutput && !contract.StructuredOutput {
		return fmt.Errorf("%w: structured output is not supported", ErrContractViolation)
	}
	if requirements.Streaming && !contract.Streaming {
		return fmt.Errorf("%w: streaming is not supported", ErrContractViolation)
	}
	if requirements.CacheRead && !contract.CacheRead {
		return fmt.Errorf("%w: prompt cache reads are not supported", ErrContractViolation)
	}
	if requirements.CacheWrite5m && !contract.CacheWrite5m {
		return fmt.Errorf("%w: five-minute prompt cache writes are not supported", ErrContractViolation)
	}
	if requirements.CacheWrite1h && !contract.CacheWrite1h {
		return fmt.Errorf("%w: one-hour prompt cache writes are not supported", ErrContractViolation)
	}
	if requirements.ThinkingMode != "" && len(contract.ThinkingModes) > 0 &&
		!slices.Contains(contract.ThinkingModes, requirements.ThinkingMode) {
		return fmt.Errorf("%w: thinking mode %q is not supported", ErrContractViolation, requirements.ThinkingMode)
	}
	if requirements.ResolvedEffort != "" && len(contract.EffortLevels) > 0 &&
		!slices.Contains(contract.EffortLevels, requirements.ResolvedEffort) {
		return fmt.Errorf("%w: effort %q is not supported", ErrContractViolation, requirements.ResolvedEffort)
	}
	return nil
}

func validateRequest(request Request) error {
	switch request.PrivacyMode {
	case PrivacyModeZeroDataRetention, PrivacyModeManagedSession:
	default:
		return fmt.Errorf("%w: unsupported privacy mode", ErrInvalidRequest)
	}
	if request.Requirements.InputTokens < 0 || request.Requirements.MaxOutputTokens < 0 {
		return fmt.Errorf("%w: token requirements cannot be negative", ErrInvalidRequest)
	}
	if request.Requirements.ThinkingMode != ThinkingEnabled && request.Requirements.ThinkingMode != ThinkingDisabled {
		return fmt.Errorf("%w: unsupported thinking mode %q", ErrInvalidRequest, request.Requirements.ThinkingMode)
	}
	if request.Requirements.ThinkingMode == ThinkingEnabled && !IsVirtualEffort(request.Requirements.ResolvedEffort) {
		return fmt.Errorf("%w: unsupported effort %q", ErrInvalidRequest, request.Requirements.ResolvedEffort)
	}
	if request.Requirements.ThinkingMode == ThinkingDisabled && request.Requirements.ResolvedEffort != "" {
		return fmt.Errorf("%w: effort requires thinking to be enabled", ErrInvalidRequest)
	}
	if request.Route.Model == "" || request.Route.DefaultCandidate == "" || len(request.Route.Candidates) == 0 {
		return fmt.Errorf("%w: model, default candidate, and candidates are required", ErrInvalidRoute)
	}
	seen := make(map[string]struct{}, len(request.Route.Candidates))
	defaultFound := false
	for _, candidate := range request.Route.Candidates {
		if candidate.ID == "" || candidate.Model == "" || candidate.ChannelID <= 0 || candidate.TargetProtocol == "" {
			return fmt.Errorf("%w: candidate identity and target are required", ErrInvalidRoute)
		}
		if candidate.Rank < 0 || candidate.MaxConcurrency < 0 || candidate.Capabilities.ContextWindowTokens <= 0 || candidate.Capabilities.MaxOutputTokens <= 0 ||
			candidate.ProfileID < 0 || candidate.ProfileRevision < 0 || (candidate.ProfileID == 0) != (candidate.ProfileRevision == 0) {
			return fmt.Errorf("%w: candidate rank and token limits are invalid", ErrInvalidRoute)
		}
		if candidate.Capabilities.RequiredToolChoice && !candidate.Capabilities.Tools {
			return fmt.Errorf("%w: candidate cannot support required tool choice without tools", ErrInvalidRoute)
		}
		switch candidate.Compatibility {
		case CompatibilityLossless, CompatibilityAuthorizedLossy, CompatibilityIncompatible:
		default:
			return fmt.Errorf("%w: candidate compatibility is unknown", ErrInvalidRoute)
		}
		if _, exists := seen[candidate.ID]; exists {
			return fmt.Errorf("%w: duplicate candidate %q", ErrInvalidRoute, candidate.ID)
		}
		seen[candidate.ID] = struct{}{}
		defaultFound = defaultFound || candidate.ID == request.Route.DefaultCandidate
	}
	if !defaultFound {
		return fmt.Errorf("%w: default candidate %q is not configured", ErrInvalidRoute, request.Route.DefaultCandidate)
	}
	return nil
}

func rejectionReasons(request Request, candidate Candidate) []ReasonCode {
	reasons := make([]ReasonCode, 0, 4)
	if candidate.EligibilityFailure != "" {
		reasons = append(reasons, candidate.EligibilityFailure)
	}
	if candidate.ProfileID == 0 || candidate.ProfileRevision == 0 {
		reasons = append(reasons, ReasonProfileMissing)
	}
	if !candidate.Available {
		reasons = append(reasons, ReasonUnavailable)
	}
	if candidate.Compatibility == CompatibilityIncompatible {
		reasons = append(reasons, ReasonIncompatibleProtocol)
	}
	if !supportsPrivacy(candidate.Capabilities, request.PrivacyMode) {
		reasons = append(reasons, ReasonPrivacyUnsupported)
	}
	if request.Requirements.MaxOutputTokens > candidate.Capabilities.MaxOutputTokens {
		reasons = append(reasons, ReasonOutputTooLarge)
	}
	if exceedsContextWindow(request.Requirements, candidate.Capabilities.ContextWindowTokens) {
		reasons = append(reasons, ReasonContextTooLarge)
	}
	if request.Requirements.Tools && !candidate.Capabilities.Tools {
		reasons = append(reasons, ReasonToolsUnsupported)
	}
	if request.Requirements.RequiredToolChoice && !candidate.Capabilities.RequiredToolChoice &&
		candidate.EligibilityFailure != ReasonRequiredToolChoiceUnsupported {
		reasons = append(reasons, ReasonRequiredToolChoiceUnsupported)
	}
	if request.Requirements.ParallelTools && !candidate.Capabilities.ParallelTools {
		reasons = append(reasons, ReasonParallelUnsupported)
	}
	if request.Requirements.StructuredOutput && !candidate.Capabilities.StructuredOutput {
		reasons = append(reasons, ReasonStructuredUnsupported)
	}
	if request.Requirements.Reasoning && !candidate.Capabilities.Reasoning {
		reasons = append(reasons, ReasonReasoningUnsupported)
	}
	if !candidateSupportsThinkingMode(candidate, request.Requirements.ThinkingMode) {
		reasons = append(reasons, ReasonThinkingModeUnsupported)
	}
	if request.Requirements.ResolvedEffort != "" && len(candidate.EffortLevels) > 0 &&
		!slices.Contains(candidate.EffortLevels, request.Requirements.ResolvedEffort) {
		reasons = append(reasons, ReasonEffortUnsupported)
	}
	if request.Requirements.Streaming && !candidate.Capabilities.Streaming {
		reasons = append(reasons, ReasonStreamingUnsupported)
	}
	if request.Requirements.CacheRead && !request.Requirements.VirtualCache && !candidate.Capabilities.CacheRead {
		reasons = append(reasons, ReasonCacheReadUnsupported)
	}
	if request.Requirements.CacheWrite5m && !request.Requirements.VirtualCache && !candidate.Capabilities.CacheWrite5m {
		reasons = append(reasons, ReasonCacheWrite5mUnsupported)
	}
	if request.Requirements.CacheWrite1h && !candidate.Capabilities.CacheWrite1h {
		reasons = append(reasons, ReasonCacheWrite1hUnsupported)
	}
	return reasons
}

func candidateSupportsThinkingMode(candidate Candidate, requested string) bool {
	if requested == "" || len(candidate.ThinkingModes) == 0 {
		return true
	}
	return slices.Contains(candidate.ThinkingModes, requested)
}

func supportsPrivacy(capabilities Capabilities, mode PrivacyMode) bool {
	if mode == PrivacyModeZeroDataRetention {
		return capabilities.ZeroDataRetention
	}
	return mode == PrivacyModeManagedSession && capabilities.ManagedSession
}

func exceedsContextWindow(requirements Requirements, limit int64) bool {
	return requirements.InputTokens > limit || requirements.MaxOutputTokens > limit-requirements.InputTokens
}

func selectCandidate(candidates []Candidate, runtimeByCandidate map[string]RuntimeSnapshot, affinity string, fallback string) (int, ReasonCode) {
	for index, candidate := range candidates {
		if affinity != "" && candidate.ID == affinity {
			return index, ReasonAffinityRetained
		}
	}
	defaultIndex := -1
	for index, candidate := range candidates {
		if candidate.ID == fallback {
			defaultIndex = index
			break
		}
	}
	if selectedIndex, reason, ok := selectRuntimeCandidate(candidates, runtimeByCandidate, defaultIndex); ok {
		return selectedIndex, reason
	}
	if defaultIndex >= 0 {
		return defaultIndex, ReasonDefaultCandidate
	}
	return 0, ReasonRankFallback
}

const (
	// Runtime evidence stays neutral until it has enough observations. A route
	// changes only for a five-point reliability win or a 1.5x latency win while
	// preserving reliability, which prevents single-sample route flapping.
	minimumRuntimeSamples          = 20
	minimumRuntimeLongSamples      = 100
	runtimeReliabilityMarginBPS    = 500
	runtimeReliabilityFloorBPS     = 9_500
	runtimeLatencySuccessMarginBPS = 100
)

func selectRuntimeCandidate(candidates []Candidate, runtimeByCandidate map[string]RuntimeSnapshot, defaultIndex int) (int, ReasonCode, bool) {
	if defaultIndex < 0 {
		return 0, "", false
	}
	baseline, exists := runtimeByCandidate[candidates[defaultIndex].ID]
	if !exists || baseline.Samples < minimumRuntimeSamples {
		return 0, "", false
	}
	bestReliability := defaultIndex
	for index := range candidates {
		runtime := runtimeByCandidate[candidates[index].ID]
		if runtime.Samples < minimumRuntimeSamples || runtime.SuccessRateBPS < runtimeReliabilityFloorBPS ||
			runtime.SuccessRateBPS < baseline.SuccessRateBPS+runtimeReliabilityMarginBPS ||
			!runtimeLongWindowAllowsSwitch(baseline, runtime, false) {
			continue
		}
		best := runtimeByCandidate[candidates[bestReliability].ID]
		if bestReliability == defaultIndex || runtime.SuccessRateBPS > best.SuccessRateBPS ||
			(runtime.SuccessRateBPS == best.SuccessRateBPS && runtimeE2EEvidenceAllowsSwitch(runtime) &&
				(!runtimeE2EEvidenceAllowsSwitch(best) || runtime.P95E2EMS < best.P95E2EMS)) {
			bestReliability = index
		}
	}
	if bestReliability != defaultIndex {
		return bestReliability, ReasonRuntimeReliability, true
	}
	if selected := selectCapacityHeadroomCandidate(candidates, runtimeByCandidate, baseline, defaultIndex); selected != defaultIndex {
		return selected, ReasonCapacityHeadroom, true
	}
	useTPOT := runtimeTPOTEvidenceAllowsSwitch(baseline)
	if !useTPOT && !runtimeE2EEvidenceAllowsSwitch(baseline) {
		return 0, "", false
	}
	bestLatency := defaultIndex
	for index := range candidates {
		runtime := runtimeByCandidate[candidates[index].ID]
		if runtime.Samples < minimumRuntimeSamples ||
			runtime.SuccessRateBPS+runtimeLatencySuccessMarginBPS < baseline.SuccessRateBPS ||
			!runtimeLongWindowAllowsSwitch(baseline, runtime, useTPOT) {
			continue
		}
		if useTPOT {
			if !runtimeTPOTEvidenceAllowsSwitch(runtime) ||
				runtime.P95TPOTMicros*3 > baseline.P95TPOTMicros*2 {
				continue
			}
		} else if !runtimeE2EEvidenceAllowsSwitch(runtime) || !runtimeLongE2EAllowsSwitch(baseline, runtime) ||
			runtime.P95E2EMS*3 > baseline.P95E2EMS*2 {
			continue
		}
		best := runtimeByCandidate[candidates[bestLatency].ID]
		if bestLatency == defaultIndex || (useTPOT && runtime.P95TPOTMicros < best.P95TPOTMicros) ||
			(!useTPOT && runtime.P95E2EMS < best.P95E2EMS) {
			bestLatency = index
		}
	}
	if bestLatency != defaultIndex {
		if useTPOT {
			return bestLatency, ReasonRuntimeGeneration, true
		}
		return bestLatency, ReasonRuntimeLatency, true
	}
	return 0, "", false
}

func runtimeTPOTEvidenceAllowsSwitch(runtime RuntimeSnapshot) bool {
	if runtime.TPOTSamples < minimumRuntimeSamples || runtime.P95TPOTMicros <= 0 || runtime.P95TPOTOverflow {
		return false
	}
	if !runtime.DurableEvidence {
		return true
	}
	return !runtime.EvidenceTruncated && runtime.LongTPOTSamples >= minimumRuntimeLongSamples &&
		runtime.LongP95TPOTMicros > 0 && !runtime.LongP95TPOTOverflow
}

func runtimeE2EEvidenceAllowsSwitch(runtime RuntimeSnapshot) bool {
	if runtime.E2ESamples < minimumRuntimeSamples || runtime.P95E2EMS <= 0 || runtime.P95E2EOverflow {
		return false
	}
	if !runtime.DurableEvidence {
		return true
	}
	return !runtime.EvidenceTruncated && runtime.LongE2ESamples >= minimumRuntimeLongSamples &&
		runtime.LongP95E2EMS > 0 && !runtime.LongP95E2EOverflow
}

func runtimeLongE2EAllowsSwitch(baseline, candidate RuntimeSnapshot) bool {
	if !baseline.DurableEvidence && !candidate.DurableEvidence {
		return true
	}
	return candidate.LongP95E2EMS*4 <= baseline.LongP95E2EMS*5
}

func selectCapacityHeadroomCandidate(candidates []Candidate, runtimeByCandidate map[string]RuntimeSnapshot, baseline RuntimeSnapshot, defaultIndex int) int {
	const (
		lowHeadroomBPS         = 2_000
		minimumHeadroomGainBPS = 2_000
	)
	baselineHeadroom := baseline.CapacityHeadroomBPS()
	if baseline.CapacityLimit <= 0 || baselineHeadroom > lowHeadroomBPS {
		return defaultIndex
	}
	bestIndex := defaultIndex
	for index, candidate := range candidates {
		runtime := runtimeByCandidate[candidate.ID]
		headroom := runtime.CapacityHeadroomBPS()
		if runtime.CapacityLimit <= 0 || runtime.CapacityActive >= runtime.CapacityLimit ||
			headroom < baselineHeadroom+minimumHeadroomGainBPS ||
			runtime.Samples < minimumRuntimeSamples || runtime.SuccessRateBPS < runtimeReliabilityFloorBPS ||
			!runtimeLongWindowAllowsSwitch(baseline, runtime, false) {
			continue
		}
		best := runtimeByCandidate[candidates[bestIndex].ID]
		bestHeadroom := best.CapacityHeadroomBPS()
		if bestIndex == defaultIndex || headroom > bestHeadroom ||
			(headroom == bestHeadroom && runtime.SuccessRateBPS > best.SuccessRateBPS) {
			bestIndex = index
		}
	}
	return bestIndex
}

func runtimeLongWindowAllowsSwitch(baseline, candidate RuntimeSnapshot, requireTPOT bool) bool {
	if baseline.EvidenceTruncated || candidate.EvidenceTruncated {
		return false
	}
	if !baseline.DurableEvidence && !candidate.DurableEvidence {
		return true
	}
	if !baseline.DurableEvidence || !candidate.DurableEvidence || baseline.LongSamples < minimumRuntimeLongSamples ||
		candidate.LongSamples < minimumRuntimeLongSamples {
		return false
	}
	if candidate.LongSuccessRateBPS+runtimeLatencySuccessMarginBPS < baseline.LongSuccessRateBPS {
		return false
	}
	if requireTPOT {
		return baseline.LongTPOTSamples >= minimumRuntimeLongSamples && candidate.LongTPOTSamples >= minimumRuntimeLongSamples &&
			baseline.LongP95TPOTMicros > 0 && candidate.LongP95TPOTMicros > 0 &&
			candidate.LongP95TPOTMicros*4 <= baseline.LongP95TPOTMicros*5
	}
	return true
}

func target(candidate Candidate) Target {
	return Target{
		CandidateID:                   candidate.ID,
		ProfileID:                     candidate.ProfileID,
		ProfileRevision:               candidate.ProfileRevision,
		PricingVersion:                candidate.PricingVersion,
		SupplierEstimatedCostMicrousd: candidate.SupplierEstimatedCostMicrousd,
		Model:                         candidate.Model,
		ChannelID:                     candidate.ChannelID,
		TargetProtocol:                candidate.TargetProtocol,
		TargetDialect:                 candidate.TargetDialect,
		Compatibility:                 candidate.Compatibility,
		SemanticCategories:            candidate.SemanticCategories,
		ThinkingModes:                 append([]string(nil), candidate.ThinkingModes...),
		EffortLevels:                  candidate.EffortLevels,
		SupportsReasoning:             candidate.Capabilities.Reasoning,
		SupportsCacheRead:             candidate.Capabilities.CacheRead,
		SupportsCacheWrite5m:          candidate.Capabilities.CacheWrite5m,
		SupportsCacheWrite1h:          candidate.Capabilities.CacheWrite1h,
		MaxConcurrency:                candidate.MaxConcurrency,
	}
}
