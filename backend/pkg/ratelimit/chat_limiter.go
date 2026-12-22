package ratelimit

import (
	"context"
	"fmt"
	"net/http"
	"time"

	"github.com/labstack/echo/v4"

	"github.com/chaitin/panda-wiki/domain"
	"github.com/chaitin/panda-wiki/log"
	"github.com/chaitin/panda-wiki/store/cache"
)

// ChatLimiter limits public question answering and search requests per
// client (ClientKey: IPv4 address or IPv6 /64) and minute, shared by all
// api replicas through Redis. Each request runs retrieval and usually a
// model call, so an anonymous client must not be able to issue them
// without bound. The default is generous because an office often reaches
// the wiki through a single NAT address.
type ChatLimiter struct {
	cache     *cache.Cache
	perMinute int
	logger    *log.Logger
	now       func() time.Time
}

func NewChatLimiter(c *cache.Cache, perMinute int, logger *log.Logger) *ChatLimiter {
	return &ChatLimiter{cache: c, perMinute: perMinute, logger: logger, now: time.Now}
}

// Allow counts one request of the client. Redis errors let the request
// through (retrieval has its own concurrency bound): an outage of the
// limiter must not take the public Q&A down.
func (l *ChatLimiter) Allow(ctx context.Context, ip string) bool {
	if l == nil || l.perMinute <= 0 {
		return true
	}
	window := l.now().Unix() / 60
	key := fmt.Sprintf("chat_rate:%s:%d", ClientKey(ip), window)
	n, err := l.cache.Incr(ctx, key).Result()
	if err != nil {
		l.logger.Warn("chat rate limiter unavailable, request allowed", log.Error(err))
		return true
	}
	if n == 1 {
		if err := l.cache.Expire(ctx, key, 2*time.Minute).Err(); err != nil {
			l.logger.Warn("chat rate limiter expire failed", log.Error(err))
		}
	}
	return n <= int64(l.perMinute)
}

// Middleware answers 429 when the client is over its limit.
func (l *ChatLimiter) Middleware(next echo.HandlerFunc) echo.HandlerFunc {
	return func(c echo.Context) error {
		if !l.Allow(c.Request().Context(), c.RealIP()) {
			return c.JSON(http.StatusTooManyRequests, domain.PWResponse{Success: false, Message: "请求过于频繁，请稍后再试"})
		}
		return next(c)
	}
}
