package service

import (
	"context"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/QuantumNous/new-api/service/routeplan"
	"github.com/alicebob/miniredis/v2"
	"github.com/go-redis/redis/v8"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestAutoCandidateCapacityAdmissionIsAtomicAndReleasable(t *testing.T) {
	useAutoCandidateCapacityRedis(t)
	first := autoCandidateCapacityInfo("first", 1)
	second := autoCandidateCapacityInfo("second", 1)

	require.NoError(t, BeginAutoCandidateAttempt(context.Background(), first))
	assert.ErrorIs(t, BeginAutoCandidateAttempt(context.Background(), second), ErrAutoCandidateCapacityFull)
	require.NoError(t, FinishSupplierAttempt(nil, first, relaycommon.RequestAttemptOutcomeRouteIneligible, nil))
	require.NoError(t, BeginAutoCandidateAttempt(context.Background(), second))
	require.NoError(t, second.CurrentRequestAttempt().CapacityLease.Release(context.Background()))
}

func TestAutoCandidateCapacityAdmissionBoundsConcurrentCallers(t *testing.T) {
	useAutoCandidateCapacityRedis(t)
	const callers = 8
	results := make(chan struct {
		info *relaycommon.RelayInfo
		err  error
	}, callers)
	var wait sync.WaitGroup
	for index := 0; index < callers; index++ {
		wait.Add(1)
		go func(index int) {
			defer wait.Done()
			info := autoCandidateCapacityInfo(fmt.Sprintf("concurrent-%d", index), 3)
			results <- struct {
				info *relaycommon.RelayInfo
				err  error
			}{info: info, err: BeginAutoCandidateAttempt(context.Background(), info)}
		}(index)
	}
	wait.Wait()
	close(results)

	admitted := 0
	for result := range results {
		if result.err != nil {
			assert.ErrorIs(t, result.err, ErrAutoCandidateCapacityFull)
			continue
		}
		admitted++
		require.NoError(t, result.info.CurrentRequestAttempt().CapacityLease.Release(context.Background()))
	}
	assert.Equal(t, 3, admitted)
}

func TestAutoCandidateCapacitySnapshotUsesDistributedActiveLeases(t *testing.T) {
	useAutoCandidateCapacityRedis(t)
	info := autoCandidateCapacityInfo("snapshot", 2)
	require.NoError(t, BeginAutoCandidateAttempt(context.Background(), info))
	t.Cleanup(func() {
		assert.NoError(t, info.CurrentRequestAttempt().CapacityLease.Release(context.Background()))
	})

	candidate := routeplan.Candidate{
		ID: "primary", ChannelID: 41, Model: "upstream-model", ProfileID: 9, ProfileRevision: 2,
		TargetProtocol: "openai-responses", MaxConcurrency: 2,
	}
	snapshots, err := autoCandidateCapacitySnapshots(context.Background(), []routeplan.Candidate{candidate}, time.Now())
	require.NoError(t, err)
	assert.Equal(t, int32(1), snapshots["primary"].active)
}

func TestAutoCandidateCapacitySnapshotRemovesExpiredCrashLease(t *testing.T) {
	server := useAutoCandidateCapacityRedis(t)
	info := autoCandidateCapacityInfo("crashed", 1)
	require.NoError(t, BeginAutoCandidateAttempt(context.Background(), info))
	t.Cleanup(func() {
		assert.NoError(t, info.CurrentRequestAttempt().CapacityLease.Release(context.Background()))
	})
	server.FastForward(autoCandidateCapacityLeaseTTL + time.Second)

	candidate := routeplan.Candidate{
		ID: "primary", ChannelID: 41, Model: "upstream-model", MaxConcurrency: 1,
	}
	snapshots, err := autoCandidateCapacitySnapshots(context.Background(), []routeplan.Candidate{candidate}, time.Now().Add(autoCandidateCapacityLeaseTTL+time.Second))
	require.NoError(t, err)
	assert.Zero(t, snapshots["primary"].active)
}

func TestAutoCandidateCapacityIsNeutralWithoutRedis(t *testing.T) {
	previousEnabled, previousRDB := common.RedisEnabled, common.RDB
	common.RedisEnabled, common.RDB = false, nil
	t.Cleanup(func() { common.RedisEnabled, common.RDB = previousEnabled, previousRDB })

	info := autoCandidateCapacityInfo("no-redis", 1)
	require.NoError(t, BeginAutoCandidateAttempt(context.Background(), info))
	assert.Nil(t, info.CurrentRequestAttempt().CapacityLease)
}

func autoCandidateCapacityInfo(requestID string, maxConcurrency int) *relaycommon.RelayInfo {
	info := &relaycommon.RelayInfo{RequestId: requestID, RelayFormat: types.RelayFormatOpenAIResponses}
	info.BeginRequestAttempt(0)
	info.SetCurrentRequestAttemptRoute("primary", 41, "upstream-model", 9, 2, "", "openai-responses", "", maxConcurrency)
	return info
}

func useAutoCandidateCapacityRedis(t *testing.T) *miniredis.Miniredis {
	t.Helper()
	server := miniredis.RunT(t)
	client := redis.NewClient(&redis.Options{Addr: server.Addr()})
	previousEnabled, previousRDB := common.RedisEnabled, common.RDB
	previousHealth := common.AutoCandidateHealthEnabled
	common.RedisEnabled, common.RDB = true, client
	common.AutoCandidateHealthEnabled = false
	t.Cleanup(func() {
		common.RedisEnabled, common.RDB = previousEnabled, previousRDB
		common.AutoCandidateHealthEnabled = previousHealth
		assert.NoError(t, client.Close())
	})
	return server
}
