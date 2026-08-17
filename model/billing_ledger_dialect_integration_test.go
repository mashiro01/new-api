//go:build integration

package model

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/driver/mysql"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
)

func TestBillingLedgerDialectContract(t *testing.T) {
	tests := []struct {
		name   string
		dsn    string
		dbType common.DatabaseType
	}{
		{name: "sqlite", dsn: filepath.Join(t.TempDir(), "billing-ledger.db"), dbType: common.DatabaseTypeSQLite},
		{name: "mysql", dsn: os.Getenv("TEST_AUTO_MYSQL_DSN"), dbType: common.DatabaseTypeMySQL},
		{name: "postgres", dsn: os.Getenv("TEST_AUTO_POSTGRES_DSN"), dbType: common.DatabaseTypePostgreSQL},
	}

	previousDB := DB
	previousLogDB := LOG_DB
	previousRedisEnabled := common.RedisEnabled
	previousMainDBType := common.MainDatabaseType()
	t.Cleanup(func() {
		DB = previousDB
		LOG_DB = previousLogDB
		common.RedisEnabled = previousRedisEnabled
		common.SetMainDatabaseType(previousMainDBType)
	})
	common.RedisEnabled = false

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if tt.dsn == "" {
				t.Skipf("set TEST_AUTO_%s_DSN to run this dialect", strings.ToUpper(tt.name))
			}
			db := openBillingLedgerDialectDB(t, tt.name, tt.dsn)
			DB = db
			LOG_DB = db
			common.SetMainDatabaseType(tt.dbType)
			recreateBillingLedgerContractTables(t, db)

			t.Run("same request is idempotent and conflicting replay is rejected", func(t *testing.T) {
				resetBillingLedgerContractRows(t, db)
				params := seedBillingLedgerContractAccount(t, db, "idempotent", 1_000)

				first, err := CreateBillingReservation(params)
				require.NoError(t, err)
				second, err := CreateBillingReservation(params)
				require.NoError(t, err)
				assert.Equal(t, first.Id, second.Id)
				assertBillingLedgerContractState(t, db, params, BillingLedgerStatusReserved, 900, 900, 100)

				conflict := params
				conflict.Amount++
				_, err = CreateBillingReservation(conflict)
				assert.ErrorIs(t, err, ErrBillingLedgerConflict)
				assertBillingLedgerContractState(t, db, params, BillingLedgerStatusReserved, 900, 900, 100)
			})

			t.Run("virtual and provider cache evidence is immutable after settlement", func(t *testing.T) {
				resetBillingLedgerContractRows(t, db)
				params := seedBillingLedgerContractAccount(t, db, "cache-evidence", 1_000)
				_, err := CreateBillingReservation(params)
				require.NoError(t, err)
				require.NoError(t, MarkBillingLedgerDispatched(params.RequestId))
				evidence := BillingCacheEvidence{
					CachePolicyRevision: "virtual-cache-policy-v1", TokenizerRevision: "cl100k_base-v1",
					VirtualPrefixHash: "prefix-hmac", VirtualCacheStatus: "hit",
					VirtualCacheReadTokens: 1_024, VirtualCacheWriteTokens: 256,
					ProviderCacheReadTokens: 64, ProviderCacheWriteTokens: 32,
				}
				require.NoError(t, RecordBillingCacheEvidence(params.RequestId, evidence))
				require.NoError(t, SettleBillingLedger(params.RequestId, 60))
				require.NoError(t, RecordBillingCacheEvidence(params.RequestId, evidence))

				conflict := evidence
				conflict.ProviderCacheReadTokens++
				assert.ErrorIs(t, RecordBillingCacheEvidence(params.RequestId, conflict), ErrBillingLedgerConflict)
				var ledger BillingLedger
				require.NoError(t, db.Where("request_id = ?", params.RequestId).First(&ledger).Error)
				assert.Equal(t, evidence.VirtualPrefixHash, ledger.VirtualPrefixHash)
				assert.Equal(t, evidence.VirtualCacheReadTokens, ledger.VirtualCacheReadTokens)
				assert.Equal(t, evidence.ProviderCacheReadTokens, ledger.ProviderCacheReadTokens)
			})

			t.Run("two requests competing for one balance have one winner", func(t *testing.T) {
				resetBillingLedgerContractRows(t, db)
				params := seedBillingLedgerContractAccount(t, db, "compete", 100)
				start := make(chan struct{})
				successes := 0
				insufficient := 0
				results := make(chan error, 2)
				var ready sync.WaitGroup
				ready.Add(2)
				for index := range 2 {
					go func(index int) {
						ready.Done()
						<-start
						candidate := params
						candidate.RequestId = fmt.Sprintf("%s-%d", params.RequestId, index)
						candidate.Amount = 70
						_, err := CreateBillingReservation(candidate)
						results <- err
					}(index)
				}
				ready.Wait()
				close(start)

				for range 2 {
					err := <-results
					if err == nil {
						successes++
					} else if errors.Is(err, ErrBillingLedgerInsufficient) {
						insufficient++
					} else {
						require.NoError(t, err)
					}
				}
				assert.Equal(t, 1, successes)
				assert.Equal(t, 1, insufficient)
				assertBillingLedgerContractBalances(t, db, params, 30, 30, 70)
				var count int64
				require.NoError(t, db.Model(&BillingLedger{}).Count(&count).Error)
				assert.EqualValues(t, 1, count)
			})

			t.Run("reserved recovers but dispatched remains unresolved", func(t *testing.T) {
				resetBillingLedgerContractRows(t, db)
				reserved := seedBillingLedgerContractAccount(t, db, "recover-reserved", 1_000)
				_, err := CreateBillingReservation(reserved)
				require.NoError(t, err)
				require.NoError(t, db.Model(&BillingLedger{}).Where("request_id = ?", reserved.RequestId).UpdateColumn("updated_at", int64(10)).Error)

				recovered, err := RecoverStaleBillingReservations(10, 10)
				require.NoError(t, err)
				assert.Equal(t, 1, recovered)
				assertBillingLedgerContractState(t, db, reserved, BillingLedgerStatusRefunded, 1_000, 1_000, 0)
				recovered, err = RecoverStaleBillingReservations(10, 10)
				require.NoError(t, err)
				assert.Zero(t, recovered)

				resetBillingLedgerContractRows(t, db)
				dispatched := seedBillingLedgerContractAccount(t, db, "recover-dispatched", 1_000)
				_, err = CreateBillingReservation(dispatched)
				require.NoError(t, err)
				require.NoError(t, MarkBillingLedgerDispatched(dispatched.RequestId))
				require.NoError(t, db.Model(&BillingLedger{}).Where("request_id = ?", dispatched.RequestId).UpdateColumn("updated_at", int64(10)).Error)

				recovered, err = RecoverStaleBillingReservations(10, 10)
				require.NoError(t, err)
				assert.Zero(t, recovered)
				assertBillingLedgerContractState(t, db, dispatched, BillingLedgerStatusDispatched, 900, 900, 100)
			})

			t.Run("subscription is selected and settled atomically", func(t *testing.T) {
				resetBillingLedgerContractRows(t, db)
				params := seedBillingLedgerContractAccount(t, db, "subscription", 1_000)
				plan := SubscriptionPlan{
					Title: "ledger dialect plan", DurationUnit: SubscriptionDurationMonth,
					DurationValue: 1, Enabled: true, TotalAmount: 1_000,
					QuotaResetPeriod: SubscriptionResetNever,
				}
				require.NoError(t, db.Create(&plan).Error)
				now := time.Now().Unix()
				subscription := UserSubscription{
					UserId: params.UserId, PlanId: plan.Id, AmountTotal: 1_000,
					StartTime: now - 60, EndTime: now + 3600, Status: "active",
				}
				require.NoError(t, db.Create(&subscription).Error)
				params.FundingSource = BillingFundingSubscription
				params.UserSubscriptionId = 0

				ledger, err := CreateBillingReservation(params)
				require.NoError(t, err)
				assert.Equal(t, subscription.Id, ledger.UserSubscriptionId)
				require.NoError(t, ExtendBillingReservation(params.RequestId, 150))
				require.NoError(t, MarkBillingLedgerDispatched(params.RequestId))
				require.NoError(t, SettleBillingLedger(params.RequestId, 60))

				require.NoError(t, db.First(&subscription, subscription.Id).Error)
				assert.EqualValues(t, 60, subscription.AmountUsed)
				var token Token
				require.NoError(t, db.First(&token, params.TokenId).Error)
				assert.Equal(t, 940, token.RemainQuota)
				assert.Equal(t, 60, token.UsedQuota)
			})

			t.Run("settlement and consume log outbox commit atomically", func(t *testing.T) {
				resetBillingLedgerContractRows(t, db)
				params := seedBillingLedgerContractAccount(t, db, "outbox", 1_000)
				channel := Channel{Name: "ledger-outbox", Type: 1, Status: common.ChannelStatusEnabled}
				require.NoError(t, db.Create(&channel).Error)
				_, err := CreateBillingReservation(params)
				require.NoError(t, err)
				require.NoError(t, MarkBillingLedgerDispatched(params.RequestId))
				log := &Log{UserId: params.UserId, Type: LogTypeConsume, RequestId: params.RequestId, Quota: 60, ChannelId: channel.Id, TokenId: params.TokenId}
				require.NoError(t, SettleBillingLedgerWithConsumeLog(params.RequestId, 60, channel.Id, true, log))
				require.NoError(t, SettleBillingLedgerWithConsumeLog(params.RequestId, 60, channel.Id, true, log))
				billingEvidence, err := GetBillingRequestEvidence(context.Background(), []string{params.RequestId})
				require.NoError(t, err)
				require.Len(t, billingEvidence, 1)
				assert.EqualValues(t, 60, billingEvidence[0].ActualQuota)
				usageEvidence, err := GetBillingLogUsageEvidence(context.Background(), []string{params.RequestId})
				require.NoError(t, err)
				require.Len(t, usageEvidence, 1)
				assert.Equal(t, BillingLogOutboxStatusPending, usageEvidence[0].Status)
				assertBillingLedgerContractState(t, db, params, BillingLedgerStatusSettled, 940, 940, 60)
				var user User
				require.NoError(t, db.First(&user, params.UserId).Error)
				assert.Equal(t, 60, user.UsedQuota)
				assert.Equal(t, 1, user.RequestCount)
				delivered, err := DeliverBillingLogOutbox(10)
				require.NoError(t, err)
				assert.Equal(t, 1, delivered)
				var logCount int64
				require.NoError(t, db.Model(&Log{}).Where("request_id = ? AND type = ?", params.RequestId, LogTypeConsume).Count(&logCount).Error)
				assert.EqualValues(t, 1, logCount)
			})

			t.Run("settled and refunded states are terminal", func(t *testing.T) {
				resetBillingLedgerContractRows(t, db)
				settled := seedBillingLedgerContractAccount(t, db, "settled", 1_000)
				_, err := CreateBillingReservation(settled)
				require.NoError(t, err)
				require.NoError(t, MarkBillingLedgerDispatched(settled.RequestId))
				require.NoError(t, SettleBillingLedger(settled.RequestId, 60))
				require.NoError(t, SettleBillingLedger(settled.RequestId, 60))
				assert.ErrorIs(t, SettleBillingLedger(settled.RequestId, 61), ErrBillingLedgerAmountMismatch)
				assert.ErrorIs(t, RefundBillingReservation(settled.RequestId), ErrBillingLedgerInvalidState)
				assertBillingLedgerContractState(t, db, settled, BillingLedgerStatusSettled, 940, 940, 60)

				resetBillingLedgerContractRows(t, db)
				refunded := seedBillingLedgerContractAccount(t, db, "refunded", 1_000)
				_, err = CreateBillingReservation(refunded)
				require.NoError(t, err)
				require.NoError(t, RefundBillingReservation(refunded.RequestId))
				require.NoError(t, RefundBillingReservation(refunded.RequestId))
				assert.ErrorIs(t, MarkBillingLedgerDispatched(refunded.RequestId), ErrBillingLedgerInvalidState)
				assert.ErrorIs(t, SettleBillingLedger(refunded.RequestId, 100), ErrBillingLedgerInvalidState)
				assertBillingLedgerContractState(t, db, refunded, BillingLedgerStatusRefunded, 1_000, 1_000, 0)
			})
		})
	}
}

func openBillingLedgerDialectDB(t *testing.T, dialect, dsn string) *gorm.DB {
	t.Helper()
	var dialector gorm.Dialector
	switch dialect {
	case "sqlite":
		dialector = sqlite.Open(dsn)
	case "mysql":
		dialector = mysql.Open(dsn)
	case "postgres":
		dialector = postgres.Open(dsn)
	default:
		t.Fatalf("unsupported billing ledger test dialect %q", dialect)
	}
	db, err := gorm.Open(dialector, &gorm.Config{})
	require.NoError(t, err)
	sqlDB, err := db.DB()
	require.NoError(t, err)
	sqlDB.SetMaxOpenConns(8)
	return db
}

func recreateBillingLedgerContractTables(t *testing.T, db *gorm.DB) {
	t.Helper()
	for _, table := range []interface{}{&BillingLogOutbox{}, &Log{}, &Channel{}, &BillingLedger{}, &Token{}, &UserSubscription{}, &SubscriptionPlan{}, &User{}} {
		require.NoError(t, db.Migrator().DropTable(table))
	}
	require.NoError(t, db.AutoMigrate(&User{}, &SubscriptionPlan{}, &UserSubscription{}, &Token{}, &BillingLedger{}, &Channel{}, &Log{}, &BillingLogOutbox{}))
	t.Cleanup(func() {
		for _, table := range []interface{}{&BillingLogOutbox{}, &Log{}, &Channel{}, &BillingLedger{}, &Token{}, &UserSubscription{}, &SubscriptionPlan{}, &User{}} {
			assert.NoError(t, db.Migrator().DropTable(table))
		}
	})
}

func resetBillingLedgerContractRows(t *testing.T, db *gorm.DB) {
	t.Helper()
	for _, table := range []string{"billing_log_outboxes", "logs", "channels", "billing_ledgers", "tokens", "user_subscriptions", "subscription_plans", "users"} {
		require.NoError(t, db.Exec("DELETE FROM "+table).Error)
	}
}

func seedBillingLedgerContractAccount(t *testing.T, db *gorm.DB, suffix string, quota int) BillingReserveParams {
	t.Helper()
	user := User{Username: "ledger-" + suffix, Quota: quota, Status: common.UserStatusEnabled}
	require.NoError(t, db.Create(&user).Error)
	token := Token{UserId: user.Id, Key: "ledger-token-" + suffix, Name: "ledger", Status: common.TokenStatusEnabled, RemainQuota: quota}
	require.NoError(t, db.Create(&token).Error)
	return BillingReserveParams{
		RequestId:     "ledger-request-" + suffix,
		UserId:        user.Id,
		TokenId:       token.Id,
		FundingSource: BillingFundingWallet,
		Amount:        100,
	}
}

func assertBillingLedgerContractState(t *testing.T, db *gorm.DB, params BillingReserveParams, status string, wallet, tokenRemain, tokenUsed int) {
	t.Helper()
	var ledger BillingLedger
	require.NoError(t, db.Where("request_id = ?", params.RequestId).First(&ledger).Error)
	assert.Equal(t, status, ledger.Status)
	assert.Equal(t, params.UserId, ledger.UserId)
	assert.Equal(t, params.TokenId, ledger.TokenId)
	var count int64
	require.NoError(t, db.Model(&BillingLedger{}).Where("request_id = ?", params.RequestId).Count(&count).Error)
	assert.EqualValues(t, 1, count)
	assertBillingLedgerContractBalances(t, db, params, wallet, tokenRemain, tokenUsed)
}

func assertBillingLedgerContractBalances(t *testing.T, db *gorm.DB, params BillingReserveParams, wallet, tokenRemain, tokenUsed int) {
	t.Helper()
	var user User
	require.NoError(t, db.Select("quota").First(&user, params.UserId).Error)
	assert.Equal(t, wallet, user.Quota)
	var token Token
	require.NoError(t, db.Select("remain_quota", "used_quota").First(&token, params.TokenId).Error)
	assert.Equal(t, tokenRemain, token.RemainQuota)
	assert.Equal(t, tokenUsed, token.UsedQuota)
	assert.GreaterOrEqual(t, user.Quota, 0)
	assert.GreaterOrEqual(t, token.RemainQuota, 0)
	assert.GreaterOrEqual(t, token.UsedQuota, 0)
}
