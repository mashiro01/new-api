package canonical

import (
	"context"
	"fmt"
	"strings"

	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/relayconvert/convmeta"
	oairesponses "github.com/QuantumNous/new-api/relaykit/relayconvert/internal/oai_responses"
	kitutil "github.com/QuantumNous/new-api/relaykit/relayconvert/kitutil"
	"github.com/QuantumNous/new-api/relaykit/types"
)

// ProjectOpenAIChat projects canonical state through the Responses request
// envelope so multimodal behavior stays aligned with the maintained converter.
func (s State) ProjectOpenAIChat(model string) (dto.GeneralOpenAIRequest, error) {
	return s.ProjectOpenAIChatWithContext(context.Background(), nil, model)
}

func (s State) ProjectOpenAIChatWithContext(ctx context.Context, info convmeta.Meta, model string) (dto.GeneralOpenAIRequest, error) {
	if err := s.Validate(); err != nil {
		return dto.GeneralOpenAIRequest{}, err
	}
	if err := s.ensurePortableProjection(); err != nil {
		return dto.GeneralOpenAIRequest{}, err
	}
	if reason := s.crossProtocolBuiltinReason("OpenAI Chat"); reason != "" {
		return dto.GeneralOpenAIRequest{}, &types.RouteIneligibleError{Reason: reason}
	}
	envelope, err := s.responsesEnvelope(model, 0, false)
	if err != nil {
		return dto.GeneralOpenAIRequest{}, err
	}
	converted, err := oairesponses.ResponsesRequestToChatCompletionsRequestWithOptions(&envelope, convmeta.OptionsOf(info))
	if err != nil {
		return dto.GeneralOpenAIRequest{}, err
	}
	restoreChatSpecialParts(&s, converted)
	if converted == nil {
		return dto.GeneralOpenAIRequest{}, fmt.Errorf("Responses converter returned nil OpenAI Chat request")
	}
	effort := s.Thinking.ResolvedEffort
	if effort == "" {
		effort = s.Thinking.RequestedEffort
	}
	if s.Thinking.Mode == "disabled" {
		effort = "none"
	}
	converted.ReasoningEffort = effort
	if convmeta.OptionsOf(info).OpenAIChatThinkingControlSupported &&
		(s.Thinking.Mode == "enabled" || s.Thinking.Mode == "disabled") {
		thinking, err := kitutil.Marshal(map[string]string{"type": s.Thinking.Mode})
		if err != nil {
			return dto.GeneralOpenAIRequest{}, fmt.Errorf("encode OpenAI Chat thinking intent: %w", err)
		}
		converted.THINKING = thinking
	}
	return *converted, nil
}

// ProjectOpenAIResponses renders the canonical Responses envelope. Provider
// artifacts and built-in items are replayed only on this exact protocol.
func (s State) ProjectOpenAIResponses(model string, maxOutput uint) (dto.OpenAIResponsesRequest, error) {
	return s.responsesEnvelope(model, maxOutput, true)
}

func (s State) ProjectClaude(model string, maxTokens uint) (dto.ClaudeRequest, error) {
	return s.ProjectClaudeWithContext(context.Background(), nil, model, maxTokens)
}

func (s State) ProjectClaudeWithContext(ctx context.Context, info convmeta.Meta, model string, maxTokens uint) (dto.ClaudeRequest, error) {
	if err := s.Validate(); err != nil {
		return dto.ClaudeRequest{}, err
	}
	if err := s.ensurePortableProjection(); err != nil {
		return dto.ClaudeRequest{}, err
	}
	if reason := s.crossProtocolBuiltinReason("Anthropic Messages"); reason != "" {
		return dto.ClaudeRequest{}, &types.RouteIneligibleError{Reason: reason}
	}
	envelope, err := s.responsesEnvelope(model, maxTokens, false)
	if err != nil {
		return dto.ClaudeRequest{}, err
	}
	if ctx == nil {
		ctx = context.Background()
	}
	converted, err := oairesponses.OpenAIResponsesRequestToClaudeMessages(ctx, info, &envelope)
	if err != nil {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return dto.ClaudeRequest{}, ctxErr
		}
		return dto.ClaudeRequest{}, err
	}
	if converted == nil {
		return dto.ClaudeRequest{}, fmt.Errorf("Responses converter returned nil Anthropic request")
	}
	if s.Thinking.Mode == "enabled" {
		if converted.Thinking == nil {
			converted.Thinking = &dto.Thinking{}
		}
		converted.Thinking.Type = "adaptive"
	}
	effort := s.Thinking.ResolvedEffort
	if effort == "" {
		effort = s.Thinking.RequestedEffort
	}
	if effort != "" && effort != "none" {
		converted.OutputConfig, _ = kitutil.Marshal(map[string]any{"effort": effort})
	}
	appendClaudeProviderTools(s, converted)
	normalizeClaudeContents(converted)
	removeClaudeReasoningText(s, converted)
	appendClaudeArtifacts(s, converted)
	return *converted, nil
}

func (s State) responsesEnvelope(model string, maxOutput uint, replayArtifacts bool) (dto.OpenAIResponsesRequest, error) {
	if err := s.Validate(); err != nil {
		return dto.OpenAIResponsesRequest{}, err
	}
	if err := s.ensurePortableProjection(); err != nil {
		return dto.OpenAIResponsesRequest{}, err
	}
	req := dto.OpenAIResponsesRequest{Model: model}
	if maxOutput > 0 {
		req.MaxOutputTokens = &maxOutput
	}
	if len(s.Instructions) > 0 {
		instructions := joinParts(s.Instructions)
		if instructions != "" {
			var err error
			req.Instructions, err = kitutil.Marshal(instructions)
			if err != nil {
				return dto.OpenAIResponsesRequest{}, err
			}
		}
	}
	if len(s.Tools) > 0 {
		tools := make([]map[string]any, 0, len(s.Tools))
		for _, tool := range s.Tools {
			if !replayArtifacts && tool.Provider == "anthropic" && tool.Type != "function" {
				continue
			}
			if replayArtifacts && tool.Provider != "" && tool.Provider != "openai" && tool.Type != "function" {
				return dto.OpenAIResponsesRequest{}, &types.RouteIneligibleError{Reason: "provider-private tool definition is not an OpenAI Responses tool"}
			}
			if len(tool.Raw) > 0 {
				tools = append(tools, cloneMap(tool.Raw))
				continue
			}
			toolType := tool.Type
			if toolType == "" {
				toolType = "function"
			}
			tools = append(tools, map[string]any{"type": toolType, "name": tool.Name, "description": tool.Description, "parameters": tool.Parameters})
		}
		var err error
		req.Tools, err = kitutil.Marshal(tools)
		if err != nil {
			return dto.OpenAIResponsesRequest{}, err
		}
	}
	effort := s.Thinking.ResolvedEffort
	if effort == "" {
		effort = s.Thinking.RequestedEffort
	}
	if effort != "" || s.Thinking.Mode == "disabled" {
		req.Reasoning = &dto.Reasoning{Effort: effort}
	}

	var input []map[string]any
	for turnIndex, turn := range s.Turns {
		var messageContent []map[string]any
		flushMessage := func() error {
			if len(messageContent) == 0 {
				return nil
			}
			input = append(input, map[string]any{"type": "message", "role": turn.Role, "content": messageContent})
			messageContent = nil
			return nil
		}
		for partIndex, part := range turn.Parts {
			if replayArtifacts {
				if artifact := s.artifactAt("openai", "responses", turnIndex, partIndex); artifact != nil {
					if err := flushMessage(); err != nil {
						return dto.OpenAIResponsesRequest{}, err
					}
					var replay map[string]any
					if err := kitutil.Unmarshal(artifact.RawPayload, &replay); err != nil {
						return dto.OpenAIResponsesRequest{}, fmt.Errorf("decode OpenAI artifact: %w", err)
					}
					input = append(input, replay)
					continue
				}
			}
			switch part.Kind {
			case PartText:
				messageContent = append(messageContent, map[string]any{"type": "input_text", "text": part.Text})
			case PartMedia:
				media, err := mediaToResponsesPart(part.Media)
				if err != nil {
					return dto.OpenAIResponsesRequest{}, err
				}
				messageContent = append(messageContent, media)
			case PartVisibleReasoning:
				messageContent = append(messageContent, map[string]any{"type": "output_text", "text": part.Text})
			case PartRefusal:
				if replayArtifacts {
					messageContent = append(messageContent, map[string]any{"type": "refusal", "refusal": part.Text})
				} else {
					// Chat/Claude converters accept text blocks, while refusal is
					// restored onto the Chat field after conversion.
					messageContent = append(messageContent, map[string]any{"type": "input_text", "text": part.Text})
				}
			case PartBuiltinCall:
				provider := ""
				if part.Builtin != nil {
					provider = part.Builtin.Provider
				}
				if !replayArtifacts {
					// Anthropic-native built-ins are restored from their exact
					// artifact after the portable Responses conversion. They must
					// not be fed to the Responses converter as a new call.
					if provider == "anthropic" {
						continue
					}
					return dto.OpenAIResponsesRequest{}, &types.RouteIneligibleError{Reason: "provider-private built-in item cannot cross protocol boundaries"}
				}
				if provider != "" && provider != "openai" {
					return dto.OpenAIResponsesRequest{}, &types.RouteIneligibleError{Reason: "provider-private built-in item is not an OpenAI Responses item"}
				}
				if err := flushMessage(); err != nil {
					return dto.OpenAIResponsesRequest{}, err
				}
				raw, err := builtinRaw(part)
				if err != nil {
					return dto.OpenAIResponsesRequest{}, err
				}
				input = append(input, raw)
			case PartToolCallBatch:
				if err := flushMessage(); err != nil {
					return dto.OpenAIResponsesRequest{}, err
				}
				calls, err := responseToolCallItems(part)
				if err != nil {
					return dto.OpenAIResponsesRequest{}, err
				}
				input = append(input, calls...)
			case PartToolResult:
				if err := flushMessage(); err != nil {
					return dto.OpenAIResponsesRequest{}, err
				}
				input = append(input, map[string]any{"type": "function_call_output", "call_id": part.CallID, "output": part.Result})
			}
		}
		if err := flushMessage(); err != nil {
			return dto.OpenAIResponsesRequest{}, err
		}
	}
	var err error
	req.Input, err = kitutil.Marshal(input)
	if err != nil {
		return dto.OpenAIResponsesRequest{}, err
	}
	return req, nil
}

func (s State) crossProtocolBuiltinReason(target string) string {
	for _, tool := range s.Tools {
		if tool.Type != "" && tool.Type != "function" {
			if target == "Anthropic Messages" && tool.Provider == "anthropic" {
				continue
			}
			return fmt.Sprintf("Responses built-in tool %q has no mapping to %s", tool.Type, target)
		}
		if len(tool.Raw) > 0 && stringValue(tool.Raw["type"]) != "" && stringValue(tool.Raw["type"]) != "function" {
			if target == "Anthropic Messages" && tool.Provider == "anthropic" {
				continue
			}
			return fmt.Sprintf("Responses built-in tool %q has no mapping to %s", stringValue(tool.Raw["type"]), target)
		}
	}
	for _, turn := range s.Turns {
		for _, part := range turn.Parts {
			if part.Kind == PartBuiltinCall {
				name := ""
				provider := ""
				if part.Builtin != nil {
					name = part.Builtin.Type
					provider = part.Builtin.Provider
				}
				if name == "" {
					name = stringValue(part.Raw["type"])
				}
				if target == "Anthropic Messages" && provider == "anthropic" {
					continue
				}
				return fmt.Sprintf("Responses built-in item %q has no mapping to %s", name, target)
			}
		}
	}
	return ""
}

func mediaToResponsesPart(media *MediaPart) (map[string]any, error) {
	if err := validateMediaPart(media); err != nil {
		return nil, err
	}
	part := map[string]any{}
	switch media.Type {
	case "image":
		part["type"] = "input_image"
		if media.URL != "" {
			part["image_url"] = media.URL
		} else {
			mimeType := media.MIMEType
			if mimeType == "" {
				mimeType = "image/png"
			}
			part["image_url"] = "data:" + mimeType + ";base64," + media.Data
		}
		if media.Detail != "" {
			part["detail"] = media.Detail
		}
	case "file":
		part["type"] = "input_file"
		file := map[string]any{}
		if media.FileID != "" {
			file["file_id"] = media.FileID
		}
		if media.Data != "" {
			file["file_data"] = media.Data
		}
		if media.Filename != "" {
			file["filename"] = media.Filename
		}
		if media.URL != "" {
			file["file_url"] = media.URL
		}
		part["file"] = file
	case "audio":
		part["type"] = "input_audio"
		part["input_audio"] = map[string]any{"data": media.Data, "format": media.Format}
	case "video":
		part["type"] = "input_video"
		part["video_url"] = media.URL
	}
	return part, nil
}

func builtinRaw(part Part) (map[string]any, error) {
	if part.Builtin != nil && len(part.Builtin.Raw) > 0 {
		return cloneMap(part.Builtin.Raw), nil
	}
	if len(part.Raw) > 0 && stringValue(part.Raw["type"]) != "" {
		return cloneMap(part.Raw), nil
	}
	return nil, fmt.Errorf("canonical built-in call has no raw Responses payload")
}

func responseToolCallItems(part Part) ([]map[string]any, error) {
	calls, err := rawToolCallsPreservingType(part)
	if err != nil {
		return nil, err
	}
	result := make([]map[string]any, 0, len(calls))
	for _, call := range calls {
		item := map[string]any{"type": "function_call", "call_id": callID(call), "name": callName(call)}
		if strings.TrimSpace(stringValue(call["type"])) == "custom_tool_call" {
			item["type"] = "custom_tool_call"
			item["input"] = callArguments(call)
		} else {
			arguments, err := responsesArguments(callArguments(call))
			if err != nil {
				return nil, err
			}
			item["arguments"] = arguments
		}
		result = append(result, item)
	}
	return result, nil
}

func rawToolCallsPreservingType(part Part) ([]map[string]any, error) {
	value, ok := part.Raw["tool_calls"]
	if !ok {
		if part.Name == "" {
			return nil, fmt.Errorf("canonical tool call has no portable payload")
		}
		return []map[string]any{{"id": part.CallID, "name": part.Name, "arguments": part.Arguments}}, nil
	}
	if encoded, ok := value.(string); ok {
		var calls []map[string]any
		if err := kitutil.Unmarshal([]byte(encoded), &calls); err != nil {
			return nil, fmt.Errorf("decode canonical tool calls: %w", err)
		}
		return calls, nil
	}
	var calls []map[string]any
	raw, err := kitutil.Marshal(value)
	if err != nil {
		return nil, err
	}
	if err := kitutil.Unmarshal(raw, &calls); err != nil {
		return nil, err
	}
	return calls, nil
}

func restoreChatSpecialParts(state *State, request *dto.GeneralOpenAIRequest) {
	if state == nil || request == nil {
		return
	}
	messageIndex := 0
	for _, turn := range state.Turns {
		for messageIndex < len(request.Messages) && request.Messages[messageIndex].Role != turn.Role {
			messageIndex++
		}
		if messageIndex >= len(request.Messages) {
			continue
		}
		message := &request.Messages[messageIndex]
		for _, part := range turn.Parts {
			switch part.Kind {
			case PartRefusal:
				value := part.Text
				message.Refusal = &value
				if message.Content != nil && message.StringContent() == part.Text {
					message.Content = nil
				}
			case PartVisibleReasoning:
				value := part.Text
				message.ReasoningContent = &value
				removeChatText(message, part.Text)
			}
		}
		messageIndex++
	}
}

func removeChatText(message *dto.Message, text string) {
	if message == nil || text == "" || message.Content == nil {
		return
	}
	if value, ok := message.Content.(string); ok {
		if value == text {
			message.Content = nil
		}
		return
	}
	items, ok := message.Content.([]any)
	if !ok {
		return
	}
	filtered := make([]any, 0, len(items))
	for _, raw := range items {
		item, ok := raw.(map[string]any)
		if ok && stringValue(item["text"]) == text {
			continue
		}
		filtered = append(filtered, raw)
	}
	if len(filtered) == 0 {
		message.Content = nil
	} else {
		message.Content = filtered
	}
}

func appendClaudeArtifacts(state State, request *dto.ClaudeRequest) {
	if request == nil || len(state.Artifacts) == 0 {
		return
	}
	roleCounts := make(map[string]int)
	turnMessageIndex := make(map[int]int)
	for turnIndex, turn := range state.Turns {
		seen := roleCounts[turn.Role]
		for messageIndex, message := range request.Messages {
			if message.Role != turn.Role {
				continue
			}
			if seen == 0 {
				turnMessageIndex[turnIndex] = messageIndex
				break
			}
			seen--
		}
		roleCounts[turn.Role]++
	}
	for _, artifact := range state.Artifacts {
		if artifact.Provider != "anthropic" || artifact.Protocol != "messages" || artifact.Lifecycle != "complete" {
			continue
		}
		messageIndex, ok := turnMessageIndex[artifact.TurnIndex]
		if !ok || messageIndex >= len(request.Messages) {
			continue
		}
		var raw map[string]any
		if kitutil.Unmarshal(artifact.RawPayload, &raw) != nil || len(raw) == 0 {
			continue
		}
		request.Messages[messageIndex].Content = appendClaudeContent(request.Messages[messageIndex].Content, raw)
	}
}

func appendClaudeProviderTools(state State, request *dto.ClaudeRequest) {
	if request == nil {
		return
	}
	var tools []any
	switch typed := request.Tools.(type) {
	case []any:
		tools = typed
	case nil:
		tools = nil
	default:
		encoded, err := kitutil.Marshal(typed)
		if err != nil || kitutil.Unmarshal(encoded, &tools) != nil {
			return
		}
	}
	for _, definition := range state.Tools {
		if definition.Provider != "anthropic" || definition.Type == "function" || len(definition.Raw) == 0 {
			continue
		}
		tools = append(tools, cloneMap(definition.Raw))
	}
	if len(tools) > 0 {
		request.Tools = tools
	}
}

func appendClaudeContent(content any, raw map[string]any) any {
	switch typed := content.(type) {
	case []dto.ClaudeMediaMessage:
		var block dto.ClaudeMediaMessage
		encoded, err := kitutil.Marshal(raw)
		if err == nil && kitutil.Unmarshal(encoded, &block) == nil {
			return append(typed, block)
		}
		return typed
	case []any:
		return append(typed, raw)
	case nil:
		return []any{raw}
	default:
		return []any{typed, raw}
	}
}

func normalizeClaudeContents(request *dto.ClaudeRequest) {
	if request == nil {
		return
	}
	for index := range request.Messages {
		blocks, ok := request.Messages[index].Content.([]dto.ClaudeMediaMessage)
		if !ok {
			continue
		}
		encoded, err := kitutil.Marshal(blocks)
		if err != nil {
			continue
		}
		var generic []any
		if kitutil.Unmarshal(encoded, &generic) == nil {
			request.Messages[index].Content = generic
		}
	}
}

func removeClaudeReasoningText(state State, request *dto.ClaudeRequest) {
	if request == nil {
		return
	}
	reasoning := make(map[string]struct{})
	for _, turn := range state.Turns {
		for _, part := range turn.Parts {
			if part.Kind == PartVisibleReasoning && part.Text != "" {
				reasoning[part.Text] = struct{}{}
			}
		}
	}
	if len(reasoning) == 0 {
		return
	}
	for index := range request.Messages {
		items, ok := request.Messages[index].Content.([]any)
		if !ok {
			continue
		}
		filtered := make([]any, 0, len(items))
		for _, raw := range items {
			item, ok := raw.(map[string]any)
			if ok && stringValue(item["type"]) == "text" {
				if _, exists := reasoning[stringValue(item["text"])]; exists {
					continue
				}
			}
			filtered = append(filtered, raw)
		}
		request.Messages[index].Content = filtered
	}
}

func (s State) projectOpenAIChatDirect(model string) (dto.GeneralOpenAIRequest, error) {
	if err := s.Validate(); err != nil {
		return dto.GeneralOpenAIRequest{}, err
	}
	if err := s.ensurePortableProjection(); err != nil {
		return dto.GeneralOpenAIRequest{}, err
	}
	req := dto.GeneralOpenAIRequest{Model: model, ReasoningEffort: s.Thinking.ResolvedEffort}
	if req.ReasoningEffort == "" {
		req.ReasoningEffort = s.Thinking.RequestedEffort
	}
	if s.Thinking.Mode == "disabled" {
		req.ReasoningEffort = "none"
	}
	if instructions := joinParts(s.Instructions); instructions != "" {
		req.Messages = append(req.Messages, dto.Message{Role: "system", Content: instructions})
	}
	for _, turn := range s.Turns {
		msg := dto.Message{Role: turn.Role}
		var text []string
		var reasoning []string
		var refusal *string
		for _, part := range turn.Parts {
			switch part.Kind {
			case PartText:
				text = append(text, part.Text)
			case PartVisibleReasoning:
				reasoning = append(reasoning, part.Text)
			case PartRefusal:
				value := part.Text
				refusal = &value
			case PartToolCallBatch:
				calls, err := rawToolCalls(part)
				if err != nil {
					return dto.GeneralOpenAIRequest{}, err
				}
				chatCalls, err := openAIChatToolCalls(calls)
				if err != nil {
					return dto.GeneralOpenAIRequest{}, err
				}
				msg.ToolCalls, err = kitutil.Marshal(chatCalls)
				if err != nil {
					return dto.GeneralOpenAIRequest{}, err
				}
			case PartToolResult:
				msg.ToolCallId = part.CallID
				msg.Content = part.Result
			}
		}
		if len(text) > 0 && msg.Content == nil {
			msg.Content = strings.Join(text, "")
		}
		if len(reasoning) > 0 {
			value := strings.Join(reasoning, "")
			msg.ReasoningContent = &value
		}
		msg.Refusal = refusal
		if msg.Content != nil || msg.ReasoningContent != nil || msg.Refusal != nil || len(msg.ToolCalls) > 0 {
			req.Messages = append(req.Messages, msg)
		}
	}
	for _, tool := range s.Tools {
		req.Tools = append(req.Tools, dto.ToolCallRequest{Type: "function", Function: dto.FunctionRequest{Name: tool.Name, Description: tool.Description, Parameters: tool.Parameters}})
	}
	return req, nil
}

func (s State) projectOpenAIResponsesDirect(model string, maxOutput uint) (dto.OpenAIResponsesRequest, error) {
	if err := s.Validate(); err != nil {
		return dto.OpenAIResponsesRequest{}, err
	}
	if err := s.ensurePortableProjection(); err != nil {
		return dto.OpenAIResponsesRequest{}, err
	}
	req := dto.OpenAIResponsesRequest{Model: model}
	if maxOutput > 0 {
		req.MaxOutputTokens = &maxOutput
	}
	if len(s.Instructions) > 0 {
		req.Instructions, _ = kitutil.Marshal(joinParts(s.Instructions))
	}
	if len(s.Tools) > 0 {
		tools := make([]map[string]any, 0, len(s.Tools))
		for _, tool := range s.Tools {
			tools = append(tools, map[string]any{"type": "function", "name": tool.Name, "description": tool.Description, "parameters": tool.Parameters})
		}
		req.Tools, _ = kitutil.Marshal(tools)
	}
	effort := s.Thinking.ResolvedEffort
	if effort == "" {
		effort = s.Thinking.RequestedEffort
	}
	if effort != "" || s.Thinking.Mode == "disabled" {
		req.Reasoning = &dto.Reasoning{Effort: effort}
	}
	var input []map[string]any
	for turnIndex, turn := range s.Turns {
		for partIndex, part := range turn.Parts {
			if artifact := s.artifactAt("openai", "responses", turnIndex, partIndex); artifact != nil {
				var replay map[string]any
				if err := kitutil.Unmarshal(artifact.RawPayload, &replay); err != nil {
					return dto.OpenAIResponsesRequest{}, fmt.Errorf("decode OpenAI artifact: %w", err)
				}
				input = append(input, replay)
				continue
			}
			switch part.Kind {
			case PartText:
				input = append(input, map[string]any{"type": "message", "role": turn.Role, "content": part.Text})
			case PartRefusal:
				input = append(input, map[string]any{"type": "message", "role": turn.Role, "content": []map[string]any{{"type": "refusal", "refusal": part.Text}}})
			case PartToolCallBatch:
				calls, err := rawToolCalls(part)
				if err != nil {
					return dto.OpenAIResponsesRequest{}, err
				}
				for _, call := range calls {
					arguments, err := responsesArguments(callArguments(call))
					if err != nil {
						return dto.OpenAIResponsesRequest{}, err
					}
					input = append(input, map[string]any{"type": "function_call", "call_id": callID(call), "name": callName(call), "arguments": arguments})
				}
			case PartToolResult:
				input = append(input, map[string]any{"type": "function_call_output", "call_id": part.CallID, "output": part.Result})
			}
		}
	}
	req.Input, _ = kitutil.Marshal(input)
	return req, nil
}

func (s State) projectClaudeDirect(model string, maxTokens uint) (dto.ClaudeRequest, error) {
	if err := s.Validate(); err != nil {
		return dto.ClaudeRequest{}, err
	}
	if err := s.ensurePortableProjection(); err != nil {
		return dto.ClaudeRequest{}, err
	}
	req := dto.ClaudeRequest{Model: model, MaxTokens: &maxTokens}
	if len(s.Instructions) > 0 {
		req.System = joinParts(s.Instructions)
	}
	if s.Thinking.Mode == "disabled" {
		req.Thinking = &dto.Thinking{Type: "disabled"}
	} else if s.Thinking.Mode == "enabled" {
		req.Thinking = &dto.Thinking{Type: "adaptive"}
	}
	effort := s.Thinking.ResolvedEffort
	if effort == "" {
		effort = s.Thinking.RequestedEffort
	}
	if effort != "" && effort != "none" {
		req.OutputConfig, _ = kitutil.Marshal(map[string]any{"effort": effort})
	}
	for turnIndex, turn := range s.Turns {
		var content []any
		for partIndex, part := range turn.Parts {
			if artifact := s.artifactAt("anthropic", "messages", turnIndex, partIndex); artifact != nil {
				var replay map[string]any
				if err := kitutil.Unmarshal(artifact.RawPayload, &replay); err != nil {
					return dto.ClaudeRequest{}, fmt.Errorf("decode Anthropic artifact: %w", err)
				}
				content = append(content, replay)
				continue
			}
			switch part.Kind {
			case PartText:
				content = append(content, map[string]any{"type": "text", "text": part.Text})
			case PartRefusal:
				// Anthropic Messages has no refusal content block. Preserve the
				// refusal text as an ordinary assistant text block; the canonical
				// state remains the authority for refusal classification.
				content = append(content, map[string]any{"type": "text", "text": part.Text})
			case PartToolCallBatch:
				calls, err := rawToolCalls(part)
				if err != nil {
					return dto.ClaudeRequest{}, err
				}
				for _, call := range calls {
					arguments, err := claudeArguments(callArguments(call))
					if err != nil {
						return dto.ClaudeRequest{}, err
					}
					content = append(content, map[string]any{"type": "tool_use", "id": callID(call), "name": callName(call), "input": arguments})
				}
			case PartToolResult:
				content = append(content, map[string]any{"type": "tool_result", "tool_use_id": part.CallID, "content": part.Result})
			}
		}
		if len(content) == 0 {
			continue
		}
		req.Messages = append(req.Messages, dto.ClaudeMessage{Role: turn.Role, Content: content})
	}
	tools := make([]dto.Tool, 0, len(s.Tools))
	for _, tool := range s.Tools {
		tools = append(tools, dto.Tool{Name: tool.Name, Description: tool.Description, InputSchema: tool.Parameters})
	}
	if len(tools) > 0 {
		req.Tools = tools
	}
	return req, nil
}

func (s State) artifactAt(provider, protocol string, turnIndex, partIndex int) *Artifact {
	for i := range s.Artifacts {
		artifact := &s.Artifacts[i]
		if artifact.Provider == provider && artifact.Protocol == protocol && artifact.TurnIndex == turnIndex && artifact.PartIndex == partIndex && artifact.Lifecycle == "complete" {
			return artifact
		}
	}
	return nil
}

func (s State) ensurePortableProjection() error {
	if !s.PortableProjectionReady() {
		return fmt.Errorf("canonical state contains non-portable parts")
	}
	return nil
}

func rawToolCalls(part Part) ([]map[string]any, error) {
	if value, ok := part.Raw["tool_calls"]; ok {
		if encoded, ok := value.(string); ok {
			var calls []map[string]any
			if err := kitutil.Unmarshal([]byte(encoded), &calls); err != nil {
				return nil, fmt.Errorf("decode canonical tool calls: %w", err)
			}
			return canonicalToolCalls(calls), nil
		}
		var calls []map[string]any
		b, err := kitutil.Marshal(value)
		if err != nil {
			return nil, err
		}
		if err = kitutil.Unmarshal(b, &calls); err != nil {
			return nil, err
		}
		return canonicalToolCalls(calls), nil
	}
	if part.Name != "" {
		return []map[string]any{{"id": part.CallID, "name": part.Name, "arguments": part.Arguments}}, nil
	}
	return nil, fmt.Errorf("canonical tool call has no portable payload")
}

func canonicalToolCalls(calls []map[string]any) []map[string]any {
	canonical := make([]map[string]any, 0, len(calls))
	for _, call := range calls {
		canonical = append(canonical, map[string]any{"id": callID(call), "name": callName(call), "arguments": callArguments(call)})
	}
	return canonical
}

func openAIChatToolCalls(calls []map[string]any) ([]map[string]any, error) {
	result := make([]map[string]any, 0, len(calls))
	for _, call := range calls {
		arguments, err := responsesArguments(callArguments(call))
		if err != nil {
			return nil, err
		}
		result = append(result, map[string]any{"id": callID(call), "type": "function", "function": map[string]any{"name": callName(call), "arguments": arguments}})
	}
	return result, nil
}

func callID(call map[string]any) string {
	if id, ok := call["id"].(string); ok {
		return id
	}
	if id, ok := call["call_id"].(string); ok {
		return id
	}
	return ""
}
func callName(call map[string]any) string {
	if fn, ok := call["function"].(map[string]any); ok {
		if name, ok := fn["name"].(string); ok {
			return name
		}
	}
	if name, ok := call["name"].(string); ok {
		return name
	}
	return ""
}
func callArguments(call map[string]any) any {
	if fn, ok := call["function"].(map[string]any); ok {
		if args, ok := fn["arguments"]; ok {
			return args
		}
	}
	return call["arguments"]
}

func claudeArguments(value any) (any, error) {
	encoded, ok := value.(string)
	if !ok {
		return value, nil
	}
	var arguments map[string]any
	if err := kitutil.Unmarshal([]byte(encoded), &arguments); err != nil {
		return nil, fmt.Errorf("decode tool arguments for anthropic: %w", err)
	}
	return arguments, nil
}

func responsesArguments(value any) (string, error) {
	if encoded, ok := value.(string); ok {
		return encoded, nil
	}
	encoded, err := kitutil.Marshal(value)
	if err != nil {
		return "", fmt.Errorf("encode tool arguments for responses: %w", err)
	}
	return string(encoded), nil
}
func joinParts(parts []Part) string {
	values := make([]string, 0, len(parts))
	for _, part := range parts {
		if part.Text != "" {
			values = append(values, part.Text)
		}
	}
	return strings.Join(values, "\n")
}
