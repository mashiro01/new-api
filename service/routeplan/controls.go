package routeplan

import (
	"fmt"
	"strings"
)

const (
	ThinkingEnabled  = "enabled"
	ThinkingDisabled = "disabled"

	EffortLow    = "low"
	EffortMedium = "medium"
	EffortHigh   = "high"
	EffortXHigh  = "xhigh"
	EffortMax    = "max"
)

var VirtualEffortLevels = []string{EffortLow, EffortMedium, EffortHigh, EffortXHigh, EffortMax}

// NormalizeThinking converts protocol spellings into the virtual model's two
// stable thinking states. An empty value means the client omitted the control.
func NormalizeThinking(value string) (string, error) {
	switch strings.ToLower(strings.TrimSpace(value)) {
	case "":
		return "", nil
	case ThinkingEnabled, "adaptive", "on", "true":
		return ThinkingEnabled, nil
	case ThinkingDisabled, "off", "false":
		return ThinkingDisabled, nil
	default:
		return "", fmt.Errorf("unsupported thinking value %q", value)
	}
}

// NormalizeEffort keeps provider aliases out of the virtual contract. OpenAI's
// none toggles thinking off and minimal is the low virtual effort tier.
func NormalizeEffort(value string) (effort string, thinking string, err error) {
	switch strings.ToLower(strings.TrimSpace(value)) {
	case "":
		return "", "", nil
	case "none":
		return "", ThinkingDisabled, nil
	case "minimal":
		return EffortLow, ThinkingEnabled, nil
	case EffortLow, EffortMedium, EffortHigh, EffortXHigh, EffortMax:
		return strings.ToLower(strings.TrimSpace(value)), ThinkingEnabled, nil
	default:
		return "", "", fmt.Errorf("unsupported effort value %q", value)
	}
}

func IsVirtualEffort(value string) bool {
	for _, level := range VirtualEffortLevels {
		if value == level {
			return true
		}
	}
	return false
}
