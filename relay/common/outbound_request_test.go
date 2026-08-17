package common

import (
	"encoding/json"
	"testing"

	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/relayconvert"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

func TestCompileOutboundJSONNativePassThroughPreservesUnknownAndAppliesPolicy(t *testing.T) {
	info := &RelayInfo{
		RelayFormat:             types.RelayFormatOpenAIResponses,
		FinalRequestRelayFormat: types.RelayFormatOpenAIResponses,
		ChannelMeta: &ChannelMeta{
			UpstreamModelName: "mapped-model",
			ChannelOtherSettings: dto.ChannelOtherSettings{
				DisableStore: true,
			},
			ParamOverride: map[string]interface{}{
				"prompt_cache_retention": "in_memory",
			},
		},
	}
	converted := &dto.OpenAIResponsesRequest{
		Model:                "mapped-model",
		Input:                json.RawMessage(`"question"`),
		PromptCacheRetention: json.RawMessage(`"24h"`),
	}

	got, err := CompileOutboundJSON(
		[]byte(`{"model":"source-model","input":"question","unknown_extension":{"n":9007199254740993},"store":true,"prompt_cache_retention":"24h"}`),
		converted,
		info,
		true,
	)
	require.NoError(t, err)

	assert.Equal(t, "mapped-model", gjson.GetBytes(got, "model").String())
	assert.Equal(t, "9007199254740993", gjson.GetBytes(got, "unknown_extension.n").Raw)
	assert.False(t, gjson.GetBytes(got, "store").Exists())
	assert.Equal(t, "in_memory", gjson.GetBytes(got, "prompt_cache_retention").String())
}

func TestCompileOutboundJSONExposesWireAndPolicyEffectsInAttemptTrace(t *testing.T) {
	info := &RelayInfo{
		RelayFormat: types.RelayFormatOpenAIResponses,
		ChannelMeta: &ChannelMeta{
			UpstreamModelName: "mapped-model",
			ChannelOtherSettings: dto.ChannelOtherSettings{
				DisableStore: true,
			},
			ParamOverride: map[string]interface{}{
				"prompt_cache_retention": "in_memory",
			},
		},
	}
	info.BeginRequestAttempt(0)
	request := &dto.OpenAIResponsesRequest{
		Model:                "mapped-model",
		Input:                json.RawMessage(`"question"`),
		PromptCacheRetention: json.RawMessage(`"24h"`),
	}
	result, err := relayconvert.ConvertRequest(nil, info, types.RelayFormatOpenAIResponses, request)
	require.NoError(t, err)
	info.RecordRequestConversionResult(result)

	wire, err := CompileOutboundJSON(
		[]byte(`{"model":"source-model","input":"question","unknown_extension":{"n":9007199254740993},"store":true,"prompt_cache_retention":"24h"}`),
		result.Value,
		info,
		true,
	)
	require.NoError(t, err)

	assert.Equal(t, "9007199254740993", gjson.GetBytes(wire, "unknown_extension.n").Raw)
	assert.False(t, gjson.GetBytes(wire, "store").Exists())
	assert.Equal(t, "in_memory", gjson.GetBytes(wire, "prompt_cache_retention").String())

	attempt := info.CurrentRequestAttempt()
	require.NotNil(t, attempt)
	assert.Equal(t, "native", attempt.Mode)
	assert.Equal(t, 3, len(attempt.DispositionStages))

	finalByPath := make(map[string]relayconvert.RequestFieldDisposition, len(attempt.FinalDispositions))
	for _, disposition := range attempt.FinalDispositions {
		finalByPath[disposition.Path] = disposition
	}
	retention := finalByPath["$.prompt_cache_retention"]
	assert.Equal(t, "channel_policy", retention.Stage)
	assert.Equal(t, relayconvert.RequestFieldDispositionTranslate, retention.Action)
	assert.Equal(t, relayconvert.RequestFieldDispositionChannelPolicy, retention.ReasonCode)
	store := finalByPath["$.store"]
	assert.Equal(t, "channel_policy", store.Stage)
	assert.Equal(t, relayconvert.RequestFieldDispositionDrop, store.Action)

	encoded, err := json.Marshal(attempt)
	require.NoError(t, err)
	assert.NotContains(t, string(encoded), "24h")
	assert.NotContains(t, string(encoded), "in_memory")
	assert.NotContains(t, string(encoded), "9007199254740993")
}

func TestCompileOutboundJSONCrossFormatNeverUsesSourceBody(t *testing.T) {
	info := &RelayInfo{
		RelayFormat:             types.RelayFormatClaude,
		FinalRequestRelayFormat: types.RelayFormatOpenAI,
		ChannelMeta:             &ChannelMeta{},
	}
	converted := &dto.GeneralOpenAIRequest{
		Model: "chat-target",
		Messages: []dto.Message{
			{Role: "user", Content: "question"},
		},
	}

	got, err := CompileOutboundJSON(
		[]byte(`{"model":"claude-source","max_tokens":128,"messages":[],"unknown_claude_field":true}`),
		converted,
		info,
		true,
	)
	require.NoError(t, err)

	assert.Equal(t, "chat-target", gjson.GetBytes(got, "model").String())
	assert.True(t, gjson.GetBytes(got, "messages").IsArray())
	assert.False(t, gjson.GetBytes(got, "unknown_claude_field").Exists())
	assert.False(t, gjson.GetBytes(got, "max_tokens").Exists())
}

func TestCompileOutboundJSONUnknownTargetFallsBackToConvertedBody(t *testing.T) {
	info := &RelayInfo{
		RelayFormat: types.RelayFormatClaude,
		ChannelMeta: &ChannelMeta{},
	}
	converted := &dto.GeneralOpenAIRequest{Model: "chat-target"}

	got, err := CompileOutboundJSON(
		[]byte(`{"model":"claude-source","unknown_claude_field":true}`),
		converted,
		info,
		true,
	)
	require.NoError(t, err)
	assert.Equal(t, "chat-target", gjson.GetBytes(got, "model").String())
	assert.False(t, gjson.GetBytes(got, "unknown_claude_field").Exists())
}

func TestCompileOutboundJSONVirtualCacheIsolationDisablesNativeSourcePassThrough(t *testing.T) {
	info := &RelayInfo{
		RelayFormat:                    types.RelayFormatOpenAIResponses,
		FinalRequestRelayFormat:        types.RelayFormatOpenAIResponses,
		VirtualCacheOwnsCacheSemantics: true,
		ChannelMeta:                    &ChannelMeta{},
	}
	info.BeginRequestAttempt(0)
	info.SetCurrentRequestAttemptCacheCapabilities(false, false, false)
	converted := &dto.OpenAIResponsesRequest{Model: "mapped-model", Input: json.RawMessage(`"question"`)}

	got, err := CompileOutboundJSON(
		[]byte(`{"model":"source-model","input":"question","prompt_cache_key":"session","unknown_extension":true}`),
		converted,
		info,
		true,
	)
	require.NoError(t, err)

	assert.Equal(t, "mapped-model", gjson.GetBytes(got, "model").String())
	assert.False(t, gjson.GetBytes(got, "prompt_cache_key").Exists())
	assert.False(t, gjson.GetBytes(got, "unknown_extension").Exists())
}

func TestCompileOutboundJSONVirtualCacheIsolationRunsAfterOverridesAndPreservesNumbers(t *testing.T) {
	info := &RelayInfo{
		RelayFormat:                    types.RelayFormatClaude,
		FinalRequestRelayFormat:        types.RelayFormatClaude,
		VirtualCacheOwnsCacheSemantics: true,
		ChannelMeta: &ChannelMeta{ParamOverride: map[string]interface{}{
			"cache_control":                      map[string]interface{}{"type": "ephemeral"},
			"messages.0.content.0.cache_control": map[string]interface{}{"type": "ephemeral"},
		}},
	}
	info.BeginRequestAttempt(0)
	info.SetCurrentRequestAttemptCacheCapabilities(false, false, false)
	converted := &dto.ClaudeRequest{
		Model: "claude-target",
		Tools: []any{map[string]any{
			"name": "inspect", "input_schema": map[string]any{
				"type": "object", "properties": map[string]any{
					"cache_control": map[string]any{"type": "string"},
				},
			},
		}},
		Messages: []dto.ClaudeMessage{{Role: "user", Content: []any{
			map[string]any{"type": "text", "text": "keep", "large": json.RawMessage(`9007199254740993`)},
		}}},
	}

	got, err := CompileOutboundJSON(nil, converted, info, true)
	require.NoError(t, err)

	assert.False(t, gjson.GetBytes(got, "cache_control").Exists())
	assert.False(t, gjson.GetBytes(got, "messages.0.content.0.cache_control").Exists())
	assert.Equal(t, "9007199254740993", gjson.GetBytes(got, "messages.0.content.0.large").Raw)
	assert.Equal(t, "string", gjson.GetBytes(got, "tools.0.input_schema.properties.cache_control.type").String())
}
