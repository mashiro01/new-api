package model

import (
	"path/filepath"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestBillingLedgerSQLiteRestartAndIdempotency(t *testing.T) {
	dsn := filepath.Join(t.TempDir(), "billing-ledger.db")
	db := openBillingLedgerSQLite(t, dsn)
	installBillingLedgerTestDB(t, db)
	user, token := seedBillingLedgerWallet(t, db, 1_000)
	params := BillingReserveParams{
		RequestId: "restart-idempotency", UserId: user.Id, TokenId: token.Id,
		FundingSource: BillingFundingWallet, Amount: 100,
	}

	first, err := CreateBillingReservation(params)
	require.NoError(t, err)
	require.NoError(t, ExtendBillingReservation(params.RequestId, 160))
	replayed, err := CreateBillingReservation(params)
	require.NoError(t, err)
	assert.Equal(t, first.Id, replayed.Id)
	assert.EqualValues(t, 160, replayed.FundingReserved)

	conflict := params
	conflict.Amount = 120
	_, err = CreateBillingReservation(conflict)
	assert.ErrorIs(t, err, ErrBillingLedgerConflict)

	sqlDB, err := db.DB()
	require.NoError(t, err)
	require.NoError(t, sqlDB.Close())
	db = openBillingLedgerSQLite(t, dsn)
	DB = db
	require.NoError(t, MarkBillingLedgerDispatched(params.RequestId))
	require.NoError(t, SettleBillingLedger(params.RequestId, 130))
	require.NoError(t, SettleBillingLedger(params.RequestId, 130))
	assert.ErrorIs(t, SettleBillingLedger(params.RequestId, 131), ErrBillingLedgerAmountMismatch)
	assertBillingLedgerWallet(t, db, params.RequestId, BillingLedgerStatusSettled, 870, 870, 130)
}

func TestBillingCacheEvidenceIsImmutableAfterSettlement(t *testing.T) {
	db := openBillingLedgerSQLite(t, filepath.Join(t.TempDir(), "billing-cache-evidence.db"))
	installBillingLedgerTestDB(t, db)
	user, token := seedBillingLedgerWallet(t, db, 1_000)
	requestID := "cache-evidence"
	_, err := CreateBillingReservation(BillingReserveParams{
		RequestId: requestID, UserId: user.Id, TokenId: token.Id,
		FundingSource: BillingFundingWallet, Amount: 100,
	})
	require.NoError(t, err)
	require.NoError(t, MarkBillingLedgerDispatched(requestID))
	evidence := BillingCacheEvidence{
		CachePolicyRevision: "policy-v1", TokenizerRevision: "tokenizer-v1",
		VirtualPrefixHash: "prefix", VirtualCacheStatus: "hit",
		VirtualCacheReadTokens: 80, VirtualCacheWriteTokens: 20,
		ProviderCacheReadTokens: 10, ProviderCacheWriteTokens: 90,
	}
	require.NoError(t, RecordBillingCacheEvidence(requestID, evidence))
	require.NoError(t, SettleBillingLedger(requestID, 100))
	require.NoError(t, RecordBillingCacheEvidence(requestID, evidence))
	evidence.VirtualCacheReadTokens++
	assert.ErrorIs(t, RecordBillingCacheEvidence(requestID, evidence), ErrBillingLedgerConflict)
}

func TestBillingLedgerSubscriptionRecoveryAndPlayground(t *testing.T) {
	db := openBillingLedgerSQLite(t, filepath.Join(t.TempDir(), "billing-ledger.db"))
	installBillingLedgerTestDB(t, db)
	user, token := seedBillingLedgerWallet(t, db, 1_000)
	subscription := UserSubscription{UserId: user.Id, AmountTotal: 1_000, Status: "active"}
	require.NoError(t, db.Create(&subscription).Error)

	params := BillingReserveParams{
		RequestId: "subscription-recovery", UserId: user.Id, TokenId: token.Id,
		FundingSource: BillingFundingSubscription, UserSubscriptionId: subscription.Id, Amount: 100,
	}
	_, err := CreateBillingReservation(params)
	require.NoError(t, err)
	require.NoError(t, ExtendBillingReservation(params.RequestId, 140))
	require.NoError(t, db.Model(&BillingLedger{}).Where("request_id = ?", params.RequestId).UpdateColumn("updated_at", int64(10)).Error)
	recovered, err := RecoverStaleBillingReservations(10, 10)
	require.NoError(t, err)
	assert.Equal(t, 1, recovered)
	assertBillingLedgerSubscription(t, db, params.RequestId, BillingLedgerStatusRefunded, subscription.Id, 0, 1_000, 0)

	playground := BillingReserveParams{
		RequestId: "playground", UserId: user.Id, TokenId: token.Id,
		FundingSource: BillingFundingWallet, Amount: 50, Playground: true,
	}
	ledger, err := CreateBillingReservation(playground)
	require.NoError(t, err)
	assert.Zero(t, ledger.TokenReserved)
	require.NoError(t, RefundBillingReservation(playground.RequestId))
	assertBillingLedgerWallet(t, db, playground.RequestId, BillingLedgerStatusRefunded, 1_000, 1_000, 0)
}

func TestBillingLedgerConcurrentReservationDoesNotOverdraw(t *testing.T) {
	db := openBillingLedgerSQLite(t, filepath.Join(t.TempDir(), "billing-ledger.db"))
	installBillingLedgerTestDB(t, db)
	user, token := seedBillingLedgerWallet(t, db, 100)
	start := make(chan struct{})
	results := make(chan error, 2)
	for _, requestId := range []string{"concurrent-a", "concurrent-b"} {
		go func(requestId string) {
			<-start
			_, err := CreateBillingReservation(BillingReserveParams{
				RequestId: requestId, UserId: user.Id, TokenId: token.Id,
				FundingSource: BillingFundingWallet, Amount: 70,
			})
			results <- err
		}(requestId)
	}
	close(start)
	successes := 0
	for range 2 {
		err := <-results
		if err == nil {
			successes++
			continue
		}
		assert.ErrorIs(t, err, ErrBillingLedgerInsufficient)
	}
	assert.Equal(t, 1, successes)
	var finalUser User
	require.NoError(t, db.First(&finalUser, user.Id).Error)
	assert.Equal(t, 30, finalUser.Quota)
}

func TestBillingLedgerWalletDebtUnlimitedTokenAndPlaygroundContracts(t *testing.T) {
	db := openBillingLedgerSQLite(t, filepath.Join(t.TempDir(), "billing-ledger.db"))
	installBillingLedgerTestDB(t, db)
	user, token := seedBillingLedgerWallet(t, db, 100)
	params := BillingReserveParams{
		RequestId: "wallet-debt-unlimited", UserId: user.Id, TokenId: token.Id,
		FundingSource: BillingFundingWallet, Amount: 80, TokenUnlimited: true,
	}
	_, err := CreateBillingReservation(params)
	require.NoError(t, err)
	require.NoError(t, MarkBillingLedgerDispatched(params.RequestId))
	require.NoError(t, SettleBillingLedger(params.RequestId, 150))
	assertBillingLedgerWallet(t, db, params.RequestId, BillingLedgerStatusSettled, -50, -50, 150)

	tooMuch := params
	tooMuch.RequestId = "wallet-debt-overflow"
	tooMuch.Amount = 0
	_, err = CreateBillingReservation(tooMuch)
	require.NoError(t, err)
	require.NoError(t, MarkBillingLedgerDispatched(tooMuch.RequestId))
	assert.ErrorIs(t, SettleBillingLedger(tooMuch.RequestId, int64(common.MaxQuota)), ErrBillingLedgerInsufficient)

	playgroundUser := User{Username: "billing-ledger-playground", AffCode: "billing-ledger-playground", Quota: 100, Status: common.UserStatusEnabled}
	require.NoError(t, db.Create(&playgroundUser).Error)
	playgroundToken := Token{UserId: playgroundUser.Id, Key: "billing-ledger-playground-token", Name: "ledger", Status: common.TokenStatusEnabled, RemainQuota: 100}
	require.NoError(t, db.Create(&playgroundToken).Error)
	playground := BillingReserveParams{
		RequestId: "playground-preserves-token", UserId: playgroundUser.Id, TokenId: playgroundToken.Id,
		FundingSource: BillingFundingWallet, Amount: 10, Playground: true,
	}
	ledger, err := CreateBillingReservation(playground)
	require.NoError(t, err)
	assert.Equal(t, playgroundToken.Id, ledger.TokenId)
	assert.Zero(t, ledger.TokenReserved)
	var unchanged Token
	require.NoError(t, db.First(&unchanged, playgroundToken.Id).Error)
	assert.Equal(t, 100, unchanged.RemainQuota)
	assert.Zero(t, unchanged.UsedQuota)
}

func TestBillingLedgerSubscriptionRefundDeltaSurvivesRestart(t *testing.T) {
	dsn := filepath.Join(t.TempDir(), "billing-ledger.db")
	db := openBillingLedgerSQLite(t, dsn)
	installBillingLedgerTestDB(t, db)
	user, token := seedBillingLedgerWallet(t, db, 1_000)
	subscription := UserSubscription{UserId: user.Id, AmountTotal: 1_000, Status: "active"}
	require.NoError(t, db.Create(&subscription).Error)
	params := BillingReserveParams{
		RequestId: "subscription-refund-delta", UserId: user.Id, TokenId: token.Id,
		FundingSource: BillingFundingSubscription, UserSubscriptionId: subscription.Id, Amount: 200,
	}
	_, err := CreateBillingReservation(params)
	require.NoError(t, err)
	require.NoError(t, MarkBillingLedgerDispatched(params.RequestId))
	require.NoError(t, SettleBillingLedger(params.RequestId, 75))
	assertBillingLedgerSubscription(t, db, params.RequestId, BillingLedgerStatusSettled, subscription.Id, 75, 925, 75)

	sqlDB, err := db.DB()
	require.NoError(t, err)
	require.NoError(t, sqlDB.Close())
	db = openBillingLedgerSQLite(t, dsn)
	DB = db
	require.NoError(t, SettleBillingLedger(params.RequestId, 75))
	assertBillingLedgerSubscription(t, db, params.RequestId, BillingLedgerStatusSettled, subscription.Id, 75, 925, 75)
}

func TestBillingLedgerSettlementEnqueuesAndDeliversConsumeLogExactlyOnce(t *testing.T) {
	db := openBillingLedgerSQLite(t, filepath.Join(t.TempDir(), "billing-ledger-outbox.db"))
	installBillingLedgerTestDB(t, db)
	user, token := seedBillingLedgerWallet(t, db, 1_000)
	channel := Channel{Name: "billing-ledger-channel", Type: 1, Status: common.ChannelStatusEnabled}
	require.NoError(t, db.Create(&channel).Error)
	params := BillingReserveParams{
		RequestId: "settle-with-log", UserId: user.Id, TokenId: token.Id,
		FundingSource: BillingFundingWallet, Amount: 100,
	}
	_, err := CreateBillingReservation(params)
	require.NoError(t, err)
	require.NoError(t, MarkBillingLedgerDispatched(params.RequestId))
	consumeLog := &Log{
		UserId: user.Id, Type: LogTypeConsume, RequestId: params.RequestId,
		ModelName: "test-model", Quota: 60, ChannelId: channel.Id, TokenId: token.Id,
	}

	require.NoError(t, SettleBillingLedgerWithConsumeLog(params.RequestId, 60, channel.Id, true, consumeLog))
	require.NoError(t, SettleBillingLedgerWithConsumeLog(params.RequestId, 60, channel.Id, true, consumeLog))
	assertBillingLedgerWallet(t, db, params.RequestId, BillingLedgerStatusSettled, 940, 940, 60)
	var updatedUser User
	require.NoError(t, db.First(&updatedUser, user.Id).Error)
	assert.Equal(t, 60, updatedUser.UsedQuota)
	assert.Equal(t, 1, updatedUser.RequestCount)
	var updatedChannel Channel
	require.NoError(t, db.First(&updatedChannel, channel.Id).Error)
	assert.EqualValues(t, 60, updatedChannel.UsedQuota)
	var outboxCount int64
	require.NoError(t, db.Model(&BillingLogOutbox{}).Count(&outboxCount).Error)
	assert.EqualValues(t, 1, outboxCount)

	delivered, err := DeliverBillingLogOutbox(10)
	require.NoError(t, err)
	assert.Equal(t, 1, delivered)
	delivered, err = DeliverBillingLogOutbox(10)
	require.NoError(t, err)
	assert.Zero(t, delivered)
	var logCount int64
	require.NoError(t, db.Model(&Log{}).Where("request_id = ? AND type = ?", params.RequestId, LogTypeConsume).Count(&logCount).Error)
	assert.EqualValues(t, 1, logCount)
}

func TestBillingLedgerSettlementRollsBackWhenConsumeLogCannotBeEnqueued(t *testing.T) {
	db := openBillingLedgerSQLite(t, filepath.Join(t.TempDir(), "billing-ledger-outbox-rollback.db"))
	installBillingLedgerTestDB(t, db)
	user, token := seedBillingLedgerWallet(t, db, 1_000)
	params := BillingReserveParams{
		RequestId: "settle-log-rollback", UserId: user.Id, TokenId: token.Id,
		FundingSource: BillingFundingWallet, Amount: 100,
	}
	_, err := CreateBillingReservation(params)
	require.NoError(t, err)
	require.NoError(t, MarkBillingLedgerDispatched(params.RequestId))
	require.NoError(t, db.Migrator().DropTable(&BillingLogOutbox{}))

	err = SettleBillingLedgerWithConsumeLog(params.RequestId, 60, 1, true, &Log{
		UserId: user.Id, Type: LogTypeConsume, RequestId: params.RequestId, Quota: 60,
	})
	require.Error(t, err)
	assertBillingLedgerWallet(t, db, params.RequestId, BillingLedgerStatusDispatched, 900, 900, 100)
	var unchanged User
	require.NoError(t, db.First(&unchanged, user.Id).Error)
	assert.Zero(t, unchanged.UsedQuota)
	assert.Zero(t, unchanged.RequestCount)
}

func openBillingLedgerSQLite(t *testing.T, dsn string) *gorm.DB {
	t.Helper()
	db, err := gorm.Open(sqlite.Open(dsn), &gorm.Config{})
	require.NoError(t, err)
	sqlDB, err := db.DB()
	require.NoError(t, err)
	sqlDB.SetMaxOpenConns(8)
	return db
}

func installBillingLedgerTestDB(t *testing.T, db *gorm.DB) {
	t.Helper()
	previousDB := DB
	previousRedis := common.RedisEnabled
	previousType := common.MainDatabaseType()
	DB = db
	common.RedisEnabled = false
	common.SetMainDatabaseType(common.DatabaseTypeSQLite)
	previousLogDB := LOG_DB
	LOG_DB = db
	require.NoError(t, db.AutoMigrate(&User{}, &Token{}, &Channel{}, &Log{}, &UserSubscription{}, &BillingLedger{}, &BillingLogOutbox{}))
	t.Cleanup(func() {
		DB = previousDB
		LOG_DB = previousLogDB
		common.RedisEnabled = previousRedis
		common.SetMainDatabaseType(previousType)
	})
}

func seedBillingLedgerWallet(t *testing.T, db *gorm.DB, quota int) (User, Token) {
	t.Helper()
	user := User{Username: "billing-ledger-user", AffCode: "billing-ledger-user", Quota: quota, Status: common.UserStatusEnabled}
	require.NoError(t, db.Create(&user).Error)
	token := Token{UserId: user.Id, Key: "billing-ledger-token", Name: "ledger", Status: common.TokenStatusEnabled, RemainQuota: quota}
	require.NoError(t, db.Create(&token).Error)
	return user, token
}

func assertBillingLedgerWallet(t *testing.T, db *gorm.DB, requestId, status string, wallet, tokenRemain, tokenUsed int) {
	t.Helper()
	var ledger BillingLedger
	require.NoError(t, db.Where("request_id = ?", requestId).First(&ledger).Error)
	assert.Equal(t, status, ledger.Status)
	var user User
	require.NoError(t, db.First(&user, ledger.UserId).Error)
	assert.Equal(t, wallet, user.Quota)
	var token Token
	require.NoError(t, db.First(&token, ledger.TokenId).Error)
	assert.Equal(t, tokenRemain, token.RemainQuota)
	assert.Equal(t, tokenUsed, token.UsedQuota)
}

func assertBillingLedgerSubscription(t *testing.T, db *gorm.DB, requestId, status string, subscriptionId int, used int64, tokenRemain, tokenUsed int) {
	t.Helper()
	var ledger BillingLedger
	require.NoError(t, db.Where("request_id = ?", requestId).First(&ledger).Error)
	assert.Equal(t, status, ledger.Status)
	var subscription UserSubscription
	require.NoError(t, db.First(&subscription, subscriptionId).Error)
	assert.Equal(t, used, subscription.AmountUsed)
	var token Token
	require.NoError(t, db.First(&token, ledger.TokenId).Error)
	assert.Equal(t, tokenRemain, token.RemainQuota)
	assert.Equal(t, tokenUsed, token.UsedQuota)
}
