package model

import (
	"context"
	"fmt"
	"strings"
	"testing"

	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestAutoCandidateCertificationCreateReplayAndLatest(t *testing.T) {
	db := setupAutoCandidateCertificationDB(t)
	first := autoCandidateCertificationFixture("probe-1", strings.Repeat("a", 64), strings.Repeat("b", 64), 11, 7)
	require.NoError(t, CreateAutoCandidateCertification(t.Context(), &first))
	require.NoError(t, CreateAutoCandidateCertification(t.Context(), &first))

	second := autoCandidateCertificationFixture("probe-2", first.IdentityHash, first.RevisionHash, 11, 7)
	second.Status = AutoCandidateCertificationIneligible
	second.ErrorCode = "tools_probe_failed"
	second.CheckedAt++
	second.ExpiresAt++
	require.NoError(t, CreateAutoCandidateCertification(t.Context(), &second))

	other := autoCandidateCertificationFixture("probe-3", strings.Repeat("c", 64), strings.Repeat("d", 64), 12, 8)
	require.NoError(t, CreateAutoCandidateCertification(t.Context(), &other))

	rows, err := GetLatestAutoCandidateCertifications(t.Context(), []AutoCandidateCertificationTarget{
		{IdentityHash: first.IdentityHash, RevisionHash: first.RevisionHash},
		{IdentityHash: other.IdentityHash, RevisionHash: other.RevisionHash},
	})
	require.NoError(t, err)
	require.Len(t, rows, 2)
	assert.Equal(t, second.Id, rows[AutoCandidateCertificationTarget{first.IdentityHash, first.RevisionHash}].Id)
	assert.Equal(t, other.Id, rows[AutoCandidateCertificationTarget{other.IdentityHash, other.RevisionHash}].Id)

	var count int64
	require.NoError(t, db.Model(&AutoCandidateCertification{}).Count(&count).Error)
	assert.Equal(t, int64(3), count)
}

func TestGetLatestAutoCandidateCertificationsReturnsEveryTargetDespiteUnevenHistory(t *testing.T) {
	setupAutoCandidateCertificationDB(t)
	busyIdentity := strings.Repeat("a", 64)
	busyRevision := strings.Repeat("b", 64)
	var latestBusy AutoCandidateCertification
	for i := 0; i < 100; i++ {
		latestBusy = autoCandidateCertificationFixture(
			fmt.Sprintf("busy-probe-%d", i), busyIdentity, busyRevision, 11, 7,
		)
		latestBusy.CheckedAt += int64(i)
		latestBusy.ExpiresAt += int64(i)
		require.NoError(t, CreateAutoCandidateCertification(t.Context(), &latestBusy))
	}

	quiet := autoCandidateCertificationFixture(
		"quiet-probe", strings.Repeat("c", 64), strings.Repeat("d", 64), 12, 8,
	)
	require.NoError(t, CreateAutoCandidateCertification(t.Context(), &quiet))

	busyTarget := AutoCandidateCertificationTarget{IdentityHash: busyIdentity, RevisionHash: busyRevision}
	quietTarget := AutoCandidateCertificationTarget{IdentityHash: quiet.IdentityHash, RevisionHash: quiet.RevisionHash}
	rows, err := GetLatestAutoCandidateCertifications(t.Context(), []AutoCandidateCertificationTarget{busyTarget, quietTarget})
	require.NoError(t, err)
	require.Len(t, rows, 2)
	assert.Equal(t, latestBusy.Id, rows[busyTarget].Id)
	assert.Equal(t, quiet.Id, rows[quietTarget].Id)
}

func TestGetLatestAutoCandidateCertificationsDoesNotReuseOldRevision(t *testing.T) {
	setupAutoCandidateCertificationDB(t)
	identity := strings.Repeat("a", 64)
	oldRevision := strings.Repeat("b", 64)
	currentRevision := strings.Repeat("c", 64)
	old := autoCandidateCertificationFixture("old-probe", identity, oldRevision, 11, 7)
	require.NoError(t, CreateAutoCandidateCertification(t.Context(), &old))

	currentTarget := AutoCandidateCertificationTarget{IdentityHash: identity, RevisionHash: currentRevision}
	rows, err := GetLatestAutoCandidateCertifications(t.Context(), []AutoCandidateCertificationTarget{currentTarget})
	require.NoError(t, err)
	assert.Empty(t, rows)

	byIdentity, err := GetLatestAutoCandidateCertificationsByIdentity(t.Context(), []string{identity})
	require.NoError(t, err)
	require.Len(t, byIdentity, 1)
	assert.Equal(t, old.Id, byIdentity[identity].Id)
}

func TestAutoCandidateCertificationRejectsReplayConflictAndDigestCollision(t *testing.T) {
	setupAutoCandidateCertificationDB(t)
	original := autoCandidateCertificationFixture("probe-1", strings.Repeat("a", 64), strings.Repeat("b", 64), 11, 7)
	require.NoError(t, CreateAutoCandidateCertification(t.Context(), &original))

	conflict := original
	conflict.ExpiresAt++
	assert.ErrorIs(t, CreateAutoCandidateCertification(t.Context(), &conflict), ErrAutoCandidateCertificationConflict)

	collision := autoCandidateCertificationFixture("probe-2", strings.Repeat("c", 64), strings.Repeat("d", 64), 11, 7)
	assert.ErrorIs(t, CreateAutoCandidateCertification(t.Context(), &collision), ErrAutoCandidateProfileDigestCollision)
}

func TestAutoCandidateCertificationValidatesBoundary(t *testing.T) {
	setupAutoCandidateCertificationDB(t)
	tests := []struct {
		name   string
		mutate func(*AutoCandidateCertification)
	}{
		{name: "invalid digest", mutate: func(item *AutoCandidateCertification) { item.IdentityHash = "bad" }},
		{name: "invalid profile", mutate: func(item *AutoCandidateCertification) { item.ProfileId = 0 }},
		{name: "invalid status", mutate: func(item *AutoCandidateCertification) { item.Status = "unknown" }},
		{name: "eligible error", mutate: func(item *AutoCandidateCertification) { item.ErrorCode = "failed" }},
		{name: "invalid validity", mutate: func(item *AutoCandidateCertification) { item.ExpiresAt = item.CheckedAt }},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			item := autoCandidateCertificationFixture("probe", strings.Repeat("a", 64), strings.Repeat("b", 64), 11, 7)
			test.mutate(&item)
			assert.Error(t, CreateAutoCandidateCertification(t.Context(), &item))
		})
	}

	cancelled, cancel := context.WithCancel(context.Background())
	cancel()
	_, err := GetLatestAutoCandidateCertifications(cancelled, []AutoCandidateCertificationTarget{{
		IdentityHash: strings.Repeat("a", 64), RevisionHash: strings.Repeat("b", 64),
	}})
	assert.ErrorIs(t, err, context.Canceled)
}

func TestGetLatestAutoCandidateCertificationsValidatesTargets(t *testing.T) {
	setupAutoCandidateCertificationDB(t)
	valid := AutoCandidateCertificationTarget{
		IdentityHash: strings.Repeat("a", 64),
		RevisionHash: strings.Repeat("b", 64),
	}

	_, err := GetLatestAutoCandidateCertifications(t.Context(), nil)
	assert.Error(t, err)

	tooMany := make([]AutoCandidateCertificationTarget, maxAutoCertificationTargets+1)
	for i := range tooMany {
		tooMany[i] = valid
	}
	_, err = GetLatestAutoCandidateCertifications(t.Context(), tooMany)
	assert.Error(t, err)

	invalidIdentity := valid
	invalidIdentity.IdentityHash = "not-a-digest"
	_, err = GetLatestAutoCandidateCertifications(t.Context(), []AutoCandidateCertificationTarget{invalidIdentity})
	assert.Error(t, err)

	invalidRevision := valid
	invalidRevision.RevisionHash = "not-a-digest"
	_, err = GetLatestAutoCandidateCertifications(t.Context(), []AutoCandidateCertificationTarget{invalidRevision})
	assert.Error(t, err)

	_, err = GetLatestAutoCandidateCertificationsByIdentity(t.Context(), nil)
	assert.Error(t, err)
	_, err = GetLatestAutoCandidateCertificationsByIdentity(t.Context(), []string{"not-a-digest"})
	assert.Error(t, err)
}

func setupAutoCandidateCertificationDB(t *testing.T) *gorm.DB {
	t.Helper()
	original := DB
	db, err := gorm.Open(sqlite.Open("file:"+t.Name()+"?mode=memory&cache=shared"), &gorm.Config{})
	require.NoError(t, err)
	DB = db
	t.Cleanup(func() {
		DB = original
		sqlDB, dbErr := db.DB()
		if dbErr == nil {
			require.NoError(t, sqlDB.Close())
		}
	})
	require.NoError(t, db.AutoMigrate(&AutoCandidateCertification{}))
	return db
}

func autoCandidateCertificationFixture(probe, identity, revision string, profileID int64, profileRevision int) AutoCandidateCertification {
	return AutoCandidateCertification{
		ProbeId: probe, IdentityHash: identity, RevisionHash: revision,
		ProfileId: profileID, ProfileRevision: profileRevision,
		ChannelId: 10, PhysicalModel: "model-a", TargetProtocol: "openai-responses",
		ThinkingMode: "enabled", ResolvedEffort: "high",
		ProbeSuiteRevision: "probe-suite-v1", CapabilityRevision: strings.Repeat("e", 64),
		ExecutionRevision: strings.Repeat("f", 64), Status: AutoCandidateCertificationEligible,
		EvidenceHash: strings.Repeat("1", 64), CheckedAt: 100, ExpiresAt: 200,
	}
}
