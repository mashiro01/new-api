package service

import (
	"errors"
	"fmt"
	"net/http"
	"sync"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/logger"
	"github.com/QuantumNous/new-api/model"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/gin-gonic/gin"
)

// LedgerBillingSession adapts the durable model ledger to the existing relay
// billing lifecycle. It is used only for synchronous relay formats.
type LedgerBillingSession struct {
	relayInfo        *relaycommon.RelayInfo
	requestId        string
	preConsumedQuota int
	fundingSource    string
	trusted          bool
	settled          bool
	refunded         bool
	mu               sync.Mutex
}

func useBillingLedger(relayInfo *relaycommon.RelayInfo) bool {
	if !common.BillingLedgerEnabled || relayInfo == nil || relayInfo.ForcePreConsume || relayInfo.IsChannelTest {
		return false
	}
	return relayInfo.RelayFormat != types.RelayFormatTask &&
		relayInfo.RelayFormat != types.RelayFormatOpenAIRealtime &&
		relayInfo.RelayFormat != types.RelayFormatMjProxy
}

func NewLedgerBillingSession(c *gin.Context, relayInfo *relaycommon.RelayInfo, preConsumedQuota int) (*LedgerBillingSession, *types.NewAPIError) {
	if relayInfo == nil {
		return nil, types.NewError(errors.New("relayInfo is nil"), types.ErrorCodeInvalidRequest, types.ErrOptionWithSkipRetry())
	}
	if relayInfo.RequestId == "" {
		return nil, types.NewError(errors.New("billing request id is empty"), types.ErrorCodeInvalidRequest, types.ErrOptionWithSkipRetry())
	}

	tryWallet := func() (*LedgerBillingSession, *types.NewAPIError) {
		userQuota, err := model.GetUserQuota(relayInfo.UserId, false)
		if err != nil {
			return nil, types.NewError(err, types.ErrorCodeQueryDataError, types.ErrOptionWithSkipRetry())
		}
		if userQuota <= 0 {
			return nil, insufficientLedgerFundingError(userQuota, preConsumedQuota)
		}
		relayInfo.UserQuota = userQuota
		effectiveQuota := preConsumedQuota
		trusted := shouldTrustBilling(c, relayInfo, BillingSourceWallet)
		if trusted {
			effectiveQuota = 0
		} else if userQuota-preConsumedQuota < 0 {
			return nil, insufficientLedgerFundingError(userQuota, preConsumedQuota)
		}
		return createLedgerBillingSession(relayInfo, BillingSourceWallet, effectiveQuota, trusted)
	}

	trySubscription := func() (*LedgerBillingSession, *types.NewAPIError) {
		effectiveQuota := preConsumedQuota
		if effectiveQuota <= 0 {
			effectiveQuota = 1
		}
		return createLedgerBillingSession(relayInfo, BillingSourceSubscription, effectiveQuota, false)
	}

	pref := common.NormalizeBillingPreference(relayInfo.UserSetting.BillingPreference)
	switch pref {
	case "subscription_only":
		return trySubscription()
	case "wallet_only":
		return tryWallet()
	case "wallet_first":
		session, apiErr := tryWallet()
		if apiErr != nil && apiErr.GetErrorCode() == types.ErrorCodeInsufficientUserQuota {
			return trySubscription()
		}
		return session, apiErr
	case "subscription_first":
		fallthrough
	default:
		hasSubscription, err := model.HasActiveUserSubscription(relayInfo.UserId)
		if err != nil {
			return nil, types.NewError(err, types.ErrorCodeQueryDataError, types.ErrOptionWithSkipRetry())
		}
		if !hasSubscription {
			return tryWallet()
		}
		session, apiErr := trySubscription()
		if apiErr == nil || apiErr.GetErrorCode() != types.ErrorCodeInsufficientUserQuota {
			return session, apiErr
		}
		allowWallet, err := model.UserActiveSubscriptionsAllowWalletOverflow(relayInfo.UserId)
		if err != nil {
			return nil, types.NewError(err, types.ErrorCodeQueryDataError, types.ErrOptionWithSkipRetry())
		}
		if !allowWallet {
			return nil, apiErr
		}
		return tryWallet()
	}
}

func createLedgerBillingSession(relayInfo *relaycommon.RelayInfo, fundingSource string, amount int, trusted bool) (*LedgerBillingSession, *types.NewAPIError) {
	ledger, err := model.CreateBillingReservation(model.BillingReserveParams{
		RequestId:      relayInfo.RequestId,
		UserId:         relayInfo.UserId,
		TokenId:        relayInfo.TokenId,
		FundingSource:  fundingSource,
		Amount:         int64(amount),
		Playground:     relayInfo.IsPlayground,
		TokenUnlimited: relayInfo.TokenUnlimited,
	})
	if err != nil {
		if errors.Is(err, model.ErrBillingLedgerTokenInsufficient) {
			return nil, types.NewErrorWithStatusCode(err, types.ErrorCodePreConsumeTokenQuotaFailed, http.StatusForbidden,
				types.ErrOptionWithSkipRetry(), types.ErrOptionWithNoRecordErrorLog())
		}
		if errors.Is(err, model.ErrBillingLedgerFundingInsufficient) {
			return nil, types.NewErrorWithStatusCode(err, types.ErrorCodeInsufficientUserQuota, http.StatusForbidden,
				types.ErrOptionWithSkipRetry(), types.ErrOptionWithNoRecordErrorLog())
		}
		return nil, types.NewError(err, types.ErrorCodeUpdateDataError, types.ErrOptionWithSkipRetry())
	}
	session := &LedgerBillingSession{
		relayInfo: relayInfo, requestId: ledger.RequestId, preConsumedQuota: int(ledger.FundingReserved),
		fundingSource: ledger.FundingSource, trusted: trusted,
		settled:  ledger.Status == model.BillingLedgerStatusSettled,
		refunded: ledger.Status == model.BillingLedgerStatusRefunded,
	}
	session.syncRelayInfo(ledger)
	return session, nil
}

func insufficientLedgerFundingError(userQuota, required int) *types.NewAPIError {
	return types.NewErrorWithStatusCode(
		fmt.Errorf("预扣费额度失败, 用户剩余额度: %s, 需要预扣费额度: %s", logger.FormatQuota(userQuota), logger.FormatQuota(required)),
		types.ErrorCodeInsufficientUserQuota, http.StatusForbidden,
		types.ErrOptionWithSkipRetry(), types.ErrOptionWithNoRecordErrorLog(),
	)
}

func (s *LedgerBillingSession) MarkDispatched() error {
	return model.MarkBillingLedgerDispatched(s.requestId)
}

func (s *LedgerBillingSession) MarkFailed() error {
	return model.MarkBillingLedgerKnownFailure(s.requestId)
}

func (s *LedgerBillingSession) Settle(actualQuota int) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.settled {
		return model.SettleBillingLedger(s.requestId, int64(actualQuota))
	}
	if s.refunded {
		return model.ErrBillingLedgerInvalidState
	}
	if err := model.SettleBillingLedger(s.requestId, int64(actualQuota)); err != nil {
		return err
	}
	s.relayInfo.SubscriptionPostDelta = int64(actualQuota - s.preConsumedQuota)
	s.settled = true
	return nil
}

func (s *LedgerBillingSession) SettleWithConsumeLog(actualQuota int, channelId int, recordUsage bool, log *model.Log) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.refunded {
		return model.ErrBillingLedgerInvalidState
	}
	if err := model.SettleBillingLedgerWithConsumeLog(s.requestId, int64(actualQuota), channelId, recordUsage, log); err != nil {
		return err
	}
	s.relayInfo.SubscriptionPostDelta = int64(actualQuota - s.preConsumedQuota)
	s.settled = true
	if _, err := model.DeliverBillingLogOutbox(1); err != nil {
		common.SysLog("billing consume log remains pending for retry: " + err.Error())
	}
	return nil
}

func (s *LedgerBillingSession) Refund(c *gin.Context) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.settled || s.refunded {
		return
	}
	if err := model.RefundBillingReservation(s.requestId); err != nil {
		common.SysLog("error refunding billing ledger reservation: " + err.Error())
		return
	}
	s.refunded = true
	logger.LogInfo(c, fmt.Sprintf("用户 %d 请求失败, 已返还 durable 预扣费（quota=%s, funding=%s）",
		s.relayInfo.UserId, logger.FormatQuota(s.preConsumedQuota), s.fundingSource))
}

func (s *LedgerBillingSession) NeedsRefund() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return !s.settled && !s.refunded
}

func (s *LedgerBillingSession) GetPreConsumedQuota() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.preConsumedQuota
}

func (s *LedgerBillingSession) Reserve(targetQuota int) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.settled || s.refunded || s.trusted || targetQuota <= s.preConsumedQuota {
		return nil
	}
	if err := model.ExtendBillingReservation(s.requestId, int64(targetQuota)); err != nil {
		return err
	}
	s.preConsumedQuota = targetQuota
	s.relayInfo.FinalPreConsumedQuota = targetQuota
	if s.fundingSource == BillingSourceSubscription {
		s.relayInfo.SubscriptionPreConsumed = int64(targetQuota)
		s.refreshSubscriptionSnapshot()
	}
	return nil
}

func (s *LedgerBillingSession) syncRelayInfo(ledger *model.BillingLedger) {
	s.relayInfo.FinalPreConsumedQuota = int(ledger.FundingReserved)
	s.relayInfo.BillingSource = ledger.FundingSource
	s.relayInfo.SubscriptionId = ledger.UserSubscriptionId
	if ledger.FundingSource != BillingSourceSubscription {
		s.relayInfo.SubscriptionPreConsumed = 0
		return
	}
	s.relayInfo.SubscriptionPreConsumed = ledger.FundingReserved
	s.relayInfo.SubscriptionPostDelta = 0
	s.refreshSubscriptionSnapshot()
}

func (s *LedgerBillingSession) refreshSubscriptionSnapshot() {
	snapshot, err := model.GetBillingSubscriptionSnapshot(s.relayInfo.SubscriptionId)
	if err != nil {
		common.SysLog("error loading billing subscription snapshot: " + err.Error())
		return
	}
	s.relayInfo.SubscriptionAmountTotal = snapshot.AmountTotal
	s.relayInfo.SubscriptionAmountUsedAfterPreConsume = snapshot.AmountUsed
	s.relayInfo.SubscriptionPlanId = snapshot.PlanId
	s.relayInfo.SubscriptionPlanTitle = snapshot.PlanTitle
}
