package canonical

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"fmt"

	kitutil "github.com/QuantumNous/new-api/relaykit/relayconvert/kitutil"
)

// PrefixIdentity is an exact, tenant-scoped identity for the virtual cache.
// It intentionally excludes provider artifacts and RouterDC embeddings.
func (s State) PrefixIdentity(key []byte, tenantScope, virtualModel, tokenizerRevision string) (string, error) {
	if len(key) == 0 {
		return "", fmt.Errorf("prefix HMAC key is empty")
	}
	if tenantScope == "" || virtualModel == "" || tokenizerRevision == "" {
		return "", fmt.Errorf("prefix identity scope is incomplete")
	}
	if err := s.Validate(); err != nil {
		return "", err
	}
	canonical, err := kitutil.Marshal(struct {
		Schema       string           `json:"schema"`
		Model        string           `json:"model"`
		Tokenizer    string           `json:"tokenizer"`
		Instructions []Part           `json:"instructions,omitempty"`
		Turns        []Turn           `json:"turns"`
		Tools        []ToolDefinition `json:"tools,omitempty"`
		Thinking     ThinkingIntent   `json:"thinking,omitempty"`
	}{s.SchemaVersion, virtualModel, tokenizerRevision, s.Instructions, s.Turns, s.Tools, s.Thinking})
	if err != nil {
		return "", err
	}
	h := hmac.New(sha256.New, key)
	_, _ = h.Write([]byte(tenantScope))
	_, _ = h.Write([]byte{0})
	_, _ = h.Write(canonical)
	return hex.EncodeToString(h.Sum(nil)), nil
}
