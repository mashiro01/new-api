//go:build integration

package model

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/go-redis/redis/v8"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestBillingLedgerRedisFenceContract(t *testing.T) {
	redisURL := os.Getenv("TEST_BILLING_REDIS_URL")
	if redisURL == "" {
		t.Skip("set TEST_BILLING_REDIS_URL to run the real Redis contract")
	}
	options, err := redis.ParseURL(redisURL)
	require.NoError(t, err)
	client := redis.NewClient(options)
	require.NoError(t, client.Ping(t.Context()).Err())
	t.Cleanup(func() { assert.NoError(t, client.Close()) })

	db := openBillingLedgerSQLite(t, filepath.Join(t.TempDir(), "billing-ledger-redis.db"))
	installBillingLedgerTestDB(t, db)
	oldRDB := common.RDB
	oldRedisEnabled := common.RedisEnabled
	common.RDB = client
	common.RedisEnabled = true
	t.Cleanup(func() {
		common.RDB = oldRDB
		common.RedisEnabled = oldRedisEnabled
	})

	user, token := seedBillingLedgerWallet(t, db, 1_000)
	require.NoError(t, populateUserCache(user))
	initialized, err := cacheInitToken(token)
	require.NoError(t, err)
	assert.Equal(t, 1, initialized)
	keys := []string{
		getUserCacheKey(user.Id), getUserQuotaCacheFenceKey(user.Id),
		getTokenCacheKey(token.Key), getTokenCacheFenceKey(token.Key),
	}
	t.Cleanup(func() { _ = client.Del(context.Background(), keys...).Err() })

	params := BillingReserveParams{
		RequestId: "real-redis-fence", UserId: user.Id, TokenId: token.Id,
		FundingSource: BillingFundingWallet, Amount: 100,
	}
	_, err = CreateBillingReservation(params)
	require.NoError(t, err)
	assert.EqualValues(t, 0, client.Exists(t.Context(), getUserCacheKey(user.Id)).Val())
	assert.EqualValues(t, 1, client.Exists(t.Context(), getUserQuotaCacheFenceKey(user.Id)).Val())
	assert.EqualValues(t, 0, client.Exists(t.Context(), getTokenCacheKey(token.Key)).Val())
	assert.EqualValues(t, 1, client.Exists(t.Context(), getTokenCacheFenceKey(token.Key)).Val())

	// A reader holding the pre-mutation snapshots cannot publish either cache
	// while the real Redis fences are active.
	require.NoError(t, writeUserCache(user.ToBaseUser(), true))
	initialized, err = cacheInitToken(token)
	require.NoError(t, err)
	assert.Zero(t, initialized)
	assert.EqualValues(t, 0, client.Exists(t.Context(), getUserCacheKey(user.Id), getTokenCacheKey(token.Key)).Val())

	require.NoError(t, MarkBillingLedgerDispatched(params.RequestId))
	deadClient := redis.NewClient(&redis.Options{
		Addr: "127.0.0.1:1", DialTimeout: 50 * time.Millisecond,
		ReadTimeout: 50 * time.Millisecond, WriteTimeout: 50 * time.Millisecond,
	})
	common.RDB = deadClient
	require.Error(t, SettleBillingLedger(params.RequestId, 60))
	require.NoError(t, deadClient.Close())
	assertBillingLedgerWallet(t, db, params.RequestId, BillingLedgerStatusDispatched, 900, 900, 100)

	// Once Redis connectivity returns, the same settlement can be retried and
	// commits exactly once.
	common.RDB = client
	require.NoError(t, SettleBillingLedger(params.RequestId, 60))
	require.NoError(t, SettleBillingLedger(params.RequestId, 60))
	assertBillingLedgerWallet(t, db, params.RequestId, BillingLedgerStatusSettled, 940, 940, 60)
}

func TestBillingLedgerRedisRestartContract(t *testing.T) {
	redisURL := os.Getenv("TEST_BILLING_REDIS_URL")
	container := os.Getenv("TEST_BILLING_REDIS_CONTAINER")
	if redisURL == "" || container == "" {
		t.Skip("set TEST_BILLING_REDIS_URL and TEST_BILLING_REDIS_CONTAINER to run the Redis restart contract")
	}
	options, err := redis.ParseURL(redisURL)
	require.NoError(t, err)
	options.DialTimeout = 200 * time.Millisecond
	options.ReadTimeout = 200 * time.Millisecond
	options.WriteTimeout = 200 * time.Millisecond
	options.MaxRetries = -1
	client := redis.NewClient(options)
	require.NoError(t, waitForRedisState(t.Context(), client, true))
	t.Cleanup(func() { assert.NoError(t, client.Close()) })

	db := openBillingLedgerSQLite(t, filepath.Join(t.TempDir(), "billing-ledger-redis-restart.db"))
	installBillingLedgerTestDB(t, db)
	oldRDB := common.RDB
	oldRedisEnabled := common.RedisEnabled
	common.RDB = client
	common.RedisEnabled = true
	t.Cleanup(func() {
		common.RDB = oldRDB
		common.RedisEnabled = oldRedisEnabled
	})

	user, token := seedBillingLedgerWallet(t, db, 1_000)
	require.NoError(t, populateUserCache(user))
	initialized, err := cacheInitToken(token)
	require.NoError(t, err)
	assert.Equal(t, 1, initialized)
	params := BillingReserveParams{
		RequestId: "redis-restart", UserId: user.Id, TokenId: token.Id,
		FundingSource: BillingFundingWallet, Amount: 100,
	}
	_, err = CreateBillingReservation(params)
	require.NoError(t, err)
	require.NoError(t, MarkBillingLedgerDispatched(params.RequestId))

	require.NoError(t, exec.CommandContext(t.Context(), "docker", "stop", "-t", "1", container).Run())
	t.Cleanup(func() { _ = exec.Command("docker", "start", container).Run() })
	require.NoError(t, waitForRedisState(t.Context(), client, false))
	err = SettleBillingLedger(params.RequestId, 60)
	require.ErrorContains(t, err, "fence billing user quota cache")
	assertBillingLedgerWallet(t, db, params.RequestId, BillingLedgerStatusDispatched, 900, 900, 100)

	require.NoError(t, exec.CommandContext(t.Context(), "docker", "start", container).Run())
	require.NoError(t, waitForRedisState(t.Context(), client, true))
	require.NoError(t, SettleBillingLedger(params.RequestId, 60))
	require.NoError(t, SettleBillingLedger(params.RequestId, 60))
	assertBillingLedgerWallet(t, db, params.RequestId, BillingLedgerStatusSettled, 940, 940, 60)
	assert.EqualValues(t, 0, client.Exists(t.Context(), getUserCacheKey(user.Id), getTokenCacheKey(token.Key)).Val())
	assert.EqualValues(t, 1, client.Exists(t.Context(), getUserQuotaCacheFenceKey(user.Id)).Val())
	assert.EqualValues(t, 1, client.Exists(t.Context(), getTokenCacheFenceKey(token.Key)).Val())
}

func waitForRedisState(ctx context.Context, client *redis.Client, wantAvailable bool) error {
	deadline := time.Now().Add(15 * time.Second)
	for time.Now().Before(deadline) {
		err := client.Ping(ctx).Err()
		if (err == nil) == wantAvailable {
			return nil
		}
		time.Sleep(100 * time.Millisecond)
	}
	if wantAvailable {
		return client.Ping(ctx).Err()
	}
	return errors.New("Redis remained available until timeout")
}
