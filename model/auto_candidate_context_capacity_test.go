package model

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestAutoCandidateContextCapacityValidatesVerificationLevel(t *testing.T) {
	db := setupAutoCandidateCertificationDB(t)
	require.NoError(t, db.AutoMigrate(&AutoCandidateContextCapacity{}))

	lowerBound := autoCandidateContextCapacityFixture("lower")
	require.NoError(t, CreateAutoCandidateContextCapacity(t.Context(), &lowerBound))
	claimedWindow := autoCandidateContextCapacityFixture("claimed")
	claimedWindow.ProbeTargetTokens = claimedWindow.ClaimedContextTokens
	claimedWindow.VerifiedContextTokens = claimedWindow.ClaimedContextTokens
	claimedWindow.VerificationLevel = AutoCandidateContextVerificationClaimedWindow
	require.NoError(t, CreateAutoCandidateContextCapacity(t.Context(), &claimedWindow))

	tests := []struct {
		name   string
		mutate func(*AutoCandidateContextCapacity)
	}{
		{name: "target exceeds claim", mutate: func(item *AutoCandidateContextCapacity) { item.ProbeTargetTokens = item.ClaimedContextTokens + 1 }},
		{name: "verified below target", mutate: func(item *AutoCandidateContextCapacity) { item.VerifiedContextTokens = item.ProbeTargetTokens - 1 }},
		{name: "lower bound covers claim", mutate: func(item *AutoCandidateContextCapacity) { item.VerifiedContextTokens = item.ClaimedContextTokens }},
		{name: "claimed window below claim", mutate: func(item *AutoCandidateContextCapacity) {
			item.VerificationLevel = AutoCandidateContextVerificationClaimedWindow
		}},
		{name: "unknown level", mutate: func(item *AutoCandidateContextCapacity) { item.VerificationLevel = "unknown" }},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			item := autoCandidateContextCapacityFixture("invalid-" + test.name)
			test.mutate(&item)
			assert.Error(t, CreateAutoCandidateContextCapacity(t.Context(), &item))
		})
	}
}

func autoCandidateContextCapacityFixture(probeID string) AutoCandidateContextCapacity {
	return AutoCandidateContextCapacity{
		ProbeId: probeID, IdentityHash: strings.Repeat("a", 64), RevisionHash: strings.Repeat("b", 64),
		ChannelId: 10, PhysicalModel: "model-a", TargetProtocol: "openai-responses",
		CapabilityRevision: strings.Repeat("c", 64), ExecutionRevision: strings.Repeat("d", 64),
		CapacityProbeRevision: "capacity-v2", ClaimedContextTokens: 100_000,
		ProbeTargetTokens: 4_096, VerifiedContextTokens: 4_096,
		VerificationLevel: AutoCandidateContextVerificationLowerBound,
		EvidenceHash:      strings.Repeat("e", 64), CheckedAt: 100, ExpiresAt: 200,
	}
}
