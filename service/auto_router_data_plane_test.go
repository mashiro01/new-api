package service

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/service/routeplan"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestApplyAutoRouterSelectionAcceptsOnlyConfiguredCandidate(t *testing.T) {
	ctx, _ := gin.CreateTestContext(httptest.NewRecorder())
	common.SetContextKey(ctx, constant.ContextKeyAutoRoutePlan, routeplan.AuditRecord{Plan: routeplan.Plan{
		Planner: "vllm-semantic-router",
		EligibleCandidates: []routeplan.Target{
			{CandidateID: "fast", Model: "deepseek-v4-flash"},
			{CandidateID: "balanced", Model: "claude-opus-4-6"},
			{CandidateID: "quality", Model: "claude-sonnet-5"},
		},
	}})
	header := http.Header{
		"X-Vsr-Selection-Only":      []string{"v1"},
		"X-Vsr-Selected-Model":      []string{"quality"},
		"X-Vsr-Selected-Decision":   []string{"coding-agent-auto"},
		"X-Vsr-Selected-Confidence": []string{"0.87"},
		"X-Vsr-Selected-Algorithm":  []string{"router_dc"},
		"X-Vsr-Routing-Latency-Ms":  []string{"37"},
		"X-Vsr-Replay-Id":           []string{"replay-1"},
	}

	body := strings.NewReader(`{"version":"v1","selected_model":"quality","candidates":[{"model":"quality","score":0.87},{"model":"balanced","score":0.63},{"model":"fast","score":0.42}],"operational_decision":{"applied":true,"reason":"semantic_winner_dominated","semantic_winner":"balanced","selected_model":"quality","margin":0.01,"shortlist":["balanced","quality"],"active_dimensions":["observed_p95_tpot_micros"]}}`)
	require.NoError(t, ApplyAutoRouterSelection(ctx, http.StatusOK, header, body))
	record, ok := common.GetContextKeyType[routeplan.AuditRecord](ctx, constant.ContextKeyAutoRoutePlan)
	require.True(t, ok)
	require.NotNil(t, record.Plan.Semantic)
	assert.Equal(t, "quality", record.Plan.Semantic.CandidateID)
	assert.Equal(t, "coding-agent-auto", record.Plan.Semantic.Decision)
	assert.Equal(t, 0.87, record.Plan.Semantic.Confidence)
	assert.Equal(t, "router_dc", record.Plan.Semantic.ApplyReason)
	assert.Equal(t, int64(37), record.Plan.Semantic.LatencyMS)
	require.NotNil(t, record.RouteTotalLatencyMS)
	assert.Equal(t, int64(37), *record.RouteTotalLatencyMS)
	assert.Equal(t, "replay-1", record.Plan.Semantic.ReplayID)
	assert.True(t, record.Plan.Semantic.Applied)
	assert.Equal(t, []routeplan.SemanticCandidateScore{
		{CandidateID: "quality", Score: 0.87},
		{CandidateID: "balanced", Score: 0.63},
		{CandidateID: "fast", Score: 0.42},
	}, record.Plan.Semantic.RankedCandidates)
	require.NotNil(t, record.Plan.Semantic.OperationalDecision)
	assert.Equal(t, &routeplan.OperationalDecision{
		Applied: true, Reason: "semantic_winner_dominated", SemanticWinner: "balanced",
		SelectedModel: "quality", Margin: 0.01, Shortlist: []string{"balanced", "quality"},
		ActiveDimensions: []string{"observed_p95_tpot_micros"},
	}, record.Plan.Semantic.OperationalDecision)
	assert.Equal(t, "quality", record.Plan.Selected.CandidateID)
	require.Len(t, record.Plan.Fallbacks, 2)
	assert.Equal(t, "balanced", record.Plan.Fallbacks[0].CandidateID)
	assert.Equal(t, "fast", record.Plan.Fallbacks[1].CandidateID)
}

func TestApplyAutoRouterSelectionRejectsInvalidOperationalDecision(t *testing.T) {
	tests := []struct {
		name     string
		decision string
	}{
		{name: "unknown shortlist candidate", decision: `{"applied":false,"reason":"semantic_winner_not_dominated","semantic_winner":"selected","selected_model":"selected","margin":0.1,"shortlist":["selected","unknown"],"active_dimensions":[]}`},
		{name: "duplicate shortlist candidate", decision: `{"applied":false,"reason":"semantic_winner_not_dominated","semantic_winner":"selected","selected_model":"selected","margin":0.1,"shortlist":["selected","selected"],"active_dimensions":[]}`},
		{name: "selected model mismatch", decision: `{"applied":true,"reason":"semantic_winner_dominated","semantic_winner":"fallback","selected_model":"fallback","margin":0.1,"shortlist":["selected","fallback"],"active_dimensions":["observed_p95_tpot_micros"]}`},
		{name: "inconsistent applied reason", decision: `{"applied":true,"reason":"semantic_winner_not_dominated","semantic_winner":"fallback","selected_model":"selected","margin":0.1,"shortlist":["selected","fallback"],"active_dimensions":[]}`},
		{name: "unsupported dimension", decision: `{"applied":false,"reason":"semantic_winner_not_dominated","semantic_winner":"selected","selected_model":"selected","margin":0.1,"shortlist":["selected"],"active_dimensions":["cache_hit_rate_bps"]}`},
		{name: "applied without evidence", decision: `{"applied":true,"reason":"semantic_winner_dominated","semantic_winner":"fallback","selected_model":"selected","margin":0.1,"shortlist":["selected","fallback"],"active_dimensions":[]}`},
		{name: "no complete dimensions with evidence", decision: `{"applied":false,"reason":"no_complete_dimensions","semantic_winner":"selected","selected_model":"selected","margin":0.1,"shortlist":["selected","fallback"],"active_dimensions":["observed_p95_tpot_micros"]}`},
		{name: "shortlist too small with multiple candidates", decision: `{"applied":false,"reason":"shortlist_too_small","semantic_winner":"selected","selected_model":"selected","margin":0.1,"shortlist":["selected","fallback"],"active_dimensions":[]}`},
		{name: "impossible winner not shortlisted reason", decision: `{"applied":false,"reason":"semantic_winner_not_shortlisted","semantic_winner":"selected","selected_model":"selected","margin":0.1,"shortlist":["selected"],"active_dimensions":[]}`},
		{name: "null dimensions", decision: `{"applied":false,"reason":"shortlist_too_small","semantic_winner":"selected","selected_model":"selected","margin":0.1,"shortlist":["selected"],"active_dimensions":null}`},
		{name: "missing dimensions", decision: `{"applied":false,"reason":"shortlist_too_small","semantic_winner":"selected","selected_model":"selected","margin":0.1,"shortlist":["selected"]}`},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			ctx, _ := gin.CreateTestContext(httptest.NewRecorder())
			common.SetContextKey(ctx, constant.ContextKeyAutoRoutePlan, routeplan.AuditRecord{Plan: routeplan.Plan{
				Planner: "vllm-semantic-router", EligibleCandidates: []routeplan.Target{
					{CandidateID: "selected"}, {CandidateID: "fallback"},
				},
			}})
			header := http.Header{"X-Vsr-Selection-Only": []string{"v1"}, "X-Vsr-Selected-Model": []string{"selected"}}
			body := `{"version":"v1","selected_model":"selected","candidates":[{"model":"selected","score":1},{"model":"fallback","score":0}],"operational_decision":` + test.decision + `}`

			assert.ErrorIs(t, ApplyAutoRouterSelection(ctx, http.StatusOK, header, strings.NewReader(body)), ErrAutoRouterUnavailable)
		})
	}
}

func TestApplyAutoRouterSelectionPreservesMissingRouteTotalLatency(t *testing.T) {
	tests := []struct {
		name        string
		headerValue string
		want        *int64
	}{
		{name: "missing"},
		{name: "malformed", headerValue: "slow"},
		{name: "negative", headerValue: "-1"},
		{name: "reported zero", headerValue: "0", want: new(int64)},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			ctx, _ := gin.CreateTestContext(httptest.NewRecorder())
			common.SetContextKey(ctx, constant.ContextKeyAutoRoutePlan, routeplan.AuditRecord{Plan: routeplan.Plan{
				Planner:            "vllm-semantic-router",
				EligibleCandidates: []routeplan.Target{{CandidateID: "selected"}},
			}})
			header := http.Header{
				"X-Vsr-Selection-Only": []string{"v1"},
				"X-Vsr-Selected-Model": []string{"selected"},
			}
			if test.headerValue != "" {
				header.Set("x-vsr-routing-latency-ms", test.headerValue)
			}

			err := ApplyAutoRouterSelection(ctx, http.StatusOK, header, strings.NewReader(
				`{"version":"v1","selected_model":"selected","candidates":[{"model":"selected","score":1}]}`,
			))

			require.NoError(t, err)
			record, ok := common.GetContextKeyType[routeplan.AuditRecord](ctx, constant.ContextKeyAutoRoutePlan)
			require.True(t, ok)
			assert.Equal(t, test.want, record.RouteTotalLatencyMS)
		})
	}
}

func TestApplyAutoRouterControlHeadersUsesResolvedVirtualControls(t *testing.T) {
	ctx, _ := gin.CreateTestContext(httptest.NewRecorder())
	common.SetContextKey(ctx, constant.ContextKeyUserId, 7)
	common.SetContextKey(ctx, constant.ContextKeyAutoRoutePlan, routeplan.AuditRecord{
		Plan: routeplan.Plan{
			Planner:            "vllm-semantic-router",
			VirtualModel:       "coding-auto",
			PreferredCandidate: "deepseekv4-flash",
			EligibleCandidates: []routeplan.Target{
				{CandidateID: "deepseekv4-flash"},
				{CandidateID: "sonnet5"},
			},
		},
		Requirements: routeplan.Requirements{
			ThinkingMode: "on", ResolvedEffort: "high",
		},
	})
	header := http.Header{
		routeplan.AutoThinkingModeHeader:  []string{"spoofed"},
		routeplan.AutoSelectionOnlyHeader: []string{"spoofed"},
	}

	ApplyAutoRouterControlHeaders(ctx, header)

	assert.Equal(t, routeplan.AutoControlVersion, header.Get(routeplan.AutoControlMarkerHeader))
	assert.Equal(t, "on", header.Get(routeplan.AutoThinkingModeHeader))
	assert.Equal(t, "high", header.Get(routeplan.AutoReasoningEffortHeader))
	assert.Equal(t, "deepseekv4-flash,sonnet5", header.Get(routeplan.AutoAllowedModelsHeader))
	assert.Equal(t, "deepseekv4-flash", header.Get(routeplan.AutoPreferredModelHeader))
	assert.Equal(t, common.GenerateHMAC("7:coding-auto"), header.Get(routeplan.AutoStateScopeHeader))
	assert.Empty(t, header.Get(routeplan.AutoSelectionOnlyHeader))
}

func TestApplyAutoRouterControlHeadersStripsClientHeadersOutsideAuto(t *testing.T) {
	ctx, _ := gin.CreateTestContext(httptest.NewRecorder())
	header := http.Header{
		routeplan.AutoControlMarkerHeader:   []string{routeplan.AutoControlVersion},
		routeplan.AutoThinkingModeHeader:    []string{"on"},
		routeplan.AutoReasoningEffortHeader: []string{"high"},
		routeplan.AutoAllowedModelsHeader:   []string{"spoofed"},
		routeplan.AutoPreferredModelHeader:  []string{"spoofed"},
		routeplan.AutoStateScopeHeader:      []string{"spoofed"},
		routeplan.AutoSelectionOnlyHeader:   []string{"spoofed"},
	}

	ApplyAutoRouterControlHeaders(ctx, header)

	assert.Empty(t, header.Get(routeplan.AutoControlMarkerHeader))
	assert.Empty(t, header.Get(routeplan.AutoThinkingModeHeader))
	assert.Empty(t, header.Get(routeplan.AutoReasoningEffortHeader))
	assert.Empty(t, header.Get(routeplan.AutoAllowedModelsHeader))
	assert.Empty(t, header.Get(routeplan.AutoPreferredModelHeader))
	assert.Empty(t, header.Get(routeplan.AutoStateScopeHeader))
	assert.Empty(t, header.Get(routeplan.AutoSelectionOnlyHeader))
}

func TestApplyAutoRouterSelectionRejectsMissingOrUnapprovedSelection(t *testing.T) {
	tests := []struct {
		name   string
		header http.Header
		body   string
	}{
		{name: "missing header", header: http.Header{}, body: `{}`},
		{name: "unapproved model", header: http.Header{
			"X-Vsr-Selection-Only": []string{"v1"},
			"X-Vsr-Selected-Model": []string{"unlisted-model"},
		}, body: `{"version":"v1","selected_model":"unlisted-model","candidates":[{"model":"unlisted-model","score":1}]}`},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			ctx, _ := gin.CreateTestContext(httptest.NewRecorder())
			common.SetContextKey(ctx, constant.ContextKeyAutoRoutePlan, routeplan.AuditRecord{Plan: routeplan.Plan{
				Planner:            "vllm-semantic-router",
				EligibleCandidates: []routeplan.Target{{CandidateID: "approved", Model: "approved-model"}},
			}})

			err := ApplyAutoRouterSelection(ctx, http.StatusOK, test.header, strings.NewReader(test.body))

			assert.ErrorIs(t, err, ErrAutoRouterUnavailable)
		})
	}
}

func TestApplyAutoRouterSelectionRejectsRouterServerFailure(t *testing.T) {
	ctx, _ := gin.CreateTestContext(httptest.NewRecorder())
	common.SetContextKey(ctx, constant.ContextKeyAutoRoutePlan, routeplan.AuditRecord{Plan: routeplan.Plan{
		Planner: "vllm-semantic-router",
	}})

	require.ErrorIs(t, ApplyAutoRouterSelection(ctx, http.StatusBadGateway, nil, nil), ErrAutoRouterUnavailable)
}

func TestApplyAutoRouterSelectionRejectsInvalidRanking(t *testing.T) {
	tests := []struct {
		name string
		body string
	}{
		{name: "old empty response", body: `{}`},
		{name: "header body mismatch", body: `{"version":"v1","selected_model":"fallback","candidates":[{"model":"fallback","score":1},{"model":"selected","score":0}]}`},
		{name: "selected is not first", body: `{"version":"v1","selected_model":"selected","candidates":[{"model":"fallback","score":1},{"model":"selected","score":0}]}`},
		{name: "duplicate candidate", body: `{"version":"v1","selected_model":"selected","candidates":[{"model":"selected","score":1},{"model":"selected","score":0}]}`},
		{name: "missing candidate", body: `{"version":"v1","selected_model":"selected","candidates":[{"model":"selected","score":1}]}`},
		{name: "invalid score", body: `{"version":"v1","selected_model":"selected","candidates":[{"model":"selected","score":"high"},{"model":"fallback","score":0}]}`},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			ctx, _ := gin.CreateTestContext(httptest.NewRecorder())
			common.SetContextKey(ctx, constant.ContextKeyAutoRoutePlan, routeplan.AuditRecord{Plan: routeplan.Plan{
				Planner: "vllm-semantic-router",
				EligibleCandidates: []routeplan.Target{
					{CandidateID: "selected"}, {CandidateID: "fallback"},
				},
			}})
			header := http.Header{
				"X-Vsr-Selection-Only": []string{"v1"},
				"X-Vsr-Selected-Model": []string{"selected"},
			}

			err := ApplyAutoRouterSelection(ctx, http.StatusOK, header, strings.NewReader(test.body))

			assert.ErrorIs(t, err, ErrAutoRouterUnavailable)
		})
	}
}
