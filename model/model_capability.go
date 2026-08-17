package model

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"slices"
	"strings"

	"github.com/QuantumNous/new-api/common"
)

const (
	ModelProtocolOpenAIChat        = "openai-chat"
	ModelProtocolOpenAIResponses   = "openai-responses"
	ModelProtocolAnthropicMessages = "anthropic-messages"
)

var modelEffortLevels = []string{"low", "medium", "high", "xhigh", "max"}

// ModelCapabilities is the authoritative static capability boundary for a
// model name or name rule. Runtime health and latency are intentionally kept
// elsewhere: observations must never widen this declared boundary.
type ModelCapabilities struct {
	ContextWindowTokens int64    `json:"context_window_tokens"`
	MaxOutputTokens     int64    `json:"max_output_tokens"`
	Protocols           []string `json:"protocols"`
	ThinkingModes       []string `json:"thinking_modes,omitempty"`
	EffortLevels        []string `json:"effort_levels,omitempty"`
	Tools               bool     `json:"tools,omitempty"`
	RequiredToolChoice  bool     `json:"required_tool_choice,omitempty"`
	ParallelTools       bool     `json:"parallel_tools,omitempty"`
	StructuredOutput    bool     `json:"structured_output,omitempty"`
	Reasoning           bool     `json:"reasoning,omitempty"`
	Streaming           bool     `json:"streaming,omitempty"`
	CacheRead           bool     `json:"cache_read,omitempty"`
	CacheWrite5m        bool     `json:"cache_write_5m,omitempty"`
	CacheWrite1h        bool     `json:"cache_write_1h,omitempty"`
}

type ResolvedModelCapabilities struct {
	SourceModelID int
	SourceRule    int
	Digest        string
	Capabilities  ModelCapabilities
}

func ParseModelCapabilities(value JSONValue) (*ModelCapabilities, error) {
	if len(value) == 0 || strings.TrimSpace(string(value)) == "null" {
		return nil, nil
	}
	capabilities := &ModelCapabilities{}
	if err := common.Unmarshal([]byte(value), capabilities); err != nil {
		return nil, fmt.Errorf("decode model capabilities: %w", err)
	}
	if err := capabilities.Validate(); err != nil {
		return nil, err
	}
	return capabilities, nil
}

func (c *ModelCapabilities) Validate() error {
	if c == nil {
		return fmt.Errorf("model capabilities are required")
	}
	if c.ContextWindowTokens <= 0 || c.MaxOutputTokens <= 0 || c.MaxOutputTokens > c.ContextWindowTokens {
		return fmt.Errorf("model capabilities have invalid token limits")
	}
	var err error
	c.Protocols, err = normalizeModelCapabilityList(c.Protocols,
		[]string{ModelProtocolOpenAIChat, ModelProtocolOpenAIResponses, ModelProtocolAnthropicMessages}, "protocols", true)
	if err != nil {
		return err
	}
	c.ThinkingModes, err = normalizeModelCapabilityList(c.ThinkingModes, []string{"enabled", "disabled"}, "thinking_modes", false)
	if err != nil {
		return err
	}
	c.EffortLevels, err = normalizeModelCapabilityList(c.EffortLevels, modelEffortLevels, "effort_levels", false)
	if err != nil {
		return err
	}
	if c.ParallelTools && !c.Tools {
		return fmt.Errorf("model capabilities cannot support parallel tools without tools")
	}
	if c.RequiredToolChoice && !c.Tools {
		return fmt.Errorf("model capabilities cannot support required tool choice without tools")
	}
	if c.Reasoning && len(c.ThinkingModes) == 0 {
		return fmt.Errorf("reasoning models must declare thinking_modes")
	}
	if !c.Reasoning && (len(c.ThinkingModes) > 0 || len(c.EffortLevels) > 0) {
		return fmt.Errorf("thinking_modes and effort_levels require reasoning support")
	}
	if (c.CacheWrite5m || c.CacheWrite1h) && !c.CacheRead {
		return fmt.Errorf("model capabilities cannot support cache writes without cache reads")
	}
	return nil
}

func normalizeModelCapabilityList(values, allowed []string, field string, required bool) ([]string, error) {
	if required && len(values) == 0 {
		return nil, fmt.Errorf("model capabilities %s are required", field)
	}
	normalized := make([]string, 0, len(values))
	seen := make(map[string]struct{}, len(values))
	for _, value := range values {
		value = strings.ToLower(strings.TrimSpace(value))
		if value == "" || !slices.Contains(allowed, value) {
			return nil, fmt.Errorf("model capabilities %s contain unsupported value %q", field, value)
		}
		if _, exists := seen[value]; exists {
			return nil, fmt.Errorf("model capabilities %s contain duplicate value %q", field, value)
		}
		seen[value] = struct{}{}
		normalized = append(normalized, value)
	}
	return normalized, nil
}

// ResolveModelCapabilities returns the most specific enabled model metadata
// rule: exact match first, then the longest matching prefix/contains/suffix
// rule. Equal-length rules use the newest row as the deterministic tie-breaker.
func ResolveModelCapabilities(modelName string) (*ResolvedModelCapabilities, error) {
	modelName = strings.TrimSpace(modelName)
	if modelName == "" {
		return nil, nil
	}
	var records []Model
	if err := DB.Select("id", "model_name", "name_rule", "capabilities").
		Where("status = ? AND capabilities IS NOT NULL AND capabilities <> ''", 1).
		Order("id DESC").Find(&records).Error; err != nil {
		return nil, err
	}
	bestIndex := -1
	bestLength := -1
	for i := range records {
		record := &records[i]
		matched := false
		switch record.NameRule {
		case NameRuleExact:
			if record.ModelName == modelName {
				capabilities, err := ParseModelCapabilities(record.Capabilities)
				if err != nil {
					return nil, fmt.Errorf("model %q: %w", record.ModelName, err)
				}
				return resolvedModelCapabilities(record, capabilities)
			}
		case NameRulePrefix:
			matched = strings.HasPrefix(modelName, record.ModelName)
		case NameRuleContains:
			matched = strings.Contains(modelName, record.ModelName)
		case NameRuleSuffix:
			matched = strings.HasSuffix(modelName, record.ModelName)
		}
		if matched && len(record.ModelName) > bestLength {
			bestIndex = i
			bestLength = len(record.ModelName)
		}
	}
	if bestIndex < 0 {
		return nil, nil
	}
	capabilities, err := ParseModelCapabilities(records[bestIndex].Capabilities)
	if err != nil {
		return nil, fmt.Errorf("model %q: %w", records[bestIndex].ModelName, err)
	}
	return resolvedModelCapabilities(&records[bestIndex], capabilities)
}

func resolvedModelCapabilities(record *Model, capabilities *ModelCapabilities) (*ResolvedModelCapabilities, error) {
	encoded, err := common.Marshal(capabilities)
	if err != nil {
		return nil, fmt.Errorf("encode model capabilities: %w", err)
	}
	digest := sha256.Sum256(encoded)
	return &ResolvedModelCapabilities{
		SourceModelID: record.Id,
		SourceRule:    record.NameRule,
		Digest:        hex.EncodeToString(digest[:]),
		Capabilities:  *capabilities,
	}, nil
}
