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
	// timeout bounds each Redis call (MCPRedisTimeout)
	timeout time.Duration
}

// MCPRedisTimeout bounds each Redis call of the limiter. The Redis client
// is shared with every other feature and waits seconds for an answer
// (read timeout, retries); a request of the MCP endpoint holds a
// concurrency slot meanwhile, so the limiter gives up much sooner: a call
// then goes through, a write is refused.
const MCPRedisTimeout = 500 * time.Millisecond

func NewMCPLimiter(c *cache.Cache, limits MCPLimits, logger *log.Logger) *MCPLimiter {
	return &MCPLimiter{cache: c, limits: limits, logger: logger.WithModule("ratelimit.mcp"), now: time.Now, timeout: MCPRedisTimeout}
}

// SetClock replaces the clock (tests).
func (l *MCPLimiter) SetClock(now func() time.Time) { l.now = now }

// SetTimeout replaces MCPRedisTimeout (tests).
func (l *MCPLimiter) SetTimeout(d time.Duration) { l.timeout = d }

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
	return withTimeout(ctx, l.timeout, func(ctx context.Context) (int64, error) {
		return l.cache.RunScript(ctx, incrWindow, key, ttl.Milliseconds()).Int64()
	})
}

// withTimeout runs fn (a Redis call) and waits at most timeout for it. The
// client does not apply context deadlines to its socket reads, so fn runs
// in its own goroutine and is left to finish (within the client's own
// timeouts) when it is too slow.
func withTimeout[T any](ctx context.Context, timeout time.Duration, fn func(context.Context) (T, error)) (T, error) {
	type result struct {
		v   T
		err error
	}
	done := make(chan result, 1)
	go func() {
		v, err := fn(context.WithoutCancel(ctx))
		done <- result{v, err}
	}()
	t := time.NewTimer(timeout)
	defer t.Stop()
	var zero T
	select {
	case r := <-done:
		return r.v, r.err
	case <-t.C:
		return zero, fmt.Errorf("redis did not answer within %s", timeout)
	case <-ctx.Done():
		return zero, ctx.Err()
	}
}

// FirstThisMinute reports whether key (any text) is seen for the first
// time in this calendar minute by any api replica. On a Redis failure it
// returns an error and the caller decides on its own.
func (l *MCPLimiter) FirstThisMinute(ctx context.Context, key string) (bool, error) {
	minute := l.now().Unix() / 60
	return withTimeout(ctx, l.timeout, func(ctx context.Context) (bool, error) {
		return l.cache.SetNX(ctx, fmt.Sprintf("mcp_once:%s:%d", key, minute), 1, 2*time.Minute).Result()
	})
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

// Limits of the readers' MCP service (POST /mcp), per calendar minute and day.
// They count people, not keys.
const (
	mcpReaderCallsPerMinute      = 60
	mcpReaderCallsPerDay         = 2000
	mcpReaderSearchesPerMinute   = 20
	mcpReaderKBSearchesPerMinute = 120 // of a knowledge base: searches cost model calls
	mcpReaderBadKeysPerMinute    = 30  // per client address
)

// AllowReaderCall counts one request of a reader (their visitor identity).
// This and the other limits of the readers' service let the request through
// when Redis fails: the service only reads.
func (l *MCPLimiter) AllowReaderCall(ctx context.Context, reader string) MCPDecision {
	if d := l.allowMinute(ctx, "mcp_read:call:"+reader, mcpReaderCallsPerMinute); !d.Allowed {
		return d
	}
	now := l.now()
	return l.allow(ctx, "mcp_read:day:"+reader+":"+now.Format("20060102"), mcpReaderCallsPerDay, 25*time.Hour, untilNextDay(now))
}

// AllowReaderSearch counts one search of a reader of kbID.
func (l *MCPLimiter) AllowReaderSearch(ctx context.Context, reader, kbID string) MCPDecision {
	if d := l.allowMinute(ctx, "mcp_read:search:"+reader, mcpReaderSearchesPerMinute); !d.Allowed {
		return d
	}
	return l.allowMinute(ctx, "mcp_read:kb_search:"+kbID, mcpReaderKBSearchesPerMinute)
}

// AllowBadReaderKey counts one request from ip with a key that is not valid.
func (l *MCPLimiter) AllowBadReaderKey(ctx context.Context, ip string) MCPDecision {
	return l.allowMinute(ctx, "mcp_read:bad_key:"+ip, mcpReaderBadKeysPerMinute)
}

func (l *MCPLimiter) allowMinute(ctx context.Context, key string, limit int64) MCPDecision {
	now := l.now()
	return l.allow(ctx, fmt.Sprintf("%s:%d", key, now.Unix()/60), limit, 2*time.Minute, untilNextMinute(now))
}

func (l *MCPLimiter) allow(ctx context.Context, key string, limit int64, ttl, retryAfter time.Duration) MCPDecision {
	n, err := l.hit(ctx, key, ttl)
	if err != nil {
		l.logger.Warn("mcp reader limiter unavailable, request allowed", log.Error(err))
	}
	if err == nil && n > limit {
		return MCPDecision{RetryAfter: retryAfter}
	}
	return MCPDecision{Allowed: true}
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
