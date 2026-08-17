package types

import (
	"errors"
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestNewAPIErrorStableProtocolProjections(t *testing.T) {
	tests := []struct {
		name         string
		code         ErrorCode
		statusCode   int
		message      string
		geminiStatus string
	}{
		{
			name:         "invalid request",
			code:         ErrorCodeInvalidRequest,
			statusCode:   http.StatusBadRequest,
			message:      "invalid request (request id: req-1)",
			geminiStatus: "INVALID_ARGUMENT",
		},
		{
			name:         "no compatible channel",
			code:         ErrorCodeNoCompatibleChannel,
			statusCode:   http.StatusServiceUnavailable,
			message:      "no compatible channel is available for this request (request id: req-1)",
			geminiStatus: "UNAVAILABLE",
		},
		{
			name:         "conversion failed",
			code:         ErrorCodeConvertRequestFailed,
			statusCode:   http.StatusInternalServerError,
			message:      "request conversion failed due to an internal gateway error (request id: req-1)",
			geminiStatus: "INTERNAL",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := NewOpenAIError(errors.New("technical detail"), tt.code, tt.statusCode)
			err.SetMessage(tt.message)

			openAI := err.ToOpenAIError()
			assert.Equal(t, tt.message, openAI.Message)
			assert.Equal(t, string(tt.code), openAI.Type)
			assert.Equal(t, tt.code, openAI.Code)

			claude := err.ToClaudeError()
			assert.Equal(t, tt.message, claude.Message)
			assert.Equal(t, string(tt.code), claude.Type)

			gemini := err.ToGeminiError()
			assert.Equal(t, tt.statusCode, gemini.Code)
			assert.Equal(t, tt.geminiStatus, gemini.Status)
			assert.Equal(t, tt.message, gemini.Message)
			assert.Equal(t, []GeminiErrorDetail{{Reason: string(tt.code)}}, gemini.Details)
		})
	}
}
