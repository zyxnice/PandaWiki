package usecase

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/chaitin/panda-wiki/domain"
	"github.com/chaitin/panda-wiki/log"
)

// Requests for the same figures share one scan, and its result is kept.
func TestStatShareOneScan(t *testing.T) {
	var share statShare[int]
	slots := make(chan struct{}, 2)
	var scans atomic.Int32
	get := func(key string, age time.Duration) int {
		v, err := share.get(context.Background(), slots, key, age, func(context.Context) (int, error) {
			time.Sleep(20 * time.Millisecond)
			return int(scans.Add(1)), nil
		})
		if err != nil {
			t.Error(err)
		}
		return v
	}
	var wg sync.WaitGroup
	for range 20 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if v := get("a", time.Minute); v != 1 {
				t.Errorf("result of scan %d, want the first", v)
			}
		}()
	}
	wg.Wait()
	if v := get("b", time.Nanosecond); v != 2 { // another key: another scan
		t.Fatalf("scan %d", v)
	}
	time.Sleep(time.Millisecond)
	if v := get("b", time.Minute); v != 3 { // too old: scanned again
		t.Fatalf("scan %d", v)
	}
	// results that are too old are dropped when another one is added
	get("c", time.Nanosecond)
	time.Sleep(time.Millisecond)
	get("d", time.Minute)
	if _, ok := share.entries["c"]; ok || len(share.entries) != 3 {
		t.Fatalf("kept %d results", len(share.entries))
	}
}

// Adding a result looks at how old the others are, also at one that another
// request just wrote (go test -race fails if that is not synchronized).
func TestStatShareDropsWhileScanning(t *testing.T) {
	var share statShare[int]
	slots := make(chan struct{}, 2)
	quick := func(context.Context) (int, error) { return 1, nil }
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		if _, err := share.get(context.Background(), slots, "a", time.Minute, quick); err != nil {
			t.Error(err)
		}
	}()
	time.Sleep(20 * time.Millisecond) // waiting for the goroutine would synchronize
	if _, err := share.get(context.Background(), slots, "b", time.Minute, quick); err != nil {
		t.Error(err)
	}
	wg.Wait()
	if len(share.entries) != 2 {
		t.Errorf("kept %d results", len(share.entries))
	}
}

// At most as many scans as there are slots run at once; a request that does
// not get one in time is told so instead of queueing on.
func TestStatShareSlots(t *testing.T) {
	old := statScanWait
	t.Cleanup(func() { statScanWait = old })
	var share statShare[int]
	slots := newStatScans().slots // 2: the pool has 10 connections for everything
	var running, most atomic.Int32
	scan := func(context.Context) (int, error) {
		n := running.Add(1)
		for m := most.Load(); n > m && !most.CompareAndSwap(m, n); m = most.Load() {
		}
		time.Sleep(10 * time.Millisecond)
		running.Add(-1)
		return 1, nil
	}
	var wg sync.WaitGroup
	for i := range 10 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if _, err := share.get(context.Background(), slots, fmt.Sprint(i), time.Minute, scan); err != nil {
				t.Error(err)
			}
		}()
	}
	wg.Wait()
	if most.Load() != 2 {
		t.Fatalf("%d scans at once, want 2", most.Load())
	}

	statScanWait = 20 * time.Millisecond
	slots <- struct{}{}
	slots <- struct{}{}
	if _, err := share.get(context.Background(), slots, "busy", time.Minute, scan); !errors.Is(err, domain.ErrStatBusy) {
		t.Fatalf("no free slot: %v", err)
	}
	// a visitor who leaves stops waiting
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := share.get(ctx, slots, "busy", time.Minute, scan); !errors.Is(err, context.Canceled) && !errors.Is(err, domain.ErrStatBusy) {
		t.Fatalf("cancelled: %v", err)
	}
	<-slots
	if v, err := share.get(context.Background(), slots, "busy", time.Minute, scan); err != nil || v != 1 {
		t.Fatalf("after a slot is free: %d %v", v, err)
	}
	if len(slots) != 1 {
		t.Fatalf("%d slots in use after the scan", len(slots)-1)
	}
}

// The requests of one page do not queue up behind a scan that does not get
// done: each waits statScanWait at most, from when it came in, and those
// that are let through get the error instead of scanning again.
func TestStatShareFailedScanIsShared(t *testing.T) {
	old := statScanWait
	t.Cleanup(func() { statScanWait = old })
	failed := errors.New("read failed")
	for _, tc := range []struct {
		name       string
		wait, scan time.Duration
		others     error // what the requests that did not scan get
	}{
		{"scan shorter than the wait", 10 * time.Second, 200 * time.Millisecond, failed},
		{"scan longer than the wait", 100 * time.Millisecond, 400 * time.Millisecond, domain.ErrStatBusy},
	} {
		t.Run(tc.name, func(t *testing.T) {
			statScanWait = tc.wait
			var share statShare[int]
			slots := make(chan struct{}, 2)
			var scans, others atomic.Int32
			start := time.Now()
			var wg sync.WaitGroup
			for range 6 {
				wg.Add(1)
				go func() {
					defer wg.Done()
					_, err := share.get(context.Background(), slots, "a", time.Minute, func(context.Context) (int, error) {
						scans.Add(1)
						time.Sleep(tc.scan)
						return 0, failed
					})
					if errors.Is(err, tc.others) {
						others.Add(1)
					} else if !errors.Is(err, failed) {
						t.Errorf("got %v", err)
					}
				}()
			}
			wg.Wait()
			if n := scans.Load(); n != 1 {
				t.Errorf("%d scans, want 1", n)
			}
			if n := others.Load(); n < 5 {
				t.Errorf("%d requests got %v, want the 5 that did not scan", n, tc.others)
			}
			if took := time.Since(start); took > 2*tc.scan {
				t.Errorf("the last request was answered after %v, one scan takes %v", took, tc.scan)
			}
		})
	}
}

// Requests waiting for a slot do not add up their waiting times either.
func TestStatShareBusyTogether(t *testing.T) {
	old := statScanWait
	t.Cleanup(func() { statScanWait = old })
	statScanWait = 200 * time.Millisecond
	var share statShare[int]
	slots := make(chan struct{}, 1)
	slots <- struct{}{}
	start := time.Now()
	var wg sync.WaitGroup
	for range 6 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if _, err := share.get(context.Background(), slots, "a", time.Minute, func(context.Context) (int, error) { return 1, nil }); !errors.Is(err, domain.ErrStatBusy) {
				t.Errorf("got %v", err)
			}
		}()
	}
	wg.Wait()
	if took := time.Since(start); took > 2*statScanWait {
		t.Errorf("the last request was answered after %v, each waits %v", took, statScanWait)
	}
}

// A failed scan is only kept for a moment, and not at all when it failed
// because its visitor left.
func TestStatShareFailedScan(t *testing.T) {
	var share statShare[int]
	slots := make(chan struct{}, 1)
	failed := errors.New("read failed")
	if _, err := share.get(context.Background(), slots, "a", time.Minute, func(context.Context) (int, error) { return 0, failed }); !errors.Is(err, failed) {
		t.Fatal(err)
	}
	works := func(context.Context) (int, error) { return 7, nil }
	if _, err := share.get(context.Background(), slots, "a", time.Minute, works); !errors.Is(err, failed) {
		t.Fatalf("right after the failure: %v", err)
	}
	if left := time.Until(share.entries["a"].expires); left <= 0 || left > 5*time.Second {
		t.Fatalf("the failure is kept for %v", left)
	}
	share.entries["a"].expires = time.Now()
	if v, err := share.get(context.Background(), slots, "a", time.Minute, works); err != nil || v != 7 {
		t.Fatalf("scanned again: %d %v", v, err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	if _, err := share.get(ctx, slots, "b", time.Minute, func(ctx context.Context) (int, error) {
		cancel()
		return 0, ctx.Err()
	}); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	if v, err := share.get(context.Background(), slots, "b", time.Minute, works); err != nil || v != 7 {
		t.Fatalf("after the visitor of the scan left: %d %v", v, err)
	}
}

// getSoon does not wait for a slow scan; the scan goes on without its
// request and later ones get the result.
func TestStatShareSoon(t *testing.T) {
	var share statShare[int]
	slots := make(chan struct{}, 1)
	const wait = 30 * time.Millisecond
	var scans atomic.Int32
	finish := make(chan struct{})
	soon := func(ctx context.Context, key string, scan func(context.Context) (int, error)) (int, error) {
		t.Helper()
		start := time.Now()
		v, err := share.getSoon(ctx, wait, time.Minute, slots, key, time.Minute, scan)
		if took := time.Since(start); took > 20*wait {
			t.Errorf("answered after %v", took)
		}
		return v, err
	}
	slow := func(ctx context.Context) (int, error) {
		scans.Add(1)
		select {
		case <-finish:
			return 7, nil
		case <-ctx.Done():
			return 0, ctx.Err()
		}
	}
	// the first request leaves, too
	ctx, cancel := context.WithCancel(context.Background())
	if _, err := soon(ctx, "a", slow); !errors.Is(err, domain.ErrStatBusy) {
		t.Fatalf("slow scan: %v", err)
	}
	cancel()
	// the same figure, and another one that gets no slot
	for _, key := range []string{"a", "b"} {
		if _, err := soon(context.Background(), key, slow); !errors.Is(err, domain.ErrStatBusy) {
			t.Fatalf("%s while it is scanned: %v", key, err)
		}
	}
	close(finish)
	deadline := time.Now().Add(5 * time.Second)
	v, err := soon(context.Background(), "a", slow)
	for ; err != nil && time.Now().Before(deadline); v, err = soon(context.Background(), "a", slow) {
		time.Sleep(time.Millisecond)
	}
	if v != 7 || err != nil || scans.Load() != 1 {
		t.Fatalf("after the scan: %d %v, %d scans", v, err, scans.Load())
	}

	// a scan is given up after the limit; the failure is kept as well, so
	// that a database that is too slow is not asked again at once
	var tries atomic.Int32
	hangs := func(ctx context.Context) (int, error) {
		tries.Add(1)
		<-ctx.Done()
		return 0, ctx.Err()
	}
	for range 3 {
		if _, err := share.getSoon(context.Background(), 5*time.Second, wait, slots, "c", time.Minute, hangs); !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("scan over the limit: %v", err)
		}
	}
	if tries.Load() != 1 || len(slots) != 0 {
		t.Fatalf("%d scans, %d slots in use", tries.Load(), len(slots))
	}
	// a scan that is quick is waited for
	if v, err := soon(context.Background(), "d", func(context.Context) (int, error) { return 3, nil }); v != 3 || err != nil {
		t.Fatalf("quick scan: %d %v", v, err)
	}
}

// Opening documents counts the visits of two of them at once, not more; the
// next one opens without the number, and soon.
func TestPageViewsSlots(t *testing.T) {
	if nodeViewsWait > time.Second {
		t.Errorf("a document waits up to %v for its page views", nodeViewsWait)
	}
	old := nodeViewsWait
	t.Cleanup(func() { nodeViewsWait = old })
	nodeViewsWait = 20 * time.Millisecond
	// without a repository: counting would panic
	u := NewNodeUsecase(nil, nil, nil, nil, nil, nil, nil, nil, &log.Logger{Logger: slog.Default()}, nil, nil, nil, nil, nil)
	for range 2 {
		select {
		case u.viewSlots <- struct{}{}:
		default:
			t.Fatal("less than two slots")
		}
	}
	start := time.Now()
	if views := u.pageViews(context.Background(), "kb", "doc"); views != 0 {
		t.Fatalf("%d page views", views)
	}
	if took := time.Since(start); took > time.Second {
		t.Fatalf("opened after %v", took)
	}
}

func TestTopCounts(t *testing.T) {
	a := map[string]int64{"": 99, "x": 1}
	b := map[string]int64{"x": 2, "b": 3, "a": 3}
	for i := range 12 {
		b[fmt.Sprintf("z%02d", i)] = 1
	}
	for range 20 { // equal counts keep one order, whatever the map order is
		got := topCounts(a, b)
		if len(got) != 10 || fmt.Sprint(got[:4]) != "[{a 3} {b 3} {x 3} {z00 1}]" {
			t.Fatalf("%v", got)
		}
	}
	if a["x"] != 1 { // the shared results are not changed
		t.Fatal("input changed")
	}
	if got := topCounts(nil); got == nil || len(got) != 0 {
		t.Fatalf("no counts: %#v", got)
	}
}
