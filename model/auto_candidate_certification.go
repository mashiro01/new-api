package model

import (
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"reflect"
	"strings"

	"github.com/QuantumNous/new-api/common"
)

const (
	AutoCandidateCertificationEligible   = "eligible"
	AutoCandidateCertificationIneligible = "ineligible"
	maxAutoCertificationTargets          = 64
)

var (
	ErrAutoCandidateCertificationConflict  = errors.New("auto candidate certification conflict")
	ErrAutoCandidateProfileDigestCollision = errors.New("auto candidate profile digest collision")
)

type AutoCandidateCertification struct {
	Id                 int64  `json:"id" gorm:"primaryKey"`
	ProbeId            string `json:"probe_id" gorm:"type:varchar(64);uniqueIndex:uk_auto_candidate_cert_probe,priority:1;not null"`
	IdentityHash       string `json:"identity_hash" gorm:"type:varchar(64);uniqueIndex:uk_auto_candidate_cert_probe,priority:2;index:idx_auto_candidate_cert_latest,priority:1;not null"`
	RevisionHash       string `json:"revision_hash" gorm:"type:varchar(64);uniqueIndex:uk_auto_candidate_cert_probe,priority:3;index:idx_auto_candidate_cert_latest,priority:2;not null"`
	ProfileId          int64  `json:"profile_id" gorm:"type:bigint;index:idx_auto_candidate_cert_profile,priority:1;not null"`
	ProfileRevision    int    `json:"profile_revision" gorm:"index:idx_auto_candidate_cert_profile,priority:2;not null"`
	ChannelId          int    `json:"channel_id" gorm:"index;not null"`
	PhysicalModel      string `json:"physical_model" gorm:"type:varchar(191);not null"`
	TargetProtocol     string `json:"target_protocol" gorm:"type:varchar(32);not null"`
	TargetDialect      string `json:"target_dialect" gorm:"type:varchar(32);not null"`
	ThinkingMode       string `json:"thinking_mode" gorm:"type:varchar(16);not null"`
	ResolvedEffort     string `json:"resolved_effort" gorm:"type:varchar(16);not null"`
	ProbeSuiteRevision string `json:"probe_suite_revision" gorm:"type:varchar(64);not null"`
	CapabilityRevision string `json:"capability_revision" gorm:"type:varchar(64);not null"`
	ExecutionRevision  string `json:"execution_revision" gorm:"type:varchar(64);not null"`
	Status             string `json:"status" gorm:"type:varchar(16);index;not null"`
	EvidenceHash       string `json:"evidence_hash" gorm:"type:varchar(64);not null"`
	ErrorCode          string `json:"error_code" gorm:"type:varchar(64);not null"`
	CheckedAt          int64  `json:"checked_at" gorm:"type:bigint;not null"`
	ExpiresAt          int64  `json:"expires_at" gorm:"type:bigint;index;not null"`
	CreatedAt          int64  `json:"created_at" gorm:"type:bigint;not null"`
}

type AutoCandidateCertificationTarget struct {
	IdentityHash string
	RevisionHash string
}

func CreateAutoCandidateCertification(ctx context.Context, evidence *AutoCandidateCertification) error {
	if err := validateAutoCandidateCertification(ctx, evidence); err != nil {
		return err
	}
	evidence.CreatedAt = common.GetTimestamp()

	var existing AutoCandidateCertification
	replayQuery := DB.WithContext(ctx).Where(
		"probe_id = ? AND identity_hash = ? AND revision_hash = ?",
		evidence.ProbeId, evidence.IdentityHash, evidence.RevisionHash,
	).Limit(1).Find(&existing)
	if replayQuery.Error != nil {
		return fmt.Errorf("load auto candidate certification replay: %w", replayQuery.Error)
	}
	if replayQuery.RowsAffected > 0 {
		return compareAutoCandidateCertification(existing, *evidence)
	}

	var collision AutoCandidateCertification
	collisionQuery := DB.WithContext(ctx).Where("profile_id = ? AND profile_revision = ?", evidence.ProfileId, evidence.ProfileRevision).
		Limit(1).Find(&collision)
	if collisionQuery.Error != nil {
		return fmt.Errorf("check auto candidate profile collision: %w", collisionQuery.Error)
	}
	if collisionQuery.RowsAffected > 0 && (collision.IdentityHash != evidence.IdentityHash || collision.RevisionHash != evidence.RevisionHash) {
		return ErrAutoCandidateProfileDigestCollision
	}
	if err := DB.WithContext(ctx).Create(evidence).Error; err != nil {
		return fmt.Errorf("create auto candidate certification: %w", err)
	}
	return nil
}

func GetLatestAutoCandidateCertifications(
	ctx context.Context,
	targets []AutoCandidateCertificationTarget,
) (map[AutoCandidateCertificationTarget]AutoCandidateCertification, error) {
	if ctx == nil {
		return nil, errors.New("auto candidate certification context is nil")
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if len(targets) == 0 || len(targets) > maxAutoCertificationTargets {
		return nil, fmt.Errorf("auto candidate certification targets must contain between 1 and %d entries", maxAutoCertificationTargets)
	}
	unique := make([]AutoCandidateCertificationTarget, 0, len(targets))
	seen := make(map[AutoCandidateCertificationTarget]struct{}, len(targets))
	for _, target := range targets {
		if !validSHA256Hex(target.IdentityHash) || !validSHA256Hex(target.RevisionHash) {
			return nil, errors.New("auto candidate certification target has invalid digest")
		}
		if _, exists := seen[target]; exists {
			continue
		}
		seen[target] = struct{}{}
		unique = append(unique, target)
	}

	subquery := DB.WithContext(ctx).Model(&AutoCandidateCertification{}).Select("MAX(id)")
	for index, target := range unique {
		clause := "(identity_hash = ? AND revision_hash = ?)"
		if index == 0 {
			subquery = subquery.Where(clause, target.IdentityHash, target.RevisionHash)
		} else {
			subquery = subquery.Or(clause, target.IdentityHash, target.RevisionHash)
		}
	}
	subquery = subquery.Group("identity_hash, revision_hash")
	var rows []AutoCandidateCertification
	if err := DB.WithContext(ctx).Where("id IN (?)", subquery).Find(&rows).Error; err != nil {
		return nil, fmt.Errorf("load latest auto candidate certifications: %w", err)
	}
	result := make(map[AutoCandidateCertificationTarget]AutoCandidateCertification, len(rows))
	profileDigests := make(map[[2]int64]AutoCandidateCertificationTarget, len(rows))
	for _, row := range rows {
		target := AutoCandidateCertificationTarget{IdentityHash: row.IdentityHash, RevisionHash: row.RevisionHash}
		profileKey := [2]int64{row.ProfileId, int64(row.ProfileRevision)}
		if previous, exists := profileDigests[profileKey]; exists && previous != target {
			return nil, ErrAutoCandidateProfileDigestCollision
		}
		profileDigests[profileKey] = target
		result[target] = row
	}
	return result, nil
}

func GetLatestAutoCandidateCertificationsByIdentity(
	ctx context.Context,
	identityHashes []string,
) (map[string]AutoCandidateCertification, error) {
	if ctx == nil {
		return nil, errors.New("auto candidate certification context is nil")
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if len(identityHashes) == 0 || len(identityHashes) > maxAutoCertificationTargets {
		return nil, fmt.Errorf("auto candidate certification identities must contain between 1 and %d entries", maxAutoCertificationTargets)
	}
	unique := make([]string, 0, len(identityHashes))
	seen := make(map[string]struct{}, len(identityHashes))
	for _, identityHash := range identityHashes {
		if !validSHA256Hex(identityHash) {
			return nil, errors.New("auto candidate certification identity has invalid digest")
		}
		if _, exists := seen[identityHash]; exists {
			continue
		}
		seen[identityHash] = struct{}{}
		unique = append(unique, identityHash)
	}
	subquery := DB.WithContext(ctx).Model(&AutoCandidateCertification{}).
		Select("MAX(id)").Where("identity_hash IN ?", unique).Group("identity_hash")
	var rows []AutoCandidateCertification
	if err := DB.WithContext(ctx).Where("id IN (?)", subquery).Find(&rows).Error; err != nil {
		return nil, fmt.Errorf("load latest auto candidate certifications by identity: %w", err)
	}
	result := make(map[string]AutoCandidateCertification, len(rows))
	for _, row := range rows {
		result[row.IdentityHash] = row
	}
	return result, nil
}

func validateAutoCandidateCertification(ctx context.Context, evidence *AutoCandidateCertification) error {
	if ctx == nil {
		return errors.New("auto candidate certification context is nil")
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if evidence == nil {
		return errors.New("auto candidate certification is nil")
	}
	evidence.ProbeId = strings.TrimSpace(evidence.ProbeId)
	evidence.PhysicalModel = strings.TrimSpace(evidence.PhysicalModel)
	evidence.TargetProtocol = strings.TrimSpace(evidence.TargetProtocol)
	evidence.TargetDialect = strings.TrimSpace(evidence.TargetDialect)
	evidence.ThinkingMode = strings.TrimSpace(evidence.ThinkingMode)
	evidence.ResolvedEffort = strings.TrimSpace(evidence.ResolvedEffort)
	evidence.ProbeSuiteRevision = strings.TrimSpace(evidence.ProbeSuiteRevision)
	evidence.CapabilityRevision = strings.TrimSpace(evidence.CapabilityRevision)
	evidence.ExecutionRevision = strings.TrimSpace(evidence.ExecutionRevision)
	evidence.Status = strings.TrimSpace(evidence.Status)
	evidence.ErrorCode = strings.TrimSpace(evidence.ErrorCode)
	if evidence.ProbeId == "" || len(evidence.ProbeId) > 64 || evidence.ChannelId <= 0 || evidence.PhysicalModel == "" ||
		evidence.TargetProtocol == "" || evidence.ThinkingMode == "" || evidence.ProbeSuiteRevision == "" ||
		evidence.CapabilityRevision == "" || evidence.ExecutionRevision == "" {
		return errors.New("auto candidate certification identity is incomplete")
	}
	if !validSHA256Hex(evidence.IdentityHash) || !validSHA256Hex(evidence.RevisionHash) || !validSHA256Hex(evidence.EvidenceHash) {
		return errors.New("auto candidate certification has invalid digest")
	}
	if evidence.ProfileId <= 0 || evidence.ProfileRevision <= 0 {
		return errors.New("auto candidate certification profile identity must be positive")
	}
	if evidence.Status != AutoCandidateCertificationEligible && evidence.Status != AutoCandidateCertificationIneligible {
		return errors.New("auto candidate certification has invalid status")
	}
	if evidence.Status == AutoCandidateCertificationEligible && evidence.ErrorCode != "" {
		return errors.New("eligible auto candidate certification cannot contain an error code")
	}
	if evidence.Status == AutoCandidateCertificationIneligible && evidence.ErrorCode == "" {
		return errors.New("ineligible auto candidate certification requires an error code")
	}
	if evidence.CheckedAt <= 0 || evidence.ExpiresAt <= evidence.CheckedAt {
		return errors.New("auto candidate certification has invalid validity window")
	}
	return nil
}

func validSHA256Hex(value string) bool {
	if len(value) != 64 {
		return false
	}
	decoded, err := hex.DecodeString(value)
	return err == nil && len(decoded) == 32
}

func compareAutoCandidateCertification(existing, requested AutoCandidateCertification) error {
	existing.Id = 0
	existing.CreatedAt = 0
	requested.Id = 0
	requested.CreatedAt = 0
	if !reflect.DeepEqual(existing, requested) {
		return ErrAutoCandidateCertificationConflict
	}
	return nil
}
