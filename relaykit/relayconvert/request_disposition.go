package relayconvert

import (
	"encoding/json"

	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/relayconvert/convmeta"
	sharedcache "github.com/QuantumNous/new-api/relaykit/relayconvert/internal/shared/cache"
	"github.com/QuantumNous/new-api/relaykit/types"
)

type RequestFieldDispositionAction string

const (
	RequestFieldDispositionPreserve  RequestFieldDispositionAction = "preserve"
	RequestFieldDispositionTranslate RequestFieldDispositionAction = "translate"
	RequestFieldDispositionDrop      RequestFieldDispositionAction = "drop"
	RequestFieldDispositionReject    RequestFieldDispositionAction = "reject"
)

type RequestFieldDispositionReason string

const (
	RequestFieldDispositionSameWireContract            RequestFieldDispositionReason = "same_wire_contract"
	RequestFieldDispositionDocumentedEquivalent        RequestFieldDispositionReason = "documented_equivalent"
	RequestFieldDispositionNoProvenEquivalent          RequestFieldDispositionReason = "no_proven_equivalent"
	RequestFieldDispositionRequiresStatefulEmulation   RequestFieldDispositionReason = "requires_stateful_emulation"
	RequestFieldDispositionTargetCapabilityUnavailable RequestFieldDispositionReason = "target_capability_unavailable"
	RequestFieldDispositionInvalidSourceValue          RequestFieldDispositionReason = "invalid_source_value"
	RequestFieldDispositionChannelPolicy               RequestFieldDispositionReason = "channel_policy"
)

// RequestFieldDisposition records only field paths and decisions. It must never
// contain request field values because hosts may expose it in usage logs.
type RequestFieldDisposition struct {
	Path            string                        `json:"path"`
	DestinationPath string                        `json:"destination_path,omitempty"`
	Stage           string                        `json:"stage"`
	Action          RequestFieldDispositionAction `json:"action"`
	ReasonCode      RequestFieldDispositionReason `json:"reason_code"`
}

const (
	claudeTopCachePath       = "$.cache_control"
	claudeSystemCachePath    = "$.system[*].cache_control"
	claudeMessageCachePath   = "$.messages[*].content[*].cache_control"
	chatTopCachePath         = "$.cache_control"
	chatSystemBlockCachePath = "$.messages[role=system].content[*].cache_control"
	chatBlockCachePath       = "$.messages[*].content[*].cache_control"
	chatCacheKeyPath         = "$.prompt_cache_key"
	chatCacheRetentionPath   = "$.prompt_cache_retention"
	responsesCacheKeyPath    = "$.prompt_cache_key"
	responsesOptionsPath     = "$.prompt_cache_options"
	responsesRetentionPath   = "$.prompt_cache_retention"
	geminiCachedPath         = "$.cachedContent"
)

type requestCacheField struct {
	path  string
	valid bool
}

func requestFieldDispositions(
	info convmeta.Meta,
	from types.RelayFormat,
	to types.RelayFormat,
	request any,
	stage string,
) []RequestFieldDisposition {
	fields := presentRequestCacheFields(from, request)
	if len(fields) == 0 {
		return []RequestFieldDisposition{}
	}
	if stage == "" {
		stage = "native"
	}

	dispositions := make([]RequestFieldDisposition, 0, len(fields))
	for _, field := range fields {
		dispositions = append(dispositions, requestFieldDisposition(
			info,
			from,
			to,
			field,
			stage,
		))
	}
	return dispositions
}

func requestFieldDisposition(
	info convmeta.Meta,
	from types.RelayFormat,
	to types.RelayFormat,
	field requestCacheField,
	stage string,
) RequestFieldDisposition {
	disposition := RequestFieldDisposition{
		Path:  field.path,
		Stage: stage,
	}
	if from == to {
		disposition.DestinationPath = field.path
		disposition.Action = RequestFieldDispositionPreserve
		disposition.ReasonCode = RequestFieldDispositionSameWireContract
		return disposition
	}

	switch from {
	case types.RelayFormatClaude:
		return claudeCacheDisposition(info, to, field, disposition)
	case types.RelayFormatOpenAI:
		return chatCacheDisposition(to, field, disposition)
	case types.RelayFormatOpenAIResponses:
		return responsesCacheDisposition(info, to, field, disposition)
	case types.RelayFormatGemini:
		disposition.Action = RequestFieldDispositionDrop
		disposition.ReasonCode = RequestFieldDispositionRequiresStatefulEmulation
		return disposition
	default:
		disposition.Action = RequestFieldDispositionDrop
		disposition.ReasonCode = RequestFieldDispositionNoProvenEquivalent
		return disposition
	}
}

func claudeCacheDisposition(
	info convmeta.Meta,
	to types.RelayFormat,
	field requestCacheField,
	disposition RequestFieldDisposition,
) RequestFieldDisposition {
	if !field.valid {
		disposition.Action = RequestFieldDispositionDrop
		disposition.ReasonCode = RequestFieldDispositionInvalidSourceValue
		return disposition
	}
	if to == types.RelayFormatGemini {
		disposition.Action = RequestFieldDispositionDrop
		disposition.ReasonCode = RequestFieldDispositionRequiresStatefulEmulation
		return disposition
	}
	if to != types.RelayFormatOpenAI || !convmeta.OptionsOf(info).OpenRouterDialect {
		disposition.Action = RequestFieldDispositionDrop
		disposition.ReasonCode = RequestFieldDispositionNoProvenEquivalent
		return disposition
	}

	disposition.Action = RequestFieldDispositionTranslate
	disposition.ReasonCode = RequestFieldDispositionDocumentedEquivalent
	switch field.path {
	case claudeTopCachePath:
		disposition.DestinationPath = chatTopCachePath
	case claudeSystemCachePath:
		disposition.DestinationPath = chatSystemBlockCachePath
	case claudeMessageCachePath:
		disposition.DestinationPath = chatBlockCachePath
	}
	return disposition
}

func chatCacheDisposition(
	to types.RelayFormat,
	field requestCacheField,
	disposition RequestFieldDisposition,
) RequestFieldDisposition {
	if to == types.RelayFormatGemini {
		disposition.Action = RequestFieldDispositionDrop
		disposition.ReasonCode = RequestFieldDispositionRequiresStatefulEmulation
		return disposition
	}

	isControl := field.path == chatTopCachePath || field.path == chatSystemBlockCachePath || field.path == chatBlockCachePath
	if isControl && !field.valid {
		disposition.Action = RequestFieldDispositionDrop
		disposition.ReasonCode = RequestFieldDispositionInvalidSourceValue
		return disposition
	}

	switch to {
	case types.RelayFormatClaude:
		if isControl {
			disposition.Action = RequestFieldDispositionTranslate
			disposition.ReasonCode = RequestFieldDispositionDocumentedEquivalent
			switch field.path {
			case chatTopCachePath:
				disposition.DestinationPath = claudeTopCachePath
			case chatSystemBlockCachePath:
				disposition.DestinationPath = claudeSystemCachePath
			default:
				disposition.DestinationPath = claudeMessageCachePath
			}
			return disposition
		}
	case types.RelayFormatOpenAIResponses:
		if field.path == chatCacheKeyPath || field.path == chatCacheRetentionPath {
			disposition.DestinationPath = field.path
			disposition.Action = RequestFieldDispositionPreserve
			disposition.ReasonCode = RequestFieldDispositionSameWireContract
			return disposition
		}
	}

	disposition.Action = RequestFieldDispositionDrop
	disposition.ReasonCode = RequestFieldDispositionNoProvenEquivalent
	return disposition
}

func responsesCacheDisposition(
	info convmeta.Meta,
	to types.RelayFormat,
	field requestCacheField,
	disposition RequestFieldDisposition,
) RequestFieldDisposition {
	if to == types.RelayFormatGemini {
		disposition.Action = RequestFieldDispositionDrop
		disposition.ReasonCode = RequestFieldDispositionRequiresStatefulEmulation
		return disposition
	}
	if to != types.RelayFormatOpenAI {
		disposition.Action = RequestFieldDispositionDrop
		disposition.ReasonCode = RequestFieldDispositionNoProvenEquivalent
		return disposition
	}

	if field.path == responsesOptionsPath {
		if !convmeta.OptionsOf(info).PromptCacheOptionsSupported {
			disposition.Action = RequestFieldDispositionDrop
			disposition.ReasonCode = RequestFieldDispositionTargetCapabilityUnavailable
			return disposition
		}
		disposition.Action = RequestFieldDispositionPreserve
		disposition.ReasonCode = RequestFieldDispositionDocumentedEquivalent
		disposition.DestinationPath = responsesOptionsPath
		return disposition
	}

	disposition.Action = RequestFieldDispositionPreserve
	disposition.ReasonCode = RequestFieldDispositionSameWireContract
	disposition.DestinationPath = field.path
	return disposition
}

func presentRequestCacheFields(from types.RelayFormat, request any) []requestCacheField {
	switch from {
	case types.RelayFormatClaude:
		return presentClaudeCacheFields(request)
	case types.RelayFormatOpenAI:
		return presentChatCacheFields(request)
	case types.RelayFormatOpenAIResponses:
		return presentResponsesCacheFields(request)
	case types.RelayFormatGemini:
		return presentGeminiCacheFields(request)
	default:
		return []requestCacheField{}
	}
}

func presentClaudeCacheFields(request any) []requestCacheField {
	req := claudeRequestFromAny(request)
	if req == nil {
		return []requestCacheField{}
	}

	fields := make([]requestCacheField, 0, 3)
	if len(req.CacheControl) > 0 {
		fields = append(fields, requestCacheField{path: claudeTopCachePath, valid: sharedcache.ValidControl(req.CacheControl)})
	}
	for _, block := range req.ParseSystem() {
		if len(block.CacheControl) > 0 {
			fields = append(fields, requestCacheField{path: claudeSystemCachePath, valid: sharedcache.ValidControl(block.CacheControl)})
			break
		}
	}
	for _, message := range req.Messages {
		content, err := message.ParseContent()
		if err != nil {
			continue
		}
		for _, block := range content {
			if len(block.CacheControl) > 0 {
				fields = append(fields, requestCacheField{path: claudeMessageCachePath, valid: sharedcache.ValidControl(block.CacheControl)})
				return fields
			}
		}
	}
	return fields
}

func presentChatCacheFields(request any) []requestCacheField {
	req := chatRequestFromAny(request)
	if req == nil {
		return []requestCacheField{}
	}

	fields := make([]requestCacheField, 0, 4)
	if len(req.CacheControl) > 0 {
		fields = append(fields, requestCacheField{path: chatTopCachePath, valid: sharedcache.ValidControl(req.CacheControl)})
	}
	seenSystemBlock := false
	seenMessageBlock := false
	for _, message := range req.Messages {
		for _, block := range message.ParseContent() {
			if len(block.CacheControl) == 0 {
				continue
			}
			if message.Role == "system" {
				if !seenSystemBlock {
					fields = append(fields, requestCacheField{path: chatSystemBlockCachePath, valid: sharedcache.ValidControl(block.CacheControl)})
					seenSystemBlock = true
				}
				break
			}
			if !seenMessageBlock {
				fields = append(fields, requestCacheField{path: chatBlockCachePath, valid: sharedcache.ValidControl(block.CacheControl)})
				seenMessageBlock = true
			}
			break
		}
	}
	if req.PromptCacheKey != "" {
		fields = append(fields, requestCacheField{path: chatCacheKeyPath, valid: true})
	}
	if len(req.PromptCacheRetention) > 0 {
		fields = append(fields, requestCacheField{path: chatCacheRetentionPath, valid: true})
	}
	return fields
}

func presentResponsesCacheFields(request any) []requestCacheField {
	req := responsesRequestFromAny(request)
	if req == nil {
		return []requestCacheField{}
	}

	fields := make([]requestCacheField, 0, 3)
	if rawJSONPresent(req.PromptCacheKey) {
		fields = append(fields, requestCacheField{path: responsesCacheKeyPath, valid: true})
	}
	if rawJSONPresent(req.PromptCacheOptions) {
		fields = append(fields, requestCacheField{path: responsesOptionsPath, valid: true})
	}
	if rawJSONPresent(req.PromptCacheRetention) {
		fields = append(fields, requestCacheField{path: responsesRetentionPath, valid: true})
	}
	return fields
}

func presentGeminiCacheFields(request any) []requestCacheField {
	req := geminiRequestFromAny(request)
	if req == nil || req.CachedContent == "" {
		return []requestCacheField{}
	}
	return []requestCacheField{{path: geminiCachedPath, valid: true}}
}

func claudeRequestFromAny(request any) *dto.ClaudeRequest {
	switch value := request.(type) {
	case *dto.ClaudeRequest:
		return value
	case dto.ClaudeRequest:
		return &value
	default:
		return nil
	}
}

func chatRequestFromAny(request any) *dto.GeneralOpenAIRequest {
	switch value := request.(type) {
	case *dto.GeneralOpenAIRequest:
		return value
	case dto.GeneralOpenAIRequest:
		return &value
	default:
		return nil
	}
}

func responsesRequestFromAny(request any) *dto.OpenAIResponsesRequest {
	switch value := request.(type) {
	case *dto.OpenAIResponsesRequest:
		return value
	case dto.OpenAIResponsesRequest:
		return &value
	default:
		return nil
	}
}

func geminiRequestFromAny(request any) *dto.GeminiChatRequest {
	switch value := request.(type) {
	case *dto.GeminiChatRequest:
		return value
	case dto.GeminiChatRequest:
		return &value
	default:
		return nil
	}
}

func rawJSONPresent(raw json.RawMessage) bool {
	return len(raw) > 0
}
