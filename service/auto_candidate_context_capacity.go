package service

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"math"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/service/routeplan"
)

const (
	autoCandidateContextCapacitySchemaVersion = "auto-candidate-context-capacity-v2"
	AutoCandidateContextCapacityProbeRevision = "auto-candidate-context-capacity-v7-contract-ladder-native-calibration"
	AutoCandidateProviderProbeRevision        = "auto-candidate-provider-probe-v5-required-tool-choice"
	AutoCandidateGatewayTransportRevision     = "gateway-transport-conformance-v1"
	AutoCandidateProfileProbeSuiteRevision    = AutoCandidateProviderProbeRevision + "+" + AutoCandidateGatewayTransportRevision + "+" + AutoCandidateContextCapacityProbeRevision
)

const autoCandidateContextCapacityFirstProbeTarget int64 = 4_096

const autoCandidateContextCapacityCalibrationTolerance int64 = 512

type AutoCandidateContextCapacitySpec struct {
	IdentityHash          string
	RevisionHash          string
	ChannelID             int
	PhysicalModel         string
	TargetProtocol        string
	TargetDialect         string
	CapabilityRevision    string
	ExecutionRevision     string
	CapacityProbeRevision string
	ClaimedContextTokens  int64
}

type AutoCandidateContextCapacityObservation struct {
	UsageSource           string `json:"usage_source"`
	Estimated             bool   `json:"estimated"`
	ProbeTargetTokens     int64  `json:"probe_target_tokens"`
	RequestedOutputTokens int64  `json:"requested_output_tokens"`
	InputTokens           int64  `json:"input_tokens"`
	OutputTokens          int64  `json:"output_tokens"`
	TotalTokens           int64  `json:"total_tokens"`
}

type AutoCandidateContextCapacityResolution struct {
	Evidence *model.AutoCandidateContextCapacity
	Reason   routeplan.ReasonCode
}

func ResolveAutoCandidateContextCapacitySpec(
	profile AutoCandidateProfileSpec,
	claimedContextTokens int64,
	capacityProbeRevision string,
) (AutoCandidateContextCapacitySpec, error) {
	if profile.ChannelID <= 0 || profile.PhysicalModel == "" || profile.TargetProtocol == "" ||
		profile.CapabilityRevision == "" || profile.ExecutionRevision == "" || capacityProbeRevision == "" ||
		claimedContextTokens <= 0 {
		return AutoCandidateContextCapacitySpec{}, errors.New("auto candidate context capacity identity is incomplete")
	}
	identityJSON, err := common.Marshal(struct {
		Schema         string `json:"schema"`
		ChannelID      int    `json:"channel_id"`
		PhysicalModel  string `json:"physical_model"`
		TargetProtocol string `json:"target_protocol"`
		TargetDialect  string `json:"target_dialect"`
	}{
		Schema: autoCandidateContextCapacitySchemaVersion, ChannelID: profile.ChannelID,
		PhysicalModel: profile.PhysicalModel, TargetProtocol: profile.TargetProtocol, TargetDialect: profile.TargetDialect,
	})
	if err != nil {
		return AutoCandidateContextCapacitySpec{}, fmt.Errorf("encode auto candidate context capacity identity: %w", err)
	}
	identityDigest := sha256.Sum256(identityJSON)
	revisionJSON, err := common.Marshal(struct {
		Schema                string `json:"schema"`
		IdentityHash          string `json:"identity_hash"`
		CapabilityRevision    string `json:"capability_revision"`
		ExecutionRevision     string `json:"execution_revision"`
		CapacityProbeRevision string `json:"capacity_probe_revision"`
		ClaimedContextTokens  int64  `json:"claimed_context_tokens"`
	}{
		Schema: autoCandidateContextCapacitySchemaVersion, IdentityHash: hex.EncodeToString(identityDigest[:]),
		CapabilityRevision: profile.CapabilityRevision, ExecutionRevision: profile.ExecutionRevision,
		CapacityProbeRevision: capacityProbeRevision, ClaimedContextTokens: claimedContextTokens,
	})
	if err != nil {
		return AutoCandidateContextCapacitySpec{}, fmt.Errorf("encode auto candidate context capacity revision: %w", err)
	}
	revisionDigest := sha256.Sum256(revisionJSON)
	return AutoCandidateContextCapacitySpec{
		IdentityHash: hex.EncodeToString(identityDigest[:]), RevisionHash: hex.EncodeToString(revisionDigest[:]),
		ChannelID: profile.ChannelID, PhysicalModel: profile.PhysicalModel,
		TargetProtocol: profile.TargetProtocol, TargetDialect: profile.TargetDialect,
		CapabilityRevision: profile.CapabilityRevision, ExecutionRevision: profile.ExecutionRevision,
		CapacityProbeRevision: capacityProbeRevision, ClaimedContextTokens: claimedContextTokens,
	}, nil
}

func AutoCandidateContextCapacityProbeTargets(claimedContextTokens, requiredContextTokens int64) ([]int64, error) {
	if claimedContextTokens <= 0 || requiredContextTokens <= 0 || requiredContextTokens > claimedContextTokens {
		return nil, errors.New("auto candidate context probe bounds are invalid")
	}
	if requiredContextTokens < autoCandidateContextCapacityFirstProbeTarget {
		return []int64{requiredContextTokens}, nil
	}

	targets := make([]int64, 0, 8)
	for target := autoCandidateContextCapacityFirstProbeTarget; target <= requiredContextTokens; target *= 2 {
		targets = append(targets, target)
		if target > math.MaxInt64/2 {
			break
		}
	}
	if targets[len(targets)-1] != requiredContextTokens {
		targets = append(targets, requiredContextTokens)
	}
	return targets, nil
}

func (observation AutoCandidateContextCapacityObservation) VerifiedContextTokens() (int64, error) {
	if !validAutoCandidateCapacityUsageSource(observation.UsageSource) || observation.Estimated ||
		observation.ProbeTargetTokens <= 0 || observation.RequestedOutputTokens <= 0 ||
		observation.InputTokens <= 0 || observation.OutputTokens < 0 || observation.TotalTokens < 0 {
		return 0, errors.New("auto candidate context capacity requires valid provider usage")
	}
	if observation.InputTokens > math.MaxInt64-observation.RequestedOutputTokens {
		return 0, errors.New("auto candidate context capacity usage overflow")
	}
	verified := observation.InputTokens + observation.RequestedOutputTokens
	if observation.TotalTokens > verified {
		verified = observation.TotalTokens
	}
	if verified < observation.ProbeTargetTokens && observation.ProbeTargetTokens-verified > autoCandidateContextCapacityCalibrationTolerance {
		return 0, errors.New("auto candidate context capacity usage did not reach the probe target")
	}
	return verified, nil
}

func PublishAutoCandidateContextCapacity(
	ctx context.Context,
	probeID string,
	started AutoCandidateContextCapacitySpec,
	current AutoCandidateContextCapacitySpec,
	observation AutoCandidateContextCapacityObservation,
	checkedAt int64,
	expiresAt int64,
) (*model.AutoCandidateContextCapacity, error) {
	if ctx == nil {
		return nil, errors.New("auto candidate context capacity publication context is nil")
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if started != current {
		return nil, ErrAutoCandidateCertificationSpecChanged
	}
	if observation.ProbeTargetTokens > started.ClaimedContextTokens {
		return nil, errors.New("auto candidate context capacity probe target exceeds the claimed window")
	}
	verified, err := observation.VerifiedContextTokens()
	if err != nil {
		return nil, err
	}
	evidenceJSON, err := common.Marshal(struct {
		Version      string                                  `json:"version"`
		ProbeID      string                                  `json:"probe_id"`
		IdentityHash string                                  `json:"identity_hash"`
		RevisionHash string                                  `json:"revision_hash"`
		Observation  AutoCandidateContextCapacityObservation `json:"observation"`
	}{
		Version: autoCandidateContextCapacitySchemaVersion, ProbeID: probeID,
		IdentityHash: started.IdentityHash, RevisionHash: started.RevisionHash, Observation: observation,
	})
	if err != nil {
		return nil, fmt.Errorf("encode auto candidate context capacity evidence: %w", err)
	}
	digest := sha256.Sum256(evidenceJSON)
	publishedTarget := min(observation.ProbeTargetTokens, verified)
	evidence := &model.AutoCandidateContextCapacity{
		ProbeId: probeID, IdentityHash: started.IdentityHash, RevisionHash: started.RevisionHash,
		ChannelId: started.ChannelID, PhysicalModel: started.PhysicalModel,
		TargetProtocol: started.TargetProtocol, TargetDialect: started.TargetDialect,
		CapabilityRevision: started.CapabilityRevision, ExecutionRevision: started.ExecutionRevision,
		CapacityProbeRevision: started.CapacityProbeRevision,
		ClaimedContextTokens:  started.ClaimedContextTokens, ProbeTargetTokens: publishedTarget,
		VerifiedContextTokens: verified, VerificationLevel: model.AutoCandidateContextVerificationLowerBound,
		EvidenceHash: hex.EncodeToString(digest[:]), CheckedAt: checkedAt, ExpiresAt: expiresAt,
	}
	if verified >= started.ClaimedContextTokens {
		evidence.VerificationLevel = model.AutoCandidateContextVerificationClaimedWindow
	}
	if err := model.CreateAutoCandidateContextCapacity(ctx, evidence); err != nil {
		return nil, err
	}
	return evidence, nil
}

func validAutoCandidateCapacityUsageSource(source string) bool {
	switch source {
	case dto.BillingUsageSourceClaudeMessages, dto.BillingUsageSourceGeminiChat,
		dto.BillingUsageSourceOAIChat, dto.BillingUsageSourceOAIResponses:
		return true
	default:
		return false
	}
}

func ResolveAutoCandidateContextCapacities(
	ctx context.Context,
	specs []AutoCandidateContextCapacitySpec,
	now int64,
) ([]AutoCandidateContextCapacityResolution, error) {
	if len(specs) == 0 || len(specs) > 64 {
		return nil, errors.New("auto candidate context capacity specs must contain between 1 and 64 entries")
	}
	targets := make([]model.AutoCandidateContextCapacityTarget, len(specs))
	for index, spec := range specs {
		targets[index] = model.AutoCandidateContextCapacityTarget{IdentityHash: spec.IdentityHash, RevisionHash: spec.RevisionHash}
	}
	rows, err := model.GetLatestAutoCandidateContextCapacities(ctx, targets)
	if err != nil {
		return nil, err
	}
	missingIdentities := make([]string, 0, len(specs))
	for _, spec := range specs {
		target := model.AutoCandidateContextCapacityTarget{IdentityHash: spec.IdentityHash, RevisionHash: spec.RevisionHash}
		if _, exists := rows[target]; !exists {
			missingIdentities = append(missingIdentities, spec.IdentityHash)
		}
	}
	previous := map[string]model.AutoCandidateContextCapacity{}
	if len(missingIdentities) > 0 {
		previous, err = model.GetLatestAutoCandidateContextCapacitiesByIdentity(ctx, missingIdentities)
		if err != nil {
			return nil, err
		}
	}
	resolved := make([]AutoCandidateContextCapacityResolution, len(specs))
	for index, spec := range specs {
		target := model.AutoCandidateContextCapacityTarget{IdentityHash: spec.IdentityHash, RevisionHash: spec.RevisionHash}
		evidence, exists := rows[target]
		if !exists {
			if old, oldExists := previous[spec.IdentityHash]; oldExists {
				oldCopy := old
				resolved[index] = AutoCandidateContextCapacityResolution{Evidence: &oldCopy, Reason: routeplan.ReasonContextEvidenceMismatch}
			} else {
				resolved[index].Reason = routeplan.ReasonContextEvidenceMissing
			}
			continue
		}
		evidenceCopy := evidence
		resolved[index].Evidence = &evidenceCopy
		if evidence.CheckedAt <= 0 || evidence.CheckedAt > now || !validAutoCandidateEvidenceDigest(evidence.EvidenceHash) ||
			evidence.ChannelId != spec.ChannelID || evidence.PhysicalModel != spec.PhysicalModel ||
			evidence.TargetProtocol != spec.TargetProtocol || evidence.TargetDialect != spec.TargetDialect ||
			evidence.CapabilityRevision != spec.CapabilityRevision || evidence.ExecutionRevision != spec.ExecutionRevision ||
			evidence.CapacityProbeRevision != spec.CapacityProbeRevision ||
			evidence.ClaimedContextTokens != spec.ClaimedContextTokens ||
			evidence.ProbeTargetTokens <= 0 || evidence.ProbeTargetTokens > spec.ClaimedContextTokens ||
			evidence.VerifiedContextTokens < evidence.ProbeTargetTokens ||
			!validAutoCandidateContextVerification(evidence, spec.ClaimedContextTokens) {
			resolved[index].Reason = routeplan.ReasonContextEvidenceMismatch
		} else if evidence.ExpiresAt <= now {
			resolved[index].Reason = routeplan.ReasonContextEvidenceStale
		}
	}
	return resolved, nil
}

func validAutoCandidateContextVerification(evidence model.AutoCandidateContextCapacity, claimedContextTokens int64) bool {
	switch evidence.VerificationLevel {
	case model.AutoCandidateContextVerificationLowerBound:
		return evidence.VerifiedContextTokens < claimedContextTokens
	case model.AutoCandidateContextVerificationClaimedWindow:
		return evidence.VerifiedContextTokens >= claimedContextTokens
	default:
		return false
	}
}

func validAutoCandidateEvidenceDigest(value string) bool {
	if len(value) != sha256.Size*2 {
		return false
	}
	decoded, err := hex.DecodeString(value)
	return err == nil && len(decoded) == sha256.Size
}
