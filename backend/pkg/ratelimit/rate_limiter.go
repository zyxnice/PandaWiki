package ratelimit

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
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

// The counters are hashes holding the count(s) and a generation "g" (a
// random value set when the key is created). The key names changed when
// the plain string counters became hashes, so old keys of the other type
// are never touched; they expire on their own.
func accountKey(account string) string {
	sum := sha256.Sum256([]byte(strings.ToLower(strings.TrimSpace(account))))
	return fmt.Sprintf("login_try_acct:%x", sum[:16])
}

func ipFailuresKey(ip string) string { return "login_try_ip:" + ClientKey(ip) }
func ipAccountsKey(ip string) string { return "login_try_ip_accts:" + ClientKey(ip) }

// accountField is the field of an account in the per-address hash.
func accountField(account string) string { return "a:" + accountKey(account) }

// Login attempts are counted before the password is checked. Reserve runs
// one script per counter (account; address total; accounts per address),
// each atomically checking the threshold and adding the attempt:
//
//   - A counter already at its threshold refuses an attempt without a
//     verified captcha and is left unchanged: no count added, no expiry
//     touched. Concurrent requests each see the attempts added before
//     them, so a burst without a captcha gets at most the free attempts.
//   - A new key gets its expiry when it is created; adding to an existing
//     key never extends it. Only a real failure (Failed) extends the
//     expiry, so refused and successful logins cannot keep a captcha
//     requirement alive past its window.
//   - An attempt added to some counters and then not counted after all
//     (a later counter refused it, the password check was never run, or
//     the login succeeded) is taken back with the generation it was added
//     under. A key that was cleared (successful login) or expired and then
//     re-created has a new generation, so late take-backs cannot lower the
//     counts that started after it.
//
// Every script touches one key passed as KEYS[1]; take-backs delete a key
// when nothing is left in it, so no counter goes negative, none is left
// without an expiry, and taking back from a missing key creates nothing.
var (
	// KEYS[1] counter hash; ARGV: captcha verified (0/1), threshold,
	// expiry (ms), generation for a new key
	// -> {added (0/1), count, generation}
	reserveCounter = redis.NewScript(`
local g = redis.call('HGET', KEYS[1], 'g')
local n = tonumber(redis.call('HGET', KEYS[1], 'n') or '0')
if ARGV[1] == '0' and n >= tonumber(ARGV[2]) then
  return {0, n, ''}
end
if not g then
  g = ARGV[4]
  redis.call('HSET', KEYS[1], 'g', g)
  redis.call('PEXPIRE', KEYS[1], ARGV[3])
elseif redis.call('PTTL', KEYS[1]) < 0 then
  redis.call('PEXPIRE', KEYS[1], ARGV[3])
end
return {1, redis.call('HINCRBY', KEYS[1], 'n', 1), g}`)
	// KEYS[1] accounts hash; ARGV: account field, captcha verified (0/1),
	// threshold (accounts), expiry (ms), generation for a new key
	// -> {added (0/1), accounts, generation}
	reserveAccount = redis.NewScript(`
local g = redis.call('HGET', KEYS[1], 'g')
local accts = 0
if g then accts = redis.call('HLEN', KEYS[1]) - 1 end
if ARGV[2] == '0' and accts >= tonumber(ARGV[3]) then
  return {0, accts, ''}
end
if not g then
  g = ARGV[5]
  redis.call('HSET', KEYS[1], 'g', g)
  redis.call('PEXPIRE', KEYS[1], ARGV[4])
elseif redis.call('PTTL', KEYS[1]) < 0 then
  redis.call('PEXPIRE', KEYS[1], ARGV[4])
end
redis.call('HINCRBY', KEYS[1], ARGV[1], 1)
return {1, redis.call('HLEN', KEYS[1]) - 1, g}`)
	// KEYS[1] hash; ARGV: field, generation -> 1 if taken back
	takeBack = redis.NewScript(`
if redis.call('HGET', KEYS[1], 'g') ~= ARGV[2] then
  return 0
end
local v = tonumber(redis.call('HGET', KEYS[1], ARGV[1]) or '0')
if v <= 0 then
  return 0
end
if v == 1 then
  redis.call('HDEL', KEYS[1], ARGV[1])
  if redis.call('HLEN', KEYS[1]) <= 1 then
    redis.call('DEL', KEYS[1])
  end
else
  redis.call('HINCRBY', KEYS[1], ARGV[1], -1)
end
return 1`)
	// KEYS[1] hash; ARGV: generation, expiry (ms) -> 1 if extended
	extend = redis.NewScript(`
if redis.call('HGET', KEYS[1], 'g') ~= ARGV[1] then
  return 0
end
return redis.call('PEXPIRE', KEYS[1], ARGV[2])`)
)

// hold is one counter an attempt was added to.
type hold struct {
	key, field string
	gen        string
	expiry     time.Duration
}

// LoginAttempt is one login attempt checked by Reserve.
type LoginAttempt struct {
	r *RateLimiter
	// refused: a captcha is required and the attempt was not counted
	refused bool
	// counts after this attempt was added
	accountN int64 // attempts on the account (any address)
	ipTotal  int64 // attempts from the address (all accounts)
	ipAccts  int64 // accounts with attempts from the address
	holds    []hold
	done     bool
}

func newGeneration() string {
	var b [8]byte
	_, _ = rand.Read(b[:])
	return hex.EncodeToString(b[:])
}

// Reserve counts a login attempt of account from ip before its password is
// checked. captchaVerified must only be true for a captcha token that was
// already validated. If a threshold is reached and the captcha is not
// verified, the attempt is refused (Refused) and nothing stays counted.
// A Redis error is returned (the caller refuses the login); counters
// already raised then stay raised until they expire (fail closed).
func (r *RateLimiter) Reserve(ctx context.Context, ip, account string, captchaVerified bool) (*LoginAttempt, error) {
	a := &LoginAttempt{r: r}
	verified := "0"
	if captchaVerified {
		verified = "1"
	}
	gen := newGeneration()
	steps := []struct {
		h         hold
		script    *redis.Script
		args      []any
		threshold int64
		out       *int64
	}{
		{hold{accountKey(account), "n", "", AccountFailureExpiry}, reserveCounter,
			[]any{verified, AccountCaptchaThreshold, AccountFailureExpiry.Milliseconds(), gen}, AccountCaptchaThreshold, &a.accountN},
		{hold{ipFailuresKey(ip), "n", "", IPFailureWindow}, reserveCounter,
			[]any{verified, IPCaptchaFailures, IPFailureWindow.Milliseconds(), gen}, IPCaptchaFailures, &a.ipTotal},
		{hold{ipAccountsKey(ip), accountField(account), "", IPFailureWindow}, reserveAccount,
			[]any{accountField(account), verified, IPCaptchaAccounts, IPFailureWindow.Milliseconds(), gen}, IPCaptchaAccounts, &a.ipAccts},
	}
	for _, s := range steps {
		res, err := r.cache.RunScript(ctx, s.script, s.h.key, s.args...).Slice()
		if err != nil || len(res) != 3 {
			return nil, fmt.Errorf("count login attempt: %v", errors.Join(err, errors.New("unexpected reply")))
		}
		added, _ := res[0].(int64)
		n, _ := res[1].(int64)
		*s.out = n
		if added == 0 {
			// refused here: take back what earlier counters added, also
			// if the request has been cancelled meanwhile
			a.refused = true
			tctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Second)
			err := a.takeBack(tctx)
			cancel()
			if err != nil {
				r.logger.Error("take back refused login attempt failed", log.Error(err))
			}
			return a, nil
		}
		s.h.gen, _ = res[2].(string)
		a.holds = append(a.holds, s.h)
	}
	return a, nil
}

// Refused reports whether the attempt was refused because it needs a
// verified captcha. Nothing of a refused attempt stays counted.
func (a *LoginAttempt) Refused() bool { return a.refused }

// NextNeedsCaptcha reports whether, if this attempt stays counted as a
// failure, the next attempt needs a captcha.
func (a *LoginAttempt) NextNeedsCaptcha() bool {
	return a.accountN >= AccountCaptchaThreshold ||
		a.ipTotal >= IPCaptchaFailures ||
		a.ipAccts >= IPCaptchaAccounts
}

// Release takes the attempt back: the password was not checked (e.g. the
// server was too busy).
func (a *LoginAttempt) Release(ctx context.Context) error {
	if a.done {
		return nil
	}
	a.done = true
	return a.takeBack(ctx)
}

// Failed records the attempt as a real failure: it stays counted and the
// counters' expiry starts again (24 h for the account, 1 h for the
// address). Counters cleared or re-created since are left alone.
func (a *LoginAttempt) Failed(ctx context.Context) error {
	if a.done {
		return nil
	}
	a.done = true
	var err error
	for _, h := range a.holds {
		err = errors.Join(err, a.r.cache.RunScript(ctx, extend, h.key, h.gen, h.expiry.Milliseconds()).Err())
	}
	if err != nil {
		return fmt.Errorf("extend login failures: %w", err)
	}
	return nil
}

// Succeeded records a successful login: the account's failures are cleared
// (the next attempts start a new generation), and the attempt is taken
// back from the address counters without touching other people's failures
// on the same address or extending their expiry.
func (a *LoginAttempt) Succeeded(ctx context.Context) error {
	if a.done || len(a.holds) == 0 {
		return nil
	}
	a.done = true
	err := a.r.cache.Del(ctx, a.holds[0].key).Err()
	if errors.Is(err, redis.Nil) {
		err = nil
	}
	a.holds = a.holds[1:]
	return errors.Join(err, a.takeBack(ctx))
}

func (a *LoginAttempt) takeBack(ctx context.Context) error {
	var err error
	for _, h := range a.holds {
		err = errors.Join(err, a.r.cache.RunScript(ctx, takeBack, h.key, h.field, h.gen).Err())
	}
	a.holds = nil
	if err != nil {
		return fmt.Errorf("release login attempt: %w", err)
	}
	return nil
}

// LogIfAddressNeedsCaptcha logs once an address reaches the captcha threshold.
func (a *LoginAttempt) LogIfAddressNeedsCaptcha(ip string) {
	if a.ipTotal == IPCaptchaFailures || a.ipAccts == IPCaptchaAccounts {
		a.r.logger.Info("login from this address needs a captcha now", "client", ClientKey(ip))
	}
}
