package pg

import (
	"context"
	"time"

	"github.com/chaitin/panda-wiki/domain"
	"github.com/chaitin/panda-wiki/utils"
)

// The statistics page asks for several figures of the same period at once.
// Grouping the page visits separately for each of them reads every visit of
// the knowledge base again and in index order, which takes several seconds
// with a few hundred thousand visits on MySQL. Each of the two functions
// below reads its table once instead, a bounded range of the primary key or
// of the (kb_id, hour) key per statement, and adds the figures up here.
const (
	statHourSegment = 7 * 24 * time.Hour
	statMaxPages    = 20000 // different documents counted in one scan
	// statMaxPagesPerHour: documents kept in an hourly row. The ids come
	// from visitors, so their number is not limited by the documents there
	// are.
	statMaxPagesPerHour = 1000
)

// Ids of stat_pages one scan reads at most, newest first and of all
// knowledge bases, and per statement (variables for the tests).
var (
	statMaxVisits    int64 = 300000
	statVisitSegment int64 = 20000
)

const statVisitColumns = "node_id, session_id, scene, ip, browser_name, browser_os, referer_host, created_at"

type statVisit struct {
	NodeID      string
	SessionID   string
	Scene       domain.StatPageScene
	IP          string
	BrowserName string
	BrowserOS   string
	RefererHost string
	CreatedAt   time.Time
}

// addCount adds n to counts[key]; once there are limit different keys, new
// ones are left out.
func addCount(counts map[string]int64, key string, n int64, limit int) {
	if _, ok := counts[key]; ok || len(counts) < limit {
		counts[key] += n
	}
}

// SumRecentVisits adds up the page visits kept one by one: the last 24
// whole hours and the current one (older visits only exist as hourly rows).
func (r *StatRepository) SumRecentVisits(ctx context.Context, kbID string) (*domain.StatRecent, error) {
	since := utils.GetTimeHourOffset(-24)
	sum := &domain.StatRecent{
		Pages:        make(map[string]int64),
		RefererHosts: make(map[string]int64),
		Browsers:     make(map[string]int64),
		OS:           make(map[string]int64),
	}
	var ids struct {
		MinID *int64
		MaxID *int64
	}
	if err := r.db.WithContext(ctx).Model(&domain.StatPage{}).
		Select("MIN(id) AS min_id, MAX(id) AS max_id").
		Scan(&ids).Error; err != nil {
		return nil, err
	}
	if ids.MinID == nil || ids.MaxID == nil {
		return sum, nil
	}
	ips, sessions := make(map[string]struct{}), make(map[string]struct{})
	add := func(visits []statVisit) {
		for i := range visits {
			v := &visits[i]
			if v.CreatedAt.Before(since) {
				continue
			}
			sum.PageVisitCount++
			ips[v.IP] = struct{}{}
			sessions[v.SessionID] = struct{}{}
			if v.Scene == domain.StatPageSceneNodeDetail && v.NodeID != "" {
				addCount(sum.Pages, v.NodeID, 1, statMaxPages)
			}
			if v.RefererHost != "" {
				sum.RefererHosts[v.RefererHost]++
			}
			if v.BrowserName != "" {
				sum.Browsers[v.BrowserName]++
			}
			if v.BrowserOS != "" {
				sum.OS[v.BrowserOS]++
			}
		}
	}
	before := *ids.MinID - 1 // no visit at or below this id is read
	stop := max(before, *ids.MaxID-statMaxVisits)
	for upTo := *ids.MaxID; upTo > stop; upTo -= statVisitSegment {
		var visits []statVisit
		if err := r.db.WithContext(ctx).Model(&domain.StatPage{}).
			Select(statVisitColumns).
			Where("id > ? AND id <= ?", max(stop, upTo-statVisitSegment), upTo).
			Where("kb_id = ? AND created_at >= ?", kbID, since).
			Find(&visits).Error; err != nil {
			return nil, err
		}
		add(visits)
	}
	if stop > before {
		// were visits of the period left out?
		var at []time.Time
		if err := r.db.WithContext(ctx).Model(&domain.StatPage{}).
			Where("id <= ?", stop).Order("id DESC").Limit(1).
			Pluck("created_at", &at).Error; err != nil {
			return nil, err
		}
		if len(at) == 1 && !at[0].Before(since) {
			// mostly of other knowledge bases, maybe: read the ones of this
			// one, by its index, unless there are too many of them too
			var visits []statVisit
			if err := r.db.WithContext(ctx).Model(&domain.StatPage{}).
				Select(statVisitColumns).
				Where("kb_id = ? AND id <= ?", kbID, stop).
				Limit(int(statVisitSegment) + 1).
				Find(&visits).Error; err != nil {
				return nil, err
			}
			if sum.Truncated = len(visits) > int(statVisitSegment); !sum.Truncated {
				add(visits)
			}
		}
	}
	sum.IPCount, sum.SessionCount = int64(len(ips)), int64(len(sessions))
	return sum, nil
}

// SumStatHours reads the hourly rows of [from, to): the counts of every
// stored hour, and the sums of [from, until), the part SumRecentVisits does
// not cover.
func (r *StatRepository) SumStatHours(ctx context.Context, kbID string, from, until, to time.Time) (*domain.StatHours, error) {
	sum := &domain.StatHours{
		Geo:           make(map[string]int64),
		Conversations: make(map[string]int64),
		RefererHosts:  make(map[string]int64),
		Pages:         make(map[string]int64),
		Browsers:      make(map[string]int64),
		OS:            make(map[string]int64),
	}
	const counts = "hour, ip_count, session_count, page_visit_count, conversation_count"
	for start := from; start.Before(to); {
		columns, end := counts, to
		inSum := start.Before(until)
		if inSum {
			columns, end = counts+", geo_count, conversation_distribution, hot_referer_host, hot_page, hot_browser, hot_os", until
		}
		if limit := start.Add(statHourSegment); limit.Before(end) {
			end = limit
		}
		var hours []domain.StatPageHour
		if err := r.db.WithContext(ctx).Model(&domain.StatPageHour{}).
			Select(columns).
			Where("kb_id = ? AND hour >= ? AND hour < ?", kbID, start, end).
			Order("hour").
			Find(&hours).Error; err != nil {
			return nil, err
		}
		for i := range hours {
			h := &hours[i]
			sum.Hours = append(sum.Hours, domain.StatHourCount{Hour: h.Hour, IPCount: h.IPCount, SessionCount: h.SessionCount,
				PageVisitCount: h.PageVisitCount, ConversationCount: h.ConversationCount})
			if !inSum {
				continue
			}
			sum.IPCount += h.IPCount
			sum.SessionCount += h.SessionCount
			sum.PageVisitCount += h.PageVisitCount
			sum.ConversationCount += h.ConversationCount
			for _, m := range []struct{ to, from map[string]int64 }{
				{sum.Geo, h.GeoCount},
				{sum.Conversations, h.ConversationDistribution},
				{sum.RefererHosts, h.HotRefererHost},
				{sum.Browsers, h.HotBrowser},
				{sum.OS, h.HotOS},
			} {
				for k, v := range m.from {
					m.to[k] += v
				}
			}
			for k, v := range h.HotPage {
				addCount(sum.Pages, k, v, statMaxPages)
			}
		}
		start = end
	}
	return sum, nil
}
