package dto

import (
	"fmt"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestAutoChannelConfigValidate(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name    string
		mutate  func(*AutoChannelConfig)
		wantErr string
	}{
		{name: "valid"},
		{name: "single candidate without router", mutate: func(config *AutoChannelConfig) {
			config.Router = nil
		}},
		{name: "multiple candidates without router", mutate: func(config *AutoChannelConfig) {
			config.Router = nil
			second := config.Candidates[0]
			second.ID = "second"
			second.ChannelID = 11
			config.Candidates = append(config.Candidates, second)
		}, wantErr: "router is required"},
		{name: "managed session", mutate: func(config *AutoChannelConfig) {
			config.PrivacyMode = AutoPrivacyManagedSession
			config.Candidates[0].ZeroDataRetention = false
			config.Candidates[0].ManagedSession = true
		}},
		{name: "invalid route privacy", mutate: func(config *AutoChannelConfig) { config.PrivacyMode = "private-ish" }, wantErr: "privacy_mode"},
		{name: "missing virtual model contract", mutate: func(config *AutoChannelConfig) { config.Contract = nil }, wantErr: "auto.contract is required"},
		{name: "required tool choice without tools", mutate: func(config *AutoChannelConfig) {
			config.Contract.SupportsRequiredToolChoice = true
		}, wantErr: "required tool choice without tools"},
		{name: "missing default", mutate: func(config *AutoChannelConfig) { config.DefaultCandidate = "missing" }, wantErr: "is not configured"},
		{name: "duplicate candidate", mutate: func(config *AutoChannelConfig) { config.Candidates = append(config.Candidates, config.Candidates[0]) }, wantErr: "duplicates id"},
		{name: "invalid candidate id", mutate: func(config *AutoChannelConfig) { config.Candidates[0].ID = "model,spoofed" }, wantErr: "invalid id"},
		{name: "duplicate rollout group", mutate: func(config *AutoChannelConfig) {
			config.Rollout = &AutoRouteRollout{Groups: []string{"canary", " canary "}}
		}, wantErr: "duplicates"},
		{name: "invalid rollout token", mutate: func(config *AutoChannelConfig) {
			config.Rollout = &AutoRouteRollout{TokenIDs: []int{0}}
		}, wantErr: "must be positive"},
		{name: "invalid candidate concurrency", mutate: func(config *AutoChannelConfig) {
			config.Candidates[0].MaxConcurrency = MaxAutoCandidateConcurrency + 1
		}, wantErr: "max_concurrency"},
		{name: "conflicting physical target concurrency", mutate: func(config *AutoChannelConfig) {
			duplicate := config.Candidates[0]
			duplicate.ID = "same-target"
			duplicate.MaxConcurrency = 2
			config.Candidates[0].MaxConcurrency = 1
			config.Candidates = append(config.Candidates, duplicate)
		}, wantErr: "conflicts"},
		{name: "valid virtual model contract", mutate: func(config *AutoChannelConfig) {
			config.Contract = &AutoVirtualModelContract{
				IngressProtocols: []string{AutoTargetResponses, AutoTargetClaude}, ContextWindowTokens: 128_000,
				MaxOutputTokens: 16_000, ThinkingModes: []string{AutoThinkingModeDisabled, AutoThinkingModeEnabled},
				EffortLevels: []string{"low", "high"}, DefaultThinkingMode: AutoThinkingModeEnabled,
				DefaultEffort: "high", MinimumReadyCandidates: 1,
			}
		}},
		{name: "contract defaults to one ready candidate", mutate: func(config *AutoChannelConfig) {
			config.Contract = &AutoVirtualModelContract{ContextWindowTokens: 128_000, MaxOutputTokens: 16_000}
		}},
		{name: "contract minimum readiness exceeds pool", mutate: func(config *AutoChannelConfig) {
			config.Contract = &AutoVirtualModelContract{ContextWindowTokens: 128_000, MaxOutputTokens: 16_000, MinimumReadyCandidates: 2}
		}, wantErr: "cannot exceed candidate count"},
		{name: "normalizes semantic categories", mutate: func(config *AutoChannelConfig) {
			config.Candidates[0].SemanticCategories = []string{" Coding-Complex "}
		}},
		{name: "rejects duplicate semantic categories", mutate: func(config *AutoChannelConfig) {
			config.Candidates[0].SemanticCategories = []string{"coding", " CODING "}
		}, wantErr: "duplicates"},
		{name: "no privacy mode", mutate: func(config *AutoChannelConfig) { config.Candidates[0].ZeroDataRetention = false }, wantErr: "privacy mode"},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			config := validAutoChannelConfig()
			if test.mutate != nil {
				test.mutate(config)
			}
			err := config.Validate()
			if test.wantErr == "" {
				require.NoError(t, err)
				if test.name == "valid" {
					assert.Equal(t, AutoPrivacyZeroDataRetention, config.PrivacyMode)
				}
				if test.name == "contract defaults to one ready candidate" {
					assert.Equal(t, 1, config.Contract.MinimumReadyCandidates)
				}
				if test.name == "normalizes semantic categories" {
					assert.Equal(t, []string{"coding-complex"}, config.Candidates[0].SemanticCategories)
				}
				return
			}
			assert.ErrorContains(t, err, test.wantErr)
		})
	}
}

func TestAutoChannelConfigSupportsReplaceableCandidatePools(t *testing.T) {
	t.Parallel()

	for _, poolSize := range []int{1, 4, 6, 12} {
		poolSize := poolSize
		t.Run(fmt.Sprintf("%d candidates", poolSize), func(t *testing.T) {
			t.Parallel()
			config := validAutoChannelConfig()
			config.Contract = &AutoVirtualModelContract{
				ContextWindowTokens: 128_000,
				MaxOutputTokens:     16_000,
				SupportsStreaming:   true,
			}
			config.Candidates = make([]AutoChannelCandidate, 0, poolSize)
			for index := 0; index < poolSize; index++ {
				config.Candidates = append(config.Candidates, AutoChannelCandidate{
					ID:                fmt.Sprintf("candidate-%d", index),
					ChannelID:         index + 1,
					Model:             fmt.Sprintf("replaceable-model-%d", index),
					TargetProtocol:    AutoTargetResponses,
					ZeroDataRetention: true,
				})
			}
			config.DefaultCandidate = config.Candidates[poolSize-1].ID

			require.NoError(t, config.Validate())
			assert.Len(t, config.Candidates, poolSize)
		})
	}
}

func TestAutoRouteRolloutAllowsOnlyConfiguredCohort(t *testing.T) {
	rollout := &AutoRouteRollout{Groups: []string{"canary"}, TokenIDs: []int{7, 8}}
	assert.True(t, rollout.Allows("canary", 7))
	assert.False(t, rollout.Allows("general", 7))
	assert.False(t, rollout.Allows("canary", 9))
	var unrestricted *AutoRouteRollout
	assert.True(t, unrestricted.Allows("general", 99))
}

func validAutoChannelConfig() *AutoChannelConfig {
	return &AutoChannelConfig{
		DefaultCandidate: "primary",
		Contract: &AutoVirtualModelContract{
			ContextWindowTokens: 128_000,
			MaxOutputTokens:     16_000,
		},
		Router: &AutoRouterTarget{
			ChannelID: 10, Model: "auto", TargetProtocol: AutoTargetOpenAIChat,
		},
		Candidates: []AutoChannelCandidate{{
			ID:                "primary",
			ChannelID:         10,
			Model:             "upstream-model",
			TargetProtocol:    AutoTargetResponses,
			ZeroDataRetention: true,
		}},
	}
}
