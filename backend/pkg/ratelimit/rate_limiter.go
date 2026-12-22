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

// NeedsCaptcha reports whether a login of account from ip must carry a
// solved captcha. A Redis error is returned, not treated as "no".
func (r *RateLimiter) NeedsCaptcha(ctx context.Context, ip, account string) (bool, error) {
	n, err := r.AccountFailures(ctx, account)
	if err != nil {
		return false, err
	}
	if n >= AccountCaptchaThreshold {
		return true, nil
	}
	return r.ipNeedsCaptcha(ctx, ip)
}

func (r *RateLimiter) ipNeedsCaptcha(ctx context.Context, ip string) (bool, error) {
	total, err := r.cache.Get(ctx, ipFailuresKey(ip)).Int64()
	if err != nil && !errors.Is(err, redis.Nil) {
		return false, fmt.Errorf("read address failures: %w", err)
	}
	if total >= IPCaptchaFailures {
		return true, nil
	}
	// a small hash: failures per (hashed) account from this address
	accounts, err := r.cache.HGetAll(ctx, ipAccountsKey(ip)).Result()
	if err != nil {
		return false, fmt.Errorf("read address failures: %w", err)
	}
	return len(accounts) >= IPCaptchaAccounts, nil
}

// RecordFailure counts a failed login of account from ip and reports
// whether the next attempt needs a captcha.
func (r *RateLimiter) RecordFailure(ctx context.Context, ip, account string) (bool, error) {
	n, err := r.RecordAccountFailure(ctx, account)
	if err != nil {
		return false, err
	}
	// one key per command: multi-key commands are not safe on cluster-mode Redis
	fk, ak := ipFailuresKey(ip), ipAccountsKey(ip)
	if err := r.cache.Incr(ctx, fk).Err(); err != nil {
		return false, fmt.Errorf("count address failure: %w", err)
	}
	if err := r.cache.Expire(ctx, fk, IPFailureWindow).Err(); err != nil {
		return false, fmt.Errorf("expire address failures: %w", err)
	}
	if err := r.cache.HIncrBy(ctx, ak, accountKey(account), 1).Err(); err != nil {
		return false, fmt.Errorf("count address failure: %w", err)
	}
	if err := r.cache.Expire(ctx, ak, IPFailureWindow).Err(); err != nil {
		return false, fmt.Errorf("expire address failures: %w", err)
	}
	if n >= AccountCaptchaThreshold {
		return true, nil
	}
	need, err := r.ipNeedsCaptcha(ctx, ip)
	if need && err == nil {
		r.logger.Info("login from this address needs a captcha now", "client", ClientKey(ip))
	}
	return need, err
}

// AccountFailures returns the failed logins of the account in the last
// AccountFailureExpiry (the account is hashed; unknown accounts count too, so
// the answer does not reveal which accounts exist).
func (r *RateLimiter) AccountFailures(ctx context.Context, account string) (int64, error) {
	n, err := r.cache.Get(ctx, accountKey(account)).Int64()
	if errors.Is(err, redis.Nil) {
		return 0, nil
	}
	if err != nil {
		return 0, fmt.Errorf("read account failures: %w", err)
	}
	return n, nil
}

// RecordAccountFailure counts a failed login of the account and returns
// the new count.
func (r *RateLimiter) RecordAccountFailure(ctx context.Context, account string) (int64, error) {
	key := accountKey(account)
	n, err := r.cache.Incr(ctx, key).Result()
	if err != nil {
		return 0, fmt.Errorf("count account failure: %w", err)
	}
	if err := r.cache.Expire(ctx, key, AccountFailureExpiry).Err(); err != nil {
		return 0, fmt.Errorf("expire account failures: %w", err)
	}
	return n, nil
}

// ResetAccount clears the account's failures after a successful login. The
// address counters are left to expire: one colleague's success must not
// lift the captcha a password-spraying run from the same address earned.
func (r *RateLimiter) ResetAccount(ctx context.Context, account string) error {
	if err := r.cache.Del(ctx, accountKey(account)).Err(); err != nil && !errors.Is(err, redis.Nil) {
		return fmt.Errorf("reset account failures: %w", err)
	}
	return nil
}
