package ratelimit

import (
	"context"
	"fmt"
	"time"

	"github.com/redis/go-redis/v9"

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

// allowN adds ARGV[1] to the minute's count only if the total stays within
// ARGV[2], so a refused request counts nothing, even for a moment. ARGV[3]
// is the expiry in seconds, set when the key is created.
var allowN = redis.NewScript(`
local cur = tonumber(redis.call('GET', KEYS[1]) or '0')
local n = tonumber(ARGV[1])
if cur + n > tonumber(ARGV[2]) then
  return 0
end
local total = redis.call('INCRBY', KEYS[1], n)
if total == n then
  redis.call('EXPIRE', KEYS[1], tonumber(ARGV[3]))
end
return 1
`)

// AllowN counts n units (e.g. members added) of key and reports whether
// they fit in what is left of the minute. A refused request counts
// nothing, so asking for too much at once does not use up the minute.
// n <= 0 is allowed.
func (l *MinuteLimiter) AllowN(ctx context.Context, key string, n int) bool {
	if l == nil || l.perMinute <= 0 || n <= 0 {
		return true
	}
	window := l.now().Unix() / 60
	k := fmt.Sprintf("%s:%s:%d", l.prefix, key, window)
	ok, err := l.cache.RunScript(ctx, allowN, k, n, l.perMinute, int((2 * time.Minute).Seconds())).Int()
	if err != nil {
		l.logger.Warn("rate limiter unavailable, request allowed", log.String("limiter", l.prefix), log.Error(err))
		return true
	}
	return ok == 1
}
