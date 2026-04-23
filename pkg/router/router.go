package router

import (
	"github.com/gin-gonic/gin"

	"ratelimit-api/pkg/handlers"
	"ratelimit-api/pkg/limiter"
	"ratelimit-api/pkg/middleware"
	"ratelimit-api/pkg/stats"
)

func New(lim limiter.RateLimiter, st stats.Store) *gin.Engine {
	r := gin.New()
	r.Use(gin.Recovery())
	r.POST("/request", middleware.RateLimit(lim, st), handlers.PostRequest())
	r.GET("/stats", handlers.GetStats(lim, st))
	r.GET("/healthz", func(c *gin.Context) { c.String(200, "ok") })
	return r
}
