package canonical

import (
	"encoding/json"
	"fmt"
	"reflect"
	"sort"
	"strings"

	kitutil "github.com/QuantumNous/new-api/relaykit/relayconvert/kitutil"
)

type ExecutionStatus string

const (
	StatusAccepted        ExecutionStatus = "accepted"
	StatusRouting         ExecutionStatus = "routing"
	StatusUpstreamStarted ExecutionStatus = "upstream_started"
	StatusStreaming       ExecutionStatus = "streaming"
	StatusCompleted       ExecutionStatus = "completed"
	StatusIncomplete      ExecutionStatus = "incomplete"
	StatusFailed          ExecutionStatus = "failed"
)

// Checkpoint is a durable stream boundary. Partial text is observable for
// resume/debugging but cannot be projected into the next provider turn until
// Complete is true.
type Checkpoint struct {
	Sequence uint64 `json:"sequence"`
	Parts    []Part `json:"parts"`
	Complete bool   `json:"complete"`
}

type Execution struct {
	ResponseID        string            `json:"response_id"`
	ParentRevision    string            `json:"parent_revision,omitempty"`
	CanonicalRevision string            `json:"canonical_revision,omitempty"`
	Status            ExecutionStatus   `json:"status"`
	NextSequence      uint64            `json:"next_sequence"`
	Checkpoints       []Checkpoint      `json:"checkpoints,omitempty"`
	ResponseArtifacts []Artifact        `json:"response_artifacts,omitempty"`
	Commit            *ResponseCommit   `json:"commit,omitempty"`
	Accumulator       StreamAccumulator `json:"-"`
}

type ResponseCommit struct {
	ParentRevision    string          `json:"parent_revision"`
	CanonicalRevision string          `json:"canonical_revision"`
	Checkpoint        Checkpoint      `json:"checkpoint"`
	Artifacts         []Artifact      `json:"artifacts,omitempty"`
	Usage             json.RawMessage `json:"usage,omitempty"`
}

type StreamAccumulator struct {
	Text      strings.Builder
	Refusal   strings.Builder
	Reasoning strings.Builder
	ToolCalls map[int]*ToolCallAccumulator
}

type ToolCallAccumulator struct {
	CallID    string
	Name      string
	Arguments strings.Builder
}

func NewExecution(responseID, parentRevision string) Execution {
	return Execution{ResponseID: responseID, ParentRevision: parentRevision, Status: StatusAccepted, NextSequence: 1}
}

func (e *Execution) Advance(status ExecutionStatus) error {
	if e == nil {
		return fmt.Errorf("execution is nil")
	}
	if !validStatus(status) {
		return fmt.Errorf("unknown execution status %q", status)
	}
	if terminal(e.Status) {
		return fmt.Errorf("execution already terminal: %s", e.Status)
	}
	if !validTransition(e.Status, status) {
		return fmt.Errorf("invalid execution transition %s to %s", e.Status, status)
	}
	if status == StatusCompleted && len(e.Checkpoints) > 0 && !e.Checkpoints[len(e.Checkpoints)-1].Complete {
		return fmt.Errorf("cannot complete with partial checkpoint")
	}
	e.Status = status
	return nil
}

func validTransition(from, to ExecutionStatus) bool {
	if from == to {
		return from == StatusRouting || from == StatusUpstreamStarted || from == StatusStreaming
	}
	switch from {
	case StatusAccepted:
		return to == StatusRouting || to == StatusFailed
	case StatusRouting:
		return to == StatusUpstreamStarted || to == StatusFailed
	case StatusUpstreamStarted:
		return to == StatusStreaming || to == StatusCompleted || to == StatusIncomplete || to == StatusFailed
	case StatusStreaming:
		return to == StatusCompleted || to == StatusIncomplete || to == StatusFailed
	default:
		return false
	}
}

func (e *Execution) AppendCheckpoint(checkpoint Checkpoint) error {
	if e == nil {
		return fmt.Errorf("execution is nil")
	}
	if terminal(e.Status) {
		return fmt.Errorf("cannot append to terminal execution")
	}
	if checkpoint.Sequence < e.NextSequence {
		for _, existing := range e.Checkpoints {
			if existing.Sequence == checkpoint.Sequence {
				if sameCheckpoint(existing, checkpoint) {
					return nil
				}
				return fmt.Errorf("conflicting checkpoint sequence %d", checkpoint.Sequence)
			}
		}
		return fmt.Errorf("checkpoint sequence %d already committed", checkpoint.Sequence)
	}
	if checkpoint.Sequence != e.NextSequence {
		return fmt.Errorf("checkpoint sequence %d, expected %d", checkpoint.Sequence, e.NextSequence)
	}
	if len(checkpoint.Parts) == 0 {
		return fmt.Errorf("checkpoint has no parts")
	}
	e.Checkpoints = append(e.Checkpoints, checkpoint)
	e.NextSequence++
	if e.Status == StatusUpstreamStarted {
		e.Status = StatusStreaming
	}
	return nil
}

func (e *Execution) AppendArtifact(artifact Artifact) error {
	if e == nil {
		return fmt.Errorf("execution is nil")
	}
	if terminal(e.Status) {
		return fmt.Errorf("cannot append artifact to terminal execution")
	}
	if artifact.Provider == "" || artifact.Protocol == "" {
		return fmt.Errorf("artifact provider and protocol are required")
	}
	if artifact.Lifecycle != "complete" {
		return fmt.Errorf("only complete artifacts can be committed")
	}
	for _, existing := range e.ResponseArtifacts {
		if reflect.DeepEqual(existing, artifact) {
			return nil
		}
	}
	e.ResponseArtifacts = append(e.ResponseArtifacts, artifact)
	return nil
}

func sameCheckpoint(left, right Checkpoint) bool {
	if left.Sequence != right.Sequence || left.Complete != right.Complete || len(left.Parts) != len(right.Parts) {
		return false
	}
	for i := range left.Parts {
		if !reflect.DeepEqual(left.Parts[i], right.Parts[i]) {
			return false
		}
	}
	return true
}

func (e *Execution) AppendTextDelta(role, delta string, reasoning bool) error {
	if e == nil || delta == "" {
		return nil
	}
	kind := PartText
	if reasoning {
		kind = PartVisibleReasoning
		e.Accumulator.Reasoning.WriteString(delta)
	} else {
		e.Accumulator.Text.WriteString(delta)
	}
	return e.AppendCheckpoint(Checkpoint{
		Sequence: e.NextSequence,
		Parts:    []Part{{Kind: kind, Role: role, Text: delta}},
	})
}

// AppendRefusalDelta records a streamed refusal as its own canonical part.
// Refusals must not be folded into ordinary text: Responses projection uses
// the native refusal content item and Chat projection uses the refusal field.
func (e *Execution) AppendRefusalDelta(role, delta string) error {
	if e == nil || delta == "" {
		return nil
	}
	e.Accumulator.Refusal.WriteString(delta)
	return e.AppendCheckpoint(Checkpoint{
		Sequence: e.NextSequence,
		Parts:    []Part{{Kind: PartRefusal, Role: role, Text: delta}},
	})
}

// AppendRefusalDone records the terminal refusal value when an upstream sends
// only a done event (or sends the complete value after deltas). It avoids
// duplicating a value already accumulated from refusal delta events.
func (e *Execution) AppendRefusalDone(role, refusal string) error {
	if e == nil || refusal == "" {
		return nil
	}
	accumulated := e.Accumulator.Refusal.String()
	if accumulated == refusal {
		return nil
	}
	if accumulated != "" {
		if strings.HasPrefix(refusal, accumulated) {
			return e.AppendRefusalDelta(role, refusal[len(accumulated):])
		}
		return fmt.Errorf("streamed refusal changed between delta and done events")
	}
	return e.AppendRefusalDelta(role, refusal)
}

func (e *Execution) AppendToolCallDelta(index int, callID, name, argumentsDelta string) error {
	if e == nil {
		return nil
	}
	if index < 0 {
		return fmt.Errorf("tool call index cannot be negative")
	}
	if e.Accumulator.ToolCalls == nil {
		e.Accumulator.ToolCalls = make(map[int]*ToolCallAccumulator)
	}
	call := e.Accumulator.ToolCalls[index]
	if call == nil {
		call = &ToolCallAccumulator{}
		e.Accumulator.ToolCalls[index] = call
	}
	if callID != "" {
		if call.CallID != "" && call.CallID != callID {
			return fmt.Errorf("tool call %d changed id", index)
		}
		call.CallID = callID
	}
	if name != "" {
		if call.Name != "" && call.Name != name {
			return fmt.Errorf("tool call %d changed name", index)
		}
		call.Name = name
	}
	call.Arguments.WriteString(argumentsDelta)
	return e.AppendCheckpoint(Checkpoint{
		Sequence: e.NextSequence,
		Parts: []Part{{
			Kind: PartToolCallBatch, Role: "assistant", CallID: callID, Name: name,
			Raw: map[string]any{"index": index, "arguments_delta": argumentsDelta},
		}},
	})
}

func (e *Execution) CompleteStream() error {
	if e == nil || e.ResponseID == "" {
		return nil
	}
	parts := make([]Part, 0, 3+len(e.Accumulator.ToolCalls))
	if reasoning := e.Accumulator.Reasoning.String(); reasoning != "" {
		parts = append(parts, Part{Kind: PartVisibleReasoning, Role: "assistant", Text: reasoning})
	}
	if refusal := e.Accumulator.Refusal.String(); refusal != "" {
		parts = append(parts, Part{Kind: PartRefusal, Role: "assistant", Text: refusal})
	}
	if text := e.Accumulator.Text.String(); text != "" {
		parts = append(parts, Part{Kind: PartText, Role: "assistant", Text: text})
	}
	toolIndexes := make([]int, 0, len(e.Accumulator.ToolCalls))
	for index := range e.Accumulator.ToolCalls {
		toolIndexes = append(toolIndexes, index)
	}
	sort.Ints(toolIndexes)
	for _, index := range toolIndexes {
		call := e.Accumulator.ToolCalls[index]
		if call.CallID == "" || call.Name == "" {
			return fmt.Errorf("tool call %d is missing id or name", index)
		}
		argumentsJSON := call.Arguments.String()
		if argumentsJSON == "" {
			argumentsJSON = "{}"
		}
		var arguments map[string]any
		if err := kitutil.Unmarshal([]byte(argumentsJSON), &arguments); err != nil {
			return fmt.Errorf("tool call %d has incomplete arguments: %w", index, err)
		}
		parts = append(parts, Part{
			Kind: PartToolCallBatch, Role: "assistant", CallID: call.CallID, Name: call.Name, Arguments: arguments,
			Raw: map[string]any{"tool_calls": []map[string]any{{"id": call.CallID, "name": call.Name, "arguments": argumentsJSON}}},
		})
	}
	if len(parts) == 0 {
		return nil
	}
	return e.AppendCheckpoint(Checkpoint{Sequence: e.NextSequence, Parts: parts, Complete: true})
}

func (e *Execution) SetCompleteResponse(parts []Part) error {
	if len(parts) == 0 {
		return fmt.Errorf("complete response has no parts")
	}
	return e.AppendCheckpoint(Checkpoint{Sequence: e.NextSequence, Parts: parts, Complete: true})
}

// CommitResponse atomically publishes the portable response, provider-private
// artifacts, usage evidence, and parent/child revision link to the in-memory
// canonical state. Callers persist this single commit envelope as one unit.
func (e *Execution) CommitResponse(state *State, usage any) error {
	if e == nil || state == nil {
		return fmt.Errorf("execution and canonical state are required")
	}
	if e.Commit != nil {
		return nil
	}
	if state.Revision != e.ParentRevision {
		return fmt.Errorf("canonical parent revision mismatch")
	}
	if len(e.Checkpoints) == 0 || !e.Checkpoints[len(e.Checkpoints)-1].Complete {
		return fmt.Errorf("canonical response is not complete")
	}
	checkpoint := e.Checkpoints[len(e.Checkpoints)-1]

	encodedState, err := kitutil.Marshal(state)
	if err != nil {
		return fmt.Errorf("clone canonical state: %w", err)
	}
	var next State
	if err := kitutil.Unmarshal(encodedState, &next); err != nil {
		return fmt.Errorf("clone canonical state: %w", err)
	}
	turnIndex := len(next.Turns)
	next.Turns = append(next.Turns, Turn{Role: "assistant", Parts: checkpoint.Parts})
	artifacts := make([]Artifact, len(e.ResponseArtifacts))
	for index, artifact := range e.ResponseArtifacts {
		artifact.TurnIndex += turnIndex
		artifacts[index] = artifact
		next.Artifacts = append(next.Artifacts, artifact)
	}
	if err := next.Finalize(); err != nil {
		return fmt.Errorf("finalize canonical response: %w", err)
	}
	if err := next.ensurePortableProjection(); err != nil {
		return fmt.Errorf("finalize canonical response: %w", err)
	}
	var usageJSON json.RawMessage
	if usage != nil {
		usageJSON, err = kitutil.Marshal(usage)
		if err != nil {
			return fmt.Errorf("encode canonical usage: %w", err)
		}
	}
	commit := &ResponseCommit{
		ParentRevision: e.ParentRevision, CanonicalRevision: next.Revision,
		Checkpoint: checkpoint, Artifacts: artifacts, Usage: usageJSON,
	}
	*state = next
	e.CanonicalRevision = next.Revision
	e.Commit = commit
	return nil
}

func validStatus(status ExecutionStatus) bool {
	switch status {
	case StatusAccepted, StatusRouting, StatusUpstreamStarted, StatusStreaming, StatusCompleted, StatusIncomplete, StatusFailed:
		return true
	default:
		return false
	}
}
func terminal(status ExecutionStatus) bool {
	return status == StatusCompleted || status == StatusIncomplete || status == StatusFailed
}
