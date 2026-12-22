package builtin

import "time"

// changeTracker follows the change log, whose ids come from AUTO_INCREMENT.
// Ids are handed out at insert but become visible at commit, so a reader can
// see id 11 before id 10. The tracker therefore keeps a watermark below
// which everything is applied, remembers which ids above it it has seen,
// and waits up to gapTimeout for a missing id before giving up on it (ids
// of rolled-back inserts never appear).
type changeTracker struct {
	inited    bool
	watermark int64
	seen      map[int64]bool
	gapSince  map[int64]time.Time
	lastSync  time.Time
}

const (
	gapTimeout = 30 * time.Second
	maxGapSpan = 10000
)

func (t *changeTracker) reset(watermark int64) {
	t.inited = true
	t.watermark = watermark
	t.seen = map[int64]bool{}
	t.gapSince = map[int64]time.Time{}
}

// observe takes a page of changes with id > watermark and returns the ones
// not applied before.
func (t *changeTracker) observe(changes []Change, now time.Time) []Change {
	var fresh []Change
	var maxID int64
	for _, c := range changes {
		if c.ID > maxID {
			maxID = c.ID
		}
		if c.ID <= t.watermark || t.seen[c.ID] {
			continue
		}
		t.seen[c.ID] = true
		fresh = append(fresh, c)
	}
	if maxID-t.watermark > maxGapSpan {
		// A huge jump (e.g. after a restore): do not track every hole.
		t.reset(maxID)
		return fresh
	}
	for id := t.watermark + 1; id < maxID; id++ {
		if !t.seen[id] {
			if _, ok := t.gapSince[id]; !ok {
				t.gapSince[id] = now
			}
		}
	}
	for {
		next := t.watermark + 1
		if t.seen[next] {
			delete(t.seen, next)
			t.watermark = next
			continue
		}
		if since, ok := t.gapSince[next]; ok && now.Sub(since) > gapTimeout {
			delete(t.gapSince, next)
			t.watermark = next
			continue
		}
		break
	}
	for id := range t.gapSince {
		if id <= t.watermark || t.seen[id] {
			delete(t.gapSince, id)
		}
	}
	return fresh
}

// forget un-sees changes whose application failed so they are retried.
func (t *changeTracker) forget(changes []Change) {
	for _, c := range changes {
		if c.ID <= t.watermark {
			// already passed: step back so the next poll returns it again
			t.watermark = c.ID - 1
		}
		delete(t.seen, c.ID)
	}
}
