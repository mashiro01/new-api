package dto

import (
	"fmt"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"

	"github.com/QuantumNous/new-api/relaykit/types"
)

type ChannelSettings struct {
	ForceFormat            bool   `json:"force_format,omitempty"`
	ThinkingToContent      bool   `json:"thinking_to_content,omitempty"`
	Proxy                  string `json:"proxy"`
	PassThroughBodyEnabled bool   `json:"pass_through_body_enabled,omitempty"`
	SystemPrompt           string `json:"system_prompt,omitempty"`
	SystemPromptOverride   bool   `json:"system_prompt_override,omitempty"`
	// HTTPProtocol controls outbound HTTP version negotiation for this channel.
	// Accepted values: "", "auto" (default), "http1".
	HTTPProtocol string `json:"http_protocol,omitempty"`
	// HTTP2ConnectionShards spreads HTTP/2 traffic across N independent transports
	// (1-8). Zero/unset means 1. Ignored when HTTPProtocol is "http1".
	HTTP2ConnectionShards int `json:"http2_connection_shards,omitempty"`
}

const (
	HTTPProtocolAuto         = "auto"
	HTTPProtocolHTTP1        = "http1"
	MaxHTTP2ConnectionShards = 8
)

// ValidateHTTPTransport validates save-time HTTP transport channel settings.
func (s *ChannelSettings) ValidateHTTPTransport() error {
	if s == nil {
		return nil
	}
	protocol := strings.ToLower(strings.TrimSpace(s.HTTPProtocol))
	switch protocol {
	case "", HTTPProtocolAuto, HTTPProtocolHTTP1:
	default:
		return fmt.Errorf("invalid http_protocol: %s", s.HTTPProtocol)
	}
	if s.HTTP2ConnectionShards < 0 || s.HTTP2ConnectionShards > MaxHTTP2ConnectionShards {
		return fmt.Errorf("invalid http2_connection_shards: %d", s.HTTP2ConnectionShards)
	}
	if protocol == HTTPProtocolHTTP1 && s.HTTP2ConnectionShards > 1 {
		return fmt.Errorf("http2_connection_shards must be 1 when http_protocol is http1")
	}
	return nil
}

type VertexKeyType string

const (
	VertexKeyTypeJSON   VertexKeyType = "json"
	VertexKeyTypeAPIKey VertexKeyType = "api_key"
)

type AwsKeyType string

const (
	AwsKeyTypeAKSK   AwsKeyType = "ak_sk" // 默认
	AwsKeyTypeApiKey AwsKeyType = "api_key"
)

type ChannelOtherSettings struct {
	AzureResponsesVersion                 string                `json:"azure_responses_version,omitempty"`
	VertexKeyType                         VertexKeyType         `json:"vertex_key_type,omitempty"` // "json" or "api_key"
	OpenRouterEnterprise                  *bool                 `json:"openrouter_enterprise,omitempty"`
	ClaudeBetaQuery                       bool                  `json:"claude_beta_query,omitempty"`          // Claude 渠道是否强制追加 ?beta=true
	AllowServiceTier                      bool                  `json:"allow_service_tier,omitempty"`         // 是否允许 service_tier 透传（默认过滤以避免额外计费）
	AllowInferenceGeo                     bool                  `json:"allow_inference_geo,omitempty"`        // 是否允许 inference_geo 透传（仅 Claude，默认过滤以满足数据驻留合规
	AllowSpeed                            bool                  `json:"allow_speed,omitempty"`                // 是否允许 speed 透传（仅 Claude，默认过滤以避免意外切换推理速度模式）
	AllowSafetyIdentifier                 bool                  `json:"allow_safety_identifier,omitempty"`    // 是否允许 safety_identifier 透传（默认过滤以保护用户隐私）
	DisableStore                          bool                  `json:"disable_store,omitempty"`              // 是否禁用 store 透传（默认允许透传，禁用后可能导致 Codex 无法使用）
	AllowIncludeObfuscation               bool                  `json:"allow_include_obfuscation,omitempty"`  // 是否允许 stream_options.include_obfuscation 透传（默认过滤以避免关闭流混淆保护）
	DisableTaskPollingSleep               bool                  `json:"disable_task_polling_sleep,omitempty"` // 是否跳过异步任务轮询间隔
	AwsKeyType                            AwsKeyType            `json:"aws_key_type,omitempty"`
	UpstreamModelUpdateCheckEnabled       bool                  `json:"upstream_model_update_check_enabled,omitempty"`        // 是否检测上游模型更新
	UpstreamModelUpdateAutoSyncEnabled    bool                  `json:"upstream_model_update_auto_sync_enabled,omitempty"`    // 是否自动同步上游模型更新
	UpstreamModelUpdateLastCheckTime      int64                 `json:"upstream_model_update_last_check_time,omitempty"`      // 上次检测时间
	UpstreamModelUpdateLastDetectedModels []string              `json:"upstream_model_update_last_detected_models,omitempty"` // 上次检测到的可加入模型
	UpstreamModelUpdateLastRemovedModels  []string              `json:"upstream_model_update_last_removed_models,omitempty"`  // 上次检测到的可删除模型
	UpstreamModelUpdateIgnoredModels      []string              `json:"upstream_model_update_ignored_models,omitempty"`       // 手动忽略的模型
	AdvancedCustom                        *AdvancedCustomConfig `json:"advanced_custom,omitempty"`
	Auto                                  *AutoChannelConfig    `json:"auto,omitempty"`
}

const (
	MaxAutoChannelCandidates           = 64
	MaxAutoCandidateSemanticCategories = 16
	MaxAutoRolloutGroups               = 64
	MaxAutoRolloutTokenIDs             = 256
	MaxAutoCandidateConcurrency        = 100_000
	AutoTargetOpenAIChat               = "openai-chat"
	AutoTargetResponses                = "openai-responses"
	AutoTargetClaude                   = "anthropic-messages"
	AutoTargetOpenRouter               = "openrouter"
	AutoPrivacyZeroDataRetention       = "zero-data-retention"
	AutoPrivacyManagedSession          = "managed-session"
	AutoThinkingModeEnabled            = "enabled"
	AutoThinkingModeDisabled           = "disabled"
)

var autoEffortLevels = []string{"low", "medium", "high", "xhigh", "max"}

// AutoChannelConfig makes one logical channel choose from existing physical
// channels. It contains no credentials and never sends an upstream request.
type AutoChannelConfig struct {
	DefaultCandidate string                    `json:"default_candidate"`
	PrivacyMode      string                    `json:"privacy_mode,omitempty"`
	Contract         *AutoVirtualModelContract `json:"contract,omitempty"`
	Candidates       []AutoChannelCandidate    `json:"candidates"`
	Router           *AutoRouterTarget         `json:"router,omitempty"`
	Rollout          *AutoRouteRollout         `json:"rollout,omitempty"`
}

// AutoRouterTarget is the OpenAI-compatible vLLM Semantic Router data-plane
// endpoint. Candidates describe the models VSR may choose; Router describes
// the single transport new-api calls to let VSR make that choice.
type AutoRouterTarget struct {
	ChannelID      int    `json:"channel_id"`
	Model          string `json:"model"`
	TargetProtocol string `json:"target_protocol"`
	TargetDialect  string `json:"target_dialect,omitempty"`
}

// AutoVirtualModelContract is the stable, customer-visible behavior promised
// by every public model exposed through an Auto channel. Candidate differences
// are implementation details and must not weaken this contract at runtime.
type AutoVirtualModelContract struct {
	IngressProtocols           []string `json:"ingress_protocols,omitempty"`
	ContextWindowTokens        int64    `json:"context_window_tokens"`
	MaxOutputTokens            int64    `json:"max_output_tokens"`
	ThinkingModes              []string `json:"thinking_modes,omitempty"`
	EffortLevels               []string `json:"effort_levels,omitempty"`
	DefaultThinkingMode        string   `json:"default_thinking_mode,omitempty"`
	DefaultEffort              string   `json:"default_effort,omitempty"`
	MinimumReadyCandidates     int      `json:"minimum_ready_candidates,omitempty"`
	SupportsTools              bool     `json:"supports_tools,omitempty"`
	SupportsRequiredToolChoice bool     `json:"supports_required_tool_choice,omitempty"`
	SupportsParallelTools      bool     `json:"supports_parallel_tools,omitempty"`
	SupportsStructured         bool     `json:"supports_structured_output,omitempty"`
	SupportsStreaming          bool     `json:"supports_streaming,omitempty"`
	SupportsCacheRead          bool     `json:"supports_cache_read,omitempty"`
	SupportsCacheWrite5m       bool     `json:"supports_cache_write_5m,omitempty"`
	SupportsCacheWrite1h       bool     `json:"supports_cache_write_1h,omitempty"`
}

// AutoRouteRollout limits a virtual Auto model to an explicit commercial
// canary cohort. Empty dimensions are unrestricted; configured dimensions
// must all match.
type AutoRouteRollout struct {
	Groups   []string `json:"groups,omitempty"`
	TokenIDs []int    `json:"token_ids,omitempty"`
}

func (r *AutoRouteRollout) Allows(group string, tokenID int) bool {
	if r == nil {
		return true
	}
	if len(r.Groups) > 0 && !slices.Contains(r.Groups, strings.TrimSpace(group)) {
		return false
	}
	return len(r.TokenIDs) == 0 || slices.Contains(r.TokenIDs, tokenID)
}

type AutoChannelCandidate struct {
	ID                 string   `json:"id"`
	ChannelID          int      `json:"channel_id"`
	Model              string   `json:"model"`
	Rank               int      `json:"rank"`
	TargetProtocol     string   `json:"target_protocol"`
	TargetDialect      string   `json:"target_dialect,omitempty"`
	SemanticCategories []string `json:"semantic_categories,omitempty"`
	AllowLossy         bool     `json:"allow_lossy,omitempty"`
	MaxConcurrency     int      `json:"max_concurrency,omitempty"`
	ZeroDataRetention  bool     `json:"zero_data_retention,omitempty"`
	ManagedSession     bool     `json:"managed_session,omitempty"`
}

func (c *AutoChannelConfig) Validate() error {
	if c == nil {
		return fmt.Errorf("auto is required")
	}
	if c.Contract == nil {
		return fmt.Errorf("auto.contract is required")
	}
	c.DefaultCandidate = strings.TrimSpace(c.DefaultCandidate)
	if c.DefaultCandidate == "" {
		return fmt.Errorf("auto.default_candidate is required")
	}
	c.PrivacyMode = strings.ToLower(strings.TrimSpace(c.PrivacyMode))
	if c.PrivacyMode == "" {
		c.PrivacyMode = AutoPrivacyZeroDataRetention
	}
	if c.PrivacyMode != AutoPrivacyZeroDataRetention && c.PrivacyMode != AutoPrivacyManagedSession {
		return fmt.Errorf("auto.privacy_mode must be %q or %q", AutoPrivacyZeroDataRetention, AutoPrivacyManagedSession)
	}
	if c.Router != nil {
		c.Router.Model = strings.TrimSpace(c.Router.Model)
		c.Router.TargetProtocol = strings.TrimSpace(c.Router.TargetProtocol)
		c.Router.TargetDialect = strings.ToLower(strings.TrimSpace(c.Router.TargetDialect))
		if c.Router.ChannelID <= 0 || c.Router.Model == "" {
			return fmt.Errorf("auto.router requires channel_id and model")
		}
		switch c.Router.TargetProtocol {
		case AutoTargetOpenAIChat, AutoTargetResponses:
		default:
			return fmt.Errorf("auto.router.target_protocol must be %q or %q", AutoTargetOpenAIChat, AutoTargetResponses)
		}
		if c.Router.TargetDialect != "" && c.Router.TargetDialect != AutoTargetOpenRouter {
			return fmt.Errorf("auto.router has unsupported target_dialect %q", c.Router.TargetDialect)
		}
	}
	if c.Rollout != nil {
		if len(c.Rollout.Groups) > MaxAutoRolloutGroups {
			return fmt.Errorf("auto.rollout.groups cannot contain more than %d entries", MaxAutoRolloutGroups)
		}
		if len(c.Rollout.TokenIDs) > MaxAutoRolloutTokenIDs {
			return fmt.Errorf("auto.rollout.token_ids cannot contain more than %d entries", MaxAutoRolloutTokenIDs)
		}
		seenGroups := make(map[string]struct{}, len(c.Rollout.Groups))
		for i, group := range c.Rollout.Groups {
			group = strings.TrimSpace(group)
			if group == "" {
				return fmt.Errorf("auto.rollout.groups[%d] cannot be empty", i)
			}
			if _, exists := seenGroups[group]; exists {
				return fmt.Errorf("auto.rollout.groups[%d] duplicates %q", i, group)
			}
			seenGroups[group] = struct{}{}
			c.Rollout.Groups[i] = group
		}
		seenTokenIDs := make(map[int]struct{}, len(c.Rollout.TokenIDs))
		for i, tokenID := range c.Rollout.TokenIDs {
			if tokenID <= 0 {
				return fmt.Errorf("auto.rollout.token_ids[%d] must be positive", i)
			}
			if _, exists := seenTokenIDs[tokenID]; exists {
				return fmt.Errorf("auto.rollout.token_ids[%d] duplicates %d", i, tokenID)
			}
			seenTokenIDs[tokenID] = struct{}{}
		}
	}
	contract := c.Contract
	if contract.ContextWindowTokens <= 0 || contract.MaxOutputTokens <= 0 ||
		contract.MaxOutputTokens > contract.ContextWindowTokens {
		return fmt.Errorf("auto.contract has invalid token limits")
	}
	if contract.MinimumReadyCandidates < 0 {
		return fmt.Errorf("auto.contract.minimum_ready_candidates cannot be negative")
	}
	if contract.MinimumReadyCandidates == 0 {
		contract.MinimumReadyCandidates = 1
	}
	if contract.SupportsParallelTools && !contract.SupportsTools {
		return fmt.Errorf("auto.contract cannot support parallel tools without tools")
	}
	if contract.SupportsRequiredToolChoice && !contract.SupportsTools {
		return fmt.Errorf("auto.contract cannot support required tool choice without tools")
	}
	if (contract.SupportsCacheWrite5m || contract.SupportsCacheWrite1h) && !contract.SupportsCacheRead {
		return fmt.Errorf("auto.contract cannot support cache write without cache read")
	}
	var err error
	contract.IngressProtocols, err = normalizeAutoEnumList(contract.IngressProtocols,
		[]string{AutoTargetOpenAIChat, AutoTargetResponses, AutoTargetClaude}, "auto.contract.ingress_protocols")
	if err != nil {
		return err
	}
	contract.ThinkingModes, err = normalizeAutoEnumList(contract.ThinkingModes,
		[]string{AutoThinkingModeEnabled, AutoThinkingModeDisabled}, "auto.contract.thinking_modes")
	if err != nil {
		return err
	}
	contract.DefaultThinkingMode = strings.ToLower(strings.TrimSpace(contract.DefaultThinkingMode))
	if contract.DefaultThinkingMode != "" &&
		!slices.Contains([]string{AutoThinkingModeEnabled, AutoThinkingModeDisabled}, contract.DefaultThinkingMode) {
		return fmt.Errorf("auto.contract.default_thinking_mode is unsupported")
	}
	if contract.DefaultThinkingMode != "" && len(contract.ThinkingModes) > 0 &&
		!slices.Contains(contract.ThinkingModes, contract.DefaultThinkingMode) {
		return fmt.Errorf("auto.contract.default_thinking_mode must be included in thinking_modes")
	}
	contract.EffortLevels, err = normalizeAutoEnumList(contract.EffortLevels, autoEffortLevels,
		"auto.contract.effort_levels")
	if err != nil {
		return err
	}
	contract.DefaultEffort = strings.ToLower(strings.TrimSpace(contract.DefaultEffort))
	if contract.DefaultEffort != "" && !slices.Contains(autoEffortLevels, contract.DefaultEffort) {
		return fmt.Errorf("auto.contract.default_effort is unsupported")
	}
	if contract.DefaultEffort != "" && len(contract.EffortLevels) > 0 &&
		!slices.Contains(contract.EffortLevels, contract.DefaultEffort) {
		return fmt.Errorf("auto.contract.default_effort must be included in effort_levels")
	}
	if len(c.Candidates) == 0 || len(c.Candidates) > MaxAutoChannelCandidates {
		return fmt.Errorf("auto.candidates must contain between 1 and %d entries", MaxAutoChannelCandidates)
	}
	if c.Router == nil && len(c.Candidates) != 1 {
		return fmt.Errorf("auto.router is required when more than one candidate is configured")
	}
	seen := make(map[string]struct{}, len(c.Candidates))
	capacityLimits := make(map[string]int, len(c.Candidates))
	defaultFound := false
	for i := range c.Candidates {
		candidate := &c.Candidates[i]
		candidate.ID = strings.TrimSpace(candidate.ID)
		candidate.Model = strings.TrimSpace(candidate.Model)
		candidate.TargetProtocol = strings.TrimSpace(candidate.TargetProtocol)
		candidate.TargetDialect = strings.ToLower(strings.TrimSpace(candidate.TargetDialect))
		if len(candidate.ID) > 64 || strings.IndexFunc(candidate.ID, func(r rune) bool {
			return !((r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') ||
				(r >= '0' && r <= '9') || r == '-' || r == '_' || r == '.')
		}) >= 0 {
			return fmt.Errorf("auto.candidates[%d] has invalid id", i)
		}
		if len(candidate.SemanticCategories) > MaxAutoCandidateSemanticCategories {
			return fmt.Errorf("auto.candidates[%d].semantic_categories cannot contain more than %d entries", i, MaxAutoCandidateSemanticCategories)
		}
		seenCategories := make(map[string]struct{}, len(candidate.SemanticCategories))
		for categoryIndex, category := range candidate.SemanticCategories {
			category = strings.ToLower(strings.TrimSpace(category))
			if category == "" || len(category) > 64 {
				return fmt.Errorf("auto.candidates[%d].semantic_categories[%d] is invalid", i, categoryIndex)
			}
			if _, exists := seenCategories[category]; exists {
				return fmt.Errorf("auto.candidates[%d].semantic_categories[%d] duplicates %q", i, categoryIndex, category)
			}
			seenCategories[category] = struct{}{}
			candidate.SemanticCategories[categoryIndex] = category
		}
		if candidate.ID == "" || candidate.ChannelID <= 0 || candidate.Model == "" {
			return fmt.Errorf("auto.candidates[%d] requires id, channel_id, and model", i)
		}
		if _, exists := seen[candidate.ID]; exists {
			return fmt.Errorf("auto.candidates[%d] duplicates id %q", i, candidate.ID)
		}
		seen[candidate.ID] = struct{}{}
		defaultFound = defaultFound || candidate.ID == c.DefaultCandidate
		if candidate.Rank < 0 {
			return fmt.Errorf("auto.candidates[%d].rank cannot be negative", i)
		}
		if candidate.MaxConcurrency < 0 || candidate.MaxConcurrency > MaxAutoCandidateConcurrency {
			return fmt.Errorf("auto.candidates[%d].max_concurrency must be between 0 and %d", i, MaxAutoCandidateConcurrency)
		}
		capacityIdentity := strconv.Itoa(candidate.ChannelID) + "\x00" + candidate.Model
		if limit, exists := capacityLimits[capacityIdentity]; exists && limit != candidate.MaxConcurrency {
			return fmt.Errorf("auto.candidates[%d].max_concurrency conflicts with another candidate for the same channel and model", i)
		}
		capacityLimits[capacityIdentity] = candidate.MaxConcurrency
		switch candidate.TargetProtocol {
		case AutoTargetOpenAIChat, AutoTargetResponses, AutoTargetClaude:
		default:
			return fmt.Errorf("auto.candidates[%d] has unsupported target_protocol %q", i, candidate.TargetProtocol)
		}
		if candidate.TargetDialect != "" && candidate.TargetDialect != AutoTargetOpenRouter {
			return fmt.Errorf("auto.candidates[%d] has unsupported target_dialect %q", i, candidate.TargetDialect)
		}
		if !candidate.ZeroDataRetention && !candidate.ManagedSession {
			return fmt.Errorf("auto.candidates[%d] must support at least one privacy mode", i)
		}
		if c.PrivacyMode == AutoPrivacyZeroDataRetention && !candidate.ZeroDataRetention {
			return fmt.Errorf("auto.candidates[%d] does not support privacy_mode %q", i, c.PrivacyMode)
		}
		if c.PrivacyMode == AutoPrivacyManagedSession && !candidate.ManagedSession {
			return fmt.Errorf("auto.candidates[%d] does not support privacy_mode %q", i, c.PrivacyMode)
		}
	}
	if c.Contract.MinimumReadyCandidates > len(c.Candidates) {
		return fmt.Errorf("auto.contract.minimum_ready_candidates cannot exceed candidate count")
	}
	if !defaultFound {
		return fmt.Errorf("auto.default_candidate %q is not configured", c.DefaultCandidate)
	}
	return nil
}

func normalizeAutoEnumList(values []string, allowed []string, field string) ([]string, error) {
	if len(values) == 0 {
		return nil, nil
	}
	normalized := make([]string, 0, len(values))
	seen := make(map[string]struct{}, len(values))
	for _, value := range values {
		value = strings.ToLower(strings.TrimSpace(value))
		if value == "" || !slices.Contains(allowed, value) {
			return nil, fmt.Errorf("%s contains unsupported value %q", field, value)
		}
		if _, exists := seen[value]; exists {
			return nil, fmt.Errorf("%s contains duplicate value %q", field, value)
		}
		seen[value] = struct{}{}
		normalized = append(normalized, value)
	}
	return normalized, nil
}

func (s *ChannelOtherSettings) IsOpenRouterEnterprise() bool {
	if s == nil || s.OpenRouterEnterprise == nil {
		return false
	}
	return *s.OpenRouterEnterprise
}

const (
	advancedCustomConverterNone                        = "none"
	advancedCustomConverterClaudeMessagesToOpenAIChat  = "anthropic_messages_to_openai_chat_completions"
	advancedCustomConverterOpenAIChatToClaudeMessages  = "openai_chat_completions_to_anthropic_messages"
	advancedCustomConverterOpenAIChatToOpenAIResponses = "openai_chat_completions_to_openai_responses"
	advancedCustomConverterOpenAIResponsesToOpenAIChat = "openai_responses_to_openai_chat_completions"
	advancedCustomConverterOpenAIResponsesToGemini     = "openai_responses_to_gemini_generate_content"
	advancedCustomConverterGeminiContentToOpenAIChat   = "gemini_generate_content_to_openai_chat_completions"
	advancedCustomConverterOpenAIChatToGeminiContent   = "openai_chat_completions_to_gemini_generate_content"
)

const (
	AdvancedCustomAuthTypeNone   = "none"
	AdvancedCustomAuthTypeHeader = "header"
	AdvancedCustomAuthTypeQuery  = "query"
)

type AdvancedCustomConfig struct {
	Routes []AdvancedCustomRoute `json:"advanced_routes,omitempty"`
}

type AdvancedCustomRoute struct {
	IncomingPath string                   `json:"incoming_path,omitempty"`
	UpstreamPath string                   `json:"upstream_path,omitempty"`
	Converter    string                   `json:"converter,omitempty"`
	Models       []string                 `json:"models,omitempty"`
	Auth         *AdvancedCustomRouteAuth `json:"auth,omitempty"`
}

type AdvancedCustomRouteAuth struct {
	Type  string `json:"type,omitempty"`
	Name  string `json:"name,omitempty"`
	Value string `json:"value,omitempty"`
}

const (
	advancedCustomModelPlaceholder = "{model}"
	advancedCustomModelRegexPrefix = "re:"
)

const (
	advancedCustomEndpointPathOpenAIChat             = "/v1/chat/completions"
	advancedCustomEndpointPathOpenAIResponses        = "/v1/responses"
	advancedCustomEndpointPathOpenAIResponsesCompact = "/v1/responses/compact"
	advancedCustomEndpointPathOpenAIAlphaSearch      = "/v1/alpha/search"
	advancedCustomEndpointPathClaudeMessages         = "/v1/messages"
	advancedCustomEndpointPathJinaRerank             = "/v1/rerank"
	advancedCustomEndpointPathImageGeneration        = "/v1/images/generations"
	advancedCustomEndpointPathEmbeddings             = "/v1/embeddings"
)

// AdvancedCustomModelListPath identifies the optional OpenAI Models discovery route.
const AdvancedCustomModelListPath = "/v1/models"

// MatchPath returns the first route whose IncomingPath matches requestPath.
// Matching mirrors the relay adaptor: exact match, {model} placeholder, and
// :generateContent <-> :streamGenerateContent equivalence.
func (c *AdvancedCustomConfig) MatchPath(requestPath string) (AdvancedCustomRoute, bool) {
	if c == nil {
		return AdvancedCustomRoute{}, false
	}
	for _, route := range c.Routes {
		if matchAdvancedCustomIncomingPath(strings.TrimSpace(route.IncomingPath), requestPath) {
			return route, true
		}
	}
	return AdvancedCustomRoute{}, false
}

// MatchPathForModel returns the first route whose IncomingPath and Models match.
// An empty Models list is a catch-all fallback for that incoming path.
func (c *AdvancedCustomConfig) MatchPathForModel(requestPath string, model string) (AdvancedCustomRoute, bool) {
	if c == nil {
		return AdvancedCustomRoute{}, false
	}
	model = strings.TrimSpace(model)
	for _, route := range c.Routes {
		if matchAdvancedCustomIncomingPath(strings.TrimSpace(route.IncomingPath), requestPath) &&
			matchAdvancedCustomRouteModel(route.Models, model) {
			return route, true
		}
	}
	return AdvancedCustomRoute{}, false
}

// ModelListRoute returns the explicitly configured OpenAI Models discovery route.
// Template routes that merely happen to match /v1/models are not discovery routes.
func (c *AdvancedCustomConfig) ModelListRoute() (AdvancedCustomRoute, bool) {
	if c == nil {
		return AdvancedCustomRoute{}, false
	}
	for _, route := range c.Routes {
		if strings.TrimSpace(route.IncomingPath) == AdvancedCustomModelListPath {
			return route, true
		}
	}
	return AdvancedCustomRoute{}, false
}

// SupportsPath reports whether any route matches requestPath.
func (c *AdvancedCustomConfig) SupportsPath(requestPath string) bool {
	_, ok := c.MatchPath(requestPath)
	return ok
}

// SupportsPathForModel reports whether any route matches requestPath and model.
func (c *AdvancedCustomConfig) SupportsPathForModel(requestPath string, model string) bool {
	_, ok := c.MatchPathForModel(requestPath, model)
	return ok
}

func (c *AdvancedCustomConfig) SupportedEndpointTypesForModel(model string) []types.EndpointType {
	if c == nil {
		return nil
	}
	model = strings.TrimSpace(model)
	endpoints := make([]types.EndpointType, 0, len(c.Routes))
	seen := make(map[types.EndpointType]struct{}, len(c.Routes))
	for _, route := range c.Routes {
		if !matchAdvancedCustomRouteModel(route.Models, model) {
			continue
		}
		endpointType, ok := advancedCustomEndpointTypeFromIncomingPath(strings.TrimSpace(route.IncomingPath))
		if !ok {
			continue
		}
		if _, exists := seen[endpointType]; exists {
			continue
		}
		seen[endpointType] = struct{}{}
		endpoints = append(endpoints, endpointType)
	}
	return endpoints
}

func advancedCustomEndpointTypeFromIncomingPath(incomingPath string) (types.EndpointType, bool) {
	switch incomingPath {
	case advancedCustomEndpointPathOpenAIChat:
		return types.EndpointTypeOpenAI, true
	case advancedCustomEndpointPathOpenAIResponses:
		return types.EndpointTypeOpenAIResponse, true
	case advancedCustomEndpointPathOpenAIResponsesCompact:
		return types.EndpointTypeOpenAIResponseCompact, true
	case advancedCustomEndpointPathOpenAIAlphaSearch:
		return types.EndpointTypeOpenAIAlphaSearch, true
	case advancedCustomEndpointPathClaudeMessages:
		return types.EndpointTypeAnthropic, true
	case advancedCustomEndpointPathJinaRerank:
		return types.EndpointTypeJinaRerank, true
	case advancedCustomEndpointPathImageGeneration:
		return types.EndpointTypeImageGeneration, true
	case advancedCustomEndpointPathEmbeddings:
		return types.EndpointTypeEmbeddings, true
	default:
		if isAdvancedCustomGeminiIncomingPath(incomingPath) {
			return types.EndpointTypeGemini, true
		}
		return "", false
	}
}

func isAdvancedCustomGeminiIncomingPath(incomingPath string) bool {
	if !strings.HasPrefix(incomingPath, "/v1beta/models/") {
		return false
	}
	return strings.Contains(incomingPath, ":generateContent") || strings.Contains(incomingPath, ":streamGenerateContent")
}

func matchAdvancedCustomRouteModel(models []string, model string) bool {
	normalizedModels := normalizeAdvancedCustomRouteModels(models)
	if len(normalizedModels) == 0 {
		return true
	}
	for _, allowedModel := range normalizedModels {
		if matchAdvancedCustomRouteModelRule(allowedModel, model) {
			return true
		}
	}
	return false
}

// advancedCustomModelRegexCache caches compiled route model patterns. Route model
// matching runs on the request hot path (distributor affinity, ability filtering,
// channel cache filtering, adaptor resolve), so patterns must not be recompiled per
// request. Invalid patterns are cached as nil to avoid recompiling them as well.
var advancedCustomModelRegexCache sync.Map // pattern string -> *regexp.Regexp (nil when invalid)

func compileAdvancedCustomModelRegex(pattern string) *regexp.Regexp {
	if cached, ok := advancedCustomModelRegexCache.Load(pattern); ok {
		re, _ := cached.(*regexp.Regexp)
		return re
	}
	re, err := regexp.Compile(pattern)
	if err != nil {
		re = nil
	}
	advancedCustomModelRegexCache.Store(pattern, re)
	return re
}

func matchAdvancedCustomRouteModelRule(rule string, model string) bool {
	if !strings.HasPrefix(rule, advancedCustomModelRegexPrefix) {
		return rule == model
	}
	pattern := strings.TrimPrefix(rule, advancedCustomModelRegexPrefix)
	if pattern == "" {
		return false
	}
	re := compileAdvancedCustomModelRegex(pattern)
	return re != nil && re.MatchString(model)
}

func matchAdvancedCustomIncomingPath(configuredPath string, requestPath string) bool {
	if matchAdvancedCustomIncomingPathTemplate(configuredPath, requestPath) {
		return true
	}
	if strings.Contains(configuredPath, ":generateContent") {
		streamPath := strings.Replace(configuredPath, ":generateContent", ":streamGenerateContent", 1)
		return matchAdvancedCustomIncomingPathTemplate(streamPath, requestPath)
	}
	return false
}

func matchAdvancedCustomIncomingPathTemplate(configuredPath string, requestPath string) bool {
	if !strings.Contains(configuredPath, advancedCustomModelPlaceholder) {
		return configuredPath == requestPath
	}

	parts := strings.Split(configuredPath, advancedCustomModelPlaceholder)
	if len(parts) != 2 {
		return false
	}
	if !strings.HasPrefix(requestPath, parts[0]) || !strings.HasSuffix(requestPath, parts[1]) {
		return false
	}

	model := strings.TrimSuffix(strings.TrimPrefix(requestPath, parts[0]), parts[1])
	return model != "" && !strings.Contains(model, "/")
}

func IsAdvancedCustomConverterAllowed(converter string) bool {
	switch converter {
	case advancedCustomConverterNone,
		advancedCustomConverterClaudeMessagesToOpenAIChat,
		advancedCustomConverterOpenAIChatToClaudeMessages,
		advancedCustomConverterOpenAIChatToOpenAIResponses,
		advancedCustomConverterOpenAIResponsesToOpenAIChat,
		advancedCustomConverterOpenAIResponsesToGemini,
		advancedCustomConverterGeminiContentToOpenAIChat,
		advancedCustomConverterOpenAIChatToGeminiContent:
		return true
	default:
		return false
	}
}

func (c *AdvancedCustomConfig) Validate() error {
	if c == nil {
		return fmt.Errorf("advanced_custom is required")
	}
	if len(c.Routes) == 0 {
		return fmt.Errorf("advanced_custom requires at least one route")
	}

	paths := make(map[string]*advancedCustomPathModelState, len(c.Routes))
	modelListRouteIndex := -1
	for i := range c.Routes {
		route := c.Routes[i]
		route.IncomingPath = strings.TrimSpace(route.IncomingPath)
		upstreamPath := strings.TrimSpace(route.UpstreamPath)
		route.Converter = strings.TrimSpace(route.Converter)
		if route.Converter == "" {
			route.Converter = advancedCustomConverterNone
		}

		if route.IncomingPath == "" {
			return fmt.Errorf("advanced_custom.advanced_routes[%d].incoming_path is required", i)
		}
		if !strings.HasPrefix(route.IncomingPath, "/") {
			return fmt.Errorf("advanced_custom.advanced_routes[%d].incoming_path must start with /", i)
		}
		if strings.Contains(route.IncomingPath, "?") {
			return fmt.Errorf("advanced_custom.advanced_routes[%d].incoming_path must not include query", i)
		}
		if route.IncomingPath == AdvancedCustomModelListPath {
			if modelListRouteIndex >= 0 {
				return fmt.Errorf("advanced_custom.advanced_routes[%d] duplicates the /v1/models route at advanced_routes[%d]", i, modelListRouteIndex)
			}
			modelListRouteIndex = i
			if len(normalizeAdvancedCustomRouteModels(route.Models)) > 0 {
				return fmt.Errorf("advanced_custom.advanced_routes[%d].models must be empty for /v1/models", i)
			}
			if route.Converter != advancedCustomConverterNone {
				return fmt.Errorf("advanced_custom.advanced_routes[%d].converter must be none for /v1/models", i)
			}
			if strings.Contains(upstreamPath, advancedCustomModelPlaceholder) {
				return fmt.Errorf("advanced_custom.advanced_routes[%d].upstream_path must not contain %s for /v1/models", i, advancedCustomModelPlaceholder)
			}
		}
		if err := validateAdvancedCustomRouteModels(i, route.IncomingPath, route.Models, paths); err != nil {
			return err
		}

		if upstreamPath == "" {
			return fmt.Errorf("advanced_custom.advanced_routes[%d].upstream_path is required", i)
		}
		if err := validateAdvancedCustomUpstreamTarget(i, upstreamPath); err != nil {
			return err
		}

		if !IsAdvancedCustomConverterAllowed(route.Converter) {
			return fmt.Errorf("advanced_custom.advanced_routes[%d].converter is not registered: %s", i, route.Converter)
		}
		if err := validateAdvancedCustomConverterPath(i, route.IncomingPath, route.Converter); err != nil {
			return err
		}
		if err := validateAdvancedCustomRouteAuth(i, route.Auth); err != nil {
			return err
		}
	}

	return nil
}

type advancedCustomPathModelState struct {
	catchAllIndex int
	modelIndexes  map[string]int
}

func validateAdvancedCustomRouteModels(index int, incomingPath string, models []string, paths map[string]*advancedCustomPathModelState) error {
	state := paths[incomingPath]
	if state == nil {
		state = &advancedCustomPathModelState{
			catchAllIndex: -1,
			modelIndexes:  make(map[string]int),
		}
		paths[incomingPath] = state
	}

	normalizedModels := normalizeAdvancedCustomRouteModels(models)
	if len(normalizedModels) == 0 {
		if state.catchAllIndex >= 0 {
			return fmt.Errorf("advanced_custom.advanced_routes[%d].models catch-all already exists for incoming_path: %s", index, incomingPath)
		}
		state.catchAllIndex = index
		return nil
	}

	if state.catchAllIndex >= 0 {
		return fmt.Errorf("advanced_custom.advanced_routes[%d].models catch-all route must be last for incoming_path: %s", index, incomingPath)
	}

	seenInRoute := make(map[string]struct{}, len(normalizedModels))
	for _, model := range normalizedModels {
		if err := validateAdvancedCustomRouteModelRule(index, incomingPath, model); err != nil {
			return err
		}
		if _, exists := seenInRoute[model]; exists {
			return fmt.Errorf("advanced_custom.advanced_routes[%d].models contains duplicate model for incoming_path %s: %s", index, incomingPath, model)
		}
		seenInRoute[model] = struct{}{}
		if existingIndex, exists := state.modelIndexes[model]; exists {
			return fmt.Errorf("advanced_custom.advanced_routes[%d].models overlaps with advanced_routes[%d] for incoming_path %s: %s", index, existingIndex, incomingPath, model)
		}
		state.modelIndexes[model] = index
	}
	return nil
}

func validateAdvancedCustomRouteModelRule(index int, incomingPath string, model string) error {
	if !strings.HasPrefix(model, advancedCustomModelRegexPrefix) {
		return nil
	}
	pattern := strings.TrimPrefix(model, advancedCustomModelRegexPrefix)
	if pattern == "" {
		return fmt.Errorf("advanced_custom.advanced_routes[%d].models regex is empty for incoming_path %s: %s", index, incomingPath, model)
	}
	if _, err := regexp.Compile(pattern); err != nil {
		return fmt.Errorf("advanced_custom.advanced_routes[%d].models regex is invalid for incoming_path %s: %s", index, incomingPath, model)
	}
	return nil
}

func normalizeAdvancedCustomRouteModels(models []string) []string {
	if len(models) == 0 {
		return nil
	}
	normalized := make([]string, 0, len(models))
	for _, model := range models {
		model = strings.TrimSpace(model)
		if model != "" {
			normalized = append(normalized, model)
		}
	}
	return normalized
}

func validateAdvancedCustomUpstreamTarget(index int, upstreamPath string) error {
	if strings.HasPrefix(upstreamPath, "/") {
		if strings.HasPrefix(upstreamPath, "//") {
			return fmt.Errorf("advanced_custom.advanced_routes[%d].upstream_path must be a full URL or a path starting with /", index)
		}
		return nil
	}

	parsedURL, err := url.Parse(upstreamPath)
	if err != nil || parsedURL.Scheme == "" || parsedURL.Host == "" {
		return fmt.Errorf("advanced_custom.advanced_routes[%d].upstream_path must be a full URL or a path starting with /", index)
	}
	if !strings.EqualFold(parsedURL.Scheme, "http") && !strings.EqualFold(parsedURL.Scheme, "https") {
		return fmt.Errorf("advanced_custom.advanced_routes[%d].upstream_path must use http or https", index)
	}
	return nil
}

func validateAdvancedCustomConverterPath(index int, incomingPath string, converter string) error {
	if incomingPath == advancedCustomEndpointPathOpenAIAlphaSearch {
		if converter == advancedCustomConverterNone {
			return nil
		}
		return fmt.Errorf("advanced_custom.advanced_routes[%d].converter does not match incoming_path: %s", index, converter)
	}
	switch converter {
	case advancedCustomConverterNone:
		return nil
	case advancedCustomConverterClaudeMessagesToOpenAIChat:
		if incomingPath == "/v1/messages" {
			return nil
		}
	case advancedCustomConverterOpenAIChatToClaudeMessages,
		advancedCustomConverterOpenAIChatToOpenAIResponses,
		advancedCustomConverterOpenAIChatToGeminiContent:
		if incomingPath == "/v1/chat/completions" {
			return nil
		}
	case advancedCustomConverterOpenAIResponsesToOpenAIChat:
		if incomingPath == "/v1/responses" {
			return nil
		}
	case advancedCustomConverterOpenAIResponsesToGemini:
		if incomingPath == "/v1/responses" {
			return nil
		}
	case advancedCustomConverterGeminiContentToOpenAIChat:
		if strings.Contains(incomingPath, ":generateContent") || strings.Contains(incomingPath, ":streamGenerateContent") {
			return nil
		}
	}
	return fmt.Errorf("advanced_custom.advanced_routes[%d].converter does not match incoming_path: %s", index, converter)
}

func validateAdvancedCustomRouteAuth(index int, auth *AdvancedCustomRouteAuth) error {
	if auth == nil {
		return nil
	}
	authType := strings.TrimSpace(auth.Type)
	switch authType {
	case AdvancedCustomAuthTypeNone:
		return nil
	case AdvancedCustomAuthTypeHeader, AdvancedCustomAuthTypeQuery:
		if strings.TrimSpace(auth.Name) == "" {
			return fmt.Errorf("advanced_custom.advanced_routes[%d].auth.name is required", index)
		}
		if strings.TrimSpace(auth.Value) == "" {
			return fmt.Errorf("advanced_custom.advanced_routes[%d].auth.value is required", index)
		}
		return nil
	default:
		return fmt.Errorf("advanced_custom.advanced_routes[%d].auth.type is invalid: %s", index, auth.Type)
	}
}
