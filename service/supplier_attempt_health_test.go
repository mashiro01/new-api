package service

import (
	"context"
	"fmt"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	relaytypes "github.com/QuantumNous/new-api/relaykit/types"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestSupplierAttemptDrivesAutoCandidateCircuit(t *testing.T) {
	db := setupAutoChannelTestDB(t)
	require.NoError(t, db.AutoMigrate(&model.SupplierRequestAttempt{}, &model.AutoCandidateHealthState{}))
	previousThreshold := common.AutoCandidateFailureThreshold
	previousOpenSeconds := common.AutoCandidateOpenSeconds
	previousLeaseSeconds := common.AutoCandidateProbeLeaseSeconds
	previousEnabled := common.AutoCandidateHealthEnabled
	previousLedgerEnabled := common.AutoSupplierAttemptLedgerEnabled
	common.AutoCandidateFailureThreshold = 2
	common.AutoCandidateOpenSeconds = 30
	common.AutoCandidateProbeLeaseSeconds = 30
	common.AutoCandidateHealthEnabled = true
	common.AutoSupplierAttemptLedgerEnabled = true
	t.Cleanup(func() {
		common.AutoCandidateFailureThreshold = previousThreshold
		common.AutoCandidateOpenSeconds = previousOpenSeconds
		common.AutoCandidateProbeLeaseSeconds = previousLeaseSeconds
		common.AutoCandidateHealthEnabled = previousEnabled
		common.AutoSupplierAttemptLedgerEnabled = previousLedgerEnabled
	})

	for index := 0; index < 2; index++ {
		info := autoSupplierAttemptInfo(fmt.Sprintf("health-request-%d", index), 41)
		require.NoError(t, StartSupplierAttempt(info))
		require.NoError(t, BeginAutoCandidateAttempt(context.Background(), info))
		relayErr := relaytypes.NewOpenAIError(assert.AnError, relaytypes.ErrorCodeBadResponseStatusCode, 503)
		require.NoError(t, FinishSupplierAttempt(nil, info, relaycommon.RequestAttemptOutcomeTransportFailure, relayErr))
	}

	blocked := autoSupplierAttemptInfo("health-request-blocked", 41)
	require.NoError(t, StartSupplierAttempt(blocked))
	err := BeginAutoCandidateAttempt(context.Background(), blocked)
	assert.ErrorIs(t, err, model.ErrAutoCandidateCircuitOpen)
	require.NoError(t, FinishSupplierAttempt(nil, blocked, relaycommon.RequestAttemptOutcomeRouteIneligible, nil))
	var stored model.SupplierRequestAttempt
	require.NoError(t, db.Where("request_id = ?", blocked.RequestId).First(&stored).Error)
	assert.Equal(t, model.SupplierAttemptStatusIneligible, stored.Status)
	assert.False(t, stored.WasDispatched)
}

func TestCanceledSupplierAttemptHasNeutralTerminalStatus(t *testing.T) {
	db := setupAutoChannelTestDB(t)
	require.NoError(t, db.AutoMigrate(&model.SupplierRequestAttempt{}))
	previousLedgerEnabled := common.AutoSupplierAttemptLedgerEnabled
	common.AutoSupplierAttemptLedgerEnabled = true
	t.Cleanup(func() { common.AutoSupplierAttemptLedgerEnabled = previousLedgerEnabled })

	info := autoSupplierAttemptInfo("client-canceled", 41)
	require.NoError(t, StartSupplierAttempt(info))
	require.NoError(t, MarkSupplierAttemptDispatched(info))
	relayErr := relaytypes.NewErrorWithStatusCode(context.Canceled, relaytypes.ErrorCodeClientCanceled, 499)
	require.NoError(t, FinishSupplierAttempt(nil, info, relaycommon.RequestAttemptOutcomeCanceled, relayErr))

	var stored model.SupplierRequestAttempt
	require.NoError(t, db.Where("request_id = ?", info.RequestId).First(&stored).Error)
	assert.Equal(t, model.SupplierAttemptStatusCanceled, stored.Status)
	assert.True(t, stored.WasDispatched)
	assert.Equal(t, string(relaytypes.ErrorCodeClientCanceled), stored.ErrorCode)
	assert.Equal(t, 499, stored.HttpStatus)
}

func autoSupplierAttemptInfo(requestID string, channelID int) *relaycommon.RelayInfo {
	info := &relaycommon.RelayInfo{RequestId: requestID, RelayFormat: relaytypes.RelayFormatOpenAIResponses}
	info.BeginRequestAttempt(0)
	info.SetCurrentRequestAttemptRoute("primary", channelID, "upstream-model", 0, 0, "", "openai-responses", "", 0)
	return info
}
