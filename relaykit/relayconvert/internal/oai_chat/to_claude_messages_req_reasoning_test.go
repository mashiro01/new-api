package oaichat

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestOpenAIChatRequestToClaudeMessagesPreservesIndependentThinkingAndEffort(t *testing.T) {
	t.Parallel()
	maxTokens := uint(4096)

	converted, err := OpenAIChatRequestToClaudeMessages(context.Background(), nil, dto.GeneralOpenAIRequest{
		Model:           "claude-opus-4-8",
		MaxTokens:       &maxTokens,
		ReasoningEffort: "high",
		THINKING:        json.RawMessage(`{"type":"disabled"}`),
		Messages:        []dto.Message{{Role: "user", Content: "answer directly"}},
	})

	require.NoError(t, err)
	require.NotNil(t, converted.Thinking)
	assert.Equal(t, "disabled", converted.Thinking.Type)
	assert.JSONEq(t, `{"effort":"high"}`, string(converted.OutputConfig))
}
