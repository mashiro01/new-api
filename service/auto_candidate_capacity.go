package service

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"math"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/QuantumNous/new-api/common"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/service/routeplan"
	"github.com/go-redis/redis/v8"
)

const (
	autoCandidateCapacityLeaseTTL     = 2 * time.Minute
	autoCandidateCapacityRenewEvery   = 30 * time.Second
	autoCandidateCapacityRedisTimeout = 250 * time.Millisecond
)

var ErrAutoCandidateCapacityFull = errors.New("auto candidate capacity is full")

var autoCandidateCapacityAcquireScript = redis.NewScript(`
local retry_until = tonumber(redis.call('GET', KEYS[2]) or '0')
if retry_until > tonumber(ARGV[1]) then
  return {-1, retry_until}
end
if tonumber(ARGV[4]) <= 0 then
  return {1, 0}
end
redis.call('ZREMRANGEBYSCORE', KEYS[1], '-inf', ARGV[1])
local existing = redis.call('ZSCORE', KEYS[1], ARGV[2])
local active = redis.call('ZCARD', KEYS[1])
if not existing and active >= tonumber(ARGV[4]) then
  return {0, active}
end
redis.call('ZADD', KEYS[1], ARGV[3], ARGV[2])
redis.call('PEXPIRE', KEYS[1], ARGV[5])
if existing then
  return {1, active}
end
return {1, active + 1}
`)

var autoCandidateCapacityRefreshScript = redis.NewScript(`
local existing = redis.call('ZSCORE', KEYS[1], ARGV[1])
redis.call('ZADD', KEYS[1], ARGV[2], ARGV[1])
redis.call('PEXPIRE', KEYS[1], ARGV[3])
if existing then
  return 1
end
return 2
`)

const autoCandidateCapacityCountLua = `
redis.call('ZREMRANGEBYSCORE', KEYS[1], '-inf', ARGV[1])
return redis.call('ZCARD', KEYS[1])
`

type autoCandidateCapacitySnapshot struct {
	active int32
}

type autoCandidateCapacityLease struct {
	key        string
	member     string
	stop       chan struct{}
	done       chan struct{}
	release    sync.Once
	releaseErr error
}

func autoCandidateCapacityKey(channelID int, model string) string {
	identity := strings.Join([]string{
		strconv.Itoa(channelID), strings.TrimSpace(model),
	}, "\x00")
	digest := sha256.Sum256([]byte(identity))
	return "auto:capacity:v1:" + hex.EncodeToString(digest[:])
}

func autoCandidateCapacityMember(requestID string, attemptIndex int) string {
	digest := sha256.Sum256([]byte(strings.TrimSpace(requestID) + "\x00" + strconv.Itoa(attemptIndex)))
	return hex.EncodeToString(digest[:])
}

func acquireAutoCandidateCapacity(ctx context.Context, info *relaycommon.RelayInfo) error {
	if ctx == nil || info == nil || !common.RedisEnabled || common.RDB == nil {
		return nil
	}
	attempt := info.CurrentRequestAttempt()
	if attempt == nil || attempt.CapacityLease != nil {
		return nil
	}
	key := autoCandidateCapacityKey(attempt.ChannelID, attempt.PhysicalModel)
	member := autoCandidateCapacityMember(info.RequestId, attempt.AttemptIndex)
	now := time.Now()
	redisCtx, cancel := context.WithTimeout(ctx, autoCandidateCapacityRedisTimeout)
	defer cancel()
	result, err := autoCandidateCapacityAcquireScript.Run(redisCtx, common.RDB, []string{key, autoCandidateBackpressureKey(attempt.ChannelID, attempt.PhysicalModel)},
		now.UnixMilli(), member, now.Add(autoCandidateCapacityLeaseTTL).UnixMilli(),
		attempt.PlannedMaxConcurrency, (2 * autoCandidateCapacityLeaseTTL).Milliseconds()).Slice()
	if err != nil {
		common.SysError("acquire auto candidate capacity: " + err.Error())
		return nil
	}
	if len(result) != 2 {
		common.SysError("invalid auto candidate capacity response")
		return nil
	}
	acquired, ok := result[0].(int64)
	if !ok {
		common.SysError("invalid auto candidate capacity admission")
		return nil
	}
	if acquired == 0 {
		return ErrAutoCandidateCapacityFull
	}
	if acquired == -1 {
		return ErrAutoCandidateRateLimited
	}
	if attempt.PlannedMaxConcurrency <= 0 {
		return nil
	}
	lease := &autoCandidateCapacityLease{key: key, member: member, stop: make(chan struct{}), done: make(chan struct{})}
	attempt.CapacityLease = lease
	go lease.renew()
	return nil
}

func (lease *autoCandidateCapacityLease) renew() {
	defer close(lease.done)
	ticker := time.NewTicker(autoCandidateCapacityRenewEvery)
	defer ticker.Stop()
	for {
		select {
		case <-lease.stop:
			return
		case now := <-ticker.C:
			ctx, cancel := context.WithTimeout(context.Background(), autoCandidateCapacityRedisTimeout)
			refreshed, err := autoCandidateCapacityRefreshScript.Run(ctx, common.RDB, []string{lease.key},
				lease.member, now.Add(autoCandidateCapacityLeaseTTL).UnixMilli(), (2 * autoCandidateCapacityLeaseTTL).Milliseconds()).Int()
			cancel()
			if err != nil {
				common.SysError("refresh auto candidate capacity lease: " + err.Error())
				continue
			}
			if refreshed == 2 {
				common.SysError("restored expired auto candidate capacity lease while request was active")
			}
		}
	}
}

func (lease *autoCandidateCapacityLease) Release(ctx context.Context) error {
	if lease == nil {
		return nil
	}
	lease.release.Do(func() {
		close(lease.stop)
		<-lease.done
		if common.RDB != nil {
			lease.releaseErr = common.RDB.ZRem(ctx, lease.key, lease.member).Err()
		}
	})
	return lease.releaseErr
}

func autoCandidateCapacitySnapshots(ctx context.Context, candidates []routeplan.Candidate, now time.Time) (map[string]autoCandidateCapacitySnapshot, error) {
	snapshots := make(map[string]autoCandidateCapacitySnapshot, len(candidates))
	if ctx == nil || !common.RedisEnabled || common.RDB == nil {
		return snapshots, nil
	}
	redisCtx, cancel := context.WithTimeout(ctx, autoCandidateCapacityRedisTimeout)
	defer cancel()
	type pendingCount struct {
		candidateID string
		command     *redis.Cmd
	}
	pending := make([]pendingCount, 0, len(candidates))
	pipeline := common.RDB.Pipeline()
	for _, candidate := range candidates {
		if candidate.MaxConcurrency <= 0 {
			continue
		}
		key := autoCandidateCapacityKey(candidate.ChannelID, candidate.Model)
		pending = append(pending, pendingCount{
			candidateID: candidate.ID,
			command:     pipeline.Eval(redisCtx, autoCandidateCapacityCountLua, []string{key}, now.UnixMilli()),
		})
	}
	if len(pending) == 0 {
		return snapshots, nil
	}
	if _, err := pipeline.Exec(redisCtx); err != nil {
		return nil, err
	}
	for _, item := range pending {
		active, err := item.command.Int64()
		if err != nil {
			return nil, err
		}
		if active > math.MaxInt32 {
			return nil, errors.New("auto candidate capacity exceeds supported range")
		}
		snapshots[item.candidateID] = autoCandidateCapacitySnapshot{active: int32(active)}
	}
	return snapshots, nil
}
