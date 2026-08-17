package canonical

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/relayconvert/convmeta"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestParseOpenAIResponsesBuildsStableCanonicalRevision(t *testing.T) {
	req := &dto.OpenAIResponsesRequest{Model: "coding-auto", Input: []byte(`"inspect repository"`), Reasoning: &dto.Reasoning{Effort: "high"}}
	state, err := Parse(req)
	require.NoError(t, err)
	assert.Equal(t, SchemaVersion, state.SchemaVersion)
	assert.Equal(t, "high", state.Thinking.RequestedEffort)
	assert.Len(t, state.Turns, 1)
	assert.NotEmpty(t, state.Revision)

	repeat, err := Parse(req)
	require.NoError(t, err)
	assert.Equal(t, state.Revision, repeat.Revision)
}

func TestParseOpenAIThinkingControls(t *testing.T) {
	tests := []struct {
		name    string
		request dto.Request
		mode    string
	}{
		{
			name: "responses disabled",
			request: &dto.OpenAIResponsesRequest{
				Model: "coding-auto", Input: []byte(`"inspect"`), EnableThinking: []byte(`false`),
			},
			mode: "disabled",
		},
		{
			name: "chat enabled",
			request: &dto.GeneralOpenAIRequest{
				Model: "coding-auto", Messages: []dto.Message{{Role: "user", Content: "inspect"}}, THINKING: []byte(`{"type":"enabled"}`),
			},
			mode: "enabled",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			state, err := Parse(tt.request)
			require.NoError(t, err)
			assert.Equal(t, tt.mode, state.Thinking.Mode)
		})
	}
}

func TestParseOpenAIThinkingControlsTreatsNullAsAbsentAndRejectsConflict(t *testing.T) {
	state, err := Parse(&dto.OpenAIResponsesRequest{
		Model: "coding-auto", Input: []byte(`"inspect"`), EnableThinking: []byte(`null`),
	})
	require.NoError(t, err)
	assert.Equal(t, "auto", state.Thinking.Mode)

	_, err = Parse(&dto.GeneralOpenAIRequest{
		Model: "coding-auto", Messages: []dto.Message{{Role: "user", Content: "inspect"}},
		ReasoningEffort: "none", THINKING: []byte(`{"type":"enabled"}`),
	})
	require.ErrorContains(t, err, "thinking is enabled but reasoning effort is disabled")
}

func TestParseClaudeAdaptiveThinkingNormalizesCanonicalIntent(t *testing.T) {
	state, err := Parse(&dto.ClaudeRequest{
		Model: "claude", Thinking: &dto.Thinking{Type: "adaptive"},
		OutputConfig: []byte(`{"effort":"high"}`),
		Messages:     []dto.ClaudeMessage{{Role: "user", Content: "inspect"}},
	})
	require.NoError(t, err)
	assert.Equal(t, "enabled", state.Thinking.Mode)
	assert.Equal(t, "high", state.Thinking.RequestedEffort)
}

func TestParseOpenAIResponsesCompactionUsesPortableInputEnvelope(t *testing.T) {
	req := &dto.OpenAIResponsesCompactionRequest{
		Model:        "coding-auto",
		Instructions: []byte(`"keep tools stable"`),
		Input:        []byte(`[{"type":"message","role":"user","content":[{"type":"input_text","text":"summary"}]}]`),
		Reasoning:    &dto.Reasoning{Effort: "medium"},
	}

	state, err := Parse(req)
	require.NoError(t, err)
	require.Len(t, state.Turns, 1)
	assert.Equal(t, "summary", state.Turns[0].Parts[0].Text)
	assert.Equal(t, "keep tools stable", state.Instructions[0].Text)
	assert.Equal(t, "medium", state.Thinking.RequestedEffort)
	assert.NotEmpty(t, state.Revision)
}

func TestParseOpenAIResponsesInfersMessageTypeFromRole(t *testing.T) {
	req := &dto.OpenAIResponsesRequest{
		Model: "coding-auto",
		Input: []byte(`[{"role":"user","content":[{"type":"input_text","text":"inspect repository"}]}]`),
	}

	state, err := Parse(req)
	require.NoError(t, err)
	require.Len(t, state.Turns, 1)
	assert.Equal(t, "user", state.Turns[0].Role)
	require.Len(t, state.Turns[0].Parts, 1)
	assert.Equal(t, "inspect repository", state.Turns[0].Parts[0].Text)
}

func TestCanonicalRefusalProjectsWithProtocolSpecificSemantics(t *testing.T) {
	refusal := "I cannot help with that request."
	state, err := Parse(&dto.GeneralOpenAIRequest{Model: "coding-auto", Messages: []dto.Message{{
		Role: "assistant", Refusal: &refusal,
	}}})
	require.NoError(t, err)
	require.True(t, state.PortableProjectionReady())
	require.Len(t, state.Turns, 1)
	require.Len(t, state.Turns[0].Parts, 1)
	assert.Equal(t, PartRefusal, state.Turns[0].Parts[0].Kind)
	assert.Equal(t, refusal, state.Turns[0].Parts[0].Text)

	chat, err := state.ProjectOpenAIChat("gpt-5")
	require.NoError(t, err)
	require.Len(t, chat.Messages, 1)
	assert.Nil(t, chat.Messages[0].Content)
	require.NotNil(t, chat.Messages[0].Refusal)
	assert.Equal(t, refusal, *chat.Messages[0].Refusal)

	responses, err := state.ProjectOpenAIResponses("gpt-5", 2048)
	require.NoError(t, err)
	assert.Contains(t, string(responses.Input), `"type":"refusal"`)
	assert.Contains(t, string(responses.Input), refusal)

	claude, err := state.ProjectClaude("claude-sonnet", 2048)
	require.NoError(t, err)
	var refusalBlock map[string]any
	for _, message := range claude.Messages {
		content, ok := message.Content.([]any)
		if !ok {
			continue
		}
		for _, raw := range content {
			if block, ok := raw.(map[string]any); ok && block["text"] == refusal {
				refusalBlock = block
			}
		}
	}
	require.NotNil(t, refusalBlock)
	assert.Equal(t, "text", refusalBlock["type"], "Anthropic has no refusal block; exact text is the documented equivalent")
	assert.Equal(t, refusal, refusalBlock["text"])
}

func TestParseOpenAIResponsesRefusalContentIsPortable(t *testing.T) {
	state, err := Parse(&dto.OpenAIResponsesRequest{Model: "coding-auto", Input: []byte(`[
		{"type":"message","role":"assistant","content":[{"type":"refusal","refusal":"not allowed"}]}
	]`)})
	require.NoError(t, err)
	require.Len(t, state.Turns, 1)
	require.Len(t, state.Turns[0].Parts, 1)
	assert.Equal(t, PartRefusal, state.Turns[0].Parts[0].Kind)
	assert.Equal(t, "not allowed", state.Turns[0].Parts[0].Text)
}

func TestCanonicalErrorPartNeverProjectsAsConversationTurn(t *testing.T) {
	state := New()
	state.Turns = []Turn{{Role: "assistant", Parts: []Part{{Kind: PartError, Role: "assistant", Raw: map[string]any{"message": "upstream failed"}}}}}
	require.NoError(t, state.Finalize())
	assert.False(t, state.PortableProjectionReady())
	_, err := state.ProjectOpenAIChat("gpt-5")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "non-portable")
}

func TestParseOpenAIChatPreservesTypedContent(t *testing.T) {
	req := &dto.GeneralOpenAIRequest{Model: "coding-auto", Messages: []dto.Message{{
		Role:    "user",
		Content: []any{map[string]any{"type": "text", "text": "inspect"}},
	}}}

	state, err := Parse(req)
	require.NoError(t, err)
	require.Len(t, state.Turns, 1)
	require.Len(t, state.Turns[0].Parts, 1)
	assert.Equal(t, PartText, state.Turns[0].Parts[0].Kind)
	assert.Equal(t, "inspect", state.Turns[0].Parts[0].Text)
}

func TestParseRejectsMalformedTypedParts(t *testing.T) {
	tests := []struct {
		name    string
		request any
	}{
		{
			name: "responses malformed image",
			request: &dto.OpenAIResponsesRequest{Model: "coding-auto", Input: []byte(`[
					{"type":"message","role":"user","content":[{"type":"input_image","image_url":{}}]}
				]`)},
		},
		{
			name: "claude missing image source",
			request: &dto.ClaudeRequest{Model: "claude", Messages: []dto.ClaudeMessage{{Role: "user", Content: []any{
				map[string]any{"type": "image"},
			}}}},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := Parse(tt.request)
			require.Error(t, err)
			assert.NotEmpty(t, err.Error())
		})
	}
}

func TestParseClaudeSeparatesVisibleThinkingFromProviderArtifacts(t *testing.T) {
	req := &dto.ClaudeRequest{Model: "claude", System: "be concise", Messages: []dto.ClaudeMessage{{Role: "assistant", Content: []any{
		map[string]any{"type": "thinking", "thinking": "inspect first", "signature": "opaque"},
		map[string]any{"type": "tool_use", "id": "call-1", "name": "run_tests", "input": map[string]any{"package": "./..."}},
	}}}}
	state, err := Parse(req)
	require.NoError(t, err)
	require.Len(t, state.Turns[0].Parts, 2)
	assert.Equal(t, PartVisibleReasoning, state.Turns[0].Parts[0].Kind)
	assert.Equal(t, PartToolCallBatch, state.Turns[0].Parts[1].Kind)
	assert.Equal(t, "call-1", state.Turns[0].Parts[1].CallID)
	assert.Equal(t, "opaque", state.Turns[0].Parts[0].Raw["signature"])
	require.Len(t, state.Artifacts, 1)
	assert.Equal(t, "anthropic", state.Artifacts[0].Provider)
	assert.JSONEq(t, `{"type":"thinking","thinking":"inspect first","signature":"opaque"}`, string(state.Artifacts[0].RawPayload))
	projected, err := state.ProjectClaude("claude", 2048)
	require.NoError(t, err)
	assert.Contains(t, fmt.Sprint(projected.Messages), "opaque")
	chat, err := state.ProjectOpenAIChat("deepseek")
	require.NoError(t, err)
	assert.NotContains(t, fmt.Sprint(chat.Messages), "opaque")
}

func TestCanonicalProjectionPreservesToolBatchAcrossOpenAIAndClaude(t *testing.T) {
	req := &dto.GeneralOpenAIRequest{Model: "coding-auto", ReasoningEffort: "high", Messages: []dto.Message{
		{Role: "assistant", ToolCalls: []byte(`[{"id":"call-1","type":"function","function":{"name":"run_tests","arguments":"{}"}},{"id":"call-2","type":"function","function":{"name":"git_diff","arguments":"{}"}}]`)},
		{Role: "tool", ToolCallId: "call-1", Content: "ok"},
	}}
	state, err := Parse(req)
	require.NoError(t, err)
	chat, err := state.ProjectOpenAIChat("gpt-5")
	require.NoError(t, err)
	require.Len(t, chat.Messages, 2)
	assert.Contains(t, string(chat.Messages[0].ToolCalls), "call-2")
	assert.Equal(t, "call-1", chat.Messages[1].ToolCallId)
	claude, err := state.ProjectClaude("claude-sonnet", 2048)
	require.NoError(t, err)
	var foundToolUse map[string]any
	for _, message := range claude.Messages {
		content, ok := message.Content.([]any)
		if !ok {
			continue
		}
		for _, raw := range content {
			if block, ok := raw.(map[string]any); ok && block["type"] == "tool_use" {
				foundToolUse = block
			}
		}
	}
	require.NotNil(t, foundToolUse)
	assert.Contains(t, []string{"call-1", "call-2"}, foundToolUse["id"])
}

func TestCanonicalProjectionPreservesDeepSeekReasoningOnToolTurn(t *testing.T) {
	state := New()
	state.Turns = []Turn{{Role: "assistant", Parts: []Part{
		{Kind: PartVisibleReasoning, Role: "assistant", Text: "need the file"},
		{Kind: PartToolCallBatch, Role: "assistant", CallID: "call-1", Name: "read_file", Arguments: map[string]any{"path": "main.go"}},
	}}}
	require.NoError(t, state.Finalize())

	request, err := state.ProjectOpenAIChat("deepseek-v4")
	require.NoError(t, err)
	require.Len(t, request.Messages, 1)
	require.NotNil(t, request.Messages[0].ReasoningContent)
	assert.Equal(t, "need the file", *request.Messages[0].ReasoningContent)
	assert.Nil(t, request.Messages[0].Content, "visible reasoning must not leak into ordinary Chat text")
	assert.NotEmpty(t, request.Messages[0].ToolCalls)
}

func TestCanonicalProjectionMapsClaudeEffortAndThinkingIntent(t *testing.T) {
	state := New()
	state.Thinking = ThinkingIntent{Mode: "enabled", RequestedEffort: "medium", ResolvedEffort: "high"}
	state.Turns = []Turn{{Role: "user", Parts: []Part{{Kind: PartText, Role: "user", Text: "solve"}}}}
	require.NoError(t, state.Finalize())

	request, err := state.ProjectClaude("claude-opus", 4096)
	require.NoError(t, err)
	require.NotNil(t, request.Thinking)
	assert.Equal(t, "adaptive", request.Thinking.Type)
	assert.JSONEq(t, `{"effort":"high"}`, string(request.OutputConfig))
}

func TestCanonicalProjectionMapsThinkingIntentToOpenAIChat(t *testing.T) {
	tests := []struct {
		name   string
		mode   string
		effort string
		want   string
	}{
		{name: "disabled", mode: "disabled", want: "none"},
		{name: "enabled", mode: "enabled", effort: "high", want: "high"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			state := New()
			state.Thinking = ThinkingIntent{Mode: tt.mode, ResolvedEffort: tt.effort}
			state.Turns = []Turn{{Role: "user", Parts: []Part{{Kind: PartText, Role: "user", Text: "solve"}}}}
			require.NoError(t, state.Finalize())

			request, err := state.ProjectOpenAIChatWithContext(context.Background(), &convmeta.Values{
				Options: &convmeta.Options{OpenAIChatThinkingControlSupported: true},
			}, "physical-chat")
			require.NoError(t, err)
			assert.Equal(t, tt.want, request.ReasoningEffort)
			assert.JSONEq(t, `{"type":"`+tt.mode+`"}`, string(request.THINKING))
		})
	}
}

func TestCanonicalProjectionDoesNotSendThinkingExtensionToNativeOpenAI(t *testing.T) {
	state := New()
	state.Thinking = ThinkingIntent{Mode: "enabled", ResolvedEffort: "high"}
	state.Turns = []Turn{{Role: "user", Parts: []Part{{Kind: PartText, Role: "user", Text: "solve"}}}}
	require.NoError(t, state.Finalize())

	request, err := state.ProjectOpenAIChat("gpt-5")
	require.NoError(t, err)
	assert.Equal(t, "high", request.ReasoningEffort)
	assert.Empty(t, request.THINKING)
}

func TestResponsesCanonicalStatePreservesToolHistoryAndIsolatesEncryptedReasoning(t *testing.T) {
	req := &dto.OpenAIResponsesRequest{
		Model: "coding-auto",
		Input: []byte(`[
			{"type":"message","role":"user","content":[{"type":"input_text","text":"inspect"}]},
			{"type":"reasoning","id":"rs_1","summary":[{"type":"summary_text","text":"check files"}],"encrypted_content":"opaque"},
			{"type":"function_call","call_id":"call_1","name":"read_file","arguments":"{\"path\":\"main.go\"}"},
			{"type":"function_call_output","call_id":"call_1","output":"package main"}
		]`),
		Tools: []byte(`[{"type":"function","name":"read_file","description":"read","parameters":{"type":"object"}}]`),
	}
	state, err := Parse(req)
	require.NoError(t, err)
	require.Len(t, state.Artifacts, 1)
	assert.Equal(t, "openai", state.Artifacts[0].Provider)
	assert.Equal(t, "rs_1", state.Artifacts[0].SourceID)
	require.Len(t, state.Tools, 1)
	responses, err := state.ProjectOpenAIResponses("physical-responses", 2048)
	require.NoError(t, err)
	assert.Contains(t, string(responses.Input), "opaque")

	chat, err := state.ProjectOpenAIChat("physical-chat")
	require.NoError(t, err)
	require.Len(t, chat.Messages, 3)
	assert.Contains(t, string(chat.Messages[1].ToolCalls), `"call_1"`)
	assert.Equal(t, "call_1", chat.Messages[2].ToolCallId)

	claude, err := state.ProjectClaude("physical-claude", 2048)
	require.NoError(t, err)
	var toolUse map[string]any
	for _, message := range claude.Messages {
		content, ok := message.Content.([]any)
		if !ok {
			continue
		}
		for _, raw := range content {
			if block, ok := raw.(map[string]any); ok && block["type"] == "tool_use" {
				toolUse = block
			}
		}
	}
	require.NotNil(t, toolUse)
	assert.Equal(t, "call_1", toolUse["id"])
	assert.Equal(t, map[string]any{"path": "main.go"}, toolUse["input"])
	assert.NotContains(t, fmt.Sprint(claude.Messages), "opaque")
}

func TestResponsesCanonicalStateDoesNotReplayUnencryptedReasoningItem(t *testing.T) {
	req := &dto.OpenAIResponsesRequest{
		Model: "coding-auto",
		Input: []byte(`[
			{"role":"user","content":[{"type":"input_text","text":"inspect"}]},
			{"type":"reasoning","id":"rs_1","content":[{"type":"reasoning_text","text":"check files","annotations":null}],"status":"","role":""},
			{"type":"function_call","call_id":"call_1","name":"read_file","arguments":"{}"},
			{"type":"function_call_output","call_id":"call_1","output":"package main"}
		]`),
	}
	state, err := Parse(req)
	require.NoError(t, err)
	assert.Empty(t, state.Artifacts)

	projected, err := state.ProjectOpenAIResponses("physical-responses", 2048)
	require.NoError(t, err)
	assert.NotContains(t, string(projected.Input), `"type":"reasoning"`)
	assert.Contains(t, string(projected.Input), `"type":"function_call"`)
	assert.Contains(t, string(projected.Input), `"type":"function_call_output"`)
}

func TestPrefixIdentityIsTenantScopedAndIgnoresProviderArtifacts(t *testing.T) {
	state, err := Parse(&dto.GeneralOpenAIRequest{Model: "coding-auto", Messages: []dto.Message{{Role: "user", Content: "same"}}})
	require.NoError(t, err)
	first, err := state.PrefixIdentity([]byte("secret"), "tenant-a", "coding-auto", "tokenizer-v1")
	require.NoError(t, err)
	second, err := state.PrefixIdentity([]byte("secret"), "tenant-b", "coding-auto", "tokenizer-v1")
	require.NoError(t, err)
	assert.NotEqual(t, first, second)
	state.Artifacts = append(state.Artifacts, Artifact{Provider: "claude", Payload: map[string]any{"signature": "private"}})
	third, err := state.PrefixIdentity([]byte("secret"), "tenant-a", "coding-auto", "tokenizer-v1")
	require.NoError(t, err)
	assert.Equal(t, first, third)
}

func TestPrefixChainKeepsStablePrefixAndRejectsQuoteMismatch(t *testing.T) {
	first, err := Parse(&dto.GeneralOpenAIRequest{Model: "coding-auto", Messages: []dto.Message{{Role: "system", Content: "stable"}, {Role: "user", Content: "one"}}})
	require.NoError(t, err)
	second, err := Parse(&dto.GeneralOpenAIRequest{Model: "coding-auto", Messages: []dto.Message{{Role: "system", Content: "stable"}, {Role: "user", Content: "two"}}})
	require.NoError(t, err)
	left, err := first.PrefixChain([]byte("secret"), "tenant-a", "coding-auto", "contract-v1", "tokenizer-v1", []int64{10, 4})
	require.NoError(t, err)
	right, err := second.PrefixChain([]byte("secret"), "tenant-a", "coding-auto", "contract-v1", "tokenizer-v1", []int64{10, 4})
	require.NoError(t, err)
	require.Len(t, left, 2)
	assert.Equal(t, left[0].TokenHash, right[0].TokenHash)
	assert.NotEqual(t, left[1].TokenHash, right[1].TokenHash)
	quote := CacheQuote{RequestID: "req-1", PrefixHash: left[0].TokenHash, Status: VirtualCacheHit, TotalTokens: 10, ReadTokens: 10, ExpiresAt: time.Now().Add(time.Minute)}
	require.NoError(t, CommitDecision(quote, "req-1", left[0].TokenHash, time.Now()))
	assert.Error(t, CommitDecision(quote, "req-2", left[0].TokenHash, time.Now()))
}
