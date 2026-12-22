package builtin

import (
	"context"
	"sync"
	"time"
)

// writeLimiter paces writes so that a process stays under rowsPerSec and
// bytesPerSec on average: each write reserves the time its rows and bytes
// cost at those rates, and waits until the writes before it have used up
// theirs. It keeps a full re-learn (all documents re-indexed, a dataset
// purged) from flooding the shared MySQL instance and its replicas.
type writeLimiter struct {
	rows, bytes float64 // per second; 0 = unlimited

	mu   sync.Mutex
	next time.Time
}

func newWriteLimiter(rowsPerSec, bytesPerSec int) *writeLimiter {
	return &writeLimiter{rows: float64(rowsPerSec), bytes: float64(bytesPerSec)}
}

func (l *writeLimiter) cost(rows, bytes int) time.Duration {
	var sec float64
	if l.rows > 0 {
		sec = float64(rows) / l.rows
	}
	if l.bytes > 0 {
		sec = max(sec, float64(bytes)/l.bytes)
	}
	return time.Duration(sec * float64(time.Second))
}

// wait blocks until a write of rows/bytes may start.
func (l *writeLimiter) wait(ctx context.Context, rows, bytes int) error {
	if l == nil || (l.rows <= 0 && l.bytes <= 0) {
		return ctx.Err()
	}
	l.mu.Lock()
	now := time.Now()
	if l.next.Before(now) {
		l.next = now
	}
	at := l.next
	l.next = l.next.Add(l.cost(rows, bytes))
	l.mu.Unlock()
	d := time.Until(at)
	if d <= 0 {
		return ctx.Err()
	}
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}
