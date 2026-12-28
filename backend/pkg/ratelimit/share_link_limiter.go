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
	// a window full only of tries still being compared (people behind one
	// address typing the password at the same time) is asked again every
	// retryEvery for at most busyWait; at most cap(waiters) tries of this
	// process wait so at once, the others are refused at once, so tries sent
	// to a link on purpose cannot hold the service
	busyWait   time.Duration
	retryEvery time.Duration
	waiters    chan struct{}
}

const (
	shareLinkBusyWait   = 2 * time.Second
	shareLinkRetryEvery = 50 * time.Millisecond
	shareLinkWaiters    = 64
)

func NewShareLinkLimiter(c *cache.Cache, limits ShareLinkLimits, logger *log.Logger) *ShareLinkLimiter {
	return &ShareLinkLimiter{cache: c, limits: limits, logger: logger.WithModule("ratelimit.share_link"), now: time.Now, timeout: MCPRedisTimeout,
		busyWait: shareLinkBusyWait, retryEvery: shareLinkRetryEvery, waiters: make(chan struct{}, shareLinkWaiters)}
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
	// a hash per window: n tries counted (wrong ones and those being
	// compared), p of them being compared. Not the names of the earlier
	// plain counters, which a Redis may still hold for up to an hour
	return []shareLinkWindow{
		w("share_link_try_client:"+linkID+":"+version+":"+ClientKey(ip), l.limits.ClientFailures, l.limits.ClientWindow),
		w("share_link_try_link:"+linkID+":"+version, l.limits.LinkFailures, l.limits.LinkWindow),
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
			v, err := l.cache.HGet(ctx, w.key, "n").Int64()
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
	// KEYS[1] window; ARGV: limit, expiry (ms) -> count after the try; when
	// the window is full (nothing counted): 0, or -1 while some of its tries
	// are still being compared
	takeTry = redis.NewScript(`
local n = tonumber(redis.call('HGET', KEYS[1], 'n') or '0')
if n >= tonumber(ARGV[1]) then
  if tonumber(redis.call('HGET', KEYS[1], 'p') or '0') > 0 then
    return -1
  end
  return 0
end
n = redis.call('HINCRBY', KEYS[1], 'n', 1)
redis.call('HINCRBY', KEYS[1], 'p', 1)
if n == 1 or redis.call('PTTL', KEYS[1]) < 0 then
  redis.call('PEXPIRE', KEYS[1], ARGV[2])
end
return n`)
	// KEYS[1] window; ARGV[1] '1': the try is given back, '0': it stays
	// counted (a wrong password) -> 1 if the window was there. Either way
	// it is no longer being compared. A missing window is not created, no
	// count goes below 0, and a window back to nothing is removed.
	endTry = redis.NewScript(`
if redis.call('EXISTS', KEYS[1]) == 0 then
  return 0
end
local p = tonumber(redis.call('HGET', KEYS[1], 'p') or '0')
if p > 0 then
  p = redis.call('HINCRBY', KEYS[1], 'p', -1)
end
local n = tonumber(redis.call('HGET', KEYS[1], 'n') or '0')
if ARGV[1] == '1' and n > 0 then
  n = redis.call('HINCRBY', KEYS[1], 'n', -1)
end
if n <= 0 and p <= 0 then
  redis.call('DEL', KEYS[1])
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
// more passwords are compared than the limits allow. A window full only
// because tries are still being compared is asked again for a moment (see
// busyWait): those may be right ones and give their places back; full of
// wrong ones refuses at once. An error means it is not known: refuse the
// try (counts already taken stay until they expire). The try taken must be
// ended with GiveBack or Wrong.
func (l *ShareLinkLimiter) Take(ctx context.Context, linkID, version, ip string) (*ShareLinkTry, time.Duration, error) {
	var deadline time.Time
	for {
		try, wait, busy, err := l.takeOnce(ctx, linkID, version, ip)
		if err != nil || try != nil || !busy {
			return try, wait, err
		}
		if deadline.IsZero() {
			select {
			case l.waiters <- struct{}{}:
				defer func() { <-l.waiters }()
			default:
				return nil, wait, nil // enough tries wait already
			}
			deadline = time.Now().Add(l.busyWait)
		}
		if !time.Now().Before(deadline) {
			return nil, wait, nil
		}
		timer := time.NewTimer(l.retryEvery)
		select {
		case <-ctx.Done():
			timer.Stop()
			return nil, 0, ctx.Err()
		case <-timer.C:
		}
	}
}

// takeOnce: Take without waiting; busy when refused by a window that is
// full only while some of its tries are being compared.
func (l *ShareLinkLimiter) takeOnce(ctx context.Context, linkID, version, ip string) (try *ShareLinkTry, wait time.Duration, busy bool, err error) {
	try = &ShareLinkTry{l: l, linkID: linkID}
	for _, w := range l.windows(linkID, version, ip) {
		n, err := withTimeout(ctx, l.timeout, func(ctx context.Context) (int64, error) {
			return l.cache.RunScript(ctx, takeTry, w.key, w.limit, w.ttl.Milliseconds()).Int64()
		})
		if err != nil {
			try.GiveBack(ctx)
			return nil, 0, false, fmt.Errorf("count password try: %w", err)
		}
		if n <= 0 {
			try.GiveBack(ctx)
			return nil, l.waitFor(w), n < 0, nil
		}
		try.keys = append(try.keys, w.key)
	}
	return try, 0, false, nil
}

// GiveBack takes the try back: the password was right, or it was not
// compared. Only the windows the try was counted in are touched, so a try
// given back after its window ended does not lower the next one. Tries
// given back can be taken again, but a wrong password is never given back:
// wrong ones compared stay within the limits. A failure is logged only (the
// count stays higher until the window ends).
func (t *ShareLinkTry) GiveBack(ctx context.Context) { t.end(ctx, "1") }

// Wrong ends the try of a wrong password: it stays counted, and tries
// waiting for the window (see Take) are refused from now on.
func (t *ShareLinkTry) Wrong(ctx context.Context) { t.end(ctx, "0") }

func (t *ShareLinkTry) end(ctx context.Context, giveBack string) {
	ctx = context.WithoutCancel(ctx)
	for _, key := range t.keys {
		if _, err := withTimeout(ctx, t.l.timeout, func(ctx context.Context) (int64, error) {
			return t.l.cache.RunScript(ctx, endTry, key, giveBack).Int64()
		}); err != nil {
			t.l.logger.Warn("end password try failed", log.String("link_id", t.linkID), log.String("give_back", giveBack), log.Error(err))
		}
	}
	t.keys = nil
}
