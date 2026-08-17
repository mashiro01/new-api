package claude

import (
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/constant"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/relayconvert/canonical"
	"github.com/QuantumNous/new-api/relaykit/relayconvert/kitutil"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

func TestConvertOpenAIResponsesRequestSupportsRequiredFunctionTool(t *testing.T) {
	maxOutputTokens := uint(128)
	request := dto.OpenAIResponsesRequest{
		Model:           "coding-auto",
		Input:           mustResponsesRaw(t, "Use the weather tool for Shanghai."),
		MaxOutputTokens: &maxOutputTokens,
		ToolChoice:      mustResponsesRaw(t, "required"),
		Tools: mustResponsesRaw(t, []map[string]any{
			{
				"type":        "function",
				"name":        "get_weather",
				"description": "Get weather",
				"parameters": map[string]any{
					"type": "object",
					"properties": map[string]any{
						"city": map[string]any{"type": "string"},
					},
					"required": []string{"city"},
				},
			},
		}),
	}

	converted, err := (&Adaptor{}).ConvertOpenAIResponsesRequest(nil, &relaycommon.RelayInfo{}, request)

	require.NoError(t, err)
	claudeRequest, ok := converted.(*dto.ClaudeRequest)
	require.True(t, ok)
	require.Len(t, claudeRequest.Tools, 1)
	toolChoice, ok := claudeRequest.ToolChoice.(*dto.ClaudeToolChoice)
	require.True(t, ok)
	assert.Equal(t, "any", toolChoice.Type)
}

func TestResponsesMaxOutputTokensReachClaudeWireBody(t *testing.T) {
	maxOutputTokens := uint(2048)
	info := &relaycommon.RelayInfo{
		RelayFormat: types.RelayFormatOpenAIResponses,
		ChannelMeta: &relaycommon.ChannelMeta{},
	}
	converted, err := (&Adaptor{}).ConvertOpenAIResponsesRequest(nil, info, dto.OpenAIResponsesRequest{
		Model:           "claude-test",
		Input:           mustResponsesRaw(t, "question"),
		MaxOutputTokens: &maxOutputTokens,
	})
	require.NoError(t, err)

	wireBody, err := relaycommon.CompileOutboundJSON(nil, converted, info, true)
	require.NoError(t, err)
	assert.Equal(t, uint64(maxOutputTokens), gjson.GetBytes(wireBody, "max_tokens").Uint())
	assert.False(t, gjson.GetBytes(wireBody, "max_output_tokens").Exists())
}

func TestConvertOpenAIResponsesRequestProjectsCanonicalHistoryBeforeClaudeConversion(t *testing.T) {
	maxOutputTokens := uint(2048)
	request := dto.OpenAIResponsesRequest{
		Model: "coding-auto",
		Input: mustResponsesRaw(t, []map[string]any{
			{"type": "reasoning", "id": "rs_1", "summary": []map[string]any{{"type": "summary_text", "text": "inspect"}}, "encrypted_content": "opaque"},
			{"type": "message", "role": "user", "content": []map[string]any{{"type": "input_text", "text": "continue"}}},
		}),
		MaxOutputTokens: &maxOutputTokens,
	}
	state, err := canonical.Parse(&request)
	require.NoError(t, err)
	info := &relaycommon.RelayInfo{
		RelayFormat:    types.RelayFormatOpenAIResponses,
		CanonicalState: &state,
		ChannelMeta:    &relaycommon.ChannelMeta{},
	}

	converted, err := (&Adaptor{}).ConvertOpenAIResponsesRequest(nil, info, request)
	require.NoError(t, err)
	claudeRequest, ok := converted.(*dto.ClaudeRequest)
	require.True(t, ok)
	assert.Contains(t, fmt.Sprint(claudeRequest.Messages), "continue")
	assert.NotContains(t, fmt.Sprint(claudeRequest.Messages), "opaque")
}

func TestConvertOpenAIRequestProjectsCanonicalHistoryBeforeClaudeConversion(t *testing.T) {
	maxTokens := uint(2048)
	canonicalRequest := &dto.ClaudeRequest{
		Model:     "claude",
		MaxTokens: &maxTokens,
		Messages: []dto.ClaudeMessage{
			{Role: "assistant", Content: []any{map[string]any{"type": "thinking", "thinking": "inspect", "signature": "opaque"}}},
			{Role: "user", Content: "continue"},
		},
	}
	state, err := canonical.Parse(canonicalRequest)
	require.NoError(t, err)
	info := &relaycommon.RelayInfo{
		RelayFormat:    types.RelayFormatOpenAI,
		CanonicalState: &state,
		ChannelMeta:    &relaycommon.ChannelMeta{},
	}
	request := &dto.GeneralOpenAIRequest{
		Model:     "coding-auto",
		MaxTokens: &maxTokens,
		Messages:  []dto.Message{{Role: "user", Content: "continue"}},
	}

	converted, err := (&Adaptor{}).ConvertOpenAIRequest(nil, info, request)
	require.NoError(t, err)
	claudeRequest, ok := converted.(*dto.ClaudeRequest)
	require.True(t, ok)
	assert.Contains(t, fmt.Sprint(claudeRequest.Messages), "opaque")
}

func TestHandleClaudeResponseDataWritesOpenAIResponsesToolCall(t *testing.T) {
	gin.SetMode(gin.TestMode)
	recorder := httptest.NewRecorder()
	context, _ := gin.CreateTestContext(recorder)
	info := &relaycommon.RelayInfo{
		RelayFormat:           types.RelayFormatOpenAIResponses,
		CanonicalConversation: &relaycommon.CanonicalConversationMeta{ResponseID: "virtual-response-1"},
		ChannelMeta:           &relaycommon.ChannelMeta{UpstreamModelName: "claude-test"},
	}
	claudeInfo := &ClaudeResponseInfo{Usage: &dto.Usage{}}
	upstream := dto.ClaudeResponse{
		Id:         "msg_1",
		Type:       "message",
		Model:      "coding-auto",
		StopReason: "tool_use",
		Content: []dto.ClaudeMediaMessage{
			{
				Type:  "tool_use",
				Id:    "call_1",
				Name:  "get_weather",
				Input: map[string]any{"city": "Shanghai"},
			},
		},
		Usage: &dto.ClaudeUsage{InputTokens: 20, OutputTokens: 10},
	}
	body, err := kitutil.Marshal(upstream)
	require.NoError(t, err)

	handleErr := HandleClaudeResponseData(context, info, claudeInfo, &http.Response{
		StatusCode: http.StatusOK,
		Header:     make(http.Header),
	}, body)

	require.Nil(t, handleErr)
	var response dto.OpenAIResponsesResponse
	require.NoError(t, kitutil.Unmarshal(recorder.Body.Bytes(), &response))
	assert.Equal(t, "virtual-response-1", response.ID)
	assert.Equal(t, "coding-auto", response.Model)
	require.Len(t, response.Output, 1)
	assert.Equal(t, "function_call", response.Output[0].Type)
	assert.Equal(t, "call_1", response.Output[0].CallId)
	assert.Equal(t, "get_weather", response.Output[0].Name)
}

func TestClaudeResponsesStreamHandlerWritesResponsesEvents(t *testing.T) {
	oldStreamingTimeout := constant.StreamingTimeout
	constant.StreamingTimeout = 30
	t.Cleanup(func() { constant.StreamingTimeout = oldStreamingTimeout })

	gin.SetMode(gin.TestMode)
	recorder := httptest.NewRecorder()
	context, _ := gin.CreateTestContext(recorder)
	context.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil)
	info := &relaycommon.RelayInfo{
		RelayFormat:           types.RelayFormatOpenAIResponses,
		CanonicalConversation: &relaycommon.CanonicalConversationMeta{ResponseID: "virtual-response-1"},
		ChannelMeta:           &relaycommon.ChannelMeta{UpstreamModelName: "claude-test"},
	}
	stream := strings.Join([]string{
		"data: {\"type\":\"message_start\",\"message\":{\"id\":\"msg_1\",\"model\":\"coding-auto\",\"usage\":{\"input_tokens\":2,\"output_tokens\":1}}}",
		"",
		"data: {\"type\":\"content_block_start\",\"index\":0,\"content_block\":{\"type\":\"text\",\"text\":\"\"}}",
		"",
		"data: {\"type\":\"content_block_delta\",\"index\":0,\"delta\":{\"type\":\"text_delta\",\"text\":\"OK\"}}",
		"",
		"data: {\"type\":\"message_delta\",\"delta\":{\"stop_reason\":\"end_turn\"},\"usage\":{\"output_tokens\":2}}",
		"",
		"data: {\"type\":\"message_stop\"}",
		"",
	}, "\n")
	response := &http.Response{
		StatusCode: http.StatusOK,
		Header:     http.Header{"Content-Type": []string{"text/event-stream"}},
		Body:       io.NopCloser(strings.NewReader(stream)),
	}

	usage, apiErr := ClaudeResponsesStreamHandler(context, response, info)

	require.Nil(t, apiErr)
	require.NotNil(t, usage)
	assert.Contains(t, recorder.Body.String(), "event: response.output_text.delta")
	assert.Contains(t, recorder.Body.String(), "\"delta\":\"OK\"")
	assert.Contains(t, recorder.Body.String(), "event: response.completed")
	assert.Contains(t, recorder.Body.String(), `"id":"virtual-response-1"`)
	assert.NotContains(t, recorder.Body.String(), "resp_")
	assert.Contains(t, recorder.Body.String(), "\"model\":\"claude-test\"")
}

func mustResponsesRaw(t *testing.T, value any) []byte {
	t.Helper()
	raw, err := kitutil.Marshal(value)
	require.NoError(t, err)
	return raw
}
