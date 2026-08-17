package relay

import (
	"bytes"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/relay/channel"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	relayconstant "github.com/QuantumNous/new-api/relay/constant"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type responsesViaChatAdaptor struct {
	channel.Adaptor
	body []byte
}

func (a *responsesViaChatAdaptor) ConvertOpenAIRequest(
	_ *gin.Context,
	_ *relaycommon.RelayInfo,
	request *dto.GeneralOpenAIRequest,
) (any, error) {
	return request, nil
}

func (a *responsesViaChatAdaptor) DoRequest(
	_ *gin.Context,
	_ *relaycommon.RelayInfo,
	requestBody io.Reader,
) (any, error) {
	var err error
	a.body, err = io.ReadAll(requestBody)
	if err != nil {
		return nil, err
	}
	return &http.Response{
		StatusCode: http.StatusOK,
		Header:     http.Header{"Content-Type": []string{"application/json"}},
		Body: io.NopCloser(bytes.NewBufferString(`{
			"id":"chatcmpl-upstream","object":"chat.completion","created":1,"model":"physical-model",
			"choices":[{"index":0,"message":{"role":"assistant","content":"OK"},"finish_reason":"stop"}],
			"usage":{"prompt_tokens":9,"completion_tokens":1,"total_tokens":10}
		}`)),
	}, nil
}

func TestResponsesViaChatCompletionsUsesPlannedWireProtocol(t *testing.T) {
	gin.SetMode(gin.TestMode)
	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil)

	info := &relaycommon.RelayInfo{
		RelayMode:       relayconstant.RelayModeResponses,
		RelayFormat:     types.RelayFormatOpenAIResponses,
		RequestURLPath:  "/v1/responses",
		OriginModelName: "coding-auto",
		ChannelMeta: &relaycommon.ChannelMeta{
			UpstreamModelName: "physical-model",
		},
	}
	info.BeginRequestAttempt(0)
	info.SetCurrentRequestAttemptRoute("candidate", 1, "physical-model", 1, 1, "price-v1", dto.AutoTargetOpenAIChat, "", 0)
	maxOutputTokens := uint(32)
	request := &dto.OpenAIResponsesRequest{
		Model:           "physical-model",
		MaxOutputTokens: &maxOutputTokens,
		Input:           []byte(`"Reply with OK."`),
	}
	adaptor := &responsesViaChatAdaptor{}

	usage, newAPIError := responsesViaChatCompletions(c, info, adaptor, request)
	require.Nil(t, newAPIError)
	require.NotNil(t, usage)
	assert.Equal(t, 10, usage.TotalTokens)
	assert.Equal(t, relayconstant.RelayModeResponses, info.RelayMode)
	assert.Equal(t, "/v1/responses", info.RequestURLPath)

	var upstream map[string]any
	require.NoError(t, common.Unmarshal(adaptor.body, &upstream))
	assert.Contains(t, upstream, "messages")
	assert.NotContains(t, upstream, "input")
	assert.Equal(t, "physical-model", upstream["model"])

	var downstream map[string]any
	require.NoError(t, common.Unmarshal(recorder.Body.Bytes(), &downstream))
	assert.Equal(t, "response", downstream["object"])
	assert.Equal(t, "coding-auto", downstream["model"])

	attempt := info.CurrentRequestAttempt()
	require.NotNil(t, attempt)
	assert.Equal(t, types.RelayFormatOpenAI, attempt.TargetFormat)
	assert.Equal(t, "convert", attempt.Mode)
}
