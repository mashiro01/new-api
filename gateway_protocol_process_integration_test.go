//go:build integration

package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/service"
	"github.com/alicebob/miniredis/v2"
	"github.com/glebarez/sqlite"
	"github.com/shirou/gopsutil/process"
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
	runnerBinary := filepath.Join(testDir, "client-e2e-runner")
	build = exec.CommandContext(t.Context(), "go", "build", "-o", runnerBinary, "./eval/client-e2e/runner")
	build.Env = append(os.Environ(), "GOWORK=off")
	output, err = build.CombinedOutput()
	require.NoError(t, err, string(output))
	loadReportBinary := filepath.Join(testDir, "client-e2e-load-report")
	build = exec.CommandContext(t.Context(), "go", "build", "-o", loadReportBinary, "./eval/client-e2e/load-report")
	build.Env = append(os.Environ(), "GOWORK=off")
	output, err = build.CombinedOutput()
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
	tlsServer := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		writeGatewayJSON(w, chatTextResponse(`{"model":"tls-fault-model"}`))
	}))
	t.Cleanup(tlsServer.Close)
	headerTimeoutRelease := make(chan struct{})
	headerTimeoutServer := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		select {
		case <-r.Context().Done():
		case <-headerTimeoutRelease:
		}
	}))
	t.Cleanup(func() {
		close(headerTimeoutRelease)
		headerTimeoutServer.CloseClientConnections()
		headerTimeoutServer.Close()
	})
	var routerTimeoutRequests atomic.Int64
	routerTimeoutServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		routerTimeoutRequests.Add(1)
		w.WriteHeader(http.StatusGatewayTimeout)
		_, _ = io.WriteString(w, `{"error":{"message":"router selection timed out"}}`)
	}))
	t.Cleanup(routerTimeoutServer.Close)
	resetListener, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	go serveGatewayResetConnections(resetListener)
	t.Cleanup(func() { _ = resetListener.Close() })
	faultEndpoints := gatewayFaultEndpoints{
		refused:       "http://127.0.0.1:" + reserveGatewayTestPort(t),
		tls:           tlsServer.URL,
		reset:         "http://" + resetListener.Addr().String(),
		timeout:       headerTimeoutServer.URL,
		routerTimeout: routerTimeoutServer.URL,
	}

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
			"RELAY_RESPONSE_HEADER_TIMEOUT=1",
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
	seedGatewayMatrixDatabase(t, dbPath, baseURL, faultEndpoints)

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
		for _, test := range []struct {
			name string
			mode string
		}{
			{name: "429 before output uses secondary", mode: "429"},
			{name: "502 before output uses secondary", mode: "502"},
			{name: "empty response before output uses secondary", mode: "empty-200"},
			{name: "malformed response before output uses secondary", mode: "malformed-json-200"},
		} {
			t.Run(test.name, func(t *testing.T) {
				upstream.SetFallbackMode(test.mode)
				before := upstream.Requests()
				candidateBaseline := len(gatewayFallbackCandidateRequests(before))
				selectionBaseline := len(gatewayFallbackSelectionRequests(before))

				body, status := gatewayJSON(t, client, gatewayURL+"/v1/chat/completions", `{"model":"auto-fallback-public","messages":[{"role":"user","content":"retry me"}]}`, "")

				require.Equal(t, http.StatusOK, status, body)
				assert.Contains(t, body, "fallback success")
				assert.Contains(t, body, `"model":"auto-fallback-public"`)
				assert.NotContains(t, body, `"model":"fallback-model"`)
				requests := upstream.Requests()
				selectionRequests := gatewayFallbackSelectionRequests(requests)
				require.Len(t, selectionRequests, selectionBaseline+1)
				assert.Equal(t, "Bearer fallback-router-key", selectionRequests[selectionBaseline].Auth)
				assert.Contains(t, selectionRequests[selectionBaseline].Body, `"model":"fallback-router"`)
				candidateRequests := gatewayFallbackCandidateRequests(requests)
				require.Len(t, candidateRequests, candidateBaseline+2)
				assert.Equal(t, "Bearer fallback-primary-key", candidateRequests[candidateBaseline].Auth)
				assert.Equal(t, "Bearer fallback-secondary-key", candidateRequests[candidateBaseline+1].Auth)
			})
		}

		for _, test := range []struct {
			name             string
			virtualModel     string
			primaryChannelID int
			stream           bool
			wantBody         string
		}{
			{name: "connection refused uses secondary", virtualModel: "auto-refused-public", primaryChannelID: 1010, wantBody: "fallback success"},
			{name: "TLS verification failure uses secondary", virtualModel: "auto-tls-public", primaryChannelID: 1011, wantBody: "fallback success"},
			{name: "TCP reset uses secondary", virtualModel: "auto-reset-public", primaryChannelID: 1012, wantBody: "fallback success"},
			{name: "response header timeout before output uses secondary", virtualModel: "auto-timeout-public", primaryChannelID: 1013, stream: true, wantBody: "chat stream"},
		} {
			t.Run(test.name, func(t *testing.T) {
				auditDB, err := gorm.Open(sqlite.Open(dbPath+"?_pragma=busy_timeout(5000)"), &gorm.Config{})
				require.NoError(t, err)
				sqlAuditDB, err := auditDB.DB()
				require.NoError(t, err)
				t.Cleanup(func() { _ = sqlAuditDB.Close() })
				var attemptBaseline int64
				require.NoError(t, auditDB.Model(&model.SupplierRequestAttempt{}).Count(&attemptBaseline).Error)
				before := upstream.Requests()
				selectionBaseline := len(gatewayFallbackSelectionRequests(before))
				secondaryBaseline := len(gatewayRequestsWithAuth(before, "Bearer fallback-secondary-key"))

				requestBody := fmt.Sprintf(`{"model":%q,"stream":%t,"messages":[{"role":"user","content":"retry transport"}]}`, test.virtualModel, test.stream)
				body, status := gatewayJSON(t, client, gatewayURL+"/v1/chat/completions", requestBody, "")

				require.Equal(t, http.StatusOK, status, body)
				assert.Contains(t, body, test.wantBody)
				assert.Contains(t, body, fmt.Sprintf(`"model":%q`, test.virtualModel))
				assert.NotContains(t, body, `"model":"fallback-model"`)
				requests := upstream.Requests()
				selectionRequests := gatewayFallbackSelectionRequests(requests)
				require.Len(t, selectionRequests, selectionBaseline+1)
				secondaryRequests := gatewayRequestsWithAuth(requests, "Bearer fallback-secondary-key")
				require.Len(t, secondaryRequests, secondaryBaseline+1)

				var attempts []model.SupplierRequestAttempt
				require.Eventually(t, func() bool {
					attempts = nil
					queryErr := auditDB.Order("id ASC").Offset(int(attemptBaseline)).Find(&attempts).Error
					return queryErr == nil && len(attempts) == 2 &&
						attempts[0].Status == model.SupplierAttemptStatusFailed &&
						attempts[1].Status == model.SupplierAttemptStatusSucceeded
				}, 5*time.Second, 25*time.Millisecond)
				require.Len(t, attempts, 2)
				assert.Equal(t, test.primaryChannelID, attempts[0].ChannelId)
				assert.Equal(t, model.SupplierAttemptStatusFailed, attempts[0].Status)
				assert.True(t, attempts[0].WasDispatched)
				assert.NotEmpty(t, attempts[0].ErrorCode)
				assert.Equal(t, 1006, attempts[1].ChannelId)
				assert.Equal(t, model.SupplierAttemptStatusSucceeded, attempts[1].Status)
			})
		}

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
			var ledger model.BillingLedger
			var consumeLogs int64
			require.EventuallyWithT(t, func(collected *assert.CollectT) {
				assert.NoError(collected, auditDB.Where("request_id = ?", canceledAttempt.RequestId).First(&evaluation).Error)
				assert.NoError(collected, auditDB.Where("request_id = ?", canceledAttempt.RequestId).First(&ledger).Error)
				assert.NoError(collected, auditDB.Table("logs").Where("request_id = ? AND type = ?", canceledAttempt.RequestId, model.LogTypeConsume).Count(&consumeLogs).Error)
			}, 5*time.Second, 25*time.Millisecond)
			assert.Equal(t, "canceled", evaluation.GatewayOutcome)
			assert.Equal(t, "client_canceled", evaluation.ErrorCode)
			assert.Equal(t, 499, evaluation.HttpStatus)
			assert.Equal(t, model.BillingLedgerStatusRefunded, ledger.Status)
			assert.Zero(t, ledger.ActualQuota)
			assert.Zero(t, consumeLogs)
		})
	})

	t.Run("synthetic concurrency and accounting ladder", func(t *testing.T) {
		upstream.SetFallbackMode("")
		auditDB, err := gorm.Open(sqlite.Open(dbPath+"?_pragma=busy_timeout(5000)"), &gorm.Config{})
		require.NoError(t, err)
		sqlAuditDB, err := auditDB.DB()
		require.NoError(t, err)
		t.Cleanup(func() { _ = sqlAuditDB.Close() })
		tokens := []string{
			"sk-gatewaymatrixtoken",
			"sk-gatewaytenant1token",
			"sk-gatewaytenant2token",
			"sk-gatewaytenant3token",
		}
		workloads := []struct {
			name         string
			scenarioPath string
			stream       bool
		}{
			{name: "non-stream", scenarioPath: "eval/client-e2e/scenarios-load.json"},
			{name: "sse", scenarioPath: "eval/client-e2e/scenarios-load-stream.json", stream: true},
		}
		for _, workload := range workloads {
			t.Run(workload.name, func(t *testing.T) {
				const requestsPerRung = 64
				for _, concurrency := range []int{1, 4, 8, 16} {
					t.Run(fmt.Sprintf("c%d", concurrency), func(t *testing.T) {
						upstream.SetLoadBarrier(concurrency)
						start := make(chan struct{})
						results := make(chan gatewayHTTPResult, concurrency)
						var workers sync.WaitGroup
						for index := 0; index < concurrency; index++ {
							workers.Add(1)
							go func(index int) {
								defer workers.Done()
								<-start
								body := fmt.Sprintf(`{"model":"auto-fallback-public","messages":[{"role":"user","content":"barrier %d"}]}`, index)
								if workload.stream {
									body = fmt.Sprintf(`{"model":"auto-fallback-public","stream":true,"stream_options":{"include_usage":true},"messages":[{"role":"user","content":"barrier %d"}]}`, index)
								}
								results <- gatewayRequest(t.Context(), client, gatewayURL+"/v1/chat/completions", body, tokens[index%len(tokens)])
							}(index)
						}
						close(start)
						workers.Wait()
						close(results)
						for result := range results {
							require.NoError(t, result.err)
							require.Equal(t, http.StatusOK, result.status, result.body)
						}
						assert.Equal(t, concurrency, upstream.LoadMaxActive())
						upstream.DisableLoadBarrier()
						require.Eventually(t, func() bool {
							var unfinished int64
							err := auditDB.Model(&model.BillingLedger{}).
								Where("status IN ?", []string{model.BillingLedgerStatusReserved, model.BillingLedgerStatusDispatched}).
								Count(&unfinished).Error
							return err == nil && unfinished == 0
						}, 5*time.Second, 25*time.Millisecond)

						var beforeTokens []model.Token
						require.NoError(t, auditDB.Where("key IN ?", []string{"gatewaymatrixtoken", "gatewaytenant1token", "gatewaytenant2token", "gatewaytenant3token"}).Find(&beforeTokens).Error)
						require.Len(t, beforeTokens, 4)
						beforeTokenQuota := make(map[int]int, 4)
						beforeUserQuota := make(map[int]int, 4)
						for _, token := range beforeTokens {
							beforeTokenQuota[token.Id] = token.RemainQuota
							var user model.User
							require.NoError(t, auditDB.First(&user, token.UserId).Error)
							beforeUserQuota[user.Id] = user.Quota
						}

						experimentID := fmt.Sprintf("synthetic-local-%s-c%d", workload.name, concurrency)
						resultsPath := filepath.Join(testDir, experimentID+".jsonl")
						reportPath := filepath.Join(testDir, experimentID+"-report.json")
						run := exec.CommandContext(t.Context(), runnerBinary,
							"-base-url", gatewayURL, "-model", "auto-fallback-public", "-experiment-id", experimentID,
							"-scenarios", workload.scenarioPath, "-candidate-config-hash", "synthetic-fixture-v1",
							"-router-image", "synthetic-fixture-v1", "-router-config-hash", "synthetic-fixture-v1",
							"-router-threshold", "deterministic", "-concurrency", fmt.Sprint(concurrency),
							"-repetitions", fmt.Sprint(requestsPerRung), "-out", resultsPath,
						)
						run.Env = append(os.Environ(), "NEW_API_E2E_TOKENS="+strings.Join(tokens, ","))
						poolSampler := func(ctx context.Context) (gatewayDependencyPoolSnapshot, error) {
							return readGatewayDependencyPoolStats(ctx, client, gatewayURL, "gateway-performance-root-token")
						}
						output, resources, err := runGatewayCommandWithResourceSampling(t.Context(), gateway.Process.Pid, run, poolSampler)
						if err != nil {
							results, _ := os.ReadFile(resultsPath)
							require.NoError(t, err, string(output)+"\n"+string(results))
						}
						report := exec.CommandContext(t.Context(), loadReportBinary,
							"-results", resultsPath, "-out", reportPath, "-min-success-rate", "1",
							"-min-virtual-users", fmt.Sprint(concurrency), "-min-token-slots", fmt.Sprint(min(concurrency, len(tokens))),
						)
						output, err = report.CombinedOutput()
						require.NoError(t, err, string(output))
						reportBytes, err := os.ReadFile(reportPath)
						require.NoError(t, err)
						t.Logf("synthetic local %s c%d report: %s", workload.name, concurrency, strings.TrimSpace(string(reportBytes)))

						var evaluations []model.AutoRouteEvaluation
						require.Eventually(t, func() bool {
							evaluations = nil
							return auditDB.Where("experiment_id = ?", experimentID).Find(&evaluations).Error == nil && len(evaluations) == requestsPerRung
						}, 10*time.Second, 25*time.Millisecond)
						requestIDs := make([]string, 0, requestsPerRung)
						for _, evaluation := range evaluations {
							requestIDs = append(requestIDs, evaluation.RequestId)
						}
						var attempts []model.SupplierRequestAttempt
						var ledgers []model.BillingLedger
						require.EventuallyWithT(t, func(collected *assert.CollectT) {
							attempts = nil
							ledgers = nil
							assert.NoError(collected, auditDB.Where("request_id IN ?", requestIDs).Find(&attempts).Error)
							assert.NoError(collected, auditDB.Where("request_id IN ?", requestIDs).Find(&ledgers).Error)
							assert.Len(collected, attempts, requestsPerRung)
							assert.Len(collected, ledgers, requestsPerRung)
							for _, ledger := range ledgers {
								assert.Equal(collected, model.BillingLedgerStatusSettled, ledger.Status, ledger.RequestId)
							}
						}, 10*time.Second, 25*time.Millisecond)
						for _, attempt := range attempts {
							assert.Equal(t, 1005, attempt.ChannelId)
							assert.Equal(t, model.SupplierAttemptStatusSucceeded, attempt.Status)
							assert.True(t, attempt.WasDispatched)
							assert.EqualValues(t, 2, attempt.PromptTokens)
							assert.EqualValues(t, 2, attempt.CompletionTokens)
						}
						expectedByUser := make(map[int]int64, 4)
						expectedByToken := make(map[int]int64, 4)
						for _, ledger := range ledgers {
							assert.EqualValues(t, 4, ledger.ActualQuota)
							expectedByUser[ledger.UserId] += ledger.ActualQuota
							expectedByToken[ledger.TokenId] += ledger.ActualQuota
						}

						_, err = model.DeliverBillingLogOutbox(requestsPerRung)
						require.NoError(t, err)
						var consumeLogs []model.Log
						require.Eventually(t, func() bool {
							consumeLogs = nil
							return auditDB.Where("type = ? AND request_id IN ?", model.LogTypeConsume, requestIDs).Find(&consumeLogs).Error == nil && len(consumeLogs) == requestsPerRung
						}, 5*time.Second, 25*time.Millisecond)
						for _, log := range consumeLogs {
							assert.Equal(t, 4, log.Quota)
							assert.Equal(t, 2, log.PromptTokens)
							assert.Equal(t, 2, log.CompletionTokens)
						}
						var pendingOutbox int64
						require.NoError(t, auditDB.Model(&model.BillingLogOutbox{}).Where("request_id IN ? AND status = ?", requestIDs, model.BillingLogOutboxStatusPending).Count(&pendingOutbox).Error)
						assert.Zero(t, pendingOutbox)

						for tokenID, beforeQuota := range beforeTokenQuota {
							var token model.Token
							require.NoError(t, auditDB.First(&token, tokenID).Error)
							assert.EqualValues(t, expectedByToken[tokenID], int64(beforeQuota-token.RemainQuota))
						}
						for userID, beforeQuota := range beforeUserQuota {
							var user model.User
							require.NoError(t, auditDB.First(&user, userID).Error)
							assert.EqualValues(t, expectedByUser[userID], int64(beforeQuota-user.Quota))
						}
						var recovered gatewayProcessResourceSnapshot
						var recoveredPools gatewayDependencyPoolSnapshot
						require.Eventually(t, func() bool {
							var sampleErr error
							recovered, sampleErr = readGatewayProcessResources(gateway.Process.Pid)
							if sampleErr != nil {
								return false
							}
							recoveredPools, sampleErr = poolSampler(t.Context())
							return sampleErr == nil && recovered.FDs <= resources.Baseline.FDs+int32(concurrency) &&
								recovered.TCPConnections <= resources.Baseline.TCPConnections+concurrency
						}, 5*time.Second, 25*time.Millisecond)
						require.NotNil(t, resources.PoolBaseline.Database)
						require.NotNil(t, recoveredPools.Database)
						assert.Zero(t, recoveredPools.Database.InUse)
						assert.Equal(t, resources.PoolBaseline.Database.WaitCount, recoveredPools.Database.WaitCount)
						assert.Equal(t, resources.PoolBaseline.Database.WaitDurationMS, recoveredPools.Database.WaitDurationMS)
						require.NotNil(t, resources.PoolBaseline.VirtualCacheRedis)
						require.NotNil(t, recoveredPools.VirtualCacheRedis)
						assert.Equal(t, resources.PoolBaseline.VirtualCacheRedis.Timeouts, recoveredPools.VirtualCacheRedis.Timeouts)
						t.Logf("gateway resources %s c%d: elapsed=%s throughput=%.2f req/s cpu_peak=%.2f%% rss_baseline=%d rss_peak=%d rss_post=%d fd=%d/%d/%d fd_estimated=%t tcp=%d/%d/%d samples=%d",
							workload.name, concurrency, resources.Elapsed, float64(requestsPerRung)/resources.Elapsed.Seconds(), resources.Peak.CPUPercent,
							resources.Baseline.RSSBytes, resources.Peak.RSSBytes, recovered.RSSBytes,
							resources.Baseline.FDs, resources.Peak.FDs, recovered.FDs, resources.Baseline.FDsEstimated,
							resources.Baseline.TCPConnections, resources.Peak.TCPConnections, recovered.TCPConnections, resources.Samples)
						t.Logf("gateway pools %s c%d: db_in_use=%d/%d/%d db_wait_count=%d/%d db_wait_ms=%d/%d virtual_redis_connections=%d/%d/%d virtual_redis_timeouts=%d/%d",
							workload.name, concurrency,
							resources.PoolBaseline.Database.InUse, resources.PoolPeak.Database.InUse, recoveredPools.Database.InUse,
							resources.PoolBaseline.Database.WaitCount, recoveredPools.Database.WaitCount,
							resources.PoolBaseline.Database.WaitDurationMS, recoveredPools.Database.WaitDurationMS,
							resources.PoolBaseline.VirtualCacheRedis.TotalConnections, resources.PoolPeak.VirtualCacheRedis.TotalConnections, recoveredPools.VirtualCacheRedis.TotalConnections,
							resources.PoolBaseline.VirtualCacheRedis.Timeouts, recoveredPools.VirtualCacheRedis.Timeouts)
					})
				}
			})
		}
	})

	t.Run("router mode comparison", func(t *testing.T) {
		upstream.SetFallbackMode("")
		auditDB, err := gorm.Open(sqlite.Open(dbPath+"?_pragma=busy_timeout(5000)"), &gorm.Config{})
		require.NoError(t, err)
		sqlAuditDB, err := auditDB.DB()
		require.NoError(t, err)
		t.Cleanup(func() { _ = sqlAuditDB.Close() })
		const repetitions = 8
		for _, mode := range []struct {
			name              string
			model             string
			scenarios         string
			candidateHash     string
			routerImage       string
			routerConfigHash  string
			routerThreshold   string
			planner           string
			routerStatus      string
			gatewayOutcome    string
			actualCandidate   string
			errorCode         string
			httpStatus        int
			attemptCount      int
			selectionRequests int
			candidateRequests int
			timeoutRequests   int64
		}{
			{
				name: "off", model: "auto-router-off-public", scenarios: "eval/client-e2e/scenarios-load.json",
				candidateHash: "synthetic-single-primary-v1",
				routerImage:   "disabled", routerConfigHash: "none", routerThreshold: "disabled",
				planner: "deterministic-v1", gatewayOutcome: "succeeded", actualCandidate: "primary", attemptCount: 1, candidateRequests: repetitions,
			},
			{
				name: "normal", model: "auto-fallback-public", scenarios: "eval/client-e2e/scenarios-load.json",
				candidateHash: "synthetic-fallback-candidates-v1",
				routerImage:   "synthetic-fixture-v1", routerConfigHash: "synthetic-fixture-v1", routerThreshold: "deterministic",
				planner: "vllm-semantic-router", routerStatus: "accepted", gatewayOutcome: "succeeded", actualCandidate: "primary", attemptCount: 1,
				selectionRequests: repetitions, candidateRequests: repetitions,
			},
			{
				name: "timeout", model: "auto-router-timeout-public", scenarios: "eval/client-e2e/scenarios-load-expected-error.json",
				candidateHash: "synthetic-fallback-candidates-v1",
				routerImage:   "synthetic-timeout-v1", routerConfigHash: "synthetic-timeout-v1", routerThreshold: "upstream-504",
				planner: "vllm-semantic-router", gatewayOutcome: "failed", errorCode: "auto_router_unavailable", httpStatus: http.StatusServiceUnavailable,
				timeoutRequests: repetitions,
			},
		} {
			t.Run(mode.name, func(t *testing.T) {
				warmResult := gatewayRequest(t.Context(), client, gatewayURL+"/v1/chat/completions",
					fmt.Sprintf(`{"model":%q,"max_tokens":32,"messages":[{"role":"user","content":"Reply with the single word OK."}]}`, mode.model), "sk-gatewaymatrixtoken")
				require.NoError(t, warmResult.err)
				wantWarmStatus := http.StatusOK
				if mode.httpStatus != 0 {
					wantWarmStatus = mode.httpStatus
				}
				require.Equal(t, wantWarmStatus, warmResult.status, warmResult.body)
				experimentID := "synthetic-router-" + mode.name
				resultsPath := filepath.Join(testDir, experimentID+".jsonl")
				reportPath := filepath.Join(testDir, experimentID+"-report.json")
				before := upstream.Requests()
				selectionBaseline := len(gatewayFallbackSelectionRequests(before))
				candidateBaseline := len(gatewayFallbackCandidateRequests(before))
				timeoutBaseline := routerTimeoutRequests.Load()
				run := exec.CommandContext(t.Context(), runnerBinary,
					"-base-url", gatewayURL, "-model", mode.model, "-experiment-id", experimentID,
					"-scenarios", mode.scenarios, "-candidate-config-hash", mode.candidateHash,
					"-router-image", mode.routerImage, "-router-config-hash", mode.routerConfigHash,
					"-router-threshold", mode.routerThreshold, "-concurrency", "1",
					"-repetitions", fmt.Sprint(repetitions), "-out", resultsPath,
				)
				run.Env = append(os.Environ(), "NEW_API_E2E_TOKEN=sk-gatewaymatrixtoken")
				poolSampler := func(ctx context.Context) (gatewayDependencyPoolSnapshot, error) {
					return readGatewayDependencyPoolStats(ctx, client, gatewayURL, "gateway-performance-root-token")
				}
				output, resources, err := runGatewayCommandWithResourceSampling(t.Context(), gateway.Process.Pid, run, poolSampler)
				if err != nil {
					results, _ := os.ReadFile(resultsPath)
					require.NoError(t, err, string(output)+"\n"+string(results))
				}
				report := exec.CommandContext(t.Context(), loadReportBinary,
					"-results", resultsPath, "-out", reportPath, "-min-success-rate", "1",
					"-min-virtual-users", "1", "-min-token-slots", "1",
				)
				output, err = report.CombinedOutput()
				require.NoError(t, err, string(output))
				reportBytes, err := os.ReadFile(reportPath)
				require.NoError(t, err)
				t.Logf("router mode %s report: %s", mode.name, strings.TrimSpace(string(reportBytes)))

				after := upstream.Requests()
				assert.Equal(t, mode.selectionRequests, len(gatewayFallbackSelectionRequests(after))-selectionBaseline)
				assert.Equal(t, mode.candidateRequests, len(gatewayFallbackCandidateRequests(after))-candidateBaseline)
				assert.Equal(t, mode.timeoutRequests, routerTimeoutRequests.Load()-timeoutBaseline)

				var evaluations []model.AutoRouteEvaluation
				require.Eventually(t, func() bool {
					evaluations = nil
					return auditDB.Where("experiment_id = ?", experimentID).Find(&evaluations).Error == nil && len(evaluations) == repetitions
				}, 10*time.Second, 25*time.Millisecond)
				for _, evaluation := range evaluations {
					assert.Equal(t, mode.model, evaluation.VirtualModel)
					assert.Equal(t, mode.planner, evaluation.PlannerVersion)
					assert.Equal(t, mode.routerStatus, evaluation.RouterStatus)
					assert.Equal(t, mode.gatewayOutcome, evaluation.GatewayOutcome)
					assert.Equal(t, mode.actualCandidate, evaluation.ActualCandidate)
					assert.Equal(t, mode.errorCode, evaluation.ErrorCode)
					assert.Equal(t, mode.httpStatus, evaluation.HttpStatus)
					assert.Equal(t, mode.attemptCount, evaluation.AttemptCount)
				}

				var recovered gatewayProcessResourceSnapshot
				var recoveredPools gatewayDependencyPoolSnapshot
				require.Eventually(t, func() bool {
					var sampleErr error
					recovered, sampleErr = readGatewayProcessResources(gateway.Process.Pid)
					if sampleErr != nil {
						return false
					}
					recoveredPools, sampleErr = poolSampler(t.Context())
					return sampleErr == nil && recovered.FDs <= resources.Baseline.FDs+1 &&
						recovered.TCPConnections <= resources.Baseline.TCPConnections+1
				}, 5*time.Second, 25*time.Millisecond)
				require.NotNil(t, resources.PoolBaseline.Database)
				require.NotNil(t, recoveredPools.Database)
				assert.Zero(t, recoveredPools.Database.InUse)
				assert.Equal(t, resources.PoolBaseline.Database.WaitCount, recoveredPools.Database.WaitCount)
				require.NotNil(t, resources.PoolBaseline.VirtualCacheRedis)
				require.NotNil(t, recoveredPools.VirtualCacheRedis)
				assert.Equal(t, resources.PoolBaseline.VirtualCacheRedis.Timeouts, recoveredPools.VirtualCacheRedis.Timeouts)
				t.Logf("router mode %s resources: elapsed=%s throughput=%.2f req/s cpu_peak=%.2f%% rss=%d/%d/%d fd=%d/%d/%d tcp=%d/%d/%d db_in_use=%d/%d/%d",
					mode.name, resources.Elapsed, float64(repetitions)/resources.Elapsed.Seconds(), resources.Peak.CPUPercent,
					resources.Baseline.RSSBytes, resources.Peak.RSSBytes, recovered.RSSBytes,
					resources.Baseline.FDs, resources.Peak.FDs, recovered.FDs,
					resources.Baseline.TCPConnections, resources.Peak.TCPConnections, recovered.TCPConnections,
					resources.PoolBaseline.Database.InUse, resources.PoolPeak.Database.InUse, recoveredPools.Database.InUse)
			})
		}
	})

	t.Run("synthetic stability soak", func(t *testing.T) {
		if os.Getenv("NEW_API_RUN_SOAK") != "1" {
			t.Skip("set NEW_API_RUN_SOAK=1 to run the extended local stability gate")
		}
		upstream.SetFallbackMode("")
		auditDB, err := gorm.Open(sqlite.Open(dbPath+"?_pragma=busy_timeout(5000)"), &gorm.Config{})
		require.NoError(t, err)
		sqlAuditDB, err := auditDB.DB()
		require.NoError(t, err)
		t.Cleanup(func() { _ = sqlAuditDB.Close() })
		tokens := []string{
			"sk-gatewaymatrixtoken",
			"sk-gatewaytenant1token",
			"sk-gatewaytenant2token",
			"sk-gatewaytenant3token",
		}
		var beforeTokens []model.Token
		require.NoError(t, auditDB.Where("key IN ?", []string{"gatewaymatrixtoken", "gatewaytenant1token", "gatewaytenant2token", "gatewaytenant3token"}).Find(&beforeTokens).Error)
		require.Len(t, beforeTokens, 4)
		beforeTokenQuota := make(map[int]int, 4)
		beforeUserQuota := make(map[int]int, 4)
		for _, token := range beforeTokens {
			beforeTokenQuota[token.Id] = token.RemainQuota
			var user model.User
			require.NoError(t, auditDB.First(&user, token.UserId).Error)
			beforeUserQuota[user.Id] = user.Quota
		}
		expectedByUser := make(map[int]int64, 4)
		expectedByToken := make(map[int]int64, 4)
		const (
			concurrency = 16
			repetitions = 1024
		)
		for _, workload := range []struct {
			name      string
			scenarios string
		}{
			{name: "non-stream", scenarios: "eval/client-e2e/scenarios-load.json"},
			{name: "sse", scenarios: "eval/client-e2e/scenarios-load-stream.json"},
		} {
			t.Run(workload.name, func(t *testing.T) {
				experimentID := "synthetic-soak-" + workload.name
				resultsPath := filepath.Join(testDir, experimentID+".jsonl")
				reportPath := filepath.Join(testDir, experimentID+"-report.json")
				run := exec.CommandContext(t.Context(), runnerBinary,
					"-base-url", gatewayURL, "-model", "auto-fallback-public", "-experiment-id", experimentID,
					"-scenarios", workload.scenarios, "-candidate-config-hash", "synthetic-fixture-v1",
					"-router-image", "synthetic-fixture-v1", "-router-config-hash", "synthetic-fixture-v1",
					"-router-threshold", "deterministic", "-concurrency", fmt.Sprint(concurrency),
					"-repetitions", fmt.Sprint(repetitions), "-out", resultsPath,
				)
				run.Env = append(os.Environ(), "NEW_API_E2E_TOKENS="+strings.Join(tokens, ","))
				poolSampler := func(ctx context.Context) (gatewayDependencyPoolSnapshot, error) {
					return readGatewayDependencyPoolStats(ctx, client, gatewayURL, "gateway-performance-root-token")
				}
				output, resources, err := runGatewayCommandWithResourceSampling(t.Context(), gateway.Process.Pid, run, poolSampler)
				if err != nil {
					results, _ := os.ReadFile(resultsPath)
					require.NoError(t, err, string(output)+"\n"+string(results))
				}
				report := exec.CommandContext(t.Context(), loadReportBinary,
					"-results", resultsPath, "-out", reportPath, "-min-success-rate", "1",
					"-min-virtual-users", fmt.Sprint(concurrency), "-min-token-slots", fmt.Sprint(len(tokens)),
				)
				output, err = report.CombinedOutput()
				require.NoError(t, err, string(output))
				reportBytes, err := os.ReadFile(reportPath)
				require.NoError(t, err)
				t.Logf("synthetic soak %s report: %s", workload.name, strings.TrimSpace(string(reportBytes)))

				var evaluations []model.AutoRouteEvaluation
				require.Eventually(t, func() bool {
					evaluations = nil
					return auditDB.Where("experiment_id = ?", experimentID).Find(&evaluations).Error == nil && len(evaluations) == repetitions
				}, 15*time.Second, 50*time.Millisecond)
				requestIDs := make([]string, 0, repetitions)
				for _, evaluation := range evaluations {
					requestIDs = append(requestIDs, evaluation.RequestId)
					assert.Equal(t, "succeeded", evaluation.GatewayOutcome)
					assert.Equal(t, 1, evaluation.AttemptCount)
				}
				var attempts []model.SupplierRequestAttempt
				var ledgers []model.BillingLedger
				require.EventuallyWithT(t, func(collected *assert.CollectT) {
					attempts = nil
					ledgers = nil
					assert.NoError(collected, auditDB.Where("request_id IN ?", requestIDs).Find(&attempts).Error)
					assert.NoError(collected, auditDB.Where("request_id IN ?", requestIDs).Find(&ledgers).Error)
					assert.Len(collected, attempts, repetitions)
					assert.Len(collected, ledgers, repetitions)
				}, 15*time.Second, 50*time.Millisecond)
				for _, attempt := range attempts {
					assert.Equal(t, model.SupplierAttemptStatusSucceeded, attempt.Status)
					assert.EqualValues(t, 2, attempt.PromptTokens)
					assert.EqualValues(t, 2, attempt.CompletionTokens)
				}
				for _, ledger := range ledgers {
					assert.Equal(t, model.BillingLedgerStatusSettled, ledger.Status)
					assert.EqualValues(t, 4, ledger.ActualQuota)
					expectedByUser[ledger.UserId] += ledger.ActualQuota
					expectedByToken[ledger.TokenId] += ledger.ActualQuota
				}
				_, err = model.DeliverBillingLogOutbox(repetitions)
				require.NoError(t, err)
				var consumeLogs []model.Log
				require.Eventually(t, func() bool {
					consumeLogs = nil
					return auditDB.Where("type = ? AND request_id IN ?", model.LogTypeConsume, requestIDs).Find(&consumeLogs).Error == nil && len(consumeLogs) == repetitions
				}, 10*time.Second, 50*time.Millisecond)
				for _, log := range consumeLogs {
					assert.Equal(t, 4, log.Quota)
				}
				var pendingOutbox int64
				require.NoError(t, auditDB.Model(&model.BillingLogOutbox{}).Where("request_id IN ? AND status = ?", requestIDs, model.BillingLogOutboxStatusPending).Count(&pendingOutbox).Error)
				assert.Zero(t, pendingOutbox)

				var recovered gatewayProcessResourceSnapshot
				var recoveredPools gatewayDependencyPoolSnapshot
				require.Eventually(t, func() bool {
					var sampleErr error
					recovered, sampleErr = readGatewayProcessResources(gateway.Process.Pid)
					if sampleErr != nil {
						return false
					}
					recoveredPools, sampleErr = poolSampler(t.Context())
					return sampleErr == nil && recovered.FDs <= resources.Baseline.FDs+2*concurrency &&
						recovered.TCPConnections <= resources.Baseline.TCPConnections+2*concurrency
				}, 10*time.Second, 50*time.Millisecond)
				require.NotNil(t, resources.PoolBaseline.Database)
				require.NotNil(t, recoveredPools.Database)
				assert.Zero(t, recoveredPools.Database.InUse)
				assert.Equal(t, resources.PoolBaseline.Database.WaitCount, recoveredPools.Database.WaitCount)
				assert.Equal(t, resources.PoolBaseline.Database.WaitDurationMS, recoveredPools.Database.WaitDurationMS)
				assert.LessOrEqual(t, recoveredPools.Memory.NumGoroutine, resources.PoolPeak.Memory.NumGoroutine+concurrency)
				require.NotNil(t, resources.PoolBaseline.VirtualCacheRedis)
				require.NotNil(t, recoveredPools.VirtualCacheRedis)
				assert.Equal(t, resources.PoolBaseline.VirtualCacheRedis.Timeouts, recoveredPools.VirtualCacheRedis.Timeouts)
				t.Logf("synthetic soak %s resources: elapsed=%s throughput=%.2f req/s cpu_peak=%.2f%% rss=%d/%d/%d fd=%d/%d/%d tcp=%d/%d/%d goroutines=%d/%d/%d db_in_use=%d/%d/%d",
					workload.name, resources.Elapsed, float64(repetitions)/resources.Elapsed.Seconds(), resources.Peak.CPUPercent,
					resources.Baseline.RSSBytes, resources.Peak.RSSBytes, recovered.RSSBytes,
					resources.Baseline.FDs, resources.Peak.FDs, recovered.FDs,
					resources.Baseline.TCPConnections, resources.Peak.TCPConnections, recovered.TCPConnections,
					resources.PoolBaseline.Memory.NumGoroutine, resources.PoolPeak.Memory.NumGoroutine, recoveredPools.Memory.NumGoroutine,
					resources.PoolBaseline.Database.InUse, resources.PoolPeak.Database.InUse, recoveredPools.Database.InUse)
			})
		}
		for tokenID, beforeQuota := range beforeTokenQuota {
			var token model.Token
			require.NoError(t, auditDB.First(&token, tokenID).Error)
			assert.EqualValues(t, expectedByToken[tokenID], int64(beforeQuota-token.RemainQuota))
		}
		for userID, beforeQuota := range beforeUserQuota {
			var user model.User
			require.NoError(t, auditDB.First(&user, userID).Error)
			assert.EqualValues(t, expectedByUser[userID], int64(beforeQuota-user.Quota))
		}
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

	t.Run("auto ingress publishes canonical snapshot for responses continuation", func(t *testing.T) {
		for _, test := range []struct {
			name        string
			origin      string
			path        string
			requestBody string
		}{
			{
				name:   "anthropic messages",
				origin: "messages",
				path:   "/v1/messages",
				requestBody: `{"model":"auto-public","max_tokens":64,"messages":[` +
					`{"role":"user","content":"layer-a-messages-user"}]}`,
			},
			{
				name:   "openai chat",
				origin: "chat",
				path:   "/v1/chat/completions",
				requestBody: `{"model":"auto-public","max_tokens":64,"messages":[` +
					`{"role":"user","content":"layer-a-chat-user"}]}`,
			},
			{
				name:        "openai responses",
				origin:      "responses",
				path:        "/v1/responses",
				requestBody: `{"model":"auto-public","max_output_tokens":64,"input":"layer-a-responses-user"}`,
			},
		} {
			t.Run(test.name, func(t *testing.T) {
				before := len(upstream.Requests())
				firstBody, firstStatus := gatewayJSON(t, client, gatewayURL+test.path, test.requestBody, "")
				require.Equal(t, http.StatusOK, firstStatus, firstBody)
				firstID := jsonStringField(t, firstBody, "id")
				require.NotEmpty(t, firstID)
				assert.NotContains(t, firstID, "provider-layer-a")
				assert.Equal(t, "auto-public", jsonStringField(t, firstBody, "model"))
				assert.Contains(t, firstBody, "layer-a-"+test.origin+"-assistant")

				turnOneRequests := gatewayLayerACandidateRequests(upstream.Requests()[before:], "layer-a-"+test.origin+"-user")
				require.Len(t, turnOneRequests, 1)

				delta := "layer-a-" + test.origin + "-delta"
				continuationRequest := fmt.Sprintf(
					`{"model":"auto-public","max_output_tokens":64,"previous_response_id":%q,"input":%q}`,
					firstID, delta,
				)
				continuationBody, continuationStatus := gatewayJSON(
					t, client, gatewayURL+"/v1/responses", continuationRequest, "",
				)
				require.Equal(t, http.StatusOK, continuationStatus, continuationBody)
				continuationID := jsonStringField(t, continuationBody, "id")
				require.NotEmpty(t, continuationID)
				assert.NotEqual(t, firstID, continuationID)
				assert.NotContains(t, continuationID, "provider-layer-a")
				assert.Equal(t, "auto-public", jsonStringField(t, continuationBody, "model"))
				assert.Contains(t, continuationBody, "layer-a-"+test.origin+"-history-ok")

				turnTwoRequests := gatewayLayerACandidateRequests(upstream.Requests()[before:], delta)
				require.Len(t, turnTwoRequests, 1)
				projected := turnTwoRequests[0].Body
				assert.NotContains(t, projected, firstID)
				assert.NotContains(t, projected, "provider-layer-a")
			})
		}
	})

	t.Run("explicit auto thinking profiles across ingress protocols", func(t *testing.T) {
		tests := []struct {
			name           string
			path           string
			requestBody    string
			expectedEffort string
			upstreamAuth   string
			upstreamPath   string
		}{
			{
				name: "anthropic disabled", path: "/v1/messages",
				requestBody:  `{"model":"auto-public","max_tokens":2048,"thinking":{"type":"disabled"},"messages":[{"role":"user","content":"profile projection"}]}`,
				upstreamAuth: "claude-upstream-key", upstreamPath: "/v1/messages",
			},
			{
				name: "anthropic low", path: "/v1/messages", expectedEffort: "low",
				requestBody:  `{"model":"auto-public","max_tokens":2048,"thinking":{"type":"enabled","budget_tokens":1024},"output_config":{"effort":"low"},"messages":[{"role":"user","content":"profile projection"}]}`,
				upstreamAuth: "claude-upstream-key", upstreamPath: "/v1/messages",
			},
			{
				name: "anthropic high", path: "/v1/messages", expectedEffort: "high",
				requestBody:  `{"model":"auto-public","max_tokens":2048,"thinking":{"type":"enabled","budget_tokens":1024},"output_config":{"effort":"high"},"messages":[{"role":"user","content":"profile projection"}]}`,
				upstreamAuth: "claude-upstream-key", upstreamPath: "/v1/messages",
			},
			{
				name: "chat disabled", path: "/v1/chat/completions",
				requestBody:  `{"model":"auto-public","reasoning_effort":"none","messages":[{"role":"user","content":"profile projection"}]}`,
				upstreamAuth: "Bearer auto-upstream-key", upstreamPath: "/v1/chat/completions",
			},
			{
				name: "chat low", path: "/v1/chat/completions", expectedEffort: "low",
				requestBody:  `{"model":"auto-public","reasoning_effort":"low","messages":[{"role":"user","content":"profile projection"}]}`,
				upstreamAuth: "Bearer auto-upstream-key", upstreamPath: "/v1/chat/completions",
			},
			{
				name: "chat high", path: "/v1/chat/completions", expectedEffort: "high",
				requestBody:  `{"model":"auto-public","reasoning_effort":"high","messages":[{"role":"user","content":"profile projection"}]}`,
				upstreamAuth: "Bearer auto-upstream-key", upstreamPath: "/v1/chat/completions",
			},
			{
				name: "responses disabled", path: "/v1/responses",
				requestBody:  `{"model":"auto-public","reasoning":{"effort":"none"},"input":"profile projection"}`,
				upstreamAuth: "Bearer auto-upstream-key", upstreamPath: "/v1/responses",
			},
			{
				name: "responses low", path: "/v1/responses", expectedEffort: "low",
				requestBody:  `{"model":"auto-public","reasoning":{"effort":"low"},"input":"profile projection"}`,
				upstreamAuth: "Bearer auto-upstream-key", upstreamPath: "/v1/responses",
			},
			{
				name: "responses high", path: "/v1/responses", expectedEffort: "high",
				requestBody:  `{"model":"auto-public","reasoning":{"effort":"high"},"input":"profile projection"}`,
				upstreamAuth: "Bearer auto-upstream-key", upstreamPath: "/v1/responses",
			},
		}
		for _, test := range tests {
			t.Run(test.name, func(t *testing.T) {
				before := len(gatewayRequestsWithAuth(upstream.Requests(), test.upstreamAuth))
				body, status := gatewayJSON(t, client, gatewayURL+test.path, test.requestBody, "")
				require.Equal(t, http.StatusOK, status, body)
				assert.Contains(t, body, "auto-public")
				assert.NotContains(t, body, "auto-physical")
				assert.NotContains(t, body, "claude-fixed")
				physicalRequests := gatewayRequestsWithAuth(upstream.Requests(), test.upstreamAuth)
				require.Len(t, physicalRequests, before+1)
				projected := physicalRequests[len(physicalRequests)-1]
				assert.Equal(t, test.upstreamPath, projected.Path)
				switch test.upstreamPath {
				case "/v1/messages":
					assert.Contains(t, projected.Body, `"model":"claude-fixed"`)
					if test.expectedEffort == "" {
						assert.Contains(t, projected.Body, `"thinking":{"type":"disabled"}`)
						assert.NotContains(t, projected.Body, `"output_config"`)
					} else {
						assert.Contains(t, projected.Body, `"thinking":{"type":"adaptive"`)
						assert.Contains(t, projected.Body, `"output_config":{"effort":"`+test.expectedEffort+`"}`)
					}
				case "/v1/chat/completions":
					assert.Contains(t, projected.Body, `"model":"auto-physical"`)
					effort := test.expectedEffort
					if effort == "" {
						effort = "none"
					}
					assert.Contains(t, projected.Body, `"reasoning_effort":"`+effort+`"`)
				case "/v1/responses":
					assert.Contains(t, projected.Body, `"model":"auto-physical"`)
					if test.expectedEffort == "" {
						assert.Contains(t, projected.Body, `"reasoning":{}`)
					} else {
						assert.Contains(t, projected.Body, `"reasoning":{"effort":"`+test.expectedEffort+`"}`)
					}
				}
			})
		}
	})

	t.Run("parallel tool calls continue through gateway process", func(t *testing.T) {
		before := len(gatewayRequestsWithAuth(upstream.Requests(), "Bearer auto-upstream-key"))
		firstBody, firstStatus := gatewayJSON(t, client, gatewayURL+"/v1/chat/completions", `{"model":"auto-public","parallel_tool_calls":true,"tools":[{"type":"function","function":{"name":"lookup_alpha","parameters":{"type":"object","properties":{}}}},{"type":"function","function":{"name":"lookup_beta","parameters":{"type":"object","properties":{}}}}],"messages":[{"role":"user","content":"parallel lookup"}]}`, "")
		require.Equal(t, http.StatusOK, firstStatus, firstBody)
		assert.Contains(t, firstBody, `"model":"auto-public"`)
		assert.Contains(t, firstBody, `"id":"parallel-call-1"`)
		assert.Contains(t, firstBody, `"id":"parallel-call-2"`)
		assert.Contains(t, firstBody, `"finish_reason":"tool_calls"`)

		secondBody, secondStatus := gatewayJSON(t, client, gatewayURL+"/v1/chat/completions", `{"model":"auto-public","messages":[{"role":"user","content":"parallel lookup"},{"role":"assistant","tool_calls":[{"id":"parallel-call-1","type":"function","function":{"name":"lookup_alpha","arguments":"{}"}},{"id":"parallel-call-2","type":"function","function":{"name":"lookup_beta","arguments":"{}"}}]},{"role":"tool","tool_call_id":"parallel-call-1","content":"alpha done"},{"role":"tool","tool_call_id":"parallel-call-2","content":"beta done"}]}`, "")
		require.Equal(t, http.StatusOK, secondStatus, secondBody)
		assert.Contains(t, secondBody, `"model":"auto-public"`)
		assert.Contains(t, secondBody, "parallel tool result")

		physicalRequests := gatewayRequestsWithAuth(upstream.Requests(), "Bearer auto-upstream-key")
		require.Len(t, physicalRequests, before+2)
		assert.Equal(t, "/v1/chat/completions", physicalRequests[before].Path)
		assert.Contains(t, physicalRequests[before].Body, `"parallel_tool_calls":true`)
		continuation := physicalRequests[before+1].Body
		assert.Contains(t, continuation, `"role":"tool"`)
		assert.Contains(t, continuation, `"tool_call_id":"parallel-call-1"`)
		assert.Contains(t, continuation, `"tool_call_id":"parallel-call-2"`)
		assert.Contains(t, continuation, "alpha done")
		assert.Contains(t, continuation, "beta done")
	})

	t.Run("virtual contract preserves large protocol envelopes", func(t *testing.T) {
		longInput := strings.Repeat("large-context-segment ", 3_200) + "large-context-tail"
		for _, test := range []struct {
			name        string
			path        string
			requestBody string
			outputField string
		}{
			{
				name:        "anthropic messages",
				path:        "/v1/messages",
				requestBody: fmt.Sprintf(`{"model":"auto-public","max_tokens":32000,"messages":[{"role":"user","content":%q}]}`, longInput),
				outputField: `"max_tokens":32000`,
			},
			{
				name:        "openai chat",
				path:        "/v1/chat/completions",
				requestBody: fmt.Sprintf(`{"model":"auto-public","max_tokens":131072,"messages":[{"role":"user","content":%q}]}`, longInput),
				outputField: `"max_tokens":131072`,
			},
			{
				name: "openai chat tool result",
				path: "/v1/chat/completions",
				requestBody: fmt.Sprintf(`{"model":"auto-public","max_tokens":32000,"messages":[`+
					`{"role":"user","content":"call lookup"},`+
					`{"role":"assistant","tool_calls":[{"id":"tool-call-large","type":"function","function":{"name":"lookup","arguments":"{}"}}]},`+
					`{"role":"tool","tool_call_id":"tool-call-large","content":%q}]}`, longInput),
				outputField: `"max_tokens":32000`,
			},
			{
				name:        "openai responses",
				path:        "/v1/responses",
				requestBody: fmt.Sprintf(`{"model":"auto-public","max_output_tokens":131072,"input":%q}`, longInput),
				outputField: `"max_output_tokens":131072`,
			},
		} {
			t.Run(test.name, func(t *testing.T) {
				before := len(upstream.Requests())
				body, status := gatewayJSON(t, client, gatewayURL+test.path, test.requestBody, "")
				require.Equal(t, http.StatusOK, status, body)
				requests := upstream.Requests()
				require.Greater(t, len(requests), before)
				projected := requests[len(requests)-1].Body
				assert.Contains(t, projected, "large-context-tail")
				assert.Contains(t, projected, test.outputField)
				assert.NotContains(t, projected, `"max_tokens":8192`)
			})
		}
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
	loadTarget    int
	loadActive    int
	loadMaxActive int
	loadRelease   chan struct{}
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

func (u *gatewayMatrixUpstream) SetLoadBarrier(target int) {
	u.mu.Lock()
	u.loadTarget = target
	u.loadActive = 0
	u.loadMaxActive = 0
	u.loadRelease = make(chan struct{})
	u.mu.Unlock()
}

func (u *gatewayMatrixUpstream) DisableLoadBarrier() {
	u.mu.Lock()
	u.loadTarget = 0
	u.loadRelease = nil
	u.mu.Unlock()
}

func (u *gatewayMatrixUpstream) LoadMaxActive() int {
	u.mu.Lock()
	defer u.mu.Unlock()
	return u.loadMaxActive
}

func (u *gatewayMatrixUpstream) waitAtLoadBarrier(ctx context.Context) func() {
	u.mu.Lock()
	if u.loadTarget == 0 {
		u.mu.Unlock()
		return func() {}
	}
	u.loadActive++
	u.loadMaxActive = max(u.loadMaxActive, u.loadActive)
	release := u.loadRelease
	if u.loadActive == u.loadTarget {
		close(release)
	}
	u.mu.Unlock()
	select {
	case <-release:
	case <-ctx.Done():
	}
	return func() {
		u.mu.Lock()
		u.loadActive--
		u.mu.Unlock()
	}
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
	if auth == "" {
		auth = r.Header.Get("x-api-key")
	}
	selectionOnly := r.Header.Get("X-New-API-Auto-Selection-Only") == "v1"
	u.mu.Lock()
	u.requests = append(u.requests, gatewayUpstreamRequest{Path: r.URL.Path, Body: body, Auth: auth, SelectionOnly: selectionOnly})
	fallbackMode := u.fallbackMode
	compactMode := u.compactMode
	u.mu.Unlock()

	if selectionOnly {
		allowed := strings.Split(r.Header.Get("X-New-API-Auto-Allowed-Models"), ",")
		candidates := make([]map[string]any, 0, len(allowed))
		allowedCandidates := make(map[string]struct{}, len(allowed))
		for _, candidate := range allowed {
			candidate = strings.TrimSpace(candidate)
			if candidate != "" {
				candidates = append(candidates, map[string]any{"model": candidate, "score": float64(len(allowed) - len(candidates) - 1)})
				allowedCandidates[candidate] = struct{}{}
			}
		}
		if len(candidates) == 0 {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		selected := r.Header.Get("X-New-API-Auto-Preferred-Model")
		if _, fallbackFixture := allowedCandidates["secondary"]; fallbackFixture {
			selected = "primary"
			for index := range candidates {
				if candidates[index]["model"] == selected {
					candidates[0], candidates[index] = candidates[index], candidates[0]
					break
				}
			}
		}
		if _, ok := allowedCandidates[selected]; !ok {
			selected = candidates[0]["model"].(string)
		}
		for index := range candidates {
			candidates[index]["score"] = float64(len(candidates) - index - 1)
		}
		response, err := common.Marshal(map[string]any{"version": "v1", "selected_model": selected, "candidates": candidates})
		if err != nil {
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("X-Vsr-Selection-Only", "v1")
		w.Header().Set("X-Vsr-Selected-Model", selected)
		_, _ = w.Write(response)
		return
	}

	if r.URL.Path == "/v1/chat/completions" && auth == "Bearer fallback-primary-key" {
		leaveBarrier := u.waitAtLoadBarrier(r.Context())
		defer leaveBarrier()
		switch fallbackMode {
		case "429":
			w.WriteHeader(http.StatusTooManyRequests)
			_, _ = io.WriteString(w, `{"error":{"message":"primary rate limited"}}`)
			return
		case "502":
			w.WriteHeader(http.StatusBadGateway)
			_, _ = io.WriteString(w, `{"error":{"message":"primary unavailable"}}`)
			return
		case "empty-200":
			return
		case "malformed-json-200":
			w.Header().Set("Content-Type", "application/json")
			_, _ = io.WriteString(w, `{"id":`)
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

func gatewayLayerACandidateRequests(requests []gatewayUpstreamRequest, marker string) []gatewayUpstreamRequest {
	filtered := make([]gatewayUpstreamRequest, 0, 1)
	for _, request := range requests {
		if !request.SelectionOnly && strings.Contains(request.Body, marker) {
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

func gatewayRequestsWithAuth(requests []gatewayUpstreamRequest, auth string) []gatewayUpstreamRequest {
	filtered := make([]gatewayUpstreamRequest, 0, len(requests))
	for _, request := range requests {
		if request.Auth == auth {
			filtered = append(filtered, request)
		}
	}
	return filtered
}

type gatewayFaultEndpoints struct {
	refused       string
	tls           string
	reset         string
	timeout       string
	routerTimeout string
}

func serveGatewayResetConnections(listener net.Listener) {
	for {
		connection, err := listener.Accept()
		if err != nil {
			return
		}
		if tcpConnection, ok := connection.(*net.TCPConn); ok {
			_ = tcpConnection.SetLinger(0)
		}
		_ = connection.Close()
	}
}

func seedGatewayMatrixDatabase(t *testing.T, dbPath, baseURL string, faultEndpoints gatewayFaultEndpoints) {
	t.Helper()
	db, err := gorm.Open(sqlite.Open(dbPath), &gorm.Config{})
	require.NoError(t, err)
	originalDB := model.DB
	originalLogDB := model.LOG_DB
	model.DB = db
	model.LOG_DB = db
	t.Cleanup(func() {
		model.DB = originalDB
		model.LOG_DB = originalLogDB
		sqlDB, dbErr := db.DB()
		if dbErr == nil {
			_ = sqlDB.Close()
		}
	})

	rootAccessToken := "gateway-performance-root-token"
	user := model.User{Username: "gateway-matrix", Password: "unused-password", DisplayName: "gateway-matrix", Status: common.UserStatusEnabled, Role: common.RoleRootUser, Group: "default", AffCode: "gateway-matrix", Quota: 1_000_000_000, AccessToken: &rootAccessToken}
	require.NoError(t, db.Create(&user).Error)
	token := model.Token{UserId: user.Id, Key: "gatewaymatrixtoken", Name: "gateway-matrix", Status: common.TokenStatusEnabled, ExpiredTime: -1, RemainQuota: 1_000_000_000, Group: "default"}
	require.NoError(t, db.Create(&token).Error)
	for index := 1; index <= 3; index++ {
		tenantName := fmt.Sprintf("gateway-tenant-%d", index)
		tenant := model.User{Username: tenantName, Password: "unused-password", DisplayName: tenantName, Status: common.UserStatusEnabled, Group: "default", AffCode: tenantName, Quota: 1_000_000_000}
		require.NoError(t, db.Create(&tenant).Error)
		tenantToken := model.Token{UserId: tenant.Id, Key: fmt.Sprintf("gatewaytenant%dtoken", index), Name: tenantName, Status: common.TokenStatusEnabled, ExpiredTime: -1, RemainQuota: 1_000_000_000, Group: "default"}
		require.NoError(t, db.Create(&tenantToken).Error)
	}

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
		{Id: 1010, Type: constant.ChannelTypeOpenAI, Key: "refused-primary-key", Status: common.ChannelStatusEnabled, Name: "refused-primary", BaseURL: &faultEndpoints.refused, Models: "refused-fault-model", Group: "default", Priority: &priorityHigh, Weight: &weight},
		{Id: 1011, Type: constant.ChannelTypeOpenAI, Key: "tls-primary-key", Status: common.ChannelStatusEnabled, Name: "tls-primary", BaseURL: &faultEndpoints.tls, Models: "tls-fault-model", Group: "default", Priority: &priorityHigh, Weight: &weight},
		{Id: 1012, Type: constant.ChannelTypeOpenAI, Key: "reset-primary-key", Status: common.ChannelStatusEnabled, Name: "reset-primary", BaseURL: &faultEndpoints.reset, Models: "reset-fault-model", Group: "default", Priority: &priorityHigh, Weight: &weight},
		{Id: 1013, Type: constant.ChannelTypeOpenAI, Key: "timeout-primary-key", Status: common.ChannelStatusEnabled, Name: "timeout-primary", BaseURL: &faultEndpoints.timeout, Models: "timeout-fault-model", Group: "default", Priority: &priorityHigh, Weight: &weight},
		{Id: 1014, Type: constant.ChannelTypeOpenAI, Key: "router-timeout-key", Status: common.ChannelStatusEnabled, Name: "router-timeout", BaseURL: &faultEndpoints.routerTimeout, Models: "router-timeout-model", Group: "default", Priority: &priorityHigh, Weight: &weight},
	}
	require.NoError(t, db.Create(&channels).Error)
	for _, channel := range channels {
		require.NoError(t, channel.AddAbilities(db))
	}

	capabilities := model.JSONValue(`{"context_window_tokens":262144,"max_output_tokens":131072,"protocols":["openai-chat","openai-responses","anthropic-messages"],"thinking_modes":["disabled","enabled"],"effort_levels":["low","high"],"tools":true,"parallel_tools":true,"structured_output":true,"reasoning":true,"streaming":true,"cache_read":true,"cache_write_5m":true,"cache_write_1h":true}`)
	models := []model.Model{
		{ModelName: "claude-fixed", NameRule: model.NameRuleExact, Capabilities: capabilities, Status: 1},
		{ModelName: "gpt-fixed-chat", NameRule: model.NameRuleExact, Capabilities: capabilities, Status: 1},
		{ModelName: "gpt-fixed-responses", NameRule: model.NameRuleExact, Capabilities: capabilities, Status: 1},
		{ModelName: "auto-physical", NameRule: model.NameRuleExact, Capabilities: capabilities, Status: 1},
		{ModelName: "auto-public", NameRule: model.NameRuleExact, Capabilities: capabilities, Status: 1},
		{ModelName: "auto-fallback-public", NameRule: model.NameRuleExact, Capabilities: capabilities, Status: 1},
		{ModelName: "auto-router-off-public", NameRule: model.NameRuleExact, Capabilities: capabilities, Status: 1},
		{ModelName: "auto-router-timeout-public", NameRule: model.NameRuleExact, Capabilities: capabilities, Status: 1},
		{ModelName: "fallback-router", NameRule: model.NameRuleExact, Capabilities: capabilities, Status: 1},
		{ModelName: "fallback-model", NameRule: model.NameRuleExact, Capabilities: capabilities, Status: 1},
		{ModelName: "refused-fault-model", NameRule: model.NameRuleExact, Capabilities: capabilities, Status: 1},
		{ModelName: "tls-fault-model", NameRule: model.NameRuleExact, Capabilities: capabilities, Status: 1},
		{ModelName: "reset-fault-model", NameRule: model.NameRuleExact, Capabilities: capabilities, Status: 1},
		{ModelName: "timeout-fault-model", NameRule: model.NameRuleExact, Capabilities: capabilities, Status: 1},
		{ModelName: "router-timeout-model", NameRule: model.NameRuleExact, Capabilities: capabilities, Status: 1},
		{ModelName: "auto-refused-public", NameRule: model.NameRuleExact, Capabilities: capabilities, Status: 1},
		{ModelName: "auto-tls-public", NameRule: model.NameRuleExact, Capabilities: capabilities, Status: 1},
		{ModelName: "auto-reset-public", NameRule: model.NameRuleExact, Capabilities: capabilities, Status: 1},
		{ModelName: "auto-timeout-public", NameRule: model.NameRuleExact, Capabilities: capabilities, Status: 1},
	}
	require.NoError(t, db.Create(&models).Error)

	autoCandidate := dto.AutoChannelCandidate{ID: "primary", ChannelID: 1004, Model: "auto-physical", TargetProtocol: dto.AutoTargetResponses, ZeroDataRetention: true}
	autoClaudeCandidate := dto.AutoChannelCandidate{ID: "claude", ChannelID: 1001, Model: "claude-fixed", TargetProtocol: dto.AutoTargetClaude, ZeroDataRetention: true}
	contract := &dto.AutoVirtualModelContract{
		IngressProtocols: []string{dto.AutoTargetOpenAIChat, dto.AutoTargetResponses, dto.AutoTargetClaude}, ContextWindowTokens: 262_144, MaxOutputTokens: 131_072,
		ThinkingModes: []string{dto.AutoThinkingModeDisabled, dto.AutoThinkingModeEnabled}, EffortLevels: []string{"low", "high"},
		DefaultThinkingMode: dto.AutoThinkingModeDisabled, DefaultEffort: "high",
		SupportsTools: true, SupportsParallelTools: true, SupportsStructured: true, SupportsStreaming: true,
		SupportsCacheRead: true, SupportsCacheWrite5m: true, SupportsCacheWrite1h: true,
	}
	auto := model.Channel{Id: 1007, Type: constant.ChannelTypeAuto, Status: common.ChannelStatusEnabled, Name: "auto-public", Models: "auto-public", Group: "default"}
	auto.SetOtherSettings(dto.ChannelOtherSettings{Auto: &dto.AutoChannelConfig{
		DefaultCandidate: "primary", Contract: contract,
		Candidates: []dto.AutoChannelCandidate{autoCandidate, autoClaudeCandidate},
		Router:     &dto.AutoRouterTarget{ChannelID: 1008, Model: "fallback-router", TargetProtocol: dto.AutoTargetOpenAIChat},
	}})
	require.NoError(t, db.Create(&auto).Error)
	require.NoError(t, auto.AddAbilities(db))
	seedGatewayAutoEvidence(t, db, autoCandidate)
	seedGatewayAutoEvidence(t, db, autoClaudeCandidate)

	fallbackContract := &dto.AutoVirtualModelContract{
		IngressProtocols: []string{dto.AutoTargetOpenAIChat}, ContextWindowTokens: 262_144, MaxOutputTokens: 131_072,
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

	routerOffAuto := model.Channel{Id: 1030, Type: constant.ChannelTypeAuto, Status: common.ChannelStatusEnabled, Name: "auto-router-off-public", Models: "auto-router-off-public", Group: "default"}
	routerOffAuto.SetOtherSettings(dto.ChannelOtherSettings{Auto: &dto.AutoChannelConfig{
		DefaultCandidate: "primary", Contract: fallbackContract, Candidates: []dto.AutoChannelCandidate{fallbackPrimary},
	}})
	require.NoError(t, db.Create(&routerOffAuto).Error)
	require.NoError(t, routerOffAuto.AddAbilities(db))
	routerTimeoutAuto := model.Channel{Id: 1031, Type: constant.ChannelTypeAuto, Status: common.ChannelStatusEnabled, Name: "auto-router-timeout-public", Models: "auto-router-timeout-public", Group: "default"}
	routerTimeoutAuto.SetOtherSettings(dto.ChannelOtherSettings{Auto: &dto.AutoChannelConfig{
		DefaultCandidate: "primary", Contract: fallbackContract, Candidates: []dto.AutoChannelCandidate{fallbackPrimary, fallbackSecondary},
		Router: &dto.AutoRouterTarget{ChannelID: 1014, Model: "router-timeout-model", TargetProtocol: dto.AutoTargetOpenAIChat},
	}})
	require.NoError(t, db.Create(&routerTimeoutAuto).Error)
	require.NoError(t, routerTimeoutAuto.AddAbilities(db))

	transportFaults := []struct {
		channelID     int
		physicalModel string
		virtualID     int
		virtualModel  string
	}{
		{channelID: 1010, physicalModel: "refused-fault-model", virtualID: 1020, virtualModel: "auto-refused-public"},
		{channelID: 1011, physicalModel: "tls-fault-model", virtualID: 1021, virtualModel: "auto-tls-public"},
		{channelID: 1012, physicalModel: "reset-fault-model", virtualID: 1022, virtualModel: "auto-reset-public"},
		{channelID: 1013, physicalModel: "timeout-fault-model", virtualID: 1023, virtualModel: "auto-timeout-public"},
	}
	for _, fault := range transportFaults {
		primary := dto.AutoChannelCandidate{ID: "primary", ChannelID: fault.channelID, Model: fault.physicalModel, TargetProtocol: dto.AutoTargetOpenAIChat, ZeroDataRetention: true}
		faultAuto := model.Channel{Id: fault.virtualID, Type: constant.ChannelTypeAuto, Status: common.ChannelStatusEnabled, Name: fault.virtualModel, Models: fault.virtualModel, Group: "default"}
		faultAuto.SetOtherSettings(dto.ChannelOtherSettings{Auto: &dto.AutoChannelConfig{
			DefaultCandidate: "primary", Contract: fallbackContract, Candidates: []dto.AutoChannelCandidate{primary, fallbackSecondary},
			Router: &dto.AutoRouterTarget{ChannelID: 1008, Model: "fallback-router", TargetProtocol: dto.AutoTargetOpenAIChat},
		}})
		require.NoError(t, db.Create(&faultAuto).Error)
		require.NoError(t, faultAuto.AddAbilities(db))
		seedGatewayAutoEvidence(t, db, primary)
	}
	require.NoError(t, db.Create(&[]model.Option{
		{Key: "RetryTimes", Value: "1"},
		{Key: "performance_setting.monitor_enabled", Value: "false"},
		{Key: "ModelRatio", Value: `{"claude-fixed":1,"gpt-fixed-chat":1,"gpt-fixed-responses":1,"auto-public":1,"auto-physical":1,"auto-fallback-public":1,"auto-router-off-public":1,"auto-router-timeout-public":1,"fallback-router":1,"fallback-model":1,"refused-fault-model":1,"tls-fault-model":1,"reset-fault-model":1,"timeout-fault-model":1,"router-timeout-model":1,"auto-refused-public":1,"auto-tls-public":1,"auto-reset-public":1,"auto-timeout-public":1}`},
		{Key: "CompletionRatio", Value: `{"claude-fixed":1,"gpt-fixed-chat":1,"gpt-fixed-responses":1,"auto-public":1,"auto-physical":1,"auto-fallback-public":1,"auto-router-off-public":1,"auto-router-timeout-public":1,"fallback-router":1,"fallback-model":1,"refused-fault-model":1,"tls-fault-model":1,"reset-fault-model":1,"timeout-fault-model":1,"router-timeout-model":1,"auto-refused-public":1,"auto-tls-public":1,"auto-reset-public":1,"auto-timeout-public":1}`},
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

func gatewayRequest(ctx context.Context, client *http.Client, url, body, token string) gatewayHTTPResult {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewBufferString(body))
	if err != nil {
		return gatewayHTTPResult{err: err}
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "application/json")
	resp, err := client.Do(req)
	if err != nil {
		return gatewayHTTPResult{err: err}
	}
	defer resp.Body.Close()
	responseBody, err := io.ReadAll(resp.Body)
	return gatewayHTTPResult{body: string(responseBody), status: resp.StatusCode, err: err}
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

type gatewayProcessResourceSnapshot struct {
	CPUPercent     float64
	RSSBytes       uint64
	FDs            int32
	FDsEstimated   bool
	TCPConnections int
}

type gatewayProcessResourceSummary struct {
	Baseline     gatewayProcessResourceSnapshot
	Peak         gatewayProcessResourceSnapshot
	PoolBaseline gatewayDependencyPoolSnapshot
	PoolPeak     gatewayDependencyPoolSnapshot
	Elapsed      time.Duration
	Samples      int
}

type gatewayProcessSamplingResult struct {
	peak     gatewayProcessResourceSnapshot
	poolPeak gatewayDependencyPoolSnapshot
	samples  int
	err      error
}

type gatewayDatabasePoolSnapshot struct {
	InUse          int   `json:"in_use"`
	WaitCount      int64 `json:"wait_count"`
	WaitDurationMS int64 `json:"wait_duration_ms"`
}

type gatewayRedisPoolSnapshot struct {
	Timeouts         uint32 `json:"timeouts"`
	TotalConnections uint32 `json:"total_connections"`
}

type gatewayDependencyPoolSnapshot struct {
	Database          *gatewayDatabasePoolSnapshot `json:"database_pool_stats"`
	Redis             *gatewayRedisPoolSnapshot    `json:"redis_pool_stats"`
	VirtualCacheRedis *gatewayRedisPoolSnapshot    `json:"virtual_cache_pool_stats"`
	Memory            struct {
		NumGoroutine int `json:"num_goroutine"`
	} `json:"memory_stats"`
}

func readGatewayDependencyPoolStats(ctx context.Context, client *http.Client, baseURL, accessToken string) (gatewayDependencyPoolSnapshot, error) {
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, baseURL+"/api/performance/stats", nil)
	if err != nil {
		return gatewayDependencyPoolSnapshot{}, err
	}
	request.Header.Set("Authorization", "Bearer "+accessToken)
	response, err := client.Do(request)
	if err != nil {
		return gatewayDependencyPoolSnapshot{}, err
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(response.Body)
		return gatewayDependencyPoolSnapshot{}, fmt.Errorf("read dependency pools: status %d: %s", response.StatusCode, body)
	}
	var payload struct {
		Success bool                          `json:"success"`
		Data    gatewayDependencyPoolSnapshot `json:"data"`
	}
	if err := common.DecodeJson(response.Body, &payload); err != nil {
		return gatewayDependencyPoolSnapshot{}, fmt.Errorf("decode dependency pools: %w", err)
	}
	if !payload.Success {
		return gatewayDependencyPoolSnapshot{}, errors.New("dependency pool endpoint reported failure")
	}
	return payload.Data, nil
}

func cloneGatewayDependencyPoolSnapshot(stats gatewayDependencyPoolSnapshot) gatewayDependencyPoolSnapshot {
	clone := gatewayDependencyPoolSnapshot{Memory: stats.Memory}
	if stats.Database != nil {
		value := *stats.Database
		clone.Database = &value
	}
	if stats.Redis != nil {
		value := *stats.Redis
		clone.Redis = &value
	}
	if stats.VirtualCacheRedis != nil {
		value := *stats.VirtualCacheRedis
		clone.VirtualCacheRedis = &value
	}
	return clone
}

func mergeGatewayDependencyPoolPeak(peak *gatewayDependencyPoolSnapshot, sample gatewayDependencyPoolSnapshot) {
	peak.Memory.NumGoroutine = max(peak.Memory.NumGoroutine, sample.Memory.NumGoroutine)
	if sample.Database != nil {
		if peak.Database == nil {
			value := *sample.Database
			peak.Database = &value
		} else {
			peak.Database.InUse = max(peak.Database.InUse, sample.Database.InUse)
			peak.Database.WaitCount = max(peak.Database.WaitCount, sample.Database.WaitCount)
			peak.Database.WaitDurationMS = max(peak.Database.WaitDurationMS, sample.Database.WaitDurationMS)
		}
	}
	if sample.Redis != nil {
		if peak.Redis == nil {
			value := *sample.Redis
			peak.Redis = &value
		} else {
			peak.Redis.Timeouts = max(peak.Redis.Timeouts, sample.Redis.Timeouts)
			peak.Redis.TotalConnections = max(peak.Redis.TotalConnections, sample.Redis.TotalConnections)
		}
	}
	if sample.VirtualCacheRedis != nil {
		if peak.VirtualCacheRedis == nil {
			value := *sample.VirtualCacheRedis
			peak.VirtualCacheRedis = &value
		} else {
			peak.VirtualCacheRedis.Timeouts = max(peak.VirtualCacheRedis.Timeouts, sample.VirtualCacheRedis.Timeouts)
			peak.VirtualCacheRedis.TotalConnections = max(peak.VirtualCacheRedis.TotalConnections, sample.VirtualCacheRedis.TotalConnections)
		}
	}
}

func readGatewayProcessResources(pid int) (gatewayProcessResourceSnapshot, error) {
	target, err := process.NewProcess(int32(pid))
	if err != nil {
		return gatewayProcessResourceSnapshot{}, fmt.Errorf("open gateway process: %w", err)
	}
	memory, err := target.MemoryInfo()
	if err != nil {
		return gatewayProcessResourceSnapshot{}, fmt.Errorf("read gateway memory: %w", err)
	}
	connections, connectionErr := target.ConnectionsMax(4096)
	connectionCount := len(connections)
	fds, fdErr := target.NumFDs()
	fdsEstimated := false
	if fdErr != nil || connectionErr != nil {
		lsofFDs, lsofConnections, lsofErr := gatewayLsofCounts(pid)
		if lsofErr != nil {
			return gatewayProcessResourceSnapshot{}, fmt.Errorf("estimate gateway descriptors and connections: %w", errors.Join(fdErr, connectionErr, lsofErr))
		}
		fds = lsofFDs
		connectionCount = lsofConnections
		fdsEstimated = true
	}
	cpuPercent, err := target.CPUPercent()
	if err != nil {
		return gatewayProcessResourceSnapshot{}, fmt.Errorf("read gateway cpu: %w", err)
	}
	return gatewayProcessResourceSnapshot{
		CPUPercent: cpuPercent, RSSBytes: memory.RSS, FDs: fds, FDsEstimated: fdsEstimated, TCPConnections: connectionCount,
	}, nil
}

func gatewayLsofCounts(pid int) (int32, int, error) {
	path, err := exec.LookPath("lsof")
	if err != nil {
		return 0, 0, err
	}
	output, err := exec.Command(path, "-nP", "-a", "-p", fmt.Sprint(pid)).Output()
	if err != nil {
		return 0, 0, err
	}
	lines := strings.Split(strings.TrimSpace(string(output)), "\n")
	if len(lines) < 2 {
		return 0, 0, errors.New("lsof returned no process descriptors")
	}
	tcpConnections := 0
	for _, line := range lines[1:] {
		if strings.Contains(line, " TCP ") {
			tcpConnections++
		}
	}
	return int32(len(lines) - 1), tcpConnections, nil
}

func runGatewayCommandWithResourceSampling(ctx context.Context, pid int, command *exec.Cmd, samplePools func(context.Context) (gatewayDependencyPoolSnapshot, error)) ([]byte, gatewayProcessResourceSummary, error) {
	baseline, err := readGatewayProcessResources(pid)
	if err != nil {
		return nil, gatewayProcessResourceSummary{}, err
	}
	poolBaseline, err := samplePools(ctx)
	if err != nil {
		return nil, gatewayProcessResourceSummary{}, err
	}
	sampleContext, cancel := context.WithCancel(ctx)
	result := make(chan gatewayProcessSamplingResult, 1)
	go func() {
		ticker := time.NewTicker(250 * time.Millisecond)
		defer ticker.Stop()
		peak := baseline
		poolPeak := cloneGatewayDependencyPoolSnapshot(poolBaseline)
		samples := 1
		for {
			select {
			case <-sampleContext.Done():
				result <- gatewayProcessSamplingResult{peak: peak, poolPeak: poolPeak, samples: samples}
				return
			case <-ticker.C:
				sample, sampleErr := readGatewayProcessResources(pid)
				if sampleErr != nil {
					result <- gatewayProcessSamplingResult{peak: peak, poolPeak: poolPeak, samples: samples, err: sampleErr}
					return
				}
				poolSample, sampleErr := samplePools(ctx)
				if sampleErr != nil {
					result <- gatewayProcessSamplingResult{peak: peak, poolPeak: poolPeak, samples: samples, err: sampleErr}
					return
				}
				samples++
				peak.CPUPercent = max(peak.CPUPercent, sample.CPUPercent)
				peak.RSSBytes = max(peak.RSSBytes, sample.RSSBytes)
				peak.FDs = max(peak.FDs, sample.FDs)
				peak.TCPConnections = max(peak.TCPConnections, sample.TCPConnections)
				mergeGatewayDependencyPoolPeak(&poolPeak, poolSample)
			}
		}
	}()
	started := time.Now()
	output, commandErr := command.CombinedOutput()
	elapsed := time.Since(started)
	cancel()
	sampled := <-result
	return output, gatewayProcessResourceSummary{
		Baseline: baseline, Peak: sampled.peak, PoolBaseline: poolBaseline, PoolPeak: sampled.poolPeak,
		Elapsed: elapsed, Samples: sampled.samples,
	}, errors.Join(commandErr, sampled.err)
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
	if strings.Contains(body, "layer-a-messages-user") {
		return `{"id":"provider-layer-a-messages","type":"message","role":"assistant","model":"claude-fixed","content":[{"type":"text","text":"layer-a-messages-assistant"}],"stop_reason":"end_turn","usage":{"input_tokens":2,"output_tokens":2}}`
	}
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
	if strings.Contains(body, "layer-a-chat-user") {
		return `{"id":"provider-layer-a-chat","object":"chat.completion","model":"auto-physical","choices":[{"index":0,"message":{"role":"assistant","content":"layer-a-chat-assistant"},"finish_reason":"stop"}],"usage":{"prompt_tokens":2,"completion_tokens":2,"total_tokens":4}}`
	}
	if strings.Contains(body, `"model":"fallback-model"`) {
		return `{"id":"provider-fallback-success","object":"chat.completion","model":"fallback-model","choices":[{"index":0,"message":{"role":"assistant","content":"fallback success"},"finish_reason":"stop"}],"usage":{"prompt_tokens":2,"completion_tokens":2,"total_tokens":4}}`
	}
	if strings.Contains(body, `"tool_call_id":"parallel-call-1"`) && strings.Contains(body, `"tool_call_id":"parallel-call-2"`) {
		return `{"id":"provider-chat-parallel-2","object":"chat.completion","model":"auto-physical","choices":[{"index":0,"message":{"role":"assistant","content":"parallel tool result"},"finish_reason":"stop"}],"usage":{"prompt_tokens":5,"completion_tokens":3,"total_tokens":8}}`
	}
	if strings.Contains(body, `"role":"tool"`) {
		return `{"id":"provider-chat-tool-2","object":"chat.completion","model":"gpt-fixed-chat","choices":[{"index":0,"message":{"role":"assistant","content":"chat tool result"},"finish_reason":"stop"}],"usage":{"prompt_tokens":3,"completion_tokens":3,"total_tokens":6}}`
	}
	if strings.Contains(body, "parallel lookup") && strings.Contains(body, `"tools"`) {
		return `{"id":"provider-chat-parallel-1","object":"chat.completion","model":"auto-physical","choices":[{"index":0,"message":{"role":"assistant","content":null,"tool_calls":[{"id":"parallel-call-1","type":"function","function":{"name":"lookup_alpha","arguments":"{}"}},{"id":"parallel-call-2","type":"function","function":{"name":"lookup_beta","arguments":"{}"}}]},"finish_reason":"tool_calls"}],"usage":{"prompt_tokens":3,"completion_tokens":2,"total_tokens":5}}`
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
		`data: {"id":"provider-chat-stream","object":"chat.completion.chunk","model":"gpt-fixed-chat","choices":[],"usage":{"prompt_tokens":2,"completion_tokens":2,"total_tokens":4}}`,
		"",
		"data: [DONE]",
		"",
	}, "\n")
}

func responsesTextResponse(body string) string {
	for _, origin := range []string{"messages", "chat", "responses"} {
		user := "layer-a-" + origin + "-user"
		assistant := "layer-a-" + origin + "-assistant"
		delta := "layer-a-" + origin + "-delta"
		userIndex := strings.Index(body, user)
		assistantIndex := strings.Index(body, assistant)
		deltaIndex := strings.Index(body, delta)
		if userIndex >= 0 && assistantIndex > userIndex && deltaIndex > assistantIndex {
			return `{"id":"provider-layer-a-continuation","object":"response","status":"completed","model":"auto-physical","output":[{"type":"message","id":"msg-layer-a","role":"assistant","content":[{"type":"output_text","text":"layer-a-` + origin + `-history-ok"}]}],"usage":{"input_tokens":5,"output_tokens":2,"total_tokens":7}}`
		}
	}
	if strings.Contains(body, "layer-a-responses-user") {
		return `{"id":"provider-layer-a-responses","object":"response","status":"completed","model":"auto-physical","output":[{"type":"message","id":"msg-layer-a","role":"assistant","content":[{"type":"output_text","text":"layer-a-responses-assistant"}]}],"usage":{"input_tokens":2,"output_tokens":2,"total_tokens":4}}`
	}
	if strings.Contains(body, `"call_id":"parallel-call-1"`) && strings.Contains(body, `"call_id":"parallel-call-2"`) {
		return `{"id":"provider-responses-parallel-2","object":"response","status":"completed","model":"auto-physical","output":[{"type":"message","id":"msg-parallel-2","role":"assistant","content":[{"type":"output_text","text":"parallel tool result"}]}],"usage":{"input_tokens":5,"output_tokens":3,"total_tokens":8}}`
	}
	if strings.Contains(body, "function_call_output") {
		return `{"id":"provider-responses-tool-2","object":"response","status":"completed","model":"gpt-fixed-responses","output":[{"type":"message","id":"msg-tool-2","role":"assistant","content":[{"type":"output_text","text":"responses tool result"}]}],"usage":{"input_tokens":3,"output_tokens":3,"total_tokens":6}}`
	}
	if strings.Contains(body, "parallel lookup") && strings.Contains(body, `"tools"`) {
		return `{"id":"provider-responses-parallel-1","object":"response","status":"completed","model":"auto-physical","output":[{"type":"function_call","id":"fc-parallel-1","call_id":"parallel-call-1","name":"lookup_alpha","arguments":"{}","status":"completed"},{"type":"function_call","id":"fc-parallel-2","call_id":"parallel-call-2","name":"lookup_beta","arguments":"{}","status":"completed"}],"usage":{"input_tokens":3,"output_tokens":2,"total_tokens":5}}`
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
