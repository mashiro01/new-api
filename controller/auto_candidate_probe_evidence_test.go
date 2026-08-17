package controller

import (
	"errors"
	"io"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestAutoCandidateProbeEvidence_BasicProtocolShapes(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name     string
		protocol string
		body     string
	}{
		{
			name:     "OpenAI Chat",
			protocol: model.ModelProtocolOpenAIChat,
			body:     `{"id":"chat","choices":[{"message":{"role":"assistant","content":"probe-ok"},"finish_reason":"stop"}]}`,
		},
		{
			name:     "OpenAI Responses",
			protocol: model.ModelProtocolOpenAIResponses,
			body:     `{"id":"resp","status":"completed","output":[{"type":"message","role":"assistant","content":[{"type":"output_text","text":"probe-ok"}]}]}`,
		},
		{
			name:     "Anthropic Messages",
			protocol: model.ModelProtocolAnthropicMessages,
			body:     `{"id":"msg","type":"message","role":"assistant","content":[{"type":"text","text":"probe-ok"}],"stop_reason":"end_turn"}`,
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			outcome := evaluateAutoCandidateProbeEvidence(
				autoCandidateProbeSpec{ID: "protocol-basic", Evidence: autoProbeEvidenceResponseSuccess},
				test.protocol,
				autoCandidateProbeTestResult(test.body),
			)
			assert.True(t, outcome.Passed)
			assert.Empty(t, outcome.ErrorCode)
			assert.Regexp(t, `^[0-9a-f]{64}$`, outcome.EvidenceDigest)
		})
	}
}

func TestAutoCandidateProbeEvidence_ToolCalls(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name     string
		protocol string
		body     string
	}{
		{
			name:     "OpenAI Chat",
			protocol: model.ModelProtocolOpenAIChat,
			body:     `{"choices":[{"message":{"role":"assistant","content":null,"tool_calls":[{"type":"function","function":{"name":"probe_echo","arguments":"{\"value\":\"probe-ok\"}"}}]}}]}`,
		},
		{
			name:     "OpenAI Responses",
			protocol: model.ModelProtocolOpenAIResponses,
			body:     `{"status":"completed","output":[{"type":"function_call","name":"probe_echo","arguments":"{\"value\":\"probe-ok\"}"}]}`,
		},
		{
			name:     "Anthropic Messages",
			protocol: model.ModelProtocolAnthropicMessages,
			body:     `{"type":"message","role":"assistant","content":[{"type":"tool_use","name":"probe_echo","input":{"value":"probe-ok"}}]}`,
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			outcome := evaluateAutoCandidateProbeEvidence(
				autoCandidateProbeSpec{ID: "tools", Evidence: autoProbeEvidenceToolCall},
				test.protocol,
				autoCandidateProbeTestResult(test.body),
			)
			assert.True(t, outcome.Passed)
			assert.Empty(t, outcome.ErrorCode)
		})
	}
}

func TestAutoCandidateProbeEvidence_ParallelToolCalls(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name     string
		protocol string
		body     string
	}{
		{
			name:     "OpenAI Chat",
			protocol: model.ModelProtocolOpenAIChat,
			body:     `{"choices":[{"message":{"role":"assistant","tool_calls":[{"function":{"name":"probe_echo","arguments":"{}"}},{"function":{"name":"probe_count","arguments":"{}"}}]}}]}`,
		},
		{
			name:     "OpenAI Responses",
			protocol: model.ModelProtocolOpenAIResponses,
			body:     `{"status":"completed","output":[{"type":"function_call","name":"probe_echo","arguments":{}},{"type":"function_call","name":"probe_count","arguments":{}}]}`,
		},
		{
			name:     "Anthropic Messages",
			protocol: model.ModelProtocolAnthropicMessages,
			body:     `{"type":"message","content":[{"type":"tool_use","name":"probe_echo","input":{}},{"type":"tool_use","name":"probe_count","input":{}}]}`,
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			outcome := evaluateAutoCandidateProbeEvidence(
				autoCandidateProbeSpec{ID: "parallel-tools", Evidence: autoProbeEvidenceParallelToolCalls},
				test.protocol,
				autoCandidateProbeTestResult(test.body),
			)
			assert.True(t, outcome.Passed)
		})
	}

	missing := evaluateAutoCandidateProbeEvidence(
		autoCandidateProbeSpec{ID: "parallel-tools", Evidence: autoProbeEvidenceParallelToolCalls},
		model.ModelProtocolOpenAIChat,
		autoCandidateProbeTestResult(`{"choices":[{"message":{"tool_calls":[{"function":{"name":"probe_echo","arguments":"{}"}}]}}]}`),
	)
	assert.False(t, missing.Passed)
	assert.Equal(t, autoProbeErrorParallelToolsMissing, missing.ErrorCode)
}

func TestAutoCandidateProbeEvidence_StructuredOutput(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name     string
		protocol string
		body     string
	}{
		{
			name:     "OpenAI Chat",
			protocol: model.ModelProtocolOpenAIChat,
			body:     `{"choices":[{"message":{"role":"assistant","content":"{\"status\":\"probe-ok\"}"}}]}`,
		},
		{
			name:     "OpenAI Responses",
			protocol: model.ModelProtocolOpenAIResponses,
			body:     `{"status":"completed","output":[{"type":"message","content":[{"type":"output_text","text":"{\"status\":\"probe-ok\"}"}]}]}`,
		},
		{
			name:     "Anthropic Messages",
			protocol: model.ModelProtocolAnthropicMessages,
			body:     `{"type":"message","content":[{"type":"text","text":"{\"status\":\"probe-ok\"}"}]}`,
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			outcome := evaluateAutoCandidateProbeEvidence(
				autoCandidateProbeSpec{ID: "structured-output", Evidence: autoProbeEvidenceStructuredJSON},
				test.protocol,
				autoCandidateProbeTestResult(test.body),
			)
			assert.True(t, outcome.Passed)
		})
	}

	invalidBodies := []string{
		`{"choices":[{"message":{"content":"{not-json"}}]}`,
		`{"choices":[{"message":{"content":"{\"status\":\"probe-ok\",\"extra\":true}"}}]}`,
		`{"choices":[{"message":{"content":"probe-ok"}}]}`,
	}
	for index, body := range invalidBodies {
		outcome := evaluateAutoCandidateProbeEvidence(
			autoCandidateProbeSpec{ID: "structured-output", Evidence: autoProbeEvidenceStructuredJSON},
			model.ModelProtocolOpenAIChat,
			autoCandidateProbeTestResult(body),
		)
		assert.False(t, outcome.Passed, "case %d", index)
		assert.Equal(t, autoProbeErrorStructuredJSONInvalid, outcome.ErrorCode, "case %d", index)
	}
}

func TestAutoCandidateProbeEvidence_ReasoningEnabledAndDisabled(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name          string
		protocol      string
		reasoningBody string
		plainBody     string
	}{
		{
			name:          "OpenAI Chat",
			protocol:      model.ModelProtocolOpenAIChat,
			reasoningBody: `{"choices":[{"message":{"content":"probe-ok","reasoning_content":"considered the probe"}}]}`,
			plainBody:     `{"choices":[{"message":{"content":"probe-ok"}}]}`,
		},
		{
			name:          "OpenAI Responses",
			protocol:      model.ModelProtocolOpenAIResponses,
			reasoningBody: `{"status":"completed","output":[{"type":"reasoning","summary":[{"type":"summary_text","text":"considered the probe"}]},{"type":"message","content":[{"type":"output_text","text":"probe-ok"}]}]}`,
			plainBody:     `{"status":"completed","output":[{"type":"message","content":[{"type":"output_text","text":"probe-ok"}]}]}`,
		},
		{
			name:          "Anthropic Messages",
			protocol:      model.ModelProtocolAnthropicMessages,
			reasoningBody: `{"type":"message","content":[{"type":"thinking","thinking":"considered the probe"},{"type":"text","text":"probe-ok"}]}`,
			plainBody:     `{"type":"message","content":[{"type":"text","text":"probe-ok"}]}`,
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			enabled := evaluateAutoCandidateProbeEvidence(
				autoCandidateProbeSpec{ID: "thinking-enabled", Evidence: autoProbeEvidenceReasoningOutput},
				test.protocol,
				autoCandidateProbeTestResult(test.reasoningBody),
			)
			assert.True(t, enabled.Passed)

			disabled := evaluateAutoCandidateProbeEvidence(
				autoCandidateProbeSpec{ID: "thinking-disabled", Evidence: autoProbeEvidenceReasoningDisabled},
				test.protocol,
				autoCandidateProbeTestResult(test.plainBody),
			)
			assert.True(t, disabled.Passed)

			unexpected := evaluateAutoCandidateProbeEvidence(
				autoCandidateProbeSpec{ID: "thinking-disabled", Evidence: autoProbeEvidenceReasoningDisabled},
				test.protocol,
				autoCandidateProbeTestResult(test.reasoningBody),
			)
			assert.False(t, unexpected.Passed)
			assert.Equal(t, autoProbeErrorReasoningPresent, unexpected.ErrorCode)
		})
	}
}

func TestAutoCandidateProbeEvidence_StreamTerminals(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name     string
		protocol string
		body     string
		marker   string
	}{
		{
			name:     "OpenAI Chat DONE",
			protocol: model.ModelProtocolOpenAIChat,
			body:     "data: {\"choices\":[{\"delta\":{\"content\":\"probe-ok\"}}]}\n\ndata: [DONE]\n\n",
			marker:   "done",
		},
		{
			name:     "OpenAI Responses completed",
			protocol: model.ModelProtocolOpenAIResponses,
			body:     "event: response.completed\ndata: {\"type\":\"response.completed\",\"response\":{\"status\":\"completed\"}}\n\n",
			marker:   "response.completed",
		},
		{
			name:     "Anthropic message stop",
			protocol: model.ModelProtocolAnthropicMessages,
			body:     "event: message_start\ndata: {\"type\":\"message_start\"}\n\nevent: message_stop\ndata: {\"type\":\"message_stop\"}\n\n",
			marker:   "message_stop",
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			outcome := evaluateAutoCandidateProbeEvidence(
				autoCandidateProbeSpec{ID: "stream", Evidence: autoProbeEvidenceStreamComplete, IsStream: true},
				test.protocol,
				autoCandidateProbeTestResult(test.body),
			)
			assert.True(t, outcome.Passed)
			assert.Empty(t, outcome.ErrorCode)
		})
	}

	invalidBodies := []string{
		"data: {\"choices\":[{\"delta\":{\"content\":\"partial\"}}]}\n\n",
		"data: not-json\n\ndata: [DONE]\n\n",
		"data: {\"error\":{\"message\":\"provider rejected probe\"}}\n\ndata: [DONE]\n\n",
		"data: [DONE]\n\n",
	}
	for index, body := range invalidBodies {
		outcome := evaluateAutoCandidateProbeEvidence(
			autoCandidateProbeSpec{ID: "stream", Evidence: autoProbeEvidenceStreamComplete, IsStream: true},
			model.ModelProtocolOpenAIChat,
			autoCandidateProbeTestResult(body),
		)
		assert.False(t, outcome.Passed, "case %d", index)
		assert.Equal(t, autoProbeErrorStreamIncomplete, outcome.ErrorCode, "case %d", index)
	}
}

func TestAutoCandidateProbeEvidenceRetainsTerminalAfterLongReasoningStream(t *testing.T) {
	event := "data: {\"choices\":[{\"delta\":{\"reasoning\":\"probe reasoning token\"}}]}\n\n"
	body := strings.Repeat(event, 256) + "data: [DONE]\n\n"
	response, err := readTestResponseBody(io.NopCloser(strings.NewReader(body)), true)
	require.NoError(t, err)

	marker, complete := autoCandidateProbeStreamTerminal(model.ModelProtocolOpenAIChat, response)
	assert.True(t, complete)
	assert.Equal(t, "done", marker)
}

func TestAutoCandidateProbeEvidence_CacheUsage(t *testing.T) {
	t.Parallel()
	body := `{"choices":[{"message":{"content":"probe-ok"}}]}`
	tests := []struct {
		name     string
		evidence autoCandidateProbeEvidence
		usage    *dto.Usage
	}{
		{
			name:     "OpenAI cache write",
			evidence: autoProbeEvidenceCacheWriteUsage,
			usage: &dto.Usage{PromptTokens: 10, TotalTokens: 11,
				PromptTokensDetails: dto.InputTokenDetails{CacheWriteTokens: 8}},
		},
		{
			name:     "Responses cache read",
			evidence: autoProbeEvidenceCacheReadUsage,
			usage: &dto.Usage{InputTokens: 10, TotalTokens: 11,
				InputTokensDetails: &dto.InputTokenDetails{CachedTokens: 7}},
		},
		{
			name:     "Anthropic authoritative cache write",
			evidence: autoProbeEvidenceCacheWriteUsage,
			usage: &dto.Usage{PromptTokens: 10, TotalTokens: 11, BillingUsage: &dto.BillingUsage{
				ClaudeUsage: &dto.ClaudeUsage{InputTokens: 10, CacheCreationInputTokens: 6},
			}},
		},
		{
			name:     "Anthropic authoritative cache read",
			evidence: autoProbeEvidenceCacheReadUsage,
			usage: &dto.Usage{PromptTokens: 10, TotalTokens: 11, BillingUsage: &dto.BillingUsage{
				ClaudeUsage: &dto.ClaudeUsage{InputTokens: 10, CacheReadInputTokens: 5},
			}},
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			result := testResult{usage: test.usage, responseBody: []byte(body)}
			outcome := evaluateAutoCandidateProbeEvidence(
				autoCandidateProbeSpec{ID: test.name, Evidence: test.evidence},
				model.ModelProtocolOpenAIChat,
				result,
			)
			assert.True(t, outcome.Passed)
		})
	}

	missing := evaluateAutoCandidateProbeEvidence(
		autoCandidateProbeSpec{ID: "cache-read", Evidence: autoProbeEvidenceCacheReadUsage},
		model.ModelProtocolOpenAIChat,
		autoCandidateProbeTestResult(body),
	)
	assert.False(t, missing.Passed)
	assert.Equal(t, autoProbeErrorCacheReadMissing, missing.ErrorCode)
}

func TestAutoCandidateProbeEvidence_FailsClosed(t *testing.T) {
	t.Parallel()
	validBody := `{"choices":[{"message":{"content":"probe-ok"}}]}`
	validUsage := &dto.Usage{PromptTokens: 2, CompletionTokens: 1, TotalTokens: 3}
	tests := []struct {
		name      string
		protocol  string
		evidence  autoCandidateProbeEvidence
		result    testResult
		errorCode string
	}{
		{
			name: "local execution error", protocol: model.ModelProtocolOpenAIChat, evidence: autoProbeEvidenceResponseSuccess,
			result:    testResult{localErr: errors.New("secret provider failure"), usage: validUsage, responseBody: []byte(validBody)},
			errorCode: autoProbeErrorExecutionFailed,
		},
		{
			name: "normalized API error", protocol: model.ModelProtocolOpenAIChat, evidence: autoProbeEvidenceResponseSuccess,
			result:    testResult{newAPIError: types.NewError(errors.New("failure"), types.ErrorCodeBadResponse), usage: validUsage, responseBody: []byte(validBody)},
			errorCode: autoProbeErrorExecutionFailed,
		},
		{
			name: "empty response", protocol: model.ModelProtocolOpenAIChat, evidence: autoProbeEvidenceResponseSuccess,
			result: testResult{usage: validUsage}, errorCode: autoProbeErrorResponseMissing,
		},
		{
			name: "missing usage", protocol: model.ModelProtocolOpenAIChat, evidence: autoProbeEvidenceResponseSuccess,
			result: testResult{responseBody: []byte(validBody)}, errorCode: autoProbeErrorUsageMissing,
		},
		{
			name: "negative usage", protocol: model.ModelProtocolOpenAIChat, evidence: autoProbeEvidenceResponseSuccess,
			result:    testResult{usage: &dto.Usage{PromptTokens: -1}, responseBody: []byte(validBody)},
			errorCode: autoProbeErrorUsageInvalid,
		},
		{
			name: "zero usage", protocol: model.ModelProtocolOpenAIChat, evidence: autoProbeEvidenceResponseSuccess,
			result: testResult{usage: &dto.Usage{}, responseBody: []byte(validBody)}, errorCode: autoProbeErrorUsageInvalid,
		},
		{
			name: "malformed normalized response", protocol: model.ModelProtocolOpenAIChat, evidence: autoProbeEvidenceResponseSuccess,
			result: testResult{usage: validUsage, responseBody: []byte(`{"choices":`)}, errorCode: autoProbeErrorResponseMalformed,
		},
		{
			name: "unsupported protocol", protocol: "unknown", evidence: autoProbeEvidenceResponseSuccess,
			result: testResult{usage: validUsage, responseBody: []byte(validBody)}, errorCode: autoProbeErrorEvidenceUnsupported,
		},
		{
			name: "unsupported evidence", protocol: model.ModelProtocolOpenAIChat, evidence: autoCandidateProbeEvidence("unknown"),
			result: testResult{usage: validUsage, responseBody: []byte(validBody)}, errorCode: autoProbeErrorEvidenceUnsupported,
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			outcome := evaluateAutoCandidateProbeEvidence(
				autoCandidateProbeSpec{ID: test.name, Evidence: test.evidence},
				test.protocol,
				test.result,
			)
			assert.False(t, outcome.Passed)
			assert.Equal(t, test.errorCode, outcome.ErrorCode)
			assert.Regexp(t, `^[0-9a-f]{64}$`, outcome.EvidenceDigest)
		})
	}
}

func TestAutoCandidateProbeEvidence_DigestIsBoundedAndDeterministic(t *testing.T) {
	t.Parallel()
	spec := autoCandidateProbeSpec{ID: "protocol-basic", Evidence: autoProbeEvidenceResponseSuccess}
	first := evaluateAutoCandidateProbeEvidence(spec, model.ModelProtocolOpenAIChat,
		autoCandidateProbeTestResult(`{"id":"provider-secret-id","choices":[{"message":{"content":"first raw answer"}}]}`))
	second := evaluateAutoCandidateProbeEvidence(spec, model.ModelProtocolOpenAIChat,
		autoCandidateProbeTestResult(`{"id":"different-provider-id","choices":[{"message":{"content":"different raw answer"}}]}`))
	repeated := evaluateAutoCandidateProbeEvidence(spec, model.ModelProtocolOpenAIChat,
		autoCandidateProbeTestResult(`{"id":"provider-secret-id","choices":[{"message":{"content":"first raw answer"}}]}`))

	require.True(t, first.Passed)
	assert.Equal(t, first.EvidenceDigest, second.EvidenceDigest)
	assert.Equal(t, first.EvidenceDigest, repeated.EvidenceDigest)
	assert.NotContains(t, first.EvidenceDigest, "provider")
}

func TestAutoCandidateContextCapacityObservation_ProviderUsageProvenance(t *testing.T) {
	t.Parallel()
	locallyCountedContext, _ := gin.CreateTestContext(nil)
	common.SetContextKey(locallyCountedContext, constant.ContextKeyLocalCountTokens, true)
	tests := []struct {
		name     string
		protocol string
		result   testResult
		want     service.AutoCandidateContextCapacityObservation
		wantErr  string
	}{
		{
			name:     "native OpenAI chat usage",
			protocol: model.ModelProtocolOpenAIChat,
			result: testResult{
				usage:        &dto.Usage{PromptTokens: 4_096, CompletionTokens: 7, TotalTokens: 4_103},
				responseBody: []byte(strings.Repeat("ignored response bytes", 1_000)),
			},
			want: service.AutoCandidateContextCapacityObservation{
				UsageSource:       dto.BillingUsageSourceOAIChat,
				ProbeTargetTokens: 4_096, RequestedOutputTokens: 16,
				InputTokens: 4_096, OutputTokens: 7, TotalTokens: 4_103,
			},
		},
		{
			name:     "estimated provider usage",
			protocol: model.ModelProtocolOpenAIResponses,
			result: testResult{usage: &dto.Usage{
				InputTokens: 4_096,
				BillingUsage: &dto.BillingUsage{
					Source: dto.BillingUsageSourceOAIResponses, Estimated: true,
					OpenAIUsage: &dto.Usage{InputTokens: 4_096, OutputTokens: 1, TotalTokens: 4_097},
				},
			}},
			wantErr: "requires native provider usage",
		},
		{
			name:     "locally counted usage",
			protocol: model.ModelProtocolOpenAIChat,
			result: testResult{
				context: locallyCountedContext,
				usage:   &dto.Usage{PromptTokens: 4_096, CompletionTokens: 1, TotalTokens: 4_097},
			},
			wantErr: "rejects locally estimated usage",
		},
		{
			name:     "Anthropic base and cache input",
			protocol: model.ModelProtocolAnthropicMessages,
			result: testResult{usage: &dto.Usage{
				PromptTokens: 4_096,
				BillingUsage: &dto.BillingUsage{
					Source: dto.BillingUsageSourceClaudeMessages,
					ClaudeUsage: &dto.ClaudeUsage{
						InputTokens: 2_048, CacheReadInputTokens: 1_024,
						CacheCreationInputTokens: 1_024, OutputTokens: 9,
					},
				},
			}},
			want: service.AutoCandidateContextCapacityObservation{
				UsageSource:       dto.BillingUsageSourceClaudeMessages,
				ProbeTargetTokens: 4_096, RequestedOutputTokens: 16,
				InputTokens: 4_096, OutputTokens: 9, TotalTokens: 4_105,
			},
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			observation, err := autoCandidateContextCapacityObservation(test.result, test.protocol, 4_096, 16)
			if test.wantErr != "" {
				require.ErrorContains(t, err, test.wantErr)
				assert.Zero(t, observation)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, test.want, observation)
		})
	}
}

func autoCandidateProbeTestResult(body string) testResult {
	return testResult{
		usage:        &dto.Usage{PromptTokens: 2, CompletionTokens: 1, TotalTokens: 3},
		responseBody: []byte(body),
	}
}
