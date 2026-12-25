package ratelimit

import (
	"context"
	"errors"
	"io"
	"net"
	"strconv"
	"sync/atomic"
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

// stallingRedis is a proxy to a miniredis that stops answering when
// stall is set (a Redis paused or stuck: the client then waits its own read
// timeout and retries, seconds).
func stallingRedis(t *testing.T) (addr string, stall *atomic.Bool) {
	mr := miniredis.RunT(t)
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	stall = &atomic.Bool{}
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			up, err := net.Dial("tcp", mr.Addr())
			if err != nil {
				_ = c.Close()
				return
			}
			go func() {
				buf := make([]byte, 4096)
				for {
					n, err := c.Read(buf)
					if err != nil {
						_ = up.Close()
						return
					}
					if !stall.Load() {
						_, _ = up.Write(buf[:n])
					}
				}
			}()
			go func() { _, _ = io.Copy(c, up); _ = c.Close() }()
		}
	}()
	t.Cleanup(func() { _ = ln.Close() })
	return ln.Addr().String(), stall
}

// A Redis that does not answer costs a call MCPRedisTimeout, not the
// client's seconds: calls go through, writes are refused.
func TestMCPLimiterRedisHangs(t *testing.T) {
	if MCPRedisTimeout != 500*time.Millisecond {
		t.Fatalf("MCPRedisTimeout %s, want 500ms", MCPRedisTimeout)
	}
	addr, stall := stallingRedis(t)
	cfg := &config.Config{Redis: config.RedisConfig{Addr: addr, KeyPrefix: "pandawiki:"}}
	c, err := cache.NewCache(cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = c.Close() })
	l := NewMCPLimiter(c, DefaultMCPLimits, log.NewLogger(cfg))
	stall.Store(true)
	ctx := context.Background()
	for name, f := range map[string]func() error{
		"call": func() error {
			d, err := l.AllowCall(ctx, "tok")
			if !d.Allowed {
				t.Error("call refused")
			}
			return err
		},
		"write": func() error {
			d, err := l.AllowWrite(ctx, "tok")
			if d.Allowed {
				t.Error("write allowed")
			}
			return err
		},
		"once": func() error {
			_, err := l.FirstThisMinute(ctx, "tok:x")
			return err
		},
	} {
		start := time.Now()
		err := f()
		if d := time.Since(start); d > MCPRedisTimeout+300*time.Millisecond {
			t.Errorf("%s took %s", name, d)
		}
		if err == nil {
			t.Errorf("%s: no error", name)
		}
	}
}

// FirstThisMinute: true once per key and minute.
func TestMCPLimiterFirstThisMinute(t *testing.T) {
	l, mr, now := newTestMCPLimiter(t, DefaultMCPLimits)
	ctx := context.Background()
	for i, want := range []bool{true, false, false} {
		if got, err := l.FirstThisMinute(ctx, "tok:revoked"); err != nil || got != want {
			t.Fatalf("%d: %v %v", i, got, err)
		}
	}
	if got, _ := l.FirstThisMinute(ctx, "tok:expired"); !got {
		t.Fatal("another key")
	}
	*now = now.Add(time.Minute)
	if got, _ := l.FirstThisMinute(ctx, "tok:revoked"); !got {
		t.Fatal("next minute")
	}
	if ttl := mr.TTL("pandawiki:mcp_once:tok:revoked:" + itoa(now.Unix()/60)); ttl <= 0 || ttl > 2*time.Minute {
		t.Fatalf("ttl %s", ttl)
	}
}

func itoa(n int64) string { return strconv.FormatInt(n, 10) }

func TestRetryRoundsUp(t *testing.T) {
	now := time.Date(2026, 1, 1, 0, 0, 59, 900e6, time.UTC)
	if d := untilNextMinute(now); d != time.Second {
		t.Fatalf("%s", d)
	}
	if d := untilNextMinute(time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)); d != time.Minute {
		t.Fatalf("%s", d)
	}
}

// The readers' MCP service: per person and minute, and day; searches also per
// knowledge base; wrong keys per address. Without Redis everything passes.
func TestMCPLimiterReaders(t *testing.T) {
	l, mr, now := newTestMCPLimiter(t, DefaultMCPLimits)
	ctx := context.Background()
	// pass: how many of n calls are allowed, and what the last was told
	pass := func(n int, f func() MCPDecision) (ok int, last MCPDecision) {
		for range n {
			if last = f(); last.Allowed {
				ok++
			}
		}
		return ok, last
	}
	call := func(who string) func() MCPDecision {
		return func() MCPDecision { return l.AllowReaderCall(ctx, who) }
	}
	search := func(who, kb string) func() MCPDecision {
		return func() MCPDecision { return l.AllowReaderSearch(ctx, who, kb) }
	}
	bad := func() MCPDecision { return l.AllowBadReaderKey(ctx, "203.0.113.7") }
	for name, c := range map[string]struct {
		want int
		f    func() MCPDecision
	}{"calls": {60, call("a")}, "calls of another": {60, call("b")}, "searches": {20, search("a", "kb")}, "wrong keys": {30, bad}} {
		if n, last := pass(c.want+5, c.f); n != c.want || last.RetryAfter != 40*time.Second {
			t.Errorf("%s: %d allowed, then %+v", name, n, last)
		}
	}
	total := 20
	for _, who := range []string{"b", "c", "d", "e", "f", "g"} {
		n, _ := pass(20, search(who, "kb"))
		total += n
	}
	if n, _ := pass(1, search("a2", "kb2")); total != 120 || n != 1 {
		t.Errorf("%d searches of a knowledge base in a minute; another one: %d", total, n)
	}
	for _, k := range mr.Keys() {
		if mr.TTL(k) <= 0 {
			t.Errorf("%s does not expire", k)
		}
	}

	// 60 calls so far; the day ends at midnight
	total = 60
	var last MCPDecision
	for range 40 {
		*now = now.Add(time.Minute)
		var n int
		n, last = pass(60, call("a"))
		total += n
	}
	midnight := time.Date(2026, 12, 24, 0, 0, 0, 0, time.Local)
	if total != 2000 || last.Allowed || last.RetryAfter < midnight.Sub(*now) || last.RetryAfter > midnight.Sub(*now)+time.Second {
		t.Errorf("%d calls in a day, then %+v", total, last)
	}
	*now = midnight
	if n, _ := pass(1, call("a")); n != 1 {
		t.Error("refused the next day")
	}

	mr.SetError("LOADING")
	for name, f := range map[string]func() MCPDecision{"calls": call("a"), "searches": search("a", "kb"), "wrong keys": bad} {
		if n, _ := pass(70, f); n != 70 {
			t.Errorf("%s without Redis: %d of 70", name, n)
		}
	}
}
