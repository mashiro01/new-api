package gemini

import (
	"fmt"
	"testing"

	"github.com/QuantumNous/new-api/constant"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/relayconvert/canonical"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestConvertOpenAIResponsesRequestProjectsCanonicalStateBeforeGemini(t *testing.T) {
	maxOutputTokens := uint(2048)
	canonicalRequest := dto.OpenAIResponsesRequest{
		Model: "coding-auto",
		Input: mustGeminiRawMessage(t, []map[string]any{
			{"type": "reasoning", "id": "rs_1", "summary": []map[string]any{{"type": "summary_text", "text": "private"}}, "encrypted_content": "opaque"},
			{"type": "message", "role": "user", "content": []map[string]any{{"type": "input_text", "text": "canonical responses history"}}},
		}),
		MaxOutputTokens: &maxOutputTokens,
	}
	state, err := canonical.Parse(&canonicalRequest)
	require.NoError(t, err)
	info := geminiCanonicalInfo(state, types.RelayFormatOpenAIResponses, dto.AutoTargetResponses)
	request := dto.OpenAIResponsesRequest{
		Model: "coding-auto",
		Input: mustGeminiRawMessage(t, []map[string]any{
			{"type": "reasoning", "id": "rs_2", "summary": []map[string]any{{"type": "summary_text", "text": "raw private"}}, "encrypted_content": "raw-opaque"},
			{"type": "message", "role": "user", "content": []map[string]any{{"type": "input_text", "text": "raw incoming history"}}},
		}),
		MaxOutputTokens: &maxOutputTokens,
	}

	converted, err := (&Adaptor{}).ConvertOpenAIResponsesRequest(nil, info, request)
	require.NoError(t, err)
	geminiRequest, ok := converted.(*dto.GeminiChatRequest)
	require.True(t, ok)
	assert.Contains(t, fmt.Sprint(geminiRequest.Contents), "canonical responses history")
	assert.NotContains(t, fmt.Sprint(geminiRequest.Contents), "raw incoming history")
	assert.NotContains(t, fmt.Sprint(geminiRequest.Contents), "raw-opaque")
}

func TestConvertOpenAIRequestProjectsCanonicalStateBeforeGemini(t *testing.T) {
	canonicalRequest := &dto.GeneralOpenAIRequest{
		Model:    "coding-auto",
		Messages: []dto.Message{{Role: "user", Content: "canonical chat history"}},
	}
	state, err := canonical.Parse(canonicalRequest)
	require.NoError(t, err)
	info := geminiCanonicalInfo(state, types.RelayFormatOpenAI, dto.AutoTargetOpenAIChat)
	incoming := &dto.GeneralOpenAIRequest{
		Model:    "coding-auto",
		Messages: []dto.Message{{Role: "user", Content: "raw incoming history"}},
	}

	converted, err := (&Adaptor{}).ConvertOpenAIRequest(nil, info, incoming)
	require.NoError(t, err)
	geminiRequest, ok := converted.(*dto.GeminiChatRequest)
	require.True(t, ok)
	assert.Contains(t, fmt.Sprint(geminiRequest.Contents), "canonical chat history")
	assert.NotContains(t, fmt.Sprint(geminiRequest.Contents), "raw incoming history")
}

func TestConvertClaudeRequestProjectsCanonicalStateBeforeGemini(t *testing.T) {
	maxTokens := uint(2048)
	canonicalRequest := &dto.ClaudeRequest{
		Model:     "coding-auto",
		MaxTokens: &maxTokens,
		Messages: []dto.ClaudeMessage{
			{Role: "assistant", Content: []any{map[string]any{"type": "thinking", "thinking": "private", "signature": "opaque"}}},
			{Role: "user", Content: "canonical Claude history"},
		},
	}
	state, err := canonical.Parse(canonicalRequest)
	require.NoError(t, err)
	info := geminiCanonicalInfo(state, types.RelayFormatClaude, dto.AutoTargetClaude)
	incoming := &dto.ClaudeRequest{
		Model:     "coding-auto",
		MaxTokens: &maxTokens,
		Messages:  []dto.ClaudeMessage{{Role: "user", Content: "raw incoming history"}},
	}

	converted, err := (&Adaptor{}).ConvertClaudeRequest(nil, info, incoming)
	require.NoError(t, err)
	geminiRequest, ok := converted.(*dto.GeminiChatRequest)
	require.True(t, ok)
	assert.Contains(t, fmt.Sprint(geminiRequest.Contents), "canonical Claude history")
	assert.NotContains(t, fmt.Sprint(geminiRequest.Contents), "raw incoming history")
	assert.NotContains(t, fmt.Sprint(geminiRequest.Contents), "opaque")
}

func geminiCanonicalInfo(state canonical.State, relayFormat types.RelayFormat, targetProtocol string) *relaycommon.RelayInfo {
	info := &relaycommon.RelayInfo{
		OriginModelName:       "coding-auto",
		RelayFormat:           relayFormat,
		CanonicalState:        &state,
		CanonicalConversation: &relaycommon.CanonicalConversationMeta{},
		ChannelMeta: &relaycommon.ChannelMeta{
			ApiType:           constant.APITypeGemini,
			UpstreamModelName: "gemini-test",
		},
	}
	info.ApiType = constant.APITypeGemini
	info.UpstreamModelName = "gemini-test"
	info.BeginRequestAttempt(0)
	info.SetCurrentRequestAttemptRoute("candidate-gemini", 10, "gemini-test", 20, 1, "pricing-v1", targetProtocol, "dialect", 1)
	return info
}
