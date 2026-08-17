package relayconvert

import (
	"context"
	"errors"
	"testing"

	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/relayconvert/convmeta"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestConvertRequestClassifiesUnrepresentableFeatureAsRouteFailure(t *testing.T) {
	request := &dto.OpenAIResponsesRequest{
		Model:        "responses-test",
		Input:        rawJSON(`"question"`),
		Conversation: rawJSON(`"conversation-1"`),
	}

	result, err := ConvertRequest(context.Background(), &convmeta.Values{}, types.RelayFormatOpenAI, request)
	require.Error(t, err)
	assert.Nil(t, result)

	var failure *ConversionFailure
	require.True(t, errors.As(err, &failure))
	assert.Equal(t, ConversionFailureScopeRoute, failure.Scope)
	assert.Equal(t, types.RelayFormat(types.RelayFormatOpenAIResponses), failure.From)
	assert.Equal(t, types.RelayFormat(types.RelayFormatOpenAI), failure.To)
	assert.Equal(t, ConverterOpenAIResponsesToOpenAIChat, failure.ConverterID)
	assert.Zero(t, failure.StepIndex)
	assert.Empty(t, failure.Completed)
}

func TestConvertRequestClassifiesUnsupportedCandidateFeatureAsRouteFailure(t *testing.T) {
	n := 2
	request := &dto.GeneralOpenAIRequest{
		Model: "chat-test",
		N:     &n,
		Messages: []dto.Message{
			{Role: "user", Content: "question"},
		},
	}

	result, err := ConvertRequest(context.Background(), &convmeta.Values{}, types.RelayFormatOpenAIResponses, request)
	require.Error(t, err)
	assert.Nil(t, result)

	var failure *ConversionFailure
	require.True(t, errors.As(err, &failure))
	assert.Equal(t, ConversionFailureScopeRoute, failure.Scope)
	assert.Equal(t, ConverterOpenAIChatToOpenAIResponses, failure.ConverterID)
}

func TestConvertRequestClassifiesInvalidSourceAsRequestFailure(t *testing.T) {
	request := &dto.OpenAIResponsesRequest{
		Model: "responses-test",
		Input: rawJSON(`123`),
	}

	result, err := ConvertRequest(context.Background(), &convmeta.Values{}, types.RelayFormatOpenAI, request)
	require.Error(t, err)
	assert.Nil(t, result)

	var failure *ConversionFailure
	require.True(t, errors.As(err, &failure))
	assert.Equal(t, ConversionFailureScopeRequest, failure.Scope)
	assert.Equal(t, ConverterOpenAIResponsesToOpenAIChat, failure.ConverterID)
}

func TestConvertRequestClassifiesMissingRouteAsRouteFailure(t *testing.T) {
	request := &dto.GeneralOpenAIRequest{Model: "chat-test"}
	result, err := ConvertRequest(context.Background(), &convmeta.Values{}, types.RelayFormat("unsupported"), request)
	require.Error(t, err)
	assert.Nil(t, result)

	var failure *ConversionFailure
	require.True(t, errors.As(err, &failure))
	assert.Equal(t, ConversionFailureScopeRoute, failure.Scope)
}
