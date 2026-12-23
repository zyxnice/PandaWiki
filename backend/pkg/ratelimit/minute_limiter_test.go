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

// AllowN counts units per key and minute; a refused request counts nothing.
func TestMinuteLimiterAllowN(t *testing.T) {
	mr := miniredis.RunT(t)
	cfg := &config.Config{Redis: config.RedisConfig{Addr: mr.Addr(), KeyPrefix: "pandawiki:"}}
	c, err := cache.NewCache(cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = c.Close() })
	l := NewMinuteLimiter(c, "it_batch", 100, log.NewLogger(cfg))
	now := time.Date(2026, 12, 1, 10, 0, 5, 0, time.UTC)
	l.now = func() time.Time { return now }
	ctx := context.Background()

	for i := range 2 {
		if !l.AllowN(ctx, "a", 50) {
			t.Fatalf("batch %d of 50 refused", i+1)
		}
	}
	if l.AllowN(ctx, "a", 1) {
		t.Fatal("101st allowed")
	}
	if !l.AllowN(ctx, "b", 50) {
		t.Fatal("another key limited")
	}
	// too much at once is refused and not counted
	if l.AllowN(ctx, "b", 51) || !l.AllowN(ctx, "b", 50) {
		t.Fatal("a refused request was counted")
	}
	if !l.AllowN(ctx, "a", 0) {
		t.Fatal("nothing refused")
	}
	// the next minute
	now = now.Add(time.Minute)
	if !l.AllowN(ctx, "a", 100) {
		t.Fatal("next minute refused")
	}
	// Redis down: allowed
	mr.Close()
	if !l.AllowN(ctx, "a", 100) {
		t.Fatal("refused while the limiter is unavailable")
	}
}
