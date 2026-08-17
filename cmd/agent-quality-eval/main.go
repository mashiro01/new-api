package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"math"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
)

const (
	harnessVersion       = "agent-quality-v2"
	maxHTTPResponseBytes = 4 << 20
	maxToolResultBytes   = 32 << 10
	maxFileReadBytes     = 64 << 10
	maxFileWriteBytes    = 256 << 10
	maxListedFiles       = 500
)

type manifest struct {
	ExperimentID        string `json:"experiment_id"`
	CandidateConfigHash string `json:"candidate_config_hash"`
	RouterImage         string `json:"router_image"`
	RouterConfigHash    string `json:"router_config_hash"`
	RouterThreshold     string `json:"router_threshold"`
	TaxonomyVersion     string `json:"taxonomy_version"`
	Repetitions         int    `json:"repetitions"`
	MaxTurns            int    `json:"max_turns"`
	MaxOutputTokens     int    `json:"max_output_tokens"`
	MaxTotalTokens      int    `json:"max_total_tokens_per_case"`
	TurnTimeoutSeconds  int    `json:"turn_timeout_seconds"`
	Arms                []arm  `json:"arms"`
	Tasks               []task `json:"tasks"`
}

type arm struct {
	ID    string `json:"id"`
	Model string `json:"model"`
	Mode  string `json:"mode"`
}

type task struct {
	ID      string   `json:"id"`
	Fixture string   `json:"fixture"`
	Prompt  string   `json:"prompt"`
	Tags    []string `json:"tags"`
}

type matrixCase struct {
	Arm        arm
	Task       task
	Repetition int
	Sequence   int
}

type evaluationResult struct {
	ExperimentID          string         `json:"experiment_id"`
	HarnessVersion        string         `json:"harness_version"`
	CandidateConfigHash   string         `json:"candidate_config_hash"`
	RouterImage           string         `json:"router_image"`
	RouterConfigHash      string         `json:"router_config_hash"`
	RouterThreshold       string         `json:"router_threshold"`
	TaxonomyVersion       string         `json:"taxonomy_version"`
	ArmID                 string         `json:"arm_id"`
	ArmMode               string         `json:"arm_mode"`
	TaskID                string         `json:"task_id"`
	Tags                  []string       `json:"tags"`
	Repetition            int            `json:"repetition"`
	Sequence              int            `json:"sequence"`
	PromptSHA256          string         `json:"prompt_sha256"`
	FixtureSHA256         string         `json:"fixture_sha256"`
	Status                string         `json:"status"`
	TaskPassed            bool           `json:"task_passed"`
	Turns                 int            `json:"turns"`
	ToolCalls             int            `json:"tool_calls"`
	DurationMS            int64          `json:"duration_ms"`
	ResponseHeadersMS     int64          `json:"response_headers_ms"`
	RouterLatencyMS       int64          `json:"router_latency_ms,omitempty"`
	PostRouteHeadersMS    int64          `json:"post_route_response_headers_ms,omitempty"`
	RequestTranslationMS  int64          `json:"request_translation_ms,omitempty"`
	InferredUpstreamMS    int64          `json:"inferred_upstream_ms,omitempty"`
	PostUpstreamHeadersMS int64          `json:"post_upstream_response_headers_ms,omitempty"`
	VisibleModelMismatch  bool           `json:"visible_model_mismatch"`
	RequestIDs            []string       `json:"request_ids"`
	TurnMetrics           []turnMetric   `json:"turn_metrics"`
	Usage                 map[string]int `json:"usage"`
	ErrorClass            string         `json:"error_class,omitempty"`
	HTTPErrorType         string         `json:"http_error_type,omitempty"`
	HTTPErrorCode         string         `json:"http_error_code,omitempty"`
}

type turnMetric struct {
	Turn                      int      `json:"turn"`
	RequestID                 string   `json:"request_id,omitempty"`
	SelectedModel             string   `json:"selected_model,omitempty"`
	HTTPStatus                int      `json:"http_status,omitempty"`
	DurationMS                int64    `json:"duration_ms"`
	ResponseHeadersMS         int64    `json:"response_headers_ms"`
	RouterLatencyMS           int64    `json:"router_latency_ms,omitempty"`
	PostRouteHeadersMS        int64    `json:"post_route_response_headers_ms,omitempty"`
	RequestTranslationMS      int64    `json:"request_translation_ms,omitempty"`
	UpstreamResponseHeadersMS int64    `json:"upstream_response_headers_ms,omitempty"`
	InferredUpstreamMS        int64    `json:"inferred_upstream_ms,omitempty"`
	PostUpstreamHeadersMS     int64    `json:"post_upstream_response_headers_ms,omitempty"`
	ResponseReadMS            int64    `json:"response_read_ms"`
	InputTokens               int      `json:"input_tokens"`
	OutputTokens              int      `json:"output_tokens"`
	CacheReadTokens           int      `json:"cache_read_tokens"`
	CacheWriteTokens          int      `json:"cache_write_tokens"`
	ToolNames                 []string `json:"tool_names"`
	ToolOutcomes              []string `json:"tool_outcomes"`
	ErrorClass                string   `json:"error_class,omitempty"`
	HTTPErrorType             string   `json:"http_error_type,omitempty"`
	HTTPErrorCode             string   `json:"http_error_code,omitempty"`
}

type responsesCall struct {
	Response                  responsesResponse
	RequestID                 string
	SelectedModel             string
	HTTPStatus                int
	DurationMS                int64
	ResponseHeadersMS         int64
	RouterLatencyMS           int64
	PostRouteHeadersMS        int64
	RequestTranslationMS      int64
	UpstreamResponseHeadersMS int64
	InferredUpstreamMS        int64
	PostUpstreamHeadersMS     int64
	ResponseReadMS            int64
	HTTPErrorType             string
	HTTPErrorCode             string
}

type armSummary struct {
	Runs         int     `json:"runs"`
	Passed       int     `json:"passed"`
	PassRate     float64 `json:"pass_rate"`
	P50LatencyMS int64   `json:"p50_latency_ms"`
	P95LatencyMS int64   `json:"p95_latency_ms"`
}

type evaluationSummary struct {
	ExperimentID string                `json:"experiment_id"`
	Complete     bool                  `json:"complete"`
	Runs         int                   `json:"runs"`
	Passed       int                   `json:"passed"`
	ByArm        map[string]armSummary `json:"by_arm"`
}

type responsesRequest struct {
	Model           string           `json:"model"`
	Input           []any            `json:"input"`
	Tools           []map[string]any `json:"tools"`
	ToolChoice      string           `json:"tool_choice"`
	MaxOutputTokens int              `json:"max_output_tokens"`
}

type responsesResponse struct {
	Model  string           `json:"model"`
	Output []map[string]any `json:"output"`
	Usage  map[string]any   `json:"usage"`
}

type toolArguments struct {
	Path    string `json:"path"`
	Content string `json:"content"`
}

type runFailure struct {
	class   string
	blocked bool
	err     error
}

func (failure *runFailure) Error() string { return failure.err.Error() }
func (failure *runFailure) Unwrap() error { return failure.err }

func main() {
	manifestPath := flag.String("manifest", "eval/quality/manifest.example.json", "quality matrix manifest")
	baseURL := flag.String("base-url", "http://127.0.0.1:3000", "new-api base URL")
	outputPath := flag.String("out", "", "redacted JSONL result path")
	timeout := flag.Duration("timeout", 10*time.Minute, "timeout for each task run")
	flag.Parse()

	token := strings.TrimSpace(os.Getenv("NEW_API_QUALITY_TOKEN"))
	if token == "" || strings.TrimSpace(*outputPath) == "" || *timeout <= 0 {
		fmt.Fprintln(os.Stderr, "NEW_API_QUALITY_TOKEN, -out and a positive -timeout are required")
		os.Exit(2)
	}
	validatedBaseURL, err := validateBaseURL(*baseURL)
	if err != nil {
		fmt.Fprintln(os.Stderr, "invalid base URL:", err)
		os.Exit(2)
	}
	configuration, manifestDir, err := loadManifest(*manifestPath)
	if err != nil {
		fmt.Fprintln(os.Stderr, "load manifest:", err)
		os.Exit(2)
	}
	output, err := os.OpenFile(filepath.Clean(*outputPath), os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		fmt.Fprintln(os.Stderr, "open output:", err)
		os.Exit(2)
	}
	defer output.Close()

	client := &http.Client{Timeout: *timeout}
	results := make([]evaluationResult, 0, len(configuration.Arms)*len(configuration.Tasks)*configuration.Repetitions)
	quarantinedArms := make(map[string]struct{})
	for _, item := range buildMatrix(configuration) {
		var result evaluationResult
		if _, quarantined := quarantinedArms[item.Arm.ID]; quarantined {
			result = quarantinedResult(configuration, manifestDir, item)
		} else {
			ctx, cancel := context.WithTimeout(context.Background(), *timeout)
			result = runCase(ctx, client, validatedBaseURL, token, configuration, manifestDir, item)
			cancel()
			if shouldQuarantineArm(result) {
				quarantinedArms[item.Arm.ID] = struct{}{}
			}
		}
		results = append(results, result)
		raw, marshalErr := common.Marshal(result)
		if marshalErr != nil {
			fmt.Fprintln(os.Stderr, "marshal result:", marshalErr)
			os.Exit(2)
		}
		if _, err := output.Write(append(raw, '\n')); err != nil {
			fmt.Fprintln(os.Stderr, "write result:", err)
			os.Exit(2)
		}
	}
	if err := output.Sync(); err != nil {
		fmt.Fprintln(os.Stderr, "sync output:", err)
		os.Exit(2)
	}
	summary := summarize(configuration, results)
	raw, err := common.Marshal(summary)
	if err != nil {
		fmt.Fprintln(os.Stderr, "marshal summary:", err)
		os.Exit(2)
	}
	fmt.Println(string(raw))
	if !summary.Complete {
		os.Exit(1)
	}
}

func validateBaseURL(raw string) (string, error) {
	parsed, err := url.Parse(strings.TrimSpace(raw))
	if err != nil {
		return "", err
	}
	if parsed.User != nil || parsed.RawQuery != "" || parsed.Fragment != "" ||
		(parsed.Path != "" && parsed.Path != "/") {
		return "", errors.New("credentials, API path, query and fragment are not allowed")
	}
	hostname := parsed.Hostname()
	if hostname == "" || parsed.Host == "" {
		return "", errors.New("host is required")
	}
	if parsed.Scheme != "https" {
		ip := net.ParseIP(hostname)
		if parsed.Scheme != "http" || (hostname != "localhost" && (ip == nil || !ip.IsLoopback())) {
			return "", errors.New("HTTPS is required except for loopback HTTP")
		}
	}
	return strings.TrimRight(parsed.String(), "/"), nil
}

func loadManifest(path string) (manifest, string, error) {
	cleanPath, err := filepath.Abs(filepath.Clean(path))
	if err != nil {
		return manifest{}, "", err
	}
	raw, err := os.ReadFile(cleanPath)
	if err != nil {
		return manifest{}, "", err
	}
	var configuration manifest
	if err := common.Unmarshal(raw, &configuration); err != nil {
		return manifest{}, "", err
	}
	if err := validateManifest(configuration); err != nil {
		return manifest{}, "", err
	}
	return configuration, filepath.Dir(cleanPath), nil
}

func validateManifest(configuration manifest) error {
	if strings.TrimSpace(configuration.ExperimentID) == "" || strings.TrimSpace(configuration.CandidateConfigHash) == "" ||
		strings.TrimSpace(configuration.RouterImage) == "" || strings.TrimSpace(configuration.RouterConfigHash) == "" ||
		strings.TrimSpace(configuration.RouterThreshold) == "" || strings.TrimSpace(configuration.TaxonomyVersion) == "" {
		return errors.New("manifest experiment and version identity is incomplete")
	}
	if configuration.Repetitions < 1 || configuration.Repetitions > 20 || configuration.MaxTurns < 1 || configuration.MaxTurns > 50 ||
		configuration.MaxOutputTokens < 1 || configuration.MaxOutputTokens > 32768 || configuration.MaxTotalTokens < configuration.MaxOutputTokens ||
		configuration.MaxTotalTokens > 1_000_000 || configuration.TurnTimeoutSeconds < 1 || configuration.TurnTimeoutSeconds > 300 ||
		len(configuration.Arms) < 2 || len(configuration.Tasks) == 0 {
		return errors.New("manifest matrix bounds are invalid")
	}
	armIDs := make(map[string]struct{}, len(configuration.Arms))
	models := make(map[string]struct{}, len(configuration.Arms))
	modes := make(map[string]int, 2)
	for _, item := range configuration.Arms {
		if strings.TrimSpace(item.ID) == "" || strings.TrimSpace(item.Model) == "" ||
			(item.Mode != "fixed" && item.Mode != "semantic-auto") {
			return errors.New("manifest contains an invalid arm")
		}
		if _, exists := armIDs[item.ID]; exists {
			return fmt.Errorf("duplicate arm ID %q", item.ID)
		}
		if _, exists := models[item.Model]; exists {
			return fmt.Errorf("duplicate arm model %q", item.Model)
		}
		armIDs[item.ID] = struct{}{}
		models[item.Model] = struct{}{}
		modes[item.Mode]++
	}
	if modes["fixed"] == 0 || modes["semantic-auto"] != 1 {
		return errors.New("manifest requires fixed arms and exactly one semantic-auto arm")
	}
	taskIDs := make(map[string]struct{}, len(configuration.Tasks))
	for _, item := range configuration.Tasks {
		if strings.TrimSpace(item.ID) == "" || strings.TrimSpace(item.Fixture) == "" || strings.TrimSpace(item.Prompt) == "" {
			return errors.New("manifest contains an invalid task")
		}
		if _, exists := taskIDs[item.ID]; exists {
			return fmt.Errorf("duplicate task ID %q", item.ID)
		}
		taskIDs[item.ID] = struct{}{}
	}
	return nil
}

func buildMatrix(configuration manifest) []matrixCase {
	cases := make([]matrixCase, 0, len(configuration.Arms)*len(configuration.Tasks)*configuration.Repetitions)
	for repetition := 1; repetition <= configuration.Repetitions; repetition++ {
		for _, task := range configuration.Tasks {
			for _, arm := range configuration.Arms {
				cases = append(cases, matrixCase{Arm: arm, Task: task, Repetition: repetition})
			}
		}
	}
	sort.SliceStable(cases, func(i, j int) bool {
		left := sha256.Sum256([]byte(fmt.Sprintf("%s\x00%s\x00%s\x00%d", configuration.ExperimentID,
			cases[i].Task.ID, cases[i].Arm.ID, cases[i].Repetition)))
		right := sha256.Sum256([]byte(fmt.Sprintf("%s\x00%s\x00%s\x00%d", configuration.ExperimentID,
			cases[j].Task.ID, cases[j].Arm.ID, cases[j].Repetition)))
		return bytes.Compare(left[:], right[:]) < 0
	})
	for index := range cases {
		cases[index].Sequence = index + 1
	}
	return cases
}

func runCase(ctx context.Context, client *http.Client, baseURL, token string, configuration manifest, manifestDir string, item matrixCase) (result evaluationResult) {
	result = evaluationResult{
		ExperimentID: configuration.ExperimentID, HarnessVersion: harnessVersion,
		CandidateConfigHash: configuration.CandidateConfigHash, RouterImage: configuration.RouterImage,
		RouterConfigHash: configuration.RouterConfigHash, RouterThreshold: configuration.RouterThreshold,
		TaxonomyVersion: configuration.TaxonomyVersion, ArmID: item.Arm.ID, ArmMode: item.Arm.Mode,
		TaskID: item.Task.ID, Tags: append([]string(nil), item.Task.Tags...), Repetition: item.Repetition,
		Sequence: item.Sequence, Status: "inconclusive", RequestIDs: []string{}, TurnMetrics: []turnMetric{}, Usage: map[string]int{},
	}
	started := time.Now()
	defer func() { result.DurationMS = time.Since(started).Milliseconds() }()
	fixturePath := resolveManifestPath(manifestDir, item.Task.Fixture)
	promptPath := resolveManifestPath(manifestDir, item.Task.Prompt)
	prompt, err := os.ReadFile(promptPath)
	if err != nil {
		result.ErrorClass = "fixture"
		return result
	}
	promptDigest := sha256.Sum256(prompt)
	result.PromptSHA256 = fmt.Sprintf("%x", promptDigest)
	result.FixtureSHA256, err = hashFixture(fixturePath)
	if err != nil {
		result.ErrorClass = "fixture"
		return result
	}
	workspace, err := os.MkdirTemp("", "new-api-agent-quality-*")
	if err != nil {
		result.ErrorClass = "workspace"
		return result
	}
	defer os.RemoveAll(workspace)
	if err := copyFixture(fixturePath, workspace); err != nil {
		result.ErrorClass = "fixture"
		return result
	}

	input := []any{map[string]any{
		"role": "user", "content": []any{map[string]any{"type": "input_text", "text": string(prompt)}},
	}}
	for turn := 1; turn <= configuration.MaxTurns; turn++ {
		result.Turns = turn
		turnCtx, cancelTurn := context.WithTimeout(ctx, time.Duration(configuration.TurnTimeoutSeconds)*time.Second)
		call, failure := callResponses(turnCtx, client, baseURL, token, item.Arm.Model,
			input, configuration.MaxOutputTokens)
		cancelTurn()
		metric := turnMetric{
			Turn: turn, RequestID: call.RequestID, SelectedModel: call.SelectedModel,
			HTTPStatus: call.HTTPStatus, DurationMS: call.DurationMS,
			ResponseHeadersMS: call.ResponseHeadersMS, ResponseReadMS: call.ResponseReadMS,
			RouterLatencyMS: call.RouterLatencyMS, PostRouteHeadersMS: call.PostRouteHeadersMS,
			RequestTranslationMS: call.RequestTranslationMS, UpstreamResponseHeadersMS: call.UpstreamResponseHeadersMS,
			InferredUpstreamMS: call.InferredUpstreamMS, PostUpstreamHeadersMS: call.PostUpstreamHeadersMS,
			HTTPErrorType: call.HTTPErrorType, HTTPErrorCode: call.HTTPErrorCode,
			ToolNames: []string{}, ToolOutcomes: []string{},
		}
		result.ResponseHeadersMS += call.ResponseHeadersMS
		result.RouterLatencyMS += call.RouterLatencyMS
		result.PostRouteHeadersMS += call.PostRouteHeadersMS
		result.RequestTranslationMS += call.RequestTranslationMS
		result.InferredUpstreamMS += call.InferredUpstreamMS
		result.PostUpstreamHeadersMS += call.PostUpstreamHeadersMS
		if call.RequestID != "" {
			result.RequestIDs = append(result.RequestIDs, call.RequestID)
		}
		if failure != nil {
			metric.ErrorClass = failure.class
			result.TurnMetrics = append(result.TurnMetrics, metric)
			result.ErrorClass = failure.class
			result.HTTPErrorType = call.HTTPErrorType
			result.HTTPErrorCode = call.HTTPErrorCode
			if failure.blocked {
				result.Status = "blocked"
			} else {
				result.Status = "fail"
			}
			return result
		}
		response := call.Response
		metric.InputTokens = responseInputTokens(response.Usage)
		metric.OutputTokens = responseCompletionTokens(response.Usage)
		metric.CacheReadTokens, metric.CacheWriteTokens = responseCacheTokens(response.Usage)
		calls := functionCalls(response.Output)
		for _, call := range calls {
			metric.ToolNames = append(metric.ToolNames, call.name)
		}
		mergeUsage(result.Usage, response.Usage)
		if responseCompletionTokens(response.Usage) > configuration.MaxOutputTokens {
			result.Status = "fail"
			result.ErrorClass = "output_limit_violation"
			metric.ErrorClass = result.ErrorClass
			result.TurnMetrics = append(result.TurnMetrics, metric)
			return result
		}
		if normalizedTotalTokens(result.Usage) > configuration.MaxTotalTokens {
			result.Status = "fail"
			result.ErrorClass = "token_budget_exceeded"
			metric.ErrorClass = result.ErrorClass
			result.TurnMetrics = append(result.TurnMetrics, metric)
			return result
		}
		if item.Arm.Mode == "semantic-auto" && strings.TrimSpace(response.Model) != item.Arm.Model {
			result.Status = "fail"
			result.ErrorClass = "model_identity"
			result.VisibleModelMismatch = true
			metric.ErrorClass = result.ErrorClass
			result.TurnMetrics = append(result.TurnMetrics, metric)
			return result
		}
		input = append(input, mapsToAny(response.Output)...)
		if len(calls) == 0 {
			passed, _, verifyErr := verifyWorkspace(ctx, workspace)
			result.TaskPassed = passed
			if verifyErr != nil {
				result.Status = "inconclusive"
				result.ErrorClass = "verifier"
			} else if passed {
				result.Status = "pass"
			} else {
				result.Status = "fail"
				result.ErrorClass = "task"
			}
			result.TurnMetrics = append(result.TurnMetrics, metric)
			return result
		}
		for _, call := range calls {
			result.ToolCalls++
			output := executeTool(ctx, workspace, call.name, call.arguments)
			metric.ToolOutcomes = append(metric.ToolOutcomes, toolOutcome(output))
			if strings.HasPrefix(output, "tests_passed") {
				result.TurnMetrics = append(result.TurnMetrics, metric)
				result.TaskPassed = true
				result.Status = "pass"
				return result
			}
			input = append(input, map[string]any{
				"type": "function_call_output", "call_id": call.callID, "output": output,
			})
		}
		result.TurnMetrics = append(result.TurnMetrics, metric)
	}
	result.Status = "fail"
	result.ErrorClass = "turn_limit"
	return result
}

func shouldQuarantineArm(result evaluationResult) bool {
	return result.Status == "blocked"
}

func quarantinedResult(configuration manifest, manifestDir string, item matrixCase) evaluationResult {
	result := evaluationResult{
		ExperimentID: configuration.ExperimentID, HarnessVersion: harnessVersion,
		CandidateConfigHash: configuration.CandidateConfigHash, RouterImage: configuration.RouterImage,
		RouterConfigHash: configuration.RouterConfigHash, RouterThreshold: configuration.RouterThreshold,
		TaxonomyVersion: configuration.TaxonomyVersion, ArmID: item.Arm.ID, ArmMode: item.Arm.Mode,
		TaskID: item.Task.ID, Tags: append([]string(nil), item.Task.Tags...), Repetition: item.Repetition,
		Sequence: item.Sequence, Status: "blocked", ErrorClass: "arm_quarantined", RequestIDs: []string{}, TurnMetrics: []turnMetric{}, Usage: map[string]int{},
	}
	prompt, err := os.ReadFile(resolveManifestPath(manifestDir, item.Task.Prompt))
	if err == nil {
		digest := sha256.Sum256(prompt)
		result.PromptSHA256 = fmt.Sprintf("%x", digest)
	}
	result.FixtureSHA256, _ = hashFixture(resolveManifestPath(manifestDir, item.Task.Fixture))
	return result
}

func resolveManifestPath(manifestDir, path string) string {
	path = filepath.Clean(path)
	if filepath.IsAbs(path) {
		return path
	}
	return filepath.Join(manifestDir, path)
}

func callResponses(ctx context.Context, client *http.Client, baseURL, token, model string, input []any, maxOutputTokens int) (responsesCall, *runFailure) {
	call := responsesCall{}
	body, err := common.Marshal(responsesRequest{
		Model: model, Input: input, Tools: qualityTools(), ToolChoice: "auto", MaxOutputTokens: maxOutputTokens,
	})
	if err != nil {
		return call, &runFailure{class: "request", err: err}
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, baseURL+"/v1/responses", bytes.NewReader(body))
	if err != nil {
		return call, &runFailure{class: "request", err: err}
	}
	request.Header.Set("Authorization", "Bearer "+token)
	request.Header.Set("Content-Type", "application/json")
	started := time.Now()
	response, err := client.Do(request)
	call.ResponseHeadersMS = time.Since(started).Milliseconds()
	if err != nil {
		call.DurationMS = time.Since(started).Milliseconds()
		if errors.Is(ctx.Err(), context.DeadlineExceeded) {
			return call, &runFailure{class: "turn_timeout", err: err}
		}
		return call, &runFailure{class: "transport", blocked: true, err: err}
	}
	defer response.Body.Close()
	call.RequestID = firstHeader(response.Header, "X-Oneapi-Request-Id", "X-Request-Id")
	call.SelectedModel = strings.TrimSpace(response.Header.Get("X-Vsr-Selected-Model"))
	routingLatencyValue := strings.TrimSpace(response.Header.Get("X-Vsr-Routing-Latency-Ms"))
	call.RouterLatencyMS, _ = strconv.ParseInt(routingLatencyValue, 10, 64)
	if call.RouterLatencyMS < 0 {
		call.RouterLatencyMS = 0
	}
	if routingLatencyValue != "" {
		call.PostRouteHeadersMS = max(call.ResponseHeadersMS-call.RouterLatencyMS, 0)
	}
	call.RequestTranslationMS, _ = strconv.ParseInt(strings.TrimSpace(response.Header.Get("X-Vsr-Request-Translation-Latency-Ms")), 10, 64)
	upstreamHeadersValue := strings.TrimSpace(response.Header.Get("X-Vsr-Upstream-Response-Headers-Ms"))
	call.UpstreamResponseHeadersMS, _ = strconv.ParseInt(upstreamHeadersValue, 10, 64)
	if call.RequestTranslationMS < 0 {
		call.RequestTranslationMS = 0
	}
	if call.UpstreamResponseHeadersMS < 0 {
		call.UpstreamResponseHeadersMS = 0
	}
	if upstreamHeadersValue != "" {
		call.InferredUpstreamMS = max(call.UpstreamResponseHeadersMS-call.RouterLatencyMS, 0)
		call.PostUpstreamHeadersMS = max(call.ResponseHeadersMS-call.UpstreamResponseHeadersMS, 0)
	}
	call.HTTPStatus = response.StatusCode
	readStarted := time.Now()
	data, err := io.ReadAll(io.LimitReader(response.Body, maxHTTPResponseBytes+1))
	call.ResponseReadMS = time.Since(readStarted).Milliseconds()
	call.DurationMS = time.Since(started).Milliseconds()
	if err != nil {
		return call, &runFailure{class: "response_read", err: err}
	}
	if len(data) > maxHTTPResponseBytes {
		return call, &runFailure{class: "response_truncated", err: errors.New("response exceeds limit")}
	}
	if response.StatusCode < http.StatusOK || response.StatusCode >= http.StatusMultipleChoices {
		var envelope map[string]any
		if common.Unmarshal(data, &envelope) == nil {
			if errorObject, ok := envelope["error"].(map[string]any); ok {
				call.HTTPErrorType, _ = errorObject["type"].(string)
				switch code := errorObject["code"].(type) {
				case string:
					call.HTTPErrorCode = code
				case float64:
					call.HTTPErrorCode = strconv.FormatFloat(code, 'f', -1, 64)
				}
			}
		}
		blocked := response.StatusCode == http.StatusUnauthorized || response.StatusCode == http.StatusForbidden || response.StatusCode == http.StatusNotFound
		return call, &runFailure{class: "http_status", blocked: blocked, err: fmt.Errorf("gateway status %d", response.StatusCode)}
	}
	if err := common.Unmarshal(data, &call.Response); err != nil {
		return call, &runFailure{class: "response_decode", err: err}
	}
	return call, nil
}

type functionCall struct {
	callID    string
	name      string
	arguments string
}

func functionCalls(output []map[string]any) []functionCall {
	calls := make([]functionCall, 0)
	for _, item := range output {
		if item["type"] != "function_call" {
			continue
		}
		callID, _ := item["call_id"].(string)
		name, _ := item["name"].(string)
		arguments, _ := item["arguments"].(string)
		if callID != "" && name != "" {
			calls = append(calls, functionCall{callID: callID, name: name, arguments: arguments})
		}
	}
	return calls
}

func qualityTools() []map[string]any {
	pathParameters := map[string]any{
		"type": "object", "properties": map[string]any{"path": map[string]any{"type": "string"}}, "required": []string{"path"},
	}
	return []map[string]any{
		{"type": "function", "name": "list_files", "description": "List regular files in the workspace", "parameters": map[string]any{"type": "object", "properties": map[string]any{}}},
		{"type": "function", "name": "read_file", "description": "Read one UTF-8 workspace file", "parameters": pathParameters},
		{"type": "function", "name": "write_file", "description": "Replace one UTF-8 workspace file", "parameters": map[string]any{
			"type": "object", "properties": map[string]any{"path": map[string]any{"type": "string"}, "content": map[string]any{"type": "string"}}, "required": []string{"path", "content"},
		}},
		{"type": "function", "name": "run_tests", "description": "Run the fixed go test ./... verifier", "parameters": map[string]any{"type": "object", "properties": map[string]any{}}},
	}
}

func executeTool(ctx context.Context, workspace, name, rawArguments string) string {
	var arguments toolArguments
	if strings.TrimSpace(rawArguments) != "" {
		if err := common.UnmarshalJsonStr(rawArguments, &arguments); err != nil {
			return "tool_error: invalid arguments"
		}
	}
	switch name {
	case "list_files":
		files := make([]string, 0)
		err := filepath.WalkDir(workspace, func(path string, entry fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if entry.IsDir() {
				if path != workspace && strings.HasPrefix(entry.Name(), ".") {
					return filepath.SkipDir
				}
				return nil
			}
			if entry.Type().IsRegular() {
				relative, relErr := filepath.Rel(workspace, path)
				if relErr != nil {
					return relErr
				}
				files = append(files, filepath.ToSlash(relative))
				if len(files) > maxListedFiles {
					return errors.New("file list exceeds limit")
				}
			}
			return nil
		})
		if err != nil {
			return "tool_error: cannot list files"
		}
		sort.Strings(files)
		return strings.Join(files, "\n")
	case "read_file":
		path, err := safeWorkspacePath(workspace, arguments.Path)
		if err != nil {
			return "tool_error: invalid path"
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return "tool_error: cannot read file"
		}
		if len(data) > maxFileReadBytes {
			return string(data[:maxFileReadBytes]) + "\n[truncated]"
		}
		return string(data)
	case "write_file":
		if len(arguments.Content) > maxFileWriteBytes {
			return "tool_error: content exceeds limit"
		}
		baseName := filepath.Base(filepath.Clean(arguments.Path))
		if strings.HasSuffix(baseName, "_test.go") || baseName == "go.mod" || baseName == "go.sum" {
			return "tool_error: verifier files are read-only"
		}
		path, err := safeWorkspacePath(workspace, arguments.Path)
		if err != nil {
			return "tool_error: invalid path"
		}
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			return "tool_error: cannot create directory"
		}
		if err := os.WriteFile(path, []byte(arguments.Content), 0o600); err != nil {
			return "tool_error: cannot write file"
		}
		return "ok"
	case "run_tests":
		passed, output, err := verifyWorkspace(ctx, workspace)
		if err != nil {
			return "tool_error: verifier unavailable"
		}
		if passed {
			return "tests_passed\n" + output
		}
		return "tests_failed\n" + output
	default:
		return "tool_error: unknown tool"
	}
}

func toolOutcome(output string) string {
	switch {
	case strings.HasPrefix(output, "tests_passed"):
		return "tests_passed"
	case strings.HasPrefix(output, "tests_failed"):
		return "tests_failed"
	case strings.HasPrefix(output, "tool_error"):
		return "tool_error"
	default:
		return "ok"
	}
}

func safeWorkspacePath(workspace, requested string) (string, error) {
	requested = filepath.Clean(strings.TrimSpace(requested))
	if requested == "." || filepath.IsAbs(requested) {
		return "", errors.New("invalid workspace path")
	}
	path := filepath.Join(workspace, requested)
	relative, err := filepath.Rel(workspace, path)
	if err != nil || relative == ".." || strings.HasPrefix(relative, ".."+string(filepath.Separator)) {
		return "", errors.New("workspace path escapes root")
	}
	return path, nil
}

func verifyWorkspace(ctx context.Context, workspace string) (bool, string, error) {
	command := exec.CommandContext(ctx, "go", "test", "./...")
	command.Dir = workspace
	var output bytes.Buffer
	command.Stdout = io.Writer(&limitedWriter{writer: &output, remaining: maxToolResultBytes})
	command.Stderr = io.Writer(&limitedWriter{writer: &output, remaining: maxToolResultBytes})
	err := command.Run()
	if err == nil {
		return true, output.String(), nil
	}
	var exitError *exec.ExitError
	if errors.As(err, &exitError) {
		return false, output.String(), nil
	}
	return false, output.String(), err
}

type limitedWriter struct {
	writer    io.Writer
	remaining int
}

func (writer *limitedWriter) Write(data []byte) (int, error) {
	original := len(data)
	if writer.remaining <= 0 {
		return original, nil
	}
	if len(data) > writer.remaining {
		data = data[:writer.remaining]
	}
	_, err := writer.writer.Write(data)
	writer.remaining -= len(data)
	return original, err
}

func copyFixture(source, destination string) error {
	return filepath.WalkDir(source, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		relative, err := filepath.Rel(source, path)
		if err != nil {
			return err
		}
		target := filepath.Join(destination, relative)
		if entry.Type()&os.ModeSymlink != 0 {
			return errors.New("fixture symlinks are not allowed")
		}
		if entry.IsDir() {
			return os.MkdirAll(target, 0o700)
		}
		if !entry.Type().IsRegular() {
			return errors.New("fixture contains a non-regular file")
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		return os.WriteFile(target, data, 0o600)
	})
}

func hashFixture(root string) (string, error) {
	files := make([]string, 0)
	if err := filepath.WalkDir(root, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if entry.Type()&os.ModeSymlink != 0 {
			return errors.New("fixture symlinks are not allowed")
		}
		if entry.Type().IsRegular() {
			files = append(files, path)
		}
		return nil
	}); err != nil {
		return "", err
	}
	sort.Strings(files)
	hash := sha256.New()
	for _, path := range files {
		relative, err := filepath.Rel(root, path)
		if err != nil {
			return "", err
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return "", err
		}
		hash.Write([]byte(filepath.ToSlash(relative)))
		hash.Write([]byte{0})
		hash.Write(data)
		hash.Write([]byte{0})
	}
	return fmt.Sprintf("%x", hash.Sum(nil)), nil
}

func mapsToAny(items []map[string]any) []any {
	result := make([]any, len(items))
	for index := range items {
		result[index] = items[index]
	}
	return result
}

func mergeUsage(destination map[string]int, source map[string]any) {
	for key, value := range source {
		if number, ok := value.(float64); ok && number >= 0 {
			destination[key] += int(number)
		}
	}
}

func responseCompletionTokens(usage map[string]any) int {
	return responseUsageInt(usage, "completion_tokens", "output_tokens")
}

func responseInputTokens(usage map[string]any) int {
	return responseUsageInt(usage, "input_tokens", "prompt_tokens")
}

func responseCacheTokens(usage map[string]any) (readTokens, writeTokens int) {
	readTokens = responseUsageInt(usage, "cache_read_tokens", "cached_tokens")
	writeTokens = responseUsageInt(usage, "cache_write_tokens", "cache_creation_input_tokens")
	readTokens = max(readTokens, nestedUsageInt(usage, "prompt_tokens_details", "cached_tokens"))
	readTokens = max(readTokens, nestedUsageInt(usage, "billing_usage", "claude_usage", "cache_read_input_tokens"))
	writeTokens = max(writeTokens, nestedUsageInt(usage, "billing_usage", "claude_usage", "cache_creation_input_tokens"))
	return readTokens, writeTokens
}

func responseUsageInt(usage map[string]any, keys ...string) int {
	value := 0
	for _, key := range keys {
		if number, ok := usage[key].(float64); ok && number > float64(value) {
			value = int(number)
		}
	}
	return value
}

func nestedUsageInt(usage map[string]any, path ...string) int {
	var current any = usage
	for _, key := range path {
		object, ok := current.(map[string]any)
		if !ok {
			return 0
		}
		current = object[key]
	}
	number, _ := current.(float64)
	if number < 0 {
		return 0
	}
	return int(number)
}

func normalizedTotalTokens(usage map[string]int) int {
	input := max(usage["input_tokens"], usage["prompt_tokens"])
	output := max(usage["output_tokens"], usage["completion_tokens"])
	if total := usage["total_tokens"]; total > input+output {
		return total
	}
	return input + output
}

func firstHeader(header http.Header, names ...string) string {
	for _, name := range names {
		if value := strings.TrimSpace(header.Get(name)); value != "" {
			return value
		}
	}
	return ""
}

func summarize(configuration manifest, results []evaluationResult) evaluationSummary {
	expected := len(configuration.Arms) * len(configuration.Tasks) * configuration.Repetitions
	summary := evaluationSummary{
		ExperimentID: configuration.ExperimentID, Complete: len(results) == expected,
		Runs: len(results), ByArm: make(map[string]armSummary, len(configuration.Arms)),
	}
	latencies := make(map[string][]int64, len(configuration.Arms))
	for _, result := range results {
		arm := summary.ByArm[result.ArmID]
		arm.Runs++
		if result.Status == "pass" && result.TaskPassed {
			arm.Passed++
			summary.Passed++
		}
		if result.Status == "blocked" || result.Status == "inconclusive" {
			summary.Complete = false
		}
		latencies[result.ArmID] = append(latencies[result.ArmID], result.DurationMS)
		summary.ByArm[result.ArmID] = arm
	}
	for armID, arm := range summary.ByArm {
		if arm.Runs > 0 {
			arm.PassRate = float64(arm.Passed) / float64(arm.Runs)
		}
		sort.Slice(latencies[armID], func(i, j int) bool { return latencies[armID][i] < latencies[armID][j] })
		arm.P50LatencyMS = percentile(latencies[armID], 0.50)
		arm.P95LatencyMS = percentile(latencies[armID], 0.95)
		summary.ByArm[armID] = arm
	}
	return summary
}

func percentile(values []int64, quantile float64) int64 {
	if len(values) == 0 {
		return 0
	}
	index := int(math.Ceil(float64(len(values))*quantile)) - 1
	index = max(0, min(index, len(values)-1))
	return values[index]
}
