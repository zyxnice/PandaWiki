package ratelimit

import (
	"context"
	"fmt"
	"time"

	"github.com/google/uuid"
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
// the password was right. A try being compared counts for lease at most:
// one never ended (the service stopped meanwhile) stops counting then, not
// at the end of the window. Unlike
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
	// lease: how long a try being compared counts unless ended; its
	// comparison must start within compareWithin (ShareLinkTry.CompareBy),
	// so that it is over long before the lease is, and no other try takes
	// its place while it is still compared. A wrong password that could not
	// be counted is tried again every wrongRetry until the lease ends.
	lease, compareWithin, wrongRetry time.Duration
}

const (
	shareLinkBusyWait      = 2 * time.Second
	shareLinkRetryEvery    = 50 * time.Millisecond
	shareLinkWaiters       = 64
	shareLinkLease         = 30 * time.Second
	shareLinkCompareWithin = 10 * time.Second
	shareLinkWrongRetry    = time.Second
)

func NewShareLinkLimiter(c *cache.Cache, limits ShareLinkLimits, logger *log.Logger) *ShareLinkLimiter {
	return &ShareLinkLimiter{cache: c, limits: limits, logger: logger.WithModule("ratelimit.share_link"), now: time.Now, timeout: MCPRedisTimeout,
		busyWait: shareLinkBusyWait, retryEvery: shareLinkRetryEvery, waiters: make(chan struct{}, shareLinkWaiters),
		lease: shareLinkLease, compareWithin: shareLinkCompareWithin, wrongRetry: shareLinkWrongRetry}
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
	// a hash per window: n the wrong passwords, and a field t:{try} per try
	// being compared, with the time (ms) it stops counting. Not the names
	// of the earlier plain counters, which a Redis may still hold for up to
	// an hour; the version before counted the tries being compared in n
	// and p instead (see takeTry)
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
		n, err := l.count(ctx, w)
		if err != nil {
			return 0, fmt.Errorf("read wrong passwords: %w", err)
		}
		if n >= int64(w.limit) {
			wait = max(wait, l.waitFor(w))
		}
	}
	return wait, nil
}

// count: the tries counted in w now (wrong ones, and those still being
// compared).
func (l *ShareLinkLimiter) count(ctx context.Context, w shareLinkWindow) (int64, error) {
	return withTimeout(ctx, l.timeout, func(ctx context.Context) (int64, error) {
		return l.cache.RunScript(ctx, countTries, w.key, l.now().UnixMilli()).Int64()
	})
}

func (l *ShareLinkLimiter) waitFor(w shareLinkWindow) time.Duration {
	return roundUpSecond(w.end.Sub(l.now()))
}

// Counting a try before its password is compared. Each script touches one
// key (cluster-mode Redis), so the two windows are taken one after the
// other; a try refused by the second gives back what the first took.
//
// Every call names its key as KEYS[1] itself, not through a variable: some
// Redis proxies check the scripts for that.
//
// A window is a hash: n the wrong passwords, t:{try} the time (ms) a try
// being compared stops counting. The version before kept the tries being
// compared in n and p; whatever p it left is of tries that will never end
// (it stopped), so they are taken out of n the first time.
const shareLinkTriesLua = `
local function tries(now)
  local n, p, live = 0, 0, 0
  local f = redis.call('HGETALL', KEYS[1])
  local gone = {}
  for i = 1, #f, 2 do
    local v = tonumber(f[i + 1]) or 0
    if f[i] == 'n' then
      n = v
    elseif f[i] == 'p' then
      p = v
      gone[#gone + 1] = 'p'
    elseif v > now then
      live = live + 1
    else
      gone[#gone + 1] = f[i]
    end
  end
  return math.max(n - p, 0), live, p, gone
end
`

var (
	// KEYS[1] window; ARGV: now (ms) -> tries counted
	countTries = redis.NewScript(shareLinkTriesLua + `
local n, live = tries(tonumber(ARGV[1]))
return n + live`)
	// KEYS[1] window; ARGV: limit, expiry (ms), now (ms), when the try
	// stops counting (ms), its field -> count after the try; when the
	// window is full (nothing counted): 0, or -1 while some of its tries
	// are still being compared. Tries no longer counting are removed.
	takeTry = redis.NewScript(shareLinkTriesLua + `
local n, live, p, gone = tries(tonumber(ARGV[3]))
for _, f in ipairs(gone) do
  redis.call('HDEL', KEYS[1], f)
end
if p > 0 then
  if n > 0 then
    redis.call('HSET', KEYS[1], 'n', n)
  else
    redis.call('HDEL', KEYS[1], 'n')
  end
end
if n + live >= tonumber(ARGV[1]) then
  if live > 0 then
    return -1
  end
  return 0
end
redis.call('HSET', KEYS[1], ARGV[5], ARGV[4])
if redis.call('PTTL', KEYS[1]) < 0 then
  redis.call('PEXPIRE', KEYS[1], ARGV[2])
end
return n + live + 1`)
	// KEYS[1] window; ARGV: '1' the try is given back, '0' it stays
	// counted (a wrong password, also when it no longer counted as being
	// compared), '2' the same told again: counted only if still being
	// compared (the earlier telling may have been carried out, its answer
	// lost); its field; expiry (ms) -> 1 if it was still being compared.
	// Giving back creates nothing; a window emptied is removed.
	endTry = redis.NewScript(`
local had = redis.call('HDEL', KEYS[1], ARGV[2])
if ARGV[1] == '0' or (ARGV[1] == '2' and had == 1) then
  redis.call('HINCRBY', KEYS[1], 'n', 1)
  if redis.call('PTTL', KEYS[1]) < 0 then
    redis.call('PEXPIRE', KEYS[1], ARGV[3])
  end
end
return had`)
)

// ShareLinkTry is one password try counted by Take before the password is
// compared. It stays counted as a wrong password unless given back.
type ShareLinkTry struct {
	l      *ShareLinkLimiter
	linkID string
	keys   []string
	ttls   []time.Duration
	// field: the try in its windows; compareBy: see CompareBy; leaseEnd:
	// when it stops counting as being compared (the clock of this process)
	field               string
	compareBy, leaseEnd time.Time
}

// CompareBy is when the comparison of the password must have started: the
// try counts as being compared for a while only (see lease). Not compared
// by then, it is to be given back.
func (t *ShareLinkTry) CompareBy() time.Time { return t.compareBy }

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
	now, field := l.now(), "t:"+uuid.NewString()
	until := now.Add(l.lease).UnixMilli()
	try = &ShareLinkTry{l: l, linkID: linkID, field: field, compareBy: now.Add(l.compareWithin), leaseEnd: time.Now().Add(l.lease)}
	for _, w := range l.windows(linkID, version, ip) {
		// the script may still run after a timeout returned: not try,
		// which is nil by then
		n, err := withTimeout(ctx, l.timeout, func(ctx context.Context) (int64, error) {
			return l.cache.RunScript(ctx, takeTry, w.key, w.limit, w.ttl.Milliseconds(), now.UnixMilli(), until, field).Int64()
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
		try.ttls = append(try.ttls, w.ttl)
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
// waiting for the window (see Take) are refused from now on. If Redis
// cannot be told (or does not answer in time), it is told again in the
// background (the request does not wait) every wrongRetry until the try
// stops counting as being compared; failing until then, this wrong password
// is not counted (logged). Told again, it is counted only while the try is
// still being compared: a telling carried out whose answer came too late
// has already counted it and ended the try.
func (t *ShareLinkTry) Wrong(ctx context.Context) { t.end(ctx, "0") }

func (t *ShareLinkTry) end(ctx context.Context, giveBack string) {
	ctx = context.WithoutCancel(ctx)
	var keys []string
	var ttls []time.Duration
	for i, key := range t.keys {
		if err := t.l.endOne(ctx, key, giveBack, t.field, t.ttls[i]); err != nil {
			t.l.logger.Warn("end password try failed", log.String("link_id", t.linkID), log.String("give_back", giveBack), log.Error(err))
			keys, ttls = append(keys, key), append(ttls, t.ttls[i])
		}
	}
	// a try not given back stops counting at the end of its lease anyway;
	// a wrong one must be counted before
	if giveBack == "0" && len(keys) > 0 {
		go t.l.retryWrong(ctx, t.linkID, keys, ttls, t.field, t.leaseEnd)
	}
	t.keys, t.ttls = nil, nil
}

func (l *ShareLinkLimiter) endOne(ctx context.Context, key, giveBack, field string, ttl time.Duration) error {
	_, err := withTimeout(ctx, l.timeout, func(ctx context.Context) (int64, error) {
		return l.cache.RunScript(ctx, endTry, key, giveBack, field, ttl.Milliseconds()).Int64()
	})
	return err
}

// retryWrong counts a wrong password in the windows keys, until "until":
// each round tells every window not told yet, so one that keeps failing
// does not keep the others from being told.
func (l *ShareLinkLimiter) retryWrong(ctx context.Context, linkID string, keys []string, ttls []time.Duration, field string, until time.Time) {
	for len(keys) > 0 {
		if time.Now().Add(l.wrongRetry).After(until) {
			l.logger.Error("wrong password not counted: Redis could not be told in time", log.String("link_id", linkID), log.Int("windows", len(keys)))
			return
		}
		time.Sleep(l.wrongRetry)
		var left []string
		var leftTTLs []time.Duration
		for i, key := range keys {
			if err := l.endOne(ctx, key, "2", field, ttls[i]); err != nil {
				left, leftTTLs = append(left, key), append(leftTTLs, ttls[i])
			}
		}
		keys, ttls = left, leftTTLs
	}
}
