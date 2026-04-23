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
