package controller

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/service/routeplan"
	"github.com/gin-gonic/gin"
)

type autoCandidateProfileEvidenceRecord struct {
	Candidate               string `json:"candidate"`
	ThinkingMode            string `json:"thinking_mode"`
	ResolvedEffort          string `json:"resolved_effort"`
	ProfileID               int64  `json:"profile_id"`
	ProfileRevision         int    `json:"profile_revision"`
	Status                  string `json:"status"`
	IdentityHash            string `json:"identity_hash"`
	RevisionHash            string `json:"revision_hash"`
	DeclaredMaxOutputTokens int64  `json:"declared_max_output_tokens"`
	CheckedAt               int64  `json:"checked_at"`
	ExpiresAt               int64  `json:"expires_at"`
}

type autoCandidateProfileEvidenceGroup struct {
	ThinkingMode    string                               `json:"thinking_mode"`
	ResolvedEffort  string                               `json:"resolved_effort"`
	ReadyCandidates []string                             `json:"ready_candidates"`
	Candidates      []autoCandidateProfileEvidenceRecord `json:"candidates"`
}

type autoCandidateCapacityEvidenceRecord struct {
	Candidate             string `json:"candidate"`
	CapacityIdentityHash  string `json:"capacity_identity_hash"`
	CapacityRevisionHash  string `json:"capacity_revision_hash"`
	ClaimedContextTokens  int64  `json:"claimed_context_tokens"`
	VerifiedContextTokens int64  `json:"verified_context_tokens"`
	VerificationLevel     string `json:"verification_level"`
	CheckedAt             int64  `json:"checked_at"`
	ExpiresAt             int64  `json:"expires_at"`
}

type autoCandidateEvidenceBlocker struct {
	Evidence               string   `json:"evidence"`
	Reason                 string   `json:"reason"`
	ThinkingMode           string   `json:"thinking_mode"`
	ResolvedEffort         string   `json:"resolved_effort"`
	MinimumReadyCandidates int      `json:"minimum_ready_candidates"`
	ReadyCandidates        []string `json:"ready_candidates"`
}

type autoCandidateEvidenceSnapshot struct {
	SchemaVersion             int                            `json:"schema_version"`
	PublicModel               string                         `json:"public_model"`
	EvaluationTime            int64                          `json:"evaluation_time"`
	AdvertisedContextTokens   int64                          `json:"advertised_context_tokens"`
	AdvertisedMaxOutputTokens int64                          `json:"advertised_max_output_tokens"`
	AdvertisedThinkingModes   []string                       `json:"advertised_thinking_modes"`
	AdvertisedEffortLevels    []string                       `json:"advertised_effort_levels"`
	DefaultThinkingMode       string                         `json:"default_thinking_mode"`
	DefaultEffort             string                         `json:"default_effort"`
	MinimumReadyCandidates    int                            `json:"minimum_ready_candidates"`
	FixedCandidates           []string                       `json:"fixed_candidates"`
	Ready                     bool                           `json:"ready"`
	Blockers                  []autoCandidateEvidenceBlocker `json:"blockers"`
	ProfileEvidence           autoCandidateProfileEvidence   `json:"profile_evidence"`
	CapacityEvidence          autoCandidateCapacityEvidence  `json:"capacity_evidence"`
}

type autoCandidateProfileEvidence struct {
	SchemaVersion             int                                 `json:"schema_version"`
	PublicModel               string                              `json:"public_model"`
	EvaluationTime            int64                               `json:"evaluation_time"`
	AdvertisedContextTokens   int64                               `json:"advertised_context_tokens"`
	AdvertisedMaxOutputTokens int64                               `json:"advertised_max_output_tokens"`
	AdvertisedThinkingModes   []string                            `json:"advertised_thinking_modes"`
	AdvertisedEffortLevels    []string                            `json:"advertised_effort_levels"`
	DefaultThinkingMode       string                              `json:"default_thinking_mode"`
	DefaultEffort             string                              `json:"default_effort"`
	MinimumReadyCandidates    int                                 `json:"minimum_ready_candidates"`
	FixedCandidates           []string                            `json:"fixed_candidates"`
	Profiles                  []autoCandidateProfileEvidenceGroup `json:"profiles"`
}

type autoCandidateCapacityEvidence struct {
	SchemaVersion             int                                   `json:"schema_version"`
	PublicModel               string                                `json:"public_model"`
	EvaluationTime            int64                                 `json:"evaluation_time"`
	AdvertisedContextTokens   int64                                 `json:"advertised_context_tokens"`
	AdvertisedMaxOutputTokens int64                                 `json:"advertised_max_output_tokens"`
	AdvertisedThinkingModes   []string                              `json:"advertised_thinking_modes"`
	AdvertisedEffortLevels    []string                              `json:"advertised_effort_levels"`
	DefaultThinkingMode       string                                `json:"default_thinking_mode"`
	DefaultEffort             string                                `json:"default_effort"`
	MinimumReadyCandidates    int                                   `json:"minimum_ready_candidates"`
	FixedCandidates           []string                              `json:"fixed_candidates"`
	Candidates                []autoCandidateCapacityEvidenceRecord `json:"candidates"`
}

type autoCandidateEvidenceTarget struct {
	candidate       dto.AutoChannelCandidate
	physical        *model.Channel
	capabilities    *model.ResolvedModelCapabilities
	available       bool
	profileSupport  map[string]struct{}
	capacity        service.AutoCandidateContextCapacitySpec
	maxOutputTokens int64
}

func autoCandidateProfileKey(requirements routeplan.Requirements) string {
	requiredToolChoice := "0"
	if requirements.RequiredToolChoice {
		requiredToolChoice = "1"
	}
	return requirements.ThinkingMode + "\x00" + requirements.ResolvedEffort + "\x00" + requiredToolChoice
}

func buildAutoCandidateEvidenceSnapshot(
	ctx context.Context,
	publicModel string,
	evaluationTime int64,
) (autoCandidateEvidenceSnapshot, error) {
	if ctx == nil {
		return autoCandidateEvidenceSnapshot{}, errors.New("auto candidate evidence context is nil")
	}
	if err := ctx.Err(); err != nil {
		return autoCandidateEvidenceSnapshot{}, err
	}
	publicModel = strings.TrimSpace(publicModel)
	if publicModel == "" || evaluationTime <= 0 {
		return autoCandidateEvidenceSnapshot{}, errors.New("auto candidate evidence requires a public model and evaluation time")
	}

	channels, err := model.GetAllChannels(0, 0, true, true)
	if err != nil {
		return autoCandidateEvidenceSnapshot{}, fmt.Errorf("load auto channels for evidence: %w", err)
	}
	var autoChannel *model.Channel
	for _, channel := range channels {
		if channel.Type != constant.ChannelTypeAuto || channel.Status != common.ChannelStatusEnabled ||
			!slices.Contains(channel.GetModels(), publicModel) {
			continue
		}
		if autoChannel != nil {
			return autoCandidateEvidenceSnapshot{}, fmt.Errorf("public model %q resolves to multiple enabled Auto channels", publicModel)
		}
		autoChannel = channel
	}
	if autoChannel == nil {
		return autoCandidateEvidenceSnapshot{}, fmt.Errorf("public model %q has no enabled Auto channel", publicModel)
	}
	config := autoChannel.GetOtherSettings().Auto
	if err := config.Validate(); err != nil {
		return autoCandidateEvidenceSnapshot{}, fmt.Errorf("validate Auto channel %d: %w", autoChannel.Id, err)
	}
	contract := &routeplan.VirtualModelContract{
		IngressProtocols: config.Contract.IngressProtocols, ContextWindowTokens: config.Contract.ContextWindowTokens,
		MaxOutputTokens: config.Contract.MaxOutputTokens, ThinkingModes: config.Contract.ThinkingModes,
		EffortLevels: config.Contract.EffortLevels, DefaultThinkingMode: config.Contract.DefaultThinkingMode,
		DefaultEffort: config.Contract.DefaultEffort, MinimumReadyCandidates: config.Contract.MinimumReadyCandidates,
		Tools: config.Contract.SupportsTools, RequiredToolChoice: config.Contract.SupportsRequiredToolChoice,
		ParallelTools:    config.Contract.SupportsParallelTools,
		StructuredOutput: config.Contract.SupportsStructured, Streaming: config.Contract.SupportsStreaming,
		CacheRead: config.Contract.SupportsCacheRead, CacheWrite5m: config.Contract.SupportsCacheWrite5m,
		CacheWrite1h: config.Contract.SupportsCacheWrite1h,
	}
	contractProfiles, err := routeplan.ContractProfileRequirements(contract)
	if err != nil {
		return autoCandidateEvidenceSnapshot{}, fmt.Errorf("resolve Auto channel %d contract profiles: %w", autoChannel.Id, err)
	}

	fixedCandidates := make([]string, 0, len(config.Candidates))
	targets := make([]autoCandidateEvidenceTarget, 0, len(config.Candidates))
	capacitySpecs := make([]service.AutoCandidateContextCapacitySpec, 0, len(config.Candidates))
	for _, candidate := range config.Candidates {
		fixedCandidates = append(fixedCandidates, candidate.ID)
		physical, loadErr := model.GetChannelById(candidate.ChannelID, true)
		if loadErr != nil {
			return autoCandidateEvidenceSnapshot{}, fmt.Errorf("load candidate %q channel: %w", candidate.ID, loadErr)
		}
		capabilities, resolveErr := model.ResolveModelCapabilities(candidate.Model)
		if resolveErr != nil {
			return autoCandidateEvidenceSnapshot{}, fmt.Errorf("resolve candidate %q capabilities: %w", candidate.ID, resolveErr)
		}
		candidateProfiles, resolveErr := service.AutoCandidateProfileRequirements(capabilities.Capabilities)
		if resolveErr != nil {
			return autoCandidateEvidenceSnapshot{}, fmt.Errorf("resolve candidate %q supported profiles: %w", candidate.ID, resolveErr)
		}
		profileSupport := make(map[string]struct{}, len(candidateProfiles))
		for _, requirements := range candidateProfiles {
			profileSupport[autoCandidateProfileKey(requirements)] = struct{}{}
		}
		baseProfile, resolveErr := service.ResolveAutoCandidateProfileSpec(
			physical, candidate, candidateProfiles[0], capabilities, service.AutoCandidateProfileProbeSuiteRevision,
		)
		if resolveErr != nil {
			return autoCandidateEvidenceSnapshot{}, fmt.Errorf("resolve candidate %q base profile: %w", candidate.ID, resolveErr)
		}
		capacity, resolveErr := service.ResolveAutoCandidateContextCapacitySpec(
			baseProfile, capabilities.Capabilities.ContextWindowTokens,
			service.AutoCandidateContextCapacityProbeRevision,
		)
		if resolveErr != nil {
			return autoCandidateEvidenceSnapshot{}, fmt.Errorf("resolve candidate %q capacity: %w", candidate.ID, resolveErr)
		}
		targets = append(targets, autoCandidateEvidenceTarget{
			candidate: candidate, physical: physical, capabilities: capabilities,
			available: physical != nil && physical.Type != constant.ChannelTypeAuto &&
				physical.Status == common.ChannelStatusEnabled && slices.Contains(physical.GetModels(), candidate.Model),
			profileSupport: profileSupport, capacity: capacity,
			maxOutputTokens: capabilities.Capabilities.MaxOutputTokens,
		})
		capacitySpecs = append(capacitySpecs, capacity)
	}
	capacities, err := service.ResolveAutoCandidateContextCapacities(ctx, capacitySpecs, evaluationTime)
	if err != nil {
		return autoCandidateEvidenceSnapshot{}, fmt.Errorf("resolve capacity evidence: %w", err)
	}
	capacityReady := make([]bool, len(targets))

	snapshot := autoCandidateEvidenceSnapshot{
		SchemaVersion: 2, PublicModel: publicModel, EvaluationTime: evaluationTime,
		AdvertisedContextTokens:   config.Contract.ContextWindowTokens,
		AdvertisedMaxOutputTokens: config.Contract.MaxOutputTokens,
		AdvertisedThinkingModes:   append([]string(nil), config.Contract.ThinkingModes...),
		AdvertisedEffortLevels:    append([]string(nil), config.Contract.EffortLevels...),
		DefaultThinkingMode:       config.Contract.DefaultThinkingMode, DefaultEffort: config.Contract.DefaultEffort,
		MinimumReadyCandidates: config.Contract.MinimumReadyCandidates,
		FixedCandidates:        append([]string(nil), fixedCandidates...), Blockers: []autoCandidateEvidenceBlocker{},
		ProfileEvidence: autoCandidateProfileEvidence{
			SchemaVersion: 2, PublicModel: publicModel, EvaluationTime: evaluationTime,
			AdvertisedContextTokens:   config.Contract.ContextWindowTokens,
			AdvertisedMaxOutputTokens: config.Contract.MaxOutputTokens,
			AdvertisedThinkingModes:   append([]string(nil), config.Contract.ThinkingModes...),
			AdvertisedEffortLevels:    append([]string(nil), config.Contract.EffortLevels...),
			DefaultThinkingMode:       config.Contract.DefaultThinkingMode, DefaultEffort: config.Contract.DefaultEffort,
			MinimumReadyCandidates: config.Contract.MinimumReadyCandidates,
			FixedCandidates:        append([]string(nil), fixedCandidates...), Profiles: []autoCandidateProfileEvidenceGroup{},
		},
		CapacityEvidence: autoCandidateCapacityEvidence{
			SchemaVersion: 2, PublicModel: publicModel, EvaluationTime: evaluationTime,
			AdvertisedContextTokens:   config.Contract.ContextWindowTokens,
			AdvertisedMaxOutputTokens: config.Contract.MaxOutputTokens,
			AdvertisedThinkingModes:   append([]string(nil), config.Contract.ThinkingModes...),
			AdvertisedEffortLevels:    append([]string(nil), config.Contract.EffortLevels...),
			DefaultThinkingMode:       config.Contract.DefaultThinkingMode,
			DefaultEffort:             config.Contract.DefaultEffort,
			MinimumReadyCandidates:    config.Contract.MinimumReadyCandidates,
			FixedCandidates:           append([]string(nil), fixedCandidates...), Candidates: []autoCandidateCapacityEvidenceRecord{},
		},
	}
	for index, target := range targets {
		capacity := capacities[index]
		capacityReady[index] = capacity.Reason == "" && capacity.Evidence != nil &&
			capacity.Evidence.VerificationLevel == model.AutoCandidateContextVerificationClaimedWindow &&
			capacity.Evidence.ClaimedContextTokens >= config.Contract.ContextWindowTokens &&
			capacity.Evidence.VerifiedContextTokens >= config.Contract.ContextWindowTokens
		if !capacityReady[index] {
			continue
		}
		snapshot.CapacityEvidence.Candidates = append(snapshot.CapacityEvidence.Candidates,
			autoCandidateCapacityEvidenceRecord{
				Candidate: target.candidate.ID, CapacityIdentityHash: capacity.Evidence.IdentityHash,
				CapacityRevisionHash:  capacity.Evidence.RevisionHash,
				ClaimedContextTokens:  capacity.Evidence.ClaimedContextTokens,
				VerifiedContextTokens: capacity.Evidence.VerifiedContextTokens,
				VerificationLevel:     capacity.Evidence.VerificationLevel,
				CheckedAt:             capacity.Evidence.CheckedAt, ExpiresAt: capacity.Evidence.ExpiresAt,
			})
	}

	for _, requirements := range contractProfiles {
		group := autoCandidateProfileEvidenceGroup{
			ThinkingMode: requirements.ThinkingMode, ResolvedEffort: requirements.ResolvedEffort,
			ReadyCandidates: []string{}, Candidates: []autoCandidateProfileEvidenceRecord{},
		}
		profileSpecs := make([]service.AutoCandidateProfileSpec, 0, len(targets))
		profileTargetIndexes := make([]int, 0, len(targets))
		for index, target := range targets {
			if _, supported := target.profileSupport[autoCandidateProfileKey(requirements)]; !supported {
				continue
			}
			profile, resolveErr := service.ResolveAutoCandidateProfileSpec(
				target.physical, target.candidate, requirements, target.capabilities,
				service.AutoCandidateProfileProbeSuiteRevision,
			)
			if resolveErr != nil {
				return autoCandidateEvidenceSnapshot{}, fmt.Errorf("resolve candidate %q profile: %w", target.candidate.ID, resolveErr)
			}
			profileSpecs = append(profileSpecs, profile)
			profileTargetIndexes = append(profileTargetIndexes, index)
		}
		if len(profileSpecs) > 0 {
			profiles, resolveErr := service.ResolveAutoCandidateProfileCertifications(ctx, profileSpecs, evaluationTime)
			if resolveErr != nil {
				return autoCandidateEvidenceSnapshot{}, fmt.Errorf("resolve profile evidence: %w", resolveErr)
			}
			for resolutionIndex, targetIndex := range profileTargetIndexes {
				target := targets[targetIndex]
				profile := profiles[resolutionIndex]
				if profile.Reason != "" || profile.Evidence == nil ||
					profile.Evidence.Status != model.AutoCandidateCertificationEligible {
					continue
				}
				group.Candidates = append(group.Candidates, autoCandidateProfileEvidenceRecord{
					Candidate:    target.candidate.ID,
					ThinkingMode: profile.Evidence.ThinkingMode, ResolvedEffort: profile.Evidence.ResolvedEffort,
					ProfileID:       profile.Evidence.ProfileId,
					ProfileRevision: profile.Evidence.ProfileRevision, Status: profile.Evidence.Status,
					IdentityHash: profile.Evidence.IdentityHash, RevisionHash: profile.Evidence.RevisionHash,
					DeclaredMaxOutputTokens: target.maxOutputTokens,
					CheckedAt:               profile.Evidence.CheckedAt, ExpiresAt: profile.Evidence.ExpiresAt,
				})
				if target.available && target.maxOutputTokens >= config.Contract.MaxOutputTokens && capacityReady[targetIndex] {
					group.ReadyCandidates = append(group.ReadyCandidates, target.candidate.ID)
				}
			}
		}
		if len(group.ReadyCandidates) < config.Contract.MinimumReadyCandidates {
			snapshot.Blockers = append(snapshot.Blockers, autoCandidateEvidenceBlocker{
				Evidence: "profile_coverage", Reason: "insufficient_ready_candidates",
				ThinkingMode: requirements.ThinkingMode, ResolvedEffort: requirements.ResolvedEffort,
				MinimumReadyCandidates: config.Contract.MinimumReadyCandidates,
				ReadyCandidates:        append([]string{}, group.ReadyCandidates...),
			})
		}
		snapshot.ProfileEvidence.Profiles = append(snapshot.ProfileEvidence.Profiles, group)
	}
	snapshot.Ready = len(snapshot.Blockers) == 0
	return snapshot, nil
}

func GetAutoCandidateEvidenceSnapshot(c *gin.Context) {
	snapshot, err := buildAutoCandidateEvidenceSnapshot(
		c.Request.Context(), c.Query("model"), common.GetTimestamp(),
	)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"success": true, "message": "", "data": snapshot})
}
