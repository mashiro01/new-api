package claude

import (
	"fmt"
	"strings"

	"github.com/QuantumNous/new-api/relaykit/dto"
	kitutil "github.com/QuantumNous/new-api/relaykit/relayconvert/kitutil"
)

// ApplyReasoningControls maps OpenAI reasoning controls to Claude's adaptive
// thinking protocol. Candidate capability filtering must ensure the selected
// Claude model supports the resolved effort tier.
func ApplyReasoningControls(request *dto.ClaudeRequest, effort string) error {
	if request == nil {
		return fmt.Errorf("claude request is nil")
	}
	effort = strings.ToLower(strings.TrimSpace(effort))
	switch effort {
	case "":
		return nil
	case "none":
		request.Thinking = &dto.Thinking{Type: "disabled"}
		return nil
	case "minimal":
		effort = "low"
	case "low", "medium", "high", "xhigh", "max":
	default:
		return fmt.Errorf("unsupported reasoning effort %q", effort)
	}

	request.Thinking = &dto.Thinking{Type: "adaptive", Display: "summarized"}
	request.Temperature = nil
	request.TopP = nil
	request.TopK = nil
	outputConfig := make(map[string]any)
	if len(request.OutputConfig) > 0 {
		if err := kitutil.Unmarshal(request.OutputConfig, &outputConfig); err != nil {
			return fmt.Errorf("decode output_config: %w", err)
		}
	}
	outputConfig["effort"] = effort
	encoded, err := kitutil.Marshal(outputConfig)
	if err != nil {
		return fmt.Errorf("encode output_config: %w", err)
	}
	request.OutputConfig = encoded
	return nil
}

func ApplyThinkingControl(request *dto.ClaudeRequest, thinkingType string) error {
	if request == nil {
		return fmt.Errorf("claude request is nil")
	}
	switch strings.ToLower(strings.TrimSpace(thinkingType)) {
	case "", "auto":
		return nil
	case "enabled", "adaptive", "on", "true":
		request.Thinking = &dto.Thinking{Type: "adaptive", Display: "summarized"}
		request.Temperature = nil
		request.TopP = nil
		request.TopK = nil
		return nil
	case "disabled", "off", "false":
		request.Thinking = &dto.Thinking{Type: "disabled"}
		return nil
	default:
		return fmt.Errorf("unsupported thinking value %q", thinkingType)
	}
}
