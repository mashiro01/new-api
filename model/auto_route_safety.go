package model

import (
	"context"
	"errors"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const (
	AutoRouteSafetyArmed   = "armed"
	AutoRouteSafetyTripped = "tripped"
)

type AutoRouteSafetyState struct {
	Id               int64  `json:"id"`
	VirtualModel     string `json:"virtual_model" gorm:"type:varchar(191);uniqueIndex;not null"`
	Status           string `json:"status" gorm:"type:varchar(16);index;not null"`
	Reason           string `json:"reason" gorm:"type:varchar(64);not null"`
	TriggerRequestId string `json:"trigger_request_id" gorm:"type:varchar(64);not null"`
	CreatedAt        int64  `json:"created_at" gorm:"type:bigint;not null"`
	UpdatedAt        int64  `json:"updated_at" gorm:"type:bigint;not null"`
}

func tripAutoRouteSafetyState(tx *gorm.DB, virtualModel, reason, requestID string) error {
	virtualModel = strings.TrimSpace(virtualModel)
	if virtualModel == "" || reason == "" || requestID == "" {
		return errors.New("invalid auto route safety trip")
	}
	now := common.GetTimestamp()
	state := AutoRouteSafetyState{
		VirtualModel: virtualModel, Status: AutoRouteSafetyTripped, Reason: reason,
		TriggerRequestId: requestID, CreatedAt: now, UpdatedAt: now,
	}
	return tx.Clauses(clause.OnConflict{
		Columns: []clause.Column{{Name: "virtual_model"}},
		DoUpdates: clause.Assignments(map[string]any{
			"status": AutoRouteSafetyTripped, "reason": reason,
			"trigger_request_id": requestID, "updated_at": now,
		}),
	}).Create(&state).Error
}

func GetAutoRouteSafetyState(ctx context.Context, virtualModel string) (*AutoRouteSafetyState, error) {
	var state AutoRouteSafetyState
	err := DB.WithContext(ctx).Where("virtual_model = ?", strings.TrimSpace(virtualModel)).First(&state).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	return &state, err
}

func ListAutoRouteSafetyStates(ctx context.Context) ([]AutoRouteSafetyState, error) {
	var states []AutoRouteSafetyState
	err := DB.WithContext(ctx).Order("updated_at DESC, id DESC").Limit(1000).Find(&states).Error
	return states, err
}

func ResetAutoRouteSafetyState(ctx context.Context, virtualModel string) error {
	virtualModel = strings.TrimSpace(virtualModel)
	if virtualModel == "" {
		return errors.New("virtual model is required")
	}
	now := common.GetTimestamp()
	return DB.WithContext(ctx).Model(&AutoRouteSafetyState{}).Where("virtual_model = ?", virtualModel).Updates(map[string]any{
		"status": AutoRouteSafetyArmed, "reason": "", "trigger_request_id": "", "updated_at": now,
	}).Error
}
