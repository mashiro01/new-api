package oairesponses

import (
	"context"
	"testing"

	"github.com/QuantumNous/new-api/relaykit/dto"
	relaymedia "github.com/QuantumNous/new-api/relaykit/relayconvert/internal/media"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestOpenAIResponsesRequestToClaudeResolvesOnlyImageAndPDF(t *testing.T) {
	relaymedia.SetMediaResolver(relaymedia.MediaResolver{
		GetBase64Data: func(_ context.Context, source types.FileSource, _ ...string) (string, string, error) {
			if source.GetRawData() == "pdf-data" {
				return "cGRm", "application/pdf", nil
			}
			return "aW1hZ2U=", "image/png", nil
		},
	})
	t.Cleanup(func() { relaymedia.SetMediaResolver(relaymedia.MediaResolver{}) })

	imageRequest := &dto.OpenAIResponsesRequest{
		Model:           "claude-test",
		MaxOutputTokens: ptrUint(128),
		Input: mustRawMessage(t, []map[string]any{{
			"role": "user",
			"content": []map[string]any{{
				"type":      "input_image",
				"image_url": "https://example.test/image.png",
			}},
		}}),
	}
	converted, err := OpenAIResponsesRequestToClaudeMessages(context.Background(), nil, imageRequest)
	require.NoError(t, err)
	require.Len(t, converted.Messages, 1)
	imageParts, ok := converted.Messages[0].Content.([]dto.ClaudeMediaMessage)
	require.True(t, ok)
	require.Len(t, imageParts, 1)
	assert.Equal(t, "image", imageParts[0].Type)
	require.NotNil(t, imageParts[0].Source)
	assert.Equal(t, "image/png", imageParts[0].Source.MediaType)

	pdfRequest := &dto.OpenAIResponsesRequest{
		Model:           "claude-test",
		MaxOutputTokens: ptrUint(128),
		Input: mustRawMessage(t, []map[string]any{{
			"role": "user",
			"content": []map[string]any{{
				"type": "input_file",
				"file": map[string]any{
					"file_data": "pdf-data",
					"filename":  "notes.pdf",
				},
			}},
		}}),
	}
	converted, err = OpenAIResponsesRequestToClaudeMessages(context.Background(), nil, pdfRequest)
	require.NoError(t, err)
	require.Len(t, converted.Messages, 1)
	pdfParts, ok := converted.Messages[0].Content.([]dto.ClaudeMediaMessage)
	require.True(t, ok)
	require.Len(t, pdfParts, 1)
	assert.Equal(t, "document", pdfParts[0].Type)
	require.NotNil(t, pdfParts[0].Source)
	assert.Equal(t, "application/pdf", pdfParts[0].Source.MediaType)
}

func TestOpenAIResponsesRequestToClaudeRejectsUnsupportedOrUnresolvableMedia(t *testing.T) {
	relaymedia.SetMediaResolver(relaymedia.MediaResolver{
		GetBase64Data: func(context.Context, types.FileSource, ...string) (string, string, error) {
			return "aW1hZ2U=", "image/png", nil
		},
	})
	t.Cleanup(func() { relaymedia.SetMediaResolver(relaymedia.MediaResolver{}) })

	tests := []struct {
		name    string
		content map[string]any
		want    string
	}{
		{
			name: "audio",
			content: map[string]any{
				"type":        "input_audio",
				"input_audio": map[string]any{"data": "abc", "format": "wav"},
			},
			want: "input_audio",
		},
		{
			name: "video",
			content: map[string]any{
				"type":      "input_video",
				"video_url": "https://example.test/video.mp4",
			},
			want: "input_video",
		},
		{
			name: "non PDF file",
			content: map[string]any{
				"type": "input_file",
				"file": map[string]any{"file_data": "image-data", "filename": "image.png"},
			},
			want: "MIME type",
		},
		{
			name: "file id only",
			content: map[string]any{
				"type":    "input_file",
				"file_id": "file_123",
			},
			want: "file_id-only",
		},
		{
			name: "unknown content",
			content: map[string]any{
				"type": "input_archive",
			},
			want: "input_archive",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			req := &dto.OpenAIResponsesRequest{
				Model:           "claude-test",
				MaxOutputTokens: ptrUint(128),
				Input: mustRawMessage(t, []map[string]any{{
					"role":    "user",
					"content": []map[string]any{tt.content},
				}}),
			}
			_, err := OpenAIResponsesRequestToClaudeMessages(context.Background(), nil, req)
			require.Error(t, err)
			assert.Contains(t, err.Error(), tt.want)
		})
	}
}

func TestOpenAIResponsesRequestToClaudeDoesNotInventEmptyContent(t *testing.T) {
	req := &dto.OpenAIResponsesRequest{
		Model:           "claude-test",
		MaxOutputTokens: ptrUint(128),
		Input: mustRawMessage(t, []map[string]any{{
			"role":    "user",
			"content": []map[string]any{},
		}}),
	}

	converted, err := OpenAIResponsesRequestToClaudeMessages(context.Background(), nil, req)
	require.NoError(t, err)
	require.Len(t, converted.Messages, 1)
	parts, ok := converted.Messages[0].Content.([]dto.ClaudeMediaMessage)
	require.True(t, ok)
	assert.Empty(t, parts)
}

func ptrUint(value uint) *uint {
	return &value
}
