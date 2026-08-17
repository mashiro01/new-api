package controller

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/QuantumNous/new-api/service/routeplan"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestShouldRetryStopsAfterClientVisibleOutput(t *testing.T) {
	gin.SetMode(gin.TestMode)
	recorder := httptest.NewRecorder()
	ctx, _ := gin.CreateTestContext(recorder)
	_, _ = ctx.Writer.Write([]byte("visible"))
	err := types.NewErrorWithStatusCode(errors.New("synthetic upstream failure"), types.ErrorCodeBadResponse, http.StatusServiceUnavailable)

	assert.False(t, shouldRetry(ctx, err, 2))
}

func TestShouldRetryBeforeOutputForRetryableRelayFaults(t *testing.T) {
	tests := []struct {
		name       string
		statusCode int
		code       types.ErrorCode
	}{
		{name: "rate limited", statusCode: http.StatusTooManyRequests, code: types.ErrorCodeBadResponseStatusCode},
		{name: "upstream server error", statusCode: http.StatusBadGateway, code: types.ErrorCodeBadResponseStatusCode},
		{name: "empty response", statusCode: 0, code: types.ErrorCodeEmptyResponse},
	}
	for _, item := range tests {
		t.Run(item.name, func(t *testing.T) {
			recorder := httptest.NewRecorder()
			ctx, _ := gin.CreateTestContext(recorder)
			err := types.NewErrorWithStatusCode(errors.New("synthetic relay fault"), item.code, item.statusCode)

			assert.True(t, shouldRetry(ctx, err, 1))
			assert.False(t, ctx.Writer.Written())
			assert.Empty(t, recorder.Body.String())
		})
	}
}

func TestRelayFaultInjectionRetriesOnlyBeforeFirstVisibleSSEEvent(t *testing.T) {
	tests := []struct {
		name             string
		attempts         []faultInjectedAttempt
		wantAttemptCount int
		wantBody         string
		rejectBody       string
	}{
		{
			name: "disconnect before first event retries cleanly",
			attempts: []faultInjectedAttempt{
				func(*gin.Context) *types.NewAPIError {
					return types.NewErrorWithStatusCode(errors.New("upstream disconnected"), types.ErrorCodeDoRequestFailed, http.StatusBadGateway)
				},
				func(ctx *gin.Context) *types.NewAPIError {
					_, _ = ctx.Writer.Write([]byte("data: candidate-b-completed\n\n"))
					return nil
				},
			},
			wantAttemptCount: 2,
			wantBody:         "data: candidate-b-completed\n\n",
			rejectBody:       "candidate-a",
		},
		{
			name: "disconnect after first event never retries or splices",
			attempts: []faultInjectedAttempt{
				func(ctx *gin.Context) *types.NewAPIError {
					_, _ = ctx.Writer.Write([]byte("data: candidate-a-first-event\n\n"))
					return types.NewErrorWithStatusCode(errors.New("upstream disconnected"), types.ErrorCodeDoRequestFailed, http.StatusBadGateway)
				},
				func(ctx *gin.Context) *types.NewAPIError {
					_, _ = ctx.Writer.Write([]byte("data: candidate-b-must-not-appear\n\n"))
					return nil
				},
			},
			wantAttemptCount: 1,
			wantBody:         "data: candidate-a-first-event\n\n",
			rejectBody:       "candidate-b",
		},
	}
	for _, item := range tests {
		t.Run(item.name, func(t *testing.T) {
			recorder := httptest.NewRecorder()
			ctx, _ := gin.CreateTestContext(recorder)

			attemptCount, err := runFaultInjectedAttempts(ctx, item.attempts)

			require.NoError(t, err)
			assert.Equal(t, item.wantAttemptCount, attemptCount)
			assert.Equal(t, item.wantBody, recorder.Body.String())
			assert.NotContains(t, recorder.Body.String(), item.rejectBody)
		})
	}
}

func TestMalformedSSEEventRetriesOnlyBeforeClientVisibleOutput(t *testing.T) {
	tests := []struct {
		name             string
		attempts         []faultInjectedAttempt
		wantAttemptCount int
		wantBody         string
		rejectBody       string
	}{
		{
			name: "malformed first event is rejected before write and retries cleanly",
			attempts: []faultInjectedAttempt{
				func(*gin.Context) *types.NewAPIError {
					return types.NewErrorWithStatusCode(errors.New("malformed upstream SSE event"), types.ErrorCodeBadResponse, http.StatusBadGateway)
				},
				func(ctx *gin.Context) *types.NewAPIError {
					_, _ = ctx.Writer.Write([]byte("data: candidate-b-completed\n\n"))
					return nil
				},
			},
			wantAttemptCount: 2,
			wantBody:         "data: candidate-b-completed\n\n",
			rejectBody:       "candidate-a",
		},
		{
			name: "malformed event after valid output never retries or splices",
			attempts: []faultInjectedAttempt{
				func(ctx *gin.Context) *types.NewAPIError {
					_, _ = ctx.Writer.Write([]byte("data: candidate-a-valid-event\n\n"))
					return types.NewErrorWithStatusCode(errors.New("malformed later SSE event"), types.ErrorCodeBadResponse, http.StatusBadGateway)
				},
				func(ctx *gin.Context) *types.NewAPIError {
					_, _ = ctx.Writer.Write([]byte("data: candidate-b-must-not-appear\n\n"))
					return nil
				},
			},
			wantAttemptCount: 1,
			wantBody:         "data: candidate-a-valid-event\n\n",
			rejectBody:       "candidate-b",
		},
	}
	for _, item := range tests {
		t.Run(item.name, func(t *testing.T) {
			recorder := httptest.NewRecorder()
			ctx, _ := gin.CreateTestContext(recorder)

			attemptCount, err := runFaultInjectedAttempts(ctx, item.attempts)

			require.NoError(t, err)
			assert.Equal(t, item.wantAttemptCount, attemptCount)
			assert.Equal(t, item.wantBody, recorder.Body.String())
			assert.NotContains(t, recorder.Body.String(), item.rejectBody)
		})
	}
}

func TestClientCancellationNeverRetriesOrSplicesCandidates(t *testing.T) {
	tests := []struct {
		name     string
		firstSSE string
	}{
		{name: "cancel before output"},
		{name: "cancel after output", firstSSE: "data: candidate-a-first-event\n\n"},
	}
	for _, item := range tests {
		t.Run(item.name, func(t *testing.T) {
			recorder := httptest.NewRecorder()
			ctx, _ := gin.CreateTestContext(recorder)
			requestContext, cancel := context.WithCancel(context.Background())
			t.Cleanup(cancel)
			ctx.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil).WithContext(requestContext)
			attempts := []faultInjectedAttempt{
				func(ctx *gin.Context) *types.NewAPIError {
					if item.firstSSE != "" {
						_, _ = ctx.Writer.Write([]byte(item.firstSSE))
					}
					cancel()
					return types.NewErrorWithStatusCode(ctx.Request.Context().Err(), types.ErrorCodeDoRequestFailed, http.StatusBadGateway)
				},
				func(ctx *gin.Context) *types.NewAPIError {
					_, _ = ctx.Writer.Write([]byte("data: candidate-b-must-not-appear\n\n"))
					return nil
				},
			}

			attemptCount, err := runFaultInjectedAttempts(ctx, attempts)

			require.NoError(t, err)
			assert.Equal(t, 1, attemptCount)
			assert.Equal(t, item.firstSSE, recorder.Body.String())
			assert.NotContains(t, recorder.Body.String(), "candidate-b")
		})
	}
}

func TestNormalizeRelayCancellationClassifiesCanceledRequest(t *testing.T) {
	recorder := httptest.NewRecorder()
	ctx, _ := gin.CreateTestContext(recorder)
	requestContext, cancel := context.WithCancel(context.Background())
	cancel()
	ctx.Request = httptest.NewRequest(http.MethodPost, "/v1/messages", nil).WithContext(requestContext)
	upstreamErr := types.NewErrorWithStatusCode(
		errors.New("http2: response body closed"),
		types.ErrorCodeBadResponse,
		http.StatusInternalServerError,
	)

	result := normalizeRelayCancellation(ctx, upstreamErr)

	require.NotNil(t, result)
	assert.Equal(t, statusClientClosedRequest, result.StatusCode)
	assert.Equal(t, types.ErrorCodeClientCanceled, result.GetErrorCode())
	assert.True(t, types.IsSkipRetryError(result))
}

func TestNormalizeRelayCancellationPreservesDeadlineFailure(t *testing.T) {
	recorder := httptest.NewRecorder()
	ctx, _ := gin.CreateTestContext(recorder)
	requestContext, cancel := context.WithDeadline(context.Background(), time.Now().Add(-time.Second))
	defer cancel()
	ctx.Request = httptest.NewRequest(http.MethodPost, "/v1/messages", nil).WithContext(requestContext)
	upstreamErr := types.NewErrorWithStatusCode(
		context.DeadlineExceeded,
		types.ErrorCodeDoRequestFailed,
		http.StatusGatewayTimeout,
	)

	result := normalizeRelayCancellation(ctx, upstreamErr)

	assert.Same(t, upstreamErr, result)
}

func TestAutoRouteRemainingCandidatesAreIndependentOfGlobalRetryBudget(t *testing.T) {
	recorder := httptest.NewRecorder()
	ctx, _ := gin.CreateTestContext(recorder)
	common.SetContextKey(ctx, constant.ContextKeyAutoRoutePlan, routeplan.AuditRecord{Plan: routeplan.Plan{
		Selected: routeplan.Target{CandidateID: "primary"}, Fallbacks: []routeplan.Target{{CandidateID: "fallback"}},
	}})
	info := &relaycommon.RelayInfo{}
	assert.True(t, autoRouteHasRemainingCandidates(ctx, info))
	info.RequestAttempts = append(info.RequestAttempts, relaycommon.RequestAttempt{AttemptIndex: 0})
	assert.True(t, autoRouteHasRemainingCandidates(ctx, info))
	info.RequestAttempts = append(info.RequestAttempts, relaycommon.RequestAttempt{AttemptIndex: 1})
	assert.False(t, autoRouteHasRemainingCandidates(ctx, info))
}

func TestAutoRouteAttemptBudgetCapsFallbackChain(t *testing.T) {
	recorder := httptest.NewRecorder()
	ctx, _ := gin.CreateTestContext(recorder)
	common.SetContextKey(ctx, constant.ContextKeyAutoRoutePlan, routeplan.AuditRecord{Plan: routeplan.Plan{
		Selected: routeplan.Target{CandidateID: "primary"},
		Fallbacks: []routeplan.Target{
			{CandidateID: "fallback-1"}, {CandidateID: "fallback-2"}, {CandidateID: "fallback-3"},
		},
	}})
	info := &relaycommon.RelayInfo{RequestAttempts: []relaycommon.RequestAttempt{
		{AttemptIndex: 0}, {AttemptIndex: 1}, {AttemptIndex: 2},
	}}

	assert.False(t, autoRouteHasRemainingCandidates(ctx, info))
}

func TestAutoRouteExhaustionReturnsVirtualModel503(t *testing.T) {
	recorder := httptest.NewRecorder()
	ctx, _ := gin.CreateTestContext(recorder)
	ctx.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil)
	common.SetContextKey(ctx, constant.ContextKeyAutoRoutePlan, routeplan.AuditRecord{Plan: routeplan.Plan{
		Selected:  routeplan.Target{CandidateID: "primary"},
		Fallbacks: []routeplan.Target{{CandidateID: "fallback"}},
	}})
	info := &relaycommon.RelayInfo{RequestAttempts: []relaycommon.RequestAttempt{
		{AttemptIndex: 0, Outcome: relaycommon.RequestAttemptOutcomeTransportFailure, TransportCalls: 1},
		{AttemptIndex: 1, Outcome: relaycommon.RequestAttemptOutcomeRouteIneligible, TransportCalls: 0},
	}}
	lastUpstreamError := types.NewErrorWithStatusCode(errors.New("last supplier failed"), types.ErrorCodeBadResponseStatusCode, http.StatusBadGateway)

	result := autoRouteExhaustionError(ctx, info, lastUpstreamError)

	require.NotNil(t, result)
	assert.Equal(t, http.StatusServiceUnavailable, result.StatusCode)
	assert.Equal(t, types.ErrorCodeNoCompatibleChannel, result.GetErrorCode())
	assert.Equal(t, 1, info.RequestAttempts[0].TransportCalls)
	assert.Zero(t, info.RequestAttempts[1].TransportCalls)
}

func TestAutoRouteExhaustionPreservesNonExhaustionErrors(t *testing.T) {
	tests := []struct {
		name    string
		prepare func(*gin.Context, *relaycommon.RelayInfo)
	}{
		{
			name: "request failure",
			prepare: func(_ *gin.Context, info *relaycommon.RelayInfo) {
				info.RequestAttempts[1].Outcome = relaycommon.RequestAttemptOutcomeRequestFailure
			},
		},
		{
			name: "candidate remains",
			prepare: func(_ *gin.Context, info *relaycommon.RelayInfo) {
				info.RequestAttempts = info.RequestAttempts[:1]
			},
		},
		{
			name: "client cancelled",
			prepare: func(ctx *gin.Context, _ *relaycommon.RelayInfo) {
				requestCtx, cancel := context.WithCancel(ctx.Request.Context())
				cancel()
				ctx.Request = ctx.Request.WithContext(requestCtx)
			},
		},
	}
	for _, item := range tests {
		t.Run(item.name, func(t *testing.T) {
			recorder := httptest.NewRecorder()
			ctx, _ := gin.CreateTestContext(recorder)
			ctx.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil)
			common.SetContextKey(ctx, constant.ContextKeyAutoRoutePlan, routeplan.AuditRecord{Plan: routeplan.Plan{
				Selected: routeplan.Target{CandidateID: "primary"}, Fallbacks: []routeplan.Target{{CandidateID: "fallback"}},
			}})
			info := &relaycommon.RelayInfo{RequestAttempts: []relaycommon.RequestAttempt{
				{Outcome: relaycommon.RequestAttemptOutcomeTransportFailure},
				{Outcome: relaycommon.RequestAttemptOutcomeRouteIneligible},
			}}
			original := types.NewErrorWithStatusCode(errors.New("original"), types.ErrorCodeBadResponseStatusCode, http.StatusBadGateway)
			item.prepare(ctx, info)

			assert.Same(t, original, autoRouteExhaustionError(ctx, info, original))
		})
	}
}

func TestAutoRouteFallbackUsesStructuredFailureClasses(t *testing.T) {
	tests := []struct {
		name       string
		statusCode int
		code       types.ErrorCode
		want       bool
	}{
		{name: "transport failure", statusCode: http.StatusBadGateway, code: types.ErrorCodeDoRequestFailed, want: true},
		{name: "rate limited", statusCode: http.StatusTooManyRequests, code: types.ErrorCodeBadResponseStatusCode, want: true},
		{name: "upstream server error", statusCode: http.StatusServiceUnavailable, code: types.ErrorCodeBadResponseStatusCode, want: true},
		{name: "invalid request", statusCode: http.StatusBadRequest, code: types.ErrorCodeInvalidRequest},
		{name: "content policy", statusCode: http.StatusBadRequest, code: types.ErrorCodePromptBlocked},
		{name: "upstream authentication failure", statusCode: http.StatusUnauthorized, code: types.ErrorCodeBadResponseStatusCode},
		{name: "upstream quota failure", statusCode: http.StatusPaymentRequired, code: types.ErrorCodeBadResponseStatusCode},
		{name: "upstream permission failure", statusCode: http.StatusForbidden, code: types.ErrorCodeBadResponseStatusCode},
		{name: "billing failure", statusCode: http.StatusInternalServerError, code: types.ErrorCodeUpdateDataError},
		{name: "generic client error", statusCode: http.StatusUnprocessableEntity, code: types.ErrorCodeBadResponseStatusCode},
	}
	for _, item := range tests {
		t.Run(item.name, func(t *testing.T) {
			recorder := httptest.NewRecorder()
			ctx, _ := gin.CreateTestContext(recorder)
			common.SetContextKey(ctx, constant.ContextKeyAutoRoutePlan, routeplan.AuditRecord{Plan: routeplan.Plan{
				Selected: routeplan.Target{CandidateID: "primary"},
			}})
			err := types.NewErrorWithStatusCode(errors.New("synthetic failure"), item.code, item.statusCode)

			assert.Equal(t, item.want, shouldRetry(ctx, err, 0))
		})
	}
}

type faultInjectedAttempt func(*gin.Context) *types.NewAPIError

func runFaultInjectedAttempts(ctx *gin.Context, attempts []faultInjectedAttempt) (int, error) {
	for index, attempt := range attempts {
		err := attempt(ctx)
		if err == nil {
			return index + 1, nil
		}
		remaining := len(attempts) - index - 1
		if !shouldRetry(ctx, err, remaining) {
			return index + 1, nil
		}
	}
	return len(attempts), fmt.Errorf("fault injection exhausted all attempts")
}
