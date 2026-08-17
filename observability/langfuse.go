package observability

import (
	"context"
	"encoding/base64"
	"fmt"
	"os"
	"strings"
	"sync"
	"time"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/exporters/otlp/otlptrace/otlptracehttp"
	"go.opentelemetry.io/otel/sdk/resource"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/trace"
)

const langfuseTracePath = "/api/public/otel/v1/traces"

var (
	langfuseMu     sync.RWMutex
	langfuseTracer trace.Tracer
)

type AutoRouteTrace struct {
	RequestID               string
	VirtualModel            string
	IngressProtocol         string
	Planner                 string
	CandidateConfigHash     string
	RouterConfigHash        string
	PlannedCandidate        string
	ActualCandidate         string
	RouterCategory          string
	RouterDecision          string
	RouterSuggestedEffort   string
	RouterSuggestedThinking string
	GatewayOutcome          string
	ErrorCode               string
	RequirementsJSON        string
	AttemptsJSON            string
	AttemptCount            int
	RouterConfidence        float64
	RouterLatency           time.Duration
	Duration                time.Duration
	FirstResponse           *time.Duration
	StartedAt               time.Time
}

// InitLangfuse configures an isolated OTLP exporter when both Langfuse keys are
// present. It does not replace the process-wide OpenTelemetry provider.
func InitLangfuse(ctx context.Context) (func(context.Context) error, bool, error) {
	publicKey := strings.TrimSpace(os.Getenv("LANGFUSE_PUBLIC_KEY"))
	secretKey := strings.TrimSpace(os.Getenv("LANGFUSE_SECRET_KEY"))
	if publicKey == "" && secretKey == "" {
		return func(context.Context) error { return nil }, false, nil
	}
	if publicKey == "" || secretKey == "" {
		return nil, false, fmt.Errorf("LANGFUSE_PUBLIC_KEY and LANGFUSE_SECRET_KEY must be configured together")
	}
	baseURL := strings.TrimSpace(os.Getenv("LANGFUSE_BASE_URL"))
	if baseURL == "" {
		baseURL = "http://localhost:3000"
	}
	endpoint := strings.TrimRight(baseURL, "/") + langfuseTracePath
	auth := base64.StdEncoding.EncodeToString([]byte(publicKey + ":" + secretKey))
	exporter, err := otlptracehttp.New(ctx,
		otlptracehttp.WithEndpointURL(endpoint),
		otlptracehttp.WithHeaders(map[string]string{
			"Authorization":                "Basic " + auth,
			"x-langfuse-ingestion-version": "4",
		}),
	)
	if err != nil {
		return nil, false, fmt.Errorf("initialize Langfuse OTLP exporter: %w", err)
	}
	provider := sdktrace.NewTracerProvider(
		sdktrace.WithBatcher(exporter),
		sdktrace.WithResource(resource.NewSchemaless(attribute.String("service.name", "new-api"))),
	)
	langfuseMu.Lock()
	langfuseTracer = provider.Tracer("new-api/auto-route")
	langfuseMu.Unlock()
	return provider.Shutdown, true, nil
}

// RecordAutoRoute emits one completed generation without blocking the request
// on Langfuse delivery. The batch exporter handles network I/O asynchronously.
func RecordAutoRoute(ctx context.Context, record AutoRouteTrace) {
	langfuseMu.RLock()
	tracer := langfuseTracer
	langfuseMu.RUnlock()
	if tracer == nil {
		return
	}
	startedAt := record.StartedAt
	if startedAt.IsZero() {
		startedAt = time.Now().Add(-record.Duration)
	}
	_, span := tracer.Start(ctx, "auto-route", trace.WithTimestamp(startedAt), trace.WithAttributes(
		attribute.String("langfuse.trace.name", "auto-virtual-model"),
		attribute.String("langfuse.observation.type", "generation"),
		attribute.String("langfuse.observation.model.name", record.VirtualModel),
		attribute.String("langfuse.observation.input", record.RequirementsJSON),
		attribute.String("langfuse.observation.output", record.AttemptsJSON),
		attribute.String("langfuse.trace.metadata.request_id", record.RequestID),
		attribute.String("langfuse.trace.metadata.ingress_protocol", record.IngressProtocol),
		attribute.String("langfuse.observation.metadata.planner", record.Planner),
		attribute.String("langfuse.observation.metadata.candidate_config_hash", record.CandidateConfigHash),
		attribute.String("langfuse.observation.metadata.router_config_hash", record.RouterConfigHash),
		attribute.String("langfuse.observation.metadata.planned_candidate", record.PlannedCandidate),
		attribute.String("langfuse.observation.metadata.actual_candidate", record.ActualCandidate),
		attribute.String("langfuse.observation.metadata.router_category", record.RouterCategory),
		attribute.String("langfuse.observation.metadata.router_decision", record.RouterDecision),
		attribute.String("langfuse.observation.metadata.router_effort", record.RouterSuggestedEffort),
		attribute.String("langfuse.observation.metadata.router_thinking", record.RouterSuggestedThinking),
		attribute.String("langfuse.observation.metadata.gateway_outcome", record.GatewayOutcome),
		attribute.String("langfuse.observation.metadata.error_code", record.ErrorCode),
		attribute.Int("langfuse.observation.metadata.attempt_count", record.AttemptCount),
		attribute.Float64("langfuse.observation.metadata.router_confidence", record.RouterConfidence),
		attribute.Int64("langfuse.observation.metadata.router_latency_ms", record.RouterLatency.Milliseconds()),
		attribute.Int64("langfuse.observation.metadata.duration_ms", record.Duration.Milliseconds()),
	))
	if record.FirstResponse != nil {
		span.SetAttributes(
			attribute.Int64("langfuse.observation.metadata.first_response_ms", record.FirstResponse.Milliseconds()),
			attribute.String("langfuse.observation.completion_start_time", startedAt.Add(*record.FirstResponse).UTC().Format(time.RFC3339Nano)),
		)
	}
	if record.ErrorCode != "" || record.GatewayOutcome != "succeeded" {
		span.SetStatus(codes.Error, record.ErrorCode)
	}
	span.End(trace.WithTimestamp(startedAt.Add(record.Duration)))
}
