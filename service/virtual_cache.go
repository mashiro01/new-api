package service

import (
	"context"
	"fmt"
	"math"
	"os"
	"strconv"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/relayconvert/canonical"
	"github.com/go-redis/redis/v8"
	"github.com/tiktoken-go/tokenizer/codec"
)

const (
	VirtualCachePolicyRevision    = "virtual-cache-policy-v1"
	VirtualCacheTokenizerRevision = "cl100k_base-v1"
	virtualCacheMinimumTokens     = int64(1024)
	virtualCacheTTL               = 5 * time.Minute
	virtualCacheOperationTimeout  = 500 * time.Millisecond
	virtualCacheKeyPrefix         = "vmcache:v1:"
)

var (
	virtualCacheRedis   *redis.Client
	virtualCacheEncoder = codec.NewCl100kBase()
)

const virtualCacheCommitScript = `
for index = 1, #KEYS do
  redis.call('SET', KEYS[index], ARGV[index], 'EX', ARGV[#KEYS + 1], 'NX')
  redis.call('EXPIRE', KEYS[index], ARGV[#KEYS + 1])
end
return #KEYS
`

func InitVirtualCache() error {
	connection := os.Getenv("VIRTUAL_CACHE_REDIS_CONN_STRING")
	if connection == "" {
		return nil
	}
	options, err := redis.ParseURL(connection)
	if err != nil {
		return fmt.Errorf("parse virtual cache connection: %w", err)
	}
	client := redis.NewClient(options)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := client.Ping(ctx).Err(); err != nil {
		common.SysError("virtual cache unavailable during initialization: " + err.Error())
	}
	virtualCacheRedis = client
	return nil
}

func VirtualCacheEnabled() bool {
	return virtualCacheRedis != nil
}

// VirtualCachePoolStats returns a snapshot of the virtual cache connection
// pool without exposing its connection options.
func VirtualCachePoolStats() *redis.PoolStats {
	if virtualCacheRedis == nil {
		return nil
	}
	return virtualCacheRedis.PoolStats()
}

func PrepareVirtualCacheQuote(ctx context.Context, info *relaycommon.RelayInfo, tenant, virtualModel string) error {
	if virtualCacheRedis == nil || info == nil || info.CanonicalState == nil {
		return nil
	}
	info.VirtualCacheOwnsCacheSemantics = true
	units := info.CanonicalState.PrefixUnits()
	if len(units) == 0 {
		return nil
	}
	tokenCounts := make([]int64, len(units))
	for index, unit := range units {
		encoded, err := common.Marshal(unit)
		if err != nil {
			return fmt.Errorf("encode virtual cache unit: %w", err)
		}
		count, err := virtualCacheEncoder.Count(string(encoded))
		if err != nil {
			return fmt.Errorf("count virtual cache unit: %w", err)
		}
		tokenCounts[index] = int64(count)
	}
	checkpoints, err := info.CanonicalState.PrefixChain(
		[]byte(common.CryptoSecret), tenant, virtualModel, VirtualCachePolicyRevision, VirtualCacheTokenizerRevision, tokenCounts,
	)
	if err != nil {
		return fmt.Errorf("build virtual cache prefix: %w", err)
	}
	last := checkpoints[len(checkpoints)-1]
	if last.TokenCount > int64(math.MaxInt) {
		return fmt.Errorf("virtual cache token count exceeds platform limit")
	}
	if last.TokenCount < virtualCacheMinimumTokens {
		return nil
	}
	keys := make([]string, len(checkpoints))
	for index, checkpoint := range checkpoints {
		keys[index] = virtualCacheKeyPrefix + checkpoint.TokenHash
	}
	lookupCtx, cancel := context.WithTimeout(ctx, virtualCacheOperationTimeout)
	defer cancel()
	values, err := virtualCacheRedis.MGet(lookupCtx, keys...).Result()
	if err != nil {
		info.VirtualCacheDegraded = true
		info.VirtualCacheQuote = degradedVirtualCacheQuote(info.RequestId, last.TokenHash, last.TokenCount)
		return nil
	}
	readTokens := int64(0)
	for index := len(values) - 1; index >= 0; index-- {
		if values[index] != nil {
			readTokens = checkpoints[index].TokenCount
			break
		}
	}
	status := canonical.VirtualCacheMiss
	if readTokens > 0 {
		status = canonical.VirtualCacheHit
	}
	info.VirtualCacheCheckpoints = checkpoints
	info.VirtualCacheQuote = &canonical.CacheQuote{
		RequestID: info.RequestId, PrefixHash: last.TokenHash, Status: status,
		TotalTokens: last.TokenCount, ReadTokens: readTokens, WriteTokens: last.TokenCount - readTokens, ExpiresAt: time.Now().Add(virtualCacheTTL),
	}
	return nil
}

func CommitVirtualCache(ctx context.Context, info *relaycommon.RelayInfo) error {
	if virtualCacheRedis == nil || info == nil || !info.VirtualCacheOwnsCacheSemantics || info.VirtualCacheQuote == nil || info.VirtualCacheDegraded {
		return nil
	}
	quote := *info.VirtualCacheQuote
	if err := canonical.CommitDecision(quote, info.RequestId, quote.PrefixHash, time.Now()); err != nil {
		return err
	}
	keys := make([]string, len(info.VirtualCacheCheckpoints))
	arguments := make([]any, 0, len(keys)+1)
	for index, checkpoint := range info.VirtualCacheCheckpoints {
		keys[index] = virtualCacheKeyPrefix + checkpoint.TokenHash
		arguments = append(arguments, strconv.FormatInt(checkpoint.TokenCount, 10))
	}
	arguments = append(arguments, strconv.FormatInt(int64(virtualCacheTTL/time.Second), 10))
	commitCtx, cancel := context.WithTimeout(ctx, virtualCacheOperationTimeout)
	defer cancel()
	if err := virtualCacheRedis.Eval(commitCtx, virtualCacheCommitScript, keys, arguments...).Err(); err != nil {
		info.VirtualCacheDegraded = true
		info.VirtualCacheQuote = degradedVirtualCacheQuote(info.RequestId, quote.PrefixHash, quote.TotalTokens)
		return fmt.Errorf("commit virtual cache entitlement: %w", err)
	}
	return nil
}

func RecordVirtualCacheBillingEvidence(info *relaycommon.RelayInfo) error {
	if info == nil || !info.VirtualCacheOwnsCacheSemantics || info.VirtualCacheQuote == nil {
		return nil
	}
	if _, ok := info.Billing.(*LedgerBillingSession); !ok {
		return nil
	}
	quote := info.VirtualCacheQuote
	evidence := model.BillingCacheEvidence{
		CachePolicyRevision: VirtualCachePolicyRevision, TokenizerRevision: VirtualCacheTokenizerRevision,
		VirtualPrefixHash: quote.PrefixHash, VirtualCacheStatus: quote.Status,
		VirtualCacheReadTokens: quote.ReadTokens, VirtualCacheWriteTokens: quote.WriteTokens,
	}
	for index := len(info.RequestAttempts) - 1; index >= 0; index-- {
		attempt := info.RequestAttempts[index]
		if attempt.Outcome == relaycommon.RequestAttemptOutcomeSuccess || attempt.Outcome == "" {
			evidence.ProviderCacheReadTokens = int64(attempt.CacheReadTokens)
			evidence.ProviderCacheWriteTokens = int64(attempt.CacheWriteTokens5m + attempt.CacheWriteTokens1h)
			break
		}
	}
	if err := model.RecordBillingCacheEvidence(info.RequestId, evidence); err != nil {
		return fmt.Errorf("record virtual cache billing evidence: %w", err)
	}
	return nil
}

func virtualCacheBillingUsage(info *relaycommon.RelayInfo, providerUsage *dto.Usage) *dto.Usage {
	if info == nil || !info.VirtualCacheOwnsCacheSemantics || info.VirtualCacheQuote == nil || providerUsage == nil {
		return providerUsage
	}
	quote := info.VirtualCacheQuote
	usage := *providerUsage
	usage.PromptTokens = int(quote.TotalTokens)
	usage.InputTokens = usage.PromptTokens
	usage.TotalTokens = usage.PromptTokens + usage.CompletionTokens
	usage.UsageSemantic = dto.BillingUsageSemanticOpenAI
	usage.UsageSource = "virtual-cache"
	usage.PromptTokensDetails.CachedTokens = int(quote.ReadTokens)
	usage.PromptTokensDetails.CachedCreationTokens = 0
	usage.PromptTokensDetails.CacheWriteTokens = int(quote.WriteTokens)
	usage.ClaudeCacheCreation5mTokens = 0
	usage.ClaudeCacheCreation1hTokens = 0
	return &usage
}

// VirtualCachePublicUsage returns the customer-visible usage contract while
// leaving provider usage untouched for physical cost evidence.
func VirtualCachePublicUsage(info *relaycommon.RelayInfo, providerUsage *dto.Usage) *dto.Usage {
	return virtualCacheBillingUsage(info, providerUsage)
}

// VirtualCachePublicClaudeUsage returns the Anthropic Messages usage contract
// while keeping provider billing data on the internal usage value. Anthropic
// reports uncached input separately from cache reads and writes, so the three
// input fields add up to the virtual cache quote's total.
func VirtualCachePublicClaudeUsage(info *relaycommon.RelayInfo, providerUsage *dto.ClaudeUsage) *dto.ClaudeUsage {
	if info == nil || !info.VirtualCacheOwnsCacheSemantics || info.VirtualCacheQuote == nil || providerUsage == nil {
		return providerUsage
	}
	quote := info.VirtualCacheQuote
	totalTokens := quote.TotalTokens
	readTokens := quote.ReadTokens
	writeTokens := quote.WriteTokens
	inputTokens := totalTokens - readTokens - writeTokens
	if inputTokens < 0 {
		inputTokens = 0
	}

	usage := *providerUsage
	usage.BillingUsage = nil
	usage.InputTokens = int(inputTokens)
	usage.CacheReadInputTokens = int(readTokens)
	usage.CacheCreationInputTokens = int(writeTokens)
	usage.ClaudeCacheCreation5mTokens = int(writeTokens)
	usage.ClaudeCacheCreation1hTokens = 0
	if writeTokens > 0 {
		usage.CacheCreation = &dto.ClaudeCacheCreationUsage{
			Ephemeral5mInputTokens: int(writeTokens),
		}
	} else {
		usage.CacheCreation = nil
	}
	return &usage
}

func prepareVirtualCacheSettlement(ctx context.Context, info *relaycommon.RelayInfo) error {
	if err := CommitVirtualCache(ctx, info); err != nil {
		// The response remains valid. CommitVirtualCache has already converted
		// this request to a zero-token degraded quote, so no cache charge is due.
		common.SysError(err.Error())
	}
	return RecordVirtualCacheBillingEvidence(info)
}

func degradedVirtualCacheQuote(requestID, prefixHash string, totalTokens int64) *canonical.CacheQuote {
	return &canonical.CacheQuote{
		RequestID: requestID, PrefixHash: prefixHash, Status: "degraded", TotalTokens: totalTokens, ExpiresAt: time.Now().Add(virtualCacheTTL),
	}
}
