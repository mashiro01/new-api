package service

import (
	"testing"

	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relaykit/relayconvert/canonical"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestCanonicalExecutionTracksLogicalRequestAcrossSupplierAttempts(t *testing.T) {
	info := &relaycommon.RelayInfo{CanonicalExecution: canonical.NewExecution("req-1", "rev-0")}
	require.NoError(t, AdvanceCanonicalExecution(info, canonical.StatusRouting))
	require.NoError(t, AdvanceCanonicalExecution(info, canonical.StatusUpstreamStarted))
	require.NoError(t, AdvanceCanonicalExecution(info, canonical.StatusUpstreamStarted))
	require.NoError(t, FinishCanonicalExecution(info, true, false))
	assert.Equal(t, canonical.StatusCompleted, info.CanonicalExecution.Status)
}

func TestCanonicalExecutionMarksOutputFailureIncomplete(t *testing.T) {
	info := &relaycommon.RelayInfo{CanonicalExecution: canonical.NewExecution("req-1", "rev-0")}
	require.NoError(t, AdvanceCanonicalExecution(info, canonical.StatusRouting))
	require.NoError(t, AdvanceCanonicalExecution(info, canonical.StatusUpstreamStarted))
	require.NoError(t, FinishCanonicalExecution(info, false, true))
	assert.Equal(t, canonical.StatusIncomplete, info.CanonicalExecution.Status)
}
