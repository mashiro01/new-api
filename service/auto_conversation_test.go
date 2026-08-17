package service

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestPrepareAutoConversationAffinityKeepsStatelessConversationAnchor(t *testing.T) {
	first := autoConversationTestContext(11, 21)
	second := autoConversationTestContext(11, 21)
	base := []dto.Message{
		{Role: "system", Content: "stable system"},
		{Role: "user", Content: "implement the feature"},
	}
	continued := append(append([]dto.Message{}, base...),
		dto.Message{Role: "assistant", Content: "working"},
		dto.Message{Role: "user", Content: "continue"})

	require.True(t, PrepareAutoConversationAffinity(first, &dto.GeneralOpenAIRequest{Messages: base}, "coding-auto"))
	require.True(t, PrepareAutoConversationAffinity(second, &dto.GeneralOpenAIRequest{Messages: continued}, "coding-auto"))
	firstMeta, ok := getChannelAffinityMeta(first)
	require.True(t, ok)
	secondMeta, ok := getChannelAffinityMeta(second)
	require.True(t, ok)
	assert.Equal(t, firstMeta.CacheKey, secondMeta.CacheKey)
	assert.Equal(t, autoConversationAffinityRule, firstMeta.RuleName)
}

func TestPrepareAutoConversationAffinityIsTenantScoped(t *testing.T) {
	first := autoConversationTestContext(11, 21)
	second := autoConversationTestContext(11, 22)
	request := &dto.GeneralOpenAIRequest{PromptCacheKey: "agent-session"}

	require.True(t, PrepareAutoConversationAffinity(first, request, "coding-auto"))
	require.True(t, PrepareAutoConversationAffinity(second, request, "coding-auto"))
	firstMeta, ok := getChannelAffinityMeta(first)
	require.True(t, ok)
	secondMeta, ok := getChannelAffinityMeta(second)
	require.True(t, ok)
	assert.NotEqual(t, firstMeta.CacheKey, secondMeta.CacheKey)
}

func autoConversationTestContext(userID, tokenID int) *gin.Context {
	ctx, _ := gin.CreateTestContext(httptest.NewRecorder())
	ctx.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)
	common.SetContextKey(ctx, constant.ContextKeyUserId, userID)
	common.SetContextKey(ctx, constant.ContextKeyTokenId, tokenID)
	return ctx
}
