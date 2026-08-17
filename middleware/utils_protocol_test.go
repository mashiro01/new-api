package middleware

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestAbortWithProtocolMessageUsesInboundEnvelope(t *testing.T) {
	gin.SetMode(gin.TestMode)
	tests := []struct {
		name string
		path string
		want string
	}{
		{
			name: "OpenAI",
			path: "/v1/chat/completions",
			want: `{"error":{"message":"invalid request (request id: req-effect)","type":"invalid_request","param":"","code":"invalid_request"}}`,
		},
		{
			name: "Claude",
			path: "/v1/messages",
			want: `{"type":"error","error":{"type":"invalid_request","message":"invalid request (request id: req-effect)"}}`,
		},
		{
			name: "Gemini",
			path: "/v1/models/gemini-pro:generateContent",
			want: `{"error":{"code":400,"status":"INVALID_ARGUMENT","message":"invalid request (request id: req-effect)","details":[{"reason":"invalid_request"}]}}`,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			recorder := httptest.NewRecorder()
			ctx, _ := gin.CreateTestContext(recorder)
			ctx.Request = httptest.NewRequest(http.MethodPost, tt.path, nil)
			ctx.Set(common.RequestIdKey, "req-effect")

			abortWithProtocolMessage(ctx, http.StatusBadRequest, "invalid request", types.ErrorCodeInvalidRequest)

			assert.Equal(t, http.StatusBadRequest, recorder.Code)
			require.JSONEq(t, tt.want, recorder.Body.String())
			assert.True(t, ctx.IsAborted())
		})
	}
}

func TestAbortWithProtocolMessageUsesNoCompatibleChannelEnvelope(t *testing.T) {
	gin.SetMode(gin.TestMode)
	tests := []struct {
		name string
		path string
		want string
	}{
		{
			name: "OpenAI",
			path: "/v1/responses",
			want: `{"error":{"message":"no compatible channel is available for this request (request id: req-effect)","type":"no_compatible_channel","param":"","code":"no_compatible_channel"}}`,
		},
		{
			name: "Claude",
			path: "/v1/messages",
			want: `{"type":"error","error":{"type":"no_compatible_channel","message":"no compatible channel is available for this request (request id: req-effect)"}}`,
		},
		{
			name: "Gemini",
			path: "/v1/models/gemini-pro:generateContent",
			want: `{"error":{"code":503,"status":"UNAVAILABLE","message":"no compatible channel is available for this request (request id: req-effect)","details":[{"reason":"no_compatible_channel"}]}}`,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			recorder := httptest.NewRecorder()
			ctx, _ := gin.CreateTestContext(recorder)
			ctx.Request = httptest.NewRequest(http.MethodPost, tt.path, nil)
			ctx.Set(common.RequestIdKey, "req-effect")

			abortWithProtocolMessage(ctx, http.StatusServiceUnavailable, "no compatible channel is available for this request", types.ErrorCodeNoCompatibleChannel)

			assert.Equal(t, http.StatusServiceUnavailable, recorder.Code)
			require.JSONEq(t, tt.want, recorder.Body.String())
			assert.True(t, ctx.IsAborted())
		})
	}
}

func TestInferRelayFormatFromPath(t *testing.T) {
	tests := []struct {
		name string
		path string
		want types.RelayFormat
	}{
		{name: "claude messages", path: "/v1/messages", want: types.RelayFormatClaude},
		{name: "gemini models", path: "/v1/models/gemini-pro:generateContent", want: types.RelayFormatGemini},
		{name: "gemini engines", path: "/v1/engines/gemini-pro/embeddings", want: types.RelayFormatGemini},
		{name: "openai default", path: "/v1/chat/completions", want: types.RelayFormatOpenAI},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.want, inferRelayFormatFromPath(tt.path))
		})
	}
}
