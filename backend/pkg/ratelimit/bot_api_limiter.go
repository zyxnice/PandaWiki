package ratelimit

import (
	"context"
	"fmt"
	"sync"
	"time"

	"github.com/chaitin/panda-wiki/log"
	"github.com/chaitin/panda-wiki/store/cache"
)

// BotAPILimits are the limits of the question-answering API (POST
// /share/v1/chat/completions) per key, i.e. per knowledge base: each has
// one key, and resetting it does not start the count over.
type BotAPILimits struct {
	// PerMinute: questions per calendar minute
	PerMinute int
	// Concurrent: questions being answered at the same time
	Concurrent int
}

// DefaultBotAPILimits: 60 questions a minute, 5 at the same time.
var DefaultBotAPILimits = BotAPILimits{PerMinute: 60, Concurrent: 5}

// BotAPILimiter counts the questions per minute in Redis, shared by all api
// replicas, and those being answered in this process.
type BotAPILimiter struct {
	cache  *cache.Cache
	limits BotAPILimits
	logger *log.Logger
	now    func() time.Time

	mu      sync.Mutex
	running map[string]int // by knowledge base
}

func NewBotAPILimiter(c *cache.Cache, limits BotAPILimits, logger *log.Logger) *BotAPILimiter {
	return &BotAPILimiter{cache: c, limits: limits, logger: logger.WithModule("ratelimit.bot_api"), now: time.Now, running: map[string]int{}}
}

// Allow counts one question of kbID; when it is over the limit, retryAfter
// is the time until the next minute. When Redis fails the question is
// allowed: the limit on questions at the same time still holds.
func (l *BotAPILimiter) Allow(ctx context.Context, kbID string) (ok bool, retryAfter time.Duration) {
	now := l.now()
	key := fmt.Sprintf("qa_api_rate:%s:%d", kbID, now.Unix()/60)
	n, err := withTimeout(ctx, MCPRedisTimeout, func(ctx context.Context) (int64, error) {
		return l.cache.RunScript(ctx, incrWindow, key, (2 * time.Minute).Milliseconds()).Int64()
	})
	if err != nil {
		l.logger.Warn("rate limiter unavailable, request allowed", log.String("kb_id", kbID), log.Error(err))
		return true, 0
	}
	if n > int64(l.limits.PerMinute) {
		return false, untilNextMinute(now)
	}
	return true, 0
}

// Acquire takes one of kbID's places for a question being answered, without
// waiting; release gives it back and may be called more than once.
func (l *BotAPILimiter) Acquire(kbID string) (release func(), ok bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.running[kbID] >= l.limits.Concurrent {
		return nil, false
	}
	l.running[kbID]++
	return sync.OnceFunc(func() {
		l.mu.Lock()
		defer l.mu.Unlock()
		if l.running[kbID]--; l.running[kbID] <= 0 {
			delete(l.running, kbID)
		}
	}), true
}
