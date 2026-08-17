package controller

import (
	"errors"
	"fmt"
	"math"
	"slices"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/service/routeplan"
)

const autoCandidateContextProbeMaxPromptBytes = 16 << 20

const (
	maxAutoCandidateProbeCases              = 10
	minAutoCandidateCacheProbeContextTokens = 8_192
)

type autoCandidateProbeEvidence string

const (
	autoProbeEvidenceResponseSuccess   autoCandidateProbeEvidence = "response_success"
	autoProbeEvidenceStreamComplete    autoCandidateProbeEvidence = "stream_complete"
	autoProbeEvidenceToolCall          autoCandidateProbeEvidence = "tool_call"
	autoProbeEvidenceParallelToolCalls autoCandidateProbeEvidence = "parallel_tool_calls"
	autoProbeEvidenceStructuredJSON    autoCandidateProbeEvidence = "structured_json"
	autoProbeEvidenceReasoningOutput   autoCandidateProbeEvidence = "reasoning_output"
	autoProbeEvidenceReasoningDisabled autoCandidateProbeEvidence = "reasoning_disabled"
	autoProbeEvidenceCacheWriteUsage   autoCandidateProbeEvidence = "cache_write_usage"
	autoProbeEvidenceCacheReadUsage    autoCandidateProbeEvidence = "cache_read_usage"
)

type autoCandidateProbeSpec struct {
	ID                    string
	Requirement           string
	Evidence              autoCandidateProbeEvidence
	EndpointType          string
	RequestPath           string
	Request               dto.Request
	IsStream              bool
	SequenceID            string
	SequenceIndex         int
	ProbeTargetTokens     int64
	RequestedOutputTokens int64
}

func (s autoCandidateProbeSpec) channelTestProbe() channelTestProbe {
	return channelTestProbe{
		EndpointType: s.EndpointType,
		RequestPath:  s.RequestPath,
		Request:      s.Request,
		IsStream:     s.IsStream,
	}
}

type autoCandidateDeferredProbe struct {
	Requirement string
	Reason      string
}

type autoCandidateProbePlan struct {
	Cases    []autoCandidateProbeSpec
	Deferred []autoCandidateDeferredProbe
}

// CanCertifyEligible is deliberately false while any declared requirement has
// no complete evidence path. Building requests alone is never certification.
func (p autoCandidateProbePlan) CanCertifyEligible() bool {
	return len(p.Cases) > 0 && len(p.Deferred) == 0
}

func (p *autoCandidateProbePlan) add(spec autoCandidateProbeSpec) error {
	if len(p.Cases) >= maxAutoCandidateProbeCases {
		return fmt.Errorf("auto candidate probe plan exceeds %d cases", maxAutoCandidateProbeCases)
	}
	p.Cases = append(p.Cases, spec)
	return nil
}

// buildAutoCandidateProbePlan maps authoritative model metadata to a bounded,
// deterministic set of provider-facing requests. Execution and evidence
// evaluation are intentionally owned by a later adapter.
func buildAutoCandidateProbePlan(
	modelName string,
	targetProtocol string,
	targetDialect string,
	capabilities model.ModelCapabilities,
	requirements routeplan.Requirements,
) (autoCandidateProbePlan, error) {
	modelName = strings.TrimSpace(modelName)
	targetProtocol = strings.ToLower(strings.TrimSpace(targetProtocol))
	targetDialect = strings.ToLower(strings.TrimSpace(targetDialect))
	if modelName == "" {
		return autoCandidateProbePlan{}, fmt.Errorf("auto candidate probe model is required")
	}
	if err := capabilities.Validate(); err != nil {
		return autoCandidateProbePlan{}, fmt.Errorf("validate auto candidate probe capabilities: %w", err)
	}
	if !slices.Contains(capabilities.Protocols, targetProtocol) {
		return autoCandidateProbePlan{}, fmt.Errorf("auto candidate probe target protocol %q is not declared", targetProtocol)
	}
	switch requirements.ThinkingMode {
	case routeplan.ThinkingEnabled:
		if !routeplan.IsVirtualEffort(requirements.ResolvedEffort) {
			return autoCandidateProbePlan{}, fmt.Errorf("auto candidate probe enabled thinking requires one resolved effort")
		}
		if !slices.Contains(capabilities.ThinkingModes, routeplan.ThinkingEnabled) {
			return autoCandidateProbePlan{}, fmt.Errorf("auto candidate probe enabled thinking is not declared")
		}
		if !slices.Contains(capabilities.EffortLevels, requirements.ResolvedEffort) {
			return autoCandidateProbePlan{}, fmt.Errorf("auto candidate probe effort %q is not declared", requirements.ResolvedEffort)
		}
	case routeplan.ThinkingDisabled:
		if requirements.ResolvedEffort != "" {
			return autoCandidateProbePlan{}, fmt.Errorf("auto candidate probe disabled thinking cannot carry an effort")
		}
		if (capabilities.Reasoning || len(capabilities.ThinkingModes) > 0) &&
			!slices.Contains(capabilities.ThinkingModes, routeplan.ThinkingDisabled) {
			return autoCandidateProbePlan{}, fmt.Errorf("auto candidate probe disabled thinking is not declared")
		}
	default:
		return autoCandidateProbePlan{}, fmt.Errorf("auto candidate probe has unsupported thinking mode %q", requirements.ThinkingMode)
	}

	endpointType, requestPath, err := autoCandidateProbeEndpoint(targetProtocol)
	if err != nil {
		return autoCandidateProbePlan{}, err
	}
	probeMaxTokens := uint(min(capabilities.MaxOutputTokens, 256))
	plan := autoCandidateProbePlan{
		Cases: make([]autoCandidateProbeSpec, 0, maxAutoCandidateProbeCases),
	}
	applyProfileControls := func(request dto.Request) error {
		if err := routeplan.ApplyResolvedControls(request, requirements); err != nil {
			return fmt.Errorf("apply profile controls to candidate probe: %w", err)
		}
		if requirements.ThinkingMode == routeplan.ThinkingDisabled {
			if typed, ok := request.(*dto.GeneralOpenAIRequest); ok {
				typed.ReasoningEffort = "none"
			}
		}
		return nil
	}
	addRequest := func(id, requirement string, evidence autoCandidateProbeEvidence, isStream bool, request dto.Request) error {
		if err := applyProfileControls(request); err != nil {
			return err
		}
		return plan.add(autoCandidateProbeSpec{
			ID: id, Requirement: requirement, Evidence: evidence,
			EndpointType: endpointType, RequestPath: requestPath, Request: request, IsStream: isStream,
		})
	}

	request, err := newAutoCandidateProbeRequest(modelName, targetProtocol, probeMaxTokens, false)
	if err != nil {
		return autoCandidateProbePlan{}, err
	}
	if err := addRequest("protocol-basic", "protocol", autoProbeEvidenceResponseSuccess, false, request); err != nil {
		return autoCandidateProbePlan{}, err
	}
	if capabilities.Streaming {
		request, err = newAutoCandidateProbeRequest(modelName, targetProtocol, probeMaxTokens, true)
		if err != nil {
			return autoCandidateProbePlan{}, err
		}
		if err := addRequest("stream", "streaming", autoProbeEvidenceStreamComplete, true, request); err != nil {
			return autoCandidateProbePlan{}, err
		}
	}
	if capabilities.Tools {
		request, err = newAutoCandidateProbeRequest(modelName, targetProtocol, probeMaxTokens, false)
		if err != nil {
			return autoCandidateProbePlan{}, err
		}
		if err := applyAutoCandidateToolProbe(request, false, requirements.RequiredToolChoice); err != nil {
			return autoCandidateProbePlan{}, err
		}
		if err := addRequest("tools", "tools", autoProbeEvidenceToolCall, false, request); err != nil {
			return autoCandidateProbePlan{}, err
		}
	}
	if capabilities.ParallelTools {
		request, err = newAutoCandidateProbeRequest(modelName, targetProtocol, probeMaxTokens, false)
		if err != nil {
			return autoCandidateProbePlan{}, err
		}
		if err := applyAutoCandidateToolProbe(request, true, requirements.RequiredToolChoice); err != nil {
			return autoCandidateProbePlan{}, err
		}
		if err := addRequest("parallel-tools", "parallel-tools", autoProbeEvidenceParallelToolCalls, false, request); err != nil {
			return autoCandidateProbePlan{}, err
		}
	}
	if capabilities.StructuredOutput {
		request, err = newAutoCandidateProbeRequest(modelName, targetProtocol, probeMaxTokens, false)
		if err != nil {
			return autoCandidateProbePlan{}, err
		}
		if err := applyAutoCandidateStructuredProbe(request); err != nil {
			return autoCandidateProbePlan{}, err
		}
		if err := addRequest("structured-output", "structured-output", autoProbeEvidenceStructuredJSON, false, request); err != nil {
			return autoCandidateProbePlan{}, err
		}
	}
	request, err = newAutoCandidateProbeRequest(modelName, targetProtocol, probeMaxTokens, false)
	if err != nil {
		return autoCandidateProbePlan{}, err
	}
	thinkingProbeID := "thinking-disabled"
	thinkingEvidence := autoProbeEvidenceReasoningDisabled
	if requirements.ThinkingMode == routeplan.ThinkingEnabled {
		thinkingProbeID = "thinking-enabled-effort-" + requirements.ResolvedEffort
		thinkingEvidence = autoProbeEvidenceReasoningOutput
	}
	if err := addRequest(thinkingProbeID, "profile-thinking", thinkingEvidence, false, request); err != nil {
		return autoCandidateProbePlan{}, err
	}

	cacheWrites := []struct {
		enabled bool
		id      string
		ttl     string
	}{
		{enabled: capabilities.CacheWrite5m, id: "cache-write-5m", ttl: "5m"},
		{enabled: capabilities.CacheWrite1h, id: "cache-write-1h", ttl: "1h"},
	}
	cacheSequenceAdded := false
	for _, cacheWrite := range cacheWrites {
		if !cacheWrite.enabled {
			continue
		}
		if capabilities.ContextWindowTokens < minAutoCandidateCacheProbeContextTokens {
			plan.Deferred = append(plan.Deferred, autoCandidateDeferredProbe{
				Requirement: cacheWrite.id,
				Reason:      "the declared context window is too small for a meaningful cache probe",
			})
			continue
		}
		if targetProtocol != model.ModelProtocolAnthropicMessages &&
			!(targetProtocol == model.ModelProtocolOpenAIChat && targetDialect == dto.AutoTargetOpenRouter) {
			plan.Deferred = append(plan.Deferred, autoCandidateDeferredProbe{
				Requirement: cacheWrite.id,
				Reason:      "the target protocol has no declared request shape for this cache ttl",
			})
			continue
		}
		for sequenceIndex, evidence := range []autoCandidateProbeEvidence{autoProbeEvidenceCacheWriteUsage, autoProbeEvidenceCacheReadUsage} {
			request, err = newAutoCandidateProbeRequest(modelName, targetProtocol, probeMaxTokens, false)
			if err != nil {
				return autoCandidateProbePlan{}, err
			}
			if err := applyAutoCandidateCacheProbe(request, targetProtocol, targetDialect, cacheWrite.ttl); err != nil {
				return autoCandidateProbePlan{}, err
			}
			if err := applyProfileControls(request); err != nil {
				return autoCandidateProbePlan{}, err
			}
			suffix := "prime"
			if sequenceIndex == 1 {
				suffix = "read"
			}
			spec := autoCandidateProbeSpec{
				ID: cacheWrite.id + "-" + suffix, Requirement: cacheWrite.id, Evidence: evidence,
				EndpointType: endpointType, RequestPath: requestPath, Request: request,
				SequenceID: cacheWrite.id, SequenceIndex: sequenceIndex,
			}
			if err := plan.add(spec); err != nil {
				return autoCandidateProbePlan{}, err
			}
		}
		cacheSequenceAdded = true
	}
	if capabilities.CacheRead && !cacheSequenceAdded {
		if capabilities.ContextWindowTokens < minAutoCandidateCacheProbeContextTokens {
			plan.Deferred = append(plan.Deferred, autoCandidateDeferredProbe{
				Requirement: "cache-read",
				Reason:      "the declared context window is too small for a meaningful cache probe",
			})
		} else if targetProtocol == model.ModelProtocolAnthropicMessages ||
			(targetProtocol == model.ModelProtocolOpenAIChat && targetDialect == dto.AutoTargetOpenRouter) {
			plan.Deferred = append(plan.Deferred, autoCandidateDeferredProbe{
				Requirement: "cache-read",
				Reason:      "verifying cache reads requires a cache write that was not declared",
			})
		} else {
			for sequenceIndex, evidence := range []autoCandidateProbeEvidence{autoProbeEvidenceResponseSuccess, autoProbeEvidenceCacheReadUsage} {
				request, err = newAutoCandidateProbeRequest(modelName, targetProtocol, probeMaxTokens, false)
				if err != nil {
					return autoCandidateProbePlan{}, err
				}
				if err := applyAutoCandidateCacheProbe(request, targetProtocol, targetDialect, ""); err != nil {
					return autoCandidateProbePlan{}, err
				}
				if err := applyProfileControls(request); err != nil {
					return autoCandidateProbePlan{}, err
				}
				suffix := "prime"
				if sequenceIndex == 1 {
					suffix = "read"
				}
				if err := plan.add(autoCandidateProbeSpec{
					ID: "cache-read-" + suffix, Requirement: "cache-read", Evidence: evidence,
					EndpointType: endpointType, RequestPath: requestPath, Request: request,
					SequenceID: "cache-read", SequenceIndex: sequenceIndex,
				}); err != nil {
					return autoCandidateProbePlan{}, err
				}
			}
		}
	}
	return plan, nil
}

func newAutoCandidateContextCapacityProbe(
	modelName string,
	targetProtocol string,
	probeTargetTokens int64,
	promptTargetTokens int64,
	maxOutputTokens int64,
) (autoCandidateProbeSpec, error) {
	if probeTargetTokens <= 0 || probeTargetTokens > math.MaxInt64/4 ||
		promptTargetTokens < probeTargetTokens || promptTargetTokens > probeTargetTokens*4 {
		return autoCandidateProbeSpec{}, errors.New("auto candidate context capacity probe target is out of bounds")
	}
	requestedOutputTokens := min(maxOutputTokens, int64(16))
	if requestedOutputTokens <= 0 || requestedOutputTokens >= probeTargetTokens || requestedOutputTokens >= promptTargetTokens {
		return autoCandidateProbeSpec{}, errors.New("auto candidate context capacity output budget is out of bounds")
	}
	targetInputTokens := promptTargetTokens - requestedOutputTokens
	if targetInputTokens <= 0 {
		return autoCandidateProbeSpec{}, fmt.Errorf("auto candidate context window is too small for a bounded capacity probe")
	}
	if targetInputTokens > autoCandidateContextProbeMaxPromptBytes/3 {
		return autoCandidateProbeSpec{}, errors.New("auto candidate context capacity probe prompt exceeds the allocation limit")
	}
	unitCount := int(targetInputTokens)
	prompt := strings.Repeat("x ", unitCount)
	for unitCount > 1 && int64(service.CountTextToken(prompt, modelName)) > targetInputTokens {
		unitCount = unitCount * 9 / 10
		prompt = strings.Repeat("x ", unitCount)
	}
	// Local estimators systematically over-count this synthetic prompt for some
	// provider tokenizers. Leave bounded headroom so native usage can still reach
	// the requested rung; publication continues to trust provider usage only.
	unitCount = unitCount * 3 / 2
	prompt = strings.Repeat("x ", unitCount)
	request, err := newAutoCandidateProbeRequest(modelName, targetProtocol, uint(requestedOutputTokens), false)
	if err != nil {
		return autoCandidateProbeSpec{}, err
	}
	switch typed := request.(type) {
	case *dto.GeneralOpenAIRequest:
		typed.Messages[0].Content = prompt
	case *dto.OpenAIResponsesRequest:
		typed.Input, err = common.Marshal(prompt)
	case *dto.ClaudeRequest:
		typed.Messages[0].Content = prompt
	default:
		return autoCandidateProbeSpec{}, fmt.Errorf("auto candidate context capacity probe has unsupported request type %T", request)
	}
	if err != nil {
		return autoCandidateProbeSpec{}, fmt.Errorf("encode auto candidate context capacity probe: %w", err)
	}
	endpointType, requestPath, err := autoCandidateProbeEndpoint(targetProtocol)
	if err != nil {
		return autoCandidateProbeSpec{}, err
	}
	return autoCandidateProbeSpec{
		ID: "context-capacity", Requirement: "context-capacity", Evidence: autoProbeEvidenceResponseSuccess,
		EndpointType: endpointType, RequestPath: requestPath, Request: request,
		ProbeTargetTokens: probeTargetTokens, RequestedOutputTokens: requestedOutputTokens,
	}, nil
}

func autoCandidateProbeEndpoint(targetProtocol string) (string, string, error) {
	switch targetProtocol {
	case model.ModelProtocolOpenAIChat:
		return string(constant.EndpointTypeOpenAI), "/v1/chat/completions", nil
	case model.ModelProtocolOpenAIResponses:
		return string(constant.EndpointTypeOpenAIResponse), "/v1/responses", nil
	case model.ModelProtocolAnthropicMessages:
		return string(constant.EndpointTypeAnthropic), "/v1/messages", nil
	default:
		return "", "", fmt.Errorf("auto candidate probe target protocol %q is unsupported", targetProtocol)
	}
}

func newAutoCandidateProbeRequest(modelName, targetProtocol string, maxTokens uint, stream bool) (dto.Request, error) {
	const prompt = "Reply with exactly: probe-ok"
	switch targetProtocol {
	case model.ModelProtocolOpenAIChat:
		request := &dto.GeneralOpenAIRequest{
			Model: modelName, Stream: common.GetPointer(stream), MaxTokens: common.GetPointer(maxTokens),
			Messages: []dto.Message{{Role: "user", Content: prompt}},
		}
		if stream {
			request.StreamOptions = &dto.StreamOptions{IncludeUsage: true}
		}
		return request, nil
	case model.ModelProtocolOpenAIResponses:
		input, err := common.Marshal(prompt)
		if err != nil {
			return nil, fmt.Errorf("encode responses probe input: %w", err)
		}
		return &dto.OpenAIResponsesRequest{
			Model: modelName, Input: input, Stream: common.GetPointer(stream), MaxOutputTokens: common.GetPointer(maxTokens),
		}, nil
	case model.ModelProtocolAnthropicMessages:
		return &dto.ClaudeRequest{
			Model: modelName, Stream: common.GetPointer(stream), MaxTokens: common.GetPointer(maxTokens),
			Messages: []dto.ClaudeMessage{{Role: "user", Content: prompt}},
		}, nil
	default:
		return nil, fmt.Errorf("auto candidate probe target protocol %q is unsupported", targetProtocol)
	}
}

func applyAutoCandidateToolProbe(request dto.Request, parallel, requiredToolChoice bool) error {
	toolNames := []string{"probe_echo"}
	prompt := "Call probe_echo once with value probe-ok."
	if parallel {
		toolNames = append(toolNames, "probe_count")
		prompt = "Call probe_echo with value probe-ok and probe_count with value 1 in parallel."
	}
	schema := map[string]any{
		"type":                 "object",
		"properties":           map[string]any{"value": map[string]any{"type": "string"}},
		"required":             []string{"value"},
		"additionalProperties": false,
	}
	switch typed := request.(type) {
	case *dto.GeneralOpenAIRequest:
		typed.Messages[0].Content = prompt
		typed.ToolChoice = "auto"
		if requiredToolChoice {
			typed.ToolChoice = "required"
		}
		typed.ParallelTooCalls = common.GetPointer(parallel)
		for _, name := range toolNames {
			typed.Tools = append(typed.Tools, dto.ToolCallRequest{
				Type:     "function",
				Function: dto.FunctionRequest{Name: name, Description: "Return the supplied probe value", Parameters: schema},
			})
		}
	case *dto.OpenAIResponsesRequest:
		input, err := common.Marshal(prompt)
		if err != nil {
			return fmt.Errorf("encode responses tool probe input: %w", err)
		}
		tools := make([]map[string]any, 0, len(toolNames))
		for _, name := range toolNames {
			tools = append(tools, map[string]any{
				"type": "function", "name": name, "description": "Return the supplied probe value",
				"parameters": schema, "strict": true,
			})
		}
		encodedTools, err := common.Marshal(tools)
		if err != nil {
			return fmt.Errorf("encode responses tool probe tools: %w", err)
		}
		toolChoiceValue := "auto"
		if requiredToolChoice {
			toolChoiceValue = "required"
		}
		toolChoice, err := common.Marshal(toolChoiceValue)
		if err != nil {
			return fmt.Errorf("encode responses tool choice: %w", err)
		}
		parallelTools, err := common.Marshal(parallel)
		if err != nil {
			return fmt.Errorf("encode responses parallel tool control: %w", err)
		}
		typed.Input = input
		typed.Tools = encodedTools
		typed.ToolChoice = toolChoice
		typed.ParallelToolCalls = parallelTools
	case *dto.ClaudeRequest:
		typed.Messages[0].Content = prompt
		tools := make([]any, 0, len(toolNames))
		for _, name := range toolNames {
			tools = append(tools, dto.Tool{
				Name: name, Description: "Return the supplied probe value", InputSchema: schema,
			})
		}
		typed.Tools = tools
		choiceType := "auto"
		if requiredToolChoice {
			choiceType = "any"
		}
		typed.ToolChoice = &dto.ClaudeToolChoice{Type: choiceType, DisableParallelToolUse: !parallel}
	default:
		return fmt.Errorf("auto candidate tool probe has unsupported request type %T", request)
	}
	return nil
}

func applyAutoCandidateStructuredProbe(request dto.Request) error {
	schema := map[string]any{
		"type":                 "object",
		"properties":           map[string]any{"status": map[string]any{"type": "string", "const": "probe-ok"}},
		"required":             []string{"status"},
		"additionalProperties": false,
	}
	switch typed := request.(type) {
	case *dto.GeneralOpenAIRequest:
		encoded, err := common.Marshal(dto.FormatJsonSchema{Name: "probe_result", Schema: schema, Strict: []byte("true")})
		if err != nil {
			return fmt.Errorf("encode chat structured probe schema: %w", err)
		}
		typed.ResponseFormat = &dto.ResponseFormat{Type: "json_schema", JsonSchema: encoded}
	case *dto.OpenAIResponsesRequest:
		encoded, err := common.Marshal(map[string]any{
			"format": map[string]any{"type": "json_schema", "name": "probe_result", "schema": schema, "strict": true},
		})
		if err != nil {
			return fmt.Errorf("encode responses structured probe schema: %w", err)
		}
		typed.Text = encoded
	case *dto.ClaudeRequest:
		encoded, err := common.Marshal(map[string]any{
			"format": map[string]any{"type": "json_schema", "schema": schema},
		})
		if err != nil {
			return fmt.Errorf("encode claude structured probe schema: %w", err)
		}
		typed.OutputConfig = encoded
	default:
		return fmt.Errorf("auto candidate structured probe has unsupported request type %T", request)
	}
	return nil
}

func applyAutoCandidateCacheProbe(request dto.Request, targetProtocol, targetDialect, ttl string) error {
	stablePrefix := strings.Repeat("stable cache capability probe prefix. ", 512)
	cacheKey, err := common.Marshal("new-api-auto-capability-probe-v1")
	if err != nil {
		return fmt.Errorf("encode cache probe key: %w", err)
	}
	directive := map[string]any{"type": "ephemeral"}
	if ttl == "1h" {
		directive["ttl"] = ttl
	}
	switch typed := request.(type) {
	case *dto.GeneralOpenAIRequest:
		if targetDialect == dto.AutoTargetOpenRouter && ttl != "" {
			typed.Messages = []dto.Message{
				{Role: "system", Content: []map[string]any{{"type": "text", "text": stablePrefix, "cache_control": directive}}},
				{Role: "user", Content: "Reply with exactly: probe-ok"},
			}
			return nil
		}
		typed.Messages = []dto.Message{
			{Role: "system", Content: stablePrefix},
			{Role: "user", Content: "Reply with exactly: probe-ok"},
		}
		typed.PromptCacheKey = "new-api-auto-capability-probe-v1"
	case *dto.OpenAIResponsesRequest:
		input, marshalErr := common.Marshal([]map[string]any{
			{"type": "message", "role": "system", "content": stablePrefix},
			{"type": "message", "role": "user", "content": "Reply with exactly: probe-ok"},
		})
		if marshalErr != nil {
			return fmt.Errorf("encode responses cache probe input: %w", marshalErr)
		}
		typed.Input = input
		typed.PromptCacheKey = cacheKey
	case *dto.ClaudeRequest:
		if ttl == "" {
			return fmt.Errorf("claude cache probe requires a declared write ttl")
		}
		typed.System = []map[string]any{{"type": "text", "text": stablePrefix, "cache_control": directive}}
	default:
		return fmt.Errorf("auto candidate cache probe has unsupported request type %T", request)
	}
	return nil
}
