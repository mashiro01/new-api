package common

import (
	"testing"

	"github.com/QuantumNous/new-api/relaykit/relayconvert/canonical"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestFirstStreamOutputAdvancesCanonicalExecution(t *testing.T) {
	info := &RelayInfo{CanonicalExecution: canonical.NewExecution("req-1", "rev-0")}
	require.NoError(t, info.CanonicalExecution.Advance(canonical.StatusRouting))
	require.NoError(t, info.CanonicalExecution.Advance(canonical.StatusUpstreamStarted))
	info.IncrSendResponseCount()
	assert.Equal(t, canonical.StatusStreaming, info.CanonicalExecution.Status)
	assert.Empty(t, info.CanonicalExecutionError)
	info.IncrSendResponseCount()
	assert.Equal(t, canonical.StatusStreaming, info.CanonicalExecution.Status)
}
