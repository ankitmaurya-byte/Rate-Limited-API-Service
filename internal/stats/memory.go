package stats

import (
	"context"
	"sync"
	"sync/atomic"
	"time"
)

type userStats struct {
	allowed atomic.Uint64
	blocked atomic.Uint64
	lastAt  atomic.Int64
}

func (u *userStats) snapshot() Snapshot {
	a := u.allowed.Load()
	b := u.blocked.Load()
	last := u.lastAt.Load()
	var t time.Time
	if last > 0 {
		t = time.Unix(0, last)
	}
	return Snapshot{Allowed: a, Blocked: b, Total: a + b, LastAt: t}
}

type Memory struct {
	users sync.Map // user_id -> *userStats
}

func NewMemory() *Memory { return &Memory{} }

func (m *Memory) get(userID string) *userStats {
	raw, _ := m.users.LoadOrStore(userID, &userStats{})
	return raw.(*userStats)
}

func (m *Memory) RecordAllowed(_ context.Context, userID string) error {
	u := m.get(userID)
	u.allowed.Add(1)
	u.lastAt.Store(time.Now().UnixNano())
	return nil
}

func (m *Memory) RecordBlocked(_ context.Context, userID string) error {
	u := m.get(userID)
	u.blocked.Add(1)
	u.lastAt.Store(time.Now().UnixNano())
	return nil
}

func (m *Memory) Get(_ context.Context, userID string) (Snapshot, error) {
	raw, ok := m.users.Load(userID)
	if !ok {
		return Snapshot{}, nil
	}
	return raw.(*userStats).snapshot(), nil
}

func (m *Memory) All(_ context.Context) (map[string]Snapshot, error) {
	out := make(map[string]Snapshot)
	m.users.Range(func(k, v any) bool {
		out[k.(string)] = v.(*userStats).snapshot()
		return true
	})
	return out, nil
}
