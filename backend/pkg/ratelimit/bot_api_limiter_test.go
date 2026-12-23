package ratelimit

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"

	"github.com/chaitin/panda-wiki/config"
	"github.com/chaitin/panda-wiki/log"
	"github.com/chaitin/panda-wiki/store/cache"
)

func newTestBotAPILimiter(t *testing.T, limits BotAPILimits) (*BotAPILimiter, *miniredis.Miniredis, *time.Time) {
	mr := miniredis.RunT(t)
	cfg := &config.Config{Redis: config.RedisConfig{Addr: mr.Addr(), KeyPrefix: "pandawiki:"}}
	c, err := cache.NewCache(cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = c.Close() })
	l := NewBotAPILimiter(c, limits, log.NewLogger(cfg))
	now := time.Date(2026, 12, 23, 10, 15, 20, 0, time.Local)
	l.now = func() time.Time { return now }
	return l, mr, &now
}

func TestBotAPILimiterPerMinute(t *testing.T) {
	l, mr, now := newTestBotAPILimiter(t, DefaultBotAPILimits)
	ctx := context.Background()
	for i := range 60 {
		if ok, _ := l.Allow(ctx, "kb-a"); !ok {
			t.Fatalf("question %d refused", i+1)
		}
	}
	if ok, retry := l.Allow(ctx, "kb-a"); ok || retry != 40*time.Second {
		t.Fatalf("61st question: %v, retry after %v", ok, retry)
	}
	if ok, _ := l.Allow(ctx, "kb-b"); !ok {
		t.Fatal("another knowledge base refused")
	}
	keys := mr.Keys()
	if len(keys) != 2 || keys[0][:10] != "pandawiki:" || mr.TTL(keys[0]) <= 0 {
		t.Fatalf("keys %v ttl %v", keys, mr.TTL(keys[0]))
	}
	*now = now.Add(40 * time.Second)
	if ok, _ := l.Allow(ctx, "kb-a"); !ok {
		t.Fatal("refused in the next minute")
	}
	// Redis down: allowed, without waiting long
	mr.Close()
	start := time.Now()
	if ok, _ := l.Allow(ctx, "kb-a"); !ok || time.Since(start) > 5*time.Second {
		t.Fatalf("Redis down: %v after %v", ok, time.Since(start))
	}
}

func TestBotAPILimiterConcurrent(t *testing.T) {
	l, _, _ := newTestBotAPILimiter(t, BotAPILimits{PerMinute: 1000, Concurrent: 3})
	var mu sync.Mutex
	var held []func()
	var wg sync.WaitGroup
	for range 50 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if release, ok := l.Acquire("kb-a"); ok {
				mu.Lock()
				held = append(held, release)
				mu.Unlock()
			}
		}()
	}
	wg.Wait()
	if len(held) != 3 {
		t.Fatalf("%d places taken, want 3", len(held))
	}
	if release, ok := l.Acquire("kb-b"); !ok {
		t.Fatal("another knowledge base refused")
	} else {
		release()
	}
	// giving one back twice frees one place, not two
	held[0]()
	held[0]()
	if _, ok := l.Acquire("kb-a"); !ok {
		t.Fatal("a released place is not free")
	}
	if _, ok := l.Acquire("kb-a"); ok {
		t.Fatal("a place given back twice counted twice")
	}
	if len(l.running) != 1 {
		t.Fatalf("running %v: knowledge bases without questions stay in memory", l.running)
	}
}
