package common

import (
	"testing"

	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestRelayInfoRequestAttemptsAreIsolatedAcrossRetries(t *testing.T) {
	info := &RelayInfo{RelayFormat: types.RelayFormatClaude}

	info.BeginRequestAttempt(0)
	info.AppendRequestConversion(types.RelayFormatOpenAI)
	info.FinalRequestRelayFormat = types.RelayFormatOpenAI
	info.FinishRequestAttempt(RequestAttemptOutcomeTransportFailure, RequestFailureScopeNone, 1)

	info.BeginRequestAttempt(1)
	info.AppendRequestConversion(types.RelayFormatClaude)
	info.FinalRequestRelayFormat = types.RelayFormatClaude
	info.FinishRequestAttempt(RequestAttemptOutcomeSuccess, RequestFailureScopeNone, 1)

	require.Len(t, info.RequestAttempts, 2)
	assert.Equal(t, []types.RelayFormat{types.RelayFormatClaude, types.RelayFormatOpenAI}, info.RequestAttempts[0].RequestConversion)
	assert.Equal(t, types.RelayFormatOpenAI, info.RequestAttempts[0].FinalRequestFormat)
	assert.Equal(t, RequestAttemptOutcomeTransportFailure, info.RequestAttempts[0].Outcome)

	assert.Equal(t, []types.RelayFormat{types.RelayFormatClaude}, info.RequestAttempts[1].RequestConversion)
	assert.Equal(t, types.RelayFormat(types.RelayFormatClaude), info.RequestAttempts[1].FinalRequestFormat)
	assert.Equal(t, RequestAttemptOutcomeSuccess, info.RequestAttempts[1].Outcome)

	assert.Equal(t, []types.RelayFormat{types.RelayFormatClaude}, info.RequestConversionChain)
	assert.Equal(t, types.RelayFormat(types.RelayFormatClaude), info.GetFinalRequestRelayFormat())
}

func TestRelayInfoFailedAttemptsDoNotProduceCompatibilityProjection(t *testing.T) {
	info := &RelayInfo{RelayFormat: types.RelayFormatOpenAIResponses}

	info.BeginRequestAttempt(0)
	info.AppendRequestConversion(types.RelayFormatOpenAI)
	info.FinishRequestAttempt(RequestAttemptOutcomeRouteIneligible, RequestFailureScopeRoute, 0)

	assert.Empty(t, info.SuccessfulRequestConversion())
}

func TestRelayInfoRequestAttemptUsesSafeMonotonicIdentifier(t *testing.T) {
	info := &RelayInfo{RelayFormat: types.RelayFormatOpenAI}

	info.BeginRequestAttempt(3)
	info.FinishRequestAttempt(RequestAttemptOutcomeInternalFailure, RequestFailureScopeInternal, 0)

	require.Len(t, info.RequestAttempts, 1)
	assert.Equal(t, "attempt-3", info.RequestAttempts[0].AttemptID)
	assert.Equal(t, 3, info.RequestAttempts[0].AttemptIndex)
	assert.Empty(t, info.RequestAttempts[0].ProviderFamily)
	assert.Empty(t, info.RequestAttempts[0].Dialect)
}

func TestRelayInfoRecordsClientVisibleOutputOnAttempt(t *testing.T) {
	info := &RelayInfo{RelayFormat: types.RelayFormatOpenAI}

	info.BeginRequestAttempt(0)
	info.MarkCurrentRequestAttemptOutputStarted()
	info.FinishRequestAttempt(RequestAttemptOutcomeTransportFailure, RequestFailureScopeNone, 1)

	require.Len(t, info.RequestAttempts, 1)
	assert.True(t, info.RequestAttempts[0].OutputStarted)
}
