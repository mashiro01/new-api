package model

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"strings"

	"github.com/QuantumNous/new-api/common"
)

var ErrAutoCandidateContextCapacityConflict = errors.New("auto candidate context capacity conflict")

const (
	AutoCandidateContextVerificationLowerBound    = "lower_bound"
	AutoCandidateContextVerificationClaimedWindow = "claimed_window"
)

type AutoCandidateContextCapacity struct {
	Id                    int64  `json:"id" gorm:"primaryKey"`
	ProbeId               string `json:"probe_id" gorm:"type:varchar(64);uniqueIndex:uk_auto_candidate_context_probe,priority:1;not null"`
	IdentityHash          string `json:"identity_hash" gorm:"type:varchar(64);uniqueIndex:uk_auto_candidate_context_probe,priority:2;index:idx_auto_candidate_context_latest,priority:1;not null"`
	RevisionHash          string `json:"revision_hash" gorm:"type:varchar(64);uniqueIndex:uk_auto_candidate_context_probe,priority:3;index:idx_auto_candidate_context_latest,priority:2;not null"`
	ChannelId             int    `json:"channel_id" gorm:"index;not null"`
	PhysicalModel         string `json:"physical_model" gorm:"type:varchar(191);not null"`
	TargetProtocol        string `json:"target_protocol" gorm:"type:varchar(32);not null"`
	TargetDialect         string `json:"target_dialect" gorm:"type:varchar(32);not null"`
	CapabilityRevision    string `json:"capability_revision" gorm:"type:varchar(64);not null"`
	ExecutionRevision     string `json:"execution_revision" gorm:"type:varchar(64);not null"`
	CapacityProbeRevision string `json:"capacity_probe_revision" gorm:"type:varchar(64);not null"`
	ClaimedContextTokens  int64  `json:"claimed_context_tokens" gorm:"type:bigint;not null"`
	ProbeTargetTokens     int64  `json:"probe_target_tokens" gorm:"type:bigint;not null"`
	VerifiedContextTokens int64  `json:"verified_context_tokens" gorm:"type:bigint;not null"`
	VerificationLevel     string `json:"verification_level" gorm:"type:varchar(32);not null"`
	EvidenceHash          string `json:"evidence_hash" gorm:"type:varchar(64);not null"`
	CheckedAt             int64  `json:"checked_at" gorm:"type:bigint;not null"`
	ExpiresAt             int64  `json:"expires_at" gorm:"type:bigint;index;not null"`
	CreatedAt             int64  `json:"created_at" gorm:"type:bigint;not null"`
}

type AutoCandidateContextCapacityTarget struct {
	IdentityHash string
	RevisionHash string
}

func CreateAutoCandidateContextCapacity(ctx context.Context, evidence *AutoCandidateContextCapacity) error {
	if err := validateAutoCandidateContextCapacity(ctx, evidence); err != nil {
		return err
	}
	evidence.CreatedAt = common.GetTimestamp()

	var existing AutoCandidateContextCapacity
	replay := DB.WithContext(ctx).Where(
		"probe_id = ? AND identity_hash = ? AND revision_hash = ?",
		evidence.ProbeId, evidence.IdentityHash, evidence.RevisionHash,
	).Limit(1).Find(&existing)
	if replay.Error != nil {
		return fmt.Errorf("load auto candidate context capacity replay: %w", replay.Error)
	}
	if replay.RowsAffected > 0 {
		existing.Id, existing.CreatedAt = 0, 0
		requested := *evidence
		requested.Id, requested.CreatedAt = 0, 0
		if !reflect.DeepEqual(existing, requested) {
			return ErrAutoCandidateContextCapacityConflict
		}
		return nil
	}
	if err := DB.WithContext(ctx).Create(evidence).Error; err != nil {
		return fmt.Errorf("create auto candidate context capacity: %w", err)
	}
	return nil
}

func GetLatestAutoCandidateContextCapacities(
	ctx context.Context,
	targets []AutoCandidateContextCapacityTarget,
) (map[AutoCandidateContextCapacityTarget]AutoCandidateContextCapacity, error) {
	if ctx == nil {
		return nil, errors.New("auto candidate context capacity context is nil")
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if len(targets) == 0 || len(targets) > maxAutoCertificationTargets {
		return nil, fmt.Errorf("auto candidate context capacity targets must contain between 1 and %d entries", maxAutoCertificationTargets)
	}
	unique := make([]AutoCandidateContextCapacityTarget, 0, len(targets))
	seen := make(map[AutoCandidateContextCapacityTarget]struct{}, len(targets))
	for _, target := range targets {
		if !validSHA256Hex(target.IdentityHash) || !validSHA256Hex(target.RevisionHash) {
			return nil, errors.New("auto candidate context capacity target has invalid digest")
		}
		if _, exists := seen[target]; exists {
			continue
		}
		seen[target] = struct{}{}
		unique = append(unique, target)
	}
	subquery := DB.WithContext(ctx).Model(&AutoCandidateContextCapacity{}).Select("MAX(id)")
	for index, target := range unique {
		clause := "(identity_hash = ? AND revision_hash = ?)"
		if index == 0 {
			subquery = subquery.Where(clause, target.IdentityHash, target.RevisionHash)
		} else {
			subquery = subquery.Or(clause, target.IdentityHash, target.RevisionHash)
		}
	}
	subquery = subquery.Group("identity_hash, revision_hash")
	var rows []AutoCandidateContextCapacity
	if err := DB.WithContext(ctx).Where("id IN (?)", subquery).Find(&rows).Error; err != nil {
		return nil, fmt.Errorf("load latest auto candidate context capacities: %w", err)
	}
	result := make(map[AutoCandidateContextCapacityTarget]AutoCandidateContextCapacity, len(rows))
	for _, row := range rows {
		target := AutoCandidateContextCapacityTarget{IdentityHash: row.IdentityHash, RevisionHash: row.RevisionHash}
		result[target] = row
	}
	return result, nil
}

func GetLatestAutoCandidateContextCapacitiesByIdentity(
	ctx context.Context,
	identityHashes []string,
) (map[string]AutoCandidateContextCapacity, error) {
	if ctx == nil {
		return nil, errors.New("auto candidate context capacity context is nil")
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if len(identityHashes) == 0 || len(identityHashes) > maxAutoCertificationTargets {
		return nil, fmt.Errorf("auto candidate context capacity identities must contain between 1 and %d entries", maxAutoCertificationTargets)
	}
	unique := make([]string, 0, len(identityHashes))
	seen := make(map[string]struct{}, len(identityHashes))
	for _, identityHash := range identityHashes {
		if !validSHA256Hex(identityHash) {
			return nil, errors.New("auto candidate context capacity identity has invalid digest")
		}
		if _, exists := seen[identityHash]; exists {
			continue
		}
		seen[identityHash] = struct{}{}
		unique = append(unique, identityHash)
	}
	subquery := DB.WithContext(ctx).Model(&AutoCandidateContextCapacity{}).
		Select("MAX(id)").Where("identity_hash IN ?", unique).Group("identity_hash")
	var rows []AutoCandidateContextCapacity
	if err := DB.WithContext(ctx).Where("id IN (?)", subquery).Find(&rows).Error; err != nil {
		return nil, fmt.Errorf("load latest auto candidate context capacities by identity: %w", err)
	}
	result := make(map[string]AutoCandidateContextCapacity, len(rows))
	for _, row := range rows {
		result[row.IdentityHash] = row
	}
	return result, nil
}

func validateAutoCandidateContextCapacity(ctx context.Context, evidence *AutoCandidateContextCapacity) error {
	if ctx == nil {
		return errors.New("auto candidate context capacity context is nil")
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if evidence == nil {
		return errors.New("auto candidate context capacity is nil")
	}
	evidence.ProbeId = strings.TrimSpace(evidence.ProbeId)
	evidence.PhysicalModel = strings.TrimSpace(evidence.PhysicalModel)
	evidence.TargetProtocol = strings.TrimSpace(evidence.TargetProtocol)
	evidence.TargetDialect = strings.TrimSpace(evidence.TargetDialect)
	evidence.CapabilityRevision = strings.TrimSpace(evidence.CapabilityRevision)
	evidence.ExecutionRevision = strings.TrimSpace(evidence.ExecutionRevision)
	evidence.CapacityProbeRevision = strings.TrimSpace(evidence.CapacityProbeRevision)
	evidence.VerificationLevel = strings.TrimSpace(evidence.VerificationLevel)
	if evidence.ProbeId == "" || len(evidence.ProbeId) > 64 || evidence.ChannelId <= 0 ||
		evidence.PhysicalModel == "" || evidence.TargetProtocol == "" || evidence.CapabilityRevision == "" ||
		evidence.ExecutionRevision == "" || evidence.CapacityProbeRevision == "" {
		return errors.New("auto candidate context capacity identity is incomplete")
	}
	if !validSHA256Hex(evidence.IdentityHash) || !validSHA256Hex(evidence.RevisionHash) || !validSHA256Hex(evidence.EvidenceHash) {
		return errors.New("auto candidate context capacity has invalid digest")
	}
	if evidence.ClaimedContextTokens <= 0 || evidence.ProbeTargetTokens <= 0 ||
		evidence.ProbeTargetTokens > evidence.ClaimedContextTokens ||
		evidence.VerifiedContextTokens < evidence.ProbeTargetTokens {
		return errors.New("auto candidate context capacity has invalid token bounds")
	}
	switch evidence.VerificationLevel {
	case AutoCandidateContextVerificationLowerBound:
		if evidence.VerifiedContextTokens >= evidence.ClaimedContextTokens {
			return errors.New("auto candidate context lower bound cannot cover the claimed window")
		}
	case AutoCandidateContextVerificationClaimedWindow:
		if evidence.VerifiedContextTokens < evidence.ClaimedContextTokens {
			return errors.New("auto candidate claimed window is not fully verified")
		}
	default:
		return errors.New("auto candidate context capacity has invalid verification level")
	}
	if evidence.CheckedAt <= 0 || evidence.ExpiresAt <= evidence.CheckedAt {
		return errors.New("auto candidate context capacity has invalid validity window")
	}
	return nil
}
