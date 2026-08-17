package service

import (
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/model"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestPublishAutoCandidateCertificationPublishesEligibleEvidence(t *testing.T) {
	db := setupAutoCandidateCertificationPublicationDB(t)
	publication := autoCandidateCertificationPublicationFixture()
	publication.Outcomes[0], publication.Outcomes[1] = publication.Outcomes[1], publication.Outcomes[0]

	evidence, err := PublishAutoCandidateCertification(t.Context(), publication)

	require.NoError(t, err)
	require.NotNil(t, evidence)
	assert.Equal(t, model.AutoCandidateCertificationEligible, evidence.Status)
	assert.Empty(t, evidence.ErrorCode)
	assert.Len(t, evidence.EvidenceHash, 64)
	var stored model.AutoCandidateCertification
	require.NoError(t, db.First(&stored).Error)
	assert.Equal(t, evidence.EvidenceHash, stored.EvidenceHash)
}

func TestPublishAutoCandidateCertificationRejectsInvalidProbeSetsWithoutWriting(t *testing.T) {
	tests := []struct {
		name   string
		mutate func(*AutoCandidateCertificationPublication)
	}{
		{
			name: "empty required set",
			mutate: func(publication *AutoCandidateCertificationPublication) {
				publication.RequiredProbeNames = nil
				publication.Outcomes = nil
			},
		},
		{
			name: "missing outcome",
			mutate: func(publication *AutoCandidateCertificationPublication) {
				publication.Outcomes = publication.Outcomes[:1]
			},
		},
		{
			name: "extra outcome",
			mutate: func(publication *AutoCandidateCertificationPublication) {
				publication.Outcomes = append(publication.Outcomes, AutoCandidateCertificationProbeOutcome{
					Name: "extra", Passed: true, EvidenceDigest: strings.Repeat("c", 64),
				})
			},
		},
		{
			name: "duplicate required name",
			mutate: func(publication *AutoCandidateCertificationPublication) {
				publication.RequiredProbeNames = append(publication.RequiredProbeNames, publication.RequiredProbeNames[0])
			},
		},
		{
			name: "duplicate outcome",
			mutate: func(publication *AutoCandidateCertificationPublication) {
				publication.Outcomes = append(publication.Outcomes, publication.Outcomes[0])
			},
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			db := setupAutoCandidateCertificationPublicationDB(t)
			publication := autoCandidateCertificationPublicationFixture()
			test.mutate(&publication)

			evidence, err := PublishAutoCandidateCertification(t.Context(), publication)

			assert.Nil(t, evidence)
			require.Error(t, err)
			var count int64
			require.NoError(t, db.Model(&model.AutoCandidateCertification{}).Count(&count).Error)
			assert.Zero(t, count)
		})
	}
}

func TestPublishAutoCandidateCertificationRejectsChangedSpecWithoutWriting(t *testing.T) {
	db := setupAutoCandidateCertificationPublicationDB(t)
	publication := autoCandidateCertificationPublicationFixture()
	publication.CurrentSpec.ExecutionRevision = strings.Repeat("9", 64)

	evidence, err := PublishAutoCandidateCertification(t.Context(), publication)

	assert.Nil(t, evidence)
	assert.ErrorIs(t, err, ErrAutoCandidateCertificationSpecChanged)
	var count int64
	require.NoError(t, db.Model(&model.AutoCandidateCertification{}).Count(&count).Error)
	assert.Zero(t, count)
}

func TestPublishAutoCandidateCertificationPublishesStableIneligibleError(t *testing.T) {
	setupAutoCandidateCertificationPublicationDB(t)
	publication := autoCandidateCertificationPublicationFixture()
	publication.Outcomes[1].Passed = false
	publication.Outcomes[1].ErrorCode = "tools_not_observed"

	evidence, err := PublishAutoCandidateCertification(t.Context(), publication)

	require.NoError(t, err)
	require.NotNil(t, evidence)
	assert.Equal(t, model.AutoCandidateCertificationIneligible, evidence.Status)
	assert.Equal(t, "tools_not_observed", evidence.ErrorCode)
}

func TestPublishAutoCandidateCertificationIsIdempotentAndRejectsConflict(t *testing.T) {
	db := setupAutoCandidateCertificationPublicationDB(t)
	publication := autoCandidateCertificationPublicationFixture()

	first, err := PublishAutoCandidateCertification(t.Context(), publication)
	require.NoError(t, err)
	require.NotNil(t, first)
	reversed := publication
	reversed.Outcomes = append([]AutoCandidateCertificationProbeOutcome(nil), publication.Outcomes...)
	reversed.Outcomes[0], reversed.Outcomes[1] = reversed.Outcomes[1], reversed.Outcomes[0]
	second, err := PublishAutoCandidateCertification(t.Context(), reversed)
	require.NoError(t, err)
	require.NotNil(t, second)
	assert.Equal(t, first.EvidenceHash, second.EvidenceHash)
	var count int64
	require.NoError(t, db.Model(&model.AutoCandidateCertification{}).Count(&count).Error)
	assert.Equal(t, int64(1), count)

	conflict := publication
	conflict.Outcomes = append([]AutoCandidateCertificationProbeOutcome(nil), publication.Outcomes...)
	conflict.Outcomes[0].EvidenceDigest = strings.Repeat("d", 64)
	_, err = PublishAutoCandidateCertification(t.Context(), conflict)
	assert.ErrorIs(t, err, model.ErrAutoCandidateCertificationConflict)
	require.NoError(t, db.Model(&model.AutoCandidateCertification{}).Count(&count).Error)
	assert.Equal(t, int64(1), count)
}

func setupAutoCandidateCertificationPublicationDB(t *testing.T) *gorm.DB {
	t.Helper()
	original := model.DB
	db, err := gorm.Open(sqlite.Open("file:"+t.Name()+"?mode=memory&cache=shared"), &gorm.Config{})
	require.NoError(t, err)
	model.DB = db
	t.Cleanup(func() {
		model.DB = original
		sqlDB, dbErr := db.DB()
		if dbErr == nil {
			require.NoError(t, sqlDB.Close())
		}
	})
	require.NoError(t, db.AutoMigrate(&model.AutoCandidateCertification{}))
	return db
}

func autoCandidateCertificationPublicationFixture() AutoCandidateCertificationPublication {
	spec := AutoCandidateProfileSpec{
		ProfileID: 11, ProfileRevision: 7,
		IdentityHash: strings.Repeat("1", 64), RevisionHash: strings.Repeat("2", 64),
		CapabilityRevision: strings.Repeat("3", 64), ExecutionRevision: strings.Repeat("4", 64),
		ProbeSuiteRevision: "probe-suite-v1", ChannelID: 10, PhysicalModel: "model-a",
		TargetProtocol: "openai-responses", TargetDialect: "openrouter",
		ThinkingMode: "enabled", ResolvedEffort: "high",
	}
	return AutoCandidateCertificationPublication{
		ProbeID: "probe-1", StartedSpec: spec, CurrentSpec: spec,
		RequiredProbeNames: []string{"stream", "tools"},
		Outcomes: []AutoCandidateCertificationProbeOutcome{
			{Name: "stream", Passed: true, EvidenceDigest: strings.Repeat("a", 64)},
			{Name: "tools", Passed: true, EvidenceDigest: strings.Repeat("b", 64)},
		},
		CheckedAt: 100, ExpiresAt: 200,
	}
}
