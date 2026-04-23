package limiter

import (
	"context"
	"fmt"
	"strconv"
	"time"

	"github.com/redis/go-redis/v9"
)

// allowScript: sliding window log via sorted set.
// KEYS[1] = rl:<user>
// ARGV[1] = now (unix nanoseconds as string)
// ARGV[2] = window (nanoseconds as string)
// ARGV[3] = max (int as string)
// returns: {allowed(0|1), remaining, oldest_ts_or_0}
var allowScript = redis.NewScript(`
local key = KEYS[1]
local now = tonumber(ARGV[1])
local window = tonumber(ARGV[2])
local max = tonumber(ARGV[3])
local cutoff = now - window

redis.call('ZREMRANGEBYSCORE', key, 0, cutoff)
local count = redis.call('ZCARD', key)
if count >= max then
  local oldest = redis.call('ZRANGE', key, 0, 0, 'WITHSCORES')
  return {0, 0, oldest[2]}
end
redis.call('ZADD', key, now, now)
redis.call('PEXPIRE', key, math.ceil(window / 1000000))
return {1, max - count - 1, tostring(now)}
`)

var peekScript = redis.NewScript(`
local key = KEYS[1]
local now = tonumber(ARGV[1])
local window = tonumber(ARGV[2])
local max = tonumber(ARGV[3])
local cutoff = now - window

redis.call('ZREMRANGEBYSCORE', key, 0, cutoff)
local count = redis.call('ZCARD', key)
local oldest_ts = '0'
if count > 0 then
  local oldest = redis.call('ZRANGE', key, 0, 0, 'WITHSCORES')
  oldest_ts = oldest[2]
end
local rem = max - count
if rem < 0 then rem = 0 end
return {rem, oldest_ts}
`)

type Redis struct {
	client *redis.Client
	max    int
	window time.Duration
}

func NewRedis(client *redis.Client, max int, window time.Duration) *Redis {
	return &Redis{client: client, max: max, window: window}
}

func (r *Redis) Max() int { return r.max }

func (r *Redis) key(userID string) string { return "rl:" + userID }

func (r *Redis) Allow(ctx context.Context, userID string) (Decision, error) {
	now := time.Now().UnixNano()
	res, err := allowScript.Run(ctx, r.client, []string{r.key(userID)},
		now, r.window.Nanoseconds(), r.max).Result()
	if err != nil {
		return Decision{}, fmt.Errorf("redis allow: %w", err)
	}
	parts, ok := res.([]any)
	if !ok || len(parts) != 3 {
		return Decision{}, fmt.Errorf("redis allow: unexpected reply %v", res)
	}
	allowed, _ := parts[0].(int64)
	remaining, _ := parts[1].(int64)
	oldestStr, _ := parts[2].(string)
	oldest, _ := strconv.ParseInt(oldestStr, 10, 64)

	d := Decision{
		Allowed:   allowed == 1,
		Remaining: int(remaining),
	}
	if oldest > 0 {
		d.ResetAt = time.Unix(0, oldest+r.window.Nanoseconds())
	}
	if !d.Allowed && oldest > 0 {
		d.RetryAfter = time.Duration(oldest + r.window.Nanoseconds() - now)
	}
	return d, nil
}

func (r *Redis) Peek(ctx context.Context, userID string) (Decision, error) {
	now := time.Now().UnixNano()
	res, err := peekScript.Run(ctx, r.client, []string{r.key(userID)},
		now, r.window.Nanoseconds(), r.max).Result()
	if err != nil {
		return Decision{}, fmt.Errorf("redis peek: %w", err)
	}
	parts, ok := res.([]any)
	if !ok || len(parts) != 2 {
		return Decision{}, fmt.Errorf("redis peek: unexpected reply %v", res)
	}
	remaining, _ := parts[0].(int64)
	oldestStr, _ := parts[1].(string)
	oldest, _ := strconv.ParseInt(oldestStr, 10, 64)

	d := Decision{
		Allowed:   remaining > 0,
		Remaining: int(remaining),
	}
	if oldest > 0 {
		d.ResetAt = time.Unix(0, oldest+r.window.Nanoseconds())
	}
	return d, nil
}
