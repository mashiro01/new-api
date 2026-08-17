package canonical

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/QuantumNous/new-api/relaykit/dto"
	kitutil "github.com/QuantumNous/new-api/relaykit/relayconvert/kitutil"
)

const SchemaVersion = "canonical-v1"

const (
	PartInstructions     = "instructions"
	PartText             = "text"
	PartMedia            = "media"
	PartVisibleReasoning = "visible_reasoning"
	PartToolDefinitions  = "tool_definitions"
	PartToolCallBatch    = "tool_call_batch"
	PartToolResult       = "tool_result"
	PartBuiltinCall      = "builtin_call"
	PartRefusal          = "refusal"
	PartError            = "error"
	PartUsage            = "usage"
)

// MediaPart is the protocol-neutral representation of an input media block.
// URL/Data/FileID are intentionally separate so a projection can fail closed
// when its target requires a resolvable source (for example Claude documents).
type MediaPart struct {
	Type     string         `json:"type"`
	URL      string         `json:"url,omitempty"`
	MIMEType string         `json:"mime_type,omitempty"`
	Detail   string         `json:"detail,omitempty"`
	Data     string         `json:"data,omitempty"`
	Filename string         `json:"filename,omitempty"`
	FileID   string         `json:"file_id,omitempty"`
	Format   string         `json:"format,omitempty"`
	Raw      map[string]any `json:"raw,omitempty"`
}

// BuiltinCall keeps a Responses-native built-in item opaque while retaining
// its type for route eligibility checks. It must only be replayed on the exact
// Responses provider branch; other protocols have no implicit mapping.
type BuiltinCall struct {
	Provider string         `json:"provider,omitempty"`
	Type     string         `json:"type"`
	Raw      map[string]any `json:"raw"`
}

// Part is the portable portion of a protocol item. Provider-only bytes belong
// in Artifact and are never projected to another provider as reasoning.
type Part struct {
	Kind      string         `json:"kind"`
	Role      string         `json:"role,omitempty"`
	Text      string         `json:"text,omitempty"`
	Media     *MediaPart     `json:"media,omitempty"`
	Builtin   *BuiltinCall   `json:"builtin,omitempty"`
	CallID    string         `json:"call_id,omitempty"`
	Name      string         `json:"name,omitempty"`
	Arguments map[string]any `json:"arguments,omitempty"`
	Result    any            `json:"result,omitempty"`
	Raw       map[string]any `json:"raw,omitempty"`
}

type Turn struct {
	Role  string `json:"role"`
	Parts []Part `json:"parts"`
}

type ToolDefinition struct {
	Name        string         `json:"name"`
	Description string         `json:"description,omitempty"`
	Parameters  map[string]any `json:"parameters,omitempty"`
	Type        string         `json:"type,omitempty"`
	Provider    string         `json:"provider,omitempty"`
	Raw         map[string]any `json:"raw,omitempty"`
}

type ThinkingIntent struct {
	Mode            string `json:"mode,omitempty"`
	RequestedEffort string `json:"requested_effort,omitempty"`
	ResolvedEffort  string `json:"resolved_effort,omitempty"`
}

type Artifact struct {
	Provider       string          `json:"provider"`
	Profile        string          `json:"profile,omitempty"`
	Protocol       string          `json:"protocol,omitempty"`
	AdapterVersion string          `json:"adapter_version,omitempty"`
	TurnIndex      int             `json:"turn_index"`
	PartIndex      int             `json:"part_index"`
	SourceID       string          `json:"source_id,omitempty"`
	RawPayload     json.RawMessage `json:"raw_payload,omitempty"`
	Lifecycle      string          `json:"lifecycle,omitempty"`
	Payload        map[string]any  `json:"payload,omitempty"`
}

type State struct {
	SchemaVersion string           `json:"schema_version"`
	Instructions  []Part           `json:"instructions,omitempty"`
	Turns         []Turn           `json:"turns"`
	Tools         []ToolDefinition `json:"tools,omitempty"`
	Thinking      ThinkingIntent   `json:"thinking,omitempty"`
	Artifacts     []Artifact       `json:"artifacts,omitempty"`
	Revision      string           `json:"revision,omitempty"`
}

func New() State { return State{SchemaVersion: SchemaVersion} }

func Parse(request any) (State, error) {
	switch value := request.(type) {
	case *dto.GeneralOpenAIRequest:
		return parseOpenAIChat(value)
	case *dto.OpenAIResponsesRequest:
		return parseOpenAIResponses(value)
	case *dto.OpenAIResponsesCompactionRequest:
		if value == nil {
			return State{}, fmt.Errorf("openai responses compaction request is nil")
		}
		// The compact endpoint carries the same portable input envelope as a
		// Responses request. Keep canonicalization shared so auto routing can
		// validate and continue the request before it reaches the provider.
		return parseOpenAIResponses(&dto.OpenAIResponsesRequest{
			Input:                value.Input,
			Instructions:         value.Instructions,
			Tools:                value.Tools,
			ParallelToolCalls:    value.ParallelToolCalls,
			Reasoning:            value.Reasoning,
			PreviousResponseID:   value.PreviousResponseID,
			ServiceTier:          value.ServiceTier,
			PromptCacheKey:       value.PromptCacheKey,
			PromptCacheOptions:   value.PromptCacheOptions,
			PromptCacheRetention: value.PromptCacheRetention,
		})
	case *dto.ClaudeRequest:
		return parseClaude(value)
	default:
		return State{}, fmt.Errorf("unsupported canonical request type %T", request)
	}
}

func (s *State) Finalize() error {
	if err := s.Validate(); err != nil {
		return err
	}
	b, err := kitutil.Marshal(struct {
		SchemaVersion string           `json:"schema_version"`
		Instructions  []Part           `json:"instructions,omitempty"`
		Turns         []Turn           `json:"turns"`
		Tools         []ToolDefinition `json:"tools,omitempty"`
		Thinking      ThinkingIntent   `json:"thinking,omitempty"`
	}{s.SchemaVersion, s.Instructions, s.Turns, s.Tools, s.Thinking})
	if err != nil {
		return err
	}
	digest := sha256.Sum256(b)
	s.Revision = hex.EncodeToString(digest[:])
	return nil
}

func (s State) Validate() error {
	if s.SchemaVersion != SchemaVersion {
		return fmt.Errorf("unsupported canonical schema %q", s.SchemaVersion)
	}
	for i, turn := range s.Turns {
		if strings.TrimSpace(turn.Role) == "" {
			return fmt.Errorf("turn %d has empty role", i)
		}
		if len(turn.Parts) == 0 {
			return fmt.Errorf("turn %d has no parts", i)
		}
		for j, part := range turn.Parts {
			if strings.TrimSpace(part.Kind) == "" {
				return fmt.Errorf("turn %d part %d has empty kind", i, j)
			}
			if part.Kind == PartMedia {
				if err := validateMediaPart(part.Media); err != nil {
					return fmt.Errorf("turn %d part %d: %w", i, j, err)
				}
			}
			if part.Kind == PartBuiltinCall {
				if (part.Builtin == nil || part.Builtin.Type == "" || len(part.Builtin.Raw) == 0) &&
					(stringValue(part.Raw["type"]) == "" || len(part.Raw) == 0) {
					return fmt.Errorf("turn %d part %d has incomplete built-in call", i, j)
				}
			}
			if part.Kind == PartToolCallBatch && part.CallID == "" && len(part.Arguments) == 0 && len(part.Raw) == 0 {
				return fmt.Errorf("turn %d part %d has empty tool call", i, j)
			}
			if part.Kind == PartRefusal && strings.TrimSpace(part.Text) == "" {
				return fmt.Errorf("turn %d part %d has empty refusal", i, j)
			}
		}
	}
	return nil
}

func (s State) PortableProjectionReady() bool {
	for _, turn := range s.Turns {
		for _, part := range turn.Parts {
			if !portableTurnPartKind(part.Kind) {
				return false
			}
		}
	}
	return true
}

func portableTurnPartKind(kind string) bool {
	switch kind {
	case PartText, PartMedia, PartVisibleReasoning, PartToolCallBatch, PartToolResult, PartBuiltinCall, PartRefusal:
		return true
	default:
		return false
	}
}

func parseOpenAIChat(req *dto.GeneralOpenAIRequest) (State, error) {
	if req == nil {
		return State{}, fmt.Errorf("openai chat request is nil")
	}
	s := New()
	thinking, err := parseThinkingIntent(req.ReasoningEffort, req.THINKING, req.EnableThinking)
	if err != nil {
		return State{}, fmt.Errorf("openai chat thinking intent: %w", err)
	}
	s.Thinking = thinking
	for messageIndex, message := range req.Messages {
		turn := Turn{Role: message.Role}
		// Tool-result messages carry their payload in Content, but must not also
		// become an ordinary text part or the Responses envelope emits a second
		// tool turn for the same result.
		if message.Content != nil && message.ToolCallId == "" {
			parts, err := chatContentParts(message.Role, message.Content)
			if err != nil {
				return State{}, fmt.Errorf("openai chat message %d content: %w", messageIndex, err)
			}
			turn.Parts = append(turn.Parts, parts...)
		}
		if reasoning := message.GetReasoningContent(); reasoning != "" {
			turn.Parts = append(turn.Parts, Part{Kind: PartVisibleReasoning, Role: message.Role, Text: reasoning})
		}
		if message.Refusal != nil && strings.TrimSpace(*message.Refusal) != "" {
			turn.Parts = append(turn.Parts, Part{Kind: PartRefusal, Role: message.Role, Text: *message.Refusal})
		}
		if len(message.ToolCalls) > 0 {
			var calls []map[string]any
			if err := kitutil.Unmarshal(message.ToolCalls, &calls); err != nil {
				return State{}, fmt.Errorf("openai chat message %d tool calls: %w", messageIndex, err)
			}
			turn.Parts = append(turn.Parts, Part{Kind: PartToolCallBatch, Role: message.Role, Raw: map[string]any{"tool_calls": calls}})
		}
		if message.ToolCallId != "" {
			turn.Parts = append(turn.Parts, Part{Kind: PartToolResult, Role: message.Role, CallID: message.ToolCallId, Result: message.Content})
		}
		if len(turn.Parts) > 0 {
			s.Turns = append(s.Turns, turn)
		}
	}
	for _, tool := range req.Tools {
		s.Tools = append(s.Tools, ToolDefinition{Name: tool.Function.Name, Description: tool.Function.Description, Parameters: asMap(tool.Function.Parameters), Type: "function", Provider: "openai"})
	}
	return finalize(&s)
}

func parseOpenAIResponses(req *dto.OpenAIResponsesRequest) (State, error) {
	if req == nil {
		return State{}, fmt.Errorf("openai responses request is nil")
	}
	s := New()
	if req.Instructions != nil {
		s.Instructions = append(s.Instructions, Part{Kind: PartInstructions, Text: rawString(req.Instructions)})
	}
	effort := ""
	if req.Reasoning != nil {
		effort = req.Reasoning.Effort
	}
	thinking, err := parseThinkingIntent(effort, nil, req.EnableThinking)
	if err != nil {
		return State{}, fmt.Errorf("openai responses thinking intent: %w", err)
	}
	s.Thinking = thinking
	if len(req.Tools) > 0 {
		var tools []map[string]any
		if err := kitutil.Unmarshal(req.Tools, &tools); err != nil {
			return State{}, fmt.Errorf("decode responses tools: %w", err)
		}
		for _, tool := range tools {
			toolType := stringValue(tool["type"])
			if toolType == "" {
				toolType = "function"
			}
			definition := ToolDefinition{
				Name:        stringValue(tool["name"]),
				Description: stringValue(tool["description"]),
				Parameters:  asMap(tool["parameters"]),
				Type:        toolType,
				Provider:    "openai",
			}
			if toolType != "function" || definition.Name == "" {
				definition.Raw = cloneMap(tool)
			}
			s.Tools = append(s.Tools, definition)
		}
	}
	if len(req.Input) > 0 {
		var input any
		if err := kitutil.Unmarshal(req.Input, &input); err != nil {
			return State{}, fmt.Errorf("decode responses input: %w", err)
		}
		if text, ok := input.(string); ok {
			s.Turns = append(s.Turns, Turn{Role: "user", Parts: []Part{{Kind: PartText, Role: "user", Text: text}}})
		} else if items, ok := input.([]any); ok {
			for itemIndex, raw := range items {
				item, ok := raw.(map[string]any)
				if !ok {
					return State{}, fmt.Errorf("responses input item %d is not an object", itemIndex)
				}
				if err := appendResponsesItem(&s, item); err != nil {
					return State{}, fmt.Errorf("responses input item %d: %w", itemIndex, err)
				}
			}
		} else {
			return State{}, fmt.Errorf("responses input must be a string or array")
		}
	}
	return finalize(&s)
}

func appendResponsesItem(s *State, item map[string]any) error {
	kind := stringValue(item["type"])
	if kind == "" && stringValue(item["role"]) != "" {
		kind = "message"
	}
	if isResponsesBuiltinType(kind) {
		role := stringValue(item["role"])
		if role == "" {
			role = "assistant"
		}
		part := Part{
			Kind:    PartBuiltinCall,
			Role:    role,
			CallID:  firstString(item, "call_id", "id"),
			Name:    stringValue(item["name"]),
			Raw:     cloneMap(item),
			Builtin: &BuiltinCall{Provider: "openai", Type: kind, Raw: cloneMap(item)},
		}
		appendPartToRole(s, role, part)
		return nil
	}
	switch kind {
	case "message":
		role := stringValue(item["role"])
		if role == "" {
			role = "user"
		}
		parts, err := responsesMessageParts(role, item["content"])
		if err != nil {
			return err
		}
		if len(parts) > 0 {
			s.Turns = append(s.Turns, Turn{Role: role, Parts: parts})
		}
	case "function_call", "custom_tool_call":
		part := Part{Kind: PartToolCallBatch, Role: "assistant", CallID: firstString(item, "call_id", "id"), Name: stringValue(item["name"]), Raw: map[string]any{"tool_calls": []map[string]any{item}}}
		if arguments, ok := item["arguments"].(map[string]any); ok {
			part.Arguments = arguments
		} else if arguments, ok := item["input"].(map[string]any); ok {
			part.Arguments = arguments
		} else if encoded, ok := item["arguments"].(string); ok && encoded != "" {
			var arguments map[string]any
			if err := kitutil.Unmarshal([]byte(encoded), &arguments); err == nil {
				part.Arguments = arguments
			}
		}
		appendPartToRole(s, "assistant", part)
	case "function_call_output":
		s.Turns = append(s.Turns, Turn{Role: "tool", Parts: []Part{{Kind: PartToolResult, Role: "tool", CallID: firstString(item, "call_id", "id"), Result: item["output"]}}})
	case "custom_tool_call_output":
		s.Turns = append(s.Turns, Turn{Role: "tool", Parts: []Part{{Kind: PartToolResult, Role: "tool", CallID: firstString(item, "call_id", "id"), Result: item["output"], Raw: cloneMap(item)}}})
	case "reasoning":
		part := Part{Kind: PartVisibleReasoning, Role: "assistant", Text: responsesReasoningText(item), Raw: item}
		appendPartToRole(s, "assistant", part)
		if item["encrypted_content"] != nil {
			payload, err := kitutil.Marshal(item)
			if err != nil {
				return err
			}
			s.Artifacts = append(s.Artifacts, Artifact{Provider: "openai", Protocol: "responses", TurnIndex: len(s.Turns) - 1, PartIndex: len(s.Turns[len(s.Turns)-1].Parts) - 1, SourceID: stringValue(item["id"]), RawPayload: payload, Lifecycle: "complete", Payload: item})
		}
	case "refusal":
		s.Turns = append(s.Turns, Turn{Role: "assistant", Parts: []Part{{Kind: PartRefusal, Role: "assistant", Text: firstString(item, "refusal", "text"), Raw: item}}})
	default:
		return fmt.Errorf("unsupported responses item type %q", kind)
	}
	return nil
}

func responsesMessageParts(role string, content any) ([]Part, error) {
	if content == nil {
		return nil, nil
	}
	if text, ok := content.(string); ok {
		return []Part{{Kind: PartText, Role: role, Text: text}}, nil
	}
	items, ok := content.([]any)
	if !ok {
		return nil, fmt.Errorf("message content must be string or array")
	}
	parts := make([]Part, 0, len(items))
	for _, raw := range items {
		item, ok := raw.(map[string]any)
		if !ok {
			return nil, fmt.Errorf("message content item is not an object")
		}
		switch kind := stringValue(item["type"]); kind {
		case "input_text", "output_text", "text":
			parts = append(parts, Part{Kind: PartText, Role: role, Text: stringValue(item["text"]), Raw: item})
		case "refusal":
			parts = append(parts, Part{Kind: PartRefusal, Role: role, Text: firstString(item, "refusal", "text"), Raw: item})
		case "input_image", "input_file", "input_audio", "input_video":
			media, err := responsesMediaPart(item)
			if err != nil {
				return nil, err
			}
			parts = append(parts, Part{Kind: PartMedia, Role: role, Media: media, Raw: cloneMap(item)})
		default:
			return nil, fmt.Errorf("unsupported responses content part type %q", kind)
		}
	}
	return parts, nil
}

func appendPartToRole(s *State, role string, part Part) {
	if len(s.Turns) > 0 && s.Turns[len(s.Turns)-1].Role == role {
		s.Turns[len(s.Turns)-1].Parts = append(s.Turns[len(s.Turns)-1].Parts, part)
		return
	}
	s.Turns = append(s.Turns, Turn{Role: role, Parts: []Part{part}})
}

func responsesReasoningText(item map[string]any) string {
	for _, key := range []string{"summary", "content"} {
		items, ok := item[key].([]any)
		if !ok {
			continue
		}
		var text []string
		for _, raw := range items {
			if value, ok := raw.(map[string]any); ok {
				if part := firstString(value, "text", "summary_text"); part != "" {
					text = append(text, part)
				}
			}
		}
		if len(text) > 0 {
			return strings.Join(text, "")
		}
	}
	return ""
}

func parseClaude(req *dto.ClaudeRequest) (State, error) {
	if req == nil {
		return State{}, fmt.Errorf("claude request is nil")
	}
	s := New()
	if req.System != nil {
		instructions, err := claudeContentParts("system", req.System)
		if err != nil {
			return State{}, fmt.Errorf("claude system content: %w", err)
		}
		for _, part := range instructions {
			if part.Kind == PartText {
				s.Instructions = append(s.Instructions, Part{Kind: PartInstructions, Text: part.Text, Raw: part.Raw})
				continue
			}
			return State{}, fmt.Errorf("claude system content type %q is not portable", part.Kind)
		}
	}
	if req.Thinking != nil {
		s.Thinking.Mode = normalizedThinkingMode(req.Thinking.Type)
		s.Thinking.RequestedEffort = strings.ToLower(strings.TrimSpace(req.GetEfforts()))
	}
	if req.Tools != nil {
		tools, err := parseClaudeTools(req.Tools)
		if err != nil {
			return State{}, err
		}
		s.Tools = append(s.Tools, tools...)
	}
	for messageIndex, message := range req.Messages {
		turn := Turn{Role: message.Role}
		parts, err := claudeContentParts(message.Role, message.Content)
		if err != nil {
			return State{}, fmt.Errorf("claude message %d content: %w", messageIndex, err)
		}
		for _, part := range parts {
			turn.Parts = append(turn.Parts, part)
			if part.Raw != nil && providerArtifact(part.Raw) {
				payload, err := kitutil.Marshal(part.Raw)
				if err != nil {
					return State{}, fmt.Errorf("encode Claude artifact: %w", err)
				}
				s.Artifacts = append(s.Artifacts, Artifact{Provider: "anthropic", Protocol: "messages", TurnIndex: len(s.Turns), PartIndex: len(turn.Parts) - 1, SourceID: part.CallID, RawPayload: payload, Lifecycle: "complete", Payload: cloneMap(part.Raw)})
			}
		}
		if len(turn.Parts) > 0 {
			s.Turns = append(s.Turns, turn)
		}
	}
	return finalize(&s)
}

func providerArtifact(value map[string]any) bool {
	for _, key := range []string{"signature", "encrypted_content", "thought_signature", "container_id", "server_tool_use"} {
		if value[key] != nil {
			return true
		}
	}
	return false
}

func claudePart(role string, value map[string]any) (Part, error) {
	p := Part{Kind: fmt.Sprint(value["type"]), Role: role, Raw: cloneMap(value)}
	if text, ok := value["text"].(string); ok {
		p.Text = text
	}
	if refusal, ok := value["refusal"].(string); ok {
		p.Kind, p.Text = PartRefusal, refusal
	}
	if thinking, ok := value["thinking"].(string); ok {
		p.Kind, p.Text = PartVisibleReasoning, thinking
	}
	if id, ok := value["id"].(string); ok {
		p.CallID = id
	}
	if id, ok := value["tool_use_id"].(string); ok {
		p.CallID = id
	}
	if name, ok := value["name"].(string); ok {
		p.Name = name
	}
	if input, ok := value["input"].(map[string]any); ok {
		p.Kind, p.Arguments = PartToolCallBatch, input
	}
	if p.Kind == "tool_result" {
		p.Kind = PartToolResult
		p.Result = value["content"]
	}
	if p.Kind == "image" || p.Kind == "document" || p.Kind == "audio" || p.Kind == "video" {
		media, err := claudeMediaPart(value)
		if err != nil {
			return Part{}, err
		}
		p.Kind, p.Media = PartMedia, media
	}
	if p.Kind == "server_tool_use" || p.Kind == "server_tool_result" || isClaudeBuiltinType(p.Kind) {
		p.Kind = PartBuiltinCall
		p.Builtin = &BuiltinCall{Provider: "anthropic", Type: stringValue(value["type"]), Raw: cloneMap(value)}
	}
	if !portableTurnPartKind(p.Kind) {
		return Part{}, fmt.Errorf("content type %q is not portable", p.Kind)
	}
	return p, nil
}

func chatContentParts(role string, content any) ([]Part, error) {
	if content == nil {
		return nil, nil
	}
	if text, ok := content.(string); ok {
		if text == "" {
			return nil, nil
		}
		return []Part{{Kind: PartText, Role: role, Text: text}}, nil
	}

	var items []any
	switch typed := content.(type) {
	case []any:
		items = typed
	case []dto.MediaContent:
		items = make([]any, 0, len(typed))
		for _, item := range typed {
			items = append(items, item)
		}
	case []map[string]any:
		items = make([]any, 0, len(typed))
		for _, item := range typed {
			items = append(items, item)
		}
	default:
		return nil, fmt.Errorf("content must be string or typed array")
	}

	parts := make([]Part, 0, len(items))
	for index, raw := range items {
		var item map[string]any
		switch value := raw.(type) {
		case map[string]any:
			item = value
		case dto.MediaContent:
			encoded, err := kitutil.Marshal(value)
			if err != nil {
				return nil, fmt.Errorf("content item %d: %w", index, err)
			}
			if err := kitutil.Unmarshal(encoded, &item); err != nil {
				return nil, fmt.Errorf("content item %d: %w", index, err)
			}
		default:
			return nil, fmt.Errorf("content item %d is not an object", index)
		}
		kind := stringValue(item["type"])
		switch kind {
		case dto.ContentTypeText:
			text, ok := item["text"].(string)
			if !ok {
				return nil, fmt.Errorf("content item %d text is not a string", index)
			}
			parts = append(parts, Part{Kind: PartText, Role: role, Text: text, Raw: cloneMap(item)})
		case dto.ContentTypeImageURL, dto.ContentTypeInputAudio, dto.ContentTypeFile, dto.ContentTypeVideoUrl:
			media, err := chatMediaPart(item)
			if err != nil {
				return nil, fmt.Errorf("content item %d: %w", index, err)
			}
			parts = append(parts, Part{Kind: PartMedia, Role: role, Media: media, Raw: cloneMap(item)})
		default:
			return nil, fmt.Errorf("content item %d type %q is unsupported", index, kind)
		}
	}
	return parts, nil
}

func chatMediaPart(item map[string]any) (*MediaPart, error) {
	part := &MediaPart{Raw: cloneMap(item)}
	switch stringValue(item["type"]) {
	case dto.ContentTypeImageURL:
		part.Type = "image"
		value := item["image_url"]
		switch typed := value.(type) {
		case string:
			part.URL = typed
		case map[string]any:
			part.URL = stringValue(typed["url"])
			part.Detail = stringValue(typed["detail"])
			part.MIMEType = stringValue(typed["mime_type"])
		default:
			return nil, fmt.Errorf("image_url payload is malformed")
		}
		if part.URL == "" {
			return nil, fmt.Errorf("image_url is missing url")
		}
	case dto.ContentTypeInputAudio:
		part.Type = "audio"
		payload, ok := item["input_audio"].(map[string]any)
		if !ok {
			return nil, fmt.Errorf("input_audio payload is malformed")
		}
		part.Data, part.Format = stringValue(payload["data"]), stringValue(payload["format"])
		if part.Data == "" || part.Format == "" {
			return nil, fmt.Errorf("input_audio payload is incomplete")
		}
	case dto.ContentTypeFile:
		part.Type = "file"
		payload, ok := item["file"].(map[string]any)
		if !ok {
			payload = item
		}
		part.FileID = stringValue(payload["file_id"])
		part.Data = stringValue(payload["file_data"])
		part.Filename = firstString(payload, "filename", "file_name")
		part.URL = firstString(payload, "file_url", "url")
		if part.FileID == "" && part.Data == "" && part.Filename == "" && part.URL == "" {
			return nil, fmt.Errorf("file payload has no supported source")
		}
	case dto.ContentTypeVideoUrl:
		part.Type = "video"
		payload := item["video_url"]
		if value, ok := payload.(string); ok {
			part.URL = value
		} else if value, ok := payload.(map[string]any); ok {
			part.URL = stringValue(value["url"])
		} else {
			part.URL = stringValue(item["url"])
		}
		if part.URL == "" {
			return nil, fmt.Errorf("video_url is missing url")
		}
	default:
		return nil, fmt.Errorf("unsupported media type %q", stringValue(item["type"]))
	}
	return part, nil
}

func responsesMediaPart(item map[string]any) (*MediaPart, error) {
	part := &MediaPart{Raw: cloneMap(item)}
	switch stringValue(item["type"]) {
	case "input_image":
		part.Type = "image"
		value := item["image_url"]
		switch typed := value.(type) {
		case string:
			part.URL = typed
		case map[string]any:
			part.URL = stringValue(typed["url"])
			part.Detail = stringValue(typed["detail"])
			part.MIMEType = firstString(typed, "mime_type", "media_type")
		default:
			part.URL = stringValue(item["url"])
		}
		part.Detail = firstString(item, "detail")
		if part.URL == "" {
			return nil, fmt.Errorf("input_image is missing image_url")
		}
	case "input_file":
		part.Type = "file"
		payload, ok := item["file"].(map[string]any)
		if !ok {
			payload = item
		}
		part.FileID = stringValue(payload["file_id"])
		part.Data = firstString(payload, "file_data", "data")
		part.Filename = firstString(payload, "filename", "file_name")
		part.URL = firstString(payload, "file_url", "url")
		part.MIMEType = firstString(payload, "mime_type", "media_type")
		if part.FileID == "" && part.Data == "" && part.Filename == "" && part.URL == "" {
			return nil, fmt.Errorf("input_file has no supported source")
		}
	case "input_audio":
		part.Type = "audio"
		payload, ok := item["input_audio"].(map[string]any)
		if !ok {
			payload = item
		}
		part.Data, part.Format = stringValue(payload["data"]), stringValue(payload["format"])
		if part.Data == "" || part.Format == "" {
			return nil, fmt.Errorf("input_audio payload is incomplete")
		}
	case "input_video":
		part.Type = "video"
		payload := item["video_url"]
		if value, ok := payload.(string); ok {
			part.URL = value
		} else if value, ok := payload.(map[string]any); ok {
			part.URL = stringValue(value["url"])
		} else {
			part.URL = stringValue(item["url"])
		}
		if part.URL == "" {
			return nil, fmt.Errorf("input_video is missing video_url")
		}
	default:
		return nil, fmt.Errorf("unsupported Responses media type %q", stringValue(item["type"]))
	}
	return part, nil
}

func claudeContentParts(role string, content any) ([]Part, error) {
	if content == nil {
		return nil, nil
	}
	if text, ok := content.(string); ok {
		if text == "" {
			return nil, nil
		}
		return []Part{{Kind: PartText, Role: role, Text: text}}, nil
	}

	var items []any
	switch typed := content.(type) {
	case []any:
		items = typed
	case []map[string]any:
		items = make([]any, 0, len(typed))
		for _, item := range typed {
			items = append(items, item)
		}
	case []dto.ClaudeMediaMessage:
		items = make([]any, 0, len(typed))
		for _, item := range typed {
			items = append(items, item)
		}
	default:
		return nil, fmt.Errorf("content is not a string or block array")
	}

	parts := make([]Part, 0, len(items))
	for index, raw := range items {
		var item map[string]any
		switch value := raw.(type) {
		case map[string]any:
			item = value
		case dto.ClaudeMediaMessage:
			encoded, err := kitutil.Marshal(value)
			if err != nil {
				return nil, fmt.Errorf("content item %d: %w", index, err)
			}
			if err := kitutil.Unmarshal(encoded, &item); err != nil {
				return nil, fmt.Errorf("content item %d: %w", index, err)
			}
		default:
			return nil, fmt.Errorf("content item %d is not an object", index)
		}
		part, err := claudePart(role, item)
		if err != nil {
			return nil, fmt.Errorf("content item %d: %w", index, err)
		}
		parts = append(parts, part)
	}
	return parts, nil
}

func claudeMediaPart(value map[string]any) (*MediaPart, error) {
	source, ok := value["source"].(map[string]any)
	if !ok {
		return nil, fmt.Errorf("%s media block is missing source", stringValue(value["type"]))
	}
	part := &MediaPart{Raw: cloneMap(value), MIMEType: firstString(source, "media_type", "mime_type"), Filename: firstString(value, "filename", "title")}
	switch stringValue(value["type"]) {
	case "image":
		part.Type = "image"
	case "document":
		part.Type = "file"
	case "audio":
		part.Type = "audio"
	case "video":
		part.Type = "video"
	default:
		return nil, fmt.Errorf("unsupported Claude media type %q", stringValue(value["type"]))
	}
	part.URL = firstString(source, "url", "file_url")
	part.Data = stringValue(source["data"])
	if part.URL == "" && part.Data == "" {
		return nil, fmt.Errorf("%s media source is empty", stringValue(value["type"]))
	}
	return part, nil
}

func parseClaudeTools(raw any) ([]ToolDefinition, error) {
	encoded, err := kitutil.Marshal(raw)
	if err != nil {
		return nil, fmt.Errorf("encode Claude tools: %w", err)
	}
	var tools []map[string]any
	if err := kitutil.Unmarshal(encoded, &tools); err != nil {
		return nil, fmt.Errorf("decode Claude tools: %w", err)
	}
	definitions := make([]ToolDefinition, 0, len(tools))
	for _, tool := range tools {
		toolType := stringValue(tool["type"])
		if toolType == "" {
			toolType = "function"
		}
		definition := ToolDefinition{
			Name:        stringValue(tool["name"]),
			Description: stringValue(tool["description"]),
			Parameters:  asMap(tool["input_schema"]),
			Type:        toolType,
			Provider:    "anthropic",
		}
		if toolType != "function" {
			definition.Raw = cloneMap(tool)
		}
		definitions = append(definitions, definition)
	}
	return definitions, nil
}

func validateMediaPart(part *MediaPart) error {
	if part == nil || part.Type == "" {
		return fmt.Errorf("media part is incomplete")
	}
	switch part.Type {
	case "image", "video":
		if part.URL == "" && part.Data == "" {
			return fmt.Errorf("%s media part has no source", part.Type)
		}
	case "audio":
		if part.Data == "" && part.URL == "" {
			return fmt.Errorf("audio media part has no source")
		}
	case "file":
		if part.FileID == "" && part.Data == "" && part.URL == "" && part.Filename == "" {
			return fmt.Errorf("file media part has no source")
		}
	default:
		return fmt.Errorf("unsupported canonical media type %q", part.Type)
	}
	return nil
}

func isResponsesBuiltinType(kind string) bool {
	switch kind {
	case "web_search_call", "computer_call", "computer_call_output", "file_search_call", "code_interpreter_call", "code_interpreter_call_output", "image_generation_call", "image_generation_call_output", "mcp_call", "mcp_list_tools", "mcp_approval_request", "mcp_approval_response", "shell_call", "shell_call_output", "local_shell_call", "local_shell_call_output", "apply_patch_call", "apply_patch_call_output":
		return true
	default:
		return false
	}
}

func isClaudeBuiltinType(kind string) bool {
	switch kind {
	case "server_tool_use", "server_tool_result", "web_search_tool_result", "computer_tool_use", "bash_code_execution_tool_result":
		return true
	default:
		return false
	}
}

func cloneMap(value map[string]any) map[string]any {
	if value == nil {
		return nil
	}
	if encoded, err := kitutil.Marshal(value); err == nil {
		var cloned map[string]any
		if kitutil.Unmarshal(encoded, &cloned) == nil {
			return cloned
		}
	}
	copyValue := make(map[string]any, len(value))
	for key, item := range value {
		copyValue[key] = item
	}
	return copyValue
}

func finalize(s *State) (State, error) {
	if err := s.Finalize(); err != nil {
		return State{}, err
	}
	if err := s.ensurePortableProjection(); err != nil {
		return State{}, err
	}
	return *s, nil
}
func thinkingMode(effort string) string {
	if strings.EqualFold(strings.TrimSpace(effort), "none") {
		return "disabled"
	}
	if strings.TrimSpace(effort) != "" {
		return "enabled"
	}
	return "auto"
}

func parseThinkingIntent(effort string, thinking, enableThinking []byte) (ThinkingIntent, error) {
	effort = strings.ToLower(strings.TrimSpace(effort))
	intent := ThinkingIntent{RequestedEffort: effort, Mode: thinkingMode(effort)}
	if rawJSONPresent(thinking) {
		var value struct {
			Type string `json:"type"`
		}
		if err := kitutil.Unmarshal(thinking, &value); err != nil {
			return ThinkingIntent{}, fmt.Errorf("decode thinking: %w", err)
		}
		intent.Mode = normalizedThinkingMode(value.Type)
		if intent.Mode == "" {
			return ThinkingIntent{}, fmt.Errorf("unsupported thinking type %q", value.Type)
		}
	} else if rawJSONPresent(enableThinking) {
		var enabled bool
		if err := kitutil.Unmarshal(enableThinking, &enabled); err != nil {
			return ThinkingIntent{}, fmt.Errorf("decode enable_thinking: %w", err)
		}
		intent.Mode = "disabled"
		if enabled {
			intent.Mode = "enabled"
		}
	}
	if intent.Mode == "disabled" {
		intent.RequestedEffort = ""
	} else if intent.Mode == "enabled" && effort == "none" {
		return ThinkingIntent{}, fmt.Errorf("thinking is enabled but reasoning effort is disabled")
	}
	return intent, nil
}

func normalizedThinkingMode(mode string) string {
	switch strings.ToLower(strings.TrimSpace(mode)) {
	case "enabled", "adaptive":
		return "enabled"
	case "disabled":
		return "disabled"
	default:
		return ""
	}
}

func rawJSONPresent(raw []byte) bool {
	return len(strings.TrimSpace(string(raw))) > 0 && kitutil.GetJsonType(raw) != "null"
}
func rawString(raw []byte) string {
	var value string
	if kitutil.Unmarshal(raw, &value) == nil {
		return value
	}
	return strings.TrimSpace(string(raw))
}
func asMap(value any) map[string]any {
	if value == nil {
		return nil
	}
	if typed, ok := value.(map[string]any); ok {
		return typed
	}
	b, err := kitutil.Marshal(value)
	if err != nil {
		return nil
	}
	var out map[string]any
	if kitutil.Unmarshal(b, &out) != nil {
		return nil
	}
	return out
}

func stringValue(value any) string {
	valueString, _ := value.(string)
	return valueString
}

func firstString(value map[string]any, keys ...string) string {
	for _, key := range keys {
		if result := stringValue(value[key]); result != "" {
			return result
		}
	}
	return ""
}
