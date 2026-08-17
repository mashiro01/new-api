package channel

import (
	"net/http"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/stretchr/testify/assert"
)

func TestUpstreamRequestIDRecognizesProviderHeaders(t *testing.T) {
	tests := []struct {
		name   string
		header http.Header
		want   string
	}{
		{name: "gateway", header: http.Header{common.RequestIdKey: []string{"gateway-id"}}, want: "gateway-id"},
		{name: "anthropic", header: http.Header{"Request-Id": []string{"anthropic-id"}}, want: "anthropic-id"},
		{name: "openai", header: http.Header{"X-Request-Id": []string{"openai-id"}}, want: "openai-id"},
		{name: "missing", header: http.Header{}, want: ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.want, upstreamRequestID(tt.header))
		})
	}
}
