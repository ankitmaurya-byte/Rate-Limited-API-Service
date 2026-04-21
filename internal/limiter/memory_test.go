package limiter

import (
	"context"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestMemory_AllowsFirstN(t *testing.T) {
	lim := NewMemory(3, 100*time.Millisecond, 0, 0)
	ctx := context.Background()
	for i := 0; i < 3; i++ {
		d, err := lim.Allow(ctx, "u1")
		require.NoError(t, err)
		require.True(t, d.Allowed, "i=%d", i)
		require.Equal(t, 3-i-1, d.Remaining)
	}
}

func TestMemory_BlocksAfterMax(t *testing.T) {
	lim := NewMemory(2, time.Minute, 0, 0)
	ctx := context.Background()
	_, _ = lim.Allow(ctx, "u1")
	_, _ = lim.Allow(ctx, "u1")

	d, err := lim.Allow(ctx, "u1")
	require.NoError(t, err)
	require.False(t, d.Allowed)
	require.Equal(t, 0, d.Remaining)
	require.Greater(t, d.RetryAfter, time.Duration(0))
	require.LessOrEqual(t, d.RetryAfter, time.Minute)
}

func TestMemory_WindowSlideAllowsAgain(t *testing.T) {
	lim := NewMemory(2, 50*time.Millisecond, 0, 0)
	ctx := context.Background()
	_, _ = lim.Allow(ctx, "u1")
	_, _ = lim.Allow(ctx, "u1")

	d, _ := lim.Allow(ctx, "u1")
	require.False(t, d.Allowed)

	time.Sleep(60 * time.Millisecond)
	d, err := lim.Allow(ctx, "u1")
	require.NoError(t, err)
	require.True(t, d.Allowed)
}

func TestMemory_UsersIsolated(t *testing.T) {
	lim := NewMemory(1, time.Minute, 0, 0)
	ctx := context.Background()

	d, _ := lim.Allow(ctx, "u1")
	require.True(t, d.Allowed)

	d, _ = lim.Allow(ctx, "u2")
	require.True(t, d.Allowed)
}

func TestMemory_Peek(t *testing.T) {
	lim := NewMemory(5, time.Minute, 0, 0)
	ctx := context.Background()

	d, err := lim.Peek(ctx, "u1")
	require.NoError(t, err)
	require.True(t, d.Allowed)
	require.Equal(t, 5, d.Remaining)

	_, _ = lim.Allow(ctx, "u1")

	d, _ = lim.Peek(ctx, "u1")
	require.Equal(t, 4, d.Remaining)
}

// Exactly `max` allowed under parallel hammering.
func TestMemory_ConcurrentExactCount(t *testing.T) {
	const max = 5
	lim := NewMemory(max, time.Minute, 0, 0)
	ctx := context.Background()

	var allowed atomic.Int64
	var wg sync.WaitGroup
	for i := 0; i < 200; i++ {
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
