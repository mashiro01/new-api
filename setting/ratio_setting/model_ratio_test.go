package ratio_setting

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestDefaultAutoCandidatePublishedPrices(t *testing.T) {
	savedRatios := ModelRatio2JSONString()
	savedCompletionRatios := CompletionRatio2JSONString()
	t.Cleanup(func() {
		require.NoError(t, UpdateModelRatioByJSONString(savedRatios))
		require.NoError(t, UpdateCompletionRatioByJSONString(savedCompletionRatios))
	})
	InitRatioSettings()

	tests := []struct {
		name            string
		model           string
		modelRatio      float64
		completionRatio float64
	}{
		{name: "opus 4.8", model: "claude-opus-4-8", modelRatio: 2.5, completionRatio: 5},
		{name: "sonnet 5", model: "claude-sonnet-5", modelRatio: 1, completionRatio: 5},
		{name: "opus 4.6", model: "claude-opus-4-6", modelRatio: 2.5, completionRatio: 5},
		{name: "deepseek v4 flash", model: "deepseek-v4-flash", modelRatio: 0.07, completionRatio: 2},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			ratio, ok, _ := GetModelRatio(test.model)
			require.True(t, ok)
			assert.InDelta(t, test.modelRatio, ratio, 1e-12)
			assert.InDelta(t, test.completionRatio, GetCompletionRatio(test.model), 1e-12)
		})
	}
}
