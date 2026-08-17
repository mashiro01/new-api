package routeplan

import (
	"context"
	"fmt"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func BenchmarkDeterministicPlanner64Candidates(b *testing.B) {
	route := validRoute()
	template := route.Candidates[1]
	for i := 2; i < 64; i++ {
		candidate := template
		candidate.ID = fmt.Sprintf("candidate-%02d", i)
		candidate.ChannelID = 100 + i
		candidate.Rank = i
		route.Candidates = append(route.Candidates, candidate)
	}
	request := Request{
		Route: route, Contract: validContract(), PrivacyMode: PrivacyModeZeroDataRetention,
		Requirements: Requirements{InputTokens: 120_000, MaxOutputTokens: 8_000, Tools: true,
			ParallelTools: true, Streaming: true, CacheRead: true, CacheWrite5m: true},
	}
	planner := NewDeterministicPlanner()
	b.ReportAllocs()
	for b.Loop() {
		if _, err := planner.Plan(context.Background(), request); err != nil {
			b.Fatal(err)
		}
	}
}

func TestDeterministicPlannerFiltersHardConstraintsBeforeSelectingDefault(t *testing.T) {
	t.Parallel()

	route := validRoute()
	route.Candidates[0].Capabilities.Tools = false
	plan, err := NewDeterministicPlanner().Plan(context.Background(), Request{
		Route:       route,
		Contract:    validContract(),
		PrivacyMode: PrivacyModeZeroDataRetention,
		Requirements: Requirements{
			InputTokens: 1_000,
			Tools:       true,
		},
	})
	require.NoError(t, err)

	assert.Equal(t, "fallback", plan.Selected.CandidateID)
	assert.Equal(t, ReasonRankFallback, plan.Reason)
	require.Len(t, plan.Rejections, 1)
	assert.Equal(t, []ReasonCode{ReasonToolsUnsupported}, plan.Rejections[0].Reasons)
}

func TestDeterministicPlannerFiltersRequiredToolChoicePrecisely(t *testing.T) {
	route := validRoute()
	route.Candidates[1].Capabilities.RequiredToolChoice = true
	plan, err := NewDeterministicPlanner().Plan(t.Context(), Request{
		Route: route, Contract: validContract(), PrivacyMode: PrivacyModeZeroDataRetention,
		Requirements: Requirements{ThinkingMode: ThinkingDisabled, Tools: true, RequiredToolChoice: true},
	})
	require.NoError(t, err)
	assert.Equal(t, "fallback", plan.Selected.CandidateID)
	require.Len(t, plan.Rejections, 1)
	assert.Equal(t, []ReasonCode{ReasonRequiredToolChoiceUnsupported}, plan.Rejections[0].Reasons)
}

func TestDeterministicPlannerRejectsRequiredToolChoiceOutsideContract(t *testing.T) {
	contract := validContract()
	contract.RequiredToolChoice = false
	_, err := NewDeterministicPlanner().Plan(t.Context(), Request{
		Route: validRoute(), Contract: contract, PrivacyMode: PrivacyModeZeroDataRetention,
		Requirements: Requirements{ThinkingMode: ThinkingDisabled, Tools: true, RequiredToolChoice: true},
	})
	require.ErrorIs(t, err, ErrContractViolation)
	assert.ErrorContains(t, err, "required tool choice is not supported")
}

func TestResolveContractDefaultsUsesVirtualModelControls(t *testing.T) {
	t.Parallel()
	contract := &VirtualModelContract{
		DefaultThinkingMode: ThinkingEnabled,
		DefaultEffort:       EffortMedium,
	}

	tests := []struct {
		name         string
		requirements Requirements
		thinking     string
		effort       string
		reasoning    bool
	}{
		{
			name:     "contract defaults",
			thinking: ThinkingEnabled, effort: EffortMedium, reasoning: true,
		},
		{
			name: "explicit disable does not restore default effort",
			requirements: Requirements{
				RequestedThinkingMode: ThinkingDisabled,
				ThinkingMode:          ThinkingDisabled,
			},
			thinking: ThinkingDisabled,
		},
		{
			name: "explicit effort wins",
			requirements: Requirements{
				RequestedThinkingMode: ThinkingEnabled,
				ThinkingMode:          ThinkingEnabled,
				RequestedEffort:       EffortLow,
			},
			thinking: ThinkingEnabled, effort: EffortLow, reasoning: true,
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			resolved := ResolveContractDefaults(contract, test.requirements)
			assert.Equal(t, test.thinking, resolved.ThinkingMode)
			assert.Equal(t, test.effort, resolved.ResolvedEffort)
			assert.Equal(t, test.reasoning, resolved.Reasoning)
		})
	}
}

func TestResolveContractDefaultsDoesNotInventControlsWithoutContract(t *testing.T) {
	resolved := ResolveContractDefaults(nil, Requirements{})
	assert.Empty(t, resolved.ThinkingMode)
	assert.Empty(t, resolved.ResolvedEffort)
	assert.False(t, resolved.Reasoning)
}

func TestContractProfileRequirements(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name     string
		contract VirtualModelContract
		expected []Requirements
	}{
		{
			name:     "disabled only",
			contract: VirtualModelContract{ThinkingModes: []string{ThinkingDisabled}},
			expected: []Requirements{{ThinkingMode: ThinkingDisabled}},
		},
		{
			name: "enabled selected efforts in canonical order",
			contract: VirtualModelContract{
				ThinkingModes: []string{ThinkingEnabled},
				EffortLevels:  []string{EffortHigh, EffortLow},
			},
			expected: []Requirements{
				{ThinkingMode: ThinkingEnabled, ResolvedEffort: EffortLow, Reasoning: true},
				{ThinkingMode: ThinkingEnabled, ResolvedEffort: EffortHigh, Reasoning: true},
			},
		},
		{
			name:     "unrestricted contract expands complete matrix",
			contract: VirtualModelContract{},
			expected: []Requirements{
				{ThinkingMode: ThinkingDisabled},
				{ThinkingMode: ThinkingEnabled, ResolvedEffort: EffortLow, Reasoning: true},
				{ThinkingMode: ThinkingEnabled, ResolvedEffort: EffortMedium, Reasoning: true},
				{ThinkingMode: ThinkingEnabled, ResolvedEffort: EffortHigh, Reasoning: true},
				{ThinkingMode: ThinkingEnabled, ResolvedEffort: EffortXHigh, Reasoning: true},
				{ThinkingMode: ThinkingEnabled, ResolvedEffort: EffortMax, Reasoning: true},
			},
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			profiles, err := ContractProfileRequirements(&test.contract)

			require.NoError(t, err)
			assert.Equal(t, test.expected, profiles)
		})
	}
}

func TestDeterministicPlannerRejectsMissingContract(t *testing.T) {
	plan, err := NewDeterministicPlanner().Plan(context.Background(), Request{
		Route:       validRoute(),
		PrivacyMode: PrivacyModeZeroDataRetention,
	})

	require.ErrorIs(t, err, ErrContractViolation)
	assert.Contains(t, err.Error(), "contract is required")
	assert.Equal(t, validRoute().Model, plan.VirtualModel)
}

func TestDeterministicPlannerAcceptsDisabledThinkingWithoutEffort(t *testing.T) {
	t.Parallel()

	plan, err := NewDeterministicPlanner().Plan(context.Background(), Request{
		Route: validRoute(), Contract: validContract(), PrivacyMode: PrivacyModeZeroDataRetention,
		Requirements: Requirements{
			RequestedThinkingMode: ThinkingDisabled,
			ThinkingMode:          ThinkingDisabled,
		},
	})

	require.NoError(t, err)
	assert.Equal(t, "default", plan.Selected.CandidateID)
}

func TestDeterministicPlannerRetainsEligibleAffinity(t *testing.T) {
	t.Parallel()

	plan, err := NewDeterministicPlanner().Plan(context.Background(), Request{
		Route:             validRoute(),
		Contract:          validContract(),
		PrivacyMode:       PrivacyModeZeroDataRetention,
		AffinityCandidate: "fallback",
	})
	require.NoError(t, err)
	assert.Equal(t, "fallback", plan.Selected.CandidateID)
	assert.Equal(t, ReasonAffinityRetained, plan.Reason)
	assert.False(t, plan.Switched)
}

func TestDeterministicPlannerUsesRuntimeReliabilityAfterMinimumEvidence(t *testing.T) {
	t.Parallel()
	route := validRoute()

	plan, err := NewDeterministicPlanner().Plan(context.Background(), Request{
		Route: route, Contract: validContract(), PrivacyMode: PrivacyModeZeroDataRetention,
		Runtime: map[string]RuntimeSnapshot{
			"default":  {Samples: 40, SuccessRateBPS: 8_500, P95E2EMS: 2_000},
			"fallback": {Samples: 40, SuccessRateBPS: 9_800, P95E2EMS: 3_000},
		},
	})

	require.NoError(t, err)
	assert.Equal(t, "fallback", plan.Selected.CandidateID)
	assert.Equal(t, ReasonRuntimeReliability, plan.Reason)
}

func TestDeterministicPlannerUsesMaterialRuntimeLatencyImprovement(t *testing.T) {
	t.Parallel()
	route := validRoute()

	plan, err := NewDeterministicPlanner().Plan(context.Background(), Request{
		Route: route, Contract: validContract(), PrivacyMode: PrivacyModeZeroDataRetention,
		Runtime: map[string]RuntimeSnapshot{
			"default":  {Samples: 40, E2ESamples: 40, SuccessRateBPS: 9_900, P95E2EMS: 6_000},
			"fallback": {Samples: 40, E2ESamples: 40, SuccessRateBPS: 9_850, P95E2EMS: 2_000},
		},
	})

	require.NoError(t, err)
	assert.Equal(t, "fallback", plan.Selected.CandidateID)
	assert.Equal(t, ReasonRuntimeLatency, plan.Reason)
}

func TestDeterministicPlannerUsesStreamingTPOTInsteadOfOutputLengthBiasedE2E(t *testing.T) {
	t.Parallel()
	plan, err := NewDeterministicPlanner().Plan(context.Background(), Request{
		Route: validRoute(), Contract: validContract(), PrivacyMode: PrivacyModeZeroDataRetention,
		Runtime: map[string]RuntimeSnapshot{
			"default":  {Samples: 40, SuccessRateBPS: 9_900, P95E2EMS: 2_000, TPOTSamples: 40, P95TPOTMicros: 60_000},
			"fallback": {Samples: 40, SuccessRateBPS: 9_850, P95E2EMS: 8_000, TPOTSamples: 40, P95TPOTMicros: 20_000},
		},
	})

	require.NoError(t, err)
	assert.Equal(t, "fallback", plan.Selected.CandidateID)
	assert.Equal(t, ReasonRuntimeGeneration, plan.Reason)
}

func TestDeterministicPlannerRequiresE2EDenominatorForLatencySwitch(t *testing.T) {
	t.Parallel()
	plan, err := NewDeterministicPlanner().Plan(context.Background(), Request{
		Route: validRoute(), Contract: validContract(), PrivacyMode: PrivacyModeZeroDataRetention,
		Runtime: map[string]RuntimeSnapshot{
			"default":  {Samples: 40, E2ESamples: 19, SuccessRateBPS: 9_900, P95E2EMS: 6_000},
			"fallback": {Samples: 40, E2ESamples: 40, SuccessRateBPS: 9_850, P95E2EMS: 2_000},
		},
	})

	require.NoError(t, err)
	assert.Equal(t, "default", plan.Selected.CandidateID)
	assert.Equal(t, ReasonDefaultCandidate, plan.Reason)
}

func TestDeterministicPlannerRejectsOverflowedLatencyEvidence(t *testing.T) {
	t.Parallel()
	plan, err := NewDeterministicPlanner().Plan(context.Background(), Request{
		Route: validRoute(), Contract: validContract(), PrivacyMode: PrivacyModeZeroDataRetention,
		Runtime: map[string]RuntimeSnapshot{
			"default":  {Samples: 40, E2ESamples: 40, SuccessRateBPS: 9_900, P95E2EMS: 6_000},
			"fallback": {Samples: 40, E2ESamples: 40, SuccessRateBPS: 9_850, P95E2EMS: 2_000, P95E2EOverflow: true},
		},
	})

	require.NoError(t, err)
	assert.Equal(t, "default", plan.Selected.CandidateID)
	assert.Equal(t, ReasonDefaultCandidate, plan.Reason)
}

func TestDeterministicPlannerReliabilityIgnoresLatencyOverflow(t *testing.T) {
	t.Parallel()
	plan, err := NewDeterministicPlanner().Plan(context.Background(), Request{
		Route: validRoute(), Contract: validContract(), PrivacyMode: PrivacyModeZeroDataRetention,
		Runtime: map[string]RuntimeSnapshot{
			"default":  {Samples: 40, SuccessRateBPS: 8_500, P95E2EOverflow: true},
			"fallback": {Samples: 40, SuccessRateBPS: 9_800, P95E2EOverflow: true},
		},
	})

	require.NoError(t, err)
	assert.Equal(t, "fallback", plan.Selected.CandidateID)
	assert.Equal(t, ReasonRuntimeReliability, plan.Reason)
}

func TestDeterministicPlannerMovesAwayFromLowCapacityHeadroom(t *testing.T) {
	t.Parallel()
	plan, err := NewDeterministicPlanner().Plan(context.Background(), Request{
		Route: validRoute(), Contract: validContract(), PrivacyMode: PrivacyModeZeroDataRetention,
		Runtime: map[string]RuntimeSnapshot{
			"default": {
				Samples: 40, SuccessRateBPS: 9_900, CapacityActive: 9, CapacityLimit: 10,
				P95E2EOverflow: true, P95TPOTOverflow: true,
			},
			"fallback": {
				Samples: 40, SuccessRateBPS: 9_850, CapacityActive: 2, CapacityLimit: 10,
				P95E2EOverflow: true, P95TPOTOverflow: true,
			},
		},
	})

	require.NoError(t, err)
	assert.Equal(t, "fallback", plan.Selected.CandidateID)
	assert.Equal(t, ReasonCapacityHeadroom, plan.Reason)
}

func TestDeterministicPlannerDoesNotMoveCapacityToUnprovenCandidate(t *testing.T) {
	t.Parallel()
	plan, err := NewDeterministicPlanner().Plan(context.Background(), Request{
		Route: validRoute(), Contract: validContract(), PrivacyMode: PrivacyModeZeroDataRetention,
		Runtime: map[string]RuntimeSnapshot{
			"default": {
				Samples: 40, SuccessRateBPS: 9_900, CapacityActive: 9, CapacityLimit: 10,
			},
			"fallback": {
				Samples: 19, SuccessRateBPS: 10_000, CapacityActive: 1, CapacityLimit: 10,
			},
		},
	})

	require.NoError(t, err)
	assert.Equal(t, "default", plan.Selected.CandidateID)
	assert.Equal(t, ReasonDefaultCandidate, plan.Reason)
}

func TestDeterministicPlannerKeepsDefaultWhenRuntimeEvidenceIsWeak(t *testing.T) {
	t.Parallel()
	route := validRoute()

	plan, err := NewDeterministicPlanner().Plan(context.Background(), Request{
		Route: route, Contract: validContract(), PrivacyMode: PrivacyModeZeroDataRetention,
		Runtime: map[string]RuntimeSnapshot{
			"default":  {Samples: 19, SuccessRateBPS: 8_000, P95E2EMS: 8_000},
			"fallback": {Samples: 19, SuccessRateBPS: 10_000, P95E2EMS: 100},
		},
	})

	require.NoError(t, err)
	assert.Equal(t, "default", plan.Selected.CandidateID)
	assert.Equal(t, ReasonDefaultCandidate, plan.Reason)
}

func TestDeterministicPlannerRequiresCompleteLongWindowForDurableSwitch(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name     string
		fallback RuntimeSnapshot
	}{
		{
			name: "insufficient long evidence",
			fallback: RuntimeSnapshot{Samples: 40, SuccessRateBPS: 9_800, P95E2EMS: 1_000,
				LongSamples: 99, LongSuccessRateBPS: 9_900, LongP95E2EMS: 1_000, DurableEvidence: true},
		},
		{
			name: "truncated evidence",
			fallback: RuntimeSnapshot{Samples: 40, SuccessRateBPS: 9_800, P95E2EMS: 1_000,
				LongSamples: 200, LongSuccessRateBPS: 9_900, LongP95E2EMS: 1_000, DurableEvidence: true, EvidenceTruncated: true},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			plan, err := NewDeterministicPlanner().Plan(context.Background(), Request{
				Route: validRoute(), Contract: validContract(), PrivacyMode: PrivacyModeZeroDataRetention,
				Runtime: map[string]RuntimeSnapshot{
					"default": {Samples: 40, SuccessRateBPS: 8_500, P95E2EMS: 2_000,
						LongSamples: 200, LongSuccessRateBPS: 9_800, LongP95E2EMS: 2_000, DurableEvidence: true},
					"fallback": tt.fallback,
				},
			})
			require.NoError(t, err)
			assert.Equal(t, "default", plan.Selected.CandidateID)
			assert.Equal(t, ReasonDefaultCandidate, plan.Reason)
		})
	}
}

func TestDeterministicPlannerRequiresLongTPOTEvidenceForDurableGenerationSwitch(t *testing.T) {
	t.Parallel()
	plan, err := NewDeterministicPlanner().Plan(context.Background(), Request{
		Route: validRoute(), Contract: validContract(), PrivacyMode: PrivacyModeZeroDataRetention,
		Runtime: map[string]RuntimeSnapshot{
			"default": {Samples: 40, SuccessRateBPS: 9_900, TPOTSamples: 40, P95TPOTMicros: 60_000,
				LongSamples: 200, LongSuccessRateBPS: 9_900, LongTPOTSamples: 99, LongP95TPOTMicros: 60_000, DurableEvidence: true},
			"fallback": {Samples: 40, SuccessRateBPS: 9_850, TPOTSamples: 40, P95TPOTMicros: 20_000,
				LongSamples: 200, LongSuccessRateBPS: 9_850, LongTPOTSamples: 99, LongP95TPOTMicros: 20_000, DurableEvidence: true},
		},
	})

	require.NoError(t, err)
	assert.Equal(t, "default", plan.Selected.CandidateID)
	assert.Equal(t, ReasonDefaultCandidate, plan.Reason)
}

func TestDeterministicPlannerKeepsSessionAffinityAheadOfRuntimeRanking(t *testing.T) {
	t.Parallel()
	route := validRoute()

	plan, err := NewDeterministicPlanner().Plan(context.Background(), Request{
		Route: route, Contract: validContract(), PrivacyMode: PrivacyModeZeroDataRetention, AffinityCandidate: "default",
		Runtime: map[string]RuntimeSnapshot{
			"default":  {Samples: 40, SuccessRateBPS: 8_000, P95E2EMS: 8_000},
			"fallback": {Samples: 40, SuccessRateBPS: 10_000, P95E2EMS: 100},
		},
	})

	require.NoError(t, err)
	assert.Equal(t, "default", plan.Selected.CandidateID)
	assert.Equal(t, ReasonAffinityRetained, plan.Reason)
}

func TestDeterministicPlannerOrdersSameModelProviderFallbackFirst(t *testing.T) {
	t.Parallel()
	route := validRoute()
	sameModel := route.Candidates[0]
	sameModel.ID = "same-model-backup"
	sameModel.ChannelID = 30
	sameModel.Rank = 20
	route.Candidates = append(route.Candidates, sameModel)

	plan, err := NewDeterministicPlanner().Plan(context.Background(), Request{
		Route: route, Contract: validContract(), PrivacyMode: PrivacyModeZeroDataRetention,
	})

	require.NoError(t, err)
	require.Len(t, plan.Fallbacks, 2)
	assert.Equal(t, "same-model-backup", plan.Fallbacks[0].CandidateID)
	assert.Equal(t, "fallback", plan.Fallbacks[1].CandidateID)
}

func TestDeterministicPlannerFailsWhenEveryCandidateIsIneligible(t *testing.T) {
	t.Parallel()

	route := validRoute()
	for i := range route.Candidates {
		route.Candidates[i].Available = false
	}
	plan, err := NewDeterministicPlanner().Plan(context.Background(), Request{
		Route:       route,
		Contract:    validContract(),
		PrivacyMode: PrivacyModeZeroDataRetention,
	})
	assert.ErrorIs(t, err, ErrNoEligibleCandidate)
	assert.Len(t, plan.Rejections, 2)
}

func TestDeterministicPlannerRejectsDuplicateCandidateIDs(t *testing.T) {
	t.Parallel()

	route := validRoute()
	route.Candidates[1].ID = route.Candidates[0].ID
	_, err := NewDeterministicPlanner().Plan(context.Background(), Request{
		Route:       route,
		Contract:    validContract(),
		PrivacyMode: PrivacyModeZeroDataRetention,
	})
	assert.ErrorIs(t, err, ErrInvalidRoute)
}

func TestDeterministicPlannerProtectsContextAndCacheRequirements(t *testing.T) {
	tests := []struct {
		name         string
		requirements Requirements
		mutate       func(*Route)
		wantReason   ReasonCode
	}{
		{
			name:         "combined input and output exceed context",
			requirements: Requirements{InputTokens: 9_000, MaxOutputTokens: 1_001},
			mutate:       func(route *Route) { route.Candidates[0].Capabilities.ContextWindowTokens = 10_000 },
			wantReason:   ReasonContextTooLarge,
		},
		{
			name:         "one hour cache unsupported",
			requirements: Requirements{CacheRead: true, CacheWrite1h: true},
			mutate:       func(route *Route) { route.Candidates[0].Capabilities.CacheWrite1h = false },
			wantReason:   ReasonCacheWrite1hUnsupported,
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			route := validRoute()
			test.mutate(&route)
			plan, err := NewDeterministicPlanner().Plan(context.Background(), Request{
				Route: route, Contract: validContract(), PrivacyMode: PrivacyModeZeroDataRetention, Requirements: test.requirements,
			})
			require.NoError(t, err)
			assert.Equal(t, "fallback", plan.Selected.CandidateID)
			require.Len(t, plan.Rejections, 1)
			assert.Contains(t, plan.Rejections[0].Reasons, test.wantReason)
		})
	}
}

func TestDeterministicPlannerAcceptsProviderWithoutCacheWhenVirtualCacheSatisfiesContract(t *testing.T) {
	route := validRoute()
	for index := range route.Candidates {
		route.Candidates[index].Capabilities.CacheRead = false
		route.Candidates[index].Capabilities.CacheWrite5m = false
	}

	plan, err := NewDeterministicPlanner().Plan(context.Background(), Request{
		Route: route, Contract: validContract(), PrivacyMode: PrivacyModeZeroDataRetention,
		Requirements: Requirements{
			ThinkingMode: ThinkingDisabled,
			CacheRead:    true,
			CacheWrite5m: true,
			VirtualCache: true,
		},
	})

	require.NoError(t, err)
	assert.Equal(t, "default", plan.Selected.CandidateID)
	assert.Empty(t, plan.Rejections)
}

func TestDeterministicPlannerStillRequiresProviderForOneHourCache(t *testing.T) {
	route := validRoute()
	route.Candidates[0].Capabilities.CacheWrite1h = false

	plan, err := NewDeterministicPlanner().Plan(context.Background(), Request{
		Route: route, Contract: validContract(), PrivacyMode: PrivacyModeZeroDataRetention,
		Requirements: Requirements{
			ThinkingMode: ThinkingDisabled,
			CacheRead:    true,
			CacheWrite1h: true,
			VirtualCache: true,
		},
	})

	require.NoError(t, err)
	assert.Equal(t, "fallback", plan.Selected.CandidateID)
	require.Len(t, plan.Rejections, 1)
	assert.Contains(t, plan.Rejections[0].Reasons, ReasonCacheWrite1hUnsupported)
}

func TestDeterministicPlannerEnforcesVirtualModelContractBeforeRouting(t *testing.T) {
	tests := []struct {
		name         string
		requirements Requirements
	}{
		{name: "unsupported protocol", requirements: Requirements{IngressProtocol: ProtocolOpenAIChat}},
		{name: "context envelope", requirements: Requirements{IngressProtocol: ProtocolOpenAIResponses, InputTokens: 90_000, MaxOutputTokens: 20_000}},
		{name: "effort level", requirements: Requirements{IngressProtocol: ProtocolOpenAIResponses, RequestedEffort: "max"}},
	}
	contract := &VirtualModelContract{
		IngressProtocols: []string{ProtocolOpenAIResponses}, ContextWindowTokens: 100_000,
		MaxOutputTokens: 16_000, ThinkingModes: []string{"auto", "on"}, EffortLevels: []string{"low", "high"},
		Tools: true, Streaming: true,
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			_, err := NewDeterministicPlanner().Plan(context.Background(), Request{
				Route: validRoute(), Contract: contract, PrivacyMode: PrivacyModeZeroDataRetention,
				Requirements: test.requirements,
			})
			assert.ErrorIs(t, err, ErrContractViolation)
		})
	}
}

func TestDeterministicPlannerRequiresContractRedundancy(t *testing.T) {
	route := validRoute()
	route.Candidates[1].Available = false
	plan, err := NewDeterministicPlanner().Plan(context.Background(), Request{
		Route: route, PrivacyMode: PrivacyModeZeroDataRetention,
		Contract: &VirtualModelContract{ContextWindowTokens: 200_000, MaxOutputTokens: 32_000, MinimumReadyCandidates: 2},
	})
	assert.ErrorIs(t, err, ErrNoEligibleCandidate)
	assert.Len(t, plan.Rejections, 1)
}

func TestDeterministicPlannerFiltersThinkingAndEffortVariants(t *testing.T) {
	route := validRoute()
	route.Candidates[0].ThinkingModes = []string{ThinkingDisabled}
	route.Candidates[0].EffortLevels = []string{"high"}
	route.Candidates[1].ThinkingModes = []string{ThinkingEnabled}
	route.Candidates[1].EffortLevels = []string{"high", "max"}

	plan, err := NewDeterministicPlanner().Plan(context.Background(), Request{
		Route: route, Contract: validContract(), PrivacyMode: PrivacyModeZeroDataRetention,
		Requirements: Requirements{ThinkingMode: ThinkingEnabled, RequestedEffort: EffortMax, Reasoning: true},
	})
	require.NoError(t, err)
	assert.Equal(t, "fallback", plan.Selected.CandidateID)
	require.Len(t, plan.Rejections, 1)
	assert.ElementsMatch(t, []ReasonCode{ReasonThinkingModeUnsupported, ReasonEffortUnsupported}, plan.Rejections[0].Reasons)
}

func TestPlanSelectionFactsPreserveKnownProfileAndUnknownCost(t *testing.T) {
	t.Parallel()
	cost := int64(1840)
	plan := Plan{
		ConfigHash: "candidate-config-v1",
		EligibleCandidates: []Target{
			{CandidateID: "known", ProfileID: 9, ProfileRevision: 2, PricingVersion: "supplier-price-v3", SupplierEstimatedCostMicrousd: &cost},
			{CandidateID: "unknown"},
		},
	}

	facts := plan.SelectionFacts()

	assert.Equal(t, SelectionFactsVersion, facts.Version)
	assert.Equal(t, "candidate-config-v1", facts.Revision)
	require.Len(t, facts.Candidates, 2)
	assert.Equal(t, "known", facts.Candidates[0].CandidateID)
	assert.Equal(t, int64(9), *facts.Candidates[0].ProfileID)
	assert.Equal(t, 2, *facts.Candidates[0].ProfileRevision)
	assert.Equal(t, "supplier-price-v3", *facts.Candidates[0].PricingVersion)
	assert.Equal(t, cost, *facts.Candidates[0].SupplierEstimatedCostMicrousd)
	assert.Equal(t, "unknown", facts.Candidates[1].CandidateID)
	assert.Nil(t, facts.Candidates[1].ProfileID)
	assert.Nil(t, facts.Candidates[1].ProfileRevision)
	assert.Nil(t, facts.Candidates[1].PricingVersion)
	assert.Nil(t, facts.Candidates[1].SupplierEstimatedCostMicrousd)
	assert.Nil(t, facts.Candidates[1].ObservedP95TPOTMicros)
}

func TestPlanSelectionFactsIncludesOnlyQualifiedTPOTEvidence(t *testing.T) {
	t.Parallel()
	plan := Plan{
		ConfigHash: "candidate-config-v2",
		EligibleCandidates: []Target{
			{CandidateID: "qualified"},
			{CandidateID: "short"},
			{CandidateID: "short-overflow"},
			{CandidateID: "long-overflow"},
		},
		Runtime: map[string]RuntimeSnapshot{
			"qualified": {DurableEvidence: true, TPOTSamples: 20, LongTPOTSamples: 100,
				P95TPOTMicros: 20_000, LongP95TPOTMicros: 25_000},
			"short": {DurableEvidence: true, TPOTSamples: 19, LongTPOTSamples: 100,
				P95TPOTMicros: 10_000, LongP95TPOTMicros: 15_000},
			"short-overflow": {DurableEvidence: true, TPOTSamples: 20, LongTPOTSamples: 100,
				P95TPOTMicros: 5_000, LongP95TPOTMicros: 10_000, P95TPOTOverflow: true},
			"long-overflow": {DurableEvidence: true, TPOTSamples: 20, LongTPOTSamples: 100,
				P95TPOTMicros: 5_000, LongP95TPOTMicros: 10_000, LongP95TPOTOverflow: true},
		},
	}

	facts := plan.SelectionFacts()

	assert.Equal(t, "v2", facts.Version)
	require.Len(t, facts.Candidates, 4)
	require.NotNil(t, facts.Candidates[0].ObservedP95TPOTMicros)
	assert.Equal(t, int64(20_000), *facts.Candidates[0].ObservedP95TPOTMicros)
	assert.Nil(t, facts.Candidates[1].ObservedP95TPOTMicros)
	assert.Nil(t, facts.Candidates[2].ObservedP95TPOTMicros)
	assert.Nil(t, facts.Candidates[3].ObservedP95TPOTMicros)
}

func validRoute() Route {
	capabilities := Capabilities{
		ContextWindowTokens: 200_000,
		MaxOutputTokens:     32_000,
		Tools:               true,
		ParallelTools:       true,
		StructuredOutput:    true,
		Reasoning:           true,
		Streaming:           true,
		CacheRead:           true,
		CacheWrite5m:        true,
		CacheWrite1h:        true,
		ZeroDataRetention:   true,
	}
	return Route{
		Model:            "coding-auto",
		DefaultCandidate: "default",
		Candidates: []Candidate{
			{ID: "default", ProfileID: 11, ProfileRevision: 1, Model: "model-a", ChannelID: 10, TargetProtocol: ProtocolOpenAIResponses, Available: true, Compatibility: CompatibilityLossless, Capabilities: capabilities},
			{ID: "fallback", ProfileID: 12, ProfileRevision: 1, Model: "model-b", ChannelID: 20, TargetProtocol: ProtocolAnthropicMessages, Rank: 10, Available: true, Compatibility: CompatibilityAuthorizedLossy, Capabilities: capabilities},
		},
	}
}

func validContract() *VirtualModelContract {
	return &VirtualModelContract{
		ContextWindowTokens: 200_000,
		MaxOutputTokens:     32_000,
		ThinkingModes:       []string{ThinkingEnabled, ThinkingDisabled},
		EffortLevels:        []string{EffortLow, EffortMedium, EffortHigh, EffortXHigh, EffortMax},
		DefaultThinkingMode: ThinkingEnabled,
		DefaultEffort:       EffortHigh,
		Tools:               true,
		RequiredToolChoice:  true,
		ParallelTools:       true,
		StructuredOutput:    true,
		Streaming:           true,
		CacheRead:           true,
		CacheWrite5m:        true,
		CacheWrite1h:        true,
	}
}

func TestDeterministicPlannerRejectsUncertifiedCandidate(t *testing.T) {
	route := validRoute()
	route.Candidates[0].ProfileID = 0
	route.Candidates[0].ProfileRevision = 0
	route.Candidates[1].Available = false

	plan, err := NewDeterministicPlanner().Plan(t.Context(), Request{
		Route: route, Contract: validContract(), PrivacyMode: PrivacyModeZeroDataRetention,
		Requirements: Requirements{ThinkingMode: ThinkingDisabled},
	})

	assert.ErrorIs(t, err, ErrNoEligibleCandidate)
	require.Len(t, plan.Rejections, 2)
	assert.Contains(t, plan.Rejections[0].Reasons, ReasonProfileMissing)
}
