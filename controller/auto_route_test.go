package controller

import (
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/relayconvert/canonical"
	relaytypes "github.com/QuantumNous/new-api/relaykit/types"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/service/routeplan"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/alicebob/miniredis/v2"
	"github.com/gin-gonic/gin"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestAutoRouteResolvesPhysicalChannelAndModelMapping(t *testing.T) {
	savedRatios := ratio_setting.ModelRatio2JSONString()
	t.Cleanup(func() {
		require.NoError(t, ratio_setting.UpdateModelRatioByJSONString(savedRatios))
	})
	ratios := ratio_setting.GetModelRatioCopy()
	ratios["upstream-model"] = 1
	ratios["upstream-choice"] = 2
	ratioJSON, err := common.Marshal(ratios)
	require.NoError(t, err)
	require.NoError(t, ratio_setting.UpdateModelRatioByJSONString(string(ratioJSON)))

	router := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, "/v1/chat/completions", r.URL.Path)
		assert.Equal(t, routeplan.AutoControlVersion, r.Header.Get(routeplan.AutoSelectionOnlyHeader))
		assert.Equal(t, "primary,semantic-choice", r.Header.Get(routeplan.AutoAllowedModelsHeader))
		body, err := io.ReadAll(r.Body)
		require.NoError(t, err)
		var selection map[string]any
		require.NoError(t, common.Unmarshal(body, &selection))
		assert.Equal(t, "vsr-auto", selection["model"])
		query := selection["messages"].([]any)[0].(map[string]any)["content"]
		assert.Contains(t, fmt.Sprint(query), "write code")
		assert.NotContains(t, fmt.Sprint(query), "canonical-routing-view")
		views := selection["_auto_routing_views"].(map[string]any)
		assert.Contains(t, fmt.Sprint(views["task"]), "write code")
		assert.NotContains(t, views, "current")
		assert.NotContains(t, selection, "input")
		facts := selection["_auto_selection_facts"].(map[string]any)
		assert.Equal(t, routeplan.SelectionFactsVersion, facts["version"])
		assert.NotEmpty(t, facts["revision"])
		candidates := facts["candidates"].([]any)
		require.Len(t, candidates, 2)
		var pricingVersion any
		for _, rawCandidate := range candidates {
			candidate := rawCandidate.(map[string]any)
			assert.Contains(t, []any{"primary", "semantic-choice"}, candidate["candidate_id"])
			assert.Greater(t, candidate["profile_id"].(float64), float64(0))
			assert.Greater(t, candidate["profile_revision"].(float64), float64(0))
			assert.NotEmpty(t, candidate["pricing_version"])
			if pricingVersion == nil {
				pricingVersion = candidate["pricing_version"]
			}
			assert.Equal(t, pricingVersion, candidate["pricing_version"])
			assert.Greater(t, candidate["supplier_estimated_cost_microusd"].(float64), float64(0))
		}
		assert.NotContains(t, string(body), "upstream-model")
		assert.NotContains(t, string(body), "upstream-choice")
		assert.NotContains(t, string(body), "secret")
		assert.NotContains(t, string(body), "fallback")
		w.Header().Set("x-vsr-selection-only", "v1")
		w.Header().Set("x-vsr-selected-model", "semantic-choice")
		w.Header().Set("x-vsr-routing-latency-ms", "37")
		w.WriteHeader(http.StatusOK)
		_, err = w.Write([]byte(`{"version":"v1","selected_model":"semantic-choice","candidates":[{"model":"semantic-choice","score":0.8},{"model":"primary","score":0.4}]}`))
		require.NoError(t, err)
	}))
	t.Cleanup(router.Close)
	originalDB := model.DB
	originalCache := common.MemoryCacheEnabled
	db, err := gorm.Open(sqlite.Open("file:controller_auto_route?mode=memory&cache=shared"), &gorm.Config{})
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
	require.NoError(t, db.Create(&model.Model{
		ModelName: "upstream-", NameRule: model.NameRulePrefix, Status: 1,
		Capabilities: model.JSONValue(`{"context_window_tokens":200000,"max_output_tokens":32000,"protocols":["openai-responses"],"thinking_modes":["enabled","disabled"],"effort_levels":["low","medium","high","xhigh","max"],"reasoning":true,"streaming":true}`),
	}).Error)

	physical := []model.Channel{
		{Id: 10, Type: constant.ChannelTypeOpenAI, Key: "secret", Models: "upstream-model", Status: common.ChannelStatusEnabled},
		{Id: 20, Type: constant.ChannelTypeOpenAI, Key: "fallback", Models: "upstream-choice", Status: common.ChannelStatusEnabled},
		{Id: 11, Type: constant.ChannelTypeOpenAI, Key: "router", Models: "vsr-auto", BaseURL: &router.URL, Status: common.ChannelStatusEnabled},
	}
	require.NoError(t, db.Create(&physical).Error)
	auto := model.Channel{Id: 100, Type: constant.ChannelTypeAuto, Models: "coding-auto", Status: common.ChannelStatusEnabled}
	auto.SetOtherSettings(dto.ChannelOtherSettings{Auto: &dto.AutoChannelConfig{
		DefaultCandidate: "primary",
		Contract: &dto.AutoVirtualModelContract{
			ContextWindowTokens: 200_000,
			MaxOutputTokens:     32_000,
			ThinkingModes:       []string{dto.AutoThinkingModeEnabled, dto.AutoThinkingModeDisabled},
			EffortLevels:        []string{"low", "medium", "high", "xhigh", "max"},
			DefaultThinkingMode: dto.AutoThinkingModeEnabled,
			DefaultEffort:       "high",
			SupportsStreaming:   true,
		},
		Router: &dto.AutoRouterTarget{ChannelID: 11, Model: "vsr-auto", TargetProtocol: dto.AutoTargetOpenAIChat},
		Candidates: []dto.AutoChannelCandidate{{
			ID:                "primary",
			ChannelID:         10,
			Model:             "upstream-model",
			TargetProtocol:    dto.AutoTargetResponses,
			ZeroDataRetention: true,
		}, {
			ID:                "semantic-choice",
			ChannelID:         20,
			Model:             "upstream-choice",
			TargetProtocol:    dto.AutoTargetResponses,
			ZeroDataRetention: true,
		}},
	}})
	require.NoError(t, db.Create(&auto).Error)
	checkedAt := common.GetTimestamp()
	for index, candidate := range auto.GetOtherSettings().Auto.Candidates {
		capabilities, resolveErr := model.ResolveModelCapabilities(candidate.Model)
		require.NoError(t, resolveErr)
		profile, resolveErr := service.ResolveAutoCandidateProfileSpec(
			&physical[index], candidate,
			routeplan.Requirements{ThinkingMode: routeplan.ThinkingEnabled, ResolvedEffort: routeplan.EffortHigh},
			capabilities, service.AutoCandidateProfileProbeSuiteRevision,
		)
		require.NoError(t, resolveErr)
		require.NoError(t, model.CreateAutoCandidateCertification(t.Context(), &model.AutoCandidateCertification{
			ProbeId:      "auto-route-profile-" + candidate.ID,
			IdentityHash: profile.IdentityHash, RevisionHash: profile.RevisionHash,
			ProfileId: profile.ProfileID, ProfileRevision: profile.ProfileRevision,
			ChannelId: profile.ChannelID, PhysicalModel: profile.PhysicalModel,
			TargetProtocol: profile.TargetProtocol, TargetDialect: profile.TargetDialect,
			ThinkingMode: profile.ThinkingMode, ResolvedEffort: profile.ResolvedEffort,
			ProbeSuiteRevision: profile.ProbeSuiteRevision, CapabilityRevision: profile.CapabilityRevision,
			ExecutionRevision: profile.ExecutionRevision, Status: model.AutoCandidateCertificationEligible,
			EvidenceHash: strings.Repeat("a", 64), CheckedAt: checkedAt, ExpiresAt: checkedAt + 86_400,
		}))
		capacity, resolveErr := service.ResolveAutoCandidateContextCapacitySpec(
			profile, capabilities.Capabilities.ContextWindowTokens, service.AutoCandidateContextCapacityProbeRevision,
		)
		require.NoError(t, resolveErr)
		require.NoError(t, model.CreateAutoCandidateContextCapacity(t.Context(), &model.AutoCandidateContextCapacity{
			ProbeId:      "auto-route-capacity-" + candidate.ID,
			IdentityHash: capacity.IdentityHash, RevisionHash: capacity.RevisionHash,
			ChannelId: capacity.ChannelID, PhysicalModel: capacity.PhysicalModel,
			TargetProtocol: capacity.TargetProtocol, TargetDialect: capacity.TargetDialect,
			CapabilityRevision: capacity.CapabilityRevision, ExecutionRevision: capacity.ExecutionRevision,
			CapacityProbeRevision: capacity.CapacityProbeRevision, ClaimedContextTokens: capacity.ClaimedContextTokens,
			ProbeTargetTokens: 32_768, VerifiedContextTokens: capacity.ClaimedContextTokens,
			VerificationLevel: model.AutoCandidateContextVerificationClaimedWindow,
			EvidenceHash:      strings.Repeat("b", 64), CheckedAt: checkedAt, ExpiresAt: checkedAt + 86_400,
		}))
	}

	ctx, _ := gin.CreateTestContext(httptest.NewRecorder())
	ctx.Request = httptest.NewRequest("POST", "/v1/responses", strings.NewReader(`{"model":"coding-auto","input":"write code"}`))
	common.SetContextKey(ctx, constant.ContextKeyChannelId, auto.Id)
	common.SetContextKey(ctx, constant.ContextKeyChannelType, auto.Type)
	common.SetContextKey(ctx, constant.ContextKeyOriginalModel, "coding-auto")
	request := &dto.OpenAIResponsesRequest{Model: "coding-auto", Input: []byte(`"write code"`)}

	info := &relaycommon.RelayInfo{RelayFormat: relaytypes.RelayFormatOpenAIResponses, IsStream: true}
	routeErr := prepareAutoRoutePlan(ctx, info, request, &relaytypes.TokenCountMeta{}, 1_000)
	require.Nil(t, routeErr)
	record, ok := common.GetContextKeyType[routeplan.AuditRecord](ctx, constant.ContextKeyAutoRoutePlan)
	require.True(t, ok)
	assert.Equal(t, 20, record.Plan.Selected.ChannelID)
	require.Len(t, record.Plan.Fallbacks, 1)
	assert.Equal(t, 10, record.Plan.Fallbacks[0].ChannelID)
	assert.True(t, record.Plan.Switched)
	require.NotNil(t, record.RouteTotalLatencyMS)
	assert.Equal(t, int64(37), *record.RouteTotalLatencyMS)
	require.NotNil(t, record.SelectionLatencyMS)
	assert.GreaterOrEqual(t, *record.SelectionLatencyMS, int64(0))

	channel, apiErr := getChannel(ctx, &relaycommon.RelayInfo{OriginModelName: "coding-auto"}, &service.RetryParam{})
	require.Nil(t, apiErr)
	assert.Equal(t, 20, channel.Id)
	assert.JSONEq(t, `{"coding-auto":"upstream-choice"}`, common.GetContextKeyString(ctx, constant.ContextKeyChannelModelMapping))
	assert.Empty(t, info.RequestAttempts)
	assert.Equal(t, "coding-auto", request.Model)
}

func TestAutoSelectionFactsAreProtocolInvariantAndDoNotLeakTargets(t *testing.T) {
	observedP95TPOTMicros := int64(20_000)
	facts := routeplan.SelectionFacts{
		Version: routeplan.SelectionFactsVersion, Revision: "candidate-config-v1",
		Candidates: []routeplan.CandidateSelectionFacts{
			{CandidateID: "fast", ObservedP95TPOTMicros: &observedP95TPOTMicros},
			{CandidateID: "quality"},
		},
	}
	views := canonical.RoutingViews{Schema: "canonical-v1", Revision: "canonical-revision"}

	chatBody, err := encodeAutoSelectionRequest(dto.AutoTargetOpenAIChat, "router-model", "current task", views, facts)
	require.NoError(t, err)
	responsesBody, err := encodeAutoSelectionRequest(dto.AutoTargetResponses, "router-model", "current task", views, facts)
	require.NoError(t, err)

	var chat, responses map[string]any
	require.NoError(t, common.Unmarshal(chatBody, &chat))
	require.NoError(t, common.Unmarshal(responsesBody, &responses))
	assert.Equal(t, chat["_auto_selection_facts"], responses["_auto_selection_facts"])
	assert.Equal(t, chat["_auto_routing_views"], responses["_auto_routing_views"])
	selectionFacts, ok := chat["_auto_selection_facts"].(map[string]any)
	require.True(t, ok)
	assert.Equal(t, "v2", selectionFacts["version"])
	candidates, ok := selectionFacts["candidates"].([]any)
	require.True(t, ok)
	require.Len(t, candidates, 2)
	fast, ok := candidates[0].(map[string]any)
	require.True(t, ok)
	quality, ok := candidates[1].(map[string]any)
	require.True(t, ok)
	assert.Equal(t, float64(observedP95TPOTMicros), fast["observed_p95_tpot_micros"])
	assert.Contains(t, quality, "observed_p95_tpot_micros")
	assert.Nil(t, quality["observed_p95_tpot_micros"])
	assert.NotContains(t, string(chatBody), "physical-model")
	assert.NotContains(t, string(chatBody), "channel_id")
	assert.NotContains(t, string(chatBody), "api_key")
	assert.NotContains(t, string(responsesBody), "physical-model")
	assert.NotContains(t, string(responsesBody), "channel_id")
	assert.NotContains(t, string(responsesBody), "api_key")
}

func TestAutoRouteAdvancesCandidateAfterRouteIneligibleWithoutConsumingRetry(t *testing.T) {
	originalDB := model.DB
	originalCache := common.MemoryCacheEnabled
	db, err := gorm.Open(sqlite.Open("file:controller_auto_route_advance?mode=memory&cache=shared"), &gorm.Config{})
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
	require.NoError(t, db.AutoMigrate(&model.Channel{}))
	require.NoError(t, db.Create(&[]model.Channel{
		{Id: 10, Type: constant.ChannelTypeOpenAI, Key: "primary-key", Models: "primary-model", Status: common.ChannelStatusEnabled},
		{Id: 20, Type: constant.ChannelTypeOpenAI, Key: "fallback-key", Models: "fallback-model", Status: common.ChannelStatusEnabled},
	}).Error)
	ctx, _ := gin.CreateTestContext(httptest.NewRecorder())
	ctx.Request = httptest.NewRequest("POST", "/v1/responses", nil)
	common.SetContextKey(ctx, constant.ContextKeyAutoRoutePlan, routeplan.AuditRecord{Plan: routeplan.Plan{
		VirtualModel: "coding-auto",
		Selected:     routeplan.Target{CandidateID: "primary", ChannelID: 10, Model: "primary-model"},
		Fallbacks:    []routeplan.Target{{CandidateID: "fallback", ChannelID: 20, Model: "fallback-model"}},
	}})
	info := &relaycommon.RelayInfo{OriginModelName: "coding-auto", RequestAttempts: []relaycommon.RequestAttempt{{
		CandidateID: "primary", Outcome: relaycommon.RequestAttemptOutcomeRouteIneligible,
	}}}
	retry := 0
	channel, apiErr := getChannel(ctx, info, &service.RetryParam{Retry: &retry})
	require.Nil(t, apiErr)
	assert.Equal(t, 20, channel.Id)
	assert.JSONEq(t, `{"coding-auto":"fallback-model"}`, common.GetContextKeyString(ctx, constant.ContextKeyChannelModelMapping))
}

func TestAutoRouteSkipsTargetDisabledAfterPlanning(t *testing.T) {
	originalDB := model.DB
	originalCache := common.MemoryCacheEnabled
	db, err := gorm.Open(sqlite.Open("file:controller_auto_route_disabled_after_plan?mode=memory&cache=shared"), &gorm.Config{})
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
	require.NoError(t, db.AutoMigrate(&model.Channel{}))
	require.NoError(t, db.Create(&[]model.Channel{
		{Id: 10, Type: constant.ChannelTypeOpenAI, Models: "primary-model", Status: common.ChannelStatusManuallyDisabled},
		{Id: 20, Type: constant.ChannelTypeOpenAI, Models: "fallback-model", Status: common.ChannelStatusEnabled},
	}).Error)
	ctx, _ := gin.CreateTestContext(httptest.NewRecorder())
	ctx.Request = httptest.NewRequest("POST", "/v1/responses", nil)
	common.SetContextKey(ctx, constant.ContextKeyAutoRoutePlan, routeplan.AuditRecord{Plan: routeplan.Plan{
		VirtualModel: "coding-auto", Selected: routeplan.Target{CandidateID: "primary", ChannelID: 10, Model: "primary-model"},
		Fallbacks: []routeplan.Target{{CandidateID: "fallback", ChannelID: 20, Model: "fallback-model"}},
	}})
	info := &relaycommon.RelayInfo{OriginModelName: "coding-auto"}
	retry := 0

	channel, apiErr := getChannel(ctx, info, &service.RetryParam{Retry: &retry})

	require.Nil(t, apiErr)
	assert.Equal(t, 20, channel.Id)
	require.Len(t, info.RequestAttempts, 1)
	assert.Equal(t, "primary", info.RequestAttempts[0].CandidateID)
	assert.Equal(t, relaycommon.RequestAttemptOutcomeRouteIneligible, info.RequestAttempts[0].Outcome)
	assert.Zero(t, info.RequestAttempts[0].TransportCalls)
}

func TestAutoCanonicalConversationReferenceUsesPublicVirtualIDs(t *testing.T) {
	tests := []struct {
		name        string
		request     *dto.OpenAIResponsesRequest
		want        service.CanonicalConversationReference
		wantPresent bool
		wantError   bool
	}{
		{name: "none", request: &dto.OpenAIResponsesRequest{}, wantPresent: false},
		{name: "response", request: &dto.OpenAIResponsesRequest{PreviousResponseID: " resp_public_1 "},
			want: service.CanonicalConversationReference{ResponseID: "resp_public_1"}, wantPresent: true},
		{name: "conversation string", request: &dto.OpenAIResponsesRequest{Conversation: []byte(`"conv_public_1"`)},
			want: service.CanonicalConversationReference{ConversationID: "conv_public_1"}, wantPresent: true},
		{name: "conversation object", request: &dto.OpenAIResponsesRequest{Conversation: []byte(`{"id":"conv_public_1","revision":"rev-7"}`)},
			want: service.CanonicalConversationReference{ConversationID: "conv_public_1", ExpectedRevision: "rev-7"}, wantPresent: true},
		{name: "provider handles conflict", request: &dto.OpenAIResponsesRequest{
			PreviousResponseID: "resp_public_1", Conversation: []byte(`"conv_public_1"`),
		}, wantError: true},
		{name: "invalid conversation", request: &dto.OpenAIResponsesRequest{Conversation: []byte(`null`)}, wantError: true},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			got, present, err := autoCanonicalConversationReference(test.request)
			if test.wantError {
				require.Error(t, err)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, test.wantPresent, present)
			assert.Equal(t, test.want, got)
		})
	}
}

func TestAutoCanonicalConversationReferenceSupportsCompactionPreviousResponse(t *testing.T) {
	got, present, err := autoCanonicalConversationReference(&dto.OpenAIResponsesCompactionRequest{
		PreviousResponseID: " resp_compact_parent ",
	})
	require.NoError(t, err)
	assert.True(t, present)
	assert.Equal(t, service.CanonicalConversationReference{ResponseID: "resp_compact_parent"}, got)
}

func TestAutoCanonicalCompleteHistoryRejectsAmbiguousAssistantDelta(t *testing.T) {
	parent := canonical.New()
	parent.Turns = []canonical.Turn{
		{Role: "user", Parts: []canonical.Part{{Kind: canonical.PartText, Role: "user", Text: "original"}}},
		{Role: "assistant", Parts: []canonical.Part{{Kind: canonical.PartText, Role: "assistant", Text: "answer"}}},
	}
	require.NoError(t, parent.Finalize())
	exact := parent
	exact.Turns = append(exact.Turns, canonical.Turn{
		Role: "user", Parts: []canonical.Part{{Kind: canonical.PartText, Role: "user", Text: "continue"}},
	})
	require.NoError(t, exact.Finalize())
	complete, err := autoCanonicalCompleteHistory(parent, exact)
	require.NoError(t, err)
	assert.True(t, complete)

	conflicting := canonical.New()
	conflicting.Turns = []canonical.Turn{{
		Role: "assistant", Parts: []canonical.Part{{Kind: canonical.PartText, Role: "assistant", Text: "unverified history"}},
	}}
	require.NoError(t, conflicting.Finalize())
	_, err = autoCanonicalCompleteHistory(parent, conflicting)
	assert.ErrorIs(t, err, service.ErrCanonicalConversationHistory)

	delta := canonical.New()
	delta.Turns = []canonical.Turn{{
		Role: "user", Parts: []canonical.Part{{Kind: canonical.PartText, Role: "user", Text: "new input"}},
	}}
	require.NoError(t, delta.Finalize())
	complete, err = autoCanonicalCompleteHistory(parent, delta)
	require.NoError(t, err)
	assert.False(t, complete)
}

func TestAutoCanonicalConversationErrorMapsStateFailures(t *testing.T) {
	ctx, _ := gin.CreateTestContext(httptest.NewRecorder())
	ctx.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil)

	unavailable := autoCanonicalConversationError(ctx, routeplan.Requirements{}, "coding-auto", "state_unavailable",
		fmt.Errorf("wrapped: %w", service.ErrCanonicalConversationUnavailable))
	assert.Equal(t, http.StatusServiceUnavailable, unavailable.StatusCode)
	assert.Equal(t, relaytypes.ErrorCodeUpdateDataError, unavailable.GetErrorCode())

	conflict := autoCanonicalConversationError(ctx, routeplan.Requirements{}, "coding-auto", "history_conflict",
		service.ErrCanonicalConversationHistory)
	assert.Equal(t, http.StatusBadRequest, conflict.StatusCode)
	assert.Equal(t, relaytypes.ErrorCodeInvalidRequest, conflict.GetErrorCode())
}

func TestAutoCanonicalInputTokensIncludesRestoredHistory(t *testing.T) {
	short := canonical.New()
	short.Turns = []canonical.Turn{{
		Role: "user", Parts: []canonical.Part{{Kind: canonical.PartText, Role: "user", Text: "next"}},
	}}
	require.NoError(t, short.Finalize())
	full := short
	full.Turns = append([]canonical.Turn{{
		Role: "user", Parts: []canonical.Part{{Kind: canonical.PartText, Role: "user", Text: strings.Repeat("restored history ", 200)}},
	}, {
		Role: "assistant", Parts: []canonical.Part{{Kind: canonical.PartText, Role: "assistant", Text: strings.Repeat("prior answer ", 200)}},
	}}, short.Turns...)
	require.NoError(t, full.Finalize())

	assert.Greater(t, autoCanonicalInputTokens(full, "coding-auto"), autoCanonicalInputTokens(short, "coding-auto"))
}

func TestAutoCanonicalCompactionErrorUsesStableInvalidRequestMetadata(t *testing.T) {
	ctx, _ := gin.CreateTestContext(httptest.NewRecorder())
	ctx.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil)
	action := service.CanonicalCompactionAction{
		Version: "canonical-compaction-v1", State: service.CanonicalCompactionStatePending,
		Reason: "context_window_exceeded", ConversationID: "conv-1", ParentResponseID: "resp-1",
		ParentRevision: "revision-1", InputTokens: 101, ReservedOutputTokens: 10,
		ContextWindowTokens: 100, RequiredTokens: 111,
	}
	apiErr := autoCanonicalCompactionError(ctx, routeplan.Requirements{}, "coding-auto", action)

	assert.Equal(t, http.StatusBadRequest, apiErr.StatusCode)
	assert.Equal(t, relaytypes.ErrorCodeInvalidRequest, apiErr.GetErrorCode())
	assert.True(t, relaytypes.IsSkipRetryError(apiErr))
	openAI := apiErr.ToOpenAIError()
	assert.Equal(t, relaytypes.ErrorCodeInvalidRequest, openAI.Code)
	var metadata map[string]any
	require.NoError(t, common.Unmarshal(openAI.Metadata, &metadata))
	assert.Equal(t, "compact", metadata["action"])
	detail, ok := metadata["detail"].(map[string]any)
	require.True(t, ok)
	assert.Equal(t, "pending", detail["state"])
	assert.Equal(t, "context_window_exceeded", detail["reason"])
}

func TestAutoCanonicalCompactionTriggerStopsBeforeRouteTransport(t *testing.T) {
	redisServer := miniredis.RunT(t)
	previousSecret := common.CryptoSecret
	common.CryptoSecret = "controller-auto-compaction-test-secret"
	t.Setenv("VIRTUAL_CACHE_REDIS_CONN_STRING", "redis://"+redisServer.Addr()+"/0")
	t.Cleanup(func() { common.CryptoSecret = previousSecret })
	require.NoError(t, service.InitVirtualCache())

	routerCalls := 0
	router := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		routerCalls++
		w.WriteHeader(http.StatusOK)
	}))
	t.Cleanup(router.Close)

	originalDB := model.DB
	originalCache := common.MemoryCacheEnabled
	db, err := gorm.Open(sqlite.Open("file:controller_auto_route_compaction?mode=memory&cache=shared"), &gorm.Config{})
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
	require.NoError(t, db.AutoMigrate(&model.Channel{}))
	auto := model.Channel{Id: 100, Type: constant.ChannelTypeAuto, Models: "coding-auto", Status: common.ChannelStatusEnabled}
	auto.SetOtherSettings(dto.ChannelOtherSettings{Auto: &dto.AutoChannelConfig{
		DefaultCandidate: "primary",
		Contract: &dto.AutoVirtualModelContract{
			IngressProtocols:    []string{dto.AutoTargetResponses},
			ContextWindowTokens: 32,
			MaxOutputTokens:     8,
		},
		Router: &dto.AutoRouterTarget{ChannelID: 11, Model: "vsr-auto", TargetProtocol: dto.AutoTargetOpenAIChat},
		Candidates: []dto.AutoChannelCandidate{{
			ID: "primary", ChannelID: 12, Model: "physical-model", TargetProtocol: dto.AutoTargetResponses,
		}},
	}})
	require.NoError(t, db.Create(&auto).Error)

	parentText := strings.Repeat("durable parent context ", 80)
	parentInput, err := common.Marshal(parentText)
	require.NoError(t, err)
	parentState, err := canonical.Parse(&dto.OpenAIResponsesRequest{Model: "coding-auto", Input: parentInput})
	require.NoError(t, err)
	scope := service.CanonicalConversationScope{Tenant: "42", VirtualModel: "coding-auto"}
	require.NoError(t, service.CommitCanonicalConversation(t.Context(), service.CanonicalConversationSnapshot{
		Scope: scope, ConversationID: "conv-1", ResponseID: "resp-parent",
		CanonicalRevision: parentState.Revision, State: parentState,
		ProducingBranch: service.CanonicalProviderBranch{
			Provider: "openai", Protocol: "responses", Profile: "test", AdapterRevision: service.CanonicalAdapterRevision,
		},
	}, ""))

	continuationText := strings.Repeat("continue durable context ", 20)
	continuationInput, err := common.Marshal(continuationText)
	require.NoError(t, err)
	request := &dto.OpenAIResponsesRequest{
		Model: "coding-auto", PreviousResponseID: "resp-parent", Input: continuationInput,
	}
	ctx, _ := gin.CreateTestContext(httptest.NewRecorder())
	ctx.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil)
	common.SetContextKey(ctx, constant.ContextKeyChannelId, auto.Id)
	common.SetContextKey(ctx, constant.ContextKeyChannelType, auto.Type)
	common.SetContextKey(ctx, constant.ContextKeyOriginalModel, "coding-auto")
	common.SetContextKey(ctx, constant.ContextKeyUserId, 42)

	info := &relaycommon.RelayInfo{RelayFormat: relaytypes.RelayFormatOpenAIResponses, RequestId: "request-current"}
	apiErr := prepareAutoRoutePlan(ctx, info, request, &relaytypes.TokenCountMeta{}, 0)

	require.NotNil(t, apiErr)
	assert.Equal(t, relaytypes.ErrorCodeInvalidRequest, apiErr.GetErrorCode())
	assert.True(t, relaytypes.IsSkipRetryError(apiErr))
	assert.Zero(t, routerCalls, "compaction must be decided before semantic router or provider transport")
	record, ok := common.GetContextKeyType[routeplan.AuditRecord](ctx, constant.ContextKeyAutoRoutePlan)
	require.True(t, ok)
	assert.Equal(t, "canonical_compaction_pending", record.ErrorCode)
	openAI := apiErr.ToOpenAIError()
	assert.Contains(t, openAI.Message, "compact")
}

func TestAutoCanonicalCompactionRequestReachesDeterministicPlan(t *testing.T) {
	redisServer := miniredis.RunT(t)
	previousSecret := common.CryptoSecret
	common.CryptoSecret = "controller-auto-compaction-request-test-secret"
	t.Setenv("VIRTUAL_CACHE_REDIS_CONN_STRING", "redis://"+redisServer.Addr()+"/0")
	t.Cleanup(func() { common.CryptoSecret = previousSecret })
	require.NoError(t, service.InitVirtualCache())

	db := setupAutoChannelControllerDB(t, "controller_auto_route_compaction_request")
	require.NoError(t, db.AutoMigrate(&model.Model{}, &model.AutoCandidateCertification{}, &model.AutoCandidateContextCapacity{}))
	require.NoError(t, db.Create(&model.Model{
		ModelName: "physical-", NameRule: model.NameRulePrefix, Status: 1,
		Capabilities: model.JSONValue(`{"context_window_tokens":128000,"max_output_tokens":32000,"protocols":["openai-responses"],"thinking_modes":["disabled"],"reasoning":true,"streaming":true}`),
	}).Error)
	physical := &model.Channel{
		Id: 10, Type: constant.ChannelTypeOpenAI, Key: "physical-key", Models: "physical-model", Status: common.ChannelStatusEnabled,
	}
	require.NoError(t, db.Create(physical).Error)
	auto := &model.Channel{Id: 20, Type: constant.ChannelTypeAuto, Models: "coding-auto", Status: common.ChannelStatusEnabled}
	auto.SetOtherSettings(dto.ChannelOtherSettings{Auto: &dto.AutoChannelConfig{
		DefaultCandidate: "primary",
		Contract: &dto.AutoVirtualModelContract{
			IngressProtocols:    []string{dto.AutoTargetResponses},
			ContextWindowTokens: 128_000,
			MaxOutputTokens:     32_000,
			ThinkingModes:       []string{dto.AutoThinkingModeDisabled},
			DefaultThinkingMode: dto.AutoThinkingModeDisabled,
		},
		Candidates: []dto.AutoChannelCandidate{{
			ID: "primary", ChannelID: physical.Id, Model: "physical-model", TargetProtocol: dto.AutoTargetResponses,
			ZeroDataRetention: true,
		}},
	}})
	require.NoError(t, db.Create(auto).Error)
	candidate := auto.GetOtherSettings().Auto.Candidates[0]
	capabilities, err := model.ResolveModelCapabilities(candidate.Model)
	require.NoError(t, err)
	profile, err := service.ResolveAutoCandidateProfileSpec(
		physical, candidate,
		routeplan.Requirements{ThinkingMode: routeplan.ThinkingDisabled},
		capabilities, service.AutoCandidateProfileProbeSuiteRevision,
	)
	require.NoError(t, err)
	checkedAt := common.GetTimestamp()
	require.NoError(t, model.CreateAutoCandidateCertification(t.Context(), &model.AutoCandidateCertification{
		ProbeId: "auto-route-compaction-request-profile", IdentityHash: profile.IdentityHash, RevisionHash: profile.RevisionHash,
		ProfileId: profile.ProfileID, ProfileRevision: profile.ProfileRevision, ChannelId: profile.ChannelID, PhysicalModel: profile.PhysicalModel,
		TargetProtocol: profile.TargetProtocol, TargetDialect: profile.TargetDialect, ThinkingMode: profile.ThinkingMode,
		ResolvedEffort: profile.ResolvedEffort, ProbeSuiteRevision: profile.ProbeSuiteRevision, CapabilityRevision: profile.CapabilityRevision,
		ExecutionRevision: profile.ExecutionRevision, Status: model.AutoCandidateCertificationEligible,
		EvidenceHash: strings.Repeat("a", 64), CheckedAt: checkedAt, ExpiresAt: checkedAt + 86_400,
	}))
	capacity, err := service.ResolveAutoCandidateContextCapacitySpec(
		profile, capabilities.Capabilities.ContextWindowTokens, service.AutoCandidateContextCapacityProbeRevision,
	)
	require.NoError(t, err)
	require.NoError(t, model.CreateAutoCandidateContextCapacity(t.Context(), &model.AutoCandidateContextCapacity{
		ProbeId: "auto-route-compaction-request-capacity", IdentityHash: capacity.IdentityHash, RevisionHash: capacity.RevisionHash,
		ChannelId: capacity.ChannelID, PhysicalModel: capacity.PhysicalModel, TargetProtocol: capacity.TargetProtocol,
		TargetDialect: capacity.TargetDialect, CapabilityRevision: capacity.CapabilityRevision, ExecutionRevision: capacity.ExecutionRevision,
		CapacityProbeRevision: capacity.CapacityProbeRevision, ClaimedContextTokens: capacity.ClaimedContextTokens,
		ProbeTargetTokens: 32_768, VerifiedContextTokens: capacity.ClaimedContextTokens,
		VerificationLevel: model.AutoCandidateContextVerificationClaimedWindow, EvidenceHash: strings.Repeat("b", 64),
		CheckedAt: checkedAt, ExpiresAt: checkedAt + 86_400,
	}))

	parentInput, err := common.Marshal("durable parent")
	require.NoError(t, err)
	parentState, err := canonical.Parse(&dto.OpenAIResponsesRequest{Model: "coding-auto", Input: parentInput})
	require.NoError(t, err)
	require.NoError(t, service.CommitCanonicalConversation(t.Context(), service.CanonicalConversationSnapshot{
		Scope: service.CanonicalConversationScope{Tenant: "1", VirtualModel: "coding-auto"}, ConversationID: "conv-compact", ResponseID: "resp-parent",
		CanonicalRevision: parentState.Revision, State: parentState,
		ProducingBranch: service.CanonicalProviderBranch{Provider: "openai", Protocol: "responses", Profile: "test", AdapterRevision: service.CanonicalAdapterRevision},
	}, ""))

	requestInput, err := common.Marshal("compact this continuation")
	require.NoError(t, err)
	request := &dto.OpenAIResponsesCompactionRequest{Model: "coding-auto", PreviousResponseID: "resp-parent", Input: requestInput}
	ctx, _ := gin.CreateTestContext(httptest.NewRecorder())
	ctx.Request = httptest.NewRequest(http.MethodPost, "/v1/responses/compact", nil)
	common.SetContextKey(ctx, constant.ContextKeyChannelId, auto.Id)
	common.SetContextKey(ctx, constant.ContextKeyChannelType, auto.Type)
	common.SetContextKey(ctx, constant.ContextKeyOriginalModel, "coding-auto")
	common.SetContextKey(ctx, constant.ContextKeyUserId, 1)

	info := &relaycommon.RelayInfo{RelayFormat: relaytypes.RelayFormatOpenAIResponsesCompaction, RequestId: "request-compaction"}
	apiErr := prepareAutoRoutePlan(ctx, info, request, &relaytypes.TokenCountMeta{}, 0)
	require.Nil(t, apiErr)
	record, ok := common.GetContextKeyType[routeplan.AuditRecord](ctx, constant.ContextKeyAutoRoutePlan)
	require.True(t, ok)
	assert.Equal(t, 10, record.Plan.Selected.ChannelID)
	assert.NotEqual(t, "canonical_compaction_pending", record.ErrorCode)
	assert.Equal(t, routeplan.ProtocolOpenAIResponses, record.Requirements.IngressProtocol)
}
