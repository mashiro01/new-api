package service

import (
	"errors"
	"fmt"
	"math"
	"strings"
)

const canonicalCompactionActionVersion = "canonical-compaction-v1"

var (
	ErrCanonicalCompactionTriggerInvalid = errors.New("canonical compaction trigger is invalid")
)

// CanonicalCompactionState describes the server-side half of an automatic
// compaction handshake. The gateway can detect that a durable conversation no
// longer fits, but it must not claim that compaction completed without a
// portable replacement state.
type CanonicalCompactionState string

const (
	CanonicalCompactionStateIdle    CanonicalCompactionState = "idle"
	CanonicalCompactionStatePending CanonicalCompactionState = "pending"
)

// CanonicalCompactionAction is a deterministic, provider-independent action
// returned before dispatch when a resumed durable conversation exceeds the
// virtual model context envelope. It intentionally carries no generated
// summary or provider artifact.
type CanonicalCompactionAction struct {
	Version              string                   `json:"version"`
	State                CanonicalCompactionState `json:"state"`
	Reason               string                   `json:"reason"`
	ConversationID       string                   `json:"conversation_id"`
	ParentResponseID     string                   `json:"parent_response_id"`
	ParentRevision       string                   `json:"parent_revision"`
	InputTokens          int64                    `json:"input_tokens"`
	ReservedOutputTokens int64                    `json:"reserved_output_tokens"`
	ContextWindowTokens  int64                    `json:"context_window_tokens"`
	RequiredTokens       int64                    `json:"required_tokens"`
}

// CanonicalCompactionDecision is the result of evaluating the virtual context
// contract. Trigger is true only for an already-resolved durable parent whose
// canonical input plus reserved output cannot fit in that contract.
type CanonicalCompactionDecision struct {
	Trigger bool
	Action  CanonicalCompactionAction
}

// EvaluateCanonicalCompactionTrigger never invokes a provider or mutates
// canonical state. A missing parent deliberately produces no trigger: an
// oversized initial request is a normal contract violation, not evidence that
// the gateway may invent a checkpoint.
func EvaluateCanonicalCompactionTrigger(
	parent *CanonicalConversationSnapshot,
	inputTokens, reservedOutputTokens, contextWindowTokens int64,
) (CanonicalCompactionDecision, error) {
	if inputTokens < 0 || reservedOutputTokens < 0 || contextWindowTokens <= 0 {
		return CanonicalCompactionDecision{}, fmt.Errorf(
			"%w: token values must be non-negative and context window must be positive",
			ErrCanonicalCompactionTriggerInvalid,
		)
	}
	if parent == nil {
		return CanonicalCompactionDecision{Action: CanonicalCompactionAction{
			Version: canonicalCompactionActionVersion,
			State:   CanonicalCompactionStateIdle,
		}}, nil
	}
	if strings.TrimSpace(parent.ConversationID) == "" ||
		strings.TrimSpace(parent.ResponseID) == "" ||
		strings.TrimSpace(parent.CanonicalRevision) == "" ||
		parent.State.Revision != parent.CanonicalRevision {
		return CanonicalCompactionDecision{}, fmt.Errorf(
			"%w: durable parent identity or revision is incomplete",
			ErrCanonicalCompactionTriggerInvalid,
		)
	}
	if inputTokens > math.MaxInt64-reservedOutputTokens {
		return CanonicalCompactionDecision{}, fmt.Errorf(
			"%w: token total overflows int64",
			ErrCanonicalCompactionTriggerInvalid,
		)
	}
	requiredTokens := inputTokens + reservedOutputTokens
	if requiredTokens <= contextWindowTokens {
		return CanonicalCompactionDecision{Action: CanonicalCompactionAction{
			Version: canonicalCompactionActionVersion,
			State:   CanonicalCompactionStateIdle,
		}}, nil
	}
	return CanonicalCompactionDecision{
		Trigger: true,
		Action: CanonicalCompactionAction{
			Version:              canonicalCompactionActionVersion,
			State:                CanonicalCompactionStatePending,
			Reason:               "context_window_exceeded",
			ConversationID:       parent.ConversationID,
			ParentResponseID:     parent.ResponseID,
			ParentRevision:       parent.CanonicalRevision,
			InputTokens:          inputTokens,
			ReservedOutputTokens: reservedOutputTokens,
			ContextWindowTokens:  contextWindowTokens,
			RequiredTokens:       requiredTokens,
		},
	}, nil
}
