package service

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/relayconvert/canonical"
	"github.com/go-redis/redis/v8"
)

const (
	canonicalConversationKeyPrefix = "vmcanonical:v1:"
	canonicalConversationTTL       = 30 * 24 * time.Hour
	CanonicalAdapterRevision       = "canonical-adapter-v1"
)

var (
	ErrCanonicalConversationUnavailable = errors.New("canonical conversation store is unavailable")
	ErrCanonicalConversationNotFound    = errors.New("canonical conversation state was not found")
	ErrCanonicalConversationConflict    = errors.New("canonical conversation revision conflict")
	ErrCanonicalConversationScope       = errors.New("canonical conversation scope mismatch")
	ErrCanonicalConversationBranch      = errors.New("canonical conversation branch is incomplete")
	ErrCanonicalConversationHistory     = errors.New("canonical conversation history conflict")
	ErrCanonicalCompactionNotPortable   = errors.New("canonical compaction output is provider-opaque")
)

type CanonicalConversationScope struct {
	Tenant       string `json:"tenant"`
	VirtualModel string `json:"virtual_model"`
}

type CanonicalProviderBranch struct {
	Provider        string `json:"provider"`
	Protocol        string `json:"protocol"`
	Profile         string `json:"profile"`
	AdapterRevision string `json:"adapter_revision"`
}

type CanonicalConversationReference struct {
	ConversationID   string `json:"conversation_id,omitempty"`
	ResponseID       string `json:"response_id,omitempty"`
	ExpectedRevision string `json:"expected_revision,omitempty"`
}

type CanonicalConversationSnapshot struct {
	Scope                    CanonicalConversationScope `json:"scope"`
	ConversationID           string                     `json:"conversation_id"`
	ResponseID               string                     `json:"response_id"`
	ParentResponseID         string                     `json:"parent_response_id,omitempty"`
	ParentRevision           string                     `json:"parent_revision,omitempty"`
	CanonicalRevision        string                     `json:"canonical_revision"`
	State                    canonical.State            `json:"state"`
	ProducingBranch          CanonicalProviderBranch    `json:"producing_branch"`
	CompactionSourceRevision string                     `json:"compaction_source_revision,omitempty"`
	CreatedAt                int64                      `json:"created_at"`
}

const canonicalConversationCommitScript = `
local current = redis.call('GET', KEYS[1])
local current_response = redis.call('GET', KEYS[2])
local existing = redis.call('GET', KEYS[3])
if current == ARGV[3] and current_response == ARGV[4] and existing == ARGV[5] then
  redis.call('EXPIRE', KEYS[1], ARGV[6])
  redis.call('EXPIRE', KEYS[2], ARGV[6])
  redis.call('EXPIRE', KEYS[3], ARGV[6])
  return 1
end
if ARGV[1] == '' then
  if current or ARGV[2] ~= '' then return 0 end
else
  if current ~= ARGV[1] or current_response ~= ARGV[2] then return 0 end
end
if existing then return -1 end
redis.call('SET', KEYS[3], ARGV[5], 'EX', ARGV[6], 'NX')
redis.call('SET', KEYS[1], ARGV[3], 'EX', ARGV[6])
redis.call('SET', KEYS[2], ARGV[4], 'EX', ARGV[6])
return 1
`

func CommitCanonicalConversation(
	ctx context.Context,
	snapshot CanonicalConversationSnapshot,
	expectedRevision string,
) error {
	if virtualCacheRedis == nil {
		return ErrCanonicalConversationUnavailable
	}
	if err := validateCanonicalConversationSnapshot(snapshot); err != nil {
		return err
	}
	if snapshot.ParentRevision != expectedRevision {
		return fmt.Errorf("%w: parent revision does not equal the CAS revision", ErrCanonicalConversationConflict)
	}
	if (expectedRevision == "") != (strings.TrimSpace(snapshot.ParentResponseID) == "") {
		return fmt.Errorf("%w: parent response and revision must be supplied together", ErrCanonicalConversationConflict)
	}
	encoded, err := common.Marshal(snapshot)
	if err != nil {
		return fmt.Errorf("encode canonical conversation snapshot: %w", err)
	}
	base := canonicalConversationScopeKey(snapshot.Scope)
	conversationKey := base + ":conversation:" + common.HmacSha256(snapshot.ConversationID, common.CryptoSecret)
	responseKey := base + ":response:" + common.HmacSha256(snapshot.ResponseID, common.CryptoSecret)
	ttlSeconds := int64(canonicalConversationTTL / time.Second)
	result, err := virtualCacheRedis.Eval(ctx, canonicalConversationCommitScript, []string{
		conversationKey + ":revision", conversationKey + ":response", responseKey,
	}, expectedRevision, snapshot.ParentResponseID, snapshot.CanonicalRevision, snapshot.ResponseID, string(encoded), ttlSeconds).Int()
	if err != nil {
		return fmt.Errorf("%w: commit canonical conversation: %v", ErrCanonicalConversationUnavailable, err)
	}
	if result != 1 {
		return ErrCanonicalConversationConflict
	}
	return nil
}

func ResolveCanonicalConversation(
	ctx context.Context,
	scope CanonicalConversationScope,
	reference CanonicalConversationReference,
) (*CanonicalConversationSnapshot, error) {
	if virtualCacheRedis == nil {
		return nil, ErrCanonicalConversationUnavailable
	}
	if err := validateCanonicalConversationScope(scope); err != nil {
		return nil, err
	}
	hasConversation := strings.TrimSpace(reference.ConversationID) != ""
	hasResponse := strings.TrimSpace(reference.ResponseID) != ""
	if hasConversation == hasResponse {
		return nil, fmt.Errorf("exactly one canonical conversation or response ID is required")
	}
	base := canonicalConversationScopeKey(scope)
	responseID := strings.TrimSpace(reference.ResponseID)
	resolvedRevision := ""
	if hasConversation {
		conversationKey := base + ":conversation:" + common.HmacSha256(strings.TrimSpace(reference.ConversationID), common.CryptoSecret)
		values, err := virtualCacheRedis.MGet(ctx, conversationKey+":revision", conversationKey+":response").Result()
		if err != nil {
			return nil, fmt.Errorf("%w: resolve canonical conversation head: %v", ErrCanonicalConversationUnavailable, err)
		}
		if len(values) != 2 || values[0] == nil || values[1] == nil {
			return nil, ErrCanonicalConversationNotFound
		}
		currentRevision, ok := values[0].(string)
		if !ok {
			return nil, ErrCanonicalConversationNotFound
		}
		if reference.ExpectedRevision != "" && currentRevision != reference.ExpectedRevision {
			return nil, ErrCanonicalConversationConflict
		}
		resolvedRevision = currentRevision
		responseID, ok = values[1].(string)
		if !ok || responseID == "" {
			return nil, ErrCanonicalConversationNotFound
		}
	}
	responseKey := base + ":response:" + common.HmacSha256(responseID, common.CryptoSecret)
	encoded, err := virtualCacheRedis.Get(ctx, responseKey).Bytes()
	if errors.Is(err, redis.Nil) {
		return nil, ErrCanonicalConversationNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("%w: resolve canonical response: %v", ErrCanonicalConversationUnavailable, err)
	}
	var snapshot CanonicalConversationSnapshot
	if err := common.Unmarshal(encoded, &snapshot); err != nil {
		return nil, fmt.Errorf("%w: decode canonical conversation snapshot: %v", ErrCanonicalConversationUnavailable, err)
	}
	if !reflect.DeepEqual(snapshot.Scope, scope) {
		return nil, ErrCanonicalConversationScope
	}
	if hasConversation && snapshot.ConversationID != strings.TrimSpace(reference.ConversationID) {
		return nil, ErrCanonicalConversationScope
	}
	if snapshot.ResponseID != responseID {
		return nil, ErrCanonicalConversationScope
	}
	if resolvedRevision != "" && snapshot.CanonicalRevision != resolvedRevision {
		return nil, ErrCanonicalConversationConflict
	}
	if reference.ExpectedRevision != "" && snapshot.CanonicalRevision != reference.ExpectedRevision {
		return nil, ErrCanonicalConversationConflict
	}
	if err := validateCanonicalConversationSnapshot(snapshot); err != nil {
		return nil, fmt.Errorf("%w: stored canonical conversation is invalid: %v", ErrCanonicalConversationUnavailable, err)
	}
	return &snapshot, nil
}

// CanonicalProjectionState returns a copy containing only artifacts issued by
// the exact physical provider branch. The snapshot itself remains unchanged so
// switching A -> B -> A cannot discard A's opaque continuation state.
func CanonicalProjectionState(state canonical.State, branch CanonicalProviderBranch) (canonical.State, error) {
	if err := validateCanonicalProviderBranch(branch); err != nil {
		return canonical.State{}, err
	}
	projection, err := cloneCanonicalState(state)
	if err != nil {
		return canonical.State{}, err
	}
	projection.Artifacts = projection.Artifacts[:0]
	for _, artifact := range state.Artifacts {
		if artifact.Provider == branch.Provider &&
			artifact.Protocol == branch.Protocol &&
			artifact.Profile == branch.Profile &&
			artifact.AdapterVersion == branch.AdapterRevision &&
			artifact.Lifecycle == "complete" {
			projectedArtifact := artifact
			// relaykit's protocol projectors use these labels to select the raw
			// payload decoder. The durable envelope retains the actual provider
			// family (for example openrouter, aws, or vertex_ai).
			switch branch.Protocol {
			case "responses":
				projectedArtifact.Provider = "openai"
			case "messages":
				projectedArtifact.Provider = "anthropic"
			}
			projection.Artifacts = append(projection.Artifacts, projectedArtifact)
		}
	}
	return projection, nil
}

// CanonicalStateFromCompleteHistory treats client-supplied history as portable
// facts only. Opaque provider artifacts are trusted only when loaded through a
// tenant-scoped virtual response or conversation reference.
func CanonicalStateFromCompleteHistory(state canonical.State) (canonical.State, error) {
	portable, err := cloneCanonicalState(state)
	if err != nil {
		return canonical.State{}, err
	}
	portable.Artifacts = nil
	return portable, nil
}

// ContinueCanonicalConversation combines an immutable server snapshot with the
// current client input. completeHistory requires an exact portable parent
// prefix; delta mode appends only the new turns. In both modes client-provided
// artifacts are discarded and only artifacts from the verified parent survive.
func ContinueCanonicalConversation(
	parent canonical.State,
	incoming canonical.State,
	completeHistory bool,
) (canonical.State, error) {
	if err := validateCanonicalStateRevision(parent); err != nil {
		return canonical.State{}, fmt.Errorf("validate canonical parent: %w", err)
	}
	portableIncoming, err := CanonicalStateFromCompleteHistory(incoming)
	if err != nil {
		return canonical.State{}, err
	}
	if err := validateCanonicalStateRevision(portableIncoming); err != nil {
		return canonical.State{}, fmt.Errorf("validate canonical continuation: %w", err)
	}
	contractMatches := sameCanonicalContract(parent, portableIncoming)
	if completeHistory {
		contractMatches = reflect.DeepEqual(parent.Instructions, portableIncoming.Instructions) &&
			reflect.DeepEqual(parent.Tools, portableIncoming.Tools)
	}
	if !contractMatches {
		return canonical.State{}, ErrCanonicalConversationHistory
	}

	var next canonical.State
	if completeHistory {
		if len(portableIncoming.Turns) < len(parent.Turns) {
			return canonical.State{}, ErrCanonicalConversationHistory
		}
		for index := range parent.Turns {
			if !reflect.DeepEqual(parent.Turns[index], portableIncoming.Turns[index]) {
				return canonical.State{}, ErrCanonicalConversationHistory
			}
		}
		next = portableIncoming
	} else {
		next, err = cloneCanonicalState(parent)
		if err != nil {
			return canonical.State{}, err
		}
		next.Turns = append(next.Turns, portableIncoming.Turns...)
		if portableIncoming.Thinking != (canonical.ThinkingIntent{}) {
			next.Thinking = portableIncoming.Thinking
		}
	}
	parentArtifacts := make([]canonical.Artifact, len(parent.Artifacts))
	copy(parentArtifacts, parent.Artifacts)
	next.Artifacts = parentArtifacts
	if err := next.Finalize(); err != nil {
		return canonical.State{}, fmt.Errorf("finalize canonical continuation: %w", err)
	}
	return next, nil
}

func CommitCanonicalCompactionCheckpoint(
	ctx context.Context,
	scope CanonicalConversationScope,
	conversationID, checkpointID, expectedRevision string,
	compacted canonical.State,
) (*CanonicalConversationSnapshot, error) {
	if strings.TrimSpace(expectedRevision) == "" {
		return nil, fmt.Errorf("compaction source revision is required")
	}
	parent, err := ResolveCanonicalConversation(ctx, scope, CanonicalConversationReference{
		ConversationID: conversationID, ExpectedRevision: expectedRevision,
	})
	if err != nil {
		return nil, err
	}
	if err := validateCanonicalStateRevision(compacted); err != nil {
		return nil, err
	}
	if compacted.Revision == expectedRevision {
		return nil, fmt.Errorf("compaction must produce a new canonical revision")
	}
	snapshot := CanonicalConversationSnapshot{
		Scope: scope, ConversationID: strings.TrimSpace(conversationID), ResponseID: strings.TrimSpace(checkpointID),
		ParentResponseID: parent.ResponseID, ParentRevision: expectedRevision, CanonicalRevision: compacted.Revision,
		State: compacted, ProducingBranch: parent.ProducingBranch,
		CompactionSourceRevision: expectedRevision, CreatedAt: time.Now().Unix(),
	}
	if err := CommitCanonicalConversation(ctx, snapshot, expectedRevision); err != nil {
		return nil, err
	}
	return &snapshot, nil
}

// CanonicalStateFromPortableCompaction accepts only a complete, portable
// Responses output as a replacement history. Provider-only compaction items
// (for example OpenAI's encrypted `compaction` item) are intentionally rejected
// so callers can return them without claiming a cross-provider canonical
// checkpoint exists.
func CanonicalStateFromPortableCompaction(parent canonical.State, output []byte) (canonical.State, error) {
	if strings.TrimSpace(string(output)) == "" {
		return canonical.State{}, ErrCanonicalCompactionNotPortable
	}
	var decoded any
	if err := common.Unmarshal(output, &decoded); err != nil {
		return canonical.State{}, fmt.Errorf("decode compaction output: %w", err)
	}
	if decoded == nil {
		return canonical.State{}, ErrCanonicalCompactionNotPortable
	}
	compacted, err := canonical.Parse(&dto.OpenAIResponsesRequest{Input: output})
	if err != nil {
		return canonical.State{}, fmt.Errorf("%w: %v", ErrCanonicalCompactionNotPortable, err)
	}
	if len(compacted.Turns) == 0 || len(compacted.Artifacts) > 0 || !compacted.PortableProjectionReady() {
		return canonical.State{}, ErrCanonicalCompactionNotPortable
	}
	// A compact response contains replacement turns, not the request contract.
	// Keep the verified instructions/tools/effort from the active canonical
	// state while replacing only the conversation turns.
	compacted.Instructions = parent.Instructions
	compacted.Tools = parent.Tools
	compacted.Thinking = parent.Thinking
	if err := compacted.Finalize(); err != nil {
		return canonical.State{}, fmt.Errorf("finalize portable compaction state: %w", err)
	}
	return compacted, nil
}

func validateCanonicalConversationSnapshot(snapshot CanonicalConversationSnapshot) error {
	if err := validateCanonicalConversationScope(snapshot.Scope); err != nil {
		return err
	}
	if strings.TrimSpace(snapshot.ConversationID) == "" || strings.TrimSpace(snapshot.ResponseID) == "" {
		return fmt.Errorf("canonical conversation and response IDs are required")
	}
	if err := validateCanonicalProviderBranch(snapshot.ProducingBranch); err != nil {
		return err
	}
	if snapshot.CanonicalRevision != snapshot.State.Revision {
		return fmt.Errorf("canonical snapshot revision does not match state")
	}
	if err := validateCanonicalStateRevision(snapshot.State); err != nil {
		return err
	}
	for _, artifact := range snapshot.State.Artifacts {
		if artifact.Provider == "" || artifact.Protocol == "" || artifact.Profile == "" || artifact.AdapterVersion == "" || artifact.Lifecycle != "complete" {
			return fmt.Errorf("%w: persisted artifacts require exact provider, protocol, profile, adapter revision, and complete lifecycle", ErrCanonicalConversationBranch)
		}
		if artifact.TurnIndex < 0 || artifact.TurnIndex >= len(snapshot.State.Turns) ||
			artifact.PartIndex < 0 || artifact.PartIndex >= len(snapshot.State.Turns[artifact.TurnIndex].Parts) {
			return fmt.Errorf("%w: persisted artifact position is outside canonical history", ErrCanonicalConversationBranch)
		}
	}
	return nil
}

func validateCanonicalConversationScope(scope CanonicalConversationScope) error {
	if strings.TrimSpace(scope.Tenant) == "" || strings.TrimSpace(scope.VirtualModel) == "" {
		return fmt.Errorf("canonical conversation scope is incomplete")
	}
	if strings.TrimSpace(common.CryptoSecret) == "" {
		return fmt.Errorf("canonical conversation HMAC secret is empty")
	}
	return nil
}

func validateCanonicalProviderBranch(branch CanonicalProviderBranch) error {
	if strings.TrimSpace(branch.Provider) == "" || strings.TrimSpace(branch.Protocol) == "" ||
		strings.TrimSpace(branch.Profile) == "" || strings.TrimSpace(branch.AdapterRevision) == "" {
		return ErrCanonicalConversationBranch
	}
	return nil
}

func validateCanonicalStateRevision(state canonical.State) error {
	if err := state.Validate(); err != nil {
		return fmt.Errorf("validate canonical state: %w", err)
	}
	clone, err := cloneCanonicalState(state)
	if err != nil {
		return err
	}
	expected := clone.Revision
	if err := clone.Finalize(); err != nil {
		return fmt.Errorf("finalize canonical state: %w", err)
	}
	if expected == "" || clone.Revision != expected {
		return fmt.Errorf("canonical state revision is invalid")
	}
	return nil
}

func cloneCanonicalState(state canonical.State) (canonical.State, error) {
	encoded, err := common.Marshal(state)
	if err != nil {
		return canonical.State{}, fmt.Errorf("encode canonical state: %w", err)
	}
	var clone canonical.State
	if err := common.Unmarshal(encoded, &clone); err != nil {
		return canonical.State{}, fmt.Errorf("decode canonical state: %w", err)
	}
	return clone, nil
}

func sameCanonicalContract(parent, incoming canonical.State) bool {
	if len(incoming.Instructions) > 0 && !reflect.DeepEqual(parent.Instructions, incoming.Instructions) {
		return false
	}
	if len(incoming.Tools) > 0 && !reflect.DeepEqual(parent.Tools, incoming.Tools) {
		return false
	}
	return true
}

func canonicalConversationScopeKey(scope CanonicalConversationScope) string {
	identity := scope.Tenant + "\x00" + scope.VirtualModel
	return canonicalConversationKeyPrefix + common.HmacSha256(identity, common.CryptoSecret)
}
