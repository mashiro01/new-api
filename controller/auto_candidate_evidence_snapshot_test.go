package controller

import (
	"fmt"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/service/routeplan"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestBuildAutoCandidateEvidenceSnapshotExportsExactReadyArtifacts(t *testing.T) {
	profile, capacity := setupAutoCandidateEvidenceSnapshot(t, "ready", 262_144, 131_072)
	now := int64(1_000)
	publishAutoCandidateEvidenceSnapshot(t, profile, capacity, now, model.AutoCandidateContextVerificationClaimedWindow, 262_144)

	snapshot, err := buildAutoCandidateEvidenceSnapshot(t.Context(), "newapi-auto", now+1)

	require.NoError(t, err)
	assert.True(t, snapshot.Ready)
	assert.Empty(t, snapshot.Blockers)
	assert.Equal(t, int64(262_144), snapshot.AdvertisedContextTokens)
	assert.Equal(t, int64(131_072), snapshot.AdvertisedMaxOutputTokens)
	assert.Equal(t, 1, snapshot.MinimumReadyCandidates)
	require.Len(t, snapshot.ProfileEvidence.Candidates, 1)
	require.Len(t, snapshot.CapacityEvidence.Candidates, 1)
	assert.Equal(t, "candidate-a", snapshot.ProfileEvidence.Candidates[0].Candidate)
	assert.Equal(t, profile.IdentityHash, snapshot.ProfileEvidence.Candidates[0].IdentityHash)
	assert.Equal(t, int64(131_072), snapshot.ProfileEvidence.Candidates[0].DeclaredMaxOutputTokens)
	assert.Equal(t, model.AutoCandidateContextVerificationClaimedWindow, snapshot.CapacityEvidence.Candidates[0].VerificationLevel)
}

func TestBuildAutoCandidateEvidenceSnapshotRejectsInsufficientOutputCapacity(t *testing.T) {
	profile, capacity := setupAutoCandidateEvidenceSnapshot(t, "output_capacity", 262_144, 8_192)
	now := int64(1_000)
	publishAutoCandidateEvidenceSnapshot(t, profile, capacity, now, model.AutoCandidateContextVerificationClaimedWindow, 262_144)

	snapshot, err := buildAutoCandidateEvidenceSnapshot(t.Context(), "newapi-auto", now+1)

	require.NoError(t, err)
	assert.False(t, snapshot.Ready)
	require.Len(t, snapshot.Blockers, 1)
	assert.Equal(t, "output_capacity", snapshot.Blockers[0].Evidence)
	assert.Equal(t, "advertised_output_not_supported", snapshot.Blockers[0].Reason)
}

func TestBuildAutoCandidateEvidenceSnapshotRejectsLowerBoundAtAdvertisedWindow(t *testing.T) {
	profile, capacity := setupAutoCandidateEvidenceSnapshot(t, "lower_bound", 1_000_000, 131_072)
	now := int64(1_000)
	publishAutoCandidateEvidenceSnapshot(t, profile, capacity, now, model.AutoCandidateContextVerificationLowerBound, 262_144)

	snapshot, err := buildAutoCandidateEvidenceSnapshot(t.Context(), "newapi-auto", now+1)

	require.NoError(t, err)
	assert.False(t, snapshot.Ready)
	require.Len(t, snapshot.Blockers, 1)
	assert.Equal(t, "candidate-a", snapshot.Blockers[0].Candidate)
	assert.Equal(t, "capacity", snapshot.Blockers[0].Evidence)
	assert.Equal(t, "claimed_window_not_verified", snapshot.Blockers[0].Reason)
	assert.Empty(t, snapshot.CapacityEvidence.Candidates)
}

func setupAutoCandidateEvidenceSnapshot(
	t *testing.T,
	name string,
	physicalContextTokens int64,
	maxOutputTokens int64,
) (service.AutoCandidateProfileSpec, service.AutoCandidateContextCapacitySpec) {
	t.Helper()
	originalDB := model.DB
	originalCache := common.MemoryCacheEnabled
	db, err := gorm.Open(sqlite.Open(fmt.Sprintf("file:auto_candidate_evidence_%s?mode=memory&cache=shared", name)), &gorm.Config{})
	require.NoError(t, err)
	model.DB = db
	common.MemoryCacheEnabled = false
	t.Cleanup(func() {
		model.DB = originalDB
		common.MemoryCacheEnabled = originalCache
		sqlDB, dbErr := db.DB()
		if dbErr == nil {
			require.NoError(t, sqlDB.Close())
		}
	})
	require.NoError(t, db.AutoMigrate(
		&model.Model{}, &model.Channel{}, &model.AutoCandidateCertification{}, &model.AutoCandidateContextCapacity{},
	))
	require.NoError(t, db.Create(&model.Model{
		ModelName: "physical-model", NameRule: model.NameRuleExact, Status: 1,
		Capabilities: model.JSONValue(fmt.Sprintf(
			`{"context_window_tokens":%d,"max_output_tokens":%d,"protocols":["openai-chat"],"reasoning":false,"streaming":true}`,
			physicalContextTokens, maxOutputTokens,
		)),
	}).Error)
	physical := model.Channel{
		Id: 10, Type: constant.ChannelTypeOpenAI, Models: "physical-model", Status: common.ChannelStatusEnabled,
	}
	require.NoError(t, db.Create(&physical).Error)
	candidate := dto.AutoChannelCandidate{
		ID: "candidate-a", ChannelID: physical.Id, Model: "physical-model",
		TargetProtocol: dto.AutoTargetOpenAIChat, ZeroDataRetention: true,
	}
	autoChannel := model.Channel{
		Id: 100, Type: constant.ChannelTypeAuto, Models: "newapi-auto", Status: common.ChannelStatusEnabled,
	}
	autoChannel.SetOtherSettings(dto.ChannelOtherSettings{Auto: &dto.AutoChannelConfig{
		DefaultCandidate: candidate.ID,
		Contract: &dto.AutoVirtualModelContract{
			ContextWindowTokens: 262_144, MaxOutputTokens: 131_072,
			ThinkingModes:       []string{dto.AutoThinkingModeDisabled},
			DefaultThinkingMode: dto.AutoThinkingModeDisabled,
		},
		Candidates: []dto.AutoChannelCandidate{candidate},
	}})
	require.NoError(t, db.Create(&autoChannel).Error)
	capabilities, err := model.ResolveModelCapabilities(candidate.Model)
	require.NoError(t, err)
	profile, err := service.ResolveAutoCandidateProfileSpec(
		&physical, candidate, routeplan.Requirements{ThinkingMode: routeplan.ThinkingDisabled},
		capabilities, service.AutoCandidateProfileProbeSuiteRevision,
	)
	require.NoError(t, err)
	capacity, err := service.ResolveAutoCandidateContextCapacitySpec(
		profile, physicalContextTokens, service.AutoCandidateContextCapacityProbeRevision,
	)
	require.NoError(t, err)
	return profile, capacity
}

func publishAutoCandidateEvidenceSnapshot(
	t *testing.T,
	profile service.AutoCandidateProfileSpec,
	capacity service.AutoCandidateContextCapacitySpec,
	checkedAt int64,
	verificationLevel string,
	verifiedTokens int64,
) {
	t.Helper()
	require.NoError(t, model.CreateAutoCandidateCertification(t.Context(), &model.AutoCandidateCertification{
		ProbeId: "snapshot-profile", IdentityHash: profile.IdentityHash, RevisionHash: profile.RevisionHash,
		ProfileId: profile.ProfileID, ProfileRevision: profile.ProfileRevision,
		ChannelId: profile.ChannelID, PhysicalModel: profile.PhysicalModel,
		TargetProtocol: profile.TargetProtocol, TargetDialect: profile.TargetDialect,
		ThinkingMode: profile.ThinkingMode, ResolvedEffort: profile.ResolvedEffort,
		ProbeSuiteRevision: profile.ProbeSuiteRevision, CapabilityRevision: profile.CapabilityRevision,
		ExecutionRevision: profile.ExecutionRevision, Status: model.AutoCandidateCertificationEligible,
		EvidenceHash: strings.Repeat("a", 64), CheckedAt: checkedAt, ExpiresAt: checkedAt + 3_600,
	}))
	require.NoError(t, model.CreateAutoCandidateContextCapacity(t.Context(), &model.AutoCandidateContextCapacity{
		ProbeId: "snapshot-capacity", IdentityHash: capacity.IdentityHash, RevisionHash: capacity.RevisionHash,
		ChannelId: capacity.ChannelID, PhysicalModel: capacity.PhysicalModel,
		TargetProtocol: capacity.TargetProtocol, TargetDialect: capacity.TargetDialect,
		CapabilityRevision: capacity.CapabilityRevision, ExecutionRevision: capacity.ExecutionRevision,
		CapacityProbeRevision: capacity.CapacityProbeRevision,
		ClaimedContextTokens:  capacity.ClaimedContextTokens,
		ProbeTargetTokens:     min(verifiedTokens, capacity.ClaimedContextTokens),
		VerifiedContextTokens: verifiedTokens, VerificationLevel: verificationLevel,
		EvidenceHash: strings.Repeat("b", 64), CheckedAt: checkedAt, ExpiresAt: checkedAt + 3_600,
	}))
}
