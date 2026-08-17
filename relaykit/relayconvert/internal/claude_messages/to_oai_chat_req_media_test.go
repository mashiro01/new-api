package claudemessages

import (
	"testing"

	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestClaudeMessagesRequestToOpenAIChatPreservesURLAndBase64Images(t *testing.T) {
	request := dto.ClaudeRequest{
		Model: "gpt-test",
		Messages: []dto.ClaudeMessage{{
			Role: "user",
			Content: []dto.ClaudeMediaMessage{
				{
					Type: "image",
					Source: &dto.ClaudeMessageSource{
						Type: "url",
						Url:  "https://example.test/image.png",
					},
				},
				{
					Type: "image",
					Source: &dto.ClaudeMessageSource{
						Type:      "base64",
						MediaType: "image/jpeg",
						Data:      "aW1hZ2U=",
					},
				},
			},
		}},
	}

	converted, err := ClaudeMessagesRequestToOpenAIChat(request, nil)
	require.NoError(t, err)
	require.Len(t, converted.Messages, 1)
	parts := converted.Messages[0].ParseContent()
	require.Len(t, parts, 2)
	assert.Equal(t, "https://example.test/image.png", parts[0].GetImageMedia().Url)
	assert.Equal(t, "data:image/jpeg;base64,aW1hZ2U=", parts[1].GetImageMedia().Url)
}

func TestClaudeMessagesRequestToOpenAIChatRejectsUnsupportedMedia(t *testing.T) {
	tests := []struct {
		name    string
		content dto.ClaudeMediaMessage
		want    string
	}{
		{
			name:    "missing image source",
			content: dto.ClaudeMediaMessage{Type: "image"},
			want:    "missing source",
		},
		{
			name: "document",
			content: dto.ClaudeMediaMessage{
				Type:   "document",
				Source: &dto.ClaudeMessageSource{Type: "base64", MediaType: "application/pdf", Data: "cGRm"},
			},
			want: "document",
		},
		{
			name:    "unknown",
			content: dto.ClaudeMediaMessage{Type: "audio"},
			want:    "audio",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := ClaudeMessagesRequestToOpenAIChat(dto.ClaudeRequest{
				Model: "gpt-test",
				Messages: []dto.ClaudeMessage{{
					Role:    "user",
					Content: []dto.ClaudeMediaMessage{tt.content},
				}},
			}, nil)
			require.Error(t, err)
			assert.Contains(t, err.Error(), tt.want)
		})
	}
}

func TestClaudeMessagesRequestToOpenAIChatPreservesTextWithToolUse(t *testing.T) {
	converted, err := ClaudeMessagesRequestToOpenAIChat(dto.ClaudeRequest{
		Model: "gpt-test",
		Messages: []dto.ClaudeMessage{{
			Role: "assistant",
			Content: []dto.ClaudeMediaMessage{
				{Type: "text", Text: ptrString("I will call the tool.")},
				{Type: "tool_use", Id: "call_1", Name: "lookup", Input: map[string]any{"q": "x"}},
			},
		}},
	}, nil)
	require.NoError(t, err)
	require.Len(t, converted.Messages, 1)
	parts := converted.Messages[0].ParseContent()
	require.Len(t, parts, 1)
	assert.Equal(t, "I will call the tool.", parts[0].Text)
	toolCalls := converted.Messages[0].ParseToolCalls()
	require.Len(t, toolCalls, 1)
	assert.Equal(t, "call_1", toolCalls[0].ID)
	assert.Equal(t, "lookup", toolCalls[0].Function.Name)
}

func TestClaudeMessagesRequestToOpenAIChatRejectsNonTextSystemBlock(t *testing.T) {
	_, err := ClaudeMessagesRequestToOpenAIChat(dto.ClaudeRequest{
		Model: "gpt-test",
		System: []dto.ClaudeMediaMessage{{
			Type:   "document",
			Source: &dto.ClaudeMessageSource{Type: "base64", MediaType: "application/pdf", Data: "cGRm"},
		}},
	}, nil)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "system content type")
}

func ptrString(value string) *string {
	return &value
}
