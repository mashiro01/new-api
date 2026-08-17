package main

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"math"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/QuantumNous/new-api/common"
)

const (
	harnessVersion  = "client-e2e-v5"
	maxResponseSize = 4 << 20
)

var scenarioClasses = map[string]struct{}{
	"core":    {},
	"cache":   {},
	"context": {},
	"error":   {},
}

type scenario struct {
	ID                  string         `json:"id"`
	Class               string         `json:"scenario_class"`
	Protocol            string         `json:"protocol"`
	Path                string         `json:"path"`
	Stream              bool           `json:"stream,omitempty"`
	MinToolCalls        int            `json:"min_tool_calls,omitempty"`
	SyntheticInputBytes int            `json:"synthetic_input_bytes,omitempty"`
	ExpectError         bool           `json:"expect_error,omitempty"`
	Body                map[string]any `json:"body"`
}

type result struct {
	ExperimentID      string         `json:"experiment_id"`
	HarnessVersion    string         `json:"harness_version"`
	RequestedModel    string         `json:"requested_model"`
	CandidateHash     string         `json:"candidate_config_hash"`
	RouterImage       string         `json:"router_image"`
	RouterConfigHash  string         `json:"router_config_hash"`
	RouterThreshold   string         `json:"router_threshold"`
	TaxonomyVersion   string         `json:"taxonomy_version"`
	ScenarioID        string         `json:"scenario_id"`
	ScenarioClass     string         `json:"scenario_class"`
	Sequence          int            `json:"sequence"`
	VirtualUser       string         `json:"virtual_user"`
	TokenSlot         int            `json:"token_slot"`
	Client            string         `json:"client"`
	Protocol          string         `json:"protocol"`
	Stream            bool           `json:"stream"`
	Status            string         `json:"status"`
	HTTPStatus        int            `json:"http_status"`
	DurationMS        int64          `json:"duration_ms"`
	ResponseHeadersMS int64          `json:"response_headers_ms"`
	FirstByteMS       int64          `json:"first_byte_ms"`
	RequestID         string         `json:"request_id,omitempty"`
	PublicModels      []string       `json:"public_models"`
	ToolCalls         int            `json:"tool_calls"`
	ResponseBytes     int            `json:"response_bytes"`
	RequestBytes      int            `json:"request_bytes"`
	ResponseTruncated bool           `json:"response_truncated"`
	Usage             map[string]int `json:"usage,omitempty"`
	EventTypes        []string       `json:"event_types,omitempty"`
	ErrorClass        string         `json:"error_class,omitempty"`
	Failures          []string       `json:"assertion_failures,omitempty"`
}

func main() {
	os.Exit(runCLI())
}

func runCLI() int {
	baseURL := flag.String("base-url", "http://127.0.0.1:3000", "new-api base URL")
	publicModel := flag.String("model", "", "public Auto model under test")
	experimentID := flag.String("experiment-id", "", "non-secret experiment identifier")
	scenarioPath := flag.String("scenarios", "eval/client-e2e/scenarios.json", "scenario file")
	scenarioClass := flag.String("scenario-class", "", "run only one scenario class: core, cache, context or error")
	outPath := flag.String("out", "", "JSONL output path; defaults to stdout")
	timeout := flag.Duration("timeout", 90*time.Second, "per-request timeout")
	candidateHash := flag.String("candidate-config-hash", "", "hash of the candidate model configuration")
	routerImage := flag.String("router-image", "", "immutable semantic-router image reference")
	routerConfigHash := flag.String("router-config-hash", "", "hash of the semantic-router configuration")
	routerThreshold := flag.String("router-threshold", "", "semantic-router threshold set identifier")
	taxonomyVersion := flag.String("taxonomy-version", "coding-v1", "task taxonomy version")
	concurrency := flag.Int("concurrency", 1, "bounded concurrent virtual users")
	repetitions := flag.Int("repetitions", 1, "number of times to run the full scenario matrix")
	flag.Parse()

	tokens, err := loadTokens(os.Getenv("NEW_API_E2E_TOKEN"), os.Getenv("NEW_API_E2E_TOKENS"))
	if err != nil || strings.TrimSpace(*publicModel) == "" || strings.TrimSpace(*experimentID) == "" || strings.TrimSpace(*candidateHash) == "" ||
		strings.TrimSpace(*routerImage) == "" || strings.TrimSpace(*routerConfigHash) == "" || strings.TrimSpace(*routerThreshold) == "" {
		fmt.Fprintln(os.Stderr, "NEW_API_E2E_TOKEN or NEW_API_E2E_TOKENS, -model, -experiment-id, -candidate-config-hash, -router-image, -router-config-hash and -router-threshold are required")
		return 2
	}
	if *concurrency < 1 || *concurrency > 1000 || *repetitions < 1 || *repetitions > 100000 {
		fmt.Fprintln(os.Stderr, "-concurrency must be 1..1000 and -repetitions must be 1..100000")
		return 2
	}
	validatedBaseURL, err := validateBaseURL(*baseURL)
	if err != nil {
		fmt.Fprintln(os.Stderr, "invalid base URL:", err)
		return 2
	}
	scenarios, err := loadScenarios(*scenarioPath)
	if err != nil {
		fmt.Fprintln(os.Stderr, "load scenarios:", err)
		return 2
	}
	scenarios, err = filterScenarios(scenarios, *scenarioClass)
	if err != nil {
		fmt.Fprintln(os.Stderr, "filter scenarios:", err)
		return 2
	}
	output, closeOutput, err := openOutput(*outPath)
	if err != nil {
		fmt.Fprintln(os.Stderr, "open output:", err)
		return 2
	}
	defer closeOutput()

	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.MaxIdleConns = *concurrency * 2
	transport.MaxIdleConnsPerHost = *concurrency
	transport.MaxConnsPerHost = *concurrency
	defer transport.CloseIdleConnections()
	client := &http.Client{Timeout: *timeout, Transport: transport}
	entries, err := runMatrix(context.Background(), client, validatedBaseURL, tokens, *experimentID, *publicModel, scenarios, *concurrency, *repetitions)
	if err != nil {
		fmt.Fprintln(os.Stderr, "run scenarios:", err)
		return 2
	}
	failed := false
	for _, entry := range entries {
		entry.CandidateHash = *candidateHash
		entry.RouterImage = *routerImage
		entry.RouterConfigHash = *routerConfigHash
		entry.RouterThreshold = *routerThreshold
		entry.TaxonomyVersion = *taxonomyVersion
		raw, marshalErr := common.Marshal(entry)
		if marshalErr != nil {
			fmt.Fprintln(os.Stderr, "marshal result:", marshalErr)
			return 2
		}
		if _, err := output.Write(append(raw, '\n')); err != nil {
			fmt.Fprintln(os.Stderr, "write result:", err)
			return 2
		}
		if entry.Status != "pass" {
			failed = true
		}
	}
	if failed {
		return 1
	}
	return 0
}

func loadTokens(single string, multiple string) ([]string, error) {
	if strings.TrimSpace(multiple) == "" {
		if token := strings.TrimSpace(single); token != "" {
			return []string{token}, nil
		}
		return nil, errors.New("no E2E token configured")
	}
	parts := strings.Split(multiple, ",")
	tokens := make([]string, 0, len(parts))
	for _, part := range parts {
		token := strings.TrimSpace(part)
		if token == "" {
			return nil, errors.New("NEW_API_E2E_TOKENS contains an empty token")
		}
		tokens = append(tokens, token)
	}
	return tokens, nil
}

type scenarioJob struct {
	Sequence int
	Scenario scenario
}

func scenariosForCount(repetitions int, scenarioCount int) []scenarioJob {
	if repetitions < 1 || scenarioCount < 1 || repetitions > 1000000/scenarioCount {
		return nil
	}
	return make([]scenarioJob, repetitions*scenarioCount)
}

func runMatrix(ctx context.Context, client *http.Client, baseURL string, tokens []string, experimentID string, publicModel string, scenarios []scenario, concurrency int, repetitions int) ([]result, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	jobs := scenariosForCount(repetitions, len(scenarios))
	if len(jobs) == 0 || concurrency < 1 || len(tokens) == 0 {
		return nil, errors.New("invalid load matrix")
	}
	for repetition := 0; repetition < repetitions; repetition++ {
		for index, item := range scenarios {
			sequence := repetition*len(scenarios) + index
			jobs[sequence] = scenarioJob{Sequence: sequence, Scenario: item}
		}
	}

	entries := make([]result, len(jobs))
	var workers sync.WaitGroup
	workerCount := min(concurrency, len(jobs))
	for worker := 0; worker < workerCount; worker++ {
		workers.Add(1)
		go func(worker int) {
			defer workers.Done()
			tokenSlot := worker % len(tokens)
			for sequence := worker; sequence < len(jobs); sequence += workerCount {
				if ctx.Err() != nil {
					return
				}
				job := jobs[sequence]
				entry := runScenarioContext(ctx, client, baseURL, tokens[tokenSlot], experimentID, publicModel, job.Scenario)
				entry.Sequence = job.Sequence + 1
				entry.VirtualUser = fmt.Sprintf("vu-%04d", worker+1)
				entry.TokenSlot = tokenSlot + 1
				entry.Client = clientForProtocol(job.Scenario.Protocol)
				entries[job.Sequence] = entry
			}
		}(worker)
	}
	workers.Wait()
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return entries, nil
}

func clientForProtocol(protocol string) string {
	switch protocol {
	case "anthropic-messages":
		return "claude-code"
	case "openai-chat":
		return "opencode"
	case "openai-responses":
		return "codex"
	default:
		return "unknown"
	}
}

func validateBaseURL(raw string) (string, error) {
	parsed, err := url.Parse(strings.TrimSpace(raw))
	if err != nil {
		return "", err
	}
	if parsed.User != nil || parsed.RawQuery != "" || parsed.Fragment != "" {
		return "", errors.New("credentials, query and fragment are not allowed")
	}
	if parsed.Path != "" && parsed.Path != "/" {
		return "", errors.New("base URL must not include an API path")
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

func loadScenarios(path string) ([]scenario, error) {
	raw, err := os.ReadFile(filepath.Clean(path))
	if err != nil {
		return nil, err
	}
	var scenarios []scenario
	if err := common.Unmarshal(raw, &scenarios); err != nil {
		return nil, err
	}
	if len(scenarios) == 0 {
		return nil, errors.New("scenario list is empty")
	}
	seen := make(map[string]struct{}, len(scenarios))
	for _, item := range scenarios {
		if item.ID == "" || item.Class == "" || item.Path == "" || item.Protocol == "" || item.Body == nil {
			return nil, errors.New("scenario has missing required fields")
		}
		if _, ok := scenarioClasses[item.Class]; !ok {
			return nil, fmt.Errorf("scenario %q has invalid scenario_class %q", item.ID, item.Class)
		}
		if item.SyntheticInputBytes < 0 || item.SyntheticInputBytes > maxResponseSize {
			return nil, fmt.Errorf("scenario %q has invalid synthetic_input_bytes", item.ID)
		}
		if !strings.HasPrefix(item.Path, "/v1/") {
			return nil, fmt.Errorf("scenario %q path must start with /v1/", item.ID)
		}
		if _, ok := seen[item.ID]; ok {
			return nil, fmt.Errorf("duplicate scenario ID %q", item.ID)
		}
		seen[item.ID] = struct{}{}
		if _, exists := item.Body["model"]; exists {
			return nil, fmt.Errorf("scenario %q must not hard-code a public model", item.ID)
		}
	}
	return scenarios, nil
}

func filterScenarios(scenarios []scenario, class string) ([]scenario, error) {
	class = strings.TrimSpace(class)
	if class == "" {
		return scenarios, nil
	}
	if _, ok := scenarioClasses[class]; !ok {
		return nil, fmt.Errorf("invalid scenario class %q", class)
	}
	filtered := make([]scenario, 0, len(scenarios))
	for _, item := range scenarios {
		if item.Class == class {
			filtered = append(filtered, item)
		}
	}
	if len(filtered) == 0 {
		return nil, fmt.Errorf("scenario class %q has no scenarios", class)
	}
	return filtered, nil
}

func openOutput(path string) (io.Writer, func(), error) {
	if strings.TrimSpace(path) == "" {
		return os.Stdout, func() {}, nil
	}
	file, err := os.OpenFile(filepath.Clean(path), os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return nil, func() {}, err
	}
	return file, func() { _ = file.Close() }, nil
}

func runScenario(client *http.Client, baseURL string, token string, experimentID string, publicModel string, item scenario) result {
	return runScenarioContext(context.Background(), client, baseURL, token, experimentID, publicModel, item)
}

func runScenarioContext(ctx context.Context, client *http.Client, baseURL string, token string, experimentID string, publicModel string, item scenario) result {
	entry := result{
		ExperimentID:   experimentID,
		HarnessVersion: harnessVersion,
		RequestedModel: publicModel,
		ScenarioID:     item.ID,
		ScenarioClass:  item.Class,
		Protocol:       item.Protocol,
		Stream:         item.Stream,
		Status:         "inconclusive",
		PublicModels:   []string{},
		Usage:          map[string]int{},
	}
	requestBody, err := cloneRequestBody(item.Body)
	if err != nil {
		entry.ErrorClass = "fixture_clone"
		return entry
	}
	requestBody["model"] = publicModel
	item.Body = requestBody
	if item.SyntheticInputBytes > 0 {
		if item.SyntheticInputBytes > maxResponseSize {
			entry.ErrorClass = "fixture_input_too_large"
			return entry
		}
		synthetic := strings.Repeat("token ", (item.SyntheticInputBytes+5)/6)
		synthetic = synthetic[:item.SyntheticInputBytes]
		switch item.Protocol {
		case "anthropic-messages", "openai-chat":
			messages, ok := item.Body["messages"].([]any)
			if !ok || len(messages) == 0 {
				entry.ErrorClass = "fixture_synthetic_input"
				return entry
			}
			message, ok := messages[0].(map[string]any)
			if !ok {
				entry.ErrorClass = "fixture_synthetic_input"
				return entry
			}
			message["content"] = synthetic
		case "openai-responses":
			item.Body["input"] = synthetic
		}
	}
	body, err := common.Marshal(item.Body)
	if err != nil {
		entry.ErrorClass = "fixture_marshal"
		return entry
	}
	entry.RequestBytes = len(body)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, baseURL+item.Path, bytes.NewReader(body))
	if err != nil {
		entry.ErrorClass = "request_build"
		return entry
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set(common.EvaluationExperimentIdKey, experimentID)
	if item.Protocol == "anthropic-messages" {
		req.Header.Set("anthropic-version", "2023-06-01")
		req.Header.Set("x-api-key", token)
	}

	started := time.Now()
	resp, err := client.Do(req)
	entry.ResponseHeadersMS = time.Since(started).Milliseconds()
	if err != nil {
		entry.DurationMS = time.Since(started).Milliseconds()
		entry.Status = "blocked"
		entry.ErrorClass = "transport"
		return entry
	}
	defer resp.Body.Close()
	entry.HTTPStatus = resp.StatusCode
	entry.RequestID = firstHeader(resp.Header, "X-Oneapi-Request-Id", "X-Request-Id")

	timedBody := &firstByteReader{Reader: resp.Body, onFirstByte: func() {
		entry.FirstByteMS = time.Since(started).Milliseconds()
	}}
	data, truncated, err := readLimited(timedBody)
	entry.DurationMS = time.Since(started).Milliseconds()
	entry.ResponseBytes = len(data)
	entry.ResponseTruncated = truncated
	if err != nil {
		entry.ErrorClass = "response_read"
		return entry
	}
	if truncated {
		entry.ErrorClass = "response_truncated"
		return entry
	}

	documents, events, malformed := responseDocuments(data, item.Stream)
	entry.EventTypes = events
	if item.ExpectError {
		if resp.StatusCode >= 200 && resp.StatusCode < 300 {
			entry.Failures = append(entry.Failures, "expected_non_2xx")
		}
		if malformed || len(documents) != 1 || !validErrorEnvelope(item.Protocol, firstDocument(documents)) {
			entry.Failures = append(entry.Failures, "malformed_error_envelope")
		}
		if physicalModelPattern.Match(data) {
			entry.Failures = append(entry.Failures, "physical_model_leak")
		}
		entry.ErrorClass = expectedErrorClass(resp.StatusCode)
		if len(entry.Failures) == 0 {
			entry.Status = "pass"
		} else {
			entry.Status = "fail"
		}
		return entry
	}

	models := make(map[string]struct{})
	toolIDs := make(map[string]struct{})
	for _, document := range documents {
		collectEvidence(document, models, toolIDs, entry.Usage)
	}
	entry.PublicModels = sortedKeys(models)
	entry.ToolCalls = len(toolIDs)

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		entry.Failures = append(entry.Failures, "unexpected_http_status")
	}
	if malformed {
		entry.Failures = append(entry.Failures, "malformed_response_event")
	}
	if item.Stream && !hasStreamTerminal(item.Protocol, entry.EventTypes) {
		entry.Failures = append(entry.Failures, "missing_stream_terminal")
	}
	if len(entry.PublicModels) == 0 {
		entry.Failures = append(entry.Failures, "missing_public_model")
	}
	for _, model := range entry.PublicModels {
		if model != publicModel {
			entry.Failures = append(entry.Failures, "physical_model_leak")
			break
		}
	}
	if entry.ToolCalls < item.MinToolCalls {
		entry.Failures = append(entry.Failures, "missing_tool_call")
	}
	if len(entry.Failures) == 0 {
		entry.Status = "pass"
	} else {
		entry.Status = "fail"
		entry.ErrorClass = "assertion"
	}
	return entry
}

func cloneRequestBody(body map[string]any) (map[string]any, error) {
	raw, err := common.Marshal(body)
	if err != nil {
		return nil, err
	}
	var clone map[string]any
	if err := common.Unmarshal(raw, &clone); err != nil {
		return nil, err
	}
	return clone, nil
}

var physicalModelPattern = regexp.MustCompile(`(?i)claude-(opus|sonnet|haiku)-[0-9]|deepseek[-_/a-z0-9.]*`)

func firstDocument(documents []any) any {
	if len(documents) == 0 {
		return nil
	}
	return documents[0]
}

func validErrorEnvelope(protocol string, document any) bool {
	top, ok := document.(map[string]any)
	if !ok {
		return false
	}
	errorValue, ok := top["error"].(map[string]any)
	if !ok {
		return false
	}
	errorType, typeOK := errorValue["type"].(string)
	message, messageOK := errorValue["message"].(string)
	if !typeOK || strings.TrimSpace(errorType) == "" || !messageOK || strings.TrimSpace(message) == "" {
		return false
	}
	if protocol == "anthropic-messages" {
		topType, ok := top["type"].(string)
		return ok && topType == "error"
	}
	if protocol != "openai-chat" && protocol != "openai-responses" {
		return false
	}
	param, hasParam := errorValue["param"]
	_, paramIsString := param.(string)
	_, hasCode := errorValue["code"]
	return hasParam && (param == nil || paramIsString) && hasCode
}

func expectedErrorClass(statusCode int) string {
	switch {
	case statusCode >= 400 && statusCode < 500:
		return "expected_client_error"
	case statusCode >= 500 && statusCode < 600:
		return "expected_server_error"
	default:
		return "expected_non_2xx_error"
	}
}

func readLimited(reader io.Reader) ([]byte, bool, error) {
	data, err := io.ReadAll(io.LimitReader(reader, maxResponseSize+1))
	if err != nil {
		return nil, false, err
	}
	if len(data) > maxResponseSize {
		return data[:maxResponseSize], true, nil
	}
	return data, false, nil
}

type firstByteReader struct {
	io.Reader
	once        sync.Once
	onFirstByte func()
}

func (reader *firstByteReader) Read(buffer []byte) (int, error) {
	n, err := reader.Reader.Read(buffer)
	if n > 0 && reader.onFirstByte != nil {
		reader.once.Do(reader.onFirstByte)
	}
	return n, err
}

func responseDocuments(data []byte, stream bool) ([]any, []string, bool) {
	if !stream {
		var document any
		if err := common.Unmarshal(data, &document); err != nil {
			return nil, nil, true
		}
		return []any{document}, nil, false
	}
	documents := make([]any, 0)
	eventSet := make(map[string]struct{})
	malformed := false
	scanner := bufio.NewScanner(bytes.NewReader(data))
	scanner.Buffer(make([]byte, 64*1024), maxResponseSize)
	for scanner.Scan() {
		line := scanner.Text()
		if strings.HasPrefix(line, "event:") {
			eventSet[strings.TrimSpace(strings.TrimPrefix(line, "event:"))] = struct{}{}
			continue
		}
		if !strings.HasPrefix(line, "data:") {
			continue
		}
		payload := strings.TrimSpace(strings.TrimPrefix(line, "data:"))
		if payload == "" {
			continue
		}
		if payload == "[DONE]" {
			eventSet["[DONE]"] = struct{}{}
			continue
		}
		var document any
		if err := common.Unmarshal([]byte(payload), &document); err != nil {
			malformed = true
			continue
		}
		documents = append(documents, document)
	}
	if scanner.Err() != nil {
		malformed = true
	}
	return documents, sortedKeys(eventSet), malformed
}

func hasStreamTerminal(protocol string, events []string) bool {
	for _, event := range events {
		switch protocol {
		case "openai-chat":
			if event == "[DONE]" {
				return true
			}
		case "anthropic-messages":
			if event == "message_stop" {
				return true
			}
		case "openai-responses":
			if event == "response.completed" || event == "response.done" {
				return true
			}
		}
	}
	return false
}

func collectEvidence(value any, models map[string]struct{}, tools map[string]struct{}, usage map[string]int) {
	switch typed := value.(type) {
	case map[string]any:
		if model, ok := typed["model"].(string); ok && model != "" {
			models[model] = struct{}{}
		}
		if kind, _ := typed["type"].(string); kind == "tool_use" || kind == "function_call" {
			id, _ := typed["id"].(string)
			if id == "" {
				id, _ = typed["call_id"].(string)
			}
			if id != "" {
				tools[id] = struct{}{}
			}
		}
		if calls, ok := typed["tool_calls"].([]any); ok {
			for _, call := range calls {
				if callMap, ok := call.(map[string]any); ok {
					if id, _ := callMap["id"].(string); id != "" {
						tools[id] = struct{}{}
					}
				}
			}
		}
		if rawUsage, ok := typed["usage"].(map[string]any); ok {
			for _, name := range []string{"input_tokens", "output_tokens", "prompt_tokens", "completion_tokens", "total_tokens",
				"cache_read_input_tokens", "cache_creation_input_tokens", "cached_tokens"} {
				if number, ok := rawUsage[name].(float64); ok && number >= 0 && number <= float64(math.MaxInt) {
					value := int(number)
					if value > usage[name] {
						usage[name] = value
					}
				}
			}
		}
		for _, child := range typed {
			collectEvidence(child, models, tools, usage)
		}
	case []any:
		for _, child := range typed {
			collectEvidence(child, models, tools, usage)
		}
	}
}

func firstHeader(header http.Header, names ...string) string {
	for _, name := range names {
		if value := strings.TrimSpace(header.Get(name)); value != "" {
			return value
		}
	}
	return ""
}

func sortedKeys[T any](values map[string]T) []string {
	keys := make([]string, 0, len(values))
	for key := range values {
		if key != "" {
			keys = append(keys, key)
		}
	}
	sort.Strings(keys)
	return keys
}
