package usecase

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/chaitin/panda-wiki/domain"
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

// A scan that fails is not kept: the next request scans again.
func TestStatShareFailedScan(t *testing.T) {
	var share statShare[int]
	slots := make(chan struct{}, 1)
	failed := errors.New("read failed")
	if _, err := share.get(context.Background(), slots, "a", time.Minute, func(context.Context) (int, error) { return 0, failed }); !errors.Is(err, failed) {
		t.Fatal(err)
	}
	if v, err := share.get(context.Background(), slots, "a", time.Minute, func(context.Context) (int, error) { return 7, nil }); err != nil || v != 7 {
		t.Fatalf("%d %v", v, err)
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
