package routeplan

import (
	"encoding/json"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/relaykit/dto"
	relaytypes "github.com/QuantumNous/new-api/relaykit/types"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestIngressProtocolSupportsInitialAgentContracts(t *testing.T) {
	t.Parallel()

	assert.Equal(t, ProtocolOpenAIChat, IngressProtocol(relaytypes.RelayFormatOpenAI))
	assert.Equal(t, ProtocolOpenAIResponses, IngressProtocol(relaytypes.RelayFormatOpenAIResponses))
	assert.Equal(t, ProtocolAnthropicMessages, IngressProtocol(relaytypes.RelayFormatClaude))
	assert.Empty(t, IngressProtocol(relaytypes.RelayFormatGemini))
}

func TestExtractRequirementsDoesNotNeedPromptContent(t *testing.T) {
	t.Parallel()

	parallel := true
	request := &dto.GeneralOpenAIRequest{
		ParallelTooCalls: &parallel,
		ResponseFormat:   &dto.ResponseFormat{Type: "json_schema"},
		ReasoningEffort:  "high",
	}
	meta := &relaytypes.TokenCountMeta{
		CombineText: "private prompt that must not enter routing metadata",
		ToolsCount:  2,
		MaxTokens:   4_096,
	}

	requirements := ExtractRequirements(request, meta, 12_345, true)

	assert.Equal(t, int64(12_345), requirements.InputTokens)
	assert.Equal(t, int64(4_096), requirements.MaxOutputTokens)
	assert.True(t, requirements.Tools)
	assert.True(t, requirements.ParallelTools)
	assert.True(t, requirements.StructuredOutput)
	assert.True(t, requirements.Reasoning)
	assert.True(t, requirements.Streaming)
}

func TestExtractRequirementsHonorsExplicitResponsesParallelFalse(t *testing.T) {
	t.Parallel()

	request := &dto.OpenAIResponsesRequest{
		Tools:             json.RawMessage(`[{"type":"function"}]`),
		ParallelToolCalls: json.RawMessage(`false`),
		Reasoning:         &dto.Reasoning{Effort: "medium"},
	}

	requirements := ExtractRequirements(request, nil, 100, false)

	assert.True(t, requirements.Tools)
	assert.False(t, requirements.ParallelTools)
	assert.True(t, requirements.Reasoning)
	assert.Equal(t, ProtocolOpenAIResponses, requirements.IngressProtocol)
	assert.Equal(t, ThinkingEnabled, requirements.ThinkingMode)
	assert.Equal(t, "medium", requirements.RequestedEffort)
}

func TestExtractRequirementsCapturesRequiredToolChoice(t *testing.T) {
	tests := []struct {
		name    string
		request dto.Request
	}{
		{name: "openai chat", request: &dto.GeneralOpenAIRequest{ToolChoice: "required"}},
		{name: "openai responses", request: &dto.OpenAIResponsesRequest{ToolChoice: json.RawMessage(`"required"`)}},
		{name: "anthropic messages", request: &dto.ClaudeRequest{ToolChoice: map[string]any{"type": "any"}}},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			requirements := ExtractRequirements(test.request, nil, 1, false)
			assert.True(t, requirements.RequiredToolChoice)
			assert.True(t, requirements.Tools)
		})
	}
}

func TestExtractRequirementsMarksOnlyAnOpenToolContinuation(t *testing.T) {
	tests := []struct {
		name     string
		request  dto.Request
		expected bool
	}{
		{
			name: "chat tool result is open",
			request: &dto.GeneralOpenAIRequest{Messages: []dto.Message{
				{Role: "assistant", ToolCalls: json.RawMessage(`[{"id":"call_1"}]`)},
				{Role: "tool", ToolCallId: "call_1", Content: "result"},
			}},
			expected: true,
		},
		{
			name: "new user turn after historical tool result is closed",
			request: &dto.GeneralOpenAIRequest{Messages: []dto.Message{
				{Role: "tool", ToolCallId: "call_1", Content: "result"},
				{Role: "assistant", Content: "done"},
				{Role: "user", Content: "start the next task"},
			}},
		},
		{
			name: "Responses function output is open",
			request: &dto.OpenAIResponsesRequest{
				Input: json.RawMessage(`[{"type":"function_call_output","call_id":"call_1","output":"ok"}]`),
			},
			expected: true,
		},
		{
			name: "Claude tool result is open",
			request: &dto.ClaudeRequest{Messages: []dto.ClaudeMessage{{Role: "user", Content: []any{
				map[string]any{"type": "tool_result", "tool_use_id": "tool_1", "content": "ok"},
			}}}},
			expected: true,
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			assert.Equal(t, test.expected, ExtractRequirements(test.request, nil, 1, false).ToolContinuation)
		})
	}
}

func TestExtractRequirementsNormalizesThinkingAndEffort(t *testing.T) {
	tests := []struct {
		name     string
		request  dto.Request
		protocol string
		thinking string
		effort   string
	}{
		{
			name: "Claude adaptive",
			request: &dto.ClaudeRequest{Thinking: &dto.Thinking{Type: "adaptive"},
				OutputConfig: json.RawMessage(`{"effort":"xhigh"}`)},
			protocol: ProtocolAnthropicMessages, thinking: ThinkingEnabled, effort: "xhigh",
		},
		{
			name: "OpenAI explicit disable",
			request: &dto.GeneralOpenAIRequest{THINKING: json.RawMessage(`{"type":"disabled"}`),
				ReasoningEffort: "none"},
			protocol: ProtocolOpenAIChat, thinking: ThinkingDisabled,
		},
		{
			name:     "Responses enable thinking",
			request:  &dto.OpenAIResponsesRequest{EnableThinking: json.RawMessage(`true`)},
			protocol: ProtocolOpenAIResponses, thinking: ThinkingEnabled,
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			requirements := ExtractRequirements(test.request, nil, 1, false)
			assert.Equal(t, test.protocol, requirements.IngressProtocol)
			assert.Equal(t, test.thinking, requirements.ThinkingMode)
			assert.Equal(t, test.effort, requirements.RequestedEffort)
		})
	}
}

func TestApplyResolvedControlsMaterializesOnlyVirtualDefaults(t *testing.T) {
	tests := []struct {
		name    string
		request dto.Request
		verify  func(*testing.T, dto.Request)
	}{
		{
			name:    "Claude defaults",
			request: &dto.ClaudeRequest{},
			verify: func(t *testing.T, request dto.Request) {
				claude := request.(*dto.ClaudeRequest)
				require.NotNil(t, claude.Thinking)
				assert.Equal(t, "adaptive", claude.Thinking.Type)
				assert.JSONEq(t, `{"effort":"high"}`, string(claude.OutputConfig))
			},
		},
		{
			name:    "Responses defaults",
			request: &dto.OpenAIResponsesRequest{},
			verify: func(t *testing.T, request dto.Request) {
				responses := request.(*dto.OpenAIResponsesRequest)
				assert.JSONEq(t, `true`, string(responses.EnableThinking))
				require.NotNil(t, responses.Reasoning)
				assert.Equal(t, "high", responses.Reasoning.Effort)
			},
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			err := ApplyResolvedControls(test.request, Requirements{
				ThinkingMode: ThinkingEnabled, ResolvedEffort: EffortHigh,
			})
			require.NoError(t, err)
			test.verify(t, test.request)
		})
	}

	explicit := &dto.ClaudeRequest{
		Thinking:     &dto.Thinking{Type: "enabled", BudgetTokens: common.GetPointer(2048)},
		OutputConfig: json.RawMessage(`{"effort":"low"}`),
	}
	require.NoError(t, ApplyResolvedControls(explicit, Requirements{
		RequestedThinkingMode: ThinkingEnabled, ThinkingMode: ThinkingEnabled, RequestedEffort: "low", ResolvedEffort: "low",
	}))
	assert.Equal(t, "enabled", explicit.Thinking.Type)
	assert.Equal(t, 2048, explicit.Thinking.GetBudgetTokens())
	assert.JSONEq(t, `{"effort":"low"}`, string(explicit.OutputConfig))
}

func TestApplyAutoTransportControlsRestoresVSRDroppedFields(t *testing.T) {
	t.Run("enabled controls restore dropped fields", func(t *testing.T) {
		request := &dto.GeneralOpenAIRequest{}

		require.NoError(t, ApplyAutoTransportControls(request, AutoControlVersion, "on", "low"))

		assert.Equal(t, "low", request.ReasoningEffort)
		assert.JSONEq(t, `{"type":"enabled"}`, string(request.THINKING))
	})

	t.Run("disabled controls clear stale VSR effort", func(t *testing.T) {
		chat := &dto.GeneralOpenAIRequest{ReasoningEffort: "high", THINKING: json.RawMessage(`{"type":"enabled"}`)}
		responses := &dto.OpenAIResponsesRequest{
			Reasoning: &dto.Reasoning{Effort: "high", Summary: "auto"},
		}
		claude := &dto.ClaudeRequest{
			Thinking:     &dto.Thinking{Type: "enabled"},
			OutputConfig: json.RawMessage(`{"effort":"high","format":"compact"}`),
		}

		for _, request := range []dto.Request{chat, responses, claude} {
			require.NoError(t, ApplyAutoTransportControls(request, AutoControlVersion, "off", ""))
		}

		assert.Empty(t, chat.ReasoningEffort)
		assert.JSONEq(t, `{"type":"disabled"}`, string(chat.THINKING))
		require.NotNil(t, responses.Reasoning)
		assert.Empty(t, responses.Reasoning.Effort)
		assert.Equal(t, "auto", responses.Reasoning.Summary)
		assert.JSONEq(t, `false`, string(responses.EnableThinking))
		require.NotNil(t, claude.Thinking)
		assert.Equal(t, "disabled", claude.Thinking.Type)
		assert.JSONEq(t, `{"format":"compact"}`, string(claude.OutputConfig))
	})

	t.Run("rejects incomplete or contradictory controls", func(t *testing.T) {
		tests := []struct {
			thinking string
			effort   string
			message  string
		}{
			{thinking: "invalid", effort: "low", message: "invalid auto transport thinking mode"},
			{thinking: "", effort: "", message: "thinking mode is required"},
			{thinking: "on", effort: "", message: "effort is required"},
			{thinking: "off", effort: "low", message: "requires thinking to be enabled"},
		}
		for _, test := range tests {
			err := ApplyAutoTransportControls(&dto.GeneralOpenAIRequest{}, AutoControlVersion, test.thinking, test.effort)
			assert.ErrorContains(t, err, test.message)
		}
	})
}

func TestExtractRequirementsCapturesCacheSemantics(t *testing.T) {
	tests := []struct {
		name        string
		request     dto.Request
		wantRead    bool
		wantWrite5m bool
		wantWrite1h bool
	}{
		{
			name: "Claude default ephemeral cache",
			request: &dto.ClaudeRequest{Messages: []dto.ClaudeMessage{{Role: "user", Content: []any{
				map[string]any{"type": "text", "text": "stable", "cache_control": map[string]any{"type": "ephemeral"}},
			}}}},
			wantRead: true, wantWrite5m: true,
		},
		{
			name:     "Claude one hour cache",
			request:  &dto.ClaudeRequest{CacheControl: json.RawMessage(`{"type":"ephemeral","ttl":"1h"}`)},
			wantRead: true, wantWrite1h: true,
		},
		{
			name:     "Responses prompt cache key",
			request:  &dto.OpenAIResponsesRequest{PromptCacheKey: json.RawMessage(`"stable-prefix"`)},
			wantRead: true,
		},
		{
			name: "Chat long prompt retention",
			request: &dto.GeneralOpenAIRequest{
				PromptCacheKey: "stable-prefix", PromptCacheRetention: json.RawMessage(`"24h"`),
			},
			wantRead: true, wantWrite1h: true,
		},
		{
			name: "Responses long prompt retention in options",
			request: &dto.OpenAIResponsesRequest{
				PromptCacheOptions: json.RawMessage(`{"retention":"24h"}`),
			},
			wantRead: true, wantWrite1h: true,
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			requirements := ExtractRequirements(test.request, nil, 10, false)
			assert.Equal(t, test.wantRead, requirements.CacheRead)
			assert.Equal(t, test.wantWrite5m, requirements.CacheWrite5m)
			assert.Equal(t, test.wantWrite1h, requirements.CacheWrite1h)
		})
	}
}
