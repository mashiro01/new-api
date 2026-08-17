//go:build integration

package service

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/relayconvert/canonical"
	"github.com/go-redis/redis/v8"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestCanonicalConversationSurvivesRealRedisRestart(t *testing.T) {
	redisURL := os.Getenv("TEST_CANONICAL_REDIS_URL")
	container := os.Getenv("TEST_CANONICAL_REDIS_CONTAINER")
	if redisURL == "" || container == "" {
		t.Skip("set TEST_CANONICAL_REDIS_URL and TEST_CANONICAL_REDIS_CONTAINER to run the Redis restart contract")
	}

	options, err := redis.ParseURL(redisURL)
	require.NoError(t, err)
	options.DialTimeout = 200 * time.Millisecond
	options.ReadTimeout = 200 * time.Millisecond
	options.WriteTimeout = 200 * time.Millisecond
	options.MaxRetries = -1
	firstClient := redis.NewClient(options)
	require.NoError(t, waitForCanonicalRedisState(t.Context(), firstClient, true))

	previousClient := virtualCacheRedis
	previousSecret := common.CryptoSecret
	virtualCacheRedis = firstClient
	common.CryptoSecret = "canonical-real-redis-test-secret"
	t.Cleanup(func() {
		virtualCacheRedis = previousClient
		common.CryptoSecret = previousSecret
		_ = firstClient.Close()
	})

	scope := CanonicalConversationScope{Tenant: "redis-restart-tenant", VirtualModel: "newapi-auto"}
	state, err := canonical.Parse(&dto.OpenAIResponsesRequest{Input: []byte(`"persist this conversation"`)})
	require.NoError(t, err)
	snapshot := CanonicalConversationSnapshot{
		Scope: scope, ConversationID: "redis-restart-conversation", ResponseID: "redis-restart-response",
		CanonicalRevision: state.Revision, State: state,
		ProducingBranch: CanonicalProviderBranch{
			Provider: "openai", Protocol: "responses", Profile: "redis-restart-profile", AdapterRevision: CanonicalAdapterRevision,
		},
		CreatedAt: time.Now().Unix(),
	}
	require.NoError(t, CommitCanonicalConversation(t.Context(), snapshot, ""))
	cacheState, err := canonical.Parse(&dto.GeneralOpenAIRequest{
		Model: "newapi-auto",
		Messages: []dto.Message{{
			Role: "user", Content: strings.Repeat("real redis restart cache prefix ", 700),
		}},
	})
	require.NoError(t, err)
	cacheProbe := &relaycommon.RelayInfo{RequestId: "redis-restart-cache-probe", CanonicalState: &cacheState}
	require.NoError(t, PrepareVirtualCacheQuote(t.Context(), cacheProbe, scope.Tenant, scope.VirtualModel))
	cacheKeys := make([]string, len(cacheProbe.VirtualCacheCheckpoints))
	for index, checkpoint := range cacheProbe.VirtualCacheCheckpoints {
		cacheKeys[index] = virtualCacheKeyPrefix + checkpoint.TokenHash
	}
	require.NoError(t, firstClient.Del(t.Context(), cacheKeys...).Err())
	t.Cleanup(func() { _ = firstClient.Del(context.Background(), cacheKeys...).Err() })
	cold := &relaycommon.RelayInfo{RequestId: "redis-restart-cache-cold", CanonicalState: &cacheState}
	require.NoError(t, PrepareVirtualCacheQuote(t.Context(), cold, scope.Tenant, scope.VirtualModel))
	require.NotNil(t, cold.VirtualCacheQuote)
	require.Equal(t, canonical.VirtualCacheMiss, cold.VirtualCacheQuote.Status)
	require.Positive(t, cold.VirtualCacheQuote.WriteTokens)
	require.NoError(t, CommitVirtualCache(t.Context(), cold))

	require.NoError(t, exec.CommandContext(t.Context(), "docker", "stop", "-t", "1", container).Run())
	t.Cleanup(func() { _ = exec.Command("docker", "start", container).Run() })
	require.NoError(t, waitForCanonicalRedisState(t.Context(), firstClient, false))
	_, err = ResolveCanonicalConversation(t.Context(), scope, CanonicalConversationReference{ResponseID: snapshot.ResponseID})
	assert.ErrorIs(t, err, ErrCanonicalConversationUnavailable)

	require.NoError(t, exec.CommandContext(t.Context(), "docker", "start", container).Run())
	require.NoError(t, waitForCanonicalRedisState(t.Context(), firstClient, true))
	require.NoError(t, firstClient.Close())

	secondClient := redis.NewClient(options)
	virtualCacheRedis = secondClient
	t.Cleanup(func() { _ = secondClient.Close() })
	require.NoError(t, waitForCanonicalRedisState(t.Context(), secondClient, true))

	byResponse, err := ResolveCanonicalConversation(t.Context(), scope, CanonicalConversationReference{ResponseID: snapshot.ResponseID})
	require.NoError(t, err)
	assert.Equal(t, snapshot.CanonicalRevision, byResponse.CanonicalRevision)
	byConversation, err := ResolveCanonicalConversation(t.Context(), scope, CanonicalConversationReference{ConversationID: snapshot.ConversationID})
	require.NoError(t, err)
	assert.Equal(t, snapshot.ResponseID, byConversation.ResponseID)
	warm := &relaycommon.RelayInfo{RequestId: "redis-restart-cache-warm", CanonicalState: &cacheState}
	require.NoError(t, PrepareVirtualCacheQuote(t.Context(), warm, scope.Tenant, scope.VirtualModel))
	require.NotNil(t, warm.VirtualCacheQuote)
	assert.Equal(t, canonical.VirtualCacheHit, warm.VirtualCacheQuote.Status)
	assert.Equal(t, cold.VirtualCacheQuote.WriteTokens, warm.VirtualCacheQuote.ReadTokens)
	assert.Zero(t, warm.VirtualCacheQuote.WriteTokens)
}

func TestCanonicalConversationSharedAcrossRealProcesses(t *testing.T) {
	redisURL := os.Getenv("TEST_CANONICAL_REDIS_URL")
	if redisURL == "" {
		t.Skip("set TEST_CANONICAL_REDIS_URL to run the real multi-process contract")
	}
	options, err := redis.ParseURL(redisURL)
	require.NoError(t, err)
	client := redis.NewClient(options)
	require.NoError(t, client.Ping(t.Context()).Err())
	t.Cleanup(func() { _ = client.Close() })

	previousSecret := common.CryptoSecret
	common.CryptoSecret = "canonical-process-test-secret"
	t.Cleanup(func() { common.CryptoSecret = previousSecret })
	scope := CanonicalConversationScope{Tenant: "process-tenant", VirtualModel: "newapi-auto"}
	base := canonicalConversationScopeKey(scope)
	conversationKey := base + ":conversation:" + common.HmacSha256("process-conversation", common.CryptoSecret)
	keys := []string{
		conversationKey + ":revision",
		conversationKey + ":response",
		base + ":response:" + common.HmacSha256("process-response-root", common.CryptoSecret),
		base + ":response:" + common.HmacSha256("process-response-next", common.CryptoSecret),
	}
	require.NoError(t, client.Del(t.Context(), keys...).Err())
	t.Cleanup(func() { _ = client.Del(context.Background(), keys...).Err() })

	executable, err := os.Executable()
	require.NoError(t, err)
	for _, mode := range []string{"seed", "continue", "verify", "isolation"} {
		cmd := exec.CommandContext(t.Context(), executable, "-test.run=^TestCanonicalConversationProcessFixture$", "-test.v")
		cmd.Env = append(os.Environ(),
			"CANONICAL_PROCESS_FIXTURE_MODE="+mode,
			"CANONICAL_PROCESS_FIXTURE_REDIS_URL="+redisURL,
		)
		output, runErr := cmd.CombinedOutput()
		require.NoError(t, runErr, "process mode %s failed:\n%s", mode, output)
	}
}

func TestCanonicalConversationProcessFixture(t *testing.T) {
	mode := os.Getenv("CANONICAL_PROCESS_FIXTURE_MODE")
	redisURL := os.Getenv("CANONICAL_PROCESS_FIXTURE_REDIS_URL")
	if mode == "" || redisURL == "" {
		t.Skip("process fixture is launched by TestCanonicalConversationSharedAcrossRealProcesses")
	}
	options, err := redis.ParseURL(redisURL)
	require.NoError(t, err)
	client := redis.NewClient(options)
	require.NoError(t, client.Ping(t.Context()).Err())
	t.Cleanup(func() { _ = client.Close() })
	virtualCacheRedis = client
	common.CryptoSecret = "canonical-process-test-secret"

	scope := CanonicalConversationScope{Tenant: "process-tenant", VirtualModel: "newapi-auto"}
	branch := CanonicalProviderBranch{
		Provider: "openai", Protocol: "responses", Profile: "process-profile", AdapterRevision: CanonicalAdapterRevision,
	}
	switch mode {
	case "seed":
		state, parseErr := canonical.Parse(&dto.OpenAIResponsesRequest{Input: []byte(`"root"`)})
		require.NoError(t, parseErr)
		require.NoError(t, CommitCanonicalConversation(t.Context(), CanonicalConversationSnapshot{
			Scope: scope, ConversationID: "process-conversation", ResponseID: "process-response-root",
			CanonicalRevision: state.Revision, State: state, ProducingBranch: branch, CreatedAt: time.Now().Unix(),
		}, ""))
	case "continue":
		parent, resolveErr := ResolveCanonicalConversation(t.Context(), scope, CanonicalConversationReference{ResponseID: "process-response-root"})
		require.NoError(t, resolveErr)
		incoming, parseErr := canonical.Parse(&dto.OpenAIResponsesRequest{Input: []byte(`"next"`)})
		require.NoError(t, parseErr)
		next, continueErr := ContinueCanonicalConversation(parent.State, incoming, false)
		require.NoError(t, continueErr)
		require.NoError(t, CommitCanonicalConversation(t.Context(), CanonicalConversationSnapshot{
			Scope: scope, ConversationID: parent.ConversationID, ResponseID: "process-response-next",
			ParentResponseID: parent.ResponseID, ParentRevision: parent.CanonicalRevision,
			CanonicalRevision: next.Revision, State: next, ProducingBranch: branch, CreatedAt: time.Now().Unix(),
		}, parent.CanonicalRevision))
	case "verify":
		head, resolveErr := ResolveCanonicalConversation(t.Context(), scope, CanonicalConversationReference{ConversationID: "process-conversation"})
		require.NoError(t, resolveErr)
		assert.Equal(t, "process-response-next", head.ResponseID)
		assert.Len(t, head.State.Turns, 2)
	case "isolation":
		_, resolveErr := ResolveCanonicalConversation(t.Context(), CanonicalConversationScope{
			Tenant: "other-tenant", VirtualModel: scope.VirtualModel,
		}, CanonicalConversationReference{ResponseID: "process-response-next"})
		assert.ErrorIs(t, resolveErr, ErrCanonicalConversationNotFound)
	default:
		t.Fatalf("unsupported process fixture mode %q", mode)
	}
}

func waitForCanonicalRedisState(ctx context.Context, client *redis.Client, wantAvailable bool) error {
	deadline := time.Now().Add(15 * time.Second)
	for time.Now().Before(deadline) {
		err := client.Ping(ctx).Err()
		if (err == nil) == wantAvailable {
			return nil
		}
		time.Sleep(100 * time.Millisecond)
	}
	if wantAvailable {
		return client.Ping(ctx).Err()
	}
	return errors.New("Redis remained available until timeout")
}
