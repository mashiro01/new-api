package service

import (
	"context"
	"testing"

	"github.com/QuantumNous/new-api/common"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relaykit/relayconvert/canonical"
	"github.com/alicebob/miniredis/v2"
	"github.com/go-redis/redis/v8"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestCanonicalConversationPreservesExactBranchAcrossSwitches(t *testing.T) {
	canonicalConversationTestStore(t)
	ctx := context.Background()
	scope := CanonicalConversationScope{Tenant: "tenant-a", VirtualModel: "coding-auto"}
	branchA := CanonicalProviderBranch{Provider: "openai", Protocol: "responses", Profile: "channel-1:model-a", AdapterRevision: "adapter-a-v1"}
	branchB := CanonicalProviderBranch{Provider: "anthropic", Protocol: "messages", Profile: "channel-2:model-b", AdapterRevision: "adapter-b-v1"}

	stateA := canonicalConversationTestState(t, "question", "answer-a")
	stateA.Artifacts = []canonical.Artifact{{
		Provider: branchA.Provider, Protocol: branchA.Protocol, Profile: branchA.Profile,
		AdapterVersion: branchA.AdapterRevision, TurnIndex: 1, PartIndex: 0,
		RawPayload: []byte(`{"type":"reasoning","encrypted_content":"opaque-a"}`), Lifecycle: "complete",
	}}
	first := CanonicalConversationSnapshot{
		Scope: scope, ConversationID: "conv-1", ResponseID: "resp-a", CanonicalRevision: stateA.Revision,
		State: stateA, ProducingBranch: branchA, CreatedAt: 1,
	}
	require.NoError(t, CommitCanonicalConversation(ctx, first, ""))

	loadedA, err := ResolveCanonicalConversation(ctx, scope, CanonicalConversationReference{ResponseID: "resp-a"})
	require.NoError(t, err)
	projectionA, err := CanonicalProjectionState(loadedA.State, branchA)
	require.NoError(t, err)
	require.Len(t, projectionA.Artifacts, 1)
	projectionB, err := CanonicalProjectionState(loadedA.State, branchB)
	require.NoError(t, err)
	assert.Empty(t, projectionB.Artifacts)

	stateB := loadedA.State
	stateB.Turns = append(stateB.Turns,
		canonical.Turn{Role: "user", Parts: []canonical.Part{{Kind: canonical.PartText, Role: "user", Text: "continue"}}},
		canonical.Turn{Role: "assistant", Parts: []canonical.Part{{Kind: canonical.PartText, Role: "assistant", Text: "answer-b"}}},
	)
	stateB.Artifacts = append(stateB.Artifacts, canonical.Artifact{
		Provider: branchB.Provider, Protocol: branchB.Protocol, Profile: branchB.Profile,
		AdapterVersion: branchB.AdapterRevision, TurnIndex: 3, PartIndex: 0,
		RawPayload: []byte(`{"type":"thinking","signature":"opaque-b"}`), Lifecycle: "complete",
	})
	require.NoError(t, stateB.Finalize())
	second := CanonicalConversationSnapshot{
		Scope: scope, ConversationID: "conv-1", ResponseID: "resp-b", ParentResponseID: "resp-a",
		ParentRevision: stateA.Revision, CanonicalRevision: stateB.Revision, State: stateB,
		ProducingBranch: branchB, CreatedAt: 2,
	}
	require.NoError(t, CommitCanonicalConversation(ctx, second, stateA.Revision))

	head, err := ResolveCanonicalConversation(ctx, scope, CanonicalConversationReference{
		ConversationID: "conv-1", ExpectedRevision: stateB.Revision,
	})
	require.NoError(t, err)
	backToA, err := CanonicalProjectionState(head.State, branchA)
	require.NoError(t, err)
	require.Len(t, backToA.Artifacts, 1)
	assert.Equal(t, "opaque-a", canonicalConversationArtifactValue(t, backToA.Artifacts[0], "encrypted_content"))
	assert.Len(t, head.State.Artifacts, 2, "the durable state must retain both branches")
}

func TestCanonicalConversationIsTenantAndVirtualModelScoped(t *testing.T) {
	canonicalConversationTestStore(t)
	ctx := context.Background()
	scope := CanonicalConversationScope{Tenant: "tenant-a", VirtualModel: "coding-auto"}
	branch := CanonicalProviderBranch{Provider: "openai", Protocol: "responses", Profile: "profile-a", AdapterRevision: "adapter-v1"}
	state := canonicalConversationTestState(t, "question", "answer")
	snapshot := CanonicalConversationSnapshot{
		Scope: scope, ConversationID: "conv-scoped", ResponseID: "resp-scoped", CanonicalRevision: state.Revision,
		State: state, ProducingBranch: branch, CreatedAt: 1,
	}
	require.NoError(t, CommitCanonicalConversation(ctx, snapshot, ""))

	_, err := ResolveCanonicalConversation(ctx,
		CanonicalConversationScope{Tenant: "tenant-b", VirtualModel: "coding-auto"},
		CanonicalConversationReference{ResponseID: "resp-scoped"})
	assert.ErrorIs(t, err, ErrCanonicalConversationNotFound)
	_, err = ResolveCanonicalConversation(ctx,
		CanonicalConversationScope{Tenant: "tenant-a", VirtualModel: "other-auto"},
		CanonicalConversationReference{ResponseID: "resp-scoped"})
	assert.ErrorIs(t, err, ErrCanonicalConversationNotFound)
}

func TestCanonicalConversationCASRejectsConcurrentContinuation(t *testing.T) {
	canonicalConversationTestStore(t)
	ctx := context.Background()
	scope := CanonicalConversationScope{Tenant: "tenant-a", VirtualModel: "coding-auto"}
	branch := CanonicalProviderBranch{Provider: "openai", Protocol: "responses", Profile: "profile-a", AdapterRevision: "adapter-v1"}
	base := canonicalConversationTestState(t, "question", "answer")
	root := CanonicalConversationSnapshot{
		Scope: scope, ConversationID: "conv-cas", ResponseID: "resp-root", CanonicalRevision: base.Revision,
		State: base, ProducingBranch: branch, CreatedAt: 1,
	}
	require.NoError(t, CommitCanonicalConversation(ctx, root, ""))

	leftState := canonicalConversationAppendTurn(t, base, "left")
	rightState := canonicalConversationAppendTurn(t, base, "right")
	left := CanonicalConversationSnapshot{
		Scope: scope, ConversationID: "conv-cas", ResponseID: "resp-left", ParentResponseID: "resp-root",
		ParentRevision: base.Revision, CanonicalRevision: leftState.Revision, State: leftState,
		ProducingBranch: branch, CreatedAt: 2,
	}
	right := CanonicalConversationSnapshot{
		Scope: scope, ConversationID: "conv-cas", ResponseID: "resp-right", ParentResponseID: "resp-root",
		ParentRevision: base.Revision, CanonicalRevision: rightState.Revision, State: rightState,
		ProducingBranch: branch, CreatedAt: 2,
	}
	require.NoError(t, CommitCanonicalConversation(ctx, left, base.Revision))
	assert.ErrorIs(t, CommitCanonicalConversation(ctx, right, base.Revision), ErrCanonicalConversationConflict)
	require.NoError(t, CommitCanonicalConversation(ctx, left, base.Revision), "exact replay must be idempotent")

	head, err := ResolveCanonicalConversation(ctx, scope, CanonicalConversationReference{
		ConversationID: "conv-cas", ExpectedRevision: leftState.Revision,
	})
	require.NoError(t, err)
	assert.Equal(t, "resp-left", head.ResponseID)
}

func TestCanonicalConversationCASAllowsExactlyOneConcurrentContinuation(t *testing.T) {
	canonicalConversationTestStore(t)
	ctx := context.Background()
	scope := CanonicalConversationScope{Tenant: "tenant-concurrent", VirtualModel: "coding-auto"}
	branch := CanonicalProviderBranch{Provider: "openai", Protocol: "responses", Profile: "profile-a", AdapterRevision: "adapter-v1"}
	base := canonicalConversationTestState(t, "question", "answer")
	root := CanonicalConversationSnapshot{
		Scope: scope, ConversationID: "conv-concurrent", ResponseID: "resp-root", CanonicalRevision: base.Revision,
		State: base, ProducingBranch: branch, CreatedAt: 1,
	}
	require.NoError(t, CommitCanonicalConversation(ctx, root, ""))

	leftState := canonicalConversationAppendTurn(t, base, "left")
	rightState := canonicalConversationAppendTurn(t, base, "right")
	candidates := []CanonicalConversationSnapshot{
		{
			Scope: scope, ConversationID: root.ConversationID, ResponseID: "resp-left", ParentResponseID: root.ResponseID,
			ParentRevision: base.Revision, CanonicalRevision: leftState.Revision, State: leftState,
			ProducingBranch: branch, CreatedAt: 2,
		},
		{
			Scope: scope, ConversationID: root.ConversationID, ResponseID: "resp-right", ParentResponseID: root.ResponseID,
			ParentRevision: base.Revision, CanonicalRevision: rightState.Revision, State: rightState,
			ProducingBranch: branch, CreatedAt: 2,
		},
	}
	type commitResult struct {
		snapshot CanonicalConversationSnapshot
		err      error
	}
	start := make(chan struct{})
	results := make(chan commitResult, len(candidates))
	for _, candidate := range candidates {
		go func(snapshot CanonicalConversationSnapshot) {
			<-start
			results <- commitResult{
				snapshot: snapshot,
				err:      CommitCanonicalConversation(ctx, snapshot, base.Revision),
			}
		}(candidate)
	}
	close(start)

	var winner, loser CanonicalConversationSnapshot
	successes := 0
	conflicts := 0
	for range candidates {
		result := <-results
		if result.err == nil {
			successes++
			winner = result.snapshot
			continue
		}
		assert.ErrorIs(t, result.err, ErrCanonicalConversationConflict)
		conflicts++
		loser = result.snapshot
	}
	require.Equal(t, 1, successes)
	require.Equal(t, 1, conflicts)

	head, err := ResolveCanonicalConversation(ctx, scope, CanonicalConversationReference{ConversationID: root.ConversationID})
	require.NoError(t, err)
	assert.Equal(t, winner, *head)
	_, err = ResolveCanonicalConversation(ctx, scope, CanonicalConversationReference{ResponseID: loser.ResponseID})
	assert.ErrorIs(t, err, ErrCanonicalConversationNotFound)
}

func TestCanonicalConversationCASIncludesParentResponseWhenRevisionIsUnchanged(t *testing.T) {
	canonicalConversationTestStore(t)
	ctx := context.Background()
	scope := CanonicalConversationScope{Tenant: "tenant-a", VirtualModel: "coding-auto"}
	branch := CanonicalProviderBranch{Provider: "openai", Protocol: "responses", Profile: "profile-a", AdapterRevision: "adapter-v1"}
	state := canonicalConversationTestState(t, "question", "answer")
	root := CanonicalConversationSnapshot{
		Scope: scope, ConversationID: "conv-artifact-cas", ResponseID: "resp-root", CanonicalRevision: state.Revision,
		State: state, ProducingBranch: branch, CreatedAt: 1,
	}
	require.NoError(t, CommitCanonicalConversation(ctx, root, ""))

	artifactState := state
	artifactState.Artifacts = []canonical.Artifact{{
		Provider: branch.Provider, Protocol: branch.Protocol, Profile: branch.Profile, AdapterVersion: branch.AdapterRevision,
		TurnIndex: 1, PartIndex: 0, RawPayload: []byte(`{"encrypted_content":"opaque"}`), Lifecycle: "complete",
	}}
	artifactOnly := CanonicalConversationSnapshot{
		Scope: scope, ConversationID: "conv-artifact-cas", ResponseID: "resp-artifact", ParentResponseID: "resp-root",
		ParentRevision: state.Revision, CanonicalRevision: state.Revision, State: artifactState,
		ProducingBranch: branch, CreatedAt: 2,
	}
	require.NoError(t, CommitCanonicalConversation(ctx, artifactOnly, state.Revision))

	stale := artifactOnly
	stale.ResponseID = "resp-stale"
	stale.CreatedAt = 3
	assert.ErrorIs(t, CommitCanonicalConversation(ctx, stale, state.Revision), ErrCanonicalConversationConflict)
	head, err := ResolveCanonicalConversation(ctx, scope, CanonicalConversationReference{ConversationID: "conv-artifact-cas"})
	require.NoError(t, err)
	assert.Equal(t, "resp-artifact", head.ResponseID)
}

func TestCanonicalConversationSharesHeadAcrossServiceInstances(t *testing.T) {
	_, clientA, clientB := canonicalConversationTestMultiClientStore(t)
	ctx := context.Background()
	scope := CanonicalConversationScope{Tenant: "tenant-shared", VirtualModel: "coding-auto"}
	branch := CanonicalProviderBranch{Provider: "openai", Protocol: "responses", Profile: "profile-shared", AdapterRevision: "adapter-v1"}
	base := canonicalConversationTestState(t, "question", "answer")
	root := CanonicalConversationSnapshot{
		Scope: scope, ConversationID: "conv-shared", ResponseID: "resp-root", CanonicalRevision: base.Revision,
		State: base, ProducingBranch: branch, CreatedAt: 1,
	}

	virtualCacheRedis = clientA
	require.NoError(t, CommitCanonicalConversation(ctx, root, ""))
	virtualCacheRedis = clientB
	loaded, err := ResolveCanonicalConversation(ctx, scope, CanonicalConversationReference{ConversationID: "conv-shared"})
	require.NoError(t, err)
	assert.Equal(t, "resp-root", loaded.ResponseID)

	nextState := canonicalConversationAppendTurn(t, base, "next")
	next := CanonicalConversationSnapshot{
		Scope: scope, ConversationID: "conv-shared", ResponseID: "resp-next", ParentResponseID: root.ResponseID,
		ParentRevision: base.Revision, CanonicalRevision: nextState.Revision, State: nextState,
		ProducingBranch: branch, CreatedAt: 2,
	}
	require.NoError(t, CommitCanonicalConversation(ctx, next, base.Revision))

	virtualCacheRedis = clientA
	head, err := ResolveCanonicalConversation(ctx, scope, CanonicalConversationReference{ConversationID: "conv-shared", ExpectedRevision: nextState.Revision})
	require.NoError(t, err)
	assert.Equal(t, "resp-next", head.ResponseID)
	assert.Equal(t, nextState.Revision, head.CanonicalRevision)

	staleState := canonicalConversationAppendTurn(t, base, "stale")
	stale := next
	stale.ResponseID = "resp-stale"
	stale.State = staleState
	stale.CanonicalRevision = staleState.Revision
	stale.CreatedAt = 3
	assert.ErrorIs(t, CommitCanonicalConversation(ctx, stale, base.Revision), ErrCanonicalConversationConflict)
}

func TestCanonicalConversationClientRebuildResumesByResponseAndConversationID(t *testing.T) {
	server, clientA, clientB := canonicalConversationTestMultiClientStore(t)
	ctx := context.Background()
	scope := CanonicalConversationScope{Tenant: "tenant-restart", VirtualModel: "coding-auto"}
	branch := CanonicalProviderBranch{Provider: "anthropic", Protocol: "messages", Profile: "profile-restart", AdapterRevision: "adapter-v1"}
	state := canonicalConversationTestState(t, "question", "answer")
	snapshot := CanonicalConversationSnapshot{
		Scope: scope, ConversationID: "conv-restart", ResponseID: "resp-restart", CanonicalRevision: state.Revision,
		State: state, ProducingBranch: branch, CreatedAt: 1,
	}
	virtualCacheRedis = clientA
	require.NoError(t, CommitCanonicalConversation(ctx, snapshot, ""))

	require.NoError(t, clientA.Close())
	require.NoError(t, clientB.Close())
	server.Close()
	require.NoError(t, server.Restart())
	rebuilt := redis.NewClient(&redis.Options{Addr: server.Addr()})
	virtualCacheRedis = rebuilt
	t.Cleanup(func() { _ = rebuilt.Close() })

	byResponse, err := ResolveCanonicalConversation(ctx, scope, CanonicalConversationReference{ResponseID: "resp-restart"})
	require.NoError(t, err)
	assert.Equal(t, snapshot.CanonicalRevision, byResponse.CanonicalRevision)
	byConversation, err := ResolveCanonicalConversation(ctx, scope, CanonicalConversationReference{ConversationID: "conv-restart"})
	require.NoError(t, err)
	assert.Equal(t, snapshot.ResponseID, byConversation.ResponseID)
}

func TestCanonicalConversationCompactionCheckpointUsesRevisionCAS(t *testing.T) {
	canonicalConversationTestStore(t)
	ctx := context.Background()
	scope := CanonicalConversationScope{Tenant: "tenant-a", VirtualModel: "coding-auto"}
	branch := CanonicalProviderBranch{Provider: "anthropic", Protocol: "messages", Profile: "profile-b", AdapterRevision: "adapter-v1"}
	base := canonicalConversationTestState(t, "long question", "long answer")
	root := CanonicalConversationSnapshot{
		Scope: scope, ConversationID: "conv-compact", ResponseID: "resp-before", CanonicalRevision: base.Revision,
		State: base, ProducingBranch: branch, CreatedAt: 1,
	}
	require.NoError(t, CommitCanonicalConversation(ctx, root, ""))

	compacted := canonicalConversationTestState(t, "checkpoint summary", "continue from checkpoint")
	checkpoint, err := CommitCanonicalCompactionCheckpoint(ctx, scope, "conv-compact", "checkpoint-1", base.Revision, compacted)
	require.NoError(t, err)
	assert.Equal(t, base.Revision, checkpoint.CompactionSourceRevision)
	assert.Equal(t, "resp-before", checkpoint.ParentResponseID)

	head, err := ResolveCanonicalConversation(ctx, scope, CanonicalConversationReference{
		ConversationID: "conv-compact", ExpectedRevision: compacted.Revision,
	})
	require.NoError(t, err)
	assert.Equal(t, "checkpoint-1", head.ResponseID)
	assert.Equal(t, compacted.Revision, head.State.Revision)
	_, err = ResolveCanonicalConversation(ctx, scope, CanonicalConversationReference{
		ConversationID: "conv-compact", ExpectedRevision: base.Revision,
	})
	assert.ErrorIs(t, err, ErrCanonicalConversationConflict)

	old, err := ResolveCanonicalConversation(ctx, scope, CanonicalConversationReference{ResponseID: "resp-before"})
	require.NoError(t, err)
	assert.Equal(t, base.Revision, old.CanonicalRevision, "immutable response checkpoints remain addressable")
}

func TestCanonicalStateFromPortableCompactionReplacesTurnsAndPreservesContract(t *testing.T) {
	parent := canonicalConversationTestState(t, "old question", "old answer")
	parent.Instructions = []canonical.Part{{Kind: canonical.PartInstructions, Text: "stable instructions"}}
	parent.Tools = []canonical.ToolDefinition{{Name: "run_tests", Description: "run the test suite"}}
	parent.Thinking = canonical.ThinkingIntent{Mode: "enabled", RequestedEffort: "high"}
	require.NoError(t, parent.Finalize())

	compacted, err := CanonicalStateFromPortableCompaction(parent, []byte(`[
		{"type":"message","role":"assistant","content":[{"type":"output_text","text":"summary"}]}
	]`))
	require.NoError(t, err)
	require.Len(t, compacted.Turns, 1)
	assert.Equal(t, "summary", compacted.Turns[0].Parts[0].Text)
	assert.Equal(t, parent.Instructions, compacted.Instructions)
	assert.Equal(t, parent.Tools, compacted.Tools)
	assert.Equal(t, parent.Thinking, compacted.Thinking)
	assert.NotEqual(t, parent.Revision, compacted.Revision)
}

func TestCanonicalStateFromPortableCompactionRejectsOpaqueOutput(t *testing.T) {
	parent := canonicalConversationTestState(t, "old question", "old answer")
	_, err := CanonicalStateFromPortableCompaction(parent, []byte(`[
		{"type":"compaction","id":"cmp_1","encrypted_content":"opaque"}
	]`))
	assert.ErrorIs(t, err, ErrCanonicalCompactionNotPortable)
}

func TestCompleteHistoryCannotSupplyProviderArtifacts(t *testing.T) {
	state := canonicalConversationTestState(t, "question", "answer")
	state.Artifacts = []canonical.Artifact{{
		Provider: "openai", Protocol: "responses", Profile: "forged", AdapterVersion: "forged",
		RawPayload: []byte(`{"encrypted_content":"untrusted"}`), Lifecycle: "complete",
	}}
	portable, err := CanonicalStateFromCompleteHistory(state)
	require.NoError(t, err)
	assert.Empty(t, portable.Artifacts)
	assert.Equal(t, state.Revision, portable.Revision)
}

func TestCanonicalConversationCompleteHistoryRequiresExactParentPrefix(t *testing.T) {
	parent := canonicalConversationTestState(t, "question", "answer")
	parent.Artifacts = []canonical.Artifact{{
		Provider: "openai", Protocol: "responses", Profile: "profile-a", AdapterVersion: "adapter-v1",
		TurnIndex: 1, PartIndex: 0, RawPayload: []byte(`{"encrypted_content":"trusted"}`), Lifecycle: "complete",
	}}
	complete := parent
	complete.Turns = append(complete.Turns, canonical.Turn{
		Role: "user", Parts: []canonical.Part{{Kind: canonical.PartText, Role: "user", Text: "next"}},
	})
	complete.Artifacts = append(complete.Artifacts, canonical.Artifact{
		Provider: "openai", Protocol: "responses", Profile: "forged", AdapterVersion: "forged",
		TurnIndex: 2, PartIndex: 0, RawPayload: []byte(`{"encrypted_content":"untrusted"}`), Lifecycle: "complete",
	})
	require.NoError(t, complete.Finalize())

	continued, err := ContinueCanonicalConversation(parent, complete, true)
	require.NoError(t, err)
	require.Len(t, continued.Artifacts, 1)
	assert.Equal(t, "trusted", canonicalConversationArtifactValue(t, continued.Artifacts[0], "encrypted_content"))

	conflicting := complete
	conflicting.Turns = append([]canonical.Turn(nil), complete.Turns...)
	conflicting.Turns[1].Parts = append([]canonical.Part(nil), complete.Turns[1].Parts...)
	conflicting.Turns[1].Parts[0].Text = "different answer"
	require.NoError(t, conflicting.Finalize())
	_, err = ContinueCanonicalConversation(parent, conflicting, true)
	assert.ErrorIs(t, err, ErrCanonicalConversationHistory)
}

func TestCanonicalConversationDeltaInheritsContractAndVerifiedArtifacts(t *testing.T) {
	parent := canonicalConversationTestState(t, "question", "answer")
	parent.Instructions = []canonical.Part{{Kind: canonical.PartInstructions, Text: "stable contract"}}
	parent.Artifacts = []canonical.Artifact{{
		Provider: "anthropic", Protocol: "messages", Profile: "profile-b", AdapterVersion: "adapter-v1",
		TurnIndex: 1, PartIndex: 0, RawPayload: []byte(`{"signature":"trusted"}`), Lifecycle: "complete",
	}}
	require.NoError(t, parent.Finalize())
	delta := canonical.New()
	delta.Turns = []canonical.Turn{{
		Role: "user", Parts: []canonical.Part{{Kind: canonical.PartText, Role: "user", Text: "next"}},
	}}
	delta.Artifacts = []canonical.Artifact{{
		Provider: "anthropic", Protocol: "messages", Profile: "forged", AdapterVersion: "forged",
		RawPayload: []byte(`{"signature":"untrusted"}`), Lifecycle: "complete",
	}}
	require.NoError(t, delta.Finalize())

	continued, err := ContinueCanonicalConversation(parent, delta, false)
	require.NoError(t, err)
	assert.Equal(t, parent.Instructions, continued.Instructions)
	assert.Len(t, continued.Turns, 3)
	require.Len(t, continued.Artifacts, 1)
	assert.Equal(t, "trusted", canonicalConversationArtifactValue(t, continued.Artifacts[0], "signature"))
}

func TestCanonicalConversationWithIDFailsClosedWithoutRedis(t *testing.T) {
	previous := virtualCacheRedis
	virtualCacheRedis = nil
	t.Cleanup(func() { virtualCacheRedis = previous })

	_, err := ResolveCanonicalConversation(context.Background(),
		CanonicalConversationScope{Tenant: "tenant-a", VirtualModel: "coding-auto"},
		CanonicalConversationReference{ResponseID: "resp-1"})
	assert.ErrorIs(t, err, ErrCanonicalConversationUnavailable)
}

func TestCommitCanonicalStreamPersistsExactBranchSnapshot(t *testing.T) {
	canonicalConversationTestStore(t)
	state := canonical.New()
	state.Turns = []canonical.Turn{{
		Role: "user", Parts: []canonical.Part{{Kind: canonical.PartText, Role: "user", Text: "question"}},
	}}
	require.NoError(t, state.Finalize())
	parentRevision := state.Revision
	info := &relaycommon.RelayInfo{
		CanonicalState:     &state,
		CanonicalExecution: canonical.NewExecution("resp-1", state.Revision),
		CanonicalConversation: &relaycommon.CanonicalConversationMeta{
			TenantScope: "tenant-a", VirtualModel: "newapi-auto", ConversationID: "conv-1", ResponseID: "resp-1",
			CreatedAt: 1, BranchProvider: "anthropic", BranchProtocol: "messages",
			BranchProfile: "channel-2:model-b:profile-7", AdapterRevision: "adapter-v2",
		},
	}
	require.NoError(t, info.CanonicalExecution.Advance(canonical.StatusRouting))
	require.NoError(t, info.CanonicalExecution.Advance(canonical.StatusUpstreamStarted))
	require.NoError(t, AppendCanonicalTextDelta(info, "assistant", "answer", false))
	require.NoError(t, AppendCanonicalArtifact(info, canonical.Artifact{
		Provider: "forged", Protocol: "forged", Profile: "forged", AdapterVersion: "forged",
		TurnIndex: 0, PartIndex: 0, RawPayload: []byte(`{"signature":"opaque"}`), Lifecycle: "complete",
	}))
	require.NoError(t, CompleteCanonicalStream(info))
	require.NoError(t, CommitCanonicalStream(info, map[string]int{"total_tokens": 2}))

	snapshot, err := ResolveCanonicalConversation(context.Background(), CanonicalConversationScope{
		Tenant: "tenant-a", VirtualModel: "newapi-auto",
	}, CanonicalConversationReference{ResponseID: "resp-1"})
	require.NoError(t, err)
	assert.Equal(t, "conv-1", snapshot.ConversationID)
	assert.Equal(t, parentRevision, info.CanonicalExecution.ParentRevision)
	assert.Equal(t, info.CanonicalState.Revision, snapshot.CanonicalRevision)
	require.Len(t, snapshot.State.Artifacts, 1)
	assert.Equal(t, "anthropic", snapshot.State.Artifacts[0].Provider)
	assert.Equal(t, "messages", snapshot.State.Artifacts[0].Protocol)
	assert.Equal(t, "channel-2:model-b:profile-7", snapshot.State.Artifacts[0].Profile)
	assert.Equal(t, "adapter-v2", snapshot.State.Artifacts[0].AdapterVersion)
	require.NoError(t, CommitCanonicalStream(info, map[string]int{"total_tokens": 2}), "exact replay must be idempotent")
}

func TestCommitCanonicalStreamFailsClosedWhenConversationStoreIsUnavailable(t *testing.T) {
	previous := virtualCacheRedis
	virtualCacheRedis = nil
	t.Cleanup(func() { virtualCacheRedis = previous })
	state := canonical.New()
	state.Turns = []canonical.Turn{{
		Role: "user", Parts: []canonical.Part{{Kind: canonical.PartText, Role: "user", Text: "question"}},
	}}
	require.NoError(t, state.Finalize())
	info := &relaycommon.RelayInfo{
		CanonicalState:     &state,
		CanonicalExecution: canonical.NewExecution("resp-1", state.Revision),
		CanonicalConversation: &relaycommon.CanonicalConversationMeta{
			TenantScope: "tenant-a", VirtualModel: "newapi-auto", ConversationID: "conv-1", ResponseID: "resp-1",
			CreatedAt: 1, BranchProvider: "openai", BranchProtocol: "responses",
			BranchProfile: "channel-1:model-a:profile-1", AdapterRevision: "adapter-v1",
		},
	}
	require.NoError(t, info.CanonicalExecution.Advance(canonical.StatusRouting))
	require.NoError(t, info.CanonicalExecution.Advance(canonical.StatusUpstreamStarted))
	require.NoError(t, AppendCanonicalTextDelta(info, "assistant", "answer", false))
	require.NoError(t, CompleteCanonicalStream(info))

	err := CommitCanonicalStream(info, nil)
	assert.ErrorIs(t, err, ErrCanonicalConversationUnavailable)
	assert.NotEmpty(t, info.CanonicalExecutionError)
}

func TestCanonicalConversationWithIDClassifiesRedisFailureAsUnavailable(t *testing.T) {
	server := miniredis.RunT(t)
	previousClient := virtualCacheRedis
	previousSecret := common.CryptoSecret
	virtualCacheRedis = redis.NewClient(&redis.Options{Addr: server.Addr()})
	common.CryptoSecret = "canonical-conversation-test-secret"
	t.Cleanup(func() {
		_ = virtualCacheRedis.Close()
		virtualCacheRedis = previousClient
		common.CryptoSecret = previousSecret
	})
	server.Close()

	_, err := ResolveCanonicalConversation(context.Background(),
		CanonicalConversationScope{Tenant: "tenant-a", VirtualModel: "coding-auto"},
		CanonicalConversationReference{ResponseID: "resp-1"})
	assert.ErrorIs(t, err, ErrCanonicalConversationUnavailable)
}

func canonicalConversationTestStore(t *testing.T) {
	t.Helper()
	server := miniredis.RunT(t)
	previousClient := virtualCacheRedis
	previousSecret := common.CryptoSecret
	virtualCacheRedis = redis.NewClient(&redis.Options{Addr: server.Addr()})
	common.CryptoSecret = "canonical-conversation-test-secret"
	t.Cleanup(func() {
		_ = virtualCacheRedis.Close()
		virtualCacheRedis = previousClient
		common.CryptoSecret = previousSecret
	})
}

func canonicalConversationTestMultiClientStore(t *testing.T) (*miniredis.Miniredis, *redis.Client, *redis.Client) {
	t.Helper()
	server := miniredis.RunT(t)
	previousClient := virtualCacheRedis
	previousSecret := common.CryptoSecret
	clientA := redis.NewClient(&redis.Options{Addr: server.Addr()})
	clientB := redis.NewClient(&redis.Options{Addr: server.Addr()})
	virtualCacheRedis = clientA
	common.CryptoSecret = "canonical-conversation-test-secret"
	t.Cleanup(func() {
		_ = clientA.Close()
		_ = clientB.Close()
		virtualCacheRedis = previousClient
		common.CryptoSecret = previousSecret
	})
	return server, clientA, clientB
}

func canonicalConversationTestState(t *testing.T, user, assistant string) canonical.State {
	t.Helper()
	state := canonical.New()
	state.Turns = []canonical.Turn{
		{Role: "user", Parts: []canonical.Part{{Kind: canonical.PartText, Role: "user", Text: user}}},
		{Role: "assistant", Parts: []canonical.Part{{Kind: canonical.PartText, Role: "assistant", Text: assistant}}},
	}
	require.NoError(t, state.Finalize())
	return state
}

func canonicalConversationAppendTurn(t *testing.T, state canonical.State, text string) canonical.State {
	t.Helper()
	clone, err := cloneCanonicalState(state)
	require.NoError(t, err)
	clone.Turns = append(clone.Turns, canonical.Turn{
		Role: "user", Parts: []canonical.Part{{Kind: canonical.PartText, Role: "user", Text: text}},
	})
	require.NoError(t, clone.Finalize())
	return clone
}

func canonicalConversationArtifactValue(t *testing.T, artifact canonical.Artifact, key string) string {
	t.Helper()
	var payload map[string]any
	require.NoError(t, common.Unmarshal(artifact.RawPayload, &payload))
	value, ok := payload[key].(string)
	require.True(t, ok)
	return value
}
