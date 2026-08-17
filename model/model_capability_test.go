package model

import (
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestParseModelCapabilitiesValidatesStaticBoundary(t *testing.T) {
	tests := []struct {
		name      string
		value     string
		expected  *ModelCapabilities
		errorText string
	}{
		{name: "unknown", value: "null"},
		{
			name:  "complete coding model",
			value: `{"context_window_tokens":262144,"max_output_tokens":32768,"protocols":[" OPENAI-RESPONSES ","anthropic-messages"],"thinking_modes":["enabled","disabled"],"effort_levels":["low","high"],"tools":true,"required_tool_choice":true,"parallel_tools":true,"structured_output":true,"reasoning":true,"streaming":true,"cache_read":true,"cache_write_5m":true}`,
			expected: &ModelCapabilities{
				ContextWindowTokens: 262144, MaxOutputTokens: 32768,
				Protocols:     []string{ModelProtocolOpenAIResponses, ModelProtocolAnthropicMessages},
				ThinkingModes: []string{"enabled", "disabled"}, EffortLevels: []string{"low", "high"},
				Tools: true, RequiredToolChoice: true, ParallelTools: true, StructuredOutput: true, Reasoning: true,
				Streaming: true, CacheRead: true, CacheWrite5m: true,
			},
		},
		{name: "invalid token limits", value: `{"context_window_tokens":100,"max_output_tokens":101,"protocols":["openai-chat"]}`, errorText: "invalid token limits"},
		{name: "parallel tools without tools", value: `{"context_window_tokens":100,"max_output_tokens":10,"protocols":["openai-chat"],"parallel_tools":true}`, errorText: "parallel tools"},
		{name: "required tool choice without tools", value: `{"context_window_tokens":100,"max_output_tokens":10,"protocols":["openai-chat"],"required_tool_choice":true}`, errorText: "required tool choice"},
		{name: "cache write without read", value: `{"context_window_tokens":100,"max_output_tokens":10,"protocols":["openai-chat"],"cache_write_1h":true}`, errorText: "cache writes"},
	}
	for _, item := range tests {
		t.Run(item.name, func(t *testing.T) {
			capabilities, err := ParseModelCapabilities(JSONValue(item.value))
			if item.errorText != "" {
				require.ErrorContains(t, err, item.errorText)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, item.expected, capabilities)
		})
	}
}

func TestResolveModelCapabilitiesUsesMostSpecificRule(t *testing.T) {
	originalDB := DB
	db, err := gorm.Open(sqlite.Open("file:model_capabilities?mode=memory&cache=shared"), &gorm.Config{})
	require.NoError(t, err)
	DB = db
	t.Cleanup(func() { DB = originalDB })
	require.NoError(t, db.AutoMigrate(&Model{}))

	capabilityJSON := func(contextTokens int64) JSONValue {
		encoded, marshalErr := common.Marshal(ModelCapabilities{
			ContextWindowTokens: contextTokens, MaxOutputTokens: 32_768,
			Protocols: []string{ModelProtocolOpenAIResponses}, Streaming: true,
		})
		require.NoError(t, marshalErr)
		return JSONValue(encoded)
	}
	require.NoError(t, db.Create(&[]Model{
		{ModelName: "claude-", NameRule: NameRulePrefix, Status: 1, Capabilities: capabilityJSON(200_000)},
		{ModelName: "claude-opus-", NameRule: NameRulePrefix, Status: 1, Capabilities: capabilityJSON(262_144)},
		{ModelName: "claude-opus-4-8", NameRule: NameRuleExact, Status: 1, Capabilities: capabilityJSON(300_000)},
		{ModelName: "disabled-model", NameRule: NameRuleExact, Status: 0, Capabilities: capabilityJSON(999_999)},
	}).Error)
	require.NoError(t, db.Model(&Model{}).Where("model_name = ?", "disabled-model").Update("status", 0).Error)

	exact, err := ResolveModelCapabilities("claude-opus-4-8")
	require.NoError(t, err)
	require.NotNil(t, exact)
	assert.Equal(t, int64(300_000), exact.Capabilities.ContextWindowTokens)
	assert.Equal(t, NameRuleExact, exact.SourceRule)
	assert.Positive(t, exact.SourceModelID)
	assert.Len(t, exact.Digest, 64)

	prefix, err := ResolveModelCapabilities("claude-opus-4-6")
	require.NoError(t, err)
	require.NotNil(t, prefix)
	assert.Equal(t, int64(262_144), prefix.Capabilities.ContextWindowTokens)
	assert.Equal(t, NameRulePrefix, prefix.SourceRule)
	assert.NotEqual(t, exact.Digest, prefix.Digest)

	unknown, err := ResolveModelCapabilities("disabled-model")
	require.NoError(t, err)
	assert.Nil(t, unknown)
}
