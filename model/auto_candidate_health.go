package model

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"gorm.io/gorm"
)

const (
	AutoCandidateHealthClosed   = "closed"
	AutoCandidateHealthOpen     = "open"
	AutoCandidateHealthHalfOpen = "half_open"
)

var ErrAutoCandidateCircuitOpen = errors.New("auto candidate circuit is open")

type AutoCandidateHealthState struct {
	Id                  int64  `json:"id"`
	ChannelId           int    `json:"channel_id" gorm:"uniqueIndex;not null"`
	State               string `json:"state" gorm:"type:varchar(16);index;not null"`
	ConsecutiveFailures int    `json:"consecutive_failures" gorm:"not null"`
	OpenUntil           int64  `json:"open_until" gorm:"type:bigint;not null"`
	ProbeOwner          string `json:"probe_owner" gorm:"type:varchar(96);not null"`
	ProbeLeaseUntil     int64  `json:"probe_lease_until" gorm:"type:bigint;not null"`
	LastErrorCode       string `json:"last_error_code" gorm:"type:varchar(64);not null"`
	CreatedAt           int64  `json:"created_at" gorm:"type:bigint;not null"`
	UpdatedAt           int64  `json:"updated_at" gorm:"type:bigint;index;not null"`
}

type AutoCandidateHealthLease struct {
	ChannelID  int
	ProbeOwner string
}

func BeginAutoCandidateHealthAttempt(ctx context.Context, channelID int, owner string, probeLeaseSeconds int) (AutoCandidateHealthLease, error) {
	owner = strings.TrimSpace(owner)
	if ctx == nil || channelID <= 0 || owner == "" || len(owner) > 96 || probeLeaseSeconds < 1 {
		return AutoCandidateHealthLease{}, errors.New("invalid auto candidate health attempt")
	}
	lease := AutoCandidateHealthLease{ChannelID: channelID}
	err := DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var state AutoCandidateHealthState
		err := lockForUpdate(tx).Where("channel_id = ?", channelID).First(&state).Error
		if errors.Is(err, gorm.ErrRecordNotFound) {
			now := common.GetTimestamp()
			return tx.Create(&AutoCandidateHealthState{ChannelId: channelID, State: AutoCandidateHealthClosed, CreatedAt: now, UpdatedAt: now}).Error
		}
		if err != nil {
			return err
		}
		now := common.GetTimestamp()
		switch state.State {
		case AutoCandidateHealthClosed, "":
			return nil
		case AutoCandidateHealthOpen:
			if now < state.OpenUntil {
				return ErrAutoCandidateCircuitOpen
			}
		case AutoCandidateHealthHalfOpen:
			if now < state.ProbeLeaseUntil {
				return ErrAutoCandidateCircuitOpen
			}
		default:
			return fmt.Errorf("invalid auto candidate health state %q", state.State)
		}
		lease.ProbeOwner = owner
		return tx.Model(&AutoCandidateHealthState{}).Where("id = ?", state.Id).Updates(map[string]any{
			"state": AutoCandidateHealthHalfOpen, "probe_owner": owner,
			"probe_lease_until": now + int64(probeLeaseSeconds), "updated_at": now,
		}).Error
	})
	return lease, err
}

func FinishAutoCandidateHealthAttempt(ctx context.Context, lease AutoCandidateHealthLease, success, canceled, providerFailure bool, errorCode string, failureThreshold, openSeconds int) error {
	if ctx == nil || lease.ChannelID <= 0 || failureThreshold < 1 || openSeconds < 1 {
		return errors.New("invalid auto candidate health result")
	}
	return DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var state AutoCandidateHealthState
		if err := lockForUpdate(tx).Where("channel_id = ?", lease.ChannelID).First(&state).Error; err != nil {
			return err
		}
		isProbe := lease.ProbeOwner != ""
		if isProbe && (state.State != AutoCandidateHealthHalfOpen || state.ProbeOwner != lease.ProbeOwner) {
			return nil
		}
		now := common.GetTimestamp()
		updates := map[string]any{"updated_at": now}
		switch {
		case success:
			if state.State == AutoCandidateHealthClosed || isProbe {
				updates["state"] = AutoCandidateHealthClosed
				updates["consecutive_failures"] = 0
				updates["open_until"] = 0
				updates["probe_owner"] = ""
				updates["probe_lease_until"] = 0
				updates["last_error_code"] = ""
			}
		case canceled && isProbe:
			updates["state"] = AutoCandidateHealthOpen
			updates["open_until"] = now
			updates["probe_owner"] = ""
			updates["probe_lease_until"] = 0
		case providerFailure:
			failures := state.ConsecutiveFailures + 1
			updates["consecutive_failures"] = failures
			updates["last_error_code"] = strings.TrimSpace(errorCode)
			if isProbe || failures >= failureThreshold {
				updates["state"] = AutoCandidateHealthOpen
				updates["open_until"] = now + int64(openSeconds)
				updates["probe_owner"] = ""
				updates["probe_lease_until"] = 0
			}
		case isProbe:
			updates["state"] = AutoCandidateHealthOpen
			updates["open_until"] = now + int64(openSeconds)
			updates["probe_owner"] = ""
			updates["probe_lease_until"] = 0
		}
		return tx.Model(&AutoCandidateHealthState{}).Where("id = ?", state.Id).Updates(updates).Error
	})
}

func GetAutoCandidateHealthState(ctx context.Context, channelID int) (*AutoCandidateHealthState, error) {
	var state AutoCandidateHealthState
	err := DB.WithContext(ctx).Where("channel_id = ?", channelID).First(&state).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	return &state, err
}

func GetAutoCandidateHealthStatesByChannelIDs(ctx context.Context, channelIDs []int) (map[int]AutoCandidateHealthState, error) {
	statesByChannel := make(map[int]AutoCandidateHealthState, len(channelIDs))
	if ctx == nil || len(channelIDs) == 0 {
		return statesByChannel, nil
	}
	var states []AutoCandidateHealthState
	if err := DB.WithContext(ctx).Where("channel_id IN ?", channelIDs).Find(&states).Error; err != nil {
		return nil, err
	}
	for _, state := range states {
		statesByChannel[state.ChannelId] = state
	}
	return statesByChannel, nil
}

func ListAutoCandidateHealthStates(ctx context.Context) ([]AutoCandidateHealthState, error) {
	var states []AutoCandidateHealthState
	err := DB.WithContext(ctx).Order("updated_at DESC, id DESC").Limit(1000).Find(&states).Error
	return states, err
}

func ResetAutoCandidateHealthState(ctx context.Context, channelID int) error {
	if channelID <= 0 {
		return errors.New("channel_id must be positive")
	}
	return DB.WithContext(ctx).Model(&AutoCandidateHealthState{}).Where("channel_id = ?", channelID).Updates(map[string]any{
		"state": AutoCandidateHealthClosed, "consecutive_failures": 0, "open_until": 0,
		"probe_owner": "", "probe_lease_until": 0, "last_error_code": "", "updated_at": common.GetTimestamp(),
	}).Error
}
