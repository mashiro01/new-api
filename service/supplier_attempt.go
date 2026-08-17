package service

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relaykit/relayconvert/canonical"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/gin-gonic/gin"
)

func BeginAutoCandidateAttempt(ctx context.Context, info *relaycommon.RelayInfo) error {
	if info == nil {
		return nil
	}
	attempt := info.CurrentRequestAttempt()
	if attempt == nil || attempt.CandidateID == "" {
		return nil
	}
	if err := rejectLocalAutoCandidateBackpressure(attempt.ChannelID, attempt.PhysicalModel, time.Now()); err != nil {
		return err
	}
	if err := acquireAutoCandidateCapacity(ctx, info); err != nil {
		return err
	}
	if !common.AutoCandidateHealthEnabled {
		return nil
	}
	owner := fmt.Sprintf("%s:%d", info.RequestId, attempt.AttemptIndex)
	lease, err := model.BeginAutoCandidateHealthAttempt(ctx, attempt.ChannelID, owner, common.AutoCandidateProbeLeaseSeconds)
	if err != nil {
		return err
	}
	attempt.HealthTracked = true
	attempt.HealthProbeOwner = lease.ProbeOwner
	return nil
}

// StartSupplierAttempt persists Auto attempts before any upstream transport.
// Non-Auto relays have no candidate identity yet and remain unchanged.
func StartSupplierAttempt(info *relaycommon.RelayInfo) error {
	if info == nil || !common.AutoSupplierAttemptLedgerEnabled {
		return nil
	}
	attempt := info.CurrentRequestAttempt()
	if attempt == nil || attempt.CandidateID == "" {
		return nil
	}
	return model.CreateSupplierRequestAttempt(&model.SupplierRequestAttempt{
		RequestId: info.RequestId, AttemptIndex: attempt.AttemptIndex, CandidateId: attempt.CandidateID,
		ChannelId: attempt.ChannelID, PhysicalModel: attempt.PhysicalModel,
		ProfileId: attempt.ProfileID, ProfileVersion: attempt.ProfileVersion, PriceVersion: attempt.PriceVersion,
		IngressProtocol: string(attempt.SourceFormat), TargetProtocol: attempt.PlannedTargetProtocol,
		TargetDialect: attempt.PlannedTargetDialect, Status: model.SupplierAttemptStatusPrepared,
		IsStream: info.IsStream,
		Currency: "USD", ReconciliationStatus: model.SupplierReconciliationPending,
	})
}

// MarkSupplierAttemptDispatched is called at the transport boundary. A
// persistence failure is returned before relayClient.Do, so an untracked
// supplier charge cannot be created.
func MarkSupplierAttemptDispatched(info *relaycommon.RelayInfo) error {
	if info == nil {
		return nil
	}
	attempt := info.CurrentRequestAttempt()
	if attempt == nil || attempt.CandidateID == "" {
		return nil
	}
	now := time.Now()
	if common.AutoSupplierAttemptLedgerEnabled {
		if err := model.MarkSupplierRequestAttemptDispatched(info.RequestId, attempt.AttemptIndex, now.UnixMilli()); err != nil {
			return err
		}
	}
	if err := AdvanceCanonicalExecution(info, canonical.StatusUpstreamStarted); err != nil {
		return err
	}
	beginAutoCandidateRuntimeAttempt(attempt, info.IsStream, now)
	return nil
}

func RecordSupplierAttemptResponse(ctx context.Context, info *relaycommon.RelayInfo, statusCode int, header http.Header, upstreamRequestId string) error {
	if info == nil {
		return nil
	}
	attempt := info.CurrentRequestAttempt()
	if attempt == nil || attempt.CandidateID == "" {
		return nil
	}
	now := time.Now()
	retryAfter := supplierRetryAfter(header, statusCode, now)
	if !retryAfter.IsZero() {
		attempt.RetryAfterUntilMS = retryAfter.UnixMilli()
		recordAutoCandidateBackpressure(ctx, attempt.ChannelID, attempt.PhysicalModel, retryAfter)
	}
	recordAutoCandidateRuntimeResponse(attempt, now)
	if !common.AutoSupplierAttemptLedgerEnabled {
		return nil
	}
	return model.RecordSupplierRequestAttemptResponse(info.RequestId, attempt.AttemptIndex, now.UnixMilli(), attempt.RetryAfterUntilMS, upstreamRequestId)
}

func FinishSupplierAttempt(c *gin.Context, info *relaycommon.RelayInfo, outcome relaycommon.RequestAttemptOutcome, relayErr *types.NewAPIError) error {
	if info == nil {
		return nil
	}
	attempt := info.CurrentRequestAttempt()
	if attempt == nil || attempt.CandidateID == "" {
		return nil
	}
	defer func() {
		if attempt.CapacityLease == nil {
			return
		}
		ctx, cancel := context.WithTimeout(context.Background(), autoCandidateCapacityRedisTimeout)
		defer cancel()
		if err := attempt.CapacityLease.Release(ctx); err != nil {
			common.SysError("release auto candidate capacity: " + err.Error())
		}
	}()
	defer func() {
		finishAutoCandidateRuntimeAttempt(info, outcome, relayErr, time.Now())
	}()
	errorCode := ""
	if relayErr != nil {
		errorCode = string(relayErr.GetErrorCode())
	}
	if common.AutoSupplierAttemptLedgerEnabled {
		status := model.SupplierAttemptStatusFailed
		if outcome == relaycommon.RequestAttemptOutcomeSuccess {
			status = model.SupplierAttemptStatusSucceeded
		} else if outcome == relaycommon.RequestAttemptOutcomeCanceled {
			status = model.SupplierAttemptStatusCanceled
		} else if outcome == relaycommon.RequestAttemptOutcomeRouteIneligible {
			status = model.SupplierAttemptStatusIneligible
		}
		httpStatus := 0
		if relayErr != nil {
			httpStatus = relayErr.StatusCode
		}
		upstreamRequestId := ""
		if c != nil {
			upstreamRequestId = strings.TrimSpace(c.GetString(common.UpstreamRequestIdKey))
		}
		firstByteAtMs := int64(0)
		if attempt.OutputStarted && info.HasSendResponse() {
			firstByteAtMs = info.FirstResponseTime.UnixMilli()
		}
		if err := model.FinishSupplierRequestAttempt(info.RequestId, attempt.AttemptIndex, model.SupplierAttemptResult{
			Status: status, FirstByteAtMs: firstByteAtMs, EndedAtMs: time.Now().UnixMilli(),
			OutputStarted: attempt.OutputStarted, UpstreamRequestId: upstreamRequestId,
			ErrorCode: errorCode, HttpStatus: httpStatus, ProviderFamily: attempt.ProviderFamily,
			PromptTokens: int64(attempt.PromptTokens), CompletionTokens: int64(attempt.CompletionTokens),
			ReasoningTokens: int64(attempt.ReasoningTokens), CacheReadTokens: int64(attempt.CacheReadTokens),
			CacheWriteTokens5m: int64(attempt.CacheWriteTokens5m), CacheWriteTokens1h: int64(attempt.CacheWriteTokens1h),
		}); err != nil {
			return err
		}
	}
	if !attempt.HealthTracked {
		return nil
	}
	return model.FinishAutoCandidateHealthAttempt(
		context.Background(),
		model.AutoCandidateHealthLease{ChannelID: attempt.ChannelID, ProbeOwner: attempt.HealthProbeOwner},
		outcome == relaycommon.RequestAttemptOutcomeSuccess,
		outcome == relaycommon.RequestAttemptOutcomeCanceled,
		outcome == relaycommon.RequestAttemptOutcomeTransportFailure,
		errorCode,
		common.AutoCandidateFailureThreshold,
		common.AutoCandidateOpenSeconds,
	)
}
