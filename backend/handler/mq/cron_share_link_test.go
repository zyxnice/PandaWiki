package mq

import (
	"context"
	"errors"
	"testing"
	"time"
)

type fakeVisits struct {
	left    int64
	calls   int
	failAt  int
	befores []time.Time
}

func (f *fakeVisits) DeleteVisitsBefore(_ context.Context, before time.Time, batch int) (int64, error) {
	f.calls++
	f.befores = append(f.befores, before)
	if f.calls == f.failAt {
		return 0, errors.New("down")
	}
	n := min(f.left, int64(batch))
	f.left -= n
	return n, nil
}

func TestCleanupShareLinkVisits(t *testing.T) {
	before := time.Now().Add(-90 * 24 * time.Hour)
	f := &fakeVisits{left: 2*shareLinkVisitBatch + 7}
	n, err := cleanupShareLinkVisits(context.Background(), f, before, 0)
	if err != nil || n != 2*shareLinkVisitBatch+7 || f.calls != 3 || !f.befores[2].Equal(before) {
		t.Fatalf("deleted %d in %d batches: %v", n, f.calls, err)
	}
	// stops at the first failure, with what was deleted before it
	f = &fakeVisits{left: 5 * shareLinkVisitBatch, failAt: 2}
	if n, err := cleanupShareLinkVisits(context.Background(), f, before, 0); err == nil || n != shareLinkVisitBatch {
		t.Fatalf("failure: %d %v", n, err)
	}
	// never more than shareLinkVisitBatches a night
	f = &fakeVisits{left: int64(shareLinkVisitBatches+5) * shareLinkVisitBatch}
	if _, err := cleanupShareLinkVisits(context.Background(), f, before, 0); err != nil || f.calls != shareLinkVisitBatches {
		t.Fatalf("%d batches: %v", f.calls, err)
	}
}
