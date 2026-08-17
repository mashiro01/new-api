package cache

import (
	"encoding/json"

	"github.com/QuantumNous/new-api/relaykit/relayconvert/kitutil"
)

// ValidControl reports whether raw is a cache-control directive that can be
// translated across the currently supported Chat and Claude wire contracts.
// Native pass-through deliberately does not use this validation: the native
// provider remains authoritative for its own extensions and future values.
func ValidControl(raw json.RawMessage) bool {
	if len(raw) == 0 {
		return false
	}

	var directive struct {
		Type string `json:"type"`
	}
	if err := kitutil.Unmarshal(raw, &directive); err != nil {
		return false
	}
	return directive.Type == "ephemeral"
}
