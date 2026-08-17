package controller

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"math"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/service/routeplan"
	"golang.org/x/sync/singleflight"
)

const (
	autoCandidateProviderProbeRevision    = "auto-candidate-provider-probe-v4"
	autoCandidateGatewayTransportRevision = "gateway-transport-conformance-v1"
	autoCandidateProbeSuiteRevision       = service.AutoCandidateProfileProbeSuiteRevision
	autoCandidateContextProbeRevision     = service.AutoCandidateContextCapacityProbeRevision
)

var autoCandidateContextProbeGroup singleflight.Group

func certifyAutoCandidateProfile(
	ctx context.Context,
	autoChannelID int,
	physical *model.Channel,
	configured dto.AutoChannelCandidate,
	capabilities *model.ResolvedModelCapabilities,
	requirements routeplan.Requirements,
	requiredContextTokens int64,
	testUserID int,
	probeID string,
	checkedAt int64,
	expiresAt int64,
) (*model.AutoCandidateCertification, error) {
	startedSpec, err := service.ResolveAutoCandidateProfileSpec(
		physical, configured, requirements, capabilities, autoCandidateProbeSuiteRevision,
	)
	if err != nil {
		return nil, err
	}
	capacity, err := ensureAutoCandidateContextCapacity(
		ctx, autoChannelID, physical, configured, capabilities, requirements,
		requiredContextTokens, testUserID, probeID+"-ctx", checkedAt, expiresAt, startedSpec,
	)
	if err != nil {
		return nil, err
	}
	if capacity == nil || capacity.VerifiedContextTokens < requiredContextTokens {
		return nil, errors.New("auto candidate context capacity did not satisfy the required contract")
	}
	plan, err := buildAutoCandidateProbePlan(
		configured.Model, configured.TargetProtocol, configured.TargetDialect, capabilities.Capabilities, requirements,
	)
	if err != nil {
		return nil, err
	}
	required, outcomes, err := executeAutoCandidateProbePlan(ctx, physical, testUserID, configured.Model, configured.TargetProtocol, plan)
	if err != nil {
		return nil, err
	}

	currentSpec, err := reloadAutoCandidateProfileSpec(ctx, autoChannelID, configured.ID, requirements)
	if err != nil {
		return nil, err
	}
	return service.PublishAutoCandidateCertification(ctx, service.AutoCandidateCertificationPublication{
		ProbeID: probeID, StartedSpec: startedSpec, CurrentSpec: currentSpec,
		RequiredProbeNames: required, Outcomes: outcomes, CheckedAt: checkedAt, ExpiresAt: expiresAt,
	})
}

func ensureAutoCandidateContextCapacity(
	ctx context.Context,
	autoChannelID int,
	physical *model.Channel,
	configured dto.AutoChannelCandidate,
	capabilities *model.ResolvedModelCapabilities,
	requirements routeplan.Requirements,
	requiredContextTokens int64,
	testUserID int,
	probeID string,
	checkedAt int64,
	expiresAt int64,
	startedProfile service.AutoCandidateProfileSpec,
) (*model.AutoCandidateContextCapacity, error) {
	claimedContextTokens := capabilities.Capabilities.ContextWindowTokens
	if requiredContextTokens <= 0 || requiredContextTokens > claimedContextTokens {
		return nil, errors.New("auto candidate required context tokens are out of bounds")
	}
	started, err := service.ResolveAutoCandidateContextCapacitySpec(
		startedProfile, claimedContextTokens, autoCandidateContextProbeRevision,
	)
	if err != nil {
		return nil, err
	}
	probeKey := fmt.Sprintf("%s:%d", started.RevisionHash, requiredContextTokens)
	value, err, _ := autoCandidateContextProbeGroup.Do(probeKey, func() (any, error) {
		resolved, resolveErr := service.ResolveAutoCandidateContextCapacities(
			ctx, []service.AutoCandidateContextCapacitySpec{started}, checkedAt,
		)
		if resolveErr != nil {
			return nil, resolveErr
		}
		if resolved[0].Reason == "" && resolved[0].Evidence != nil &&
			resolved[0].Evidence.VerifiedContextTokens >= requiredContextTokens {
			return resolved[0].Evidence, nil
		}
		existingUsable := resolved[0].Reason == "" && resolved[0].Evidence != nil
		targets, targetsErr := service.AutoCandidateContextCapacityProbeTargets(claimedContextTokens, requiredContextTokens)
		if targetsErr != nil {
			return nil, targetsErr
		}
		startIndex := 0
		if resolved[0].Evidence != nil &&
			(existingUsable || resolved[0].Reason == routeplan.ReasonContextEvidenceStale) {
			for index, target := range targets {
				if target <= resolved[0].Evidence.VerifiedContextTokens {
					startIndex = index + 1
				}
			}
		}
		if startIndex == len(targets) && existingUsable && resolved[0].Evidence != nil {
			return resolved[0].Evidence, nil
		}
		if startIndex == len(targets) {
			startIndex--
		}
		var best *service.AutoCandidateContextCapacityObservation
		for _, target := range targets[startIndex:] {
			promptTarget := target
			var observation *service.AutoCandidateContextCapacityObservation
			for calibrationAttempt := 0; calibrationAttempt < 3; calibrationAttempt++ {
				spec, buildErr := newAutoCandidateContextCapacityProbe(
					configured.Model, configured.TargetProtocol, target, promptTarget,
					capabilities.Capabilities.MaxOutputTokens,
				)
				if buildErr != nil {
					return nil, buildErr
				}
				result := testChannelWithProbe(ctx, physical, testUserID, configured.Model, spec.channelTestProbe())
				if err := ctx.Err(); err != nil {
					return nil, err
				}
				outcome := evaluateAutoCandidateProbeEvidence(spec, configured.TargetProtocol, result)
				if !outcome.Passed {
					if result.newAPIError != nil &&
						result.newAPIError.GetErrorCode() == types.ErrorCodeDoRequestFailed && calibrationAttempt < 2 {
						continue
					}
					break
				}
				observed, observationErr := autoCandidateContextCapacityObservation(
					result, configured.TargetProtocol, spec.ProbeTargetTokens, spec.RequestedOutputTokens,
				)
				if observationErr != nil {
					return nil, observationErr
				}
				verified, verifiedErr := observed.VerifiedContextTokens()
				observationErr = verifiedErr
				if observationErr == nil && (verified >= target || target < claimedContextTokens) {
					observation = &observed
					break
				}
				if observationErr == nil {
					observationErr = errors.New("auto candidate context capacity probe did not cover the complete claimed window")
				}
				if calibrationAttempt == 2 {
					break
				}
				desiredInput := target - spec.RequestedOutputTokens
				promptInput := promptTarget - spec.RequestedOutputTokens
				if observed.InputTokens <= 0 || promptInput > math.MaxInt64/desiredInput {
					return nil, observationErr
				}
				scaledInput := promptInput * desiredInput
				if scaledInput > math.MaxInt64-(observed.InputTokens-1) {
					return nil, observationErr
				}
				promptTarget = (scaledInput+observed.InputTokens-1)/observed.InputTokens + spec.RequestedOutputTokens
				if target > math.MaxInt64/4 || promptTarget > target*4 {
					if best != nil {
						break
					}
					return nil, errors.New("auto candidate context capacity calibration exceeded the prompt limit")
				}
			}
			if observation == nil {
				if best == nil {
					if existingUsable {
						return resolved[0].Evidence, nil
					}
					return nil, errors.New("auto candidate context capacity probe did not reach the target")
				}
				break
			}
			best = observation
		}
		if best == nil {
			return nil, errors.New("auto candidate context capacity probe produced no evidence")
		}
		currentProfile, reloadErr := reloadAutoCandidateProfileSpec(ctx, autoChannelID, configured.ID, requirements)
		if reloadErr != nil {
			return nil, reloadErr
		}
		currentCapabilities, capabilitiesErr := model.ResolveModelCapabilities(currentProfile.PhysicalModel)
		if capabilitiesErr != nil {
			return nil, fmt.Errorf("reload auto candidate context capabilities: %w", capabilitiesErr)
		}
		if currentCapabilities == nil {
			return nil, service.ErrAutoCandidateCertificationSpecChanged
		}
		current, currentErr := service.ResolveAutoCandidateContextCapacitySpec(
			currentProfile, currentCapabilities.Capabilities.ContextWindowTokens, autoCandidateContextProbeRevision,
		)
		if currentErr != nil {
			return nil, currentErr
		}
		return service.PublishAutoCandidateContextCapacity(
			ctx, probeID, started, current, *best, checkedAt, expiresAt,
		)
	})
	if err != nil {
		return nil, err
	}
	evidence, ok := value.(*model.AutoCandidateContextCapacity)
	if !ok || evidence == nil {
		return nil, errors.New("auto candidate context capacity probe returned invalid evidence")
	}
	return evidence, nil
}

func executeAutoCandidateProbePlan(
	ctx context.Context,
	physical *model.Channel,
	testUserID int,
	modelName string,
	targetProtocol string,
	plan autoCandidateProbePlan,
) ([]string, []service.AutoCandidateCertificationProbeOutcome, error) {
	if ctx == nil {
		return nil, nil, errors.New("auto candidate probe context is nil")
	}
	if err := ctx.Err(); err != nil {
		return nil, nil, err
	}
	required := make([]string, 0, len(plan.Cases)+len(plan.Deferred))
	outcomes := make([]service.AutoCandidateCertificationProbeOutcome, 0, cap(required))
	for _, spec := range plan.Cases {
		required = append(required, spec.ID)
	}
	for _, deferred := range plan.Deferred {
		name := "deferred-" + deferred.Requirement
		required = append(required, name)
		outcomes = append(outcomes, deferredAutoCandidateProbeOutcome(name, deferred))
	}
	if len(plan.Deferred) > 0 {
		for _, spec := range plan.Cases {
			outcomes = append(outcomes, blockedAutoCandidateProbeOutcome(spec, "probe_suite_deferred"))
		}
		return required, outcomes, nil
	}

	sequencePassed := make(map[string]bool)
	for _, spec := range plan.Cases {
		if err := ctx.Err(); err != nil {
			return nil, nil, err
		}
		if spec.SequenceID != "" && spec.SequenceIndex > 0 && !sequencePassed[spec.SequenceID] {
			outcomes = append(outcomes, blockedAutoCandidateProbeOutcome(spec, "probe_sequence_prerequisite_failed"))
			continue
		}
		result := testChannelWithProbe(ctx, physical, testUserID, modelName, spec.channelTestProbe())
		if err := ctx.Err(); err != nil {
			return nil, nil, err
		}
		outcome := evaluateAutoCandidateProbeEvidence(spec, targetProtocol, result)
		outcomes = append(outcomes, outcome)
		if spec.SequenceID != "" && spec.SequenceIndex == 0 {
			sequencePassed[spec.SequenceID] = outcome.Passed
		}
	}
	return required, outcomes, nil
}

func reloadAutoCandidateProfileSpec(
	ctx context.Context,
	autoChannelID int,
	candidateID string,
	requirements routeplan.Requirements,
) (service.AutoCandidateProfileSpec, error) {
	if ctx == nil {
		return service.AutoCandidateProfileSpec{}, errors.New("auto candidate profile reload context is nil")
	}
	if err := ctx.Err(); err != nil {
		return service.AutoCandidateProfileSpec{}, err
	}
	autoChannel, err := model.GetChannelById(autoChannelID, true)
	if err != nil || autoChannel == nil || autoChannel.Type != constant.ChannelTypeAuto {
		return service.AutoCandidateProfileSpec{}, service.ErrAutoCandidateCertificationSpecChanged
	}
	config := autoChannel.GetOtherSettings().Auto
	if config == nil {
		return service.AutoCandidateProfileSpec{}, service.ErrAutoCandidateCertificationSpecChanged
	}
	var configured *dto.AutoChannelCandidate
	for index := range config.Candidates {
		if config.Candidates[index].ID == candidateID {
			configured = &config.Candidates[index]
			break
		}
	}
	if configured == nil {
		return service.AutoCandidateProfileSpec{}, service.ErrAutoCandidateCertificationSpecChanged
	}
	physical, err := model.GetChannelById(configured.ChannelID, true)
	if err != nil || physical == nil {
		return service.AutoCandidateProfileSpec{}, service.ErrAutoCandidateCertificationSpecChanged
	}
	capabilities, err := model.ResolveModelCapabilities(configured.Model)
	if err != nil {
		return service.AutoCandidateProfileSpec{}, fmt.Errorf("reload auto candidate capabilities: %w", err)
	}
	if capabilities == nil {
		return service.AutoCandidateProfileSpec{}, service.ErrAutoCandidateCertificationSpecChanged
	}
	return service.ResolveAutoCandidateProfileSpec(
		physical, *configured, requirements, capabilities, autoCandidateProbeSuiteRevision,
	)
}

func deferredAutoCandidateProbeOutcome(
	name string,
	deferred autoCandidateDeferredProbe,
) service.AutoCandidateCertificationProbeOutcome {
	return boundedAutoCandidateProbeOutcome(name, "deferred", "probe_requirement_deferred", map[string]any{
		"requirement": deferred.Requirement,
		"reason":      deferred.Reason,
	})
}

func blockedAutoCandidateProbeOutcome(
	spec autoCandidateProbeSpec,
	errorCode string,
) service.AutoCandidateCertificationProbeOutcome {
	return boundedAutoCandidateProbeOutcome(spec.ID, string(spec.Evidence), errorCode, map[string]any{
		"sequence_id":    spec.SequenceID,
		"sequence_index": spec.SequenceIndex,
	})
}

func boundedAutoCandidateProbeOutcome(
	name string,
	evidenceKind string,
	errorCode string,
	details map[string]any,
) service.AutoCandidateCertificationProbeOutcome {
	encoded, err := common.Marshal(struct {
		Name         string         `json:"name"`
		EvidenceKind string         `json:"evidence_kind"`
		ErrorCode    string         `json:"error_code"`
		Details      map[string]any `json:"details"`
	}{Name: name, EvidenceKind: evidenceKind, ErrorCode: errorCode, Details: details})
	if err != nil {
		encoded = []byte("auto-candidate-probe-evidence-encoding-failed")
		errorCode = "probe_evidence_encoding_failed"
	}
	digest := sha256.Sum256(encoded)
	return service.AutoCandidateCertificationProbeOutcome{
		Name: name, Passed: false, ErrorCode: errorCode, EvidenceDigest: hex.EncodeToString(digest[:]),
	}
}
