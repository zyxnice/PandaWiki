package ratelimit

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"net/netip"
	"strings"
	"time"

	"github.com/redis/go-redis/v9"

	"github.com/chaitin/panda-wiki/log"
	"github.com/chaitin/panda-wiki/store/cache"
)

type RateLimiter struct {
	logger *log.Logger
	cache  *cache.Cache
}

func NewRateLimiter(logger *log.Logger, cache *cache.Cache) *RateLimiter {
	return &RateLimiter{
		logger: logger,
		cache:  cache,
	}
}

// Admin login limits. Nothing is ever locked: colleagues behind one office
// egress address must not lock each other (or the administrator) out, so
// suspicious failure patterns only make further attempts solve a captcha,
// which costs a browser about 1-3 s of work per attempt (pkg/captcha).
const (
	// AccountCaptchaThreshold: after this many failed logins of one
	// account (from any address, within AccountFailureExpiry) every
	// further attempt on that account needs a solved captcha.
	AccountCaptchaThreshold = 3
	AccountFailureExpiry    = 24 * time.Hour

	// From one client address (see ClientKey) within IPFailureWindow:
	// failures on IPCaptchaAccounts different accounts (password spraying),
	// or IPCaptchaFailures failures in total, make every login from that
	// address need a captcha until the window passes.
	IPCaptchaAccounts = 3
	IPCaptchaFailures = 10
	IPFailureWindow   = time.Hour
)

// ClientKey is the unit login and chat limits count by: the IPv4 address,
// or the /64 of an IPv6 address (one subscriber usually holds a whole /64
// and could otherwise rotate through it).
func ClientKey(ip string) string {
	a, err := netip.ParseAddr(ip)
	if err != nil {
		return ip
	}
	a = a.Unmap()
	if a.Is4() {
		return a.String()
	}
	p, _ := a.Prefix(64)
	return p.String()
}

func accountKey(account string) string {
	sum := sha256.Sum256([]byte(strings.ToLower(strings.TrimSpace(account))))
	return fmt.Sprintf("login_fail_acct:%x", sum[:16])
}

func ipFailuresKey(ip string) string { return "login_fail_ip:" + ClientKey(ip) }
func ipAccountsKey(ip string) string { return "login_fail_ip_accts:" + ClientKey(ip) }

// Login attempts are counted before the password is checked: Reserve
// atomically adds the attempt to the account counter and to both address
// counters (total failures, failures per account), and decides from the
// values after the increment whether a captcha is required. Concurrent
// requests therefore each see the attempts reserved before them, so a burst
// of requests without a captcha gets at most the free attempts, never one
// per request. An attempt that turns out not to be a failure is released
// again (Release, Succeeded).
//
// Every script touches one key and leaves it with an expiry; releasing an
// expired or missing key is a no-op, so no counter goes negative or loses
// its expiry.
var (
	// KEYS[1] counter, ARGV[1] expiry (ms) -> new value
	reserveCounter = redis.NewScript(`
local n = redis.call('INCR', KEYS[1])
redis.call('PEXPIRE', KEYS[1], ARGV[1])
return n`)
	// KEYS[1] hash, ARGV[1] field, ARGV[2] expiry (ms) -> {field value, fields}
	reserveField = redis.NewScript(`
local n = redis.call('HINCRBY', KEYS[1], ARGV[1], 1)
redis.call('PEXPIRE', KEYS[1], ARGV[2])
return {n, redis.call('HLEN', KEYS[1])}`)
	// KEYS[1] counter -> value after release (DECR keeps the expiry)
	releaseCounter = redis.NewScript(`
local v = tonumber(redis.call('GET', KEYS[1]) or '0')
if v <= 1 then
  redis.call('DEL', KEYS[1])
  return 0
end
return redis.call('DECR', KEYS[1])`)
	// KEYS[1] hash, ARGV[1] field -> field value after release
	releaseField = redis.NewScript(`
local v = tonumber(redis.call('HGET', KEYS[1], ARGV[1]) or '0')
if v <= 1 then
  redis.call('HDEL', KEYS[1], ARGV[1])
  return 0
end
return redis.call('HINCRBY', KEYS[1], ARGV[1], -1)`)
)

// LoginAttempt is one reserved login attempt (see Reserve).
type LoginAttempt struct {
	r       *RateLimiter
	account string
	ip      string
	// values after this attempt was added
	accountN  int64 // attempts on the account (any address)
	ipTotal   int64 // attempts from the address (all accounts)
	ipPerAcct int64 // attempts on this account from the address
	ipAccts   int64 // accounts with attempts from the address
	released  bool
}

// Reserve counts a login attempt of account from ip before its password is
// checked. A Redis error is returned (the caller refuses the login); if it
// happens half way, the counters already raised keep their expiry and only
// make a captcha more likely (fail closed).
func (r *RateLimiter) Reserve(ctx context.Context, ip, account string) (*LoginAttempt, error) {
	a := &LoginAttempt{r: r, account: account, ip: ip}
	var err error
	if a.accountN, err = r.cache.RunScript(ctx, reserveCounter, accountKey(account), AccountFailureExpiry.Milliseconds()).Int64(); err != nil {
		return nil, fmt.Errorf("count login attempt: %w", err)
	}
	if a.ipTotal, err = r.cache.RunScript(ctx, reserveCounter, ipFailuresKey(ip), IPFailureWindow.Milliseconds()).Int64(); err != nil {
		return nil, fmt.Errorf("count login attempt: %w", err)
	}
	vals, err := r.cache.RunScript(ctx, reserveField, ipAccountsKey(ip), accountKey(account), IPFailureWindow.Milliseconds()).Int64Slice()
	if err != nil || len(vals) != 2 {
		return nil, fmt.Errorf("count login attempt: %v", errors.Join(err, errors.New("unexpected reply")))
	}
	a.ipPerAcct, a.ipAccts = vals[0], vals[1]
	return a, nil
}

// NeedsCaptcha reports whether this attempt must carry a solved captcha:
// the failures reserved before it reach a threshold.
func (a *LoginAttempt) NeedsCaptcha() bool {
	return a.exceeds(1)
}

// NextNeedsCaptcha reports whether, if this attempt stays counted as a
// failure, the next attempt needs a captcha.
func (a *LoginAttempt) NextNeedsCaptcha() bool {
	return a.exceeds(0)
}

// exceeds checks the counts with the last `own` attempts (this one) not
// counted.
func (a *LoginAttempt) exceeds(own int64) bool {
	otherAccounts := a.ipAccts // accounts other than ours with attempts, plus ours if it had earlier ones
	if own == 1 && a.ipPerAcct == 1 {
		otherAccounts-- // our account only appears because of this attempt
	}
	return a.accountN-own >= AccountCaptchaThreshold ||
		a.ipTotal-own >= IPCaptchaFailures ||
		otherAccounts >= IPCaptchaAccounts
}

// Release takes the attempt back (it was refused before the password was
// checked, e.g. for a missing captcha or a busy server).
func (a *LoginAttempt) Release(ctx context.Context) error {
	if a.released {
		return nil
	}
	a.released = true
	return a.releaseAddress(ctx, a.r.cache.RunScript(ctx, releaseCounter, accountKey(a.account)).Err())
}

// Succeeded records a successful login: the account's failures are cleared
// (as before), and the attempt is taken back from the address counters
// without touching the failures of other people on the same address.
func (a *LoginAttempt) Succeeded(ctx context.Context) error {
	if a.released {
		return nil
	}
	a.released = true
	err := a.r.cache.Del(ctx, accountKey(a.account)).Err()
	if errors.Is(err, redis.Nil) {
		err = nil
	}
	return a.releaseAddress(ctx, err)
}

func (a *LoginAttempt) releaseAddress(ctx context.Context, err error) error {
	err = errors.Join(err,
		a.r.cache.RunScript(ctx, releaseCounter, ipFailuresKey(a.ip)).Err(),
		a.r.cache.RunScript(ctx, releaseField, ipAccountsKey(a.ip), accountKey(a.account)).Err())
	if err != nil {
		return fmt.Errorf("release login attempt: %w", err)
	}
	return nil
}

// LogIfAddressNeedsCaptcha logs once an address reaches the captcha threshold.
func (a *LoginAttempt) LogIfAddressNeedsCaptcha() {
	if a.ipTotal == IPCaptchaFailures || a.ipAccts == IPCaptchaAccounts {
		a.r.logger.Info("login from this address needs a captcha now", "client", ClientKey(a.ip))
	}
}
