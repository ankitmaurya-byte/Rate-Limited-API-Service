package limiter

import (
	"context"
	"sort"
	"sync"
	"time"
)

type userBucket struct {
	mu    sync.Mutex
	times []int64 // unix nano, ascending
	last  int64   // unix nano of most-recent activity (for GC)
}

type Memory struct {
	buckets    sync.Map // user_id -> *userBucket
	max        int
	window     time.Duration
	gcInterval time.Duration
	idleTTL    time.Duration

	stopGC chan struct{}
	once   sync.Once
}

// NewMemory creates an in-memory sliding-window limiter.
// gcInterval/idleTTL = 0 disables GC (tests).
func NewMemory(max int, window, gcInterval, idleTTL time.Duration) *Memory {
	m := &Memory{
		max:        max,
		window:     window,
		gcInterval: gcInterval,
		idleTTL:    idleTTL,
		stopGC:     make(chan struct{}),
	}
	if gcInterval > 0 && idleTTL > 0 {
		go m.gcLoop()
	}
	return m
}

func (m *Memory) bucket(userID string) *userBucket {
	raw, _ := m.buckets.LoadOrStore(userID, &userBucket{})
	return raw.(*userBucket)
}

func (m *Memory) Allow(_ context.Context, userID string) (Decision, error) {
	b := m.bucket(userID)
	b.mu.Lock()
	defer b.mu.Unlock()

	now := time.Now().UnixNano()
	b.last = now
	cutoff := now - m.window.Nanoseconds()

	i := sort.Search(len(b.times), func(i int) bool { return b.times[i] > cutoff })
	b.times = b.times[i:]

	if len(b.times) >= m.max {
		retry := time.Duration(b.times[0] + m.window.Nanoseconds() - now)
		return Decision{
			Allowed:    false,
			Remaining:  0,
			RetryAfter: retry,
			ResetAt:    time.Unix(0, b.times[0]+m.window.Nanoseconds()),
		}, nil
	}

	b.times = append(b.times, now)
	return Decision{
		Allowed:   true,
		Remaining: m.max - len(b.times),
		ResetAt:   time.Unix(0, b.times[0]+m.window.Nanoseconds()),
	}, nil
}

func (m *Memory) Peek(_ context.Context, userID string) (Decision, error) {
	raw, ok := m.buckets.Load(userID)
	if !ok {
		return Decision{Allowed: true, Remaining: m.max}, nil
	}
	b := raw.(*userBucket)
	b.mu.Lock()
	defer b.mu.Unlock()

	now := time.Now().UnixNano()
	cutoff := now - m.window.Nanoseconds()
	i := sort.Search(len(b.times), func(i int) bool { return b.times[i] > cutoff })
	active := b.times[i:]

	rem := m.max - len(active)
	if rem < 0 {
		rem = 0
	}
	var resetAt time.Time
	if len(active) > 0 {
		resetAt = time.Unix(0, active[0]+m.window.Nanoseconds())
	}
	return Decision{
		Allowed:   rem > 0,
		Remaining: rem,
		ResetAt:   resetAt,
	}, nil
}

// Close stops the GC goroutine.
func (m *Memory) Close() {
	m.once.Do(func() { close(m.stopGC) })
}

func (m *Memory) gcLoop() {
	t := time.NewTicker(m.gcInterval)
	defer t.Stop()
	for {
		select {
		case <-m.stopGC:
			return
		case <-t.C:
			m.sweep()
		}
	}
}

func (m *Memory) sweep() {
	cutoff := time.Now().Add(-m.idleTTL).UnixNano()
	m.buckets.Range(func(k, v any) bool {
		b := v.(*userBucket)
		b.mu.Lock()
		idle := b.last < cutoff && len(b.times) == 0
		b.mu.Unlock()
		if idle {
			m.buckets.Delete(k)
		}
		return true
	})
}

// Max returns the configured request limit per window.
func (m *Memory) Max() int { return m.max }
