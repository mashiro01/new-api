package controller

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	taskdto "github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/logger"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/model"
	perfmetrics "github.com/QuantumNous/new-api/pkg/perf_metrics"
	"github.com/QuantumNous/new-api/relay"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	relayconstant "github.com/QuantumNous/new-api/relay/constant"
	"github.com/QuantumNous/new-api/relay/helper"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/service/routeplan"
	"github.com/QuantumNous/new-api/setting"
	"github.com/QuantumNous/new-api/setting/operation_setting"

	"github.com/bytedance/gopkg/util/gopool"
	"github.com/samber/lo"

	"github.com/gin-gonic/gin"
	"github.com/gorilla/websocket"
)

const maxAutoRouteAttempts = 3

func relayHandler(c *gin.Context, info *relaycommon.RelayInfo) *types.NewAPIError {
	var err *types.NewAPIError
	switch info.RelayMode {
	case relayconstant.RelayModeImagesGenerations, relayconstant.RelayModeImagesEdits:
		err = relay.ImageHelper(c, info)
	case relayconstant.RelayModeAudioSpeech:
		fallthrough
	case relayconstant.RelayModeAudioTranslation:
		fallthrough
	case relayconstant.RelayModeAudioTranscription:
		err = relay.AudioHelper(c, info)
	case relayconstant.RelayModeRerank:
		err = relay.RerankHelper(c, info)
	case relayconstant.RelayModeEmbeddings:
		err = relay.EmbeddingHelper(c, info)
	case relayconstant.RelayModeResponses, relayconstant.RelayModeResponsesCompact:
		err = relay.ResponsesHelper(c, info)
	case relayconstant.RelayModeAlphaSearch:
		err = relay.AlphaSearchHelper(c, info)
	default:
		err = relay.TextHelper(c, info)
	}
	return err
}

func geminiRelayHandler(c *gin.Context, info *relaycommon.RelayInfo) *types.NewAPIError {
	var err *types.NewAPIError
	if strings.Contains(c.Request.URL.Path, "embed") {
		err = relay.GeminiEmbeddingHandler(c, info)
	} else {
		err = relay.GeminiHelper(c, info)
	}
	return err
}

func Relay(c *gin.Context, relayFormat types.RelayFormat) {

	requestId := c.GetString(common.RequestIdKey)
	//group := common.GetContextKeyString(c, constant.ContextKeyUsingGroup)
	//originalModel := common.GetContextKeyString(c, constant.ContextKeyOriginalModel)

	var (
		newAPIError *types.NewAPIError
		ws          *websocket.Conn
	)

	if relayFormat == types.RelayFormatOpenAIRealtime {
		var err error
		ws, err = upgrader.Upgrade(c.Writer, c.Request, nil)
		if err != nil {
			helper.WssError(c, ws, types.NewError(err, types.ErrorCodeGetChannelFailed, types.ErrOptionWithSkipRetry()).ToOpenAIError())
			return
		}
		defer ws.Close()
	}

	defer func() {
		if newAPIError != nil {
			if newAPIError.GetErrorCode() == types.ErrorCodeClientCanceled {
				logger.LogInfo(c, "relay canceled by client")
				return
			}
			logger.LogError(c, fmt.Sprintf("relay error: %s", common.LocalLogPreview(newAPIError.Error())))
			newAPIError.SetMessage(common.MessageWithRequestId(newAPIError.Error(), requestId))
			switch relayFormat {
			case types.RelayFormatOpenAIRealtime:
				helper.WssError(c, ws, newAPIError.ToOpenAIError())
			case types.RelayFormatClaude:
				c.JSON(newAPIError.StatusCode, gin.H{
					"type":  "error",
					"error": newAPIError.ToClaudeError(),
				})
			case types.RelayFormatGemini:
				c.JSON(newAPIError.StatusCode, gin.H{
					"error": newAPIError.ToGeminiError(),
				})
			default:
				c.JSON(newAPIError.StatusCode, gin.H{
					"error": newAPIError.ToOpenAIError(),
				})
			}
		}
	}()

	request, err := helper.GetAndValidateRequest(c, relayFormat)
	if err != nil {
		// Map "request body too large" to 413 so clients can handle it correctly
		if common.IsRequestBodyTooLargeError(err) || errors.Is(err, common.ErrRequestBodyTooLarge) {
			newAPIError = types.NewErrorWithStatusCode(err, types.ErrorCodeReadRequestBodyFailed, http.StatusRequestEntityTooLarge, types.ErrOptionWithSkipRetry())
		} else {
			newAPIError = types.NewOpenAIError(
				err,
				types.ErrorCodeInvalidRequest,
				http.StatusBadRequest,
				types.ErrOptionWithSkipRetry(),
				types.ErrOptionWithHideErrMsg("invalid request"),
			)
		}
		return
	}
	if err := routeplan.ApplyAutoTransportControls(
		request,
		c.GetHeader(routeplan.AutoControlMarkerHeader),
		c.GetHeader(routeplan.AutoThinkingModeHeader),
		c.GetHeader(routeplan.AutoReasoningEffortHeader),
	); err != nil {
		newAPIError = types.NewOpenAIError(err, types.ErrorCodeInvalidRequest, http.StatusBadRequest,
			types.ErrOptionWithSkipRetry())
		return
	}

	relayInfo, err := relaycommon.GenRelayInfo(c, relayFormat, request, ws)
	if err != nil {
		newAPIError = types.NewError(err, types.ErrorCodeGenRelayInfoFailed)
		return
	}

	needSensitiveCheck := setting.ShouldCheckPromptSensitive()
	needCountToken := constant.CountToken
	// Avoid building huge CombineText (strings.Join) when token counting and sensitive check are both disabled.
	var meta *types.TokenCountMeta
	if needSensitiveCheck || needCountToken {
		meta = request.GetTokenCountMeta()
	} else {
		meta = fastTokenCountMetaForPricing(request)
	}

	if needSensitiveCheck && meta != nil {
		contains, words := service.CheckSensitiveText(meta.CombineText)
		if contains {
			logger.LogWarn(c, fmt.Sprintf("user sensitive words detected: %s", strings.Join(words, ", ")))
			newAPIError = types.NewError(err, types.ErrorCodeSensitiveWordsDetected)
			return
		}
	}

	tokens, err := service.EstimateRequestToken(c, meta, relayInfo)
	if err != nil {
		newAPIError = types.NewError(err, types.ErrorCodeCountTokenFailed)
		return
	}

	relayInfo.SetEstimatePromptTokens(tokens)
	priceData, err := helper.ModelPriceHelper(c, relayInfo, tokens, meta)
	if err != nil {
		newAPIError = types.NewError(err, types.ErrorCodeModelPriceError, types.ErrOptionWithStatusCode(http.StatusBadRequest))
		return
	}

	// common.SetContextKey(c, constant.ContextKeyTokenCountMeta, meta)

	if priceData.FreeModel {
		logger.LogInfo(c, fmt.Sprintf("模型 %s 免费，跳过预扣费", relayInfo.OriginModelName))
	} else {
		newAPIError = service.PreConsumeBilling(c, priceData.QuotaToPreConsume, relayInfo)
		if newAPIError != nil {
			return
		}
	}

	defer func() {
		// Only return quota if downstream failed and quota was actually pre-consumed
		if newAPIError != nil {
			newAPIError = service.NormalizeViolationFeeError(newAPIError)
			if relayInfo.Billing != nil {
				relayInfo.Billing.Refund(c)
			}
			service.ChargeViolationFeeIfNeeded(c, relayInfo, newAPIError)
		}
	}()

	if routeErr := prepareAutoRoutePlan(c, relayInfo, request, meta, tokens); routeErr != nil {
		newAPIError = routeErr
		if evaluationErr := service.RecordAutoRouteEvaluation(c, relayInfo, routeErr); evaluationErr != nil {
			logger.LogError(c, "record auto route planning failure: "+evaluationErr.Error())
		}
		return
	}

	retryParam := &service.RetryParam{
		Ctx:         c,
		TokenGroup:  relayInfo.TokenGroup,
		ModelName:   relayInfo.OriginModelName,
		RequestPath: c.Request.URL.Path,
		Retry:       common.GetPointer(0),
	}
	relayInfo.RetryIndex = 0
	relayInfo.LastError = nil
	errorLogRecorded := false

	for ; relayHasRemainingAttempts(c, relayInfo, retryParam); retryParam.IncreaseRetry() {
		relayInfo.RetryIndex = retryParam.GetRetry()
		channel, channelErr := getChannel(c, relayInfo, retryParam)
		if channelErr != nil {
			logger.LogError(c, channelErr.Error())
			if relayInfo.LastError != nil {
				newAPIError = relayInfo.LastError
			} else if newAPIError == nil {
				newAPIError = channelErr
			}
			break
		}
		attemptIndex := len(relayInfo.RequestAttempts)
		relayInfo.BeginRequestAttempt(attemptIndex)
		c.Set(common.UpstreamRequestIdKey, "")
		if record, ok := common.GetContextKeyType[routeplan.AuditRecord](c, constant.ContextKeyAutoRoutePlan); ok {
			targets := append([]routeplan.Target{record.Plan.Selected}, record.Plan.Fallbacks...)
			if attemptIndex < len(targets) {
				target := targets[attemptIndex]
				relayInfo.SetCurrentRequestAttemptRoute(target.CandidateID, channel.Id, target.Model,
					target.ProfileID, int64(target.ProfileRevision), target.PricingVersion, target.TargetProtocol, target.TargetDialect, target.MaxConcurrency)
				relayInfo.SetCurrentRequestAttemptCacheCapabilities(
					target.SupportsCacheRead, target.SupportsCacheWrite5m, target.SupportsCacheWrite1h,
				)
			}
		}
		addUsedChannel(c, channel.Id)
		if attemptErr := service.StartSupplierAttempt(relayInfo); attemptErr != nil {
			relayInfo.FinishRequestAttempt(relaycommon.RequestAttemptOutcomeInternalFailure, relaycommon.RequestFailureScopeInternal, 0)
			newAPIError = types.NewError(attemptErr, types.ErrorCodeUpdateDataError, types.ErrOptionWithSkipRetry())
			break
		}
		if attemptErr := service.BeginAutoCandidateAttempt(c.Request.Context(), relayInfo); attemptErr != nil {
			if errors.Is(attemptErr, model.ErrAutoCandidateCircuitOpen) || errors.Is(attemptErr, service.ErrAutoCandidateCapacityFull) ||
				errors.Is(attemptErr, service.ErrAutoCandidateRateLimited) {
				circuitErr := types.NewOpenAIError(attemptErr, types.ErrorCodeNoCompatibleChannel, http.StatusServiceUnavailable)
				if finishErr := service.FinishSupplierAttempt(c, relayInfo, relaycommon.RequestAttemptOutcomeRouteIneligible, circuitErr); finishErr != nil {
					logger.LogError(c, "finish supplier attempt: "+finishErr.Error())
				}
				relayInfo.FinishRequestAttempt(relaycommon.RequestAttemptOutcomeRouteIneligible, relaycommon.RequestFailureScopeRoute, 0)
				retryParam.ExcludeChannel(channel.Id)
				retryParam.ResetRetryNextTry()
				continue
			}
			if finishErr := service.FinishSupplierAttempt(c, relayInfo, relaycommon.RequestAttemptOutcomeInternalFailure, nil); finishErr != nil {
				logger.LogError(c, "finish supplier attempt: "+finishErr.Error())
			}
			relayInfo.FinishRequestAttempt(relaycommon.RequestAttemptOutcomeInternalFailure, relaycommon.RequestFailureScopeInternal, 0)
			newAPIError = types.NewError(attemptErr, types.ErrorCodeUpdateDataError, types.ErrOptionWithSkipRetry())
			break
		}
		if billingErr := service.PrepareTieredBillingForSelectedGroup(c, relayInfo); billingErr != nil {
			if attemptErr := service.FinishSupplierAttempt(c, relayInfo, relaycommon.RequestAttemptOutcomeInternalFailure, billingErr); attemptErr != nil {
				logger.LogError(c, "finish supplier attempt: "+attemptErr.Error())
			}
			relayInfo.FinishRequestAttempt(relaycommon.RequestAttemptOutcomeInternalFailure, relaycommon.RequestFailureScopeInternal, 0)
			newAPIError = billingErr
			break
		}

		bodyStorage, bodyErr := common.GetBodyStorage(c)
		if bodyErr != nil {
			// Ensure consistent 413 for oversized bodies even when error occurs later (e.g., retry path)
			if common.IsRequestBodyTooLargeError(bodyErr) || errors.Is(bodyErr, common.ErrRequestBodyTooLarge) {
				newAPIError = types.NewErrorWithStatusCode(bodyErr, types.ErrorCodeReadRequestBodyFailed, http.StatusRequestEntityTooLarge, types.ErrOptionWithSkipRetry())
			} else {
				newAPIError = types.NewErrorWithStatusCode(bodyErr, types.ErrorCodeReadRequestBodyFailed, http.StatusBadRequest, types.ErrOptionWithSkipRetry())
			}
			if attemptErr := service.FinishSupplierAttempt(c, relayInfo, relaycommon.RequestAttemptOutcomeInternalFailure, newAPIError); attemptErr != nil {
				logger.LogError(c, "finish supplier attempt: "+attemptErr.Error())
			}
			relayInfo.FinishRequestAttempt(relaycommon.RequestAttemptOutcomeInternalFailure, relaycommon.RequestFailureScopeInternal, 0)
			break
		}
		c.Request.Body = io.NopCloser(bodyStorage)
		if billingErr := service.MarkBillingDispatched(relayInfo); billingErr != nil {
			newAPIError = types.NewError(billingErr, types.ErrorCodeUpdateDataError, types.ErrOptionWithSkipRetry())
			if attemptErr := service.FinishSupplierAttempt(c, relayInfo, relaycommon.RequestAttemptOutcomeInternalFailure, newAPIError); attemptErr != nil {
				logger.LogError(c, "finish supplier attempt: "+attemptErr.Error())
			}
			relayInfo.FinishRequestAttempt(relaycommon.RequestAttemptOutcomeInternalFailure, relaycommon.RequestFailureScopeInternal, 0)
			break
		}

		switch relayFormat {
		case types.RelayFormatOpenAIRealtime:
			newAPIError = relay.WssHelper(c, relayInfo)
		case types.RelayFormatClaude:
			newAPIError = relay.ClaudeHelper(c, relayInfo)
		case types.RelayFormatGemini:
			newAPIError = geminiRelayHandler(c, relayInfo)
		default:
			newAPIError = relayHandler(c, relayInfo)
		}
		newAPIError = normalizeRelayCancellation(c, newAPIError)
		if newAPIError == nil {
			if c.Writer.Written() {
				relayInfo.MarkCurrentRequestAttemptOutputStarted()
			}
			if executionErr := service.FinishCanonicalExecution(relayInfo, true, c.Writer.Written()); executionErr != nil {
				logger.LogError(c, "finish canonical execution: "+executionErr.Error())
			}
			if attemptErr := service.FinishSupplierAttempt(c, relayInfo, relaycommon.RequestAttemptOutcomeSuccess, nil); attemptErr != nil {
				logger.LogError(c, "finish supplier attempt: "+attemptErr.Error())
			}
			if attempt := relayInfo.CurrentRequestAttempt(); attempt != nil {
				service.RecordAutoCandidateAffinity(c, attempt.CandidateID)
			}
			relayInfo.FinishRequestAttempt(relaycommon.RequestAttemptOutcomeSuccess, relaycommon.RequestFailureScopeNone, 1)
			if evaluationErr := service.RecordAutoRouteEvaluation(c, relayInfo, nil); evaluationErr != nil {
				logger.LogError(c, "record auto route evaluation: "+evaluationErr.Error())
			}
			relayInfo.LastError = nil
			return
		}
		if newAPIError.GetErrorCode() == types.ErrorCodeClientCanceled {
			outputStarted := c.Writer.Written()
			if outputStarted {
				relayInfo.MarkCurrentRequestAttemptOutputStarted()
				if billingErr := service.SettleCanceledBillingAfterOutput(c, relayInfo); billingErr != nil {
					logger.LogError(c, "settle canceled request after output: "+billingErr.Error())
				}
			} else if billingErr := service.MarkBillingFailed(relayInfo); billingErr != nil {
				newAPIError = types.NewError(billingErr, types.ErrorCodeUpdateDataError, types.ErrOptionWithSkipRetry())
				if attemptErr := service.FinishSupplierAttempt(c, relayInfo, relaycommon.RequestAttemptOutcomeInternalFailure, newAPIError); attemptErr != nil {
					logger.LogError(c, "finish supplier attempt: "+attemptErr.Error())
				}
				relayInfo.FinishRequestAttempt(relaycommon.RequestAttemptOutcomeInternalFailure, relaycommon.RequestFailureScopeInternal, 1)
				break
			}
			if attemptErr := service.FinishSupplierAttempt(c, relayInfo, relaycommon.RequestAttemptOutcomeCanceled, newAPIError); attemptErr != nil {
				logger.LogError(c, "finish canceled supplier attempt: "+attemptErr.Error())
			}
			relayInfo.FinishRequestAttempt(relaycommon.RequestAttemptOutcomeCanceled, relaycommon.RequestFailureScopeNone, 1)
			relayInfo.LastError = newAPIError
			break
		}
		if billingErr := service.MarkBillingFailed(relayInfo); billingErr != nil {
			newAPIError = types.NewError(billingErr, types.ErrorCodeUpdateDataError, types.ErrOptionWithSkipRetry())
			if attemptErr := service.FinishSupplierAttempt(c, relayInfo, relaycommon.RequestAttemptOutcomeInternalFailure, newAPIError); attemptErr != nil {
				logger.LogError(c, "finish supplier attempt: "+attemptErr.Error())
			}
			relayInfo.FinishRequestAttempt(relaycommon.RequestAttemptOutcomeInternalFailure, relaycommon.RequestFailureScopeInternal, 1)
			break
		}
		outputStarted := c.Writer.Written()
		if outputStarted {
			relayInfo.MarkCurrentRequestAttemptOutputStarted()
		}
		if newAPIError.GetErrorCode() == types.ErrorCodeNoCompatibleChannel {
			if attemptErr := service.FinishSupplierAttempt(c, relayInfo, relaycommon.RequestAttemptOutcomeRouteIneligible, newAPIError); attemptErr != nil {
				logger.LogError(c, "finish supplier attempt: "+attemptErr.Error())
			}
			relayInfo.FinishRequestAttempt(relaycommon.RequestAttemptOutcomeRouteIneligible, relaycommon.RequestFailureScopeRoute, 0)
			errorLogRecorded = false
			if outputStarted {
				break
			}
			retryParam.ExcludeChannel(channel.Id)
			if _, specificChannel := c.Get("specific_channel_id"); specificChannel {
				break
			}
			retryParam.ResetRetryNextTry()
			continue
		}
		if newAPIError.GetErrorCode() == types.ErrorCodeInvalidRequest {
			if attemptErr := service.FinishSupplierAttempt(c, relayInfo, relaycommon.RequestAttemptOutcomeRequestFailure, newAPIError); attemptErr != nil {
				logger.LogError(c, "finish supplier attempt: "+attemptErr.Error())
			}
			relayInfo.FinishRequestAttempt(relaycommon.RequestAttemptOutcomeRequestFailure, relaycommon.RequestFailureScopeRequest, 0)
		} else if newAPIError.GetErrorCode() == types.ErrorCodeConvertRequestFailed {
			if attemptErr := service.FinishSupplierAttempt(c, relayInfo, relaycommon.RequestAttemptOutcomeInternalFailure, newAPIError); attemptErr != nil {
				logger.LogError(c, "finish supplier attempt: "+attemptErr.Error())
			}
			relayInfo.FinishRequestAttempt(relaycommon.RequestAttemptOutcomeInternalFailure, relaycommon.RequestFailureScopeInternal, 0)
		} else {
			if attemptErr := service.FinishSupplierAttempt(c, relayInfo, relaycommon.RequestAttemptOutcomeTransportFailure, newAPIError); attemptErr != nil {
				logger.LogError(c, "finish supplier attempt: "+attemptErr.Error())
			}
			relayInfo.FinishRequestAttempt(relaycommon.RequestAttemptOutcomeTransportFailure, relaycommon.RequestFailureScopeNone, 1)
		}

		newAPIError = service.NormalizeViolationFeeError(newAPIError)
		relayInfo.LastError = newAPIError

		processChannelError(c, relayInfo, *types.NewChannelError(channel.Id, channel.Type, channel.Name, channel.ChannelInfo.IsMultiKey, common.GetContextKeyString(c, constant.ContextKeyChannelKey), channel.GetAutoBan()), newAPIError)
		errorLogRecorded = true

		if !shouldRetry(c, newAPIError, common.RetryTimes-retryParam.GetRetry()) {
			break
		}
	}
	newAPIError = autoRouteExhaustionError(c, relayInfo, newAPIError)
	if executionErr := service.FinishCanonicalExecution(relayInfo, false, c.Writer.Written()); executionErr != nil {
		logger.LogError(c, "finish canonical execution: "+executionErr.Error())
	}

	useChannel := c.GetStringSlice("use_channel")
	if len(useChannel) > 1 {
		retryLogStr := fmt.Sprintf("重试：%s", strings.Trim(strings.Join(strings.Fields(fmt.Sprint(useChannel)), "->"), "[]"))
		logger.LogInfo(c, retryLogStr)
	}
	if newAPIError != nil {
		if evaluationErr := service.RecordAutoRouteEvaluation(c, relayInfo, newAPIError); evaluationErr != nil {
			logger.LogError(c, "record auto route evaluation: "+evaluationErr.Error())
		}
		if !errorLogRecorded {
			recordRelayErrorLog(c, relayInfo, newAPIError)
		}
		if newAPIError.GetErrorCode() != types.ErrorCodeClientCanceled {
			gopool.Go(func() {
				perfmetrics.RecordRelaySample(relayInfo, false, 0)
			})
		}
	}
}

const statusClientClosedRequest = 499

func normalizeRelayCancellation(c *gin.Context, relayErr *types.NewAPIError) *types.NewAPIError {
	if relayErr == nil || c == nil || c.Request == nil || !errors.Is(c.Request.Context().Err(), context.Canceled) {
		return relayErr
	}
	return types.NewErrorWithStatusCode(
		c.Request.Context().Err(),
		types.ErrorCodeClientCanceled,
		statusClientClosedRequest,
		types.ErrOptionWithSkipRetry(),
		types.ErrOptionWithNoRecordErrorLog(),
	)
}

func autoRouteExhaustionError(c *gin.Context, info *relaycommon.RelayInfo, relayErr *types.NewAPIError) *types.NewAPIError {
	if c == nil || info == nil || relayErr == nil || c.Writer.Written() {
		return relayErr
	}
	if c.Request != nil && c.Request.Context().Err() != nil {
		return relayErr
	}
	record, ok := common.GetContextKeyType[routeplan.AuditRecord](c, constant.ContextKeyAutoRoutePlan)
	if !ok || record.ErrorCode != "" {
		return relayErr
	}
	attemptLimit := min(1+len(record.Plan.Fallbacks), maxAutoRouteAttempts)
	if attemptLimit == 0 || len(info.RequestAttempts) < attemptLimit {
		return relayErr
	}
	for _, attempt := range info.RequestAttempts[:attemptLimit] {
		if attempt.Outcome != relaycommon.RequestAttemptOutcomeRouteIneligible &&
			attempt.Outcome != relaycommon.RequestAttemptOutcomeTransportFailure {
			return relayErr
		}
	}
	return types.NewOpenAIError(
		errors.New("auto channel candidates exhausted"),
		types.ErrorCodeNoCompatibleChannel,
		http.StatusServiceUnavailable,
		types.ErrOptionWithSkipRetry(),
		types.ErrOptionWithHideErrMsg("no compatible channel is available for this request"),
	)
}

var upgrader = websocket.Upgrader{
	Subprotocols: []string{"realtime"}, // WS 握手支持的协议，如果有使用 Sec-WebSocket-Protocol，则必须在此声明对应的 Protocol TODO add other protocol
	CheckOrigin: func(r *http.Request) bool {
		return true // 允许跨域
	},
}

func addUsedChannel(c *gin.Context, channelId int) {
	useChannel := c.GetStringSlice("use_channel")
	useChannel = append(useChannel, fmt.Sprintf("%d", channelId))
	c.Set("use_channel", useChannel)
}

func fastTokenCountMetaForPricing(request dto.Request) *types.TokenCountMeta {
	if request == nil {
		return &types.TokenCountMeta{}
	}
	meta := &types.TokenCountMeta{
		TokenType: types.TokenTypeTokenizer,
	}
	switch r := request.(type) {
	case *dto.GeneralOpenAIRequest:
		maxCompletionTokens := lo.FromPtrOr(r.MaxCompletionTokens, uint(0))
		maxTokens := lo.FromPtrOr(r.MaxTokens, uint(0))
		if maxCompletionTokens > maxTokens {
			meta.MaxTokens = int(maxCompletionTokens)
		} else {
			meta.MaxTokens = int(maxTokens)
		}
	case *dto.OpenAIResponsesRequest:
		meta.MaxTokens = int(lo.FromPtrOr(r.MaxOutputTokens, uint(0)))
	case *dto.ClaudeRequest:
		meta.MaxTokens = int(lo.FromPtr(r.MaxTokens))
	case *dto.ImageRequest:
		// Pricing for image requests depends on ImagePriceRatio; safe to compute even when CountToken is disabled.
		return r.GetTokenCountMeta()
	default:
		// Best-effort: leave CombineText empty to avoid large allocations.
	}
	return meta
}

func getChannel(c *gin.Context, info *relaycommon.RelayInfo, retryParam *service.RetryParam) (*model.Channel, *types.NewAPIError) {
	if record, ok := common.GetContextKeyType[routeplan.AuditRecord](c, constant.ContextKeyAutoRoutePlan); ok && record.ErrorCode == "" {
		targets := make([]routeplan.Target, 0, 1+len(record.Plan.Fallbacks))
		targets = append(targets, record.Plan.Selected)
		targets = append(targets, record.Plan.Fallbacks...)
		// Attempt count, not the generic retry counter, is authoritative here.
		// Route-ineligible conversions deliberately do not consume RetryTimes but
		// must still advance to the next Auto candidate.
		attemptLimit := min(len(targets), maxAutoRouteAttempts)
		for index := len(info.RequestAttempts); index < attemptLimit; index = len(info.RequestAttempts) {
			channel, setupErr := setupAutoRouteTarget(c, info, targets[index])
			if setupErr == nil {
				return channel, nil
			}
			if setupErr.GetErrorCode() != types.ErrorCodeGetChannelFailed {
				return nil, setupErr
			}
			info.BeginRequestAttempt(index)
			target := targets[index]
			info.SetCurrentRequestAttemptRoute(target.CandidateID, target.ChannelID, target.Model,
				target.ProfileID, int64(target.ProfileRevision), target.PricingVersion, target.TargetProtocol, target.TargetDialect, target.MaxConcurrency)
			info.SetCurrentRequestAttemptCacheCapabilities(
				target.SupportsCacheRead, target.SupportsCacheWrite5m, target.SupportsCacheWrite1h,
			)
			info.FinishRequestAttempt(relaycommon.RequestAttemptOutcomeRouteIneligible, relaycommon.RequestFailureScopeRoute, 0)
		}
		return nil, types.NewOpenAIError(
			errors.New("auto channel candidates exhausted"),
			types.ErrorCodeNoCompatibleChannel,
			http.StatusServiceUnavailable,
			types.ErrOptionWithSkipRetry(),
			types.ErrOptionWithHideErrMsg("no compatible channel is available for this request"),
		)
	}
	if info.ChannelMeta == nil {
		autoBan := c.GetBool("auto_ban")
		autoBanInt := 1
		if !autoBan {
			autoBanInt = 0
		}
		return &model.Channel{
			Id:      c.GetInt("channel_id"),
			Type:    c.GetInt("channel_type"),
			Name:    c.GetString("channel_name"),
			AutoBan: &autoBanInt,
		}, nil
	}
	channel, selectGroup, err := service.CacheGetRandomSatisfiedChannel(retryParam)
	if err != nil {
		return nil, types.NewError(fmt.Errorf("获取分组 %s 下模型 %s 的可用渠道失败（retry）: %s", selectGroup, info.OriginModelName, err.Error()), types.ErrorCodeGetChannelFailed, types.ErrOptionWithSkipRetry())
	}
	if channel == nil {
		return nil, types.NewOpenAIError(
			fmt.Errorf("分组 %s 下模型 %s 的可用渠道不存在（retry）", selectGroup, info.OriginModelName),
			types.ErrorCodeNoCompatibleChannel,
			http.StatusServiceUnavailable,
			types.ErrOptionWithSkipRetry(),
			types.ErrOptionWithHideErrMsg("no compatible channel is available for this request"),
		)
	}

	info.PriceData.GroupRatioInfo = helper.HandleGroupRatio(c, info)

	newAPIError := middleware.SetupContextForSelectedChannel(c, channel, info.OriginModelName)
	if newAPIError != nil {
		return nil, newAPIError
	}
	return channel, nil
}

func relayHasRemainingAttempts(c *gin.Context, info *relaycommon.RelayInfo, retryParam *service.RetryParam) bool {
	if _, ok := common.GetContextKeyType[routeplan.AuditRecord](c, constant.ContextKeyAutoRoutePlan); ok {
		return autoRouteHasRemainingCandidates(c, info)
	}
	return retryParam != nil && retryParam.GetRetry() <= common.RetryTimes
}

func autoRouteHasRemainingCandidates(c *gin.Context, info *relaycommon.RelayInfo) bool {
	if c == nil || info == nil {
		return false
	}
	record, ok := common.GetContextKeyType[routeplan.AuditRecord](c, constant.ContextKeyAutoRoutePlan)
	if !ok || record.ErrorCode != "" {
		return false
	}
	attemptLimit := min(1+len(record.Plan.Fallbacks), maxAutoRouteAttempts)
	return len(info.RequestAttempts) < attemptLimit
}

func setupAutoRouteTarget(
	c *gin.Context,
	info *relaycommon.RelayInfo,
	target routeplan.Target,
) (*model.Channel, *types.NewAPIError) {
	channel, err := model.CacheGetChannel(target.ChannelID)
	if err != nil || channel == nil || channel.Status != common.ChannelStatusEnabled || channel.Type == constant.ChannelTypeAuto {
		if err == nil {
			err = errors.New("auto route target is unavailable")
		}
		return nil, types.NewError(err, types.ErrorCodeGetChannelFailed, types.ErrOptionWithSkipRetry())
	}
	if setupErr := middleware.SetupContextForSelectedChannel(c, channel, info.OriginModelName); setupErr != nil {
		return nil, setupErr
	}

	modelMapping := make(map[string]string)
	if configured := channel.GetModelMapping(); configured != "" && configured != "{}" {
		if err := common.UnmarshalJsonStr(configured, &modelMapping); err != nil {
			return nil, types.NewError(fmt.Errorf("invalid target channel model mapping: %w", err), types.ErrorCodeInvalidRequest, types.ErrOptionWithSkipRetry())
		}
	}
	modelMapping[info.OriginModelName] = target.Model
	encoded, err := common.Marshal(modelMapping)
	if err != nil {
		return nil, types.NewError(fmt.Errorf("encoding auto route model mapping: %w", err), types.ErrorCodeInvalidRequest, types.ErrOptionWithSkipRetry())
	}
	common.SetContextKey(c, constant.ContextKeyChannelModelMapping, string(encoded))
	return channel, nil
}

func shouldRetry(c *gin.Context, openaiErr *types.NewAPIError, retryTimes int) bool {
	if openaiErr == nil {
		return false
	}
	// A cancelled client no longer has a consumer for another candidate. This
	// applies even before the first response byte: retrying would spend upstream
	// quota after the request owner has already abandoned the operation.
	if c.Request != nil && c.Request.Context().Err() != nil {
		return false
	}
	// Once any bytes are visible to the client, retrying can splice responses
	// from different physical models into one logical stream.
	if c.Writer.Written() {
		return false
	}
	if service.ShouldSkipRetryAfterChannelAffinityFailure(c) {
		return false
	}
	if _, ok := common.GetContextKeyType[routeplan.AuditRecord](c, constant.ContextKeyAutoRoutePlan); ok {
		return shouldAutoRouteFallback(openaiErr)
	}
	if types.IsChannelError(openaiErr) {
		return true
	}
	if types.IsSkipRetryError(openaiErr) {
		return false
	}
	if retryTimes <= 0 {
		return false
	}
	if _, ok := c.Get("specific_channel_id"); ok {
		return false
	}
	code := openaiErr.StatusCode
	if code >= 200 && code < 300 {
		return false
	}
	if code < 100 || code > 599 {
		return true
	}
	if operation_setting.IsAlwaysSkipRetryCode(openaiErr.GetErrorCode()) {
		return false
	}
	return operation_setting.ShouldRetryByStatusCode(code)
}

func shouldAutoRouteFallback(relayErr *types.NewAPIError) bool {
	if relayErr == nil || types.IsSkipRetryError(relayErr) {
		return false
	}
	if types.IsChannelError(relayErr) {
		return true
	}

	switch relayErr.GetErrorCode() {
	case types.ErrorCodeInvalidRequest,
		types.ErrorCodeSensitiveWordsDetected,
		types.ErrorCodeViolationFeeGrokCSAM,
		types.ErrorCodeReadRequestBodyFailed,
		types.ErrorCodeConvertRequestFailed,
		types.ErrorCodeAccessDenied,
		types.ErrorCodeBadRequestBody,
		types.ErrorCodePromptBlocked,
		types.ErrorCodeCountTokenFailed,
		types.ErrorCodeModelPriceError,
		types.ErrorCodeInsufficientUserQuota,
		types.ErrorCodePreConsumeTokenQuotaFailed,
		types.ErrorCodeQueryDataError,
		types.ErrorCodeUpdateDataError:
		return false
	case types.ErrorCodeDoRequestFailed,
		types.ErrorCodeReadResponseBodyFailed,
		types.ErrorCodeBadResponse,
		types.ErrorCodeBadResponseBody,
		types.ErrorCodeEmptyResponse,
		types.ErrorCodeAwsInvokeError,
		types.ErrorCodeModelNotFound,
		types.ErrorCodeChannelResponseTimeExceeded:
		return true
	}

	switch relayErr.StatusCode {
	case http.StatusRequestTimeout,
		http.StatusTooEarly,
		http.StatusTooManyRequests:
		return true
	}
	return relayErr.StatusCode < 100 || relayErr.StatusCode >= 500
}

func processChannelError(c *gin.Context, relayInfo *relaycommon.RelayInfo, channelError types.ChannelError, err *types.NewAPIError) {
	logger.LogError(c, fmt.Sprintf("channel error (channel #%d, status code: %d): %s", channelError.ChannelId, err.StatusCode, common.LocalLogPreview(err.Error())))
	// 不要使用context获取渠道信息，异步处理时可能会出现渠道信息不一致的情况
	// do not use context to get channel info, there may be inconsistent channel info when processing asynchronously
	if service.ShouldDisableChannel(err) && channelError.AutoBan {
		gopool.Go(func() {
			service.DisableChannel(channelError, err.ErrorWithStatusCode())
		})
	}

	recordRelayErrorLog(c, relayInfo, err)
}

func recordRelayErrorLog(c *gin.Context, relayInfo *relaycommon.RelayInfo, err *types.NewAPIError) {
	if !constant.ErrorLogEnabled || !types.IsRecordErrorLog(err) {
		return
	}
	// 保存错误日志到mysql中
	userId := c.GetInt("id")
	tokenName := c.GetString("token_name")
	modelName := c.GetString("original_model")
	tokenId := c.GetInt("token_id")
	userGroup := c.GetString("group")
	channelId := c.GetInt("channel_id")
	other := make(map[string]interface{})
	if c.Request != nil && c.Request.URL != nil {
		other["request_path"] = c.Request.URL.Path
	}
	other["error_type"] = err.GetErrorType()
	other["error_code"] = err.GetErrorCode()
	other["status_code"] = err.StatusCode
	other["channel_id"] = channelId
	other["channel_name"] = c.GetString("channel_name")
	other["channel_type"] = c.GetInt("channel_type")
	adminInfo := make(map[string]interface{})
	adminInfo["use_channel"] = c.GetStringSlice("use_channel")
	isMultiKey := common.GetContextKeyBool(c, constant.ContextKeyChannelIsMultiKey)
	if isMultiKey {
		adminInfo["is_multi_key"] = true
		adminInfo["multi_key_index"] = common.GetContextKeyInt(c, constant.ContextKeyChannelMultiKeyIndex)
	}
	service.AppendChannelAffinityAdminInfo(c, adminInfo)
	service.AppendAutoRoutePlanAdminInfo(c, adminInfo)
	if relayInfo != nil && len(relayInfo.RequestAttempts) > 0 {
		if _, isAuto := common.GetContextKeyType[routeplan.AuditRecord](c, constant.ContextKeyAutoRoutePlan); isAuto {
			adminInfo["request_attempts"] = relayInfo.RequestAttempts
		} else {
			other["request_attempts"] = relayInfo.RequestAttempts
		}
	}
	other["admin_info"] = adminInfo
	startTime := common.GetContextKeyTime(c, constant.ContextKeyRequestStartTime)
	if startTime.IsZero() {
		startTime = time.Now()
	}
	useTimeSeconds := int(time.Since(startTime).Seconds())
	model.RecordErrorLog(c, userId, channelId, modelName, tokenName, err.MaskSensitiveErrorWithStatusCode(), tokenId, useTimeSeconds, common.GetContextKeyBool(c, constant.ContextKeyIsStream), userGroup, other)
}

func RelayMidjourney(c *gin.Context) {
	relayInfo, err := relaycommon.GenRelayInfo(c, types.RelayFormatMjProxy, nil, nil)

	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{
			"description": fmt.Sprintf("failed to generate relay info: %s", err.Error()),
			"type":        "upstream_error",
			"code":        4,
		})
		return
	}

	var mjErr *taskdto.MidjourneyResponse
	switch relayInfo.RelayMode {
	case relayconstant.RelayModeMidjourneyNotify:
		mjErr = relay.RelayMidjourneyNotify(c)
	case relayconstant.RelayModeMidjourneyTaskFetch, relayconstant.RelayModeMidjourneyTaskFetchByCondition:
		mjErr = relay.RelayMidjourneyTask(c, relayInfo.RelayMode)
	case relayconstant.RelayModeMidjourneyTaskImageSeed:
		mjErr = relay.RelayMidjourneyTaskImageSeed(c)
	case relayconstant.RelayModeSwapFace:
		mjErr = relay.RelaySwapFace(c, relayInfo)
	default:
		mjErr = relay.RelayMidjourneySubmit(c, relayInfo)
	}
	//err = relayMidjourneySubmit(c, relayMode)
	log.Println(mjErr)
	if mjErr != nil {
		statusCode := http.StatusBadRequest
		if mjErr.Code == 30 {
			mjErr.Result = "当前分组负载已饱和，请稍后再试，或升级账户以提升服务质量。"
			statusCode = http.StatusTooManyRequests
		}
		c.JSON(statusCode, gin.H{
			"description": fmt.Sprintf("%s %s", mjErr.Description, mjErr.Result),
			"type":        "upstream_error",
			"code":        mjErr.Code,
		})
		channelId := c.GetInt("channel_id")
		logger.LogError(c, fmt.Sprintf("relay error (channel #%d, status code %d): %s", channelId, statusCode, fmt.Sprintf("%s %s", mjErr.Description, mjErr.Result)))
	}
}

func RelayNotImplemented(c *gin.Context) {
	err := types.OpenAIError{
		Message: "API not implemented",
		Type:    "new_api_error",
		Param:   "",
		Code:    "api_not_implemented",
	}
	c.JSON(http.StatusNotImplemented, gin.H{
		"error": err,
	})
}

func RelayNotFound(c *gin.Context) {
	err := types.OpenAIError{
		Message: fmt.Sprintf("Invalid URL (%s %s)", c.Request.Method, c.Request.URL.Path),
		Type:    "invalid_request_error",
		Param:   "",
		Code:    "",
	}
	c.JSON(http.StatusNotFound, gin.H{
		"error": err,
	})
}

func RelayTaskFetch(c *gin.Context) {
	relayInfo, err := relaycommon.GenRelayInfo(c, types.RelayFormatTask, nil, nil)
	if err != nil {
		c.JSON(http.StatusInternalServerError, &taskdto.TaskError{
			Code:       "gen_relay_info_failed",
			Message:    err.Error(),
			StatusCode: http.StatusInternalServerError,
		})
		return
	}
	if taskErr := relay.RelayTaskFetch(c, relayInfo.RelayMode); taskErr != nil {
		respondTaskError(c, taskErr)
	}
}

func RelayTask(c *gin.Context) {
	relayInfo, err := relaycommon.GenRelayInfo(c, types.RelayFormatTask, nil, nil)
	if err != nil {
		c.JSON(http.StatusInternalServerError, &taskdto.TaskError{
			Code:       "gen_relay_info_failed",
			Message:    err.Error(),
			StatusCode: http.StatusInternalServerError,
		})
		return
	}

	if taskErr := relay.ResolveOriginTask(c, relayInfo); taskErr != nil {
		respondTaskError(c, taskErr)
		return
	}

	var result *relay.TaskSubmitResult
	var taskErr *taskdto.TaskError
	defer func() {
		if taskErr != nil && relayInfo.Billing != nil {
			relayInfo.Billing.Refund(c)
		}
	}()

	retryParam := &service.RetryParam{
		Ctx:         c,
		TokenGroup:  relayInfo.TokenGroup,
		ModelName:   relayInfo.OriginModelName,
		RequestPath: c.Request.URL.Path,
		Retry:       common.GetPointer(0),
	}

	for ; retryParam.GetRetry() <= common.RetryTimes; retryParam.IncreaseRetry() {
		var channel *model.Channel

		if lockedCh, ok := relayInfo.LockedChannel.(*model.Channel); ok && lockedCh != nil {
			channel = lockedCh
			if retryParam.GetRetry() > 0 {
				if setupErr := middleware.SetupContextForSelectedChannel(c, channel, relayInfo.OriginModelName); setupErr != nil {
					taskErr = service.TaskErrorWrapperLocal(setupErr.Err, "setup_locked_channel_failed", http.StatusInternalServerError)
					break
				}
			}
		} else {
			var channelErr *types.NewAPIError
			channel, channelErr = getChannel(c, relayInfo, retryParam)
			if channelErr != nil {
				logger.LogError(c, channelErr.Error())
				taskErr = service.TaskErrorWrapperLocal(channelErr.Err, "get_channel_failed", http.StatusInternalServerError)
				break
			}
		}

		addUsedChannel(c, channel.Id)
		bodyStorage, bodyErr := common.GetBodyStorage(c)
		if bodyErr != nil {
			if common.IsRequestBodyTooLargeError(bodyErr) || errors.Is(bodyErr, common.ErrRequestBodyTooLarge) {
				taskErr = service.TaskErrorWrapperLocal(bodyErr, "read_request_body_failed", http.StatusRequestEntityTooLarge)
			} else {
				taskErr = service.TaskErrorWrapperLocal(bodyErr, "read_request_body_failed", http.StatusBadRequest)
			}
			break
		}
		c.Request.Body = io.NopCloser(bodyStorage)

		result, taskErr = relay.RelayTaskSubmit(c, relayInfo)
		if taskErr == nil {
			break
		}

		if !taskErr.LocalError {
			processChannelError(c, relayInfo,
				*types.NewChannelError(channel.Id, channel.Type, channel.Name, channel.ChannelInfo.IsMultiKey,
					common.GetContextKeyString(c, constant.ContextKeyChannelKey), channel.GetAutoBan()),
				types.NewOpenAIError(taskErr.Error, types.ErrorCodeBadResponseStatusCode, taskErr.StatusCode))
		}

		if !shouldRetryTaskRelay(c, channel.Id, taskErr, common.RetryTimes-retryParam.GetRetry()) {
			break
		}
	}

	useChannel := c.GetStringSlice("use_channel")
	if len(useChannel) > 1 {
		retryLogStr := fmt.Sprintf("重试：%s", strings.Trim(strings.Join(strings.Fields(fmt.Sprint(useChannel)), "->"), "[]"))
		logger.LogInfo(c, retryLogStr)
	}

	// ── 成功：结算 + 日志 + 插入任务 ──
	if taskErr == nil {
		if settleErr := service.SettleBilling(c, relayInfo, result.Quota); settleErr != nil {
			common.SysError("settle task billing error: " + settleErr.Error())
		}
		service.LogTaskConsumption(c, relayInfo)

		task := model.InitTask(result.Platform, relayInfo)
		task.PrivateData.UpstreamTaskID = result.UpstreamTaskID
		task.PrivateData.BillingSource = relayInfo.BillingSource
		task.PrivateData.SubscriptionId = relayInfo.SubscriptionId
		task.PrivateData.TokenId = relayInfo.TokenId
		task.PrivateData.NodeName = common.NodeName
		task.PrivateData.BillingContext = &model.TaskBillingContext{
			ModelPrice:      relayInfo.PriceData.ModelPrice,
			GroupRatio:      relayInfo.PriceData.GroupRatioInfo.GroupRatio,
			ModelRatio:      relayInfo.PriceData.ModelRatio,
			OtherRatios:     relayInfo.PriceData.OtherRatios(),
			OriginModelName: relayInfo.OriginModelName,
			PerCallBilling:  common.StringsContains(constant.TaskPricePatches, relayInfo.OriginModelName) || relayInfo.PriceData.UsePrice,
		}
		task.Quota = result.Quota
		task.Data = result.TaskData
		task.Action = relayInfo.Action
		if insertErr := task.Insert(); insertErr != nil {
			common.SysError("insert task error: " + insertErr.Error())
		}
	}

	if taskErr != nil {
		respondTaskError(c, taskErr)
	}
}

// respondTaskError 统一输出 Task 错误响应（含 429 限流提示改写）
func respondTaskError(c *gin.Context, taskErr *taskdto.TaskError) {
	if taskErr.StatusCode == http.StatusTooManyRequests {
		taskErr.Message = "当前分组上游负载已饱和，请稍后再试"
	}
	c.JSON(taskErr.StatusCode, taskErr)
}

func shouldRetryTaskRelay(c *gin.Context, channelId int, taskErr *taskdto.TaskError, retryTimes int) bool {
	if taskErr == nil {
		return false
	}
	if service.ShouldSkipRetryAfterChannelAffinityFailure(c) {
		return false
	}
	if retryTimes <= 0 {
		return false
	}
	if _, ok := c.Get("specific_channel_id"); ok {
		return false
	}
	if taskErr.StatusCode == http.StatusTooManyRequests {
		return true
	}
	if taskErr.StatusCode == 307 {
		return true
	}
	if taskErr.StatusCode/100 == 5 {
		// 超时不重试
		if operation_setting.IsAlwaysSkipRetryStatusCode(taskErr.StatusCode) {
			return false
		}
		return true
	}
	if taskErr.StatusCode == http.StatusBadRequest {
		return false
	}
	if taskErr.StatusCode == 408 {
		// azure处理超时不重试
		return false
	}
	if taskErr.LocalError {
		return false
	}
	if taskErr.StatusCode/100 == 2 {
		return false
	}
	return true
}
