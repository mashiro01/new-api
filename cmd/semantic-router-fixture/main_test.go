package main

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestFixtureReturnsRequestedModelAndExactUsage(t *testing.T) {
	t.Parallel()

	request := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader(
		`{"model":"claude-opus-4-8","max_tokens":1}`,
	))
	recorder := httptest.NewRecorder()

	newFixtureHandler().ServeHTTP(recorder, request)

	require.Equal(t, http.StatusOK, recorder.Code)
	assert.Equal(t, "true", recorder.Header().Get("X-Fixture-Only"))
	var response fixtureResponse
	require.NoError(t, common.Unmarshal(recorder.Body.Bytes(), &response))
	assert.Equal(t, "claude-opus-4-8", response.Model)
	assert.Equal(t, 1, response.Usage.CompletionTokens)
}

func TestFixtureRejectsMissingOutputLimit(t *testing.T) {
	t.Parallel()

	request := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader(
		`{"model":"deepseek-v4-flash"}`,
	))
	recorder := httptest.NewRecorder()

	newFixtureHandler().ServeHTTP(recorder, request)

	assert.Equal(t, http.StatusBadRequest, recorder.Code)
}

func TestFixtureIdentifiesEverySuccessfulResponse(t *testing.T) {
	t.Parallel()

	request := httptest.NewRequest(http.MethodGet, "/ready", nil)
	recorder := httptest.NewRecorder()

	newFixtureHandler().ServeHTTP(recorder, request)

	assert.Equal(t, http.StatusOK, recorder.Code)
	assert.Equal(t, "true", recorder.Header().Get("X-Fixture-Only"))
}
