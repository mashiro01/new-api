package service

import (
	"math"
	"testing"

	"github.com/QuantumNous/new-api/relaykit/relayconvert/canonical"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestEvaluateCanonicalCompactionTriggerStaysIdleWithoutDurableParent(t *testing.T) {
	decision, err := EvaluateCanonicalCompactionTrigger(nil, 101, 10, 100)
	require.NoError(t, err)
	assert.False(t, decision.Trigger)
	assert.Equal(t, CanonicalCompactionStateIdle, decision.Action.State)
	assert.Empty(t, decision.Action.ConversationID)
}

func TestEvaluateCanonicalCompactionTriggerUsesVirtualContextEnvelope(t *testing.T) {
	parent := canonicalCompactionTestSnapshot(t, "conv-1", "response-1")

	tests := []struct {
		name           string
		inputTokens    int64
		reservedOutput int64
		trigger        bool
	}{
		{name: "fits exactly", inputTokens: 90, reservedOutput: 10, trigger: false},
		{name: "exceeds by one", inputTokens: 91, reservedOutput: 10, trigger: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			decision, err := EvaluateCanonicalCompactionTrigger(parent, tt.inputTokens, tt.reservedOutput, 100)
			require.NoError(t, err)
			assert.Equal(t, tt.trigger, decision.Trigger)
			if !tt.trigger {
				assert.Equal(t, CanonicalCompactionStateIdle, decision.Action.State)
				return
			}
			assert.Equal(t, CanonicalCompactionStatePending, decision.Action.State)
			assert.Equal(t, "context_window_exceeded", decision.Action.Reason)
			assert.Equal(t, parent.ResponseID, decision.Action.ParentResponseID)
			assert.Equal(t, parent.CanonicalRevision, decision.Action.ParentRevision)
			assert.Equal(t, int64(101), decision.Action.RequiredTokens)
		})
	}
}

func TestEvaluateCanonicalCompactionTriggerRejectsInvalidInputs(t *testing.T) {
	parent := canonicalCompactionTestSnapshot(t, "conv-1", "response-1")
	tests := []struct {
		name          string
		parent        *CanonicalConversationSnapshot
		inputTokens   int64
		reserved      int64
		contextWindow int64
	}{
		{name: "negative input", parent: parent, inputTokens: -1, reserved: 1, contextWindow: 100},
		{name: "negative output", parent: parent, inputTokens: 1, reserved: -1, contextWindow: 100},
		{name: "missing context window", parent: parent, inputTokens: 1, reserved: 1, contextWindow: 0},
		{name: "sum overflow", parent: parent, inputTokens: math.MaxInt64, reserved: 1, contextWindow: math.MaxInt64},
		{name: "invalid parent revision", parent: &CanonicalConversationSnapshot{ConversationID: "conv-1", ResponseID: "response-1", CanonicalRevision: "revision", State: canonical.State{Revision: "other"}}, inputTokens: 1, reserved: 1, contextWindow: 100},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := EvaluateCanonicalCompactionTrigger(tt.parent, tt.inputTokens, tt.reserved, tt.contextWindow)
			assert.ErrorIs(t, err, ErrCanonicalCompactionTriggerInvalid)
		})
	}
}

func TestEvaluateCanonicalCompactionTriggerAfterPortableCheckpointCanProceed(t *testing.T) {
	parentState := canonicalConversationTestState(t, "old question", "old answer")
	compactState, err := CanonicalStateFromPortableCompaction(parentState, []byte(`[
		{"type":"message","role":"assistant","content":[{"type":"output_text","text":"summary"}]}
	]`))
	require.NoError(t, err)
	parent := &CanonicalConversationSnapshot{
		ConversationID: "conv-1", ResponseID: "checkpoint-1", CanonicalRevision: compactState.Revision,
		State: compactState,
	}

	decision, err := EvaluateCanonicalCompactionTrigger(parent, 80, 20, 100)
	require.NoError(t, err)
	assert.False(t, decision.Trigger, "a verified portable checkpoint is evaluated as the new active parent")
}

func canonicalCompactionTestSnapshot(t *testing.T, conversationID, responseID string) *CanonicalConversationSnapshot {
	t.Helper()
	state := canonicalConversationTestState(t, "question", "answer")
	return &CanonicalConversationSnapshot{
		ConversationID: conversationID, ResponseID: responseID, CanonicalRevision: state.Revision, State: state,
	}
}
