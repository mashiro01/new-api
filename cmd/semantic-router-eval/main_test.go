package main

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/relaykit/relayconvert/canonical"
	"github.com/QuantumNous/new-api/service/routeplan"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestLoadDatasetRejectsInvalidExpectedModels(t *testing.T) {
	t.Parallel()

	path := filepath.Join(t.TempDir(), "dataset.jsonl")
	require.NoError(t, os.WriteFile(path, []byte(
		`{"id":"case","text":"task","task_class":"quick-edit","objective":"balanced","expected_models":["flash"," flash "],"label_basis":"execution-eval"}`+"\n",
	), 0o600))

	_, err := loadDataset(path)

	assert.ErrorContains(t, err, "duplicates expected model")
}

func TestLoadDatasetAcceptsFullConversation(t *testing.T) {
	t.Parallel()

	path := filepath.Join(t.TempDir(), "dataset.jsonl")
	require.NoError(t, os.WriteFile(path, []byte(
		`{"id":"case","messages":[{"role":"system","content":"repo rules"},{"role":"user","content":"audit billing"},{"role":"assistant","content":"I inspected quota"},{"role":"user","content":"continue"}],"task_class":"complex-agent","objective":"balanced"}`+"\n",
	), 0o600))

	cases, err := loadDataset(path)

	require.NoError(t, err)
	require.Len(t, cases, 1)
	assert.Empty(t, cases[0].Text)
	assert.Len(t, cases[0].Messages, 4)
	assert.Empty(t, cases[0].ExpectedModels)
}

func TestLoadDatasetAcceptsCheckedInRoutingOnlyLadders(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name      string
		path      string
		caseCount int
	}{
		{name: "turn ladder", path: "agent-turn-ladder.jsonl", caseCount: 12},
		{name: "context ladder", path: "agent-context-ladder.jsonl", caseCount: 5},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()

			cases, err := loadDataset(filepath.Join("..", "..", "eval", "semantic-router", test.path))

			require.NoError(t, err)
			require.Len(t, cases, test.caseCount)
			for _, item := range cases {
				assert.Empty(t, item.ExpectedModels, "routing-only case %s must remain unscored", item.ID)
				assert.Empty(t, item.LabelBasis, "routing-only case %s must not claim a winner basis", item.ID)
				assert.NotEmpty(t, item.Messages, "routing-only case %s must carry its full conversation", item.ID)
			}
		})
	}
}

func TestCheckedInRoutingOnlyLaddersPreserveDeclaredStepsAndSizes(t *testing.T) {
	t.Parallel()

	turnCases, err := loadDataset(filepath.Join("..", "..", "eval", "semantic-router", "agent-turn-ladder.jsonl"))
	require.NoError(t, err)
	require.Len(t, turnCases, 12)
	expectedMessageCounts := []int{2, 5, 8, 11, 2, 5, 8, 11, 14, 17, 20, 23}
	for index, expected := range expectedMessageCounts {
		assert.Len(t, turnCases[index].Messages, expected, "case %s must contain the complete cumulative trace", turnCases[index].ID)
	}

	contextCases, err := loadDataset(filepath.Join("..", "..", "eval", "semantic-router", "agent-context-ladder.jsonl"))
	require.NoError(t, err)
	require.Len(t, contextCases, 5)
	expectedContextBytes := []int{2 << 10, 8 << 10, 24 << 10, 32 << 10, 96 << 10}
	for index, expected := range expectedContextBytes {
		require.GreaterOrEqual(t, len(contextCases[index].Messages), 2)
		assert.Len(t, contextCases[index].Messages[1].Content, expected, "case %s must preserve its declared context bucket", contextCases[index].ID)
	}
}

func TestLoadDatasetRequiresEvidenceForScoredLabels(t *testing.T) {
	t.Parallel()

	path := filepath.Join(t.TempDir(), "dataset.jsonl")
	require.NoError(t, os.WriteFile(path, []byte(
		`{"id":"case","text":"task","task_class":"quick-edit","objective":"balanced","expected_models":["flash"]}`+"\n",
	), 0o600))

	_, err := loadDataset(path)

	assert.ErrorContains(t, err, "expected_models and label_basis together")
}

func TestLoadDatasetRejectsNonPositiveMaxTokens(t *testing.T) {
	t.Parallel()

	path := filepath.Join(t.TempDir(), "dataset.jsonl")
	require.NoError(t, os.WriteFile(path, []byte(
		`{"id":"case","text":"task","task_class":"quick-edit","objective":"balanced","max_tokens":0}`+"\n",
	), 0o600))

	_, err := loadDataset(path)

	assert.ErrorContains(t, err, "max_tokens must be positive")
}

func TestEvaluateReportsQualityAndDegradation(t *testing.T) {
	t.Parallel()

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, request *http.Request) {
		if request.URL.Path != "/v1/chat/completions" {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		assert.Equal(t, "Bearer secret", request.Header.Get("Authorization"))
		assert.Empty(t, request.Header.Get(routeplan.AutoControlMarkerHeader))
		assert.Empty(t, request.Header.Get(routeplan.AutoAllowedModelsHeader))
		assert.Empty(t, request.Header.Get(routeplan.AutoSelectionOnlyHeader))
		var payload routeRequest
		if !assert.NoError(t, common.DecodeJson(request.Body, &payload)) {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		assert.NotEmpty(t, payload.Messages)
		w.Header().Set("x-vsr-selected-model", "sonnet5")
		w.Header().Set("x-vsr-selected-decision", "coding-agent-auto")
		w.Header().Set("x-vsr-selected-algorithm", "router_dc")
		w.Header().Set("x-vsr-routing-latency-ms", "12")
		w.Header().Set("x-vsr-request-translation-latency-ms", "0")
		w.Header().Set("x-vsr-upstream-response-headers-ms", "25")
		w.Header().Set("x-vsr-selected-recipe", "coding-agent-auto")
		w.Header().Set("x-vsr-selected-confidence", "0.9")
		_, err := w.Write([]byte(`{"choices":[],"usage":{"completion_tokens":1}}`))
		assert.NoError(t, err)
	}))
	t.Cleanup(server.Close)
	cases := []evaluationCase{
		{ID: "complex-refactor", Text: "Refactor this package", TaskClass: "complex-agent", Objective: "balanced", ExpectedModels: []string{"sonnet5", "opus48"}, LabelBasis: "execution-eval", Tags: []string{"coding"}},
		{ID: "quick-edit", Text: "Rename this variable", TaskClass: "quick-edit", Objective: "balanced", ExpectedModels: []string{"flash"}, LabelBasis: "execution-eval", Tags: []string{"coding"}},
	}

	results, summary, err := evaluate(t.Context(), server.Client(), server.URL, "coding-auto", "secret", cases, time.Second, 1, false)

	require.NoError(t, err)
	require.Len(t, results, 2)
	assert.Equal(t, 1, results[0].MessageCount)
	assert.True(t, results[0].Matched)
	assert.False(t, results[1].Matched)
	assert.Equal(t, 2, summary.Accepted)
	require.NotNil(t, results[0].RoutingLatencyMS)
	assert.Equal(t, int64(12), *results[0].RoutingLatencyMS)
	require.NotNil(t, results[0].TranslationMS)
	assert.Zero(t, *results[0].TranslationMS)
	require.NotNil(t, results[0].UpstreamHeadersMS)
	assert.Equal(t, int64(25), *results[0].UpstreamHeadersMS)
	require.NotNil(t, summary.P50RoutingLatencyMS)
	assert.Equal(t, int64(12), *summary.P50RoutingLatencyMS)
	require.NotNil(t, summary.P95RoutingLatencyMS)
	assert.Equal(t, int64(12), *summary.P95RoutingLatencyMS)
	assert.Equal(t, 2, summary.ScoredAccepted)
	assert.Equal(t, 1.0, summary.AcceptanceRate)
	assert.Equal(t, 1, summary.Matched)
	require.NotNil(t, summary.MatchRate)
	assert.Equal(t, 0.5, *summary.MatchRate)
	assert.Equal(t, 2, summary.ModelCounts["sonnet5"])
	require.Contains(t, summary.TagSummaries, "coding")
	assert.Equal(t, 2, summary.TagSummaries["coding"].Cases)
	require.NotNil(t, summary.TagSummaries["coding"].MatchRate)
	assert.Equal(t, 0.5, *summary.TagSummaries["coding"].MatchRate)
	assert.Equal(t, 1, summary.ClassSummaries["complex-agent"].Matched)
	assert.Equal(t, 1, summary.ClassSummaries["quick-edit"].ModelCounts["sonnet5"])
}

func TestEvaluateSendsCompleteConversationToDataPlane(t *testing.T) {
	t.Parallel()

	expectedMessages := []routeMessage{
		{Role: "system", Content: "repository rules"},
		{Role: "user", Content: "find the billing overflow"},
		{Role: "assistant", Content: "I found the settlement path"},
		{Role: "user", Content: "continue"},
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, request *http.Request) {
		var payload routeRequest
		if !assert.NoError(t, common.DecodeJson(request.Body, &payload)) {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		assert.Equal(t, expectedMessages, payload.Messages)
		w.Header().Set("x-vsr-selected-model", "opus48")
		w.Header().Set("x-vsr-selected-decision", "coding-agent-auto")
		w.Header().Set("x-vsr-selected-algorithm", "router_dc")
		w.Header().Set("x-vsr-routing-latency-ms", "12")
		_, err := w.Write([]byte(`{"choices":[],"usage":{"completion_tokens":1}}`))
		assert.NoError(t, err)
	}))
	t.Cleanup(server.Close)

	results, _, err := evaluate(t.Context(), server.Client(), server.URL, "coding-auto", "", []evaluationCase{{
		ID: "continued-agent-task", Messages: expectedMessages, TaskClass: "complex-agent", Objective: "balanced", ExpectedModels: []string{"opus48"}, LabelBasis: "execution-eval",
	}}, time.Second, 1, false)

	require.NoError(t, err)
	require.Len(t, results, 1)
	assert.Equal(t, len(expectedMessages), results[0].MessageCount)
	assert.True(t, results[0].Matched)
	assert.Equal(t, viewModeComplete, results[0].ViewMode)
	assert.Equal(t, len(expectedMessages), results[0].SourceMessageCount)
}

func TestEvaluatePreservesSelectionFactsAndGenerationBudget(t *testing.T) {
	t.Parallel()

	maxTokens := 2048
	opusCost := int64(102_400)
	flashCost := int64(5_740)
	pricingVersion := "price-v1"
	facts := &routeplan.SelectionFacts{
		Version:  routeplan.SelectionFactsVersion,
		Revision: "candidate-config-v1",
		Candidates: []routeplan.CandidateSelectionFacts{
			{CandidateID: "opus48", PricingVersion: &pricingVersion, SupplierEstimatedCostMicrousd: &opusCost},
			{CandidateID: "deepseekv4-flash", PricingVersion: &pricingVersion, SupplierEstimatedCostMicrousd: &flashCost},
		},
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, request *http.Request) {
		var payload routeRequest
		require.NoError(t, common.DecodeJson(request.Body, &payload))
		assert.Equal(t, maxTokens, payload.MaxTokens)
		assert.Equal(t, facts, payload.SelectionFacts)
		assert.Equal(t, routeplan.AutoControlVersion, request.Header.Get(routeplan.AutoControlMarkerHeader))
		assert.Equal(t, "opus48,deepseekv4-flash", request.Header.Get(routeplan.AutoAllowedModelsHeader))
		assert.Len(t, request.Header.Get(routeplan.AutoStateScopeHeader), 64)
		assert.Equal(t, routeplan.AutoControlVersion, request.Header.Get(routeplan.AutoSelectionOnlyHeader))
		w.Header().Set("x-vsr-selected-model", "deepseekv4-flash")
		w.Header().Set("x-vsr-selected-algorithm", "router_dc")
		w.Header().Set("x-vsr-routing-latency-ms", "1")
		w.Header().Set("x-vsr-selection-only", routeplan.AutoControlVersion)
		_, err := w.Write([]byte(`{"version":"v1","selected_model":"deepseekv4-flash","candidates":[{"model":"deepseekv4-flash","score":0.9},{"model":"opus48","score":0.8}]}`))
		require.NoError(t, err)
	}))
	t.Cleanup(server.Close)

	results, _, err := evaluate(t.Context(), server.Client(), server.URL, "coding-auto", "", []evaluationCase{{
		ID: "cost-aware", Text: "make a localized edit", TaskClass: "quick-edit", Objective: "balanced",
		MaxTokens: &maxTokens, SelectionFacts: facts,
	}}, time.Second, 1, false)

	require.NoError(t, err)
	require.Len(t, results, 1)
	assert.Equal(t, "deepseekv4-flash", results[0].SelectedModel)
}

func TestEvaluateCurrentTaskViewKeepsGoalLatestEvidenceAndCurrentStep(t *testing.T) {
	t.Parallel()

	messages := []routeMessage{
		{Role: "system", Content: "preserve billing invariants"},
		{Role: "user", Content: "repair duplicate settlement"},
		{Role: "assistant", Content: "TOOL_CALL name=list_files"},
		{Role: "user", Content: "TOOL_RESULT status=success files=service/billing.go"},
		{Role: "user", Content: "Continue."},
		{Role: "assistant", Content: "TOOL_CALL name=run_tests"},
		{Role: "user", Content: "TOOL_RESULT status=failed test=TestSettlement"},
		{Role: "user", Content: "Fix it."},
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, request *http.Request) {
		var payload routeRequest
		require.NoError(t, common.DecodeJson(request.Body, &payload))
		expected, err := common.Marshal(currentTaskEnvelope{Revision: viewModeCurrentTask, Messages: []routeMessage{
			messages[0],
			messages[1],
			messages[6],
			messages[7],
		}})
		require.NoError(t, err)
		assert.Equal(t, []routeMessage{{Role: "user", Content: string(expected)}}, payload.Messages)
		w.Header().Set("x-vsr-selected-model", "sonnet5")
		w.Header().Set("x-vsr-selected-decision", "coding-agent-auto")
		w.Header().Set("x-vsr-selected-algorithm", "router_dc")
		w.Header().Set("x-vsr-routing-latency-ms", "1")
		_, err = w.Write([]byte(`{"choices":[],"usage":{"completion_tokens":1}}`))
		require.NoError(t, err)
	}))
	t.Cleanup(server.Close)

	results, _, err := evaluate(t.Context(), server.Client(), server.URL, "coding-auto", "", []evaluationCase{{
		ID: "current-task", Messages: messages, TaskClass: "complex-agent", Objective: "balanced", viewMode: viewModeCurrentTask,
	}}, time.Second, 1, false)

	require.NoError(t, err)
	require.Len(t, results, 1)
	assert.Equal(t, viewModeCurrentTask, results[0].ViewMode)
	assert.Equal(t, len(messages), results[0].SourceMessageCount)
	assert.Equal(t, 1, results[0].MessageCount)
	assert.Equal(t, routeMessageBytes(messages), results[0].SourceBytes)
	assert.Positive(t, results[0].MessageBytes)
}

func TestEvaluateCanonicalCurrentTaskViewUsesProductionRoutingViews(t *testing.T) {
	t.Parallel()

	messages := []routeMessage{
		{Role: "system", Content: "make the smallest edit"},
		{Role: "user", Content: "rename tmp to responseBody"},
		{Role: "assistant", Content: "located the references"},
		{Role: "user", Content: "Continue."},
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, request *http.Request) {
		var payload routeRequest
		require.NoError(t, common.DecodeJson(request.Body, &payload))
		require.NotNil(t, payload.RoutingViews)
		assert.Equal(t, canonical.SchemaVersion, payload.RoutingViews.Schema)
		assert.NotEmpty(t, payload.RoutingViews.Revision)
		assert.Equal(t, "rename tmp to responseBody", payload.RoutingViews.Task.Initial.Parts[0].Text)
		assert.Equal(t, "Continue.", payload.RoutingViews.Current.Parts[0].Text)
		assert.Len(t, payload.Messages, 1)
		assert.Contains(t, payload.Messages[0].Content, "rename tmp to responseBody")
		w.Header().Set("x-vsr-selected-model", "deepseekv4-flash")
		w.Header().Set("x-vsr-selected-decision", "coding-agent-auto")
		w.Header().Set("x-vsr-selected-algorithm", "router_dc")
		w.Header().Set("x-vsr-routing-latency-ms", "1")
		w.Header().Set("x-vsr-selected-recipe", "coding-agent-auto")
		w.Header().Set("x-fixture-only", "true")
		w.Header().Set("content-type", "application/json")
		_, _ = w.Write([]byte(`{"usage":{"completion_tokens":1}}`))
	}))
	t.Cleanup(server.Close)

	results, _, err := evaluate(t.Context(), server.Client(), server.URL, "coding-auto", "", []evaluationCase{{
		ID: "canonical-current-task", Messages: messages, TaskClass: "quick-edit", Objective: "balanced", viewMode: viewModeCanonical,
	}}, time.Second, 1, true)

	require.NoError(t, err)
	require.Len(t, results, 1)
	assert.Equal(t, "accepted", results[0].Status)
	assert.Equal(t, viewModeCanonical, results[0].ViewMode)
}

func TestEvaluateCanonicalCurrentTaskViewUsesRoutingMessageOverride(t *testing.T) {
	t.Parallel()

	canonicalMessages := []routeMessage{{
		Role:    "user",
		Content: "completed example [DONE] active target",
	}}
	routingMessages := []routeMessage{
		{Role: "user", Content: "latest completed example"},
		{Role: "assistant", Content: "example result"},
		{Role: "user", Content: "active target"},
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, request *http.Request) {
		var payload routeRequest
		require.NoError(t, common.DecodeJson(request.Body, &payload))
		require.NotNil(t, payload.RoutingViews)
		assert.Equal(t, "latest completed example", payload.RoutingViews.Task.Initial.Parts[0].Text)
		assert.Equal(t, "active target", payload.RoutingViews.Current.Parts[0].Text)
		assert.NotContains(t, payload.Messages[0].Content, "completed example [DONE]")
		w.Header().Set("x-vsr-selected-model", "deepseekv4-flash")
		w.Header().Set("x-vsr-selected-decision", "coding-agent-auto")
		w.Header().Set("x-vsr-selected-algorithm", "router_dc")
		w.Header().Set("x-vsr-routing-latency-ms", "1")
		w.Header().Set("x-vsr-selected-recipe", "coding-agent-auto")
		w.Header().Set("x-fixture-only", "true")
		w.Header().Set("content-type", "application/json")
		_, _ = w.Write([]byte(`{"usage":{"completion_tokens":1}}`))
	}))
	t.Cleanup(server.Close)

	results, _, err := evaluate(t.Context(), server.Client(), server.URL, "coding-auto", "", []evaluationCase{{
		ID: "routing-override", Messages: canonicalMessages, RoutingMessages: routingMessages,
		TaskClass: "ablation", Objective: "quality", viewMode: viewModeCanonical,
	}}, time.Second, 1, true)

	require.NoError(t, err)
	require.Len(t, results, 1)
	assert.Equal(t, "accepted", results[0].Status)
	assert.Equal(t, routeMessageBytes(canonicalMessages), results[0].SourceBytes)
	assert.Equal(t, routeMessageBytes(routingMessages), results[0].RoutingSourceBytes)
	assert.Equal(t, len(routingMessages), results[0].RoutingSourceCount)
}

func TestEvaluateRejectsProviderOutputLimitViolation(t *testing.T) {
	t.Parallel()

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, request *http.Request) {
		w.Header().Set("x-vsr-selected-model", "opus48")
		w.Header().Set("x-vsr-selected-decision", "coding-agent-auto")
		w.Header().Set("x-vsr-selected-algorithm", "router_dc")
		w.Header().Set("x-vsr-routing-latency-ms", "12")
		_, err := w.Write([]byte(`{"choices":[],"usage":{"completion_tokens":455}}`))
		assert.NoError(t, err)
	}))
	t.Cleanup(server.Close)

	results, summary, err := evaluate(t.Context(), server.Client(), server.URL, "coding-auto", "", []evaluationCase{{
		ID: "provider-contract", Text: "reply briefly", TaskClass: "contract", Objective: "availability",
	}}, time.Second, 1, false)

	require.NoError(t, err)
	require.Len(t, results, 1)
	assert.Equal(t, "output_limit_violation", results[0].Status)
	assert.Equal(t, 455, results[0].CompletionTokens)
	assert.Zero(t, summary.Accepted)
	assert.Equal(t, 1, summary.StatusCounts["output_limit_violation"])
}

func TestEvaluateRejectsMissingUsage(t *testing.T) {
	t.Parallel()

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, request *http.Request) {
		w.Header().Set("x-vsr-selected-model", "opus48")
		w.Header().Set("x-vsr-selected-decision", "coding-agent-auto")
		w.Header().Set("x-vsr-selected-algorithm", "router_dc")
		w.Header().Set("x-vsr-routing-latency-ms", "12")
		_, err := w.Write([]byte(`{"choices":[]}`))
		assert.NoError(t, err)
	}))
	t.Cleanup(server.Close)

	results, _, err := evaluate(t.Context(), server.Client(), server.URL, "coding-auto", "", []evaluationCase{{
		ID: "missing-usage", Text: "reply briefly", TaskClass: "contract", Objective: "availability",
	}}, time.Second, 1, false)

	require.NoError(t, err)
	require.Len(t, results, 1)
	assert.Equal(t, "invalid_response", results[0].Status)
}

func TestEvaluateRejectsMissingRoutingLatency(t *testing.T) {
	t.Parallel()

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, request *http.Request) {
		w.Header().Set("x-vsr-selected-model", "opus48")
		w.Header().Set("x-vsr-selected-decision", "coding-agent-auto")
		w.Header().Set("x-vsr-selected-algorithm", "router_dc")
		_, err := w.Write([]byte(`{"choices":[],"usage":{"completion_tokens":1}}`))
		assert.NoError(t, err)
	}))
	t.Cleanup(server.Close)

	results, _, err := evaluate(t.Context(), server.Client(), server.URL, "coding-auto", "", []evaluationCase{{
		ID: "missing-routing-latency", Text: "reply briefly", TaskClass: "contract", Objective: "availability",
	}}, time.Second, 1, false)

	require.NoError(t, err)
	require.Len(t, results, 1)
	assert.Equal(t, "invalid_response", results[0].Status)
}

func TestEvaluateReportsDataPlaneFailure(t *testing.T) {
	t.Parallel()

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, request *http.Request) {
		w.WriteHeader(http.StatusServiceUnavailable)
	}))
	t.Cleanup(server.Close)

	results, summary, err := evaluate(
		t.Context(),
		server.Client(),
		server.URL,
		"coding-auto",
		"",
		[]evaluationCase{{ID: "case", Text: "task", TaskClass: "contract", Objective: "availability"}},
		time.Second,
		1,
		false,
	)

	require.NoError(t, err)
	require.Len(t, results, 1)
	assert.Equal(t, "upstream_error", results[0].Status)
	assert.Equal(t, 1, summary.StatusCounts["upstream_error"])
}

func TestEvaluateClassifiesOverloadResponses(t *testing.T) {
	t.Parallel()

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, request *http.Request) {
		w.WriteHeader(http.StatusTooManyRequests)
	}))
	t.Cleanup(server.Close)

	results, summary, err := evaluate(t.Context(), server.Client(), server.URL, "coding-auto", "", []evaluationCase{{
		ID: "overloaded", Text: "route", TaskClass: "contract", Objective: "availability",
	}}, time.Second, 1, false)

	require.NoError(t, err)
	require.Len(t, results, 1)
	assert.Equal(t, "upstream_error", results[0].Status)
	assert.Equal(t, http.StatusTooManyRequests, results[0].HTTPStatus)
	assert.Equal(t, "overload", results[0].ErrorClass)
	assert.Equal(t, 1, summary.ErrorClassCounts["overload"])
}

func TestLoadEmbeddingEnvironmentRequiresComparableIdentity(t *testing.T) {
	t.Parallel()

	path := filepath.Join(t.TempDir(), "environment.json")
	require.NoError(t, os.WriteFile(path, []byte(`{"backend":"metal","profile":"fp32-mean","runtime":"infinity-0.0.77","device":"Apple GPU","model_id":"mmbert","model_revision":"abc123","tokenizer_revision":"abc123","layers":22,"dtype":"float32","pooling":"mean","normalized":true,"dimension":768,"max_input_tokens":32768,"auto_truncate":false,"max_batch_requests":16,"max_batch_tokens":262176,"queue_capacity":32}`), 0o600))

	environment, err := loadEmbeddingEnvironment(path)

	require.NoError(t, err)
	require.NotNil(t, environment)
	assert.Equal(t, "metal", environment.Backend)
	assert.Equal(t, "abc123", environment.ModelRevision)
}

func TestLoadEmbeddingEnvironmentRejectsMissingModelRevision(t *testing.T) {
	t.Parallel()

	path := filepath.Join(t.TempDir(), "environment.json")
	require.NoError(t, os.WriteFile(path, []byte(`{"backend":"metal","profile":"fp32-mean","runtime":"infinity-0.0.77","device":"Apple GPU","model_id":"mmbert","tokenizer_revision":"abc123","layers":22,"dtype":"float32","pooling":"mean","normalized":true,"dimension":768,"max_input_tokens":32768,"auto_truncate":false,"max_batch_requests":16,"max_batch_tokens":262176,"queue_capacity":32}`), 0o600))

	_, err := loadEmbeddingEnvironment(path)

	assert.ErrorContains(t, err, "model_revision")
}

func TestLoadEmbeddingEnvironmentRejectsIncompleteExecutionContract(t *testing.T) {
	t.Parallel()

	path := filepath.Join(t.TempDir(), "environment.json")
	require.NoError(t, os.WriteFile(path, []byte(`{"backend":"metal","profile":"fp32-mean","runtime":"infinity-0.0.77","device":"Apple GPU","model_id":"mmbert","model_revision":"abc123","tokenizer_revision":"abc123","layers":22,"dtype":"float32","pooling":"mean","normalized":false,"dimension":768,"max_input_tokens":32768,"auto_truncate":false,"max_batch_requests":16,"max_batch_tokens":262176,"queue_capacity":32}`), 0o600))

	_, err := loadEmbeddingEnvironment(path)

	assert.ErrorContains(t, err, "normalized=true")
}

func TestSummarizeCountsInvalidResponsesWithoutDilutingAcceptedMatchRate(t *testing.T) {
	t.Parallel()

	summary := summarize([]evaluationResult{
		{TaskClass: "complex-agent", Status: "accepted", SelectedModel: "sonnet5", Scored: true, Matched: true, LatencyMS: 10, Tags: []string{"agent"}},
		{TaskClass: "complex-agent", Status: "invalid_response", SelectedModel: "flash", Scored: true, LatencyMS: 30, Tags: []string{"agent"}},
	})

	assert.Equal(t, 2, summary.Cases)
	assert.Equal(t, 1, summary.Accepted)
	assert.Equal(t, 2, summary.ScoredCases)
	assert.Equal(t, 1, summary.ScoredAccepted)
	assert.Equal(t, 0.5, summary.AcceptanceRate)
	require.NotNil(t, summary.MatchRate)
	assert.Equal(t, 1.0, *summary.MatchRate)
	assert.Equal(t, 1, summary.StatusCounts["invalid_response"])
	assert.Equal(t, int64(10), summary.P50LatencyMS)
	assert.Equal(t, int64(30), summary.P95LatencyMS)
	assert.Equal(t, 2, summary.TagSummaries["agent"].Cases)
	assert.Equal(t, 0.5, summary.TagSummaries["agent"].AcceptanceRate)
	require.NotNil(t, summary.TagSummaries["agent"].MatchRate)
	assert.Equal(t, 1.0, *summary.TagSummaries["agent"].MatchRate)
}

func TestSummarizeDoesNotTreatUnscoredCasesAsRoutingQuality(t *testing.T) {
	t.Parallel()

	summary := summarize([]evaluationResult{
		{TaskClass: "quick-edit", Status: "accepted", SelectedModel: "flash", LatencyMS: 10},
		{TaskClass: "complex-agent", Status: "accepted", SelectedModel: "opus48", Scored: true, Matched: true, LatencyMS: 20},
	})

	assert.Equal(t, 2, summary.Accepted)
	assert.Equal(t, 1, summary.ScoredCases)
	assert.Equal(t, 1, summary.ScoredAccepted)
	assert.Equal(t, 1, summary.Matched)
	require.NotNil(t, summary.MatchRate)
	assert.Equal(t, 1.0, *summary.MatchRate)
	assert.Zero(t, summary.ClassSummaries["quick-edit"].ScoredAccepted)
	assert.Nil(t, summary.ClassSummaries["quick-edit"].MatchRate)
	assert.Equal(t, 1, summary.ClassSummaries["quick-edit"].ModelCounts["flash"])
}

func TestEvaluateBoundsConcurrencyAndPreservesInputOrder(t *testing.T) {
	var inflight atomic.Int32
	var maximum atomic.Int32
	started := make(chan struct{}, 4)
	release := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, request *http.Request) {
		current := inflight.Add(1)
		for {
			observed := maximum.Load()
			if current <= observed || maximum.CompareAndSwap(observed, current) {
				break
			}
		}
		started <- struct{}{}
		<-release
		inflight.Add(-1)
		w.Header().Set("x-vsr-selected-model", "flash")
		w.Header().Set("x-vsr-selected-decision", "coding-agent-auto")
		w.Header().Set("x-vsr-selected-algorithm", "router_dc")
		w.Header().Set("x-vsr-routing-latency-ms", "5")
		_, err := w.Write([]byte(`{"choices":[],"usage":{"completion_tokens":1}}`))
		assert.NoError(t, err)
	}))
	t.Cleanup(server.Close)
	cases := []evaluationCase{
		{ID: "first", Text: "first", TaskClass: "agent", Objective: "balanced"},
		{ID: "second", Text: "second", TaskClass: "agent", Objective: "balanced"},
		{ID: "third", Text: "third", TaskClass: "agent", Objective: "balanced"},
		{ID: "fourth", Text: "fourth", TaskClass: "agent", Objective: "balanced"},
	}
	type outcome struct {
		results []evaluationResult
		summary evaluationSummary
		err     error
	}
	done := make(chan outcome, 1)
	go func() {
		results, summary, err := evaluate(t.Context(), server.Client(), server.URL, "coding-auto", "", cases, time.Second, 2, false)
		done <- outcome{results: results, summary: summary, err: err}
	}()
	<-started
	<-started
	assert.Equal(t, int32(2), maximum.Load())
	select {
	case <-started:
		t.Fatal("evaluation exceeded the configured concurrency")
	default:
	}
	close(release)
	result := <-done

	require.NoError(t, result.err)
	require.Len(t, result.results, len(cases))
	assert.Equal(t, []string{"first", "second", "third", "fourth"}, []string{
		result.results[0].ID, result.results[1].ID, result.results[2].ID, result.results[3].ID,
	})
	assert.Equal(t, 2, result.summary.Concurrency)
}

func TestEvaluateRequiresFixtureAttestation(t *testing.T) {
	tests := []struct {
		name          string
		fixtureHeader string
		wantStatus    string
		wantFixture   bool
	}{
		{name: "attested fixture", fixtureHeader: "true", wantStatus: "accepted", wantFixture: true},
		{name: "unattested response", wantStatus: "invalid_response", wantFixture: false},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, request *http.Request) {
				if test.fixtureHeader != "" {
					w.Header().Set("X-Fixture-Only", test.fixtureHeader)
				}
				w.Header().Set("x-vsr-selected-model", "flash")
				w.Header().Set("x-vsr-selected-decision", "coding-agent-auto")
				w.Header().Set("x-vsr-selected-algorithm", "router_dc")
				w.Header().Set("x-vsr-routing-latency-ms", "5")
				_, err := w.Write([]byte(`{"choices":[],"usage":{"completion_tokens":1}}`))
				assert.NoError(t, err)
			}))
			t.Cleanup(server.Close)

			results, _, err := evaluate(t.Context(), server.Client(), server.URL, "coding-auto", "", []evaluationCase{{
				ID: "fixture", Text: "route", TaskClass: "agent", Objective: "balanced",
			}}, time.Second, 1, true)

			require.NoError(t, err)
			require.Len(t, results, 1)
			assert.Equal(t, test.wantStatus, results[0].Status)
			assert.Equal(t, test.wantFixture, results[0].FixtureOnly)
		})
	}
}

func TestEvaluateStopsWhenContextIsCanceled(t *testing.T) {
	t.Parallel()

	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	results, summary, err := evaluate(ctx, http.DefaultClient, "http://127.0.0.1", "coding-auto", "", []evaluationCase{{
		ID: "canceled", Text: "route", TaskClass: "agent", Objective: "balanced",
	}}, time.Second, 2, false)

	assert.ErrorIs(t, err, context.Canceled)
	assert.Nil(t, results)
	assert.Zero(t, summary.Cases)
}

func TestSummarizeReportsP99Latencies(t *testing.T) {
	t.Parallel()

	results := make([]evaluationResult, 100)
	for index := range results {
		latency := int64(index + 1)
		results[index] = evaluationResult{
			TaskClass:        "agent",
			Status:           "accepted",
			SelectedModel:    "flash",
			LatencyMS:        latency,
			RoutingLatencyMS: &latency,
		}
	}

	summary := summarize(results)

	assert.Equal(t, int64(99), summary.P99LatencyMS)
	require.NotNil(t, summary.P99RoutingLatencyMS)
	assert.Equal(t, int64(99), *summary.P99RoutingLatencyMS)
}
