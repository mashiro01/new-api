package controller

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"regexp"
	"sync/atomic"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/service/routeplan"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestAutoCandidateCertificationPhaseNoEnabledAutoChannels(t *testing.T) {
	setupAutoCandidateCertificationPhaseDB(t, "auto_candidate_phase_empty", nil)
	progress := make([][2]int, 0, 1)

	summary, err := runAutoCandidateCertificationPhase(t.Context(), 1, func(processed, total int) {
		progress = append(progress, [2]int{processed, total})
	})

	require.NoError(t, err)
	assert.Equal(t, autoCandidateCertificationSummary{}, summary)
	assert.Equal(t, [][2]int{{0, 0}}, progress)
}

func TestAutoCandidateCertificationPhaseExpandsThinkingProfiles(t *testing.T) {
	capabilities := model.JSONValue(`{"context_window_tokens":100000,"max_output_tokens":10000,"protocols":["openai-chat"],"thinking_modes":["enabled","disabled"],"effort_levels":["low","high"],"reasoning":true}`)
	setupAutoCandidateCertificationPhaseDB(t, "auto_candidate_phase_profiles", &capabilities)
	createAutoCandidateCertificationPair(t, 10, 100, "reasoning-model", "candidate-a", nil)

	work, err := enumerateAutoCandidateCertificationWork(t.Context())

	require.NoError(t, err)
	require.Len(t, work, 3)
	assert.Equal(t, routeplan.ThinkingDisabled, work[0].requirements.ThinkingMode)
	assert.Equal(t, routeplan.ThinkingEnabled, work[1].requirements.ThinkingMode)
	assert.Equal(t, "high", work[1].requirements.ResolvedEffort)
	assert.Equal(t, routeplan.ThinkingEnabled, work[2].requirements.ThinkingMode)
	assert.Equal(t, "low", work[2].requirements.ResolvedEffort)
}

func TestAutoCandidateCertificationTargetsCompletePhysicalClaim(t *testing.T) {
	capabilities := model.JSONValue(`{"context_window_tokens":200000,"max_output_tokens":10000,"protocols":["openai-chat"]}`)
	setupAutoCandidateCertificationPhaseDB(t, "auto_candidate_phase_complete_claim", &capabilities)
	createAutoCandidateCertificationPair(t, 10, 100, "reasoning-model", "candidate-a", nil)

	work, err := enumerateAutoCandidateCertificationWork(t.Context())

	require.NoError(t, err)
	require.Len(t, work, 1)
	assert.Equal(t, int64(200_000), work[0].certificationContextTokens)
}

func TestAutoCandidateCertificationPhaseSharesContextLadderAcrossEffortProfiles(t *testing.T) {
	capabilities := model.JSONValue(`{"context_window_tokens":100000,"max_output_tokens":10000,"protocols":["openai-chat"],"thinking_modes":["enabled","disabled"],"effort_levels":["low","high"],"reasoning":true}`)
	db := setupAutoCandidateCertificationPhaseDB(t, "auto_candidate_phase_shared_context", nil)
	require.NoError(t, db.Model(&model.Model{}).Where("model_name = ?", "gpt-4o-mini").Update("capabilities", capabilities).Error)
	var contextRequests atomic.Int32
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, request *http.Request) {
		var payload struct {
			Messages []struct {
				Content string `json:"content"`
			} `json:"messages"`
		}
		if common.DecodeJson(request.Body, &payload) == nil && len(payload.Messages) == 1 && len(payload.Messages[0].Content) > 1_000 {
			contextRequests.Add(1)
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(successfulContractCapacityProbeResponse))
	}))
	t.Cleanup(upstream.Close)
	physical := &model.Channel{
		Id: 10, Type: constant.ChannelTypeOpenAI, Key: "test-key",
		BaseURL: &upstream.URL, Models: "gpt-4o-mini", Status: common.ChannelStatusEnabled,
	}
	require.NoError(t, db.Create(physical).Error)
	candidate := dto.AutoChannelCandidate{
		ID: "candidate-a", ChannelID: physical.Id, Model: "gpt-4o-mini",
		TargetProtocol: dto.AutoTargetOpenAIChat, ZeroDataRetention: true,
	}
	autoChannel := &model.Channel{
		Id: 100, Type: constant.ChannelTypeAuto, Models: "auto-candidate-a", Status: common.ChannelStatusEnabled,
	}
	autoChannel.SetOtherSettings(dto.ChannelOtherSettings{Auto: &dto.AutoChannelConfig{
		DefaultCandidate: candidate.ID, Candidates: []dto.AutoChannelCandidate{candidate},
		Contract: &dto.AutoVirtualModelContract{
			ContextWindowTokens: 100_000,
			MaxOutputTokens:     10_000,
			DefaultThinkingMode: dto.AutoThinkingModeDisabled,
		},
	}})
	require.NoError(t, db.Create(autoChannel).Error)

	summary, err := runAutoCandidateCertificationPhase(t.Context(), 1, nil)

	require.NoError(t, err)
	assert.Equal(t, 3, summary.Attempted)
	assert.Equal(t, 1, summary.Eligible)
	assert.Equal(t, 2, summary.Ineligible)
	assert.EqualValues(t, 6, contextRequests.Load())
	var capacityRows int64
	require.NoError(t, db.Model(&model.AutoCandidateContextCapacity{}).Count(&capacityRows).Error)
	assert.Equal(t, int64(1), capacityRows)
}

func TestAutoCandidateCertificationPhaseSkipsFreshAndExecutesStale(t *testing.T) {
	db := setupAutoCandidateCertificationPhaseDB(t, "auto_candidate_phase_fresh_stale", nil)
	createAutoCandidateCertificationPair(t, 10, 100, "gpt-4o-mini", "candidate-a", nil)
	progress := make([][2]int, 0, 2)

	first, err := runAutoCandidateCertificationPhase(t.Context(), 1, func(processed, total int) {
		progress = append(progress, [2]int{processed, total})
	})

	require.NoError(t, err)
	assert.Equal(t, 1, first.Total)
	assert.Equal(t, 1, first.Attempted)
	assert.Equal(t, 1, first.Eligible)
	assert.Equal(t, [][2]int{{0, 1}, {1, 1}}, progress)
	var firstEvidence model.AutoCandidateCertification
	require.NoError(t, db.First(&firstEvidence).Error)
	assert.Regexp(t, regexp.MustCompile(`^auto-cert-[0-9a-f]{32}$`), firstEvidence.ProbeId)
	assert.LessOrEqual(t, len(firstEvidence.ProbeId), 64)
	assert.Equal(t, int64((24*time.Hour)/time.Second), firstEvidence.ExpiresAt-firstEvidence.CheckedAt)

	freshIneligible, err := runAutoCandidateCertificationPhase(t.Context(), 1, nil)
	require.NoError(t, err)
	assert.Equal(t, 1, freshIneligible.Fresh)
	assert.Zero(t, freshIneligible.Attempted)

	require.NoError(t, db.Model(&model.AutoCandidateCertification{}).
		Where("id = ?", firstEvidence.Id).
		Updates(map[string]any{"checked_at": time.Now().Unix() - 100, "expires_at": time.Now().Unix() - 1}).Error)
	stale, err := runAutoCandidateCertificationPhase(t.Context(), 1, nil)
	require.NoError(t, err)
	assert.Equal(t, 1, stale.Attempted)
	assert.Equal(t, 1, stale.Eligible)

	var rows []model.AutoCandidateCertification
	require.NoError(t, db.Order("id ASC").Find(&rows).Error)
	require.Len(t, rows, 2)
	assert.NotEqual(t, rows[0].ProbeId, rows[1].ProbeId)
	require.NoError(t, db.Model(&model.AutoCandidateCertification{}).
		Where("id = ?", rows[1].Id).
		Updates(map[string]any{
			"status": model.AutoCandidateCertificationEligible, "error_code": "",
			"expires_at": time.Now().Unix() + 3600,
		}).Error)

	freshEligible, err := runAutoCandidateCertificationPhase(t.Context(), 1, nil)
	require.NoError(t, err)
	assert.Equal(t, 1, freshEligible.Fresh)
	assert.Zero(t, freshEligible.Attempted)
	require.NoError(t, db.Model(&model.AutoCandidateCertification{}).
		Where("id = ?", rows[1].Id).
		Update("status", "corrupt").Error)
	corruptStatus, err := runAutoCandidateCertificationPhase(t.Context(), 1, nil)
	require.NoError(t, err)
	assert.Equal(t, 1, corruptStatus.Attempted)
	assert.Equal(t, 1, corruptStatus.Eligible)

	require.NoError(t, db.Model(&model.Channel{}).Where("id = ?", 10).
		Update("param_override", `{"temperature":0}`).Error)
	revisionMismatch, err := runAutoCandidateCertificationPhase(t.Context(), 1, nil)
	require.NoError(t, err)
	assert.Equal(t, 1, revisionMismatch.Attempted)
	assert.Equal(t, 1, revisionMismatch.Eligible)
	var totalRows int64
	require.NoError(t, db.Model(&model.AutoCandidateCertification{}).Count(&totalRows).Error)
	assert.Equal(t, int64(4), totalRows)
}

func TestAutoCandidateCertificationPhaseAdvancesIncompleteCapacityDespiteFreshProfile(t *testing.T) {
	db := setupAutoCandidateCertificationPhaseDB(t, "auto_candidate_phase_incomplete_capacity", nil)
	createAutoCandidateCertificationPair(t, 10, 100, "gpt-4o-mini", "candidate-a", nil)

	first, err := runAutoCandidateCertificationPhase(t.Context(), 1, nil)
	require.NoError(t, err)
	assert.Equal(t, 1, first.Eligible)
	var initial model.AutoCandidateContextCapacity
	require.NoError(t, db.First(&initial).Error)
	require.NoError(t, db.Model(&model.AutoCandidateContextCapacity{}).Where("id = ?", initial.Id).Updates(map[string]any{
		"probe_target_tokens":     32_768,
		"verified_context_tokens": 32_768,
		"verification_level":      model.AutoCandidateContextVerificationLowerBound,
	}).Error)

	advanced, err := runAutoCandidateCertificationPhase(t.Context(), 1, nil)

	require.NoError(t, err)
	assert.Equal(t, 1, advanced.Attempted)
	assert.Equal(t, 1, advanced.Eligible)
	var latest model.AutoCandidateContextCapacity
	require.NoError(t, db.Order("id DESC").First(&latest).Error)
	assert.Equal(t, model.AutoCandidateContextVerificationClaimedWindow, latest.VerificationLevel)
	assert.GreaterOrEqual(t, latest.VerifiedContextTokens, latest.ClaimedContextTokens)
}

func TestAutoCandidateCertificationPhaseSkipsUnavailablePhysicalChannel(t *testing.T) {
	setupAutoCandidateCertificationPhaseDB(t, "auto_candidate_phase_unavailable", nil)
	createAutoCandidateCertificationPair(t, 10, 100, "gpt-4o-mini", "candidate-a", nil)
	require.NoError(t, model.DB.Model(&model.Channel{}).Where("id = ?", 10).
		Update("status", common.ChannelStatusAutoDisabled).Error)

	work, err := enumerateAutoCandidateCertificationWork(t.Context())

	require.NoError(t, err)
	assert.Empty(t, work)
}

func TestAutoCandidateCertificationPhaseCapsAndAdvancesDeferredProfiles(t *testing.T) {
	db := setupAutoCandidateCertificationPhaseDB(t, "auto_candidate_phase_cap", nil)
	for index := 0; index < 17; index++ {
		createAutoCandidateCertificationPair(
			t, 10+index, 100+index, "gpt-4o-mini", fmt.Sprintf("candidate-%02d", index), nil,
		)
	}

	first, err := runAutoCandidateCertificationPhase(t.Context(), 1, nil)

	require.NoError(t, err)
	assert.Equal(t, 17, first.Total)
	assert.Equal(t, 16, first.Attempted)
	assert.Equal(t, 16, first.Eligible)
	assert.Equal(t, 1, first.Deferred)
	var firstRows []model.AutoCandidateCertification
	require.NoError(t, db.Order("id ASC").Find(&firstRows).Error)
	require.Len(t, firstRows, 16)
	probeIDs := make(map[string]struct{}, len(firstRows))
	for _, row := range firstRows {
		assert.Regexp(t, regexp.MustCompile(`^auto-cert-[0-9a-f]{32}$`), row.ProbeId)
		probeIDs[row.ProbeId] = struct{}{}
	}
	assert.Len(t, probeIDs, 16)

	second, err := runAutoCandidateCertificationPhase(t.Context(), 1, nil)

	require.NoError(t, err)
	assert.Equal(t, 17, second.Total)
	assert.Equal(t, 16, second.Fresh)
	assert.Equal(t, 1, second.Attempted)
	assert.Equal(t, 1, second.Eligible)
	assert.Zero(t, second.Deferred)
	var totalRows int64
	require.NoError(t, db.Model(&model.AutoCandidateCertification{}).Count(&totalRows).Error)
	assert.Equal(t, int64(17), totalRows)
}

func TestAutoCandidateCertificationPhasePreCancelledPublishesNothing(t *testing.T) {
	db := setupAutoCandidateCertificationPhaseDB(t, "auto_candidate_phase_cancelled", nil)
	createAutoCandidateCertificationPair(t, 10, 100, "gpt-4o-mini", "candidate-a", nil)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()

	summary, err := runAutoCandidateCertificationPhase(ctx, 1, nil)

	assert.ErrorIs(t, err, context.Canceled)
	assert.Equal(t, autoCandidateCertificationSummary{}, summary)
	var count int64
	require.NoError(t, db.Model(&model.AutoCandidateCertification{}).Count(&count).Error)
	assert.Zero(t, count)
}

func setupAutoCandidateCertificationPhaseDB(t *testing.T, name string, capabilities *model.JSONValue) *gorm.DB {
	t.Helper()
	db := setupAutoChannelControllerDB(t, name)
	require.NoError(t, db.AutoMigrate(
		&model.Model{}, &model.AutoCandidateCertification{}, &model.AutoCandidateContextCapacity{},
	))
	ratio_setting.InitRatioSettings()
	value := model.JSONValue(`{"context_window_tokens":100000,"max_output_tokens":10000,"protocols":["openai-chat"]}`)
	modelName := "gpt-4o-mini"
	if capabilities != nil {
		value = *capabilities
		modelName = "reasoning-model"
	}
	require.NoError(t, db.Create(&model.Model{
		ModelName: modelName, NameRule: model.NameRuleExact, Capabilities: value, Status: 1,
	}).Error)
	return db
}

func createAutoCandidateCertificationPair(
	t *testing.T,
	physicalID int,
	autoChannelID int,
	modelName string,
	candidateID string,
	mutate func(*dto.AutoChannelCandidate),
) {
	t.Helper()
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(successfulContractCapacityProbeResponse))
	}))
	t.Cleanup(upstream.Close)
	physical := &model.Channel{
		Id: physicalID, Type: constant.ChannelTypeOpenAI, Key: "test-key",
		BaseURL: &upstream.URL, Models: modelName, Status: common.ChannelStatusEnabled,
	}
	require.NoError(t, model.DB.Create(physical).Error)
	candidate := dto.AutoChannelCandidate{
		ID: candidateID, ChannelID: physicalID, Model: modelName,
		TargetProtocol:    dto.AutoTargetOpenAIChat,
		ZeroDataRetention: true,
	}
	if mutate != nil {
		mutate(&candidate)
	}
	autoChannel := &model.Channel{
		Id: autoChannelID, Type: constant.ChannelTypeAuto,
		Models: "auto-" + candidateID, Status: common.ChannelStatusEnabled,
	}
	autoChannel.SetOtherSettings(dto.ChannelOtherSettings{Auto: &dto.AutoChannelConfig{
		DefaultCandidate: candidate.ID,
		Contract: &dto.AutoVirtualModelContract{
			ContextWindowTokens: 100_000,
			MaxOutputTokens:     10_000,
			DefaultThinkingMode: dto.AutoThinkingModeDisabled,
		},
		Candidates: []dto.AutoChannelCandidate{candidate},
	}})
	require.NoError(t, model.DB.Create(autoChannel).Error)
}
