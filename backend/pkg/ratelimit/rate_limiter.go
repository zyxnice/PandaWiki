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

const (
	LockThreshold1    = 5  // 第一次锁定阈值
	LockThreshold2    = 10 // 第二次锁定阈值
	LockThreshold3    = 15 // 第三次锁定阈值
	AttemptsKeyExpiry = 24 * time.Hour

	// AccountCaptchaThreshold: after this many failed logins of one
	// account (from any address, within AttemptsKeyExpiry) every further
	// attempt needs a solved captcha. The account itself is never locked,
	// so nobody can lock an administrator out by failing on purpose.
	AccountCaptchaThreshold = 3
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

// CheckIPLocked reports whether the client (see ClientKey) is locked and
// for how long. A Redis error is returned, not treated as "not locked".
func (r *RateLimiter) CheckIPLocked(ctx context.Context, ip string) (bool, time.Duration, error) {
	lockKey := fmt.Sprintf("login_lock:%s", ClientKey(ip))
	ttl, err := r.cache.TTL(ctx, lockKey).Result()
	if err != nil {
		return false, 0, fmt.Errorf("check login lock: %w", err)
	}
	if ttl > 0 {
		return true, ttl, nil
	}
	return false, 0, nil
}

// LockAttempt counts a failed login of the client and locks it for a while
// at 5, 10 and every 5 failures from 15 on.
func (r *RateLimiter) LockAttempt(ctx context.Context, ip string) error {
	key := ClientKey(ip)
	attemptsKey := fmt.Sprintf("login_attempts:%s", key)
	lockKey := fmt.Sprintf("login_lock:%s", key)

	attempts, err := r.cache.Incr(ctx, attemptsKey).Result()
	if err != nil {
		return fmt.Errorf("count failed login: %w", err)
	}
	if err := r.cache.Expire(ctx, attemptsKey, AttemptsKeyExpiry).Err(); err != nil {
		return fmt.Errorf("expire failed login counter: %w", err)
	}

	var lockDuration time.Duration
	if attempts%5 == 0 {
		switch {
		case attempts == LockThreshold1:
			lockDuration = time.Minute
		case attempts == LockThreshold2:
			lockDuration = 15 * time.Minute
		case attempts >= LockThreshold3:
			lockDuration = time.Hour
		}
		if lockDuration > 0 {
			if err := r.cache.Set(ctx, lockKey, 1, lockDuration).Err(); err != nil {
				return fmt.Errorf("lock client: %w", err)
			}
			r.logger.Info("IP has been locked", "ip", key, "lockDuration", lockDuration)
		}
	}
	return nil
}

// AccountFailures returns the failed logins of the account in the last
// AttemptsKeyExpiry (the account is hashed; unknown accounts count too, so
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
	if err := r.cache.Expire(ctx, key, AttemptsKeyExpiry).Err(); err != nil {
		return 0, fmt.Errorf("expire account failures: %w", err)
	}
	return n, nil
}

// ResetLoginAttempts clears the client's counter and lock and the
// account's failures after a successful login.
func (r *RateLimiter) ResetLoginAttempts(ctx context.Context, ip, account string) error {
	key := ClientKey(ip)
	// one key per DEL: multi-key commands are not safe on cluster-mode Redis
	err := errors.Join(
		r.cache.Del(ctx, fmt.Sprintf("login_attempts:%s", key)).Err(),
		r.cache.Del(ctx, fmt.Sprintf("login_lock:%s", key)).Err(),
		r.cache.Del(ctx, accountKey(account)).Err(),
	)
	if err != nil && !errors.Is(err, redis.Nil) {
		return fmt.Errorf("failed to reset login attempts: %w", err)
	}
	return nil
}
