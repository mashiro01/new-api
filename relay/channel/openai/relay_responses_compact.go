package openai

import (
	"errors"
	"io"
	"net/http"

	"github.com/QuantumNous/new-api/common"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/QuantumNous/new-api/service"

	"github.com/gin-gonic/gin"
)

func OaiResponsesCompactionHandler(c *gin.Context, info *relaycommon.RelayInfo, resp *http.Response) (*dto.Usage, *types.NewAPIError) {
	defer service.CloseResponseBodyGracefully(resp)

	responseBody, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, types.NewOpenAIError(err, types.ErrorCodeReadResponseBodyFailed, http.StatusInternalServerError)
	}

	var compactResp dto.OpenAIResponsesCompactionResponse
	if err := common.Unmarshal(responseBody, &compactResp); err != nil {
		return nil, types.NewOpenAIError(err, types.ErrorCodeBadResponseBody, http.StatusInternalServerError)
	}
	if oaiError := compactResp.GetOpenAIError(); oaiError != nil && oaiError.Type != "" {
		return nil, types.WithOpenAIError(*oaiError, resp.StatusCode)
	}
	if info != nil && info.CanonicalConversation != nil && info.CanonicalConversation.ResponseID != "" {
		compactResp.ID = info.CanonicalConversation.ResponseID
		if info.CanonicalState != nil && info.CanonicalConversation.ParentRevision != "" {
			compacted, compactErr := service.CanonicalStateFromPortableCompaction(*info.CanonicalState, compactResp.Output)
			if compactErr == nil {
				conversation := info.CanonicalConversation
				_, commitErr := service.CommitCanonicalCompactionCheckpoint(
					c.Request.Context(),
					service.CanonicalConversationScope{Tenant: conversation.TenantScope, VirtualModel: conversation.VirtualModel},
					conversation.ConversationID, conversation.ResponseID, conversation.ParentRevision, compacted,
				)
				if commitErr != nil {
					return nil, types.NewError(commitErr, types.ErrorCodeUpdateDataError, types.ErrOptionWithSkipRetry())
				}
				*info.CanonicalState = compacted
			} else if !errors.Is(compactErr, service.ErrCanonicalCompactionNotPortable) {
				return nil, types.NewError(compactErr, types.ErrorCodeBadResponseBody, types.ErrOptionWithSkipRetry())
			}
		}
		encoded, marshalErr := common.Marshal(compactResp)
		if marshalErr != nil {
			return nil, types.NewOpenAIError(marshalErr, types.ErrorCodeBadResponseBody, http.StatusInternalServerError)
		}
		responseBody = encoded
	}

	service.IOCopyBytesGracefully(c, resp, responseBody)

	usage := dto.Usage{}
	if compactResp.Usage != nil {
		usage.PromptTokens = compactResp.Usage.InputTokens
		usage.CompletionTokens = compactResp.Usage.OutputTokens
		usage.TotalTokens = compactResp.Usage.TotalTokens
		if compactResp.Usage.InputTokensDetails != nil {
			usage.PromptTokensDetails.CachedTokens = compactResp.Usage.InputTokensDetails.CachedTokens
			usage.PromptTokensDetails.CacheWriteTokens = compactResp.Usage.InputTokensDetails.CacheWriteTokens
		}
	}

	return &usage, nil
}
