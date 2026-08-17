package claude

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/constant"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relaykit/relayconvert/canonical"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const canonicalClaudeResponse = `{"id":"msg_1","type":"message","role":"assistant","model":"claude-test","content":[{"type":"text","text":"ok"}],"stop_reason":"end_turn","usage":{"input_tokens":2,"output_tokens":1}}`

func TestClaudeHandlerDoesNotPublishBodyWhenCanonicalCommitFails(t *testing.T) {
	recorder, ctx := claudeCanonicalPublicationContext(t, "/v1/messages")
	info := failingClaudeCanonicalPublicationInfo(t, types.RelayFormatClaude)

	_, apiErr := ClaudeHandler(ctx, &http.Response{Body: io.NopCloser(strings.NewReader(canonicalClaudeResponse))}, info)

	require.NotNil(t, apiErr)
	assert.True(t, types.IsSkipRetryError(apiErr))
	assert.Empty(t, recorder.Body.String())
}

func TestClaudeHandlerPublishesCanonicalConversationResponseID(t *testing.T) {
	recorder, ctx := claudeCanonicalPublicationContext(t, "/v1/messages")
	info := &relaycommon.RelayInfo{
		RelayFormat:           types.RelayFormatClaude,
		CanonicalConversation: &relaycommon.CanonicalConversationMeta{ResponseID: "virtual-response-1"},
		OriginModelName:       "coding-auto", ChannelMeta: &relaycommon.ChannelMeta{UpstreamModelName: "claude-test"},
	}

	_, apiErr := ClaudeHandler(ctx, &http.Response{Body: io.NopCloser(strings.NewReader(canonicalClaudeResponse))}, info)

	require.Nil(t, apiErr)
	assert.Contains(t, recorder.Body.String(), `"id":"virtual-response-1"`)
	assert.NotContains(t, recorder.Body.String(), `"id":"msg_1"`)
}

func TestClaudeHandlerCommitsNativeRefusalBlockAsCanonicalRefusal(t *testing.T) {
	recorder, ctx := claudeCanonicalPublicationContext(t, "/v1/messages")
	state := canonical.New()
	state.Turns = []canonical.Turn{{Role: "user", Parts: []canonical.Part{{Kind: canonical.PartText, Role: "user", Text: "unsafe"}}}}
	require.NoError(t, state.Finalize())
	execution := canonical.NewExecution("response-1", state.Revision)
	require.NoError(t, execution.Advance(canonical.StatusRouting))
	require.NoError(t, execution.Advance(canonical.StatusUpstreamStarted))
	info := &relaycommon.RelayInfo{
		RelayFormat: types.RelayFormatClaude, CanonicalState: &state, CanonicalExecution: execution,
		OriginModelName: "claude-test", ChannelMeta: &relaycommon.ChannelMeta{UpstreamModelName: "claude-test"},
	}
	response := &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(
		`{"id":"msg_1","type":"message","role":"assistant","model":"claude-test","content":[{"type":"refusal","refusal":"I cannot help."}],"stop_reason":"refusal","usage":{"input_tokens":2,"output_tokens":1}}`,
	))}

	_, apiErr := ClaudeHandler(ctx, response, info)

	require.Nil(t, apiErr)
	require.NotNil(t, info.CanonicalExecution.Commit)
	checkpoint := info.CanonicalExecution.Commit.Checkpoint
	require.Len(t, checkpoint.Parts, 1)
	assert.Equal(t, canonical.PartRefusal, checkpoint.Parts[0].Kind)
	assert.Equal(t, "I cannot help.", checkpoint.Parts[0].Text)
	assert.Contains(t, recorder.Body.String(), `"refusal":"I cannot help."`)
}

func TestClaudeStreamHandlerPublishesCanonicalConversationResponseID(t *testing.T) {
	withClaudeStreamingTimeout(t)
	recorder, ctx := claudeCanonicalPublicationContext(t, "/v1/messages")
	info := &relaycommon.RelayInfo{
		RelayFormat: types.RelayFormatClaude, IsStream: true, DisablePing: true,
		CanonicalConversation: &relaycommon.CanonicalConversationMeta{ResponseID: "virtual-response-1"},
		OriginModelName:       "coding-auto", ChannelMeta: &relaycommon.ChannelMeta{UpstreamModelName: "claude-test"},
	}

	_, apiErr := ClaudeStreamHandler(ctx, &http.Response{Body: io.NopCloser(strings.NewReader(claudeCanonicalStream()))}, info)

	require.Nil(t, apiErr)
	assert.Contains(t, recorder.Body.String(), `"id":"virtual-response-1"`)
	assert.NotContains(t, recorder.Body.String(), `"id":"msg_1"`)
}

func TestClaudeStreamHandlerWithholdsMessageStopWhenCanonicalCommitFails(t *testing.T) {
	withClaudeStreamingTimeout(t)
	recorder, ctx := claudeCanonicalPublicationContext(t, "/v1/messages")
	info := failingClaudeCanonicalPublicationInfo(t, types.RelayFormatClaude)
	info.IsStream = true
	stream := claudeCanonicalStream()

	_, apiErr := ClaudeStreamHandler(ctx, &http.Response{Body: io.NopCloser(strings.NewReader(stream))}, info)

	require.NotNil(t, apiErr)
	assert.True(t, types.IsSkipRetryError(apiErr))
	assert.Contains(t, recorder.Body.String(), "content_block_delta")
	assert.NotContains(t, recorder.Body.String(), "event: message_stop")
}

func TestClaudeResponsesStreamHandlerWithholdsCompletedWhenCanonicalCommitFails(t *testing.T) {
	withClaudeStreamingTimeout(t)
	recorder, ctx := claudeCanonicalPublicationContext(t, "/v1/responses")
	info := failingClaudeCanonicalPublicationInfo(t, types.RelayFormatOpenAIResponses)
	info.IsStream = true

	_, apiErr := ClaudeResponsesStreamHandler(ctx, &http.Response{Body: io.NopCloser(strings.NewReader(claudeCanonicalStream()))}, info)

	require.NotNil(t, apiErr)
	assert.True(t, types.IsSkipRetryError(apiErr))
	assert.Contains(t, recorder.Body.String(), "response.output_text.delta")
	assert.NotContains(t, recorder.Body.String(), "response.completed")
}

func TestClaudeResponsesStreamHandlerPublishesIncompleteWithoutCanonicalCommit(t *testing.T) {
	withClaudeStreamingTimeout(t)
	recorder, ctx := claudeCanonicalPublicationContext(t, "/v1/responses")
	info := failingClaudeCanonicalPublicationInfo(t, types.RelayFormatOpenAIResponses)
	info.IsStream = true
	stream := strings.Replace(claudeCanonicalStream(), `"stop_reason":"end_turn"`, `"stop_reason":"max_tokens"`, 1)

	_, apiErr := ClaudeResponsesStreamHandler(ctx, &http.Response{Body: io.NopCloser(strings.NewReader(stream))}, info)

	require.Nil(t, apiErr)
	assert.Contains(t, recorder.Body.String(), "response.incomplete")
	assert.NotContains(t, recorder.Body.String(), "response.completed")
	assert.Nil(t, info.CanonicalExecution.Commit)
}

func claudeCanonicalPublicationContext(t *testing.T, path string) (*httptest.ResponseRecorder, *gin.Context) {
	t.Helper()
	gin.SetMode(gin.TestMode)
	recorder := httptest.NewRecorder()
	ctx, _ := gin.CreateTestContext(recorder)
	ctx.Request = httptest.NewRequest(http.MethodPost, path, nil)
	return recorder, ctx
}

func failingClaudeCanonicalPublicationInfo(t *testing.T, format types.RelayFormat) *relaycommon.RelayInfo {
	t.Helper()
	state := canonical.New()
	require.NoError(t, state.Finalize())
	execution := canonical.NewExecution("response-1", "mismatched-parent-revision")
	require.NoError(t, execution.Advance(canonical.StatusRouting))
	require.NoError(t, execution.Advance(canonical.StatusUpstreamStarted))
	return &relaycommon.RelayInfo{
		RelayFormat: format, CanonicalState: &state, CanonicalExecution: execution,
		OriginModelName: "claude-test", ChannelMeta: &relaycommon.ChannelMeta{UpstreamModelName: "claude-test"},
	}
}

func claudeCanonicalStream() string {
	return strings.Join([]string{
		`data: {"type":"message_start","message":{"id":"msg_1","model":"claude-test","usage":{"input_tokens":2,"output_tokens":1}}}`,
		"",
		`data: {"type":"content_block_start","index":0,"content_block":{"type":"text","text":""}}`,
		"",
		`data: {"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"partial"}}`,
		"",
		`data: {"type":"message_delta","delta":{"stop_reason":"end_turn"},"usage":{"output_tokens":1}}`,
		"",
		`data: {"type":"message_stop"}`,
		"",
	}, "\n")
}

func withClaudeStreamingTimeout(t *testing.T) {
	t.Helper()
	previous := constant.StreamingTimeout
	constant.StreamingTimeout = 30
	t.Cleanup(func() { constant.StreamingTimeout = previous })
}
