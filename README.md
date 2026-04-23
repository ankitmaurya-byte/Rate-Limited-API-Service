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
| `GC_INTERVAL` | `5m` | memory-backend bucket GC (not currently env-driven; see internal/config) |
| `IDLE_TTL` | `1h` | delete idle users from memory store (not currently env-driven) |

## Deployed (Vercel)

Live: `https://source-asia-flax.vercel.app`

- `GET /healthz`
- `POST /request`
- `GET /stats`, `GET /stats?user_id=<id>`

Backend: Upstash for Redis via Vercel Marketplace. Entry point: `api/index.go` (adapts Gin router to Vercel Go serverless). Routing in `vercel.json`. Env vars `REDIS_URL`, `BACKEND=redis`, `RATE_LIMIT_MAX`, `RATE_LIMIT_WINDOW` are set in the Vercel project.

Redeploy: `vercel deploy --prod --yes`.

## Postman

Import `postman_collection.json` (repo root) via Postman → **Import**. Collection variables:

- `base_url` — default `http://localhost:8080`
- `user_id` — default `u1`

Includes `POST /request` (happy path + missing-`user_id` + invalid-JSON cases) and `GET /stats` (all users + single user). Spam `POST /request` past `RATE_LIMIT_MAX` within the window to trigger `429`.

## Tests

    go test -race ./... -count=1

Concurrency test in `test/concurrency_test.go` hammers the HTTP surface with parallel goroutines and asserts exactly `max` requests per user are allowed per window.

## Design

Sliding-window log: each user has a list of request timestamps; on every call, drop timestamps older than `now − window`, check `len < max`, append. Per-user mutex makes decision + mutation atomic. Redis variant does the same via a single atomic Lua script over a sorted set.

Stats use lock-free atomic counters (memory) or Redis hash fields (Redis).

See `docs/superpowers/specs/2026-04-21-rate-limited-api-design.md` for the full design.

## Limitations

- **Single-instance accuracy (memory backend):** horizontal scaling needs the Redis backend.
- **Memory growth:** sliding log is O(max) per user. Fine for max=5; would not scale to thousands per user. GC sweeps idle users every `GC_INTERVAL`, removing those idle > `IDLE_TTL`.
- **No authentication:** `user_id` is trusted from the body. Production should derive it from a JWT/session.
- **No payload persistence:** `POST /request` payloads are acked and dropped.
- **Clock skew (Redis):** v1 uses the app's local clock for timestamps. Multi-instance deployments with drift should move the timestamp into the Lua script using `redis.call('TIME')`.
- **Retry-After is advisory:** server does not queue or buffer blocked requests. Clients retry.
- **No persistence:** restarts zero counters (memory) or depend on Redis persistence config.
- **No metrics/tracing:** production would add Prometheus counters and structured logs.
