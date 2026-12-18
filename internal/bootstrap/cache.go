package bootstrap

import (
	"errors"
	"net/url"
	"os"
	"time"

	"github.com/redis/go-redis/v9"
)

// Cache failure is recoverable. Never fall back to writing cache entries into State.
func cacheClient() (*redis.Client, error) {
	raw := os.Getenv("FT_REDIS_CACHE_URL")
	if raw == "" {
		pw := os.Getenv("FT_DEV_PASSWORD")
		if pw == "" {
			return nil, errors.New("set FT_REDIS_CACHE_URL")
		}
		raw = "redis://" + url.UserPassword("default", pw).String() + "@127.0.0.1:16380/0"
	}
	opts, err := redis.ParseURL(raw)
	if err != nil {
		return nil, errors.New("invalid FT_REDIS_CACHE_URL")
	}
	opts.ContextTimeoutEnabled = true
	opts.MaxRetries = -1
	opts.DialTimeout = 150 * time.Millisecond
	opts.ReadTimeout = 200 * time.Millisecond
	opts.WriteTimeout = 200 * time.Millisecond
	return redis.NewClient(opts), nil
}
