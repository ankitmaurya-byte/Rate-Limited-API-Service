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

	"github.com/redis/go-redis/v9"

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
