package controller

import (
	"bytes"
	"context"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/gin-gonic/gin"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestAddChannelPersistsAutoChannelWithoutKey(t *testing.T) {
	db := setupAutoChannelControllerDB(t, "add_auto_channel")
	body := `{"mode":"single","channel":{"name":"Coding Auto","type":61,"key":"","models":"coding-auto","group":"default","settings":"{\"auto\":{\"default_candidate\":\"primary\",\"contract\":{\"context_window_tokens\":100000,\"max_output_tokens\":32000,\"default_thinking_mode\":\"disabled\"},\"router\":{\"channel_id\":11,\"model\":\"vsr-auto\",\"target_protocol\":\"openai-chat\"},\"candidates\":[{\"id\":\"primary\",\"channel_id\":10,\"model\":\"upstream-model\",\"rank\":0,\"target_protocol\":\"openai-responses\",\"context_window_tokens\":200000,\"max_output_tokens\":32000,\"zero_data_retention\":true}]}}"}}`
	recorder := httptest.NewRecorder()
	ctx, _ := gin.CreateTestContext(recorder)
	ctx.Request = httptest.NewRequest(http.MethodPost, "/api/channel/", bytes.NewBufferString(body))
	ctx.Request.Header.Set("Content-Type", "application/json")
	ctx.Set("id", 1)

	AddChannel(ctx)

	assert.Equal(t, http.StatusOK, recorder.Code)
	assert.Contains(t, recorder.Body.String(), `"success":true`)
	var channel model.Channel
	require.NoError(t, db.Where("type = ?", constant.ChannelTypeAuto).First(&channel).Error)
	assert.Equal(t, "coding-auto", channel.Models)
	assert.Empty(t, channel.Key)
}

func TestChannelAutoChecksRouterDataPlaneChannel(t *testing.T) {
	db := setupAutoChannelControllerDB(t, "auto_channel_test_endpoint")
	ratio_setting.InitRatioSettings()
	var requests atomic.Int32
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		requests.Add(1)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"id":"chatcmpl-test","object":"chat.completion","created":1,"model":"gpt-4o-mini","choices":[{"index":0,"message":{"role":"assistant","content":"hi"},"finish_reason":"stop"}],"usage":{"prompt_tokens":1,"completion_tokens":1,"total_tokens":2}}`))
	}))
	t.Cleanup(upstream.Close)
	baseURL := upstream.URL
	require.NoError(t, db.Create(&model.Channel{
		Id: 10, Type: constant.ChannelTypeOpenAI, Key: "key", BaseURL: &baseURL, Models: "gpt-4o-mini", Status: common.ChannelStatusEnabled,
	}).Error)
	require.NoError(t, db.Create(&model.Channel{
		Id: 11, Type: constant.ChannelTypeOpenAI, Key: "key", BaseURL: &baseURL, Models: "gpt-4o-mini", Status: common.ChannelStatusEnabled,
	}).Error)
	require.NoError(t, db.Create(&model.Channel{
		Id: 12, Type: constant.ChannelTypeOpenAI, Key: "key", BaseURL: &baseURL, Models: "gpt-4o-mini", Status: common.ChannelStatusEnabled,
	}).Error)
	auto := model.Channel{Id: 101, Type: constant.ChannelTypeAuto, Models: "coding-auto", Status: common.ChannelStatusEnabled}
	auto.SetOtherSettings(dto.ChannelOtherSettings{Auto: &dto.AutoChannelConfig{
		DefaultCandidate: "primary",
		Contract: &dto.AutoVirtualModelContract{
			ContextWindowTokens: 100_000,
			MaxOutputTokens:     32_000,
			DefaultThinkingMode: dto.AutoThinkingModeDisabled,
		},
		Router: &dto.AutoRouterTarget{ChannelID: 11, Model: "gpt-4o-mini", TargetProtocol: dto.AutoTargetOpenAIChat},
		Candidates: []dto.AutoChannelCandidate{
			{
				ID:                "primary",
				ChannelID:         10,
				Model:             "gpt-4o-mini",
				TargetProtocol:    dto.AutoTargetOpenAIChat,
				ZeroDataRetention: true,
			},
			{
				ID:                "secondary",
				ChannelID:         12,
				Model:             "gpt-4o-mini",
				Rank:              1,
				TargetProtocol:    dto.AutoTargetOpenAIChat,
				ZeroDataRetention: true,
			},
		},
	}})
	require.NoError(t, db.Create(&auto).Error)

	recorder := httptest.NewRecorder()
	ctx, _ := gin.CreateTestContext(recorder)
	ctx.Request = httptest.NewRequest(http.MethodGet, "/api/channel/test/101", nil)
	ctx.Params = gin.Params{{Key: "id", Value: "101"}}
	ctx.Set("id", 1)

	TestChannel(ctx)

	assert.Equal(t, http.StatusOK, recorder.Code)
	assert.Contains(t, recorder.Body.String(), `"success":true`)
	assert.EqualValues(t, 3, requests.Load())
}

func TestChannelAutoRejectsCandidateThatExceedsOutputLimit(t *testing.T) {
	db := setupAutoChannelControllerDB(t, "auto_channel_test_output_limit")
	ratio_setting.InitRatioSettings()
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, request *http.Request) {
		var body dto.GeneralOpenAIRequest
		if err := common.DecodeJson(request.Body, &body); err != nil || body.MaxTokens == nil || *body.MaxTokens != 16 {
			http.Error(w, "missing output limit", http.StatusBadRequest)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"id":"chatcmpl-test","object":"chat.completion","created":1,"model":"gpt-4o-mini","choices":[{"index":0,"message":{"role":"assistant","content":"too long"},"finish_reason":"stop"}],"usage":{"prompt_tokens":1,"completion_tokens":17,"total_tokens":18}}`))
	}))
	t.Cleanup(upstream.Close)
	baseURL := upstream.URL
	require.NoError(t, db.Create(&model.Channel{
		Id: 10, Type: constant.ChannelTypeOpenAI, Key: "key", BaseURL: &baseURL, Models: "gpt-4o-mini", Status: common.ChannelStatusEnabled,
	}).Error)
	auto := model.Channel{Id: 101, Type: constant.ChannelTypeAuto, Models: "coding-auto", Status: common.ChannelStatusEnabled}
	auto.SetOtherSettings(dto.ChannelOtherSettings{Auto: &dto.AutoChannelConfig{
		DefaultCandidate: "only",
		Contract: &dto.AutoVirtualModelContract{
			ContextWindowTokens: 100_000,
			MaxOutputTokens:     32_000,
			DefaultThinkingMode: dto.AutoThinkingModeDisabled,
		},
		Candidates: []dto.AutoChannelCandidate{{
			ID: "only", ChannelID: 10, Model: "gpt-4o-mini", TargetProtocol: dto.AutoTargetOpenAIChat,
			ZeroDataRetention: true,
		}},
	}})
	require.NoError(t, db.Create(&auto).Error)

	recorder := httptest.NewRecorder()
	ctx, _ := gin.CreateTestContext(recorder)
	ctx.Request = httptest.NewRequest(http.MethodGet, "/api/channel/test/101", nil)
	ctx.Params = gin.Params{{Key: "id", Value: "101"}}
	ctx.Set("id", 1)

	TestChannel(ctx)

	assert.Equal(t, http.StatusOK, recorder.Code)
	assert.Contains(t, recorder.Body.String(), `"success":false`)
	assert.Contains(t, recorder.Body.String(), "output contract violation")
}

func TestChannelWithProbeUsesCustomRequestAndReturnsParsedResponse(t *testing.T) {
	db := setupAutoChannelControllerDB(t, "channel_test_custom_probe")
	ratio_setting.InitRatioSettings()
	type capturedRequest struct {
		path string
		body dto.GeneralOpenAIRequest
	}
	received := make(chan capturedRequest, 1)
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, request *http.Request) {
		var body dto.GeneralOpenAIRequest
		if err := common.DecodeJson(request.Body, &body); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		received <- capturedRequest{path: request.URL.Path, body: body}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"id":"chatcmpl-probe","object":"chat.completion","created":1,"model":"gpt-4o-mini","choices":[{"index":0,"message":{"role":"assistant","content":"probe-ok"},"finish_reason":"stop"}],"usage":{"prompt_tokens":3,"completion_tokens":2,"total_tokens":5}}`))
	}))
	t.Cleanup(upstream.Close)
	baseURL := upstream.URL
	channel := &model.Channel{
		Id: 10, Type: constant.ChannelTypeOpenAI, Key: "key", BaseURL: &baseURL,
		Models: "gpt-4o-mini", Status: common.ChannelStatusEnabled,
	}
	require.NoError(t, db.Create(channel).Error)

	request := &dto.GeneralOpenAIRequest{
		Model:     "will-be-mapped",
		Stream:    common.GetPointer(false),
		MaxTokens: common.GetPointer(uint(7)),
		Messages: []dto.Message{{
			Role:    "user",
			Content: "custom capability probe",
		}},
	}
	result := testChannelWithProbe(context.Background(), channel, 1, "gpt-4o-mini", channelTestProbe{
		EndpointType: string(constant.EndpointTypeOpenAI),
		RequestPath:  "/v1/capability-probe",
		Request:      request,
		IsStream:     false,
	})

	require.NoError(t, result.localErr)
	require.Nil(t, result.newAPIError)
	require.NotNil(t, result.usage)
	assert.Equal(t, 3, result.usage.PromptTokens)
	assert.Equal(t, 2, result.usage.CompletionTokens)
	assert.Contains(t, string(result.responseBody), "probe-ok")
	captured := <-received
	assert.Equal(t, "/v1/capability-probe", captured.path)
	require.NotNil(t, captured.body.MaxTokens)
	assert.Equal(t, uint(7), *captured.body.MaxTokens)
	assert.Equal(t, "gpt-4o-mini", captured.body.Model)
	require.Len(t, captured.body.Messages, 1)
	assert.Equal(t, "custom capability probe", captured.body.Messages[0].Content)
}

func TestChannelWithProbeUsesStreamExpectation(t *testing.T) {
	db := setupAutoChannelControllerDB(t, "channel_test_custom_stream_probe")
	ratio_setting.InitRatioSettings()
	received := make(chan dto.GeneralOpenAIRequest, 1)
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, request *http.Request) {
		var body dto.GeneralOpenAIRequest
		if err := common.DecodeJson(request.Body, &body); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		received <- body
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = w.Write([]byte("data: {\"id\":\"chatcmpl-probe\",\"object\":\"chat.completion.chunk\",\"created\":1,\"model\":\"gpt-4o-mini\",\"choices\":[{\"index\":0,\"delta\":{\"content\":\"probe-ok\"},\"finish_reason\":null}]}\n\n" +
			"data: {\"id\":\"chatcmpl-probe\",\"object\":\"chat.completion.chunk\",\"created\":1,\"model\":\"gpt-4o-mini\",\"choices\":[],\"usage\":{\"prompt_tokens\":3,\"completion_tokens\":2,\"total_tokens\":5}}\n\n" +
			"data: [DONE]\n\n"))
	}))
	t.Cleanup(upstream.Close)
	baseURL := upstream.URL
	channel := &model.Channel{
		Id: 10, Type: constant.ChannelTypeOpenAI, Key: "key", BaseURL: &baseURL,
		Models: "gpt-4o-mini", Status: common.ChannelStatusEnabled,
	}
	require.NoError(t, db.Create(channel).Error)

	result := testChannelWithProbe(context.Background(), channel, 1, "gpt-4o-mini", channelTestProbe{
		EndpointType: string(constant.EndpointTypeOpenAI),
		RequestPath:  "/v1/stream-capability-probe",
		Request: &dto.GeneralOpenAIRequest{
			Model:     "gpt-4o-mini",
			Stream:    common.GetPointer(true),
			MaxTokens: common.GetPointer(uint(7)),
			Messages:  []dto.Message{{Role: "user", Content: "stream capability probe"}},
		},
		IsStream: true,
	})

	require.NoError(t, result.localErr)
	require.Nil(t, result.newAPIError)
	require.NotNil(t, result.usage)
	assert.Equal(t, 3, result.usage.PromptTokens)
	assert.Equal(t, 2, result.usage.CompletionTokens)
	assert.Contains(t, string(result.responseBody), "data: [DONE]")
	captured := <-received
	require.NotNil(t, captured.Stream)
	assert.True(t, *captured.Stream)
}

func setupAutoChannelControllerDB(t *testing.T, name string) *gorm.DB {
	t.Helper()
	originalDB := model.DB
	originalLogDB := model.LOG_DB
	originalCache := common.MemoryCacheEnabled
	originalRedis := common.RedisEnabled
	db, err := gorm.Open(sqlite.Open("file:"+name+"?mode=memory&cache=shared"), &gorm.Config{})
	require.NoError(t, err)
	model.DB = db
	model.LOG_DB = db
	common.MemoryCacheEnabled = false
	common.RedisEnabled = false
	t.Cleanup(func() {
		model.DB = originalDB
		model.LOG_DB = originalLogDB
		common.MemoryCacheEnabled = originalCache
		common.RedisEnabled = originalRedis
		sqlDB, dbErr := db.DB()
		if dbErr == nil {
			require.NoError(t, sqlDB.Close())
		}
	})
	require.NoError(t, db.AutoMigrate(&model.Channel{}, &model.Ability{}, &model.User{}, &model.Log{}))
	require.NoError(t, db.Create(&model.User{Id: 1, Username: "root", Group: "default"}).Error)
	return db
}
