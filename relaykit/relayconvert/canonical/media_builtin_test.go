package canonical

import (
	"context"
	"testing"

	"github.com/QuantumNous/new-api/relaykit/dto"
	relaymedia "github.com/QuantumNous/new-api/relaykit/relayconvert/internal/media"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestCanonicalMediaOrderingRoundTripsThroughResponsesAndChat(t *testing.T) {
	request := &dto.GeneralOpenAIRequest{
		Model: "vision-auto",
		Messages: []dto.Message{{Role: "user", Content: []any{
			map[string]any{"type": "text", "text": "look"},
			map[string]any{"type": "image_url", "image_url": map[string]any{"url": "https://example.test/a.png", "detail": "low"}},
			map[string]any{"type": "input_audio", "input_audio": map[string]any{"data": "audio", "format": "wav"}},
			map[string]any{"type": "file", "file": map[string]any{"file_id": "file_1", "filename": "notes.txt"}},
			map[string]any{"type": "video_url", "video_url": "https://example.test/v.mp4"},
		}}},
	}

	state, err := Parse(request)
	require.NoError(t, err)
	require.Len(t, state.Turns, 1)
	require.Len(t, state.Turns[0].Parts, 5)
	assert.Equal(t, []string{PartText, PartMedia, PartMedia, PartMedia, PartMedia}, []string{
		state.Turns[0].Parts[0].Kind,
		state.Turns[0].Parts[1].Kind,
		state.Turns[0].Parts[2].Kind,
		state.Turns[0].Parts[3].Kind,
		state.Turns[0].Parts[4].Kind,
	})
	assert.Equal(t, "image", state.Turns[0].Parts[1].Media.Type)
	assert.Equal(t, "low", state.Turns[0].Parts[1].Media.Detail)
	assert.Equal(t, "audio", state.Turns[0].Parts[2].Media.Type)
	assert.Equal(t, "file_1", state.Turns[0].Parts[3].Media.FileID)
	assert.Equal(t, "video", state.Turns[0].Parts[4].Media.Type)

	responses, err := state.ProjectOpenAIResponses("physical-responses", 1024)
	require.NoError(t, err)
	responseState, err := Parse(&responses)
	require.NoError(t, err)
	require.Len(t, responseState.Turns, 1)
	require.Len(t, responseState.Turns[0].Parts, 5)
	assert.Equal(t, "image", responseState.Turns[0].Parts[1].Media.Type)
	assert.Equal(t, "audio", responseState.Turns[0].Parts[2].Media.Type)
	assert.Equal(t, "file_1", responseState.Turns[0].Parts[3].Media.FileID)
	assert.Equal(t, "video", responseState.Turns[0].Parts[4].Media.Type)

	chat, err := state.ProjectOpenAIChat("physical-chat")
	require.NoError(t, err)
	require.Len(t, chat.Messages, 1)
	content := chat.Messages[0].ParseContent()
	require.Len(t, content, 5)
	assert.Equal(t, dto.ContentTypeText, content[0].Type)
	assert.Equal(t, dto.ContentTypeImageURL, content[1].Type)
	assert.Equal(t, dto.ContentTypeInputAudio, content[2].Type)
	assert.Equal(t, dto.ContentTypeFile, content[3].Type)
	assert.Equal(t, dto.ContentTypeVideoUrl, content[4].Type)
}

func TestCanonicalMediaRevisionChangesWhenSourceChanges(t *testing.T) {
	first, err := Parse(&dto.GeneralOpenAIRequest{Model: "vision-auto", Messages: []dto.Message{{
		Role: "user", Content: []any{map[string]any{"type": "image_url", "image_url": "https://example.test/a.png"}},
	}}})
	require.NoError(t, err)
	second, err := Parse(&dto.GeneralOpenAIRequest{Model: "vision-auto", Messages: []dto.Message{{
		Role: "user", Content: []any{map[string]any{"type": "image_url", "image_url": "https://example.test/b.png"}},
	}}})
	require.NoError(t, err)
	assert.NotEqual(t, first.Revision, second.Revision)
}

type resolverContextKey struct{}

func TestCanonicalClaudeProjectionPropagatesResolverContextAndCancellation(t *testing.T) {
	request := &dto.OpenAIResponsesRequest{
		Model:           "vision-auto",
		MaxOutputTokens: pointerUint(256),
		Input:           []byte(`[{"role":"user","content":[{"type":"input_image","image_url":"https://example.test/a.png"}]}]`),
	}
	state, err := Parse(request)
	require.NoError(t, err)

	seenContext := false
	relaymedia.SetMediaResolver(relaymedia.MediaResolver{
		GetBase64Data: func(ctx context.Context, _ types.FileSource, _ ...string) (string, string, error) {
			seenContext = ctx.Value(resolverContextKey{}) == "resolver-value"
			if err := ctx.Err(); err != nil {
				return "", "", err
			}
			return "aW1hZ2U=", "image/png", nil
		},
	})
	t.Cleanup(func() { relaymedia.SetMediaResolver(relaymedia.MediaResolver{}) })

	ctx := context.WithValue(context.Background(), resolverContextKey{}, "resolver-value")
	converted, err := state.ProjectClaudeWithContext(ctx, nil, "claude-sonnet", 256)
	require.NoError(t, err)
	require.NotEmpty(t, converted.Messages)
	assert.True(t, seenContext)

	cancelled, cancel := context.WithCancel(context.Background())
	cancel()
	_, err = state.ProjectClaudeWithContext(cancelled, nil, "claude-sonnet", 256)
	require.Error(t, err)
	assert.ErrorIs(t, err, context.Canceled)
}

func TestCanonicalResponsesBuiltinsReplayExactlyAndFailClosedCrossProtocol(t *testing.T) {
	req := &dto.OpenAIResponsesRequest{
		Model: "coding-auto",
		Tools: []byte(`[{"type":"web_search_preview","search_context_size":"high"}]`),
		Input: []byte(`[
			{"type":"message","role":"user","content":[{"type":"input_text","text":"find it"}]},
			{"type":"web_search_call","id":"ws_1","status":"completed","action":{"query":"canonical"}}
		]`),
	}
	state, err := Parse(req)
	require.NoError(t, err)
	require.Len(t, state.Tools, 1)
	assert.Equal(t, "web_search_preview", state.Tools[0].Type)
	require.Len(t, state.Turns, 2)
	require.Equal(t, PartBuiltinCall, state.Turns[1].Parts[0].Kind)

	responses, err := state.ProjectOpenAIResponses("physical-responses", 1024)
	require.NoError(t, err)
	assert.Contains(t, string(responses.Tools), `"type":"web_search_preview"`)
	assert.Contains(t, string(responses.Input), `"type":"web_search_call"`)
	assert.Contains(t, string(responses.Input), `"ws_1"`)

	_, err = state.ProjectOpenAIChat("physical-chat")
	var routeErr *types.RouteIneligibleError
	require.ErrorAs(t, err, &routeErr)
	_, err = state.ProjectClaude("claude-sonnet", 1024)
	require.ErrorAs(t, err, &routeErr)
}

func pointerUint(value uint) *uint { return &value }
