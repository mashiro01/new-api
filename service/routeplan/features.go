package routeplan

import (
	"bytes"
	"fmt"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/relaykit/dto"
	relaytypes "github.com/QuantumNous/new-api/relaykit/types"
)

const (
	ProtocolOpenAIChat        = "openai-chat"
	ProtocolOpenAIResponses   = "openai-responses"
	ProtocolAnthropicMessages = "anthropic-messages"
	AutoControlMarkerHeader   = "X-New-API-Auto-Controls"
	AutoThinkingModeHeader    = "X-New-API-Auto-Thinking-Mode"
	AutoReasoningEffortHeader = "X-New-API-Auto-Reasoning-Effort"
	AutoAllowedModelsHeader   = "X-New-API-Auto-Allowed-Models"
	AutoPreferredModelHeader  = "X-New-API-Auto-Preferred-Model"
	AutoStateScopeHeader      = "X-New-API-Auto-State-Scope"
	AutoSelectionOnlyHeader   = "X-New-API-Auto-Selection-Only"
	AutoControlVersion        = "v1"
)

// ApplyAutoTransportControls restores virtual-model controls that VSR's
// OpenAI request parser does not preserve. Provider adapters still own the
// final protocol-specific mapping.
func ApplyAutoTransportControls(request dto.Request, version, thinkingMode, effort string) error {
	if strings.TrimSpace(version) != AutoControlVersion {
		return nil
	}
	var err error
	thinkingMode, err = NormalizeThinking(thinkingMode)
	if err != nil {
		return fmt.Errorf("invalid auto transport thinking mode: %w", err)
	}
	effort, effortThinking, err := NormalizeEffort(effort)
	if err != nil {
		return fmt.Errorf("invalid auto transport reasoning effort: %w", err)
	}
	if thinkingMode == "" {
		thinkingMode = effortThinking
	}
	if thinkingMode == "" {
		return fmt.Errorf("auto transport thinking mode is required")
	}
	if thinkingMode == ThinkingEnabled && effort == "" {
		return fmt.Errorf("auto transport reasoning effort is required when thinking is enabled")
	}
	if thinkingMode == ThinkingDisabled && effort != "" {
		return fmt.Errorf("auto transport reasoning effort requires thinking to be enabled")
	}
	if err := ApplyResolvedControls(request, Requirements{
		RequestedThinkingMode: "",
		ThinkingMode:          thinkingMode,
		ResolvedEffort:        effort,
	}); err != nil {
		return err
	}
	if thinkingMode != ThinkingDisabled {
		return nil
	}

	// The authenticated sideband is authoritative. VSR may have materialized a
	// route-local effort in the body before forwarding it; disabled thinking must
	// remove that stale value before the provider adapter sees the request.
	switch typed := request.(type) {
	case *dto.GeneralOpenAIRequest:
		typed.ReasoningEffort = ""
	case *dto.OpenAIResponsesRequest:
		if typed.Reasoning != nil {
			typed.Reasoning.Effort = ""
		}
	case *dto.ClaudeRequest:
		if rawPresent(typed.OutputConfig) {
			outputConfig := make(map[string]any)
			if err := common.Unmarshal(typed.OutputConfig, &outputConfig); err != nil {
				return fmt.Errorf("decode output_config: %w", err)
			}
			delete(outputConfig, "effort")
			if len(outputConfig) == 0 {
				typed.OutputConfig = nil
			} else {
				encoded, err := common.Marshal(outputConfig)
				if err != nil {
					return fmt.Errorf("encode output_config: %w", err)
				}
				typed.OutputConfig = encoded
			}
		}
	}
	return nil
}

func IngressProtocol(relayFormat relaytypes.RelayFormat) string {
	switch relayFormat {
	case relaytypes.RelayFormatOpenAI:
		return ProtocolOpenAIChat
	case relaytypes.RelayFormatOpenAIResponses, relaytypes.RelayFormatOpenAIResponsesCompaction:
		return ProtocolOpenAIResponses
	case relaytypes.RelayFormatClaude:
		return ProtocolAnthropicMessages
	default:
		return ""
	}
}

// ApplyResolvedControls materializes only virtual-model defaults that the
// client omitted. Explicit client controls remain untouched and are handled by
// the normal protocol adapters.
func ApplyResolvedControls(request dto.Request, requirements Requirements) error {
	applyThinkingDefault := requirements.RequestedThinkingMode == "" && requirements.ThinkingMode != ""
	applyEffortDefault := requirements.RequestedEffort == "" && requirements.ResolvedEffort != ""
	if !applyThinkingDefault && !applyEffortDefault {
		return nil
	}

	switch typed := request.(type) {
	case *dto.GeneralOpenAIRequest:
		if applyThinkingDefault {
			thinkingType := "enabled"
			if requirements.ThinkingMode == ThinkingDisabled {
				thinkingType = "disabled"
			}
			encoded, err := common.Marshal(map[string]string{"type": thinkingType})
			if err != nil {
				return fmt.Errorf("encode thinking default: %w", err)
			}
			typed.THINKING = encoded
		}
		if applyEffortDefault {
			typed.ReasoningEffort = requirements.ResolvedEffort
		}
	case *dto.OpenAIResponsesRequest:
		if applyThinkingDefault {
			encoded, err := common.Marshal(requirements.ThinkingMode == ThinkingEnabled)
			if err != nil {
				return fmt.Errorf("encode thinking default: %w", err)
			}
			typed.EnableThinking = encoded
		}
		if applyEffortDefault {
			if typed.Reasoning == nil {
				typed.Reasoning = &dto.Reasoning{}
			}
			typed.Reasoning.Effort = requirements.ResolvedEffort
		}
	case *dto.ClaudeRequest:
		if applyThinkingDefault {
			thinkingType := "adaptive"
			if requirements.ThinkingMode == ThinkingDisabled {
				thinkingType = "disabled"
			}
			typed.Thinking = &dto.Thinking{Type: thinkingType}
		}
		if applyEffortDefault {
			outputConfig := make(map[string]any)
			if rawPresent(typed.OutputConfig) {
				if err := common.Unmarshal(typed.OutputConfig, &outputConfig); err != nil {
					return fmt.Errorf("decode output_config: %w", err)
				}
			}
			outputConfig["effort"] = requirements.ResolvedEffort
			encoded, err := common.Marshal(outputConfig)
			if err != nil {
				return fmt.Errorf("encode output_config: %w", err)
			}
			typed.OutputConfig = encoded
		}
	}
	return nil
}

func RelayFormatForProtocol(protocol string) (relaytypes.RelayFormat, bool) {
	switch protocol {
	case ProtocolOpenAIChat:
		return relaytypes.RelayFormatOpenAI, true
	case ProtocolOpenAIResponses:
		return relaytypes.RelayFormatOpenAIResponses, true
	case ProtocolAnthropicMessages:
		return relaytypes.RelayFormatClaude, true
	default:
		return "", false
	}
}

func ExtractRequirements(request dto.Request, meta *relaytypes.TokenCountMeta, inputTokens int, streaming bool) Requirements {
	requirements := Requirements{InputTokens: int64(inputTokens), Streaming: streaming}
	rawEffort := ""
	if meta != nil {
		requirements.MaxOutputTokens = int64(meta.MaxTokens)
		requirements.Tools = meta.ToolsCount > 0
	}

	switch typed := request.(type) {
	case *dto.GeneralOpenAIRequest:
		requirements.IngressProtocol = ProtocolOpenAIChat
		toolChoice, _ := typed.ToolChoice.(string)
		requirements.RequiredToolChoice = strings.EqualFold(strings.TrimSpace(toolChoice), "required")
		requirements.StructuredOutput = typed.ResponseFormat != nil
		requirements.Reasoning = typed.ReasoningEffort != "" || rawPresent(typed.Reasoning) || rawPresent(typed.EnableThinking)
		rawEffort = typed.ReasoningEffort
		if rawEffort == "" {
			rawEffort = rawStringField(typed.Reasoning, "effort")
		}
		requirements.ThinkingMode = extractThinkingMode(typed.THINKING, typed.EnableThinking)
		if requirements.Tools {
			requirements.ParallelTools = typed.ParallelTooCalls == nil || *typed.ParallelTooCalls
		}
		applyRawCacheControl(&requirements, typed.CacheControl)
		applyPromptCacheRetention(&requirements, typed.PromptCacheKey != "", typed.PromptCacheOptions, typed.PromptCacheRetention)
		for i := range typed.Messages {
			applyCacheRequirement(&requirements, typed.Messages[i].Content)
		}
		if len(typed.Messages) > 0 {
			last := typed.Messages[len(typed.Messages)-1]
			requirements.ToolContinuation = strings.EqualFold(strings.TrimSpace(last.Role), "tool") || last.ToolCallId != ""
		}
	case *dto.OpenAIResponsesRequest:
		rawEffort = applyResponsesRequirements(&requirements, typed.Input, typed.Tools, typed.ToolChoice, typed.Text,
			typed.ParallelToolCalls, typed.EnableThinking, typed.Reasoning,
			typed.PromptCacheKey, typed.PromptCacheOptions, typed.PromptCacheRetention)
	case *dto.OpenAIResponsesCompactionRequest:
		rawEffort = applyResponsesRequirements(&requirements, typed.Input, typed.Tools, nil, typed.Text,
			typed.ParallelToolCalls, nil, typed.Reasoning,
			typed.PromptCacheKey, typed.PromptCacheOptions, typed.PromptCacheRetention)
	case *dto.ClaudeRequest:
		requirements.IngressProtocol = ProtocolAnthropicMessages
		switch choice := typed.ToolChoice.(type) {
		case *dto.ClaudeToolChoice:
			requirements.RequiredToolChoice = choice != nil && strings.EqualFold(strings.TrimSpace(choice.Type), "any")
		case dto.ClaudeToolChoice:
			requirements.RequiredToolChoice = strings.EqualFold(strings.TrimSpace(choice.Type), "any")
		case map[string]any:
			choiceType, _ := choice["type"].(string)
			requirements.RequiredToolChoice = strings.EqualFold(strings.TrimSpace(choiceType), "any")
		}
		requirements.StructuredOutput = rawPresent(typed.OutputConfig) || rawPresent(typed.OutputFormat)
		requirements.Reasoning = typed.Thinking != nil
		rawEffort = typed.GetEfforts()
		if typed.Thinking != nil {
			switch strings.ToLower(strings.TrimSpace(typed.Thinking.Type)) {
			case "adaptive", "enabled":
				requirements.ThinkingMode = ThinkingEnabled
			case "disabled":
				requirements.ThinkingMode = ThinkingDisabled
			default:
				requirements.ThinkingMode = strings.ToLower(strings.TrimSpace(typed.Thinking.Type))
			}
		}
		requirements.ParallelTools = requirements.Tools
		applyRawCacheControl(&requirements, typed.CacheControl)
		applyCacheRequirement(&requirements, typed.System)
		for i := range typed.Messages {
			applyCacheRequirement(&requirements, typed.Messages[i].Content)
		}
		if len(typed.Messages) > 0 {
			encoded, err := common.Marshal(typed.Messages[len(typed.Messages)-1].Content)
			requirements.ToolContinuation = err == nil && bytes.Contains(encoded, []byte(`"tool_result"`))
		}
	}
	if normalizedEffort, effortThinking, err := NormalizeEffort(rawEffort); err == nil {
		requirements.RequestedEffort = normalizedEffort
		if requirements.ThinkingMode == "" {
			requirements.ThinkingMode = effortThinking
		}
	} else {
		requirements.RequestedEffort = strings.ToLower(strings.TrimSpace(rawEffort))
	}
	requirements.Tools = requirements.Tools || requirements.RequiredToolChoice
	requirements.Reasoning = requirements.ThinkingMode == ThinkingEnabled
	requirements.RequestedThinkingMode = requirements.ThinkingMode
	requirements.ResolvedEffort = requirements.RequestedEffort
	return requirements
}

func applyResponsesRequirements(
	requirements *Requirements,
	input, tools, toolChoice, text, parallelToolCalls, enableThinking []byte,
	reasoning *dto.Reasoning,
	promptCacheKey, promptCacheOptions, promptCacheRetention []byte,
) string {
	requirements.IngressProtocol = ProtocolOpenAIResponses
	requirements.Tools = rawPresent(tools)
	var toolChoiceValue string
	if rawPresent(toolChoice) && common.Unmarshal(toolChoice, &toolChoiceValue) == nil {
		requirements.RequiredToolChoice = strings.EqualFold(strings.TrimSpace(toolChoiceValue), "required")
	}
	requirements.StructuredOutput = rawPresent(text)
	requirements.Reasoning = reasoning != nil || rawPresent(enableThinking)
	rawEffort := ""
	if reasoning != nil {
		rawEffort = reasoning.Effort
	}
	requirements.ThinkingMode = extractThinkingMode(nil, enableThinking)
	if requirements.Tools {
		requirements.ParallelTools = rawBoolDefault(parallelToolCalls, true)
	}
	applyPromptCacheRetention(requirements, rawPresent(promptCacheKey), promptCacheOptions, promptCacheRetention)
	applyRawCachePayload(requirements, input)
	if bytes.Contains(input, []byte(`"function_call_output"`)) ||
		bytes.Contains(input, []byte(`"tool_result"`)) {
		requirements.ToolContinuation = true
	}
	return rawEffort
}

func extractThinkingMode(thinking, enabled []byte) string {
	if rawPresent(thinking) {
		mode := rawStringField(thinking, "type")
		switch mode {
		case "adaptive", "enabled":
			return ThinkingEnabled
		case "disabled":
			return ThinkingDisabled
		case "":
			return ""
		default:
			return mode
		}
	}
	if rawPresent(enabled) {
		var value bool
		if err := common.Unmarshal(enabled, &value); err == nil {
			if value {
				return ThinkingEnabled
			}
			return ThinkingDisabled
		}
	}
	return ""
}

func rawStringField(value []byte, field string) string {
	if !rawPresent(value) {
		return ""
	}
	var fields map[string]any
	if err := common.Unmarshal(value, &fields); err != nil {
		return ""
	}
	result, _ := fields[field].(string)
	return strings.ToLower(strings.TrimSpace(result))
}

func applyRawCachePayload(requirements *Requirements, raw []byte) {
	if requirements == nil || !bytes.Contains(raw, []byte(`"cache_control"`)) {
		return
	}
	var value any
	if err := common.Unmarshal(raw, &value); err == nil {
		applyCacheRequirement(requirements, value)
	}
}

func applyRawCacheControl(requirements *Requirements, raw []byte) {
	if requirements == nil || !rawPresent(raw) {
		return
	}
	var directive map[string]any
	if err := common.Unmarshal(raw, &directive); err == nil {
		applyCacheControlDirective(requirements, directive)
	}
}

func applyPromptCacheRetention(requirements *Requirements, hasKey bool, options, retention []byte) {
	if requirements == nil || (!hasKey && !rawPresent(options) && !rawPresent(retention)) {
		return
	}
	requirements.CacheRead = true
	retentionValue := ""
	if rawPresent(retention) {
		_ = common.Unmarshal(retention, &retentionValue)
	}
	if retentionValue == "" && rawPresent(options) {
		retentionValue = rawStringField(options, "retention")
	}
	switch strings.ToLower(strings.TrimSpace(retentionValue)) {
	case "1h", "24h":
		requirements.CacheWrite1h = true
	}
}

func applyCacheRequirement(requirements *Requirements, value any) {
	switch typed := value.(type) {
	case []any:
		for _, item := range typed {
			applyCacheRequirement(requirements, item)
		}
	case map[string]any:
		for key, child := range typed {
			if key != "cache_control" {
				applyCacheRequirement(requirements, child)
				continue
			}
			directive, ok := child.(map[string]any)
			if ok {
				applyCacheControlDirective(requirements, directive)
			}
		}
	}
}

func applyCacheControlDirective(requirements *Requirements, directive map[string]any) {
	requirements.CacheRead = true
	directiveType, _ := directive["type"].(string)
	if !strings.EqualFold(strings.TrimSpace(directiveType), "ephemeral") {
		return
	}
	ttl, _ := directive["ttl"].(string)
	if strings.EqualFold(strings.TrimSpace(ttl), "1h") {
		requirements.CacheWrite1h = true
	} else {
		requirements.CacheWrite5m = true
	}
}

func rawPresent(value []byte) bool {
	trimmed := bytes.TrimSpace(value)
	return len(trimmed) > 0 && !bytes.Equal(trimmed, []byte("null")) && !bytes.Equal(trimmed, []byte("[]"))
}

func rawBoolDefault(value []byte, defaultValue bool) bool {
	if !rawPresent(value) {
		return defaultValue
	}
	var parsed bool
	if err := common.Unmarshal(value, &parsed); err != nil {
		return defaultValue
	}
	return parsed
}
