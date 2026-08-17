package relayconvert

import (
	"context"
	"testing"

	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/relayconvert/convmeta"
	kitutil "github.com/QuantumNous/new-api/relaykit/relayconvert/kitutil"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

func TestRequestCacheConformanceClaudeToChatDialect(t *testing.T) {
	tests := []struct {
		name               string
		info               *convmeta.Values
		wantCacheOnWire    bool
		wantAction         RequestFieldDispositionAction
		wantReason         RequestFieldDispositionReason
		wantDestinationSet bool
	}{
		{
			name:       "ordinary compatible target drops all Claude controls",
			info:       &convmeta.Values{Options: &convmeta.Options{}},
			wantAction: RequestFieldDispositionDrop,
			wantReason: RequestFieldDispositionNoProvenEquivalent,
		},
		{
			name: "declared OpenRouter Claude target translates all controls",
			info: &convmeta.Values{
				ChannelMetaAttached: true,
				UpstreamModelName:   "anthropic/claude-sonnet-4",
				Options: &convmeta.Options{
					OpenRouterDialect: true,
				},
			},
			wantCacheOnWire:    true,
			wantAction:         RequestFieldDispositionTranslate,
			wantReason:         RequestFieldDispositionDocumentedEquivalent,
			wantDestinationSet: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			request := claudeCacheRequest(t)
			result, err := ConvertRequest(context.Background(), tt.info, types.RelayFormatOpenAI, request)
			require.NoError(t, err)

			wire := marshalRequestResult(t, result)
			assert.Equal(t, tt.wantCacheOnWire, gjson.GetBytes(wire, "cache_control").Exists())
			assert.Equal(t, tt.wantCacheOnWire, gjson.GetBytes(wire, "messages.0.content.0.cache_control").Exists())
			assert.Equal(t, tt.wantCacheOnWire, gjson.GetBytes(wire, "messages.1.content.0.cache_control").Exists())

			for _, path := range []string{claudeTopCachePath, claudeSystemCachePath, claudeMessageCachePath} {
				disposition := requireFinalRequestDisposition(t, result, path)
				assert.Equal(t, tt.wantAction, disposition.Action)
				assert.Equal(t, tt.wantReason, disposition.ReasonCode)
				assert.Equal(t, tt.wantDestinationSet, disposition.DestinationPath != "")
			}
		})
	}
}

func TestRequestCacheConformanceMediaBlockCacheControls(t *testing.T) {
	SetMediaResolver(MediaResolver{
		GetBase64Data: func(context.Context, types.FileSource, ...string) (string, string, error) {
			return "ZmFrZQ==", "image/png", nil
		},
	})
	t.Cleanup(func() { SetMediaResolver(MediaResolver{}) })

	t.Run("chat image block to Claude", func(t *testing.T) {
		request := &dto.GeneralOpenAIRequest{}
		mustUnmarshalFixture(`{
			"model": "chat-test",
			"max_tokens": 128,
			"messages": [{"role": "user", "content": [
				{"type": "image_url", "image_url": {"url": "data:image/png;base64,ZmFrZQ=="}, "cache_control": {"type": "ephemeral"}}
			]}]
		}`, request)

		result, err := ConvertRequest(context.Background(), &convmeta.Values{}, types.RelayFormatClaude, request)
		require.NoError(t, err)
		wire := marshalRequestResult(t, result)
		assert.True(t, gjson.GetBytes(wire, "messages.0.content.0.cache_control").Exists())
		assertRequestDisposition(t, result, chatBlockCachePath, RequestFieldDispositionTranslate, RequestFieldDispositionDocumentedEquivalent)
	})

	t.Run("Claude image block to OpenRouter chat", func(t *testing.T) {
		request := &dto.ClaudeRequest{}
		mustUnmarshalFixture(`{
			"model": "claude-test",
			"max_tokens": 128,
			"messages": [{"role": "user", "content": [
				{"type": "image", "source": {"type": "base64", "media_type": "image/png", "data": "ZmFrZQ=="}, "cache_control": {"type": "ephemeral"}}
			]}]
		}`, request)
		info := &convmeta.Values{Options: &convmeta.Options{OpenRouterDialect: true}}

		result, err := ConvertRequest(context.Background(), info, types.RelayFormatOpenAI, request)
		require.NoError(t, err)
		wire := marshalRequestResult(t, result)
		assert.True(t, gjson.GetBytes(wire, "messages.0.content.0.cache_control").Exists())
		assertRequestDisposition(t, result, claudeMessageCachePath, RequestFieldDispositionTranslate, RequestFieldDispositionDocumentedEquivalent)
	})
}

func TestRequestCacheConformanceChatToResponses(t *testing.T) {
	result, err := ConvertRequest(
		context.Background(),
		&convmeta.Values{},
		types.RelayFormatOpenAIResponses,
		chatCacheRequest(t, "ephemeral"),
	)
	require.NoError(t, err)

	wire := marshalRequestResult(t, result)
	assert.Equal(t, "mock-cache-key", gjson.GetBytes(wire, "prompt_cache_key").String())
	assert.Equal(t, "24h", gjson.GetBytes(wire, "prompt_cache_retention").String())
	assert.False(t, gjson.GetBytes(wire, "cache_control").Exists())
	assert.Empty(t, gjson.GetBytes(wire, "input.#.content.#.cache_control").Array())

	assertRequestDisposition(t, result, chatCacheKeyPath, RequestFieldDispositionPreserve, RequestFieldDispositionSameWireContract)
	assertRequestDisposition(t, result, chatCacheRetentionPath, RequestFieldDispositionPreserve, RequestFieldDispositionSameWireContract)
	assertRequestDisposition(t, result, chatTopCachePath, RequestFieldDispositionDrop, RequestFieldDispositionNoProvenEquivalent)
	assertRequestDisposition(t, result, chatSystemBlockCachePath, RequestFieldDispositionDrop, RequestFieldDispositionNoProvenEquivalent)
}

func TestRequestCacheConformanceResponsesToChatCapability(t *testing.T) {
	tests := []struct {
		name            string
		optionSupported bool
		wantOptions     bool
		wantAction      RequestFieldDispositionAction
		wantReason      RequestFieldDispositionReason
	}{
		{
			name:       "capability absent drops options",
			wantAction: RequestFieldDispositionDrop,
			wantReason: RequestFieldDispositionTargetCapabilityUnavailable,
		},
		{
			name:            "declared capability preserves options",
			optionSupported: true,
			wantOptions:     true,
			wantAction:      RequestFieldDispositionPreserve,
			wantReason:      RequestFieldDispositionDocumentedEquivalent,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			info := &convmeta.Values{Options: &convmeta.Options{
				PromptCacheOptionsSupported: tt.optionSupported,
			}}
			result, err := ConvertRequest(
				context.Background(),
				info,
				types.RelayFormatOpenAI,
				responsesCacheRequest(t),
			)
			require.NoError(t, err)

			wire := marshalRequestResult(t, result)
			assert.Equal(t, "mock-cache-key", gjson.GetBytes(wire, "prompt_cache_key").String())
			assert.Equal(t, "24h", gjson.GetBytes(wire, "prompt_cache_retention").String())
			assert.Equal(t, tt.wantOptions, gjson.GetBytes(wire, "prompt_cache_options").Exists())

			assertRequestDisposition(t, result, responsesCacheKeyPath, RequestFieldDispositionPreserve, RequestFieldDispositionSameWireContract)
			assertRequestDisposition(t, result, responsesRetentionPath, RequestFieldDispositionPreserve, RequestFieldDispositionSameWireContract)
			assertRequestDisposition(t, result, responsesOptionsPath, tt.wantAction, tt.wantReason)
		})
	}
}

func TestRequestCacheConformanceInvalidDirective(t *testing.T) {
	result, err := ConvertRequest(
		context.Background(),
		&convmeta.Values{},
		types.RelayFormatClaude,
		chatCacheRequest(t, "not-a-supported-directive"),
	)
	require.NoError(t, err)

	wire := marshalRequestResult(t, result)
	assert.False(t, gjson.GetBytes(wire, "cache_control").Exists())
	assertRequestDisposition(t, result, chatTopCachePath, RequestFieldDispositionDrop, RequestFieldDispositionInvalidSourceValue)
}

func TestRequestCacheConformanceMultiHopStatefulDrop(t *testing.T) {
	result, err := ConvertRequest(
		context.Background(),
		&convmeta.Values{Options: &convmeta.Options{Claude: convmeta.ClaudeOptions{
			DefaultMaxTokens: func(string) int { return 128 },
		}}},
		types.RelayFormatClaude,
		geminiCacheRequest(t),
	)
	require.NoError(t, err)

	wire := marshalRequestResult(t, result)
	assert.False(t, gjson.GetBytes(wire, "cachedContent").Exists())
	assertRequestDisposition(t, result, geminiCachedPath, RequestFieldDispositionDrop, RequestFieldDispositionRequiresStatefulEmulation)
	require.Len(t, result.Steps, 2)
	assert.Equal(t, ConverterGeminiContentToOpenAIChat, result.Steps[0].Converter)
	assert.Equal(t, ConverterOpenAIChatToClaudeMessages, result.Steps[1].Converter)
}

func TestRequestCacheConformanceOmittedFieldsProduceNoDisposition(t *testing.T) {
	request := &dto.OpenAIResponsesRequest{
		Model: "responses-test",
		Input: rawJSON(`"question"`),
	}
	result, err := ConvertRequest(context.Background(), &convmeta.Values{}, types.RelayFormatOpenAI, request)
	require.NoError(t, err)
	assert.Empty(t, result.DispositionStages)
	assert.Empty(t, result.FinalDispositions)
}

func claudeCacheRequest(t *testing.T) *dto.ClaudeRequest {
	t.Helper()
	request := &dto.ClaudeRequest{}
	mustUnmarshalFixture(`{
		"model": "claude-test",
		"max_tokens": 128,
		"cache_control": {"type": "ephemeral"},
		"system": [{"type": "text", "text": "stable system", "cache_control": {"type": "ephemeral"}}],
		"messages": [{"role": "user", "content": [
			{"type": "text", "text": "stable prefix", "cache_control": {"type": "ephemeral"}},
			{"type": "text", "text": "question"}
		]}]
	}`, request)
	return request
}

func chatCacheRequest(t *testing.T, directive string) *dto.GeneralOpenAIRequest {
	t.Helper()
	request := &dto.GeneralOpenAIRequest{}
	mustUnmarshalFixture(`{
		"model": "chat-test",
		"max_tokens": 128,
		"cache_control": {"type": "`+directive+`"},
		"messages": [
			{"role": "system", "content": [
				{"type": "text", "text": "stable system", "cache_control": {"type": "ephemeral"}}
			]},
			{"role": "user", "content": "question"}
		],
		"prompt_cache_key": "mock-cache-key",
		"prompt_cache_retention": "24h"
	}`, request)
	return request
}

func responsesCacheRequest(t *testing.T) *dto.OpenAIResponsesRequest {
	t.Helper()
	request := &dto.OpenAIResponsesRequest{}
	mustUnmarshalFixture(`{
		"model": "responses-test",
		"input": "question",
		"prompt_cache_key": "mock-cache-key",
		"prompt_cache_options": {"mode": "explicit"},
		"prompt_cache_retention": "24h"
	}`, request)
	return request
}

func geminiCacheRequest(t *testing.T) *dto.GeminiChatRequest {
	t.Helper()
	request := &dto.GeminiChatRequest{}
	mustUnmarshalFixture(`{
		"cachedContent": "cachedContents/mock-prefix",
		"contents": [{"role": "user", "parts": [{"text": "question"}]}]
	}`, request)
	return request
}

func marshalRequestResult(t *testing.T, result *RequestResult) []byte {
	t.Helper()
	wire, err := kitutil.Marshal(result.Value)
	require.NoError(t, err)
	return wire
}

func assertRequestDisposition(
	t *testing.T,
	result *RequestResult,
	path string,
	action RequestFieldDispositionAction,
	reason RequestFieldDispositionReason,
) {
	t.Helper()
	disposition := requireFinalRequestDisposition(t, result, path)
	assert.Equal(t, action, disposition.Action)
	assert.Equal(t, reason, disposition.ReasonCode)
}

func requireFinalRequestDisposition(t *testing.T, result *RequestResult, path string) RequestFieldDisposition {
	t.Helper()
	for _, disposition := range result.FinalDispositions {
		if disposition.Path == path {
			return disposition
		}
	}
	require.FailNow(t, "missing final request disposition", "path: %s", path)
	return RequestFieldDisposition{}
}
