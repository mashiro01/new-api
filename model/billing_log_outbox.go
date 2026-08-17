package model

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const (
	BillingLogOutboxStatusPending   = "pending"
	BillingLogOutboxStatusDelivered = "delivered"
)

// BillingLogOutbox stores the complete consume-log snapshot in the main
// database. Settlement and enqueue are committed by the same transaction.
type BillingLogOutbox struct {
	Id          int    `json:"id"`
	EventKey    string `json:"event_key" gorm:"type:varchar(96);uniqueIndex"`
	RequestId   string `json:"request_id" gorm:"type:varchar(64);index;not null"`
	Payload     string `json:"payload" gorm:"type:text;not null"`
	Status      string `json:"status" gorm:"type:varchar(16);index:idx_billing_log_delivery,priority:1;not null"`
	Attempts    int    `json:"attempts" gorm:"not null"`
	AvailableAt int64  `json:"available_at" gorm:"type:bigint;index:idx_billing_log_delivery,priority:2;not null"`
	LastError   string `json:"last_error" gorm:"type:text"`
	CreatedAt   int64  `json:"created_at" gorm:"type:bigint;not null"`
	UpdatedAt   int64  `json:"updated_at" gorm:"type:bigint;not null"`
	DeliveredAt int64  `json:"delivered_at" gorm:"type:bigint;not null"`
}

type BillingLogUsageEvidence struct {
	RequestId string
	Payload   string
	Status    string
}

func GetBillingLogUsageEvidence(ctx context.Context, requestIds []string) ([]BillingLogUsageEvidence, error) {
	unique := validUniqueRequestIDs(requestIds)
	rows := make([]BillingLogUsageEvidence, 0)
	for start := 0; start < len(unique); start += requestEvidenceBatchSize {
		end := min(start+requestEvidenceBatchSize, len(unique))
		var batch []BillingLogUsageEvidence
		if err := DB.WithContext(ctx).Model(&BillingLogOutbox{}).
			Select("request_id, payload, status").
			Where("request_id IN ? AND status IN ?", unique[start:end], []string{
				BillingLogOutboxStatusPending, BillingLogOutboxStatusDelivered,
			}).Find(&batch).Error; err != nil {
			return nil, err
		}
		rows = append(rows, batch...)
	}
	return rows, nil
}

func (o *BillingLogOutbox) BeforeCreate(*gorm.DB) error {
	now := common.GetTimestamp()
	o.CreatedAt = now
	o.UpdatedAt = now
	return nil
}

func SettleBillingLedgerWithConsumeLog(requestId string, actualQuota int64, channelId int, recordUsage bool, log *Log) error {
	if log == nil || log.Type != LogTypeConsume || strings.TrimSpace(log.RequestId) != requestId {
		return errors.New("invalid billing consume log")
	}
	payload, err := common.Marshal(log)
	if err != nil {
		return fmt.Errorf("marshal billing consume log: %w", err)
	}
	return settleBillingLedger(requestId, actualQuota, func(tx *gorm.DB, newlySettled bool) error {
		if newlySettled && recordUsage {
			if err := tx.Model(&User{}).Where("id = ?", log.UserId).Updates(map[string]interface{}{
				"used_quota": gorm.Expr("used_quota + ?", actualQuota), "request_count": gorm.Expr("request_count + 1"),
			}).Error; err != nil {
				return err
			}
			if err := tx.Model(&Channel{}).Where("id = ?", channelId).
				Update("used_quota", gorm.Expr("used_quota + ?", actualQuota)).Error; err != nil {
				return err
			}
		}
		outbox := BillingLogOutbox{
			EventKey: requestId + ":consume", RequestId: requestId, Payload: string(payload),
			Status: BillingLogOutboxStatusPending, AvailableAt: common.GetTimestamp(),
		}
		return tx.Clauses(clause.OnConflict{Columns: []clause.Column{{Name: "event_key"}}, DoNothing: true}).Create(&outbox).Error
	})
}

func DeliverBillingLogOutbox(limit int) (int, error) {
	if limit <= 0 {
		return 0, errors.New("billing log delivery limit must be positive")
	}
	var ids []int
	if err := DB.Model(&BillingLogOutbox{}).
		Where("status = ? AND available_at <= ?", BillingLogOutboxStatusPending, GetDBTimestamp()).
		Order("id ASC").Limit(limit).Pluck("id", &ids).Error; err != nil {
		return 0, err
	}
	delivered := 0
	var deliveryErrors []error
	for _, id := range ids {
		var attemptErr error
		var deliveredLog *Log
		err := billingLedgerTransaction(func(tx *gorm.DB) error {
			var outbox BillingLogOutbox
			if err := lockForUpdate(tx).First(&outbox, id).Error; err != nil {
				return err
			}
			if outbox.Status == BillingLogOutboxStatusDelivered {
				return nil
			}
			var log Log
			if err := common.Unmarshal([]byte(outbox.Payload), &log); err != nil {
				attemptErr = err
				return markBillingLogDeliveryFailure(tx, &outbox, err)
			}
			log.Id = 0
			logDB := LOG_DB
			if logDB == nil {
				attemptErr = errors.New("log database is not initialized")
				return markBillingLogDeliveryFailure(tx, &outbox, attemptErr)
			}
			if logDB == DB {
				logDB = tx
			}
			var existing Log
			err := logDB.Where("request_id = ? AND type = ?", outbox.RequestId, LogTypeConsume).First(&existing).Error
			if errors.Is(err, gorm.ErrRecordNotFound) {
				err = logDB.Create(&log).Error
			}
			if err != nil {
				attemptErr = err
				return markBillingLogDeliveryFailure(tx, &outbox, err)
			}
			now := common.GetTimestamp()
			if err := tx.Model(&outbox).Updates(map[string]interface{}{
				"status": BillingLogOutboxStatusDelivered, "delivered_at": now, "updated_at": now, "last_error": "",
			}).Error; err != nil {
				return err
			}
			delivered++
			deliveredLog = &log
			return nil
		})
		if err != nil {
			deliveryErrors = append(deliveryErrors, fmt.Errorf("deliver billing log outbox %d: %w", id, err))
		} else if attemptErr != nil {
			deliveryErrors = append(deliveryErrors, fmt.Errorf("deliver billing log outbox %d: %w", id, attemptErr))
		} else if deliveredLog != nil && common.DataExportEnabled {
			LogQuotaData(QuotaDataLogParams{
				UserID: deliveredLog.UserId, Username: deliveredLog.Username, ModelName: deliveredLog.ModelName,
				Quota: deliveredLog.Quota, CreatedAt: deliveredLog.CreatedAt,
				TokenUsed: deliveredLog.PromptTokens + deliveredLog.CompletionTokens,
				UseGroup:  deliveredLog.Group, TokenID: deliveredLog.TokenId,
				ChannelID: deliveredLog.ChannelId, NodeName: common.NodeName,
			})
		}
	}
	return delivered, errors.Join(deliveryErrors...)
}

func markBillingLogDeliveryFailure(tx *gorm.DB, outbox *BillingLogOutbox, deliveryErr error) error {
	now := common.GetTimestamp()
	if err := tx.Model(outbox).Updates(map[string]interface{}{
		"attempts": gorm.Expr("attempts + 1"), "available_at": now + 30,
		"last_error": deliveryErr.Error(), "updated_at": now,
	}).Error; err != nil {
		return errors.Join(deliveryErr, err)
	}
	return nil
}

func CleanupBillingLogOutbox(olderThanSeconds int64) (int64, error) {
	if olderThanSeconds <= 0 {
		return 0, errors.New("billing log cleanup age must be positive")
	}
	result := DB.Where("status = ? AND delivered_at < ?", BillingLogOutboxStatusDelivered, GetDBTimestamp()-olderThanSeconds).
		Delete(&BillingLogOutbox{})
	return result.RowsAffected, result.Error
}
