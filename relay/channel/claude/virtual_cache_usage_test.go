package claude

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/relayconvert/canonical"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

func TestPatchClaudeMessageDeltaPublicUsageDataOverridesProviderCacheFields(t *testing.T) {
	data := `{"type":"message_delta","usage":{"input_tokens":9,"cache_read_input_tokens":8,"cache_creation_input_tokens":7,"cache_creation":{"ephemeral_1h_input_tokens":7},"output_tokens":5,"billing_usage":{"source":"provider"}},"vendor_meta":{"trace_id":"trace_001"}}`
	usage := &dto.ClaudeUsage{
		InputTokens:                 200,
		CacheReadInputTokens:        1200,
		CacheCreationInputTokens:    300,
		OutputTokens:                5,
		ClaudeCacheCreation5mTokens: 300,
		CacheCreation: &dto.ClaudeCacheCreationUsage{
			Ephemeral5mInputTokens: 300,
		},
	}

	patched := patchClaudeMessageDeltaPublicUsageData(data, usage)

	assert.Equal(t, "trace_001", gjson.Get(patched, "vendor_meta.trace_id").String())
	assert.EqualValues(t, 200, gjson.Get(patched, "usage.input_tokens").Int())
	assert.EqualValues(t, 1200, gjson.Get(patched, "usage.cache_read_input_tokens").Int())
	assert.EqualValues(t, 300, gjson.Get(patched, "usage.cache_creation_input_tokens").Int())
	assert.EqualValues(t, 5, gjson.Get(patched, "usage.output_tokens").Int())
	assert.EqualValues(t, 300, gjson.Get(patched, "usage.cache_creation.ephemeral_5m_input_tokens").Int())
	assert.False(t, gjson.Get(patched, "usage.cache_creation.ephemeral_1h_input_tokens").Exists())
	assert.False(t, gjson.Get(patched, "usage.billing_usage").Exists())
}

func TestClaudeHandlerVirtualCacheUsageIsPublicButProviderUsageStaysInternal(t *testing.T) {
	gin.SetMode(gin.TestMode)
	recorder := httptest.NewRecorder()
	ctx, _ := gin.CreateTestContext(recorder)
	ctx.Request = httptest.NewRequest(http.MethodPost, "/v1/messages", nil)
	info := virtualCacheClaudeRelayInfo()
	responseBody := `{"id":"msg_1","type":"message","role":"assistant","model":"claude-test","content":[{"type":"text","text":"ok"}],"stop_reason":"end_turn","usage":{"input_tokens":100,"cache_read_input_tokens":20,"cache_creation_input_tokens":30,"cache_creation":{"ephemeral_1h_input_tokens":30},"output_tokens":5,"billing_usage":{"source":"provider"}}}`

	providerUsage, apiErr := ClaudeHandler(ctx, &http.Response{Body: io.NopCloser(strings.NewReader(responseBody))}, info)

	require.Nil(t, apiErr)
	require.NotNil(t, providerUsage)
	assert.Equal(t, 100, providerUsage.PromptTokens)
	assert.Equal(t, 20, providerUsage.PromptTokensDetails.CachedTokens)
	assert.Equal(t, 30, providerUsage.PromptTokensDetails.CachedCreationTokens)
	require.NotNil(t, providerUsage.BillingUsage)
	assert.Equal(t, dto.BillingUsageSourceClaudeMessages, providerUsage.BillingUsage.Source)

	var publicResponse dto.ClaudeResponse
	require.NoError(t, common.Unmarshal(recorder.Body.Bytes(), &publicResponse))
	require.NotNil(t, publicResponse.Usage)
	assert.Equal(t, 200, publicResponse.Usage.InputTokens)
	assert.Equal(t, 1200, publicResponse.Usage.CacheReadInputTokens)
	assert.Equal(t, 300, publicResponse.Usage.CacheCreationInputTokens)
	assert.Equal(t, 5, publicResponse.Usage.OutputTokens)
	assert.Equal(t, 300, publicResponse.Usage.GetCacheCreation5mTokens())
	assert.Zero(t, publicResponse.Usage.GetCacheCreation1hTokens())
	assert.Nil(t, publicResponse.Usage.BillingUsage)
	assert.Equal(t, 1700, publicResponse.Usage.InputTokens+publicResponse.Usage.CacheReadInputTokens+publicResponse.Usage.CacheCreationInputTokens)
}

func TestClaudeStreamHandlerVirtualCacheUsageProjectsMessageStartAndDelta(t *testing.T) {
	gin.SetMode(gin.TestMode)
	previousTimeout := constant.StreamingTimeout
	constant.StreamingTimeout = 30
	t.Cleanup(func() { constant.StreamingTimeout = previousTimeout })
	recorder := httptest.NewRecorder()
	ctx, _ := gin.CreateTestContext(recorder)
	ctx.Request = httptest.NewRequest(http.MethodPost, "/v1/messages", nil)
	stream := strings.Join([]string{
		`data: {"type":"message_start","message":{"id":"msg_1","model":"claude-test","usage":{"input_tokens":100,"cache_read_input_tokens":20,"cache_creation_input_tokens":30,"output_tokens":1}}}`,
		"",
		`data: {"type":"content_block_start","index":0,"content_block":{"type":"text","text":""}}`,
		"",
		`data: {"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"OK"}}`,
		"",
		`data: {"type":"message_delta","delta":{"stop_reason":"end_turn"},"usage":{"output_tokens":5,"input_tokens":100,"cache_read_input_tokens":20,"cache_creation_input_tokens":30,"cache_creation":{"ephemeral_1h_input_tokens":30}}}`,
		"",
		`data: {"type":"message_stop"}`,
		"",
	}, "\n")
	info := virtualCacheClaudeRelayInfo()
	info.IsStream = true

	providerUsage, apiErr := ClaudeStreamHandler(ctx, &http.Response{Body: io.NopCloser(strings.NewReader(stream))}, info)

	require.Nil(t, apiErr)
	require.NotNil(t, providerUsage)
	assert.Equal(t, 100, providerUsage.PromptTokens)
	assert.Equal(t, 20, providerUsage.PromptTokensDetails.CachedTokens)
	assert.Equal(t, 30, providerUsage.PromptTokensDetails.CachedCreationTokens)
	assert.Equal(t, 5, providerUsage.CompletionTokens)
	body := recorder.Body.String()
	messageStart := strings.Index(body, "message_start")
	messageDelta := strings.Index(body, "message_delta")
	messageStop := strings.Index(body, "message_stop")
	require.GreaterOrEqual(t, messageStart, 0)
	require.Greater(t, messageDelta, messageStart)
	require.Greater(t, messageStop, messageDelta)
	assert.Contains(t, body, `"input_tokens":200`)
	assert.Contains(t, body, `"cache_read_input_tokens":1200`)
	assert.Contains(t, body, `"cache_creation_input_tokens":300`)
	assert.Contains(t, body, `"output_tokens":5`)
	assert.Contains(t, body, `"ephemeral_5m_input_tokens":300`)
	assert.NotContains(t, body, `"ephemeral_1h_input_tokens":30`)
	assert.NotContains(t, body, `"billing_usage"`)
}

func virtualCacheClaudeRelayInfo() *relaycommon.RelayInfo {
	return &relaycommon.RelayInfo{
		RelayFormat:     types.RelayFormatClaude,
		OriginModelName: "coding-auto",
		ChannelMeta:     &relaycommon.ChannelMeta{UpstreamModelName: "claude-test"},
		VirtualCacheQuote: &canonical.CacheQuote{
			Status: canonical.VirtualCacheHit, TotalTokens: 1700, ReadTokens: 1200, WriteTokens: 300,
		},
		VirtualCacheOwnsCacheSemantics: true,
	}
}
