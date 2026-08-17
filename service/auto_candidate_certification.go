package service

import (
	"context"
	"fmt"

	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service/routeplan"
)

func ResolveAutoCandidateProfileCertification(
	ctx context.Context,
	spec AutoCandidateProfileSpec,
	now int64,
) (*model.AutoCandidateCertification, routeplan.ReasonCode, error) {
	resolved, err := ResolveAutoCandidateProfileCertifications(ctx, []AutoCandidateProfileSpec{spec}, now)
	if err != nil {
		return nil, "", err
	}
	return resolved[0].Evidence, resolved[0].Reason, nil
}

type AutoCandidateProfileCertificationResolution struct {
	Evidence *model.AutoCandidateCertification
	Reason   routeplan.ReasonCode
}

func ResolveAutoCandidateProfileCertifications(
	ctx context.Context,
	specs []AutoCandidateProfileSpec,
	now int64,
) ([]AutoCandidateProfileCertificationResolution, error) {
	if len(specs) == 0 || len(specs) > 64 {
		return nil, fmt.Errorf("auto candidate profile specs must contain between 1 and 64 entries")
	}
	targets := make([]model.AutoCandidateCertificationTarget, 0, len(specs))
	for _, spec := range specs {
		targets = append(targets, model.AutoCandidateCertificationTarget{
			IdentityHash: spec.IdentityHash,
			RevisionHash: spec.RevisionHash,
		})
	}
	rows, err := model.GetLatestAutoCandidateCertifications(ctx, targets)
	if err != nil {
		return nil, err
	}
	missingIdentities := make([]string, 0, len(specs))
	for _, spec := range specs {
		target := model.AutoCandidateCertificationTarget{IdentityHash: spec.IdentityHash, RevisionHash: spec.RevisionHash}
		if _, exists := rows[target]; !exists {
			missingIdentities = append(missingIdentities, spec.IdentityHash)
		}
	}
	previousByIdentity := map[string]model.AutoCandidateCertification{}
	if len(missingIdentities) > 0 {
		previousByIdentity, err = model.GetLatestAutoCandidateCertificationsByIdentity(ctx, missingIdentities)
		if err != nil {
			return nil, err
		}
	}

	resolved := make([]AutoCandidateProfileCertificationResolution, len(specs))
	for index, spec := range specs {
		target := model.AutoCandidateCertificationTarget{
			IdentityHash: spec.IdentityHash,
			RevisionHash: spec.RevisionHash,
		}
		evidence, exists := rows[target]
		if !exists {
			if previous, previousExists := previousByIdentity[spec.IdentityHash]; previousExists {
				previousCopy := previous
				resolved[index] = AutoCandidateProfileCertificationResolution{
					Evidence: &previousCopy, Reason: routeplan.ReasonProfileMismatch,
				}
				continue
			}
			resolved[index].Reason = routeplan.ReasonProfileMissing
			continue
		}
		evidenceCopy := evidence
		resolved[index].Evidence = &evidenceCopy
		if (evidence.Status != model.AutoCandidateCertificationEligible && evidence.Status != model.AutoCandidateCertificationIneligible) ||
			evidence.CheckedAt <= 0 || evidence.CheckedAt > now || !validAutoCandidateEvidenceDigest(evidence.EvidenceHash) ||
			evidence.ProfileId != spec.ProfileID || evidence.ProfileRevision != spec.ProfileRevision ||
			evidence.ChannelId != spec.ChannelID || evidence.PhysicalModel != spec.PhysicalModel ||
			evidence.TargetProtocol != spec.TargetProtocol || evidence.TargetDialect != spec.TargetDialect ||
			evidence.ThinkingMode != spec.ThinkingMode || evidence.ResolvedEffort != spec.ResolvedEffort ||
			evidence.CapabilityRevision != spec.CapabilityRevision || evidence.ExecutionRevision != spec.ExecutionRevision ||
			evidence.ProbeSuiteRevision != spec.ProbeSuiteRevision {
			resolved[index].Reason = routeplan.ReasonProfileMismatch
			continue
		}
		if evidence.ExpiresAt <= now {
			resolved[index].Reason = routeplan.ReasonProfileStale
			continue
		}
		if evidence.Status == model.AutoCandidateCertificationIneligible {
			resolved[index].Reason = routeplan.ReasonProfileIneligible
		}
	}
	return resolved, nil
}
