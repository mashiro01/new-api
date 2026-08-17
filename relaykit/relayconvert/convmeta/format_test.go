package convmeta

import (
	"testing"

	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/stretchr/testify/require"
)

func TestGuessRelayFormatFromRequestTreatsCompactionAsResponses(t *testing.T) {
	for _, request := range []any{
		&dto.OpenAIResponsesCompactionRequest{Model: "gpt-test"},
		dto.OpenAIResponsesCompactionRequest{Model: "gpt-test"},
	} {
		format, ok := GuessRelayFormatFromRequest(request)
		require.True(t, ok)
		require.Equal(t, string(types.RelayFormatOpenAIResponses), string(format))
	}
}
