package oaichat

import (
	"context"
	"testing"

	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/relayconvert/convmeta"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestOpenAIChatRequestToClaudeMessagesThinkingAdapterPreservesExplicitOutputLimit(t *testing.T) {
	t.Parallel()

	maxTokens := uint(1)
	converted, err := OpenAIChatRequestToClaudeMessages(context.Background(), &convmeta.Values{
		Options: &convmeta.Options{
			Claude: convmeta.ClaudeOptions{
				ThinkingAdapterEnabled:                true,
				ThinkingAdapterBudgetTokensPercentage: 0.8,
				DefaultMaxTokens:                      func(string) int { return 4096 },
			},
		},
	}, dto.GeneralOpenAIRequest{
		Model:     "claude-opus-4-6-thinking",
		MaxTokens: &maxTokens,
		Messages:  []dto.Message{{Role: "user", Content: "reply briefly"}},
	})

	require.NoError(t, err)
	require.NotNil(t, converted.MaxTokens)
	assert.Equal(t, maxTokens, *converted.MaxTokens)
	assert.Nil(t, converted.Thinking)
	assert.Equal(t, "claude-opus-4-6", converted.Model)
}

func TestOpenAIChatRequestToClaudeMessagesThinkingAdapterUsesAvailableOutputBudget(t *testing.T) {
	t.Parallel()

	maxTokens := uint(2048)
	converted, err := OpenAIChatRequestToClaudeMessages(context.Background(), &convmeta.Values{
		Options: &convmeta.Options{
			Claude: convmeta.ClaudeOptions{
				ThinkingAdapterEnabled:                true,
				ThinkingAdapterBudgetTokensPercentage: 0.5,
				DefaultMaxTokens:                      func(string) int { return 4096 },
			},
		},
	}, dto.GeneralOpenAIRequest{
		Model:     "claude-opus-4-6-thinking",
		MaxTokens: &maxTokens,
		Messages:  []dto.Message{{Role: "user", Content: "solve this"}},
	})

	require.NoError(t, err)
	require.NotNil(t, converted.MaxTokens)
	assert.Equal(t, maxTokens, *converted.MaxTokens)
	require.NotNil(t, converted.Thinking)
	require.NotNil(t, converted.Thinking.BudgetTokens)
	assert.Equal(t, 1024, *converted.Thinking.BudgetTokens)
}
