package model

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/go-sql-driver/mysql"
	"github.com/jackc/pgx/v5/pgconn"
	"gorm.io/gorm"
)

const (
	BillingFundingWallet       = "wallet"
	BillingFundingSubscription = "subscription"

	BillingLedgerStatusReserved   = "reserved"
	BillingLedgerStatusDispatched = "dispatched"
	BillingLedgerStatusSettled    = "settled"
	BillingLedgerStatusRefunded   = "refunded"
)

var (
	ErrBillingLedgerConflict            = errors.New("billing ledger request conflict")
	ErrBillingLedgerInvalidState        = errors.New("billing ledger invalid state")
	ErrBillingLedgerInsufficient        = errors.New("billing ledger quota insufficient")
	ErrBillingLedgerFundingInsufficient = errors.New("billing ledger funding quota insufficient")
	ErrBillingLedgerTokenInsufficient   = errors.New("billing ledger token quota insufficient")
	ErrBillingLedgerAmountMismatch      = errors.New("billing ledger amount mismatch")
)

func billingFundingInsufficient() error {
	return errors.Join(ErrBillingLedgerInsufficient, ErrBillingLedgerFundingInsufficient)
}

func billingTokenInsufficient() error {
	return errors.Join(ErrBillingLedgerInsufficient, ErrBillingLedgerTokenInsufficient)
}

// BillingLedger is the durable current state for one billable request. Quota
// rows and this record are always changed in the same database transaction.
type BillingLedger struct {
	Id                       int    `json:"id"`
	RequestId                string `json:"request_id" gorm:"type:varchar(64);uniqueIndex"`
	UserId                   int    `json:"user_id" gorm:"index;not null"`
	TokenId                  int    `json:"token_id" gorm:"index;not null"`
	FundingSource            string `json:"funding_source" gorm:"type:varchar(32);not null"`
	UserSubscriptionId       int    `json:"user_subscription_id" gorm:"index;not null"`
	InitialReserved          int64  `json:"initial_reserved" gorm:"type:bigint;not null"`
	FundingReserved          int64  `json:"funding_reserved" gorm:"type:bigint;not null"`
	TokenReserved            int64  `json:"token_reserved" gorm:"type:bigint;not null"`
	ActualQuota              int64  `json:"actual_quota" gorm:"type:bigint;not null"`
	Playground               bool   `json:"playground" gorm:"not null"`
	TokenUnlimited           bool   `json:"token_unlimited" gorm:"not null"`
	CachePolicyRevision      string `json:"cache_policy_revision" gorm:"type:varchar(64)"`
	TokenizerRevision        string `json:"tokenizer_revision" gorm:"type:varchar(64)"`
	VirtualPrefixHash        string `json:"virtual_prefix_hash" gorm:"type:varchar(128);index"`
	VirtualCacheStatus       string `json:"virtual_cache_status" gorm:"type:varchar(16)"`
	VirtualCacheReadTokens   int64  `json:"virtual_cache_read_tokens" gorm:"type:bigint;not null"`
	VirtualCacheWriteTokens  int64  `json:"virtual_cache_write_tokens" gorm:"type:bigint;not null"`
	ProviderCacheReadTokens  int64  `json:"provider_cache_read_tokens" gorm:"type:bigint;not null"`
	ProviderCacheWriteTokens int64  `json:"provider_cache_write_tokens" gorm:"type:bigint;not null"`
	Status                   string `json:"status" gorm:"type:varchar(32);index:idx_billing_ledger_recovery,priority:1;not null"`
	CreatedAt                int64  `json:"created_at" gorm:"type:bigint;not null"`
	UpdatedAt                int64  `json:"updated_at" gorm:"type:bigint;index:idx_billing_ledger_recovery,priority:2;not null"`
}

type BillingCacheEvidence struct {
	CachePolicyRevision      string
	TokenizerRevision        string
	VirtualPrefixHash        string
	VirtualCacheStatus       string
	VirtualCacheReadTokens   int64
	VirtualCacheWriteTokens  int64
	ProviderCacheReadTokens  int64
	ProviderCacheWriteTokens int64
}

func RecordBillingCacheEvidence(requestID string, evidence BillingCacheEvidence) error {
	if strings.TrimSpace(requestID) == "" || len(requestID) > 64 {
		return ErrBillingLedgerConflict
	}
	if evidence.VirtualCacheReadTokens < 0 || evidence.VirtualCacheWriteTokens < 0 || evidence.ProviderCacheReadTokens < 0 || evidence.ProviderCacheWriteTokens < 0 {
		return ErrBillingLedgerAmountMismatch
	}
	return billingLedgerTransaction(func(tx *gorm.DB) error {
		ledger, err := lockBillingLedger(tx, requestID)
		if err != nil {
			return err
		}
		if ledger.Status == BillingLedgerStatusSettled {
			if billingCacheEvidenceMatches(*ledger, evidence) {
				return nil
			}
			return fmt.Errorf("record cache evidence: %w", ErrBillingLedgerConflict)
		}
		if ledger.Status != BillingLedgerStatusReserved && ledger.Status != BillingLedgerStatusDispatched {
			return fmt.Errorf("record cache evidence: %w", ErrBillingLedgerInvalidState)
		}
		ledger.CachePolicyRevision = strings.TrimSpace(evidence.CachePolicyRevision)
		ledger.TokenizerRevision = strings.TrimSpace(evidence.TokenizerRevision)
		ledger.VirtualPrefixHash = strings.TrimSpace(evidence.VirtualPrefixHash)
		ledger.VirtualCacheStatus = strings.TrimSpace(evidence.VirtualCacheStatus)
		ledger.VirtualCacheReadTokens = evidence.VirtualCacheReadTokens
		ledger.VirtualCacheWriteTokens = evidence.VirtualCacheWriteTokens
		ledger.ProviderCacheReadTokens = evidence.ProviderCacheReadTokens
		ledger.ProviderCacheWriteTokens = evidence.ProviderCacheWriteTokens
		return tx.Save(ledger).Error
	})
}

func billingCacheEvidenceMatches(ledger BillingLedger, evidence BillingCacheEvidence) bool {
	return ledger.CachePolicyRevision == strings.TrimSpace(evidence.CachePolicyRevision) &&
		ledger.TokenizerRevision == strings.TrimSpace(evidence.TokenizerRevision) &&
		ledger.VirtualPrefixHash == strings.TrimSpace(evidence.VirtualPrefixHash) &&
		ledger.VirtualCacheStatus == strings.TrimSpace(evidence.VirtualCacheStatus) &&
		ledger.VirtualCacheReadTokens == evidence.VirtualCacheReadTokens &&
		ledger.VirtualCacheWriteTokens == evidence.VirtualCacheWriteTokens &&
		ledger.ProviderCacheReadTokens == evidence.ProviderCacheReadTokens &&
		ledger.ProviderCacheWriteTokens == evidence.ProviderCacheWriteTokens
}

type BillingRequestEvidence struct {
	RequestId     string
	ActualQuota   int64
	FundingSource string
	Status        string
}

func GetBillingRequestEvidence(ctx context.Context, requestIds []string) ([]BillingRequestEvidence, error) {
	unique := validUniqueRequestIDs(requestIds)
	rows := make([]BillingRequestEvidence, 0)
	for start := 0; start < len(unique); start += requestEvidenceBatchSize {
		end := min(start+requestEvidenceBatchSize, len(unique))
		var batch []BillingRequestEvidence
		if err := DB.WithContext(ctx).Model(&BillingLedger{}).
			Select("request_id, actual_quota, funding_source, status").
			Where("request_id IN ?", unique[start:end]).Find(&batch).Error; err != nil {
			return nil, err
		}
		rows = append(rows, batch...)
	}
	return rows, nil
}

func validUniqueRequestIDs(requestIds []string) []string {
	unique := make([]string, 0, len(requestIds))
	seen := make(map[string]struct{}, len(requestIds))
	for _, requestId := range requestIds {
		requestId = strings.TrimSpace(requestId)
		if requestId == "" || len(requestId) > 64 {
			continue
		}
		if _, exists := seen[requestId]; exists {
			continue
		}
		seen[requestId] = struct{}{}
		unique = append(unique, requestId)
	}
	return unique
}

func (l *BillingLedger) BeforeCreate(*gorm.DB) error {
	now := common.GetTimestamp()
	l.CreatedAt = now
	l.UpdatedAt = now
	return nil
}

func (l *BillingLedger) BeforeUpdate(*gorm.DB) error {
	l.UpdatedAt = common.GetTimestamp()
	return nil
}

type BillingReserveParams struct {
	RequestId          string
	UserId             int
	TokenId            int
	FundingSource      string
	UserSubscriptionId int
	Amount             int64
	Playground         bool
	TokenUnlimited     bool
}

func CreateBillingReservation(params BillingReserveParams) (*BillingLedger, error) {
	if err := validateBillingReserveParams(params); err != nil {
		return nil, err
	}
	// Replays are read-only. They must remain available when Redis is down and
	// may observe a reservation that has since been extended or completed.
	if existing, err := getBillingLedger(params.RequestId); err == nil {
		if billingReservationIdentityMatches(*existing, params) && existing.InitialReserved == params.Amount {
			return existing, nil
		}
		return nil, ErrBillingLedgerConflict
	} else if !errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, err
	}
	if err := prepareBillingCacheFences(params.UserId, params.TokenId, params.Playground); err != nil {
		return nil, err
	}
	subscriptionNow := int64(0)
	if params.FundingSource == BillingFundingSubscription && params.UserSubscriptionId == 0 {
		subscriptionNow = GetDBTimestamp()
	}
	var created BillingLedger
	err := billingLedgerTransaction(func(tx *gorm.DB) error {
		var existing BillingLedger
		err := lockForUpdate(tx).Where("request_id = ?", params.RequestId).First(&existing).Error
		if err == nil {
			if !billingReservationIdentityMatches(existing, params) || existing.InitialReserved != params.Amount {
				return ErrBillingLedgerConflict
			}
			created = existing
			return nil
		}
		if !errors.Is(err, gorm.ErrRecordNotFound) {
			return err
		}
		subscriptionId := params.UserSubscriptionId
		if params.FundingSource == BillingFundingSubscription && subscriptionId == 0 {
			subscriptionId, err = selectBillingSubscriptionTx(tx, params.UserId, params.Amount, subscriptionNow)
			if err != nil {
				return err
			}
		}
		if err := applyBillingFundingDelta(tx, params.FundingSource, params.UserId, subscriptionId, params.Amount, false); err != nil {
			return err
		}
		tokenReserved := params.Amount
		if params.Playground {
			tokenReserved = 0
		} else if err := applyBillingTokenDelta(tx, params.TokenId, params.Amount, params.TokenUnlimited); err != nil {
			return err
		}
		created = BillingLedger{
			RequestId: params.RequestId, UserId: params.UserId, TokenId: params.TokenId,
			FundingSource: params.FundingSource, UserSubscriptionId: subscriptionId,
			InitialReserved: params.Amount, FundingReserved: params.Amount, TokenReserved: tokenReserved,
			Playground: params.Playground, TokenUnlimited: params.TokenUnlimited,
			Status: BillingLedgerStatusReserved,
		}
		return tx.Create(&created).Error
	})
	if err == nil {
		return &created, nil
	}
	// A concurrent creator may win the unique request_id race. Its transaction
	// is authoritative; this transaction has rolled back all quota mutations.
	var existing BillingLedger
	if loadErr := DB.Where("request_id = ?", params.RequestId).First(&existing).Error; loadErr == nil {
		if billingReservationIdentityMatches(existing, params) && existing.InitialReserved == params.Amount {
			return &existing, nil
		}
		return nil, ErrBillingLedgerConflict
	}
	return nil, fmt.Errorf("create billing reservation: %w", err)
}

func ExtendBillingReservation(requestId string, targetQuota int64) error {
	if err := validateBillingAmount(targetQuota); err != nil {
		return err
	}
	ledger, err := getBillingLedger(requestId)
	if err != nil {
		return err
	}
	if err := prepareBillingCacheFences(ledger.UserId, ledger.TokenId, ledger.Playground); err != nil {
		return err
	}
	return billingLedgerTransaction(func(tx *gorm.DB) error {
		locked, err := lockBillingLedger(tx, requestId)
		if err != nil {
			return err
		}
		if locked.Status != BillingLedgerStatusReserved {
			return fmt.Errorf("extend billing reservation: %w: %s", ErrBillingLedgerInvalidState, locked.Status)
		}
		if targetQuota <= locked.FundingReserved {
			return nil
		}
		delta := targetQuota - locked.FundingReserved
		if err := applyBillingFundingDelta(tx, locked.FundingSource, locked.UserId, locked.UserSubscriptionId, delta, false); err != nil {
			return err
		}
		if !locked.Playground {
			if err := applyBillingTokenDelta(tx, locked.TokenId, delta, locked.TokenUnlimited); err != nil {
				return err
			}
			locked.TokenReserved += delta
		}
		locked.FundingReserved = targetQuota
		return tx.Save(locked).Error
	})
}

func MarkBillingLedgerDispatched(requestId string) error {
	return transitionBillingLedger(requestId, BillingLedgerStatusReserved, BillingLedgerStatusDispatched)
}

func MarkBillingLedgerKnownFailure(requestId string) error {
	return transitionBillingLedger(requestId, BillingLedgerStatusDispatched, BillingLedgerStatusReserved)
}

func SettleBillingLedger(requestId string, actualQuota int64) error {
	return settleBillingLedger(requestId, actualQuota, nil)
}

func settleBillingLedger(requestId string, actualQuota int64, after func(*gorm.DB, bool) error) error {
	if err := validateBillingAmount(actualQuota); err != nil {
		return err
	}
	ledger, err := getBillingLedger(requestId)
	if err != nil {
		return err
	}
	if ledger.Status == BillingLedgerStatusSettled {
		if ledger.ActualQuota != actualQuota {
			return ErrBillingLedgerAmountMismatch
		}
		if after == nil {
			return nil
		}
		return billingLedgerTransaction(func(tx *gorm.DB) error {
			locked, err := lockBillingLedger(tx, requestId)
			if err != nil {
				return err
			}
			if locked.Status != BillingLedgerStatusSettled || locked.ActualQuota != actualQuota {
				return ErrBillingLedgerAmountMismatch
			}
			return after(tx, false)
		})
	}
	if err := prepareBillingCacheFences(ledger.UserId, ledger.TokenId, ledger.Playground); err != nil {
		return err
	}
	return billingLedgerTransaction(func(tx *gorm.DB) error {
		locked, err := lockBillingLedger(tx, requestId)
		if err != nil {
			return err
		}
		if locked.Status == BillingLedgerStatusSettled {
			if locked.ActualQuota != actualQuota {
				return ErrBillingLedgerAmountMismatch
			}
			if after != nil {
				return after(tx, false)
			}
			return nil
		}
		if locked.Status != BillingLedgerStatusDispatched {
			return fmt.Errorf("settle billing ledger: %w: %s", ErrBillingLedgerInvalidState, locked.Status)
		}
		fundingDelta := actualQuota - locked.FundingReserved
		if err := applyBillingFundingDelta(tx, locked.FundingSource, locked.UserId, locked.UserSubscriptionId, fundingDelta, true); err != nil {
			return err
		}
		tokenTarget := actualQuota
		if locked.Playground {
			tokenTarget = 0
		}
		if err := applyBillingTokenDelta(tx, locked.TokenId, tokenTarget-locked.TokenReserved, locked.TokenUnlimited); err != nil {
			return err
		}
		locked.ActualQuota = actualQuota
		locked.Status = BillingLedgerStatusSettled
		if err := tx.Save(locked).Error; err != nil {
			return err
		}
		if after != nil {
			return after(tx, true)
		}
		return nil
	})
}

func RefundBillingReservation(requestId string) error {
	ledger, err := getBillingLedger(requestId)
	if err != nil {
		return err
	}
	if ledger.Status == BillingLedgerStatusRefunded {
		return nil
	}
	if err := prepareBillingCacheFences(ledger.UserId, ledger.TokenId, ledger.Playground); err != nil {
		return err
	}
	return billingLedgerTransaction(func(tx *gorm.DB) error {
		locked, err := lockBillingLedger(tx, requestId)
		if err != nil {
			return err
		}
		if locked.Status == BillingLedgerStatusRefunded {
			return nil
		}
		if locked.Status != BillingLedgerStatusReserved {
			return fmt.Errorf("refund billing reservation: %w: %s", ErrBillingLedgerInvalidState, locked.Status)
		}
		if err := applyBillingFundingDelta(tx, locked.FundingSource, locked.UserId, locked.UserSubscriptionId, -locked.FundingReserved, true); err != nil {
			return err
		}
		if err := applyBillingTokenDelta(tx, locked.TokenId, -locked.TokenReserved, locked.TokenUnlimited); err != nil {
			return err
		}
		locked.Status = BillingLedgerStatusRefunded
		return tx.Save(locked).Error
	})
}

func RecoverStaleBillingReservations(cutoff int64, limit int) (int, error) {
	if cutoff <= 0 || limit <= 0 {
		return 0, errors.New("invalid billing recovery boundary")
	}
	var requestIds []string
	if err := DB.Model(&BillingLedger{}).
		Where("status = ? AND updated_at <= ?", BillingLedgerStatusReserved, cutoff).
		Order("updated_at ASC, id ASC").Limit(limit).Pluck("request_id", &requestIds).Error; err != nil {
		return 0, err
	}
	recovered := 0
	var recoveryErrors []error
	for _, requestId := range requestIds {
		if err := RefundBillingReservation(requestId); err != nil {
			recoveryErrors = append(recoveryErrors, fmt.Errorf("recover %s: %w", requestId, err))
			continue
		}
		recovered++
	}
	return recovered, errors.Join(recoveryErrors...)
}

func CleanupBillingLedgers(olderThanSeconds int64) (int64, error) {
	if olderThanSeconds <= 0 {
		return 0, errors.New("billing cleanup age must be positive")
	}
	cutoff := GetDBTimestamp() - olderThanSeconds
	result := DB.Where("updated_at < ? AND status IN ?", cutoff, []string{
		BillingLedgerStatusSettled, BillingLedgerStatusRefunded,
	}).Delete(&BillingLedger{})
	return result.RowsAffected, result.Error
}

func transitionBillingLedger(requestId, from, to string) error {
	if strings.TrimSpace(requestId) == "" {
		return errors.New("request id is empty")
	}
	result := DB.Model(&BillingLedger{}).
		Where("request_id = ? AND status = ?", requestId, from).
		Updates(map[string]interface{}{"status": to, "updated_at": common.GetTimestamp()})
	if result.Error != nil {
		return result.Error
	}
	if result.RowsAffected == 1 {
		return nil
	}
	ledger, err := getBillingLedger(requestId)
	if err != nil {
		return err
	}
	if ledger.Status == to {
		return nil
	}
	return fmt.Errorf("billing ledger transition %s to %s: %w: %s", from, to, ErrBillingLedgerInvalidState, ledger.Status)
}

func lockBillingLedger(tx *gorm.DB, requestId string) (*BillingLedger, error) {
	if strings.TrimSpace(requestId) == "" {
		return nil, errors.New("request id is empty")
	}
	var ledger BillingLedger
	if err := lockForUpdate(tx).Where("request_id = ?", requestId).First(&ledger).Error; err != nil {
		return nil, err
	}
	return &ledger, nil
}

func getBillingLedger(requestId string) (*BillingLedger, error) {
	if strings.TrimSpace(requestId) == "" {
		return nil, errors.New("request id is empty")
	}
	var ledger BillingLedger
	if err := DB.Where("request_id = ?", requestId).First(&ledger).Error; err != nil {
		return nil, err
	}
	return &ledger, nil
}

func validateBillingReserveParams(params BillingReserveParams) error {
	if strings.TrimSpace(params.RequestId) == "" || len(params.RequestId) > 64 {
		return errors.New("invalid billing request id")
	}
	if params.UserId <= 0 {
		return errors.New("invalid billing user id")
	}
	if err := validateBillingAmount(params.Amount); err != nil {
		return err
	}
	if params.FundingSource == BillingFundingWallet {
		if params.UserSubscriptionId != 0 {
			return errors.New("wallet billing cannot reference subscription")
		}
	} else if params.FundingSource == BillingFundingSubscription {
		if params.UserSubscriptionId < 0 {
			return errors.New("invalid billing subscription id")
		}
	} else {
		return errors.New("invalid billing funding source")
	}
	if !params.Playground && params.TokenId <= 0 {
		return errors.New("billing token id is required")
	}
	return nil
}

func validateBillingAmount(amount int64) error {
	if amount < 0 || amount > int64(common.MaxQuota) {
		return fmt.Errorf("billing amount out of range: %d", amount)
	}
	return nil
}

func billingReservationIdentityMatches(ledger BillingLedger, params BillingReserveParams) bool {
	subscriptionMatches := ledger.UserSubscriptionId == params.UserSubscriptionId
	if params.FundingSource == BillingFundingSubscription && params.UserSubscriptionId == 0 {
		subscriptionMatches = ledger.UserSubscriptionId > 0
	}
	return ledger.RequestId == params.RequestId && ledger.UserId == params.UserId &&
		ledger.TokenId == params.TokenId && ledger.FundingSource == params.FundingSource &&
		subscriptionMatches &&
		ledger.Playground == params.Playground && ledger.TokenUnlimited == params.TokenUnlimited
}

type BillingSubscriptionSnapshot struct {
	AmountTotal int64
	AmountUsed  int64
	PlanId      int
	PlanTitle   string
}

func GetBillingSubscriptionSnapshot(subscriptionId int) (*BillingSubscriptionSnapshot, error) {
	if subscriptionId <= 0 {
		return nil, errors.New("invalid billing subscription id")
	}
	var subscription UserSubscription
	if err := DB.Where("id = ?", subscriptionId).First(&subscription).Error; err != nil {
		return nil, err
	}
	plan, err := getSubscriptionPlanByIdTx(nil, subscription.PlanId)
	if err != nil {
		return nil, err
	}
	return &BillingSubscriptionSnapshot{
		AmountTotal: subscription.AmountTotal,
		AmountUsed:  subscription.AmountUsed,
		PlanId:      subscription.PlanId,
		PlanTitle:   plan.Title,
	}, nil
}

func selectBillingSubscriptionTx(tx *gorm.DB, userId int, amount, now int64) (int, error) {
	var subscriptions []UserSubscription
	if err := lockForUpdate(tx).
		Where("user_id = ? AND status = ? AND end_time > ?", userId, "active", now).
		Order("end_time asc, id asc").
		Find(&subscriptions).Error; err != nil {
		return 0, err
	}
	if len(subscriptions) == 0 {
		return 0, billingFundingInsufficient()
	}
	for _, candidate := range subscriptions {
		subscription := candidate
		plan, err := getSubscriptionPlanByIdTx(tx, subscription.PlanId)
		if err != nil {
			return 0, err
		}
		if err := maybeResetUserSubscriptionWithPlanTx(tx, &subscription, plan, now); err != nil {
			return 0, err
		}
		if subscription.AmountTotal == 0 || subscription.AmountTotal-subscription.AmountUsed >= amount {
			return subscription.Id, nil
		}
	}
	return 0, billingFundingInsufficient()
}

// applyBillingFundingDelta applies a positive charge or negative refund while
// preserving exact accounting. It deliberately bypasses batch-update queues.
func applyBillingFundingDelta(tx *gorm.DB, source string, userId, subscriptionId int, delta int64, allowWalletDebt bool) error {
	if delta == 0 {
		return nil
	}
	switch source {
	case BillingFundingWallet:
		var user User
		if err := lockForUpdate(tx).Select("id", "quota").First(&user, userId).Error; err != nil {
			return err
		}
		if delta > 0 && !allowWalletDebt && int64(user.Quota) < delta {
			return billingFundingInsufficient()
		}
		newQuota := int64(user.Quota) - delta
		// Initial/extend reservations are bounded by the caller before dispatch;
		// settlement preserves the existing wallet behavior that records debt.
		if newQuota < -int64(common.MaxQuota) || newQuota > int64(common.MaxQuota) {
			return billingFundingInsufficient()
		}
		return tx.Model(&User{}).Where("id = ?", userId).Update("quota", int(newQuota)).Error
	case BillingFundingSubscription:
		var subscription UserSubscription
		if err := lockForUpdate(tx).First(&subscription, subscriptionId).Error; err != nil {
			return err
		}
		if subscription.UserId != userId {
			return ErrBillingLedgerConflict
		}
		newUsed := subscription.AmountUsed + delta
		if newUsed < 0 || (subscription.AmountTotal > 0 && newUsed > subscription.AmountTotal) {
			return billingFundingInsufficient()
		}
		return tx.Model(&UserSubscription{}).Where("id = ?", subscriptionId).Update("amount_used", newUsed).Error
	default:
		return errors.New("invalid billing funding source")
	}
}

func applyBillingTokenDelta(tx *gorm.DB, tokenId int, delta int64, unlimited bool) error {
	if delta == 0 {
		return nil
	}
	if tokenId <= 0 {
		return errors.New("invalid billing token id")
	}
	var token Token
	if err := lockForUpdate(tx).Select("id", "remain_quota", "used_quota").First(&token, tokenId).Error; err != nil {
		return err
	}
	newRemain := int64(token.RemainQuota) - delta
	newUsed := int64(token.UsedQuota) + delta
	if newUsed < 0 || newUsed > int64(common.MaxQuota) || newRemain > int64(common.MaxQuota) {
		return billingTokenInsufficient()
	}
	if !unlimited && newRemain < 0 {
		return billingTokenInsufficient()
	}
	if newRemain < -int64(common.MaxQuota) {
		return billingTokenInsufficient()
	}
	return tx.Model(&Token{}).Where("id = ?", tokenId).Updates(map[string]interface{}{
		"remain_quota": int(newRemain), "used_quota": int(newUsed), "accessed_time": common.GetTimestamp(),
	}).Error
}

func prepareBillingCacheFences(userId, tokenId int, playground bool) error {
	if !common.RedisEnabled {
		return nil
	}
	if err := invalidateUserQuotaCacheForMutation(userId); err != nil {
		return fmt.Errorf("fence billing user quota cache: %w", err)
	}
	if playground {
		return nil
	}
	var token Token
	if err := DB.Select("id", commonKeyCol).First(&token, tokenId).Error; err != nil {
		return err
	}
	if err := invalidateTokenCacheForMutation(token.Key); err != nil {
		return fmt.Errorf("fence billing token quota cache: %w", err)
	}
	return nil
}

// Retry the complete transaction so all predicates and balances are re-read.
// SQLite has no SELECT FOR UPDATE and may return SQLITE_BUSY. MySQL/PostgreSQL
// can abort one participant in a valid concurrent lock race with a deadlock or
// serialization error; those errors explicitly require retrying the transaction.
func billingLedgerTransaction(fn func(*gorm.DB) error) error {
	maxAttempts := 5
	if common.UsingMainDatabase(common.DatabaseTypeSQLite) {
		// SQLite deferred transactions can fail immediately while upgrading a
		// read snapshot to the single writer lock. The busy timeout does not wait
		// for that deadlock-avoidance path, so allow the writers to queue through
		// bounded whole-transaction retries.
		maxAttempts = 32
	}
	for attempt := 0; ; attempt++ {
		err := DB.Transaction(fn)
		if err == nil || !isRetryableBillingTransactionError(err) || attempt == maxAttempts-1 {
			return err
		}
		delay := attempt + 1
		if delay > 10 {
			delay = 10
		}
		time.Sleep(time.Duration(delay) * time.Millisecond)
	}
}

func isRetryableBillingTransactionError(err error) bool {
	if err == nil {
		return false
	}
	if common.UsingMainDatabase(common.DatabaseTypeMySQL) {
		var mysqlError *mysql.MySQLError
		return errors.As(err, &mysqlError) && (mysqlError.Number == 1213 || mysqlError.Number == 1205)
	}
	if common.UsingMainDatabase(common.DatabaseTypePostgreSQL) {
		var postgresError *pgconn.PgError
		return errors.As(err, &postgresError) && (postgresError.Code == "40001" || postgresError.Code == "40P01")
	}
	if !common.UsingMainDatabase(common.DatabaseTypeSQLite) {
		return false
	}
	message := strings.ToLower(err.Error())
	return strings.Contains(message, "sqlite_busy") || strings.Contains(message, "database is locked")
}
