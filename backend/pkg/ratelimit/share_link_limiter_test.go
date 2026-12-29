package ratelimit

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/redis/go-redis/v9"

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
	// tries refused while others are being compared wait less here
	l.busyWait, l.retryEvery = 300*time.Millisecond, 10*time.Millisecond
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
	if n, err := l.cache.HGet(ctx, l.windows("link-b", "v1", "192.0.2.7")[0].key, "n").Int64(); err == nil || n != 0 {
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
	// every window counted in expires
	for _, w := range l.windows("link-c", "v1", ip) {
		if ttl, err := l.cache.TTL(ctx, w.key).Result(); err != nil || ttl <= 0 {
			t.Errorf("window ttl %v %v", ttl, err)
		}
	}
	for _, try := range held {
		try.GiveBack(ctx)
	}
	w := l.windows("link-c", "v1", ip)[0]
	if n, err := l.count(ctx, w); err != nil || n != 1 {
		t.Errorf("next window after old tries given back: %d %v", n, err)
	}
	// giving back twice, or to a window gone, creates nothing and goes
	// no lower than 0
	next.GiveBack(ctx)
	next.GiveBack(ctx)
	if n, err := l.cache.Exists(ctx, w.key).Result(); err != nil || n != 0 {
		t.Errorf("emptied window: exists %d %v", n, err)
	}
}

// People behind one address typing the password at the same time: a window
// full of tries still being compared is waited for (they may be right and
// give their places back); full of wrong ones refuses at once.
func TestShareLinkLimiterBusyWaits(t *testing.T) {
	l, _ := newTestShareLinkLimiter(t)
	l.busyWait = 3 * time.Second
	ctx := context.Background()
	ip := "203.0.113.3"
	take := func() (*ShareLinkTry, time.Duration, time.Duration) {
		t.Helper()
		start := time.Now()
		try, wait, err := l.Take(ctx, "link-d", "v1", ip)
		if err != nil {
			t.Fatal(err)
		}
		return try, wait, time.Since(start)
	}
	var held []*ShareLinkTry
	for i := 0; i < testShareLinkLimits.ClientFailures; i++ {
		try, _, _ := take()
		held = append(held, try)
	}
	// the sixth waits until one of them was right
	got := make(chan *ShareLinkTry)
	go func() {
		try, _, _ := l.Take(ctx, "link-d", "v1", ip)
		got <- try
	}()
	time.Sleep(100 * time.Millisecond)
	select {
	case <-got:
		t.Fatal("taken while the window was full")
	default:
	}
	held[0].GiveBack(ctx)
	sixth := <-got
	if sixth == nil {
		t.Fatal("not taken after a place was given back")
	}
	// all of them wrong: the next is refused at once
	for _, try := range append(held[1:], sixth) {
		try.Wrong(ctx)
	}
	if try, wait, took := take(); try != nil || wait <= 0 || took > time.Second {
		t.Fatalf("full of wrong ones: %v %v after %v", try, wait, took)
	}
	if wait, err := l.Blocked(ctx, "link-d", "v1", ip); err != nil || wait <= 0 {
		t.Fatalf("blocked: %v %v", wait, err)
	}

	// tries being compared that never end: waited for busyWait only
	l.busyWait = 200 * time.Millisecond
	other := "203.0.113.4"
	for i := 0; i < testShareLinkLimits.ClientFailures; i++ {
		if try, _, err := l.Take(ctx, "link-d", "v1", other); err != nil || try == nil {
			t.Fatalf("take %d: %v", i, err)
		}
	}
	start := time.Now()
	if try, wait, err := l.Take(ctx, "link-d", "v1", other); err != nil || try != nil || wait <= 0 || time.Since(start) < 200*time.Millisecond {
		t.Fatalf("waited %v: %v %v %v", time.Since(start), try, wait, err)
	}
	// with enough tries waiting already, the next is refused at once
	for i := 0; i < cap(l.waiters); i++ {
		l.waiters <- struct{}{}
	}
	start = time.Now()
	if try, wait, err := l.Take(ctx, "link-d", "v1", other); err != nil || try != nil || wait <= 0 || time.Since(start) > 100*time.Millisecond {
		t.Fatalf("with every waiting place taken: %v %v %v after %v", try, wait, err, time.Since(start))
	}
	for i := 0; i < cap(l.waiters); i++ {
		<-l.waiters
	}
	// a visitor who goes away stops waiting
	cctx, cancel := context.WithTimeout(ctx, 50*time.Millisecond)
	defer cancel()
	if _, _, err := l.Take(cctx, "link-d", "v1", other); err == nil {
		t.Fatal("still waiting after the visitor went away")
	}
}

// A try taken and never ended (the service stopped while comparing): it
// stops counting soon, not at the end of the window; a wrong password told
// after that still counts; and what an earlier version left counted as
// being compared when it stopped is not counted.
func TestShareLinkLimiterAbandoned(t *testing.T) {
	l, now := newTestShareLinkLimiter(t)
	ctx := context.Background()
	ip := "203.0.113.5"
	take := func(what string) *ShareLinkTry {
		t.Helper()
		try, wait, err := l.Take(ctx, "link-e", "v1", ip)
		if err != nil || try == nil || wait != 0 {
			t.Fatalf("%s: %v %v %v", what, try, wait, err)
		}
		return try
	}
	refused := func(what string) {
		t.Helper()
		if try, wait, err := l.Take(ctx, "link-e", "v1", ip); err != nil || try != nil || wait <= 0 {
			t.Fatalf("%s: %v %v %v", what, try, wait, err)
		}
	}
	for i := 0; i < testShareLinkLimits.ClientFailures; i++ {
		take(fmt.Sprintf("take %d", i)) // never ended
	}
	*now = now.Add(10 * time.Second)
	refused("10 seconds later, still being compared")
	*now = now.Add(time.Minute)
	if wait, err := l.Blocked(ctx, "link-e", "v1", ip); err != nil || wait != 0 {
		t.Fatalf("blocked by tries ended long ago: %v %v", wait, err)
	}
	got := takeAll(t, l, "link-e", 50, func(int) string { return ip })
	if len(got) != testShareLinkLimits.ClientFailures {
		t.Fatalf("a minute later: %d taken, want %d", len(got), testShareLinkLimits.ClientFailures)
	}
	// those no longer counting were removed
	for _, w := range l.windows("link-e", "v1", ip) {
		fields, err := l.cache.HGetAll(ctx, w.key).Result()
		if err != nil || len(fields) != testShareLinkLimits.ClientFailures {
			t.Fatalf("fields left in %s: %v %v", w.key, fields, err)
		}
	}
	for _, try := range got {
		try.GiveBack(ctx)
	}

	// a wrong password told after its try stopped counting, and was removed
	// by another try meanwhile, counts
	late := take("late")
	*now = now.Add(time.Minute)
	take("another").GiveBack(ctx)
	late.Wrong(ctx)
	if n, err := l.count(ctx, l.windows("link-e", "v1", ip)[0]); err != nil || n != 1 {
		t.Fatalf("the late wrong one: %d %v", n, err)
	}
	for i := 1; i < testShareLinkLimits.ClientFailures; i++ {
		take(fmt.Sprintf("after the late one %d", i)).Wrong(ctx)
	}
	refused("the late wrong one and 4 more")

	// what an earlier version left: 5 counted, 2 of them being compared
	other := "203.0.113.6"
	key := l.windows("link-e", "v1", other)[0].key
	old := redis.NewScript(`redis.call('HSET', KEYS[1], 'n', ARGV[1], 'p', ARGV[2]) return 1`)
	if err := l.cache.RunScript(ctx, old, key, 5, 2).Err(); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 2; i++ {
		if try, wait, err := l.Take(ctx, "link-e", "v1", other); err != nil || try == nil || wait != 0 {
			t.Fatalf("left by an earlier version, take %d: %v %v %v", i, try, wait, err)
		}
	}
	if try, wait, err := l.Take(ctx, "link-e", "v1", other); err != nil || try != nil || wait <= 0 {
		t.Fatalf("left by an earlier version, the third: %v %v %v", try, wait, err)
	}
}

// failScripts makes the next n scripts fail, as when Redis cannot be
// reached; failed counts them. Only those on a key containing key, when
// set; with done, each is carried out first and its answer lost, as when
// Redis answers too late.
type failScripts struct {
	mu        sync.Mutex
	n, failed int
	key       string
	done      bool
}

func (h *failScripts) set(n int) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.n, h.failed = n, 0
}

func (h *failScripts) count() int {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.failed
}

func (h *failScripts) DialHook(next redis.DialHook) redis.DialHook { return next }

func (h *failScripts) ProcessHook(next redis.ProcessHook) redis.ProcessHook {
	return func(ctx context.Context, cmd redis.Cmder) error {
		if name := cmd.Name(); name == "evalsha" || name == "eval" {
			h.mu.Lock()
			done := h.done
			h.mu.Unlock()
			if done {
				// carried out first (a script not loaded yet is not: it is
				// sent again in full, which comes here too)
				if err := next(ctx, cmd); err != nil {
					return err
				}
			}
			h.mu.Lock()
			fail := h.n > 0 && (h.key == "" || slices.ContainsFunc(cmd.Args(), func(a any) bool {
				k, ok := a.(string)
				return ok && strings.Contains(k, h.key)
			}))
			if fail {
				h.n--
				h.failed++
			}
			h.mu.Unlock()
			if fail {
				err := errors.New("redis is away")
				cmd.SetErr(err)
				return err
			}
			if done {
				return nil
			}
		}
		return next(ctx, cmd)
	}
}

func (h *failScripts) ProcessPipelineHook(next redis.ProcessPipelineHook) redis.ProcessPipelineHook {
	return next
}

// A wrong password Redis could not be told of is told again, without the
// request waiting, until the try stops counting as being compared.
func TestShareLinkLimiterWrongRetried(t *testing.T) {
	l, _ := newTestShareLinkLimiter(t)
	l.wrongRetry = 20 * time.Millisecond
	h := &failScripts{}
	l.cache.AddHook(h)
	ctx := context.Background()
	ip := "203.0.113.7"
	wrong := func(key string) int64 {
		n, err := l.cache.HGet(ctx, key, "n").Int64()
		if err != nil && !errors.Is(err, redis.Nil) {
			t.Fatal(err)
		}
		return n
	}
	try, _, err := l.Take(ctx, "link-f", "v1", ip)
	if err != nil || try == nil {
		t.Fatal(err)
	}
	h.set(5) // both windows now, and 3 tries after
	start := time.Now()
	try.Wrong(ctx)
	if took := time.Since(start); took > 200*time.Millisecond {
		t.Fatalf("the request waited %v", took)
	}
	keys := l.windows("link-f", "v1", ip)
	for deadline := time.Now().Add(2 * time.Second); wrong(keys[0].key) != 1 || wrong(keys[1].key) != 1; {
		if time.Now().After(deadline) {
			t.Fatalf("not counted after retrying: %d %d (%d failed)", wrong(keys[0].key), wrong(keys[1].key), h.count())
		}
		time.Sleep(10 * time.Millisecond)
	}

	// Redis away until the lease ends: given up then
	l.lease = 200 * time.Millisecond
	other := "203.0.113.8"
	try, _, err = l.Take(ctx, "link-f", "v1", other)
	if err != nil || try == nil {
		t.Fatal(err)
	}
	h.set(1000)
	try.Wrong(ctx)
	time.Sleep(400 * time.Millisecond)
	tried := h.count()
	time.Sleep(200 * time.Millisecond)
	if h.count() != tried || tried > 2*(int(l.lease/l.wrongRetry)+1) {
		t.Fatalf("still trying after the lease: %d then %d", tried, h.count())
	}
	h.set(0)
	if n := wrong(l.windows("link-f", "v1", other)[0].key); n != 0 {
		t.Fatalf("counted: %d", n)
	}
}

// A comparison must start long enough before its try stops counting for
// it to be over by then: else another try could take its place meanwhile.
func TestShareLinkLimiterLeaseLimits(t *testing.T) {
	l, now := newTestShareLinkLimiter(t)
	if l.lease-l.compareWithin < 10*time.Second || l.wrongRetry >= l.lease-l.compareWithin {
		t.Fatalf("lease %v, comparison within %v, retries every %v", l.lease, l.compareWithin, l.wrongRetry)
	}
	try, _, err := l.Take(context.Background(), "link-g", "v1", "203.0.113.9")
	if err != nil || try == nil {
		t.Fatal(err)
	}
	if got := try.CompareBy().Sub(*now); got != l.compareWithin {
		t.Fatalf("compare by %v after taking", got)
	}
	try.GiveBack(context.Background())
}

// A wrong password whose telling was carried out but answered too late is
// counted once, not again with each telling after.
func TestShareLinkLimiterWrongAnsweredLate(t *testing.T) {
	l, _ := newTestShareLinkLimiter(t)
	l.wrongRetry = 10 * time.Millisecond
	h := &failScripts{done: true}
	l.cache.AddHook(h)
	ctx := context.Background()
	ip := "203.0.113.10"
	try, _, err := l.Take(ctx, "link-h", "v1", ip)
	if err != nil || try == nil {
		t.Fatal(err)
	}
	h.set(4) // both windows, and the first two tellings again
	try.Wrong(ctx)
	time.Sleep(300 * time.Millisecond)
	for _, w := range l.windows("link-h", "v1", ip) {
		if n, err := l.cache.HGet(ctx, w.key, "n").Int64(); err != nil || n != 1 {
			t.Errorf("%s: %d %v", w.key, n, err)
		}
		if fields, err := l.cache.HGetAll(ctx, w.key).Result(); err != nil || len(fields) != 1 {
			t.Errorf("%s: %v %v", w.key, fields, err)
		}
	}
	if h.count() < 3 {
		t.Fatalf("not told again: %d", h.count())
	}
}

// A window Redis keeps failing to be told of does not keep the other from
// being told.
func TestShareLinkLimiterWrongRetriedEach(t *testing.T) {
	l, _ := newTestShareLinkLimiter(t)
	l.wrongRetry = 10 * time.Millisecond
	h := &failScripts{}
	l.cache.AddHook(h)
	ctx := context.Background()
	ip := "203.0.113.11"
	try, _, err := l.Take(ctx, "link-i", "v1", ip)
	if err != nil || try == nil {
		t.Fatal(err)
	}
	windows := l.windows("link-i", "v1", ip)
	// the window of the client first, then that of the link: both fail at
	// first, the client one always
	h.mu.Lock()
	h.n, h.key = 1000, "share_link_try_"
	h.mu.Unlock()
	go func() {
		time.Sleep(50 * time.Millisecond)
		h.mu.Lock()
		h.key = "share_link_try_client:"
		h.mu.Unlock()
	}()
	try.Wrong(ctx)
	for deadline := time.Now().Add(2 * time.Second); ; time.Sleep(10 * time.Millisecond) {
		n, err := l.cache.HGet(ctx, windows[1].key, "n").Int64()
		if err == nil && n == 1 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("the window of the link not told: %d %v", n, err)
		}
	}
	if n, err := l.cache.HGet(ctx, windows[0].key, "n").Int64(); !errors.Is(err, redis.Nil) {
		t.Fatalf("the window of the client: %d %v", n, err)
	}
}
