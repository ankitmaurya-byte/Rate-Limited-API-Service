package stats

import (
	"context"
	"sync"
	"testing"

	"github.com/alicebob/miniredis/v2"
	"github.com/redis/go-redis/v9"
	"github.com/stretchr/testify/require"
)

func newRedisStats(t *testing.T) (*Redis, *miniredis.Miniredis) {
	t.Helper()
	s := miniredis.RunT(t)
	cli := redis.NewClient(&redis.Options{Addr: s.Addr()})
	return NewRedis(cli), s
}

func TestRedisStats_RecordAndGet(t *testing.T) {
	s, _ := newRedisStats(t)
	ctx := context.Background()
	require.NoError(t, s.RecordAllowed(ctx, "u1"))
	require.NoError(t, s.RecordAllowed(ctx, "u1"))
	require.NoError(t, s.RecordBlocked(ctx, "u1"))

	snap, err := s.Get(ctx, "u1")
	require.NoError(t, err)
	require.Equal(t, uint64(2), snap.Allowed)
	require.Equal(t, uint64(1), snap.Blocked)
	require.Equal(t, uint64(3), snap.Total)
}

func TestRedisStats_All(t *testing.T) {
	s, _ := newRedisStats(t)
	ctx := context.Background()
	_ = s.RecordAllowed(ctx, "u1")
	_ = s.RecordBlocked(ctx, "u2")

	all, err := s.All(ctx)
	require.NoError(t, err)
	require.Equal(t, uint64(1), all["u1"].Allowed)
	require.Equal(t, uint64(1), all["u2"].Blocked)
}

func TestRedisStats_Concurrent(t *testing.T) {
	s, _ := newRedisStats(t)
	ctx := context.Background()
	var wg sync.WaitGroup
	for i := 0; i < 500; i++ {
		wg.Add(1)
		go func() { defer wg.Done(); _ = s.RecordAllowed(ctx, "u1") }()
	}
	wg.Wait()
	snap, _ := s.Get(ctx, "u1")
	require.Equal(t, uint64(500), snap.Allowed)
}
