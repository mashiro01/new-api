package openai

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
	"github.com/QuantumNous/new-api/service"
	"github.com/alicebob/miniredis/v2"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestOaiResponsesHandlerDoesNotPublishBodyWhenCanonicalCommitFails(t *testing.T) {
	recorder, ctx := canonicalPublicationContext(t, "/v1/responses")
	info := failingCanonicalPublicationInfo(t, types.RelayFormatOpenAIResponses)
	response := &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(
		`{"id":"resp_1","status":"completed","output":[{"type":"message","role":"assistant","content":[{"type":"output_text","text":"ok"}]}],"usage":{"input_tokens":2,"output_tokens":1,"total_tokens":3}}`,
	))}

	_, apiErr := OaiResponsesHandler(ctx, info, response)

	require.NotNil(t, apiErr)
	assert.True(t, types.IsSkipRetryError(apiErr))
	assert.Empty(t, recorder.Body.String())
}

func TestOaiResponsesHandlerPublishesCanonicalConversationResponseID(t *testing.T) {
	recorder, ctx := canonicalPublicationContext(t, "/v1/responses")
	info := &relaycommon.RelayInfo{
		CanonicalConversation: &relaycommon.CanonicalConversationMeta{ResponseID: "virtual-response-1"},
		ChannelMeta:           &relaycommon.ChannelMeta{UpstreamModelName: "gpt-test"},
	}
	response := &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(
		`{"id":"provider-response-1","status":"completed","output":[],"usage":{"input_tokens":2,"output_tokens":1,"total_tokens":3}}`,
	))}

	_, apiErr := OaiResponsesHandler(ctx, info, response)

	require.Nil(t, apiErr)
	assert.Contains(t, recorder.Body.String(), `"id":"virtual-response-1"`)
	assert.NotContains(t, recorder.Body.String(), "provider-response-1")
}

func TestOaiResponsesHandlerCommitsRefusalContentAsCanonicalRefusal(t *testing.T) {
	recorder, ctx := canonicalPublicationContext(t, "/v1/responses")
	state := canonical.New()
	state.Turns = []canonical.Turn{{Role: "user", Parts: []canonical.Part{{Kind: canonical.PartText, Role: "user", Text: "unsafe"}}}}
	require.NoError(t, state.Finalize())
	execution := canonical.NewExecution("response-1", state.Revision)
	require.NoError(t, execution.Advance(canonical.StatusRouting))
	require.NoError(t, execution.Advance(canonical.StatusUpstreamStarted))
	info := &relaycommon.RelayInfo{
		RelayFormat: types.RelayFormatOpenAIResponses, CanonicalState: &state, CanonicalExecution: execution,
		OriginModelName: "gpt-test", ChannelMeta: &relaycommon.ChannelMeta{UpstreamModelName: "gpt-test"},
	}
	response := &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(
		`{"id":"resp_1","status":"completed","output":[{"type":"message","role":"assistant","content":[{"type":"refusal","refusal":"I cannot help."}]}],"usage":{"input_tokens":2,"output_tokens":1,"total_tokens":3}}`,
	))}

	_, apiErr := OaiResponsesHandler(ctx, info, response)

	require.Nil(t, apiErr)
	require.NotNil(t, info.CanonicalExecution.Commit)
	checkpoint := info.CanonicalExecution.Commit.Checkpoint
	require.Len(t, checkpoint.Parts, 1)
	assert.Equal(t, canonical.PartRefusal, checkpoint.Parts[0].Kind)
	assert.Equal(t, "I cannot help.", checkpoint.Parts[0].Text)
	assert.Contains(t, recorder.Body.String(), `"refusal":"I cannot help."`)
}

func TestOaiResponsesCompactionHandlerPublishesOpaqueOutputWithoutCheckpoint(t *testing.T) {
	recorder, ctx := canonicalPublicationContext(t, "/v1/responses/compact")
	info := &relaycommon.RelayInfo{
		CanonicalConversation: &relaycommon.CanonicalConversationMeta{ResponseID: "virtual-compaction-1"},
	}
	response := &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(
		`{"id":"provider-compaction-1","object":"response.compaction","output":[{"type":"compaction","id":"cmp_1","encrypted_content":"opaque"}],"usage":{"input_tokens":3,"output_tokens":1,"total_tokens":4}}`,
	))}

	_, apiErr := OaiResponsesCompactionHandler(ctx, info, response)

	require.Nil(t, apiErr)
	assert.Contains(t, recorder.Body.String(), `"id":"virtual-compaction-1"`)
	assert.NotContains(t, recorder.Body.String(), "provider-compaction-1")
}

func TestOaiResponsesCompactionHandlerWithholdsBodyWhenCheckpointCommitFails(t *testing.T) {
	recorder, ctx := canonicalPublicationContext(t, "/v1/responses/compact")
	state := canonical.New()
	state.Turns = []canonical.Turn{{Role: "user", Parts: []canonical.Part{{Kind: canonical.PartText, Role: "user", Text: "question"}}}}
	require.NoError(t, state.Finalize())
	info := &relaycommon.RelayInfo{
		CanonicalState: &state,
		CanonicalConversation: &relaycommon.CanonicalConversationMeta{
			TenantScope: "tenant-a", VirtualModel: "coding-auto", ConversationID: "conv-1",
			ResponseID: "virtual-compaction-1", ParentRevision: state.Revision,
		},
	}
	response := &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(
		`{"id":"provider-compaction-1","object":"response.compaction","output":[{"type":"message","role":"assistant","content":[{"type":"output_text","text":"summary"}]}],"usage":{"input_tokens":3,"output_tokens":1,"total_tokens":4}}`,
	))}

	_, apiErr := OaiResponsesCompactionHandler(ctx, info, response)

	require.NotNil(t, apiErr)
	assert.True(t, types.IsSkipRetryError(apiErr))
	assert.Empty(t, recorder.Body.String(), "checkpoint failure must happen before response publication")
}

func TestOaiResponsesHandlerPublishesUnsuccessfulResponseWithoutCanonicalCommit(t *testing.T) {
	for _, status := range []string{"failed", "incomplete", "cancelled", "canceled"} {
		t.Run(status, func(t *testing.T) {
			recorder, ctx := canonicalPublicationContext(t, "/v1/responses")
			info := failingCanonicalPublicationInfo(t, types.RelayFormatOpenAIResponses)
			response := &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(
				`{"id":"resp_1","status":"` + status + `","output":[],"usage":{"input_tokens":2,"output_tokens":0,"total_tokens":2}}`,
			))}

			_, apiErr := OaiResponsesHandler(ctx, info, response)

			require.Nil(t, apiErr)
			assert.Contains(t, recorder.Body.String(), `"status":"`+status+`"`)
			assert.Nil(t, info.CanonicalExecution.Commit)
		})
	}
}

func TestOpenaiHandlerDoesNotPublishBodyWhenCanonicalCommitFails(t *testing.T) {
	recorder, ctx := canonicalPublicationContext(t, "/v1/chat/completions")
	info := failingCanonicalPublicationInfo(t, types.RelayFormatOpenAI)
	response := &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(
		`{"id":"chatcmpl_1","model":"gpt-test","choices":[{"index":0,"message":{"role":"assistant","content":"ok"},"finish_reason":"stop"}],"usage":{"prompt_tokens":2,"completion_tokens":1,"total_tokens":3}}`,
	))}

	_, apiErr := OpenaiHandler(ctx, info, response)

	require.NotNil(t, apiErr)
	assert.True(t, types.IsSkipRetryError(apiErr))
	assert.Empty(t, recorder.Body.String())
}

func TestOpenaiHandlerPublishesCanonicalConversationResponseID(t *testing.T) {
	recorder, ctx := canonicalPublicationContext(t, "/v1/chat/completions")
	info := &relaycommon.RelayInfo{
		RelayFormat:           types.RelayFormatOpenAI,
		CanonicalConversation: &relaycommon.CanonicalConversationMeta{ResponseID: "virtual-response-1"},
		OriginModelName:       "coding-auto",
		ChannelMeta:           &relaycommon.ChannelMeta{UpstreamModelName: "gpt-test"},
	}
	response := &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(
		`{"id":"provider-response-1","model":"gpt-test","object":"chat.completion","choices":[{"index":0,"message":{"role":"assistant","content":"ok"},"finish_reason":"stop"}],"usage":{"prompt_tokens":2,"completion_tokens":1,"total_tokens":3}}`,
	))}

	_, apiErr := OpenaiHandler(ctx, info, response)

	require.Nil(t, apiErr)
	assert.Contains(t, recorder.Body.String(), `"id":"virtual-response-1"`)
	assert.NotContains(t, recorder.Body.String(), "provider-response-1")
}

func TestOpenaiHandlerCommitsAssistantRefusalAsCanonicalRefusal(t *testing.T) {
	recorder, ctx := canonicalPublicationContext(t, "/v1/chat/completions")
	state := canonical.New()
	state.Turns = []canonical.Turn{{Role: "user", Parts: []canonical.Part{{Kind: canonical.PartText, Role: "user", Text: "unsafe"}}}}
	require.NoError(t, state.Finalize())
	execution := canonical.NewExecution("response-1", state.Revision)
	require.NoError(t, execution.Advance(canonical.StatusRouting))
	require.NoError(t, execution.Advance(canonical.StatusUpstreamStarted))
	info := &relaycommon.RelayInfo{
		RelayFormat: types.RelayFormatOpenAI, CanonicalState: &state, CanonicalExecution: execution,
		OriginModelName: "gpt-test", ChannelMeta: &relaycommon.ChannelMeta{UpstreamModelName: "gpt-test"},
	}
	response := &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(
		`{"id":"chatcmpl_1","model":"gpt-test","choices":[{"index":0,"message":{"role":"assistant","content":null,"refusal":"I cannot help."},"finish_reason":"stop"}],"usage":{"prompt_tokens":2,"completion_tokens":1,"total_tokens":3}}`,
	))}

	_, apiErr := OpenaiHandler(ctx, info, response)

	require.Nil(t, apiErr)
	require.NotNil(t, info.CanonicalExecution.Commit)
	checkpoint := info.CanonicalExecution.Commit.Checkpoint
	require.Len(t, checkpoint.Parts, 1)
	assert.Equal(t, canonical.PartRefusal, checkpoint.Parts[0].Kind)
	assert.Equal(t, "I cannot help.", checkpoint.Parts[0].Text)
	assert.Contains(t, recorder.Body.String(), `"refusal":"I cannot help."`)
}

func TestOaiResponsesStreamHandlerWithholdsTerminalWhenCanonicalCommitFails(t *testing.T) {
	withStreamingTimeout(t)
	recorder, ctx := canonicalPublicationContext(t, "/v1/responses")
	info := failingCanonicalPublicationInfo(t, types.RelayFormatOpenAIResponses)
	info.DisablePing = true
	stream := strings.Join([]string{
		`data: {"type":"response.output_text.delta","delta":"partial"}`,
		"",
		`data: {"type":"response.completed","response":{"status":"completed","usage":{"input_tokens":2,"output_tokens":1,"total_tokens":3}}}`,
		"",
		"data: [DONE]",
		"",
	}, "\n")

	_, apiErr := OaiResponsesStreamHandler(ctx, info, &http.Response{Body: io.NopCloser(strings.NewReader(stream))})

	require.NotNil(t, apiErr)
	assert.True(t, types.IsSkipRetryError(apiErr))
	assert.Contains(t, recorder.Body.String(), "response.output_text.delta")
	assert.NotContains(t, recorder.Body.String(), "response.completed")
}

func TestOaiResponsesStreamHandlerPublishesUnsuccessfulTerminalWithoutCanonicalCommit(t *testing.T) {
	for _, terminal := range []string{"response.failed", "response.incomplete", "response.cancelled"} {
		t.Run(terminal, func(t *testing.T) {
			withStreamingTimeout(t)
			recorder, ctx := canonicalPublicationContext(t, "/v1/responses")
			info := failingCanonicalPublicationInfo(t, types.RelayFormatOpenAIResponses)
			info.DisablePing = true
			stream := strings.Join([]string{
				`data: {"type":"response.output_text.delta","delta":"partial"}`,
				"",
				`data: {"type":"` + terminal + `","response":{"status":"incomplete"}}`,
				"",
				"data: [DONE]",
				"",
			}, "\n")

			_, apiErr := OaiResponsesStreamHandler(ctx, info, &http.Response{Body: io.NopCloser(strings.NewReader(stream))})

			require.Nil(t, apiErr)
			assert.Contains(t, recorder.Body.String(), terminal)
			assert.Nil(t, info.CanonicalExecution.Commit)
			assert.True(t, info.StreamStatus.TerminalFlushAttempted)
			assert.True(t, info.StreamStatus.TerminalFlushSucceeded)
		})
	}
}

func TestOaiResponsesStreamHandlerPublishesCanonicalConversationResponseID(t *testing.T) {
	withStreamingTimeout(t)
	recorder, ctx := canonicalPublicationContext(t, "/v1/responses")
	info := &relaycommon.RelayInfo{
		CanonicalConversation: &relaycommon.CanonicalConversationMeta{ResponseID: "virtual-response-1"},
		DisablePing:           true, OriginModelName: "gpt-test",
		ChannelMeta: &relaycommon.ChannelMeta{UpstreamModelName: "gpt-test"},
	}
	stream := strings.Join([]string{
		`data: {"type":"response.created","response":{"id":"provider-response-1","status":"in_progress"}}`,
		"",
		`data: {"type":"response.completed","response":{"id":"provider-response-1","status":"completed","usage":{"input_tokens":2,"output_tokens":1,"total_tokens":3}}}`,
		"",
		"data: [DONE]",
		"",
	}, "\n")

	_, apiErr := OaiResponsesStreamHandler(ctx, info, &http.Response{Body: io.NopCloser(strings.NewReader(stream))})

	require.Nil(t, apiErr)
	assert.Equal(t, 2, strings.Count(recorder.Body.String(), `"id":"virtual-response-1"`))
	assert.NotContains(t, recorder.Body.String(), "provider-response-1")
}

func TestOaiResponsesStreamHandlerPersistsCanonicalConversation(t *testing.T) {
	withStreamingTimeout(t)
	redisServer := miniredis.RunT(t)
	t.Setenv("VIRTUAL_CACHE_REDIS_CONN_STRING", "redis://"+redisServer.Addr()+"/0")
	require.NoError(t, service.InitVirtualCache())

	recorder, ctx := canonicalPublicationContext(t, "/v1/responses")
	state := canonical.New()
	state.Turns = []canonical.Turn{{
		Role: "user", Parts: []canonical.Part{{Kind: canonical.PartText, Role: "user", Text: "question"}},
	}}
	require.NoError(t, state.Finalize())
	parentRevision := state.Revision
	execution := canonical.NewExecution("virtual-response-1", parentRevision)
	require.NoError(t, execution.Advance(canonical.StatusRouting))
	require.NoError(t, execution.Advance(canonical.StatusUpstreamStarted))
	info := &relaycommon.RelayInfo{
		RelayFormat: types.RelayFormatOpenAIResponses, DisablePing: true,
		CanonicalState: &state, CanonicalExecution: execution,
		CanonicalConversation: &relaycommon.CanonicalConversationMeta{
			TenantScope: "tenant-a", VirtualModel: "coding-auto", ConversationID: "conversation-1",
			ResponseID: "virtual-response-1", CreatedAt: 1, BranchProvider: "openai",
			BranchProtocol: "responses", BranchProfile: "channel-1:gpt-test", AdapterRevision: service.CanonicalAdapterRevision,
		},
		OriginModelName: "coding-auto", ChannelMeta: &relaycommon.ChannelMeta{UpstreamModelName: "gpt-test"},
	}
	stream := strings.Join([]string{
		`data: {"type":"response.output_text.delta","delta":"answer"}`,
		"",
		`data: {"type":"response.completed","response":{"id":"provider-response-1","status":"completed","usage":{"input_tokens":2,"output_tokens":1,"total_tokens":3}}}`,
		"",
		"data: [DONE]",
		"",
	}, "\n")

	_, apiErr := OaiResponsesStreamHandler(ctx, info, &http.Response{Body: io.NopCloser(strings.NewReader(stream))})

	require.Nil(t, apiErr)
	assert.Contains(t, recorder.Body.String(), "response.completed")
	snapshot, err := service.ResolveCanonicalConversation(t.Context(), service.CanonicalConversationScope{
		Tenant: "tenant-a", VirtualModel: "coding-auto",
	}, service.CanonicalConversationReference{ResponseID: "virtual-response-1"})
	require.NoError(t, err)
	assert.Equal(t, "conversation-1", snapshot.ConversationID)
	assert.Equal(t, parentRevision, info.CanonicalExecution.ParentRevision)
	assert.Equal(t, info.CanonicalState.Revision, snapshot.CanonicalRevision)
	require.Len(t, snapshot.State.Turns, 2)
	require.Len(t, snapshot.State.Turns[1].Parts, 1)
	assert.Equal(t, "assistant", snapshot.State.Turns[1].Role)
	assert.Equal(t, "answer", snapshot.State.Turns[1].Parts[0].Text)
	assert.Equal(t, "openai", snapshot.ProducingBranch.Provider)
	assert.Equal(t, "responses", snapshot.ProducingBranch.Protocol)
}

func TestOaiStreamHandlerPublishesCanonicalConversationResponseID(t *testing.T) {
	withStreamingTimeout(t)
	recorder, ctx := canonicalPublicationContext(t, "/v1/chat/completions")
	info := &relaycommon.RelayInfo{
		RelayFormat: types.RelayFormatOpenAI, DisablePing: true,
		CanonicalConversation: &relaycommon.CanonicalConversationMeta{ResponseID: "virtual-response-1"},
		OriginModelName:       "coding-auto", ChannelMeta: &relaycommon.ChannelMeta{UpstreamModelName: "gpt-test"},
	}
	stream := strings.Join([]string{
		`data: {"id":"provider-response-1","object":"chat.completion.chunk","model":"gpt-test","choices":[{"index":0,"delta":{"role":"assistant","content":"answer"},"finish_reason":null}]}`,
		"",
		`data: {"id":"provider-response-1","object":"chat.completion.chunk","model":"gpt-test","choices":[{"index":0,"delta":{},"finish_reason":"stop"}]}`,
		"",
		"data: [DONE]",
		"",
	}, "\n")

	_, apiErr := OaiStreamHandler(ctx, info, &http.Response{Body: io.NopCloser(strings.NewReader(stream))})

	require.Nil(t, apiErr)
	assert.Contains(t, recorder.Body.String(), `"id":"virtual-response-1"`)
	assert.NotContains(t, recorder.Body.String(), "provider-response-1")
}

func TestOaiResponsesStreamHandlerCommitsRefusalAsCanonicalRefusal(t *testing.T) {
	withStreamingTimeout(t)
	recorder, ctx := canonicalPublicationContext(t, "/v1/responses")
	state := canonical.New()
	state.Turns = []canonical.Turn{{Role: "user", Parts: []canonical.Part{{Kind: canonical.PartText, Role: "user", Text: "unsafe"}}}}
	require.NoError(t, state.Finalize())
	execution := canonical.NewExecution("response-1", state.Revision)
	require.NoError(t, execution.Advance(canonical.StatusRouting))
	require.NoError(t, execution.Advance(canonical.StatusUpstreamStarted))
	info := &relaycommon.RelayInfo{
		RelayFormat: types.RelayFormatOpenAIResponses, DisablePing: true,
		CanonicalState: &state, CanonicalExecution: execution,
		OriginModelName: "gpt-test", ChannelMeta: &relaycommon.ChannelMeta{UpstreamModelName: "gpt-test"},
	}
	stream := strings.Join([]string{
		`data: {"type":"response.refusal.delta","delta":"I cannot "}`,
		"",
		`data: {"type":"response.refusal.done","refusal":"I cannot help."}`,
		"",
		`data: {"type":"response.completed","response":{"status":"completed","usage":{"input_tokens":2,"output_tokens":1,"total_tokens":3}}}`,
		"",
		"data: [DONE]",
		"",
	}, "\n")

	_, apiErr := OaiResponsesStreamHandler(ctx, info, &http.Response{Body: io.NopCloser(strings.NewReader(stream))})

	require.Nil(t, apiErr)
	require.NotNil(t, info.CanonicalExecution.Commit)
	checkpoint := info.CanonicalExecution.Commit.Checkpoint
	require.Len(t, checkpoint.Parts, 1)
	assert.Equal(t, canonical.PartRefusal, checkpoint.Parts[0].Kind)
	assert.Equal(t, "I cannot help.", checkpoint.Parts[0].Text)
	assert.Contains(t, recorder.Body.String(), "response.refusal.delta")
	assert.Contains(t, recorder.Body.String(), "response.refusal.done")
}

func TestOaiStreamHandlerWithholdsDelayedFinalAndDoneWhenCanonicalCommitFails(t *testing.T) {
	withStreamingTimeout(t)
	recorder, ctx := canonicalPublicationContext(t, "/v1/chat/completions")
	info := failingCanonicalPublicationInfo(t, types.RelayFormatOpenAI)
	info.DisablePing = true
	stream := strings.Join([]string{
		`data: {"id":"chatcmpl_1","model":"gpt-test","choices":[{"index":0,"delta":{"content":"partial"},"finish_reason":null}]}`,
		"",
		`data: {"id":"chatcmpl_1","model":"gpt-test","choices":[{"index":0,"delta":{},"finish_reason":"stop"}]}`,
		"",
		"data: [DONE]",
		"",
	}, "\n")

	_, apiErr := OaiStreamHandler(ctx, info, &http.Response{Body: io.NopCloser(strings.NewReader(stream))})

	require.NotNil(t, apiErr)
	assert.True(t, types.IsSkipRetryError(apiErr))
	assert.Contains(t, recorder.Body.String(), "partial")
	assert.NotContains(t, recorder.Body.String(), `"finish_reason":"stop"`)
	assert.NotContains(t, recorder.Body.String(), "[DONE]")
}

func TestOaiStreamHandlerCommitsRefusalDeltaAsCanonicalRefusal(t *testing.T) {
	withStreamingTimeout(t)
	recorder, ctx := canonicalPublicationContext(t, "/v1/chat/completions")
	state := canonical.New()
	state.Turns = []canonical.Turn{{Role: "user", Parts: []canonical.Part{{Kind: canonical.PartText, Role: "user", Text: "unsafe"}}}}
	require.NoError(t, state.Finalize())
	execution := canonical.NewExecution("response-1", state.Revision)
	require.NoError(t, execution.Advance(canonical.StatusRouting))
	require.NoError(t, execution.Advance(canonical.StatusUpstreamStarted))
	info := &relaycommon.RelayInfo{
		RelayFormat: types.RelayFormatOpenAI, DisablePing: true,
		CanonicalState: &state, CanonicalExecution: execution,
		OriginModelName: "gpt-test", ChannelMeta: &relaycommon.ChannelMeta{UpstreamModelName: "gpt-test"},
	}
	stream := strings.Join([]string{
		`data: {"id":"chatcmpl_1","choices":[{"index":0,"delta":{"refusal":"I cannot "},"finish_reason":null}]}`,
		"",
		`data: {"id":"chatcmpl_1","choices":[{"index":0,"delta":{"refusal":"help."},"finish_reason":null}]}`,
		"",
		`data: {"id":"chatcmpl_1","choices":[{"index":0,"delta":{},"finish_reason":"stop"}]}`,
		"",
		"data: [DONE]",
		"",
	}, "\n")

	_, apiErr := OaiStreamHandler(ctx, info, &http.Response{Body: io.NopCloser(strings.NewReader(stream))})

	require.Nil(t, apiErr)
	require.NotNil(t, info.CanonicalExecution.Commit)
	checkpoint := info.CanonicalExecution.Commit.Checkpoint
	require.Len(t, checkpoint.Parts, 1)
	assert.Equal(t, canonical.PartRefusal, checkpoint.Parts[0].Kind)
	assert.Equal(t, "I cannot help.", checkpoint.Parts[0].Text)
	assert.Contains(t, recorder.Body.String(), `"refusal":"help."`)
}

func canonicalPublicationContext(t *testing.T, path string) (*httptest.ResponseRecorder, *gin.Context) {
	t.Helper()
	gin.SetMode(gin.TestMode)
	recorder := httptest.NewRecorder()
	ctx, _ := gin.CreateTestContext(recorder)
	ctx.Request = httptest.NewRequest(http.MethodPost, path, nil)
	return recorder, ctx
}

func failingCanonicalPublicationInfo(t *testing.T, format types.RelayFormat) *relaycommon.RelayInfo {
	t.Helper()
	state := canonical.New()
	require.NoError(t, state.Finalize())
	execution := canonical.NewExecution("response-1", "mismatched-parent-revision")
	require.NoError(t, execution.Advance(canonical.StatusRouting))
	require.NoError(t, execution.Advance(canonical.StatusUpstreamStarted))
	return &relaycommon.RelayInfo{
		RelayFormat: format, CanonicalState: &state, CanonicalExecution: execution,
		OriginModelName: "gpt-test", ChannelMeta: &relaycommon.ChannelMeta{UpstreamModelName: "gpt-test"},
	}
}

func withStreamingTimeout(t *testing.T) {
	t.Helper()
	previous := constant.StreamingTimeout
	constant.StreamingTimeout = 30
	t.Cleanup(func() { constant.StreamingTimeout = previous })
}
