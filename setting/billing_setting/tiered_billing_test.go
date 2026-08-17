package billing_setting

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestEstimatedCompletionTokens(t *testing.T) {
	assert.Equal(t, int64(DefaultEstimatedCompletionTokens), EstimatedCompletionTokens(0))
	assert.Equal(t, int64(DefaultEstimatedCompletionTokens), EstimatedCompletionTokens(-1))
	assert.Equal(t, int64(123), EstimatedCompletionTokens(123))
}
