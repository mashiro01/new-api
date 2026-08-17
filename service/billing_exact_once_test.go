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

func TestWalletBillingSessionSettlesExactlyOnce(t *testing.T) {
	ctx, info := setupWalletBillingFixture(t, 811, 911, "billing-settle-once", 1_000)

	require.Nil(t, PreConsumeBilling(ctx, 100, info))
	assertWalletAndTokenQuota(t, info, 900, 900, 100)

	// Re-entering request preparation must reuse the request's existing session.
	require.Nil(t, PreConsumeBilling(ctx, 100, info))
	assertWalletAndTokenQuota(t, info, 900, 900, 100)

	require.NoError(t, SettleBilling(ctx, info, 150))
	assertWalletAndTokenQuota(t, info, 850, 850, 150)

	// Settlement is idempotent, and a completed request cannot later be refunded.
	require.NoError(t, SettleBilling(ctx, info, 150))
	info.Billing.Refund(ctx)
	assertWalletAndTokenQuota(t, info, 850, 850, 150)
}

func TestRepeatedPreConsumeOnlyReservesPositiveDifference(t *testing.T) {
	ctx, info := setupWalletBillingFixture(t, 813, 913, "billing-reserve-difference", 1_000)

	require.Nil(t, PreConsumeBilling(ctx, 100, info))
	require.NotNil(t, PreConsumeBilling(ctx, -1, info))
	require.Nil(t, PreConsumeBilling(ctx, 150, info))
	require.Nil(t, PreConsumeBilling(ctx, 120, info))
	assert.Equal(t, 150, info.Billing.GetPreConsumedQuota())
	assertWalletAndTokenQuota(t, info, 850, 850, 150)

	require.NoError(t, SettleBilling(ctx, info, 150))
	assertWalletAndTokenQuota(t, info, 850, 850, 150)
}

func TestWalletBillingSessionRefundsExactlyOnce(t *testing.T) {
	ctx, info := setupWalletBillingFixture(t, 812, 912, "billing-refund-once", 1_000)

	require.Nil(t, PreConsumeBilling(ctx, 100, info))
	require.Nil(t, PreConsumeBilling(ctx, 100, info))
	assertWalletAndTokenQuota(t, info, 900, 900, 100)

	info.Billing.Refund(ctx)
	info.Billing.Refund(ctx)
	require.EventuallyWithT(t, func(collect *assert.CollectT) {
		wallet, tokenRemain, tokenUsed := walletAndTokenQuota(t, info)
		assert.Equal(collect, 1_000, wallet)
		assert.Equal(collect, 1_000, tokenRemain)
		assert.Zero(collect, tokenUsed)
	}, time.Second, 10*time.Millisecond)

	// Once the refund owns the terminal state, later calls cannot issue credits.
	info.Billing.Refund(ctx)
	assertWalletAndTokenQuota(t, info, 1_000, 1_000, 0)
}

func TestBillingRejectsNegativeChargesWithoutChangingBalances(t *testing.T) {
	tests := []struct {
		name       string
		preConsume int
		settle     int
	}{
		{name: "negative pre-consume", preConsume: -1},
		{name: "negative settlement", preConsume: 100, settle: -1},
	}

	for index, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			ctx, info := setupWalletBillingFixture(t, 820+index, 920+index, "billing-negative-"+test.name, 1_000)
			if test.preConsume < 0 {
				apiErr := PreConsumeBilling(ctx, test.preConsume, info)
				require.NotNil(t, apiErr)
			} else {
				require.Nil(t, PreConsumeBilling(ctx, test.preConsume, info))
				require.Error(t, SettleBilling(ctx, info, test.settle))
				info.Billing.Refund(ctx)
				require.EventuallyWithT(t, func(collect *assert.CollectT) {
					wallet, tokenRemain, tokenUsed := walletAndTokenQuota(t, info)
					assert.Equal(collect, 1_000, wallet)
					assert.Equal(collect, 1_000, tokenRemain)
					assert.Zero(collect, tokenUsed)
				}, time.Second, 10*time.Millisecond)
			}
			assertWalletAndTokenQuota(t, info, 1_000, 1_000, 0)
		})
	}
}

func setupWalletBillingFixture(t *testing.T, userID int, tokenID int, tokenKey string, quota int) (*gin.Context, *relaycommon.RelayInfo) {
	t.Helper()
	truncate(t)
	seedUser(t, userID, quota)
	seedToken(t, tokenID, userID, tokenKey, quota)

	ctx, _ := gin.CreateTestContext(nil)
	info := &relaycommon.RelayInfo{
		UserId:          userID,
		TokenId:         tokenID,
		TokenKey:        tokenKey,
		UserQuota:       quota,
		ForcePreConsume: true,
		RequestId:       "request-" + tokenKey,
		OriginModelName: "coding-auto",
		UserSetting: dto.UserSetting{
			BillingPreference: "wallet_only",
		},
	}
	return ctx, info
}

func assertWalletAndTokenQuota(t *testing.T, info *relaycommon.RelayInfo, wantWallet int, wantTokenRemain int, wantTokenUsed int) {
	t.Helper()
	wallet, tokenRemain, tokenUsed := walletAndTokenQuota(t, info)
	assert.Equal(t, wantWallet, wallet)
	assert.Equal(t, wantTokenRemain, tokenRemain)
	assert.Equal(t, wantTokenUsed, tokenUsed)
	assert.GreaterOrEqual(t, wallet, 0)
	assert.GreaterOrEqual(t, tokenRemain, 0)
	assert.GreaterOrEqual(t, tokenUsed, 0)
}

func walletAndTokenQuota(t *testing.T, info *relaycommon.RelayInfo) (int, int, int) {
	t.Helper()
	var user model.User
	require.NoError(t, model.DB.Select("quota").First(&user, info.UserId).Error)
	var token model.Token
	require.NoError(t, model.DB.Select("remain_quota", "used_quota").First(&token, info.TokenId).Error)
	return user.Quota, token.RemainQuota, token.UsedQuota
}
