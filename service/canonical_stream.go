package service

import (
	"context"
	"fmt"
	"time"

	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relaykit/relayconvert/canonical"
)

func AppendCanonicalTextDelta(info *relaycommon.RelayInfo, role, delta string, reasoning bool) error {
	if info == nil || info.CanonicalExecution.ResponseID == "" {
		return nil
	}
	if err := info.CanonicalExecution.AppendTextDelta(role, delta, reasoning); err != nil {
		info.CanonicalExecutionError = err.Error()
		return fmt.Errorf("append canonical stream text: %w", err)
	}
	return nil
}

func AppendCanonicalRefusalDelta(info *relaycommon.RelayInfo, role, delta string) error {
	if info == nil || info.CanonicalExecution.ResponseID == "" {
		return nil
	}
	if err := info.CanonicalExecution.AppendRefusalDelta(role, delta); err != nil {
		info.CanonicalExecutionError = err.Error()
		return fmt.Errorf("append canonical stream refusal: %w", err)
	}
	return nil
}

func AppendCanonicalRefusalDone(info *relaycommon.RelayInfo, role, refusal string) error {
	if info == nil || info.CanonicalExecution.ResponseID == "" {
		return nil
	}
	if err := info.CanonicalExecution.AppendRefusalDone(role, refusal); err != nil {
		info.CanonicalExecutionError = err.Error()
		return fmt.Errorf("append canonical stream refusal: %w", err)
	}
	return nil
}

func AppendCanonicalToolCallDelta(info *relaycommon.RelayInfo, index int, callID, name, argumentsDelta string) error {
	if info == nil || info.CanonicalExecution.ResponseID == "" {
		return nil
	}
	if err := info.CanonicalExecution.AppendToolCallDelta(index, callID, name, argumentsDelta); err != nil {
		info.CanonicalExecutionError = err.Error()
		return fmt.Errorf("append canonical stream tool call: %w", err)
	}
	return nil
}

func CompleteCanonicalStream(info *relaycommon.RelayInfo) error {
	if info == nil || info.CanonicalExecution.ResponseID == "" {
		return nil
	}
	if err := info.CanonicalExecution.CompleteStream(); err != nil {
		info.CanonicalExecutionError = err.Error()
		return fmt.Errorf("complete canonical stream: %w", err)
	}
	return nil
}

func AppendCanonicalArtifact(info *relaycommon.RelayInfo, artifact canonical.Artifact) error {
	if info == nil || info.CanonicalExecution.ResponseID == "" {
		return nil
	}
	if conversation := info.CanonicalConversation; conversation != nil {
		artifact.Provider = conversation.BranchProvider
		artifact.Protocol = conversation.BranchProtocol
		artifact.Profile = conversation.BranchProfile
		artifact.AdapterVersion = conversation.AdapterRevision
	}
	if err := info.CanonicalExecution.AppendArtifact(artifact); err != nil {
		info.CanonicalExecutionError = err.Error()
		return fmt.Errorf("append canonical artifact: %w", err)
	}
	return nil
}

func CommitCanonicalStream(info *relaycommon.RelayInfo, usage any) error {
	if info == nil || info.CanonicalExecution.ResponseID == "" {
		return nil
	}
	if err := info.CanonicalExecution.CommitResponse(info.CanonicalState, usage); err != nil {
		info.CanonicalExecutionError = err.Error()
		return fmt.Errorf("commit canonical response: %w", err)
	}
	if err := persistCanonicalConversation(info); err != nil {
		info.CanonicalExecutionError = err.Error()
		return fmt.Errorf("persist canonical conversation: %w", err)
	}
	return nil
}

func CommitCanonicalResponse(info *relaycommon.RelayInfo, response canonical.State, usage any) error {
	if info == nil || info.CanonicalExecution.ResponseID == "" {
		return nil
	}
	if len(response.Turns) != 1 {
		return fmt.Errorf("canonical response must contain exactly one assistant turn")
	}
	if err := info.CanonicalExecution.SetCompleteResponse(response.Turns[0].Parts); err != nil {
		return fmt.Errorf("checkpoint canonical response: %w", err)
	}
	for _, artifact := range response.Artifacts {
		artifact.TurnIndex = 0
		if err := AppendCanonicalArtifact(info, artifact); err != nil {
			return fmt.Errorf("append canonical response artifact: %w", err)
		}
	}
	return CommitCanonicalStream(info, usage)
}

func persistCanonicalConversation(info *relaycommon.RelayInfo) error {
	conversation := info.CanonicalConversation
	if conversation == nil {
		return nil
	}
	if info.CanonicalState == nil || info.CanonicalExecution.Commit == nil {
		return fmt.Errorf("canonical response commit is incomplete")
	}
	if conversation.ResponseID != info.CanonicalExecution.ResponseID {
		return fmt.Errorf("canonical response id does not match conversation metadata")
	}
	snapshot := CanonicalConversationSnapshot{
		Scope: CanonicalConversationScope{
			Tenant:       conversation.TenantScope,
			VirtualModel: conversation.VirtualModel,
		},
		ConversationID:    conversation.ConversationID,
		ResponseID:        conversation.ResponseID,
		ParentResponseID:  conversation.ParentResponseID,
		ParentRevision:    conversation.ParentRevision,
		CanonicalRevision: info.CanonicalState.Revision,
		State:             *info.CanonicalState,
		ProducingBranch: CanonicalProviderBranch{
			Provider:        conversation.BranchProvider,
			Protocol:        conversation.BranchProtocol,
			Profile:         conversation.BranchProfile,
			AdapterRevision: conversation.AdapterRevision,
		},
		CreatedAt: conversation.CreatedAt,
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	return CommitCanonicalConversation(ctx, snapshot, conversation.ParentRevision)
}
