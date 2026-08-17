package claude

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/constant"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestClaudeStreamHandlerAcceptsMessageStopWhenConvertingToOpenAI(t *testing.T) {
	gin.SetMode(gin.TestMode)
	previousTimeout := constant.StreamingTimeout
	constant.StreamingTimeout = 30
	t.Cleanup(func() { constant.StreamingTimeout = previousTimeout })
	recorder := httptest.NewRecorder()
	ctx, _ := gin.CreateTestContext(recorder)
	ctx.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)
	stream := strings.Join([]string{
		`data: {"type":"message_start","message":{"id":"msg_1","model":"claude-test","usage":{"input_tokens":2,"output_tokens":1}}}`,
		"",
		`data: {"type":"content_block_start","index":0,"content_block":{"type":"text","text":""}}`,
		"",
		`data: {"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"OK"}}`,
		"",
		`data: {"type":"message_delta","delta":{"stop_reason":"end_turn"},"usage":{"output_tokens":2}}`,
		"",
		`data: {"type":"message_stop"}`,
		"",
	}, "\n")
	response := &http.Response{Body: io.NopCloser(strings.NewReader(stream))}
	info := &relaycommon.RelayInfo{
		RelayFormat:        types.RelayFormatOpenAI,
		IsStream:           true,
		ShouldIncludeUsage: true,
		ChannelMeta:        &relaycommon.ChannelMeta{UpstreamModelName: "claude-test"},
	}

	usage, apiErr := ClaudeStreamHandler(ctx, response, info)

	require.Nil(t, apiErr)
	require.NotNil(t, usage)
	assert.Equal(t, 2, usage.PromptTokens)
	assert.Equal(t, 2, usage.CompletionTokens)
	assert.Equal(t, "message_stop", info.StreamStatus.TerminalEvent)
	assert.Contains(t, recorder.Body.String(), `"finish_reason":"stop"`)
	assert.Contains(t, recorder.Body.String(), `data: [DONE]`)
}

func TestClaudeStreamHandlerRecordsReturnAfterTerminalFlush(t *testing.T) {
	gin.SetMode(gin.TestMode)
	previousTimeout := constant.StreamingTimeout
	constant.StreamingTimeout = 30
	t.Cleanup(func() { constant.StreamingTimeout = previousTimeout })
	recorder := httptest.NewRecorder()
	ctx, _ := gin.CreateTestContext(recorder)
	ctx.Request = httptest.NewRequest("POST", "/v1/messages", nil)
	response := &http.Response{
		Body: io.NopCloser(bytes.NewBufferString("data: {\"type\":\"message_stop\"}\n\n")),
	}
	info := &relaycommon.RelayInfo{
		RelayFormat: types.RelayFormatClaude,
		IsStream:    true,
		ChannelMeta: &relaycommon.ChannelMeta{UpstreamModelName: "coding-auto"},
	}

	_, err := ClaudeStreamHandler(ctx, response, info)

	require.Nil(t, err)
	require.NotNil(t, info.StreamStatus)
	assert.Equal(t, "message_stop", info.StreamStatus.TerminalEvent)
	assert.True(t, info.StreamStatus.TerminalFlushSucceeded)
	assert.True(t, info.StreamStatus.HandlerReturned)
}

func TestClaudeStreamHandlerRejectsEOFWithoutMessageStop(t *testing.T) {
	gin.SetMode(gin.TestMode)
	previousTimeout := constant.StreamingTimeout
	constant.StreamingTimeout = 30
	t.Cleanup(func() { constant.StreamingTimeout = previousTimeout })
	recorder := httptest.NewRecorder()
	ctx, _ := gin.CreateTestContext(recorder)
	ctx.Request = httptest.NewRequest("POST", "/v1/messages", nil)
	response := &http.Response{Body: io.NopCloser(bytes.NewBufferString("data: {\"type\":\"content_block_delta\",\"delta\":{\"type\":\"text_delta\",\"text\":\"partial\"}}\n\n"))}
	info := &relaycommon.RelayInfo{RelayFormat: types.RelayFormatClaude, IsStream: true,
		ChannelMeta: &relaycommon.ChannelMeta{UpstreamModelName: "coding-auto"}}

	_, apiErr := ClaudeStreamHandler(ctx, response, info)

	require.NotNil(t, apiErr)
	assert.ErrorIs(t, apiErr.Err, relaycommon.ErrStreamTerminatedUnexpectedly)
}

func TestHandleStreamResponseDataDefersClaudeTerminalFlush(t *testing.T) {
	gin.SetMode(gin.TestMode)
	recorder := httptest.NewRecorder()
	ctx, _ := gin.CreateTestContext(recorder)
	ctx.Request = httptest.NewRequest("POST", "/v1/messages", nil)
	info := &relaycommon.RelayInfo{
		RelayFormat:  types.RelayFormatClaude,
		StreamStatus: relaycommon.NewStreamStatus(),
	}
	claudeInfo := &ClaudeResponseInfo{Usage: &dto.Usage{}}

	err := HandleStreamResponseData(ctx, info, claudeInfo, `{"type":"message_stop"}`)

	require.Nil(t, err)
	assert.Equal(t, "message_stop", info.StreamStatus.TerminalEvent)
	assert.False(t, info.StreamStatus.TerminalFlushAttempted)
	assert.False(t, info.StreamStatus.TerminalFlushSucceeded)
	assert.Empty(t, recorder.Body.String())
}

func TestClaudeStreamHandlerRecordsFailedTerminalFlushAfterCommit(t *testing.T) {
	gin.SetMode(gin.TestMode)
	recorder := httptest.NewRecorder()
	ctx, _ := gin.CreateTestContext(recorder)
	requestContext, cancel := context.WithCancel(context.Background())
	defer cancel()
	ctx.Request = httptest.NewRequest("POST", "/v1/messages", nil).WithContext(requestContext)
	info := &relaycommon.RelayInfo{RelayFormat: types.RelayFormatClaude, IsStream: true,
		ChannelMeta: &relaycommon.ChannelMeta{UpstreamModelName: "coding-auto"}}
	response := &http.Response{Body: &cancelAtEOFReadCloser{
		Reader: strings.NewReader("data: {\"type\":\"message_stop\"}\n\n"), cancel: cancel,
	}}

	_, err := ClaudeStreamHandler(ctx, response, info)

	require.NotNil(t, err)
	assert.Equal(t, "message_stop", info.StreamStatus.TerminalEvent)
	assert.True(t, info.StreamStatus.TerminalFlushAttempted)
	assert.False(t, info.StreamStatus.TerminalFlushSucceeded)
	assert.Empty(t, recorder.Body.String())
}

type cancelAtEOFReadCloser struct {
	*strings.Reader
	cancel context.CancelFunc
}

func (r *cancelAtEOFReadCloser) Read(p []byte) (int, error) {
	n, err := r.Reader.Read(p)
	if err == io.EOF {
		r.cancel()
	}
	return n, err
}

func (r *cancelAtEOFReadCloser) Close() error { return nil }
