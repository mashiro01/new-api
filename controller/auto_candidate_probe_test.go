package controller

import (
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/service/routeplan"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestBuildAutoCandidateProbePlanIsBoundedAndDeterministic(t *testing.T) {
	capabilities := model.ModelCapabilities{
		ContextWindowTokens: 200_000,
		MaxOutputTokens:     32_000,
		Protocols:           []string{model.ModelProtocolAnthropicMessages},
		ThinkingModes:       []string{"disabled", "enabled"},
		EffortLevels:        []string{"max", "low", "xhigh", "medium", "high"},
		Tools:               true,
		ParallelTools:       true,
		StructuredOutput:    true,
		Reasoning:           true,
		Streaming:           true,
		CacheRead:           true,
		CacheWrite5m:        true,
		CacheWrite1h:        true,
	}

	plan, err := buildAutoCandidateProbePlan(
		"claude-probe", model.ModelProtocolAnthropicMessages, "", capabilities,
		routeplan.Requirements{ThinkingMode: routeplan.ThinkingEnabled, ResolvedEffort: routeplan.EffortHigh},
	)
	require.NoError(t, err)
	require.Len(t, plan.Cases, maxAutoCandidateProbeCases)
	assert.Equal(t, []string{
		"protocol-basic",
		"stream",
		"tools",
		"parallel-tools",
		"structured-output",
		"thinking-enabled-effort-high",
		"cache-write-5m-prime",
		"cache-write-5m-read",
		"cache-write-1h-prime",
		"cache-write-1h-read",
	}, probeCaseIDs(plan.Cases))
	assert.Empty(t, plan.Deferred)
	assert.True(t, plan.CanCertifyEligible())

	for _, spec := range plan.Cases {
		probe := spec.channelTestProbe()
		assert.Equal(t, string(constant.EndpointTypeAnthropic), probe.EndpointType)
		assert.Equal(t, "/v1/messages", probe.RequestPath)
		assert.Same(t, spec.Request, probe.Request)
		assert.Equal(t, spec.IsStream, probe.IsStream)
	}
	assert.Equal(t, autoProbeEvidenceCacheWriteUsage, plan.Cases[6].Evidence)
	assert.Equal(t, autoProbeEvidenceCacheReadUsage, plan.Cases[7].Evidence)
	assert.Equal(t, "cache-write-5m", plan.Cases[6].SequenceID)
	assert.Equal(t, 0, plan.Cases[6].SequenceIndex)
	assert.Equal(t, 1, plan.Cases[7].SequenceIndex)

	prime, err := common.Marshal(plan.Cases[6].Request)
	require.NoError(t, err)
	read, err := common.Marshal(plan.Cases[7].Request)
	require.NoError(t, err)
	assert.JSONEq(t, string(prime), string(read))
}

func TestBuildAutoCandidateProbePlanProjectsThinkingControlsByProtocol(t *testing.T) {
	tests := []struct {
		name     string
		protocol string
		assert   func(*testing.T, map[string]autoCandidateProbeSpec)
	}{
		{
			name:     "openai chat",
			protocol: model.ModelProtocolOpenAIChat,
			assert: func(t *testing.T, cases map[string]autoCandidateProbeSpec) {
				enabled := cases["thinking-enabled-effort-high"].Request.(*dto.GeneralOpenAIRequest)
				assert.JSONEq(t, `{"type":"enabled"}`, string(enabled.THINKING))
				assert.Equal(t, "high", enabled.ReasoningEffort)
				disabled := cases["thinking-disabled"].Request.(*dto.GeneralOpenAIRequest)
				assert.JSONEq(t, `{"type":"disabled"}`, string(disabled.THINKING))
			},
		},
		{
			name:     "openai responses",
			protocol: model.ModelProtocolOpenAIResponses,
			assert: func(t *testing.T, cases map[string]autoCandidateProbeSpec) {
				enabled := cases["thinking-enabled-effort-high"].Request.(*dto.OpenAIResponsesRequest)
				assert.JSONEq(t, `true`, string(enabled.EnableThinking))
				require.NotNil(t, enabled.Reasoning)
				assert.Equal(t, "high", enabled.Reasoning.Effort)
				disabled := cases["thinking-disabled"].Request.(*dto.OpenAIResponsesRequest)
				assert.JSONEq(t, `false`, string(disabled.EnableThinking))
			},
		},
		{
			name:     "anthropic messages",
			protocol: model.ModelProtocolAnthropicMessages,
			assert: func(t *testing.T, cases map[string]autoCandidateProbeSpec) {
				enabled := cases["thinking-enabled-effort-high"].Request.(*dto.ClaudeRequest)
				require.NotNil(t, enabled.Thinking)
				assert.Equal(t, "adaptive", enabled.Thinking.Type)
				assert.JSONEq(t, `{"effort":"high"}`, string(enabled.OutputConfig))
				disabled := cases["thinking-disabled"].Request.(*dto.ClaudeRequest)
				require.NotNil(t, disabled.Thinking)
				assert.Equal(t, "disabled", disabled.Thinking.Type)
			},
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			capabilities := model.ModelCapabilities{
				ContextWindowTokens: 100_000,
				MaxOutputTokens:     10_000,
				Protocols:           []string{test.protocol},
				Reasoning:           true,
				ThinkingModes:       []string{"enabled", "disabled"},
				EffortLevels:        []string{"high"},
			}
			enabledPlan, err := buildAutoCandidateProbePlan(
				"reasoning-probe", test.protocol, "", capabilities,
				routeplan.Requirements{ThinkingMode: routeplan.ThinkingEnabled, ResolvedEffort: routeplan.EffortHigh},
			)
			require.NoError(t, err)
			disabledPlan, err := buildAutoCandidateProbePlan(
				"reasoning-probe", test.protocol, "", capabilities,
				routeplan.Requirements{ThinkingMode: routeplan.ThinkingDisabled},
			)
			require.NoError(t, err)
			cases := make(map[string]autoCandidateProbeSpec, len(enabledPlan.Cases)+len(disabledPlan.Cases))
			for _, spec := range append(enabledPlan.Cases, disabledPlan.Cases...) {
				cases[spec.ID] = spec
			}
			test.assert(t, cases)
		})
	}
}

func TestBuildAutoCandidateProbePlanAppliesExactProfileToEveryProbe(t *testing.T) {
	capabilities := model.ModelCapabilities{
		ContextWindowTokens: 100_000,
		MaxOutputTokens:     10_000,
		Protocols:           []string{model.ModelProtocolOpenAIChat},
		Reasoning:           true,
		ThinkingModes:       []string{"enabled", "disabled"},
		EffortLevels:        []string{"high"},
		Tools:               true,
		ParallelTools:       true,
		StructuredOutput:    true,
		Streaming:           true,
	}

	for _, requirements := range []routeplan.Requirements{
		{ThinkingMode: routeplan.ThinkingEnabled, ResolvedEffort: routeplan.EffortHigh},
		{ThinkingMode: routeplan.ThinkingDisabled},
	} {
		plan, err := buildAutoCandidateProbePlan("reasoning-probe", model.ModelProtocolOpenAIChat, "", capabilities, requirements)
		require.NoError(t, err)
		for _, spec := range plan.Cases {
			request := spec.Request.(*dto.GeneralOpenAIRequest)
			require.NotNil(t, request.MaxTokens)
			assert.Equal(t, uint(256), *request.MaxTokens)
			if requirements.ThinkingMode == routeplan.ThinkingEnabled {
				assert.JSONEq(t, `{"type":"enabled"}`, string(request.THINKING), spec.ID)
				assert.Equal(t, routeplan.EffortHigh, request.ReasoningEffort, spec.ID)
			} else {
				assert.JSONEq(t, `{"type":"disabled"}`, string(request.THINKING), spec.ID)
				assert.Equal(t, "none", request.ReasoningEffort, spec.ID)
			}
		}
	}
}

func TestBuildAutoCandidateProbePlanBuildsProtocolSpecificFeatureRequests(t *testing.T) {
	tests := []struct {
		name     string
		protocol string
		assert   func(*testing.T, map[string]autoCandidateProbeSpec)
	}{
		{
			name:     "openai chat",
			protocol: model.ModelProtocolOpenAIChat,
			assert: func(t *testing.T, cases map[string]autoCandidateProbeSpec) {
				stream := cases["stream"].Request.(*dto.GeneralOpenAIRequest)
				require.NotNil(t, stream.StreamOptions)
				assert.True(t, stream.StreamOptions.IncludeUsage)
				tools := cases["tools"].Request.(*dto.GeneralOpenAIRequest)
				assert.Len(t, tools.Tools, 1)
				assert.Equal(t, "auto", tools.ToolChoice)
				require.NotNil(t, tools.ParallelTooCalls)
				assert.False(t, *tools.ParallelTooCalls)
				parallel := cases["parallel-tools"].Request.(*dto.GeneralOpenAIRequest)
				assert.Len(t, parallel.Tools, 2)
				require.NotNil(t, parallel.ParallelTooCalls)
				assert.True(t, *parallel.ParallelTooCalls)
				structured := cases["structured-output"].Request.(*dto.GeneralOpenAIRequest)
				require.NotNil(t, structured.ResponseFormat)
				assert.Equal(t, "json_schema", structured.ResponseFormat.Type)
			},
		},
		{
			name:     "openai responses",
			protocol: model.ModelProtocolOpenAIResponses,
			assert: func(t *testing.T, cases map[string]autoCandidateProbeSpec) {
				tools := cases["tools"].Request.(*dto.OpenAIResponsesRequest)
				assert.JSONEq(t, `"auto"`, string(tools.ToolChoice))
				assert.Contains(t, string(tools.Tools), "probe_echo")
				parallel := cases["parallel-tools"].Request.(*dto.OpenAIResponsesRequest)
				assert.JSONEq(t, `true`, string(parallel.ParallelToolCalls))
				assert.Contains(t, string(parallel.Tools), "probe_count")
				structured := cases["structured-output"].Request.(*dto.OpenAIResponsesRequest)
				assert.Contains(t, string(structured.Text), `"json_schema"`)
			},
		},
		{
			name:     "anthropic messages",
			protocol: model.ModelProtocolAnthropicMessages,
			assert: func(t *testing.T, cases map[string]autoCandidateProbeSpec) {
				tools := cases["tools"].Request.(*dto.ClaudeRequest)
				assert.Len(t, tools.GetTools(), 1)
				toolChoice := tools.ToolChoice.(*dto.ClaudeToolChoice)
				assert.Equal(t, "auto", toolChoice.Type)
				assert.True(t, toolChoice.DisableParallelToolUse)
				parallel := cases["parallel-tools"].Request.(*dto.ClaudeRequest)
				assert.Len(t, parallel.GetTools(), 2)
				parallelChoice := parallel.ToolChoice.(*dto.ClaudeToolChoice)
				assert.False(t, parallelChoice.DisableParallelToolUse)
				structured := cases["structured-output"].Request.(*dto.ClaudeRequest)
				assert.Contains(t, string(structured.OutputConfig), `"json_schema"`)
			},
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			plan, err := buildAutoCandidateProbePlan("feature-probe", test.protocol, "", model.ModelCapabilities{
				ContextWindowTokens: 100_000,
				MaxOutputTokens:     10_000,
				Protocols:           []string{test.protocol},
				Tools:               true,
				ParallelTools:       true,
				StructuredOutput:    true,
				Streaming:           true,
				Reasoning:           true,
				ThinkingModes:       []string{routeplan.ThinkingDisabled},
			}, routeplan.Requirements{ThinkingMode: routeplan.ThinkingDisabled})
			require.NoError(t, err)
			cases := make(map[string]autoCandidateProbeSpec, len(plan.Cases))
			for _, spec := range plan.Cases {
				cases[spec.ID] = spec
			}
			test.assert(t, cases)
		})
	}
}

func TestBuildAutoCandidateProbePlanUsesRequiredToolChoiceOnlyForRequiredProfile(t *testing.T) {
	tests := []struct {
		name       string
		protocol   string
		assertMode func(*testing.T, dto.Request)
	}{
		{name: "openai chat", protocol: model.ModelProtocolOpenAIChat, assertMode: func(t *testing.T, request dto.Request) {
			assert.Equal(t, "required", request.(*dto.GeneralOpenAIRequest).ToolChoice)
		}},
		{name: "openai responses", protocol: model.ModelProtocolOpenAIResponses, assertMode: func(t *testing.T, request dto.Request) {
			assert.JSONEq(t, `"required"`, string(request.(*dto.OpenAIResponsesRequest).ToolChoice))
		}},
		{name: "anthropic messages", protocol: model.ModelProtocolAnthropicMessages, assertMode: func(t *testing.T, request dto.Request) {
			assert.Equal(t, "any", request.(*dto.ClaudeRequest).ToolChoice.(*dto.ClaudeToolChoice).Type)
		}},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			plan, err := buildAutoCandidateProbePlan("required-probe", test.protocol, "", model.ModelCapabilities{
				ContextWindowTokens: 100_000, MaxOutputTokens: 10_000,
				Protocols: []string{test.protocol}, Tools: true, RequiredToolChoice: true,
				Reasoning: true, ThinkingModes: []string{routeplan.ThinkingDisabled},
			}, routeplan.Requirements{ThinkingMode: routeplan.ThinkingDisabled, RequiredToolChoice: true})
			require.NoError(t, err)
			for _, spec := range plan.Cases {
				if spec.ID == "tools" {
					test.assertMode(t, spec.Request)
					return
				}
			}
			t.Fatal("tools probe not found")
		})
	}
}

func TestBuildAutoCandidateProbePlanCacheEvidenceIsFailClosed(t *testing.T) {
	t.Run("responses cache read uses identical pair", func(t *testing.T) {
		plan, err := buildAutoCandidateProbePlan("responses-cache", model.ModelProtocolOpenAIResponses, "", model.ModelCapabilities{
			ContextWindowTokens: 100_000,
			MaxOutputTokens:     10_000,
			Protocols:           []string{model.ModelProtocolOpenAIResponses},
			CacheRead:           true,
			Reasoning:           true,
			ThinkingModes:       []string{routeplan.ThinkingDisabled},
		}, routeplan.Requirements{ThinkingMode: routeplan.ThinkingDisabled})
		require.NoError(t, err)
		cases := make(map[string]autoCandidateProbeSpec, len(plan.Cases))
		for _, spec := range plan.Cases {
			cases[spec.ID] = spec
		}
		prime := cases["cache-read-prime"]
		read := cases["cache-read-read"]
		assert.Equal(t, autoProbeEvidenceResponseSuccess, prime.Evidence)
		assert.Equal(t, autoProbeEvidenceCacheReadUsage, read.Evidence)
		primeJSON, marshalErr := common.Marshal(prime.Request)
		require.NoError(t, marshalErr)
		readJSON, marshalErr := common.Marshal(read.Request)
		require.NoError(t, marshalErr)
		assert.JSONEq(t, string(primeJSON), string(readJSON))
		request := read.Request.(*dto.OpenAIResponsesRequest)
		assert.NotEmpty(t, request.PromptCacheKey)
		assert.Greater(t, len(request.Input), 10_000)
	})

	t.Run("undeclared write prevents anthropic read probe", func(t *testing.T) {
		plan, err := buildAutoCandidateProbePlan("claude-cache", model.ModelProtocolAnthropicMessages, "", model.ModelCapabilities{
			ContextWindowTokens: 100_000,
			MaxOutputTokens:     10_000,
			Protocols:           []string{model.ModelProtocolAnthropicMessages},
			CacheRead:           true,
			Reasoning:           true,
			ThinkingModes:       []string{routeplan.ThinkingDisabled},
		}, routeplan.Requirements{ThinkingMode: routeplan.ThinkingDisabled})
		require.NoError(t, err)
		assert.Equal(t, []string{"protocol-basic", "thinking-disabled"}, probeCaseIDs(plan.Cases))
		assert.Contains(t, deferredProbeRequirements(plan.Deferred), "cache-read")
		assert.False(t, plan.CanCertifyEligible())
	})

	t.Run("unsupported write ttl is deferred", func(t *testing.T) {
		plan, err := buildAutoCandidateProbePlan("responses-cache", model.ModelProtocolOpenAIResponses, "", model.ModelCapabilities{
			ContextWindowTokens: 100_000,
			MaxOutputTokens:     10_000,
			Protocols:           []string{model.ModelProtocolOpenAIResponses},
			CacheRead:           true,
			CacheWrite1h:        true,
			Reasoning:           true,
			ThinkingModes:       []string{routeplan.ThinkingDisabled},
		}, routeplan.Requirements{ThinkingMode: routeplan.ThinkingDisabled})
		require.NoError(t, err)
		assert.Contains(t, deferredProbeRequirements(plan.Deferred), "cache-write-1h")
		assert.Contains(t, probeCaseIDs(plan.Cases), "cache-read-prime")
		assert.NotContains(t, probeCaseIDs(plan.Cases), "cache-write-1h-prime")
	})

	t.Run("openrouter chat carries explicit ttl", func(t *testing.T) {
		plan, err := buildAutoCandidateProbePlan("openrouter-cache", model.ModelProtocolOpenAIChat, dto.AutoTargetOpenRouter, model.ModelCapabilities{
			ContextWindowTokens: 100_000,
			MaxOutputTokens:     10_000,
			Protocols:           []string{model.ModelProtocolOpenAIChat},
			CacheRead:           true,
			CacheWrite1h:        true,
			Reasoning:           true,
			ThinkingModes:       []string{routeplan.ThinkingDisabled},
		}, routeplan.Requirements{ThinkingMode: routeplan.ThinkingDisabled})
		require.NoError(t, err)
		cases := make(map[string]autoCandidateProbeSpec, len(plan.Cases))
		for _, spec := range plan.Cases {
			cases[spec.ID] = spec
		}
		requestJSON, marshalErr := common.Marshal(cases["cache-write-1h-prime"].Request)
		require.NoError(t, marshalErr)
		assert.Contains(t, string(requestJSON), `"cache_control":{"ttl":"1h","type":"ephemeral"}`)
	})
}

func TestBuildAutoCandidateProbePlanRejectsInconsistentMetadata(t *testing.T) {
	tests := []struct {
		name         string
		modelName    string
		protocol     string
		capabilities model.ModelCapabilities
		requirements routeplan.Requirements
		wantError    string
	}{
		{
			name:     "empty model",
			protocol: model.ModelProtocolOpenAIChat,
			capabilities: model.ModelCapabilities{
				ContextWindowTokens: 100, MaxOutputTokens: 10, Protocols: []string{model.ModelProtocolOpenAIChat},
			},
			requirements: routeplan.Requirements{ThinkingMode: routeplan.ThinkingDisabled},
			wantError:    "model is required",
		},
		{
			name:      "protocol not declared",
			modelName: "probe",
			protocol:  model.ModelProtocolOpenAIResponses,
			capabilities: model.ModelCapabilities{
				ContextWindowTokens: 100, MaxOutputTokens: 10, Protocols: []string{model.ModelProtocolOpenAIChat},
			},
			requirements: routeplan.Requirements{ThinkingMode: routeplan.ThinkingDisabled},
			wantError:    "is not declared",
		},
		{
			name:      "effort without enabled thinking",
			modelName: "probe",
			protocol:  model.ModelProtocolOpenAIChat,
			capabilities: model.ModelCapabilities{
				ContextWindowTokens: 100, MaxOutputTokens: 10, Protocols: []string{model.ModelProtocolOpenAIChat},
				Reasoning: true, ThinkingModes: []string{"disabled"}, EffortLevels: []string{"high"},
			},
			requirements: routeplan.Requirements{ThinkingMode: routeplan.ThinkingEnabled, ResolvedEffort: routeplan.EffortHigh},
			wantError:    "enabled thinking is not declared",
		},
		{
			name:      "disabled thinking carries effort",
			modelName: "probe",
			protocol:  model.ModelProtocolOpenAIChat,
			capabilities: model.ModelCapabilities{
				ContextWindowTokens: 100, MaxOutputTokens: 10, Protocols: []string{model.ModelProtocolOpenAIChat},
				Reasoning: true, ThinkingModes: []string{"disabled"},
			},
			requirements: routeplan.Requirements{ThinkingMode: routeplan.ThinkingDisabled, ResolvedEffort: routeplan.EffortLow},
			wantError:    "disabled thinking cannot carry an effort",
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			_, err := buildAutoCandidateProbePlan(test.modelName, test.protocol, "", test.capabilities, test.requirements)
			require.ErrorContains(t, err, test.wantError)
		})
	}
}

func TestBuildAutoCandidateProbePlanHonorsDeclaredRequestBounds(t *testing.T) {
	plan, err := buildAutoCandidateProbePlan("small-probe", model.ModelProtocolOpenAIChat, "", model.ModelCapabilities{
		ContextWindowTokens: 128,
		MaxOutputTokens:     1,
		Protocols:           []string{model.ModelProtocolOpenAIChat},
		CacheRead:           true,
		Reasoning:           true,
		ThinkingModes:       []string{routeplan.ThinkingDisabled},
	}, routeplan.Requirements{ThinkingMode: routeplan.ThinkingDisabled})
	require.NoError(t, err)
	require.Len(t, plan.Cases, 2)
	request := plan.Cases[0].Request.(*dto.GeneralOpenAIRequest)
	require.NotNil(t, request.MaxTokens)
	assert.Equal(t, uint(1), *request.MaxTokens)
	assert.Contains(t, deferredProbeRequirements(plan.Deferred), "cache-read")
}

func TestBuildAutoCandidateProbePlanSupportsNonReasoningDisabledProfile(t *testing.T) {
	plan, err := buildAutoCandidateProbePlan("plain-model", model.ModelProtocolOpenAIChat, "", model.ModelCapabilities{
		ContextWindowTokens: 128, MaxOutputTokens: 16, Protocols: []string{model.ModelProtocolOpenAIChat},
	}, routeplan.Requirements{ThinkingMode: routeplan.ThinkingDisabled})
	require.NoError(t, err)
	assert.Equal(t, []string{"protocol-basic", "thinking-disabled"}, probeCaseIDs(plan.Cases))
}

func TestNewAutoCandidateContextCapacityProbeBoundsTargetAndOutput(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name       string
		protocol   string
		maxOutput  int64
		wantOutput int64
	}{
		{name: "OpenAI chat caps output", protocol: model.ModelProtocolOpenAIChat, maxOutput: 1_000, wantOutput: 16},
		{name: "OpenAI responses honors smaller output", protocol: model.ModelProtocolOpenAIResponses, maxOutput: 8, wantOutput: 8},
		{name: "Anthropic caps output", protocol: model.ModelProtocolAnthropicMessages, maxOutput: 100, wantOutput: 16},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			spec, err := newAutoCandidateContextCapacityProbe("probe-model", test.protocol, 4_096, 4_096, test.maxOutput)
			require.NoError(t, err)
			assert.Equal(t, int64(4_096), spec.ProbeTargetTokens)
			assert.Equal(t, test.wantOutput, spec.RequestedOutputTokens)
			assert.False(t, spec.IsStream)
			encoded, err := common.Marshal(spec.Request)
			require.NoError(t, err)
			assert.Contains(t, string(encoded), "x x x")
		})
	}

	probe, err := newAutoCandidateContextCapacityProbe("probe-model", model.ModelProtocolOpenAIChat, 32_769, 32_769, 16)
	require.NoError(t, err)
	assert.Equal(t, int64(32_769), probe.ProbeTargetTokens)
	_, err = newAutoCandidateContextCapacityProbe("probe-model", model.ModelProtocolOpenAIChat, 16, 16, 16)
	assert.ErrorContains(t, err, "output budget is out of bounds")
	_, err = newAutoCandidateContextCapacityProbe("probe-model", model.ModelProtocolOpenAIChat, 6_000_000, 6_000_000, 16)
	assert.ErrorContains(t, err, "allocation limit")
}

func probeCaseIDs(cases []autoCandidateProbeSpec) []string {
	ids := make([]string, 0, len(cases))
	for _, spec := range cases {
		ids = append(ids, spec.ID)
	}
	return ids
}

func deferredProbeRequirements(deferred []autoCandidateDeferredProbe) []string {
	requirements := make([]string, 0, len(deferred))
	for _, item := range deferred {
		requirements = append(requirements, item.Requirement)
	}
	return requirements
}
