package service

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/pkg/billingexpr"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/service/routeplan"
)

var (
	ErrInvalidAutoChannel     = errors.New("invalid auto channel")
	ErrAutoRouteDisabled      = errors.New("auto route is disabled by the operator kill switch")
	ErrAutoRouteRolloutDenied = errors.New("auto route is not enabled for this token cohort")
	ErrAutoRouteSafetyTripped = errors.New("auto route automatic stopline is tripped")
	ErrAutoRouterUnavailable  = errors.New("auto router unavailable")
)

type AutoRouteSubject struct {
	Group               string
	TokenID             int
	AffinityCandidate   string
	BillingRequestInput *billingexpr.RequestInput
}

func PlanAutoChannel(
	ctx context.Context,
	autoChannel *model.Channel,
	publicModel string,
	requestPath string,
	request dto.Request,
	semanticText string,
	requirements routeplan.Requirements,
) (routeplan.Plan, error) {
	return PlanAutoChannelForSubject(ctx, autoChannel, publicModel, requestPath, request, semanticText, requirements, nil)
}

func ResolveAutoRouteRequirements(autoChannel *model.Channel, requirements routeplan.Requirements) routeplan.Requirements {
	if autoChannel == nil {
		return requirements
	}
	config := autoChannel.GetOtherSettings().Auto
	if config == nil || config.Contract == nil {
		return requirements
	}
	return routeplan.ResolveContractDefaults(autoVirtualModelContract(config.Contract), requirements)
}

func PlanAutoChannelForSubject(
	ctx context.Context,
	autoChannel *model.Channel,
	publicModel string,
	requestPath string,
	request dto.Request,
	semanticText string,
	requirements routeplan.Requirements,
	subject *AutoRouteSubject,
) (routeplan.Plan, error) {
	if ctx == nil {
		return routeplan.Plan{VirtualModel: publicModel}, fmt.Errorf("%w: context is nil", ErrInvalidAutoChannel)
	}
	if common.AutoRouteKillSwitch {
		return routeplan.Plan{VirtualModel: publicModel}, ErrAutoRouteDisabled
	}
	if common.AutoRouteAutoStopEnabled {
		state, err := model.GetAutoRouteSafetyState(ctx, publicModel)
		if err != nil {
			return routeplan.Plan{VirtualModel: publicModel}, fmt.Errorf("load auto route safety state: %w", err)
		}
		if state != nil && state.Status == model.AutoRouteSafetyTripped {
			return routeplan.Plan{VirtualModel: publicModel}, ErrAutoRouteSafetyTripped
		}
	}
	if autoChannel != nil {
		config := autoChannel.GetOtherSettings().Auto
		if config != nil && subject != nil {
			if err := config.Validate(); err != nil {
				return routeplan.Plan{VirtualModel: publicModel}, fmt.Errorf("%w: %v", ErrInvalidAutoChannel, err)
			}
			if !config.Rollout.Allows(subject.Group, subject.TokenID) {
				return routeplan.Plan{VirtualModel: publicModel}, ErrAutoRouteRolloutDenied
			}
		}
	}
	return planAutoChannel(
		ctx,
		autoChannel,
		publicModel,
		requestPath,
		request,
		semanticText,
		requirements,
		subject,
	)
}

func planAutoChannel(
	ctx context.Context,
	autoChannel *model.Channel,
	publicModel string,
	requestPath string,
	request dto.Request,
	semanticText string,
	requirements routeplan.Requirements,
	subject *AutoRouteSubject,
) (routeplan.Plan, error) {
	if ctx == nil {
		return routeplan.Plan{}, fmt.Errorf("%w: context is nil", ErrInvalidAutoChannel)
	}
	if autoChannel == nil || autoChannel.Type != constant.ChannelTypeAuto {
		return routeplan.Plan{}, fmt.Errorf("%w: selected channel is not auto", ErrInvalidAutoChannel)
	}
	config := autoChannel.GetOtherSettings().Auto
	if err := config.Validate(); err != nil {
		return routeplan.Plan{}, fmt.Errorf("%w: %v", ErrInvalidAutoChannel, err)
	}
	configJSON, err := common.Marshal(config)
	if err != nil {
		return routeplan.Plan{}, fmt.Errorf("encode auto route config: %w", err)
	}
	configDigest := sha256.Sum256(configJSON)
	configHash := hex.EncodeToString(configDigest[:])
	semanticConfigHash := configHash
	healthStates := map[int]model.AutoCandidateHealthState{}
	if common.AutoCandidateHealthEnabled {
		channelIDs := make([]int, 0, len(config.Candidates))
		for _, candidate := range config.Candidates {
			channelIDs = append(channelIDs, candidate.ChannelID)
		}
		healthStates, err = model.GetAutoCandidateHealthStatesByChannelIDs(ctx, channelIDs)
		if err != nil {
			return routeplan.Plan{}, fmt.Errorf("load auto candidate health: %w", err)
		}
	}

	route := routeplan.Route{
		Model:            publicModel,
		DefaultCandidate: config.DefaultCandidate,
		Candidates:       make([]routeplan.Candidate, 0, len(config.Candidates)),
	}
	profileCandidateIndexes := make([]int, 0, len(config.Candidates))
	profileSpecs := make([]AutoCandidateProfileSpec, 0, len(config.Candidates))
	capacitySpecs := make([]AutoCandidateContextCapacitySpec, 0, len(config.Candidates))
	capabilitiesByModel := make(map[string]*model.ResolvedModelCapabilities, len(config.Candidates))
	var contract *routeplan.VirtualModelContract
	if configured := config.Contract; configured != nil {
		contract = autoVirtualModelContract(configured)
	}
	requirements = routeplan.ResolveContractDefaults(contract, requirements)
	for _, configured := range config.Candidates {
		resolvedCapabilities, exists := capabilitiesByModel[configured.Model]
		if !exists {
			resolvedCapabilities, err = model.ResolveModelCapabilities(configured.Model)
			if err != nil {
				return routeplan.Plan{}, fmt.Errorf("resolve capabilities for model %q: %w", configured.Model, err)
			}
			if resolvedCapabilities == nil {
				return routeplan.Plan{}, fmt.Errorf("%w: model %q has no capability metadata", ErrInvalidAutoChannel, configured.Model)
			}
			capabilitiesByModel[configured.Model] = resolvedCapabilities
		}
		modelCapabilities := &resolvedCapabilities.Capabilities
		available := false
		physical, err := model.CacheGetChannel(configured.ChannelID)
		if err == nil && physical != nil && physical.Id != autoChannel.Id &&
			physical.Type != constant.ChannelTypeAuto && physical.Status == common.ChannelStatusEnabled &&
			slices.Contains(physical.GetModels(), configured.Model) {
			available = true
			if physical.Type == constant.ChannelTypeAdvancedCustom {
				advanced := physical.GetOtherSettings().AdvancedCustom
				available = advanced != nil && advanced.SupportsPathForModel(requestPath, configured.Model)
			}
		}
		candidate := routeplan.Candidate{
			ID:                 configured.ID,
			Model:              configured.Model,
			ChannelID:          configured.ChannelID,
			TargetProtocol:     configured.TargetProtocol,
			TargetDialect:      configured.TargetDialect,
			ThinkingModes:      append([]string(nil), modelCapabilities.ThinkingModes...),
			EffortLevels:       append([]string(nil), modelCapabilities.EffortLevels...),
			SemanticCategories: configured.SemanticCategories,
			Rank:               configured.Rank,
			MaxConcurrency:     configured.MaxConcurrency,
			Available:          available,
			AllowLossy:         configured.AllowLossy,
			Compatibility:      routeplan.CompatibilityUnknown,
			Capabilities: routeplan.Capabilities{
				ContextWindowTokens: modelCapabilities.ContextWindowTokens,
				MaxOutputTokens:     modelCapabilities.MaxOutputTokens,
				Tools:               modelCapabilities.Tools,
				RequiredToolChoice:  modelCapabilities.RequiredToolChoice,
				ParallelTools:       modelCapabilities.ParallelTools,
				StructuredOutput:    modelCapabilities.StructuredOutput,
				Reasoning:           modelCapabilities.Reasoning,
				Streaming:           modelCapabilities.Streaming,
				CacheRead:           modelCapabilities.CacheRead,
				CacheWrite5m:        modelCapabilities.CacheWrite5m,
				CacheWrite1h:        modelCapabilities.CacheWrite1h,
				ZeroDataRetention:   configured.ZeroDataRetention,
				ManagedSession:      configured.ManagedSession,
			},
		}
		if !slices.Contains(modelCapabilities.Protocols, configured.TargetProtocol) {
			candidate.EligibilityFailure = routeplan.ReasonIncompatibleProtocol
		}
		if candidate.EligibilityFailure == "" && requirements.RequiredToolChoice && !modelCapabilities.RequiredToolChoice {
			candidate.EligibilityFailure = routeplan.ReasonRequiredToolChoiceUnsupported
		}
		if health, exists := healthStates[configured.ChannelID]; exists {
			now := common.GetTimestamp()
			if candidate.EligibilityFailure == "" && ((health.State == model.AutoCandidateHealthOpen && now < health.OpenUntil) ||
				(health.State == model.AutoCandidateHealthHalfOpen && now < health.ProbeLeaseUntil)) {
				candidate.EligibilityFailure = routeplan.ReasonCircuitOpen
			}
		}
		route.Candidates = append(route.Candidates, candidate)
		if available && candidate.EligibilityFailure == "" {
			profileSpec, profileErr := ResolveAutoCandidateProfileSpec(
				physical, configured, requirements, resolvedCapabilities, AutoCandidateProfileProbeSuiteRevision,
			)
			if profileErr != nil {
				return routeplan.Plan{}, fmt.Errorf("resolve auto candidate %q profile: %w", configured.ID, profileErr)
			}
			capacitySpec, capacitySpecErr := ResolveAutoCandidateContextCapacitySpec(
				profileSpec, modelCapabilities.ContextWindowTokens, AutoCandidateContextCapacityProbeRevision,
			)
			if capacitySpecErr != nil {
				return routeplan.Plan{}, fmt.Errorf("resolve auto candidate %q context capacity: %w", configured.ID, capacitySpecErr)
			}
			profileCandidateIndexes = append(profileCandidateIndexes, len(route.Candidates)-1)
			profileSpecs = append(profileSpecs, profileSpec)
			capacitySpecs = append(capacitySpecs, capacitySpec)
		}
	}
	if len(profileSpecs) > 0 {
		certificationNow := common.GetTimestamp()
		profileResolutions, resolveErr := ResolveAutoCandidateProfileCertifications(ctx, profileSpecs, certificationNow)
		if resolveErr != nil {
			return routeplan.Plan{}, fmt.Errorf("resolve auto candidate profile certifications: %w", resolveErr)
		}
		capacityResolutions, resolveErr := ResolveAutoCandidateContextCapacities(ctx, capacitySpecs, certificationNow)
		if resolveErr != nil {
			return routeplan.Plan{}, fmt.Errorf("resolve auto candidate context capacities: %w", resolveErr)
		}
		for resolutionIndex, candidateIndex := range profileCandidateIndexes {
			candidate := &route.Candidates[candidateIndex]
			profileResolution := profileResolutions[resolutionIndex]
			if profileResolution.Reason != "" {
				candidate.EligibilityFailure = profileResolution.Reason
				continue
			}
			capacityResolution := capacityResolutions[resolutionIndex]
			if capacityResolution.Reason != "" {
				candidate.EligibilityFailure = capacityResolution.Reason
				continue
			}
			if profileResolution.Evidence == nil || capacityResolution.Evidence == nil {
				candidate.EligibilityFailure = routeplan.ReasonProfileMissing
				continue
			}
			candidate.ProfileID = profileSpecs[resolutionIndex].ProfileID
			candidate.ProfileRevision = profileSpecs[resolutionIndex].ProfileRevision
			candidate.Capabilities.ContextWindowTokens = min(
				candidate.Capabilities.ContextWindowTokens,
				capacityResolution.Evidence.VerifiedContextTokens,
			)
		}
	}
	var billingRequestInput *billingexpr.RequestInput
	if subject != nil {
		billingRequestInput = subject.BillingRequestInput
	}
	applyAutoSupplierCostEstimates(route.Candidates, requirements, billingRequestInput)
	now := time.Now()
	runtimeSnapshots := autoCandidateRuntimeSnapshots(ctx, configHash, route.Candidates, now)
	backpressureSnapshots, backpressureErr := autoCandidateBackpressureSnapshots(ctx, route.Candidates, now)
	if backpressureErr != nil {
		common.SysError("load auto candidate supplier backpressure: " + backpressureErr.Error())
	}
	for index := range route.Candidates {
		candidate := &route.Candidates[index]
		runtime := runtimeSnapshots[candidate.ID]
		if untilMS := backpressureSnapshots[candidate.ID]; untilMS > runtime.RetryAfterUntilMS {
			runtime.RetryAfterUntilMS = untilMS
		}
		runtimeSnapshots[candidate.ID] = runtime
		if runtime.RetryAfterUntilMS > now.UnixMilli() && candidate.EligibilityFailure == "" {
			candidate.EligibilityFailure = routeplan.ReasonRateLimitCooldown
		}
	}
	capacitySnapshots, capacityErr := autoCandidateCapacitySnapshots(ctx, route.Candidates, now)
	if capacityErr != nil {
		common.SysError("load auto candidate capacity: " + capacityErr.Error())
	} else {
		for index := range route.Candidates {
			candidate := &route.Candidates[index]
			capacity, exists := capacitySnapshots[candidate.ID]
			if !exists {
				continue
			}
			runtime := runtimeSnapshots[candidate.ID]
			runtime.CapacityActive = capacity.active
			runtime.CapacityLimit = int32(candidate.MaxConcurrency)
			runtimeSnapshots[candidate.ID] = runtime
			if capacity.active >= int32(candidate.MaxConcurrency) && candidate.EligibilityFailure == "" {
				candidate.EligibilityFailure = routeplan.ReasonCapacityFull
			}
		}
	}

	route, err = EvaluateRouteCompatibility(route, request)
	if err != nil {
		return routeplan.Plan{}, err
	}
	privacyMode := routeplan.PrivacyModeZeroDataRetention
	if config.PrivacyMode == dto.AutoPrivacyManagedSession {
		privacyMode = routeplan.PrivacyModeManagedSession
	}
	affinityCandidate := ""
	if subject != nil {
		affinityCandidate = subject.AffinityCandidate
	}
	plan, err := routeplan.NewDeterministicPlanner().Plan(ctx, routeplan.Request{
		Route:             route,
		Contract:          contract,
		PrivacyMode:       privacyMode,
		Requirements:      requirements,
		AffinityCandidate: affinityCandidate,
		Runtime:           runtimeSnapshots,
	})
	if requirements.ToolContinuation && affinityCandidate != "" && plan.Selected.CandidateID == affinityCandidate {
		plan.PreferredCandidate = affinityCandidate
	}
	plan.ConfigHash = configHash
	plan.SemanticConfigHash = semanticConfigHash
	if err != nil {
		return plan, err
	}
	if config.Router != nil {
		eligible := make([]routeplan.Target, 0, 1+len(plan.Fallbacks))
		eligible = append(eligible, plan.Selected)
		eligible = append(eligible, plan.Fallbacks...)
		_, routerErr := ResolveAutoRouterChannel(autoChannel, requestPath)
		if routerErr != nil {
			return plan, routerErr
		}
		plan.EligibleCandidates = eligible
		// An eligible continuation affinity is already an authoritative routing
		// decision. Re-running semantic selection over an ever-growing tool
		// transcript can time out and, more importantly, can switch providers in
		// the middle of a tool loop. New conversations and continuations without
		// valid affinity still use the semantic router.
		if plan.PreferredCandidate == "" {
			plan.Planner = "vllm-semantic-router"
			plan.Reason = routeplan.ReasonSemanticRouter
		}
	}
	return plan, nil
}

func ResolveAutoRouterChannel(autoChannel *model.Channel, requestPath string) (*model.Channel, error) {
	if autoChannel == nil || autoChannel.Type != constant.ChannelTypeAuto {
		return nil, fmt.Errorf("%w: selected channel is not auto", ErrInvalidAutoChannel)
	}
	config := autoChannel.GetOtherSettings().Auto
	if err := config.Validate(); err != nil {
		return nil, fmt.Errorf("%w: %v", ErrInvalidAutoChannel, err)
	}
	routerChannel, err := model.CacheGetChannel(config.Router.ChannelID)
	if err != nil || routerChannel == nil || routerChannel.Id == autoChannel.Id ||
		routerChannel.Type == constant.ChannelTypeAuto || routerChannel.Status != common.ChannelStatusEnabled ||
		!slices.Contains(routerChannel.GetModels(), config.Router.Model) {
		if err == nil {
			err = errors.New("configured VSR data-plane channel is unavailable")
		}
		return nil, fmt.Errorf("%w: %v", ErrAutoRouterUnavailable, err)
	}
	if requestPath != "" && routerChannel.Type == constant.ChannelTypeAdvancedCustom {
		advanced := routerChannel.GetOtherSettings().AdvancedCustom
		if advanced == nil || !advanced.SupportsPathForModel(requestPath, config.Router.Model) {
			return nil, fmt.Errorf("%w: configured VSR data-plane channel does not support the request path", ErrAutoRouterUnavailable)
		}
	}
	return routerChannel, nil
}

func autoVirtualModelContract(configured *dto.AutoVirtualModelContract) *routeplan.VirtualModelContract {
	if configured == nil {
		return nil
	}
	return &routeplan.VirtualModelContract{
		IngressProtocols: configured.IngressProtocols, ContextWindowTokens: configured.ContextWindowTokens,
		MaxOutputTokens: configured.MaxOutputTokens, ThinkingModes: configured.ThinkingModes,
		EffortLevels: configured.EffortLevels, DefaultThinkingMode: configured.DefaultThinkingMode,
		DefaultEffort: configured.DefaultEffort, MinimumReadyCandidates: configured.MinimumReadyCandidates,
		Tools: configured.SupportsTools, RequiredToolChoice: configured.SupportsRequiredToolChoice,
		ParallelTools:    configured.SupportsParallelTools,
		StructuredOutput: configured.SupportsStructured, Streaming: configured.SupportsStreaming,
		CacheRead: configured.SupportsCacheRead, CacheWrite5m: configured.SupportsCacheWrite5m,
		CacheWrite1h: configured.SupportsCacheWrite1h,
	}
}
