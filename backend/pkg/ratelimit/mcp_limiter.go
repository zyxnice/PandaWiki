package ratelimit

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/redis/go-redis/v9"

	"github.com/chaitin/panda-wiki/log"
	"github.com/chaitin/panda-wiki/store/cache"
)

// MCPLimits are the per-token limits of the MCP endpoint (POST /api/mcp).
type MCPLimits struct {
	// CallsPerMinute: requests (every JSON-RPC message, tool calls
	// included) per token and calendar minute
	CallsPerMinute int
	// WritesPerMinute / WritesPerDay: write tool calls (create, update,
	// move, restore) per token and calendar minute / day (server time zone)
	WritesPerMinute int
	WritesPerDay    int
}

// DefaultMCPLimits: 60 calls and 20 writes a minute, 500 writes a day.
var DefaultMCPLimits = MCPLimits{CallsPerMinute: 60, WritesPerMinute: 20, WritesPerDay: 500}

// MCPDecision is the answer of the limiter. RetryAfter is set when the call
// is refused: the time until the window that refused it ends.
type MCPDecision struct {
	Allowed    bool
	RetryAfter time.Duration
}

// ErrMCPLimiterUnavailable: Redis could not be asked. Calls are then let
// through (reads keep working), writes are refused.
var ErrMCPLimiterUnavailable = errors.New("mcp rate limiter unavailable")

// MCPLimiter counts MCP requests per token in Redis, shared by all api
// replicas (fixed windows: calendar minute, calendar day).
type MCPLimiter struct {
	cache  *cache.Cache
	limits MCPLimits
	logger *log.Logger
	now    func() time.Time
}

func NewMCPLimiter(c *cache.Cache, limits MCPLimits, logger *log.Logger) *MCPLimiter {
	return &MCPLimiter{cache: c, limits: limits, logger: logger.WithModule("ratelimit.mcp"), now: time.Now}
}

// SetClock replaces the clock (tests).
func (l *MCPLimiter) SetClock(now func() time.Time) { l.now = now }

// incrWindow counts one hit in key and gives the key a lifetime on its
// first hit, atomically, so a key can never be left without expiry.
var incrWindow = redis.NewScript(`
local n = redis.call('INCR', KEYS[1])
if n == 1 then
  redis.call('PEXPIRE', KEYS[1], ARGV[1])
end
return n
`)

func (l *MCPLimiter) hit(ctx context.Context, key string, ttl time.Duration) (int64, error) {
	return l.cache.RunScript(ctx, incrWindow, key, ttl.Milliseconds()).Int64()
}

// AllowCall counts one request of token tokenID. When Redis fails the
// request is allowed and ErrMCPLimiterUnavailable is returned with it.
func (l *MCPLimiter) AllowCall(ctx context.Context, tokenID string) (MCPDecision, error) {
	if l.limits.CallsPerMinute <= 0 {
		return MCPDecision{Allowed: true}, nil
	}
	now := l.now()
	minute := now.Unix() / 60
	n, err := l.hit(ctx, fmt.Sprintf("mcp_rate:call:%s:%d", tokenID, minute), 2*time.Minute)
	if err != nil {
		l.logger.Warn("mcp call limiter unavailable, call allowed", log.String("token_id", tokenID), log.Error(err))
		return MCPDecision{Allowed: true}, fmt.Errorf("%w: %v", ErrMCPLimiterUnavailable, err)
	}
	if n > int64(l.limits.CallsPerMinute) {
		return MCPDecision{RetryAfter: untilNextMinute(now)}, nil
	}
	return MCPDecision{Allowed: true}, nil
}

// AllowWrite counts one write of token tokenID against the per-minute and
// per-day limits. When Redis fails the write is refused and
// ErrMCPLimiterUnavailable returned: without the counters nothing bounds
// how much a token could change.
func (l *MCPLimiter) AllowWrite(ctx context.Context, tokenID string) (MCPDecision, error) {
	now := l.now()
	if l.limits.WritesPerMinute > 0 {
		n, err := l.hit(ctx, fmt.Sprintf("mcp_rate:write:%s:%d", tokenID, now.Unix()/60), 2*time.Minute)
		if err != nil {
			l.logger.Error("mcp write limiter unavailable, write refused", log.String("token_id", tokenID), log.Error(err))
			return MCPDecision{}, fmt.Errorf("%w: %v", ErrMCPLimiterUnavailable, err)
		}
		if n > int64(l.limits.WritesPerMinute) {
			return MCPDecision{RetryAfter: untilNextMinute(now)}, nil
		}
	}
	if l.limits.WritesPerDay > 0 {
		day := now.Format("20060102")
		n, err := l.hit(ctx, fmt.Sprintf("mcp_rate:write_day:%s:%s", tokenID, day), 25*time.Hour)
		if err != nil {
			l.logger.Error("mcp write limiter unavailable, write refused", log.String("token_id", tokenID), log.Error(err))
			return MCPDecision{}, fmt.Errorf("%w: %v", ErrMCPLimiterUnavailable, err)
		}
		if n > int64(l.limits.WritesPerDay) {
			return MCPDecision{RetryAfter: untilNextDay(now)}, nil
		}
	}
	return MCPDecision{Allowed: true}, nil
}

func untilNextMinute(now time.Time) time.Duration {
	next := now.Truncate(time.Minute).Add(time.Minute)
	return roundUpSecond(next.Sub(now))
}

func untilNextDay(now time.Time) time.Duration {
	y, m, d := now.Date()
	next := time.Date(y, m, d+1, 0, 0, 0, 0, now.Location())
	return roundUpSecond(next.Sub(now))
}

// roundUpSecond: a client told "retry after N seconds" must not come back
// a fraction of a second too early.
func roundUpSecond(d time.Duration) time.Duration {
	s := (d + time.Second - 1) / time.Second
	if s < 1 {
		s = 1
	}
	return s * time.Second
}
