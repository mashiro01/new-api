package service

import (
	"fmt"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/gin-gonic/gin"
)

const autoConversationAffinityRule = "auto-conversation"

// PrepareAutoConversationAffinity derives a stable, tenant-scoped conversation
// anchor without requiring a client-specific session parameter. Explicit prompt
// cache or conversation keys win; stateless protocols fall back to the stable
// beginning of the conversation.
func PrepareAutoConversationAffinity(c *gin.Context, request dto.Request, virtualModel string) bool {
	if c == nil || request == nil || strings.TrimSpace(virtualModel) == "" {
		return false
	}
	if _, exists := getChannelAffinityMeta(c); exists {
		return true
	}

	source := ""
	var anchor any
	switch typed := request.(type) {
	case *dto.GeneralOpenAIRequest:
		if key := strings.TrimSpace(typed.PromptCacheKey); key != "" {
			source, anchor = "prompt_cache_key", key
		} else {
			messages := make([]dto.Message, 0, len(typed.Messages))
			for _, message := range typed.Messages {
				messages = append(messages, message)
				if strings.EqualFold(strings.TrimSpace(message.Role), "user") {
					break
				}
			}
			if len(messages) > 0 {
				source, anchor = "conversation_prefix", struct {
					Messages []dto.Message `json:"messages"`
					Tools    any           `json:"tools,omitempty"`
				}{Messages: messages, Tools: typed.Tools}
			}
		}
	case *dto.OpenAIResponsesRequest:
		if len(typed.PromptCacheKey) > 0 {
			source, anchor = "prompt_cache_key", typed.PromptCacheKey
		} else if len(typed.Conversation) > 0 {
			source, anchor = "conversation", typed.Conversation
		} else if typed.PreviousResponseID == "" && len(typed.Input) > 0 {
			source, anchor = "conversation_prefix", struct {
				Instructions any `json:"instructions,omitempty"`
				Input        any `json:"input"`
				Tools        any `json:"tools,omitempty"`
			}{Instructions: typed.Instructions, Input: typed.Input, Tools: typed.Tools}
		}
	case *dto.ClaudeRequest:
		messages := make([]dto.ClaudeMessage, 0, len(typed.Messages))
		for _, message := range typed.Messages {
			messages = append(messages, message)
			if strings.EqualFold(strings.TrimSpace(message.Role), "user") {
				break
			}
		}
		if len(messages) > 0 {
			source, anchor = "conversation_prefix", struct {
				System   any                 `json:"system,omitempty"`
				Messages []dto.ClaudeMessage `json:"messages"`
				Tools    any                 `json:"tools,omitempty"`
			}{System: typed.System, Messages: messages, Tools: typed.Tools}
		}
	}
	if source == "" || anchor == nil {
		return false
	}
	encoded, err := common.Marshal(anchor)
	if err != nil || len(encoded) == 0 {
		return false
	}
	tenant := fmt.Sprintf("%d:%d", common.GetContextKeyInt(c, constant.ContextKeyUserId),
		common.GetContextKeyInt(c, constant.ContextKeyTokenId))
	anchorHash := common.Sha1([]byte(tenant + "\x00" + virtualModel + "\x00" + source + "\x00" + string(encoded)))
	ttlSeconds := 3600
	if setting := operation_setting.GetChannelAffinitySetting(); setting != nil && setting.DefaultTTLSeconds > 0 {
		ttlSeconds = setting.DefaultTTLSeconds
	}
	path := ""
	if c.Request != nil && c.Request.URL != nil {
		path = c.Request.URL.Path
	}
	setChannelAffinityContext(c, channelAffinityMeta{
		CacheKey:       autoCandidateAffinityCacheNamespace + ":conversation:" + anchorHash,
		TTLSeconds:     ttlSeconds,
		RuleName:       autoConversationAffinityRule,
		KeySourceType:  "automatic",
		KeySourcePath:  source,
		KeyFingerprint: affinityFingerprint(anchorHash),
		UsingGroup:     common.GetContextKeyString(c, constant.ContextKeyUsingGroup),
		ModelName:      virtualModel,
		RequestPath:    path,
	})
	return true
}
