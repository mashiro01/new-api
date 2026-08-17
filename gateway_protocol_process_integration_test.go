//go:build integration

package main

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/service"
	"github.com/alicebob/miniredis/v2"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestGatewayProtocolMatrixWithExplicitAutoProcess(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("process fixture uses Unix process semantics")
	}

	testDir := t.TempDir()
	binary := filepath.Join(testDir, "new-api-gateway")
	build := exec.CommandContext(t.Context(), "go", "build", "-tags=integration", "-o", binary, ".")
	build.Env = append(os.Environ(), "GOWORK=off")
	output, err := build.CombinedOutput()
	require.NoError(t, err, string(output))

	redisServer, err := miniredis.Run()
	require.NoError(t, err)
	t.Cleanup(redisServer.Close)

	upstream := newGatewayMatrixUpstream()
	upstreamServer := &http.Server{Handler: upstream}
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	go func() { _ = upstreamServer.Serve(listener) }()
	t.Cleanup(func() {
		_ = upstreamServer.Shutdown(context.Background())
	})
	baseURL := "http://" + listener.Addr().String()

	dbPath := filepath.Join(testDir, "gateway.db")
	port := reserveGatewayTestPort(t)
	gatewayURL := "http://127.0.0.1:" + port
	startGateway := func() *exec.Cmd {
		cmd := exec.Command(binary)
		cmd.Env = append(os.Environ(),
			"PORT="+port,
			"SQLITE_PATH="+dbPath,
			"SQL_DSN=",
			"LOG_SQL_DSN=",
			"REDIS_CONN_STRING=",
			"VIRTUAL_CACHE_REDIS_CONN_STRING=redis://"+redisServer.Addr()+"/0",
			"SESSION_SECRET=gateway-protocol-process-secret",
			"CRYPTO_SECRET=gateway-protocol-process-crypto-secret",
			"BILLING_LEDGER_ENABLED=true",
			"AUTO_SUPPLIER_ATTEMPT_LEDGER_ENABLED=true",
			"BATCH_UPDATE_ENABLED=false",
			"MEMORY_CACHE_ENABLED=false",
			"NODE_TYPE=master",
			"GIN_MODE=release",
			"SHUTDOWN_TIMEOUT_SECONDS=1",
		)
		cmd.Stdout = io.Discard
		cmd.Stderr = io.Discard
		require.NoError(t, cmd.Start())
		require.NoError(t, waitForGateway(t.Context(), gatewayURL+"/api/status"))
		return cmd
	}
	stopGateway := func(cmd *exec.Cmd) {
		require.NoError(t, cmd.Process.Signal(os.Interrupt))
		_ = cmd.Wait()
	}

	first := startGateway()
	stopGateway(first)
	seedGatewayMatrixDatabase(t, dbPath, baseURL)

	gateway := startGateway()
	defer stopGateway(gateway)

	client := &http.Client{}
	t.Run("fixed protocols", func(t *testing.T) {
		t.Run("claude text", func(t *testing.T) {
			body, status := gatewayJSON(t, client, gatewayURL+"/v1/messages", `{"model":"claude-fixed","max_tokens":16,"messages":[{"role":"user","content":"hello"}]}`, "")
			assert.Equal(t, http.StatusOK, status)
			assert.Contains(t, body, "claude text")
		})
		t.Run("chat text", func(t *testing.T) {
			body, status := gatewayJSON(t, client, gatewayURL+"/v1/chat/completions", `{"model":"gpt-fixed-chat","messages":[{"role":"user","content":"hello"}]}`, "")
			assert.Equal(t, http.StatusOK, status)
			assert.Contains(t, body, "chat text")
		})
		t.Run("responses text", func(t *testing.T) {
			body, status := gatewayJSON(t, client, gatewayURL+"/v1/responses", `{"model":"gpt-fixed-responses","input":"hello"}`, "")
			assert.Equal(t, http.StatusOK, status)
			assert.Contains(t, body, "responses text")
		})
		t.Run("claude stream", func(t *testing.T) {
			body, status := gatewayJSON(t, client, gatewayURL+"/v1/messages", `{"model":"claude-fixed","max_tokens":16,"stream":true,"messages":[{"role":"user","content":"hello"}]}`, "text/event-stream")
			assert.Equal(t, http.StatusOK, status)
			assert.Contains(t, body, "claude stream")
			assert.Contains(t, body, "message_stop")
		})
		t.Run("chat stream", func(t *testing.T) {
			body, status := gatewayJSON(t, client, gatewayURL+"/v1/chat/completions", `{"model":"gpt-fixed-chat","stream":true,"messages":[{"role":"user","content":"hello"}]}`, "text/event-stream")
			assert.Equal(t, http.StatusOK, status)
			assert.Contains(t, body, "chat stream")
			assert.Contains(t, body, "[DONE]")
		})
		t.Run("responses stream", func(t *testing.T) {
			body, status := gatewayJSON(t, client, gatewayURL+"/v1/responses", `{"model":"gpt-fixed-responses","stream":true,"input":"hello"}`, "text/event-stream")
			assert.Equal(t, http.StatusOK, status)
			assert.Contains(t, body, "responses stream")
			assert.Contains(t, body, "response.completed")
		})
	})

	t.Run("tool continuation", func(t *testing.T) {
		t.Run("claude", func(t *testing.T) {
			firstBody, firstStatus := gatewayJSON(t, client, gatewayURL+"/v1/messages", `{"model":"claude-fixed","max_tokens":16,"tools":[{"name":"lookup","description":"lookup","input_schema":{"type":"object","properties":{}}}],"messages":[{"role":"user","content":"call lookup"}]}`, "")
			assert.Equal(t, http.StatusOK, firstStatus)
			assert.Contains(t, firstBody, "tool_use")
			secondBody, secondStatus := gatewayJSON(t, client, gatewayURL+"/v1/messages", `{"model":"claude-fixed","max_tokens":16,"messages":[{"role":"user","content":"call lookup"},{"role":"assistant","content":[{"type":"tool_use","id":"tool-call-1","name":"lookup","input":{}}]},{"role":"user","content":[{"type":"tool_result","tool_use_id":"tool-call-1","content":"done"}]}]}`, "")
			assert.Equal(t, http.StatusOK, secondStatus)
			assert.Contains(t, secondBody, "claude tool result")
		})
		t.Run("chat", func(t *testing.T) {
			firstBody, firstStatus := gatewayJSON(t, client, gatewayURL+"/v1/chat/completions", `{"model":"gpt-fixed-chat","tools":[{"type":"function","function":{"name":"lookup","parameters":{"type":"object","properties":{}}}}],"messages":[{"role":"user","content":"call lookup"}]}`, "")
			assert.Equal(t, http.StatusOK, firstStatus)
			assert.Contains(t, firstBody, "tool_calls")
			secondBody, secondStatus := gatewayJSON(t, client, gatewayURL+"/v1/chat/completions", `{"model":"gpt-fixed-chat","messages":[{"role":"user","content":"call lookup"},{"role":"assistant","tool_calls":[{"id":"tool-call-1","type":"function","function":{"name":"lookup","arguments":"{}"}}]},{"role":"tool","tool_call_id":"tool-call-1","content":"done"}]}`, "")
			assert.Equal(t, http.StatusOK, secondStatus)
			assert.Contains(t, secondBody, "chat tool result")
		})
		t.Run("responses", func(t *testing.T) {
			firstBody, firstStatus := gatewayJSON(t, client, gatewayURL+"/v1/responses", `{"model":"gpt-fixed-responses","tools":[{"type":"function","name":"lookup","parameters":{"type":"object","properties":{}}}],"input":"call lookup"}`, "")
			assert.Equal(t, http.StatusOK, firstStatus)
			assert.Contains(t, firstBody, "function_call")
			secondBody, secondStatus := gatewayJSON(t, client, gatewayURL+"/v1/responses", `{"model":"gpt-fixed-responses","input":[{"type":"function_call_output","call_id":"tool-call-1","output":"done"}]}`, "")
			assert.Equal(t, http.StatusOK, secondStatus)
			assert.Contains(t, secondBody, "responses tool result")
		})
	})

	t.Run("fallback boundaries", func(t *testing.T) {
		t.Run("transport failure before output uses secondary", func(t *testing.T) {
			upstream.SetFallbackMode("before")
			baseline := len(gatewayFallbackCandidateRequests(upstream.Requests()))
			body, status := gatewayJSON(t, client, gatewayURL+"/v1/chat/completions", `{"model":"auto-fallback-public","messages":[{"role":"user","content":"retry me"}]}`, "")
			assert.Equal(t, http.StatusOK, status)
			assert.Contains(t, body, "fallback success")
			assert.Contains(t, body, `"model":"auto-fallback-public"`)
			assert.NotContains(t, body, `"model":"fallback-model"`)
			requests := upstream.Requests()
			selectionRequests := gatewayFallbackSelectionRequests(requests)
			require.Len(t, selectionRequests, 1)
			assert.Equal(t, "Bearer fallback-router-key", selectionRequests[0].Auth)
			assert.Contains(t, selectionRequests[0].Body, `"model":"fallback-router"`)
			candidateRequests := gatewayFallbackCandidateRequests(requests)
			require.Len(t, candidateRequests, baseline+2)
			assert.Equal(t, "Bearer fallback-primary-key", candidateRequests[baseline].Auth)
			assert.Equal(t, "Bearer fallback-secondary-key", candidateRequests[baseline+1].Auth)
		})

		t.Run("stream failure after output does not use secondary", func(t *testing.T) {
			upstream.SetFallbackMode("after")
			baseline := len(gatewayFallbackCandidateRequests(upstream.Requests()))
			streamContext, cancelStream := context.WithCancel(t.Context())
			defer cancelStream()
			result, visible := startGatewayRequestWithVisibleEvent(streamContext, client, gatewayURL+"/v1/chat/completions", `{"model":"auto-fallback-public","stream":true,"messages":[{"role":"user","content":"do not splice"}]}`, "text/event-stream", "primary partial")
			select {
			case <-upstream.afterReached:
				select {
				case <-visible:
					upstream.ReleaseAfterOutput()
				case <-time.After(10 * time.Second):
					t.Fatal("gateway did not expose the first visible event")
				}
			case <-time.After(10 * time.Second):
				t.Fatal("mock upstream did not flush the first visible event")
			}
			var response gatewayHTTPResult
			select {
			case response = <-result:
			case <-time.After(10 * time.Second):
				t.Fatalf("gateway did not finish after-output request; candidate requests=%d", len(gatewayFallbackCandidateRequests(upstream.Requests())))
			}
			require.NoError(t, response.err)
			assert.Equal(t, http.StatusOK, response.status)
			assert.Contains(t, response.body, "primary partial")
			requests := gatewayFallbackCandidateRequests(upstream.Requests())
			require.Len(t, requests, baseline+1)
			assert.Equal(t, "Bearer fallback-primary-key", requests[baseline].Auth)
			assert.NotContains(t, response.body, "fallback success")
		})

		t.Run("client cancellation does not use secondary", func(t *testing.T) {
			upstream.SetFallbackMode("cancel")
			baseline := len(gatewayFallbackCandidateRequests(upstream.Requests()))
			result := make(chan gatewayHTTPResult, 1)
			requestContext, cancel := context.WithCancel(t.Context())
			defer cancel()
			req, err := http.NewRequestWithContext(requestContext, http.MethodPost, gatewayURL+"/v1/chat/completions", bytes.NewBufferString(`{"model":"auto-fallback-public","messages":[{"role":"user","content":"cancel me"}]}`))
			require.NoError(t, err)
			req.Header.Set("Authorization", "Bearer sk-gatewaymatrixtoken")
			req.Header.Set("Content-Type", "application/json")
			go func() {
				resp, requestErr := client.Do(req)
				if requestErr != nil {
					result <- gatewayHTTPResult{err: requestErr}
					return
				}
				defer resp.Body.Close()
				responseBody, readErr := io.ReadAll(resp.Body)
				result <- gatewayHTTPResult{body: string(responseBody), status: resp.StatusCode, err: readErr}
			}()
			select {
			case <-upstream.cancelReached:
				cancel()
			case <-time.After(10 * time.Second):
				t.Fatal("mock upstream did not observe the cancellable request")
			}
			var response gatewayHTTPResult
			select {
			case response = <-result:
			case <-time.After(10 * time.Second):
				t.Fatalf("gateway did not finish cancelled request; candidate requests=%d", len(gatewayFallbackCandidateRequests(upstream.Requests())))
			}
			assert.Error(t, response.err)
			requests := gatewayFallbackCandidateRequests(upstream.Requests())
			assert.Len(t, requests, baseline+1)
			assert.Equal(t, "Bearer fallback-primary-key", requests[baseline].Auth)

			auditDB, err := gorm.Open(sqlite.Open(dbPath+"?_pragma=busy_timeout(5000)"), &gorm.Config{})
			require.NoError(t, err)
			var canceledAttempt model.SupplierRequestAttempt
			require.Eventually(t, func() bool {
				queryErr := auditDB.Order("id DESC").First(&canceledAttempt).Error
				return queryErr == nil && canceledAttempt.Status == model.SupplierAttemptStatusCanceled
			}, 5*time.Second, 25*time.Millisecond)
			assert.Equal(t, "client_canceled", canceledAttempt.ErrorCode)
			assert.Equal(t, 499, canceledAttempt.HttpStatus)

			var evaluation model.AutoRouteEvaluation
			require.NoError(t, auditDB.Where("request_id = ?", canceledAttempt.RequestId).First(&evaluation).Error)
			assert.Equal(t, "canceled", evaluation.GatewayOutcome)
			assert.Equal(t, "client_canceled", evaluation.ErrorCode)
			assert.Equal(t, 499, evaluation.HttpStatus)
			var ledger model.BillingLedger
			require.NoError(t, auditDB.Where("request_id = ?", canceledAttempt.RequestId).First(&ledger).Error)
			assert.Equal(t, model.BillingLedgerStatusRefunded, ledger.Status)
			assert.Zero(t, ledger.ActualQuota)
			var consumeLogs int64
			require.NoError(t, auditDB.Table("logs").Where("request_id = ? AND type = ?", canceledAttempt.RequestId, model.LogTypeConsume).Count(&consumeLogs).Error)
			assert.Zero(t, consumeLogs)
		})
	})

	t.Run("explicit auto canonical and virtual cache", func(t *testing.T) {
		longInput := strings.Repeat("cache-prefix ", 3000)
		firstRequest := fmt.Sprintf(`{"model":"auto-public","prompt_cache_key":"gateway-cache-session","input":%q}`, longInput)
		firstBody, firstStatus := gatewayJSON(t, client, gatewayURL+"/v1/responses", firstRequest, "")
		require.Equal(t, http.StatusOK, firstStatus, firstBody)
		firstResponseID := jsonStringField(t, firstBody, "id")
		require.NotEmpty(t, firstResponseID)
		assert.NotEqual(t, "provider-auto-response-1", firstResponseID)
		firstInputTokens := jsonIntField(t, firstBody, "usage.input_tokens")
		assert.Greater(t, firstInputTokens, 1024)

		secondRequest := fmt.Sprintf(`{"model":"auto-public","prompt_cache_key":"gateway-cache-session","previous_response_id":%q,"input":"next"}`, firstResponseID)
		secondBody, secondStatus := gatewayJSON(t, client, gatewayURL+"/v1/responses", secondRequest, "")
		require.Equal(t, http.StatusOK, secondStatus, secondBody)
		secondResponseID := jsonStringField(t, secondBody, "id")
		require.NotEmpty(t, secondResponseID)
		assert.NotEqual(t, firstResponseID, secondResponseID)
		assert.Contains(t, secondBody, `"usage_source":"virtual-cache"`)
		assert.Greater(t, jsonIntField(t, secondBody, "usage.input_tokens"), 1024)
		assert.Greater(t, jsonIntField(t, secondBody, "usage.prompt_tokens_details.cached_tokens"), 0)

		requests := upstream.Requests()
		require.GreaterOrEqual(t, len(requests), 2)
		assert.NotContains(t, requests[len(requests)-1].Body, "provider-auto-response-1")
	})

	t.Run("responses compact canonical safety", func(t *testing.T) {
		upstream.SetCompactMode("portable")

		parentBody, parentStatus := gatewayJSON(t, client, gatewayURL+"/v1/responses", `{"model":"auto-public","input":"durable parent"}`, "")
		require.Equal(t, http.StatusOK, parentStatus, parentBody)
		parentID := jsonStringField(t, parentBody, "id")

		portableRequest := fmt.Sprintf(`{"model":"auto-public","previous_response_id":%q,"input":"compact this"}`, parentID)
		portableBody, portableStatus := gatewayJSON(t, client, gatewayURL+"/v1/responses/compact", portableRequest, "")
		require.Equal(t, http.StatusOK, portableStatus, portableBody)
		portableID := jsonStringField(t, portableBody, "id")
		require.NotEmpty(t, portableID)
		assert.NotEqual(t, "provider-compaction-portable", portableID)
		assert.Contains(t, portableBody, "portable compact summary")

		continuationRequest := fmt.Sprintf(`{"model":"auto-public","previous_response_id":%q,"input":"continue from compact"}`, portableID)
		continuationBody, continuationStatus := gatewayJSON(t, client, gatewayURL+"/v1/responses", continuationRequest, "")
		require.Equal(t, http.StatusOK, continuationStatus, continuationBody)
		assert.Contains(t, continuationBody, "responses text")
		requests := upstream.Requests()
		require.NotEmpty(t, requests)
		assert.Contains(t, requests[len(requests)-1].Body, "portable compact summary")

		opaqueParentBody, opaqueParentStatus := gatewayJSON(t, client, gatewayURL+"/v1/responses", `{"model":"auto-public","input":"opaque parent"}`, "")
		require.Equal(t, http.StatusOK, opaqueParentStatus, opaqueParentBody)
		opaqueParentID := jsonStringField(t, opaqueParentBody, "id")
		upstream.SetCompactMode("opaque")
		opaqueRequest := fmt.Sprintf(`{"model":"auto-public","previous_response_id":%q,"input":"opaque compact"}`, opaqueParentID)
		opaqueBody, opaqueStatus := gatewayJSON(t, client, gatewayURL+"/v1/responses/compact", opaqueRequest, "")
		require.Equal(t, http.StatusOK, opaqueStatus, opaqueBody)
		opaqueID := jsonStringField(t, opaqueBody, "id")
		require.NotEmpty(t, opaqueID)
		assert.Contains(t, opaqueBody, `"encrypted_content":"opaque-compaction"`)
		assert.NotEqual(t, "provider-compaction-opaque", opaqueID)

		oldHeadBody, oldHeadStatus := gatewayJSON(t, client, gatewayURL+"/v1/responses", fmt.Sprintf(`{"model":"auto-public","previous_response_id":%q,"input":"continue from opaque parent"}`, opaqueParentID), "")
		require.Equal(t, http.StatusOK, oldHeadStatus, oldHeadBody)
		assert.Contains(t, oldHeadBody, "responses text")
		opaqueContinuationBody, opaqueContinuationStatus := gatewayJSON(t, client, gatewayURL+"/v1/responses", fmt.Sprintf(`{"model":"auto-public","previous_response_id":%q,"input":"continue from opaque artifact"}`, opaqueID), "")
		assert.NotEqual(t, http.StatusOK, opaqueContinuationStatus)
		assert.NotContains(t, opaqueContinuationBody, "responses text")

		failureParentBody, failureParentStatus := gatewayJSON(t, client, gatewayURL+"/v1/responses", `{"model":"auto-public","input":"upstream failure parent"}`, "")
		require.Equal(t, http.StatusOK, failureParentStatus, failureParentBody)
		failureParentID := jsonStringField(t, failureParentBody, "id")
		upstream.SetCompactMode("upstream-failure")
		failureRequest := fmt.Sprintf(`{"model":"auto-public","previous_response_id":%q,"input":"upstream failure"}`, failureParentID)
		failureBody, failureStatus := gatewayJSON(t, client, gatewayURL+"/v1/responses/compact", failureRequest, "")
		assert.NotEqual(t, http.StatusOK, failureStatus)
		assert.NotContains(t, failureBody, "portable compact summary")
		failureContinuationBody, failureContinuationStatus := gatewayJSON(t, client, gatewayURL+"/v1/responses", fmt.Sprintf(`{"model":"auto-public","previous_response_id":%q,"input":"after upstream failure"}`, failureParentID), "")
		require.Equal(t, http.StatusOK, failureContinuationStatus, failureContinuationBody)

		commitParentBody, commitParentStatus := gatewayJSON(t, client, gatewayURL+"/v1/responses", `{"model":"auto-public","input":"commit failure parent"}`, "")
		require.Equal(t, http.StatusOK, commitParentStatus, commitParentBody)
		commitParentID := jsonStringField(t, commitParentBody, "id")
		upstream.SetCompactMode("portable")
		commitRequest := fmt.Sprintf(`{"model":"auto-public","previous_response_id":%q,"input":"first compact"}`, commitParentID)
		commitBody, commitStatus := gatewayJSON(t, client, gatewayURL+"/v1/responses/compact", commitRequest, "")
		require.Equal(t, http.StatusOK, commitStatus, commitBody)
		commitID := jsonStringField(t, commitBody, "id")

		staleCommitBody, staleCommitStatus := gatewayJSON(t, client, gatewayURL+"/v1/responses/compact", commitRequest, "")
		assert.NotEqual(t, http.StatusOK, staleCommitStatus)
		assert.NotContains(t, staleCommitBody, "portable compact summary")
		postFailureContinuationBody, postFailureContinuationStatus := gatewayJSON(t, client, gatewayURL+"/v1/responses", fmt.Sprintf(`{"model":"auto-public","previous_response_id":%q,"input":"after commit failure"}`, commitID), "")
		require.Equal(t, http.StatusOK, postFailureContinuationStatus, postFailureContinuationBody)
	})
}

type gatewayUpstreamRequest struct {
	Path          string
	Body          string
	Auth          string
	SelectionOnly bool
}

type gatewayMatrixUpstream struct {
	mu            sync.Mutex
	requests      []gatewayUpstreamRequest
	fallbackMode  string
	compactMode   string
	cancelReached chan struct{}
	afterReached  chan struct{}
	afterRelease  chan struct{}
}

func newGatewayMatrixUpstream() *gatewayMatrixUpstream {
	return &gatewayMatrixUpstream{compactMode: "portable", cancelReached: make(chan struct{}, 1), afterReached: make(chan struct{}, 1), afterRelease: make(chan struct{})}
}

func (u *gatewayMatrixUpstream) SetFallbackMode(mode string) {
	u.mu.Lock()
	u.fallbackMode = mode
	if mode == "after" {
		u.afterReached = make(chan struct{}, 1)
		u.afterRelease = make(chan struct{})
	}
	u.mu.Unlock()
}

func (u *gatewayMatrixUpstream) ReleaseAfterOutput() {
	u.mu.Lock()
	release := u.afterRelease
	u.mu.Unlock()
	close(release)
}

func (u *gatewayMatrixUpstream) SetCompactMode(mode string) {
	u.mu.Lock()
	u.compactMode = mode
	u.mu.Unlock()
}

func (u *gatewayMatrixUpstream) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	bodyBytes, _ := io.ReadAll(r.Body)
	body := string(bodyBytes)
	auth := r.Header.Get("Authorization")
	selectionOnly := r.Header.Get("X-New-API-Auto-Selection-Only") == "v1"
	u.mu.Lock()
	u.requests = append(u.requests, gatewayUpstreamRequest{Path: r.URL.Path, Body: body, Auth: auth, SelectionOnly: selectionOnly})
	fallbackMode := u.fallbackMode
	compactMode := u.compactMode
	u.mu.Unlock()

	if selectionOnly {
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("X-Vsr-Selection-Only", "v1")
		w.Header().Set("X-Vsr-Selected-Model", "primary")
		_, _ = io.WriteString(w, `{"version":"v1","selected_model":"primary","candidates":[{"model":"primary","score":1},{"model":"secondary","score":0}]}`)
		return
	}

	if r.URL.Path == "/v1/chat/completions" && auth == "Bearer fallback-primary-key" {
		switch fallbackMode {
		case "before":
			w.WriteHeader(http.StatusBadGateway)
			_, _ = io.WriteString(w, `{"error":{"message":"primary unavailable"}}`)
			return
		case "after":
			w.Header().Set("Content-Type", "text/event-stream")
			_, _ = io.WriteString(w, "data: {\"id\":\"provider-primary-partial\",\"object\":\"chat.completion.chunk\",\"model\":\"fallback-model\",\"choices\":[{\"index\":0,\"delta\":{\"content\":\"primary partial\"},\"finish_reason\":null}]}\n\n")
			_, _ = io.WriteString(w, "data: {\"id\":\"provider-primary-partial\",\"object\":\"chat.completion.chunk\",\"model\":\"fallback-model\",\"choices\":[{\"index\":0,\"delta\":{},\"finish_reason\":null}]}\n\n")
			if flusher, ok := w.(http.Flusher); ok {
				flusher.Flush()
			}
			u.mu.Lock()
			reached := u.afterReached
			release := u.afterRelease
			u.mu.Unlock()
			select {
			case reached <- struct{}{}:
			default:
			}
			<-release
			return
		case "cancel":
			select {
			case u.cancelReached <- struct{}{}:
			default:
			}
			<-r.Context().Done()
			return
		}
	}
	if r.URL.Path == "/v1/responses/compact" {
		switch compactMode {
		case "upstream-failure":
			w.WriteHeader(http.StatusBadGateway)
			_, _ = io.WriteString(w, `{"error":{"message":"compact upstream unavailable"}}`)
		case "opaque":
			writeGatewayJSON(w, `{"id":"provider-compaction-opaque","object":"response.compaction","output":[{"type":"compaction","id":"cmp_opaque","encrypted_content":"opaque-compaction"}],"usage":{"input_tokens":3,"output_tokens":1,"total_tokens":4}}`)
		default:
			writeGatewayJSON(w, `{"id":"provider-compaction-portable","object":"response.compaction","output":[{"type":"message","role":"assistant","content":[{"type":"output_text","text":"portable compact summary"}]}],"usage":{"input_tokens":3,"output_tokens":1,"total_tokens":4}}`)
		}
		return
	}
	if r.URL.Path == "/v1/messages" {
		if strings.Contains(body, `"stream":true`) {
			writeGatewaySSE(w, claudeStreamResponse())
			return
		}
		response := claudeTextResponse(body)
		writeGatewayJSON(w, response)
		return
	}
	if r.URL.Path == "/v1/chat/completions" {
		if strings.Contains(body, `"model":"fallback-primary"`) {
			w.WriteHeader(http.StatusBadGateway)
			_, _ = io.WriteString(w, `{"error":{"message":"primary unavailable"}}`)
			return
		}
		if strings.Contains(body, `"stream":true`) {
			writeGatewaySSE(w, chatStreamResponse())
			return
		}
		writeGatewayJSON(w, chatTextResponse(body))
		return
	}
	if r.URL.Path == "/v1/responses" {
		if strings.Contains(body, `"stream":true`) {
			writeGatewaySSE(w, responsesStreamResponse())
			return
		}
		writeGatewayJSON(w, responsesTextResponse(body))
		return
	}
	w.WriteHeader(http.StatusNotFound)
}

func (u *gatewayMatrixUpstream) Requests() []gatewayUpstreamRequest {
	u.mu.Lock()
	defer u.mu.Unlock()
	requests := make([]gatewayUpstreamRequest, len(u.requests))
	copy(requests, u.requests)
	return requests
}

func gatewayFallbackCandidateRequests(requests []gatewayUpstreamRequest) []gatewayUpstreamRequest {
	filtered := make([]gatewayUpstreamRequest, 0, len(requests))
	for _, request := range requests {
		if request.Auth == "Bearer fallback-primary-key" || request.Auth == "Bearer fallback-secondary-key" {
			filtered = append(filtered, request)
		}
	}
	return filtered
}

func gatewayFallbackSelectionRequests(requests []gatewayUpstreamRequest) []gatewayUpstreamRequest {
	filtered := make([]gatewayUpstreamRequest, 0, len(requests))
	for _, request := range requests {
		if request.SelectionOnly {
			filtered = append(filtered, request)
		}
	}
	return filtered
}

func seedGatewayMatrixDatabase(t *testing.T, dbPath, baseURL string) {
	t.Helper()
	db, err := gorm.Open(sqlite.Open(dbPath), &gorm.Config{})
	require.NoError(t, err)
	originalDB := model.DB
	model.DB = db
	t.Cleanup(func() {
		model.DB = originalDB
		sqlDB, dbErr := db.DB()
		if dbErr == nil {
			_ = sqlDB.Close()
		}
	})

	user := model.User{Username: "gateway-matrix", Password: "unused-password", DisplayName: "gateway-matrix", Status: common.UserStatusEnabled, Group: "default", AffCode: "gateway-matrix", Quota: 1_000_000_000}
	require.NoError(t, db.Create(&user).Error)
	token := model.Token{UserId: user.Id, Key: "gatewaymatrixtoken", Name: "gateway-matrix", Status: common.TokenStatusEnabled, ExpiredTime: -1, RemainQuota: 1_000_000_000, Group: "default"}
	require.NoError(t, db.Create(&token).Error)

	priorityHigh := int64(10)
	priorityLow := int64(1)
	weight := uint(1)
	channels := []model.Channel{
		{Id: 1001, Type: constant.ChannelTypeAnthropic, Key: "claude-upstream-key", Status: common.ChannelStatusEnabled, Name: "claude-fixed", BaseURL: &baseURL, Models: "claude-fixed", Group: "default", Priority: &priorityHigh, Weight: &weight},
		{Id: 1002, Type: constant.ChannelTypeOpenAI, Key: "chat-upstream-key", Status: common.ChannelStatusEnabled, Name: "chat-fixed", BaseURL: &baseURL, Models: "gpt-fixed-chat", Group: "default", Priority: &priorityHigh, Weight: &weight},
		{Id: 1003, Type: constant.ChannelTypeOpenAI, Key: "responses-upstream-key", Status: common.ChannelStatusEnabled, Name: "responses-fixed", BaseURL: &baseURL, Models: "gpt-fixed-responses", Group: "default", Priority: &priorityHigh, Weight: &weight},
		{Id: 1004, Type: constant.ChannelTypeOpenAI, Key: "auto-upstream-key", Status: common.ChannelStatusEnabled, Name: "auto-physical", BaseURL: &baseURL, Models: "auto-physical", Group: "default", Priority: &priorityHigh, Weight: &weight},
		{Id: 1005, Type: constant.ChannelTypeOpenAI, Key: "fallback-primary-key", Status: common.ChannelStatusEnabled, Name: "fallback-primary", BaseURL: &baseURL, Models: "fallback-model", Group: "default", Priority: &priorityHigh, Weight: &weight},
		{Id: 1006, Type: constant.ChannelTypeOpenAI, Key: "fallback-secondary-key", Status: common.ChannelStatusEnabled, Name: "fallback-secondary", BaseURL: &baseURL, Models: "fallback-model", Group: "default", Priority: &priorityLow, Weight: &weight},
		{Id: 1008, Type: constant.ChannelTypeOpenAI, Key: "fallback-router-key", Status: common.ChannelStatusEnabled, Name: "fallback-router", BaseURL: &baseURL, Models: "fallback-router", Group: "default", Priority: &priorityHigh, Weight: &weight},
	}
	require.NoError(t, db.Create(&channels).Error)
	for _, channel := range channels {
		require.NoError(t, channel.AddAbilities(db))
	}

	capabilities := model.JSONValue(`{"context_window_tokens":200000,"max_output_tokens":32000,"protocols":["openai-chat","openai-responses","anthropic-messages"],"tools":true,"parallel_tools":true,"structured_output":true,"streaming":true,"cache_read":true,"cache_write_5m":true,"cache_write_1h":true}`)
	models := []model.Model{
		{ModelName: "claude-fixed", NameRule: model.NameRuleExact, Capabilities: capabilities, Status: 1},
		{ModelName: "gpt-fixed-chat", NameRule: model.NameRuleExact, Capabilities: capabilities, Status: 1},
		{ModelName: "gpt-fixed-responses", NameRule: model.NameRuleExact, Capabilities: capabilities, Status: 1},
		{ModelName: "auto-physical", NameRule: model.NameRuleExact, Capabilities: capabilities, Status: 1},
		{ModelName: "auto-public", NameRule: model.NameRuleExact, Capabilities: capabilities, Status: 1},
		{ModelName: "auto-fallback-public", NameRule: model.NameRuleExact, Capabilities: capabilities, Status: 1},
		{ModelName: "fallback-router", NameRule: model.NameRuleExact, Capabilities: capabilities, Status: 1},
		{ModelName: "fallback-model", NameRule: model.NameRuleExact, Capabilities: capabilities, Status: 1},
	}
	require.NoError(t, db.Create(&models).Error)

	autoCandidate := dto.AutoChannelCandidate{ID: "primary", ChannelID: 1004, Model: "auto-physical", TargetProtocol: dto.AutoTargetResponses, ZeroDataRetention: true}
	contract := &dto.AutoVirtualModelContract{
		IngressProtocols: []string{dto.AutoTargetResponses}, ContextWindowTokens: 200_000, MaxOutputTokens: 32_000,
		ThinkingModes: []string{dto.AutoThinkingModeDisabled}, DefaultThinkingMode: dto.AutoThinkingModeDisabled,
		SupportsTools: true, SupportsParallelTools: true, SupportsStructured: true, SupportsStreaming: true,
		SupportsCacheRead: true, SupportsCacheWrite5m: true, SupportsCacheWrite1h: true,
	}
	auto := model.Channel{Id: 1007, Type: constant.ChannelTypeAuto, Status: common.ChannelStatusEnabled, Name: "auto-public", Models: "auto-public", Group: "default"}
	auto.SetOtherSettings(dto.ChannelOtherSettings{Auto: &dto.AutoChannelConfig{DefaultCandidate: "primary", Contract: contract, Candidates: []dto.AutoChannelCandidate{autoCandidate}}})
	require.NoError(t, db.Create(&auto).Error)
	require.NoError(t, auto.AddAbilities(db))
	seedGatewayAutoEvidence(t, db, autoCandidate)

	fallbackContract := &dto.AutoVirtualModelContract{
		IngressProtocols: []string{dto.AutoTargetOpenAIChat}, ContextWindowTokens: 200_000, MaxOutputTokens: 32_000,
		ThinkingModes: []string{dto.AutoThinkingModeDisabled}, DefaultThinkingMode: dto.AutoThinkingModeDisabled,
		SupportsTools: true, SupportsParallelTools: true, SupportsStructured: true, SupportsStreaming: true,
		SupportsCacheRead: true, SupportsCacheWrite5m: true, SupportsCacheWrite1h: true,
	}
	fallbackPrimary := dto.AutoChannelCandidate{ID: "primary", ChannelID: 1005, Model: "fallback-model", TargetProtocol: dto.AutoTargetOpenAIChat, ZeroDataRetention: true}
	fallbackSecondary := dto.AutoChannelCandidate{ID: "secondary", ChannelID: 1006, Model: "fallback-model", TargetProtocol: dto.AutoTargetOpenAIChat, ZeroDataRetention: true}
	fallbackAuto := model.Channel{Id: 1009, Type: constant.ChannelTypeAuto, Status: common.ChannelStatusEnabled, Name: "auto-fallback-public", Models: "auto-fallback-public", Group: "default"}
	fallbackAuto.SetOtherSettings(dto.ChannelOtherSettings{Auto: &dto.AutoChannelConfig{
		DefaultCandidate: "primary", Contract: fallbackContract, Candidates: []dto.AutoChannelCandidate{fallbackPrimary, fallbackSecondary},
		Router: &dto.AutoRouterTarget{ChannelID: 1008, Model: "fallback-router", TargetProtocol: dto.AutoTargetOpenAIChat},
	}})
	require.NoError(t, db.Create(&fallbackAuto).Error)
	require.NoError(t, fallbackAuto.AddAbilities(db))
	seedGatewayAutoEvidence(t, db, fallbackPrimary)
	seedGatewayAutoEvidence(t, db, fallbackSecondary)
	require.NoError(t, db.Create(&[]model.Option{
		{Key: "RetryTimes", Value: "1"},
		{Key: "performance_setting.monitor_enabled", Value: "false"},
		{Key: "ModelRatio", Value: `{"claude-fixed":1,"gpt-fixed-chat":1,"gpt-fixed-responses":1,"auto-public":1,"auto-physical":1,"auto-fallback-public":1,"fallback-router":1,"fallback-model":1}`},
		{Key: "CompletionRatio", Value: `{"claude-fixed":1,"gpt-fixed-chat":1,"gpt-fixed-responses":1,"auto-public":1,"auto-physical":1,"auto-fallback-public":1,"fallback-router":1,"fallback-model":1}`},
	}).Error)
}

func seedGatewayAutoEvidence(t *testing.T, db *gorm.DB, candidate dto.AutoChannelCandidate) {
	t.Helper()
	physical, err := model.GetChannelById(candidate.ChannelID, true)
	require.NoError(t, err)
	capabilities, err := model.ResolveModelCapabilities(candidate.Model)
	require.NoError(t, err)
	profiles, err := service.AutoCandidateProfileRequirements(capabilities.Capabilities)
	require.NoError(t, err)
	checkedAt := common.GetTimestamp()
	for index, requirements := range profiles {
		spec, err := service.ResolveAutoCandidateProfileSpec(physical, candidate, requirements, capabilities, service.AutoCandidateProfileProbeSuiteRevision)
		require.NoError(t, err)
		require.NoError(t, model.CreateAutoCandidateCertification(t.Context(), &model.AutoCandidateCertification{
			ProbeId: fmt.Sprintf("gateway-profile-%d", index), IdentityHash: spec.IdentityHash, RevisionHash: spec.RevisionHash,
			ProfileId: spec.ProfileID, ProfileRevision: spec.ProfileRevision, ChannelId: spec.ChannelID, PhysicalModel: spec.PhysicalModel,
			TargetProtocol: spec.TargetProtocol, TargetDialect: spec.TargetDialect, ThinkingMode: spec.ThinkingMode, ResolvedEffort: spec.ResolvedEffort,
			ProbeSuiteRevision: spec.ProbeSuiteRevision, CapabilityRevision: spec.CapabilityRevision, ExecutionRevision: spec.ExecutionRevision,
			Status: model.AutoCandidateCertificationEligible, EvidenceHash: strings.Repeat("a", 64), CheckedAt: checkedAt, ExpiresAt: checkedAt + 86400,
		}))
		capacitySpec, err := service.ResolveAutoCandidateContextCapacitySpec(spec, capabilities.Capabilities.ContextWindowTokens, service.AutoCandidateContextCapacityProbeRevision)
		require.NoError(t, err)
		require.NoError(t, model.CreateAutoCandidateContextCapacity(t.Context(), &model.AutoCandidateContextCapacity{
			ProbeId: fmt.Sprintf("gateway-capacity-%d", index), IdentityHash: capacitySpec.IdentityHash, RevisionHash: capacitySpec.RevisionHash,
			ChannelId: capacitySpec.ChannelID, PhysicalModel: capacitySpec.PhysicalModel, TargetProtocol: capacitySpec.TargetProtocol, TargetDialect: capacitySpec.TargetDialect,
			CapabilityRevision: capacitySpec.CapabilityRevision, ExecutionRevision: capacitySpec.ExecutionRevision, CapacityProbeRevision: capacitySpec.CapacityProbeRevision,
			ClaimedContextTokens: capacitySpec.ClaimedContextTokens, ProbeTargetTokens: capacitySpec.ClaimedContextTokens, VerifiedContextTokens: capacitySpec.ClaimedContextTokens,
			VerificationLevel: model.AutoCandidateContextVerificationClaimedWindow, EvidenceHash: strings.Repeat("b", 64), CheckedAt: checkedAt, ExpiresAt: checkedAt + 86400,
		}))
	}
}

func gatewayJSON(t *testing.T, client *http.Client, url, body, accept string) (string, int) {
	t.Helper()
	req, err := http.NewRequestWithContext(t.Context(), http.MethodPost, url, bytes.NewBufferString(body))
	require.NoError(t, err)
	req.Header.Set("Authorization", "Bearer sk-gatewaymatrixtoken")
	req.Header.Set("Content-Type", "application/json")
	if accept != "" {
		req.Header.Set("Accept", accept)
	}
	resp, err := client.Do(req)
	require.NoError(t, err)
	defer resp.Body.Close()
	responseBody, err := io.ReadAll(resp.Body)
	require.NoError(t, err)
	if resp.StatusCode != http.StatusOK {
		t.Logf("gateway %s returned %d: %s", url, resp.StatusCode, responseBody)
	}
	return string(responseBody), resp.StatusCode
}

func startGatewayRequest(client *http.Client, url, body, accept string) <-chan gatewayHTTPResult {
	result := make(chan gatewayHTTPResult, 1)
	go func() {
		req, err := http.NewRequestWithContext(context.Background(), http.MethodPost, url, bytes.NewBufferString(body))
		if err != nil {
			result <- gatewayHTTPResult{err: err}
			return
		}
		req.Header.Set("Authorization", "Bearer sk-gatewaymatrixtoken")
		req.Header.Set("Content-Type", "application/json")
		if accept != "" {
			req.Header.Set("Accept", accept)
		}
		resp, err := client.Do(req)
		if err != nil {
			result <- gatewayHTTPResult{err: err}
			return
		}
		defer resp.Body.Close()
		responseBody, readErr := io.ReadAll(resp.Body)
		result <- gatewayHTTPResult{body: string(responseBody), status: resp.StatusCode, err: readErr}
	}()
	return result
}

func startGatewayRequestWithVisibleEvent(ctx context.Context, client *http.Client, url, body, accept, marker string) (<-chan gatewayHTTPResult, <-chan struct{}) {
	result := make(chan gatewayHTTPResult, 1)
	visible := make(chan struct{})
	go func() {
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewBufferString(body))
		if err != nil {
			result <- gatewayHTTPResult{err: err}
			return
		}
		req.Header.Set("Authorization", "Bearer sk-gatewaymatrixtoken")
		req.Header.Set("Content-Type", "application/json")
		if accept != "" {
			req.Header.Set("Accept", accept)
		}
		resp, err := client.Do(req)
		if err != nil {
			result <- gatewayHTTPResult{err: err}
			return
		}
		defer resp.Body.Close()
		var responseBody strings.Builder
		buffer := make([]byte, 4096)
		markerSent := false
		for {
			count, readErr := resp.Body.Read(buffer)
			if count > 0 {
				responseBody.Write(buffer[:count])
				if !markerSent && strings.Contains(responseBody.String(), marker) {
					markerSent = true
					close(visible)
				}
			}
			if readErr != nil {
				if readErr == io.EOF {
					readErr = nil
				}
				result <- gatewayHTTPResult{body: responseBody.String(), status: resp.StatusCode, err: readErr}
				return
			}
		}
	}()
	return result, visible
}

type gatewayHTTPResult struct {
	body   string
	status int
	err    error
}

func jsonStringField(t *testing.T, body, path string) string {
	t.Helper()
	var value map[string]any
	require.NoError(t, common.Unmarshal([]byte(body), &value))
	parts := strings.Split(path, ".")
	var current any = value
	for _, part := range parts {
		object, ok := current.(map[string]any)
		require.True(t, ok, "missing JSON object %q in %s", part, body)
		current = object[part]
	}
	result, ok := current.(string)
	require.True(t, ok, "JSON field %s is not a string", path)
	return result
}

func jsonIntField(t *testing.T, body, path string) int {
	t.Helper()
	var value map[string]any
	require.NoError(t, common.Unmarshal([]byte(body), &value))
	parts := strings.Split(path, ".")
	var current any = value
	for _, part := range parts {
		object, ok := current.(map[string]any)
		require.True(t, ok, "missing JSON object %q in %s", part, body)
		current = object[part]
	}
	number, ok := current.(float64)
	require.True(t, ok, "JSON field %s is not a number", path)
	return int(number)
}

func writeGatewayJSON(w http.ResponseWriter, body string) {
	w.Header().Set("Content-Type", "application/json")
	_, _ = io.WriteString(w, body)
}

func writeGatewaySSE(w http.ResponseWriter, body string) {
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	_, _ = io.WriteString(w, body)
}

func claudeTextResponse(body string) string {
	if strings.Contains(body, "tool_result") {
		return `{"id":"provider-claude-tool-2","type":"message","role":"assistant","model":"claude-fixed","content":[{"type":"text","text":"claude tool result"}],"stop_reason":"end_turn","usage":{"input_tokens":3,"output_tokens":2}}`
	}
	if strings.Contains(body, `"tools"`) {
		return `{"id":"provider-claude-tool-1","type":"message","role":"assistant","model":"claude-fixed","content":[{"type":"tool_use","id":"tool-call-1","name":"lookup","input":{}}],"stop_reason":"tool_use","usage":{"input_tokens":2,"output_tokens":1}}`
	}
	return `{"id":"provider-claude-text","type":"message","role":"assistant","model":"claude-fixed","content":[{"type":"text","text":"claude text"}],"stop_reason":"end_turn","usage":{"input_tokens":2,"output_tokens":2}}`
}

func claudeStreamResponse() string {
	return strings.Join([]string{
		`data: {"type":"message_start","message":{"id":"provider-claude-stream","type":"message","role":"assistant","model":"claude-fixed","usage":{"input_tokens":2,"output_tokens":0}}}`,
		"",
		`data: {"type":"content_block_start","index":0,"content_block":{"type":"text","text":""}}`,
		"",
		`data: {"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"claude stream"}}`,
		"",
		`data: {"type":"message_delta","delta":{"stop_reason":"end_turn"},"usage":{"output_tokens":2}}`,
		"",
		`data: {"type":"message_stop"}`,
		"",
	}, "\n")
}

func chatTextResponse(body string) string {
	if strings.Contains(body, `"model":"fallback-model"`) {
		return `{"id":"provider-fallback-success","object":"chat.completion","model":"fallback-model","choices":[{"index":0,"message":{"role":"assistant","content":"fallback success"},"finish_reason":"stop"}],"usage":{"prompt_tokens":2,"completion_tokens":2,"total_tokens":4}}`
	}
	if strings.Contains(body, `"role":"tool"`) {
		return `{"id":"provider-chat-tool-2","object":"chat.completion","model":"gpt-fixed-chat","choices":[{"index":0,"message":{"role":"assistant","content":"chat tool result"},"finish_reason":"stop"}],"usage":{"prompt_tokens":3,"completion_tokens":3,"total_tokens":6}}`
	}
	if strings.Contains(body, `"tools"`) {
		return `{"id":"provider-chat-tool-1","object":"chat.completion","model":"gpt-fixed-chat","choices":[{"index":0,"message":{"role":"assistant","content":null,"tool_calls":[{"id":"tool-call-1","type":"function","function":{"name":"lookup","arguments":"{}"}}]},"finish_reason":"tool_calls"}],"usage":{"prompt_tokens":2,"completion_tokens":1,"total_tokens":3}}`
	}
	return `{"id":"provider-chat-text","object":"chat.completion","model":"gpt-fixed-chat","choices":[{"index":0,"message":{"role":"assistant","content":"chat text"},"finish_reason":"stop"}],"usage":{"prompt_tokens":2,"completion_tokens":2,"total_tokens":4}}`
}

func chatStreamResponse() string {
	return strings.Join([]string{
		`data: {"id":"provider-chat-stream","object":"chat.completion.chunk","model":"gpt-fixed-chat","choices":[{"index":0,"delta":{"role":"assistant","content":"chat stream"},"finish_reason":null}]}`,
		"",
		`data: {"id":"provider-chat-stream","object":"chat.completion.chunk","model":"gpt-fixed-chat","choices":[{"index":0,"delta":{},"finish_reason":"stop"}]}`,
		"",
		"data: [DONE]",
		"",
	}, "\n")
}

func responsesTextResponse(body string) string {
	if strings.Contains(body, "function_call_output") {
		return `{"id":"provider-responses-tool-2","object":"response","status":"completed","model":"gpt-fixed-responses","output":[{"type":"message","id":"msg-tool-2","role":"assistant","content":[{"type":"output_text","text":"responses tool result"}]}],"usage":{"input_tokens":3,"output_tokens":3,"total_tokens":6}}`
	}
	if strings.Contains(body, `"tools"`) {
		return `{"id":"provider-responses-tool-1","object":"response","status":"completed","model":"gpt-fixed-responses","output":[{"type":"function_call","id":"fc-1","call_id":"tool-call-1","name":"lookup","arguments":"{}","status":"completed"}],"usage":{"input_tokens":2,"output_tokens":1,"total_tokens":3}}`
	}
	return `{"id":"provider-auto-response-1","object":"response","status":"completed","model":"auto-physical","output":[{"type":"message","id":"msg-text","role":"assistant","content":[{"type":"output_text","text":"responses text"}]}],"usage":{"input_tokens":2,"output_tokens":2,"total_tokens":4}}`
}

func responsesStreamResponse() string {
	return strings.Join([]string{
		`data: {"type":"response.created","response":{"id":"provider-responses-stream","status":"in_progress"}}`,
		"",
		`data: {"type":"response.output_text.delta","delta":"responses stream"}`,
		"",
		`data: {"type":"response.completed","response":{"id":"provider-responses-stream","status":"completed","usage":{"input_tokens":2,"output_tokens":2,"total_tokens":4}}}`,
		"",
		"data: [DONE]",
		"",
	}, "\n")
}
