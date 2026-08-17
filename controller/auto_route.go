package controller

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net/http"
	"reflect"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/relay"
	relaychannel "github.com/QuantumNous/new-api/relay/channel"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	relayhelper "github.com/QuantumNous/new-api/relay/helper"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/relayconvert/canonical"
	relaytypes "github.com/QuantumNous/new-api/relaykit/types"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/service/routeplan"
	"github.com/gin-gonic/gin"
	"github.com/tidwall/sjson"
)

// Full canonical routing views can require several remote embedding passes,
// especially for long-context requests. Keep selection bounded without
// rejecting valid requests at the former five-second transport deadline.
const autoRouterSelectionTimeout = 60 * time.Second

func prepareAutoRoutePlan(
	c *gin.Context,
	relayInfo *relaycommon.RelayInfo,
	request dto.Request,
	meta *relaytypes.TokenCountMeta,
	inputTokens int,
) *relaytypes.NewAPIError {
	if common.GetContextKeyInt(c, constant.ContextKeyChannelType) != constant.ChannelTypeAuto {
		return nil
	}
	if relayInfo == nil || routeplan.IngressProtocol(relayInfo.RelayFormat) == "" {
		return relaytypes.NewOpenAIError(
			fmt.Errorf("auto channel does not support relay format %s", relayInfo.RelayFormat),
			relaytypes.ErrorCodeNoCompatibleChannel,
			http.StatusBadRequest,
			relaytypes.ErrOptionWithSkipRetry(),
		)
	}

	autoChannel, err := model.CacheGetChannel(common.GetContextKeyInt(c, constant.ContextKeyChannelId))
	if err != nil {
		return relaytypes.NewError(fmt.Errorf("loading auto channel: %w", err), relaytypes.ErrorCodeGetChannelFailed)
	}
	requirements := routeplan.ExtractRequirements(request, meta, inputTokens, relayInfo.IsStream)
	requirements = service.ResolveAutoRouteRequirements(autoChannel, requirements)
	if err := routeplan.ApplyResolvedControls(request, requirements); err != nil {
		common.SetContextKey(c, constant.ContextKeyAutoRoutePlan, routeplan.AuditRecord{
			Plan:         routeplan.Plan{VirtualModel: common.GetContextKeyString(c, constant.ContextKeyOriginalModel)},
			Requirements: requirements, ErrorCode: "contract_resolution_failed",
		})
		return relaytypes.NewOpenAIError(err, relaytypes.ErrorCodeInvalidRequest, http.StatusBadRequest,
			relaytypes.ErrOptionWithSkipRetry())
	}
	canonicalState, err := canonical.Parse(request)
	if err != nil {
		common.SetContextKey(c, constant.ContextKeyAutoRoutePlan, routeplan.AuditRecord{
			Plan:         routeplan.Plan{VirtualModel: common.GetContextKeyString(c, constant.ContextKeyOriginalModel)},
			Requirements: requirements, ErrorCode: "canonical_state_invalid",
		})
		return relaytypes.NewOpenAIError(err, relaytypes.ErrorCodeInvalidRequest, http.StatusBadRequest,
			relaytypes.ErrOptionWithSkipRetry())
	}
	virtualModel := common.GetContextKeyString(c, constant.ContextKeyOriginalModel)
	// Virtual conversation ownership follows the API user, matching virtual
	// cache ownership and remaining stable when a token is rotated.
	tenantScope := fmt.Sprintf("%d", common.GetContextKeyInt(c, constant.ContextKeyUserId))
	reference, hasReference, err := autoCanonicalConversationReference(request)
	if err != nil {
		return autoCanonicalConversationError(c, requirements, virtualModel, "canonical_reference_invalid", err)
	}
	conversationID := strings.TrimSpace(relayInfo.RequestId)
	parentResponseID := ""
	parentRevision := ""
	var parentSnapshot *service.CanonicalConversationSnapshot
	if hasReference {
		parent, resolveErr := service.ResolveCanonicalConversation(c.Request.Context(), service.CanonicalConversationScope{
			Tenant: tenantScope, VirtualModel: virtualModel,
		}, reference)
		if resolveErr != nil {
			return autoCanonicalConversationError(c, requirements, virtualModel, "canonical_reference_unavailable", resolveErr)
		}
		completeHistory, historyErr := autoCanonicalCompleteHistory(parent.State, canonicalState)
		if historyErr != nil {
			return autoCanonicalConversationError(c, requirements, virtualModel, "canonical_history_conflict", historyErr)
		}
		canonicalState, err = service.ContinueCanonicalConversation(parent.State, canonicalState, completeHistory)
		if err != nil {
			return autoCanonicalConversationError(c, requirements, virtualModel, "canonical_history_conflict", err)
		}
		parentSnapshot = parent
		conversationID = parent.ConversationID
		parentResponseID = parent.ResponseID
		parentRevision = parent.CanonicalRevision
	} else {
		canonicalState, err = service.CanonicalStateFromCompleteHistory(canonicalState)
		if err != nil {
			return autoCanonicalConversationError(c, requirements, virtualModel, "canonical_state_invalid", err)
		}
	}
	canonicalTokens := autoCanonicalInputTokens(canonicalState, virtualModel)
	if canonicalTokens > requirements.InputTokens {
		requirements.InputTokens = canonicalTokens
	}
	if _, isCompactionRequest := request.(*dto.OpenAIResponsesCompactionRequest); !isCompactionRequest && parentSnapshot != nil {
		contract := autoChannel.GetOtherSettings().Auto.Contract
		if contract == nil {
			return autoCanonicalConversationError(c, requirements, virtualModel, "canonical_compaction_contract_missing", service.ErrCanonicalCompactionTriggerInvalid)
		}
		decision, triggerErr := service.EvaluateCanonicalCompactionTrigger(
			parentSnapshot, canonicalTokens, requirements.MaxOutputTokens, contract.ContextWindowTokens,
		)
		if triggerErr != nil {
			return autoCanonicalConversationError(c, requirements, virtualModel, "canonical_compaction_trigger_invalid", triggerErr)
		}
		if decision.Trigger {
			return autoCanonicalCompactionError(c, requirements, virtualModel, decision.Action)
		}
	}
	if relayInfo != nil {
		createdAt := relayInfo.StartTime.Unix()
		if relayInfo.StartTime.IsZero() {
			createdAt = time.Now().Unix()
		}
		relayInfo.CanonicalState = &canonicalState
		relayInfo.CanonicalExecution = canonical.NewExecution(relayInfo.RequestId, canonicalState.Revision)
		relayInfo.CanonicalExecution.CanonicalRevision = canonicalState.Revision
		relayInfo.CanonicalConversation = &relaycommon.CanonicalConversationMeta{
			TenantScope: tenantScope, VirtualModel: virtualModel, ConversationID: conversationID,
			ResponseID: strings.TrimSpace(relayInfo.RequestId), ParentResponseID: parentResponseID, ParentRevision: parentRevision,
			CreatedAt: createdAt,
		}
		if err := relayInfo.CanonicalExecution.Advance(canonical.StatusRouting); err != nil {
			return relaytypes.NewError(fmt.Errorf("initialize canonical execution: %w", err), relaytypes.ErrorCodeUpdateDataError, relaytypes.ErrOptionWithSkipRetry())
		}
	}
	requirements.VirtualCache = service.VirtualCacheEnabled()
	if relayInfo != nil {
		relayInfo.VirtualCacheOwnsCacheSemantics = requirements.VirtualCache && !requirements.CacheWrite1h &&
			(requirements.CacheRead || requirements.CacheWrite5m)
	}
	if relayInfo != nil && relayInfo.VirtualCacheOwnsCacheSemantics {
		if err := service.PrepareVirtualCacheQuote(c.Request.Context(), relayInfo, tenantScope, virtualModel); err != nil {
			return relaytypes.NewError(fmt.Errorf("prepare virtual cache quote: %w", err), relaytypes.ErrorCodeUpdateDataError, relaytypes.ErrOptionWithSkipRetry())
		}
	}
	service.PrepareAutoConversationAffinity(c, request, virtualModel)
	affinityCandidate, _ := service.GetPreferredAutoCandidateByAffinity(c)
	billingRequestInput, err := relayhelper.ResolveIncomingBillingExprRequestInput(c, relayInfo)
	if err != nil {
		return relaytypes.NewError(fmt.Errorf("resolve auto route billing request input: %w", err), relaytypes.ErrorCodeUpdateDataError, relaytypes.ErrOptionWithSkipRetry())
	}
	plan, err := service.PlanAutoChannelForSubject(
		c.Request.Context(),
		autoChannel,
		virtualModel,
		c.Request.URL.Path,
		request,
		"",
		requirements,
		&service.AutoRouteSubject{
			Group:               common.GetContextKeyString(c, constant.ContextKeyUsingGroup),
			TokenID:             common.GetContextKeyInt(c, constant.ContextKeyTokenId),
			AffinityCandidate:   affinityCandidate,
			BillingRequestInput: &billingRequestInput,
		},
	)
	record := routeplan.AuditRecord{
		Plan: plan, Requirements: requirements,
		CanonicalSchema: canonicalState.SchemaVersion, CanonicalRevision: canonicalState.Revision,
	}
	if record.Plan.VirtualModel == "" {
		record.Plan.VirtualModel = common.GetContextKeyString(c, constant.ContextKeyOriginalModel)
	}
	if err != nil {
		switch {
		case errors.Is(err, routeplan.ErrContractViolation):
			record.ErrorCode = "contract_violation"
		case errors.Is(err, routeplan.ErrNoEligibleCandidate):
			record.ErrorCode = "no_eligible_candidate"
		case errors.Is(err, routeplan.ErrInvalidRoute), errors.Is(err, service.ErrInvalidAutoChannel):
			record.ErrorCode = "invalid_auto_channel"
		case errors.Is(err, service.ErrAutoRouteDisabled):
			record.ErrorCode = "kill_switch"
		case errors.Is(err, service.ErrAutoRouteRolloutDenied):
			record.ErrorCode = "rollout_denied"
		case errors.Is(err, service.ErrAutoRouteSafetyTripped):
			record.ErrorCode = "automatic_stopline"
		case errors.Is(err, service.ErrAutoRouterUnavailable):
			record.ErrorCode = "auto_router_unavailable"
		default:
			record.ErrorCode = "planner_error"
		}
		common.SetContextKey(c, constant.ContextKeyAutoRoutePlan, record)
		if errors.Is(err, service.ErrAutoRouterUnavailable) {
			return relaytypes.NewOpenAIError(err, relaytypes.ErrorCodeAutoRouterUnavailable, http.StatusServiceUnavailable,
				relaytypes.ErrOptionWithSkipRetry(), relaytypes.ErrOptionWithHideErrMsg("auto router unavailable"))
		}
		if errors.Is(err, routeplan.ErrContractViolation) {
			return relaytypes.NewOpenAIError(
				err,
				relaytypes.ErrorCodeInvalidRequest,
				http.StatusBadRequest,
				relaytypes.ErrOptionWithSkipRetry(),
			)
		}
		return relaytypes.NewOpenAIError(
			err,
			relaytypes.ErrorCodeNoCompatibleChannel,
			http.StatusServiceUnavailable,
			relaytypes.ErrOptionWithSkipRetry(),
			relaytypes.ErrOptionWithHideErrMsg("no compatible channel is available for this request"),
		)
	}
	record.Plan = plan
	record.Requirements = requirements
	common.SetContextKey(c, constant.ContextKeyAutoRoutePlan, record)
	if plan.Planner == "vllm-semantic-router" {
		if err := selectAutoRoute(c, relayInfo, autoChannel); err != nil {
			record, _ = common.GetContextKeyType[routeplan.AuditRecord](c, constant.ContextKeyAutoRoutePlan)
			record.ErrorCode = "auto_router_unavailable"
			common.SetContextKey(c, constant.ContextKeyAutoRoutePlan, record)
			return relaytypes.NewOpenAIError(err, relaytypes.ErrorCodeAutoRouterUnavailable, http.StatusServiceUnavailable,
				relaytypes.ErrOptionWithSkipRetry(), relaytypes.ErrOptionWithHideErrMsg("auto router unavailable"))
		}
	}
	return nil
}

func autoCanonicalConversationReference(request dto.Request) (service.CanonicalConversationReference, bool, error) {
	var responseID string
	var conversationRaw []byte
	switch responses := request.(type) {
	case *dto.OpenAIResponsesRequest:
		responseID = strings.TrimSpace(responses.PreviousResponseID)
		conversationRaw = responses.Conversation
	case *dto.OpenAIResponsesCompactionRequest:
		responseID = strings.TrimSpace(responses.PreviousResponseID)
	default:
		return service.CanonicalConversationReference{}, false, nil
	}
	hasConversation := len(conversationRaw) > 0
	if responseID != "" && hasConversation {
		return service.CanonicalConversationReference{}, false, fmt.Errorf("previous_response_id and conversation cannot be used together")
	}
	if responseID != "" {
		return service.CanonicalConversationReference{ResponseID: responseID}, true, nil
	}
	if !hasConversation {
		return service.CanonicalConversationReference{}, false, nil
	}
	var conversationID string
	if err := common.Unmarshal(conversationRaw, &conversationID); err == nil && strings.TrimSpace(conversationID) != "" {
		return service.CanonicalConversationReference{ConversationID: strings.TrimSpace(conversationID)}, true, nil
	}
	var conversation struct {
		ID       string `json:"id"`
		Revision string `json:"revision,omitempty"`
	}
	if err := common.Unmarshal(conversationRaw, &conversation); err != nil || strings.TrimSpace(conversation.ID) == "" {
		return service.CanonicalConversationReference{}, false, fmt.Errorf("conversation must contain a virtual conversation id")
	}
	return service.CanonicalConversationReference{
		ConversationID: strings.TrimSpace(conversation.ID), ExpectedRevision: strings.TrimSpace(conversation.Revision),
	}, true, nil
}

func autoCanonicalCompleteHistory(parent, incoming canonical.State) (bool, error) {
	if len(parent.Turns) == 0 || len(incoming.Turns) == 0 {
		return false, nil
	}
	if reflect.DeepEqual(parent.Turns[0], incoming.Turns[0]) {
		return true, nil
	}
	for _, turn := range incoming.Turns {
		if strings.EqualFold(strings.TrimSpace(turn.Role), "assistant") {
			return false, service.ErrCanonicalConversationHistory
		}
	}
	return false, nil
}

func autoCanonicalInputTokens(state canonical.State, virtualModel string) int64 {
	var total int64
	for _, unit := range state.PrefixUnits() {
		total += int64(service.CountTokenInput(unit, virtualModel))
	}
	return total
}

func autoCanonicalConversationError(
	c *gin.Context,
	requirements routeplan.Requirements,
	virtualModel, auditCode string,
	err error,
) *relaytypes.NewAPIError {
	common.SetContextKey(c, constant.ContextKeyAutoRoutePlan, routeplan.AuditRecord{
		Plan: routeplan.Plan{VirtualModel: virtualModel}, Requirements: requirements, ErrorCode: auditCode,
	})
	if errors.Is(err, service.ErrCanonicalConversationUnavailable) {
		return relaytypes.NewOpenAIError(err, relaytypes.ErrorCodeUpdateDataError, http.StatusServiceUnavailable,
			relaytypes.ErrOptionWithSkipRetry(), relaytypes.ErrOptionWithHideErrMsg("virtual conversation state is unavailable"))
	}
	return relaytypes.NewOpenAIError(err, relaytypes.ErrorCodeInvalidRequest, http.StatusBadRequest,
		relaytypes.ErrOptionWithSkipRetry(), relaytypes.ErrOptionWithHideErrMsg("virtual conversation reference is invalid"))
}

func autoCanonicalCompactionError(
	c *gin.Context,
	requirements routeplan.Requirements,
	virtualModel string,
	action service.CanonicalCompactionAction,
) *relaytypes.NewAPIError {
	common.SetContextKey(c, constant.ContextKeyAutoRoutePlan, routeplan.AuditRecord{
		Plan: routeplan.Plan{VirtualModel: virtualModel}, Requirements: requirements,
		CanonicalRevision: action.ParentRevision, ErrorCode: "canonical_compaction_pending",
	})
	metadata, err := common.Marshal(struct {
		Action string                            `json:"action"`
		Detail service.CanonicalCompactionAction `json:"detail"`
	}{Action: "compact", Detail: action})
	if err != nil {
		return relaytypes.NewOpenAIError(
			fmt.Errorf("encode canonical compaction action: %w", err),
			relaytypes.ErrorCodeInvalidRequest,
			http.StatusBadRequest,
			relaytypes.ErrOptionWithSkipRetry(),
		)
	}
	return relaytypes.WithOpenAIError(relaytypes.OpenAIError{
		Message:  "context window exceeded; compact the durable conversation before continuing",
		Type:     string(relaytypes.ErrorCodeInvalidRequest),
		Code:     relaytypes.ErrorCodeInvalidRequest,
		Metadata: metadata,
	}, http.StatusBadRequest, relaytypes.ErrOptionWithSkipRetry())
}

func selectAutoRoute(c *gin.Context, relayInfo *relaycommon.RelayInfo, autoChannel *model.Channel) error {
	routerChannel, err := service.ResolveAutoRouterChannel(autoChannel, c.Request.URL.Path)
	if err != nil {
		return err
	}
	key, keyIndex, keyErr := routerChannel.GetNextEnabledKey()
	if keyErr != nil {
		return fmt.Errorf("%w: %v", service.ErrAutoRouterUnavailable, keyErr)
	}
	apiType, ok := common.ChannelType2APIType(routerChannel.Type)
	if !ok {
		return fmt.Errorf("%w: semantic router channel type is unsupported", service.ErrAutoRouterUnavailable)
	}
	routerInfo := *relayInfo
	routerInfo.ChannelMeta = &relaycommon.ChannelMeta{
		ChannelType: routerChannel.Type, ChannelId: routerChannel.Id,
		ChannelIsMultiKey: routerChannel.ChannelInfo.IsMultiKey, ChannelMultiKeyIndex: keyIndex,
		ChannelBaseUrl: routerChannel.GetBaseURL(), ApiType: apiType, ApiKey: key,
		ChannelCreateTime: routerChannel.CreatedTime, HeadersOverride: routerChannel.GetHeaderOverride(),
		ChannelSetting: routerChannel.GetSetting(), ChannelOtherSettings: routerChannel.GetOtherSettings(),
		UpstreamModelName: autoChannel.GetOtherSettings().Auto.Router.Model,
	}
	adaptor := relay.GetAdaptor(apiType)
	if adaptor == nil {
		return fmt.Errorf("%w: semantic router adaptor is unavailable", service.ErrAutoRouterUnavailable)
	}
	adaptor.Init(&routerInfo)
	routerConfig := autoChannel.GetOtherSettings().Auto.Router
	bodyStorage, err := common.GetBodyStorage(c)
	if err != nil {
		return fmt.Errorf("%w: read semantic request: %v", service.ErrAutoRouterUnavailable, err)
	}
	bodyBytes, err := bodyStorage.Bytes()
	if err != nil {
		return fmt.Errorf("%w: replay semantic request: %v", service.ErrAutoRouterUnavailable, err)
	}
	if relayInfo.CanonicalState != nil {
		record, ok := common.GetContextKeyType[routeplan.AuditRecord](c, constant.ContextKeyAutoRoutePlan)
		if !ok {
			return fmt.Errorf("%w: auto route plan is unavailable", service.ErrAutoRouterUnavailable)
		}
		selectionFacts := record.Plan.SelectionFacts()
		views, viewErr := relayInfo.CanonicalState.RoutingViews()
		if viewErr != nil {
			return fmt.Errorf("%w: build canonical routing views: %v", service.ErrAutoRouterUnavailable, viewErr)
		}
		queryBytes, queryErr := common.Marshal(views.CurrentTaskView())
		if queryErr != nil {
			return fmt.Errorf("%w: encode current task view: %v", service.ErrAutoRouterUnavailable, queryErr)
		}
		query := string(queryBytes)
		bodyBytes, err = encodeAutoSelectionRequest(routerConfig.TargetProtocol, routerInfo.UpstreamModelName,
			query, views, selectionFacts)
		if err != nil {
			return fmt.Errorf("%w: encode canonical routing views: %v", service.ErrAutoRouterUnavailable, err)
		}
	}
	bodyBytes, err = sjson.SetBytes(bodyBytes, "model", routerInfo.UpstreamModelName)
	if err != nil {
		return fmt.Errorf("%w: set semantic router model: %v", service.ErrAutoRouterUnavailable, err)
	}
	selectionPath := "/v1/chat/completions"
	if routerConfig.TargetProtocol == dto.AutoTargetResponses {
		selectionPath = "/v1/responses"
	}
	requestURL := relaycommon.GetFullRequestURL(routerInfo.ChannelBaseUrl, selectionPath, routerChannel.Type)
	selectionContext, cancelSelection := context.WithTimeout(c.Request.Context(), autoRouterSelectionTimeout)
	defer cancelSelection()
	selectionStarted := time.Now()
	defer func() {
		selectionLatencyMS := time.Since(selectionStarted).Milliseconds()
		record, ok := common.GetContextKeyType[routeplan.AuditRecord](c, constant.ContextKeyAutoRoutePlan)
		if !ok {
			return
		}
		record.SelectionLatencyMS = &selectionLatencyMS
		common.SetContextKey(c, constant.ContextKeyAutoRoutePlan, record)
	}()
	resp, err := relaychannel.DoAutoRouterSelectionRequest(selectionContext, adaptor, c, &routerInfo, requestURL, bytes.NewReader(bodyBytes))
	if err != nil {
		return fmt.Errorf("%w: %v", service.ErrAutoRouterUnavailable, err)
	}
	defer resp.Body.Close()
	return service.ApplyAutoRouterSelection(c, resp.StatusCode, resp.Header, resp.Body)
}

func encodeAutoSelectionRequest(
	targetProtocol, modelName, query string,
	routingViews canonical.RoutingViews,
	selectionFacts routeplan.SelectionFacts,
) ([]byte, error) {
	if targetProtocol == dto.AutoTargetResponses {
		return common.Marshal(struct {
			Model          string                   `json:"model"`
			Input          string                   `json:"input"`
			RoutingViews   canonical.RoutingViews   `json:"_auto_routing_views"`
			SelectionFacts routeplan.SelectionFacts `json:"_auto_selection_facts"`
		}{Model: modelName, Input: query, RoutingViews: routingViews, SelectionFacts: selectionFacts})
	}
	return common.Marshal(struct {
		Model          string                   `json:"model"`
		Messages       []dto.Message            `json:"messages"`
		RoutingViews   canonical.RoutingViews   `json:"_auto_routing_views"`
		SelectionFacts routeplan.SelectionFacts `json:"_auto_selection_facts"`
	}{
		Model: modelName,
		// VSR validates messages before applying the canonical routing view.
		Messages:       []dto.Message{{Role: "user", Content: query}},
		RoutingViews:   routingViews,
		SelectionFacts: selectionFacts,
	})
}

func GetAutoRouteSafetyStates(c *gin.Context) {
	states, err := model.ListAutoRouteSafetyStates(c.Request.Context())
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"success": false, "message": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"success": true, "data": states})
}

func ResetAutoRouteSafetyState(c *gin.Context) {
	var request struct {
		VirtualModel string `json:"virtual_model"`
	}
	if err := c.ShouldBindJSON(&request); err != nil || request.VirtualModel == "" {
		c.JSON(http.StatusBadRequest, gin.H{"success": false, "message": "virtual_model is required"})
		return
	}
	if err := model.ResetAutoRouteSafetyState(c.Request.Context(), request.VirtualModel); err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"success": false, "message": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"success": true})
}

func GetAutoCandidateHealthStates(c *gin.Context) {
	states, err := model.ListAutoCandidateHealthStates(c.Request.Context())
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"success": false, "message": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"success": true, "data": states})
}

func ResetAutoCandidateHealthState(c *gin.Context) {
	var request struct {
		ChannelID int `json:"channel_id"`
	}
	if err := c.ShouldBindJSON(&request); err != nil || request.ChannelID <= 0 {
		c.JSON(http.StatusBadRequest, gin.H{"success": false, "message": "channel_id must be positive"})
		return
	}
	if err := model.ResetAutoCandidateHealthState(c.Request.Context(), request.ChannelID); err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"success": false, "message": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"success": true})
}
