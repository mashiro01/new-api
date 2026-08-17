package service

import (
	"encoding/json"
	"testing"

	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/service/routeplan"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestEvaluateRouteCompatibilityUsesRegistryQualityAndLossyPolicy(t *testing.T) {
	t.Parallel()

	route := compatibilityTestRoute(
		routeplan.Candidate{
			ID:             "native-responses",
			TargetProtocol: routeplan.ProtocolOpenAIResponses,
		},
		routeplan.Candidate{
			ID:             "claude-strict",
			TargetProtocol: routeplan.ProtocolAnthropicMessages,
		},
		routeplan.Candidate{
			ID:             "claude-authorized",
			TargetProtocol: routeplan.ProtocolAnthropicMessages,
			AllowLossy:     true,
		},
	)

	evaluated, err := EvaluateRouteCompatibility(route, &dto.OpenAIResponsesRequest{Model: "coding-auto"})
	require.NoError(t, err)

	assert.Equal(t, routeplan.CompatibilityLossless, evaluated.Candidates[0].Compatibility)
	assert.Equal(t, routeplan.CompatibilityIncompatible, evaluated.Candidates[1].Compatibility)
	assert.Equal(t, routeplan.CompatibilityAuthorizedLossy, evaluated.Candidates[2].Compatibility)
}

func TestEvaluateRouteCompatibilityUsesFieldDispositionAndDialect(t *testing.T) {
	t.Parallel()

	route := compatibilityTestRoute(
		routeplan.Candidate{
			ID:             "chat-strict",
			TargetProtocol: routeplan.ProtocolOpenAIChat,
		},
		routeplan.Candidate{
			ID:             "chat-openrouter",
			TargetProtocol: routeplan.ProtocolOpenAIChat,
			TargetDialect:  routeDialectOpenRouter,
		},
	)
	request := &dto.OpenAIResponsesRequest{
		Model:              "coding-auto",
		PromptCacheOptions: json.RawMessage(`{"type":"ephemeral"}`),
	}

	evaluated, err := EvaluateRouteCompatibility(route, request)
	require.NoError(t, err)

	assert.Equal(t, routeplan.CompatibilityIncompatible, evaluated.Candidates[0].Compatibility)
	assert.Equal(t, routeplan.CompatibilityLossless, evaluated.Candidates[1].Compatibility)
}

func TestEvaluateRouteCompatibilityRejectsUnknownTargetProtocol(t *testing.T) {
	t.Parallel()

	route := compatibilityTestRoute(routeplan.Candidate{
		ID:             "unknown",
		TargetProtocol: "unknown-protocol",
	})

	_, err := EvaluateRouteCompatibility(route, &dto.OpenAIResponsesRequest{Model: "coding-auto"})
	assert.ErrorContains(t, err, "unsupported target protocol")
}

func compatibilityTestRoute(candidates ...routeplan.Candidate) routeplan.Route {
	return routeplan.Route{
		Model:            "coding-auto",
		DefaultCandidate: "balanced",
		Candidates:       candidates,
	}
}
