package service

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
)

const autoCandidateCertificationEvidenceVersion = "auto-candidate-certification-evidence-v1"

var ErrAutoCandidateCertificationSpecChanged = errors.New("auto candidate certification spec changed")

type AutoCandidateCertificationProbeOutcome struct {
	Name           string `json:"name"`
	Passed         bool   `json:"passed"`
	ErrorCode      string `json:"error_code,omitempty"`
	EvidenceDigest string `json:"evidence_digest"`
}

type AutoCandidateCertificationPublication struct {
	ProbeID            string
	StartedSpec        AutoCandidateProfileSpec
	CurrentSpec        AutoCandidateProfileSpec
	RequiredProbeNames []string
	Outcomes           []AutoCandidateCertificationProbeOutcome
	CheckedAt          int64
	ExpiresAt          int64
}

func PublishAutoCandidateCertification(
	ctx context.Context,
	publication AutoCandidateCertificationPublication,
) (*model.AutoCandidateCertification, error) {
	if ctx == nil {
		return nil, errors.New("auto candidate certification publication context is nil")
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if publication.StartedSpec != publication.CurrentSpec {
		return nil, ErrAutoCandidateCertificationSpecChanged
	}

	probeID := strings.TrimSpace(publication.ProbeID)
	if probeID == "" || len(probeID) > 64 {
		return nil, errors.New("auto candidate certification probe ID is invalid")
	}
	if len(publication.RequiredProbeNames) == 0 {
		return nil, errors.New("auto candidate certification required probe set is empty")
	}

	required := make(map[string]struct{}, len(publication.RequiredProbeNames))
	for _, name := range publication.RequiredProbeNames {
		if name == "" || len(name) > 64 || name != strings.TrimSpace(name) {
			return nil, errors.New("auto candidate certification required probe name is invalid")
		}
		if _, exists := required[name]; exists {
			return nil, fmt.Errorf("auto candidate certification required probe %q is duplicated", name)
		}
		required[name] = struct{}{}
	}

	outcomes := append([]AutoCandidateCertificationProbeOutcome(nil), publication.Outcomes...)
	seen := make(map[string]struct{}, len(outcomes))
	for index := range outcomes {
		outcome := &outcomes[index]
		if outcome.Name == "" || len(outcome.Name) > 64 || outcome.Name != strings.TrimSpace(outcome.Name) {
			return nil, errors.New("auto candidate certification outcome name is invalid")
		}
		if _, exists := seen[outcome.Name]; exists {
			return nil, fmt.Errorf("auto candidate certification outcome %q is duplicated", outcome.Name)
		}
		seen[outcome.Name] = struct{}{}
		if _, exists := required[outcome.Name]; !exists {
			return nil, fmt.Errorf("auto candidate certification outcome %q is not required", outcome.Name)
		}
		if len(outcome.ErrorCode) > 64 || outcome.ErrorCode != strings.TrimSpace(outcome.ErrorCode) ||
			(outcome.Passed && outcome.ErrorCode != "") || (!outcome.Passed && outcome.ErrorCode == "") {
			return nil, fmt.Errorf("auto candidate certification outcome %q has invalid error code", outcome.Name)
		}
		decoded, err := hex.DecodeString(outcome.EvidenceDigest)
		if err != nil || len(decoded) != sha256.Size {
			return nil, fmt.Errorf("auto candidate certification outcome %q has invalid evidence digest", outcome.Name)
		}
		outcome.EvidenceDigest = hex.EncodeToString(decoded)
	}
	for name := range required {
		if _, exists := seen[name]; !exists {
			return nil, fmt.Errorf("auto candidate certification required probe %q is missing", name)
		}
	}

	slices.SortFunc(outcomes, func(left, right AutoCandidateCertificationProbeOutcome) int {
		return strings.Compare(left.Name, right.Name)
	})
	evidenceJSON, err := common.Marshal(struct {
		Version      string                                   `json:"version"`
		ProbeID      string                                   `json:"probe_id"`
		IdentityHash string                                   `json:"identity_hash"`
		RevisionHash string                                   `json:"revision_hash"`
		Outcomes     []AutoCandidateCertificationProbeOutcome `json:"outcomes"`
	}{
		Version: autoCandidateCertificationEvidenceVersion, ProbeID: probeID,
		IdentityHash: publication.StartedSpec.IdentityHash, RevisionHash: publication.StartedSpec.RevisionHash,
		Outcomes: outcomes,
	})
	if err != nil {
		return nil, fmt.Errorf("encode auto candidate certification evidence: %w", err)
	}
	evidenceDigest := sha256.Sum256(evidenceJSON)

	status := model.AutoCandidateCertificationEligible
	errorCode := ""
	for _, outcome := range outcomes {
		if !outcome.Passed {
			status = model.AutoCandidateCertificationIneligible
			errorCode = outcome.ErrorCode
			break
		}
	}
	spec := publication.StartedSpec
	evidence := &model.AutoCandidateCertification{
		ProbeId: probeID, IdentityHash: spec.IdentityHash, RevisionHash: spec.RevisionHash,
		ProfileId: spec.ProfileID, ProfileRevision: spec.ProfileRevision,
		ChannelId: spec.ChannelID, PhysicalModel: spec.PhysicalModel, TargetProtocol: spec.TargetProtocol,
		TargetDialect: spec.TargetDialect, ThinkingMode: spec.ThinkingMode, ResolvedEffort: spec.ResolvedEffort,
		ProbeSuiteRevision: spec.ProbeSuiteRevision, CapabilityRevision: spec.CapabilityRevision,
		ExecutionRevision: spec.ExecutionRevision, Status: status,
		EvidenceHash: hex.EncodeToString(evidenceDigest[:]), ErrorCode: errorCode,
		CheckedAt: publication.CheckedAt, ExpiresAt: publication.ExpiresAt,
	}
	if err := model.CreateAutoCandidateCertification(ctx, evidence); err != nil {
		return nil, err
	}
	return evidence, nil
}
