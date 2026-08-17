package controller

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/service"
)

const (
	autoProbeErrorExecutionFailed       = "probe_execution_failed"
	autoProbeErrorResponseMissing       = "probe_response_missing"
	autoProbeErrorUsageMissing          = "probe_usage_missing"
	autoProbeErrorUsageInvalid          = "probe_usage_invalid"
	autoProbeErrorResponseMalformed     = "probe_response_malformed"
	autoProbeErrorStreamIncomplete      = "probe_stream_incomplete"
	autoProbeErrorToolCallMissing       = "probe_tool_call_missing"
	autoProbeErrorParallelToolsMissing  = "probe_parallel_tool_calls_missing"
	autoProbeErrorStructuredJSONInvalid = "probe_structured_output_invalid"
	autoProbeErrorReasoningMissing      = "probe_reasoning_missing"
	autoProbeErrorReasoningPresent      = "probe_reasoning_present"
	autoProbeErrorCacheWriteMissing     = "probe_cache_write_missing"
	autoProbeErrorCacheReadMissing      = "probe_cache_read_missing"
	autoProbeErrorEvidenceUnsupported   = "probe_evidence_unsupported"
	autoProbeErrorDigestFailed          = "probe_evidence_digest_failed"
)

type autoCandidateProbeObservation struct {
	CaseID           string `json:"case_id"`
	EvidenceKind     string `json:"evidence_kind"`
	TargetProtocol   string `json:"target_protocol"`
	Passed           bool   `json:"passed"`
	ErrorCode        string `json:"error_code,omitempty"`
	ResponsePresent  bool   `json:"response_present"`
	UsagePresent     bool   `json:"usage_present"`
	PromptTokens     int    `json:"prompt_tokens,omitempty"`
	CompletionTokens int    `json:"completion_tokens,omitempty"`
	TotalTokens      int    `json:"total_tokens,omitempty"`
	ToolCallCount    int    `json:"tool_call_count,omitempty"`
	ReasoningCount   int    `json:"reasoning_count,omitempty"`
	CacheReadTokens  int    `json:"cache_read_tokens,omitempty"`
	CacheWriteTokens int    `json:"cache_write_tokens,omitempty"`
	TerminalMarker   string `json:"terminal_marker,omitempty"`
}

type autoCandidateProbeResponseFacts struct {
	toolNames              []string
	content                string
	reasoningCount         int
	usableReasoningCount   int
	responseError          bool
	protocolShapeSupported bool
}

func evaluateAutoCandidateProbeEvidence(
	spec autoCandidateProbeSpec,
	targetProtocol string,
	result testResult,
) service.AutoCandidateCertificationProbeOutcome {
	observation := autoCandidateProbeObservation{
		CaseID:          spec.ID,
		EvidenceKind:    string(spec.Evidence),
		TargetProtocol:  targetProtocol,
		ResponsePresent: len(strings.TrimSpace(string(result.responseBody))) > 0,
		UsagePresent:    result.usage != nil,
	}
	if result.usage != nil {
		observation.PromptTokens = max(result.usage.PromptTokens, result.usage.InputTokens)
		observation.CompletionTokens = max(result.usage.CompletionTokens, result.usage.OutputTokens)
		observation.TotalTokens = result.usage.TotalTokens
		observation.CacheReadTokens = autoCandidateProbeCacheReadTokens(result.usage)
		observation.CacheWriteTokens = autoCandidateProbeCacheWriteTokens(result.usage)
	}

	switch {
	case result.localErr != nil || result.newAPIError != nil:
		observation.ErrorCode = autoProbeErrorExecutionFailed
	case !observation.ResponsePresent:
		observation.ErrorCode = autoProbeErrorResponseMissing
	case result.usage == nil:
		observation.ErrorCode = autoProbeErrorUsageMissing
	case !validAutoCandidateProbeUsage(result.usage):
		observation.ErrorCode = autoProbeErrorUsageInvalid
	default:
		evaluateAutoCandidateProbeObservation(&observation, spec, targetProtocol, result.responseBody)
	}

	observation.Passed = observation.ErrorCode == ""
	encoded, err := common.Marshal(observation)
	if err != nil {
		observation.Passed = false
		observation.ErrorCode = autoProbeErrorDigestFailed
		encoded = []byte(`{"error_code":"probe_evidence_digest_failed","passed":false}`)
	}
	digest := sha256.Sum256(encoded)
	return service.AutoCandidateCertificationProbeOutcome{
		Name:           spec.ID,
		Passed:         observation.Passed,
		ErrorCode:      observation.ErrorCode,
		EvidenceDigest: hex.EncodeToString(digest[:]),
	}
}

func evaluateAutoCandidateProbeObservation(
	observation *autoCandidateProbeObservation,
	spec autoCandidateProbeSpec,
	targetProtocol string,
	body []byte,
) {
	if !supportedAutoCandidateProbeProtocol(targetProtocol) || !supportedAutoCandidateProbeEvidence(spec.Evidence) {
		observation.ErrorCode = autoProbeErrorEvidenceUnsupported
		return
	}
	if spec.Evidence == autoProbeEvidenceStreamComplete {
		marker, ok := autoCandidateProbeStreamTerminal(targetProtocol, body)
		observation.TerminalMarker = marker
		if !ok {
			observation.ErrorCode = autoProbeErrorStreamIncomplete
		}
		return
	}

	facts := autoCandidateProbeResponse(targetProtocol, body)
	if facts.responseError || !facts.protocolShapeSupported {
		observation.ErrorCode = autoProbeErrorResponseMalformed
		return
	}
	observation.ToolCallCount = len(facts.toolNames)
	observation.ReasoningCount = facts.reasoningCount

	switch spec.Evidence {
	case autoProbeEvidenceResponseSuccess:
	case autoProbeEvidenceToolCall:
		if !containsAutoCandidateProbeTool(facts.toolNames, "probe_echo") {
			observation.ErrorCode = autoProbeErrorToolCallMissing
		}
	case autoProbeEvidenceParallelToolCalls:
		if !containsAutoCandidateProbeTool(facts.toolNames, "probe_echo") ||
			!containsAutoCandidateProbeTool(facts.toolNames, "probe_count") {
			observation.ErrorCode = autoProbeErrorParallelToolsMissing
		}
	case autoProbeEvidenceStructuredJSON:
		if !validAutoCandidateProbeStructuredOutput(facts.content) {
			observation.ErrorCode = autoProbeErrorStructuredJSONInvalid
		}
	case autoProbeEvidenceReasoningOutput:
		if facts.usableReasoningCount == 0 {
			observation.ErrorCode = autoProbeErrorReasoningMissing
		}
	case autoProbeEvidenceReasoningDisabled:
		if facts.reasoningCount != 0 {
			observation.ErrorCode = autoProbeErrorReasoningPresent
		}
	case autoProbeEvidenceCacheWriteUsage:
		if observation.CacheWriteTokens <= 0 {
			observation.ErrorCode = autoProbeErrorCacheWriteMissing
		}
	case autoProbeEvidenceCacheReadUsage:
		if observation.CacheReadTokens <= 0 {
			observation.ErrorCode = autoProbeErrorCacheReadMissing
		}
	default:
		observation.ErrorCode = autoProbeErrorEvidenceUnsupported
	}
}

func autoCandidateProbeResponse(targetProtocol string, body []byte) autoCandidateProbeResponseFacts {
	switch targetProtocol {
	case model.ModelProtocolOpenAIChat:
		var response dto.OpenAITextResponse
		if common.Unmarshal(body, &response) != nil || response.Error != nil || len(response.Choices) == 0 {
			return autoCandidateProbeResponseFacts{responseError: response.Error != nil}
		}
		facts := autoCandidateProbeResponseFacts{protocolShapeSupported: true}
		for _, choice := range response.Choices {
			if content, ok := choice.Message.Content.(string); ok && facts.content == "" {
				facts.content = content
			}
			if choice.Message.ReasoningContent != nil {
				facts.reasoningCount++
				if strings.TrimSpace(*choice.Message.ReasoningContent) != "" {
					facts.usableReasoningCount++
				}
			}
			if choice.Message.Reasoning != nil {
				facts.reasoningCount++
				if strings.TrimSpace(*choice.Message.Reasoning) != "" {
					facts.usableReasoningCount++
				}
			}
			if len(choice.Message.ToolCalls) == 0 {
				continue
			}
			var calls []dto.ToolCallResponse
			if common.Unmarshal(choice.Message.ToolCalls, &calls) != nil {
				return autoCandidateProbeResponseFacts{}
			}
			for _, call := range calls {
				if call.Function.Name != "" && validAutoCandidateProbeArguments([]byte(call.Function.Arguments)) {
					facts.toolNames = append(facts.toolNames, call.Function.Name)
				}
			}
		}
		return facts
	case model.ModelProtocolOpenAIResponses:
		var response struct {
			Status string                `json:"status"`
			Error  any                   `json:"error"`
			Output []dto.ResponsesOutput `json:"output"`
		}
		if common.Unmarshal(body, &response) != nil || response.Error != nil || response.Status != "completed" || len(response.Output) == 0 {
			return autoCandidateProbeResponseFacts{responseError: response.Error != nil}
		}
		facts := autoCandidateProbeResponseFacts{protocolShapeSupported: true}
		for _, output := range response.Output {
			switch output.Type {
			case "function_call", "tool_use":
				if output.Name != "" && validAutoCandidateProbeArguments(output.Arguments) {
					facts.toolNames = append(facts.toolNames, output.Name)
				}
			case "message":
				for _, content := range output.Content {
					if content.Type == "output_text" && facts.content == "" {
						facts.content = content.Text
					}
				}
			case "reasoning":
				facts.reasoningCount++
				if strings.TrimSpace(output.EncryptedContent) != "" {
					facts.usableReasoningCount++
					continue
				}
				for _, summary := range output.Summary {
					if strings.TrimSpace(summary.Text) != "" {
						facts.usableReasoningCount++
						break
					}
				}
			}
		}
		return facts
	case model.ModelProtocolAnthropicMessages:
		var response dto.ClaudeResponse
		if common.Unmarshal(body, &response) != nil || response.Error != nil || response.Type != "message" || len(response.Content) == 0 {
			return autoCandidateProbeResponseFacts{responseError: response.Error != nil}
		}
		facts := autoCandidateProbeResponseFacts{protocolShapeSupported: true}
		for _, content := range response.Content {
			switch content.Type {
			case "text":
				if content.Text != nil && facts.content == "" {
					facts.content = *content.Text
				}
			case "tool_use":
				if content.Name != "" && validAutoCandidateProbeInput(content.Input) {
					facts.toolNames = append(facts.toolNames, content.Name)
				}
			case "thinking", "redacted_thinking":
				facts.reasoningCount++
				if content.Thinking != nil && strings.TrimSpace(*content.Thinking) != "" {
					facts.usableReasoningCount++
				}
			}
		}
		return facts
	default:
		return autoCandidateProbeResponseFacts{}
	}
}

func autoCandidateProbeStreamTerminal(targetProtocol string, body []byte) (string, bool) {
	records := strings.Split(strings.ReplaceAll(string(body), "\r\n", "\n"), "\n\n")
	foundJSON := false
	for _, record := range records {
		var dataLines []string
		for _, line := range strings.Split(record, "\n") {
			if strings.HasPrefix(line, "data:") {
				dataLines = append(dataLines, strings.TrimSpace(strings.TrimPrefix(line, "data:")))
			}
		}
		if len(dataLines) == 0 {
			continue
		}
		payload := strings.Join(dataLines, "\n")
		if payload == "[DONE]" {
			if targetProtocol == model.ModelProtocolOpenAIChat && foundJSON {
				return "done", true
			}
			continue
		}
		if payload == "" {
			return "", false
		}
		var event struct {
			Type     string                                    `json:"type"`
			Error    any                                       `json:"error"`
			Choices  []dto.ChatCompletionsStreamResponseChoice `json:"choices"`
			Usage    *dto.Usage                                `json:"usage"`
			Response *struct {
				Status string `json:"status"`
				Error  any    `json:"error"`
			} `json:"response"`
		}
		if common.Unmarshal([]byte(payload), &event) != nil || event.Error != nil || event.Type == "error" {
			return "", false
		}
		switch targetProtocol {
		case model.ModelProtocolOpenAIResponses:
			if event.Type == "" {
				return "", false
			}
			foundJSON = true
			if (event.Type == "response.completed" || event.Type == "response.done") &&
				event.Response != nil && event.Response.Status == "completed" && event.Response.Error == nil {
				return event.Type, true
			}
		case model.ModelProtocolAnthropicMessages:
			if event.Type == "" {
				return "", false
			}
			foundJSON = true
			if event.Type == "message_stop" {
				return event.Type, true
			}
		case model.ModelProtocolOpenAIChat:
			if len(event.Choices) == 0 && event.Usage == nil {
				return "", false
			}
			foundJSON = true
		default:
			return "", false
		}
	}
	return "", false
}

func validAutoCandidateProbeStructuredOutput(content string) bool {
	var output map[string]any
	if common.Unmarshal([]byte(strings.TrimSpace(content)), &output) != nil || len(output) != 1 {
		return false
	}
	status, ok := output["status"].(string)
	return ok && status == "probe-ok"
}

func validAutoCandidateProbeArguments(arguments []byte) bool {
	for range 2 {
		if len(strings.TrimSpace(string(arguments))) == 0 {
			return false
		}
		var value any
		if common.Unmarshal(arguments, &value) != nil {
			return false
		}
		if encoded, ok := value.(string); ok {
			arguments = []byte(encoded)
			continue
		}
		_, ok := value.(map[string]any)
		return ok
	}
	return false
}

func validAutoCandidateProbeInput(input any) bool {
	_, ok := input.(map[string]any)
	return ok
}

func containsAutoCandidateProbeTool(names []string, wanted string) bool {
	for _, name := range names {
		if name == wanted {
			return true
		}
	}
	return false
}

func supportedAutoCandidateProbeProtocol(targetProtocol string) bool {
	switch targetProtocol {
	case model.ModelProtocolOpenAIChat, model.ModelProtocolOpenAIResponses, model.ModelProtocolAnthropicMessages:
		return true
	default:
		return false
	}
}

func supportedAutoCandidateProbeEvidence(evidence autoCandidateProbeEvidence) bool {
	switch evidence {
	case autoProbeEvidenceResponseSuccess,
		autoProbeEvidenceStreamComplete,
		autoProbeEvidenceToolCall,
		autoProbeEvidenceParallelToolCalls,
		autoProbeEvidenceStructuredJSON,
		autoProbeEvidenceReasoningOutput,
		autoProbeEvidenceReasoningDisabled,
		autoProbeEvidenceCacheWriteUsage,
		autoProbeEvidenceCacheReadUsage:
		return true
	default:
		return false
	}
}

func validAutoCandidateProbeUsage(usage *dto.Usage) bool {
	if usage == nil || !validAutoCandidateOpenAIUsageCounts(usage) {
		return false
	}
	if usage.BillingUsage != nil {
		if usage.BillingUsage.OpenAIUsage != nil && !validAutoCandidateOpenAIUsageCounts(usage.BillingUsage.OpenAIUsage) {
			return false
		}
		if usage.BillingUsage.ClaudeUsage != nil && !validAutoCandidateClaudeUsageCounts(usage.BillingUsage.ClaudeUsage) {
			return false
		}
	}
	if usage.PromptTokens > 0 || usage.InputTokens > 0 || usage.TotalTokens > 0 {
		return true
	}
	if usage.BillingUsage == nil {
		return false
	}
	if openAIUsage := usage.BillingUsage.OpenAIUsage; openAIUsage != nil {
		if openAIUsage.PromptTokens > 0 || openAIUsage.InputTokens > 0 || openAIUsage.TotalTokens > 0 {
			return true
		}
	}
	claudeUsage := usage.BillingUsage.ClaudeUsage
	return claudeUsage != nil && claudeUsage.InputTokens > 0
}

func validAutoCandidateOpenAIUsageCounts(usage *dto.Usage) bool {
	counts := []int{
		usage.PromptTokens, usage.CompletionTokens, usage.TotalTokens, usage.PromptCacheHitTokens,
		usage.InputTokens, usage.OutputTokens, usage.ClaudeCacheCreation5mTokens, usage.ClaudeCacheCreation1hTokens,
		usage.PromptTokensDetails.CachedTokens, usage.PromptTokensDetails.CachedCreationTokens,
		usage.PromptTokensDetails.CacheWriteTokens, usage.PromptTokensDetails.TextTokens,
		usage.PromptTokensDetails.AudioTokens, usage.PromptTokensDetails.ImageTokens,
		usage.CompletionTokenDetails.TextTokens, usage.CompletionTokenDetails.AudioTokens,
		usage.CompletionTokenDetails.ImageTokens, usage.CompletionTokenDetails.ReasoningTokens,
	}
	if usage.InputTokensDetails != nil {
		counts = append(counts,
			usage.InputTokensDetails.CachedTokens, usage.InputTokensDetails.CachedCreationTokens,
			usage.InputTokensDetails.CacheWriteTokens, usage.InputTokensDetails.TextTokens,
			usage.InputTokensDetails.AudioTokens, usage.InputTokensDetails.ImageTokens,
		)
	}
	for _, count := range counts {
		if count < 0 {
			return false
		}
	}
	return true
}

func validAutoCandidateClaudeUsageCounts(usage *dto.ClaudeUsage) bool {
	counts := []int{
		usage.InputTokens, usage.OutputTokens, usage.CacheCreationInputTokens, usage.CacheReadInputTokens,
		usage.ClaudeCacheCreation5mTokens, usage.ClaudeCacheCreation1hTokens,
	}
	if usage.CacheCreation != nil {
		counts = append(counts, usage.CacheCreation.Ephemeral5mInputTokens, usage.CacheCreation.Ephemeral1hInputTokens)
	}
	for _, count := range counts {
		if count < 0 {
			return false
		}
	}
	return true
}

func autoCandidateProbeCacheReadTokens(usage *dto.Usage) int {
	if usage == nil {
		return 0
	}
	readTokens := max(usage.PromptCacheHitTokens, usage.PromptTokensDetails.CachedTokens)
	if usage.InputTokensDetails != nil {
		readTokens = max(readTokens, usage.InputTokensDetails.CachedTokens)
	}
	if usage.BillingUsage != nil {
		if openAIUsage := usage.BillingUsage.OpenAIUsage; openAIUsage != nil {
			readTokens = max(readTokens, openAIUsage.PromptCacheHitTokens, openAIUsage.PromptTokensDetails.CachedTokens)
			if openAIUsage.InputTokensDetails != nil {
				readTokens = max(readTokens, openAIUsage.InputTokensDetails.CachedTokens)
			}
		}
		if claudeUsage := usage.BillingUsage.ClaudeUsage; claudeUsage != nil {
			readTokens = max(readTokens, claudeUsage.CacheReadInputTokens)
		}
	}
	return readTokens
}

func autoCandidateProbeCacheWriteTokens(usage *dto.Usage) int {
	if usage == nil {
		return 0
	}
	writeTokens := max(
		usage.PromptTokensDetails.CacheCreationTokensTotal(),
		usage.ClaudeCacheCreation5mTokens,
		usage.ClaudeCacheCreation1hTokens,
	)
	if usage.InputTokensDetails != nil {
		writeTokens = max(writeTokens, usage.InputTokensDetails.CacheCreationTokensTotal())
	}
	if usage.BillingUsage != nil {
		if openAIUsage := usage.BillingUsage.OpenAIUsage; openAIUsage != nil {
			writeTokens = max(writeTokens, openAIUsage.PromptTokensDetails.CacheCreationTokensTotal())
			if openAIUsage.InputTokensDetails != nil {
				writeTokens = max(writeTokens, openAIUsage.InputTokensDetails.CacheCreationTokensTotal())
			}
		}
		if claudeUsage := usage.BillingUsage.ClaudeUsage; claudeUsage != nil {
			writeTokens = max(
				writeTokens,
				claudeUsage.CacheCreationInputTokens,
				claudeUsage.ClaudeCacheCreation5mTokens,
				claudeUsage.ClaudeCacheCreation1hTokens,
				claudeUsage.GetCacheCreation5mTokens(),
				claudeUsage.GetCacheCreation1hTokens(),
			)
		}
	}
	return writeTokens
}

func autoCandidateContextCapacityObservation(
	result testResult,
	targetProtocol string,
	probeTargetTokens int64,
	requestedOutputTokens int64,
) (service.AutoCandidateContextCapacityObservation, error) {
	if probeTargetTokens <= 0 || requestedOutputTokens <= 0 {
		return service.AutoCandidateContextCapacityObservation{}, errors.New("auto candidate context capacity probe bounds are invalid")
	}
	usage := result.usage
	if !validAutoCandidateProbeUsage(usage) {
		return service.AutoCandidateContextCapacityObservation{}, errors.New("auto candidate context capacity requires valid provider usage")
	}
	billing := usage.BillingUsage
	if billing != nil && billing.Estimated {
		return service.AutoCandidateContextCapacityObservation{}, errors.New("auto candidate context capacity requires native provider usage")
	}
	if result.context != nil && common.GetContextKeyBool(result.context, constant.ContextKeyLocalCountTokens) {
		return service.AutoCandidateContextCapacityObservation{}, errors.New("auto candidate context capacity rejects locally estimated usage")
	}
	inputTokens, outputTokens, totalTokens := int64(0), int64(0), int64(0)
	usageSource := ""
	if billing != nil {
		usageSource = billing.Source
	} else {
		switch targetProtocol {
		case model.ModelProtocolOpenAIChat:
			usageSource = dto.BillingUsageSourceOAIChat
		case model.ModelProtocolOpenAIResponses:
			usageSource = dto.BillingUsageSourceOAIResponses
		default:
			return service.AutoCandidateContextCapacityObservation{}, errors.New("auto candidate context capacity requires protocol-native provider usage")
		}
	}
	switch usageSource {
	case dto.BillingUsageSourceOAIChat, dto.BillingUsageSourceOAIResponses:
		openAIUsage := usage
		if billing != nil {
			if billing.OpenAIUsage == nil {
				return service.AutoCandidateContextCapacityObservation{}, errors.New("auto candidate context capacity provider usage is incomplete")
			}
			openAIUsage = billing.OpenAIUsage
		}
		inputTokens = int64(max(openAIUsage.PromptTokens, openAIUsage.InputTokens))
		outputTokens = int64(max(openAIUsage.CompletionTokens, openAIUsage.OutputTokens))
		totalTokens = int64(openAIUsage.TotalTokens)
	case dto.BillingUsageSourceClaudeMessages:
		if billing == nil || billing.ClaudeUsage == nil {
			return service.AutoCandidateContextCapacityObservation{}, errors.New("auto candidate context capacity provider usage is incomplete")
		}
		claude := billing.ClaudeUsage
		inputTokens = int64(claude.InputTokens) + int64(claude.CacheReadInputTokens) + int64(claude.CacheCreationInputTokens)
		outputTokens = int64(claude.OutputTokens)
		totalTokens = inputTokens + outputTokens
	case dto.BillingUsageSourceGeminiChat:
		if billing == nil || billing.GeminiUsageMetadata == nil {
			return service.AutoCandidateContextCapacityObservation{}, errors.New("auto candidate context capacity provider usage is incomplete")
		}
		gemini := billing.GeminiUsageMetadata
		inputTokens = int64(gemini.PromptTokenCount) + int64(gemini.ToolUsePromptTokenCount)
		outputTokens = int64(gemini.CandidatesTokenCount) + int64(gemini.ThoughtsTokenCount)
		totalTokens = int64(gemini.TotalTokenCount)
	default:
		return service.AutoCandidateContextCapacityObservation{}, errors.New("auto candidate context capacity provider usage source is unsupported")
	}
	if inputTokens <= 0 {
		return service.AutoCandidateContextCapacityObservation{}, errors.New("auto candidate context capacity provider usage has no input tokens")
	}
	return service.AutoCandidateContextCapacityObservation{
		UsageSource: usageSource, Estimated: billing != nil && billing.Estimated,
		ProbeTargetTokens: probeTargetTokens, RequestedOutputTokens: requestedOutputTokens,
		InputTokens: inputTokens, OutputTokens: outputTokens, TotalTokens: totalTokens,
	}, nil
}
