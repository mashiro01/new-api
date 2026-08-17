package service

import (
	"context"
	"sync"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/QuantumNous/new-api/service/routeplan"
	"golang.org/x/sync/singleflight"
)

const (
	autoCandidateRuntimeBucketDuration  = time.Minute
	autoCandidateRuntimeBucketCount     = 5
	autoCandidateRuntimeMaxEntries      = 4096
	autoCandidateRuntimeLongWindow      = time.Hour
	autoCandidateRuntimeCacheTTL        = 5 * time.Second
	autoCandidateRuntimeCacheMaxEntries = 1024
	autoCandidateRuntimeEvidenceLimit   = 50_000
)

var autoCandidateLatencyBoundsMS = [...]int64{100, 250, 500, 1_000, 2_000, 4_000, 8_000, 16_000, 30_000, 60_000, 120_000, 300_000}
var autoCandidateTPOTBoundsMicros = [...]int64{500, 1_000, 2_000, 5_000, 10_000, 20_000, 40_000, 80_000, 160_000, 320_000, 640_000, 1_000_000, 2_000_000, 5_000_000}

type autoCandidateRuntimeKey struct {
	channelID       int
	model           string
	profileID       int64
	profileRevision int64
	protocol        string
	dialect         string
}

type autoCandidateRuntimeBucket struct {
	window                 int64
	samples                int64
	successes              int64
	providerFailures       int64
	rateLimited            int64
	serverErrors           int64
	responseHeaderSamples  int64
	responseHeaderTotalMS  int64
	e2eSamples             int64
	ttftSamples            int64
	cacheHits              int64
	outputTokens           int64
	generationMS           int64
	e2eLatencyDistribution [len(autoCandidateLatencyBoundsMS) + 1]int64
	ttftDistribution       [len(autoCandidateLatencyBoundsMS) + 1]int64
	tpotSamples            int64
	tpotDistribution       [len(autoCandidateTPOTBoundsMicros) + 1]int64
	retryAfterUntilMS      int64
}

type autoCandidateRuntimeEntry struct {
	mu         sync.Mutex
	buckets    [autoCandidateRuntimeBucketCount]autoCandidateRuntimeBucket
	inFlight   int64
	lastUpdate time.Time
}

var autoCandidateRuntimeStore = struct {
	sync.Mutex
	entries map[autoCandidateRuntimeKey]*autoCandidateRuntimeEntry
}{entries: map[autoCandidateRuntimeKey]*autoCandidateRuntimeEntry{}}

type autoCandidateDurableRuntime struct {
	short autoCandidateRuntimeBucket
	long  autoCandidateRuntimeBucket
}

type autoCandidateRuntimeCacheEntry struct {
	expires   time.Time
	snapshots map[autoCandidateRuntimeKey]routeplan.RuntimeSnapshot
}

var autoCandidateRuntimeCache = struct {
	sync.Mutex
	entries map[string]autoCandidateRuntimeCacheEntry
}{entries: map[string]autoCandidateRuntimeCacheEntry{}}

var autoCandidateRuntimeLoadGroup singleflight.Group

func autoCandidateRuntimeEntryFor(key autoCandidateRuntimeKey, now time.Time) *autoCandidateRuntimeEntry {
	autoCandidateRuntimeStore.Lock()
	defer autoCandidateRuntimeStore.Unlock()
	if entry := autoCandidateRuntimeStore.entries[key]; entry != nil {
		return entry
	}
	if len(autoCandidateRuntimeStore.entries) >= autoCandidateRuntimeMaxEntries {
		cutoff := now.Add(-2 * autoCandidateRuntimeBucketDuration * autoCandidateRuntimeBucketCount)
		for candidate, entry := range autoCandidateRuntimeStore.entries {
			entry.mu.Lock()
			stale := entry.inFlight == 0 && entry.lastUpdate.Before(cutoff)
			entry.mu.Unlock()
			if stale {
				delete(autoCandidateRuntimeStore.entries, candidate)
			}
		}
		if len(autoCandidateRuntimeStore.entries) >= autoCandidateRuntimeMaxEntries {
			return nil
		}
	}
	entry := &autoCandidateRuntimeEntry{lastUpdate: now}
	autoCandidateRuntimeStore.entries[key] = entry
	return entry
}

func autoCandidateRuntimeKeyForAttempt(attempt *relaycommon.RequestAttempt) (autoCandidateRuntimeKey, bool) {
	if attempt == nil || attempt.CandidateID == "" || attempt.ChannelID <= 0 || attempt.PhysicalModel == "" {
		return autoCandidateRuntimeKey{}, false
	}
	return autoCandidateRuntimeKey{
		channelID: attempt.ChannelID, model: attempt.PhysicalModel, profileID: attempt.ProfileID,
		profileRevision: attempt.ProfileVersion,
		protocol:        attempt.PlannedTargetProtocol, dialect: attempt.PlannedTargetDialect,
	}, true
}

func beginAutoCandidateRuntimeAttempt(attempt *relaycommon.RequestAttempt, streaming bool, now time.Time) {
	key, ok := autoCandidateRuntimeKeyForAttempt(attempt)
	if !ok || !attempt.RuntimeDispatchedAt.IsZero() {
		return
	}
	attempt.RuntimeDispatchedAt = now
	attempt.RuntimeStreaming = streaming
	entry := autoCandidateRuntimeEntryFor(key, now)
	if entry == nil {
		return
	}
	entry.mu.Lock()
	entry.inFlight++
	entry.lastUpdate = now
	entry.mu.Unlock()
}

func recordAutoCandidateRuntimeResponse(attempt *relaycommon.RequestAttempt, now time.Time) {
	if attempt == nil || attempt.RuntimeDispatchedAt.IsZero() || !attempt.RuntimeResponseAt.IsZero() {
		return
	}
	attempt.RuntimeResponseAt = now
}

func finishAutoCandidateRuntimeAttempt(info *relaycommon.RelayInfo, outcome relaycommon.RequestAttemptOutcome, relayErr *types.NewAPIError, now time.Time) {
	attempt := info.CurrentRequestAttempt()
	key, ok := autoCandidateRuntimeKeyForAttempt(attempt)
	if !ok || attempt.RuntimeDispatchedAt.IsZero() || attempt.RuntimeFinished {
		return
	}
	attempt.RuntimeFinished = true
	entry := autoCandidateRuntimeEntryFor(key, now)
	if entry == nil {
		return
	}
	entry.mu.Lock()
	defer entry.mu.Unlock()
	if entry.inFlight > 0 {
		entry.inFlight--
	}
	entry.lastUpdate = now
	if outcome == relaycommon.RequestAttemptOutcomeCanceled {
		return
	}

	window := now.UnixNano() / int64(autoCandidateRuntimeBucketDuration)
	index := int(window % autoCandidateRuntimeBucketCount)
	bucket := &entry.buckets[index]
	if bucket.window != window {
		*bucket = autoCandidateRuntimeBucket{window: window}
	}
	bucket.samples++
	if outcome == relaycommon.RequestAttemptOutcomeSuccess {
		bucket.successes++
	}
	if outcome == relaycommon.RequestAttemptOutcomeTransportFailure {
		bucket.providerFailures++
	}
	if relayErr != nil {
		if relayErr.StatusCode == 429 {
			bucket.rateLimited++
		}
		if relayErr.StatusCode >= 500 && relayErr.StatusCode <= 599 {
			bucket.serverErrors++
		}
	}

	e2eMS := max(now.Sub(attempt.RuntimeDispatchedAt).Milliseconds(), 0)
	bucket.e2eSamples++
	recordAutoCandidateLatency(&bucket.e2eLatencyDistribution, e2eMS)
	if !attempt.RuntimeResponseAt.IsZero() {
		bucket.responseHeaderSamples++
		bucket.responseHeaderTotalMS += max(attempt.RuntimeResponseAt.Sub(attempt.RuntimeDispatchedAt).Milliseconds(), 0)
	}
	if attempt.OutputStarted && info.FirstResponseTime.After(attempt.RuntimeDispatchedAt) {
		ttftMS := info.FirstResponseTime.Sub(attempt.RuntimeDispatchedAt).Milliseconds()
		bucket.ttftSamples++
		recordAutoCandidateLatency(&bucket.ttftDistribution, ttftMS)
		generationMS := now.Sub(info.FirstResponseTime).Milliseconds()
		if generationMS > 0 && attempt.CompletionTokens > 0 {
			bucket.generationMS += generationMS
			bucket.outputTokens += int64(attempt.CompletionTokens)
		}
		if attempt.RuntimeStreaming && generationMS > 0 && attempt.CompletionTokens > 1 {
			bucket.tpotSamples++
			recordAutoCandidateTPOT(&bucket.tpotDistribution, generationMS*1_000/int64(attempt.CompletionTokens-1))
		}
	}
	if attempt.CacheReadTokens > 0 {
		bucket.cacheHits++
	}
}

func recordAutoCandidateLatency(distribution *[len(autoCandidateLatencyBoundsMS) + 1]int64, latencyMS int64) {
	index := len(autoCandidateLatencyBoundsMS)
	for i, upper := range autoCandidateLatencyBoundsMS {
		if latencyMS <= upper {
			index = i
			break
		}
	}
	distribution[index]++
}

func recordAutoCandidateTPOT(distribution *[len(autoCandidateTPOTBoundsMicros) + 1]int64, tpotMicros int64) {
	index := len(autoCandidateTPOTBoundsMicros)
	for i, upper := range autoCandidateTPOTBoundsMicros {
		if tpotMicros <= upper {
			index = i
			break
		}
	}
	distribution[index]++
}

func autoCandidateRuntimeSnapshot(channelID int, model string, profileID, profileRevision int64, protocol, dialect string, now time.Time) routeplan.RuntimeSnapshot {
	key := autoCandidateRuntimeKey{
		channelID: channelID, model: model, profileID: profileID, profileRevision: profileRevision,
		protocol: protocol, dialect: dialect,
	}
	autoCandidateRuntimeStore.Lock()
	entry := autoCandidateRuntimeStore.entries[key]
	autoCandidateRuntimeStore.Unlock()
	if entry == nil {
		return routeplan.RuntimeSnapshot{}
	}

	entry.mu.Lock()
	defer entry.mu.Unlock()
	currentWindow := now.UnixNano() / int64(autoCandidateRuntimeBucketDuration)
	var aggregate autoCandidateRuntimeBucket
	for i := range entry.buckets {
		bucket := &entry.buckets[i]
		if bucket.window <= currentWindow-autoCandidateRuntimeBucketCount || bucket.window > currentWindow {
			continue
		}
		aggregate.samples += bucket.samples
		aggregate.successes += bucket.successes
		aggregate.providerFailures += bucket.providerFailures
		aggregate.rateLimited += bucket.rateLimited
		aggregate.serverErrors += bucket.serverErrors
		aggregate.responseHeaderSamples += bucket.responseHeaderSamples
		aggregate.responseHeaderTotalMS += bucket.responseHeaderTotalMS
		aggregate.e2eSamples += bucket.e2eSamples
		aggregate.ttftSamples += bucket.ttftSamples
		aggregate.cacheHits += bucket.cacheHits
		aggregate.outputTokens += bucket.outputTokens
		aggregate.generationMS += bucket.generationMS
		aggregate.tpotSamples += bucket.tpotSamples
		for j := range aggregate.e2eLatencyDistribution {
			aggregate.e2eLatencyDistribution[j] += bucket.e2eLatencyDistribution[j]
			aggregate.ttftDistribution[j] += bucket.ttftDistribution[j]
		}
		for j := range aggregate.tpotDistribution {
			aggregate.tpotDistribution[j] += bucket.tpotDistribution[j]
		}
	}
	return autoCandidateRuntimeSnapshotFromAggregate(aggregate, entry.inFlight)
}

func autoCandidateRuntimeSnapshotFromAggregate(aggregate autoCandidateRuntimeBucket, inFlight int64) routeplan.RuntimeSnapshot {
	snapshot := routeplan.RuntimeSnapshot{
		Samples: aggregate.samples, InFlight: inFlight,
		E2ESamples: aggregate.e2eSamples, TTFTSamples: aggregate.ttftSamples,
		ResponseHeaderSamples: aggregate.responseHeaderSamples,
	}
	if aggregate.samples > 0 {
		snapshot.SuccessRateBPS = aggregate.successes * 10_000 / aggregate.samples
		snapshot.ProviderFailureRateBPS = aggregate.providerFailures * 10_000 / aggregate.samples
		snapshot.RateLimitedRateBPS = aggregate.rateLimited * 10_000 / aggregate.samples
		snapshot.ServerErrorRateBPS = aggregate.serverErrors * 10_000 / aggregate.samples
		snapshot.CacheHitRateBPS = aggregate.cacheHits * 10_000 / aggregate.samples
	}
	if aggregate.e2eSamples > 0 {
		snapshot.P95E2EMS = autoCandidateLatencyPercentile(aggregate.e2eLatencyDistribution, aggregate.e2eSamples, 95)
		snapshot.P95E2EOverflow = aggregate.e2eLatencyDistribution[len(autoCandidateLatencyBoundsMS)] > 0
	}
	if aggregate.responseHeaderSamples > 0 {
		snapshot.AverageResponseHeaderMS = aggregate.responseHeaderTotalMS / aggregate.responseHeaderSamples
	}
	if aggregate.ttftSamples > 0 {
		snapshot.P95TTFTMS = autoCandidateLatencyPercentile(aggregate.ttftDistribution, aggregate.ttftSamples, 95)
		snapshot.P95TTFTOverflow = aggregate.ttftDistribution[len(autoCandidateLatencyBoundsMS)] > 0
	}
	if aggregate.generationMS > 0 {
		snapshot.ThroughputMilliTokensPerSecond = aggregate.outputTokens * 1_000_000 / aggregate.generationMS
	}
	if aggregate.tpotSamples > 0 {
		snapshot.TPOTSamples = aggregate.tpotSamples
		snapshot.P95TPOTMicros = autoCandidateTPOTPercentile(aggregate.tpotDistribution, aggregate.tpotSamples, 95)
		snapshot.P95TPOTOverflow = aggregate.tpotDistribution[len(autoCandidateTPOTBoundsMicros)] > 0
	}
	snapshot.RetryAfterUntilMS = aggregate.retryAfterUntilMS
	return snapshot
}

func autoCandidateRuntimeSnapshots(ctx context.Context, configHash string, candidates []routeplan.Candidate, now time.Time) map[string]routeplan.RuntimeSnapshot {
	localSnapshots := make(map[string]routeplan.RuntimeSnapshot, len(candidates))
	for _, candidate := range candidates {
		local := autoCandidateRuntimeSnapshot(candidate.ChannelID, candidate.Model, candidate.ProfileID, int64(candidate.ProfileRevision),
			candidate.TargetProtocol, candidate.TargetDialect, now)
		if local.Samples > 0 || local.InFlight > 0 {
			localSnapshots[candidate.ID] = local
		}
	}
	if !common.AutoSupplierAttemptLedgerEnabled {
		return localSnapshots
	}

	snapshots := make(map[string]routeplan.RuntimeSnapshot, len(candidates))
	for candidateID, local := range localSnapshots {
		if local.InFlight > 0 {
			snapshots[candidateID] = routeplan.RuntimeSnapshot{InFlight: local.InFlight}
		}
	}
	durable, err := loadAutoCandidateDurableRuntime(ctx, configHash, candidates, now)
	if err != nil {
		common.SysError("load auto candidate runtime evidence: " + err.Error())
		return snapshots
	}
	for _, candidate := range candidates {
		key := autoCandidateRuntimeKey{
			channelID: candidate.ChannelID, model: candidate.Model, profileID: candidate.ProfileID,
			profileRevision: int64(candidate.ProfileRevision),
			protocol:        candidate.TargetProtocol, dialect: candidate.TargetDialect,
		}
		snapshot, exists := durable[key]
		if !exists {
			continue
		}
		snapshot.InFlight = snapshots[candidate.ID].InFlight
		snapshots[candidate.ID] = snapshot
	}
	return snapshots
}

func loadAutoCandidateDurableRuntime(ctx context.Context, configHash string, candidates []routeplan.Candidate, now time.Time) (map[autoCandidateRuntimeKey]routeplan.RuntimeSnapshot, error) {
	autoCandidateRuntimeCache.Lock()
	if cached, exists := autoCandidateRuntimeCache.entries[configHash]; exists && now.Before(cached.expires) {
		autoCandidateRuntimeCache.Unlock()
		return cached.snapshots, nil
	}
	autoCandidateRuntimeCache.Unlock()
	result := autoCandidateRuntimeLoadGroup.DoChan(configHash, func() (interface{}, error) {
		autoCandidateRuntimeCache.Lock()
		if cached, exists := autoCandidateRuntimeCache.entries[configHash]; exists && now.Before(cached.expires) {
			autoCandidateRuntimeCache.Unlock()
			return cached.snapshots, nil
		}
		autoCandidateRuntimeCache.Unlock()
		return queryAutoCandidateDurableRuntime(ctx, configHash, candidates, now)
	})
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case loaded := <-result:
		if loaded.Err != nil {
			return nil, loaded.Err
		}
		return loaded.Val.(map[autoCandidateRuntimeKey]routeplan.RuntimeSnapshot), nil
	}
}

func queryAutoCandidateDurableRuntime(ctx context.Context, configHash string, candidates []routeplan.Candidate, now time.Time) (map[autoCandidateRuntimeKey]routeplan.RuntimeSnapshot, error) {
	targets := make([]model.SupplierRuntimeTarget, 0, len(candidates))
	for _, candidate := range candidates {
		targets = append(targets, model.SupplierRuntimeTarget{
			ChannelId: candidate.ChannelID, PhysicalModel: candidate.Model, ProfileId: candidate.ProfileID,
			ProfileVersion: int64(candidate.ProfileRevision), TargetProtocol: candidate.TargetProtocol,
			TargetDialect: candidate.TargetDialect,
		})
	}
	rows, truncated, err := model.GetSupplierRuntimeEvidence(ctx, targets, now.Add(-autoCandidateRuntimeLongWindow).UnixMilli(), autoCandidateRuntimeEvidenceLimit)
	if err != nil {
		return nil, err
	}
	shortStart := now.Add(-autoCandidateRuntimeBucketDuration * autoCandidateRuntimeBucketCount).UnixMilli()
	aggregates := make(map[autoCandidateRuntimeKey]*autoCandidateDurableRuntime, len(candidates))
	for _, row := range rows {
		key := autoCandidateRuntimeKey{
			channelID: row.ChannelId, model: row.PhysicalModel, profileID: row.ProfileId,
			profileRevision: row.ProfileVersion,
			protocol:        row.TargetProtocol, dialect: row.TargetDialect,
		}
		aggregate := aggregates[key]
		if aggregate == nil {
			aggregate = &autoCandidateDurableRuntime{}
			aggregates[key] = aggregate
		}
		recordSupplierRuntimeEvidence(&aggregate.long, row)
		if row.EndedAtMs >= shortStart {
			recordSupplierRuntimeEvidence(&aggregate.short, row)
		}
	}
	snapshots := make(map[autoCandidateRuntimeKey]routeplan.RuntimeSnapshot, len(aggregates))
	for key, aggregate := range aggregates {
		short := autoCandidateRuntimeSnapshotFromAggregate(aggregate.short, 0)
		long := autoCandidateRuntimeSnapshotFromAggregate(aggregate.long, 0)
		short.LongSamples = long.Samples
		short.LongSuccessRateBPS = long.SuccessRateBPS
		short.LongE2ESamples = long.E2ESamples
		short.LongP95E2EMS = long.P95E2EMS
		short.LongP95E2EOverflow = long.P95E2EOverflow
		short.LongTPOTSamples = long.TPOTSamples
		short.LongP95TPOTMicros = long.P95TPOTMicros
		short.LongP95TPOTOverflow = long.P95TPOTOverflow
		short.DurableEvidence = true
		short.EvidenceTruncated = truncated
		snapshots[key] = short
	}

	autoCandidateRuntimeCache.Lock()
	if len(autoCandidateRuntimeCache.entries) >= autoCandidateRuntimeCacheMaxEntries {
		for key, cached := range autoCandidateRuntimeCache.entries {
			if !now.Before(cached.expires) {
				delete(autoCandidateRuntimeCache.entries, key)
			}
		}
	}
	if len(autoCandidateRuntimeCache.entries) < autoCandidateRuntimeCacheMaxEntries {
		autoCandidateRuntimeCache.entries[configHash] = autoCandidateRuntimeCacheEntry{
			expires: now.Add(autoCandidateRuntimeCacheTTL), snapshots: snapshots,
		}
	}
	autoCandidateRuntimeCache.Unlock()
	return snapshots, nil
}

func recordSupplierRuntimeEvidence(bucket *autoCandidateRuntimeBucket, row model.SupplierRuntimeEvidence) {
	bucket.samples++
	if row.Status == model.SupplierAttemptStatusSucceeded {
		bucket.successes++
	} else {
		bucket.providerFailures++
	}
	if row.HttpStatus == 429 {
		bucket.rateLimited++
	}
	if row.HttpStatus >= 500 && row.HttpStatus <= 599 {
		bucket.serverErrors++
	}
	if row.RetryAfterUntilMs > bucket.retryAfterUntilMS {
		bucket.retryAfterUntilMS = row.RetryAfterUntilMs
	}
	if row.CacheReadTokens > 0 {
		bucket.cacheHits++
	}
	if row.DispatchedAtMs <= 0 || row.EndedAtMs < row.DispatchedAtMs {
		return
	}
	bucket.e2eSamples++
	recordAutoCandidateLatency(&bucket.e2eLatencyDistribution, row.EndedAtMs-row.DispatchedAtMs)
	if row.ResponseHeadersAtMs >= row.DispatchedAtMs && row.ResponseHeadersAtMs <= row.EndedAtMs {
		bucket.responseHeaderSamples++
		bucket.responseHeaderTotalMS += row.ResponseHeadersAtMs - row.DispatchedAtMs
	}
	if !row.OutputStarted || row.FirstByteAtMs < row.DispatchedAtMs || row.FirstByteAtMs > row.EndedAtMs {
		return
	}
	bucket.ttftSamples++
	recordAutoCandidateLatency(&bucket.ttftDistribution, row.FirstByteAtMs-row.DispatchedAtMs)
	if generationMS := row.EndedAtMs - row.FirstByteAtMs; generationMS > 0 && row.CompletionTokens > 0 {
		bucket.generationMS += generationMS
		bucket.outputTokens += row.CompletionTokens
		if row.IsStream && row.CompletionTokens > 1 {
			bucket.tpotSamples++
			recordAutoCandidateTPOT(&bucket.tpotDistribution, generationMS*1_000/(row.CompletionTokens-1))
		}
	}
}

func autoCandidateLatencyPercentile(distribution [len(autoCandidateLatencyBoundsMS) + 1]int64, samples, percentile int64) int64 {
	if samples <= 0 {
		return 0
	}
	target := (samples*percentile + 99) / 100
	var cumulative int64
	for i, count := range distribution {
		cumulative += count
		if cumulative < target {
			continue
		}
		if i < len(autoCandidateLatencyBoundsMS) {
			return autoCandidateLatencyBoundsMS[i]
		}
		return autoCandidateLatencyBoundsMS[len(autoCandidateLatencyBoundsMS)-1]
	}
	return 0
}

func autoCandidateTPOTPercentile(distribution [len(autoCandidateTPOTBoundsMicros) + 1]int64, samples, percentile int64) int64 {
	if samples <= 0 {
		return 0
	}
	target := (samples*percentile + 99) / 100
	var cumulative int64
	for i, count := range distribution {
		cumulative += count
		if cumulative < target {
			continue
		}
		if i < len(autoCandidateTPOTBoundsMicros) {
			return autoCandidateTPOTBoundsMicros[i]
		}
		return autoCandidateTPOTBoundsMicros[len(autoCandidateTPOTBoundsMicros)-1]
	}
	return 0
}
