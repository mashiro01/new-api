package claude

import (
	"testing"

	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/relayconvert/canonical"
	"github.com/QuantumNous/new-api/service"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestRecordCanonicalClaudeChunkAccumulatesThinkingAndToolJSON(t *testing.T) {
	info := &relaycommon.RelayInfo{CanonicalExecution: canonical.NewExecution("response-1", "revision-1")}
	require.NoError(t, info.CanonicalExecution.Advance(canonical.StatusRouting))
	require.NoError(t, info.CanonicalExecution.Advance(canonical.StatusUpstreamStarted))
	index := 1
	require.NoError(t, recordCanonicalClaudeChunk(info, &dto.ClaudeResponse{
		Type: "content_block_start", Index: &index,
		ContentBlock: &dto.ClaudeMediaMessage{Type: "tool_use", Id: "call-1", Name: "write_file"},
	}))
	thinking := "inspect"
	require.NoError(t, recordCanonicalClaudeChunk(info, &dto.ClaudeResponse{
		Type: "content_block_delta", Index: &index,
		Delta: &dto.ClaudeMediaMessage{Type: "thinking_delta", Thinking: &thinking},
	}))
	arguments := `{"path":"main.go"}`
	require.NoError(t, recordCanonicalClaudeChunk(info, &dto.ClaudeResponse{
		Type: "content_block_delta", Index: &index,
		Delta: &dto.ClaudeMediaMessage{Type: "input_json_delta", PartialJson: &arguments},
	}))
	require.NoError(t, service.CompleteCanonicalStream(info))

	checkpoint := info.CanonicalExecution.Checkpoints[len(info.CanonicalExecution.Checkpoints)-1]
	require.True(t, checkpoint.Complete)
	assert.Equal(t, "inspect", checkpoint.Parts[0].Text)
	assert.Equal(t, "main.go", checkpoint.Parts[1].Arguments["path"])
}

func TestRecordCanonicalClaudeChunkCapturesCompleteSignatureArtifact(t *testing.T) {
	info := &relaycommon.RelayInfo{CanonicalExecution: canonical.NewExecution("response-1", "revision-1")}
	require.NoError(t, info.CanonicalExecution.Advance(canonical.StatusRouting))
	require.NoError(t, info.CanonicalExecution.Advance(canonical.StatusUpstreamStarted))
	thinking := "private reasoning"
	require.NoError(t, recordCanonicalClaudeChunk(info, &dto.ClaudeResponse{
		Type: "content_block_delta", Delta: &dto.ClaudeMediaMessage{Type: "thinking_delta", Thinking: &thinking},
	}))
	require.NoError(t, recordCanonicalClaudeChunk(info, &dto.ClaudeResponse{
		Type: "content_block_delta", Delta: &dto.ClaudeMediaMessage{Type: "signature_delta", Signature: "opaque-signature"},
	}))

	require.Len(t, info.CanonicalExecution.ResponseArtifacts, 1)
	artifact := info.CanonicalExecution.ResponseArtifacts[0]
	assert.Equal(t, "anthropic", artifact.Provider)
	assert.Contains(t, string(artifact.RawPayload), "opaque-signature")
	assert.Contains(t, string(artifact.RawPayload), "private reasoning")
}

func TestRecordCanonicalClaudeChunkKeepsNativeRefusalSeparateFromText(t *testing.T) {
	info := &relaycommon.RelayInfo{CanonicalExecution: canonical.NewExecution("response-1", "revision-1")}
	require.NoError(t, info.CanonicalExecution.Advance(canonical.StatusRouting))
	require.NoError(t, info.CanonicalExecution.Advance(canonical.StatusUpstreamStarted))
	refusal := "I cannot help."
	require.NoError(t, recordCanonicalClaudeChunk(info, &dto.ClaudeResponse{
		Type: "content_block_start", ContentBlock: &dto.ClaudeMediaMessage{Type: "refusal", Refusal: refusal},
	}))
	require.NoError(t, service.CompleteCanonicalStream(info))

	checkpoint := info.CanonicalExecution.Checkpoints[len(info.CanonicalExecution.Checkpoints)-1]
	require.True(t, checkpoint.Complete)
	require.Len(t, checkpoint.Parts, 1)
	assert.Equal(t, canonical.PartRefusal, checkpoint.Parts[0].Kind)
	assert.Equal(t, refusal, checkpoint.Parts[0].Text)
}
