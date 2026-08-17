package controller

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"slices"
	"sort"
	"strconv"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/service/routeplan"
)

const (
	maxAutoCandidateCertificationProfilesPerRun = 16
	maxAutoCandidateCertificationConcurrency    = 2
	autoCandidateCertificationResolverBatchSize = 64
	autoCandidateCertificationTTL               = 24 * time.Hour
)

type autoCandidateCertificationSummary struct {
	Total      int `json:"total"`
	Fresh      int `json:"fresh"`
	Attempted  int `json:"attempted"`
	Eligible   int `json:"eligible"`
	Ineligible int `json:"ineligible"`
	Failed     int `json:"failed"`
	Deferred   int `json:"deferred"`
}

type autoCandidateCertificationWork struct {
	autoChannelID              int
	certificationContextTokens int64
	candidate                  dto.AutoChannelCandidate
	physical                   *model.Channel
	capabilities               *model.ResolvedModelCapabilities
	requirements               routeplan.Requirements
	spec                       service.AutoCandidateProfileSpec
}

type autoCandidateCertificationResult struct {
	evidence *model.AutoCandidateCertification
	err      error
}

func runAutoCandidateCertificationPhase(
	ctx context.Context,
	testUserID int,
	report func(processed, total int),
) (autoCandidateCertificationSummary, error) {
	summary := autoCandidateCertificationSummary{}
	if ctx == nil {
		return summary, errors.New("auto candidate certification phase context is nil")
	}
	if err := ctx.Err(); err != nil {
		return summary, err
	}

	work, err := enumerateAutoCandidateCertificationWork(ctx)
	if err != nil {
		return summary, err
	}
	summary.Total = len(work)
	if len(work) == 0 {
		if report != nil {
			report(0, 0)
		}
		return summary, nil
	}

	now := common.GetTimestamp()
	pending := make([]autoCandidateCertificationWork, 0, len(work))
	for start := 0; start < len(work); start += autoCandidateCertificationResolverBatchSize {
		if err := ctx.Err(); err != nil {
			return summary, err
		}
		end := min(start+autoCandidateCertificationResolverBatchSize, len(work))
		specs := make([]service.AutoCandidateProfileSpec, end-start)
		capacitySpecs := make([]service.AutoCandidateContextCapacitySpec, end-start)
		for index := start; index < end; index++ {
			specs[index-start] = work[index].spec
			capacitySpec, specErr := service.ResolveAutoCandidateContextCapacitySpec(
				work[index].spec,
				work[index].capabilities.Capabilities.ContextWindowTokens,
				autoCandidateContextProbeRevision,
			)
			if specErr != nil {
				return summary, fmt.Errorf("resolve auto candidate capacity spec: %w", specErr)
			}
			capacitySpecs[index-start] = capacitySpec
		}
		resolutions, resolveErr := service.ResolveAutoCandidateProfileCertifications(ctx, specs, now)
		if resolveErr != nil {
			return summary, fmt.Errorf("resolve auto candidate certification batch: %w", resolveErr)
		}
		capacityResolutions, resolveErr := service.ResolveAutoCandidateContextCapacities(ctx, capacitySpecs, now)
		if resolveErr != nil {
			return summary, fmt.Errorf("resolve auto candidate capacity batch: %w", resolveErr)
		}
		for index, resolution := range resolutions {
			item := work[start+index]
			capacity := capacityResolutions[index]
			capacityEvidence := capacity.Evidence
			capacityFresh := capacity.Reason == "" && capacityEvidence != nil &&
				capacityEvidence.VerificationLevel == model.AutoCandidateContextVerificationClaimedWindow &&
				capacityEvidence.ClaimedContextTokens == capacitySpecs[index].ClaimedContextTokens &&
				capacityEvidence.VerifiedContextTokens >= capacitySpecs[index].ClaimedContextTokens
			if isFreshExactAutoCandidateCertification(resolution.Evidence, item.spec, now) && capacityFresh {
				summary.Fresh++
				continue
			}
			pending = append(pending, item)
		}
	}

	if len(pending) > maxAutoCandidateCertificationProfilesPerRun {
		summary.Deferred = len(pending) - maxAutoCandidateCertificationProfilesPerRun
		pending = pending[:maxAutoCandidateCertificationProfilesPerRun]
	}
	if len(pending) == 0 {
		if report != nil {
			report(0, 0)
		}
		return summary, nil
	}

	phaseNonce := make([]byte, 8)
	if _, err := rand.Read(phaseNonce); err != nil {
		return summary, fmt.Errorf("generate auto candidate certification phase nonce: %w", err)
	}
	results := make(chan autoCandidateCertificationResult, maxAutoCandidateCertificationConcurrency)
	next := 0
	inFlight := 0
	processed := 0
	total := len(pending)
	if report != nil {
		report(0, total)
	}

	dispatch := func(index int) {
		item := pending[index]
		summary.Attempted++
		inFlight++
		go func() {
			checkedAt := common.GetTimestamp()
			digest := sha256.Sum256([]byte(
				hex.EncodeToString(phaseNonce) + "\x00" + strconv.Itoa(index) + "\x00" +
					item.spec.IdentityHash + "\x00" + item.spec.RevisionHash,
			))
			probeID := "auto-cert-" + hex.EncodeToString(digest[:16])
			evidence, certifyErr := certifyAutoCandidateProfile(
				ctx, item.autoChannelID, item.physical, item.candidate, item.capabilities,
				item.requirements, item.certificationContextTokens, testUserID, probeID, checkedAt,
				checkedAt+int64(autoCandidateCertificationTTL/time.Second),
			)
			results <- autoCandidateCertificationResult{evidence: evidence, err: certifyErr}
		}()
	}

	for next < total && inFlight < maxAutoCandidateCertificationConcurrency && ctx.Err() == nil {
		dispatch(next)
		next++
	}
	for inFlight > 0 {
		var result autoCandidateCertificationResult
		if ctx.Err() != nil {
			result = <-results
		} else {
			select {
			case result = <-results:
			case <-ctx.Done():
				continue
			}
		}
		inFlight--
		processed++
		if result.err != nil {
			common.SysError("auto candidate certification failed: " + result.err.Error())
			summary.Failed++
		} else if result.evidence == nil {
			summary.Failed++
		} else if result.evidence.Status == model.AutoCandidateCertificationEligible {
			summary.Eligible++
		} else {
			summary.Ineligible++
		}
		if report != nil {
			report(processed, total)
		}
		for next < total && inFlight < maxAutoCandidateCertificationConcurrency && ctx.Err() == nil {
			dispatch(next)
			next++
		}
	}
	if err := ctx.Err(); err != nil {
		return summary, err
	}
	return summary, nil
}

func enumerateAutoCandidateCertificationWork(ctx context.Context) ([]autoCandidateCertificationWork, error) {
	channels, err := model.GetAllChannels(0, 0, true, true)
	if err != nil {
		return nil, fmt.Errorf("load channels for auto candidate certification: %w", err)
	}
	work := make([]autoCandidateCertificationWork, 0)
	for _, channel := range channels {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if channel.Type != constant.ChannelTypeAuto || channel.Status != common.ChannelStatusEnabled {
			continue
		}
		settings := dto.ChannelOtherSettings{}
		if err := common.UnmarshalJsonStr(channel.OtherSettings, &settings); err != nil {
			return nil, fmt.Errorf("decode auto channel %d settings: %w", channel.Id, err)
		}
		if err := settings.Auto.Validate(); err != nil {
			return nil, fmt.Errorf("validate auto channel %d settings: %w", channel.Id, err)
		}
		for _, candidate := range settings.Auto.Candidates {
			physical, err := model.GetChannelById(candidate.ChannelID, true)
			if err != nil {
				return nil, fmt.Errorf("load auto channel %d candidate %q physical channel: %w", channel.Id, candidate.ID, err)
			}
			if physical == nil || physical.Type == constant.ChannelTypeAuto ||
				physical.Status != common.ChannelStatusEnabled || !slices.Contains(physical.GetModels(), candidate.Model) {
				continue
			}
			capabilities, err := model.ResolveModelCapabilities(candidate.Model)
			if err != nil {
				return nil, fmt.Errorf("resolve auto channel %d candidate %q capabilities: %w", channel.Id, candidate.ID, err)
			}
			if capabilities == nil {
				return nil, fmt.Errorf("auto channel %d candidate %q has no model capabilities", channel.Id, candidate.ID)
			}
			profiles, err := service.AutoCandidateProfileRequirements(capabilities.Capabilities)
			if err != nil {
				return nil, fmt.Errorf("resolve auto channel %d candidate %q profiles: %w", channel.Id, candidate.ID, err)
			}
			for _, requirements := range profiles {
				spec, err := service.ResolveAutoCandidateProfileSpec(
					physical, candidate, requirements, capabilities, autoCandidateProbeSuiteRevision,
				)
				if err != nil {
					return nil, fmt.Errorf("resolve auto channel %d candidate %q profile: %w", channel.Id, candidate.ID, err)
				}
				// claimed_window evidence must cover the authoritative physical capability claim.
				work = append(work, autoCandidateCertificationWork{
					autoChannelID:              channel.Id,
					certificationContextTokens: capabilities.Capabilities.ContextWindowTokens,
					candidate:                  candidate, physical: physical,
					capabilities: capabilities, requirements: requirements, spec: spec,
				})
			}
		}
	}
	sort.Slice(work, func(left, right int) bool {
		a, b := work[left], work[right]
		if a.autoChannelID != b.autoChannelID {
			return a.autoChannelID < b.autoChannelID
		}
		if a.candidate.ID != b.candidate.ID {
			return a.candidate.ID < b.candidate.ID
		}
		if a.requirements.ThinkingMode != b.requirements.ThinkingMode {
			return a.requirements.ThinkingMode < b.requirements.ThinkingMode
		}
		if a.requirements.ResolvedEffort != b.requirements.ResolvedEffort {
			return a.requirements.ResolvedEffort < b.requirements.ResolvedEffort
		}
		return a.spec.RevisionHash < b.spec.RevisionHash
	})
	return work, nil
}

func isFreshExactAutoCandidateCertification(
	evidence *model.AutoCandidateCertification,
	spec service.AutoCandidateProfileSpec,
	now int64,
) bool {
	return evidence != nil &&
		(evidence.Status == model.AutoCandidateCertificationEligible ||
			evidence.Status == model.AutoCandidateCertificationIneligible) &&
		evidence.IdentityHash == spec.IdentityHash &&
		evidence.RevisionHash == spec.RevisionHash &&
		evidence.ProfileId == spec.ProfileID &&
		evidence.ProfileRevision == spec.ProfileRevision &&
		evidence.ChannelId == spec.ChannelID &&
		evidence.PhysicalModel == spec.PhysicalModel &&
		evidence.TargetProtocol == spec.TargetProtocol &&
		evidence.TargetDialect == spec.TargetDialect &&
		evidence.ThinkingMode == spec.ThinkingMode &&
		evidence.ResolvedEffort == spec.ResolvedEffort &&
		evidence.CapabilityRevision == spec.CapabilityRevision &&
		evidence.ExecutionRevision == spec.ExecutionRevision &&
		evidence.ProbeSuiteRevision == spec.ProbeSuiteRevision &&
		evidence.CheckedAt > 0 && evidence.CheckedAt <= now && evidence.ExpiresAt > now
}
