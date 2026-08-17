package service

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

func TestConvertRequestUsesCanonicalToolHistoryWithoutCrossProviderArtifact(t *testing.T) {
	request := &dto.OpenAIResponsesRequest{Model: "coding-auto", Input: []byte(`[
		{"type":"reasoning","id":"rs_1","summary":[{"type":"summary_text","text":"inspect"}],"encrypted_content":"opaque"},
		{"type":"function_call","call_id":"call_1","name":"read_file","arguments":"{\"path\":\"main.go\"}"},
		{"type":"function_call_output","call_id":"call_1","output":"package main"}
	]`)}
	state, err := canonical.Parse(request)
	require.NoError(t, err)
	info := &relaycommon.RelayInfo{RelayFormat: types.RelayFormatOpenAIResponses, CanonicalState: &state}
	result, err := ConvertRequest(nil, info, types.RelayFormatClaude, request)
	require.NoError(t, err)
	converted := result.Value.(*dto.ClaudeRequest)
	assert.Contains(t, fmt.Sprint(converted.Messages), "call_1")
	assert.NotContains(t, fmt.Sprint(converted.Messages), "opaque")
}

func TestConvertRequestReplaysMatchingAnthropicArtifact(t *testing.T) {
	maxTokens := uint(2048)
	request := &dto.ClaudeRequest{Model: "claude", MaxTokens: &maxTokens, Messages: []dto.ClaudeMessage{{Role: "assistant", Content: []any{
		map[string]any{"type": "thinking", "thinking": "inspect", "signature": "opaque"},
	}}}}
	state, err := canonical.Parse(request)
	require.NoError(t, err)
	info := &relaycommon.RelayInfo{RelayFormat: types.RelayFormatClaude, CanonicalState: &state}
	result, err := ConvertRequest(nil, info, types.RelayFormatClaude, request)
	require.NoError(t, err)
	converted := result.Value.(*dto.ClaudeRequest)
	assert.Contains(t, fmt.Sprint(converted.Messages), "opaque")
}

func TestConvertRequestRendersCanonicalThinkingIntentForClaude(t *testing.T) {
	request := &dto.OpenAIResponsesRequest{
		Model: "coding-auto", Input: []byte(`"continue"`), Reasoning: &dto.Reasoning{Effort: "high"},
	}
	state, err := canonical.Parse(request)
	require.NoError(t, err)
	state.Thinking.Mode = "enabled"
	state.Thinking.ResolvedEffort = "high"
	info := &relaycommon.RelayInfo{RelayFormat: types.RelayFormatOpenAIResponses, CanonicalState: &state}

	result, err := ConvertRequest(nil, info, types.RelayFormatClaude, request)
	require.NoError(t, err)
	converted := result.Value.(*dto.ClaudeRequest)
	require.NotNil(t, converted.Thinking)
	assert.Equal(t, "adaptive", converted.Thinking.Type)
	assert.JSONEq(t, `{"effort":"high"}`, string(converted.OutputConfig))
}

func TestConvertRequestClearsProviderHandlesAfterCanonicalResponsesProjection(t *testing.T) {
	request := &dto.OpenAIResponsesRequest{
		Model: "coding-auto", PreviousResponseID: "provider-response-id", Conversation: []byte(`"provider-conversation"`),
		Input: []byte(`"complete canonical history"`),
	}
	state, err := canonical.Parse(request)
	require.NoError(t, err)
	info := &relaycommon.RelayInfo{RelayFormat: types.RelayFormatOpenAIResponses, CanonicalState: &state}

	result, err := ConvertRequest(nil, info, types.RelayFormatOpenAIResponses, request)
	require.NoError(t, err)
	converted := result.Value.(*dto.OpenAIResponsesRequest)
	assert.Empty(t, converted.PreviousResponseID)
	assert.Empty(t, converted.Conversation)
}

func TestApplyAutoCanonicalProjectionCoversNativeResponsesValue(t *testing.T) {
	request := dto.OpenAIResponsesRequest{Model: "coding-auto", Input: []byte(`[
		{"role":"user","content":[{"type":"input_text","text":"inspect"}]},
		{"type":"reasoning","id":"rs_1","content":[{"type":"reasoning_text","text":"check files","annotations":null}]},
		{"type":"function_call","call_id":"call_1","name":"read_file","arguments":"{}"},
		{"type":"function_call_output","call_id":"call_1","output":"package main"}
	]`)}
	state, err := canonical.Parse(&request)
	require.NoError(t, err)
	info := &relaycommon.RelayInfo{RelayFormat: types.RelayFormatOpenAIResponses, CanonicalState: &state}

	projected, err := ApplyAutoCanonicalProjection(info, request)
	require.NoError(t, err)
	converted, ok := projected.(*dto.OpenAIResponsesRequest)
	require.True(t, ok)
	assert.NotContains(t, string(converted.Input), `"type":"reasoning"`)
	assert.Contains(t, string(converted.Input), `"type":"function_call_output"`)
}

func TestApplyAutoCanonicalProjectionFailsClosedOnNonPortableState(t *testing.T) {
	state := canonical.New()
	state.Turns = []canonical.Turn{{Role: "user", Parts: []canonical.Part{{
		Kind: "image", Role: "user", Raw: map[string]any{"type": "input_image"},
	}}}}
	require.NoError(t, state.Finalize())
	info := &relaycommon.RelayInfo{CanonicalState: &state}
	request := &dto.OpenAIResponsesRequest{
		Model:              "coding-auto",
		PreviousResponseID: "provider-response-id",
		Input:              []byte(`"continue"`),
	}

	_, err := ApplyAutoCanonicalProjection(info, request)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "non-portable parts")
	assert.Equal(t, "provider-response-id", request.PreviousResponseID)
}

func TestConvertRequestProjectsOnlyExactActiveCanonicalBranch(t *testing.T) {
	maxTokens := uint(2048)
	state := canonical.New()
	state.Turns = []canonical.Turn{{Role: "assistant", Parts: []canonical.Part{{
		Kind: canonical.PartVisibleReasoning, Role: "assistant", Text: "inspect",
	}}}}
	state.Artifacts = []canonical.Artifact{{
		Provider: "anthropic", Protocol: "messages",
		Profile: "candidate-a:10:claude:11:3:anthropic-messages:dialect-a", AdapterVersion: CanonicalAdapterRevision,
		TurnIndex: 0, PartIndex: 0, RawPayload: []byte(`{"type":"thinking","thinking":"inspect","signature":"opaque-a"}`), Lifecycle: "complete",
	}, {
		Provider: "anthropic", Protocol: "messages",
		Profile: "candidate-b:20:claude:22:4:anthropic-messages:dialect-b", AdapterVersion: CanonicalAdapterRevision,
		TurnIndex: 0, PartIndex: 0, RawPayload: []byte(`{"type":"thinking","thinking":"inspect","signature":"opaque-b"}`), Lifecycle: "complete",
	}}
	require.NoError(t, state.Finalize())
	info := &relaycommon.RelayInfo{
		RelayFormat: types.RelayFormatClaude, CanonicalState: &state,
		CanonicalConversation: &relaycommon.CanonicalConversationMeta{},
		ChannelMeta:           &relaycommon.ChannelMeta{ApiType: constant.APITypeAnthropic},
	}
	info.BeginRequestAttempt(0)
	info.SetCurrentRequestAttemptRoute("candidate-b", 20, "claude", 22, 4,
		"pricing-v1", dto.AutoTargetClaude, "dialect-b", 1)
	request := &dto.ClaudeRequest{Model: "claude", MaxTokens: &maxTokens}

	result, err := ConvertRequest(nil, info, types.RelayFormatClaude, request)
	require.NoError(t, err)
	converted := result.Value.(*dto.ClaudeRequest)
	assert.Contains(t, fmt.Sprint(converted.Messages), "opaque-b")
	assert.NotContains(t, fmt.Sprint(converted.Messages), "opaque-a")
	assert.Len(t, info.CanonicalState.Artifacts, 2, "projection must not mutate durable branch state")
	assert.Equal(t, "anthropic", info.CanonicalConversation.BranchProvider)
	assert.Equal(t, "messages", info.CanonicalConversation.BranchProtocol)
	assert.Equal(t, "candidate-b:20:claude:22:4:anthropic-messages:dialect-b", info.CanonicalConversation.BranchProfile)
	assert.Equal(t, CanonicalAdapterRevision, info.CanonicalConversation.AdapterRevision)
}

func TestConvertRequestKeepsOpenRouterAnthropicBranchPhysicalIdentity(t *testing.T) {
	maxTokens := uint(2048)
	profile := "candidate-openrouter:30:claude:31:5:anthropic-messages:openrouter"
	state := canonical.New()
	state.Turns = []canonical.Turn{{Role: "assistant", Parts: []canonical.Part{{
		Kind: canonical.PartVisibleReasoning, Role: "assistant", Text: "inspect",
	}}}}
	state.Artifacts = []canonical.Artifact{{
		Provider: "openrouter", Protocol: "messages", Profile: profile, AdapterVersion: CanonicalAdapterRevision,
		TurnIndex: 0, PartIndex: 0, RawPayload: []byte(`{"type":"thinking","thinking":"inspect","signature":"opaque-openrouter"}`), Lifecycle: "complete",
	}, {
		Provider: "anthropic", Protocol: "messages", Profile: profile, AdapterVersion: CanonicalAdapterRevision,
		TurnIndex: 0, PartIndex: 0, RawPayload: []byte(`{"type":"thinking","thinking":"inspect","signature":"wrong-family"}`), Lifecycle: "complete",
	}}
	require.NoError(t, state.Finalize())
	info := &relaycommon.RelayInfo{
		RelayFormat: types.RelayFormatClaude, CanonicalState: &state,
		CanonicalConversation: &relaycommon.CanonicalConversationMeta{},
		ChannelMeta:           &relaycommon.ChannelMeta{ApiType: constant.APITypeOpenRouter},
	}
	info.BeginRequestAttempt(0)
	info.SetCurrentRequestAttemptRoute("candidate-openrouter", 30, "claude", 31, 5,
		"pricing-v1", dto.AutoTargetClaude, "openrouter", 1)
	request := &dto.ClaudeRequest{Model: "claude", MaxTokens: &maxTokens}

	result, err := ConvertRequest(nil, info, types.RelayFormatClaude, request)
	require.NoError(t, err)
	converted := result.Value.(*dto.ClaudeRequest)
	assert.Contains(t, fmt.Sprint(converted.Messages), "opaque-openrouter")
	assert.NotContains(t, fmt.Sprint(converted.Messages), "wrong-family")
	assert.Equal(t, "openrouter", info.CanonicalConversation.BranchProvider)
	assert.Equal(t, "messages", info.CanonicalConversation.BranchProtocol)
	assert.Equal(t, profile, info.CanonicalConversation.BranchProfile)
	assert.Equal(t, "openrouter", info.CurrentRequestAttempt().ProviderFamily)
	assert.Len(t, info.CanonicalState.Artifacts, 2)
}

func TestConvertRequestFailsClosedWithoutExactCanonicalAttemptProfile(t *testing.T) {
	state := canonicalConversationTestState(t, "question", "answer")
	info := &relaycommon.RelayInfo{
		RelayFormat: types.RelayFormatOpenAIResponses, CanonicalState: &state,
		CanonicalConversation: &relaycommon.CanonicalConversationMeta{},
	}
	request := &dto.OpenAIResponsesRequest{Model: "model", Input: []byte(`"next"`)}

	_, err := ConvertRequest(nil, info, types.RelayFormatOpenAIResponses, request)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "exact active candidate profile")
}

func TestApplyAutoCanonicalProjectionSkipsPhysicalGeminiEnvelope(t *testing.T) {
	state, err := canonical.Parse(&dto.GeneralOpenAIRequest{
		Model:    "coding-auto",
		Messages: []dto.Message{{Role: "user", Content: "canonical history"}},
	})
	require.NoError(t, err)
	info := &relaycommon.RelayInfo{
		CanonicalState:        &state,
		CanonicalConversation: &relaycommon.CanonicalConversationMeta{},
	}
	physical := &dto.GeminiChatRequest{}

	projected, err := ApplyAutoCanonicalProjection(info, physical)
	require.NoError(t, err)
	assert.Same(t, physical, projected)
}
