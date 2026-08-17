package service

import (
	"encoding/base64"
	"fmt"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/logger"
	"github.com/QuantumNous/new-api/pkg/billingexpr"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/QuantumNous/new-api/service/routeplan"
	hosttypes "github.com/QuantumNous/new-api/types"

	"github.com/gin-gonic/gin"
)

// attachQuotaSaturationToOther nests a quota saturation marker under
// other.admin_info.quota_saturation. Nesting under admin_info makes it
// admin-only for free, since model.formatUserLogs strips the whole admin_info
// object for non-admin viewers. Creates admin_info if absent. No-op when the
// clamp is nil (the common case: no saturation happened).
func attachQuotaSaturationToOther(other map[string]interface{}, clamp *common.QuotaClamp) {
	if clamp == nil || other == nil {
		return
	}
	adminInfo, ok := other["admin_info"].(map[string]interface{})
	if !ok || adminInfo == nil {
		adminInfo = map[string]interface{}{}
		other["admin_info"] = adminInfo
	}
	adminInfo["quota_saturation"] = clamp.AuditMap()
}

// attachQuotaSaturation records the request's quota clamp (if any) onto the
// consume log's other.admin_info and emits a request-correlated backend audit
// line. Called right before RecordConsumeLog on the text/audio/wss paths.
func attachQuotaSaturation(ctx *gin.Context, relayInfo *relaycommon.RelayInfo, other map[string]interface{}) {
	if relayInfo == nil {
		return
	}
	clamp := relayInfo.QuotaClamp
	if clamp == nil {
		return
	}
	attachQuotaSaturationToOther(other, clamp)
	logger.LogWarn(ctx, fmt.Sprintf("quota saturation on consume log: op=%s kind=%s original=%g clamped=%d user=%d model=%s",
		clamp.Op, clamp.Kind, clamp.Original, clamp.Clamped, relayInfo.UserId, relayInfo.OriginModelName))
}

func appendRequestPath(ctx *gin.Context, relayInfo *relaycommon.RelayInfo, other map[string]interface{}) {
	if other == nil {
		return
	}
	if ctx != nil && ctx.Request != nil && ctx.Request.URL != nil {
		if path := ctx.Request.URL.Path; path != "" {
			other["request_path"] = path
			return
		}
	}
	if relayInfo != nil && relayInfo.RequestURLPath != "" {
		path := relayInfo.RequestURLPath
		if idx := strings.Index(path, "?"); idx != -1 {
			path = path[:idx]
		}
		other["request_path"] = path
	}
}

func GenerateTextOtherInfo(ctx *gin.Context, relayInfo *relaycommon.RelayInfo, modelRatio, groupRatio, completionRatio float64,
	cacheTokens int, cacheRatio float64, modelPrice float64, userGroupRatio float64) map[string]interface{} {
	other := make(map[string]interface{})
	other["model_ratio"] = modelRatio
	other["group_ratio"] = groupRatio
	other["completion_ratio"] = completionRatio
	other["cache_tokens"] = cacheTokens
	other["cache_ratio"] = cacheRatio
	other["model_price"] = modelPrice
	other["user_group_ratio"] = userGroupRatio
	other["frt"] = float64(relayInfo.FirstResponseTime.UnixMilli() - relayInfo.StartTime.UnixMilli())
	if relayInfo.ReasoningEffort != "" {
		other["reasoning_effort"] = relayInfo.ReasoningEffort
	}
	if relayInfo.IsModelMapped {
		other["is_model_mapped"] = true
		if _, isAuto := common.GetContextKeyType[routeplan.AuditRecord](ctx, constant.ContextKeyAutoRoutePlan); !isAuto {
			other["upstream_model_name"] = relayInfo.UpstreamModelName
		}
	}

	isSystemPromptOverwritten := common.GetContextKeyBool(ctx, constant.ContextKeySystemPromptOverride)
	if isSystemPromptOverwritten {
		other["is_system_prompt_overwritten"] = true
	}

	adminInfo := make(map[string]interface{})
	adminInfo["use_channel"] = ctx.GetStringSlice("use_channel")
	isMultiKey := common.GetContextKeyBool(ctx, constant.ContextKeyChannelIsMultiKey)
	if isMultiKey {
		adminInfo["is_multi_key"] = true
		adminInfo["multi_key_index"] = common.GetContextKeyInt(ctx, constant.ContextKeyChannelMultiKeyIndex)
	}

	isLocalCountTokens := common.GetContextKeyBool(ctx, constant.ContextKeyLocalCountTokens)
	if isLocalCountTokens {
		adminInfo["local_count_tokens"] = isLocalCountTokens
	}

	AppendChannelAffinityAdminInfo(ctx, adminInfo)
	AppendAutoRoutePlanAdminInfo(ctx, adminInfo)
	appendVirtualCacheAdminInfo(relayInfo, adminInfo)
	if _, isAuto := common.GetContextKeyType[routeplan.AuditRecord](ctx, constant.ContextKeyAutoRoutePlan); isAuto && relayInfo.IsModelMapped {
		adminInfo["upstream_model_name"] = relayInfo.UpstreamModelName
	}

	other["admin_info"] = adminInfo
	appendRequestPath(ctx, relayInfo, other)
	appendRequestAttempts(relayInfo, other)
	appendRequestConversionChain(relayInfo, other)
	appendFinalRequestFormat(relayInfo, other)
	appendBillingInfo(relayInfo, other)
	appendParamOverrideInfo(relayInfo, other)
	appendStreamStatus(relayInfo, other)
	if _, isAuto := common.GetContextKeyType[routeplan.AuditRecord](ctx, constant.ContextKeyAutoRoutePlan); isAuto {
		for _, key := range []string{"request_attempts", "request_conversion", "claude"} {
			if value, exists := other[key]; exists {
				adminInfo[key] = value
				delete(other, key)
			}
		}
	}
	return other
}

func appendVirtualCacheAdminInfo(relayInfo *relaycommon.RelayInfo, adminInfo map[string]interface{}) {
	if relayInfo == nil || adminInfo == nil || relayInfo.VirtualCacheQuote == nil {
		return
	}
	quote := relayInfo.VirtualCacheQuote
	evidence := map[string]interface{}{
		"policy_revision":    VirtualCachePolicyRevision,
		"tokenizer_revision": VirtualCacheTokenizerRevision,
		"prefix_hash":        quote.PrefixHash,
		"status":             quote.Status,
		"total_tokens":       quote.TotalTokens,
		"read_tokens":        quote.ReadTokens,
		"write_tokens":       quote.WriteTokens,
		"degraded":           relayInfo.VirtualCacheDegraded,
	}
	for index := len(relayInfo.RequestAttempts) - 1; index >= 0; index-- {
		attempt := relayInfo.RequestAttempts[index]
		if attempt.Outcome != relaycommon.RequestAttemptOutcomeSuccess && attempt.Outcome != "" {
			continue
		}
		evidence["provider_read_tokens"] = attempt.CacheReadTokens
		evidence["provider_write_tokens"] = attempt.CacheWriteTokens5m + attempt.CacheWriteTokens1h
		break
	}
	adminInfo["virtual_cache"] = evidence
}

// AppendAutoRoutePlanAdminInfo attaches the routing decision to admin-only log
// metadata. It deliberately omits physical model names and channel IDs.
func AppendAutoRoutePlanAdminInfo(ctx *gin.Context, adminInfo map[string]interface{}) {
	if ctx == nil || adminInfo == nil {
		return
	}
	record, ok := common.GetContextKeyType[routeplan.AuditRecord](ctx, constant.ContextKeyAutoRoutePlan)
	if !ok {
		return
	}
	plan := record.Plan
	selectedCandidate := plan.Selected.CandidateID
	if plan.Semantic != nil && plan.Semantic.CandidateID != "" {
		selectedCandidate = plan.Semantic.CandidateID
	}
	rejections := make([]map[string]interface{}, 0, len(plan.Rejections))
	for _, rejection := range plan.Rejections {
		reasons := make([]string, 0, len(rejection.Reasons))
		for _, reason := range rejection.Reasons {
			reasons = append(reasons, string(reason))
		}
		rejections = append(rejections, map[string]interface{}{
			"candidate": rejection.CandidateID,
			"reasons":   reasons,
		})
	}
	observations := make([]map[string]interface{}, 0, len(plan.Observations))
	for _, observation := range plan.Observations {
		reasons := make([]string, 0, len(observation.Reasons))
		for _, reason := range observation.Reasons {
			reasons = append(reasons, string(reason))
		}
		observations = append(observations, map[string]interface{}{
			"candidate": observation.CandidateID,
			"reasons":   reasons,
		})
	}
	autoRoute := map[string]interface{}{
		"virtual_model":      plan.VirtualModel,
		"planner":            plan.Planner,
		"canonical_schema":   record.CanonicalSchema,
		"canonical_revision": record.CanonicalRevision,
		"selected_candidate": selectedCandidate,
		"reason":             string(plan.Reason),
		"switched":           plan.Switched,
		"error_code":         record.ErrorCode,
		"requirements": map[string]interface{}{
			"ingress_protocol":        record.Requirements.IngressProtocol,
			"input_tokens":            record.Requirements.InputTokens,
			"max_output_tokens":       record.Requirements.MaxOutputTokens,
			"tools":                   record.Requirements.Tools,
			"required_tool_choice":    record.Requirements.RequiredToolChoice,
			"parallel_tools":          record.Requirements.ParallelTools,
			"structured_output":       record.Requirements.StructuredOutput,
			"reasoning":               record.Requirements.Reasoning,
			"requested_thinking_mode": record.Requirements.RequestedThinkingMode,
			"thinking_mode":           record.Requirements.ThinkingMode,
			"requested_effort":        record.Requirements.RequestedEffort,
			"resolved_effort":         record.Requirements.ResolvedEffort,
			"streaming":               record.Requirements.Streaming,
			"cache_read":              record.Requirements.CacheRead,
			"cache_write_5m":          record.Requirements.CacheWrite5m,
			"cache_write_1h":          record.Requirements.CacheWrite1h,
			"virtual_cache":           record.Requirements.VirtualCache,
		},
		"rejections":           rejections,
		"profile_observations": observations,
	}
	if record.RouteTotalLatencyMS != nil {
		autoRoute["route_total_ms"] = *record.RouteTotalLatencyMS
	}
	if record.SelectionLatencyMS != nil {
		autoRoute["selection_latency_ms"] = *record.SelectionLatencyMS
	}
	if runtime := plan.Runtime[selectedCandidate]; runtime.Samples > 0 || runtime.InFlight > 0 {
		autoRoute["selected_runtime"] = map[string]interface{}{
			"samples":                         runtime.Samples,
			"e2e_samples":                     runtime.E2ESamples,
			"ttft_samples":                    runtime.TTFTSamples,
			"response_header_samples":         runtime.ResponseHeaderSamples,
			"success_rate_bps":                runtime.SuccessRateBPS,
			"provider_failure_rate_bps":       runtime.ProviderFailureRateBPS,
			"rate_limited_rate_bps":           runtime.RateLimitedRateBPS,
			"server_error_rate_bps":           runtime.ServerErrorRateBPS,
			"average_response_header_ms":      runtime.AverageResponseHeaderMS,
			"p95_ttft_ms":                     runtime.P95TTFTMS,
			"p95_ttft_overflow":               runtime.P95TTFTOverflow,
			"p95_e2e_ms":                      runtime.P95E2EMS,
			"p95_e2e_overflow":                runtime.P95E2EOverflow,
			"tpot_samples":                    runtime.TPOTSamples,
			"p95_tpot_micros":                 runtime.P95TPOTMicros,
			"p95_tpot_overflow":               runtime.P95TPOTOverflow,
			"in_flight":                       runtime.InFlight,
			"cache_hit_rate_bps":              runtime.CacheHitRateBPS,
			"throughput_milli_tokens_per_sec": runtime.ThroughputMilliTokensPerSecond,
			"long_samples":                    runtime.LongSamples,
			"long_success_rate_bps":           runtime.LongSuccessRateBPS,
			"long_e2e_samples":                runtime.LongE2ESamples,
			"long_p95_e2e_ms":                 runtime.LongP95E2EMS,
			"long_p95_e2e_overflow":           runtime.LongP95E2EOverflow,
			"long_tpot_samples":               runtime.LongTPOTSamples,
			"long_p95_tpot_micros":            runtime.LongP95TPOTMicros,
			"long_p95_tpot_overflow":          runtime.LongP95TPOTOverflow,
			"capacity_known":                  runtime.CapacityLimit > 0,
			"capacity_active":                 runtime.CapacityActive,
			"capacity_limit":                  runtime.CapacityLimit,
			"capacity_headroom_bps":           runtime.CapacityHeadroomBPS(),
			"retry_after_until_ms":            runtime.RetryAfterUntilMS,
			"durable_evidence":                runtime.DurableEvidence,
			"evidence_truncated":              runtime.EvidenceTruncated,
		}
	}
	semantic := plan.Semantic
	if semantic != nil {
		semanticInfo := map[string]interface{}{
			"status":            semantic.Status,
			"candidate":         semantic.CandidateID,
			"agrees":            semantic.Agrees,
			"category":          semantic.Category,
			"confidence":        semantic.Confidence,
			"prompt_truncated":  semantic.PromptTruncated,
			"ranked_candidates": semantic.RankedCandidates,
		}
		if record.RouteTotalLatencyMS != nil {
			semanticInfo["latency_ms"] = *record.RouteTotalLatencyMS
		}
		if semantic.Decision != "" {
			semanticInfo["decision"] = semantic.Decision
		}
		if semantic.Complexity != "" {
			semanticInfo["complexity"] = semantic.Complexity
		}
		if semantic.AdviceVersion != "" {
			semanticInfo["advice_version"] = semantic.AdviceVersion
		}
		if semantic.AdviceCategory != "" {
			semanticInfo["advice_category"] = semantic.AdviceCategory
		}
		if semantic.SuggestedThinkingMode != "" {
			semanticInfo["suggested_thinking_mode"] = semantic.SuggestedThinkingMode
		}
		if semantic.SuggestedEffort != "" {
			semanticInfo["suggested_effort"] = semantic.SuggestedEffort
		}
		if semantic.Applied {
			semanticInfo["advice_applied"] = true
		}
		if semantic.ApplyReason != "" {
			semanticInfo["advice_apply_reason"] = semantic.ApplyReason
		}
		if semantic.ReplayID != "" {
			semanticInfo["replay_id"] = semantic.ReplayID
		}
		if len(semantic.Signals) > 0 {
			semanticInfo["signals"] = semantic.Signals
		}
		if len(semantic.MatchedRules) > 0 {
			semanticInfo["matched_rules"] = semantic.MatchedRules
		}
		if semantic.OperationalDecision != nil {
			semanticInfo["operational_decision"] = semantic.OperationalDecision
		}
		autoRoute["semantic_shadow"] = semanticInfo
	}
	adminInfo["auto_route"] = autoRoute
}

func appendParamOverrideInfo(relayInfo *relaycommon.RelayInfo, other map[string]interface{}) {
	if relayInfo == nil || other == nil || len(relayInfo.ParamOverrideAudit) == 0 {
		return
	}
	other["po"] = relayInfo.ParamOverrideAudit
}

func appendStreamStatus(relayInfo *relaycommon.RelayInfo, other map[string]interface{}) {
	if relayInfo == nil || other == nil || !relayInfo.IsStream || relayInfo.StreamStatus == nil {
		return
	}
	ss := relayInfo.StreamStatus
	status := "ok"
	if !ss.IsNormalEnd() || ss.HasErrors() {
		status = "error"
	}
	streamInfo := map[string]interface{}{
		"status":     status,
		"end_reason": string(ss.EndReason),
	}
	if ss.TerminalEvent != "" {
		streamInfo["terminal_event"] = ss.TerminalEvent
		streamInfo["terminal_flush_attempted"] = ss.TerminalFlushAttempted
		streamInfo["terminal_flush_succeeded"] = ss.TerminalFlushSucceeded
	}
	streamInfo["handler_returned"] = ss.HandlerReturned
	if ss.EndError != nil {
		streamInfo["end_error"] = ss.EndError.Error()
	}
	if ss.ErrorCount > 0 {
		streamInfo["error_count"] = ss.ErrorCount
		messages := make([]string, 0, len(ss.Errors))
		for _, e := range ss.Errors {
			messages = append(messages, e.Message)
		}
		streamInfo["errors"] = messages
	}
	other["stream_status"] = streamInfo
}

func appendBillingInfo(relayInfo *relaycommon.RelayInfo, other map[string]interface{}) {
	if relayInfo == nil || other == nil {
		return
	}
	// billing_source: "wallet" or "subscription"
	if relayInfo.BillingSource != "" {
		other["billing_source"] = relayInfo.BillingSource
	}
	if relayInfo.UserSetting.BillingPreference != "" {
		other["billing_preference"] = relayInfo.UserSetting.BillingPreference
	}
	if relayInfo.BillingSource == "subscription" {
		if relayInfo.SubscriptionId != 0 {
			other["subscription_id"] = relayInfo.SubscriptionId
		}
		if relayInfo.SubscriptionPreConsumed > 0 {
			other["subscription_pre_consumed"] = relayInfo.SubscriptionPreConsumed
		}
		// post_delta: settlement delta applied after actual usage is known (can be negative for refund)
		if relayInfo.SubscriptionPostDelta != 0 {
			other["subscription_post_delta"] = relayInfo.SubscriptionPostDelta
		}
		if relayInfo.SubscriptionPlanId != 0 {
			other["subscription_plan_id"] = relayInfo.SubscriptionPlanId
		}
		if relayInfo.SubscriptionPlanTitle != "" {
			other["subscription_plan_title"] = relayInfo.SubscriptionPlanTitle
		}
		// Compute "this request" subscription consumed + remaining
		consumed := relayInfo.SubscriptionPreConsumed + relayInfo.SubscriptionPostDelta
		usedFinal := relayInfo.SubscriptionAmountUsedAfterPreConsume + relayInfo.SubscriptionPostDelta
		if consumed < 0 {
			consumed = 0
		}
		if usedFinal < 0 {
			usedFinal = 0
		}
		if relayInfo.SubscriptionAmountTotal > 0 {
			remain := relayInfo.SubscriptionAmountTotal - usedFinal
			if remain < 0 {
				remain = 0
			}
			other["subscription_total"] = relayInfo.SubscriptionAmountTotal
			other["subscription_used"] = usedFinal
			other["subscription_remain"] = remain
		}
		if consumed > 0 {
			other["subscription_consumed"] = consumed
		}
		// Wallet quota is not deducted when billed from subscription.
		other["wallet_quota_deducted"] = 0
	}
}

func appendRequestAttempts(relayInfo *relaycommon.RelayInfo, other map[string]interface{}) {
	if relayInfo == nil || other == nil || len(relayInfo.RequestAttempts) == 0 {
		return
	}
	other["request_attempts"] = relayInfo.RequestAttempts
}

func appendRequestConversionChain(relayInfo *relaycommon.RelayInfo, other map[string]interface{}) {
	if relayInfo == nil || other == nil {
		return
	}
	formats := relayInfo.RequestConversionChain
	if len(relayInfo.RequestAttempts) > 0 {
		formats = relayInfo.SuccessfulRequestConversion()
	}
	if len(formats) == 0 {
		return
	}
	chain := make([]string, 0, len(formats))
	for _, f := range formats {
		switch f {
		case types.RelayFormatOpenAI:
			chain = append(chain, "OpenAI Compatible")
		case types.RelayFormatClaude:
			chain = append(chain, "Claude Messages")
		case types.RelayFormatGemini:
			chain = append(chain, "Google Gemini")
		case types.RelayFormatOpenAIResponses:
			chain = append(chain, "OpenAI Responses")
		default:
			chain = append(chain, string(f))
		}
	}
	if len(chain) == 0 {
		return
	}
	other["request_conversion"] = chain
}

func appendFinalRequestFormat(relayInfo *relaycommon.RelayInfo, other map[string]interface{}) {
	if relayInfo == nil || other == nil {
		return
	}
	if relayInfo.GetFinalRequestRelayFormat() == types.RelayFormatClaude {
		// claude indicates the final upstream request format is Claude Messages.
		// Frontend log rendering uses this to keep the original Claude input display.
		other["claude"] = true
	}
}

func GenerateWssOtherInfo(ctx *gin.Context, relayInfo *relaycommon.RelayInfo, usage *dto.RealtimeUsage, modelRatio, groupRatio, completionRatio, audioRatio, audioCompletionRatio, modelPrice, userGroupRatio float64) map[string]interface{} {
	info := GenerateTextOtherInfo(ctx, relayInfo, modelRatio, groupRatio, completionRatio, 0, 0.0, modelPrice, userGroupRatio)
	info["ws"] = true
	info["audio_input"] = usage.InputTokenDetails.AudioTokens
	info["audio_output"] = usage.OutputTokenDetails.AudioTokens
	info["text_input"] = usage.InputTokenDetails.TextTokens
	info["text_output"] = usage.OutputTokenDetails.TextTokens
	info["audio_ratio"] = audioRatio
	info["audio_completion_ratio"] = audioCompletionRatio
	return info
}

func GenerateAudioOtherInfo(ctx *gin.Context, relayInfo *relaycommon.RelayInfo, usage *dto.Usage, modelRatio, groupRatio, completionRatio, audioRatio, audioCompletionRatio, modelPrice, userGroupRatio float64) map[string]interface{} {
	info := GenerateTextOtherInfo(ctx, relayInfo, modelRatio, groupRatio, completionRatio, 0, 0.0, modelPrice, userGroupRatio)
	info["audio"] = true
	info["audio_input"] = usage.PromptTokensDetails.AudioTokens
	info["audio_output"] = usage.CompletionTokenDetails.AudioTokens
	info["text_input"] = usage.PromptTokensDetails.TextTokens
	info["text_output"] = usage.CompletionTokenDetails.TextTokens
	info["audio_ratio"] = audioRatio
	info["audio_completion_ratio"] = audioCompletionRatio
	return info
}

func GenerateClaudeOtherInfo(ctx *gin.Context, relayInfo *relaycommon.RelayInfo, modelRatio, groupRatio, completionRatio float64,
	cacheTokens int, cacheRatio float64,
	cacheCreationTokens int, cacheCreationRatio float64,
	cacheCreationTokens5m int, cacheCreationRatio5m float64,
	cacheCreationTokens1h int, cacheCreationRatio1h float64,
	modelPrice float64, userGroupRatio float64) map[string]interface{} {
	info := GenerateTextOtherInfo(ctx, relayInfo, modelRatio, groupRatio, completionRatio, cacheTokens, cacheRatio, modelPrice, userGroupRatio)
	info["claude"] = true
	info["cache_creation_tokens"] = cacheCreationTokens
	info["cache_creation_ratio"] = cacheCreationRatio
	if cacheCreationTokens5m != 0 {
		info["cache_creation_tokens_5m"] = cacheCreationTokens5m
		info["cache_creation_ratio_5m"] = cacheCreationRatio5m
	}
	if cacheCreationTokens1h != 0 {
		info["cache_creation_tokens_1h"] = cacheCreationTokens1h
		info["cache_creation_ratio_1h"] = cacheCreationRatio1h
	}
	return info
}

func GenerateMjOtherInfo(relayInfo *relaycommon.RelayInfo, priceData hosttypes.PriceData) map[string]interface{} {
	other := make(map[string]interface{})
	other["model_price"] = priceData.ModelPrice
	other["group_ratio"] = priceData.GroupRatioInfo.GroupRatio
	if priceData.GroupRatioInfo.HasSpecialRatio {
		other["user_group_ratio"] = priceData.GroupRatioInfo.GroupSpecialRatio
	}
	appendRequestPath(nil, relayInfo, other)
	return other
}

// InjectTieredBillingInfo overlays tiered billing fields onto an existing
// module-specific other map. Call this after GenerateTextOtherInfo /
// GenerateClaudeOtherInfo / etc. when the request used tiered_expr billing.
func InjectTieredBillingInfo(other map[string]interface{}, relayInfo *relaycommon.RelayInfo, result *billingexpr.TieredResult) {
	if relayInfo == nil || other == nil {
		return
	}
	snap := relayInfo.TieredBillingSnapshot
	if snap == nil {
		return
	}
	other["billing_mode"] = "tiered_expr"
	other["expr_b64"] = base64.StdEncoding.EncodeToString([]byte(snap.ExprString))
	if result != nil {
		other["matched_tier"] = result.MatchedTier
		if len(result.RequestRules) > 0 {
			other["request_rules"] = result.RequestRules
		}
	}
}
