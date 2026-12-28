package ratelimit

import (
	"context"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/chaitin/panda-wiki/log"
	"github.com/chaitin/panda-wiki/store/cache"
	"github.com/chaitin/panda-wiki/store/cache/cachetest"
)

// Share link password tries (docs/adr/ADR-0002-external-share-links.md).
// miniredis by default; a real Redis with PW_IT_REDIS_ADDR (and
// PW_IT_REDIS_PASSWORD), as in CI on Redis 5.0 and 7.4.

var testShareLinkLimits = ShareLinkLimits{ClientFailures: 5, ClientWindow: 15 * time.Minute, LinkFailures: 30, LinkWindow: time.Hour}

func newTestShareLinkLimiter(t *testing.T) (*ShareLinkLimiter, *time.Time) {
	t.Helper()
	srv := cachetest.Start(t)
	cfg := srv.Config("", "", 0, "pwtest-sl-"+uuid.NewString()[:8]+":")
	c, err := cache.NewCache(cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = c.Close() })
	l := NewShareLinkLimiter(c, testShareLinkLimits, log.NewLogger(cfg))
	now := time.Date(2026, 12, 23, 10, 15, 20, 0, time.Local)
	l.now = func() time.Time { return now }
	// what is checked here is the counting, not the bound on each call: with
	// the race detector, on a busy CI runner running many packages at once,
	// the in-memory stand-in answers the last of 500 scripts sent together
	// later than the 500ms of production (which then refuses the try)
	l.timeout = 30 * time.Second
	return l, &now
}

// takeAll takes n tries at once, try i from ip(i); the tries taken.
func takeAll(t *testing.T, l *ShareLinkLimiter, linkID string, n int, ip func(int) string) []*ShareLinkTry {
	t.Helper()
	var (
		mu    sync.Mutex
		taken []*ShareLinkTry
		wg    sync.WaitGroup
	)
	start := make(chan struct{})
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			<-start
			try, wait, err := l.Take(context.Background(), linkID, "v1", ip(i))
			mu.Lock()
			defer mu.Unlock()
			switch {
			case err != nil:
				t.Errorf("try %d: %v", i, err)
			case try != nil && wait == 0:
				taken = append(taken, try)
			case try != nil || wait <= 0:
				t.Errorf("try %d: refused without a wait (%v)", i, wait)
			}
		}(i)
	}
	close(start)
	wg.Wait()
	return taken
}

func TestShareLinkLimiterTakeTogether(t *testing.T) {
	l, _ := newTestShareLinkLimiter(t)
	ctx := context.Background()

	// one address: 200 at once, as many taken as the address may try
	if got := takeAll(t, l, "link-a", 200, func(int) string { return "203.0.113.1" }); len(got) != 5 {
		t.Fatalf("one address: %d taken, want 5", len(got))
	}
	if wait, err := l.Blocked(ctx, "link-a", "v1", "203.0.113.1"); err != nil || wait <= 0 {
		t.Fatalf("blocked after: %v %v", wait, err)
	}
	// many addresses: 500 at once, as many as the link may be tried
	spread := func(i int) string { return fmt.Sprintf("198.18.%d.%d", i/250, 1+i%250) }
	if got := takeAll(t, l, "link-b", 500, spread); len(got) != 30 {
		t.Fatalf("many addresses: %d taken, want 30", len(got))
	}
	// a new password counts again from 0, for the link and for each address
	if try, wait, err := l.Take(ctx, "link-b", "v2", "198.18.0.1"); err != nil || try == nil || wait != 0 {
		t.Fatalf("new password: %v %v %v", try, wait, err)
	}
	if got := takeAll(t, l, "link-a", 200, func(int) string { return "203.0.113.1" }); len(got) != 0 {
		t.Fatalf("still locked with the same password: %d taken", len(got))
	}
	if wait, err := l.Blocked(ctx, "link-a", "v2", "203.0.113.1"); err != nil || wait != 0 {
		t.Fatalf("blocked after a new password: %v %v", wait, err)
	}
	// a try refused by the link gives back what its address took: that
	// address is not held up on another link
	if try, wait, err := l.Take(ctx, "link-b", "v1", "192.0.2.7"); err != nil || try != nil || wait <= 0 {
		t.Fatalf("link full: %v %v %v", try, wait, err)
	}
	if n, err := l.cache.Get(ctx, l.windows("link-b", "v1", "192.0.2.7")[0].key).Int64(); err == nil || n != 0 {
		t.Errorf("the address window of a refused try: %d %v", n, err)
	}
}

func TestShareLinkLimiterGiveBack(t *testing.T) {
	l, now := newTestShareLinkLimiter(t)
	ctx := context.Background()
	ip := "203.0.113.2"
	var held []*ShareLinkTry
	for i := 0; i < 4; i++ {
		try, wait, err := l.Take(ctx, "link-c", "v1", ip)
		if err != nil || wait != 0 {
			t.Fatalf("take %d: %v %v", i, wait, err)
		}
		held = append(held, try)
	}
	// right passwords: given back, as often as they come
	for i := 0; i < 10; i++ {
		try, wait, err := l.Take(ctx, "link-c", "v1", ip)
		if err != nil || wait != 0 {
			t.Fatalf("right %d: %v %v", i, wait, err)
		}
		try.GiveBack(ctx)
	}
	// so one try is left, and only one
	if got := takeAll(t, l, "link-c", 50, func(int) string { return ip }); len(got) != 1 {
		t.Fatalf("left: %d taken, want 1", len(got))
	}
	// a try given back after its window ended does not lower the next
	*now = now.Add(15 * time.Minute)
	next, _, err := l.Take(ctx, "link-c", "v1", ip)
	if err != nil || next == nil {
		t.Fatalf("next window: %v", err)
	}
	for _, try := range held {
		try.GiveBack(ctx)
	}
	w := l.windows("link-c", "v1", ip)[0]
	if n, err := l.cache.Get(ctx, w.key).Int64(); err != nil || n != 1 {
		t.Errorf("next window after old tries given back: %d %v", n, err)
	}
	// giving back twice, or to a window gone, creates nothing and goes
	// no lower than 0
	next.GiveBack(ctx)
	next.GiveBack(ctx)
	if n, err := l.cache.Exists(ctx, w.key).Result(); err != nil || n != 0 {
		t.Errorf("emptied window: exists %d %v", n, err)
	}
	// every window counted in expires
	if ttl, err := l.cache.TTL(ctx, l.windows("link-c", "v1", ip)[1].key).Result(); err != nil || ttl <= 0 {
		t.Errorf("link window ttl %v %v", ttl, err)
	}
}
