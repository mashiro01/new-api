package main

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestRunCaseExecutesToolLoopAndScoresVerifier(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	fixture := filepath.Join(root, "fixture")
	require.NoError(t, os.Mkdir(fixture, 0o700))
	require.NoError(t, os.WriteFile(filepath.Join(fixture, "go.mod"), []byte("module quality/test\n\ngo 1.22\n"), 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(fixture, "calculator.go"), []byte("package calculator\nfunc Add(a, b int) int { return a - b }\n"), 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(fixture, "calculator_test.go"), []byte("package calculator\nimport \"testing\"\nfunc TestAdd(t *testing.T) { if Add(2, 3) != 5 { t.Fail() } }\n"), 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(root, "prompt.txt"), []byte("fix the bug"), 0o600))

	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(response http.ResponseWriter, request *http.Request) {
		assert.Equal(t, "Bearer token", request.Header.Get("Authorization"))
		turn := calls.Add(1)
		response.Header().Set("X-Oneapi-Request-Id", fmt.Sprintf("request-%d", turn))
		response.Header().Set("X-Vsr-Selected-Model", "selected-model")
		response.Header().Set("X-Vsr-Routing-Latency-Ms", "7")
		response.Header().Set("X-Vsr-Request-Translation-Latency-Ms", "2")
		response.Header().Set("X-Vsr-Upstream-Response-Headers-Ms", "9")
		response.Header().Set("Content-Type", "application/json")
		if turn == 1 {
			_, _ = response.Write([]byte(`{"model":"quality-arm","output":[{"type":"function_call","call_id":"call-1","name":"write_file","arguments":"{\"path\":\"calculator.go\",\"content\":\"package calculator\\nfunc Add(a, b int) int { return a + b }\\n\"}"}],"usage":{"input_tokens":10,"output_tokens":5}}`))
			return
		}
		_, _ = response.Write([]byte(`{"model":"quality-arm","output":[{"type":"function_call","call_id":"call-2","name":"run_tests","arguments":"{}"}],"usage":{"input_tokens":12,"output_tokens":2}}`))
	}))
	defer server.Close()

	configuration := validTestManifest()
	configuration.Arms = []arm{{ID: "fixed-a", Model: "quality-arm", Mode: "fixed"}, {ID: "auto", Model: "quality-auto", Mode: "semantic-auto"}}
	item := matrixCase{
		Arm: configuration.Arms[0], Task: task{ID: "bugfix", Fixture: "fixture", Prompt: "prompt.txt", Tags: []string{"quick-edit"}},
		Repetition: 1, Sequence: 1,
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	result := runCase(ctx, server.Client(), server.URL, "token", configuration, root, item)

	assert.Equal(t, "pass", result.Status)
	assert.True(t, result.TaskPassed)
	assert.Equal(t, 2, result.Turns)
	assert.Equal(t, 2, result.ToolCalls)
	assert.Equal(t, []string{"request-1", "request-2"}, result.RequestIDs)
	assert.Equal(t, map[string]int{"input_tokens": 22, "output_tokens": 7}, result.Usage)
	require.Len(t, result.TurnMetrics, 2)
	assert.Equal(t, 10, result.TurnMetrics[0].InputTokens)
	assert.Equal(t, "selected-model", result.TurnMetrics[0].SelectedModel)
	assert.Equal(t, int64(7), result.TurnMetrics[0].RouterLatencyMS)
	assert.Equal(t, int64(2), result.TurnMetrics[0].RequestTranslationMS)
	assert.Equal(t, int64(2), result.TurnMetrics[0].InferredUpstreamMS)
	assert.Equal(t, 5, result.TurnMetrics[0].OutputTokens)
	assert.Equal(t, []string{"write_file"}, result.TurnMetrics[0].ToolNames)
	assert.Equal(t, []string{"ok"}, result.TurnMetrics[0].ToolOutcomes)
	assert.Equal(t, []string{"run_tests"}, result.TurnMetrics[1].ToolNames)
	assert.Equal(t, []string{"tests_passed"}, result.TurnMetrics[1].ToolOutcomes)
	assert.NotEmpty(t, result.PromptSHA256)
	assert.NotEmpty(t, result.FixtureSHA256)
	assert.Equal(t, int32(2), calls.Load())

	item.Arm = configuration.Arms[1]
	semanticResult := runCase(ctx, server.Client(), server.URL, "token", configuration, root, item)
	assert.Equal(t, "fail", semanticResult.Status)
	assert.Equal(t, "model_identity", semanticResult.ErrorClass)
	assert.True(t, semanticResult.VisibleModelMismatch)
	assert.Equal(t, int32(3), calls.Load())
}

func TestExecuteToolRejectsWorkspaceEscape(t *testing.T) {
	t.Parallel()
	workspace := t.TempDir()
	outside := filepath.Join(filepath.Dir(workspace), "outside.txt")

	output := executeTool(context.Background(), workspace, "write_file", `{"path":"../outside.txt","content":"bad"}`)

	assert.Equal(t, "tool_error: invalid path", output)
	_, err := os.Stat(outside)
	assert.ErrorIs(t, err, os.ErrNotExist)
}

func TestExecuteToolProtectsVerifierFiles(t *testing.T) {
	t.Parallel()
	workspace := t.TempDir()
	testsPath := filepath.Join(workspace, "feature_test.go")
	require.NoError(t, os.WriteFile(testsPath, []byte("original"), 0o600))

	output := executeTool(context.Background(), workspace, "write_file", `{"path":"feature_test.go","content":"changed"}`)

	assert.Equal(t, "tool_error: verifier files are read-only", output)
	data, err := os.ReadFile(testsPath)
	require.NoError(t, err)
	assert.Equal(t, "original", string(data))
}

func TestValidateManifestRejectsDuplicateModelsAndInvalidBounds(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name   string
		mutate func(*manifest)
		want   string
	}{
		{name: "duplicate model", mutate: func(value *manifest) { value.Arms[1].Model = value.Arms[0].Model }, want: "duplicate arm model"},
		{name: "turn bound", mutate: func(value *manifest) { value.MaxTurns = 0 }, want: "matrix bounds"},
		{name: "missing identity", mutate: func(value *manifest) { value.RouterConfigHash = "" }, want: "identity"},
		{name: "missing semantic arm", mutate: func(value *manifest) { value.Arms[2].Mode = "fixed" }, want: "exactly one"},
		{name: "obsolete deterministic mode", mutate: func(value *manifest) { value.Arms[1].Mode = "deterministic-auto" }, want: "invalid arm"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			configuration := validTestManifest()
			test.mutate(&configuration)
			assert.ErrorContains(t, validateManifest(configuration), test.want)
		})
	}
}

func TestSummarizeTreatsTaskFailureAsEvidenceAndBlockedAsIncomplete(t *testing.T) {
	t.Parallel()
	configuration := validTestManifest()
	results := []evaluationResult{
		{ArmID: "fixed-a", Status: "pass", TaskPassed: true, DurationMS: 100},
		{ArmID: "auto", Status: "fail", DurationMS: 200},
		{ArmID: "semantic", Status: "fail", DurationMS: 300},
	}

	summary := summarize(configuration, results)

	assert.True(t, summary.Complete)
	assert.Equal(t, 1, summary.Passed)
	assert.Equal(t, 1.0, summary.ByArm["fixed-a"].PassRate)
	assert.Zero(t, summary.ByArm["auto"].PassRate)
	results[1].Status = "blocked"
	assert.False(t, summarize(configuration, results).Complete)
}

func TestTokenAccountingDoesNotDoubleCountProtocolAliases(t *testing.T) {
	t.Parallel()
	usage := map[string]int{
		"input_tokens": 100, "prompt_tokens": 100,
		"output_tokens": 20, "completion_tokens": 20, "total_tokens": 120,
	}

	assert.Equal(t, 120, normalizedTotalTokens(usage))
	assert.Equal(t, 20, responseCompletionTokens(map[string]any{
		"output_tokens": float64(20), "completion_tokens": float64(20),
	}))
}

func TestCallResponsesClassifiesTimeoutAsMeasuredFailure(t *testing.T) {
	t.Parallel()
	release := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(response http.ResponseWriter, request *http.Request) {
		select {
		case <-request.Context().Done():
		case <-release:
		}
	}))
	defer server.Close()
	defer close(release)
	ctx, cancel := context.WithTimeout(context.Background(), time.Millisecond)
	defer cancel()

	_, failure := callResponses(ctx, server.Client(), server.URL, "token", "quality-arm", []any{}, 32)

	require.NotNil(t, failure)
	assert.Equal(t, "turn_timeout", failure.class)
	assert.False(t, failure.blocked)
}

func TestCallResponsesClassifiesHTTPAvailabilityAndConfiguration(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name        string
		statusCode  int
		wantBlocked bool
	}{
		{name: "upstream unavailable is measured", statusCode: http.StatusBadGateway, wantBlocked: false},
		{name: "invalid credentials block evaluation", statusCode: http.StatusUnauthorized, wantBlocked: true},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(response http.ResponseWriter, request *http.Request) {
				response.Header().Set("Content-Type", "application/json")
				response.WriteHeader(test.statusCode)
				_, _ = response.Write([]byte(`{"error":{"type":"provider_error","code":"invalid_tool_history"}}`))
			}))
			defer server.Close()

			call, failure := callResponses(context.Background(), server.Client(), server.URL, "token", "quality-arm", []any{}, 32)

			require.NotNil(t, failure)
			assert.Equal(t, "http_status", failure.class)
			assert.Equal(t, test.wantBlocked, failure.blocked)
			assert.Equal(t, test.statusCode, call.HTTPStatus)
			assert.Equal(t, "provider_error", call.HTTPErrorType)
			assert.Equal(t, "invalid_tool_history", call.HTTPErrorCode)
			assert.Zero(t, call.PostRouteHeadersMS)
			assert.Zero(t, call.InferredUpstreamMS)
			assert.Zero(t, call.PostUpstreamHeadersMS)
		})
	}
}

func TestResponseCacheTokensNormalizesClaudeUsage(t *testing.T) {
	t.Parallel()
	usage := map[string]any{
		"prompt_tokens_details": map[string]any{"cached_tokens": float64(40)},
		"billing_usage": map[string]any{"claude_usage": map[string]any{
			"cache_read_input_tokens": float64(40), "cache_creation_input_tokens": float64(60),
		}},
	}

	readTokens, writeTokens := responseCacheTokens(usage)

	assert.Equal(t, 40, readTokens)
	assert.Equal(t, 60, writeTokens)
}

func TestPercentileUsesNearestRank(t *testing.T) {
	t.Parallel()
	values := []int64{1, 2, 3, 4, 5, 6, 7, 8, 9, 10}

	assert.EqualValues(t, 5, percentile(values, 0.50))
	assert.EqualValues(t, 10, percentile(values, 0.95))
}

func TestShouldQuarantineArmOnlyWhenEvaluationIsBlocked(t *testing.T) {
	t.Parallel()
	assert.True(t, shouldQuarantineArm(evaluationResult{Status: "blocked", ErrorClass: "transport"}))
	assert.False(t, shouldQuarantineArm(evaluationResult{Status: "fail", ErrorClass: "http_status"}))
	assert.False(t, shouldQuarantineArm(evaluationResult{Status: "fail", ErrorClass: "output_limit_violation"}))
	assert.False(t, shouldQuarantineArm(evaluationResult{Status: "fail", ErrorClass: "task"}))
}

func validTestManifest() manifest {
	return manifest{
		ExperimentID: "experiment", CandidateConfigHash: "candidate-hash", RouterImage: "router@sha256:test",
		RouterConfigHash: "router-hash", RouterThreshold: "threshold", TaxonomyVersion: "taxonomy",
		Repetitions: 1, MaxTurns: 4, MaxOutputTokens: 512, TurnTimeoutSeconds: 30,
		MaxTotalTokens: 4096,
		Arms: []arm{
			{ID: "fixed-a", Model: "quality-fixed-a", Mode: "fixed"},
			{ID: "fixed-b", Model: "quality-fixed-b", Mode: "fixed"},
			{ID: "semantic", Model: "quality-semantic", Mode: "semantic-auto"},
		},
		Tasks: []task{{ID: "task", Fixture: "fixture", Prompt: "prompt.txt"}},
	}
}
