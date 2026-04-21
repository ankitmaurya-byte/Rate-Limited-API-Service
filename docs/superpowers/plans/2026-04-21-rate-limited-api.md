# Rate-Limited API Service Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Build a Go + Gin HTTP service with `POST /request` (rate-limited to 5/min per user via sliding-window log) and `GET /stats`, with swappable in-memory and Redis backends, correct under parallel calls.

**Architecture:** Interface-driven; `RateLimiter` and `Stats` each have memory and Redis implementations. `main.go` selects backend from env. Per-user mutex ensures limiter decisions are atomic. Atomic counters for stats.

**Tech Stack:** Go 1.22, Gin, `sync.Map`, `sync/atomic`, `github.com/redis/go-redis/v9`, `github.com/alicebob/miniredis/v2` (tests), `testify`.

**Spec:** `docs/superpowers/specs/2026-04-21-rate-limited-api-design.md`

**Module path:** `ratelimit-api`

---

## File Structure

```
go.mod
go.sum
cmd/server/main.go                         # wires config → backends → router
internal/config/config.go                  # env → Config struct
internal/config/config_test.go
internal/limiter/limiter.go                # interface + Decision type
internal/limiter/memory.go                 # in-memory sliding window log
internal/limiter/memory_test.go
internal/limiter/redis.go                  # Redis ZSET + Lua
internal/limiter/redis_test.go
internal/stats/stats.go                    # interface + Snapshot type
internal/stats/memory.go                   # sync.Map + atomics
internal/stats/memory_test.go
internal/stats/redis.go
internal/stats/redis_test.go
internal/middleware/ratelimit.go           # gin middleware
internal/middleware/ratelimit_test.go
internal/handlers/request.go               # POST /request
internal/handlers/request_test.go
internal/handlers/stats.go                 # GET /stats
internal/handlers/stats_test.go
internal/router/router.go                  # builds *gin.Engine from deps
test/concurrency_test.go                   # black-box hammer test
README.md
```

---

## Task 1: Init module + deps

**Files:**
- Create: `go.mod`
- Create: `.gitignore`

- [ ] **Step 1: Init git + go module**

```bash
git init
go mod init ratelimit-api
```

- [ ] **Step 2: Add dependencies**

```bash
go get github.com/gin-gonic/gin@latest
go get github.com/redis/go-redis/v9@latest
go get github.com/stretchr/testify@latest
go get github.com/alicebob/miniredis/v2@latest
```

- [ ] **Step 3: Create `.gitignore`**

```
/bin/
/dist/
*.test
*.out
.env
.idea/
.vscode/
```

- [ ] **Step 4: Commit**

```bash
git add go.mod go.sum .gitignore
git commit -m "chore: init go module with gin, redis, testify"
```

---

## Task 2: Config package (TDD)

**Files:**
- Create: `internal/config/config.go`
- Test: `internal/config/config_test.go`

- [ ] **Step 1: Write failing test**

Create `internal/config/config_test.go`:

```go
package config

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestLoadDefaults(t *testing.T) {
	t.Setenv("PORT", "")
	t.Setenv("BACKEND", "")
	t.Setenv("RATE_LIMIT_MAX", "")
	t.Setenv("RATE_LIMIT_WINDOW", "")
	t.Setenv("REDIS_URL", "")

	cfg, err := Load()
	require.NoError(t, err)
	require.Equal(t, "8080", cfg.Port)
	require.Equal(t, "memory", cfg.Backend)
	require.Equal(t, 5, cfg.RateLimitMax)
	require.Equal(t, time.Minute, cfg.RateLimitWindow)
	require.Equal(t, 5*time.Minute, cfg.GCInterval)
	require.Equal(t, time.Hour, cfg.IdleTTL)
}

func TestLoadOverrides(t *testing.T) {
	t.Setenv("PORT", "9090")
	t.Setenv("BACKEND", "redis")
	t.Setenv("RATE_LIMIT_MAX", "10")
	t.Setenv("RATE_LIMIT_WINDOW", "30s")
	t.Setenv("REDIS_URL", "redis://localhost:6379/0")

	cfg, err := Load()
	require.NoError(t, err)
	require.Equal(t, "9090", cfg.Port)
	require.Equal(t, "redis", cfg.Backend)
	require.Equal(t, 10, cfg.RateLimitMax)
	require.Equal(t, 30*time.Second, cfg.RateLimitWindow)
	require.Equal(t, "redis://localhost:6379/0", cfg.RedisURL)
}

func TestLoadRedisBackendRequiresURL(t *testing.T) {
	t.Setenv("BACKEND", "redis")
	t.Setenv("REDIS_URL", "")

	_, err := Load()
	require.Error(t, err)
	require.Contains(t, err.Error(), "REDIS_URL")
}

func TestLoadInvalidBackend(t *testing.T) {
	t.Setenv("BACKEND", "bogus")
	_, err := Load()
	require.Error(t, err)
}
```

- [ ] **Step 2: Verify tests fail**

Run: `go test ./internal/config/...`
Expected: FAIL (package has no source files or `Load` undefined)

- [ ] **Step 3: Implement config**

Create `internal/config/config.go`:

```go
package config

import (
	"fmt"
	"os"
	"strconv"
	"time"
)

type Config struct {
	Port            string
	Backend         string // "memory" | "redis"
	RateLimitMax    int
	RateLimitWindow time.Duration
	RedisURL        string
	GCInterval      time.Duration
	IdleTTL         time.Duration
}

func Load() (Config, error) {
	cfg := Config{
		Port:            getEnv("PORT", "8080"),
		Backend:         getEnv("BACKEND", "memory"),
		RedisURL:        os.Getenv("REDIS_URL"),
		GCInterval:      5 * time.Minute,
		IdleTTL:         time.Hour,
		RateLimitMax:    5,
		RateLimitWindow: time.Minute,
	}

	if v := os.Getenv("RATE_LIMIT_MAX"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 1 {
			return Config{}, fmt.Errorf("invalid RATE_LIMIT_MAX: %q", v)
		}
		cfg.RateLimitMax = n
	}
	if v := os.Getenv("RATE_LIMIT_WINDOW"); v != "" {
		d, err := time.ParseDuration(v)
		if err != nil || d <= 0 {
			return Config{}, fmt.Errorf("invalid RATE_LIMIT_WINDOW: %q", v)
		}
		cfg.RateLimitWindow = d
	}

	switch cfg.Backend {
	case "memory":
	case "redis":
		if cfg.RedisURL == "" {
			return Config{}, fmt.Errorf("REDIS_URL required when BACKEND=redis")
		}
	default:
		return Config{}, fmt.Errorf("invalid BACKEND: %q (want memory|redis)", cfg.Backend)
	}

	return cfg, nil
}

func getEnv(key, def string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return def
}
```

- [ ] **Step 4: Verify tests pass**

Run: `go test -race ./internal/config/...`
Expected: PASS

- [ ] **Step 5: Commit**

```bash
git add internal/config/
git commit -m "feat(config): env-driven config with validation"
```

---

## Task 3: Limiter interface + Decision type

**Files:**
- Create: `internal/limiter/limiter.go`

- [ ] **Step 1: Create interface file**

Create `internal/limiter/limiter.go`:

```go
package limiter

import (
	"context"
	"time"
)

// Decision is the result of an Allow call.
type Decision struct {
	Allowed    bool
	Remaining  int           // requests left in current window (0 if denied)
	RetryAfter time.Duration // >0 only when Allowed == false
	ResetAt    time.Time     // when the oldest counted request falls out of the window
}

// RateLimiter enforces a per-user request quota over a sliding window.
type RateLimiter interface {
	// Allow atomically checks and records a request for userID.
	Allow(ctx context.Context, userID string) (Decision, error)

	// Peek returns the current window state without recording a request.
	Peek(ctx context.Context, userID string) (Decision, error)
}
```

- [ ] **Step 2: Verify it compiles**

Run: `go build ./internal/limiter/...`
Expected: no output, exit 0

- [ ] **Step 3: Commit**

```bash
git add internal/limiter/limiter.go
git commit -m "feat(limiter): define RateLimiter interface + Decision"
```

---

## Task 4: In-memory sliding-window-log limiter (TDD)

**Files:**
- Create: `internal/limiter/memory.go`
- Test: `internal/limiter/memory_test.go`

- [ ] **Step 1: Write failing tests**

Create `internal/limiter/memory_test.go`:

```go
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
```

- [ ] **Step 2: Verify tests fail**

Run: `go test ./internal/limiter/... -run Memory`
Expected: FAIL (`NewMemory` undefined)

- [ ] **Step 3: Implement memory limiter**

Create `internal/limiter/memory.go`:

```go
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
```

- [ ] **Step 4: Verify tests pass with race detector**

Run: `go test -race ./internal/limiter/... -run Memory -count=3`
Expected: PASS (all 6 tests, 3 runs each)

- [ ] **Step 5: Commit**

```bash
git add internal/limiter/
git commit -m "feat(limiter): in-memory sliding-window log with per-user mutex"
```

---

## Task 5: Stats interface + memory impl (TDD)

**Files:**
- Create: `internal/stats/stats.go`
- Create: `internal/stats/memory.go`
- Test: `internal/stats/memory_test.go`

- [ ] **Step 1: Write failing tests**

Create `internal/stats/memory_test.go`:

```go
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
```

- [ ] **Step 2: Verify tests fail**

Run: `go test ./internal/stats/...`
Expected: FAIL (package missing)

- [ ] **Step 3: Implement interface**

Create `internal/stats/stats.go`:

```go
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
```

- [ ] **Step 4: Implement memory store**

Create `internal/stats/memory.go`:

```go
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
```

- [ ] **Step 5: Verify tests pass**

Run: `go test -race ./internal/stats/...`
Expected: PASS

- [ ] **Step 6: Commit**

```bash
git add internal/stats/
git commit -m "feat(stats): in-memory counter store with atomic ops"
```

---

## Task 6: Rate-limit middleware (TDD)

**Files:**
- Create: `internal/middleware/ratelimit.go`
- Test: `internal/middleware/ratelimit_test.go`

- [ ] **Step 1: Write failing tests**

Create `internal/middleware/ratelimit_test.go`:

```go
package middleware

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"

	"ratelimit-api/internal/limiter"
	"ratelimit-api/internal/stats"
)

func setup(max int, window time.Duration) (*gin.Engine, *limiter.Memory, *stats.Memory) {
	gin.SetMode(gin.TestMode)
	lim := limiter.NewMemory(max, window, 0, 0)
	st := stats.NewMemory()
	r := gin.New()
	r.POST("/request", RateLimit(lim, st), func(c *gin.Context) {
		c.JSON(http.StatusOK, gin.H{"status": "ok"})
	})
	return r, lim, st
}

type reqBody struct {
	UserID  string `json:"user_id"`
	Payload any    `json:"payload"`
}

func post(t *testing.T, r *gin.Engine, body any) *httptest.ResponseRecorder {
	t.Helper()
	buf, err := json.Marshal(body)
	require.NoError(t, err)
	req := httptest.NewRequest(http.MethodPost, "/request", bytes.NewReader(buf))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	return w
}

func TestMiddleware_Allows(t *testing.T) {
	r, _, st := setup(2, time.Minute)
	w := post(t, r, reqBody{UserID: "u1", Payload: "hi"})
	require.Equal(t, http.StatusOK, w.Code)
	require.Equal(t, "2", w.Header().Get("X-RateLimit-Limit"))
	require.Equal(t, "1", w.Header().Get("X-RateLimit-Remaining"))

	snap, _ := st.Get(context.Background(), "u1")
	require.Equal(t, uint64(1), snap.Allowed)
}

func TestMiddleware_BlocksPastLimit(t *testing.T) {
	r, _, st := setup(1, time.Minute)
	w1 := post(t, r, reqBody{UserID: "u1"})
	require.Equal(t, http.StatusOK, w1.Code)

	w2 := post(t, r, reqBody{UserID: "u1"})
	require.Equal(t, http.StatusTooManyRequests, w2.Code)
	require.NotEmpty(t, w2.Header().Get("Retry-After"))
	require.Equal(t, "0", w2.Header().Get("X-RateLimit-Remaining"))

	ra, err := strconv.Atoi(w2.Header().Get("Retry-After"))
	require.NoError(t, err)
	require.GreaterOrEqual(t, ra, 1)

	var body map[string]any
	require.NoError(t, json.Unmarshal(w2.Body.Bytes(), &body))
	require.Equal(t, "rate_limit_exceeded", body["error"])
	require.NotNil(t, body["retry_after_ms"])

	snap, _ := st.Get(context.Background(), "u1")
	require.Equal(t, uint64(1), snap.Allowed)
	require.Equal(t, uint64(1), snap.Blocked)
}

func TestMiddleware_MissingUserID(t *testing.T) {
	r, _, _ := setup(5, time.Minute)
	w := post(t, r, reqBody{UserID: "", Payload: "x"})
	require.Equal(t, http.StatusBadRequest, w.Code)
}

func TestMiddleware_InvalidJSON(t *testing.T) {
	r, _, _ := setup(5, time.Minute)
	req := httptest.NewRequest(http.MethodPost, "/request", bytes.NewReader([]byte("{not json")))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	require.Equal(t, http.StatusBadRequest, w.Code)
}
```

- [ ] **Step 2: Verify tests fail**

Run: `go test ./internal/middleware/...`
Expected: FAIL (`RateLimit` undefined)

- [ ] **Step 3: Implement middleware**

Create `internal/middleware/ratelimit.go`:

```go
package middleware

import (
	"bytes"
	"encoding/json"
	"io"
	"math"
	"net/http"
	"strconv"

	"github.com/gin-gonic/gin"

	"ratelimit-api/internal/limiter"
	"ratelimit-api/internal/stats"
)

type requestBody struct {
	UserID  string          `json:"user_id"`
	Payload json.RawMessage `json:"payload"`
}

const ctxKeyBody = "rl.body"

// RateLimit validates the request body, calls the limiter, records stats,
// and either short-circuits with 429/400 or passes through with rate-limit headers.
func RateLimit(lim limiter.RateLimiter, st stats.Store) gin.HandlerFunc {
	return func(c *gin.Context) {
		raw, err := io.ReadAll(c.Request.Body)
		if err != nil {
			c.AbortWithStatusJSON(http.StatusBadRequest, gin.H{"error": "read_body_failed"})
			return
		}
		c.Request.Body = io.NopCloser(bytes.NewReader(raw))

		var body requestBody
		if err := json.Unmarshal(raw, &body); err != nil {
			c.AbortWithStatusJSON(http.StatusBadRequest, gin.H{"error": "invalid_json"})
			return
		}
		if body.UserID == "" {
			c.AbortWithStatusJSON(http.StatusBadRequest, gin.H{"error": "user_id required"})
			return
		}
		c.Set(ctxKeyBody, body)

		d, err := lim.Allow(c.Request.Context(), body.UserID)
		if err != nil {
			c.AbortWithStatusJSON(http.StatusServiceUnavailable, gin.H{"error": "backend_unavailable"})
			return
		}

		c.Header("X-RateLimit-Limit", strconv.Itoa(limitFromMax(lim)))
		c.Header("X-RateLimit-Remaining", strconv.Itoa(d.Remaining))
		if !d.ResetAt.IsZero() {
			c.Header("X-RateLimit-Reset", strconv.FormatInt(d.ResetAt.Unix(), 10))
		}

		if !d.Allowed {
			retrySec := int(math.Ceil(d.RetryAfter.Seconds()))
			if retrySec < 1 {
				retrySec = 1
			}
			c.Header("Retry-After", strconv.Itoa(retrySec))
			_ = st.RecordBlocked(c.Request.Context(), body.UserID)
			c.AbortWithStatusJSON(http.StatusTooManyRequests, gin.H{
				"error":          "rate_limit_exceeded",
				"retry_after_ms": d.RetryAfter.Milliseconds(),
			})
			return
		}

		_ = st.RecordAllowed(c.Request.Context(), body.UserID)
		c.Next()
	}
}

// limitFromMax is used only for the X-RateLimit-Limit header.
// The middleware doesn't know `max` directly; we expose it via interface assertion.
func limitFromMax(lim limiter.RateLimiter) int {
	type maxer interface{ Max() int }
	if m, ok := lim.(maxer); ok {
		return m.Max()
	}
	return 0
}
```

- [ ] **Step 4: Expose `Max()` on memory limiter**

Append to `internal/limiter/memory.go`:

```go
// Max returns the configured request limit per window.
func (m *Memory) Max() int { return m.max }
```

- [ ] **Step 5: Verify tests pass**

Run: `go test -race ./internal/middleware/...`
Expected: PASS

- [ ] **Step 6: Commit**

```bash
git add internal/middleware/ internal/limiter/memory.go
git commit -m "feat(middleware): rate-limit gin middleware with headers + stats hooks"
```

---

## Task 7: POST /request handler (TDD)

**Files:**
- Create: `internal/handlers/request.go`
- Test: `internal/handlers/request_test.go`

- [ ] **Step 1: Write failing test**

Create `internal/handlers/request_test.go`:

```go
package handlers

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"

	"ratelimit-api/internal/limiter"
	"ratelimit-api/internal/middleware"
	"ratelimit-api/internal/stats"
)

func TestPostRequest_OK(t *testing.T) {
	gin.SetMode(gin.TestMode)
	r := gin.New()
	lim := limiter.NewMemory(5, time.Minute, 0, 0)
	st := stats.NewMemory()
	r.POST("/request", middleware.RateLimit(lim, st), PostRequest())

	body, _ := json.Marshal(map[string]any{"user_id": "u1", "payload": map[string]int{"x": 1}})
	req := httptest.NewRequest(http.MethodPost, "/request", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)

	require.Equal(t, http.StatusOK, w.Code)
	var resp map[string]string
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &resp))
	require.Equal(t, "ok", resp["status"])
}
```

- [ ] **Step 2: Verify test fails**

Run: `go test ./internal/handlers/... -run PostRequest`
Expected: FAIL (package/function missing)

- [ ] **Step 3: Implement handler**

Create `internal/handlers/request.go`:

```go
package handlers

import (
	"net/http"

	"github.com/gin-gonic/gin"
)

// PostRequest acks a rate-limit-passed request.
// Rate limiting and body validation are done by middleware before this runs.
func PostRequest() gin.HandlerFunc {
	return func(c *gin.Context) {
		c.JSON(http.StatusOK, gin.H{"status": "ok"})
	}
}
```

- [ ] **Step 4: Verify test passes**

Run: `go test -race ./internal/handlers/... -run PostRequest`
Expected: PASS

- [ ] **Step 5: Commit**

```bash
git add internal/handlers/request.go internal/handlers/request_test.go
git commit -m "feat(handlers): POST /request ack handler"
```

---

## Task 8: GET /stats handler (TDD)

**Files:**
- Create: `internal/handlers/stats.go`
- Test: `internal/handlers/stats_test.go`

- [ ] **Step 1: Write failing tests**

Create `internal/handlers/stats_test.go`:

```go
package handlers

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"

	"ratelimit-api/internal/limiter"
	"ratelimit-api/internal/stats"
)

func statsRouter(t *testing.T) (*gin.Engine, *limiter.Memory, *stats.Memory) {
	gin.SetMode(gin.TestMode)
	lim := limiter.NewMemory(5, time.Minute, 0, 0)
	st := stats.NewMemory()
	r := gin.New()
	r.GET("/stats", GetStats(lim, st))
	return r, lim, st
}

func TestGetStats_AllUsers(t *testing.T) {
	r, _, st := statsRouter(t)
	ctx := context.Background()
	_ = st.RecordAllowed(ctx, "u1")
	_ = st.RecordAllowed(ctx, "u1")
	_ = st.RecordBlocked(ctx, "u2")

	req := httptest.NewRequest(http.MethodGet, "/stats", nil)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)

	require.Equal(t, http.StatusOK, w.Code)
	var body struct {
		Users map[string]struct {
			Total, Allowed, Blocked uint64
		} `json:"users"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &body))
	require.Equal(t, uint64(2), body.Users["u1"].Allowed)
	require.Equal(t, uint64(2), body.Users["u1"].Total)
	require.Equal(t, uint64(1), body.Users["u2"].Blocked)
}

func TestGetStats_SingleUser(t *testing.T) {
	r, lim, st := statsRouter(t)
	ctx := context.Background()
	_, _ = lim.Allow(ctx, "u1")
	_ = st.RecordAllowed(ctx, "u1")

	req := httptest.NewRequest(http.MethodGet, "/stats?user_id=u1", nil)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)

	require.Equal(t, http.StatusOK, w.Code)
	var body map[string]any
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &body))
	require.Equal(t, "u1", body["user_id"])
	require.EqualValues(t, 1, body["allowed"])
	require.EqualValues(t, 4, body["remaining"])
	require.NotEmpty(t, body["reset_at"])
}

func TestGetStats_SingleUnknownUser(t *testing.T) {
	r, _, _ := statsRouter(t)
	req := httptest.NewRequest(http.MethodGet, "/stats?user_id=ghost", nil)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	require.Equal(t, http.StatusOK, w.Code)
	var body map[string]any
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &body))
	require.EqualValues(t, 0, body["total"])
	require.EqualValues(t, 5, body["remaining"])
}
```

- [ ] **Step 2: Verify tests fail**

Run: `go test ./internal/handlers/... -run Stats`
Expected: FAIL (`GetStats` undefined)

- [ ] **Step 3: Implement handler**

Create `internal/handlers/stats.go`:

```go
package handlers

import (
	"net/http"
	"time"

	"github.com/gin-gonic/gin"

	"ratelimit-api/internal/limiter"
	"ratelimit-api/internal/stats"
)

type userStatsResponse struct {
	UserID        string    `json:"user_id"`
	Total         uint64    `json:"total"`
	Allowed       uint64    `json:"allowed"`
	Blocked       uint64    `json:"blocked"`
	Remaining     int       `json:"remaining"`
	ResetAt       time.Time `json:"reset_at,omitempty"`
	LastRequestAt time.Time `json:"last_request_at,omitempty"`
}

func GetStats(lim limiter.RateLimiter, st stats.Store) gin.HandlerFunc {
	return func(c *gin.Context) {
		ctx := c.Request.Context()

		if uid := c.Query("user_id"); uid != "" {
			snap, err := st.Get(ctx, uid)
			if err != nil {
				c.JSON(http.StatusServiceUnavailable, gin.H{"error": "backend_unavailable"})
				return
			}
			peek, err := lim.Peek(ctx, uid)
			if err != nil {
				c.JSON(http.StatusServiceUnavailable, gin.H{"error": "backend_unavailable"})
				return
			}
			c.JSON(http.StatusOK, userStatsResponse{
				UserID:        uid,
				Total:         snap.Total,
				Allowed:       snap.Allowed,
				Blocked:       snap.Blocked,
				Remaining:     peek.Remaining,
				ResetAt:       peek.ResetAt,
				LastRequestAt: snap.LastAt,
			})
			return
		}

		all, err := st.All(ctx)
		if err != nil {
			c.JSON(http.StatusServiceUnavailable, gin.H{"error": "backend_unavailable"})
			return
		}
		out := make(map[string]gin.H, len(all))
		for u, s := range all {
			out[u] = gin.H{"total": s.Total, "allowed": s.Allowed, "blocked": s.Blocked}
		}
		c.JSON(http.StatusOK, gin.H{"users": out})
	}
}
```

- [ ] **Step 4: Verify tests pass**

Run: `go test -race ./internal/handlers/...`
Expected: PASS

- [ ] **Step 5: Commit**

```bash
git add internal/handlers/stats.go internal/handlers/stats_test.go
git commit -m "feat(handlers): GET /stats (summary + per-user detail)"
```

---

## Task 9: Router + main.go wiring

**Files:**
- Create: `internal/router/router.go`
- Create: `cmd/server/main.go`

- [ ] **Step 1: Create router builder**

Create `internal/router/router.go`:

```go
package router

import (
	"github.com/gin-gonic/gin"

	"ratelimit-api/internal/handlers"
	"ratelimit-api/internal/limiter"
	"ratelimit-api/internal/middleware"
	"ratelimit-api/internal/stats"
)

func New(lim limiter.RateLimiter, st stats.Store) *gin.Engine {
	r := gin.New()
	r.Use(gin.Recovery())
	r.POST("/request", middleware.RateLimit(lim, st), handlers.PostRequest())
	r.GET("/stats", handlers.GetStats(lim, st))
	r.GET("/healthz", func(c *gin.Context) { c.String(200, "ok") })
	return r
}
```

- [ ] **Step 2: Create main entrypoint**

Create `cmd/server/main.go`:

```go
package main

import (
	"context"
	"errors"
	"log"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"ratelimit-api/internal/config"
	"ratelimit-api/internal/limiter"
	"ratelimit-api/internal/router"
	"ratelimit-api/internal/stats"
)

func main() {
	cfg, err := config.Load()
	if err != nil {
		log.Fatalf("config: %v", err)
	}

	var lim limiter.RateLimiter
	var st stats.Store

	switch cfg.Backend {
	case "memory":
		m := limiter.NewMemory(cfg.RateLimitMax, cfg.RateLimitWindow, cfg.GCInterval, cfg.IdleTTL)
		defer m.Close()
		lim = m
		st = stats.NewMemory()
	case "redis":
		// Wired in Task 11.
		log.Fatalf("redis backend not yet wired; set BACKEND=memory")
	}

	srv := &http.Server{
		Addr:              ":" + cfg.Port,
		Handler:           router.New(lim, st),
		ReadHeaderTimeout: 5 * time.Second,
	}

	go func() {
		log.Printf("listening on :%s backend=%s", cfg.Port, cfg.Backend)
		if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			log.Fatalf("server: %v", err)
		}
	}()

	stop := make(chan os.Signal, 1)
	signal.Notify(stop, syscall.SIGINT, syscall.SIGTERM)
	<-stop
	log.Println("shutting down...")

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_ = srv.Shutdown(ctx)
}
```

- [ ] **Step 3: Verify build**

Run: `go build ./...`
Expected: no output, exit 0

- [ ] **Step 4: Smoke test**

```bash
go run ./cmd/server &
SERVER_PID=$!
sleep 1
curl -s -X POST -H 'Content-Type: application/json' \
  -d '{"user_id":"u1","payload":{"hi":"there"}}' \
  http://localhost:8080/request
echo
curl -s 'http://localhost:8080/stats?user_id=u1'
echo
kill $SERVER_PID
```

Expected: first curl prints `{"status":"ok"}`, second prints `{"user_id":"u1","total":1,"allowed":1,...}`.

- [ ] **Step 5: Commit**

```bash
git add cmd/ internal/router/
git commit -m "feat(server): wire config → memory backends → gin router"
```

---

## Task 10: Black-box concurrency test

**Files:**
- Create: `test/concurrency_test.go`

- [ ] **Step 1: Write failing test**

Create `test/concurrency_test.go`:

```go
package test

import (
	"bytes"
	"encoding/json"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"ratelimit-api/internal/limiter"
	"ratelimit-api/internal/router"
	"ratelimit-api/internal/stats"
)

func TestConcurrency_ExactCountPerUser(t *testing.T) {
	const (
		users         = 10
		hitsPerUser   = 50
		limitPerUser  = 5
	)
	lim := limiter.NewMemory(limitPerUser, time.Minute, 0, 0)
	st := stats.NewMemory()
	srv := httptest.NewServer(router.New(lim, st))
	defer srv.Close()

	var (
		allowed atomic.Int64
		blocked atomic.Int64
		wg      sync.WaitGroup
	)

	for u := 0; u < users; u++ {
		uid := userID(u)
		for i := 0; i < hitsPerUser; i++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				body, _ := json.Marshal(map[string]any{"user_id": uid, "payload": "x"})
				resp, err := srv.Client().Post(srv.URL+"/request", "application/json", bytes.NewReader(body))
				require.NoError(t, err)
				resp.Body.Close()
				switch resp.StatusCode {
				case 200:
					allowed.Add(1)
				case 429:
					blocked.Add(1)
				default:
					t.Errorf("unexpected status %d", resp.StatusCode)
				}
			}()
		}
	}
	wg.Wait()

	require.Equal(t, int64(users*limitPerUser), allowed.Load(), "allowed must equal users*limit")
	require.Equal(t, int64(users*(hitsPerUser-limitPerUser)), blocked.Load())
}

func userID(i int) string {
	return "user-" + string(rune('a'+i))
}
```

- [ ] **Step 2: Verify test passes under -race**

Run: `go test -race ./test/... -count=3 -timeout 60s`
Expected: PASS (3 runs, no races)

- [ ] **Step 3: Commit**

```bash
git add test/concurrency_test.go
git commit -m "test: black-box concurrency test asserting exact allowed count"
```

---

## Task 11: Redis limiter (TDD with miniredis)

**Files:**
- Create: `internal/limiter/redis.go`
- Test: `internal/limiter/redis_test.go`

- [ ] **Step 1: Write failing tests**

Create `internal/limiter/redis_test.go`:

```go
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
```

- [ ] **Step 2: Verify tests fail**

Run: `go test ./internal/limiter/... -run Redis`
Expected: FAIL (`NewRedis` undefined)

- [ ] **Step 3: Implement Redis limiter**

Create `internal/limiter/redis.go`:

```go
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
```

- [ ] **Step 4: Verify tests pass**

Run: `go test -race ./internal/limiter/... -run Redis -count=2`
Expected: PASS

- [ ] **Step 5: Commit**

```bash
git add internal/limiter/redis.go internal/limiter/redis_test.go
git commit -m "feat(limiter): redis ZSET limiter with atomic Lua script"
```

---

## Task 12: Redis stats store (TDD)

**Files:**
- Create: `internal/stats/redis.go`
- Test: `internal/stats/redis_test.go`

- [ ] **Step 1: Write failing test**

Create `internal/stats/redis_test.go`:

```go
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
```

- [ ] **Step 2: Verify test fails**

Run: `go test ./internal/stats/... -run Redis`
Expected: FAIL (`NewRedis` / `Redis` undefined)

- [ ] **Step 3: Implement Redis stats**

Create `internal/stats/redis.go`:

```go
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
```

- [ ] **Step 4: Verify tests pass**

Run: `go test -race ./internal/stats/... -count=2`
Expected: PASS

- [ ] **Step 5: Commit**

```bash
git add internal/stats/redis.go internal/stats/redis_test.go
git commit -m "feat(stats): redis hash-based counter store"
```

---

## Task 13: Wire Redis backend into main

**Files:**
- Modify: `cmd/server/main.go`

- [ ] **Step 1: Replace the redis fatal with real wiring**

In `cmd/server/main.go`, replace the `case "redis":` block with:

```go
	case "redis":
		opts, err := redis.ParseURL(cfg.RedisURL)
		if err != nil {
			log.Fatalf("parse REDIS_URL: %v", err)
		}
		cli := redis.NewClient(opts)
		if err := cli.Ping(context.Background()).Err(); err != nil {
			log.Fatalf("redis ping: %v", err)
		}
		lim = limiter.NewRedis(cli, cfg.RateLimitMax, cfg.RateLimitWindow)
		st = stats.NewRedis(cli)
```

Add import:

```go
	"github.com/redis/go-redis/v9"
```

- [ ] **Step 2: Verify build**

Run: `go build ./...`
Expected: no output, exit 0

- [ ] **Step 3: Verify all tests still pass**

Run: `go test -race ./... -count=1`
Expected: PASS

- [ ] **Step 4: Commit**

```bash
git add cmd/server/main.go
git commit -m "feat(server): wire redis backend behind BACKEND=redis"
```

---

## Task 14: README

**Files:**
- Create: `README.md`

- [ ] **Step 1: Write README**

Create `README.md`:

```markdown
# Rate-Limited API Service

HTTP service in Go + Gin that rate-limits requests per user via a sliding-window log. Backends are swappable between in-process memory and Redis.

## Run

Memory (default):

    go run ./cmd/server

Redis:

    BACKEND=redis REDIS_URL=redis://localhost:6379/0 go run ./cmd/server

## API

### `POST /request`

Request:

    {"user_id": "u1", "payload": {"anything": "..."}}

Responses:

- `200 OK` — `{"status":"ok"}`
- `400 Bad Request` — `{"error":"user_id required"}` or `{"error":"invalid_json"}`
- `429 Too Many Requests` — `{"error":"rate_limit_exceeded","retry_after_ms":1234}`

Response headers (200 and 429):

- `X-RateLimit-Limit`
- `X-RateLimit-Remaining`
- `X-RateLimit-Reset` (unix seconds — when oldest in window expires)
- `Retry-After` (429 only, seconds)

### `GET /stats`

All users:

    {"users": {"u1": {"total": 12, "allowed": 10, "blocked": 2}}}

One user: `GET /stats?user_id=u1`

    {"user_id":"u1","total":12,"allowed":10,"blocked":2,
     "remaining":3,"reset_at":"...","last_request_at":"..."}

## Config (env vars)

| Var | Default | Notes |
|-----|---------|-------|
| `PORT` | `8080` | |
| `BACKEND` | `memory` | `memory` or `redis` |
| `RATE_LIMIT_MAX` | `5` | |
| `RATE_LIMIT_WINDOW` | `1m` | Go duration |
| `REDIS_URL` | — | required when `BACKEND=redis` |
| `GC_INTERVAL` | `5m` | memory-backend bucket GC |
| `IDLE_TTL` | `1h` | delete idle users from memory store |

## Tests

    go test -race ./... -count=1

Concurrency test in `test/concurrency_test.go` hammers the HTTP surface with parallel goroutines and asserts exactly `max` requests per user are allowed per window.

## Design

Sliding-window log: each user has a list of request timestamps; on every call, drop timestamps older than `now − window`, check `len < max`, append. Per-user mutex makes decision + mutation atomic. Redis variant does the same via a single atomic Lua script over a sorted set.

Stats use lock-free atomic counters (memory) or Redis hash fields (Redis).

## Limitations

- **Single-instance accuracy (memory backend):** horizontal scaling needs the Redis backend.
- **Memory growth:** sliding log is O(max) per user. Fine for max=5; would not scale to thousands per user. GC sweeps idle users every `GC_INTERVAL`, removing those idle > `IDLE_TTL`.
- **No authentication:** `user_id` is trusted from the body. Production should derive it from a JWT/session.
- **No payload persistence:** `POST /request` payloads are acked and dropped.
- **Clock skew (Redis):** v1 uses the app's local clock for timestamps. Multi-instance deployments with drift should move the timestamp into the Lua script using `redis.call('TIME')`.
- **Retry-After is advisory:** server does not queue or buffer blocked requests. Clients retry.
- **No persistence:** restarts zero counters (memory) or depend on Redis persistence config.
- **No metrics/tracing:** production would add Prometheus counters and structured logs.
```

- [ ] **Step 2: Commit**

```bash
git add README.md
git commit -m "docs: README with run instructions, API, limitations"
```

---

## Final Verification

- [ ] **Step 1: Run full test suite with race detector, multiple iterations**

Run: `go test -race ./... -count=3 -timeout 120s`
Expected: all PASS

- [ ] **Step 2: Build all packages**

Run: `go build ./...`
Expected: exit 0

- [ ] **Step 3: Manual smoke test (memory backend)**

```bash
go run ./cmd/server &
SERVER_PID=$!
sleep 1

# 5 allowed
for i in 1 2 3 4 5; do
  curl -s -o /dev/null -w "%{http_code}\n" -X POST -H 'Content-Type: application/json' \
    -d '{"user_id":"smoke","payload":"x"}' http://localhost:8080/request
done
# 6th blocked
curl -s -X POST -H 'Content-Type: application/json' \
  -d '{"user_id":"smoke","payload":"x"}' http://localhost:8080/request
echo

curl -s 'http://localhost:8080/stats?user_id=smoke'
echo

kill $SERVER_PID
```

Expected: five `200`s, one `429` with `retry_after_ms`, stats show `allowed:5, blocked:1`.

---

## Spec Coverage

| Spec requirement | Task |
|------------------|------|
| `POST /request` | 6, 7 |
| `GET /stats` (all + detail) | 8 |
| Sliding-window log algorithm | 4, 11 |
| In-memory backend | 4, 5 |
| Redis backend (bonus) | 11, 12, 13 |
| Backend swap via config | 2, 9, 13 |
| Concurrent correctness | 4, 10, 11 |
| `Retry-After` header (bonus) | 6 |
| Limitations documented | 14 |
| Tests: unit + integration + concurrency | 4, 5, 6, 7, 8, 10, 11, 12 |
| Error handling (400, 429, 503) | 6, 8 |
