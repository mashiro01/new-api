package common

import (
	"context"
	"fmt"
	"regexp"
	"strings"
	"time"

	rootcommon "github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/relaykit/relayconvert"
	"github.com/QuantumNous/new-api/relaykit/types"
)

var dispositionConcreteIndexRegexp = regexp.MustCompile(`\.\d+`)

type RequestFailureScope string

const (
	RequestFailureScopeNone     RequestFailureScope = "none"
	RequestFailureScopeRequest  RequestFailureScope = "request"
	RequestFailureScopeRoute    RequestFailureScope = "route"
	RequestFailureScopeInternal RequestFailureScope = "internal"
)

type RequestAttemptOutcome string

const (
	RequestAttemptOutcomeSuccess          RequestAttemptOutcome = "success"
	RequestAttemptOutcomeCanceled         RequestAttemptOutcome = "canceled"
	RequestAttemptOutcomeTransportFailure RequestAttemptOutcome = "transport_failure"
	RequestAttemptOutcomeRouteIneligible  RequestAttemptOutcome = "route_ineligible"
	RequestAttemptOutcomeRequestFailure   RequestAttemptOutcome = "request_failure"
	RequestAttemptOutcomeInternalFailure  RequestAttemptOutcome = "internal_failure"
)

type RequestAttempt struct {
	AttemptID              string                                 `json:"attempt_id"`
	AttemptIndex           int                                    `json:"attempt_index"`
	CandidateID            string                                 `json:"-"`
	ChannelID              int                                    `json:"-"`
	PhysicalModel          string                                 `json:"-"`
	ProfileID              int64                                  `json:"-"`
	ProfileVersion         int64                                  `json:"-"`
	PriceVersion           string                                 `json:"-"`
	PlannedTargetProtocol  string                                 `json:"-"`
	PlannedTargetDialect   string                                 `json:"-"`
	PlannedMaxConcurrency  int                                    `json:"-"`
	SupportsCacheRead      bool                                   `json:"-"`
	SupportsCacheWrite5m   bool                                   `json:"-"`
	SupportsCacheWrite1h   bool                                   `json:"-"`
	ProviderFamily         string                                 `json:"provider_family,omitempty"`
	Dialect                string                                 `json:"dialect,omitempty"`
	SourceFormat           types.RelayFormat                      `json:"source_format"`
	TargetFormat           types.RelayFormat                      `json:"target_format,omitempty"`
	Mode                   string                                 `json:"mode,omitempty"`
	FailureScope           RequestFailureScope                    `json:"failure_scope"`
	ConverterIDs           []string                               `json:"converter_ids,omitempty"`
	CacheFieldPathsPresent []string                               `json:"cache_field_paths_present,omitempty"`
	DispositionStages      []relayconvert.RequestFieldDisposition `json:"disposition_stages,omitempty"`
	FinalDispositions      []relayconvert.RequestFieldDisposition `json:"final_dispositions,omitempty"`
	TransportCalls         int                                    `json:"transport_calls"`
	OutputStarted          bool                                   `json:"output_started,omitempty"`
	Outcome                RequestAttemptOutcome                  `json:"outcome"`
	FinalRequestFormat     types.RelayFormat                      `json:"final_request_format,omitempty"`
	PromptTokens           int                                    `json:"-"`
	CompletionTokens       int                                    `json:"-"`
	ReasoningTokens        int                                    `json:"-"`
	CacheReadTokens        int                                    `json:"-"`
	CacheWriteTokens5m     int                                    `json:"-"`
	CacheWriteTokens1h     int                                    `json:"-"`
	RequestConversion      []types.RelayFormat                    `json:"-"`
	HealthTracked          bool                                   `json:"-"`
	HealthProbeOwner       string                                 `json:"-"`
	RuntimeDispatchedAt    time.Time                              `json:"-"`
	RuntimeResponseAt      time.Time                              `json:"-"`
	RetryAfterUntilMS      int64                                  `json:"-"`
	RuntimeStreaming       bool                                   `json:"-"`
	RuntimeFinished        bool                                   `json:"-"`
	CapacityLease          CandidateCapacityLease                 `json:"-"`
}

func (info *RelayInfo) SetCurrentRequestAttemptCacheCapabilities(read, write5m, write1h bool) {
	attempt := info.CurrentRequestAttempt()
	if attempt == nil {
		return
	}
	attempt.SupportsCacheRead = read
	attempt.SupportsCacheWrite5m = write5m
	attempt.SupportsCacheWrite1h = write1h
}

func (info *RelayInfo) RequiresProviderCacheIsolation() bool {
	if info == nil || !info.VirtualCacheOwnsCacheSemantics {
		return false
	}
	attempt := info.CurrentRequestAttempt()
	return attempt != nil && (!attempt.SupportsCacheRead || !attempt.SupportsCacheWrite5m)
}

type CandidateCapacityLease interface {
	Release(context.Context) error
}

func (info *RelayInfo) SetCurrentRequestAttemptRoute(candidateID string, channelID int, physicalModel string, profileID, profileVersion int64,
	priceVersion, targetProtocol, targetDialect string, maxConcurrency int,
) {
	attempt := info.CurrentRequestAttempt()
	if attempt == nil {
		return
	}
	attempt.CandidateID = strings.TrimSpace(candidateID)
	attempt.ChannelID = channelID
	attempt.PhysicalModel = strings.TrimSpace(physicalModel)
	attempt.ProfileID = profileID
	attempt.ProfileVersion = profileVersion
	attempt.PriceVersion = strings.TrimSpace(priceVersion)
	attempt.PlannedTargetProtocol = strings.TrimSpace(targetProtocol)
	attempt.PlannedTargetDialect = strings.TrimSpace(targetDialect)
	attempt.PlannedMaxConcurrency = maxConcurrency
}

func (info *RelayInfo) SetCurrentRequestAttemptUsage(prompt, completion, reasoning, cacheRead, cacheWrite5m, cacheWrite1h int) {
	attempt := info.CurrentRequestAttempt()
	if attempt == nil {
		return
	}
	attempt.PromptTokens = prompt
	attempt.CompletionTokens = completion
	attempt.ReasoningTokens = reasoning
	attempt.CacheReadTokens = cacheRead
	attempt.CacheWriteTokens5m = cacheWrite5m
	attempt.CacheWriteTokens1h = cacheWrite1h
}

func (info *RelayInfo) MarkCurrentRequestAttemptOutputStarted() {
	attempt := info.CurrentRequestAttempt()
	if attempt != nil {
		attempt.OutputStarted = true
	}
}

func (info *RelayInfo) BeginRequestAttempt(attemptIndex int) *RequestAttempt {
	if info == nil {
		return nil
	}
	info.RequestConversionChain = []types.RelayFormat{info.RelayFormat}
	info.FinalRequestRelayFormat = ""
	attempt := RequestAttempt{
		AttemptID:         fmt.Sprintf("attempt-%d", attemptIndex),
		AttemptIndex:      attemptIndex,
		SourceFormat:      info.RelayFormat,
		FailureScope:      RequestFailureScopeNone,
		RequestConversion: []types.RelayFormat{info.RelayFormat},
	}
	info.RequestAttempts = append(info.RequestAttempts, attempt)
	index := len(info.RequestAttempts) - 1
	info.activeRequestAttempt = &index
	return &info.RequestAttempts[index]
}

func (info *RelayInfo) CurrentRequestAttempt() *RequestAttempt {
	if info == nil || info.activeRequestAttempt == nil {
		return nil
	}
	index := *info.activeRequestAttempt
	if index < 0 || index >= len(info.RequestAttempts) {
		return nil
	}
	return &info.RequestAttempts[index]
}

func (info *RelayInfo) RefreshCurrentRequestAttemptChannelMeta() {
	attempt := info.CurrentRequestAttempt()
	if attempt == nil || info.ChannelMeta == nil {
		return
	}
	attempt.ProviderFamily = providerFamilyName(info.ApiType)
	options := info.ConvOptions()
	if options.OpenRouterDialect {
		attempt.Dialect = "openrouter"
	} else if attempt.TargetFormat != "" {
		attempt.Dialect = "standard_" + string(attempt.TargetFormat)
	}
}

func providerFamilyName(apiType int) string {
	return rootcommon.ProviderFamilyName(apiType)
}

func (info *RelayInfo) RecordRequestConversionResult(result *relayconvert.RequestResult) {
	if info == nil || result == nil {
		return
	}
	info.FinalRequestRelayFormat = result.To
	attempt := info.CurrentRequestAttempt()
	if attempt == nil {
		return
	}
	attempt.TargetFormat = result.To
	attempt.FinalRequestFormat = result.To
	attempt.DispositionStages = append([]relayconvert.RequestFieldDisposition{}, result.DispositionStages...)
	attempt.FinalDispositions = append([]relayconvert.RequestFieldDisposition{}, result.FinalDispositions...)
	attempt.ConverterIDs = make([]string, 0, len(result.Steps))
	for _, step := range result.Steps {
		attempt.ConverterIDs = append(attempt.ConverterIDs, step.Converter)
	}
	if result.From == result.To {
		attempt.Mode = "native"
	} else {
		attempt.Mode = "convert"
	}
	info.RefreshCurrentRequestAttemptChannelMeta()
	paths := make([]string, 0, len(result.FinalDispositions))
	seen := make(map[string]struct{}, len(result.FinalDispositions))
	for _, disposition := range result.FinalDispositions {
		if _, ok := seen[disposition.Path]; ok {
			continue
		}
		seen[disposition.Path] = struct{}{}
		paths = append(paths, disposition.Path)
	}
	attempt.CacheFieldPathsPresent = paths
}

func (info *RelayInfo) RecordRequestConversionFailure(failure *relayconvert.ConversionFailure) {
	attempt := info.CurrentRequestAttempt()
	if attempt == nil || failure == nil {
		return
	}
	attempt.SourceFormat = failure.From
	attempt.TargetFormat = failure.To
	attempt.DispositionStages = append([]relayconvert.RequestFieldDisposition{}, failure.DispositionStages...)
	attempt.FinalDispositions = append([]relayconvert.RequestFieldDisposition{}, failure.FinalDispositions...)
	attempt.CacheFieldPathsPresent = cacheFieldPathsFromDispositions(attempt.FinalDispositions)
	switch failure.Scope {
	case relayconvert.ConversionFailureScopeRoute:
		attempt.Mode = "ineligible"
	case relayconvert.ConversionFailureScopeRequest:
		attempt.Mode = "request_invalid"
	default:
		attempt.Mode = "internal_error"
	}
	attempt.ConverterIDs = make([]string, 0, len(failure.Completed)+1)
	for _, step := range failure.Completed {
		attempt.ConverterIDs = append(attempt.ConverterIDs, step.Converter)
	}
	if failure.ConverterID != "" {
		attempt.ConverterIDs = append(attempt.ConverterIDs, failure.ConverterID)
	}
	info.RefreshCurrentRequestAttemptChannelMeta()
}

func (info *RelayInfo) RecordRequestPolicyDisposition(disposition relayconvert.RequestFieldDisposition) {
	attempt := info.CurrentRequestAttempt()
	if attempt == nil {
		return
	}
	attempt.DispositionStages = append(attempt.DispositionStages, disposition)
	replaced := false
	for i, final := range attempt.FinalDispositions {
		if dispositionPathMatches(final.Path, disposition.Path) || dispositionPathMatches(final.DestinationPath, disposition.Path) {
			attempt.FinalDispositions[i] = disposition
			replaced = true
		}
	}
	if replaced {
		return
	}
	attempt.FinalDispositions = append(attempt.FinalDispositions, disposition)
}

func dispositionPathMatches(pattern, path string) bool {
	if pattern == "" || path == "" {
		return false
	}
	return normalizedDispositionPath(pattern) == normalizedDispositionPath(path)
}

func normalizedDispositionPath(path string) string {
	path = strings.TrimPrefix(strings.TrimSpace(path), "$")
	path = strings.TrimPrefix(path, ".")
	path = strings.ReplaceAll(path, "[role=system]", "")
	path = strings.ReplaceAll(path, "[*]", "")
	path = strings.ReplaceAll(path, ".*", "")
	return dispositionConcreteIndexRegexp.ReplaceAllString(path, "")
}

func cacheFieldPathsFromDispositions(dispositions []relayconvert.RequestFieldDisposition) []string {
	paths := make([]string, 0, len(dispositions))
	seen := make(map[string]struct{}, len(dispositions))
	for _, disposition := range dispositions {
		if disposition.Path == "" {
			continue
		}
		if _, ok := seen[disposition.Path]; ok {
			continue
		}
		seen[disposition.Path] = struct{}{}
		paths = append(paths, disposition.Path)
	}
	return paths
}

func (info *RelayInfo) MarkCurrentRequestAttemptSuccess(transportCalls int) {
	attempt := info.CurrentRequestAttempt()
	if attempt == nil {
		return
	}
	attempt.Outcome = RequestAttemptOutcomeSuccess
	attempt.FailureScope = RequestFailureScopeNone
	attempt.TransportCalls = transportCalls
	attempt.RequestConversion = append([]types.RelayFormat{}, info.RequestConversionChain...)
	attempt.FinalRequestFormat = info.GetFinalRequestRelayFormat()
}

func (info *RelayInfo) FinishRequestAttempt(
	outcome RequestAttemptOutcome,
	failureScope RequestFailureScope,
	transportCalls int,
) {
	attempt := info.CurrentRequestAttempt()
	if attempt == nil {
		return
	}
	attempt.Outcome = outcome
	attempt.FailureScope = failureScope
	attempt.TransportCalls = transportCalls
	attempt.RequestConversion = append([]types.RelayFormat{}, info.RequestConversionChain...)
	attempt.FinalRequestFormat = info.GetFinalRequestRelayFormat()
	info.activeRequestAttempt = nil
}

func (info *RelayInfo) SuccessfulRequestConversion() []types.RelayFormat {
	if info == nil {
		return []types.RelayFormat{}
	}
	for i := len(info.RequestAttempts) - 1; i >= 0; i-- {
		attempt := info.RequestAttempts[i]
		if attempt.Outcome == RequestAttemptOutcomeSuccess {
			return append([]types.RelayFormat{}, attempt.RequestConversion...)
		}
	}
	return []types.RelayFormat{}
}
