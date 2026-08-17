package model

import (
	"context"
	"fmt"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestAutoCandidateHealthCircuitLifecycle(t *testing.T) {
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	require.NoError(t, err)
	require.NoError(t, db.AutoMigrate(&AutoCandidateHealthState{}))
	previous := DB
	DB = db
	t.Cleanup(func() { DB = previous })
	ctx := context.Background()

	first, err := BeginAutoCandidateHealthAttempt(ctx, 17, "request-1:0", 30)
	require.NoError(t, err)
	require.NoError(t, FinishAutoCandidateHealthAttempt(ctx, first, false, false, true, "timeout", 2, 30))
	state, err := GetAutoCandidateHealthState(ctx, 17)
	require.NoError(t, err)
	assert.Equal(t, AutoCandidateHealthClosed, state.State)
	assert.Equal(t, 1, state.ConsecutiveFailures)

	second, err := BeginAutoCandidateHealthAttempt(ctx, 17, "request-2:0", 30)
	require.NoError(t, err)
	require.NoError(t, FinishAutoCandidateHealthAttempt(ctx, second, false, false, true, "rate_limit", 2, 30))
	state, err = GetAutoCandidateHealthState(ctx, 17)
	require.NoError(t, err)
	assert.Equal(t, AutoCandidateHealthOpen, state.State)
	assert.Greater(t, state.OpenUntil, common.GetTimestamp())

	_, err = BeginAutoCandidateHealthAttempt(ctx, 17, "request-3:0", 30)
	assert.ErrorIs(t, err, ErrAutoCandidateCircuitOpen)

	require.NoError(t, db.Model(&AutoCandidateHealthState{}).Where("channel_id = ?", 17).Update("open_until", common.GetTimestamp()-1).Error)
	probe, err := BeginAutoCandidateHealthAttempt(ctx, 17, "request-probe:0", 30)
	require.NoError(t, err)
	assert.Equal(t, "request-probe:0", probe.ProbeOwner)
	_, err = BeginAutoCandidateHealthAttempt(ctx, 17, "request-concurrent:0", 30)
	assert.ErrorIs(t, err, ErrAutoCandidateCircuitOpen)

	require.NoError(t, FinishAutoCandidateHealthAttempt(ctx, probe, true, false, false, "", 2, 30))
	state, err = GetAutoCandidateHealthState(ctx, 17)
	require.NoError(t, err)
	assert.Equal(t, AutoCandidateHealthClosed, state.State)
	assert.Zero(t, state.ConsecutiveFailures)
	states, err := ListAutoCandidateHealthStates(ctx)
	require.NoError(t, err)
	require.Len(t, states, 1)
	require.NoError(t, ResetAutoCandidateHealthState(ctx, 17))
}

func TestAutoCandidateHealthIgnoresStaleProbeCompletion(t *testing.T) {
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	require.NoError(t, err)
	require.NoError(t, db.AutoMigrate(&AutoCandidateHealthState{}))
	previous := DB
	DB = db
	t.Cleanup(func() { DB = previous })
	ctx := context.Background()
	now := common.GetTimestamp()
	require.NoError(t, db.Create(&AutoCandidateHealthState{
		ChannelId: 19, State: AutoCandidateHealthHalfOpen, ConsecutiveFailures: 3,
		ProbeOwner: "new-owner", ProbeLeaseUntil: now + 30, CreatedAt: now, UpdatedAt: now,
	}).Error)

	require.NoError(t, FinishAutoCandidateHealthAttempt(ctx,
		AutoCandidateHealthLease{ChannelID: 19, ProbeOwner: "stale-owner"}, true, false, false, "", 3, 30))
	state, err := GetAutoCandidateHealthState(ctx, 19)
	require.NoError(t, err)
	assert.Equal(t, AutoCandidateHealthHalfOpen, state.State)
	assert.Equal(t, "new-owner", state.ProbeOwner)
}

func TestAutoCandidateHealthCanceledProbeAllowsImmediateRetry(t *testing.T) {
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	require.NoError(t, err)
	require.NoError(t, db.AutoMigrate(&AutoCandidateHealthState{}))
	previous := DB
	DB = db
	t.Cleanup(func() { DB = previous })
	ctx := context.Background()
	now := common.GetTimestamp()
	require.NoError(t, db.Create(&AutoCandidateHealthState{
		ChannelId: 20, State: AutoCandidateHealthOpen, ConsecutiveFailures: 3,
		OpenUntil: now - 1, CreatedAt: now, UpdatedAt: now,
	}).Error)

	probe, err := BeginAutoCandidateHealthAttempt(ctx, 20, "neutral-probe:0", 30)
	require.NoError(t, err)
	require.NoError(t, FinishAutoCandidateHealthAttempt(ctx, probe, false, true, false, "client_canceled", 3, 30))

	next, err := BeginAutoCandidateHealthAttempt(ctx, 20, "next-probe:0", 30)
	require.NoError(t, err)
	assert.Equal(t, "next-probe:0", next.ProbeOwner)
	state, err := GetAutoCandidateHealthState(ctx, 20)
	require.NoError(t, err)
	assert.Equal(t, 3, state.ConsecutiveFailures)
	assert.Empty(t, state.LastErrorCode)
}

func TestAutoRouteWindowStoplineTripsOnFailureRate(t *testing.T) {
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	require.NoError(t, err)
	require.NoError(t, db.AutoMigrate(&AutoRouteEvaluation{}, &AutoRouteSafetyState{}))
	previousDB := DB
	previousEnabled := common.AutoRouteAutoStopEnabled
	previousWindow := common.AutoRouteAutoStopWindowSeconds
	previousMinSamples := common.AutoRouteAutoStopMinSamples
	previousFailureRate := common.AutoRouteAutoStopFailureRateBPS
	previousP99 := common.AutoRouteAutoStopP99LatencyMS
	DB = db
	common.AutoRouteAutoStopEnabled = true
	common.AutoRouteAutoStopWindowSeconds = 300
	common.AutoRouteAutoStopMinSamples = 3
	common.AutoRouteAutoStopFailureRateBPS = 5000
	common.AutoRouteAutoStopP99LatencyMS = 1_000_000
	t.Cleanup(func() {
		DB = previousDB
		common.AutoRouteAutoStopEnabled = previousEnabled
		common.AutoRouteAutoStopWindowSeconds = previousWindow
		common.AutoRouteAutoStopMinSamples = previousMinSamples
		common.AutoRouteAutoStopFailureRateBPS = previousFailureRate
		common.AutoRouteAutoStopP99LatencyMS = previousP99
	})

	for i, outcome := range []string{"succeeded", "failed", "failed"} {
		evaluation := AutoRouteEvaluation{
			RequestId: fmt.Sprintf("window-%d", i), VirtualModel: "coding-auto",
			GatewayOutcome: outcome, AttemptCount: 1, Attempts: "[]", DurationMs: 10,
		}
		require.NoError(t, CreateAutoRouteEvaluation(&evaluation))
	}
	state, err := GetAutoRouteSafetyState(context.Background(), "coding-auto")
	require.NoError(t, err)
	require.NotNil(t, state)
	assert.Equal(t, AutoRouteSafetyTripped, state.Status)
	assert.Equal(t, "failure_rate", state.Reason)

	require.NoError(t, ResetAutoRouteSafetyState(context.Background(), "coding-auto"))
	require.NoError(t, db.Where("virtual_model = ?", "coding-auto").Delete(&AutoRouteEvaluation{}).Error)
	common.AutoRouteAutoStopFailureRateBPS = 10_000
	common.AutoRouteAutoStopP99LatencyMS = 100
	for i, duration := range []int64{10, 20, 100} {
		evaluation := AutoRouteEvaluation{
			RequestId: fmt.Sprintf("latency-%d", i), VirtualModel: "coding-auto",
			GatewayOutcome: "succeeded", AttemptCount: 1, Attempts: "[]", DurationMs: duration,
		}
		require.NoError(t, CreateAutoRouteEvaluation(&evaluation))
	}
	state, err = GetAutoRouteSafetyState(context.Background(), "coding-auto")
	require.NoError(t, err)
	require.NotNil(t, state)
	assert.Equal(t, AutoRouteSafetyTripped, state.Status)
	assert.Equal(t, "p99_latency", state.Reason)
}
