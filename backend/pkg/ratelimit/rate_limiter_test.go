package ratelimit

import (
	"context"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"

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

// Every reserved counter has an expiry; releasing after the keys expired
// creates nothing (no negative, no permanent key).
func TestReleaseAfterExpiryCreatesNothing(t *testing.T) {
	r, mr := newTestLimiter(t)
	ctx := context.Background()
	a, err := r.Reserve(ctx, "203.0.113.1", "admin")
	if err != nil {
		t.Fatal(err)
	}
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
	if _, err := r.Reserve(ctx, "203.0.113.2", "zhangsan"); err != nil { // a colleague's failure
		t.Fatal(err)
	}
	a, err := r.Reserve(ctx, "203.0.113.2", "admin")
	if err != nil {
		t.Fatal(err)
	}
	if err := a.Succeeded(ctx); err != nil {
		t.Fatal(err)
	}
	if err := a.Release(ctx); err != nil {
		t.Fatal(err)
	}
	total, _ := mr.Get("pandawiki:login_fail_ip:203.0.113.2")
	fields, _ := mr.HKeys("pandawiki:login_fail_ip_accts:203.0.113.2")
	if total != "1" || len(fields) != 1 {
		t.Fatalf("colleague's failure lost or doubled release: total %s, accounts %d", total, len(fields))
	}
	for _, k := range mr.Keys() {
		if mr.TTL(k) <= 0 {
			t.Fatalf("%s lost its expiry", k)
		}
	}
}

// Thresholds: the 4th attempt on an account, the 11th from an address and
// the first on a 4th account from an address need a captcha.
func TestReserveThresholds(t *testing.T) {
	r, _ := newTestLimiter(t)
	ctx := context.Background()
	need := func(ip, acct string) bool {
		a, err := r.Reserve(ctx, ip, acct)
		if err != nil {
			t.Fatal(err)
		}
		return a.NeedsCaptcha()
	}
	for i := 0; i < AccountCaptchaThreshold; i++ {
		if need("198.51.100.1", "admin") {
			t.Fatalf("attempt %d needs a captcha", i+1)
		}
	}
	if !need("198.51.100.2", "admin") {
		t.Fatal("4th attempt on the account without captcha")
	}
	for i := 0; i < IPCaptchaAccounts; i++ {
		if need("198.51.100.3", string(rune('a'+i))) {
			t.Fatalf("account %d needs a captcha", i+1)
		}
	}
	if !need("198.51.100.3", "z") {
		t.Fatal("4th account from the address without captcha")
	}
	// repeats on an account already counted from the address
	for i := 0; i < 2; i++ {
		if need("198.51.100.4", "x") {
			t.Fatal("repeat on the same account counted as a new account")
		}
	}
}
