package canonical

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"time"

	kitutil "github.com/QuantumNous/new-api/relaykit/relayconvert/kitutil"
)

const (
	VirtualCacheMiss = "miss"
	VirtualCacheHit  = "hit"
)

// PrefixUnit is the smallest billable, deterministic portion of a canonical
// request. Provider artifacts are intentionally excluded.
type PrefixUnit struct {
	Kind string `json:"kind"`
	Part any    `json:"part"`
}

type PrefixCheckpoint struct {
	Index      int    `json:"index"`
	TokenHash  string `json:"token_hash"`
	TokenCount int64  `json:"token_count"`
}

// PrefixChain makes exact-prefix identity explicit: each checkpoint commits to
// the previous checkpoint, so a changed unit invalidates only its suffix.
func (s State) PrefixChain(key []byte, tenant, virtualModel, contract, tokenizer string, tokenCounts []int64) ([]PrefixCheckpoint, error) {
	if len(key) == 0 || tenant == "" || virtualModel == "" || contract == "" || tokenizer == "" {
		return nil, errors.New("incomplete virtual cache identity")
	}
	if err := s.Validate(); err != nil {
		return nil, err
	}
	units := s.prefixUnits()
	if len(tokenCounts) != 0 && len(tokenCounts) != len(units) {
		return nil, fmt.Errorf("token count length %d, expected %d", len(tokenCounts), len(units))
	}
	previous := []byte(contract + "\x00" + tokenizer + "\x00" + virtualModel)
	chain := make([]PrefixCheckpoint, 0, len(units))
	cumulativeTokens := int64(0)
	for i, unit := range units {
		encoded, err := kitutil.Marshal(struct {
			Tenant   string     `json:"tenant"`
			Previous []byte     `json:"previous"`
			Unit     PrefixUnit `json:"unit"`
		}{tenant, previous, unit})
		if err != nil {
			return nil, err
		}
		h := hmac.New(sha256.New, key)
		_, _ = h.Write(encoded)
		previous = h.Sum(nil)
		count := int64(0)
		if len(tokenCounts) != 0 {
			count = tokenCounts[i]
			if count < 0 {
				return nil, errors.New("negative virtual token count")
			}
		}
		cumulativeTokens += count
		chain = append(chain, PrefixCheckpoint{Index: i, TokenHash: hex.EncodeToString(previous), TokenCount: cumulativeTokens})
	}
	return chain, nil
}

func (s State) PrefixUnits() []PrefixUnit {
	return append([]PrefixUnit(nil), s.prefixUnits()...)
}

func (s State) prefixUnits() []PrefixUnit {
	units := make([]PrefixUnit, 0, len(s.Instructions)+len(s.Tools)+len(s.Turns))
	for _, part := range s.Instructions {
		units = append(units, PrefixUnit{Kind: PartInstructions, Part: part})
	}
	for _, tool := range s.Tools {
		units = append(units, PrefixUnit{Kind: PartToolDefinitions, Part: tool})
	}
	for _, turn := range s.Turns {
		units = append(units, PrefixUnit{Kind: "turn", Part: turn})
	}
	return units
}

type CacheQuote struct {
	RequestID   string
	PrefixHash  string
	Status      string
	TotalTokens int64
	ReadTokens  int64
	WriteTokens int64
	ExpiresAt   time.Time
}

func (q CacheQuote) Validate(now time.Time) error {
	if q.RequestID == "" || q.PrefixHash == "" || (q.Status != VirtualCacheHit && q.Status != VirtualCacheMiss) {
		return errors.New("invalid virtual cache quote")
	}
	if q.TotalTokens < 0 || q.ReadTokens < 0 || q.WriteTokens < 0 || q.ReadTokens+q.WriteTokens != q.TotalTokens || !q.ExpiresAt.After(now) {
		return errors.New("invalid virtual cache quote amounts or expiry")
	}
	return nil
}

// CommitDecision is deliberately pure. Persistence (Valkey/SQL) can implement
// this state transition atomically without embedding storage concerns here.
func CommitDecision(quote CacheQuote, requestID, prefixHash string, now time.Time) error {
	if err := quote.Validate(now); err != nil {
		return err
	}
	if quote.RequestID != requestID || quote.PrefixHash != prefixHash {
		return errors.New("virtual cache quote commitment mismatch")
	}
	return nil
}
