package routeplan

import (
	"fmt"
	"slices"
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

// ContractProfileRequirements returns every thinking profile promised by a
// virtual model contract in canonical order. Empty mode or effort lists mean
// unrestricted support, matching contract validation at request time.
func ContractProfileRequirements(contract *VirtualModelContract) ([]Requirements, error) {
	if contract == nil {
		return nil, fmt.Errorf("virtual model contract is required")
	}
	thinkingModes := contract.ThinkingModes
	if len(thinkingModes) == 0 {
		thinkingModes = []string{ThinkingDisabled, ThinkingEnabled}
	}
	effortLevels := contract.EffortLevels
	if len(effortLevels) == 0 {
		effortLevels = VirtualEffortLevels
	}
	profiles := make([]Requirements, 0, 1+len(effortLevels))
	if slices.Contains(thinkingModes, ThinkingDisabled) {
		profiles = append(profiles, Requirements{
			ThinkingMode: ThinkingDisabled, RequiredToolChoice: contract.RequiredToolChoice,
		})
	}
	if slices.Contains(thinkingModes, ThinkingEnabled) {
		for _, effort := range VirtualEffortLevels {
			if slices.Contains(effortLevels, effort) {
				profiles = append(profiles, Requirements{
					ThinkingMode: ThinkingEnabled, ResolvedEffort: effort, Reasoning: true,
					RequiredToolChoice: contract.RequiredToolChoice,
				})
			}
		}
	}
	if len(profiles) == 0 {
		return nil, fmt.Errorf("virtual model contract has no thinking profiles")
	}
	return profiles, nil
}
