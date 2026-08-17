package canonical

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestExecutionRejectsPartialCompletionAndDuplicateSequence(t *testing.T) {
	execution := NewExecution("resp-1", "rev-0")
	require.NoError(t, execution.Advance(StatusRouting))
	require.NoError(t, execution.Advance(StatusUpstreamStarted))
	require.NoError(t, execution.AppendCheckpoint(Checkpoint{Sequence: 1, Parts: []Part{{Kind: PartText, Text: "partial"}}}))
	assert.Equal(t, StatusStreaming, execution.Status)
	require.NoError(t, execution.AppendCheckpoint(Checkpoint{Sequence: 1, Parts: []Part{{Kind: PartText, Text: "partial"}}}))
	assert.Error(t, execution.Advance(StatusCompleted))
	assert.Error(t, execution.AppendCheckpoint(Checkpoint{Sequence: 1, Parts: []Part{{Kind: PartText, Text: "duplicate"}}, Complete: true}))
	require.NoError(t, execution.AppendCheckpoint(Checkpoint{Sequence: 2, Parts: []Part{{Kind: PartToolCallBatch, CallID: "call-1"}}, Complete: true}))
	require.NoError(t, execution.Advance(StatusCompleted))
	assert.Error(t, execution.AppendCheckpoint(Checkpoint{Sequence: 3, Parts: []Part{{Kind: PartText, Text: "late"}}, Complete: true}))
}

func TestExecutionCommitPublishesResponseArtifactUsageAndRevisionTogether(t *testing.T) {
	state := New()
	state.Turns = []Turn{{Role: "user", Parts: []Part{{Kind: PartText, Role: "user", Text: "continue"}}}}
	require.NoError(t, state.Finalize())
	parent := state.Revision
	execution := NewExecution("resp-1", parent)
	require.NoError(t, execution.Advance(StatusRouting))
	require.NoError(t, execution.Advance(StatusUpstreamStarted))
	require.NoError(t, execution.SetCompleteResponse([]Part{{Kind: PartVisibleReasoning, Role: "assistant", Text: "inspect"}, {Kind: PartText, Role: "assistant", Text: "done"}}))
	require.NoError(t, execution.AppendArtifact(Artifact{
		Provider: "anthropic", Protocol: "messages", TurnIndex: 0, PartIndex: 0,
		RawPayload: json.RawMessage(`{"type":"thinking","thinking":"inspect","signature":"opaque"}`), Lifecycle: "complete",
	}))
	require.NoError(t, execution.CommitResponse(&state, map[string]int{"input_tokens": 12}))

	require.NotNil(t, execution.Commit)
	assert.Equal(t, parent, execution.Commit.ParentRevision)
	assert.Equal(t, state.Revision, execution.Commit.CanonicalRevision)
	assert.NotEqual(t, parent, state.Revision)
	require.Len(t, state.Turns, 2)
	require.Len(t, state.Artifacts, 1)
	assert.Equal(t, 1, state.Artifacts[0].TurnIndex)
	assert.JSONEq(t, `{"input_tokens":12}`, string(execution.Commit.Usage))
}

func TestExecutionCommitRejectsParentRevisionMismatchWithoutMutation(t *testing.T) {
	state := New()
	state.Turns = []Turn{{Role: "user", Parts: []Part{{Kind: PartText, Role: "user", Text: "one"}}}}
	require.NoError(t, state.Finalize())
	original := state
	execution := NewExecution("resp-1", "different-revision")
	require.NoError(t, execution.Advance(StatusRouting))
	require.NoError(t, execution.Advance(StatusUpstreamStarted))
	require.NoError(t, execution.SetCompleteResponse([]Part{{Kind: PartText, Role: "assistant", Text: "two"}}))

	assert.ErrorContains(t, execution.CommitResponse(&state, nil), "parent revision mismatch")
	assert.Equal(t, original, state)
	assert.Nil(t, execution.Commit)
}

func TestExecutionAccumulatesTextReasoningAndCompleteToolArguments(t *testing.T) {
	execution := NewExecution("resp-1", "rev-0")
	require.NoError(t, execution.Advance(StatusRouting))
	require.NoError(t, execution.Advance(StatusUpstreamStarted))
	require.NoError(t, execution.AppendTextDelta("assistant", "inspect ", true))
	require.NoError(t, execution.AppendTextDelta("assistant", "done", true))
	require.NoError(t, execution.AppendTextDelta("assistant", "result", false))
	require.NoError(t, execution.AppendToolCallDelta(2, "call-1", "write_file", `{"path":`))
	require.NoError(t, execution.AppendToolCallDelta(2, "", "", `"main.go"}`))
	require.NoError(t, execution.CompleteStream())

	checkpoint := execution.Checkpoints[len(execution.Checkpoints)-1]
	require.True(t, checkpoint.Complete)
	require.Len(t, checkpoint.Parts, 3)
	assert.Equal(t, "inspect done", checkpoint.Parts[0].Text)
	assert.Equal(t, "result", checkpoint.Parts[1].Text)
	assert.Equal(t, "main.go", checkpoint.Parts[2].Arguments["path"])
	require.NoError(t, execution.Advance(StatusCompleted))
}

func TestExecutionKeepsStreamedRefusalOutOfOrdinaryText(t *testing.T) {
	execution := NewExecution("resp-1", "rev-0")
	require.NoError(t, execution.Advance(StatusRouting))
	require.NoError(t, execution.Advance(StatusUpstreamStarted))
	require.NoError(t, execution.AppendRefusalDelta("assistant", "I cannot "))
	require.NoError(t, execution.AppendRefusalDelta("assistant", "help."))
	require.NoError(t, execution.AppendRefusalDone("assistant", "I cannot help."))
	require.NoError(t, execution.CompleteStream())

	checkpoint := execution.Checkpoints[len(execution.Checkpoints)-1]
	require.True(t, checkpoint.Complete)
	require.Len(t, checkpoint.Parts, 1)
	assert.Equal(t, PartRefusal, checkpoint.Parts[0].Kind)
	assert.Equal(t, "I cannot help.", checkpoint.Parts[0].Text)
	assert.Empty(t, execution.Accumulator.Text.String())
}

func TestExecutionRejectsIncompleteToolArgumentsAtStreamBoundary(t *testing.T) {
	execution := NewExecution("resp-1", "rev-0")
	require.NoError(t, execution.Advance(StatusRouting))
	require.NoError(t, execution.Advance(StatusUpstreamStarted))
	require.NoError(t, execution.AppendToolCallDelta(0, "call-1", "write_file", `{"path":`))

	assert.ErrorContains(t, execution.CompleteStream(), "incomplete arguments")
	assert.Error(t, execution.Advance(StatusCompleted))
}

func TestExecutionCheckpointIdempotencyIncludesPortablePayload(t *testing.T) {
	execution := NewExecution("resp-1", "rev-0")
	require.NoError(t, execution.Advance(StatusRouting))
	require.NoError(t, execution.Advance(StatusUpstreamStarted))
	first := Checkpoint{Sequence: 1, Parts: []Part{{Kind: PartToolResult, CallID: "call-1", Result: map[string]any{"exit_code": 0}}}, Complete: true}
	require.NoError(t, execution.AppendCheckpoint(first))

	conflict := first
	conflict.Parts = []Part{{Kind: PartToolResult, CallID: "call-1", Result: map[string]any{"exit_code": 1}}}
	assert.ErrorContains(t, execution.AppendCheckpoint(conflict), "conflicting checkpoint")
}
