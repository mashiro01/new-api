package service

import (
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/service/routeplan"
)

const autoCandidateExecutionSchemaVersion = "auto-candidate-execution-v1"

type AutoCandidateProfileSpec struct {
	ProfileID          int64
	ProfileRevision    int
	IdentityHash       string
	RevisionHash       string
	CapabilityRevision string
	ExecutionRevision  string
	ProbeSuiteRevision string
	ChannelID          int
	PhysicalModel      string
	TargetProtocol     string
	TargetDialect      string
	ThinkingMode       string
	ResolvedEffort     string
	RequiredToolChoice bool
}

func AutoCandidateProfileRequirements(capabilities model.ModelCapabilities) ([]routeplan.Requirements, error) {
	if err := capabilities.Validate(); err != nil {
		return nil, err
	}
	profiles := make([]routeplan.Requirements, 0, len(capabilities.EffortLevels)+1)
	if !capabilities.Reasoning {
		profiles = append(profiles, routeplan.Requirements{ThinkingMode: routeplan.ThinkingDisabled})
	} else {
		if slices.Contains(capabilities.ThinkingModes, routeplan.ThinkingEnabled) {
			if len(capabilities.EffortLevels) == 0 {
				return nil, errors.New("reasoning auto candidate must declare effort levels for certification")
			}
			for _, effort := range routeplan.VirtualEffortLevels {
				if slices.Contains(capabilities.EffortLevels, effort) {
					profiles = append(profiles, routeplan.Requirements{
						ThinkingMode: routeplan.ThinkingEnabled, ResolvedEffort: effort, Reasoning: true,
					})
				}
			}
		}
		if slices.Contains(capabilities.ThinkingModes, routeplan.ThinkingDisabled) {
			profiles = append(profiles, routeplan.Requirements{ThinkingMode: routeplan.ThinkingDisabled})
		}
	}
	if len(profiles) == 0 {
		return nil, errors.New("auto candidate has no certifiable thinking profile")
	}
	if capabilities.RequiredToolChoice {
		profileCount := len(profiles)
		for i := 0; i < profileCount; i++ {
			requiredProfile := profiles[i]
			requiredProfile.RequiredToolChoice = true
			profiles = append(profiles, requiredProfile)
		}
	}
	return profiles, nil
}

func ResolveAutoCandidateProfileSpec(
	physical *model.Channel,
	configured dto.AutoChannelCandidate,
	requirements routeplan.Requirements,
	capabilities *model.ResolvedModelCapabilities,
	probeSuiteRevision string,
) (AutoCandidateProfileSpec, error) {
	if physical == nil || physical.Id <= 0 || physical.Type == constant.ChannelTypeAuto {
		return AutoCandidateProfileSpec{}, errors.New("auto candidate profile requires a physical channel")
	}
	configured.Model = strings.TrimSpace(configured.Model)
	configured.TargetProtocol = strings.TrimSpace(configured.TargetProtocol)
	configured.TargetDialect = strings.ToLower(strings.TrimSpace(configured.TargetDialect))
	probeSuiteRevision = strings.TrimSpace(probeSuiteRevision)
	if configured.ChannelID != physical.Id || configured.Model == "" || configured.TargetProtocol == "" ||
		capabilities == nil || probeSuiteRevision == "" {
		return AutoCandidateProfileSpec{}, errors.New("auto candidate profile identity is incomplete")
	}
	capabilityDigest, err := hex.DecodeString(capabilities.Digest)
	if err != nil || len(capabilityDigest) != sha256.Size {
		return AutoCandidateProfileSpec{}, errors.New("auto candidate profile has invalid capability digest")
	}
	if !slices.Contains(capabilities.Capabilities.Protocols, configured.TargetProtocol) {
		return AutoCandidateProfileSpec{}, errors.New("auto candidate target protocol is not declared by model capabilities")
	}
	if requirements.ThinkingMode == routeplan.ThinkingEnabled && !capabilities.Capabilities.Reasoning {
		return AutoCandidateProfileSpec{}, errors.New("auto candidate thinking profile requires reasoning capability")
	}
	if len(capabilities.Capabilities.ThinkingModes) > 0 &&
		!slices.Contains(capabilities.Capabilities.ThinkingModes, requirements.ThinkingMode) {
		return AutoCandidateProfileSpec{}, errors.New("auto candidate thinking mode is not declared by model capabilities")
	}
	if requirements.ResolvedEffort != "" && len(capabilities.Capabilities.EffortLevels) > 0 &&
		!slices.Contains(capabilities.Capabilities.EffortLevels, requirements.ResolvedEffort) {
		return AutoCandidateProfileSpec{}, errors.New("auto candidate effort is not declared by model capabilities")
	}
	if requirements.ThinkingMode != routeplan.ThinkingEnabled && requirements.ThinkingMode != routeplan.ThinkingDisabled {
		return AutoCandidateProfileSpec{}, errors.New("auto candidate profile has unsupported thinking mode")
	}
	if requirements.ThinkingMode == routeplan.ThinkingEnabled && !routeplan.IsVirtualEffort(requirements.ResolvedEffort) {
		return AutoCandidateProfileSpec{}, errors.New("auto candidate profile has unsupported effort")
	}
	if requirements.ThinkingMode == routeplan.ThinkingDisabled && requirements.ResolvedEffort != "" {
		return AutoCandidateProfileSpec{}, errors.New("auto candidate profile disabled thinking cannot carry effort")
	}
	if requirements.RequiredToolChoice && !capabilities.Capabilities.RequiredToolChoice {
		return AutoCandidateProfileSpec{}, errors.New("auto candidate profile required tool choice is not declared by model capabilities")
	}

	identityJSON, err := common.Marshal(struct {
		ChannelID          int    `json:"channel_id"`
		PhysicalModel      string `json:"physical_model"`
		TargetProtocol     string `json:"target_protocol"`
		TargetDialect      string `json:"target_dialect"`
		ThinkingMode       string `json:"thinking_mode"`
		ResolvedEffort     string `json:"resolved_effort"`
		RequiredToolChoice bool   `json:"required_tool_choice"`
	}{
		ChannelID: physical.Id, PhysicalModel: configured.Model,
		TargetProtocol: configured.TargetProtocol, TargetDialect: configured.TargetDialect,
		ThinkingMode: requirements.ThinkingMode, ResolvedEffort: requirements.ResolvedEffort,
		RequiredToolChoice: requirements.RequiredToolChoice,
	})
	if err != nil {
		return AutoCandidateProfileSpec{}, fmt.Errorf("encode auto candidate profile identity: %w", err)
	}
	identityDigest := sha256.Sum256(identityJSON)
	modelMapping, err := canonicalAutoCandidateConfig(physical.ModelMapping)
	if err != nil {
		return AutoCandidateProfileSpec{}, fmt.Errorf("canonicalize model mapping: %w", err)
	}
	paramOverride, err := canonicalAutoCandidateConfig(physical.ParamOverride)
	if err != nil {
		return AutoCandidateProfileSpec{}, fmt.Errorf("canonicalize parameter override: %w", err)
	}
	headerOverride, err := canonicalAutoCandidateConfig(physical.HeaderOverride)
	if err != nil {
		return AutoCandidateProfileSpec{}, fmt.Errorf("canonicalize header override: %w", err)
	}
	setting, err := canonicalAutoCandidateConfig(physical.Setting)
	if err != nil {
		return AutoCandidateProfileSpec{}, fmt.Errorf("canonicalize channel setting: %w", err)
	}
	otherSettings, err := canonicalAutoCandidateOtherSettings(physical.OtherSettings)
	if err != nil {
		return AutoCandidateProfileSpec{}, fmt.Errorf("canonicalize channel other settings: %w", err)
	}

	executionJSON, err := common.Marshal(struct {
		Schema         string `json:"schema"`
		ChannelType    int    `json:"channel_type"`
		BaseURL        string `json:"base_url"`
		ModelMapping   string `json:"model_mapping"`
		ParamOverride  string `json:"param_override"`
		HeaderOverride string `json:"header_override"`
		Setting        string `json:"setting"`
		OtherSettings  string `json:"other_settings"`
	}{
		Schema: autoCandidateExecutionSchemaVersion, ChannelType: physical.Type,
		BaseURL: physical.GetBaseURL(), ModelMapping: modelMapping,
		ParamOverride: paramOverride, HeaderOverride: headerOverride,
		Setting: setting, OtherSettings: otherSettings,
	})
	if err != nil {
		return AutoCandidateProfileSpec{}, fmt.Errorf("encode auto candidate execution identity: %w", err)
	}
	executionDigest := sha256.Sum256(executionJSON)
	revisionJSON, err := common.Marshal(struct {
		Schema             string `json:"schema"`
		IdentityHash       string `json:"identity_hash"`
		CapabilityRevision string `json:"capability_revision"`
		ExecutionRevision  string `json:"execution_revision"`
		ProbeSuiteRevision string `json:"probe_suite_revision"`
	}{
		Schema: autoCandidateExecutionSchemaVersion, IdentityHash: hex.EncodeToString(identityDigest[:]),
		CapabilityRevision: capabilities.Digest, ExecutionRevision: hex.EncodeToString(executionDigest[:]),
		ProbeSuiteRevision: probeSuiteRevision,
	})
	if err != nil {
		return AutoCandidateProfileSpec{}, fmt.Errorf("encode auto candidate profile revision: %w", err)
	}
	revisionDigest := sha256.Sum256(revisionJSON)
	profileID := int64(binary.BigEndian.Uint64(identityDigest[:8]) & uint64(^uint64(0)>>1))
	profileRevision := int(binary.BigEndian.Uint32(revisionDigest[:4]) & uint32(^uint32(0)>>1))
	if profileID == 0 || profileRevision == 0 {
		return AutoCandidateProfileSpec{}, errors.New("auto candidate profile derived an invalid compact identity")
	}
	return AutoCandidateProfileSpec{
		ProfileID: profileID, ProfileRevision: profileRevision,
		IdentityHash: hex.EncodeToString(identityDigest[:]), RevisionHash: hex.EncodeToString(revisionDigest[:]),
		CapabilityRevision: capabilities.Digest, ExecutionRevision: hex.EncodeToString(executionDigest[:]),
		ProbeSuiteRevision: probeSuiteRevision, ChannelID: physical.Id, PhysicalModel: configured.Model,
		TargetProtocol: configured.TargetProtocol, TargetDialect: configured.TargetDialect,
		ThinkingMode: requirements.ThinkingMode, ResolvedEffort: requirements.ResolvedEffort,
		RequiredToolChoice: requirements.RequiredToolChoice,
	}, nil
}

func canonicalAutoCandidateConfig(raw *string) (string, error) {
	if raw == nil || strings.TrimSpace(*raw) == "" {
		return "", nil
	}
	var value any
	if err := common.Unmarshal([]byte(*raw), &value); err != nil {
		return "", err
	}
	encoded, err := common.Marshal(value)
	if err != nil {
		return "", err
	}
	return string(encoded), nil
}

func canonicalAutoCandidateOtherSettings(raw string) (string, error) {
	if strings.TrimSpace(raw) == "" {
		return "", nil
	}
	var settings dto.ChannelOtherSettings
	if err := common.Unmarshal([]byte(raw), &settings); err != nil {
		return "", err
	}
	settings.UpstreamModelUpdateCheckEnabled = false
	settings.UpstreamModelUpdateAutoSyncEnabled = false
	settings.UpstreamModelUpdateLastCheckTime = 0
	settings.UpstreamModelUpdateLastDetectedModels = nil
	settings.UpstreamModelUpdateLastRemovedModels = nil
	settings.UpstreamModelUpdateIgnoredModels = nil
	encoded, err := common.Marshal(settings)
	if err != nil {
		return "", err
	}
	return string(encoded), nil
}
