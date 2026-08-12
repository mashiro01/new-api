package oaichat

import (
	"context"
	"testing"

	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/relayconvert/convmeta"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestOpenAIChatRequestToClaudeMessages_PreservesExplicitStreamValue(t *testing.T) {
	streamFalse := false
	streamTrue := true

	tests := []struct {
		name       string
		stream     *bool
		wantStream *bool
	}{
		{name: "explicit false", stream: &streamFalse, wantStream: &streamFalse},
		{name: "explicit true", stream: &streamTrue, wantStream: &streamTrue},
		{name: "omitted", stream: nil, wantStream: nil},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := OpenAIChatRequestToClaudeMessages(context.Background(), &convmeta.Values{
				Options: &convmeta.Options{
					Claude: convmeta.ClaudeOptions{
						DefaultMaxTokens: func(string) int { return 4096 },
					},
				},
			}, dto.GeneralOpenAIRequest{
				Model:  "claude-sonnet-5",
				Stream: tt.stream,
				Messages: []dto.Message{{
					Role:    "user",
					Content: "hi",
				}},
			})
			require.NoError(t, err)
			if tt.wantStream == nil {
				assert.Nil(t, got.Stream)
				return
			}
			require.NotNil(t, got.Stream)
			assert.Equal(t, *tt.wantStream, *got.Stream)
		})
	}
}
