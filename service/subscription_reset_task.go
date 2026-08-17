package service

import (
	"context"
	"fmt"
	"sync"
	"sync/atomic"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/logger"
	"github.com/QuantumNous/new-api/model"

	"github.com/bytedance/gopkg/util/gopool"
)

const (
	subscriptionResetTickInterval = 1 * time.Minute
	subscriptionResetBatchSize    = 300
	subscriptionCleanupInterval   = 30 * time.Minute
	subscriptionRecoveryGrace     = 15 * time.Minute
)

var (
	subscriptionResetOnce    sync.Once
	subscriptionResetRunning atomic.Bool
	subscriptionCleanupLast  atomic.Int64
)

func StartSubscriptionQuotaResetTask() {
	subscriptionResetOnce.Do(func() {
		if !common.IsMasterNode {
			return
		}
		gopool.Go(func() {
			logger.LogInfo(context.Background(), fmt.Sprintf("subscription quota reset task started: tick=%s", subscriptionResetTickInterval))
			ticker := time.NewTicker(subscriptionResetTickInterval)
			defer ticker.Stop()

			runSubscriptionQuotaResetOnce()
			for range ticker.C {
				runSubscriptionQuotaResetOnce()
			}
		})
	})
}

func runSubscriptionQuotaResetOnce() {
	if !subscriptionResetRunning.CompareAndSwap(false, true) {
		return
	}
	defer subscriptionResetRunning.Store(false)

	ctx := context.Background()
	if common.BillingLedgerEnabled {
		for {
			n, err := model.DeliverBillingLogOutbox(subscriptionResetBatchSize)
			if err != nil {
				logger.LogWarn(ctx, fmt.Sprintf("billing consume log delivery failed: %v", err))
				break
			}
			if n < subscriptionResetBatchSize {
				break
			}
		}
		for {
			n, err := model.RecoverStaleBillingReservations(
				model.GetDBTimestamp()-int64(subscriptionRecoveryGrace/time.Second),
				subscriptionResetBatchSize,
			)
			if err != nil {
				logger.LogWarn(ctx, fmt.Sprintf("billing ledger pre-dispatch recovery failed: %v", err))
				return
			}
			if n < subscriptionResetBatchSize {
				break
			}
		}
	}
	for {
		n, err := model.RecoverStaleSubscriptionPreConsumes(
			model.GetDBTimestamp()-int64(subscriptionRecoveryGrace/time.Second),
			subscriptionResetBatchSize,
		)
		if err != nil {
			logger.LogWarn(ctx, fmt.Sprintf("subscription pre-dispatch billing recovery failed: %v", err))
			return
		}
		if n < subscriptionResetBatchSize {
			break
		}
	}
	totalReset := 0
	totalExpired := 0
	for {
		n, err := model.ExpireDueSubscriptions(subscriptionResetBatchSize)
		if err != nil {
			logger.LogWarn(ctx, fmt.Sprintf("subscription expire task failed: %v", err))
			return
		}
		if n == 0 {
			break
		}
		totalExpired += n
		if n < subscriptionResetBatchSize {
			break
		}
	}
	for {
		n, err := model.ResetDueSubscriptions(subscriptionResetBatchSize)
		if err != nil {
			logger.LogWarn(ctx, fmt.Sprintf("subscription quota reset task failed: %v", err))
			return
		}
		if n == 0 {
			break
		}
		totalReset += n
		if n < subscriptionResetBatchSize {
			break
		}
	}
	lastCleanup := time.Unix(subscriptionCleanupLast.Load(), 0)
	if time.Since(lastCleanup) >= subscriptionCleanupInterval {
		_, subscriptionCleanupErr := model.CleanupSubscriptionPreConsumeRecords(7 * 24 * 3600)
		var ledgerCleanupErr error
		if common.BillingLedgerEnabled {
			_, ledgerCleanupErr = model.CleanupBillingLedgers(7 * 24 * 3600)
			if ledgerCleanupErr == nil {
				_, ledgerCleanupErr = model.CleanupBillingLogOutbox(7 * 24 * 3600)
			}
		}
		if subscriptionCleanupErr == nil && ledgerCleanupErr == nil {
			subscriptionCleanupLast.Store(time.Now().Unix())
		}
	}
	if common.DebugEnabled && (totalReset > 0 || totalExpired > 0) {
		logger.LogDebug(ctx, "subscription maintenance: reset_count=%d, expired_count=%d", totalReset, totalExpired)
	}
}
