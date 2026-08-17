package service

import (
	"context"
	"net/http"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/service/routeplan"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestSupplierRetryAfterAcceptsStandardFormsAndBoundsCooldown(t *testing.T) {
	now := time.Date(2026, time.August, 14, 12, 0, 0, 0, time.UTC)
	tests := []struct {
		name       string
		statusCode int
		value      string
		want       time.Time
	}{
		{name: "delta seconds", statusCode: http.StatusTooManyRequests, value: "30", want: now.Add(30 * time.Second)},
		{name: "http date", statusCode: http.StatusServiceUnavailable, value: now.Add(time.Minute).Format(http.TimeFormat), want: now.Add(time.Minute)},
		{name: "bounded", statusCode: http.StatusTooManyRequests, value: "86400", want: now.Add(autoCandidateRetryAfterMax)},
		{name: "overflow safe", statusCode: http.StatusTooManyRequests, value: "9223372036854775807", want: now.Add(autoCandidateRetryAfterMax)},
		{name: "unrelated response", statusCode: http.StatusBadGateway, value: "30"},
		{name: "invalid", statusCode: http.StatusTooManyRequests, value: "later"},
		{name: "non-positive", statusCode: http.StatusTooManyRequests, value: "0"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			header := make(http.Header)
			header.Set("Retry-After", test.value)
			assert.Equal(t, test.want, supplierRetryAfter(header, test.statusCode, now))
		})
	}
}

func TestAutoCandidateBackpressureIsSharedAndExpires(t *testing.T) {
	useAutoCandidateCapacityRedis(t)
	resetAutoCandidateBackpressureStoreForTest(t)
	now := time.Now()
	until := now.Add(30 * time.Second)
	recordAutoCandidateBackpressure(context.Background(), 41, "upstream-model", until)
	candidates := []routeplan.Candidate{
		{ID: "variant-a", ChannelID: 41, Model: "upstream-model"},
		{ID: "variant-b", ChannelID: 41, Model: "upstream-model"},
		{ID: "other", ChannelID: 42, Model: "upstream-model"},
	}

	snapshots, err := autoCandidateBackpressureSnapshots(context.Background(), candidates, now)
	require.NoError(t, err)
	assert.Equal(t, until.UnixMilli(), snapshots["variant-a"])
	assert.Equal(t, until.UnixMilli(), snapshots["variant-b"])
	assert.Zero(t, snapshots["other"])
	assert.ErrorIs(t, rejectLocalAutoCandidateBackpressure(41, "upstream-model", now), ErrAutoCandidateRateLimited)
	autoCandidateBackpressureStore.Lock()
	autoCandidateBackpressureStore.untilByKey = map[string]int64{}
	autoCandidateBackpressureStore.Unlock()
	assert.ErrorIs(t, BeginAutoCandidateAttempt(context.Background(), autoCandidateCapacityInfo("other-instance", 1)), ErrAutoCandidateRateLimited)

	snapshots, err = autoCandidateBackpressureSnapshots(context.Background(), candidates, until.Add(time.Millisecond))
	require.NoError(t, err)
	assert.Empty(t, snapshots)
}

func TestAutoCandidateBackpressureKeepsLongestObservedCooldown(t *testing.T) {
	useAutoCandidateCapacityRedis(t)
	resetAutoCandidateBackpressureStoreForTest(t)
	now := time.Now()
	recordAutoCandidateBackpressure(context.Background(), 41, "upstream-model", now.Add(time.Minute))
	recordAutoCandidateBackpressure(context.Background(), 41, "upstream-model", now.Add(10*time.Second))

	snapshots, err := autoCandidateBackpressureSnapshots(context.Background(), []routeplan.Candidate{{
		ID: "candidate", ChannelID: 41, Model: "upstream-model",
	}}, now)
	require.NoError(t, err)
	assert.Equal(t, now.Add(time.Minute).UnixMilli(), snapshots["candidate"])
}

func resetAutoCandidateBackpressureStoreForTest(t *testing.T) {
	t.Helper()
	autoCandidateBackpressureStore.Lock()
	previous := autoCandidateBackpressureStore.untilByKey
	autoCandidateBackpressureStore.untilByKey = map[string]int64{}
	autoCandidateBackpressureStore.Unlock()
	t.Cleanup(func() {
		autoCandidateBackpressureStore.Lock()
		autoCandidateBackpressureStore.untilByKey = previous
		autoCandidateBackpressureStore.Unlock()
	})
}
