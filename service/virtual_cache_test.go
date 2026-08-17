package service

import (
	"context"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/relayconvert/canonical"
	hosttypes "github.com/QuantumNous/new-api/types"
	"github.com/alicebob/miniredis/v2"
	"github.com/gin-gonic/gin"
	"github.com/go-redis/redis/v8"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestVirtualCacheQuoteCommitAndTenantIsolation(t *testing.T) {
	server := miniredis.RunT(t)
	previousClient := virtualCacheRedis
	previousSecret := common.CryptoSecret
	virtualCacheRedis = redis.NewClient(&redis.Options{Addr: server.Addr()})
	common.CryptoSecret = "test-secret"
	t.Cleanup(func() {
		_ = virtualCacheRedis.Close()
		virtualCacheRedis = previousClient
		common.CryptoSecret = previousSecret
	})

	state, err := canonical.Parse(&dto.GeneralOpenAIRequest{Model: "coding-auto", Messages: []dto.Message{{Role: "user", Content: strings.Repeat("distinct token sequence ", 700)}}})
	require.NoError(t, err)
	cold := &relaycommon.RelayInfo{RequestId: "req-cold", CanonicalState: &state}
	require.NoError(t, PrepareVirtualCacheQuote(context.Background(), cold, "tenant-a", "coding-auto"))
	require.NotNil(t, cold.VirtualCacheQuote)
	assert.Equal(t, canonical.VirtualCacheMiss, cold.VirtualCacheQuote.Status)
	assert.Positive(t, cold.VirtualCacheQuote.WriteTokens)
	require.NoError(t, CommitVirtualCache(context.Background(), cold))

	warm := &relaycommon.RelayInfo{RequestId: "req-warm", CanonicalState: &state}
	require.NoError(t, PrepareVirtualCacheQuote(context.Background(), warm, "tenant-a", "coding-auto"))
	require.NotNil(t, warm.VirtualCacheQuote)
	assert.Equal(t, canonical.VirtualCacheHit, warm.VirtualCacheQuote.Status)
	assert.Equal(t, cold.VirtualCacheQuote.WriteTokens, warm.VirtualCacheQuote.ReadTokens)
	assert.Zero(t, warm.VirtualCacheQuote.WriteTokens)

	otherTenant := &relaycommon.RelayInfo{RequestId: "req-other", CanonicalState: &state}
	require.NoError(t, PrepareVirtualCacheQuote(context.Background(), otherTenant, "tenant-b", "coding-auto"))
	require.NotNil(t, otherTenant.VirtualCacheQuote)
	assert.Equal(t, canonical.VirtualCacheMiss, otherTenant.VirtualCacheQuote.Status)
}

func TestVirtualCacheSharesPrefixAcrossServiceInstances(t *testing.T) {
	server := miniredis.RunT(t)
	previousClient := virtualCacheRedis
	previousSecret := common.CryptoSecret
	clientA := redis.NewClient(&redis.Options{Addr: server.Addr()})
	clientB := redis.NewClient(&redis.Options{Addr: server.Addr()})
	common.CryptoSecret = "test-secret"
	t.Cleanup(func() {
		_ = clientA.Close()
		_ = clientB.Close()
		virtualCacheRedis = previousClient
		common.CryptoSecret = previousSecret
	})

	state, err := canonical.Parse(&dto.GeneralOpenAIRequest{Model: "coding-auto", Messages: []dto.Message{{Role: "user", Content: strings.Repeat("shared service prefix ", 700)}}})
	require.NoError(t, err)
	cold := &relaycommon.RelayInfo{RequestId: "req-instance-a", CanonicalState: &state}
	virtualCacheRedis = clientA
	require.NoError(t, PrepareVirtualCacheQuote(context.Background(), cold, "tenant-a", "coding-auto"))
	require.NoError(t, CommitVirtualCache(context.Background(), cold))

	warm := &relaycommon.RelayInfo{RequestId: "req-instance-b", CanonicalState: &state}
	virtualCacheRedis = clientB
	require.NoError(t, PrepareVirtualCacheQuote(context.Background(), warm, "tenant-a", "coding-auto"))
	require.NotNil(t, warm.VirtualCacheQuote)
	assert.Equal(t, canonical.VirtualCacheHit, warm.VirtualCacheQuote.Status)
	assert.Equal(t, cold.VirtualCacheQuote.WriteTokens, warm.VirtualCacheQuote.ReadTokens)
	assert.Zero(t, warm.VirtualCacheQuote.WriteTokens)
}

func TestVirtualCacheClientRebuildAfterRedisRestartKeepsEntitlement(t *testing.T) {
	server := miniredis.RunT(t)
	previousClient := virtualCacheRedis
	previousSecret := common.CryptoSecret
	client := redis.NewClient(&redis.Options{Addr: server.Addr()})
	common.CryptoSecret = "test-secret"
	t.Cleanup(func() {
		_ = client.Close()
		virtualCacheRedis = previousClient
		common.CryptoSecret = previousSecret
	})

	state, err := canonical.Parse(&dto.GeneralOpenAIRequest{Model: "coding-auto", Messages: []dto.Message{{Role: "user", Content: strings.Repeat("restart-safe prefix ", 700)}}})
	require.NoError(t, err)
	cold := &relaycommon.RelayInfo{RequestId: "req-before-restart", CanonicalState: &state}
	virtualCacheRedis = client
	require.NoError(t, PrepareVirtualCacheQuote(context.Background(), cold, "tenant-a", "coding-auto"))
	require.NoError(t, CommitVirtualCache(context.Background(), cold))

	require.NoError(t, client.Close())
	server.Close()
	require.NoError(t, server.Restart())
	rebuilt := redis.NewClient(&redis.Options{Addr: server.Addr()})
	virtualCacheRedis = rebuilt
	t.Cleanup(func() { _ = rebuilt.Close() })

	warm := &relaycommon.RelayInfo{RequestId: "req-after-restart", CanonicalState: &state}
	require.NoError(t, PrepareVirtualCacheQuote(context.Background(), warm, "tenant-a", "coding-auto"))
	require.NotNil(t, warm.VirtualCacheQuote)
	assert.Equal(t, canonical.VirtualCacheHit, warm.VirtualCacheQuote.Status)
	assert.Equal(t, cold.VirtualCacheQuote.WriteTokens, warm.VirtualCacheQuote.ReadTokens)
}

func TestVirtualCacheLookupFailureDegradesWithoutCacheCharge(t *testing.T) {
	server := miniredis.RunT(t)
	previousClient := virtualCacheRedis
	previousSecret := common.CryptoSecret
	virtualCacheRedis = redis.NewClient(&redis.Options{Addr: server.Addr()})
	common.CryptoSecret = "test-secret"
	t.Cleanup(func() {
		_ = virtualCacheRedis.Close()
		virtualCacheRedis = previousClient
		common.CryptoSecret = previousSecret
	})
	server.Close()

	state, err := canonical.Parse(&dto.GeneralOpenAIRequest{Model: "coding-auto", Messages: []dto.Message{{Role: "user", Content: strings.Repeat("distinct token sequence ", 700)}}})
	require.NoError(t, err)
	info := &relaycommon.RelayInfo{RequestId: "req-degraded", CanonicalState: &state}
	require.NoError(t, PrepareVirtualCacheQuote(context.Background(), info, "tenant-a", "coding-auto"))
	require.NotNil(t, info.VirtualCacheQuote)
	assert.True(t, info.VirtualCacheDegraded)
	assert.Equal(t, "degraded", info.VirtualCacheQuote.Status)
	assert.Zero(t, info.VirtualCacheQuote.ReadTokens)
	assert.Zero(t, info.VirtualCacheQuote.WriteTokens)
}

func TestVirtualCacheBillingUsageDoesNotReuseProviderCacheEvidence(t *testing.T) {
	info := &relaycommon.RelayInfo{VirtualCacheOwnsCacheSemantics: true, VirtualCacheQuote: &canonical.CacheQuote{Status: canonical.VirtualCacheHit, TotalTokens: 1500, ReadTokens: 1200, WriteTokens: 300}}
	provider := &dto.Usage{PromptTokens: 2000, CompletionTokens: 20, TotalTokens: 2020}
	provider.PromptTokensDetails.CachedTokens = 50
	provider.PromptTokensDetails.CacheWriteTokens = 70

	virtual := virtualCacheBillingUsage(info, provider)
	require.NotSame(t, provider, virtual)
	assert.Equal(t, 1500, virtual.PromptTokens)
	assert.Equal(t, 1200, virtual.PromptTokensDetails.CachedTokens)
	assert.Equal(t, 300, virtual.PromptTokensDetails.CacheWriteTokens)
	assert.Equal(t, 50, provider.PromptTokensDetails.CachedTokens)
	assert.Equal(t, 70, provider.PromptTokensDetails.CacheWriteTokens)
}

func TestVirtualCachePublicUsageDoesNotMutateProviderEvidence(t *testing.T) {
	info := &relaycommon.RelayInfo{VirtualCacheOwnsCacheSemantics: true, VirtualCacheQuote: &canonical.CacheQuote{
		Status: canonical.VirtualCacheHit, TotalTokens: 1500, ReadTokens: 1200, WriteTokens: 300,
	}}
	provider := &dto.Usage{PromptTokens: 900, CompletionTokens: 40}
	provider.PromptTokensDetails.CachedTokens = 700

	public := VirtualCachePublicUsage(info, provider)
	require.NotSame(t, provider, public)
	assert.Equal(t, 1500, public.PromptTokens)
	assert.Equal(t, 1200, public.PromptTokensDetails.CachedTokens)
	assert.Equal(t, 300, public.PromptTokensDetails.CacheWriteTokens)
	assert.Equal(t, 900, provider.PromptTokens)
	assert.Equal(t, 700, provider.PromptTokensDetails.CachedTokens)
}

func TestVirtualCachePublicClaudeUsageProjectsQuoteWithoutProviderEvidence(t *testing.T) {
	info := &relaycommon.RelayInfo{VirtualCacheOwnsCacheSemantics: true, VirtualCacheQuote: &canonical.CacheQuote{
		Status: canonical.VirtualCacheHit, TotalTokens: 1500, ReadTokens: 1200, WriteTokens: 300,
	}}
	provider := &dto.ClaudeUsage{
		InputTokens:                 900,
		CacheReadInputTokens:        700,
		CacheCreationInputTokens:    200,
		OutputTokens:                40,
		ClaudeCacheCreation5mTokens: 100,
		ClaudeCacheCreation1hTokens: 100,
		CacheCreation: &dto.ClaudeCacheCreationUsage{
			Ephemeral5mInputTokens: 100,
			Ephemeral1hInputTokens: 100,
		},
		BillingUsage: &dto.BillingUsage{Source: dto.BillingUsageSourceClaudeMessages},
	}

	public := VirtualCachePublicClaudeUsage(info, provider)
	require.NotSame(t, provider, public)
	require.NotNil(t, public)
	assert.Equal(t, 0, public.InputTokens)
	assert.Equal(t, 1200, public.CacheReadInputTokens)
	assert.Equal(t, 300, public.CacheCreationInputTokens)
	assert.Equal(t, 40, public.OutputTokens)
	assert.Equal(t, 300, public.ClaudeCacheCreation5mTokens)
	assert.Zero(t, public.ClaudeCacheCreation1hTokens)
	require.NotNil(t, public.CacheCreation)
	assert.Equal(t, 300, public.CacheCreation.Ephemeral5mInputTokens)
	assert.Zero(t, public.CacheCreation.Ephemeral1hInputTokens)
	assert.Nil(t, public.BillingUsage)
	assert.Equal(t, 900, provider.InputTokens)
	assert.Equal(t, 700, provider.CacheReadInputTokens)
	assert.Equal(t, 200, provider.CacheCreationInputTokens)
	assert.Equal(t, 100, provider.CacheCreation.Ephemeral1hInputTokens)
	require.NotNil(t, provider.BillingUsage)
	assert.Equal(t, 1500, public.InputTokens+public.CacheReadInputTokens+public.CacheCreationInputTokens)
}

func TestVirtualCacheDoesNotRewriteLongRetentionProviderUsage(t *testing.T) {
	info := &relaycommon.RelayInfo{VirtualCacheQuote: &canonical.CacheQuote{
		Status: canonical.VirtualCacheHit, TotalTokens: 1500, ReadTokens: 1200, WriteTokens: 300,
	}}
	provider := &dto.ClaudeUsage{
		InputTokens: 100, CacheReadInputTokens: 200, CacheCreationInputTokens: 300,
		ClaudeCacheCreation1hTokens: 300,
	}

	public := VirtualCachePublicClaudeUsage(info, provider)

	assert.Same(t, provider, public)
	assert.Equal(t, 300, public.ClaudeCacheCreation1hTokens)
}

func TestVirtualCacheCommitFailureDegradesBeforeQuotaCalculation(t *testing.T) {
	server := miniredis.RunT(t)
	previousClient := virtualCacheRedis
	previousSecret := common.CryptoSecret
	virtualCacheRedis = redis.NewClient(&redis.Options{Addr: server.Addr()})
	common.CryptoSecret = "test-secret"
	t.Cleanup(func() {
		_ = virtualCacheRedis.Close()
		virtualCacheRedis = previousClient
		common.CryptoSecret = previousSecret
	})

	state, err := canonical.Parse(&dto.GeneralOpenAIRequest{Model: "coding-auto", Messages: []dto.Message{{Role: "user", Content: strings.Repeat("commit boundary ", 900)}}})
	require.NoError(t, err)
	info := &relaycommon.RelayInfo{RequestId: "req-commit-failure", CanonicalState: &state}
	require.NoError(t, PrepareVirtualCacheQuote(context.Background(), info, "tenant-a", "coding-auto"))
	require.NotNil(t, info.VirtualCacheQuote)
	totalTokens := info.VirtualCacheQuote.TotalTokens
	server.Close()

	require.Error(t, CommitVirtualCache(context.Background(), info))
	assert.True(t, info.VirtualCacheDegraded)
	assert.Equal(t, "degraded", info.VirtualCacheQuote.Status)
	assert.Zero(t, info.VirtualCacheQuote.ReadTokens)
	assert.Zero(t, info.VirtualCacheQuote.WriteTokens)

	provider := &dto.Usage{PromptTokens: 100, CompletionTokens: 20, TotalTokens: 120}
	provider.PromptTokensDetails.CachedTokens = 100
	usage := virtualCacheBillingUsage(info, provider)
	assert.Equal(t, int(totalTokens), usage.PromptTokens)
	assert.Zero(t, usage.PromptTokensDetails.CachedTokens)
	assert.Zero(t, usage.PromptTokensDetails.CacheWriteTokens)
}

func TestVirtualCacheBillingIsIndependentOfProviderCacheOutcome(t *testing.T) {
	ctx, _ := gin.CreateTestContext(httptest.NewRecorder())
	price := hosttypes.PriceData{
		ModelRatio: 1, CompletionRatio: 1, CacheRatio: 0.5, CacheCreationRatio: 1.25,
		GroupRatioInfo: hosttypes.GroupRatioInfo{GroupRatio: 1},
	}
	providerHit := &dto.Usage{PromptTokens: 1500, CompletionTokens: 100, TotalTokens: 1600}
	providerHit.PromptTokensDetails.CachedTokens = 1500
	providerMiss := &dto.Usage{PromptTokens: 1500, CompletionTokens: 100, TotalTokens: 1600}

	quotes := []*canonical.CacheQuote{
		{Status: canonical.VirtualCacheHit, TotalTokens: 1500, ReadTokens: 1000, WriteTokens: 500},
		{Status: canonical.VirtualCacheMiss, TotalTokens: 1500, ReadTokens: 0, WriteTokens: 1500},
	}
	for _, quote := range quotes {
		info := &relaycommon.RelayInfo{OriginModelName: "coding-auto", PriceData: price, VirtualCacheOwnsCacheSemantics: true, VirtualCacheQuote: quote}
		hitSummary := calculateTextQuotaSummary(ctx, info, virtualCacheBillingUsage(info, providerHit))
		missSummary := calculateTextQuotaSummary(ctx, info, virtualCacheBillingUsage(info, providerMiss))
		assert.Equal(t, hitSummary.Quota, missSummary.Quota, "provider cache outcome changed the virtual quote")
		assert.Equal(t, hitSummary.CacheTokens, missSummary.CacheTokens)
		assert.Equal(t, hitSummary.CacheCreationTokens, missSummary.CacheCreationTokens)
	}
}
