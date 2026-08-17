package oairesponses

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestOpenAIResponsesRequestToClaudeMessagesMapsReasoningControls(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name             string
		reasoning        *dto.Reasoning
		enableThinking   json.RawMessage
		wantThinkingType string
		wantEffort       string
	}{
		{
			name:             "none disables thinking",
			reasoning:        &dto.Reasoning{Effort: "none"},
			wantThinkingType: "disabled",
		},
		{
			name:             "high uses adaptive thinking",
			reasoning:        &dto.Reasoning{Effort: "high"},
			wantThinkingType: "adaptive",
			wantEffort:       "high",
		},
		{
			name:             "explicit disable overrides effort",
			reasoning:        &dto.Reasoning{Effort: "high"},
			enableThinking:   json.RawMessage(`false`),
			wantThinkingType: "disabled",
			wantEffort:       "high",
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			maxOutputTokens := uint(64)
			converted, err := OpenAIResponsesRequestToClaudeMessages(context.Background(), nil, &dto.OpenAIResponsesRequest{
				Model:           "claude-opus-4-8",
				Input:           json.RawMessage(`"answer directly"`),
				MaxOutputTokens: &maxOutputTokens,
				Reasoning:       test.reasoning,
				EnableThinking:  test.enableThinking,
			})

			require.NoError(t, err)
			require.NotNil(t, converted.Thinking)
			assert.Equal(t, test.wantThinkingType, converted.Thinking.Type)
			if test.wantEffort == "" {
				assert.Empty(t, converted.OutputConfig)
			} else {
				assert.JSONEq(t, `{"effort":"`+test.wantEffort+`"}`, string(converted.OutputConfig))
			}
		})
	}
}
