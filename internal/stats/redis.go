package stats

import (
	"context"
	"fmt"
	"strconv"
	"time"

	"github.com/redis/go-redis/v9"
)

type Redis struct {
	client *redis.Client
}

func NewRedis(client *redis.Client) *Redis { return &Redis{client: client} }

const (
	allowedField = "allowed"
	blockedField = "blocked"
	lastField    = "last"
	indexKey     = "stats:index"
)

func userKey(uid string) string { return "stats:user:" + uid }

func (r *Redis) record(ctx context.Context, uid, field string) error {
	pipe := r.client.TxPipeline()
	pipe.HIncrBy(ctx, userKey(uid), field, 1)
	pipe.HSet(ctx, userKey(uid), lastField, time.Now().UnixNano())
	pipe.SAdd(ctx, indexKey, uid)
	_, err := pipe.Exec(ctx)
	if err != nil {
		return fmt.Errorf("redis stats record: %w", err)
	}
	return nil
}

func (r *Redis) RecordAllowed(ctx context.Context, uid string) error {
	return r.record(ctx, uid, allowedField)
}

func (r *Redis) RecordBlocked(ctx context.Context, uid string) error {
	return r.record(ctx, uid, blockedField)
}

func (r *Redis) Get(ctx context.Context, uid string) (Snapshot, error) {
	vals, err := r.client.HGetAll(ctx, userKey(uid)).Result()
	if err != nil {
		return Snapshot{}, fmt.Errorf("redis stats get: %w", err)
	}
	if len(vals) == 0 {
		return Snapshot{}, nil
	}
	return toSnapshot(vals), nil
}

func (r *Redis) All(ctx context.Context) (map[string]Snapshot, error) {
	uids, err := r.client.SMembers(ctx, indexKey).Result()
	if err != nil {
		return nil, fmt.Errorf("redis stats all: %w", err)
	}
	out := make(map[string]Snapshot, len(uids))
	for _, u := range uids {
		s, err := r.Get(ctx, u)
		if err != nil {
			return nil, err
		}
		out[u] = s
	}
	return out, nil
}

func toSnapshot(h map[string]string) Snapshot {
	a, _ := strconv.ParseUint(h[allowedField], 10, 64)
	b, _ := strconv.ParseUint(h[blockedField], 10, 64)
	last, _ := strconv.ParseInt(h[lastField], 10, 64)
	s := Snapshot{Allowed: a, Blocked: b, Total: a + b}
	if last > 0 {
		s.LastAt = time.Unix(0, last)
	}
	return s
}
