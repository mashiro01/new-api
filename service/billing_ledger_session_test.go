package service

import (
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestBillingLedgerOrdinaryRelayWalletLifecycle(t *testing.T) {
	enableBillingLedgerForTest(t)
	ctx, info := setupWalletBillingFixture(t, 841, 941, "ledger-wallet", 1_000)
	info.ForcePreConsume = false
	info.RelayFormat = types.RelayFormatOpenAI

	require.Nil(t, PreConsumeBilling(ctx, 100, info))
	require.IsType(t, &LedgerBillingSession{}, info.Billing)
	assertWalletAndTokenQuota(t, info, 900, 900, 100)
	require.Nil(t, PreConsumeBilling(ctx, 150, info))
	assertWalletAndTokenQuota(t, info, 850, 850, 150)

	require.NoError(t, MarkBillingDispatched(info))
	require.NoError(t, SettleBilling(ctx, info, 120))
	require.NoError(t, SettleBilling(ctx, info, 120))
	assertWalletAndTokenQuota(t, info, 880, 880, 120)
	assertBillingLedgerStatus(t, info.RequestId, model.BillingLedgerStatusSettled, 150, 120)

	// Recreate the request-scoped service object to simulate process-local state
	// loss. The durable request record remains the source of truth.
	replayed := *info
	replayed.Billing = nil
	require.Nil(t, PreConsumeBilling(ctx, 100, &replayed))
	require.NoError(t, SettleBilling(ctx, &replayed, 120))
	assertWalletAndTokenQuota(t, &replayed, 880, 880, 120)
}

func TestBillingLedgerRecordsVirtualAndProviderCacheEvidence(t *testing.T) {
	enableBillingLedgerForTest(t)
	ctx, info := setupWalletBillingFixture(t, 899, 999, "ledger-cache-evidence", 1_000)
	info.ForcePreConsume = false
	info.RelayFormat = types.RelayFormatOpenAI
	require.Nil(t, PreConsumeBilling(ctx, 100, info))
	require.NoError(t, model.RecordBillingCacheEvidence(info.RequestId, model.BillingCacheEvidence{
		CachePolicyRevision: "virtual-cache-v1", TokenizerRevision: "tokenizer-v1", VirtualPrefixHash: "abc",
		VirtualCacheStatus: "hit", VirtualCacheReadTokens: 80, ProviderCacheReadTokens: 40,
	}))
	var ledger model.BillingLedger
	require.NoError(t, model.DB.Where("request_id = ?", info.RequestId).First(&ledger).Error)
	assert.Equal(t, "hit", ledger.VirtualCacheStatus)
	assert.Equal(t, int64(80), ledger.VirtualCacheReadTokens)
	assert.Equal(t, int64(40), ledger.ProviderCacheReadTokens)
}

func TestBillingLedgerOrdinaryRelayFailureRefundsOnce(t *testing.T) {
	enableBillingLedgerForTest(t)
	ctx, info := setupWalletBillingFixture(t, 842, 942, "ledger-refund", 1_000)
	info.ForcePreConsume = false
	info.RelayFormat = types.RelayFormatClaude

	require.Nil(t, PreConsumeBilling(ctx, 100, info))
	require.NoError(t, MarkBillingDispatched(info))
	require.NoError(t, MarkBillingFailed(info))
	info.Billing.Refund(ctx)
	info.Billing.Refund(ctx)

	assertWalletAndTokenQuota(t, info, 1_000, 1_000, 0)
	assertBillingLedgerStatus(t, info.RequestId, model.BillingLedgerStatusRefunded, 100, 0)
}

func TestCanceledAfterOutputSettlesReservationAndWritesConsumeLog(t *testing.T) {
	enableBillingLedgerForTest(t)
	ctx, info := setupWalletBillingFixture(t, 847, 947, "ledger-canceled-after-output", 1_000)
	require.NoError(t, model.DB.AutoMigrate(&model.BillingLogOutbox{}))
	require.NoError(t, model.LOG_DB.AutoMigrate(&model.Log{}))
	info.ForcePreConsume = false
	info.RelayFormat = types.RelayFormatClaude
	info.OriginModelName = "newapi-auto"
	info.ChannelMeta = &relaycommon.ChannelMeta{ChannelId: 17}
	info.UsingGroup = "default"
	info.IsStream = true
	info.BeginRequestAttempt(0)
	attempt := info.CurrentRequestAttempt()
	attempt.PromptTokens = 80
	attempt.CompletionTokens = 20
	attempt.OutputStarted = true

	require.Nil(t, PreConsumeBilling(ctx, 100, info))
	require.NoError(t, MarkBillingDispatched(info))
	require.NoError(t, SettleCanceledBillingAfterOutput(ctx, info))
	info.Billing.Refund(ctx)

	assertWalletAndTokenQuota(t, info, 900, 900, 100)
	assertBillingLedgerStatus(t, info.RequestId, model.BillingLedgerStatusSettled, 100, 100)
	var logs []model.Log
	require.NoError(t, model.LOG_DB.Where("request_id = ? AND type = ?", info.RequestId, 2).Find(&logs).Error)
	require.Len(t, logs, 1)
	assert.Equal(t, 100, logs[0].Quota)
	assert.Equal(t, 80, logs[0].PromptTokens)
	assert.Equal(t, 20, logs[0].CompletionTokens)
}

func TestBillingLedgerOrdinaryRelayRetryLifecycle(t *testing.T) {
	enableBillingLedgerForTest(t)
	ctx, info := setupWalletBillingFixture(t, 846, 946, "ledger-retry", 1_000)
	info.ForcePreConsume = false
	info.RelayFormat = types.RelayFormatOpenAI

	require.Nil(t, PreConsumeBilling(ctx, 100, info))
	require.NoError(t, MarkBillingDispatched(info))
	require.NoError(t, MarkBillingFailed(info))
	require.Nil(t, PreConsumeBilling(ctx, 150, info))
	require.NoError(t, MarkBillingDispatched(info))
	require.NoError(t, SettleBilling(ctx, info, 130))

	assertWalletAndTokenQuota(t, info, 870, 870, 130)
	assertBillingLedgerStatus(t, info.RequestId, model.BillingLedgerStatusSettled, 150, 130)
}

func TestBillingLedgerSelectsAndSettlesSubscription(t *testing.T) {
	enableBillingLedgerForTest(t)
	ctx, info := setupSubscriptionBillingFixture(t, 843, 943, 1043, 1143, "ledger-subscription")
	info.ForcePreConsume = false
	info.RelayFormat = types.RelayFormatOpenAIResponses

	require.Nil(t, PreConsumeBilling(ctx, 100, info))
	assert.Equal(t, BillingSourceSubscription, info.BillingSource)
	assert.Equal(t, 1143, info.SubscriptionId)
	assert.EqualValues(t, 100, info.SubscriptionPreConsumed)
	assert.EqualValues(t, 100, info.SubscriptionAmountUsedAfterPreConsume)
	require.NoError(t, MarkBillingDispatched(info))
	require.NoError(t, SettleBilling(ctx, info, 60))

	var subscription model.UserSubscription
	require.NoError(t, model.DB.First(&subscription, info.SubscriptionId).Error)
	assert.EqualValues(t, 60, subscription.AmountUsed)
	assert.EqualValues(t, -40, info.SubscriptionPostDelta)
	assertWalletAndTokenQuota(t, info, 1_000, 940, 60)
	assertBillingLedgerStatus(t, info.RequestId, model.BillingLedgerStatusSettled, 100, 60)
	var legacyRecords int64
	require.NoError(t, model.DB.Model(&model.SubscriptionPreConsumeRecord{}).Count(&legacyRecords).Error)
	assert.Zero(t, legacyRecords)
}

func TestBillingLedgerRejectsLegacyBatchQuotaUpdates(t *testing.T) {
	enableBillingLedgerForTest(t)
	common.BatchUpdateEnabled = true
	ctx, info := setupWalletBillingFixture(t, 844, 944, "ledger-batch-conflict", 1_000)
	info.ForcePreConsume = false
	info.RelayFormat = types.RelayFormatOpenAI

	apiErr := PreConsumeBilling(ctx, 100, info)
	require.NotNil(t, apiErr)
	assert.Nil(t, info.Billing)
	assertWalletAndTokenQuota(t, info, 1_000, 1_000, 0)
	var count int64
	require.NoError(t, model.DB.Model(&model.BillingLedger{}).Count(&count).Error)
	assert.Zero(t, count)
}

func TestBillingLedgerMaintenanceRecoversPreDispatchReservation(t *testing.T) {
	enableBillingLedgerForTest(t)
	ctx, info := setupWalletBillingFixture(t, 845, 945, "ledger-maintenance", 1_000)
	info.ForcePreConsume = false
	info.RelayFormat = types.RelayFormatOpenAI
	require.Nil(t, PreConsumeBilling(ctx, 100, info))
	require.NoError(t, model.DB.Model(&model.BillingLedger{}).
		Where("request_id = ?", info.RequestId).
		UpdateColumn("updated_at", int64(10)).Error)

	runSubscriptionQuotaResetOnce()

	assertWalletAndTokenQuota(t, info, 1_000, 1_000, 0)
	assertBillingLedgerStatus(t, info.RequestId, model.BillingLedgerStatusRefunded, 100, 0)
}

func TestBillingLedgerEligibilityExcludesNonOrdinaryRelay(t *testing.T) {
	oldEnabled := common.BillingLedgerEnabled
	common.BillingLedgerEnabled = true
	t.Cleanup(func() { common.BillingLedgerEnabled = oldEnabled })

	tests := []struct {
		name string
		info relaycommon.RelayInfo
		want bool
	}{
		{name: "openai", info: relaycommon.RelayInfo{RelayFormat: types.RelayFormatOpenAI}, want: true},
		{name: "claude", info: relaycommon.RelayInfo{RelayFormat: types.RelayFormatClaude}, want: true},
		{name: "task", info: relaycommon.RelayInfo{RelayFormat: types.RelayFormatTask}},
		{name: "realtime", info: relaycommon.RelayInfo{RelayFormat: types.RelayFormatOpenAIRealtime}},
		{name: "mj proxy", info: relaycommon.RelayInfo{RelayFormat: types.RelayFormatMjProxy}},
		{name: "forced preconsume", info: relaycommon.RelayInfo{RelayFormat: types.RelayFormatOpenAI, ForcePreConsume: true}},
		{name: "channel test", info: relaycommon.RelayInfo{RelayFormat: types.RelayFormatOpenAI, IsChannelTest: true}},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			assert.Equal(t, test.want, useBillingLedger(&test.info))
		})
	}
}

func enableBillingLedgerForTest(t *testing.T) {
	t.Helper()
	oldLedgerEnabled := common.BillingLedgerEnabled
	oldBatchEnabled := common.BatchUpdateEnabled
	common.BillingLedgerEnabled = true
	common.BatchUpdateEnabled = false
	t.Cleanup(func() {
		common.BillingLedgerEnabled = oldLedgerEnabled
		common.BatchUpdateEnabled = oldBatchEnabled
	})
}

func assertBillingLedgerStatus(t *testing.T, requestId, status string, reserved, actual int64) {
	t.Helper()
	var ledger model.BillingLedger
	require.NoError(t, model.DB.Where("request_id = ?", requestId).First(&ledger).Error)
	assert.Equal(t, status, ledger.Status)
	assert.Equal(t, reserved, ledger.FundingReserved)
	assert.Equal(t, actual, ledger.ActualQuota)
}
