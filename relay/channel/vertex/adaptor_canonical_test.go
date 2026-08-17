package vertex

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/QuantumNous/new-api/constant"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/relayconvert/canonical"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestConvertOpenAIRequestProjectsCanonicalStateBeforeVertexGeminiConversion(t *testing.T) {
	state, err := canonical.Parse(&dto.GeneralOpenAIRequest{
		Model: "coding-auto", Messages: []dto.Message{{Role: "user", Content: "canonical chat history"}},
	})
	require.NoError(t, err)
	info := &relaycommon.RelayInfo{
		RelayFormat:           types.RelayFormatOpenAI,
		OriginModelName:       "coding-auto",
		CanonicalState:        &state,
		CanonicalConversation: &relaycommon.CanonicalConversationMeta{},
		ChannelMeta: &relaycommon.ChannelMeta{
			ApiType:           constant.APITypeGemini,
			UpstreamModelName: "gemini-test",
		},
	}
	info.ApiType = constant.APITypeGemini
	info.UpstreamModelName = "gemini-test"
	info.BeginRequestAttempt(0)
	info.SetCurrentRequestAttemptRoute("candidate-gemini", 1, "gemini-test", 1, 1, "pricing-v1", dto.AutoTargetOpenAIChat, "", 1)
	gin.SetMode(gin.TestMode)
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)

	converted, err := (&Adaptor{RequestMode: RequestModeGemini}).ConvertOpenAIRequest(c, info, &dto.GeneralOpenAIRequest{
		Model: "coding-auto", Messages: []dto.Message{{Role: "user", Content: "raw incoming history"}},
	})
	require.NoError(t, err)
	geminiRequest, ok := converted.(*dto.GeminiChatRequest)
	require.True(t, ok)
	assert.Contains(t, fmt.Sprint(geminiRequest.Contents), "canonical chat history")
	assert.NotContains(t, fmt.Sprint(geminiRequest.Contents), "raw incoming history")
}
