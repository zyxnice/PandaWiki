package builtin

import (
	"slices"
	"time"
)

// changeTracker follows the change log, whose ids come from AUTO_INCREMENT.
// Ids are handed out at insert but become visible at commit, so a reader can
// see id 11 before id 10. The tracker reads forward from cursor (the highest
// id read) and remembers the ids it jumped over as gaps; the engine asks for
// those again by id until they show up or gapTimeout passes (ids of
// rolled-back inserts, or of auto_increment_increment > 1, never appear).
type changeTracker struct {
	inited   bool
	cursor   int64
	gaps     map[int64]time.Time // id -> first noticed missing
	lastSync time.Time
	skipped  int // gaps given up since the last report
}

const (
	// gapTimeout: how long a transaction may take between inserting its
	// change and committing before its change is skipped.
	gapTimeout = 10 * time.Minute
	// maxGapSpan: a larger jump (e.g. after a restore) is not tracked id by id.
	maxGapSpan = 10000
	// maxGaps bounds the ids asked for again in one poll.
	maxGaps = 1000
)

func (t *changeTracker) reset(cursor int64) {
	t.inited = true
	t.cursor = cursor
	t.gaps = map[int64]time.Time{}
}

// startWindow: at start the tracker also waits for the ids in the last
// startWindow below the starting cursor that have not committed yet.
const startWindow = 200

// waitFor marks ids in (from, t.cursor] that are not in present as gaps:
// MAX(id) can be read while a lower id's transaction is still open. Ids
// below the lowest present one are not awaited: those were pruned (the log
// is pruned oldest first), not left open.
func (t *changeTracker) waitFor(from int64, present []Change, now time.Time) {
	seen := make(map[int64]bool, len(present))
	low := int64(0)
	for _, c := range present {
		seen[c.ID] = true
		if low == 0 || c.ID < low {
			low = c.ID
		}
	}
	if low == 0 {
		return
	}
	for id := max(from+1, low+1); id <= t.cursor; id++ {
		if !seen[id] {
			t.gaps[id] = now
		}
	}
}

// lowestGap is the smallest id still awaited, or 0.
func (t *changeTracker) lowestGap() int64 {
	var low int64
	for id := range t.gaps {
		if low == 0 || id < low {
			low = id
		}
	}
	return low
}

// observe takes a page of changes read with id > cursor, in id order, and
// returns the new ones; ids jumped over become gaps.
func (t *changeTracker) observe(changes []Change, now time.Time) []Change {
	var fresh []Change
	for _, c := range changes {
		if c.ID <= t.cursor {
			if _, ok := t.gaps[c.ID]; ok {
				delete(t.gaps, c.ID)
				fresh = append(fresh, c)
			}
			continue
		}
		if c.ID-t.cursor > maxGapSpan {
			t.skipped += int(c.ID - t.cursor - 1)
		} else {
			for id := t.cursor + 1; id < c.ID; id++ {
				t.gaps[id] = now
			}
		}
		t.cursor = c.ID
		fresh = append(fresh, c)
	}
	return fresh
}

// gapIDs are the missing ids to ask for again (oldest first, bounded).
func (t *changeTracker) gapIDs() []int64 {
	ids := make([]int64, 0, min(len(t.gaps), maxGaps))
	for id := range t.gaps {
		ids = append(ids, id)
	}
	if len(ids) > maxGaps {
		slices.Sort(ids)
		ids = ids[:maxGaps]
	}
	return ids
}

// filled takes changes found by id for earlier gaps and returns them.
func (t *changeTracker) filled(changes []Change) []Change {
	var fresh []Change
	for _, c := range changes {
		if _, ok := t.gaps[c.ID]; ok {
			delete(t.gaps, c.ID)
			fresh = append(fresh, c)
		}
	}
	return fresh
}

// expire gives up on gaps older than gapTimeout.
func (t *changeTracker) expire(now time.Time) {
	for id, since := range t.gaps {
		if now.Sub(since) > gapTimeout {
			delete(t.gaps, id)
			t.skipped++
		}
	}
	if len(t.gaps) > 10*maxGaps {
		// far too many holes: drop the oldest ids
		ids := make([]int64, 0, len(t.gaps))
		for id := range t.gaps {
			ids = append(ids, id)
		}
		slices.Sort(ids)
		for _, id := range ids[:len(ids)-10*maxGaps] {
			delete(t.gaps, id)
			t.skipped++
		}
	}
}

// retry puts changes whose application failed back as gaps, so the next
// poll reads them again by id.
func (t *changeTracker) retry(changes []Change, now time.Time) {
	for _, c := range changes {
		t.gaps[c.ID] = now
	}
}
