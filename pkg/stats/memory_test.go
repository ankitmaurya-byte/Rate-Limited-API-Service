package stats

import (
	"context"
	"sync"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestMemory_RecordAndGet(t *testing.T) {
	s := NewMemory()
	ctx := context.Background()

	require.NoError(t, s.RecordAllowed(ctx, "u1"))
	require.NoError(t, s.RecordAllowed(ctx, "u1"))
	require.NoError(t, s.RecordBlocked(ctx, "u1"))

	snap, err := s.Get(ctx, "u1")
	require.NoError(t, err)
	require.Equal(t, uint64(2), snap.Allowed)
	require.Equal(t, uint64(1), snap.Blocked)
	require.Equal(t, uint64(3), snap.Total)
	require.False(t, snap.LastAt.IsZero())
}

func TestMemory_GetUnknownUser(t *testing.T) {
	s := NewMemory()
	snap, err := s.Get(context.Background(), "ghost")
	require.NoError(t, err)
	require.Zero(t, snap.Total)
}

func TestMemory_All(t *testing.T) {
	s := NewMemory()
	ctx := context.Background()
	_ = s.RecordAllowed(ctx, "u1")
	_ = s.RecordBlocked(ctx, "u2")

	all, err := s.All(ctx)
	require.NoError(t, err)
	require.Len(t, all, 2)
	require.Equal(t, uint64(1), all["u1"].Allowed)
	require.Equal(t, uint64(1), all["u2"].Blocked)
}

func TestMemory_Concurrent(t *testing.T) {
	s := NewMemory()
	ctx := context.Background()
	var wg sync.WaitGroup
	for i := 0; i < 1000; i++ {
		wg.Add(2)
		go func() { defer wg.Done(); _ = s.RecordAllowed(ctx, "u1") }()
		go func() { defer wg.Done(); _ = s.RecordBlocked(ctx, "u1") }()
	}
	wg.Wait()

	snap, _ := s.Get(ctx, "u1")
	require.Equal(t, uint64(1000), snap.Allowed)
	require.Equal(t, uint64(1000), snap.Blocked)
}
