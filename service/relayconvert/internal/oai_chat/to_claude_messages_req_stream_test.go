package oaichat

import (
	"testing"

	"github.com/QuantumNous/new-api/dto"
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
			got, err := OpenAIChatRequestToClaudeMessages(nil, dto.GeneralOpenAIRequest{
				Model:  "claude-sonnet-5",
				Stream: tt.stream,
				Messages: []dto.Message{{
					Role:    "user",
					Content: "hi",
				}},
			})
			if err != nil {
				t.Fatalf("convert request: %v", err)
			}
			if tt.wantStream == nil {
				if got.Stream != nil {
					t.Fatalf("stream = %v, want nil", *got.Stream)
				}
				return
			}
			if got.Stream == nil || *got.Stream != *tt.wantStream {
				t.Fatalf("stream = %v, want %v", got.Stream, *tt.wantStream)
			}
		})
	}
}
