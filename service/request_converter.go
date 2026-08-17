package service

import (
	"context"
	"errors"
	"fmt"
	"strings"

	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/relayconvert"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/gin-gonic/gin"
)

func init() {
	relayconvert.SetMediaResolver(relayconvert.MediaResolver{
		// relayconvert is gin-free; recover the gin context when the caller
		// passed one so file caching/cleanup keeps working.
		GetBase64Data: func(ctx context.Context, source types.FileSource, reason ...string) (string, string, error) {
			ginCtx, _ := ctx.(*gin.Context)
			return GetBase64Data(ginCtx, source, reason...)
		},
		DecodeBase64FileData: DecodeBase64FileData,
	})
}

func ConvertRequest(c *gin.Context, info *relaycommon.RelayInfo, target types.RelayFormat, request any) (*relayconvert.RequestResult, error) {
	result, err := relayconvert.ConvertRequest(c, info, target, request)
	if err != nil && info != nil && info.CanonicalState != nil {
		// Canonical history is authoritative for a validated auto conversation.
		// A direct converter may reject provider-private history (for example a
		// Responses reasoning item) before the canonical projection gets a chance
		// to remove that artifact. Retry with a target-shaped shell so the
		// canonical Responses envelope remains the sole conversion path.
		if shell := canonicalProjectionShell(target, request); shell != nil {
			result = &relayconvert.RequestResult{Value: shell, To: target}
			if projectionErr := applyAutoCanonicalProjection(c, info, result); projectionErr == nil {
				info.RecordRequestConversionResult(result)
				recordVirtualCacheIsolationDispositions(info)
				return result, nil
			} else {
				return nil, canonicalProjectionFailure(result, projectionErr)
			}
		}
	}
	if err == nil {
		if err = applyAutoCanonicalProjection(c, info, result); err != nil {
			return nil, canonicalProjectionFailure(result, err)
		}
		info.RecordRequestConversionResult(result)
		recordVirtualCacheIsolationDispositions(info)
	}
	return result, err
}

func ConvertRequestByID(c *gin.Context, info *relaycommon.RelayInfo, converter string, request any) (*relayconvert.RequestResult, error) {
	result, err := relayconvert.ConvertRequestByID(c, info, converter, request)
	if err != nil && info != nil && info.CanonicalState != nil {
		if shell := canonicalProjectionShell(targetFormatForConverter(converter), request); shell != nil {
			result = &relayconvert.RequestResult{Value: shell}
			if projectionErr := applyAutoCanonicalProjection(c, info, result); projectionErr == nil {
				info.RecordRequestConversionResult(result)
				recordVirtualCacheIsolationDispositions(info)
				return result, nil
			} else {
				return nil, canonicalProjectionFailure(result, projectionErr)
			}
		}
	}
	if err == nil {
		if err = applyAutoCanonicalProjection(c, info, result); err != nil {
			return nil, canonicalProjectionFailure(result, err)
		}
		info.RecordRequestConversionResult(result)
		recordVirtualCacheIsolationDispositions(info)
	}
	return result, err
}

func ConvertRequestVia(c *gin.Context, info *relaycommon.RelayInfo, request any, path ...types.RelayFormat) (*relayconvert.RequestResult, error) {
	result, err := relayconvert.ConvertRequestVia(c, info, request, path...)
	if err != nil && info != nil && info.CanonicalState != nil && len(path) > 0 {
		if shell := canonicalProjectionShell(path[len(path)-1], request); shell != nil {
			result = &relayconvert.RequestResult{Value: shell}
			if projectionErr := applyAutoCanonicalProjection(c, info, result); projectionErr == nil {
				info.RecordRequestConversionResult(result)
				recordVirtualCacheIsolationDispositions(info)
				return result, nil
			} else {
				return nil, canonicalProjectionFailure(result, projectionErr)
			}
		}
	}
	if err == nil {
		if err = applyAutoCanonicalProjection(c, info, result); err != nil {
			return nil, canonicalProjectionFailure(result, err)
		}
		info.RecordRequestConversionResult(result)
		recordVirtualCacheIsolationDispositions(info)
	}
	return result, err
}

func canonicalProjectionFailure(result *relayconvert.RequestResult, err error) error {
	scope := relayconvert.ConversionFailureScopeInternal
	var routeErr *types.RouteIneligibleError
	var requestErr *types.RequestInvalidError
	if errors.As(err, &routeErr) {
		scope = relayconvert.ConversionFailureScopeRoute
	} else if errors.As(err, &requestErr) {
		scope = relayconvert.ConversionFailureScopeRequest
	}
	failure := &relayconvert.ConversionFailure{
		Scope:       scope,
		ConverterID: "canonical_projection",
		Err:         err,
	}
	if result != nil {
		failure.From = result.From
		failure.To = result.To
		failure.DispositionStages = append([]relayconvert.RequestFieldDisposition{}, result.DispositionStages...)
		failure.FinalDispositions = append([]relayconvert.RequestFieldDisposition{}, result.FinalDispositions...)
	}
	return failure
}

func applyAutoCanonicalProjection(ctx context.Context, info *relaycommon.RelayInfo, result *relayconvert.RequestResult) error {
	if result == nil {
		return nil
	}
	// GeminiChatRequest is a physical provider envelope. Gemini adaptors apply
	// canonical projection to the planned protocol DTO before converting into
	// this shape; the physical payload no longer identifies Chat, Responses, or
	// Anthropic Messages, so projecting it here would be ambiguous.
	switch result.Value.(type) {
	case dto.GeminiChatRequest, *dto.GeminiChatRequest:
		return nil
	}
	if info == nil || info.CanonicalState == nil {
		return nil
	}
	projectionState := info.CanonicalState
	if info.CanonicalConversation != nil {
		info.RefreshCurrentRequestAttemptChannelMeta()
		branch, err := canonicalBranchForCurrentAttempt(info, result.Value)
		if err != nil {
			return err
		}
		projection, err := CanonicalProjectionState(*info.CanonicalState, branch)
		if err != nil {
			return fmt.Errorf("filter canonical provider branch: %w", err)
		}
		projectionState = &projection
		info.CanonicalConversation.BranchProvider = branch.Provider
		info.CanonicalConversation.BranchProtocol = branch.Protocol
		info.CanonicalConversation.BranchProfile = branch.Profile
		info.CanonicalConversation.AdapterRevision = branch.AdapterRevision
	}
	switch target := result.Value.(type) {
	case dto.GeneralOpenAIRequest:
		result.Value = &target
		return applyAutoCanonicalProjection(ctx, info, result)
	case dto.OpenAIResponsesRequest:
		result.Value = &target
		return applyAutoCanonicalProjection(ctx, info, result)
	case dto.ClaudeRequest:
		result.Value = &target
		return applyAutoCanonicalProjection(ctx, info, result)
	case *dto.GeneralOpenAIRequest:
		projected, err := projectionState.ProjectOpenAIChatWithContext(ctx, info, target.Model)
		if err != nil {
			return fmt.Errorf("project canonical state to OpenAI Chat: %w", err)
		}
		target.Messages = projected.Messages
		target.Tools = projected.Tools
		target.THINKING = projected.THINKING
		target.EnableThinking = nil
		target.Reasoning = nil
		target.ReasoningEffort = projected.ReasoningEffort
	case *dto.OpenAIResponsesRequest:
		maxOutput := uint(0)
		if target.MaxOutputTokens != nil {
			maxOutput = *target.MaxOutputTokens
		}
		projected, err := projectionState.ProjectOpenAIResponses(target.Model, maxOutput)
		if err != nil {
			return fmt.Errorf("project canonical state to OpenAI Responses: %w", err)
		}
		target.Input = projected.Input
		target.Instructions = projected.Instructions
		target.Tools = projected.Tools
		// Auto owns continuation state. Never forward a provider response or
		// conversation handle after rendering the complete canonical history.
		target.PreviousResponseID = ""
		target.Conversation = nil
		if projected.Reasoning != nil {
			target.Reasoning = projected.Reasoning
		}
	case *dto.ClaudeRequest:
		maxTokens := uint(0)
		if target.MaxTokens != nil {
			maxTokens = *target.MaxTokens
		}
		projected, err := projectionState.ProjectClaudeWithContext(ctx, info, target.Model, maxTokens)
		if err != nil {
			return fmt.Errorf("project canonical state to Anthropic Messages: %w", err)
		}
		target.System = projected.System
		target.Messages = projected.Messages
		target.Tools = projected.Tools
		if projected.Thinking != nil {
			target.Thinking = projected.Thinking
		}
		if len(projected.OutputConfig) > 0 {
			target.OutputConfig = projected.OutputConfig
		}
	}
	stripUnsupportedProviderCacheControls(info, result.Value)
	return nil
}

func stripUnsupportedProviderCacheControls(info *relaycommon.RelayInfo, request any) {
	if info == nil || !info.RequiresProviderCacheIsolation() {
		return
	}
	switch target := request.(type) {
	case *dto.GeneralOpenAIRequest:
		target.CacheControl = nil
		target.PromptCacheKey = ""
		target.PromptCacheOptions = nil
		target.PromptCacheRetention = nil
		for index := range target.Messages {
			target.Messages[index].Content = stripCacheControlFromContent(target.Messages[index].Content)
		}
	case *dto.OpenAIResponsesRequest:
		target.PromptCacheKey = nil
		target.PromptCacheOptions = nil
		target.PromptCacheRetention = nil
	case *dto.ClaudeRequest:
		target.CacheControl = nil
		target.System = stripCacheControlFromContent(target.System)
		for index := range target.Messages {
			target.Messages[index].Content = stripCacheControlFromContent(target.Messages[index].Content)
		}
	}
}

func stripCacheControlFromContent(value any) any {
	switch typed := value.(type) {
	case []dto.MediaContent:
		for index := range typed {
			typed[index].CacheControl = nil
		}
		return typed
	case []dto.ClaudeMediaMessage:
		for index := range typed {
			typed[index].CacheControl = nil
		}
		return typed
	case []any:
		for index := range typed {
			if item, ok := typed[index].(map[string]any); ok {
				delete(item, "cache_control")
			}
		}
		return typed
	case []map[string]any:
		for index := range typed {
			delete(typed[index], "cache_control")
		}
		return typed
	case map[string]any:
		delete(typed, "cache_control")
		return typed
	default:
		return value
	}
}

func recordVirtualCacheIsolationDispositions(info *relaycommon.RelayInfo) {
	if info == nil || !info.RequiresProviderCacheIsolation() {
		return
	}
	attempt := info.CurrentRequestAttempt()
	if attempt == nil {
		return
	}
	paths := make([]string, 0, len(attempt.FinalDispositions))
	for _, disposition := range attempt.FinalDispositions {
		if strings.Contains(strings.ToLower(disposition.Path), "cache") {
			paths = append(paths, disposition.Path)
		}
	}
	for _, path := range paths {
		info.RecordRequestPolicyDisposition(relayconvert.RequestFieldDisposition{
			Path: path, Stage: "virtual_cache_policy", Action: relayconvert.RequestFieldDispositionDrop,
			ReasonCode: relayconvert.RequestFieldDispositionTargetCapabilityUnavailable,
		})
	}
}

func canonicalBranchForCurrentAttempt(info *relaycommon.RelayInfo, target any) (CanonicalProviderBranch, error) {
	attempt := info.CurrentRequestAttempt()
	if attempt == nil || strings.TrimSpace(attempt.CandidateID) == "" || attempt.ChannelID <= 0 ||
		strings.TrimSpace(attempt.PhysicalModel) == "" || attempt.ProfileID <= 0 || attempt.ProfileVersion <= 0 ||
		strings.TrimSpace(attempt.PlannedTargetProtocol) == "" || strings.TrimSpace(attempt.ProviderFamily) == "" {
		return CanonicalProviderBranch{}, fmt.Errorf("canonical projection requires an exact active candidate profile")
	}
	branch := CanonicalProviderBranch{Provider: strings.TrimSpace(attempt.ProviderFamily), AdapterRevision: CanonicalAdapterRevision}
	switch target.(type) {
	case dto.GeneralOpenAIRequest, *dto.GeneralOpenAIRequest:
		branch.Protocol = "chat_completions"
	case dto.OpenAIResponsesRequest, *dto.OpenAIResponsesRequest:
		branch.Protocol = "responses"
	case dto.ClaudeRequest, *dto.ClaudeRequest:
		branch.Protocol = "messages"
	default:
		return CanonicalProviderBranch{}, fmt.Errorf("canonical projection target %T has no provider branch", target)
	}
	branch.Profile = fmt.Sprintf("%s:%d:%s:%d:%d:%s:%s",
		attempt.CandidateID, attempt.ChannelID, attempt.PhysicalModel, attempt.ProfileID, attempt.ProfileVersion,
		attempt.PlannedTargetProtocol, attempt.PlannedTargetDialect)
	return branch, nil
}

func canonicalProjectionShell(target types.RelayFormat, request any) any {
	model := requestModelName(request)
	switch target {
	case types.RelayFormatOpenAI:
		shell := &dto.GeneralOpenAIRequest{Model: model}
		if value, ok := request.(*dto.OpenAIResponsesRequest); ok && value != nil {
			shell.MaxCompletionTokens = value.MaxOutputTokens
			shell.Stream = value.Stream
			shell.Temperature = value.Temperature
			shell.TopP = value.TopP
		} else if value, ok := request.(*dto.ClaudeRequest); ok && value != nil {
			shell.MaxCompletionTokens = value.MaxTokens
			shell.Stream = value.Stream
			shell.Temperature = value.Temperature
			shell.TopP = value.TopP
		}
		return shell
	case types.RelayFormatOpenAIResponses:
		shell := &dto.OpenAIResponsesRequest{Model: model}
		if value, ok := request.(*dto.GeneralOpenAIRequest); ok && value != nil {
			shell.MaxOutputTokens = value.MaxCompletionTokens
			shell.Stream = value.Stream
			shell.Temperature = value.Temperature
			shell.TopP = value.TopP
		} else if value, ok := request.(*dto.ClaudeRequest); ok && value != nil {
			shell.MaxOutputTokens = value.MaxTokens
			shell.Stream = value.Stream
			shell.Temperature = value.Temperature
			shell.TopP = value.TopP
		}
		return shell
	case types.RelayFormatClaude:
		shell := &dto.ClaudeRequest{Model: model}
		switch value := request.(type) {
		case *dto.OpenAIResponsesRequest:
			if value != nil {
				shell.MaxTokens = value.MaxOutputTokens
				shell.Stream = value.Stream
				shell.Temperature = value.Temperature
				shell.TopP = value.TopP
			}
		case *dto.GeneralOpenAIRequest:
			if value != nil {
				shell.MaxTokens = value.MaxCompletionTokens
				shell.Stream = value.Stream
				shell.Temperature = value.Temperature
				shell.TopP = value.TopP
			}
		}
		return shell
	default:
		return nil
	}
}

func requestModelName(request any) string {
	switch value := request.(type) {
	case *dto.GeneralOpenAIRequest:
		if value != nil {
			return value.Model
		}
	case dto.GeneralOpenAIRequest:
		return value.Model
	case *dto.OpenAIResponsesRequest:
		if value != nil {
			return value.Model
		}
	case dto.OpenAIResponsesRequest:
		return value.Model
	case *dto.ClaudeRequest:
		if value != nil {
			return value.Model
		}
	case dto.ClaudeRequest:
		return value.Model
	}
	return ""
}

func targetFormatForConverter(converter string) types.RelayFormat {
	switch strings.TrimSpace(converter) {
	case relayconvert.ConverterClaudeMessagesToOpenAIChat, relayconvert.ConverterOpenAIResponsesToOpenAIChat:
		return types.RelayFormatOpenAI
	case relayconvert.ConverterOpenAIChatToClaudeMessages, "openai_responses_to_claude_messages":
		return types.RelayFormatClaude
	case relayconvert.ConverterOpenAIChatToOpenAIResponses:
		return types.RelayFormatOpenAIResponses
	default:
		return ""
	}
}

func ApplyAutoCanonicalProjection(info *relaycommon.RelayInfo, request any) (any, error) {
	result := &relayconvert.RequestResult{Value: request}
	if err := applyAutoCanonicalProjection(context.Background(), info, result); err != nil {
		return nil, err
	}
	return result.Value, nil
}

func ClaudeToOpenAIRequest(claudeRequest dto.ClaudeRequest, info *relaycommon.RelayInfo) (*dto.GeneralOpenAIRequest, error) {
	result, err := ConvertRequest(nil, info, types.RelayFormatOpenAI, &claudeRequest)
	if err != nil {
		return nil, err
	}
	openAIRequest, ok := result.Value.(*dto.GeneralOpenAIRequest)
	if !ok {
		return nil, fmt.Errorf("expected OpenAI chat completions request, got %T", result.Value)
	}
	return openAIRequest, nil
}

func GeminiToOpenAIRequest(geminiRequest *dto.GeminiChatRequest, info *relaycommon.RelayInfo) (*dto.GeneralOpenAIRequest, error) {
	result, err := ConvertRequest(nil, info, types.RelayFormatOpenAI, geminiRequest)
	if err != nil {
		return nil, err
	}
	openAIRequest, ok := result.Value.(*dto.GeneralOpenAIRequest)
	if !ok {
		return nil, fmt.Errorf("expected OpenAI chat completions request, got %T", result.Value)
	}
	return openAIRequest, nil
}
