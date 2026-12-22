package ratelimit

import (
	"context"
	"fmt"
	"time"

	"github.com/chaitin/panda-wiki/log"
	"github.com/chaitin/panda-wiki/store/cache"
)

// MinuteLimiter counts requests per key and calendar minute in Redis, shared
// by all api replicas. Redis errors let the request through: an outage of
// the limiter must not take the feature down.
type MinuteLimiter struct {
	cache     *cache.Cache
	prefix    string
	perMinute int
	logger    *log.Logger
	now       func() time.Time
}

// NewMinuteLimiter allows perMinute requests per key and minute; prefix
// names the limited action in the Redis keys. perMinute <= 0 allows all.
func NewMinuteLimiter(c *cache.Cache, prefix string, perMinute int, logger *log.Logger) *MinuteLimiter {
	return &MinuteLimiter{cache: c, prefix: prefix, perMinute: perMinute, logger: logger, now: time.Now}
}

// Allow counts one request of key and reports whether it is within the limit.
func (l *MinuteLimiter) Allow(ctx context.Context, key string) bool {
	if l == nil || l.perMinute <= 0 {
		return true
	}
	window := l.now().Unix() / 60
	k := fmt.Sprintf("%s:%s:%d", l.prefix, key, window)
	n, err := l.cache.Incr(ctx, k).Result()
	if err != nil {
		l.logger.Warn("rate limiter unavailable, request allowed", log.String("limiter", l.prefix), log.Error(err))
		return true
	}
	if n == 1 {
		if err := l.cache.Expire(ctx, k, 2*time.Minute).Err(); err != nil {
			l.logger.Warn("rate limiter expire failed", log.String("limiter", l.prefix), log.Error(err))
		}
	}
	return n <= int64(l.perMinute)
}
