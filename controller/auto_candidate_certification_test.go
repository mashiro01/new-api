package controller

import (
	"context"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/service/routeplan"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

const successfulAutoCandidateProbeResponse = `{"id":"chatcmpl-test","object":"chat.completion","created":1,"model":"gpt-4o-mini","choices":[{"index":0,"message":{"role":"assistant","content":"probe-ok"},"finish_reason":"stop"}],"usage":{"prompt_tokens":32768,"completion_tokens":1,"total_tokens":32769,"prompt_tokens_details":{"cached_tokens":4,"cached_creation_tokens":4}}}`

const successfulFirstCapacityRungResponse = `{"id":"chatcmpl-capacity","object":"chat.completion","created":1,"model":"gpt-4o-mini","choices":[{"index":0,"message":{"role":"assistant","content":"probe-ok"},"finish_reason":"stop"}],"usage":{"prompt_tokens":4080,"completion_tokens":1,"total_tokens":4081}}`

type autoCandidateCertificationFixture struct {
	db           *gorm.DB
	physical     *model.Channel
	configured   dto.AutoChannelCandidate
	autoChannel  *model.Channel
	capabilities *model.ResolvedModelCapabilities
	requirements routeplan.Requirements
}

func TestCertifyAutoCandidateProfilePublishesEligibleWithEmpiricalContextEvidence(t *testing.T) {
	var requests atomic.Int32
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		requests.Add(1)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(successfulAutoCandidateProbeResponse))
	}))
	t.Cleanup(upstream.Close)
	fixture := setupAutoCandidateCertificationFixture(t, "auto_candidate_certification_eligible", &upstream.URL)

	evidence, err := certifyAutoCandidateProfile(
		t.Context(), fixture.autoChannel.Id, fixture.physical, fixture.configured, fixture.capabilities,
		fixture.requirements, 1, "probe-deferred", 100, 200,
	)

	require.NoError(t, err)
	require.NotNil(t, evidence)
	assert.Equal(t, model.AutoCandidateCertificationEligible, evidence.Status)
	assert.Empty(t, evidence.ErrorCode)
	assert.EqualValues(t, 6, requests.Load())
	var count int64
	require.NoError(t, fixture.db.Model(&model.AutoCandidateCertification{}).Count(&count).Error)
	assert.Equal(t, int64(1), count)
	require.NoError(t, fixture.db.Model(&model.AutoCandidateContextCapacity{}).Count(&count).Error)
	assert.Equal(t, int64(1), count)
}

func TestEnsureAutoCandidateContextCapacityStopsAndPublishesBestRung(t *testing.T) {
	tests := []struct {
		name          string
		secondHandler func(http.ResponseWriter)
	}{
		{
			name: "higher rung request fails",
			secondHandler: func(w http.ResponseWriter) {
				http.Error(w, "probe failed", http.StatusBadRequest)
			},
		},
		{
			name: "higher rung usage does not advance",
			secondHandler: func(w http.ResponseWriter) {
				w.Header().Set("Content-Type", "application/json")
				_, _ = w.Write([]byte(`{"id":"chatcmpl-short","object":"chat.completion","created":1,"model":"gpt-4o-mini","choices":[{"index":0,"message":{"role":"assistant","content":"probe-ok"},"finish_reason":"stop"}],"usage":{"prompt_tokens":5000,"completion_tokens":1,"total_tokens":5001}}`))
			},
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			var requests atomic.Int32
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				requestNumber := requests.Add(1)
				if requestNumber == 1 {
					w.Header().Set("Content-Type", "application/json")
					_, _ = w.Write([]byte(successfulFirstCapacityRungResponse))
					return
				}
				test.secondHandler(w)
			}))
			t.Cleanup(upstream.Close)
			fixture := setupAutoCandidateCertificationFixture(t, "context_ladder_"+test.name, &upstream.URL)
			started, err := service.ResolveAutoCandidateProfileSpec(
				fixture.physical, fixture.configured, fixture.requirements, fixture.capabilities,
				autoCandidateProbeSuiteRevision,
			)
			require.NoError(t, err)

			evidence, err := ensureAutoCandidateContextCapacity(
				t.Context(), fixture.autoChannel.Id, fixture.physical, fixture.configured, fixture.capabilities,
				fixture.requirements, 1, "capacity-ladder", 100, 200, started,
			)

			require.NoError(t, err)
			assert.EqualValues(t, 2, requests.Load())
			assert.Equal(t, int64(4_096), evidence.ProbeTargetTokens)
			assert.Equal(t, int64(4_096), evidence.VerifiedContextTokens)
			assert.Equal(t, model.AutoCandidateContextVerificationLowerBound, evidence.VerificationLevel)
			var count int64
			require.NoError(t, fixture.db.Model(&model.AutoCandidateContextCapacity{}).Count(&count).Error)
			assert.Equal(t, int64(1), count)
		})
	}
}

func TestExecuteAutoCandidateProbePlanOrdinaryFailureDoesNotCancelUnrelatedProbe(t *testing.T) {
	var requests atomic.Int32
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, request *http.Request) {
		requests.Add(1)
		if request.URL.Path == "/v1/probe-failure" {
			http.Error(w, "probe failed", http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(successfulAutoCandidateProbeResponse))
	}))
	t.Cleanup(upstream.Close)
	fixture := setupAutoCandidateCertificationFixture(t, "auto_candidate_probe_unrelated", &upstream.URL)

	required, outcomes, err := executeAutoCandidateProbePlan(
		t.Context(), fixture.physical, 1, fixture.configured.Model, fixture.configured.TargetProtocol,
		autoCandidateProbePlan{Cases: []autoCandidateProbeSpec{
			newAutoCandidateOpenAIProbeSpec("failed", "/v1/probe-failure", autoProbeEvidenceResponseSuccess, "", 0),
			newAutoCandidateOpenAIProbeSpec("unrelated", "/v1/probe-success", autoProbeEvidenceResponseSuccess, "", 0),
		}},
	)

	require.NoError(t, err)
	assert.Equal(t, []string{"failed", "unrelated"}, required)
	require.Len(t, outcomes, 2)
	assert.False(t, outcomes[0].Passed)
	assert.Equal(t, autoProbeErrorExecutionFailed, outcomes[0].ErrorCode)
	assert.True(t, outcomes[1].Passed)
	assert.Empty(t, outcomes[1].ErrorCode)
	assert.EqualValues(t, 2, requests.Load())
}

func TestExecuteAutoCandidateProbePlanCachePrimeFailureBlocksOnlyCorrespondingRead(t *testing.T) {
	var requests atomic.Int32
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, request *http.Request) {
		requests.Add(1)
		if request.URL.Path == "/v1/cache-a-prime" {
			http.Error(w, "cache prime failed", http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(successfulAutoCandidateProbeResponse))
	}))
	t.Cleanup(upstream.Close)
	fixture := setupAutoCandidateCertificationFixture(t, "auto_candidate_probe_sequences", &upstream.URL)

	_, outcomes, err := executeAutoCandidateProbePlan(
		t.Context(), fixture.physical, 1, fixture.configured.Model, fixture.configured.TargetProtocol,
		autoCandidateProbePlan{Cases: []autoCandidateProbeSpec{
			newAutoCandidateOpenAIProbeSpec("cache-a-prime", "/v1/cache-a-prime", autoProbeEvidenceCacheWriteUsage, "cache-a", 0),
			newAutoCandidateOpenAIProbeSpec("cache-a-read", "/v1/cache-a-read", autoProbeEvidenceCacheReadUsage, "cache-a", 1),
			newAutoCandidateOpenAIProbeSpec("cache-b-prime", "/v1/cache-b-prime", autoProbeEvidenceCacheWriteUsage, "cache-b", 0),
			newAutoCandidateOpenAIProbeSpec("cache-b-read", "/v1/cache-b-read", autoProbeEvidenceCacheReadUsage, "cache-b", 1),
		}},
	)

	require.NoError(t, err)
	require.Len(t, outcomes, 4)
	assert.False(t, outcomes[0].Passed)
	assert.Equal(t, "probe_sequence_prerequisite_failed", outcomes[1].ErrorCode)
	assert.True(t, outcomes[2].Passed)
	assert.True(t, outcomes[3].Passed)
	assert.EqualValues(t, 3, requests.Load())
}

func TestExecuteAutoCandidateProbePlanStopsOnParentCancellation(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	cancel()

	required, outcomes, err := executeAutoCandidateProbePlan(ctx, nil, 1, "model", dto.AutoTargetOpenAIChat, autoCandidateProbePlan{
		Cases: []autoCandidateProbeSpec{{ID: "protocol-basic", Evidence: autoProbeEvidenceResponseSuccess}},
	})

	assert.ErrorIs(t, err, context.Canceled)
	assert.Nil(t, required)
	assert.Nil(t, outcomes)
}

func TestCertifyAutoCandidateProfileParentCancellationPublishesNoEvidence(t *testing.T) {
	fixture := setupAutoCandidateCertificationFixture(t, "auto_candidate_certification_cancelled", nil)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()

	evidence, err := certifyAutoCandidateProfile(
		ctx, fixture.autoChannel.Id, fixture.physical, fixture.configured, fixture.capabilities,
		fixture.requirements, 1, "probe-cancelled", 100, 200,
	)

	assert.ErrorIs(t, err, context.Canceled)
	assert.Nil(t, evidence)
	var count int64
	require.NoError(t, fixture.db.Model(&model.AutoCandidateCertification{}).Count(&count).Error)
	assert.Zero(t, count)
}

func TestCertifyAutoCandidateProfileRejectsPublicationAfterProfileChanges(t *testing.T) {
	tests := []struct {
		name          string
		mutate        func(*testing.T, *autoCandidateCertificationFixture)
		assertChanged func(*testing.T, service.AutoCandidateProfileSpec, service.AutoCandidateProfileSpec)
	}{
		{
			name: "candidate identity",
			mutate: func(t *testing.T, fixture *autoCandidateCertificationFixture) {
				settings := fixture.autoChannel.GetOtherSettings()
				settings.Auto.Candidates[0].TargetDialect = "changed-dialect"
				fixture.autoChannel.SetOtherSettings(settings)
				require.NoError(t, fixture.db.Model(&model.Channel{}).
					Where("id = ?", fixture.autoChannel.Id).
					Update("settings", fixture.autoChannel.OtherSettings).Error)
			},
			assertChanged: func(t *testing.T, started, current service.AutoCandidateProfileSpec) {
				assert.NotEqual(t, started.IdentityHash, current.IdentityHash)
			},
		},
		{
			name: "physical execution config",
			mutate: func(t *testing.T, fixture *autoCandidateCertificationFixture) {
				require.NoError(t, fixture.db.Model(&model.Channel{}).
					Where("id = ?", fixture.physical.Id).
					Update("param_override", `{"temperature":0}`).Error)
			},
			assertChanged: func(t *testing.T, started, current service.AutoCandidateProfileSpec) {
				assert.NotEqual(t, started.ExecutionRevision, current.ExecutionRevision)
			},
		},
		{
			name: "capability revision",
			mutate: func(t *testing.T, fixture *autoCandidateCertificationFixture) {
				require.NoError(t, fixture.db.Model(&model.Model{}).
					Where("model_name = ?", fixture.configured.Model).
					Update("capabilities", model.JSONValue(`{"context_window_tokens":120000,"max_output_tokens":10000,"protocols":["openai-chat"],"thinking_modes":["disabled"],"reasoning":true}`)).Error)
			},
			assertChanged: func(t *testing.T, started, current service.AutoCandidateProfileSpec) {
				assert.NotEqual(t, started.CapabilityRevision, current.CapabilityRevision)
			},
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			fixture := setupAutoCandidateCertificationFixture(t, "auto_candidate_spec_change_"+test.name, nil)
			started, err := service.ResolveAutoCandidateProfileSpec(
				fixture.physical, fixture.configured, fixture.requirements, fixture.capabilities,
				autoCandidateProbeSuiteRevision,
			)
			require.NoError(t, err)
			test.mutate(t, &fixture)
			current, err := reloadAutoCandidateProfileSpec(
				t.Context(), fixture.autoChannel.Id, fixture.configured.ID, fixture.requirements,
			)
			require.NoError(t, err)
			test.assertChanged(t, started, current)
			outcome := boundedAutoCandidateProbeOutcome(
				"protocol-basic", string(autoProbeEvidenceResponseSuccess), autoProbeErrorExecutionFailed, nil,
			)

			evidence, err := service.PublishAutoCandidateCertification(t.Context(), service.AutoCandidateCertificationPublication{
				ProbeID: "probe-revision-change", StartedSpec: started, CurrentSpec: current,
				RequiredProbeNames: []string{outcome.Name}, Outcomes: []service.AutoCandidateCertificationProbeOutcome{outcome},
				CheckedAt: 100, ExpiresAt: 200,
			})

			assert.ErrorIs(t, err, service.ErrAutoCandidateCertificationSpecChanged)
			assert.Nil(t, evidence)
			var count int64
			require.NoError(t, fixture.db.Model(&model.AutoCandidateCertification{}).Count(&count).Error)
			assert.Zero(t, count)
		})
	}
}

func TestExecuteAutoCandidateProbePlanDoesNotWriteSupplierRequestAttempt(t *testing.T) {
	previousLedger := common.AutoSupplierAttemptLedgerEnabled
	common.AutoSupplierAttemptLedgerEnabled = true
	t.Cleanup(func() { common.AutoSupplierAttemptLedgerEnabled = previousLedger })

	var requests atomic.Int32
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		requests.Add(1)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(successfulAutoCandidateProbeResponse))
	}))
	t.Cleanup(upstream.Close)
	fixture := setupAutoCandidateCertificationFixture(t, "auto_candidate_probe_supplier_attempt", &upstream.URL)

	_, outcomes, err := executeAutoCandidateProbePlan(
		t.Context(), fixture.physical, 1, fixture.configured.Model, fixture.configured.TargetProtocol,
		autoCandidateProbePlan{Cases: []autoCandidateProbeSpec{
			newAutoCandidateOpenAIProbeSpec("protocol-basic", "/v1/probe", autoProbeEvidenceResponseSuccess, "", 0),
		}},
	)

	require.NoError(t, err)
	require.Len(t, outcomes, 1)
	assert.True(t, outcomes[0].Passed)
	assert.EqualValues(t, 1, requests.Load())
	var count int64
	require.NoError(t, fixture.db.Model(&model.SupplierRequestAttempt{}).Count(&count).Error)
	assert.Zero(t, count)
}

func setupAutoCandidateCertificationFixture(t *testing.T, name string, baseURL *string) autoCandidateCertificationFixture {
	t.Helper()
	db := setupAutoChannelControllerDB(t, name)
	require.NoError(t, db.AutoMigrate(
		&model.Model{},
		&model.AutoCandidateCertification{},
		&model.AutoCandidateContextCapacity{},
		&model.SupplierRequestAttempt{},
	))
	ratio_setting.InitRatioSettings()
	require.NoError(t, db.Create(&model.Model{
		ModelName: "gpt-4o-mini",
		NameRule:  model.NameRuleExact,
		Capabilities: model.JSONValue(
			`{"context_window_tokens":100000,"max_output_tokens":10000,"protocols":["openai-chat"],"thinking_modes":["disabled"],"reasoning":true}`,
		),
		Status: 1,
	}).Error)
	physical := &model.Channel{
		Id: 10, Type: constant.ChannelTypeOpenAI, Key: "test-key", BaseURL: baseURL,
		Models: "gpt-4o-mini", Status: common.ChannelStatusEnabled,
	}
	require.NoError(t, db.Create(physical).Error)
	configured := dto.AutoChannelCandidate{
		ID: "candidate-a", ChannelID: physical.Id, Model: "gpt-4o-mini", TargetProtocol: dto.AutoTargetOpenAIChat,
	}
	autoChannel := &model.Channel{Id: 20, Type: constant.ChannelTypeAuto, Models: "coding-auto", Status: common.ChannelStatusEnabled}
	autoChannel.SetOtherSettings(dto.ChannelOtherSettings{Auto: &dto.AutoChannelConfig{
		DefaultCandidate: configured.ID,
		Contract: &dto.AutoVirtualModelContract{
			ContextWindowTokens: 100_000,
			MaxOutputTokens:     10_000,
			DefaultThinkingMode: dto.AutoThinkingModeDisabled,
		},
		Candidates: []dto.AutoChannelCandidate{configured},
	}})
	require.NoError(t, db.Create(autoChannel).Error)
	capabilities, err := model.ResolveModelCapabilities(configured.Model)
	require.NoError(t, err)
	require.NotNil(t, capabilities)
	return autoCandidateCertificationFixture{
		db: db, physical: physical, configured: configured, autoChannel: autoChannel, capabilities: capabilities,
		requirements: routeplan.Requirements{ThinkingMode: routeplan.ThinkingDisabled},
	}
}

func newAutoCandidateOpenAIProbeSpec(
	id string,
	path string,
	evidence autoCandidateProbeEvidence,
	sequenceID string,
	sequenceIndex int,
) autoCandidateProbeSpec {
	return autoCandidateProbeSpec{
		ID: id, Evidence: evidence, EndpointType: string(constant.EndpointTypeOpenAI), RequestPath: path,
		Request: &dto.GeneralOpenAIRequest{
			Model:     "gpt-4o-mini",
			Stream:    common.GetPointer(false),
			MaxTokens: common.GetPointer(uint(8)),
			Messages:  []dto.Message{{Role: "user", Content: "certification probe"}},
		},
		SequenceID: sequenceID, SequenceIndex: sequenceIndex,
	}
}
