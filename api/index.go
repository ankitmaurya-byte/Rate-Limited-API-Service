package handler

import (
	"context"
	"log"
	"net/http"
	"os"
	"sync"

	"github.com/gin-gonic/gin"
	"github.com/redis/go-redis/v9"

	"ratelimit-api/pkg/config"
	"ratelimit-api/pkg/limiter"
	"ratelimit-api/pkg/router"
	"ratelimit-api/pkg/stats"
)

var (
	once   sync.Once
	engine *gin.Engine
	initErr error
)

func build() {
	cfg, err := config.Load()
	if err != nil {
		initErr = err
		return
	}
	if cfg.Backend != "redis" {
		cfg.Backend = "redis"
		cfg.RedisURL = firstNonEmpty(
			os.Getenv("REDIS_URL"),
			os.Getenv("KV_URL"),
			os.Getenv("UPSTASH_REDIS_URL"),
		)
	}
	if cfg.RedisURL == "" {
		initErr = errMissingRedis
		return
	}

	opts, err := redis.ParseURL(cfg.RedisURL)
	if err != nil {
		initErr = err
		return
	}
	cli := redis.NewClient(opts)
	if err := cli.Ping(context.Background()).Err(); err != nil {
		initErr = err
		return
	}


	lim := limiter.NewRedis(cli, cfg.RateLimitMax, cfg.RateLimitWindow)
	st := stats.NewRedis(cli)

	gin.SetMode(gin.ReleaseMode)
	engine = router.New(lim, st)
}

func Handler(w http.ResponseWriter, r *http.Request) {
	once.Do(build)
	if initErr != nil {
		log.Printf("init error: %v", initErr)
		http.Error(w, "service unavailable: "+initErr.Error(), http.StatusServiceUnavailable)
		return
	}
	engine.ServeHTTP(w, r)
}

func firstNonEmpty(ss ...string) string {
	for _, s := range ss {
		if s != "" {
			return s
		}
	}
	return ""
}

type errStr string

func (e errStr) Error() string { return string(e) }

const errMissingRedis = errStr("REDIS_URL (or KV_URL/UPSTASH_REDIS_URL) not set")
