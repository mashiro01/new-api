package service

import (
	"context"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/QuantumNous/new-api/service/routeplan"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestAutoCandidateRuntimeSnapshotRecordsOperationalSignals(t *testing.T) {
	resetAutoCandidateRuntimeStoreForTest(t)
	started := time.Unix(1_700_000_000, 0)
	attempt := relaycommon.RequestAttempt{
		CandidateID: "quality", ChannelID: 42, PhysicalModel: "model-a", ProfileID: 9, ProfileVersion: 2,
		PlannedTargetProtocol: "openai-responses", CompletionTokens: 100, CacheReadTokens: 50,
	}
	info := &relaycommon.RelayInfo{FirstResponseTime: started.Add(500 * time.Millisecond)}
	info.RequestAttempts = []relaycommon.RequestAttempt{attempt}
	info.BeginRequestAttempt(0)
	current := info.CurrentRequestAttempt()
	*current = attempt
	current.OutputStarted = true
	beginAutoCandidateRuntimeAttempt(current, true, started)
	recordAutoCandidateRuntimeResponse(current, started.Add(200*time.Millisecond))

	finishAutoCandidateRuntimeAttempt(info, relaycommon.RequestAttemptOutcomeSuccess, nil, started.Add(1500*time.Millisecond))
	snapshot := autoCandidateRuntimeSnapshot(42, "model-a", 9, 2, "openai-responses", "", started.Add(2*time.Second))

	assert.Equal(t, int64(1), snapshot.Samples)
	assert.Equal(t, int64(10_000), snapshot.SuccessRateBPS)
	assert.Equal(t, int64(200), snapshot.AverageResponseHeaderMS)
	assert.Equal(t, int64(1), snapshot.ResponseHeaderSamples)
	assert.Equal(t, int64(1), snapshot.E2ESamples)
	assert.Equal(t, int64(1), snapshot.TTFTSamples)
	assert.Equal(t, int64(500), snapshot.P95TTFTMS)
	assert.Equal(t, int64(2_000), snapshot.P95E2EMS)
	assert.Equal(t, int64(10_000), snapshot.CacheHitRateBPS)
	assert.Equal(t, int64(100_000), snapshot.ThroughputMilliTokensPerSecond)
	assert.Equal(t, int64(1), snapshot.TPOTSamples)
	assert.Equal(t, int64(20_000), snapshot.P95TPOTMicros)
	assert.Zero(t, snapshot.InFlight)
}

func TestAutoCandidateRuntimeSnapshotSeparatesVariantsAndExpires(t *testing.T) {
	resetAutoCandidateRuntimeStoreForTest(t)
	started := time.Unix(1_700_000_000, 0)
	attempt := &relaycommon.RequestAttempt{
		CandidateID: "fast", ChannelID: 42, PhysicalModel: "model-a", ProfileID: 9, ProfileVersion: 2,
		PlannedTargetProtocol: "openai-responses",
	}
	info := &relaycommon.RelayInfo{}
	info.RequestAttempts = []relaycommon.RequestAttempt{*attempt}
	info.BeginRequestAttempt(0)
	*info.CurrentRequestAttempt() = *attempt
	beginAutoCandidateRuntimeAttempt(info.CurrentRequestAttempt(), false, started)
	finishAutoCandidateRuntimeAttempt(info, relaycommon.RequestAttemptOutcomeTransportFailure,
		types.NewOpenAIError(assert.AnError, types.ErrorCodeBadResponseStatusCode, 429), started.Add(time.Second))

	matching := autoCandidateRuntimeSnapshot(42, "model-a", 9, 2, "openai-responses", "", started.Add(time.Second))
	otherRevision := autoCandidateRuntimeSnapshot(42, "model-a", 9, 3, "openai-responses", "", started.Add(time.Second))
	otherProfile := autoCandidateRuntimeSnapshot(42, "model-a", 10, 2, "openai-responses", "", started.Add(time.Second))
	expired := autoCandidateRuntimeSnapshot(42, "model-a", 9, 2, "openai-responses", "", started.Add(6*time.Minute))

	assert.Equal(t, int64(10_000), matching.RateLimitedRateBPS)
	assert.Zero(t, otherRevision.Samples)
	assert.Zero(t, otherProfile.Samples)
	assert.Zero(t, expired.Samples)
}

func TestAutoCandidateRuntimeFinishIsIdempotent(t *testing.T) {
	resetAutoCandidateRuntimeStoreForTest(t)
	started := time.Unix(1_700_000_000, 0)
	info := &relaycommon.RelayInfo{}
	info.RequestAttempts = []relaycommon.RequestAttempt{{
		CandidateID: "fast", ChannelID: 42, PhysicalModel: "model-a", PlannedTargetProtocol: "openai-responses",
	}}
	info.BeginRequestAttempt(0)
	*info.CurrentRequestAttempt() = info.RequestAttempts[0]
	beginAutoCandidateRuntimeAttempt(info.CurrentRequestAttempt(), false, started)

	finishAutoCandidateRuntimeAttempt(info, relaycommon.RequestAttemptOutcomeSuccess, nil, started.Add(time.Second))
	finishAutoCandidateRuntimeAttempt(info, relaycommon.RequestAttemptOutcomeSuccess, nil, started.Add(2*time.Second))

	snapshot := autoCandidateRuntimeSnapshot(42, "model-a", 0, 0, "openai-responses", "", started.Add(2*time.Second))
	require.Equal(t, int64(1), snapshot.Samples)
}

func TestAutoCandidateRuntimeCancellationReleasesInFlightWithoutSampling(t *testing.T) {
	resetAutoCandidateRuntimeStoreForTest(t)
	started := time.Unix(1_700_000_000, 0)
	info := &relaycommon.RelayInfo{}
	info.BeginRequestAttempt(0)
	info.SetCurrentRequestAttemptRoute("fast", 42, "model-a", 9, 2, "", "openai-responses", "", 0)
	beginAutoCandidateRuntimeAttempt(info.CurrentRequestAttempt(), true, started)

	finishAutoCandidateRuntimeAttempt(info, relaycommon.RequestAttemptOutcomeCanceled,
		types.NewErrorWithStatusCode(context.Canceled, types.ErrorCodeClientCanceled, 499), started.Add(time.Second))

	snapshot := autoCandidateRuntimeSnapshot(42, "model-a", 9, 2, "openai-responses", "", started.Add(time.Second))
	assert.Zero(t, snapshot.InFlight)
	assert.Zero(t, snapshot.Samples)
	assert.Zero(t, snapshot.ProviderFailureRateBPS)
}

func TestAutoCandidateRuntimeSnapshotsUseDurableShortAndLongWindows(t *testing.T) {
	resetAutoCandidateRuntimeStoreForTest(t)
	db := setupAutoChannelTestDB(t)
	require.NoError(t, db.AutoMigrate(&model.SupplierRequestAttempt{}))
	previousLedger := common.AutoSupplierAttemptLedgerEnabled
	common.AutoSupplierAttemptLedgerEnabled = true
	t.Cleanup(func() { common.AutoSupplierAttemptLedgerEnabled = previousLedger })

	now := time.Unix(1_700_000_000, 0)
	rows := []model.SupplierRequestAttempt{
		{RequestId: "recent", CandidateId: "candidate", ChannelId: 42, PhysicalModel: "model-a", ProfileId: 9,
			ProfileVersion: 2, TargetProtocol: "openai-responses", Status: model.SupplierAttemptStatusSucceeded,
			IsStream: true, WasDispatched: true, DispatchedAtMs: now.Add(-time.Second).UnixMilli(),
			FirstByteAtMs: now.Add(-500 * time.Millisecond).UnixMilli(), EndedAtMs: now.UnixMilli(),
			OutputStarted: true, CompletionTokens: 101},
		{RequestId: "long-only", CandidateId: "candidate", ChannelId: 42, PhysicalModel: "model-a", ProfileId: 9,
			ProfileVersion: 2, TargetProtocol: "openai-responses", Status: model.SupplierAttemptStatusFailed,
			WasDispatched: true, DispatchedAtMs: now.Add(-11 * time.Minute).UnixMilli(), EndedAtMs: now.Add(-10 * time.Minute).UnixMilli(), HttpStatus: 500},
	}
	require.NoError(t, db.Create(&rows).Error)

	snapshots := autoCandidateRuntimeSnapshots(context.Background(), "durable-window-test", []routeplan.Candidate{{
		ID: "candidate", ChannelID: 42, Model: "model-a", ProfileID: 9, ProfileRevision: 2,
		TargetProtocol: "openai-responses",
	}}, now)
	snapshot := snapshots["candidate"]
	assert.True(t, snapshot.DurableEvidence)
	assert.False(t, snapshot.EvidenceTruncated)
	assert.Equal(t, int64(1), snapshot.Samples)
	assert.Equal(t, int64(1), snapshot.E2ESamples)
	assert.Equal(t, int64(10_000), snapshot.SuccessRateBPS)
	assert.Equal(t, int64(2), snapshot.LongSamples)
	assert.Equal(t, int64(2), snapshot.LongE2ESamples)
	assert.Equal(t, int64(5_000), snapshot.LongSuccessRateBPS)
	assert.Equal(t, int64(5_000), snapshot.P95TPOTMicros)
	assert.Equal(t, int64(1), snapshot.TPOTSamples)
	assert.Equal(t, int64(1), snapshot.LongTPOTSamples)
	assert.Equal(t, int64(5_000), snapshot.LongP95TPOTMicros)
}

func TestAutoCandidateDurableRuntimeSeparatesProfileRevisions(t *testing.T) {
	resetAutoCandidateRuntimeStoreForTest(t)
	db := setupAutoChannelTestDB(t)
	require.NoError(t, db.AutoMigrate(&model.SupplierRequestAttempt{}))
	previousLedger := common.AutoSupplierAttemptLedgerEnabled
	common.AutoSupplierAttemptLedgerEnabled = true
	t.Cleanup(func() { common.AutoSupplierAttemptLedgerEnabled = previousLedger })

	now := time.Unix(1_700_000_000, 0)
	rows := []model.SupplierRequestAttempt{
		{RequestId: "revision-2", CandidateId: "revision-2", ChannelId: 42, PhysicalModel: "model-a", ProfileId: 9,
			ProfileVersion: 2, TargetProtocol: "openai-responses", Status: model.SupplierAttemptStatusSucceeded,
			WasDispatched: true, DispatchedAtMs: now.Add(-time.Second).UnixMilli(), EndedAtMs: now.UnixMilli()},
		{RequestId: "revision-3", CandidateId: "revision-3", ChannelId: 42, PhysicalModel: "model-a", ProfileId: 9,
			ProfileVersion: 3, TargetProtocol: "openai-responses", Status: model.SupplierAttemptStatusFailed,
			WasDispatched: true, DispatchedAtMs: now.Add(-time.Second).UnixMilli(), EndedAtMs: now.UnixMilli()},
	}
	require.NoError(t, db.Create(&rows).Error)

	snapshots := autoCandidateRuntimeSnapshots(context.Background(), "durable-revision-isolation", []routeplan.Candidate{
		{ID: "revision-2", ChannelID: 42, Model: "model-a", ProfileID: 9, ProfileRevision: 2, TargetProtocol: "openai-responses"},
		{ID: "revision-3", ChannelID: 42, Model: "model-a", ProfileID: 9, ProfileRevision: 3, TargetProtocol: "openai-responses"},
	}, now)

	assert.Equal(t, int64(10_000), snapshots["revision-2"].SuccessRateBPS)
	assert.Zero(t, snapshots["revision-3"].SuccessRateBPS)
}

func TestAutoCandidateRuntimeSnapshotMarksPercentileOverflow(t *testing.T) {
	aggregate := autoCandidateRuntimeBucket{e2eSamples: 1, ttftSamples: 1, tpotSamples: 1}
	aggregate.e2eLatencyDistribution[len(autoCandidateLatencyBoundsMS)] = 1
	aggregate.ttftDistribution[len(autoCandidateLatencyBoundsMS)] = 1
	aggregate.tpotDistribution[len(autoCandidateTPOTBoundsMicros)] = 1

	snapshot := autoCandidateRuntimeSnapshotFromAggregate(aggregate, 0)

	assert.True(t, snapshot.P95E2EOverflow)
	assert.True(t, snapshot.P95TTFTOverflow)
	assert.True(t, snapshot.P95TPOTOverflow)
}

func TestSupplierRuntimeTPOTRequiresStreamingAndMultipleOutputTokens(t *testing.T) {
	var aggregate autoCandidateRuntimeBucket
	base := model.SupplierRuntimeEvidence{
		Status: model.SupplierAttemptStatusSucceeded, DispatchedAtMs: 100, FirstByteAtMs: 200,
		EndedAtMs: 1_200, OutputStarted: true,
	}
	nonStreaming := base
	nonStreaming.CompletionTokens = 100
	recordSupplierRuntimeEvidence(&aggregate, nonStreaming)
	oneToken := base
	oneToken.IsStream = true
	oneToken.CompletionTokens = 1
	recordSupplierRuntimeEvidence(&aggregate, oneToken)

	snapshot := autoCandidateRuntimeSnapshotFromAggregate(aggregate, 0)
	assert.Equal(t, int64(2), snapshot.Samples)
	assert.Zero(t, snapshot.TPOTSamples)
	assert.Zero(t, snapshot.P95TPOTMicros)
}

func resetAutoCandidateRuntimeStoreForTest(t *testing.T) {
	t.Helper()
	autoCandidateRuntimeStore.Lock()
	previous := autoCandidateRuntimeStore.entries
	autoCandidateRuntimeStore.entries = map[autoCandidateRuntimeKey]*autoCandidateRuntimeEntry{}
	autoCandidateRuntimeStore.Unlock()
	autoCandidateRuntimeCache.Lock()
	previousCache := autoCandidateRuntimeCache.entries
	autoCandidateRuntimeCache.entries = map[string]autoCandidateRuntimeCacheEntry{}
	autoCandidateRuntimeCache.Unlock()
	t.Cleanup(func() {
		autoCandidateRuntimeStore.Lock()
		autoCandidateRuntimeStore.entries = previous
		autoCandidateRuntimeStore.Unlock()
		autoCandidateRuntimeCache.Lock()
		autoCandidateRuntimeCache.entries = previousCache
		autoCandidateRuntimeCache.Unlock()
	})
}
