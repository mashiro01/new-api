package service

import (
	"encoding/json"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestGenerateTextOtherInfoUsesSuccessfulAttemptForCompatibilityProjection(t *testing.T) {
	gin.SetMode(gin.TestMode)
	ctx, _ := gin.CreateTestContext(httptest.NewRecorder())
	now := time.Unix(1_700_000_000, 0)
	info := &common.RelayInfo{
		RelayFormat:       types.RelayFormatClaude,
		ChannelMeta:       &common.ChannelMeta{},
		StartTime:         now,
		FirstResponseTime: now,
		RequestAttempts: []common.RequestAttempt{
			{
				AttemptID:         "attempt-0",
				AttemptIndex:      0,
				SourceFormat:      types.RelayFormatClaude,
				TargetFormat:      types.RelayFormatOpenAI,
				RequestConversion: []types.RelayFormat{types.RelayFormatClaude, types.RelayFormatOpenAI},
				TransportCalls:    1,
				OutputStarted:     true,
				Outcome:           common.RequestAttemptOutcomeTransportFailure,
			},
			{
				AttemptID:         "attempt-1",
				AttemptIndex:      1,
				SourceFormat:      types.RelayFormatClaude,
				TargetFormat:      types.RelayFormatClaude,
				RequestConversion: []types.RelayFormat{types.RelayFormatClaude},
				TransportCalls:    1,
				Outcome:           common.RequestAttemptOutcomeSuccess,
			},
		},
	}

	other := GenerateTextOtherInfo(ctx, info, 1, 1, 1, 0, 0, 0, 1)

	attempts, ok := other["request_attempts"].([]common.RequestAttempt)
	require.True(t, ok)
	require.Len(t, attempts, 2)
	assert.Equal(t, "attempt-0", attempts[0].AttemptID)
	assert.True(t, attempts[0].OutputStarted)
	assert.Equal(t, []string{"Claude Messages"}, other["request_conversion"])
}

func TestGenerateTextOtherInfoOmitsCompatibilityProjectionWithoutSuccess(t *testing.T) {
	gin.SetMode(gin.TestMode)
	ctx, _ := gin.CreateTestContext(httptest.NewRecorder())
	info := &common.RelayInfo{
		RelayFormat: types.RelayFormatOpenAIResponses,
		ChannelMeta: &common.ChannelMeta{},
		RequestAttempts: []common.RequestAttempt{
			{
				AttemptID:         "attempt-0",
				AttemptIndex:      0,
				SourceFormat:      types.RelayFormatOpenAIResponses,
				TargetFormat:      types.RelayFormatOpenAI,
				RequestConversion: []types.RelayFormat{types.RelayFormatOpenAIResponses, types.RelayFormatOpenAI},
				Outcome:           common.RequestAttemptOutcomeRouteIneligible,
				FailureScope:      common.RequestFailureScopeRoute,
			},
		},
	}

	other := GenerateTextOtherInfo(ctx, info, 1, 1, 1, 0, 0, 0, 1)
	assert.NotContains(t, other, "request_conversion")
	assert.Contains(t, other, "request_attempts")
}

func TestRequestAttemptJSONContainsNoSensitiveTransportData(t *testing.T) {
	attempt := common.RequestAttempt{
		AttemptID:      "attempt-0",
		AttemptIndex:   0,
		ProviderFamily: "openrouter",
		Dialect:        "openrouter_chat",
		SourceFormat:   types.RelayFormatClaude,
		TargetFormat:   types.RelayFormatOpenAI,
		Outcome:        common.RequestAttemptOutcomeSuccess,
	}

	encoded, err := json.Marshal(attempt)
	require.NoError(t, err)
	body := string(encoded)
	for _, forbidden := range []string{
		"channel_id",
		"channel_instance",
		"upstream_url",
		"request_body",
		"body_sha256",
		"cache_value",
		"credential",
		"authorization",
	} {
		assert.NotContains(t, body, forbidden)
	}
}

func TestGenerateTextOtherInfoIncludesStreamTerminalMetadata(t *testing.T) {
	gin.SetMode(gin.TestMode)
	ctx, _ := gin.CreateTestContext(httptest.NewRecorder())
	now := time.Unix(1_700_000_000, 0)
	status := common.NewStreamStatus()
	status.SetEndReason(common.StreamEndReasonEOF, nil)
	status.RecordTerminalEvent("message_stop", nil)
	status.RecordHandlerReturn()
	info := &common.RelayInfo{
		IsStream:          true,
		StreamStatus:      status,
		ChannelMeta:       &common.ChannelMeta{},
		StartTime:         now,
		FirstResponseTime: now,
	}

	other := GenerateTextOtherInfo(ctx, info, 1, 1, 1, 0, 0, 0, 1)
	stream, ok := other["stream_status"].(map[string]interface{})
	require.True(t, ok)
	assert.Equal(t, "message_stop", stream["terminal_event"])
	assert.Equal(t, true, stream["terminal_flush_attempted"])
	assert.Equal(t, true, stream["terminal_flush_succeeded"])
	assert.Equal(t, true, stream["handler_returned"])
	assert.NotContains(t, stream, "response_body")
}
