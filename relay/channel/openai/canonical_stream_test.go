package openai

import (
	"testing"

	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/relayconvert/canonical"
	"github.com/QuantumNous/new-api/service"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestRecordCanonicalChatChunkAccumulatesToolArguments(t *testing.T) {
	info := canonicalStreamTestInfo(t)
	require.NoError(t, recordCanonicalChatChunk(info, `{"choices":[{"index":0,"delta":{"reasoning_content":"inspect","tool_calls":[{"index":0,"id":"call-1","function":{"name":"read_file","arguments":"{\"path\":"}}]}}]}`))
	require.NoError(t, recordCanonicalChatChunk(info, `{"choices":[{"index":0,"delta":{"content":"done","tool_calls":[{"index":0,"function":{"arguments":"\"main.go\"}"}}]}}]}`))
	require.NoError(t, service.CompleteCanonicalStream(info))

	checkpoint := info.CanonicalExecution.Checkpoints[len(info.CanonicalExecution.Checkpoints)-1]
	require.True(t, checkpoint.Complete)
	assert.Equal(t, "inspect", checkpoint.Parts[0].Text)
	assert.Equal(t, "done", checkpoint.Parts[1].Text)
	assert.Equal(t, "main.go", checkpoint.Parts[2].Arguments["path"])
}

func TestRecordCanonicalResponsesChunkUsesOutputIndexWithoutRequiringContiguousTools(t *testing.T) {
	info := canonicalStreamTestInfo(t)
	index := 2
	require.NoError(t, recordCanonicalResponsesChunk(info, &dto.ResponsesStreamResponse{
		Type: dto.ResponsesOutputTypeItemAdded, OutputIndex: &index,
		Item: &dto.ResponsesOutput{Type: dto.BuildInCallFunctionCall, CallId: "call-2", Name: "run_tests"},
	}))
	require.NoError(t, recordCanonicalResponsesChunk(info, &dto.ResponsesStreamResponse{
		Type: "response.function_call_arguments.delta", OutputIndex: &index, Delta: `{"package":"./..."}`,
	}))
	require.NoError(t, service.CompleteCanonicalStream(info))

	checkpoint := info.CanonicalExecution.Checkpoints[len(info.CanonicalExecution.Checkpoints)-1]
	require.Len(t, checkpoint.Parts, 1)
	assert.Equal(t, "./...", checkpoint.Parts[0].Arguments["package"])
}

func TestRecordCanonicalResponsesChunkCapturesEncryptedReasoningArtifact(t *testing.T) {
	info := canonicalStreamTestInfo(t)
	require.NoError(t, recordCanonicalResponsesChunk(info, &dto.ResponsesStreamResponse{
		Type: dto.ResponsesOutputTypeItemDone,
		Item: &dto.ResponsesOutput{Type: "reasoning", ID: "reasoning-1", EncryptedContent: "opaque-encrypted"},
	}))

	require.Len(t, info.CanonicalExecution.ResponseArtifacts, 1)
	artifact := info.CanonicalExecution.ResponseArtifacts[0]
	assert.Equal(t, "openai", artifact.Provider)
	assert.Equal(t, "reasoning-1", artifact.SourceID)
	assert.Contains(t, string(artifact.RawPayload), "opaque-encrypted")
}

func canonicalStreamTestInfo(t *testing.T) *relaycommon.RelayInfo {
	t.Helper()
	info := &relaycommon.RelayInfo{CanonicalExecution: canonical.NewExecution("response-1", "revision-1")}
	require.NoError(t, info.CanonicalExecution.Advance(canonical.StatusRouting))
	require.NoError(t, info.CanonicalExecution.Advance(canonical.StatusUpstreamStarted))
	return info
}
