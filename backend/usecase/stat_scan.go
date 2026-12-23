package usecase

import (
	"cmp"
	"context"
	"slices"
	"strconv"
	"sync"
	"time"

	v1 "github.com/chaitin/panda-wiki/api/stat/v1"
	"github.com/chaitin/panda-wiki/consts"
	"github.com/chaitin/panda-wiki/domain"
	"github.com/chaitin/panda-wiki/utils"
)

// A visit to the statistics page asks for about seven figures at once, all
// from the same two scans (pg.StatRepository.SumRecentVisits and
// SumStatHours). One scan runs per knowledge base and period, the requests
// share it, and its result is kept for a short while. At most
// statScanSlots scans run at the same time in this process, so opening the
// page cannot take the few database connections away from everything else.
const (
	statScanSlots  = 2
	statRecentAge  = time.Minute
	statHoursAge   = 5 * time.Minute
	statFailedAge  = 5 * time.Second
	statTopEntries = 10
)

// statScanWait is how long a request waits, for the scan of another request
// and for a free slot together (a variable for the tests).
var statScanWait = 10 * time.Second

type statScans struct {
	slots  chan struct{}
	recent statShare[*domain.StatRecent]
	hours  statShare[*domain.StatHours]
}

func newStatScans() *statScans {
	return &statScans{slots: make(chan struct{}, statScanSlots)}
}

// statShare keeps the results of one kind of scan by key.
type statShare[T any] struct {
	mu      sync.Mutex
	entries map[string]*statEntry[T]
}

type statEntry[T any] struct {
	busy    chan struct{} // held while the fields below are read or written
	value   T             // shared by requests: never changed
	err     error         // the scan failed
	expires time.Time
}

func (s *statShare[T]) entry(key string) *statEntry[T] {
	s.mu.Lock()
	defer s.mu.Unlock()
	if e, ok := s.entries[key]; ok {
		return e
	}
	if s.entries == nil {
		s.entries = make(map[string]*statEntry[T])
	}
	now := time.Now()
	for k, e := range s.entries {
		select {
		case e.busy <- struct{}{}: // expires is only read while held
			if now.After(e.expires) {
				delete(s.entries, k)
			}
			<-e.busy
		default: // in use, so not dropped
		}
	}
	e := &statEntry[T]{busy: make(chan struct{}, 1)}
	s.entries[key] = e
	return e
}

// claim waits until the caller may use the entry of key: as it is while it
// is fresh, otherwise with a free slot to scan for it. The caller calls
// release when done.
func (s *statShare[T]) claim(ctx context.Context, giveUp <-chan time.Time, slots chan struct{}, key string) (e *statEntry[T], fresh bool, release func(), err error) {
	e = s.entry(key)
	select {
	case e.busy <- struct{}{}:
	case <-giveUp:
		return nil, false, nil, domain.ErrStatBusy
	case <-ctx.Done():
		return nil, false, nil, ctx.Err()
	}
	if time.Now().Before(e.expires) {
		return e, true, func() { <-e.busy }, nil
	}
	select {
	case slots <- struct{}{}:
		return e, false, func() { <-slots; <-e.busy }, nil
	case <-giveUp:
		err = domain.ErrStatBusy
	case <-ctx.Done():
		err = ctx.Err()
	}
	<-e.busy
	return nil, false, nil, err
}

// get returns the result kept for key, or scans. Requests for the same key
// wait for the one that is scanning. If that one fails, they get its error,
// which is kept for statFailedAge, instead of scanning one after another;
// if its visitor left, the next one scans itself. A request that waited
// statScanWait gives up.
func (s *statShare[T]) get(ctx context.Context, slots chan struct{}, key string, age time.Duration, scan func(context.Context) (T, error)) (T, error) {
	var none T
	wait := time.NewTimer(statScanWait)
	defer wait.Stop()
	e, fresh, release, err := s.claim(ctx, wait.C, slots, key)
	if err != nil {
		return none, err
	}
	defer release()
	if fresh {
		return e.value, e.err
	}
	value, err := scan(ctx)
	if err != nil {
		if ctx.Err() == nil {
			e.value, e.err, e.expires = none, err, time.Now().Add(statFailedAge)
		}
		return none, err
	}
	e.value, e.err, e.expires = value, nil, time.Now().Add(age)
	return value, nil
}

// getSoon is get for a figure nobody should have to wait for: after wait at
// most it gives up with domain.ErrStatBusy. The scan goes on without the
// request, for limit at most, and what it returns, also an error, is kept
// for age for the requests to come.
func (s *statShare[T]) getSoon(ctx context.Context, wait, limit time.Duration, slots chan struct{}, key string, age time.Duration, scan func(context.Context) (T, error)) (T, error) {
	var none T
	timer := time.NewTimer(wait)
	defer timer.Stop()
	e, fresh, release, err := s.claim(ctx, timer.C, slots, key)
	if err != nil {
		return none, err
	}
	if fresh {
		defer release()
		return e.value, e.err
	}
	type result struct {
		value T
		err   error
	}
	done := make(chan result, 1)
	go func() {
		defer release()
		ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), limit)
		defer cancel()
		value, err := scan(ctx)
		e.value, e.err, e.expires = value, err, time.Now().Add(age)
		done <- result{value, err}
	}()
	select {
	case r := <-done:
		return r.value, r.err
	case <-timer.C:
		return none, domain.ErrStatBusy
	case <-ctx.Done():
		return none, ctx.Err()
	}
}

// recentVisits: the last 24 whole hours and the current one, from the
// visits kept one by one.
func (u *StatUseCase) recentVisits(ctx context.Context, kbID string) (*domain.StatRecent, error) {
	return u.scans.recent.get(ctx, u.scans.slots, kbID, statRecentAge, func(ctx context.Context) (*domain.StatRecent, error) {
		return u.repo.SumRecentVisits(ctx, kbID)
	})
}

// statHours: the hourly rows of the last day days, summed without the part
// recentVisits covers.
func (u *StatUseCase) statHours(ctx context.Context, kbID string, day consts.StatDay) (*domain.StatHours, error) {
	hour := utils.GetTimeHourOffset(0)
	key := kbID + "/" + strconv.Itoa(int(day)) + "/" + strconv.FormatInt(hour.Unix(), 10)
	return u.scans.hours.get(ctx, u.scans.slots, key, statHoursAge, func(ctx context.Context) (*domain.StatHours, error) {
		return u.repo.SumStatHours(ctx, kbID, hour.Add(-time.Duration(day)*24*time.Hour), hour.Add(-24*time.Hour), hour)
	})
}

// topCounts returns the highest counts, the name decides between equal
// ones. Entries without a name are left out.
func topCounts(maps ...map[string]int64) []domain.BrowserCount {
	sum := make(map[string]int64)
	for _, m := range maps {
		for name, count := range m {
			if name != "" {
				sum[name] += count
			}
		}
	}
	list := make([]domain.BrowserCount, 0, len(sum))
	for name, count := range sum {
		list = append(list, domain.BrowserCount{Name: name, Count: count})
	}
	slices.SortFunc(list, func(a, b domain.BrowserCount) int {
		return cmp.Or(cmp.Compare(b.Count, a.Count), cmp.Compare(a.Name, b.Name))
	})
	return list[:min(len(list), statTopEntries)]
}

// periodCounts picks one figure of both scans of a period.
func (u *StatUseCase) periodCounts(ctx context.Context, kbID string, day consts.StatDay, recent func(*domain.StatRecent) map[string]int64, hours func(*domain.StatHours) map[string]int64) ([]domain.BrowserCount, error) {
	r, err := u.recentVisits(ctx, kbID)
	if err != nil {
		return nil, err
	}
	if day <= consts.StatDay1 {
		return topCounts(recent(r)), nil
	}
	h, err := u.statHours(ctx, kbID, day)
	if err != nil {
		return nil, err
	}
	return topCounts(recent(r), hours(h)), nil
}

// GetTrend returns the figures of the last day calendar days, in the time
// zone tzOffset minutes east of UTC, from the hourly rows; the current hour
// is not in them yet. A day no hour was recorded of has no figures, which
// is not the same as no visits: an hour without visits is recorded as 0.
func (u *StatUseCase) GetTrend(ctx context.Context, kbID string, day consts.StatDay, tzOffset int) ([]v1.StatTrendDay, error) {
	hours, err := u.statHours(ctx, kbID, day)
	if err != nil {
		return nil, err
	}
	zone := time.FixedZone("", tzOffset*60)
	hour := utils.GetTimeHourOffset(0)
	y, m, d := hour.In(zone).Date()
	days := make([]v1.StatTrendDay, day)
	index := make(map[string]*v1.StatTrendDay, day)
	for i := range days {
		start := time.Date(y, m, d-int(day)+1+i, 0, 0, 0, 0, zone)
		date := start.Format(time.DateOnly)
		days[i] = v1.StatTrendDay{Date: date, ExpectedHours: int(min(24, hour.Sub(start)/time.Hour))}
		index[date] = &days[i]
	}
	for i := range hours.Hours {
		h := &hours.Hours[i]
		t, ok := index[h.Hour.In(zone).Format(time.DateOnly)]
		if !ok {
			continue // the first hours belong to the day before
		}
		if t.Hours == 0 {
			t.PageVisitCount, t.SessionCount, t.IPCount, t.ConversationCount = new(int64), new(int64), new(int64), new(int64)
		}
		t.Hours++
		*t.PageVisitCount += h.PageVisitCount
		*t.SessionCount += h.SessionCount
		*t.IPCount += h.IPCount
		*t.ConversationCount += h.ConversationCount
	}
	return days, nil
}
