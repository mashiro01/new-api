package service

import (
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service/routeplan"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestResolveAutoCandidateProfileCertification(t *testing.T) {
	originalDB := model.DB
	db, err := gorm.Open(sqlite.Open("file:"+t.Name()+"?mode=memory&cache=shared"), &gorm.Config{})
	require.NoError(t, err)
	model.DB = db
	t.Cleanup(func() {
		model.DB = originalDB
		sqlDB, dbErr := db.DB()
		if dbErr == nil {
			require.NoError(t, sqlDB.Close())
		}
	})
	require.NoError(t, db.AutoMigrate(&model.AutoCandidateCertification{}))

	identity := strings.Repeat("a", 64)
	revision := strings.Repeat("b", 64)
	spec := AutoCandidateProfileSpec{
		ProfileID: 11, ProfileRevision: 7, IdentityHash: identity, RevisionHash: revision,
		CapabilityRevision: strings.Repeat("c", 64), ExecutionRevision: strings.Repeat("d", 64),
		ProbeSuiteRevision: "probe-suite-v1", ChannelID: 10, PhysicalModel: "model-a",
		TargetProtocol: "openai-responses", ThinkingMode: "enabled", ResolvedEffort: "high",
	}

	evidence, reason, err := ResolveAutoCandidateProfileCertification(t.Context(), spec, 150)
	require.NoError(t, err)
	assert.Nil(t, evidence)
	assert.Equal(t, routeplan.ReasonProfileMissing, reason)

	previous := certificationForSpec(spec)
	previous.ProbeId = "previous"
	previous.RevisionHash = strings.Repeat("e", 64)
	previous.ProfileRevision = 6
	require.NoError(t, model.CreateAutoCandidateCertification(t.Context(), &previous))
	evidence, reason, err = ResolveAutoCandidateProfileCertification(t.Context(), spec, 150)
	require.NoError(t, err)
	require.NotNil(t, evidence)
	assert.Equal(t, routeplan.ReasonProfileMismatch, reason)

	current := certificationForSpec(spec)
	require.NoError(t, model.CreateAutoCandidateCertification(t.Context(), &current))
	evidence, reason, err = ResolveAutoCandidateProfileCertification(t.Context(), spec, 150)
	require.NoError(t, err)
	require.NotNil(t, evidence)
	assert.Empty(t, reason)

	stale := current
	stale.Id = 0
	stale.CreatedAt = 0
	stale.ProbeId = "stale"
	stale.CheckedAt = 200
	stale.ExpiresAt = 300
	require.NoError(t, model.CreateAutoCandidateCertification(t.Context(), &stale))
	_, reason, err = ResolveAutoCandidateProfileCertification(t.Context(), spec, 300)
	require.NoError(t, err)
	assert.Equal(t, routeplan.ReasonProfileStale, reason)

	ineligible := stale
	ineligible.Id = 0
	ineligible.CreatedAt = 0
	ineligible.ProbeId = "ineligible"
	ineligible.Status = model.AutoCandidateCertificationIneligible
	ineligible.ErrorCode = "tools_probe_failed"
	ineligible.CheckedAt = 300
	ineligible.ExpiresAt = 400
	require.NoError(t, model.CreateAutoCandidateCertification(t.Context(), &ineligible))
	_, reason, err = ResolveAutoCandidateProfileCertification(t.Context(), spec, 350)
	require.NoError(t, err)
	assert.Equal(t, routeplan.ReasonProfileIneligible, reason)

	_, reason, err = ResolveAutoCandidateProfileCertification(t.Context(), spec, 400)
	require.NoError(t, err)
	assert.Equal(t, routeplan.ReasonProfileStale, reason)
}

func TestResolveAutoCandidateProfileCertificationsPreservesInputOrder(t *testing.T) {
	originalDB := model.DB
	db, err := gorm.Open(sqlite.Open("file:"+t.Name()+"?mode=memory&cache=shared"), &gorm.Config{})
	require.NoError(t, err)
	model.DB = db
	t.Cleanup(func() {
		model.DB = originalDB
		sqlDB, dbErr := db.DB()
		if dbErr == nil {
			require.NoError(t, sqlDB.Close())
		}
	})
	require.NoError(t, db.AutoMigrate(&model.AutoCandidateCertification{}))

	eligibleSpec := AutoCandidateProfileSpec{
		ProfileID: 21, ProfileRevision: 3,
		IdentityHash: strings.Repeat("1", 64), RevisionHash: strings.Repeat("2", 64),
		CapabilityRevision: strings.Repeat("3", 64), ExecutionRevision: strings.Repeat("4", 64),
		ProbeSuiteRevision: "probe-suite-v1", ChannelID: 20, PhysicalModel: "model-b",
		TargetProtocol: "openai-chat", ThinkingMode: "disabled",
	}
	eligible := certificationForSpec(eligibleSpec)
	eligible.ProbeId = "eligible"
	require.NoError(t, model.CreateAutoCandidateCertification(t.Context(), &eligible))
	missingSpec := eligibleSpec
	missingSpec.ProfileID = 22
	missingSpec.IdentityHash = strings.Repeat("5", 64)
	missingSpec.RevisionHash = strings.Repeat("6", 64)

	resolved, err := ResolveAutoCandidateProfileCertifications(t.Context(), []AutoCandidateProfileSpec{missingSpec, eligibleSpec}, 150)
	require.NoError(t, err)
	require.Len(t, resolved, 2)
	assert.Equal(t, routeplan.ReasonProfileMissing, resolved[0].Reason)
	assert.Nil(t, resolved[0].Evidence)
	assert.Empty(t, resolved[1].Reason)
	require.NotNil(t, resolved[1].Evidence)
	assert.Equal(t, eligible.Id, resolved[1].Evidence.Id)
}

func certificationForSpec(spec AutoCandidateProfileSpec) model.AutoCandidateCertification {
	return model.AutoCandidateCertification{
		ProbeId: "current", IdentityHash: spec.IdentityHash, RevisionHash: spec.RevisionHash,
		ProfileId: spec.ProfileID, ProfileRevision: spec.ProfileRevision,
		ChannelId: spec.ChannelID, PhysicalModel: spec.PhysicalModel, TargetProtocol: spec.TargetProtocol,
		TargetDialect: spec.TargetDialect, ThinkingMode: spec.ThinkingMode, ResolvedEffort: spec.ResolvedEffort,
		ProbeSuiteRevision: spec.ProbeSuiteRevision, CapabilityRevision: spec.CapabilityRevision,
		ExecutionRevision: spec.ExecutionRevision, Status: model.AutoCandidateCertificationEligible,
		EvidenceHash: strings.Repeat("f", 64), CheckedAt: 100, ExpiresAt: 200,
	}
}
