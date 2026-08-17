package service

import (
	"fmt"
	"net/http"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/logger"
	"github.com/QuantumNous/new-api/model"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/gin-gonic/gin"
)

const (
	BillingSourceWallet       = "wallet"
	BillingSourceSubscription = "subscription"
)

func MarkBillingDispatched(relayInfo *relaycommon.RelayInfo) error {
	if relayInfo == nil || relayInfo.Billing == nil {
		return nil
	}
	session, ok := relayInfo.Billing.(interface{ MarkDispatched() error })
	if !ok {
		return nil
	}
	return session.MarkDispatched()
}

func MarkBillingFailed(relayInfo *relaycommon.RelayInfo) error {
	if relayInfo == nil || relayInfo.Billing == nil {
		return nil
	}
	session, ok := relayInfo.Billing.(interface{ MarkFailed() error })
	if !ok {
		return nil
	}
	return session.MarkFailed()
}

// PreConsumeBilling 根据用户计费偏好创建 BillingSession 并执行预扣费。
// 会话存储在 relayInfo.Billing 上，供后续 Settle / Refund 使用。
func PreConsumeBilling(c *gin.Context, preConsumedQuota int, relayInfo *relaycommon.RelayInfo) *types.NewAPIError {
	if common.BillingLedgerEnabled && common.BatchUpdateEnabled {
		return types.NewError(
			fmt.Errorf("durable billing ledger cannot run with legacy batch quota updates"),
			types.ErrorCodeUpdateDataError,
			types.ErrOptionWithSkipRetry(),
		)
	}
	if relayInfo != nil && relayInfo.QuotaClamp != nil {
		return types.NewErrorWithStatusCode(
			relayInfo.QuotaClamp,
			types.ErrorCodeModelPriceError,
			http.StatusBadRequest,
			types.ErrOptionWithSkipRetry(),
		)
	}
	if preConsumedQuota < 0 {
		return types.NewErrorWithStatusCode(
			fmt.Errorf("pre-consume quota cannot be negative: %d", preConsumedQuota),
			types.ErrorCodeModelPriceError,
			http.StatusBadRequest,
			types.ErrOptionWithSkipRetry(),
		)
	}
	// A RelayInfo represents one request. Retry preparation may reach this
	// boundary more than once; an existing session already owns its reservation
	// and must not be replaced with a second pre-consume. A larger target only
	// reserves the difference through the same idempotent session.
	if relayInfo != nil && relayInfo.Billing != nil {
		if err := relayInfo.Billing.Reserve(preConsumedQuota); err != nil {
			return types.NewError(err, types.ErrorCodeUpdateDataError, types.ErrOptionWithSkipRetry())
		}
		relayInfo.FinalPreConsumedQuota = relayInfo.Billing.GetPreConsumedQuota()
		return nil
	}
	var session relaycommon.BillingSettler
	var apiErr *types.NewAPIError
	if useBillingLedger(relayInfo) {
		session, apiErr = NewLedgerBillingSession(c, relayInfo, preConsumedQuota)
	} else {
		session, apiErr = NewBillingSession(c, relayInfo, preConsumedQuota)
	}
	if apiErr != nil {
		return apiErr
	}
	relayInfo.Billing = session
	return nil
}

// ---------------------------------------------------------------------------
// SettleBilling — 后结算辅助函数
// ---------------------------------------------------------------------------

// SettleBilling 执行计费结算。如果 RelayInfo 上有 BillingSession 则通过 session 结算，
// 否则回退到旧的 PostConsumeQuota 路径（兼容按次计费等场景）。
func SettleBilling(ctx *gin.Context, relayInfo *relaycommon.RelayInfo, actualQuota int) error {
	if actualQuota < 0 {
		return fmt.Errorf("actual quota cannot be negative: %d", actualQuota)
	}
	if relayInfo == nil {
		return fmt.Errorf("relayInfo is nil")
	}
	if err := prepareVirtualCacheSettlement(ctx, relayInfo); err != nil {
		return err
	}
	if relayInfo.Billing != nil {
		preConsumed := relayInfo.Billing.GetPreConsumedQuota()
		delta := actualQuota - preConsumed

		if delta > 0 {
			logger.LogInfo(ctx, fmt.Sprintf("预扣费后补扣费：%s（实际消耗：%s，预扣费：%s）",
				logger.FormatQuota(delta),
				logger.FormatQuota(actualQuota),
				logger.FormatQuota(preConsumed),
			))
		} else if delta < 0 {
			logger.LogInfo(ctx, fmt.Sprintf("预扣费后返还扣费：%s（实际消耗：%s，预扣费：%s）",
				logger.FormatQuota(-delta),
				logger.FormatQuota(actualQuota),
				logger.FormatQuota(preConsumed),
			))
		} else {
			logger.LogInfo(ctx, fmt.Sprintf("预扣费与实际消耗一致，无需调整：%s（按次计费）",
				logger.FormatQuota(actualQuota),
			))
		}

		if err := relayInfo.Billing.Settle(actualQuota); err != nil {
			return err
		}

		// 发送额度通知（订阅计费使用订阅剩余额度）
		if actualQuota != 0 {
			if relayInfo.BillingSource == BillingSourceSubscription {
				checkAndSendSubscriptionQuotaNotify(relayInfo)
			} else {
				checkAndSendQuotaNotify(relayInfo, actualQuota-preConsumed, preConsumed)
			}
		}
		return nil
	}

	// 回退：无 BillingSession 时使用旧路径
	quotaDelta := actualQuota - relayInfo.FinalPreConsumedQuota
	if quotaDelta != 0 {
		return PostConsumeQuota(relayInfo, quotaDelta, relayInfo.FinalPreConsumedQuota, true)
	}
	return nil
}

func SettleBillingWithConsumeLog(ctx *gin.Context, relayInfo *relaycommon.RelayInfo, actualQuota int, recordUsage bool, params model.RecordConsumeLogParams) error {
	if ledger, ok := relayInfo.Billing.(*LedgerBillingSession); ok && common.LogConsumeEnabled {
		if err := prepareVirtualCacheSettlement(ctx, relayInfo); err != nil {
			return err
		}
		preConsumed := ledger.GetPreConsumedQuota()
		log := model.BuildConsumeLog(ctx, relayInfo.UserId, params)
		if err := ledger.SettleWithConsumeLog(actualQuota, relayInfo.ChannelId, recordUsage, log); err != nil {
			return err
		}
		if actualQuota != 0 {
			if relayInfo.BillingSource == BillingSourceSubscription {
				checkAndSendSubscriptionQuotaNotify(relayInfo)
			} else {
				checkAndSendQuotaNotify(relayInfo, actualQuota-preConsumed, preConsumed)
			}
		}
		return nil
	}
	if recordUsage {
		model.UpdateUserUsedQuotaAndRequestCount(relayInfo.UserId, actualQuota)
		model.UpdateChannelUsedQuota(relayInfo.ChannelId, actualQuota)
	}
	if err := SettleBilling(ctx, relayInfo, actualQuota); err != nil {
		return err
	}
	model.RecordConsumeLog(ctx, relayInfo.UserId, params)
	return nil
}

func SettleCanceledBillingAfterOutput(ctx *gin.Context, relayInfo *relaycommon.RelayInfo) error {
	if ctx == nil || relayInfo == nil {
		return fmt.Errorf("billing cancellation context and relayInfo are required")
	}
	actualQuota := relayInfo.FinalPreConsumedQuota
	if relayInfo.Billing != nil {
		actualQuota = relayInfo.Billing.GetPreConsumedQuota()
	}
	promptTokens := 0
	completionTokens := 0
	if attempt := relayInfo.CurrentRequestAttempt(); attempt != nil {
		promptTokens = attempt.PromptTokens
		completionTokens = attempt.CompletionTokens
	}
	useTimeSeconds := 0
	if !relayInfo.StartTime.IsZero() {
		useTimeSeconds = int(time.Since(relayInfo.StartTime).Seconds())
	}
	channelID := 0
	if relayInfo.ChannelMeta != nil {
		channelID = relayInfo.ChannelId
	}
	if ctx.GetString(common.RequestIdKey) == "" {
		ctx.Set(common.RequestIdKey, relayInfo.RequestId)
	}
	return SettleBillingWithConsumeLog(ctx, relayInfo, actualQuota, true, model.RecordConsumeLogParams{
		ChannelId: channelID, PromptTokens: promptTokens, CompletionTokens: completionTokens,
		ModelName: relayInfo.OriginModelName, TokenName: ctx.GetString("token_name"), Quota: actualQuota,
		Content: "client canceled after output started", TokenId: relayInfo.TokenId,
		UseTimeSeconds: useTimeSeconds, IsStream: relayInfo.IsStream,
		Group: relayInfo.UsingGroup, Other: map[string]any{"request_outcome": "canceled_after_output"},
	})
}
