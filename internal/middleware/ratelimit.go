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
