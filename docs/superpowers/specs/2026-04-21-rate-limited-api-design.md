# Rate-Limited API Service — Design

**Date:** 2026-04-21
**Language/Framework:** Go + Gin
**Scope:** Production-considerate rate-limited HTTP service with swappable in-memory / Redis backends.

---

## 1. Requirements Recap

- `POST /request` — accepts `{ user_id, payload }`, returns ack or 429
- `GET /stats` — per-user request stats (all users, or single via `?user_id=X`)
- Rate limit: **5 requests per user per 60s** (sliding window log)
- Must be correct under concurrent/parallel calls
- In-memory default; Redis backend behind interface (bonus)
- `Retry-After` header on 429 (bonus: client-side retry hint)

## 2. Architecture

```
cmd/server/main.go              # entry; loads config, wires deps, runs Gin
internal/config/config.go       # env → typed Config (backend, limit, window, port, redis_url)
internal/limiter/
  limiter.go                    # RateLimiter interface
  memory.go                     # in-memory sliding-window log (sync.Map + per-user mutex)
  redis.go                      # Redis ZSET + atomic Lua script
internal/stats/
  stats.go                      # Stats interface
  memory.go                     # sync.Map of *userStats; atomic counters
  redis.go                      # INCR-based counters
internal/handlers/
  request.go                    # POST /request
  stats.go                      # GET /stats
internal/middleware/
  ratelimit.go                  # calls limiter.Allow, sets headers, records stats
test/
  limiter_test.go
  handlers_test.go
  concurrency_test.go
  stats_test.go
README.md
```

**Dependency direction:** `main` → `config` + `handlers` + `middleware`; `handlers`/`middleware` depend on `limiter` + `stats` **interfaces only**. Memory/Redis implementations are constructed in `main` based on config.

## 3. Rate-Limit Algorithm — Sliding Window Log

Each user has an ordered list of request timestamps. On each call:

1. Drop timestamps older than `now - window` (`sort.Search` for binary cutoff).
2. If `len(timestamps) >= max` → **deny**. `retry_after = timestamps[0] + window − now`.
3. Else append `now` → **allow**.

**Why sliding log:** directly models the rule "≤N in last 60s"; zero boundary-burst anomaly; trivially easy to prove correct under parallel calls because decision + mutation live inside one mutex.

### 3.1 Memory Implementation

```go
type userBucket struct {
    mu    sync.Mutex
    times []int64 // unix nano, ascending
}

type MemLimiter struct {
    buckets sync.Map   // user_id -> *userBucket
    max     int
    window  time.Duration
}

func (l *MemLimiter) Allow(userID string) (allowed bool, retryAfter time.Duration, remaining int) {
    raw, _ := l.buckets.LoadOrStore(userID, &userBucket{})
    b := raw.(*userBucket)
    b.mu.Lock()
    defer b.mu.Unlock()

    now := time.Now().UnixNano()
    cutoff := now - l.window.Nanoseconds()
    i := sort.Search(len(b.times), func(i int) bool { return b.times[i] > cutoff })
    b.times = b.times[i:]

    if len(b.times) >= l.max {
        retry := time.Duration(b.times[0] + l.window.Nanoseconds() - now)
        return false, retry, 0
    }
    b.times = append(b.times, now)
    return true, 0, l.max - len(b.times)
}
```

**Concurrency:** per-user mutex — no global lock. `sync.Map` handles concurrent bucket creation without a writer lock. Decision + append are atomic within the bucket's mutex, so two concurrent goroutines can never both see `len < max` and both append past the limit.

**GC:** background goroutine every 5 min; walks `buckets`, deletes entries whose `times` are empty AND have been idle > 1h. Prevents unbounded growth for one-shot users.

### 3.2 Redis Implementation

Single Lua script executed atomically server-side:

```lua
-- KEYS[1] = zset key "rl:<user_id>"
-- ARGV[1] = now (ms)
-- ARGV[2] = window (ms)
-- ARGV[3] = max
local cutoff = tonumber(ARGV[1]) - tonumber(ARGV[2])
redis.call('ZREMRANGEBYSCORE', KEYS[1], 0, cutoff)
local count = redis.call('ZCARD', KEYS[1])
if count >= tonumber(ARGV[3]) then
  local oldest = redis.call('ZRANGE', KEYS[1], 0, 0, 'WITHSCORES')
  return {0, oldest[2]}  -- denied, oldest ts
end
redis.call('ZADD', KEYS[1], ARGV[1], ARGV[1])
redis.call('PEXPIRE', KEYS[1], ARGV[2])
return {1, count + 1}
```

Atomicity = Redis single-threaded execution of the whole script. Works across multiple app instances.

## 4. Stats

```go
type userStats struct {
    allowed atomic.Uint64
    blocked atomic.Uint64
    lastAt  atomic.Int64 // unix nano
}

type MemStats struct {
    users sync.Map // user_id -> *userStats
}
```

Lock-free increments via `atomic.Uint64.Add(1)`. Middleware records outcome after limiter decision.

Redis variant: `INCR stats:<user>:allowed`, `INCR stats:<user>:blocked`, `SET stats:<user>:last <ts>`.

## 5. HTTP Surface

### `POST /request`

**Request:**
```json
{ "user_id": "u1", "payload": { "anything": "..." } }
```

**Responses:**
| Code | Body | Notes |
|------|------|-------|
| 200  | `{"status":"ok"}` | allowed |
| 400  | `{"error":"user_id required"}` | validation |
| 429  | `{"error":"rate_limit_exceeded","retry_after_ms":1234}` | denied |

**Response headers (on all 200/429):**
- `X-RateLimit-Limit: 5`
- `X-RateLimit-Remaining: <n>`
- `X-RateLimit-Reset: <unix-seconds when oldest expires>`
- `Retry-After: <seconds>` (429 only, rounded up)

Payload is validated + acknowledged. **Not persisted** — assignment does not require storage and keeping payload would expand scope (size limits, memory bounds).

### `GET /stats`

**No query param** — all users:
```json
{
  "users": {
    "u1": {"total": 12, "allowed": 10, "blocked": 2},
    "u2": {"total": 3,  "allowed": 3,  "blocked": 0}
  }
}
```

**`?user_id=u1`** — detail:
```json
{
  "user_id": "u1",
  "total": 12,
  "allowed": 10,
  "blocked": 2,
  "remaining": 3,
  "reset_at": "2026-04-21T10:00:42Z",
  "last_request_at": "2026-04-21T10:00:12.341Z"
}
```

`remaining` + `reset_at` require a limiter read — add `Peek(userID)` method to the interface (pure read, no mutation).

## 6. Error Handling

- Invalid JSON → 400 `{"error":"invalid_json"}`
- Empty `user_id` → 400
- Redis unreachable (redis backend) → 503 `{"error":"backend_unavailable"}`; do **not** fall back to permissive memory (would violate rate limit).
- Panics → Gin recovery middleware → 500.

## 7. Testing Strategy

Run all with `go test -race ./...`.

| File | What it proves |
|------|----------------|
| `limiter_test.go` | Allow first 5, deny 6th; boundary timestamps; correct `retry_after`; window slide allows new request after oldest expires. |
| `handlers_test.go` | httptest server: 200/400/429 shapes, all rate-limit headers present and accurate. |
| `concurrency_test.go` | 100 goroutines × 10 req/user, assert **exactly** `max` allowed per user per window, rest blocked. Run under `-race`. |
| `stats_test.go` | N concurrent allowed+blocked outcomes; final counters match expectation. |

## 8. Configuration

Env vars, parsed in `internal/config`:

| Var | Default | Purpose |
|-----|---------|---------|
| `PORT` | `8080` | HTTP listen |
| `BACKEND` | `memory` | `memory` \| `redis` |
| `RATE_LIMIT_MAX` | `5` | requests per window |
| `RATE_LIMIT_WINDOW` | `1m` | `time.Duration` |
| `REDIS_URL` | — | required if `BACKEND=redis` |
| `GC_INTERVAL` | `5m` | memory-backend bucket GC |
| `IDLE_TTL` | `1h` | delete idle users from memory store |

## 9. Limitations (README section)

- **Single-instance accuracy** (memory backend): horizontal scaling requires Redis, otherwise each instance rate-limits independently.
- **Memory growth**: sliding log is O(max) per user; fine for `max=5`. Would not scale to `max=10k`. GC goroutine prunes idle users after 1h to cap total map size.
- **No authentication**: `user_id` is trusted from the request body. Production: derive from JWT/session, never client-supplied.
- **No payload persistence**: request payloads are acknowledged and dropped. Adding persistence would bring size limits, queue backpressure, and storage concerns that the assignment does not scope.
- **Clock skew (Redis backend)**: multi-instance deployments should use Redis `TIME` command inside the Lua script instead of each app's local clock — noted as a follow-up; v1 uses client `time.Now()` for simplicity.
- **Retry-After is advisory**: server does not queue or buffer blocked requests. Clients must retry. Adding a server-side queue introduces fairness/ordering decisions out of scope for this assignment.
- **No metrics/tracing**: production would add Prometheus counters (allowed/blocked per user) and structured logs. Omitted to keep scope tight.
- **No graceful shutdown of in-flight limiter state**: restart zeroes counters. Acceptable per spec ("data can be stored in memory").

## 10. Out of Scope

- Persistent storage of payloads
- Authentication / authorization
- Server-side retry queue
- Multi-tenant quotas / dynamic per-user limits
- Distributed coordination beyond a single Redis instance

## 11. Acceptance Criteria

1. `go test -race ./...` passes.
2. `concurrency_test.go` proves exact-count behaviour under parallel hammering.
3. README documents run instructions, API shape, and limitations section above.
4. Backend swap (`BACKEND=memory` vs `BACKEND=redis`) works without code changes.
5. 429 responses include `Retry-After` header.
