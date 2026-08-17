package service

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/service/routeplan"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestPlanAutoChannelSelectsEligiblePhysicalChannel(t *testing.T) {
	db := setupAutoChannelTestDB(t)
	physical := model.Channel{Id: 10, Type: constant.ChannelTypeOpenAI, Key: "key", Models: "upstream-a", Status: common.ChannelStatusEnabled}
	require.NoError(t, db.Create(&physical).Error)
	auto := autoChannelForTest(t, 100, []dto.AutoChannelCandidate{autoCandidateForTest("primary", 10, "upstream-a")})

	plan, err := PlanAutoChannel(
		context.Background(),
		auto,
		"coding-auto",
		"/v1/responses",
		&dto.OpenAIResponsesRequest{Model: "coding-auto"},
		"",
		routeplan.Requirements{InputTokens: 1_000, Streaming: true},
	)
	require.NoError(t, err)
	require.Len(t, plan.EligibleCandidates, 1)
	assert.Equal(t, "primary", plan.EligibleCandidates[0].CandidateID)
	assert.Equal(t, 10, plan.Selected.ChannelID)
	assert.Equal(t, "upstream-a", plan.Selected.Model)
	assert.Positive(t, plan.Selected.ProfileID)
	assert.Positive(t, plan.Selected.ProfileRevision)
}

func TestPlanAutoChannelRejectsMissingContractAtRuntime(t *testing.T) {
	db := setupAutoChannelTestDB(t)
	require.NoError(t, db.Create(&model.Channel{
		Id: 10, Type: constant.ChannelTypeOpenAI, Key: "key", Models: "upstream-a", Status: common.ChannelStatusEnabled,
	}).Error)
	auto := autoChannelForTest(t, 100, []dto.AutoChannelCandidate{autoCandidateForTest("primary", 10, "upstream-a")})
	settings := auto.GetOtherSettings()
	settings.Auto.Contract = nil
	auto.SetOtherSettings(settings)

	_, err := PlanAutoChannel(
		t.Context(), auto, "coding-auto", "/v1/responses",
		&dto.OpenAIResponsesRequest{Model: "coding-auto"}, "", routeplan.Requirements{},
	)

	require.ErrorIs(t, err, ErrInvalidAutoChannel)
	assert.Contains(t, err.Error(), "auto.contract is required")
}

func TestResolveAutoRouteRequirementsDoesNotDefaultWithoutContract(t *testing.T) {
	auto := &model.Channel{Type: constant.ChannelTypeAuto}
	auto.SetOtherSettings(dto.ChannelOtherSettings{Auto: &dto.AutoChannelConfig{}})

	resolved := ResolveAutoRouteRequirements(auto, routeplan.Requirements{})
	assert.Empty(t, resolved.ThinkingMode)
	assert.Empty(t, resolved.ResolvedEffort)
}

func TestPlanAutoChannelFailsClosedOnMissingCertificationEvidence(t *testing.T) {
	tests := []struct {
		name   string
		remove func(*testing.T, *gorm.DB)
		reason routeplan.ReasonCode
	}{
		{
			name: "profile",
			remove: func(t *testing.T, db *gorm.DB) {
				require.NoError(t, db.Where("channel_id = ?", 10).Delete(&model.AutoCandidateCertification{}).Error)
			},
			reason: routeplan.ReasonProfileMissing,
		},
		{
			name: "context capacity",
			remove: func(t *testing.T, db *gorm.DB) {
				require.NoError(t, db.Where("channel_id = ?", 10).Delete(&model.AutoCandidateContextCapacity{}).Error)
			},
			reason: routeplan.ReasonContextEvidenceMissing,
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			db := setupAutoChannelTestDB(t)
			require.NoError(t, db.Create(&model.Channel{
				Id: 10, Type: constant.ChannelTypeOpenAI, Key: "key", Models: "upstream-a", Status: common.ChannelStatusEnabled,
			}).Error)
			auto := autoChannelForTest(t, 100, []dto.AutoChannelCandidate{autoCandidateForTest("primary", 10, "upstream-a")})
			test.remove(t, db)

			plan, err := PlanAutoChannel(
				t.Context(), auto, "coding-auto", "/v1/responses",
				&dto.OpenAIResponsesRequest{Model: "coding-auto"}, "", routeplan.Requirements{},
			)

			assert.ErrorIs(t, err, routeplan.ErrNoEligibleCandidate)
			require.Len(t, plan.Rejections, 1)
			assert.Contains(t, plan.Rejections[0].Reasons, test.reason)
		})
	}
}

func TestPlanAutoChannelCapsContextAtCertifiedWindow(t *testing.T) {
	db := setupAutoChannelTestDB(t)
	require.NoError(t, db.Create(&model.Channel{
		Id: 10, Type: constant.ChannelTypeOpenAI, Key: "key", Models: "upstream-a", Status: common.ChannelStatusEnabled,
	}).Error)
	auto := autoChannelForTest(t, 100, []dto.AutoChannelCandidate{autoCandidateForTest("primary", 10, "upstream-a")})
	capabilities, err := model.ResolveModelCapabilities("upstream-a")
	require.NoError(t, err)
	require.NotNil(t, capabilities)
	settings := auto.GetOtherSettings()
	settings.Auto.Contract.ContextWindowTokens = capabilities.Capabilities.ContextWindowTokens + 1
	auto.SetOtherSettings(settings)

	plan, err := PlanAutoChannel(
		t.Context(), auto, "coding-auto", "/v1/responses",
		&dto.OpenAIResponsesRequest{Model: "coding-auto"}, "",
		routeplan.Requirements{InputTokens: capabilities.Capabilities.ContextWindowTokens + 1},
	)

	assert.ErrorIs(t, err, routeplan.ErrNoEligibleCandidate)
	require.Len(t, plan.Rejections, 1)
	assert.Contains(t, plan.Rejections[0].Reasons, routeplan.ReasonContextTooLarge)
}

func TestPlanAutoChannelEnforcesRolloutCohort(t *testing.T) {
	db := setupAutoChannelTestDB(t)
	require.NoError(t, db.Create(&model.Channel{Id: 10, Type: constant.ChannelTypeOpenAI, Key: "key", Models: "upstream-a", Status: common.ChannelStatusEnabled}).Error)
	auto := autoChannelForTest(t, 100, []dto.AutoChannelCandidate{autoCandidateForTest("primary", 10, "upstream-a")})
	settings := auto.GetOtherSettings()
	settings.Auto.Rollout = &dto.AutoRouteRollout{Groups: []string{"canary"}, TokenIDs: []int{7}}
	auto.SetOtherSettings(settings)

	_, err := PlanAutoChannelForSubject(context.Background(), auto, "coding-auto", "/v1/responses",
		&dto.OpenAIResponsesRequest{Model: "coding-auto"}, "", routeplan.Requirements{},
		&AutoRouteSubject{Group: "general", TokenID: 7})
	assert.ErrorIs(t, err, ErrAutoRouteRolloutDenied)

	plan, err := PlanAutoChannelForSubject(context.Background(), auto, "coding-auto", "/v1/responses",
		&dto.OpenAIResponsesRequest{Model: "coding-auto"}, "", routeplan.Requirements{},
		&AutoRouteSubject{Group: "canary", TokenID: 7})
	require.NoError(t, err)
	assert.Equal(t, "primary", plan.EligibleCandidates[0].CandidateID)
}

func TestPlanAutoChannelSkipsDisabledDefault(t *testing.T) {
	db := setupAutoChannelTestDB(t)
	require.NoError(t, db.Create(&[]model.Channel{
		{Id: 10, Type: constant.ChannelTypeOpenAI, Key: "key-a", Models: "upstream-a", Status: common.ChannelStatusManuallyDisabled},
		{Id: 20, Type: constant.ChannelTypeOpenAI, Key: "key-b", Models: "upstream-b", Status: common.ChannelStatusEnabled},
	}).Error)
	auto := autoChannelForTest(t, 100, []dto.AutoChannelCandidate{
		autoCandidateForTest("primary", 10, "upstream-a"),
		autoCandidateForTest("fallback", 20, "upstream-b"),
	})

	plan, err := PlanAutoChannel(
		context.Background(),
		auto,
		"coding-auto",
		"/v1/responses",
		&dto.OpenAIResponsesRequest{Model: "coding-auto"},
		"",
		routeplan.Requirements{},
	)
	require.NoError(t, err)
	assert.Equal(t, "fallback", plan.EligibleCandidates[0].CandidateID)
	require.Len(t, plan.Rejections, 1)
	assert.Contains(t, plan.Rejections[0].Reasons, routeplan.ReasonUnavailable)
}

func TestPlanAutoChannelFallsBackWhenCandidateLacksRequiredToolChoice(t *testing.T) {
	db := setupAutoChannelTestDB(t)
	require.NoError(t, db.Create(&[]model.Channel{
		{Id: 10, Type: constant.ChannelTypeOpenAI, Key: "key-a", Models: "upstream-a", Status: common.ChannelStatusEnabled},
		{Id: 20, Type: constant.ChannelTypeOpenAI, Key: "key-b", Models: "upstream-b", Status: common.ChannelStatusEnabled},
	}).Error)
	requiredCapabilities := model.JSONValue(`{"context_window_tokens":200000,"max_output_tokens":32000,"protocols":["openai-responses"],"thinking_modes":["enabled","disabled"],"effort_levels":["low","medium","high","xhigh","max"],"tools":true,"required_tool_choice":true,"reasoning":true,"streaming":true}`)
	require.NoError(t, db.Create(&model.Model{
		ModelName: "upstream-b", NameRule: model.NameRuleExact, Capabilities: requiredCapabilities, Status: 1,
	}).Error)
	auto := autoChannelForTest(t, 100, []dto.AutoChannelCandidate{
		autoCandidateForTest("primary", 10, "upstream-a"),
		autoCandidateForTest("fallback", 20, "upstream-b"),
	})
	settings := auto.GetOtherSettings()
	settings.Auto.Contract.SupportsRequiredToolChoice = true
	auto.SetOtherSettings(settings)

	plan, err := PlanAutoChannel(t.Context(), auto, "coding-auto", "/v1/responses",
		&dto.OpenAIResponsesRequest{Model: "coding-auto"}, "",
		routeplan.Requirements{ThinkingMode: routeplan.ThinkingDisabled, Tools: true, RequiredToolChoice: true})

	require.NoError(t, err)
	assert.Equal(t, "fallback", plan.Selected.CandidateID)
	require.Len(t, plan.Rejections, 1)
	assert.Contains(t, plan.Rejections[0].Reasons, routeplan.ReasonRequiredToolChoiceUnsupported)
}

func TestPlanAutoChannelRejectsProtocolMissingFromModelCapabilities(t *testing.T) {
	db := setupAutoChannelTestDB(t)
	require.NoError(t, db.Create(&model.Channel{
		Id: 10, Type: constant.ChannelTypeOpenAI, Key: "key", Models: "protocol-limited", Status: common.ChannelStatusEnabled,
	}).Error)
	capabilities := model.JSONValue(`{"context_window_tokens":200000,"max_output_tokens":32000,"protocols":["openai-chat"]}`)
	require.NoError(t, db.Create(&model.Model{
		ModelName: "protocol-limited", NameRule: model.NameRuleExact, Capabilities: capabilities, Status: 1,
	}).Error)
	auto := autoChannelForTest(t, 100, []dto.AutoChannelCandidate{
		autoCandidateForTest("limited", 10, "protocol-limited"),
	})

	plan, err := PlanAutoChannel(context.Background(), auto, "coding-auto", "/v1/responses",
		&dto.OpenAIResponsesRequest{Model: "coding-auto"}, "", routeplan.Requirements{})

	assert.ErrorIs(t, err, routeplan.ErrNoEligibleCandidate)
	require.Len(t, plan.Rejections, 1)
	assert.Contains(t, plan.Rejections[0].Reasons, routeplan.ReasonIncompatibleProtocol)
}

func TestPlanAutoChannelRetainsEligibleSessionCandidate(t *testing.T) {
	db := setupAutoChannelTestDB(t)
	require.NoError(t, db.Create(&[]model.Channel{
		{Id: 10, Type: constant.ChannelTypeOpenAI, Key: "key-a", Models: "upstream-a", Status: common.ChannelStatusEnabled},
		{Id: 20, Type: constant.ChannelTypeOpenAI, Key: "key-b", Models: "upstream-b", Status: common.ChannelStatusEnabled},
	}).Error)
	auto := autoChannelForTest(t, 100, []dto.AutoChannelCandidate{
		autoCandidateForTest("primary", 10, "upstream-a"),
		autoCandidateForTest("session", 20, "upstream-b"),
	})

	plan, err := PlanAutoChannelForSubject(context.Background(), auto, "coding-auto", "/v1/responses",
		&dto.OpenAIResponsesRequest{Model: "coding-auto"}, "", routeplan.Requirements{},
		&AutoRouteSubject{Group: "default", TokenID: 7, AffinityCandidate: "session"})

	require.NoError(t, err)
	assert.Equal(t, "session", plan.EligibleCandidates[0].CandidateID)
	assert.Empty(t, plan.PreferredCandidate)
	assert.Equal(t, routeplan.ReasonSemanticRouter, plan.Reason)

	continuationPlan, err := PlanAutoChannelForSubject(context.Background(), auto, "coding-auto", "/v1/responses",
		&dto.OpenAIResponsesRequest{Model: "coding-auto"}, "", routeplan.Requirements{ToolContinuation: true},
		&AutoRouteSubject{Group: "default", TokenID: 7, AffinityCandidate: "session"})
	require.NoError(t, err)
	assert.Equal(t, "session", continuationPlan.PreferredCandidate)
	assert.Equal(t, routeplan.DeterministicPlannerVersion, continuationPlan.Planner)
	assert.Equal(t, routeplan.ReasonAffinityRetained, continuationPlan.Reason)
}

func TestPlanAutoChannelFiltersKnownOpenCircuitBeforeSelection(t *testing.T) {
	db := setupAutoChannelTestDB(t)
	require.NoError(t, db.AutoMigrate(&model.AutoCandidateHealthState{}))
	require.NoError(t, db.Create(&[]model.Channel{
		{Id: 10, Type: constant.ChannelTypeOpenAI, Key: "key-a", Models: "upstream-a", Status: common.ChannelStatusEnabled},
		{Id: 20, Type: constant.ChannelTypeOpenAI, Key: "key-b", Models: "upstream-b", Status: common.ChannelStatusEnabled},
	}).Error)
	require.NoError(t, db.Create(&model.AutoCandidateHealthState{
		ChannelId: 10, State: model.AutoCandidateHealthOpen, OpenUntil: common.GetTimestamp() + 60,
		CreatedAt: common.GetTimestamp(), UpdatedAt: common.GetTimestamp(),
	}).Error)
	previousEnabled := common.AutoCandidateHealthEnabled
	common.AutoCandidateHealthEnabled = true
	t.Cleanup(func() { common.AutoCandidateHealthEnabled = previousEnabled })
	auto := autoChannelForTest(t, 100, []dto.AutoChannelCandidate{
		autoCandidateForTest("primary", 10, "upstream-a"),
		autoCandidateForTest("fallback", 20, "upstream-b"),
	})

	plan, err := PlanAutoChannel(context.Background(), auto, "coding-auto", "/v1/responses",
		&dto.OpenAIResponsesRequest{Model: "coding-auto"}, "", routeplan.Requirements{})

	require.NoError(t, err)
	assert.Equal(t, "fallback", plan.EligibleCandidates[0].CandidateID)
	require.Len(t, plan.Rejections, 1)
	assert.Contains(t, plan.Rejections[0].Reasons, routeplan.ReasonCircuitOpen)
}

func TestPlanAutoChannelRejectsRecursiveTarget(t *testing.T) {
	db := setupAutoChannelTestDB(t)
	auto := autoChannelForTest(t, 100, []dto.AutoChannelCandidate{autoCandidateForTest("self", 100, "coding-auto")})
	require.NoError(t, db.Create(auto).Error)

	_, err := PlanAutoChannel(
		context.Background(),
		auto,
		"coding-auto",
		"/v1/responses",
		&dto.OpenAIResponsesRequest{Model: "coding-auto"},
		"",
		routeplan.Requirements{},
	)
	assert.ErrorIs(t, err, routeplan.ErrNoEligibleCandidate)
}

func TestPlanAutoChannelUsesConfiguredManagedSessionPrivacy(t *testing.T) {
	db := setupAutoChannelTestDB(t)
	physical := model.Channel{Id: 10, Type: constant.ChannelTypeAnthropic, Key: "key", Models: "managed-model", Status: common.ChannelStatusEnabled}
	require.NoError(t, db.Create(&physical).Error)
	candidate := autoCandidateForTest("managed", 10, "managed-model")
	candidate.TargetProtocol = dto.AutoTargetClaude
	candidate.ZeroDataRetention = false
	candidate.ManagedSession = true
	auto := autoChannelForTest(t, 100, []dto.AutoChannelCandidate{candidate})
	settings := auto.GetOtherSettings()
	settings.Auto.PrivacyMode = dto.AutoPrivacyManagedSession
	auto.SetOtherSettings(settings)

	plan, err := PlanAutoChannel(
		context.Background(),
		auto,
		"coding-auto",
		"/v1/messages",
		&dto.ClaudeRequest{Model: "coding-auto"},
		"",
		routeplan.Requirements{},
	)

	require.NoError(t, err)
	assert.Equal(t, "managed", plan.EligibleCandidates[0].CandidateID)
}

func TestPlanAutoChannelKillSwitchFailsClosedBeforeRouting(t *testing.T) {
	previous := common.AutoRouteKillSwitch
	common.AutoRouteKillSwitch = true
	t.Cleanup(func() { common.AutoRouteKillSwitch = previous })

	plan, err := PlanAutoChannel(context.Background(), nil, "coding-auto", "/v1/responses", nil, "", routeplan.Requirements{})

	assert.ErrorIs(t, err, ErrAutoRouteDisabled)
	assert.Equal(t, "coding-auto", plan.VirtualModel)
}

func setupAutoChannelTestDB(t *testing.T) *gorm.DB {
	t.Helper()
	originalDB := model.DB
	originalCache := common.MemoryCacheEnabled
	db, err := gorm.Open(sqlite.Open("file:"+t.Name()+"?mode=memory&cache=shared"), &gorm.Config{})
	require.NoError(t, err)
	model.DB = db
	common.MemoryCacheEnabled = false
	t.Cleanup(func() {
		model.DB = originalDB
		common.MemoryCacheEnabled = originalCache
		sqlDB, dbErr := db.DB()
		if dbErr == nil {
			require.NoError(t, sqlDB.Close())
		}
	})
	require.NoError(t, db.AutoMigrate(
		&model.Channel{}, &model.Model{}, &model.AutoCandidateCertification{}, &model.AutoCandidateContextCapacity{},
	))
	capabilities := model.JSONValue(`{"context_window_tokens":200000,"max_output_tokens":32000,"protocols":["openai-chat","openai-responses","anthropic-messages"],"thinking_modes":["enabled","disabled"],"effort_levels":["low","medium","high","xhigh","max"],"tools":true,"parallel_tools":true,"structured_output":true,"reasoning":true,"streaming":true,"cache_read":true,"cache_write_5m":true,"cache_write_1h":true}`)
	require.NoError(t, db.Create(&[]model.Model{
		{ModelName: "upstream-", NameRule: model.NameRulePrefix, Capabilities: capabilities, Status: 1},
		{ModelName: "managed-model", NameRule: model.NameRuleExact, Capabilities: capabilities, Status: 1},
		{ModelName: "coding-auto", NameRule: model.NameRuleExact, Capabilities: capabilities, Status: 1},
	}).Error)
	require.NoError(t, db.Create(&model.Channel{
		Id: 999_999, Type: constant.ChannelTypeOpenAI, Key: "router-key", Models: "vsr-auto", Status: common.ChannelStatusEnabled,
	}).Error)
	return db
}

func autoChannelForTest(t *testing.T, id int, candidates []dto.AutoChannelCandidate) *model.Channel {
	t.Helper()
	auto := &model.Channel{
		Id:     id,
		Type:   constant.ChannelTypeAuto,
		Models: "coding-auto",
		Status: common.ChannelStatusEnabled,
	}
	auto.SetOtherSettings(dto.ChannelOtherSettings{Auto: &dto.AutoChannelConfig{
		DefaultCandidate: candidates[0].ID,
		Contract: &dto.AutoVirtualModelContract{
			ContextWindowTokens:   200_000,
			MaxOutputTokens:       32_000,
			ThinkingModes:         []string{dto.AutoThinkingModeEnabled, dto.AutoThinkingModeDisabled},
			EffortLevels:          []string{"low", "medium", "high", "xhigh", "max"},
			DefaultThinkingMode:   dto.AutoThinkingModeEnabled,
			DefaultEffort:         "high",
			SupportsTools:         true,
			SupportsParallelTools: true,
			SupportsStructured:    true,
			SupportsStreaming:     true,
			SupportsCacheRead:     true,
			SupportsCacheWrite5m:  true,
			SupportsCacheWrite1h:  true,
		},
		Candidates: candidates,
		Router: &dto.AutoRouterTarget{
			ChannelID: 999_999, Model: "vsr-auto", TargetProtocol: dto.AutoTargetOpenAIChat,
		},
	}})
	checkedAt := common.GetTimestamp()
	for _, candidate := range candidates {
		physical, err := model.GetChannelById(candidate.ChannelID, true)
		if err != nil || physical == nil || physical.Type == constant.ChannelTypeAuto {
			continue
		}
		capabilities, err := model.ResolveModelCapabilities(candidate.Model)
		require.NoError(t, err)
		require.NotNil(t, capabilities)
		if !slices.Contains(capabilities.Capabilities.Protocols, candidate.TargetProtocol) {
			continue
		}
		profiles, err := AutoCandidateProfileRequirements(capabilities.Capabilities)
		require.NoError(t, err)
		for profileIndex, requirements := range profiles {
			spec, err := ResolveAutoCandidateProfileSpec(
				physical, candidate, requirements, capabilities, AutoCandidateProfileProbeSuiteRevision,
			)
			require.NoError(t, err)
			require.NoError(t, model.CreateAutoCandidateCertification(t.Context(), &model.AutoCandidateCertification{
				ProbeId:      fmt.Sprintf("test-profile-%s-%d", candidate.ID, profileIndex),
				IdentityHash: spec.IdentityHash, RevisionHash: spec.RevisionHash,
				ProfileId: spec.ProfileID, ProfileRevision: spec.ProfileRevision,
				ChannelId: spec.ChannelID, PhysicalModel: spec.PhysicalModel,
				TargetProtocol: spec.TargetProtocol, TargetDialect: spec.TargetDialect,
				ThinkingMode: spec.ThinkingMode, ResolvedEffort: spec.ResolvedEffort,
				ProbeSuiteRevision: spec.ProbeSuiteRevision, CapabilityRevision: spec.CapabilityRevision,
				ExecutionRevision: spec.ExecutionRevision, Status: model.AutoCandidateCertificationEligible,
				EvidenceHash: strings.Repeat("a", 64), CheckedAt: checkedAt, ExpiresAt: checkedAt + 86_400,
			}))
			capacitySpec, err := ResolveAutoCandidateContextCapacitySpec(
				spec, capabilities.Capabilities.ContextWindowTokens, AutoCandidateContextCapacityProbeRevision,
			)
			require.NoError(t, err)
			require.NoError(t, model.CreateAutoCandidateContextCapacity(t.Context(), &model.AutoCandidateContextCapacity{
				ProbeId:      "test-capacity-" + candidate.ID,
				IdentityHash: capacitySpec.IdentityHash, RevisionHash: capacitySpec.RevisionHash,
				ChannelId: capacitySpec.ChannelID, PhysicalModel: capacitySpec.PhysicalModel,
				TargetProtocol: capacitySpec.TargetProtocol, TargetDialect: capacitySpec.TargetDialect,
				CapabilityRevision: capacitySpec.CapabilityRevision, ExecutionRevision: capacitySpec.ExecutionRevision,
				CapacityProbeRevision: capacitySpec.CapacityProbeRevision,
				ClaimedContextTokens:  capacitySpec.ClaimedContextTokens,
				ProbeTargetTokens:     capacitySpec.ClaimedContextTokens,
				VerifiedContextTokens: capacitySpec.ClaimedContextTokens,
				VerificationLevel:     model.AutoCandidateContextVerificationClaimedWindow,
				EvidenceHash:          strings.Repeat("b", 64), CheckedAt: checkedAt, ExpiresAt: checkedAt + 86_400,
			}))
		}
	}
	return auto
}

func autoCandidateForTest(id string, channelID int, modelName string) dto.AutoChannelCandidate {
	return dto.AutoChannelCandidate{
		ID:                id,
		ChannelID:         channelID,
		Model:             modelName,
		TargetProtocol:    dto.AutoTargetResponses,
		ZeroDataRetention: true,
	}
}
