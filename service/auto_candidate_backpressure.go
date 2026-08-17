package service

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/service/routeplan"
	"github.com/go-redis/redis/v8"
)

const (
	autoCandidateRetryAfterMax        = 15 * time.Minute
	autoCandidateBackpressureMaxItems = 4096
)

var ErrAutoCandidateRateLimited = errors.New("auto candidate is in supplier retry-after cooldown")

var autoCandidateBackpressureSetScript = redis.NewScript(`
local existing = tonumber(redis.call('GET', KEYS[1]) or '0')
local proposed = tonumber(ARGV[1])
if existing > proposed then
  return existing
end
redis.call('SET', KEYS[1], ARGV[1], 'PX', ARGV[2])
return proposed
`)

var autoCandidateBackpressureStore = struct {
	sync.Mutex
	untilByKey map[string]int64
}{untilByKey: map[string]int64{}}

func autoCandidateBackpressureKey(channelID int, model string) string {
	identity := strconv.Itoa(channelID) + "\x00" + strings.TrimSpace(model)
	digest := sha256.Sum256([]byte(identity))
	return "auto:backpressure:v1:" + hex.EncodeToString(digest[:])
}

func supplierRetryAfter(header http.Header, statusCode int, now time.Time) time.Time {
	if statusCode != http.StatusTooManyRequests && statusCode != http.StatusServiceUnavailable {
		return time.Time{}
	}
	value := strings.TrimSpace(header.Get("Retry-After"))
	if value == "" {
		return time.Time{}
	}
	var until time.Time
	if seconds, err := strconv.ParseInt(value, 10, 64); err == nil {
		if seconds <= 0 {
			return time.Time{}
		}
		if seconds >= int64(autoCandidateRetryAfterMax/time.Second) {
			return now.Add(autoCandidateRetryAfterMax)
		}
		until = now.Add(time.Duration(seconds) * time.Second)
	} else if parsed, err := http.ParseTime(value); err == nil && parsed.After(now) {
		until = parsed
	} else {
		return time.Time{}
	}
	maximum := now.Add(autoCandidateRetryAfterMax)
	if until.After(maximum) {
		return maximum
	}
	return until
}

func recordAutoCandidateBackpressure(ctx context.Context, channelID int, model string, until time.Time) {
	if channelID <= 0 || strings.TrimSpace(model) == "" || until.IsZero() {
		return
	}
	key := autoCandidateBackpressureKey(channelID, model)
	untilMS := until.UnixMilli()
	autoCandidateBackpressureStore.Lock()
	if len(autoCandidateBackpressureStore.untilByKey) >= autoCandidateBackpressureMaxItems {
		nowMS := time.Now().UnixMilli()
		for existingKey, existingUntil := range autoCandidateBackpressureStore.untilByKey {
			if existingUntil <= nowMS {
				delete(autoCandidateBackpressureStore.untilByKey, existingKey)
			}
		}
	}
	_, alreadyTracked := autoCandidateBackpressureStore.untilByKey[key]
	if (alreadyTracked || len(autoCandidateBackpressureStore.untilByKey) < autoCandidateBackpressureMaxItems) &&
		untilMS > autoCandidateBackpressureStore.untilByKey[key] {
		autoCandidateBackpressureStore.untilByKey[key] = untilMS
	}
	autoCandidateBackpressureStore.Unlock()

	if ctx == nil || !common.RedisEnabled || common.RDB == nil {
		return
	}
	ttl := time.Until(until)
	if ttl <= 0 {
		return
	}
	redisCtx, cancel := context.WithTimeout(ctx, autoCandidateCapacityRedisTimeout)
	defer cancel()
	if err := autoCandidateBackpressureSetScript.Run(redisCtx, common.RDB, []string{key}, untilMS, ttl.Milliseconds()).Err(); err != nil {
		common.SysError("record auto candidate supplier backpressure: " + err.Error())
	}
}

func autoCandidateBackpressureSnapshots(ctx context.Context, candidates []routeplan.Candidate, now time.Time) (map[string]int64, error) {
	snapshots := make(map[string]int64, len(candidates))
	nowMS := now.UnixMilli()
	autoCandidateBackpressureStore.Lock()
	for _, candidate := range candidates {
		key := autoCandidateBackpressureKey(candidate.ChannelID, candidate.Model)
		untilMS := autoCandidateBackpressureStore.untilByKey[key]
		if untilMS <= nowMS {
			delete(autoCandidateBackpressureStore.untilByKey, key)
			continue
		}
		snapshots[candidate.ID] = untilMS
	}
	autoCandidateBackpressureStore.Unlock()
	if ctx == nil || !common.RedisEnabled || common.RDB == nil {
		return snapshots, nil
	}

	redisCtx, cancel := context.WithTimeout(ctx, autoCandidateCapacityRedisTimeout)
	defer cancel()
	type pendingValue struct {
		candidateID string
		command     *redis.StringCmd
	}
	pending := make([]pendingValue, 0, len(candidates))
	pipeline := common.RDB.Pipeline()
	for _, candidate := range candidates {
		pending = append(pending, pendingValue{
			candidateID: candidate.ID,
			command:     pipeline.Get(redisCtx, autoCandidateBackpressureKey(candidate.ChannelID, candidate.Model)),
		})
	}
	if _, err := pipeline.Exec(redisCtx); err != nil && !errors.Is(err, redis.Nil) {
		return snapshots, err
	}
	for _, item := range pending {
		untilMS, err := item.command.Int64()
		if errors.Is(err, redis.Nil) || untilMS <= nowMS {
			continue
		}
		if err != nil {
			return snapshots, err
		}
		if untilMS > snapshots[item.candidateID] {
			snapshots[item.candidateID] = untilMS
		}
	}
	return snapshots, nil
}

func rejectLocalAutoCandidateBackpressure(channelID int, model string, now time.Time) error {
	key := autoCandidateBackpressureKey(channelID, model)
	autoCandidateBackpressureStore.Lock()
	untilMS := autoCandidateBackpressureStore.untilByKey[key]
	if untilMS <= now.UnixMilli() {
		delete(autoCandidateBackpressureStore.untilByKey, key)
	}
	autoCandidateBackpressureStore.Unlock()
	if untilMS > now.UnixMilli() {
		return ErrAutoCandidateRateLimited
	}
	return nil
}
