package stats

import (
	"context"
	"time"
)

// Snapshot is a read-only view of one user's counters.
type Snapshot struct {
	Allowed uint64
	Blocked uint64
	Total   uint64
	LastAt  time.Time
}

// Store records request outcomes and exposes counters.
type Store interface {
	RecordAllowed(ctx context.Context, userID string) error
	RecordBlocked(ctx context.Context, userID string) error
	Get(ctx context.Context, userID string) (Snapshot, error)
	All(ctx context.Context) (map[string]Snapshot, error)
}
