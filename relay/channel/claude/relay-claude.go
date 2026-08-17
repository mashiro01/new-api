package claude

import (
	"fmt"
	"io"
	"net/http"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/logger"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relay/helper"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/relayconvert"
	"github.com/QuantumNous/new-api/relaykit/relayconvert/canonical"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/model_setting"

	"github.com/gin-gonic/gin"
)

func stopReasonClaude2OpenAI(reason string) string {
	return relayconvert.StopReasonClaudeToOpenAI(reason)
}

func maybeMarkClaudeRefusal(c *gin.Context, stopReason string) {
	if c == nil {
		return
	}
	if strings.EqualFold(stopReason, "refusal") {
		common.SetContextKey(c, constant.ContextKeyAdminRejectReason, "claude_stop_reason=refusal")
	}
}

func StreamResponseClaude2OpenAI(claudeResponse *dto.ClaudeResponse) *dto.ChatCompletionsStreamResponse {
	return relayconvert.StreamResponseClaude2OpenAI(claudeResponse)
}

func ResponseClaude2OpenAI(claudeResponse *dto.ClaudeResponse) *dto.OpenAITextResponse {
	return relayconvert.ResponseClaude2OpenAI(claudeResponse)
}

type ClaudeResponseInfo = relayconvert.ClaudeResponseInfo

func cacheCreationTokensForOpenAIUsage(usage *dto.Usage) int {
	if usage == nil {
		return 0
	}
	openAIUsage := relayconvert.UsageFromClaudeUsage(usage)
	if openAIUsage == nil {
		return 0
	}
	return openAIUsage.PromptTokens - usage.PromptTokens - usage.PromptTokensDetails.CachedTokens
}

func buildOpenAIStyleUsageFromClaudeUsage(usage *dto.Usage) dto.Usage {
	mapped := relayconvert.UsageFromClaudeUsage(usage)
	if mapped == nil {
		return dto.Usage{}
	}
	return *mapped
}

func buildMessageDeltaPatchUsage(claudeResponse *dto.ClaudeResponse, claudeInfo *ClaudeResponseInfo) *dto.ClaudeUsage {
	return relayconvert.BuildMessageDeltaPatchUsage(claudeResponse, claudeInfo)
}

func shouldSkipClaudeMessageDeltaUsagePatch(info *relaycommon.RelayInfo) bool {
	if model_setting.GetGlobalSettings().PassThroughRequestEnabled {
		return true
	}
	if info == nil {
		return false
	}
	return info.ChannelSetting.PassThroughBodyEnabled
}

func patchClaudeMessageDeltaUsageData(data string, usage *dto.ClaudeUsage) string {
	return relayconvert.PatchClaudeMessageDeltaUsageData(data, usage)
}

func patchClaudeMessageDeltaPublicUsageData(data string, usage *dto.ClaudeUsage) string {
	if data == "" || usage == nil {
		return data
	}

	var payload map[string]any
	if err := common.UnmarshalJsonStr(data, &payload); err != nil {
		return data
	}
	publicUsage, ok := payload["usage"].(map[string]any)
	if !ok {
		publicUsage = map[string]any{}
		payload["usage"] = publicUsage
	}
	publicUsage["input_tokens"] = usage.InputTokens
	publicUsage["cache_read_input_tokens"] = usage.CacheReadInputTokens
	publicUsage["cache_creation_input_tokens"] = usage.CacheCreationInputTokens
	publicUsage["output_tokens"] = usage.OutputTokens
	publicUsage["claude_cache_creation_5_m_tokens"] = usage.ClaudeCacheCreation5mTokens
	publicUsage["claude_cache_creation_1_h_tokens"] = 0
	delete(publicUsage, "billing_usage")
	if usage.CacheCreation == nil {
		delete(publicUsage, "cache_creation")
	} else {
		publicUsage["cache_creation"] = map[string]any{
			"ephemeral_5m_input_tokens": usage.CacheCreation.Ephemeral5mInputTokens,
		}
	}
	encoded, err := common.Marshal(payload)
	if err != nil {
		return data
	}
	return string(encoded)
}

func FormatClaudeResponseInfo(claudeResponse *dto.ClaudeResponse, oaiResponse *dto.ChatCompletionsStreamResponse, claudeInfo *ClaudeResponseInfo) bool {
	return relayconvert.FormatClaudeResponseInfo(claudeResponse, oaiResponse, claudeInfo)
}

func HandleStreamResponseData(c *gin.Context, info *relaycommon.RelayInfo, claudeInfo *ClaudeResponseInfo, data string) *types.NewAPIError {
	var claudeResponse dto.ClaudeResponse
	err := common.UnmarshalJsonStr(data, &claudeResponse)
	if err != nil {
		common.SysLog("error unmarshalling stream response: " + err.Error())
		return types.NewError(err, types.ErrorCodeBadResponseBody)
	}
	if claudeError := claudeResponse.GetClaudeError(); claudeError != nil && claudeError.Type != "" {
		return types.WithClaudeError(*claudeError, http.StatusInternalServerError)
	}
	if err := recordCanonicalClaudeChunk(info, &claudeResponse); err != nil {
		return types.NewError(err, types.ErrorCodeBadResponseBody)
	}
	if claudeResponse.StopReason != "" {
		maybeMarkClaudeRefusal(c, claudeResponse.StopReason)
	}
	if claudeResponse.Delta != nil && claudeResponse.Delta.StopReason != nil {
		maybeMarkClaudeRefusal(c, *claudeResponse.Delta.StopReason)
	}
	if info.RelayFormat == types.RelayFormatClaude {
		FormatClaudeResponseInfo(&claudeResponse, nil, claudeInfo)

		if claudeResponse.Type == "message_start" {
			// message_start, 获取usage
			if claudeResponse.Message != nil {
				info.UpstreamModelName = claudeResponse.Message.Model
				claudeResponse.Message.Model = relaycommon.ResponseModelName(c, info, claudeResponse.Message.Model)
				if info.CanonicalConversation != nil && info.CanonicalConversation.ResponseID != "" {
					claudeResponse.Message.Id = info.CanonicalConversation.ResponseID
				}
				if publicUsage := service.VirtualCachePublicClaudeUsage(info, claudeResponse.Message.Usage); publicUsage != nil && info.VirtualCacheQuote != nil {
					claudeResponse.Message.Usage = publicUsage
				}
				if encoded, marshalErr := common.Marshal(claudeResponse); marshalErr == nil {
					data = string(encoded)
				}
			}
		} else if claudeResponse.Type == "message_delta" {
			// 确保 message_delta 的 usage 包含完整的 input_tokens 和 cache 相关字段
			// 解决 AWS Bedrock 等上游返回的 message_delta 缺少这些字段的问题
			patchUsage := buildMessageDeltaPatchUsage(&claudeResponse, claudeInfo)
			if publicUsage := service.VirtualCachePublicClaudeUsage(info, patchUsage); publicUsage != nil && info.VirtualCacheQuote != nil {
				data = patchClaudeMessageDeltaPublicUsageData(data, publicUsage)
			} else if !shouldSkipClaudeMessageDeltaUsagePatch(info) {
				data = patchClaudeMessageDeltaUsageData(data, patchUsage)
			}
		}
		countClaudeStreamBillableTools(c, info, &claudeResponse)
		if claudeResponse.Type == "message_stop" {
			info.StreamStatus.RecordTerminalObserved(claudeResponse.Type)
			return nil
		}
		flushErr := helper.ClaudeChunkData(c, claudeResponse, data)
		if flushErr != nil {
			return types.NewError(flushErr, types.ErrorCodeBadResponseBody)
		}
	} else if info.RelayFormat == types.RelayFormatOpenAI {
		claudeResponse.Model = relaycommon.ResponseModelName(c, info, claudeResponse.Model)
		if claudeResponse.Message != nil {
			claudeResponse.Message.Model = relaycommon.ResponseModelName(c, info, claudeResponse.Message.Model)
		}
		if claudeResponse.Type == "message_stop" && info.StreamStatus != nil {
			info.StreamStatus.RecordTerminalObserved(claudeResponse.Type)
		}
		response := StreamResponseClaude2OpenAI(&claudeResponse)

		if !FormatClaudeResponseInfo(&claudeResponse, response, claudeInfo) {
			return nil
		}

		countClaudeStreamBillableTools(c, info, &claudeResponse)

		err = helper.ObjectData(c, response)
		if err != nil {
			logger.LogError(c, "send_stream_response_failed: "+err.Error())
		}
	}
	return nil
}

func countClaudeStreamBillableTools(c *gin.Context, info *relaycommon.RelayInfo, claudeResponse *dto.ClaudeResponse) {
	if claudeResponse == nil {
		return
	}
	if claudeResponse.Type == "content_block_start" &&
		claudeResponse.ContentBlock != nil &&
		claudeResponse.ContentBlock.Type == "tool_use" {
		info.CountBillableToolCall(dto.BuildInCallToolUse, claudeResponse.ContentBlock.Name)
	}
	if claudeResponse.Type == "message_delta" &&
		claudeResponse.Usage != nil &&
		claudeResponse.Usage.ServerToolUse != nil &&
		claudeResponse.Usage.ServerToolUse.WebSearchRequests > 0 {
		c.Set("claude_web_search_requests", claudeResponse.Usage.ServerToolUse.WebSearchRequests)
	}
}

func HandleStreamFinalResponse(c *gin.Context, info *relaycommon.RelayInfo, claudeInfo *ClaudeResponseInfo) {
	if claudeInfo.Usage.PromptTokens == 0 {
		//上游出错
	}
	if claudeInfo.Usage.CompletionTokens == 0 || !claudeInfo.Done {
		if common.DebugEnabled {
			common.SysLog("claude response usage is not complete, maybe upstream error")
		}
		// 只补缺失字段，不整份覆盖——保留 message_start 已拿到的 cache 字段
		fallback := service.ResponseText2Usage(c, claudeInfo.ResponseText.String(), info.UpstreamModelName, info.GetEstimatePromptTokens())
		if claudeInfo.Usage.CompletionTokens == 0 ||
			(!claudeInfo.Done && fallback.CompletionTokens > claudeInfo.Usage.CompletionTokens) {
			claudeInfo.Usage.CompletionTokens = fallback.CompletionTokens
		}
		if claudeInfo.Usage.PromptTokens == 0 {
			claudeInfo.Usage.PromptTokens = fallback.PromptTokens
		}
		claudeInfo.Usage.TotalTokens = claudeInfo.Usage.PromptTokens + claudeInfo.Usage.CompletionTokens
	}
	if claudeInfo.Usage != nil {
		claudeInfo.Usage.UsageSemantic = "anthropic"
	}
	if claudeInfo.Usage != nil && claudeInfo.Usage.BillingUsage == nil {
		claudeInfo.Usage.BillingUsage = dto.NewClaudeMessagesBillingUsage(buildMessageDeltaPatchUsage(nil, claudeInfo))
	}

	if info.RelayFormat == types.RelayFormatClaude {
		//
	} else if info.RelayFormat == types.RelayFormatOpenAI {
		if info.ShouldIncludeUsage {
			openAIUsage := buildOpenAIStyleUsageFromClaudeUsage(claudeInfo.Usage)
			response := helper.GenerateFinalUsageResponse(claudeInfo.ResponseId, claudeInfo.Created, relaycommon.ResponseModelName(c, info, info.UpstreamModelName), openAIUsage)
			err := helper.ObjectData(c, response)
			if err != nil {
				common.SysLog("send final response failed: " + err.Error())
			}
		}
		helper.Done(c)
	}
}

func ClaudeStreamHandler(c *gin.Context, resp *http.Response, info *relaycommon.RelayInfo) (*dto.Usage, *types.NewAPIError) {
	defer func() {
		if info != nil && info.StreamStatus != nil {
			info.StreamStatus.RecordHandlerReturn()
		}
	}()
	if info.RelayFormat == types.RelayFormatOpenAIResponses {
		return ClaudeResponsesStreamHandler(c, resp, info)
	}

	claudeInfo := &ClaudeResponseInfo{
		ResponseId:   helper.GetResponseID(c),
		Created:      common.GetTimestamp(),
		Model:        info.UpstreamModelName,
		ResponseText: strings.Builder{},
		Usage:        &dto.Usage{},
	}
	var err *types.NewAPIError
	var terminalData string
	helper.StreamScannerHandler(c, resp, info, func(data string, sr *helper.StreamResult) {
		err = HandleStreamResponseData(c, info, claudeInfo, data)
		if err != nil {
			sr.Stop(err)
		} else if info.StreamStatus.TerminalEvent != "" {
			terminalData = data
			sr.Done()
		}
	})
	if err != nil {
		return nil, err
	}
	if terminationErr := info.StreamStatus.ValidateProtocolEnd(true); terminationErr != nil {
		return nil, types.NewError(terminationErr, types.ErrorCodeBadResponse)
	}
	if canonicalErr := service.CompleteCanonicalStream(info); canonicalErr != nil {
		return nil, types.NewError(canonicalErr, types.ErrorCodeBadResponse)
	}

	if canonicalErr := service.CommitCanonicalStream(info, claudeInfo.Usage); canonicalErr != nil {
		return nil, types.NewError(canonicalErr, types.ErrorCodeUpdateDataError, types.ErrOptionWithSkipRetry())
	}
	if info.RelayFormat == types.RelayFormatClaude {
		var terminal dto.ClaudeResponse
		if unmarshalErr := common.UnmarshalJsonStr(terminalData, &terminal); unmarshalErr != nil {
			return nil, types.NewError(unmarshalErr, types.ErrorCodeBadResponseBody)
		}
		flushErr := helper.ClaudeChunkData(c, terminal, terminalData)
		info.StreamStatus.RecordTerminalEvent(terminal.Type, flushErr)
		if flushErr != nil {
			return nil, types.NewError(flushErr, types.ErrorCodeBadResponse)
		}
	}
	HandleStreamFinalResponse(c, info, claudeInfo)
	if info.RelayFormat == types.RelayFormatOpenAI {
		info.StreamStatus.RecordTerminalEvent(info.StreamStatus.TerminalEvent, nil)
	}
	return claudeInfo.Usage, nil
}

func ClaudeResponsesStreamHandler(c *gin.Context, resp *http.Response, info *relaycommon.RelayInfo) (*dto.Usage, *types.NewAPIError) {
	claudeInfo := &ClaudeResponseInfo{
		ResponseId:   helper.GetResponseID(c),
		Created:      common.GetTimestamp(),
		Model:        info.UpstreamModelName,
		ResponseText: strings.Builder{},
		Usage:        &dto.Usage{},
	}
	responseID := claudeInfo.ResponseId
	if info.CanonicalConversation != nil && info.CanonicalConversation.ResponseID != "" {
		responseID = info.CanonicalConversation.ResponseID
	}
	state, err := relayconvert.NewResponseStreamState(
		types.RelayFormatClaude,
		types.RelayFormatOpenAIResponses,
		relayconvert.ResponseStreamOptions{
			ID:      responseID,
			Model:   relaycommon.ResponseModelName(c, info, info.UpstreamModelName),
			Created: claudeInfo.Created,
		},
	)
	if err != nil {
		return nil, types.NewOpenAIError(err, types.ErrorCodeBadResponse, http.StatusInternalServerError)
	}

	var streamErr *types.NewAPIError
	var pendingTerminalEvents []relayconvert.ChatToResponsesStreamEvent
	projectedTerminalEvent := ""
	canonicalCommitRequired := false
	sendEvent := func(event relayconvert.ChatToResponsesStreamEvent) bool {
		data, marshalErr := common.Marshal(event.Payload)
		if marshalErr != nil {
			streamErr = types.NewOpenAIError(marshalErr, types.ErrorCodeJsonMarshalFailed, http.StatusInternalServerError)
			return false
		}
		if flushErr := helper.ResponseChunkData(c, dto.ResponsesStreamResponse{Type: event.Type}, string(data)); flushErr != nil {
			streamErr = types.NewOpenAIError(flushErr, types.ErrorCodeBadResponse, http.StatusInternalServerError)
			return false
		}
		return true
	}

	helper.StreamScannerHandler(c, resp, info, func(data string, result *helper.StreamResult) {
		var claudeResponse dto.ClaudeResponse
		if unmarshalErr := common.UnmarshalJsonStr(data, &claudeResponse); unmarshalErr != nil {
			streamErr = types.NewError(unmarshalErr, types.ErrorCodeBadResponseBody)
			result.Stop(streamErr)
			return
		}
		if claudeError := claudeResponse.GetClaudeError(); claudeError != nil && claudeError.Type != "" {
			streamErr = types.WithClaudeError(*claudeError, http.StatusInternalServerError)
			result.Stop(streamErr)
			return
		}

		if claudeResponse.StopReason != "" {
			maybeMarkClaudeRefusal(c, claudeResponse.StopReason)
		}
		if claudeResponse.Delta != nil && claudeResponse.Delta.StopReason != nil {
			maybeMarkClaudeRefusal(c, *claudeResponse.Delta.StopReason)
		}
		if claudeResponse.Type == "message_start" && claudeResponse.Message != nil {
			info.UpstreamModelName = claudeResponse.Message.Model
			claudeResponse.Message.Model = relaycommon.ResponseModelName(c, info, claudeResponse.Message.Model)
		}
		if claudeResponse.Type == "message_stop" {
			info.StreamStatus.RecordTerminalObserved(claudeResponse.Type)
		}
		claudeResponse.Model = relaycommon.ResponseModelName(c, info, claudeResponse.Model)
		FormatClaudeResponseInfo(&claudeResponse, nil, claudeInfo)
		countClaudeStreamBillableTools(c, info, &claudeResponse)

		if canonicalErr := recordCanonicalClaudeChunk(info, &claudeResponse); canonicalErr != nil {
			streamErr = types.NewError(canonicalErr, types.ErrorCodeBadResponseBody)
			result.Stop(streamErr)
			return
		}
		converted, convertErr := relayconvert.ConvertStreamResponseChunk(c, info, state, &claudeResponse)
		if convertErr != nil {
			streamErr = types.NewOpenAIError(convertErr, types.ErrorCodeBadResponse, http.StatusInternalServerError)
			result.Stop(streamErr)
			return
		}
		for _, conversion := range converted {
			event, ok := conversion.Value.(relayconvert.ChatToResponsesStreamEvent)
			if !ok {
				streamErr = types.NewOpenAIError(
					fmt.Errorf("expected OAI responses stream event, got %T", conversion.Value),
					types.ErrorCodeBadResponse,
					http.StatusInternalServerError,
				)
				result.Stop(streamErr)
				return
			}
			isTerminal := event.Type == "response.completed" || event.Type == "response.done" ||
				event.Type == "response.failed" || event.Type == "response.incomplete" ||
				event.Type == "response.cancelled" || event.Type == "response.canceled"
			if isTerminal {
				projectedTerminalEvent = event.Type
				canonicalCommitRequired = event.Type == "response.completed" || event.Type == "response.done"
				info.StreamStatus.RecordTerminalObserved(event.Type)
				pendingTerminalEvents = append(pendingTerminalEvents, event)
			} else if !sendEvent(event) {
				result.Stop(streamErr)
				return
			}
		}
		if claudeResponse.Type == "message_stop" {
			result.Done()
		}
	})
	if streamErr != nil {
		return nil, streamErr
	}
	if terminationErr := info.StreamStatus.ValidateProtocolEnd(true); terminationErr != nil {
		return nil, types.NewError(terminationErr, types.ErrorCodeBadResponse)
	}
	if state.Usage() == nil || state.Usage().TotalTokens == 0 {
		usage := buildOpenAIStyleUsageFromClaudeUsage(claudeInfo.Usage)
		state.SetUsage(&usage)
	}
	finalResults, finalizeErr := relayconvert.FinalizeStreamResponse(c, info, state)
	if finalizeErr != nil {
		return nil, types.NewOpenAIError(finalizeErr, types.ErrorCodeBadResponse, http.StatusInternalServerError)
	}
	for _, conversion := range finalResults {
		event, ok := conversion.Value.(relayconvert.ChatToResponsesStreamEvent)
		if !ok {
			continue
		}
		switch event.Type {
		case "response.completed", "response.done":
			projectedTerminalEvent = event.Type
			canonicalCommitRequired = true
			info.StreamStatus.RecordTerminalObserved(event.Type)
		case "response.failed", "response.incomplete", "response.cancelled", "response.canceled":
			projectedTerminalEvent = event.Type
			canonicalCommitRequired = false
			info.StreamStatus.RecordTerminalObserved(event.Type)
		}
	}
	if canonicalCommitRequired {
		if canonicalErr := service.CompleteCanonicalStream(info); canonicalErr != nil {
			return nil, types.NewError(canonicalErr, types.ErrorCodeBadResponse)
		}
		if canonicalErr := service.CommitCanonicalStream(info, claudeInfo.Usage); canonicalErr != nil {
			return nil, types.NewError(canonicalErr, types.ErrorCodeUpdateDataError, types.ErrOptionWithSkipRetry())
		}
	}
	for _, event := range pendingTerminalEvents {
		if !sendEvent(event) {
			info.StreamStatus.RecordTerminalEvent(info.StreamStatus.TerminalEvent, streamErr.Err)
			return nil, streamErr
		}
	}
	for _, conversion := range finalResults {
		event, ok := conversion.Value.(relayconvert.ChatToResponsesStreamEvent)
		if !ok {
			return nil, types.NewOpenAIError(
				fmt.Errorf("expected OAI responses stream event, got %T", conversion.Value),
				types.ErrorCodeBadResponse,
				http.StatusInternalServerError,
			)
		}
		if !sendEvent(event) {
			info.StreamStatus.RecordTerminalEvent(info.StreamStatus.TerminalEvent, streamErr.Err)
			return nil, streamErr
		}
	}
	info.StreamStatus.RecordTerminalEvent(projectedTerminalEvent, nil)
	return claudeInfo.Usage, nil
}

func recordCanonicalClaudeChunk(info *relaycommon.RelayInfo, response *dto.ClaudeResponse) error {
	if response == nil {
		return nil
	}
	index := 0
	if response.Index != nil {
		index = *response.Index
	}
	if response.Type == "content_block_start" && response.ContentBlock != nil {
		block := response.ContentBlock
		switch block.Type {
		case "tool_use":
			return service.AppendCanonicalToolCallDelta(info, index, block.Id, block.Name, "")
		case "text":
			return service.AppendCanonicalTextDelta(info, "assistant", block.GetText(), false)
		case "refusal":
			return service.AppendCanonicalRefusalDelta(info, "assistant", block.Refusal)
		case "thinking":
			if block.Thinking != nil {
				return service.AppendCanonicalTextDelta(info, "assistant", *block.Thinking, true)
			}
		}
	}
	if response.Type != "content_block_delta" || response.Delta == nil {
		return nil
	}
	delta := response.Delta
	switch delta.Type {
	case "text_delta":
		return service.AppendCanonicalTextDelta(info, "assistant", delta.GetText(), false)
	case "refusal_delta":
		refusal := delta.Refusal
		if refusal == "" {
			refusal = delta.GetText()
		}
		return service.AppendCanonicalRefusalDelta(info, "assistant", refusal)
	case "thinking_delta":
		if delta.Thinking != nil {
			return service.AppendCanonicalTextDelta(info, "assistant", *delta.Thinking, true)
		}
	case "input_json_delta":
		if delta.PartialJson != nil {
			return service.AppendCanonicalToolCallDelta(info, index, "", "", *delta.PartialJson)
		}
	case "signature_delta":
		if delta.Signature != "" {
			payload := map[string]any{
				"type": "thinking", "thinking": info.CanonicalExecution.Accumulator.Reasoning.String(),
				"signature": delta.Signature,
			}
			raw, err := common.Marshal(payload)
			if err != nil {
				return err
			}
			return service.AppendCanonicalArtifact(info, canonical.Artifact{
				Provider: "anthropic", Protocol: "messages", TurnIndex: 0, PartIndex: 0,
				RawPayload: raw, Lifecycle: "complete", Payload: payload,
			})
		}
	}
	return nil
}

func HandleClaudeResponseData(c *gin.Context, info *relaycommon.RelayInfo, claudeInfo *ClaudeResponseInfo, httpResp *http.Response, data []byte) *types.NewAPIError {
	var claudeResponse dto.ClaudeResponse
	err := common.Unmarshal(data, &claudeResponse)
	if err != nil {
		return types.NewError(err, types.ErrorCodeBadResponseBody)
	}
	if claudeError := claudeResponse.GetClaudeError(); claudeError != nil && claudeError.Type != "" {
		return types.WithClaudeError(*claudeError, http.StatusInternalServerError)
	}
	claudeResponse.Model = relaycommon.ResponseModelName(c, info, claudeResponse.Model)
	if info.RelayFormat == types.RelayFormatClaude &&
		info.CanonicalConversation != nil && info.CanonicalConversation.ResponseID != "" {
		claudeResponse.Id = info.CanonicalConversation.ResponseID
	}
	maybeMarkClaudeRefusal(c, claudeResponse.StopReason)
	if claudeInfo.Usage == nil {
		claudeInfo.Usage = &dto.Usage{}
	}
	if claudeResponse.Usage != nil {
		claudeInfo.Usage.PromptTokens = claudeResponse.Usage.InputTokens
		claudeInfo.Usage.CompletionTokens = claudeResponse.Usage.OutputTokens
		claudeInfo.Usage.TotalTokens = claudeResponse.Usage.InputTokens + claudeResponse.Usage.OutputTokens
		claudeInfo.Usage.UsageSemantic = "anthropic"
		claudeInfo.Usage.BillingUsage = dto.NewClaudeMessagesBillingUsage(claudeResponse.Usage)
		claudeInfo.Usage.PromptTokensDetails.CachedTokens = claudeResponse.Usage.CacheReadInputTokens
		claudeInfo.Usage.PromptTokensDetails.CachedCreationTokens = claudeResponse.Usage.CacheCreationInputTokens
		claudeInfo.Usage.ClaudeCacheCreation5mTokens = claudeResponse.Usage.GetCacheCreation5mTokens()
		claudeInfo.Usage.ClaudeCacheCreation1hTokens = claudeResponse.Usage.GetCacheCreation1hTokens()
	}
	var responseData []byte
	switch info.RelayFormat {
	case types.RelayFormatOpenAI:
		openaiResponse := ResponseClaude2OpenAI(&claudeResponse)
		openaiResponse.Usage = buildOpenAIStyleUsageFromClaudeUsage(claudeInfo.Usage)
		responseData, err = common.Marshal(openaiResponse)
		if err != nil {
			return types.NewError(err, types.ErrorCodeBadResponseBody)
		}
	case types.RelayFormatOpenAIResponses:
		converted, convertErr := relayconvert.ConvertResponse(c, info, types.RelayFormatOpenAIResponses, &claudeResponse)
		if convertErr != nil {
			return types.NewError(convertErr, types.ErrorCodeBadResponseBody)
		}
		if response, ok := converted.Value.(*dto.OpenAIResponsesResponse); ok &&
			info.CanonicalConversation != nil && info.CanonicalConversation.ResponseID != "" {
			response.ID = info.CanonicalConversation.ResponseID
		}
		responseData, err = common.Marshal(converted.Value)
		if err != nil {
			return types.NewError(err, types.ErrorCodeBadResponseBody)
		}
	case types.RelayFormatClaude:
		if publicUsage := service.VirtualCachePublicClaudeUsage(info, claudeResponse.Usage); publicUsage != nil && info.VirtualCacheQuote != nil {
			claudeResponse.Usage = publicUsage
		}
		responseData, err = common.Marshal(claudeResponse)
		if err != nil {
			return types.NewError(err, types.ErrorCodeBadResponseBody)
		}
	}

	if claudeResponse.Usage != nil && claudeResponse.Usage.ServerToolUse != nil && claudeResponse.Usage.ServerToolUse.WebSearchRequests > 0 {
		c.Set("claude_web_search_requests", claudeResponse.Usage.ServerToolUse.WebSearchRequests)
	}

	for _, block := range claudeResponse.Content {
		if block.Type == "tool_use" {
			info.CountBillableToolCall(dto.BuildInCallToolUse, block.Name)
		}
	}
	if info.CanonicalExecution.ResponseID != "" {
		responseRequest := &dto.ClaudeRequest{Messages: []dto.ClaudeMessage{{Role: "assistant", Content: claudeResponse.Content}}}
		encodedRequest, canonicalErr := common.Marshal(responseRequest)
		if canonicalErr != nil {
			return types.NewError(canonicalErr, types.ErrorCodeBadResponseBody)
		}
		if canonicalErr = common.Unmarshal(encodedRequest, responseRequest); canonicalErr != nil {
			return types.NewError(canonicalErr, types.ErrorCodeBadResponseBody)
		}
		responseState, canonicalErr := canonical.Parse(responseRequest)
		if canonicalErr != nil {
			return types.NewError(canonicalErr, types.ErrorCodeBadResponseBody)
		}
		if canonicalErr = service.CommitCanonicalResponse(info, responseState, claudeInfo.Usage); canonicalErr != nil {
			return types.NewError(canonicalErr, types.ErrorCodeUpdateDataError, types.ErrOptionWithSkipRetry())
		}
	}

	service.IOCopyBytesGracefully(c, httpResp, responseData)
	return nil
}

func ClaudeHandler(c *gin.Context, resp *http.Response, info *relaycommon.RelayInfo) (*dto.Usage, *types.NewAPIError) {
	defer service.CloseResponseBodyGracefully(resp)

	claudeInfo := &ClaudeResponseInfo{
		ResponseId:   helper.GetResponseID(c),
		Created:      common.GetTimestamp(),
		Model:        info.UpstreamModelName,
		ResponseText: strings.Builder{},
		Usage:        &dto.Usage{},
	}
	responseBody, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, types.NewError(err, types.ErrorCodeBadResponseBody)
	}
	logger.LogDebug(c, "responseBody: %s", responseBody)
	handleErr := HandleClaudeResponseData(c, info, claudeInfo, resp, responseBody)
	if handleErr != nil {
		return nil, handleErr
	}
	return claudeInfo.Usage, nil
}
