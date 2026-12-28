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

// ShareLinkLimits bound the wrong passwords of a share link: per client
// address (ClientKey) within ClientWindow, and of everybody within
// LinkWindow. Beyond, every try is refused until the window passes, without
// the password being checked.
type ShareLinkLimits struct {
	ClientFailures int
	ClientWindow   time.Duration
	LinkFailures   int
	LinkWindow     time.Duration
}

// ShareLinkLimiter counts wrong passwords in Redis, in fixed windows: each
// try is counted before its password is compared (Take) and given back if
// the password was right. Unlike
// the other limiters it fails closed: when Redis cannot be asked, no
// password is checked (an outage must not open the link to guessing).
type ShareLinkLimiter struct {
	cache   *cache.Cache
	limits  ShareLinkLimits
	logger  *log.Logger
	now     func() time.Time
	timeout time.Duration
}

func NewShareLinkLimiter(c *cache.Cache, limits ShareLinkLimits, logger *log.Logger) *ShareLinkLimiter {
	return &ShareLinkLimiter{cache: c, limits: limits, logger: logger.WithModule("ratelimit.share_link"), now: time.Now, timeout: MCPRedisTimeout}
}

type shareLinkWindow struct {
	key   string
	limit int
	ttl   time.Duration
	end   time.Time
}

// windows of the tries of ip on linkID while its password is version (any
// text that changes with the password): a new password starts every count
// again, so whoever kept a link locked by typing wrong ones on purpose is
// shut out by changing it.
func (l *ShareLinkLimiter) windows(linkID, version, ip string) []shareLinkWindow {
	now := l.now()
	w := func(prefix string, limit int, size time.Duration) shareLinkWindow {
		n := now.UnixNano() / int64(size)
		return shareLinkWindow{
			key:   fmt.Sprintf("%s:%d", prefix, n),
			limit: limit,
			ttl:   size + time.Minute,
			end:   time.Unix(0, (n+1)*int64(size)),
		}
	}
	return []shareLinkWindow{
		w("share_link_pw_client:"+linkID+":"+version+":"+ClientKey(ip), l.limits.ClientFailures, l.limits.ClientWindow),
		w("share_link_pw_link:"+linkID+":"+version, l.limits.LinkFailures, l.limits.LinkWindow),
	}
}

// Blocked reports how long tries of ip on linkID (password version, see
// windows) are refused; 0 when one is
// allowed now. It counts nothing: for tries that are refused without a
// comparison anyway (an empty password). An error means it is not known:
// refuse the try.
func (l *ShareLinkLimiter) Blocked(ctx context.Context, linkID, version, ip string) (time.Duration, error) {
	var wait time.Duration
	for _, w := range l.windows(linkID, version, ip) {
		n, err := withTimeout(ctx, l.timeout, func(ctx context.Context) (int64, error) {
			v, err := l.cache.Get(ctx, w.key).Int64()
			if errors.Is(err, redis.Nil) {
				return 0, nil
			}
			return v, err
		})
		if err != nil {
			return 0, fmt.Errorf("read wrong passwords: %w", err)
		}
		if n >= int64(w.limit) {
			wait = max(wait, l.waitFor(w))
		}
	}
	return wait, nil
}

func (l *ShareLinkLimiter) waitFor(w shareLinkWindow) time.Duration {
	return roundUpSecond(w.end.Sub(l.now()))
}

// Counting a try before its password is compared. Each script touches one
// key (cluster-mode Redis), so the two windows are taken one after the
// other; a try refused by the second gives back what the first took.
var (
	// KEYS[1] window; ARGV: limit, expiry (ms) -> count after the try, 0
	// when the window is full (nothing counted)
	takeTry = redis.NewScript(`
local n = tonumber(redis.call('GET', KEYS[1]) or '0')
if n >= tonumber(ARGV[1]) then
  return 0
end
n = redis.call('INCR', KEYS[1])
if n == 1 or redis.call('PTTL', KEYS[1]) < 0 then
  redis.call('PEXPIRE', KEYS[1], ARGV[2])
end
return n`)
	// KEYS[1] window -> 1 if a try was given back; a missing key is not
	// created and no count goes below 0
	giveBackTry = redis.NewScript(`
local n = tonumber(redis.call('GET', KEYS[1]) or '0')
if n <= 0 then
  return 0
end
if n == 1 then
  redis.call('DEL', KEYS[1])
else
  redis.call('DECR', KEYS[1])
end
return 1`)
)

// ShareLinkTry is one password try counted by Take before the password is
// compared. It stays counted as a wrong password unless given back.
type ShareLinkTry struct {
	l      *ShareLinkLimiter
	linkID string
	keys   []string
}

// Take counts a try of ip on linkID (password version, see windows) before
// its password is compared: in
// one step per window, a full window refuses it (wait > 0, nothing stays
// counted) and otherwise counts it. So however many tries come at once, no
// more passwords are compared than the limits allow. An error means it is
// not known: refuse the try (counts already taken stay until they expire).
func (l *ShareLinkLimiter) Take(ctx context.Context, linkID, version, ip string) (try *ShareLinkTry, wait time.Duration, err error) {
	try = &ShareLinkTry{l: l, linkID: linkID}
	for _, w := range l.windows(linkID, version, ip) {
		n, err := withTimeout(ctx, l.timeout, func(ctx context.Context) (int64, error) {
			return l.cache.RunScript(ctx, takeTry, w.key, w.limit, w.ttl.Milliseconds()).Int64()
		})
		if err != nil {
			return nil, 0, fmt.Errorf("count password try: %w", err)
		}
		if n == 0 {
			try.GiveBack(ctx)
			return nil, l.waitFor(w), nil
		}
		try.keys = append(try.keys, w.key)
	}
	return try, 0, nil
}

// GiveBack takes the try back: the password was right, or it was not
// compared. Only the windows the try was counted in are touched, so a try
// given back after its window ended does not lower the next one. Tries
// given back can be taken again, but a wrong password is never given back:
// wrong ones compared stay within the limits. A failure is logged only (the
// count stays higher until the window ends).
func (t *ShareLinkTry) GiveBack(ctx context.Context) {
	ctx = context.WithoutCancel(ctx)
	for _, key := range t.keys {
		if _, err := withTimeout(ctx, t.l.timeout, func(ctx context.Context) (int64, error) {
			return t.l.cache.RunScript(ctx, giveBackTry, key).Int64()
		}); err != nil {
			t.l.logger.Warn("give back password try failed", log.String("link_id", t.linkID), log.Error(err))
		}
	}
	t.keys = nil
}
