package ratelimit

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"

	"github.com/chaitin/panda-wiki/config"
	"github.com/chaitin/panda-wiki/log"
	"github.com/chaitin/panda-wiki/store/cache"
)

func newTestMCPLimiter(t *testing.T, limits MCPLimits) (*MCPLimiter, *miniredis.Miniredis, *time.Time) {
	mr := miniredis.RunT(t)
	cfg := &config.Config{Redis: config.RedisConfig{Addr: mr.Addr(), KeyPrefix: "pandawiki:"}}
	c, err := cache.NewCache(cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = c.Close() })
	l := NewMCPLimiter(c, limits, log.NewLogger(cfg))
	now := time.Date(2026, 12, 23, 10, 15, 20, 500e6, time.Local)
	l.SetClock(func() time.Time { return now })
	return l, mr, &now
}

func TestMCPLimiterCalls(t *testing.T) {
	l, mr, now := newTestMCPLimiter(t, DefaultMCPLimits)
	ctx := context.Background()
	for i := 0; i < 60; i++ {
		if d, err := l.AllowCall(ctx, "tok-a"); err != nil || !d.Allowed {
			t.Fatalf("call %d refused: %+v %v", i+1, d, err)
		}
	}
	d, err := l.AllowCall(ctx, "tok-a")
	if err != nil || d.Allowed || d.RetryAfter != 40*time.Second {
		t.Fatalf("61st call: %+v %v (want refused, retry after 40s)", d, err)
	}
	// per token
	if d, _ := l.AllowCall(ctx, "tok-b"); !d.Allowed {
		t.Fatal("another token refused")
	}
	// keys carry the prefix and expire
	keys := mr.Keys()
	if len(keys) != 2 || keys[0][:10] != "pandawiki:" || mr.TTL(keys[0]) <= 0 {
		t.Fatalf("keys %v ttl %v", keys, mr.TTL(keys[0]))
	}
	// the next minute starts over
	*now = now.Add(40 * time.Second)
	if d, _ := l.AllowCall(ctx, "tok-a"); !d.Allowed {
		t.Fatal("refused in the next minute")
	}
}

func TestMCPLimiterWrites(t *testing.T) {
	l, _, now := newTestMCPLimiter(t, DefaultMCPLimits)
	ctx := context.Background()
	for i := 0; i < 20; i++ {
		if d, err := l.AllowWrite(ctx, "tok"); err != nil || !d.Allowed {
			t.Fatalf("write %d refused: %+v %v", i+1, d, err)
		}
	}
	if d, _ := l.AllowWrite(ctx, "tok"); d.Allowed || d.RetryAfter != 40*time.Second {
		t.Fatalf("21st write in a minute: %+v", d)
	}
	// 500 a day: spread over minutes
	allowed := 20
	for allowed < 500 {
		*now = now.Add(time.Minute)
		for i := 0; i < 20 && allowed < 500; i++ {
			if d, _ := l.AllowWrite(ctx, "tok"); !d.Allowed {
				t.Fatalf("write %d of the day refused: %+v", allowed+1, d)
			}
			allowed++
		}
	}
	*now = now.Add(time.Minute)
	d, _ := l.AllowWrite(ctx, "tok")
	y, m, dd := now.Date()
	want := time.Date(y, m, dd+1, 0, 0, 0, 0, time.Local).Sub(*now)
	want = (want + time.Second - 1) / time.Second * time.Second
	if d.Allowed || d.RetryAfter != want {
		t.Fatalf("501st write of the day: %+v, want retry after %s", d, want)
	}
	// the next day starts over
	*now = time.Date(y, m, dd+1, 0, 0, 1, 0, time.Local)
	if d, _ := l.AllowWrite(ctx, "tok"); !d.Allowed {
		t.Fatalf("refused the next day: %+v", d)
	}
}

// Redis down: calls (reads) go through, writes are refused.
func TestMCPLimiterRedisDown(t *testing.T) {
	l, mr, _ := newTestMCPLimiter(t, DefaultMCPLimits)
	mr.Close()
	ctx := context.Background()
	d, err := l.AllowCall(ctx, "tok")
	if !d.Allowed || !errors.Is(err, ErrMCPLimiterUnavailable) {
		t.Fatalf("call with Redis down: %+v %v", d, err)
	}
	d, err = l.AllowWrite(ctx, "tok")
	if d.Allowed || !errors.Is(err, ErrMCPLimiterUnavailable) {
		t.Fatalf("write with Redis down: %+v %v", d, err)
	}
}

// Redis answering errors (not just unreachable) refuses writes too.
func TestMCPLimiterRedisError(t *testing.T) {
	l, mr, _ := newTestMCPLimiter(t, DefaultMCPLimits)
	mr.SetError("READONLY You can't write against a read only replica")
	d, err := l.AllowWrite(context.Background(), "tok")
	if d.Allowed || !errors.Is(err, ErrMCPLimiterUnavailable) {
		t.Fatalf("write with Redis erroring: %+v %v", d, err)
	}
	mr.SetError("")
	if d, err := l.AllowWrite(context.Background(), "tok"); !d.Allowed || err != nil {
		t.Fatalf("after recovery: %+v %v", d, err)
	}
}

func TestRetryRoundsUp(t *testing.T) {
	now := time.Date(2026, 1, 1, 0, 0, 59, 900e6, time.UTC)
	if d := untilNextMinute(now); d != time.Second {
		t.Fatalf("%s", d)
	}
	if d := untilNextMinute(time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)); d != time.Minute {
		t.Fatalf("%s", d)
	}
}
