package claude

import (
	"encoding/json"
	"testing"

	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestApplyReasoningControls(t *testing.T) {
	tests := []struct {
		name             string
		effort           string
		expectedThinking string
		expectedEffort   string
	}{
		{name: "disable", effort: "none", expectedThinking: "disabled"},
		{name: "minimal alias", effort: "minimal", expectedThinking: "adaptive", expectedEffort: "low"},
		{name: "high", effort: "high", expectedThinking: "adaptive", expectedEffort: "high"},
		{name: "maximum", effort: "max", expectedThinking: "adaptive", expectedEffort: "max"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			request := &dto.ClaudeRequest{OutputConfig: json.RawMessage(`{"format":"json"}`)}
			require.NoError(t, ApplyReasoningControls(request, test.effort))
			require.NotNil(t, request.Thinking)
			assert.Equal(t, test.expectedThinking, request.Thinking.Type)
			if test.expectedEffort == "" {
				assert.JSONEq(t, `{"format":"json"}`, string(request.OutputConfig))
				return
			}
			assert.JSONEq(t, `{"format":"json","effort":"`+test.expectedEffort+`"}`, string(request.OutputConfig))
			assert.Equal(t, "summarized", request.Thinking.Display)
		})
	}
}

func TestApplyThinkingControlOverridesEffortThinkingMode(t *testing.T) {
	request := &dto.ClaudeRequest{}
	require.NoError(t, ApplyReasoningControls(request, "high"))
	require.NoError(t, ApplyThinkingControl(request, "disabled"))

	require.NotNil(t, request.Thinking)
	assert.Equal(t, "disabled", request.Thinking.Type)
	assert.JSONEq(t, `{"effort":"high"}`, string(request.OutputConfig))
}
