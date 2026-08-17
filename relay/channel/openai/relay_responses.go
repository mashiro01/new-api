package openai

import (
	"fmt"
	"io"
	"net/http"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/logger"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relay/helper"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/relayconvert/canonical"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/QuantumNous/new-api/service"

	"github.com/gin-gonic/gin"
)

func OaiResponsesHandler(c *gin.Context, info *relaycommon.RelayInfo, resp *http.Response) (*dto.Usage, *types.NewAPIError) {
	defer service.CloseResponseBodyGracefully(resp)

	// read response body
	var responsesResponse dto.OpenAIResponsesResponse
	responseBody, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, types.NewOpenAIError(err, types.ErrorCodeReadResponseBodyFailed, http.StatusInternalServerError)
	}
	err = common.Unmarshal(responseBody, &responsesResponse)
	if err != nil {
		return nil, types.NewOpenAIError(err, types.ErrorCodeBadResponseBody, http.StatusInternalServerError)
	}
	if oaiError := responsesResponse.GetOpenAIError(); oaiError != nil && oaiError.Type != "" {
		return nil, types.WithOpenAIError(*oaiError, resp.StatusCode)
	}
	forceMarshal := false
	if info.CanonicalConversation != nil && info.CanonicalConversation.ResponseID != "" {
		responsesResponse.ID = info.CanonicalConversation.ResponseID
		forceMarshal = true
	}
	if publicModel := relaycommon.ResponseModelName(c, info, ""); publicModel != "" {
		responsesResponse.Model = publicModel
		forceMarshal = true
	}

	// compute usage
	usage := dto.Usage{}
	if responsesResponse.Usage != nil {
		usage.PromptTokens = responsesResponse.Usage.InputTokens
		usage.CompletionTokens = responsesResponse.Usage.OutputTokens
		usage.TotalTokens = responsesResponse.Usage.TotalTokens
		if responsesResponse.Usage.InputTokensDetails != nil {
			usage.PromptTokensDetails.CachedTokens = responsesResponse.Usage.InputTokensDetails.CachedTokens
			usage.PromptTokensDetails.CacheWriteTokens = responsesResponse.Usage.InputTokensDetails.CacheWriteTokens
		}
	}
	// Count actual tool invocations from Output (not tool declarations).
	for _, output := range responsesResponse.Output {
		switch output.Type {
		case dto.BuildInCallWebSearchCall:
			info.CountBillableToolCall(dto.BuildInCallWebSearchCall, "")
		case dto.BuildInCallFileSearchCall:
			info.CountBillableToolCall(dto.BuildInCallFileSearchCall, "")
		case dto.BuildInCallFunctionCall:
			info.CountBillableToolCall(dto.BuildInCallFunctionCall, output.Name)
		}
	}

	imageCounter := &relaycommon.ImageGenerationCallCounter{}
	if !relaycommon.IsNonBillableResponsesStatus(responsesResponse.Status) {
		for i := range responsesResponse.Output {
			idx := i
			imageCounter.Observe(&responsesResponse.Output[i], &idx)
		}
	}
	imageCounter.Commit(info)
	status := strings.Trim(strings.TrimSpace(string(responsesResponse.Status)), `"`)
	if info.CanonicalExecution.ResponseID != "" && (status == "completed" || status == "done") {
		output, canonicalErr := common.Marshal(responsesResponse.Output)
		if canonicalErr != nil {
			return nil, types.NewError(canonicalErr, types.ErrorCodeBadResponseBody)
		}
		responseState, canonicalErr := canonical.Parse(&dto.OpenAIResponsesRequest{Input: output})
		if canonicalErr != nil {
			return nil, types.NewError(canonicalErr, types.ErrorCodeBadResponseBody)
		}
		if canonicalErr = service.CommitCanonicalResponse(info, responseState, &usage); canonicalErr != nil {
			return nil, types.NewError(canonicalErr, types.ErrorCodeUpdateDataError, types.ErrOptionWithSkipRetry())
		}
	}
	if publicUsage := service.VirtualCachePublicUsage(info, &usage); publicUsage != nil && info.VirtualCacheQuote != nil {
		responsesResponse.Usage = publicUsage
		forceMarshal = true
	}
	if forceMarshal {
		responseBody, err = common.Marshal(responsesResponse)
		if err != nil {
			return nil, types.NewOpenAIError(err, types.ErrorCodeBadResponseBody, http.StatusInternalServerError)
		}
	}

	// Only publish the response after its canonical state commit succeeds.
	service.IOCopyBytesGracefully(c, resp, responseBody)

	return &usage, nil
}

func OaiResponsesStreamHandler(c *gin.Context, info *relaycommon.RelayInfo, resp *http.Response) (*dto.Usage, *types.NewAPIError) {
	if resp == nil || resp.Body == nil {
		logger.LogError(c, "invalid response or response body")
		return nil, types.NewError(fmt.Errorf("invalid response"), types.ErrorCodeBadResponse)
	}

	defer service.CloseResponseBodyGracefully(resp)

	var usage = &dto.Usage{}
	var responseTextBuilder strings.Builder
	imageCounter := &relaycommon.ImageGenerationCallCounter{}
	imageCommitted := false
	var pendingTerminal *dto.ResponsesStreamResponse
	var pendingTerminalData string
	canonicalCommitRequired := false

	helper.StreamScannerHandler(c, resp, info, func(data string, sr *helper.StreamResult) {

		// 检查当前数据是否包含 completed 状态和 usage 信息
		var streamResponse dto.ResponsesStreamResponse
		if err := common.UnmarshalJsonStr(data, &streamResponse); err != nil {
			logger.LogError(c, "failed to unmarshal stream response: "+err.Error())
			sr.Error(err)
			return
		}
		if streamResponse.Response != nil {
			forceMarshal := false
			if info.CanonicalConversation != nil && info.CanonicalConversation.ResponseID != "" {
				streamResponse.Response.ID = info.CanonicalConversation.ResponseID
				forceMarshal = true
			}
			if publicModel := relaycommon.ResponseModelName(c, info, ""); publicModel != "" {
				streamResponse.Response.Model = publicModel
				forceMarshal = true
			}
			if forceMarshal {
				if encoded, marshalErr := common.Marshal(streamResponse); marshalErr == nil {
					data = string(encoded)
				}
			}
		}
		if err := recordCanonicalResponsesChunk(info, &streamResponse); err != nil {
			sr.Stop(err)
			return
		}
		if (streamResponse.Type == "response.completed" || streamResponse.Type == "response.done") && streamResponse.Response != nil && streamResponse.Response.Usage != nil {
			provider := &dto.Usage{
				PromptTokens: streamResponse.Response.Usage.InputTokens, CompletionTokens: streamResponse.Response.Usage.OutputTokens,
				TotalTokens: streamResponse.Response.Usage.TotalTokens,
			}
			if streamResponse.Response.Usage.InputTokensDetails != nil {
				provider.PromptTokensDetails = *streamResponse.Response.Usage.InputTokensDetails
			}
			if publicUsage := service.VirtualCachePublicUsage(info, provider); publicUsage != nil && info.VirtualCacheQuote != nil {
				streamResponse.Response.Usage = publicUsage
				if encoded, marshalErr := common.Marshal(streamResponse); marshalErr == nil {
					data = string(encoded)
				}
			}
		}
		isTerminal := false
		switch streamResponse.Type {
		case "response.completed", "response.done":
			isTerminal = true
			canonicalCommitRequired = true
			info.StreamStatus.RecordTerminalObserved(streamResponse.Type)
			if streamResponse.Response != nil {
				if streamResponse.Response.Usage != nil {
					if streamResponse.Response.Usage.InputTokens != 0 {
						usage.PromptTokens = streamResponse.Response.Usage.InputTokens
					}
					if streamResponse.Response.Usage.OutputTokens != 0 {
						usage.CompletionTokens = streamResponse.Response.Usage.OutputTokens
					}
					if streamResponse.Response.Usage.TotalTokens != 0 {
						usage.TotalTokens = streamResponse.Response.Usage.TotalTokens
					}
					if streamResponse.Response.Usage.InputTokensDetails != nil {
						usage.PromptTokensDetails.CachedTokens = streamResponse.Response.Usage.InputTokensDetails.CachedTokens
						usage.PromptTokensDetails.CacheWriteTokens = streamResponse.Response.Usage.InputTokensDetails.CacheWriteTokens
					}
				}
				if !imageCommitted {
					if relaycommon.IsNonBillableResponsesStatus(streamResponse.Response.Status) {
						imageCounter.Reset()
						imageCounter.Commit(info)
						imageCommitted = true
					} else {
						for i := range streamResponse.Response.Output {
							idx := i
							imageCounter.Observe(&streamResponse.Response.Output[i], &idx)
						}
						imageCounter.Commit(info)
						imageCommitted = true
					}
				}
			} else if !imageCommitted {
				imageCounter.Commit(info)
				imageCommitted = true
			}
			sr.Done()
		case "response.failed", "response.incomplete", "response.cancelled", "response.canceled":
			isTerminal = true
			info.StreamStatus.RecordTerminalObserved(streamResponse.Type)
			if !imageCommitted {
				imageCounter.Reset()
				imageCounter.Commit(info)
				imageCommitted = true
			}
			sr.Done()
		case "response.output_text.delta":
			// 处理输出文本
			responseTextBuilder.WriteString(streamResponse.Delta)
		case dto.ResponsesOutputTypeItemDone:
			if streamResponse.Item != nil {
				switch streamResponse.Item.Type {
				case dto.BuildInCallWebSearchCall:
					info.CountBillableToolCall(dto.BuildInCallWebSearchCall, "")
				case dto.BuildInCallFileSearchCall:
					info.CountBillableToolCall(dto.BuildInCallFileSearchCall, "")
				case dto.BuildInCallFunctionCall:
					info.CountBillableToolCall(dto.BuildInCallFunctionCall, streamResponse.Item.Name)
				case dto.ResponsesOutputTypeImageGenerationCall:
					if !imageCommitted {
						imageCounter.Observe(streamResponse.Item, streamResponse.OutputIndex)
					}
				}
			}
		}
		if isTerminal {
			pending := streamResponse
			pendingTerminal = &pending
			pendingTerminalData = data
		} else {
			sendResponsesStreamData(c, streamResponse, data)
		}
	})
	if err := info.StreamStatus.ValidateProtocolEnd(true); err != nil {
		return nil, types.NewError(err, types.ErrorCodeBadResponse)
	}
	if !canonicalCommitRequired {
		if pendingTerminal != nil {
			flushErr := helper.ResponseChunkData(c, *pendingTerminal, pendingTerminalData)
			info.StreamStatus.RecordTerminalEvent(pendingTerminal.Type, flushErr)
			if flushErr != nil {
				return nil, types.NewError(flushErr, types.ErrorCodeBadResponse)
			}
		}
		return usage, nil
	}
	if err := service.CompleteCanonicalStream(info); err != nil {
		return nil, types.NewError(err, types.ErrorCodeBadResponse)
	}

	if usage.CompletionTokens == 0 {
		// 计算输出文本的 token 数量
		tempStr := responseTextBuilder.String()
		if len(tempStr) > 0 {
			// 非正常结束，使用输出文本的 token 数量
			completionTokens := service.CountTextToken(tempStr, info.UpstreamModelName)
			usage.CompletionTokens = completionTokens
		}
	}

	if usage.PromptTokens == 0 && usage.CompletionTokens != 0 {
		usage.PromptTokens = info.GetEstimatePromptTokens()
	}

	usage.TotalTokens = usage.PromptTokens + usage.CompletionTokens
	if err := service.CommitCanonicalStream(info, usage); err != nil {
		return nil, types.NewError(err, types.ErrorCodeUpdateDataError, types.ErrOptionWithSkipRetry())
	}
	if pendingTerminal != nil {
		flushErr := helper.ResponseChunkData(c, *pendingTerminal, pendingTerminalData)
		info.StreamStatus.RecordTerminalEvent(pendingTerminal.Type, flushErr)
		if flushErr != nil {
			return nil, types.NewError(flushErr, types.ErrorCodeBadResponse)
		}
	}

	return usage, nil
}

func recordCanonicalResponsesChunk(info *relaycommon.RelayInfo, response *dto.ResponsesStreamResponse) error {
	if response == nil {
		return nil
	}
	index := 0
	if response.OutputIndex != nil {
		index = *response.OutputIndex
	}
	switch response.Type {
	case "response.output_text.delta":
		return service.AppendCanonicalTextDelta(info, "assistant", response.Delta, false)
	case "response.refusal.delta":
		return service.AppendCanonicalRefusalDelta(info, "assistant", response.Delta)
	case "response.refusal.done":
		refusal := response.Refusal
		if refusal == "" {
			refusal = response.Delta
		}
		return service.AppendCanonicalRefusalDone(info, "assistant", refusal)
	case "response.reasoning_summary_text.delta", "response.reasoning_text.delta":
		return service.AppendCanonicalTextDelta(info, "assistant", response.Delta, true)
	case dto.ResponsesOutputTypeItemAdded:
		if response.Item != nil && response.Item.Type == dto.BuildInCallFunctionCall {
			return service.AppendCanonicalToolCallDelta(info, index, response.Item.CallId, response.Item.Name, "")
		}
	case "response.function_call_arguments.delta":
		return service.AppendCanonicalToolCallDelta(info, index, response.ItemID, "", response.Delta)
	case dto.ResponsesOutputTypeItemDone:
		if response.Item != nil && response.Item.Type == "reasoning" && response.Item.EncryptedContent != "" {
			payload, err := common.Marshal(response.Item)
			if err != nil {
				return err
			}
			return service.AppendCanonicalArtifact(info, canonical.Artifact{
				Provider: "openai", Protocol: "responses", TurnIndex: 0, PartIndex: 0,
				SourceID: response.Item.ID, RawPayload: payload, Lifecycle: "complete",
			})
		}
	}
	return nil
}
