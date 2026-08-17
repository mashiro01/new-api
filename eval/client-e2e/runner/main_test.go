package main

import (
	"context"
	"io"
	"net/http"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type staticResponseTransport struct {
	status int
	body   string
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (fn roundTripFunc) RoundTrip(request *http.Request) (*http.Response, error) {
	return fn(request)
}

func (transport staticResponseTransport) RoundTrip(*http.Request) (*http.Response, error) {
	return &http.Response{
		StatusCode: transport.status,
		Header:     make(http.Header),
		Body:       io.NopCloser(strings.NewReader(transport.body)),
	}, nil
}

func TestRunScenarioAcceptsProtocolSpecificErrorEnvelopes(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name     string
		protocol string
		body     string
	}{
		{
			name:     "anthropic messages",
			protocol: "anthropic-messages",
			body:     `{"type":"error","error":{"type":"invalid_request","message":"invalid request"}}`,
		},
		{
			name:     "openai chat",
			protocol: "openai-chat",
			body:     `{"error":{"message":"invalid request","type":"invalid_request","param":"","code":"invalid_request"}}`,
		},
		{
			name:     "openai responses",
			protocol: "openai-responses",
			body:     `{"error":{"message":"invalid request","type":"invalid_request","param":"","code":"invalid_request"}}`,
		},
	}
	for _, item := range tests {
		item := item
		t.Run(item.name, func(t *testing.T) {
			t.Parallel()
			client := &http.Client{Transport: staticResponseTransport{status: http.StatusBadRequest, body: item.body}}
			got := runScenario(client, "https://gateway.example", "token", "experiment", "newapi-auto", scenario{
				ID:          "expected-error",
				Protocol:    item.protocol,
				Path:        "/v1/test",
				ExpectError: true,
				Body:        map[string]any{},
			})

			assert.Equal(t, "pass", got.Status)
			assert.Equal(t, "expected_client_error", got.ErrorClass)
			assert.Empty(t, got.Failures)
			assert.Empty(t, got.PublicModels)
		})
	}
}

func TestRunScenarioRejectsMalformedOrLeakingErrorEnvelopes(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name        string
		body        string
		wantFailure string
	}{
		{
			name:        "wrong envelope",
			body:        `{"message":"invalid request"}`,
			wantFailure: "malformed_error_envelope",
		},
		{
			name:        "physical model in message",
			body:        `{"error":{"message":"claude-sonnet-5-20260801 failed","type":"upstream_error","param":"","code":"upstream_error"}}`,
			wantFailure: "physical_model_leak",
		},
	}
	for _, item := range tests {
		item := item
		t.Run(item.name, func(t *testing.T) {
			t.Parallel()
			client := &http.Client{Transport: staticResponseTransport{status: http.StatusBadRequest, body: item.body}}
			got := runScenario(client, "https://gateway.example", "token", "experiment", "newapi-auto", scenario{
				ID:          "bad-error",
				Protocol:    "openai-chat",
				Path:        "/v1/test",
				ExpectError: true,
				Body:        map[string]any{},
			})

			assert.Equal(t, "fail", got.Status)
			assert.Contains(t, got.Failures, item.wantFailure)
			assert.NotContains(t, got.ErrorClass, "claude")
		})
	}
}

func TestRunScenarioInjectsAndVerifiesConfiguredPublicModel(t *testing.T) {
	t.Parallel()
	var sent map[string]any
	client := &http.Client{Transport: roundTripFunc(func(request *http.Request) (*http.Response, error) {
		require.NoError(t, common.DecodeJson(request.Body, &sent))
		return &http.Response{
			StatusCode: http.StatusOK,
			Header:     make(http.Header),
			Body: io.NopCloser(strings.NewReader(
				`{"model":"newapi-auto","choices":[{"message":{"content":"OK"}}],"usage":{"prompt_tokens":1,"completion_tokens":1}}`,
			)),
		}, nil
	})}

	got := runScenario(client, "https://gateway.example", "token", "experiment", "newapi-auto", scenario{
		ID: "custom-model", Protocol: "openai-chat", Path: "/v1/chat/completions",
		Body: map[string]any{"messages": []any{map[string]any{"role": "user", "content": "OK"}}},
	})

	assert.Equal(t, "newapi-auto", sent["model"])
	assert.Equal(t, "newapi-auto", got.RequestedModel)
	assert.Equal(t, []string{"newapi-auto"}, got.PublicModels)
	assert.Equal(t, "pass", got.Status)
}

func TestRunScenarioPreservesEquivalentContinuationAcrossInboundProtocols(t *testing.T) {
	tests := []struct {
		name     string
		protocol string
		path     string
		body     map[string]any
		response string
	}{
		{
			name:     "anthropic messages tool result",
			protocol: "anthropic-messages",
			path:     "/v1/messages",
			body: map[string]any{
				"max_tokens": float64(64),
				"messages": []any{
					map[string]any{"role": "user", "content": "Use lookup_item for alpha."},
					map[string]any{"role": "assistant", "content": []any{map[string]any{"type": "tool_use", "id": "toolu_1", "name": "lookup_item", "input": map[string]any{"item": "alpha"}}}},
					map[string]any{"role": "user", "content": []any{map[string]any{"type": "tool_result", "tool_use_id": "toolu_1", "content": "synthetic-result-alpha"}}},
				},
			},
			response: `{"id":"msg_1","type":"message","model":"newapi-auto","content":[{"type":"text","text":"OK"}],"usage":{"input_tokens":1,"output_tokens":1}}`,
		},
		{
			name:     "openai chat tool result",
			protocol: "openai-chat",
			path:     "/v1/chat/completions",
			body: map[string]any{
				"max_tokens": float64(64),
				"messages": []any{
					map[string]any{"role": "user", "content": "Use lookup_item for alpha."},
					map[string]any{"role": "assistant", "content": nil, "tool_calls": []any{map[string]any{"id": "call_1", "type": "function", "function": map[string]any{"name": "lookup_item", "arguments": `{"item":"alpha"}`}}}},
					map[string]any{"role": "tool", "tool_call_id": "call_1", "content": "synthetic-result-alpha"},
				},
			},
			response: `{"id":"chat_1","object":"chat.completion","model":"newapi-auto","choices":[{"index":0,"message":{"role":"assistant","content":"OK"}}],"usage":{"prompt_tokens":1,"completion_tokens":1,"total_tokens":2}}`,
		},
		{
			name:     "openai responses function output",
			protocol: "openai-responses",
			path:     "/v1/responses",
			body: map[string]any{
				"max_output_tokens": float64(64),
				"input": []any{
					map[string]any{"role": "user", "content": []any{map[string]any{"type": "input_text", "text": "Use lookup_item for alpha."}}},
					map[string]any{"type": "function_call", "call_id": "call_1", "name": "lookup_item", "arguments": `{"item":"alpha"}`},
					map[string]any{"type": "function_call_output", "call_id": "call_1", "output": "synthetic-result-alpha"},
				},
			},
			response: `{"id":"resp_1","object":"response","model":"newapi-auto","output":[],"usage":{"input_tokens":1,"output_tokens":1}}`,
		},
	}

	for _, item := range tests {
		item := item
		t.Run(item.name, func(t *testing.T) {
			var sent map[string]any
			var sentPath string
			client := &http.Client{Transport: roundTripFunc(func(request *http.Request) (*http.Response, error) {
				sentPath = request.URL.Path
				require.NoError(t, common.DecodeJson(request.Body, &sent))
				assert.Equal(t, "experiment", request.Header.Get(common.EvaluationExperimentIdKey))
				if item.protocol == "anthropic-messages" {
					assert.Equal(t, "2023-06-01", request.Header.Get("anthropic-version"))
					assert.Equal(t, "token", request.Header.Get("x-api-key"))
				} else {
					assert.Empty(t, request.Header.Get("anthropic-version"))
					assert.Empty(t, request.Header.Get("x-api-key"))
				}
				return &http.Response{StatusCode: http.StatusOK, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(item.response))}, nil
			})}

			got := runScenario(client, "https://gateway.example", "token", "experiment", "newapi-auto", scenario{
				ID: item.name, Protocol: item.protocol, Path: item.path, Body: item.body,
			})

			require.Equal(t, "pass", got.Status)
			assert.Equal(t, item.path, sentPath)
			assert.Equal(t, "newapi-auto", sent["model"])
			for _, key := range []string{"messages", "input"} {
				if expected, ok := item.body[key]; ok {
					assert.Equal(t, expected, sent[key], "continuation field %s changed on the wire", key)
				}
			}
		})
	}
}

func TestResponseDocumentsParsesResponsesSSE(t *testing.T) {
	t.Parallel()
	raw := strings.Join([]string{
		"event: response.created",
		`data: {"type":"response.created","response":{"model":"coding-auto"}}`,
		"",
		"event: response.output_item.done",
		`data: {"type":"response.output_item.done","item":{"type":"function_call","id":"call_1"}}`,
		"",
	}, "\n")

	documents, events, malformed := responseDocuments([]byte(raw), true)

	assert.False(t, malformed)
	assert.Equal(t, []string{"response.created", "response.output_item.done"}, events)
	require.Len(t, documents, 2)
}

func TestResponseDocumentsRetainsOpenAIChatTerminal(t *testing.T) {
	t.Parallel()
	raw := strings.Join([]string{
		`data: {"model":"newapi-auto","choices":[{"delta":{"content":"OK"}}]}`,
		"",
		"data: [DONE]",
		"",
	}, "\n")

	documents, events, malformed := responseDocuments([]byte(raw), true)

	assert.False(t, malformed)
	assert.Equal(t, []string{"[DONE]"}, events)
	require.Len(t, documents, 1)
	assert.True(t, hasStreamTerminal("openai-chat", events))
}

func TestRunScenarioRejectsStreamWithoutTerminalEvent(t *testing.T) {
	t.Parallel()
	client := &http.Client{Transport: staticResponseTransport{
		status: http.StatusOK,
		body:   `data: {"model":"newapi-auto","choices":[{"delta":{"content":"partial"}}]}` + "\n\n",
	}}

	got := runScenario(client, "https://gateway.example", "token", "experiment", "newapi-auto", scenario{
		ID: "truncated-stream", Protocol: "openai-chat", Path: "/v1/chat/completions", Stream: true,
		Body: map[string]any{"stream": true, "messages": []any{map[string]any{"role": "user", "content": "OK"}}},
	})

	assert.Equal(t, "fail", got.Status)
	assert.Contains(t, got.Failures, "missing_stream_terminal")
}

func TestCollectEvidenceDeduplicatesTools(t *testing.T) {
	t.Parallel()
	models := map[string]struct{}{}
	tools := map[string]struct{}{}
	usage := map[string]int{}
	document := map[string]any{
		"model": "coding-auto",
		"output": []any{
			map[string]any{"type": "function_call", "id": "call_1"},
			map[string]any{"type": "function_call", "id": "call_1"},
		},
		"usage": map[string]any{"input_tokens": float64(10), "output_tokens": float64(4), "cache_read_input_tokens": float64(6)},
	}

	collectEvidence(document, models, tools, usage)

	assert.Equal(t, []string{"coding-auto"}, sortedKeys(models))
	assert.Equal(t, []string{"call_1"}, sortedKeys(tools))
	assert.Equal(t, map[string]int{"input_tokens": 10, "output_tokens": 4, "cache_read_input_tokens": 6}, usage)
}

func TestCollectEvidenceKeepsLargestUsageValue(t *testing.T) {
	t.Parallel()
	usage := map[string]int{}
	document := map[string]any{
		"usage":  map[string]any{"input_tokens": float64(10)},
		"nested": map[string]any{"usage": map[string]any{"input_tokens": float64(4)}},
	}

	collectEvidence(document, map[string]struct{}{}, map[string]struct{}{}, usage)

	assert.Equal(t, 10, usage["input_tokens"])
}

func TestValidateBaseURL(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name    string
		value   string
		want    string
		wantErr bool
	}{
		{name: "https", value: "https://gateway.example/", want: "https://gateway.example"},
		{name: "loopback", value: "http://127.0.0.1:3000", want: "http://127.0.0.1:3000"},
		{name: "remote http", value: "http://gateway.example", wantErr: true},
		{name: "credentials", value: "https://token@gateway.example", wantErr: true},
		{name: "query", value: "https://gateway.example?token=secret", wantErr: true},
		{name: "api path", value: "https://gateway.example/v1", wantErr: true},
	}
	for _, item := range tests {
		item := item
		t.Run(item.name, func(t *testing.T) {
			t.Parallel()
			got, err := validateBaseURL(item.value)
			if item.wantErr {
				assert.Error(t, err)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, item.want, got)
		})
	}
}

func TestLoadScenariosRejectsHardCodedPublicModel(t *testing.T) {
	t.Parallel()
	path := t.TempDir() + "/scenarios.json"
	require.NoError(t, os.WriteFile(path, []byte(`[
			{"id":"bad","scenario_class":"core","protocol":"openai-chat","path":"/v1/chat/completions","body":{"model":"physical"}}
	]`), 0o600))

	_, err := loadScenarios(path)

	assert.ErrorContains(t, err, "must not hard-code a public model")
}

func TestLoadScenariosRequiresValidClass(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name       string
		classField string
		wantError  string
	}{
		{name: "missing", wantError: "missing required fields"},
		{name: "invalid", classField: `,"scenario_class":"unknown"`, wantError: "invalid scenario_class"},
	}
	for _, item := range tests {
		item := item
		t.Run(item.name, func(t *testing.T) {
			t.Parallel()
			path := t.TempDir() + "/scenarios.json"
			fixture := `[{"id":"chat"` + item.classField + `,"protocol":"openai-chat","path":"/v1/chat/completions","body":{}}]`
			require.NoError(t, os.WriteFile(path, []byte(fixture), 0o600))

			_, err := loadScenarios(path)

			assert.ErrorContains(t, err, item.wantError)
		})
	}
}

func TestFilterScenariosSelectsOneClass(t *testing.T) {
	t.Parallel()
	scenarios := []scenario{{ID: "core", Class: "core"}, {ID: "cache", Class: "cache"}}

	filtered, err := filterScenarios(scenarios, "core")

	require.NoError(t, err)
	require.Len(t, filtered, 1)
	assert.Equal(t, "core", filtered[0].ID)
	_, err = filterScenarios(scenarios, "unknown")
	assert.ErrorContains(t, err, "invalid scenario class")
	_, err = filterScenarios(scenarios, "context")
	assert.ErrorContains(t, err, "has no scenarios")
}

func TestLoadErrorScenariosCoversEveryInboundProtocol(t *testing.T) {
	t.Parallel()

	scenarios, err := loadScenarios("../scenarios-errors.json")

	require.NoError(t, err)
	require.Len(t, scenarios, 3)
	protocols := make([]string, 0, len(scenarios))
	for _, item := range scenarios {
		assert.True(t, item.ExpectError)
		assert.False(t, item.Stream)
		protocols = append(protocols, item.Protocol)
	}
	assert.ElementsMatch(t, []string{"anthropic-messages", "openai-chat", "openai-responses"}, protocols)
}

func TestLoadScenariosCoversContinuationForEveryInboundProtocol(t *testing.T) {
	t.Parallel()
	scenarios, err := loadScenarios("../scenarios.json")
	require.NoError(t, err)

	want := map[string]string{
		"messages-tool-continuation":  "anthropic-messages",
		"chat-tool-continuation":      "openai-chat",
		"responses-tool-continuation": "openai-responses",
	}
	found := make(map[string]bool, len(want))
	for _, item := range scenarios {
		protocol, ok := want[item.ID]
		if !ok {
			continue
		}
		found[item.ID] = true
		assert.Equal(t, protocol, item.Protocol)
		if protocol == "openai-responses" {
			assert.NotEmpty(t, item.Body["input"], item.ID)
		} else {
			assert.NotEmpty(t, item.Body["messages"], item.ID)
		}
	}
	for id := range want {
		assert.True(t, found[id], "missing continuation scenario %s", id)
	}
}

func TestReadLimitedReportsTruncation(t *testing.T) {
	t.Parallel()
	data, truncated, err := readLimited(strings.NewReader(strings.Repeat("x", maxResponseSize+1)))

	require.NoError(t, err)
	assert.True(t, truncated)
	assert.Len(t, data, maxResponseSize)
}

func TestRunMatrixBoundsConcurrencyAndKeepsWorkerIdentity(t *testing.T) {
	t.Parallel()
	var active atomic.Int64
	var maximum atomic.Int64
	seenTokens := make(map[string]bool)
	var seenMu sync.Mutex
	started := make(chan struct{}, 2)
	release := make(chan struct{})
	var releaseOnce sync.Once
	client := &http.Client{Transport: roundTripFunc(func(request *http.Request) (*http.Response, error) {
		current := active.Add(1)
		defer active.Add(-1)
		for {
			previous := maximum.Load()
			if current <= previous || maximum.CompareAndSwap(previous, current) {
				break
			}
		}
		seenMu.Lock()
		seenTokens[request.Header.Get("Authorization")] = true
		seenMu.Unlock()
		select {
		case started <- struct{}{}:
		default:
		}
		if current == 2 {
			releaseOnce.Do(func() { close(release) })
		}
		select {
		case <-release:
		case <-request.Context().Done():
			return nil, request.Context().Err()
		}
		return &http.Response{
			StatusCode: http.StatusOK,
			Header:     make(http.Header),
			Body:       io.NopCloser(strings.NewReader(`{"model":"newapi-auto","choices":[{"message":{"content":"OK"}}]}`)),
		}, nil
	})}
	scenarios := []scenario{{
		ID: "chat", Protocol: "openai-chat", Path: "/v1/chat/completions",
		Body: map[string]any{"messages": []any{map[string]any{"role": "user", "content": "OK"}}},
	}}

	entries, err := runMatrix(context.Background(), client, "https://gateway.example", []string{"tenant-a", "tenant-b"}, "experiment", "newapi-auto", scenarios, 2, 6)

	require.NoError(t, err)
	require.Len(t, entries, 6)
	assert.Equal(t, int64(2), maximum.Load())
	assert.Equal(t, map[string]bool{"Bearer tenant-a": true, "Bearer tenant-b": true}, seenTokens)
	virtualUsers := make(map[string]bool)
	tokenSlots := make(map[int]bool)
	for index, entry := range entries {
		assert.Equal(t, index+1, entry.Sequence)
		assert.Equal(t, "opencode", entry.Client)
		assert.Equal(t, "pass", entry.Status)
		virtualUsers[entry.VirtualUser] = true
		tokenSlots[entry.TokenSlot] = true
	}
	assert.Equal(t, map[string]bool{"vu-0001": true, "vu-0002": true}, virtualUsers)
	assert.Equal(t, map[int]bool{1: true, 2: true}, tokenSlots)
}

func TestRunMatrixDoesNotMutateSharedScenarioBody(t *testing.T) {
	t.Parallel()
	client := &http.Client{Transport: staticResponseTransport{
		status: http.StatusOK,
		body:   `{"model":"newapi-auto","choices":[{"message":{"content":"OK"}}]}`,
	}}
	body := map[string]any{"messages": []any{map[string]any{"role": "user", "content": "original"}}}
	scenarios := []scenario{{
		ID: "synthetic", Protocol: "openai-chat", Path: "/v1/chat/completions", SyntheticInputBytes: 64, Body: body,
	}}

	entries, err := runMatrix(context.Background(), client, "https://gateway.example", []string{"token"}, "experiment", "newapi-auto", scenarios, 4, 8)

	require.NoError(t, err)
	require.Len(t, entries, 8)
	messages := body["messages"].([]any)
	message := messages[0].(map[string]any)
	assert.Equal(t, "original", message["content"])
	assert.NotContains(t, body, "model")
}

func TestRunMatrixPropagatesCancellation(t *testing.T) {
	t.Parallel()
	client := &http.Client{Transport: roundTripFunc(func(request *http.Request) (*http.Response, error) {
		<-request.Context().Done()
		return nil, request.Context().Err()
	})}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	_, err := runMatrix(ctx, client, "https://gateway.example", []string{"token"}, "experiment", "newapi-auto", []scenario{{
		ID: "chat", Protocol: "openai-chat", Path: "/v1/chat/completions", Body: map[string]any{},
	}}, 2, 2)

	assert.ErrorIs(t, err, context.Canceled)
}

func TestLoadTokensRejectsAmbiguousEmptySlots(t *testing.T) {
	t.Parallel()
	tokens, err := loadTokens("ignored", "tenant-a, tenant-b")
	require.NoError(t, err)
	assert.Equal(t, []string{"tenant-a", "tenant-b"}, tokens)

	_, err = loadTokens("", "tenant-a,,tenant-b")
	assert.Error(t, err)
}
