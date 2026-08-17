package service

import (
	"testing"
	"time"

	"github.com/QuantumNous/new-api/model"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestCrashRecoveryRefundsOnlyPreDispatchSubscriptionReservation(t *testing.T) {
	ctx, info := setupSubscriptionBillingFixture(t, 841, 941, 1041, 1141, "crash-before-dispatch")
	require.Nil(t, PreConsumeBilling(ctx, 100, info))
	assertSubscriptionLifecycle(t, info, 100, 100, model.SubscriptionPreConsumeStatusConsumed, 900, 100)

	require.NoError(t, model.DB.Model(&model.SubscriptionPreConsumeRecord{}).
		Where("request_id = ?", info.RequestId).Update("updated_at", int64(10)).Error)
	recovered, err := model.RecoverStaleSubscriptionPreConsumes(10, 10)
	require.NoError(t, err)
	assert.Equal(t, 1, recovered)
	assertSubscriptionLifecycle(t, info, 0, 100, model.SubscriptionPreConsumeStatusRefunded, 1_000, 0)

	recovered, err = model.RecoverStaleSubscriptionPreConsumes(10, 10)
	require.NoError(t, err)
	assert.Zero(t, recovered)
	assertSubscriptionLifecycle(t, info, 0, 100, model.SubscriptionPreConsumeStatusRefunded, 1_000, 0)
}

func TestCrashRecoveryLeavesDispatchedOutcomeUnknown(t *testing.T) {
	ctx, info := setupSubscriptionBillingFixture(t, 842, 942, 1042, 1142, "crash-after-dispatch")
	require.Nil(t, PreConsumeBilling(ctx, 100, info))
	require.NoError(t, MarkBillingDispatched(info))
	require.NoError(t, MarkBillingDispatched(info))
	require.NoError(t, model.DB.Model(&model.SubscriptionPreConsumeRecord{}).
		Where("request_id = ?", info.RequestId).Update("updated_at", int64(10)).Error)

	recovered, err := model.RecoverStaleSubscriptionPreConsumes(10, 10)
	require.NoError(t, err)
	assert.Zero(t, recovered)
	assertSubscriptionLifecycle(t, info, 100, 100, model.SubscriptionPreConsumeStatusDispatched, 900, 100)
	assert.Error(t, model.RefundSubscriptionPreConsume(info.RequestId))
	assertSubscriptionLifecycle(t, info, 100, 100, model.SubscriptionPreConsumeStatusDispatched, 900, 100)
}

func TestKnownLiveFailureReopensDispatchForExactOnceRefund(t *testing.T) {
	ctx, info := setupSubscriptionBillingFixture(t, 843, 943, 1043, 1143, "known-live-failure")
	require.Nil(t, PreConsumeBilling(ctx, 100, info))
	require.NoError(t, MarkBillingDispatched(info))

	info.Billing.Refund(ctx)
	info.Billing.Refund(ctx)
	require.EventuallyWithT(t, func(collect *assert.CollectT) {
		var subscription model.UserSubscription
		assert.NoError(collect, model.DB.First(&subscription, info.SubscriptionId).Error)
		assert.EqualValues(collect, 0, subscription.AmountUsed)
		var record model.SubscriptionPreConsumeRecord
		assert.NoError(collect, model.DB.Where("request_id = ?", info.RequestId).First(&record).Error)
		assert.Equal(collect, model.SubscriptionPreConsumeStatusRefunded, record.Status)
		var token model.Token
		assert.NoError(collect, model.DB.First(&token, info.TokenId).Error)
		assert.Equal(collect, 1_000, token.RemainQuota)
		assert.Zero(collect, token.UsedQuota)
	}, time.Second, 10*time.Millisecond)
}

func TestZeroDeltaSettlementPersistsTerminalState(t *testing.T) {
	ctx, info := setupSubscriptionBillingFixture(t, 844, 944, 1044, 1144, "zero-delta-settlement")
	require.Nil(t, PreConsumeBilling(ctx, 100, info))
	require.NoError(t, MarkBillingDispatched(info))
	require.NoError(t, SettleBilling(ctx, info, 100))
	assertSubscriptionLifecycle(t, info, 100, 100, model.SubscriptionPreConsumeStatusSettled, 900, 100)
}

func TestSettlementMarkerRetryDoesNotAdjustTokenTwice(t *testing.T) {
	ctx, info := setupSubscriptionBillingFixture(t, 846, 946, 1046, 1146, "settlement-marker-retry")
	require.Nil(t, PreConsumeBilling(ctx, 100, info))
	require.NoError(t, MarkBillingDispatched(info))

	var record model.SubscriptionPreConsumeRecord
	require.NoError(t, model.DB.Where("request_id = ?", info.RequestId).First(&record).Error)
	require.NoError(t, model.DB.Delete(&record).Error)
	require.Error(t, SettleBilling(ctx, info, 120))
	var subscription model.UserSubscription
	require.NoError(t, model.DB.First(&subscription, info.SubscriptionId).Error)
	assert.EqualValues(t, 120, subscription.AmountUsed)
	var token model.Token
	require.NoError(t, model.DB.First(&token, info.TokenId).Error)
	assert.Equal(t, 880, token.RemainQuota)
	assert.Equal(t, 120, token.UsedQuota)

	record.Id = 0
	record.Status = model.SubscriptionPreConsumeStatusDispatched
	require.NoError(t, model.DB.Create(&record).Error)
	require.NoError(t, SettleBilling(ctx, info, 120))
	assertSubscriptionLifecycle(t, info, 120, 100, model.SubscriptionPreConsumeStatusSettled, 880, 120)
}

func TestRecoveryTokenInconsistencyRollsBackSubscriptionRefund(t *testing.T) {
	ctx, info := setupSubscriptionBillingFixture(t, 845, 945, 1045, 1145, "recovery-token-inconsistent")
	require.Nil(t, PreConsumeBilling(ctx, 100, info))
	require.NoError(t, model.DB.Model(&model.Token{}).Where("id = ?", info.TokenId).Update("used_quota", 0).Error)
	require.NoError(t, model.DB.Model(&model.SubscriptionPreConsumeRecord{}).
		Where("request_id = ?", info.RequestId).Update("updated_at", int64(10)).Error)

	recovered, err := model.RecoverStaleSubscriptionPreConsumes(10, 10)
	assert.Zero(t, recovered)
	require.Error(t, err)
	var subscription model.UserSubscription
	require.NoError(t, model.DB.First(&subscription, info.SubscriptionId).Error)
	assert.EqualValues(t, 100, subscription.AmountUsed)
	var record model.SubscriptionPreConsumeRecord
	require.NoError(t, model.DB.Where("request_id = ?", info.RequestId).First(&record).Error)
	assert.Equal(t, model.SubscriptionPreConsumeStatusConsumed, record.Status)
}

func TestCleanupPreservesUnresolvedCrashEvidence(t *testing.T) {
	truncate(t)
	statuses := []string{
		model.SubscriptionPreConsumeStatusConsumed,
		model.SubscriptionPreConsumeStatusDispatched,
		model.SubscriptionPreConsumeStatusSettled,
		model.SubscriptionPreConsumeStatusRefunded,
	}
	for index, status := range statuses {
		require.NoError(t, model.DB.Create(&model.SubscriptionPreConsumeRecord{
			RequestId: "cleanup-evidence-" + status,
			UserId:    1,
			Status:    status,
			UpdatedAt: int64(index + 1),
		}).Error)
		require.NoError(t, model.DB.Model(&model.SubscriptionPreConsumeRecord{}).
			Where("request_id = ?", "cleanup-evidence-"+status).UpdateColumn("updated_at", int64(1)).Error)
	}

	deleted, err := model.CleanupSubscriptionPreConsumeRecords(model.GetDBTimestamp() - 2)
	require.NoError(t, err)
	assert.EqualValues(t, 2, deleted)
	var remaining []model.SubscriptionPreConsumeRecord
	require.NoError(t, model.DB.Order("request_id").Find(&remaining).Error)
	require.Len(t, remaining, 2)
	assert.Equal(t, model.SubscriptionPreConsumeStatusConsumed, remaining[0].Status)
	assert.Equal(t, model.SubscriptionPreConsumeStatusDispatched, remaining[1].Status)
}
