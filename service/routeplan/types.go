package routeplan

import (
	"context"
	"errors"
)

var (
	ErrInvalidRequest      = errors.New("invalid auto route request")
	ErrInvalidRoute        = errors.New("invalid auto route")
	ErrContractViolation   = errors.New("virtual model contract violation")
	ErrNoEligibleCandidate = errors.New("no eligible auto route candidate")
)

const (
	DeterministicPlannerVersion = "deterministic-v1"
	SelectionFactsVersion       = "v2"
)

type Planner interface {
	Plan(ctx context.Context, request Request) (Plan, error)
}

type PrivacyMode uint8

const (
	PrivacyModeUnknown PrivacyMode = iota
	PrivacyModeZeroDataRetention
	PrivacyModeManagedSession
)

type Compatibility uint8

const (
	CompatibilityUnknown Compatibility = iota
	CompatibilityLossless
	CompatibilityAuthorizedLossy
	CompatibilityIncompatible
)

type Requirements struct {
	IngressProtocol       string
	InputTokens           int64
	MaxOutputTokens       int64
	Tools                 bool
	RequiredToolChoice    bool
	ToolContinuation      bool
	ParallelTools         bool
	StructuredOutput      bool
	Reasoning             bool
	Streaming             bool
	CacheRead             bool
	CacheWrite5m          bool
	CacheWrite1h          bool
	VirtualCache          bool
	RequestedThinkingMode string
	ThinkingMode          string
	RequestedEffort       string
	ResolvedEffort        string
}

// VirtualModelContract is the stable behavior exposed to clients. It is
// deliberately separate from candidate capabilities: the contract says what
// the virtual model promises, while candidates say how that promise is met.
type VirtualModelContract struct {
	IngressProtocols       []string
	ContextWindowTokens    int64
	MaxOutputTokens        int64
	ThinkingModes          []string
	EffortLevels           []string
	DefaultThinkingMode    string
	DefaultEffort          string
	MinimumReadyCandidates int
	Tools                  bool
	RequiredToolChoice     bool
	ParallelTools          bool
	StructuredOutput       bool
	Streaming              bool
	CacheRead              bool
	CacheWrite5m           bool
	CacheWrite1h           bool
}

type Capabilities struct {
	ContextWindowTokens int64
	MaxOutputTokens     int64
	Tools               bool
	RequiredToolChoice  bool
	ParallelTools       bool
	StructuredOutput    bool
	Reasoning           bool
	Streaming           bool
	CacheRead           bool
	CacheWrite5m        bool
	CacheWrite1h        bool
	ZeroDataRetention   bool
	ManagedSession      bool
}

// Candidate contains routing facts only. Credentials and request content stay
// outside the planner.
type Candidate struct {
	ID                            string
	ProfileID                     int64
	ProfileRevision               int
	PricingVersion                string
	SupplierEstimatedCostMicrousd *int64
	EligibilityFailure            ReasonCode
	ObservedEligibilityFailure    ReasonCode
	Model                         string
	ChannelID                     int
	TargetProtocol                string
	TargetDialect                 string
	ThinkingModes                 []string
	EffortLevels                  []string
	SemanticCategories            []string
	Rank                          int
	MaxConcurrency                int
	Available                     bool
	AllowLossy                    bool
	Compatibility                 Compatibility
	Capabilities                  Capabilities
}

// RuntimeSnapshot is a bounded, rolling view of recent supplier behavior. It
// contains operational evidence only; model quality remains separately rated.
type RuntimeSnapshot struct {
	Samples                        int64
	E2ESamples                     int64
	TTFTSamples                    int64
	ResponseHeaderSamples          int64
	SuccessRateBPS                 int64
	ProviderFailureRateBPS         int64
	RateLimitedRateBPS             int64
	ServerErrorRateBPS             int64
	AverageResponseHeaderMS        int64
	P95TTFTMS                      int64
	P95TTFTOverflow                bool
	P95E2EMS                       int64
	P95E2EOverflow                 bool
	TPOTSamples                    int64
	P95TPOTMicros                  int64
	P95TPOTOverflow                bool
	InFlight                       int64
	CacheHitRateBPS                int64
	ThroughputMilliTokensPerSecond int64
	LongSamples                    int64
	LongSuccessRateBPS             int64
	LongE2ESamples                 int64
	LongP95E2EMS                   int64
	LongP95E2EOverflow             bool
	LongTPOTSamples                int64
	LongP95TPOTMicros              int64
	LongP95TPOTOverflow            bool
	CapacityActive                 int32
	CapacityLimit                  int32
	RetryAfterUntilMS              int64
	DurableEvidence                bool
	EvidenceTruncated              bool
}

func (snapshot RuntimeSnapshot) CapacityHeadroomBPS() int64 {
	if snapshot.CapacityLimit <= 0 {
		return 0
	}
	return max(int64(snapshot.CapacityLimit-snapshot.CapacityActive), 0) * 10_000 / int64(snapshot.CapacityLimit)
}

type Route struct {
	Model            string
	DefaultCandidate string
	Candidates       []Candidate
}

type Request struct {
	Route             Route
	Contract          *VirtualModelContract
	PrivacyMode       PrivacyMode
	Requirements      Requirements
	AffinityCandidate string
	Runtime           map[string]RuntimeSnapshot
}

type ReasonCode string

const (
	ReasonAffinityRetained   ReasonCode = "affinity_retained"
	ReasonDefaultCandidate   ReasonCode = "default_candidate"
	ReasonRankFallback       ReasonCode = "rank_fallback"
	ReasonSemanticAdvice     ReasonCode = "semantic_advice"
	ReasonRuntimeReliability ReasonCode = "runtime_reliability"
	ReasonRuntimeLatency     ReasonCode = "runtime_latency"
	ReasonRuntimeGeneration  ReasonCode = "runtime_generation_speed"
	ReasonCapacityHeadroom   ReasonCode = "capacity_headroom"
	ReasonSemanticRouter     ReasonCode = "semantic_router"

	ReasonUnavailable                   ReasonCode = "unavailable"
	ReasonCircuitOpen                   ReasonCode = "circuit_open"
	ReasonCapacityFull                  ReasonCode = "capacity_full"
	ReasonRateLimitCooldown             ReasonCode = "rate_limit_cooldown"
	ReasonIncompatibleProtocol          ReasonCode = "incompatible_protocol"
	ReasonPrivacyUnsupported            ReasonCode = "privacy_unsupported"
	ReasonContextTooLarge               ReasonCode = "context_too_large"
	ReasonOutputTooLarge                ReasonCode = "output_too_large"
	ReasonToolsUnsupported              ReasonCode = "tools_unsupported"
	ReasonRequiredToolChoiceUnsupported ReasonCode = "required_tool_choice_unsupported"
	ReasonParallelUnsupported           ReasonCode = "parallel_tools_unsupported"
	ReasonStructuredUnsupported         ReasonCode = "structured_output_unsupported"
	ReasonReasoningUnsupported          ReasonCode = "reasoning_unsupported"
	ReasonStreamingUnsupported          ReasonCode = "streaming_unsupported"
	ReasonCacheReadUnsupported          ReasonCode = "cache_read_unsupported"
	ReasonCacheWrite5mUnsupported       ReasonCode = "cache_write_5m_unsupported"
	ReasonCacheWrite1hUnsupported       ReasonCode = "cache_write_1h_unsupported"
	ReasonThinkingModeUnsupported       ReasonCode = "thinking_mode_unsupported"
	ReasonEffortUnsupported             ReasonCode = "effort_unsupported"
	ReasonProfileMissing                ReasonCode = "profile_missing"
	ReasonProfileIneligible             ReasonCode = "profile_ineligible"
	ReasonProfileStale                  ReasonCode = "profile_stale"
	ReasonProfileMismatch               ReasonCode = "profile_mismatch"
	ReasonContextEvidenceMissing        ReasonCode = "context_evidence_missing"
	ReasonContextEvidenceStale          ReasonCode = "context_evidence_stale"
	ReasonContextEvidenceMismatch       ReasonCode = "context_evidence_mismatch"
)

type Rejection struct {
	CandidateID string
	Reasons     []ReasonCode
}

type Target struct {
	CandidateID                   string
	ProfileID                     int64
	ProfileRevision               int
	PricingVersion                string
	SupplierEstimatedCostMicrousd *int64
	Model                         string
	ChannelID                     int
	TargetProtocol                string
	TargetDialect                 string
	Compatibility                 Compatibility
	SemanticCategories            []string
	ThinkingModes                 []string
	EffortLevels                  []string
	SupportsReasoning             bool
	SupportsCacheRead             bool
	SupportsCacheWrite5m          bool
	SupportsCacheWrite1h          bool
	MaxConcurrency                int
}

// CandidateSelectionFacts is selection-only routing evidence. CandidateID is
// the sole join key; physical targets and customer billing data never cross the
// semantic-router boundary. Nil values mean that no trustworthy supplier fact
// is available and must not be interpreted as zero.
type CandidateSelectionFacts struct {
	CandidateID                   string  `json:"candidate_id"`
	ProfileID                     *int64  `json:"profile_id"`
	ProfileRevision               *int    `json:"profile_revision"`
	PricingVersion                *string `json:"pricing_version"`
	SupplierEstimatedCostMicrousd *int64  `json:"supplier_estimated_cost_microusd"`
	ObservedP95TPOTMicros         *int64  `json:"observed_p95_tpot_micros"`
}

type SelectionFacts struct {
	Version    string                    `json:"version"`
	Revision   string                    `json:"revision"`
	Candidates []CandidateSelectionFacts `json:"candidates"`
}

type Plan struct {
	VirtualModel       string
	Planner            string
	ConfigHash         string
	SemanticConfigHash string
	Selected           Target
	Fallbacks          []Target
	EligibleCandidates []Target
	PreferredCandidate string
	Reason             ReasonCode
	Switched           bool
	Rejections         []Rejection
	Observations       []Rejection
	Semantic           *SemanticShadow
	Runtime            map[string]RuntimeSnapshot
}

func (p Plan) SelectionFacts() SelectionFacts {
	facts := SelectionFacts{
		Version: SelectionFactsVersion, Revision: p.ConfigHash,
		Candidates: make([]CandidateSelectionFacts, 0, len(p.EligibleCandidates)),
	}
	for _, candidate := range p.EligibleCandidates {
		item := CandidateSelectionFacts{
			CandidateID:                   candidate.CandidateID,
			SupplierEstimatedCostMicrousd: candidate.SupplierEstimatedCostMicrousd,
		}
		if candidate.ProfileID > 0 {
			profileID := candidate.ProfileID
			item.ProfileID = &profileID
		}
		if candidate.ProfileRevision > 0 {
			profileRevision := candidate.ProfileRevision
			item.ProfileRevision = &profileRevision
		}
		if candidate.PricingVersion != "" {
			pricingVersion := candidate.PricingVersion
			item.PricingVersion = &pricingVersion
		}
		if runtime, exists := p.Runtime[candidate.CandidateID]; exists && runtime.DurableEvidence &&
			!runtime.EvidenceTruncated && runtime.TPOTSamples >= minimumRuntimeSamples &&
			runtime.LongTPOTSamples >= minimumRuntimeLongSamples && runtime.P95TPOTMicros > 0 &&
			runtime.LongP95TPOTMicros > 0 && !runtime.P95TPOTOverflow && !runtime.LongP95TPOTOverflow {
			observedP95TPOTMicros := runtime.P95TPOTMicros
			item.ObservedP95TPOTMicros = &observedP95TPOTMicros
		}
		facts.Candidates = append(facts.Candidates, item)
	}
	return facts
}

// SemanticShadow records the vLLM Semantic Router result. Applied is true when
// active routing changed the executable plan; Shadow results remain advisory.
type SemanticShadow struct {
	Status                string
	CandidateID           string
	Agrees                *bool
	Category              string
	Decision              string
	Complexity            string
	AdviceVersion         string
	AdviceCategory        string
	SuggestedThinkingMode string
	SuggestedEffort       string
	Confidence            float64
	LatencyMS             int64
	PromptTruncated       bool
	ReplayID              string
	RankedCandidates      []SemanticCandidateScore
	OperationalDecision   *OperationalDecision
	Signals               []SemanticSignal
	MatchedRules          []string
	Applied               bool
	ApplyReason           string
}

// OperationalDecision records a bounded, prompt-free RouterDC tie-break. The
// candidate identifiers are public Auto candidate IDs, never physical targets.
type OperationalDecision struct {
	Applied          bool
	Reason           string
	SemanticWinner   string
	SelectedModel    string
	Margin           float64
	Shortlist        []string
	ActiveDimensions []string
}

// SemanticCandidateScore preserves the exact fallback order returned by the
// semantic selector. CandidateID is the public Auto candidate identity, never
// a provider model name.
type SemanticCandidateScore struct {
	CandidateID string  `json:"candidate"`
	Score       float64 `json:"score"`
}

// SemanticSignal is a bounded, prompt-free signal name returned by the router.
// It is safe for administrator-only routing audit metadata.
type SemanticSignal struct {
	Type string `json:"type"`
	Name string `json:"name"`
}

type AuditRecord struct {
	Plan                Plan
	Requirements        Requirements
	CanonicalSchema     string
	CanonicalRevision   string
	RouteTotalLatencyMS *int64
	SelectionLatencyMS  *int64
	ErrorCode           string
}
