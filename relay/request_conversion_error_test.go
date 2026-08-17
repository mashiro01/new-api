package relay

import (
	"errors"
	"net/http"
	"testing"

	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relaykit/relayconvert"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestRouteScopedConversionFailureIsRetryableWithoutTransport(t *testing.T) {
	info := &relaycommon.RelayInfo{RelayFormat: types.RelayFormatOpenAIResponses}
	info.BeginRequestAttempt(0)
	failure := &relayconvert.ConversionFailure{
		Scope: relayconvert.ConversionFailureScopeRoute,
		From:  types.RelayFormatOpenAIResponses,
		To:    types.RelayFormatClaude,
		Err:   errors.New("cache controls have no equivalent representation"),
	}

	relayErr := newAPIErrorFromRequestConversion(info, failure)
	info.FinishRequestAttempt(relaycommon.RequestAttemptOutcomeRouteIneligible, relaycommon.RequestFailureScopeRoute, 0)

	require.NotNil(t, relayErr)
	assert.Equal(t, http.StatusServiceUnavailable, relayErr.StatusCode)
	assert.Equal(t, types.ErrorCodeNoCompatibleChannel, relayErr.GetErrorCode())
	require.Len(t, info.RequestAttempts, 1)
	assert.Equal(t, "ineligible", info.RequestAttempts[0].Mode)
	assert.Equal(t, relaycommon.RequestAttemptOutcomeRouteIneligible, info.RequestAttempts[0].Outcome)
	assert.Zero(t, info.RequestAttempts[0].TransportCalls)
}
