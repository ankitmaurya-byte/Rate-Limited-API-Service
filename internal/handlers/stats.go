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
