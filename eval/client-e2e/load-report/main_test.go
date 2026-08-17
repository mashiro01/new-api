package main

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestSummarizePassesCompleteConcurrentEvidence(t *testing.T) {
	t.Parallel()
	results := []loadResult{
		fixtureResult(1, "vu-0001", 1, "claude-code", "anthropic-messages", "pass", "req-1", 10, 4, 5),
		fixtureResult(2, "vu-0002", 2, "opencode", "openai-chat", "pass", "req-2", 20, 8, 9),
		fixtureResult(3, "vu-0003", 3, "codex", "openai-responses", "pass", "req-3", 30, 12, 13),
	}

	report := summarize(results, 0.999, 3, 3, 30)

	assert.Equal(t, "pass", report.Status)
	assert.Equal(t, 1.0, report.SuccessRate)
	assert.Equal(t, 3, report.VirtualUsers)
	assert.Equal(t, 3, report.TokenSlots)
	assert.Equal(t, map[string]int{"core": 3}, report.ScenarioClasses)
	assert.Equal(t, int64(20), report.Duration.P50)
	assert.Equal(t, int64(30), report.Duration.P95)
	assert.Empty(t, report.GateFailures)
}

func TestSummarizeFailsZeroToleranceEvidence(t *testing.T) {
	t.Parallel()
	results := []loadResult{
		fixtureResult(1, "vu-0001", 1, "claude-code", "anthropic-messages", "pass", "duplicate", 0, 0, 0),
		fixtureResult(2, "vu-0002", 1, "opencode", "openai-chat", "fail", "duplicate", 0, 0, 0),
		fixtureResult(3, "vu-0002", 1, "codex", "openai-responses", "pass", "", 0, 0, 0),
	}
	results[1].Failures = []string{"physical_model_leak"}

	report := summarize(results, 0.5, 2, 1, 0)

	assert.Equal(t, "fail", report.Status)
	assert.Contains(t, report.GateFailures, "duplicate_request_id")
	assert.Contains(t, report.GateFailures, "passing_request_id_missing")
	assert.Contains(t, report.GateFailures, "protocol_assertion_failure")
}

func TestRunWritesRedactedReportBeforeReturningGateFailure(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	resultsPath := filepath.Join(dir, "results.jsonl")
	reportPath := filepath.Join(dir, "report.json")
	require.NoError(t, os.WriteFile(resultsPath, []byte(`{"experiment_id":"experiment","harness_version":"client-e2e-v5","requested_model":"newapi-auto","candidate_config_hash":"sha256:candidate","router_image":"router@sha256:image","router_config_hash":"sha256:router","router_threshold":"production-v1","taxonomy_version":"coding-v1","scenario_class":"core","sequence":1,"virtual_user":"vu-0001","token_slot":1,"client":"opencode","protocol":"openai-chat","status":"blocked","duration_ms":1,"response_headers_ms":1,"first_byte_ms":0}`+"\n"), 0o600))

	err := run([]string{"-results", resultsPath, "-out", reportPath, "-min-success-rate", "1"}, &bytes.Buffer{})

	assert.ErrorIs(t, err, errLoadGates)
	raw, readErr := os.ReadFile(reportPath)
	require.NoError(t, readErr)
	assert.Contains(t, string(raw), `"status":"fail"`)
	info, statErr := os.Stat(reportPath)
	require.NoError(t, statErr)
	assert.Equal(t, os.FileMode(0o600), info.Mode().Perm())
}

func TestLoadResultsRejectsPreConcurrencyArtifact(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "results.jsonl")
	require.NoError(t, os.WriteFile(path, []byte(`{"client":"opencode","protocol":"openai-chat","status":"pass"}`+"\n"), 0o600))

	_, err := loadResults(path)

	assert.ErrorContains(t, err, "missing v5 concurrency metadata")
}

func TestRunRejectsInvalidGates(t *testing.T) {
	t.Parallel()
	err := run([]string{"-results", "unused", "-min-success-rate", "1.1"}, &bytes.Buffer{})
	assert.Error(t, err)
	assert.False(t, errors.Is(err, errLoadGates))
}

func TestSummarizeRejectsMixedExperimentAndInvalidSequence(t *testing.T) {
	t.Parallel()
	results := []loadResult{
		fixtureResult(1, "vu-0001", 1, "opencode", "openai-chat", "pass", "req-1", 1, 1, 1),
		fixtureResult(1, "vu-0002", 2, "codex", "openai-responses", "pass", "req-2", 1, 1, 1),
	}
	results[1].RouterConfigHash = "sha256:different"

	report := summarize(results, 1, 2, 2, 0)

	assert.Equal(t, "fail", report.Status)
	assert.Contains(t, report.GateFailures, "invalid_result_sequence")
	assert.Contains(t, report.GateFailures, "mixed_experiment_metadata")
}

func fixtureResult(sequence int, virtualUser string, tokenSlot int, client string, protocol string, status string, requestID string, duration int64, headers int64, firstByte int64) loadResult {
	return loadResult{
		ExperimentID: "experiment", HarnessVersion: "client-e2e-v5", RequestedModel: "newapi-auto",
		CandidateHash: "sha256:candidate", RouterImage: "router@sha256:image", RouterConfigHash: "sha256:router",
		RouterThreshold: "production-v1", TaxonomyVersion: "coding-v1", Sequence: sequence, VirtualUser: virtualUser,
		ScenarioClass: "core", TokenSlot: tokenSlot, Client: client, Protocol: protocol, Status: status, RequestID: requestID,
		DurationMS: duration, ResponseHeadersMS: headers, FirstByteMS: firstByte,
	}
}
