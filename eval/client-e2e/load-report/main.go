package main

import (
	"bufio"
	"errors"
	"flag"
	"fmt"
	"io"
	"math"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/QuantumNous/new-api/common"
)

const maxResultLine = 1 << 20

var errLoadGates = errors.New("one or more load gates failed")

var scenarioClasses = map[string]struct{}{
	"core":    {},
	"cache":   {},
	"context": {},
	"error":   {},
}

type loadResult struct {
	ExperimentID      string   `json:"experiment_id"`
	HarnessVersion    string   `json:"harness_version"`
	RequestedModel    string   `json:"requested_model"`
	CandidateHash     string   `json:"candidate_config_hash"`
	RouterImage       string   `json:"router_image"`
	RouterConfigHash  string   `json:"router_config_hash"`
	RouterThreshold   string   `json:"router_threshold"`
	TaxonomyVersion   string   `json:"taxonomy_version"`
	ScenarioClass     string   `json:"scenario_class"`
	Sequence          int      `json:"sequence"`
	VirtualUser       string   `json:"virtual_user"`
	TokenSlot         int      `json:"token_slot"`
	Client            string   `json:"client"`
	Protocol          string   `json:"protocol"`
	Status            string   `json:"status"`
	RequestID         string   `json:"request_id"`
	DurationMS        int64    `json:"duration_ms"`
	ResponseHeadersMS int64    `json:"response_headers_ms"`
	FirstByteMS       int64    `json:"first_byte_ms"`
	Failures          []string `json:"assertion_failures"`
}

type statusCounts struct {
	Pass         int `json:"pass"`
	Fail         int `json:"fail"`
	Blocked      int `json:"blocked"`
	Inconclusive int `json:"inconclusive"`
}

type latencySummary struct {
	P50 int64 `json:"p50_ms"`
	P95 int64 `json:"p95_ms"`
	P99 int64 `json:"p99_ms"`
}

type loadReport struct {
	Status                  string         `json:"status"`
	ExperimentID            string         `json:"experiment_id"`
	HarnessVersion          string         `json:"harness_version"`
	RequestedModel          string         `json:"requested_model"`
	CandidateHash           string         `json:"candidate_config_hash"`
	RouterImage             string         `json:"router_image"`
	RouterConfigHash        string         `json:"router_config_hash"`
	RouterThreshold         string         `json:"router_threshold"`
	TaxonomyVersion         string         `json:"taxonomy_version"`
	Total                   int            `json:"total"`
	SuccessRate             float64        `json:"success_rate"`
	Statuses                statusCounts   `json:"statuses"`
	Clients                 map[string]int `json:"clients"`
	Protocols               map[string]int `json:"protocols"`
	ScenarioClasses         map[string]int `json:"scenario_classes"`
	VirtualUsers            int            `json:"virtual_users"`
	TokenSlots              int            `json:"token_slots"`
	UniqueRequestIDs        int            `json:"unique_request_ids"`
	DuplicateRequestIDs     int            `json:"duplicate_request_ids"`
	DuplicateSequences      int            `json:"duplicate_sequences"`
	MissingSequences        int            `json:"missing_sequences"`
	PassingWithoutRequestID int            `json:"passing_without_request_id"`
	AssertionFailureResults int            `json:"assertion_failure_results"`
	Duration                latencySummary `json:"duration"`
	ResponseHeaders         latencySummary `json:"response_headers"`
	FirstByte               latencySummary `json:"first_byte"`
	MinimumSuccessRate      float64        `json:"minimum_success_rate"`
	MinimumVirtualUsers     int            `json:"minimum_virtual_users"`
	MinimumTokenSlots       int            `json:"minimum_token_slots"`
	MaximumDurationP99MS    int64          `json:"maximum_duration_p99_ms,omitempty"`
	GateFailures            []string       `json:"gate_failures"`
}

func main() {
	if err := run(os.Args[1:], os.Stdout); err != nil {
		fmt.Fprintln(os.Stderr, "load report failed:", err)
		if errors.Is(err, errLoadGates) {
			os.Exit(1)
		}
		os.Exit(2)
	}
}

func run(args []string, stdout io.Writer) error {
	flags := flag.NewFlagSet("client-e2e-load-report", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	resultsPath := flags.String("results", "", "client E2E v5 JSONL")
	outPath := flags.String("out", "", "redacted report path; defaults to stdout")
	minimumSuccessRate := flags.Float64("min-success-rate", 0.999, "minimum successful request fraction")
	minimumVirtualUsers := flags.Int("min-virtual-users", 1, "minimum distinct virtual users")
	minimumTokenSlots := flags.Int("min-token-slots", 1, "minimum distinct token slots")
	maximumDurationP99MS := flags.Int64("max-duration-p99-ms", 0, "maximum p99 end-to-end duration; zero disables")
	if err := flags.Parse(args); err != nil {
		return fmt.Errorf("parse flags: %w", err)
	}
	if strings.TrimSpace(*resultsPath) == "" {
		return errors.New("-results is required")
	}
	if math.IsNaN(*minimumSuccessRate) || math.IsInf(*minimumSuccessRate, 0) || *minimumSuccessRate < 0 || *minimumSuccessRate > 1 ||
		*minimumVirtualUsers < 1 || *minimumTokenSlots < 1 || *maximumDurationP99MS < 0 {
		return errors.New("invalid load gate")
	}

	results, err := loadResults(*resultsPath)
	if err != nil {
		return err
	}
	report := summarize(results, *minimumSuccessRate, *minimumVirtualUsers, *minimumTokenSlots, *maximumDurationP99MS)
	raw, err := common.Marshal(report)
	if err != nil {
		return fmt.Errorf("marshal report: %w", err)
	}
	raw = append(raw, '\n')
	if strings.TrimSpace(*outPath) == "" {
		if _, err := stdout.Write(raw); err != nil {
			return fmt.Errorf("write report: %w", err)
		}
	} else if err := writeRestricted(*outPath, raw); err != nil {
		return err
	}
	if report.Status != "pass" {
		return errLoadGates
	}
	return nil
}

func loadResults(path string) (results []loadResult, err error) {
	file, err := os.Open(filepath.Clean(path))
	if err != nil {
		return nil, fmt.Errorf("open results: %w", err)
	}
	defer func() {
		if closeErr := file.Close(); closeErr != nil {
			err = errors.Join(err, fmt.Errorf("close results: %w", closeErr))
		}
	}()

	scanner := bufio.NewScanner(file)
	scanner.Buffer(make([]byte, 64*1024), maxResultLine)
	for line := 1; scanner.Scan(); line++ {
		if strings.TrimSpace(scanner.Text()) == "" {
			continue
		}
		var result loadResult
		if err := common.Unmarshal([]byte(scanner.Text()), &result); err != nil {
			return nil, fmt.Errorf("decode result line %d: %w", line, err)
		}
		if err := validateResult(result); err != nil {
			return nil, fmt.Errorf("result line %d: %w", line, err)
		}
		results = append(results, result)
	}
	if err := scanner.Err(); err != nil {
		return nil, fmt.Errorf("scan results: %w", err)
	}
	if len(results) == 0 {
		return nil, errors.New("results are empty")
	}
	return results, nil
}

func validateResult(result loadResult) error {
	if result.Sequence < 1 || strings.TrimSpace(result.VirtualUser) == "" || result.TokenSlot < 1 {
		return errors.New("missing v5 concurrency metadata")
	}
	if result.HarnessVersion != "client-e2e-v5" || strings.TrimSpace(result.ExperimentID) == "" ||
		strings.TrimSpace(result.RequestedModel) == "" || strings.TrimSpace(result.CandidateHash) == "" ||
		strings.TrimSpace(result.RouterImage) == "" || strings.TrimSpace(result.RouterConfigHash) == "" ||
		strings.TrimSpace(result.RouterThreshold) == "" || strings.TrimSpace(result.TaxonomyVersion) == "" {
		return errors.New("missing immutable experiment metadata")
	}
	if _, ok := scenarioClasses[result.ScenarioClass]; !ok {
		return errors.New("unknown scenario class")
	}
	if result.Client != "claude-code" && result.Client != "opencode" && result.Client != "codex" {
		return errors.New("unknown client")
	}
	if result.Protocol != "anthropic-messages" && result.Protocol != "openai-chat" && result.Protocol != "openai-responses" {
		return errors.New("unknown protocol")
	}
	if result.Status != "pass" && result.Status != "fail" && result.Status != "blocked" && result.Status != "inconclusive" {
		return errors.New("unknown status")
	}
	if result.DurationMS < 0 || result.ResponseHeadersMS < 0 || result.FirstByteMS < 0 {
		return errors.New("negative latency")
	}
	return nil
}

func summarize(results []loadResult, minimumSuccessRate float64, minimumVirtualUsers int, minimumTokenSlots int, maximumDurationP99MS int64) loadReport {
	report := loadReport{
		Status:               "pass",
		ExperimentID:         results[0].ExperimentID,
		HarnessVersion:       results[0].HarnessVersion,
		RequestedModel:       results[0].RequestedModel,
		CandidateHash:        results[0].CandidateHash,
		RouterImage:          results[0].RouterImage,
		RouterConfigHash:     results[0].RouterConfigHash,
		RouterThreshold:      results[0].RouterThreshold,
		TaxonomyVersion:      results[0].TaxonomyVersion,
		Total:                len(results),
		Clients:              make(map[string]int),
		Protocols:            make(map[string]int),
		ScenarioClasses:      make(map[string]int),
		MinimumSuccessRate:   minimumSuccessRate,
		MinimumVirtualUsers:  minimumVirtualUsers,
		MinimumTokenSlots:    minimumTokenSlots,
		MaximumDurationP99MS: maximumDurationP99MS,
		GateFailures:         []string{},
	}
	virtualUsers := make(map[string]struct{})
	tokenSlots := make(map[int]struct{})
	requestIDs := make(map[string]int)
	sequences := make(map[int]int)
	mixedMetadata := false
	durations := make([]int64, 0, len(results))
	responseHeaders := make([]int64, 0, len(results))
	firstBytes := make([]int64, 0, len(results))
	for _, result := range results {
		if result.ExperimentID != report.ExperimentID || result.HarnessVersion != report.HarnessVersion ||
			result.RequestedModel != report.RequestedModel || result.CandidateHash != report.CandidateHash ||
			result.RouterImage != report.RouterImage || result.RouterConfigHash != report.RouterConfigHash ||
			result.RouterThreshold != report.RouterThreshold || result.TaxonomyVersion != report.TaxonomyVersion {
			mixedMetadata = true
		}
		sequences[result.Sequence]++
		report.Clients[result.Client]++
		report.Protocols[result.Protocol]++
		report.ScenarioClasses[result.ScenarioClass]++
		virtualUsers[result.VirtualUser] = struct{}{}
		tokenSlots[result.TokenSlot] = struct{}{}
		switch result.Status {
		case "pass":
			report.Statuses.Pass++
			durations = append(durations, result.DurationMS)
			responseHeaders = append(responseHeaders, result.ResponseHeadersMS)
			firstBytes = append(firstBytes, result.FirstByteMS)
		case "fail":
			report.Statuses.Fail++
		case "blocked":
			report.Statuses.Blocked++
		case "inconclusive":
			report.Statuses.Inconclusive++
		}
		requestID := strings.TrimSpace(result.RequestID)
		if requestID == "" {
			if result.Status == "pass" {
				report.PassingWithoutRequestID++
			}
		} else {
			requestIDs[requestID]++
		}
		if len(result.Failures) > 0 || result.Status == "fail" {
			report.AssertionFailureResults++
		}
	}
	report.SuccessRate = float64(report.Statuses.Pass) / float64(report.Total)
	report.VirtualUsers = len(virtualUsers)
	report.TokenSlots = len(tokenSlots)
	report.UniqueRequestIDs = len(requestIDs)
	for _, count := range requestIDs {
		if count > 1 {
			report.DuplicateRequestIDs += count - 1
		}
	}
	for _, count := range sequences {
		if count > 1 {
			report.DuplicateSequences += count - 1
		}
	}
	for sequence := 1; sequence <= report.Total; sequence++ {
		if sequences[sequence] == 0 {
			report.MissingSequences++
		}
	}
	report.Duration = percentiles(durations)
	report.ResponseHeaders = percentiles(responseHeaders)
	report.FirstByte = percentiles(firstBytes)

	if report.SuccessRate < minimumSuccessRate {
		report.GateFailures = append(report.GateFailures, "success_rate_below_minimum")
	}
	if report.VirtualUsers < minimumVirtualUsers {
		report.GateFailures = append(report.GateFailures, "virtual_users_below_minimum")
	}
	if report.TokenSlots < minimumTokenSlots {
		report.GateFailures = append(report.GateFailures, "token_slots_below_minimum")
	}
	if report.DuplicateRequestIDs > 0 {
		report.GateFailures = append(report.GateFailures, "duplicate_request_id")
	}
	if report.DuplicateSequences > 0 || report.MissingSequences > 0 {
		report.GateFailures = append(report.GateFailures, "invalid_result_sequence")
	}
	if mixedMetadata {
		report.GateFailures = append(report.GateFailures, "mixed_experiment_metadata")
	}
	if report.PassingWithoutRequestID > 0 {
		report.GateFailures = append(report.GateFailures, "passing_request_id_missing")
	}
	if report.AssertionFailureResults > 0 {
		report.GateFailures = append(report.GateFailures, "protocol_assertion_failure")
	}
	if maximumDurationP99MS > 0 && report.Duration.P99 > maximumDurationP99MS {
		report.GateFailures = append(report.GateFailures, "duration_p99_above_maximum")
	}
	if len(report.GateFailures) > 0 {
		report.Status = "fail"
	}
	return report
}

func percentiles(values []int64) latencySummary {
	if len(values) == 0 {
		return latencySummary{}
	}
	sorted := append([]int64(nil), values...)
	sort.Slice(sorted, func(left int, right int) bool { return sorted[left] < sorted[right] })
	return latencySummary{
		P50: nearestRank(sorted, 0.50),
		P95: nearestRank(sorted, 0.95),
		P99: nearestRank(sorted, 0.99),
	}
}

func nearestRank(sorted []int64, percentile float64) int64 {
	index := int(math.Ceil(percentile*float64(len(sorted)))) - 1
	index = max(0, min(index, len(sorted)-1))
	return sorted[index]
}

func writeRestricted(path string, raw []byte) error {
	file, err := os.OpenFile(filepath.Clean(path), os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return fmt.Errorf("open report: %w", err)
	}
	if err := file.Chmod(0o600); err != nil {
		return fmt.Errorf("restrict report permissions: %w", errors.Join(err, file.Close()))
	}
	if _, err := file.Write(raw); err != nil {
		return fmt.Errorf("write report: %w", errors.Join(err, file.Close()))
	}
	if err := file.Close(); err != nil {
		return fmt.Errorf("close report: %w", err)
	}
	return nil
}
