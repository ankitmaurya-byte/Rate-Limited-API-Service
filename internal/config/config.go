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
