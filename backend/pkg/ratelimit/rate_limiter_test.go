package ratelimit

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/redis/go-redis/v9"

	"github.com/chaitin/panda-wiki/config"
	"github.com/chaitin/panda-wiki/log"
	"github.com/chaitin/panda-wiki/store/cache"
)

func newTestLimiter(t *testing.T) (*RateLimiter, *miniredis.Miniredis) {
	mr := miniredis.RunT(t)
	cfg := &config.Config{Redis: config.RedisConfig{Addr: mr.Addr(), KeyPrefix: "pandawiki:"}}
	c, err := cache.NewCache(cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = c.Close() })
	return NewRateLimiter(log.NewLogger(cfg), c), mr
}

func reserve(t *testing.T, r *RateLimiter, ip, acct string, captcha bool) *LoginAttempt {
	t.Helper()
	a, err := r.Reserve(context.Background(), ip, acct, captcha)
	if err != nil {
		t.Fatal(err)
	}
	return a
}

// fail records a real failed login.
func fail(t *testing.T, r *RateLimiter, ip, acct string, captcha bool) {
	t.Helper()
	a := reserve(t, r, ip, acct, captcha)
	if a.Refused() {
		t.Fatalf("%s/%s refused", ip, acct)
	}
	if err := a.Failed(context.Background()); err != nil {
		t.Fatal(err)
	}
}

// refused reports whether an attempt without a captcha is refused; an
// admitted one is released again.
func refused(t *testing.T, r *RateLimiter, ip, acct string) bool {
	t.Helper()
	a := reserve(t, r, ip, acct, false)
	if !a.Refused() {
		if err := a.Release(context.Background()); err != nil {
			t.Fatal(err)
		}
	}
	return a.Refused()
}

// Every reserved counter has an expiry; releasing after the keys expired
// creates nothing (no negative, no permanent key).
func TestReleaseAfterExpiryCreatesNothing(t *testing.T) {
	r, mr := newTestLimiter(t)
	ctx := context.Background()
	a := reserve(t, r, "203.0.113.1", "admin", false)
	keys := mr.Keys()
	if len(keys) != 3 {
		t.Fatalf("keys %v", keys)
	}
	for _, k := range keys {
		if mr.TTL(k) <= 0 {
			t.Fatalf("%s has no expiry", k)
		}
	}
	mr.FastForward(25 * time.Hour) // everything expired
	if err := a.Release(ctx); err != nil {
		t.Fatal(err)
	}
	if keys := mr.Keys(); len(keys) != 0 {
		t.Fatalf("release re-created keys: %v", keys)
	}
}

// Releasing keeps the expiry of a counter other attempts still hold, and
// a second release of the same attempt does nothing.
func TestReleaseKeepsOthersAndExpiry(t *testing.T) {
	r, mr := newTestLimiter(t)
	ctx := context.Background()
	fail(t, r, "203.0.113.2", "zhangsan", false) // a colleague's failure
	a := reserve(t, r, "203.0.113.2", "admin", false)
	if err := a.Succeeded(ctx); err != nil {
		t.Fatal(err)
	}
	if err := a.Release(ctx); err != nil {
		t.Fatal(err)
	}
	total := mr.HGet("pandawiki:login_try_ip:203.0.113.2", "n")
	fields, _ := mr.HKeys("pandawiki:login_try_ip_accts:203.0.113.2")
	if total != "1" || len(fields) != 2 { // the colleague's account and the generation
		t.Fatalf("colleague's failure lost or doubled release: total %s, fields %v", total, fields)
	}
	for _, k := range mr.Keys() {
		if mr.TTL(k) <= 0 {
			t.Fatalf("%s lost its expiry", k)
		}
	}
}

// Thresholds: the 4th attempt on an account, the 11th from an address and
// the first on a 4th account from an address need a captcha; refused
// attempts are not counted.
func TestReserveThresholds(t *testing.T) {
	r, _ := newTestLimiter(t)
	for i := 0; i < AccountCaptchaThreshold; i++ {
		fail(t, r, "198.51.100.1", "admin", false)
	}
	for i := 0; i < 5; i++ {
		if !refused(t, r, "198.51.100.2", "admin") {
			t.Fatal("4th attempt on the account without captcha")
		}
	}
	if a := reserve(t, r, "198.51.100.2", "admin", true); a.Refused() {
		t.Fatal("attempt with a verified captcha refused")
	}
	for i := 0; i < IPCaptchaAccounts; i++ {
		fail(t, r, "198.51.100.3", string(rune('a'+i)), false)
	}
	if !refused(t, r, "198.51.100.3", "z") {
		t.Fatal("4th account from the address without captcha")
	}
	// repeats on an account already counted from the address
	for i := 0; i < 2; i++ {
		fail(t, r, "198.51.100.4", "x", false)
	}
	// 10 failures in total from one address (with captchas, on one account)
	for i := 0; i < IPCaptchaFailures; i++ {
		fail(t, r, "198.51.100.5", "y", true)
	}
	if !refused(t, r, "198.51.100.5", "fresh") {
		t.Fatal("11th attempt from the address without captcha")
	}
}

// Refused and successful logins (and attempts released because the server
// was busy) do not extend the counters: the captcha requirement ends when
// the window after the last real failure has passed, even if logins keep
// coming. A real failure starts the window again.
func TestOnlyRealFailuresExtendExpiry(t *testing.T) {
	r, mr := newTestLimiter(t)
	ctx := context.Background()
	const office, other = "198.51.100.10", "198.51.100.11"
	for _, acct := range []string{"a", "b", "c"} {
		fail(t, r, office, acct, false)
	}
	for i := 0; i < AccountCaptchaThreshold; i++ {
		fail(t, r, other, "admin", false)
	}
	busy := func(ip, acct string) {
		a := reserve(t, r, ip, acct, true)
		if err := a.Release(ctx); err != nil {
			t.Fatal(err)
		}
	}
	// busy office: every 5 minutes refused attempts, a colleague's
	// successful login (with a captcha), refused and busy admin attempts
	for elapsed := time.Duration(0); elapsed < IPFailureWindow-5*time.Minute; elapsed += 5 * time.Minute {
		mr.FastForward(5 * time.Minute)
		if !refused(t, r, office, "someone") {
			t.Fatalf("address free after %v", elapsed+5*time.Minute)
		}
		ok := reserve(t, r, office, "colleague", true)
		if err := ok.Succeeded(ctx); err != nil {
			t.Fatal(err)
		}
		if !refused(t, r, office, "admin") {
			t.Fatal("account free too early")
		}
		busy(office, "admin")
	}
	mr.FastForward(6 * time.Minute) // 1 h 1 min after the last failure
	if refused(t, r, office, "someone") {
		t.Fatal("address still needs a captcha after the window, kept alive by refused/successful logins")
	}
	for elapsed := IPFailureWindow; elapsed < AccountFailureExpiry-time.Hour; elapsed += time.Hour {
		mr.FastForward(time.Hour)
		if !refused(t, r, other, "admin") {
			t.Fatalf("account free after %v", elapsed+time.Hour)
		}
		busy(other, "admin")
	}
	mr.FastForward(2 * time.Hour)
	if refused(t, r, other, "admin") {
		t.Fatal("account still needs a captcha after 24 h, kept alive by refused attempts")
	}

	// a real failure (with a captcha) starts the window again
	for _, acct := range []string{"a", "b", "c"} {
		fail(t, r, "198.51.100.12", acct, false)
	}
	mr.FastForward(50 * time.Minute)
	fail(t, r, "198.51.100.12", "d", true)
	mr.FastForward(20 * time.Minute)
	if !refused(t, r, "198.51.100.12", "someone") {
		t.Fatal("a real failure did not extend the address window")
	}
	mr.FastForward(41 * time.Minute)
	if refused(t, r, "198.51.100.12", "someone") {
		t.Fatal("address window not over")
	}
}

// Attempts added before the account was cleared by a successful login (or
// before its counter expired and was re-created) are taken back without
// touching the new count.
func TestTakeBackAfterResetLeavesNewCount(t *testing.T) {
	for name, reset := range map[string]func(r *RateLimiter, mr *miniredis.Miniredis){
		"successful login": func(r *RateLimiter, _ *miniredis.Miniredis) {
			if err := reserve(t, r, "203.0.113.99", "admin", true).Succeeded(context.Background()); err != nil {
				t.Fatal(err)
			}
		},
		"expired": func(_ *RateLimiter, mr *miniredis.Miniredis) { mr.FastForward(AccountFailureExpiry + time.Minute) },
	} {
		t.Run(name, func(t *testing.T) {
			r, mr := newTestLimiter(t)
			ctx := context.Background()
			var inFlight []*LoginAttempt
			for i := 0; i < 2; i++ {
				inFlight = append(inFlight, reserve(t, r, fmt.Sprintf("198.51.100.%d", 20+i), "admin", false))
			}
			reset(r, mr)
			for i := 0; i < AccountCaptchaThreshold; i++ {
				fail(t, r, fmt.Sprintf("198.51.100.%d", 30+i), "admin", false)
			}
			for _, a := range inFlight {
				if err := a.Release(ctx); err != nil {
					t.Fatal(err)
				}
			}
			if !refused(t, r, "198.51.100.40", "admin") {
				t.Fatal("late take-backs lowered the count after the reset")
			}
			if n := mr.HGet("pandawiki:"+accountKey("admin"), "n"); n != "3" {
				t.Fatalf("account count %q, want 3", n)
			}
		})
	}
}

// cancelAfter cancels the request right after a command on a key with the
// given part has been answered.
type cancelAfter struct {
	part   string
	cancel context.CancelFunc
}

func (h cancelAfter) DialHook(next redis.DialHook) redis.DialHook { return next }
func (h cancelAfter) ProcessPipelineHook(next redis.ProcessPipelineHook) redis.ProcessPipelineHook {
	return next
}

func (h cancelAfter) ProcessHook(next redis.ProcessHook) redis.ProcessHook {
	return func(ctx context.Context, cmd redis.Cmder) error {
		err := next(ctx, cmd)
		for _, arg := range cmd.Args() {
			if s, ok := arg.(string); ok && strings.Contains(s, h.part) {
				h.cancel()
			}
		}
		return err
	}
}

// When a later counter refuses the attempt after the request was
// cancelled, what the earlier counters added is still taken back.
func TestRefusedTakeBackSurvivesCancel(t *testing.T) {
	r, mr := newTestLimiter(t)
	const ip = "198.51.100.50"
	for _, acct := range []string{"a", "b", "c"} {
		fail(t, r, ip, acct, false)
	}
	before := mr.HGet("pandawiki:"+ipFailuresKey(ip), "n")
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	r.cache.AddHook(cancelAfter{part: "login_try_ip_accts:", cancel: cancel})
	a, err := r.Reserve(ctx, ip, "someone", false)
	if err != nil {
		t.Fatal(err)
	}
	if !a.Refused() {
		t.Fatal("4th account from the address not refused")
	}
	if ctx.Err() == nil {
		t.Fatal("request not cancelled by the hook")
	}
	if mr.Exists("pandawiki:" + accountKey("someone")) {
		t.Fatal("account count of the refused attempt not taken back")
	}
	if after := mr.HGet("pandawiki:"+ipFailuresKey(ip), "n"); after != before {
		t.Fatalf("address total %s -> %s: refused attempt not taken back", before, after)
	}
}
