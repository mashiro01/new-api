package canonical

import (
	"strings"
	"testing"

	kitutil "github.com/QuantumNous/new-api/relaykit/relayconvert/kitutil"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestRoutingViewsSeparateTaskHistoryCurrentAndPrivateArtifacts(t *testing.T) {
	state := New()
	state.Instructions = []Part{{Kind: PartInstructions, Text: "fix tests", Raw: map[string]any{"signature": "private"}}}
	state.Turns = []Turn{
		{Role: "user", Parts: []Part{{Kind: PartText, Text: "initial task"}}},
		{Role: "assistant", Parts: []Part{{Kind: PartToolCallBatch, CallID: "call-1", Name: "go_test", Arguments: map[string]any{"package": "./..."}}}},
		{Role: "tool", Parts: []Part{{Kind: PartToolResult, CallID: "call-1", Result: map[string]any{"success": false, "exit_code": float64(1), "tests": "failed"}}}},
		{Role: "user", Parts: []Part{{Kind: PartText, Text: "continue"}}},
	}
	state.Artifacts = []Artifact{{Provider: "anthropic", RawPayload: []byte(`{"signature":"private"}`)}}
	state.Turns[1].Parts = append(state.Turns[1].Parts, Part{Kind: PartUsage, Raw: map[string]any{"usage": 999}})
	require.NoError(t, state.Finalize())

	views, err := state.RoutingViews()
	require.NoError(t, err)
	require.NotNil(t, views.Task.Initial)
	assert.Equal(t, "initial task", views.Task.Initial.Parts[0].Text)
	require.NotNil(t, views.Current)
	assert.Equal(t, "continue", views.Current.Parts[0].Text)
	require.Len(t, views.History, 2)
	require.Len(t, views.ToolState, 1)
	assert.Equal(t, "failed", views.ToolState[0].Status)
	require.NotNil(t, views.ToolState[0].ExitCode)
	assert.Equal(t, 1, *views.ToolState[0].ExitCode)
	assert.Nil(t, views.Task.Instructions[0].Raw)
	encoded, err := kitutil.Marshal(views)
	require.NoError(t, err)
	for _, private := range []string{"signature", "private", "encrypted_content", "usage", "999"} {
		assert.False(t, strings.Contains(string(encoded), private), string(encoded))
	}
}

func TestRoutingViewsExposeToolTimeoutExitAndCompileState(t *testing.T) {
	state := New()
	state.Turns = []Turn{
		{Role: "user", Parts: []Part{{Kind: PartText, Text: "fix build"}}},
		{Role: "tool", Parts: []Part{{Kind: PartToolResult, CallID: "call-1", Result: map[string]any{
			"timeout": true, "exit_code": float64(124), "tests": "failed", "compile": "failed",
		}}}},
	}
	require.NoError(t, state.Finalize())

	views, err := state.RoutingViews()
	require.NoError(t, err)
	require.Len(t, views.ToolState, 1)
	assert.Equal(t, "timeout", views.ToolState[0].Status)
	require.NotNil(t, views.ToolState[0].ExitCode)
	assert.Equal(t, 124, *views.ToolState[0].ExitCode)
	assert.Equal(t, "failed", views.ToolState[0].Tests)
	assert.Equal(t, "failed", views.ToolState[0].Compile)
}

func TestRoutingViewsKeepToolSemanticsWithoutParameterSchemas(t *testing.T) {
	state := New()
	state.Turns = []Turn{{Role: "user", Parts: []Part{{Kind: PartText, Text: "inspect the repository"}}}}
	state.Tools = []ToolDefinition{{
		Name: "read_file", Description: "Read a repository file",
		Parameters: map[string]any{"properties": map[string]any{"private_schema_marker": map[string]any{"type": "string"}}},
	}}
	require.NoError(t, state.Finalize())

	views, err := state.RoutingViews()
	require.NoError(t, err)
	require.Len(t, views.Capabilities.Tools, 1)
	assert.Equal(t, "read_file", views.Capabilities.Tools[0].Name)
	assert.Equal(t, "Read a repository file", views.Capabilities.Tools[0].Description)
	encoded, err := kitutil.Marshal(views)
	require.NoError(t, err)
	assert.NotContains(t, string(encoded), "private_schema_marker")
}

func TestRoutingViewsUseCurrentTaskAsBoundedHighWeightQuery(t *testing.T) {
	state := New()
	state.Turns = []Turn{
		{Role: "user", Parts: []Part{{Kind: PartText, Text: "repair the authorization cache race"}}},
		{Role: "tool", Parts: []Part{{Kind: PartToolResult, CallID: "call-1", Result: map[string]any{"success": false, "tests": "first failure"}}}},
		{Role: "assistant", Parts: []Part{{Kind: PartToolCallBatch, CallID: "call-2", Name: "run_tests", Arguments: map[string]any{"race": true}}}},
		{Role: "tool", Parts: []Part{{Kind: PartToolResult, CallID: "call-2", Result: map[string]any{"success": true, "tests": "race suite passed"}}}},
		{Role: "user", Parts: []Part{{Kind: PartText, Text: "verify the repair"}}},
	}
	require.NoError(t, state.Finalize())

	views, err := state.RoutingViews()
	require.NoError(t, err)
	query := views.CurrentTaskView()

	require.NotNil(t, query.Task.Initial)
	assert.Equal(t, "repair the authorization cache race", query.Task.Initial.Parts[0].Text)
	require.NotNil(t, query.Current)
	assert.Equal(t, "verify the repair", query.Current.Parts[0].Text)
	require.NotNil(t, query.LatestTool)
	assert.Equal(t, "call-2", query.LatestTool.CallID)
	assert.Equal(t, "race suite passed", query.LatestTool.Tests)
	encoded, err := kitutil.Marshal(query)
	require.NoError(t, err)
	assert.NotContains(t, string(encoded), "first failure")
}

func TestRoutingViewsOmitDuplicateCurrentOnInitialRequest(t *testing.T) {
	state := New()
	state.Turns = []Turn{{Role: "user", Parts: []Part{{Kind: PartText, Text: "implement the task"}}}}
	require.NoError(t, state.Finalize())

	views, err := state.RoutingViews()
	require.NoError(t, err)

	require.NotNil(t, views.Task.Initial)
	assert.Nil(t, views.Current)
	assert.Empty(t, views.History)
}
