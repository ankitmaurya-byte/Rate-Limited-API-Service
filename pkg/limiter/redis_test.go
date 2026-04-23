package limiter

import (
	"context"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/redis/go-redis/v9"
	"github.com/stretchr/testify/require"
)

func newRedis(t *testing.T) *redis.Client {
	t.Helper()
	s := miniredis.RunT(t)
	return redis.NewClient(&redis.Options{Addr: s.Addr()})
}

func TestRedis_AllowsFirstN(t *testing.T) {
	cli := newRedis(t)
	lim := NewRedis(cli, 3, 100*time.Millisecond)
	ctx := context.Background()
	for i := 0; i < 3; i++ {
		d, err := lim.Allow(ctx, "u1")
		require.NoError(t, err)
		require.True(t, d.Allowed)
	}
	d, err := lim.Allow(ctx, "u1")
	require.NoError(t, err)
	require.False(t, d.Allowed)
	require.Greater(t, d.RetryAfter, time.Duration(0))
}

func TestRedis_UsersIsolated(t *testing.T) {
	cli := newRedis(t)
	lim := NewRedis(cli, 1, time.Minute)
	ctx := context.Background()
	d1, _ := lim.Allow(ctx, "u1")
	d2, _ := lim.Allow(ctx, "u2")
	require.True(t, d1.Allowed)
	require.True(t, d2.Allowed)
}

func TestRedis_Peek(t *testing.T) {
	cli := newRedis(t)
	lim := NewRedis(cli, 5, time.Minute)
	ctx := context.Background()
	_, _ = lim.Allow(ctx, "u1")
	_, _ = lim.Allow(ctx, "u1")
	d, err := lim.Peek(ctx, "u1")
	require.NoError(t, err)
	require.Equal(t, 3, d.Remaining)
}

func TestRedis_ConcurrentExactCount(t *testing.T) {
	cli := newRedis(t)
	const max = 5
	lim := NewRedis(cli, max, time.Minute)
	ctx := context.Background()

	var allowed atomic.Int64
	var wg sync.WaitGroup
	for i := 0; i < 100; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			d, err := lim.Allow(ctx, "u1")
			require.NoError(t, err)
			if d.Allowed {
				allowed.Add(1)
			}
		}()
	}
	wg.Wait()
	require.Equal(t, int64(max), allowed.Load())
}
