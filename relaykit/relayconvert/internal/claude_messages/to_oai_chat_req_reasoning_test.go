package claudemessages

import (
	"encoding/json"
	"testing"

	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestClaudeMessagesRequestToOpenAIChatPreservesAdaptiveThinkingAndEffort(t *testing.T) {
	t.Parallel()

	converted, err := ClaudeMessagesRequestToOpenAIChat(dto.ClaudeRequest{
		Model:        "claude-opus-4-8",
		Thinking:     &dto.Thinking{Type: "adaptive"},
		OutputConfig: json.RawMessage(`{"effort":"xhigh"}`),
		Messages:     []dto.ClaudeMessage{{Role: "user", Content: "solve this"}},
	}, nil)

	require.NoError(t, err)
	assert.Equal(t, "xhigh", converted.ReasoningEffort)
	assert.JSONEq(t, `{"type":"enabled"}`, string(converted.THINKING))
}
