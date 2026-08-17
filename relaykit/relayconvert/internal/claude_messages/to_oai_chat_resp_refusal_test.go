package claudemessages

import (
	"testing"

	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestResponseClaude2OpenAIPreservesNativeRefusal(t *testing.T) {
	response := ResponseClaude2OpenAI(&dto.ClaudeResponse{
		Id:         "msg-1",
		Model:      "claude-test",
		StopReason: "refusal",
		Content:    []dto.ClaudeMediaMessage{{Type: "refusal", Refusal: "I cannot help."}},
	})

	require.NotNil(t, response)
	require.Len(t, response.Choices, 1)
	require.NotNil(t, response.Choices[0].Message.Refusal)
	assert.Equal(t, "I cannot help.", *response.Choices[0].Message.Refusal)
	assert.Equal(t, "content_filter", response.Choices[0].FinishReason)
}

func TestStreamResponseClaude2OpenAIPreservesNativeRefusalDelta(t *testing.T) {
	response := StreamResponseClaude2OpenAI(&dto.ClaudeResponse{
		Type:  "content_block_delta",
		Delta: &dto.ClaudeMediaMessage{Type: "refusal_delta", Refusal: "I cannot "},
	})

	require.NotNil(t, response)
	require.Len(t, response.Choices, 1)
	require.NotNil(t, response.Choices[0].Delta.Refusal)
	assert.Equal(t, "I cannot ", *response.Choices[0].Delta.Refusal)
}
