package service

import (
	"testing"
	"time"

	"github.com/QuantumNous/new-api/model"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestSubscriptionPreConsumeSameRequestIDIsIdempotent(t *testing.T) {
	ctx, info := setupSubscriptionBillingFixture(t, 831, 931, 1031, 1131, "subscription-same-request")

	require.Nil(t, PreConsumeBilling(ctx, 100, info))
	firstSession := info.Billing
	require.Nil(t, PreConsumeBilling(ctx, 100, info))
	assert.Same(t, firstSession, info.Billing)
	assertSubscriptionLifecycle(t, info, 100, 100, "consumed", 900, 100)

	// The model boundary independently preserves the same request-id contract.
	result, err := model.PreConsumeUserSubscription(info.RequestId, info.UserId, info.OriginModelName, 0, 300)
	require.NoError(t, err)
	assert.EqualValues(t, 100, result.PreConsumed)
	assertSubscriptionLifecycle(t, info, 100, 100, "consumed", 900, 100)
}

func TestSubscriptionReserveAndSettleApplyOnlyTheDifference(t *testing.T) {
	ctx, info := setupSubscriptionBillingFixture(t, 832, 932, 1032, 1132, "subscription-reserve-settle")

	require.Nil(t, PreConsumeBilling(ctx, 100, info))
	require.Nil(t, PreConsumeBilling(ctx, 150, info))
	require.Nil(t, PreConsumeBilling(ctx, 120, info))
	assertSubscriptionLifecycle(t, info, 150, 100, "consumed", 850, 150)

	require.NoError(t, SettleBilling(ctx, info, 120))
	require.NoError(t, SettleBilling(ctx, info, 120))
	assertSubscriptionLifecycle(t, info, 120, 100, model.SubscriptionPreConsumeStatusSettled, 880, 120)
}

func TestSubscriptionFailureRefundReentryRestoresReservationOnce(t *testing.T) {
	_, info := setupSubscriptionBillingFixture(t, 833, 933, 1033, 1133, "subscription-refund-reentry")
	funding := &SubscriptionFunding{
		requestId: info.RequestId,
		userId:    info.UserId,
		modelName: info.OriginModelName,
		amount:    100,
	}

	require.NoError(t, PreConsumeTokenQuota(info, 100))
	require.NoError(t, funding.PreConsume(100))
	info.SubscriptionId = funding.subscriptionId
	assertSubscriptionLifecycle(t, info, 100, 100, "consumed", 900, 100)

	// Failure cleanup can be re-entered. The request-id record makes funding
	// refund exact-once; the token leg is applied once by its session owner.
	require.NoError(t, funding.Refund())
	require.NoError(t, funding.Refund())
	require.NoError(t, model.IncreaseTokenQuota(info.TokenId, info.TokenKey, 100))
	assertSubscriptionLifecycle(t, info, 0, 100, "refunded", 1_000, 0)

	require.NoError(t, funding.Refund())
	assertSubscriptionLifecycle(t, info, 0, 100, "refunded", 1_000, 0)
}

func TestSubscriptionRefundFailureRollsBackRecordAndCanRetry(t *testing.T) {
	_, info := setupSubscriptionBillingFixture(t, 834, 934, 1034, 1134, "subscription-refund-rollback")
	result, err := model.PreConsumeUserSubscription(info.RequestId, info.UserId, info.OriginModelName, 0, 100)
	require.NoError(t, err)
	info.SubscriptionId = result.UserSubscriptionId
	assertSubscriptionLifecycle(t, info, 100, 100, "consumed", 1_000, 0)

	// Force the delta leg to fail. The record status must roll back with it,
	// leaving the request retryable instead of marking an unpaid refund done.
	require.NoError(t, model.DB.Model(&model.SubscriptionPreConsumeRecord{}).
		Where("request_id = ?", info.RequestId).
		Update("user_subscription_id", 999_999).Error)
	require.Error(t, model.RefundSubscriptionPreConsume(info.RequestId))
	var failedRecord model.SubscriptionPreConsumeRecord
	require.NoError(t, model.DB.Where("request_id = ?", info.RequestId).First(&failedRecord).Error)
	assert.Equal(t, "consumed", failedRecord.Status)
	var subscription model.UserSubscription
	require.NoError(t, model.DB.First(&subscription, info.SubscriptionId).Error)
	assert.EqualValues(t, 100, subscription.AmountUsed)

	require.NoError(t, model.DB.Model(&model.SubscriptionPreConsumeRecord{}).
		Where("request_id = ?", info.RequestId).
		Update("user_subscription_id", info.SubscriptionId).Error)
	require.NoError(t, model.RefundSubscriptionPreConsume(info.RequestId))
	require.NoError(t, model.RefundSubscriptionPreConsume(info.RequestId))
	assertSubscriptionLifecycle(t, info, 0, 100, "refunded", 1_000, 0)
}

func setupSubscriptionBillingFixture(t *testing.T, userID int, tokenID int, planID int, subscriptionID int, requestID string) (*gin.Context, *relaycommon.RelayInfo) {
	t.Helper()
	truncate(t)
	seedUser(t, userID, 1_000)
	seedToken(t, tokenID, userID, requestID+"-token", 1_000)

	allowWalletOverflow := false
	plan := &model.SubscriptionPlan{
		Id:                  planID,
		Title:               "exact-once fixture",
		DurationUnit:        model.SubscriptionDurationMonth,
		DurationValue:       1,
		Enabled:             true,
		TotalAmount:         1_000,
		QuotaResetPeriod:    model.SubscriptionResetNever,
		AllowWalletOverflow: &allowWalletOverflow,
	}
	require.NoError(t, model.DB.Create(plan).Error)
	now := time.Now().Unix()
	subscription := &model.UserSubscription{
		Id:                  subscriptionID,
		UserId:              userID,
		PlanId:              planID,
		AmountTotal:         1_000,
		AmountUsed:          0,
		StartTime:           now - 60,
		EndTime:             now + 3600,
		Status:              "active",
		AllowWalletOverflow: false,
	}
	require.NoError(t, model.DB.Create(subscription).Error)

	ctx, _ := gin.CreateTestContext(nil)
	info := &relaycommon.RelayInfo{
		UserId:          userID,
		TokenId:         tokenID,
		TokenKey:        requestID + "-token",
		UserQuota:       1_000,
		ForcePreConsume: true,
		RequestId:       requestID,
		OriginModelName: "coding-auto",
		UserSetting: dto.UserSetting{
			BillingPreference: "subscription_only",
		},
	}
	return ctx, info
}

func assertSubscriptionLifecycle(t *testing.T, info *relaycommon.RelayInfo, wantAmountUsed int64, wantRecorded int64, wantStatus string, wantTokenRemain int, wantTokenUsed int) {
	t.Helper()
	var subscription model.UserSubscription
	require.NoError(t, model.DB.First(&subscription, info.SubscriptionId).Error)
	assert.Equal(t, wantAmountUsed, subscription.AmountUsed)
	assert.GreaterOrEqual(t, subscription.AmountUsed, int64(0))
	assert.LessOrEqual(t, subscription.AmountUsed, subscription.AmountTotal)

	var record model.SubscriptionPreConsumeRecord
	require.NoError(t, model.DB.Where("request_id = ?", info.RequestId).First(&record).Error)
	assert.Equal(t, wantRecorded, record.PreConsumed)
	assert.Equal(t, wantStatus, record.Status)
	var recordCount int64
	require.NoError(t, model.DB.Model(&model.SubscriptionPreConsumeRecord{}).Where("request_id = ?", info.RequestId).Count(&recordCount).Error)
	assert.EqualValues(t, 1, recordCount)

	var token model.Token
	require.NoError(t, model.DB.Select("remain_quota", "used_quota").First(&token, info.TokenId).Error)
	assert.Equal(t, wantTokenRemain, token.RemainQuota)
	assert.Equal(t, wantTokenUsed, token.UsedQuota)
	assert.GreaterOrEqual(t, token.RemainQuota, 0)
	assert.GreaterOrEqual(t, token.UsedQuota, 0)
}
