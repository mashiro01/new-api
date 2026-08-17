package service

import (
	"math"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/service/routeplan"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestAutoCandidateContextCapacityProbeTargets(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name     string
		claimed  int64
		required int64
		want     []int64
	}{
		{name: "below first rung", claimed: 3_000, required: 3_000, want: []int64{3_000}},
		{name: "exact contract after first rung", claimed: 100_000, required: 6_000, want: []int64{4_096, 6_000}},
		{name: "32k contract", claimed: 100_000, required: 32_768, want: []int64{4_096, 8_192, 16_384, 32_768}},
		{name: "256k contract", claimed: 1_000_000, required: 262_144, want: []int64{4_096, 8_192, 16_384, 32_768, 65_536, 131_072, 262_144}},
		{name: "non power of two contract", claimed: 1_000_000, required: 100_000, want: []int64{4_096, 8_192, 16_384, 32_768, 65_536, 100_000}},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			got, err := AutoCandidateContextCapacityProbeTargets(test.claimed, test.required)
			require.NoError(t, err)
			assert.Equal(t, test.want, got)
		})
	}
	_, err := AutoCandidateContextCapacityProbeTargets(0, 1)
	assert.Error(t, err)
	_, err = AutoCandidateContextCapacityProbeTargets(100, 101)
	assert.Error(t, err)
}

func TestAutoCandidateContextCapacityIsSharedAcrossEffortProfiles(t *testing.T) {
	base := contextCapacityProfileFixture()
	low := base
	low.ProfileID = 12
	low.IdentityHash = strings.Repeat("1", 64)
	low.ThinkingMode = routeplan.ThinkingEnabled
	low.ResolvedEffort = routeplan.EffortLow
	high := base
	high.ProfileID = 13
	high.IdentityHash = strings.Repeat("2", 64)
	high.ThinkingMode = routeplan.ThinkingEnabled
	high.ResolvedEffort = routeplan.EffortHigh

	lowCapacity, err := ResolveAutoCandidateContextCapacitySpec(low, 100_000, "capacity-v1")
	require.NoError(t, err)
	highCapacity, err := ResolveAutoCandidateContextCapacitySpec(high, 100_000, "capacity-v1")
	require.NoError(t, err)

	assert.Equal(t, lowCapacity, highCapacity)
}

func TestPublishAutoCandidateContextCapacityRequiresProviderUsage(t *testing.T) {
	setupAutoCandidateContextCapacityDB(t)
	spec, err := ResolveAutoCandidateContextCapacitySpec(contextCapacityProfileFixture(), 100_000, "capacity-v1")
	require.NoError(t, err)

	evidence, err := PublishAutoCandidateContextCapacity(
		t.Context(), "capacity-probe", spec, spec,
		AutoCandidateContextCapacityObservation{}, 100, 200,
	)
	assert.Error(t, err)
	assert.Nil(t, evidence)

	evidence, err = PublishAutoCandidateContextCapacity(
		t.Context(), "capacity-probe", spec, spec,
		AutoCandidateContextCapacityObservation{
			UsageSource:       dto.BillingUsageSourceOAIResponses,
			ProbeTargetTokens: 4_096, RequestedOutputTokens: 16,
			InputTokens: 4_080, OutputTokens: 12, TotalTokens: 4_092,
		}, 100, 200,
	)
	require.NoError(t, err)
	assert.Equal(t, int64(4_096), evidence.VerifiedContextTokens)
	assert.Equal(t, model.AutoCandidateContextVerificationLowerBound, evidence.VerificationLevel)
}

func TestPublishAutoCandidateContextCapacityDerivesVerificationLevel(t *testing.T) {
	tests := []struct {
		name        string
		claimed     int64
		observation AutoCandidateContextCapacityObservation
		wantTokens  int64
		wantLevel   string
	}{
		{
			name: "bounded probe remains lower bound", claimed: 100_000,
			observation: AutoCandidateContextCapacityObservation{
				UsageSource:       dto.BillingUsageSourceOAIResponses,
				ProbeTargetTokens: 4_096, RequestedOutputTokens: 16,
				InputTokens: 4_080, OutputTokens: 1, TotalTokens: 4_081,
			},
			wantTokens: 4_096, wantLevel: model.AutoCandidateContextVerificationLowerBound,
		},
		{
			name: "accepted output budget covers claimed window", claimed: 6_000,
			observation: AutoCandidateContextCapacityObservation{
				UsageSource:       dto.BillingUsageSourceOAIChat,
				ProbeTargetTokens: 6_000, RequestedOutputTokens: 16,
				InputTokens: 5_984, OutputTokens: 1, TotalTokens: 5_985,
			},
			wantTokens: 6_000, wantLevel: model.AutoCandidateContextVerificationClaimedWindow,
		},
		{
			name: "provider total is an independent lower bound", claimed: 6_000,
			observation: AutoCandidateContextCapacityObservation{
				UsageSource:       dto.BillingUsageSourceOAIResponses,
				ProbeTargetTokens: 6_000, RequestedOutputTokens: 1,
				InputTokens: 5_900, OutputTokens: 100, TotalTokens: 6_010,
			},
			wantTokens: 6_010, wantLevel: model.AutoCandidateContextVerificationClaimedWindow,
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			setupAutoCandidateContextCapacityDB(t)
			spec, err := ResolveAutoCandidateContextCapacitySpec(
				contextCapacityProfileFixture(), test.claimed, "capacity-v2",
			)
			require.NoError(t, err)
			evidence, err := PublishAutoCandidateContextCapacity(
				t.Context(), "capacity-"+test.name, spec, spec, test.observation, 100, 200,
			)
			require.NoError(t, err)
			assert.Equal(t, test.wantTokens, evidence.VerifiedContextTokens)
			assert.Equal(t, test.wantLevel, evidence.VerificationLevel)
			assert.Equal(t, test.claimed, evidence.ClaimedContextTokens)
			assert.Equal(t, test.observation.ProbeTargetTokens, evidence.ProbeTargetTokens)
		})
	}
}

func TestAutoCandidateContextCapacityObservationRejectsUnsafeEvidence(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name        string
		observation AutoCandidateContextCapacityObservation
		wantError   string
	}{
		{
			name: "local estimate",
			observation: AutoCandidateContextCapacityObservation{
				UsageSource: dto.BillingUsageSourceOAIChat, Estimated: true,
				ProbeTargetTokens: 4_096, RequestedOutputTokens: 16, InputTokens: 4_080,
			},
			wantError: "requires valid provider usage",
		},
		{
			name: "non advancing usage",
			observation: AutoCandidateContextCapacityObservation{
				UsageSource:       dto.BillingUsageSourceOAIChat,
				ProbeTargetTokens: 4_096, RequestedOutputTokens: 16, InputTokens: 3_000,
			},
			wantError: "did not reach",
		},
		{
			name: "overflow",
			observation: AutoCandidateContextCapacityObservation{
				UsageSource:       dto.BillingUsageSourceOAIChat,
				ProbeTargetTokens: 4_096, RequestedOutputTokens: 16, InputTokens: math.MaxInt64 - 8,
			},
			wantError: "overflow",
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			_, err := test.observation.VerifiedContextTokens()
			require.ErrorContains(t, err, test.wantError)
		})
	}
}

func TestPublishAutoCandidateContextCapacityRecordsCalibratedProviderLowerBound(t *testing.T) {
	setupAutoCandidateContextCapacityDB(t)
	spec, err := ResolveAutoCandidateContextCapacitySpec(contextCapacityProfileFixture(), 100_000, "capacity-v1")
	require.NoError(t, err)

	evidence, err := PublishAutoCandidateContextCapacity(
		t.Context(), "calibrated", spec, spec,
		AutoCandidateContextCapacityObservation{
			UsageSource: dto.BillingUsageSourceOAIChat, ProbeTargetTokens: 32_768,
			RequestedOutputTokens: 16, InputTokens: 32_314, OutputTokens: 16, TotalTokens: 32_330,
		}, 100, 200,
	)

	require.NoError(t, err)
	assert.Equal(t, int64(32_330), evidence.ProbeTargetTokens)
	assert.Equal(t, int64(32_330), evidence.VerifiedContextTokens)
}

func TestResolveAutoCandidateContextCapacityRejectsStaleAndChangedRevisions(t *testing.T) {
	setupAutoCandidateContextCapacityDB(t)
	profile := contextCapacityProfileFixture()
	spec, err := ResolveAutoCandidateContextCapacitySpec(profile, 100_000, "capacity-v1")
	require.NoError(t, err)
	_, err = PublishAutoCandidateContextCapacity(
		t.Context(), "capacity-probe", spec, spec,
		AutoCandidateContextCapacityObservation{
			UsageSource:       dto.BillingUsageSourceOAIResponses,
			ProbeTargetTokens: 4_096, RequestedOutputTokens: 16,
			InputTokens: 4_080, OutputTokens: 12,
		}, 100, 200,
	)
	require.NoError(t, err)

	resolved, err := ResolveAutoCandidateContextCapacities(t.Context(), []AutoCandidateContextCapacitySpec{spec}, 150)
	require.NoError(t, err)
	require.Len(t, resolved, 1)
	assert.Empty(t, resolved[0].Reason)
	assert.Equal(t, int64(4_096), resolved[0].Evidence.VerifiedContextTokens)

	resolved, err = ResolveAutoCandidateContextCapacities(t.Context(), []AutoCandidateContextCapacitySpec{spec}, 200)
	require.NoError(t, err)
	assert.Equal(t, routeplan.ReasonContextEvidenceStale, resolved[0].Reason)

	changed := profile
	changed.ExecutionRevision = strings.Repeat("9", 64)
	changedSpec, err := ResolveAutoCandidateContextCapacitySpec(changed, 100_000, "capacity-v1")
	require.NoError(t, err)
	resolved, err = ResolveAutoCandidateContextCapacities(t.Context(), []AutoCandidateContextCapacitySpec{changedSpec}, 150)
	require.NoError(t, err)
	assert.Equal(t, routeplan.ReasonContextEvidenceMismatch, resolved[0].Reason)

	changed = profile
	changed.CapabilityRevision = strings.Repeat("8", 64)
	changedSpec, err = ResolveAutoCandidateContextCapacitySpec(changed, 100_000, "capacity-v1")
	require.NoError(t, err)
	resolved, err = ResolveAutoCandidateContextCapacities(t.Context(), []AutoCandidateContextCapacitySpec{changedSpec}, 150)
	require.NoError(t, err)
	assert.Equal(t, routeplan.ReasonContextEvidenceMismatch, resolved[0].Reason)
}

func setupAutoCandidateContextCapacityDB(t *testing.T) *gorm.DB {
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
	require.NoError(t, db.AutoMigrate(&model.AutoCandidateContextCapacity{}))
	return db
}

func contextCapacityProfileFixture() AutoCandidateProfileSpec {
	return AutoCandidateProfileSpec{
		ProfileID: 11, ProfileRevision: 7,
		IdentityHash: strings.Repeat("a", 64), RevisionHash: strings.Repeat("b", 64),
		CapabilityRevision: strings.Repeat("c", 64), ExecutionRevision: strings.Repeat("d", 64),
		ProbeSuiteRevision: "probe-v1", ChannelID: 10, PhysicalModel: "model-a",
		TargetProtocol: model.ModelProtocolOpenAIResponses, TargetDialect: "openai",
		ThinkingMode: routeplan.ThinkingDisabled,
	}
}
