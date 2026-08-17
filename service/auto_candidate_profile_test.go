package service

import (
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/service/routeplan"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestResolveAutoCandidateProfileSpecSeparatesIdentityAndBehaviorRevision(t *testing.T) {
	baseURL := "https://provider.example/v1"
	mapping := `{"public":"physical"}`
	paramOverride := `{"temperature":0}`
	weight := uint(10)
	physical := &model.Channel{
		Id: 10, Type: constant.ChannelTypeOpenAI, Key: "secret-a", Name: "provider-a",
		Weight: &weight, BaseURL: &baseURL, ModelMapping: &mapping, ParamOverride: &paramOverride,
		OtherSettings: `{"allow_service_tier":true,"upstream_model_update_last_check_time":10}`,
	}
	candidate := dto.AutoChannelCandidate{ChannelID: 10, Model: "physical", TargetProtocol: dto.AutoTargetResponses}
	capabilities := &model.ResolvedModelCapabilities{
		Digest: strings.Repeat("a", 64),
		Capabilities: model.ModelCapabilities{
			Protocols: []string{dto.AutoTargetResponses}, Reasoning: true,
			ThinkingModes: []string{routeplan.ThinkingEnabled, routeplan.ThinkingDisabled},
			EffortLevels:  []string{routeplan.EffortLow, routeplan.EffortHigh},
		},
	}
	requirements := routeplan.Requirements{ThinkingMode: routeplan.ThinkingEnabled, ResolvedEffort: routeplan.EffortHigh}

	first, err := ResolveAutoCandidateProfileSpec(physical, candidate, requirements, capabilities, "probe-suite-v1")
	require.NoError(t, err)
	assert.Positive(t, first.ProfileID)
	assert.Positive(t, first.ProfileRevision)
	assert.Len(t, first.IdentityHash, 64)
	assert.Len(t, first.RevisionHash, 64)

	physical.Key = "secret-b"
	physical.Name = "renamed"
	changedRemark := "changed"
	changedWeight := uint(20)
	physical.Remark = &changedRemark
	physical.Weight = &changedWeight
	physical.OtherSettings = `{"allow_service_tier":true,"upstream_model_update_last_check_time":99}`
	operationalOnly, err := ResolveAutoCandidateProfileSpec(physical, candidate, requirements, capabilities, "probe-suite-v1")
	require.NoError(t, err)
	assert.Equal(t, first, operationalOnly)

	changedCapabilities := *capabilities
	changedCapabilities.Digest = strings.Repeat("b", 64)
	capabilityChange, err := ResolveAutoCandidateProfileSpec(physical, candidate, requirements, &changedCapabilities, "probe-suite-v1")
	require.NoError(t, err)
	assert.Equal(t, first.ProfileID, capabilityChange.ProfileID)
	assert.NotEqual(t, first.ProfileRevision, capabilityChange.ProfileRevision)

	changedOverride := `{"temperature":1}`
	physical.ParamOverride = &changedOverride
	executionChange, err := ResolveAutoCandidateProfileSpec(physical, candidate, requirements, capabilities, "probe-suite-v1")
	require.NoError(t, err)
	assert.Equal(t, first.ProfileID, executionChange.ProfileID)
	assert.NotEqual(t, first.ProfileRevision, executionChange.ProfileRevision)

	effortChange, err := ResolveAutoCandidateProfileSpec(physical, candidate,
		routeplan.Requirements{ThinkingMode: routeplan.ThinkingEnabled, ResolvedEffort: routeplan.EffortLow},
		capabilities, "probe-suite-v1")
	require.NoError(t, err)
	assert.NotEqual(t, first.ProfileID, effortChange.ProfileID)

	capabilities.Capabilities.Tools = true
	capabilities.Capabilities.RequiredToolChoice = true
	requiredChoice, err := ResolveAutoCandidateProfileSpec(physical, candidate,
		routeplan.Requirements{ThinkingMode: routeplan.ThinkingEnabled, ResolvedEffort: routeplan.EffortHigh, RequiredToolChoice: true},
		capabilities, "probe-suite-v1")
	require.NoError(t, err)
	assert.NotEqual(t, first.ProfileID, requiredChoice.ProfileID)
}

func TestResolveAutoCandidateProfileSpecCanonicalizesJSONConfiguration(t *testing.T) {
	firstMapping := `{ "b": 2, "a": 1 }`
	secondMapping := `{"a":1,"b":2}`
	physical := &model.Channel{Id: 10, Type: constant.ChannelTypeOpenAI, ModelMapping: &firstMapping}
	candidate := dto.AutoChannelCandidate{ChannelID: 10, Model: "physical", TargetProtocol: dto.AutoTargetOpenAIChat}
	capabilities := &model.ResolvedModelCapabilities{
		Digest:       strings.Repeat("a", 64),
		Capabilities: model.ModelCapabilities{Protocols: []string{dto.AutoTargetOpenAIChat}},
	}
	requirements := routeplan.Requirements{ThinkingMode: routeplan.ThinkingDisabled}

	first, err := ResolveAutoCandidateProfileSpec(physical, candidate, requirements, capabilities, "probe-suite-v1")
	require.NoError(t, err)
	physical.ModelMapping = &secondMapping
	second, err := ResolveAutoCandidateProfileSpec(physical, candidate, requirements, capabilities, "probe-suite-v1")
	require.NoError(t, err)
	assert.Equal(t, first, second)

	invalid := "not-json"
	physical.ModelMapping = &invalid
	_, err = ResolveAutoCandidateProfileSpec(physical, candidate, requirements, capabilities, "probe-suite-v1")
	assert.ErrorContains(t, err, "canonicalize model mapping")

	physical.ModelMapping = &secondMapping
	capabilities.Digest = "not-a-digest"
	_, err = ResolveAutoCandidateProfileSpec(physical, candidate, requirements, capabilities, "probe-suite-v1")
	assert.ErrorContains(t, err, "invalid capability digest")

	capabilities.Digest = strings.Repeat("a", 64)
	capabilities.Capabilities.Protocols = []string{dto.AutoTargetResponses}
	_, err = ResolveAutoCandidateProfileSpec(physical, candidate, requirements, capabilities, "probe-suite-v1")
	assert.ErrorContains(t, err, "target protocol is not declared")
}

func TestResolveAutoCandidateProfileSpecRejectsUndeclaredThinkingAndEffort(t *testing.T) {
	physical := &model.Channel{Id: 10, Type: constant.ChannelTypeOpenAI}
	candidate := dto.AutoChannelCandidate{ChannelID: 10, Model: "physical", TargetProtocol: dto.AutoTargetResponses}
	capabilities := &model.ResolvedModelCapabilities{
		Digest: strings.Repeat("a", 64),
		Capabilities: model.ModelCapabilities{
			Protocols: []string{dto.AutoTargetResponses}, Reasoning: true,
			ThinkingModes: []string{routeplan.ThinkingEnabled}, EffortLevels: []string{routeplan.EffortLow},
		},
	}

	_, err := ResolveAutoCandidateProfileSpec(physical, candidate,
		routeplan.Requirements{ThinkingMode: routeplan.ThinkingDisabled}, capabilities, "probe-suite-v1")
	assert.ErrorContains(t, err, "thinking mode is not declared")

	_, err = ResolveAutoCandidateProfileSpec(physical, candidate,
		routeplan.Requirements{ThinkingMode: routeplan.ThinkingEnabled, ResolvedEffort: routeplan.EffortHigh},
		capabilities, "probe-suite-v1")
	assert.ErrorContains(t, err, "effort is not declared")
}

func TestAutoCandidateProfileRequirementsSeparatesEffortProfiles(t *testing.T) {
	profiles, err := AutoCandidateProfileRequirements(model.ModelCapabilities{
		ContextWindowTokens: 100, MaxOutputTokens: 10,
		Protocols: []string{dto.AutoTargetResponses}, Reasoning: true,
		ThinkingModes: []string{routeplan.ThinkingDisabled, routeplan.ThinkingEnabled},
		EffortLevels:  []string{routeplan.EffortHigh, routeplan.EffortLow},
	})
	require.NoError(t, err)
	assert.Equal(t, []routeplan.Requirements{
		{ThinkingMode: routeplan.ThinkingEnabled, ResolvedEffort: routeplan.EffortLow, Reasoning: true},
		{ThinkingMode: routeplan.ThinkingEnabled, ResolvedEffort: routeplan.EffortHigh, Reasoning: true},
		{ThinkingMode: routeplan.ThinkingDisabled},
	}, profiles)

	profiles, err = AutoCandidateProfileRequirements(model.ModelCapabilities{
		ContextWindowTokens: 100, MaxOutputTokens: 10, Protocols: []string{dto.AutoTargetOpenAIChat},
	})
	require.NoError(t, err)
	assert.Equal(t, []routeplan.Requirements{{ThinkingMode: routeplan.ThinkingDisabled}}, profiles)
}

func TestAutoCandidateProfileRequirementsSeparatesRequiredToolChoice(t *testing.T) {
	profiles, err := AutoCandidateProfileRequirements(model.ModelCapabilities{
		ContextWindowTokens: 100, MaxOutputTokens: 10,
		Protocols: []string{dto.AutoTargetOpenAIChat}, Tools: true, RequiredToolChoice: true,
	})
	require.NoError(t, err)
	assert.Equal(t, []routeplan.Requirements{
		{ThinkingMode: routeplan.ThinkingDisabled},
		{ThinkingMode: routeplan.ThinkingDisabled, RequiredToolChoice: true},
	}, profiles)
}
