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
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/service/routeplan"
	"github.com/gin-gonic/gin"
)

type autoCandidateProfileEvidenceRecord struct {
	Candidate               string `json:"candidate"`
	ProfileID               int64  `json:"profile_id"`
	ProfileRevision         int    `json:"profile_revision"`
	Status                  string `json:"status"`
	IdentityHash            string `json:"identity_hash"`
	RevisionHash            string `json:"revision_hash"`
	DeclaredMaxOutputTokens int64  `json:"declared_max_output_tokens"`
	CheckedAt               int64  `json:"checked_at"`
	ExpiresAt               int64  `json:"expires_at"`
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
	Candidate string `json:"candidate"`
	Evidence  string `json:"evidence"`
	Reason    string `json:"reason"`
}

type autoCandidateEvidenceSnapshot struct {
	SchemaVersion             int                            `json:"schema_version"`
	PublicModel               string                         `json:"public_model"`
	EvaluationTime            int64                          `json:"evaluation_time"`
	AdvertisedContextTokens   int64                          `json:"advertised_context_tokens"`
	AdvertisedMaxOutputTokens int64                          `json:"advertised_max_output_tokens"`
	MinimumReadyCandidates    int                            `json:"minimum_ready_candidates"`
	Ready                     bool                           `json:"ready"`
	Blockers                  []autoCandidateEvidenceBlocker `json:"blockers"`
	ProfileEvidence           autoCandidateProfileEvidence   `json:"profile_evidence"`
	CapacityEvidence          autoCandidateCapacityEvidence  `json:"capacity_evidence"`
}

type autoCandidateProfileEvidence struct {
	SchemaVersion             int                                  `json:"schema_version"`
	PublicModel               string                               `json:"public_model"`
	AdvertisedContextTokens   int64                                `json:"advertised_context_tokens"`
	AdvertisedMaxOutputTokens int64                                `json:"advertised_max_output_tokens"`
	MinimumReadyCandidates    int                                  `json:"minimum_ready_candidates"`
	Candidates                []autoCandidateProfileEvidenceRecord `json:"candidates"`
}

type autoCandidateCapacityEvidence struct {
	SchemaVersion             int                                   `json:"schema_version"`
	PublicModel               string                                `json:"public_model"`
	AdvertisedContextTokens   int64                                 `json:"advertised_context_tokens"`
	AdvertisedMaxOutputTokens int64                                 `json:"advertised_max_output_tokens"`
	MinimumReadyCandidates    int                                   `json:"minimum_ready_candidates"`
	Candidates                []autoCandidateCapacityEvidenceRecord `json:"candidates"`
}

type autoCandidateEvidenceTarget struct {
	candidateID     string
	profile         service.AutoCandidateProfileSpec
	capacity        service.AutoCandidateContextCapacitySpec
	maxOutputTokens int64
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
	requirements := routeplan.ResolveContractDefaults(&routeplan.VirtualModelContract{
		DefaultThinkingMode: config.Contract.DefaultThinkingMode,
		DefaultEffort:       config.Contract.DefaultEffort,
	}, routeplan.Requirements{})
	targets := make([]autoCandidateEvidenceTarget, 0, len(config.Candidates))
	profileSpecs := make([]service.AutoCandidateProfileSpec, 0, len(config.Candidates))
	capacitySpecs := make([]service.AutoCandidateContextCapacitySpec, 0, len(config.Candidates))
	for _, candidate := range config.Candidates {
		physical, loadErr := model.GetChannelById(candidate.ChannelID, true)
		if loadErr != nil {
			return autoCandidateEvidenceSnapshot{}, fmt.Errorf("load candidate %q channel: %w", candidate.ID, loadErr)
		}
		capabilities, resolveErr := model.ResolveModelCapabilities(candidate.Model)
		if resolveErr != nil {
			return autoCandidateEvidenceSnapshot{}, fmt.Errorf("resolve candidate %q capabilities: %w", candidate.ID, resolveErr)
		}
		profile, resolveErr := service.ResolveAutoCandidateProfileSpec(
			physical, candidate, requirements, capabilities, service.AutoCandidateProfileProbeSuiteRevision,
		)
		if resolveErr != nil {
			return autoCandidateEvidenceSnapshot{}, fmt.Errorf("resolve candidate %q profile: %w", candidate.ID, resolveErr)
		}
		capacity, resolveErr := service.ResolveAutoCandidateContextCapacitySpec(
			profile, capabilities.Capabilities.ContextWindowTokens,
			service.AutoCandidateContextCapacityProbeRevision,
		)
		if resolveErr != nil {
			return autoCandidateEvidenceSnapshot{}, fmt.Errorf("resolve candidate %q capacity: %w", candidate.ID, resolveErr)
		}
		targets = append(targets, autoCandidateEvidenceTarget{
			candidateID: candidate.ID, profile: profile, capacity: capacity,
			maxOutputTokens: capabilities.Capabilities.MaxOutputTokens,
		})
		profileSpecs = append(profileSpecs, profile)
		capacitySpecs = append(capacitySpecs, capacity)
	}
	profiles, err := service.ResolveAutoCandidateProfileCertifications(ctx, profileSpecs, evaluationTime)
	if err != nil {
		return autoCandidateEvidenceSnapshot{}, fmt.Errorf("resolve profile evidence: %w", err)
	}
	capacities, err := service.ResolveAutoCandidateContextCapacities(ctx, capacitySpecs, evaluationTime)
	if err != nil {
		return autoCandidateEvidenceSnapshot{}, fmt.Errorf("resolve capacity evidence: %w", err)
	}

	snapshot := autoCandidateEvidenceSnapshot{
		SchemaVersion: 1, PublicModel: publicModel, EvaluationTime: evaluationTime,
		AdvertisedContextTokens:   config.Contract.ContextWindowTokens,
		AdvertisedMaxOutputTokens: config.Contract.MaxOutputTokens,
		MinimumReadyCandidates:    config.Contract.MinimumReadyCandidates,
		Blockers:                  []autoCandidateEvidenceBlocker{},
		ProfileEvidence: autoCandidateProfileEvidence{
			SchemaVersion: 1, PublicModel: publicModel,
			AdvertisedContextTokens:   config.Contract.ContextWindowTokens,
			AdvertisedMaxOutputTokens: config.Contract.MaxOutputTokens,
			MinimumReadyCandidates:    config.Contract.MinimumReadyCandidates,
			Candidates:                []autoCandidateProfileEvidenceRecord{},
		},
		CapacityEvidence: autoCandidateCapacityEvidence{
			SchemaVersion: 1, PublicModel: publicModel,
			AdvertisedContextTokens:   config.Contract.ContextWindowTokens,
			AdvertisedMaxOutputTokens: config.Contract.MaxOutputTokens,
			MinimumReadyCandidates:    config.Contract.MinimumReadyCandidates,
			Candidates:                []autoCandidateCapacityEvidenceRecord{},
		},
	}
	outputReadyCandidates := 0
	for index, target := range targets {
		profile := profiles[index]
		if profile.Reason != "" || profile.Evidence == nil {
			snapshot.Blockers = append(snapshot.Blockers, autoCandidateEvidenceBlocker{
				Candidate: target.candidateID, Evidence: "profile", Reason: string(profile.Reason),
			})
		} else {
			snapshot.ProfileEvidence.Candidates = append(
				snapshot.ProfileEvidence.Candidates,
				autoCandidateProfileEvidenceRecord{
					Candidate: target.candidateID, ProfileID: profile.Evidence.ProfileId,
					ProfileRevision: profile.Evidence.ProfileRevision, Status: profile.Evidence.Status,
					IdentityHash: profile.Evidence.IdentityHash, RevisionHash: profile.Evidence.RevisionHash,
					DeclaredMaxOutputTokens: target.maxOutputTokens,
					CheckedAt:               profile.Evidence.CheckedAt, ExpiresAt: profile.Evidence.ExpiresAt,
				},
			)
		}
		if target.maxOutputTokens >= config.Contract.MaxOutputTokens {
			outputReadyCandidates++
		}
		capacity := capacities[index]
		capacityReady := capacity.Reason == "" && capacity.Evidence != nil &&
			capacity.Evidence.VerificationLevel == model.AutoCandidateContextVerificationClaimedWindow &&
			capacity.Evidence.ClaimedContextTokens >= config.Contract.ContextWindowTokens &&
			capacity.Evidence.VerifiedContextTokens >= config.Contract.ContextWindowTokens
		if !capacityReady {
			reason := string(capacity.Reason)
			if reason == "" {
				reason = "claimed_window_not_verified"
			}
			snapshot.Blockers = append(snapshot.Blockers, autoCandidateEvidenceBlocker{
				Candidate: target.candidateID, Evidence: "capacity", Reason: reason,
			})
		} else {
			snapshot.CapacityEvidence.Candidates = append(
				snapshot.CapacityEvidence.Candidates,
				autoCandidateCapacityEvidenceRecord{
					Candidate:             target.candidateID,
					CapacityIdentityHash:  capacity.Evidence.IdentityHash,
					CapacityRevisionHash:  capacity.Evidence.RevisionHash,
					ClaimedContextTokens:  capacity.Evidence.ClaimedContextTokens,
					VerifiedContextTokens: capacity.Evidence.VerifiedContextTokens,
					VerificationLevel:     capacity.Evidence.VerificationLevel,
					CheckedAt:             capacity.Evidence.CheckedAt, ExpiresAt: capacity.Evidence.ExpiresAt,
				},
			)
		}
	}
	if outputReadyCandidates < config.Contract.MinimumReadyCandidates {
		snapshot.Blockers = append(snapshot.Blockers, autoCandidateEvidenceBlocker{
			Candidate: publicModel, Evidence: "output_capacity", Reason: "advertised_output_not_supported",
		})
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
