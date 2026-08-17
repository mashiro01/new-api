package main

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"flag"
	"fmt"
	"io"
	"math"
	"net/http"
	"os"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/relayconvert/canonical"
	"github.com/QuantumNous/new-api/service/routeplan"
)

const (
	maxResponseBytes    = 1 << 20
	viewModeComplete    = "complete"
	viewModeCurrentTask = "current-task-v1"
	viewModeCanonical   = "canonical-current-task-v1"
)

type evaluationCase struct {
	ID              string                    `json:"id"`
	Text            string                    `json:"text"`
	Messages        []routeMessage            `json:"messages,omitempty"`
	RoutingMessages []routeMessage            `json:"routing_messages,omitempty"`
	TaskClass       string                    `json:"task_class"`
	Objective       string                    `json:"objective"`
	ExpectedModels  []string                  `json:"expected_models,omitempty"`
	LabelBasis      string                    `json:"label_basis,omitempty"`
	Tags            []string                  `json:"tags,omitempty"`
	Source          string                    `json:"source,omitempty"`
	MaxTokens       *int                      `json:"max_tokens,omitempty"`
	SelectionFacts  *routeplan.SelectionFacts `json:"_auto_selection_facts,omitempty"`
	viewMode        string
}

type routeRequest struct {
	Model          string                    `json:"model"`
	Messages       []routeMessage            `json:"messages"`
	MaxTokens      int                       `json:"max_tokens"`
	RoutingViews   *canonical.RoutingViews   `json:"_auto_routing_views,omitempty"`
	SelectionFacts *routeplan.SelectionFacts `json:"_auto_selection_facts,omitempty"`
}

type routeMessage struct {
	Role    string `json:"role"`
	Content string `json:"content"`
}

type currentTaskEnvelope struct {
	Revision string         `json:"revision"`
	Messages []routeMessage `json:"messages"`
}

type routeResponse struct {
	Usage *routeUsage `json:"usage"`
}

type selectionResponse struct {
	Version       string                   `json:"version"`
	SelectedModel string                   `json:"selected_model"`
	Candidates    []selectionResponseEntry `json:"candidates"`
}

type selectionResponseEntry struct {
	Model string  `json:"model"`
	Score float64 `json:"score"`
}

type routeUsage struct {
	CompletionTokens int `json:"completion_tokens"`
}

type evaluationResult struct {
	ExperimentID       string   `json:"experiment_id,omitempty"`
	Phase              string   `json:"phase,omitempty"`
	ID                 string   `json:"id"`
	TaskClass          string   `json:"task_class"`
	Objective          string   `json:"objective"`
	ExpectedModels     []string `json:"expected_models,omitempty"`
	LabelBasis         string   `json:"label_basis,omitempty"`
	SelectedModel      string   `json:"selected_model,omitempty"`
	Decision           string   `json:"decision,omitempty"`
	Algorithm          string   `json:"algorithm,omitempty"`
	Recipe             string   `json:"recipe,omitempty"`
	Confidence         float64  `json:"confidence,omitempty"`
	CompletionTokens   int      `json:"completion_tokens"`
	LatencyMS          int64    `json:"latency_ms"`
	RoutingLatencyMS   *int64   `json:"routing_latency_ms,omitempty"`
	TranslationMS      *int64   `json:"request_translation_latency_ms,omitempty"`
	UpstreamHeadersMS  *int64   `json:"upstream_response_headers_ms,omitempty"`
	ViewMode           string   `json:"view_mode"`
	SourceMessageCount int      `json:"source_message_count"`
	SourceBytes        int      `json:"source_bytes"`
	RoutingSourceCount int      `json:"routing_source_message_count"`
	RoutingSourceBytes int      `json:"routing_source_bytes"`
	MessageCount       int      `json:"message_count"`
	MessageBytes       int      `json:"message_bytes"`
	Scored             bool     `json:"scored"`
	Matched            bool     `json:"matched"`
	Status             string   `json:"status"`
	HTTPStatus         int      `json:"http_status"`
	ErrorClass         string   `json:"error_class,omitempty"`
	Tags               []string `json:"tags,omitempty"`
	Source             string   `json:"source,omitempty"`
	FixtureOnly        bool     `json:"fixture_only"`
}

type evaluationBucketSummary struct {
	Cases          int            `json:"cases"`
	Accepted       int            `json:"accepted"`
	AcceptanceRate float64        `json:"acceptance_rate"`
	ScoredCases    int            `json:"scored_cases"`
	ScoredAccepted int            `json:"scored_accepted"`
	Matched        int            `json:"matched"`
	MatchRate      *float64       `json:"match_rate,omitempty"`
	ModelCounts    map[string]int `json:"model_counts"`
}

type evaluationSummary struct {
	ExperimentID        string                             `json:"experiment_id,omitempty"`
	Phase               string                             `json:"phase,omitempty"`
	DatasetSHA256       string                             `json:"dataset_sha256,omitempty"`
	StartedAt           string                             `json:"started_at,omitempty"`
	FinishedAt          string                             `json:"finished_at,omitempty"`
	DurationMS          int64                              `json:"duration_ms,omitempty"`
	ThroughputRPS       float64                            `json:"throughput_rps,omitempty"`
	ErrorRate           float64                            `json:"error_rate"`
	Environment         *embeddingEnvironment              `json:"environment,omitempty"`
	ViewMode            string                             `json:"view_mode"`
	Cases               int                                `json:"cases"`
	Accepted            int                                `json:"accepted"`
	AcceptanceRate      float64                            `json:"acceptance_rate"`
	ScoredCases         int                                `json:"scored_cases"`
	ScoredAccepted      int                                `json:"scored_accepted"`
	Matched             int                                `json:"matched"`
	MatchRate           *float64                           `json:"match_rate,omitempty"`
	P50LatencyMS        int64                              `json:"p50_latency_ms"`
	P95LatencyMS        int64                              `json:"p95_latency_ms"`
	P99LatencyMS        int64                              `json:"p99_latency_ms"`
	P50RoutingLatencyMS *int64                             `json:"p50_routing_latency_ms,omitempty"`
	P95RoutingLatencyMS *int64                             `json:"p95_routing_latency_ms,omitempty"`
	P99RoutingLatencyMS *int64                             `json:"p99_routing_latency_ms,omitempty"`
	Concurrency         int                                `json:"concurrency"`
	StatusCounts        map[string]int                     `json:"status_counts"`
	ErrorClassCounts    map[string]int                     `json:"error_class_counts"`
	ModelCounts         map[string]int                     `json:"model_counts"`
	TagSummaries        map[string]evaluationBucketSummary `json:"tag_summaries"`
	ClassSummaries      map[string]evaluationBucketSummary `json:"class_summaries"`
}

// embeddingEnvironment pins the embedding execution identity. Changing any of
// these fields creates a different measurement population.
type embeddingEnvironment struct {
	Backend           string            `json:"backend"`
	Profile           string            `json:"profile"`
	Runtime           string            `json:"runtime"`
	Device            string            `json:"device"`
	ModelID           string            `json:"model_id"`
	ModelRevision     string            `json:"model_revision"`
	TokenizerRevision string            `json:"tokenizer_revision"`
	Layers            int               `json:"layers"`
	DType             string            `json:"dtype"`
	Pooling           string            `json:"pooling"`
	Normalized        bool              `json:"normalized"`
	Dimension         int               `json:"dimension"`
	MaxInputTokens    int               `json:"max_input_tokens"`
	AutoTruncate      bool              `json:"auto_truncate"`
	MaxBatchRequests  int               `json:"max_batch_requests"`
	MaxBatchTokens    int               `json:"max_batch_tokens"`
	QueueCapacity     int               `json:"queue_capacity"`
	Labels            map[string]string `json:"labels,omitempty"`
}

func main() {
	var routerURL string
	var datasetPath string
	var outputPath string
	var timeout time.Duration
	var virtualModel string
	var apiKeyEnv string
	var limit int
	var concurrency int
	var requireFixtureOnly bool
	var experimentID string
	var phase string
	var environmentPath string
	var summaryPath string
	var viewMode string
	flag.StringVar(&routerURL, "url", "http://localhost:18899", "vLLM Semantic Router data-plane base URL")
	flag.StringVar(&datasetPath, "dataset", "eval/semantic-router/coding-agent.jsonl", "JSONL evaluation dataset")
	flag.StringVar(&outputPath, "out", "", "optional JSONL result path")
	flag.DurationVar(&timeout, "timeout", 5*time.Minute, "timeout for each routed generation request")
	flag.StringVar(&virtualModel, "model", "coding-auto", "VSR virtual entrypoint model")
	flag.StringVar(&apiKeyEnv, "api-key-env", "SEMANTIC_ROUTER_EVAL_API_KEY", "environment variable containing the bearer token")
	flag.IntVar(&limit, "limit", 0, "maximum cases to run; zero runs the complete dataset")
	flag.IntVar(&concurrency, "concurrency", 1, "maximum concurrent evaluation requests")
	flag.BoolVar(&requireFixtureOnly, "require-fixture-only", false, "reject responses without X-Fixture-Only: true")
	flag.StringVar(&experimentID, "experiment-id", "", "non-secret identifier shared by related evaluation phases")
	flag.StringVar(&phase, "phase", "", "measurement phase: cold, process-cold-l2-warm, warm, partial-hit, concurrency-burst, timeout, or overload")
	flag.StringVar(&environmentPath, "environment-file", "", "JSON embedding environment identity for phase-tagged runs")
	flag.StringVar(&summaryPath, "summary-out", "", "optional JSON summary path")
	flag.StringVar(&viewMode, "view-mode", viewModeComplete, "routing view: complete, current-task-v1, or canonical-current-task-v1")
	flag.Parse()

	virtualModel = strings.TrimSpace(virtualModel)
	viewMode = strings.TrimSpace(viewMode)
	if timeout <= 0 || virtualModel == "" || limit < 0 || concurrency <= 0 {
		fmt.Fprintln(os.Stderr, "timeout and concurrency must be positive, model must not be empty, and limit must not be negative")
		os.Exit(2)
	}
	if viewMode != viewModeComplete && viewMode != viewModeCurrentTask && viewMode != viewModeCanonical {
		fmt.Fprintln(os.Stderr, "invalid view-mode")
		os.Exit(2)
	}
	phase = strings.TrimSpace(phase)
	if phase != "" {
		if _, ok := map[string]struct{}{
			"cold": {}, "process-cold-l2-warm": {}, "warm": {}, "partial-hit": {},
			"concurrency-burst": {}, "timeout": {}, "overload": {},
		}[phase]; !ok {
			fmt.Fprintln(os.Stderr, "invalid phase")
			os.Exit(2)
		}
		if environmentPath == "" {
			fmt.Fprintln(os.Stderr, "phase-tagged runs require environment-file")
			os.Exit(2)
		}
	}
	environment, err := loadEmbeddingEnvironment(environmentPath)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(2)
	}
	cases, err := loadDataset(datasetPath)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	if limit > 0 && limit < len(cases) {
		cases = cases[:limit]
	}
	for index := range cases {
		cases[index].viewMode = viewMode
	}
	datasetSHA256, err := hashFile(datasetPath)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	startedAt := time.Now()
	results, summary, err := evaluate(
		context.Background(),
		http.DefaultClient,
		strings.TrimRight(routerURL, "/"),
		virtualModel,
		strings.TrimSpace(os.Getenv(apiKeyEnv)),
		cases,
		timeout,
		concurrency,
		requireFixtureOnly,
	)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	finishedAt := time.Now()
	for index := range results {
		results[index].ExperimentID = strings.TrimSpace(experimentID)
		results[index].Phase = phase
	}
	summary.ExperimentID = strings.TrimSpace(experimentID)
	summary.Phase = phase
	summary.DatasetSHA256 = datasetSHA256
	summary.StartedAt = startedAt.UTC().Format(time.RFC3339Nano)
	summary.FinishedAt = finishedAt.UTC().Format(time.RFC3339Nano)
	summary.DurationMS = finishedAt.Sub(startedAt).Milliseconds()
	if elapsed := finishedAt.Sub(startedAt).Seconds(); elapsed > 0 {
		summary.ThroughputRPS = float64(summary.Cases) / elapsed
	}
	summary.Environment = environment
	summary.ViewMode = viewMode
	if outputPath != "" {
		if err := writeResults(outputPath, results); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
	}
	if summaryPath != "" {
		if err := writeSummary(summaryPath, summary); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
	}
	encoded, err := common.Marshal(summary)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	fmt.Println(string(encoded))
}

func loadEmbeddingEnvironment(path string) (*embeddingEnvironment, error) {
	if path == "" {
		return nil, nil
	}
	contents, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("reading environment file: %w", err)
	}
	var environment embeddingEnvironment
	if err := common.Unmarshal(contents, &environment); err != nil {
		return nil, fmt.Errorf("decoding environment file: %w", err)
	}
	for name, value := range map[string]string{
		"backend": environment.Backend, "profile": environment.Profile, "runtime": environment.Runtime, "device": environment.Device,
		"model_id": environment.ModelID, "model_revision": environment.ModelRevision, "tokenizer_revision": environment.TokenizerRevision,
		"dtype": environment.DType, "pooling": environment.Pooling,
	} {
		if strings.TrimSpace(value) == "" {
			return nil, fmt.Errorf("environment file requires %s", name)
		}
	}
	for name, value := range map[string]int{
		"layers": environment.Layers, "dimension": environment.Dimension, "max_input_tokens": environment.MaxInputTokens,
		"max_batch_requests": environment.MaxBatchRequests, "max_batch_tokens": environment.MaxBatchTokens,
		"queue_capacity": environment.QueueCapacity,
	} {
		if value <= 0 {
			return nil, fmt.Errorf("environment file requires positive %s", name)
		}
	}
	if !environment.Normalized {
		return nil, fmt.Errorf("environment file requires normalized=true")
	}
	return &environment, nil
}

func hashFile(path string) (string, error) {
	file, err := os.Open(path)
	if err != nil {
		return "", fmt.Errorf("opening dataset for hash: %w", err)
	}
	defer file.Close()
	hash := sha256.New()
	if _, err := io.Copy(hash, file); err != nil {
		return "", fmt.Errorf("hashing dataset: %w", err)
	}
	return fmt.Sprintf("%x", hash.Sum(nil)), nil
}

func loadDataset(path string) ([]evaluationCase, error) {
	file, err := os.Open(path)
	if err != nil {
		return nil, fmt.Errorf("opening dataset: %w", err)
	}
	defer file.Close()

	cases := make([]evaluationCase, 0)
	seen := make(map[string]struct{})
	scanner := bufio.NewScanner(file)
	scanner.Buffer(make([]byte, 64<<10), 1<<20)
	for line := 1; scanner.Scan(); line++ {
		if strings.TrimSpace(scanner.Text()) == "" {
			continue
		}
		var item evaluationCase
		if err := common.Unmarshal(scanner.Bytes(), &item); err != nil {
			return nil, fmt.Errorf("decoding dataset line %d: %w", line, err)
		}
		item.ID = strings.TrimSpace(item.ID)
		item.Text = strings.TrimSpace(item.Text)
		item.TaskClass = strings.TrimSpace(item.TaskClass)
		item.Objective = strings.TrimSpace(item.Objective)
		item.LabelBasis = strings.TrimSpace(item.LabelBasis)
		if item.ID == "" || item.TaskClass == "" || item.Objective == "" {
			return nil, fmt.Errorf("dataset line %d requires id, task_class, and objective", line)
		}
		if (len(item.ExpectedModels) == 0) != (item.LabelBasis == "") {
			return nil, fmt.Errorf("dataset line %d requires expected_models and label_basis together", line)
		}
		if (item.Text == "") == (len(item.Messages) == 0) {
			return nil, fmt.Errorf("dataset line %d requires exactly one of text or messages", line)
		}
		if item.MaxTokens != nil && *item.MaxTokens <= 0 {
			return nil, fmt.Errorf("dataset line %d max_tokens must be positive", line)
		}
		if len(item.Messages) > 0 {
			hasUserMessage := false
			for index := range item.Messages {
				item.Messages[index].Role = strings.TrimSpace(item.Messages[index].Role)
				item.Messages[index].Content = strings.TrimSpace(item.Messages[index].Content)
				if item.Messages[index].Role == "" || item.Messages[index].Content == "" {
					return nil, fmt.Errorf("dataset line %d has an empty message role or content", line)
				}
				if item.Messages[index].Role == "user" {
					hasUserMessage = true
				}
			}
			if !hasUserMessage {
				return nil, fmt.Errorf("dataset line %d requires a user message", line)
			}
		}
		if len(item.RoutingMessages) > 0 {
			hasUserMessage := false
			for index := range item.RoutingMessages {
				item.RoutingMessages[index].Role = strings.TrimSpace(item.RoutingMessages[index].Role)
				item.RoutingMessages[index].Content = strings.TrimSpace(item.RoutingMessages[index].Content)
				if item.RoutingMessages[index].Role == "" || item.RoutingMessages[index].Content == "" {
					return nil, fmt.Errorf("dataset line %d has an empty routing message role or content", line)
				}
				if item.RoutingMessages[index].Role == "user" {
					hasUserMessage = true
				}
			}
			if !hasUserMessage {
				return nil, fmt.Errorf("dataset line %d requires a user routing message", line)
			}
		}
		modelSeen := make(map[string]struct{}, len(item.ExpectedModels))
		for index, model := range item.ExpectedModels {
			model = strings.TrimSpace(model)
			if model == "" {
				return nil, fmt.Errorf("dataset line %d has an empty expected model", line)
			}
			if _, exists := modelSeen[model]; exists {
				return nil, fmt.Errorf("dataset line %d duplicates expected model %q", line, model)
			}
			modelSeen[model] = struct{}{}
			item.ExpectedModels[index] = model
		}
		if _, exists := seen[item.ID]; exists {
			return nil, fmt.Errorf("dataset line %d duplicates id %q", line, item.ID)
		}
		seen[item.ID] = struct{}{}
		cases = append(cases, item)
	}
	if err := scanner.Err(); err != nil {
		return nil, fmt.Errorf("reading dataset: %w", err)
	}
	if len(cases) == 0 {
		return nil, fmt.Errorf("dataset is empty")
	}
	return cases, nil
}

func evaluate(
	ctx context.Context,
	client *http.Client,
	routerURL string,
	virtualModel string,
	apiKey string,
	cases []evaluationCase,
	timeout time.Duration,
	concurrency int,
	requireFixtureOnly bool,
) ([]evaluationResult, evaluationSummary, error) {
	if concurrency <= 0 {
		return nil, evaluationSummary{}, fmt.Errorf("concurrency must be positive")
	}
	if err := ctx.Err(); err != nil {
		return nil, evaluationSummary{}, err
	}
	results := make([]evaluationResult, len(cases))
	jobs := make(chan int)
	workerCount := min(concurrency, len(cases))
	var workers sync.WaitGroup
	workers.Add(workerCount)
	for range workerCount {
		go func() {
			defer workers.Done()
			for {
				select {
				case <-ctx.Done():
					return
				case index, ok := <-jobs:
					if !ok {
						return
					}
					results[index] = route(ctx, client, routerURL, virtualModel, apiKey, cases[index], timeout, requireFixtureOnly)
				}
			}
		}()
	}
	for index := range cases {
		select {
		case <-ctx.Done():
			close(jobs)
			workers.Wait()
			return nil, evaluationSummary{}, ctx.Err()
		case jobs <- index:
		}
	}
	close(jobs)
	workers.Wait()
	if err := ctx.Err(); err != nil {
		return nil, evaluationSummary{}, err
	}
	summary := summarize(results)
	summary.Concurrency = concurrency
	return results, summary, nil
}

func route(
	ctx context.Context,
	client *http.Client,
	routerURL string,
	virtualModel string,
	apiKey string,
	item evaluationCase,
	timeout time.Duration,
	requireFixtureOnly bool,
) evaluationResult {
	viewMode := item.viewMode
	if viewMode == "" {
		viewMode = viewModeComplete
	}
	result := evaluationResult{
		ID:             item.ID,
		TaskClass:      item.TaskClass,
		Objective:      item.Objective,
		ExpectedModels: item.ExpectedModels,
		LabelBasis:     item.LabelBasis,
		Scored:         len(item.ExpectedModels) > 0,
		Tags:           item.Tags,
		Source:         item.Source,
		ViewMode:       viewMode,
	}
	messages := item.Messages
	if len(messages) == 0 {
		messages = []routeMessage{{Role: "user", Content: item.Text}}
	}
	result.SourceMessageCount = len(messages)
	result.SourceBytes = routeMessageBytes(messages)
	routingMessages := messages
	if len(item.RoutingMessages) > 0 {
		if viewMode != viewModeCanonical {
			result.Status = "invalid_request"
			return result
		}
		routingMessages = item.RoutingMessages
	}
	result.RoutingSourceCount = len(routingMessages)
	result.RoutingSourceBytes = routeMessageBytes(routingMessages)
	var err error
	var routingViews *canonical.RoutingViews
	if viewMode == viewModeCurrentTask {
		messages, err = currentTaskMessages(messages)
		if err != nil {
			result.Status = "invalid_request"
			return result
		}
	} else if viewMode == viewModeCanonical {
		messages, routingViews, err = canonicalCurrentTaskMessages(routingMessages)
		if err != nil {
			result.Status = "invalid_request"
			return result
		}
	}
	result.MessageCount = len(messages)
	result.MessageBytes = routeMessageBytes(messages)
	maxTokens := 1
	if item.MaxTokens != nil {
		maxTokens = *item.MaxTokens
	}
	body, err := common.Marshal(routeRequest{
		Model: virtualModel, MaxTokens: maxTokens,
		Messages: messages, RoutingViews: routingViews, SelectionFacts: item.SelectionFacts,
	})
	if err != nil {
		result.Status = "invalid_request"
		return result
	}
	requestCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	request, err := http.NewRequestWithContext(
		requestCtx,
		http.MethodPost,
		routerURL+"/v1/chat/completions",
		bytes.NewReader(body),
	)
	if err != nil {
		result.Status = "invalid_request"
		return result
	}
	request.Header.Set("Content-Type", "application/json")
	if apiKey != "" {
		request.Header.Set("Authorization", "Bearer "+apiKey)
	}
	if item.SelectionFacts != nil {
		candidateIDs := make([]string, 0, len(item.SelectionFacts.Candidates))
		for _, candidate := range item.SelectionFacts.Candidates {
			candidateIDs = append(candidateIDs, candidate.CandidateID)
		}
		scope := sha256.Sum256([]byte("semantic-router-eval:" + virtualModel))
		request.Header.Set(routeplan.AutoControlMarkerHeader, routeplan.AutoControlVersion)
		request.Header.Set(routeplan.AutoAllowedModelsHeader, strings.Join(candidateIDs, ","))
		request.Header.Set(routeplan.AutoStateScopeHeader, fmt.Sprintf("%x", scope))
		request.Header.Set(routeplan.AutoSelectionOnlyHeader, routeplan.AutoControlVersion)
	}
	started := time.Now()
	response, err := client.Do(request)
	result.LatencyMS = time.Since(started).Milliseconds()
	if err != nil {
		if requestCtx.Err() != nil {
			result.Status = "timeout"
			result.ErrorClass = "timeout"
		} else {
			result.Status = "unavailable"
			result.ErrorClass = "transport"
		}
		return result
	}
	defer response.Body.Close()
	result.HTTPStatus = response.StatusCode
	responseBody, err := io.ReadAll(io.LimitReader(response.Body, maxResponseBytes+1))
	if err != nil || len(responseBody) > maxResponseBytes {
		result.Status = "invalid_response"
		result.ErrorClass = "response_body"
		return result
	}
	if response.StatusCode < http.StatusOK || response.StatusCode >= http.StatusMultipleChoices {
		result.Status = "upstream_error"
		switch {
		case response.StatusCode == http.StatusTooManyRequests:
			result.ErrorClass = "overload"
		case response.StatusCode >= http.StatusInternalServerError:
			result.ErrorClass = "http_5xx"
		default:
			result.ErrorClass = "http_4xx"
		}
		return result
	}
	result.FixtureOnly = strings.EqualFold(strings.TrimSpace(response.Header.Get("X-Fixture-Only")), "true")
	result.SelectedModel = strings.TrimSpace(response.Header.Get("x-vsr-selected-model"))
	result.Decision = strings.TrimSpace(response.Header.Get("x-vsr-selected-decision"))
	result.Algorithm = strings.TrimSpace(response.Header.Get("x-vsr-selected-algorithm"))
	result.Recipe = strings.TrimSpace(response.Header.Get("x-vsr-selected-recipe"))
	if item.SelectionFacts != nil {
		var selected selectionResponse
		if common.Unmarshal(responseBody, &selected) != nil ||
			response.Header.Get("x-vsr-selection-only") != routeplan.AutoControlVersion ||
			selected.Version != routeplan.AutoControlVersion ||
			selected.SelectedModel == "" || selected.SelectedModel != result.SelectedModel ||
			len(selected.Candidates) != len(item.SelectionFacts.Candidates) ||
			len(selected.Candidates) == 0 || selected.Candidates[0].Model != selected.SelectedModel {
			result.Status = "invalid_response"
			result.ErrorClass = "response_contract"
			return result
		}
		expected := make(map[string]struct{}, len(item.SelectionFacts.Candidates))
		for _, candidate := range item.SelectionFacts.Candidates {
			expected[candidate.CandidateID] = struct{}{}
		}
		seen := make(map[string]struct{}, len(selected.Candidates))
		for _, candidate := range selected.Candidates {
			if _, ok := expected[candidate.Model]; !ok || math.IsNaN(candidate.Score) || math.IsInf(candidate.Score, 0) {
				result.Status = "invalid_response"
				result.ErrorClass = "response_contract"
				return result
			}
			if _, duplicate := seen[candidate.Model]; duplicate {
				result.Status = "invalid_response"
				result.ErrorClass = "response_contract"
				return result
			}
			seen[candidate.Model] = struct{}{}
		}
	} else {
		var routedResponse routeResponse
		if err := common.Unmarshal(responseBody, &routedResponse); err != nil || routedResponse.Usage == nil {
			result.Status = "invalid_response"
			result.ErrorClass = "response_contract"
			return result
		}
		result.CompletionTokens = routedResponse.Usage.CompletionTokens
	}
	confidence := strings.TrimSpace(response.Header.Get("x-vsr-selected-confidence"))
	if confidence != "" {
		result.Confidence, err = strconv.ParseFloat(confidence, 64)
	}
	routingLatency := strings.TrimSpace(response.Header.Get("x-vsr-routing-latency-ms"))
	if routingLatency != "" {
		value, parseErr := strconv.ParseInt(routingLatency, 10, 64)
		if parseErr != nil || value < 0 {
			err = fmt.Errorf("invalid routing latency")
		} else {
			result.RoutingLatencyMS = &value
		}
	}
	for header, destination := range map[string]**int64{
		"x-vsr-request-translation-latency-ms": &result.TranslationMS,
		"x-vsr-upstream-response-headers-ms":   &result.UpstreamHeadersMS,
	} {
		raw := strings.TrimSpace(response.Header.Get(header))
		if raw == "" {
			continue
		}
		value, parseErr := strconv.ParseInt(raw, 10, 64)
		if parseErr != nil || value < 0 {
			err = fmt.Errorf("invalid %s", header)
			break
		}
		*destination = &value
	}
	switch {
	case item.SelectionFacts == nil && result.CompletionTokens > 1:
		result.Status = "output_limit_violation"
		result.ErrorClass = "response_contract"
	case requireFixtureOnly && !result.FixtureOnly:
		result.Status = "invalid_response"
		result.ErrorClass = "fixture_attestation"
	case result.SelectedModel == "" || (item.SelectionFacts == nil && result.Decision == "") || result.Algorithm == "" || result.RoutingLatencyMS == nil ||
		err != nil || result.Confidence < 0 || result.Confidence > 1:
		result.Status = "invalid_response"
		result.ErrorClass = "response_contract"
	default:
		result.Status = "accepted"
		result.Matched = result.Scored && slices.Contains(item.ExpectedModels, result.SelectedModel)
	}
	return result
}

func currentTaskMessages(messages []routeMessage) ([]routeMessage, error) {
	if len(messages) <= 1 {
		return messages, nil
	}
	selected := make(map[int]struct{}, 4)
	for index, message := range messages {
		if message.Role == "system" {
			selected[index] = struct{}{}
			break
		}
	}
	for index, message := range messages {
		if message.Role == "user" {
			selected[index] = struct{}{}
			break
		}
	}
	for index := len(messages) - 1; index >= 0; index-- {
		if strings.HasPrefix(strings.TrimSpace(messages[index].Content), "TOOL_RESULT") {
			selected[index] = struct{}{}
			break
		}
	}
	selected[len(messages)-1] = struct{}{}
	indices := make([]int, 0, len(selected))
	for index := range selected {
		indices = append(indices, index)
	}
	slices.Sort(indices)
	selectedMessages := make([]routeMessage, 0, len(indices))
	for _, index := range indices {
		selectedMessages = append(selectedMessages, messages[index])
	}
	content, err := common.Marshal(currentTaskEnvelope{
		Revision: viewModeCurrentTask,
		Messages: selectedMessages,
	})
	if err != nil {
		return nil, fmt.Errorf("encoding current task view: %w", err)
	}
	return []routeMessage{{Role: "user", Content: string(content)}}, nil
}

func canonicalCurrentTaskMessages(messages []routeMessage) ([]routeMessage, *canonical.RoutingViews, error) {
	request := &dto.GeneralOpenAIRequest{Messages: make([]dto.Message, 0, len(messages))}
	for _, message := range messages {
		request.Messages = append(request.Messages, dto.Message{Role: message.Role, Content: message.Content})
	}
	state, err := canonical.Parse(request)
	if err != nil {
		return nil, nil, err
	}
	views, err := state.RoutingViews()
	if err != nil {
		return nil, nil, err
	}
	query, err := common.Marshal(views.CurrentTaskView())
	if err != nil {
		return nil, nil, err
	}
	return []routeMessage{{Role: "user", Content: string(query)}}, &views, nil
}

func routeMessageBytes(messages []routeMessage) int {
	total := 0
	for _, message := range messages {
		total += len(message.Content)
	}
	return total
}

func summarize(results []evaluationResult) evaluationSummary {
	summary := evaluationSummary{
		Cases:            len(results),
		StatusCounts:     make(map[string]int),
		ErrorClassCounts: make(map[string]int),
		ModelCounts:      make(map[string]int),
		TagSummaries:     make(map[string]evaluationBucketSummary),
		ClassSummaries:   make(map[string]evaluationBucketSummary),
	}
	latencies := make([]int64, 0, len(results))
	routingLatencies := make([]int64, 0, len(results))
	for _, result := range results {
		summary.StatusCounts[result.Status]++
		if result.ErrorClass != "" {
			summary.ErrorClassCounts[result.ErrorClass]++
		}
		if result.Scored {
			summary.ScoredCases++
		}
		for _, tag := range result.Tags {
			bucket := summary.TagSummaries[tag]
			if bucket.ModelCounts == nil {
				bucket.ModelCounts = make(map[string]int)
			}
			bucket.Cases++
			if result.Scored {
				bucket.ScoredCases++
			}
			if result.Status == "accepted" {
				bucket.Accepted++
				bucket.ModelCounts[result.SelectedModel]++
				if result.Scored {
					bucket.ScoredAccepted++
				}
				if result.Scored && result.Matched {
					bucket.Matched++
				}
			}
			summary.TagSummaries[tag] = bucket
		}
		classBucket := summary.ClassSummaries[result.TaskClass]
		if classBucket.ModelCounts == nil {
			classBucket.ModelCounts = make(map[string]int)
		}
		classBucket.Cases++
		if result.Scored {
			classBucket.ScoredCases++
		}
		if result.Status == "accepted" {
			classBucket.Accepted++
			classBucket.ModelCounts[result.SelectedModel]++
			if result.Scored {
				classBucket.ScoredAccepted++
			}
			if result.Scored && result.Matched {
				classBucket.Matched++
			}
		}
		summary.ClassSummaries[result.TaskClass] = classBucket
		if result.LatencyMS >= 0 {
			latencies = append(latencies, result.LatencyMS)
		}
		if result.Status != "accepted" {
			continue
		}
		if result.RoutingLatencyMS != nil {
			routingLatencies = append(routingLatencies, *result.RoutingLatencyMS)
		}
		summary.Accepted++
		summary.ModelCounts[result.SelectedModel]++
		if result.Scored {
			summary.ScoredAccepted++
		}
		if result.Scored && result.Matched {
			summary.Matched++
		}
	}
	if summary.ScoredAccepted > 0 {
		matchRate := float64(summary.Matched) / float64(summary.ScoredAccepted)
		summary.MatchRate = &matchRate
	}
	if summary.Cases > 0 {
		summary.AcceptanceRate = float64(summary.Accepted) / float64(summary.Cases)
		summary.ErrorRate = float64(summary.Cases-summary.Accepted) / float64(summary.Cases)
	}
	for tag, bucket := range summary.TagSummaries {
		if bucket.Cases > 0 {
			bucket.AcceptanceRate = float64(bucket.Accepted) / float64(bucket.Cases)
		}
		if bucket.ScoredAccepted > 0 {
			matchRate := float64(bucket.Matched) / float64(bucket.ScoredAccepted)
			bucket.MatchRate = &matchRate
		}
		summary.TagSummaries[tag] = bucket
	}
	for class, bucket := range summary.ClassSummaries {
		if bucket.Cases > 0 {
			bucket.AcceptanceRate = float64(bucket.Accepted) / float64(bucket.Cases)
		}
		if bucket.ScoredAccepted > 0 {
			matchRate := float64(bucket.Matched) / float64(bucket.ScoredAccepted)
			bucket.MatchRate = &matchRate
		}
		summary.ClassSummaries[class] = bucket
	}
	sort.Slice(latencies, func(i, j int) bool { return latencies[i] < latencies[j] })
	if len(latencies) > 0 {
		summary.P50LatencyMS = percentile(latencies, 0.50)
		summary.P95LatencyMS = percentile(latencies, 0.95)
		summary.P99LatencyMS = percentile(latencies, 0.99)
	}
	sort.Slice(routingLatencies, func(i, j int) bool { return routingLatencies[i] < routingLatencies[j] })
	if len(routingLatencies) > 0 {
		p50 := percentile(routingLatencies, 0.50)
		p95 := percentile(routingLatencies, 0.95)
		p99 := percentile(routingLatencies, 0.99)
		summary.P50RoutingLatencyMS = &p50
		summary.P95RoutingLatencyMS = &p95
		summary.P99RoutingLatencyMS = &p99
	}
	return summary
}

func percentile(sorted []int64, quantile float64) int64 {
	index := int(math.Ceil(float64(len(sorted))*quantile)) - 1
	if index < 0 {
		index = 0
	}
	return sorted[index]
}

func writeResults(path string, results []evaluationResult) error {
	file, err := os.OpenFile(path, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o600)
	if err != nil {
		return fmt.Errorf("creating result file: %w", err)
	}
	defer file.Close()
	writer := bufio.NewWriter(file)
	for _, result := range results {
		line, err := common.Marshal(result)
		if err != nil {
			return fmt.Errorf("encoding result %q: %w", result.ID, err)
		}
		if _, err := writer.Write(append(line, '\n')); err != nil {
			return fmt.Errorf("writing result %q: %w", result.ID, err)
		}
	}
	if err := writer.Flush(); err != nil {
		return fmt.Errorf("flushing result file: %w", err)
	}
	return nil
}

func writeSummary(path string, summary evaluationSummary) error {
	contents, err := common.Marshal(summary)
	if err != nil {
		return fmt.Errorf("encoding summary: %w", err)
	}
	file, err := os.OpenFile(path, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o600)
	if err != nil {
		return fmt.Errorf("creating summary file: %w", err)
	}
	defer file.Close()
	if _, err := file.Write(append(contents, '\n')); err != nil {
		return fmt.Errorf("writing summary file: %w", err)
	}
	return nil
}
