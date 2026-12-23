//go:build integration

package pg

import (
	"fmt"
	"testing"
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"

	"github.com/chaitin/panda-wiki/domain"
	"github.com/chaitin/panda-wiki/utils"
)

// The two scans behind the statistics page, on PostgreSQL and MySQL (see
// all_repos_integration_test.go for how to run).

func TestIntegrationStatVisitScan(t *testing.T) {
	e := newITEnv(t)
	stats := NewStatRepository(e.db, e.cache)
	kb, other, small, none := "kb-visits-"+uuid.NewString(), "kb-visits-"+uuid.NewString(), "kb-visits-"+uuid.NewString(), "kb-visits-"+uuid.NewString()
	oldMax, oldSegment := statMaxVisits, statVisitSegment
	// far in the future: visits other tests left behind are too old
	now := time.Date(2040, 5, 1, 10, 30, 0, 0, time.UTC)
	utils.Now = func() time.Time { return now }
	t.Cleanup(func() {
		statMaxVisits, statVisitSegment, utils.Now = oldMax, oldSegment, time.Now
		e.db.Where("kb_id IN ?", []string{kb, other, small}).Delete(&domain.StatPage{})
	})
	insert := func(n int, kbID string, at time.Time) {
		t.Helper()
		rows := make([]*domain.StatPage, 0, n)
		for i := range n {
			rows = append(rows, &domain.StatPage{KBID: kbID, NodeID: fmt.Sprintf("doc-%d", i%3), SessionID: fmt.Sprintf("s-%d", i%4), Scene: domain.StatPageSceneNodeDetail,
				IP: fmt.Sprintf("10.0.0.%d", i%5), BrowserName: "Chrome", BrowserOS: "Linux", RefererHost: "example.com", CreatedAt: at})
		}
		must(t, e.db.Create(&rows).Error)
	}
	if got := mustRet[*domain.StatRecent](t)(stats.SumRecentVisits(e.ctx, kb)); got.PageVisitCount != 0 || got.Truncated || len(got.Pages) != 0 {
		t.Fatalf("no visits: %+v", got)
	}
	insert(4, kb, now.Add(-25*time.Hour)) // before the period
	insert(20, kb, now.Add(-2*time.Hour))
	insert(5, other, now)
	// visits of other pages count as visits, not as visits of a document
	must(t, stats.CreateStatPage(e.ctx, &domain.StatPage{KBID: kb, NodeID: "", SessionID: "s-0", Scene: domain.StatPageSceneWelcome, IP: "10.0.0.0", CreatedAt: now}))
	must(t, stats.CreateStatPage(e.ctx, &domain.StatPage{KBID: kb, NodeID: "doc-0", SessionID: "s-0", Scene: domain.StatPageSceneChat, IP: "10.0.0.0", CreatedAt: now}))

	// every size of a statement adds up to the same figures
	for _, segment := range []int64{1, 3, 7, 26, 27, 28, 20000} {
		statVisitSegment = segment
		got := mustRet[*domain.StatRecent](t)(stats.SumRecentVisits(e.ctx, kb))
		if got.PageVisitCount != 22 || got.IPCount != 5 || got.SessionCount != 4 || got.Truncated ||
			fmt.Sprint(got.Pages) != "map[doc-0:7 doc-1:7 doc-2:6]" || fmt.Sprint(got.RefererHosts) != "map[example.com:20]" ||
			fmt.Sprint(got.Browsers) != "map[Chrome:20]" || fmt.Sprint(got.OS) != "map[Linux:20]" {
			t.Fatalf("%d ids per statement: %+v", segment, got)
		}
	}

	// more visits than one scan reads: the newest ones, and it says so.
	// The newest 10 ids are 2 other pages, 5 of the other knowledge base
	// and 3 visits
	statVisitSegment, statMaxVisits = 4, 10
	if got := mustRet[*domain.StatRecent](t)(stats.SumRecentVisits(e.ctx, kb)); got.PageVisitCount != 5 || !got.Truncated {
		t.Fatalf("limited scan: %+v", got)
	}
	// only visits before the period were left out: complete
	statMaxVisits = 27
	if got := mustRet[*domain.StatRecent](t)(stats.SumRecentVisits(e.ctx, kb)); got.PageVisitCount != 22 || got.Truncated {
		t.Fatalf("scan that covers the period: %+v", got)
	}

	// the visits before the newest ones belong to a knowledge base with few
	// visits: all of them are counted, whatever the others have
	statMaxVisits = 10
	insert(4, small, now.Add(-3*time.Hour))
	insert(12, other, now)
	if got := mustRet[*domain.StatRecent](t)(stats.SumRecentVisits(e.ctx, small)); got.PageVisitCount != 4 || got.SessionCount != 4 || got.Pages["doc-0"] != 2 || got.Truncated {
		t.Fatalf("few visits before the newest ones of all: %+v", got)
	}
	// one more than is read this way
	insert(1, small, now.Add(-3*time.Hour))
	insert(12, other, now)
	if got := mustRet[*domain.StatRecent](t)(stats.SumRecentVisits(e.ctx, small)); got.PageVisitCount != 0 || !got.Truncated {
		t.Fatalf("too many visits before the newest ones of all: %+v", got)
	}
	// and no more rows than that are fetched, however many there are
	insert(30, small, now.Add(-3*time.Hour))
	insert(12, other, now)
	var most int64
	must(t, e.db.Callback().Query().After("gorm:query").Register("it:rows_read", func(tx *gorm.DB) {
		if tx.Statement.Table == "stat_pages" {
			most = max(most, tx.RowsAffected)
		}
	}))
	got := mustRet[*domain.StatRecent](t)(stats.SumRecentVisits(e.ctx, small))
	must(t, e.db.Callback().Query().Remove("it:rows_read"))
	if got.PageVisitCount != 0 || !got.Truncated || most != statVisitSegment+1 {
		t.Fatalf("one statement fetched %d visits, want %d at most: %+v", most, statVisitSegment+1, got)
	}
	// a knowledge base without visits
	if got := mustRet[*domain.StatRecent](t)(stats.SumRecentVisits(e.ctx, none)); got.PageVisitCount != 0 || got.Truncated {
		t.Fatalf("no visits among many: %+v", got)
	}
}

// Opening a document reads a limited number of its visits: the newest ones,
// so that those of yesterday do not hide today's.
func TestIntegrationNodeStatsLimited(t *testing.T) {
	e := newITEnv(t)
	stats, nodes := NewStatRepository(e.db, e.cache), NewNodeRepository(e.db, e.logger)
	kb, doc := "kb-views-"+uuid.NewString(), uuid.NewString()
	old := nodeMaxVisits
	now := time.Date(2040, 6, 1, 10, 30, 0, 0, time.UTC)
	utils.Now = func() time.Time { return now }
	t.Cleanup(func() {
		nodeMaxVisits, utils.Now = old, time.Now
		e.db.Where("kb_id = ?", kb).Delete(&domain.StatPage{})
		e.db.Where("node_id = ?", doc).Delete(&domain.NodeStats{})
	})
	visits := func(n int, at time.Time) {
		t.Helper()
		for range n {
			must(t, stats.CreateStatPage(e.ctx, &domain.StatPage{KBID: kb, NodeID: doc, Scene: domain.StatPageSceneNodeDetail, CreatedAt: at}))
		}
	}
	views := func() int64 {
		t.Helper()
		return mustRet[*domain.NodeStats](t)(nodes.GetNodeStatsByNodeId(e.ctx, kb, doc)).PV
	}
	must(t, stats.UpsertNodeStats(e.ctx, doc, 100))
	visits(6, now.Add(-11*time.Hour)) // yesterday
	visits(3, now)
	nodeMaxVisits = 5
	if got := views(); got != 103 {
		t.Fatalf("%d page views, want 103", got)
	}
	visits(4, now)
	if got := views(); got != 105 {
		t.Fatalf("%d page views, want 100 and the limit of today's", got)
	}
	nodeMaxVisits = old
	if got := views(); got != 107 {
		t.Fatalf("%d page views, want 107", got)
	}
}

// The ids of visited documents come from the visitors: their number is
// limited, in the hourly row and in a scan.
func TestIntegrationStatHotPagesLimited(t *testing.T) {
	e := newITEnv(t)
	stats := NewStatRepository(e.db, e.cache)
	kb := "kb-pages-" + uuid.NewString()
	t.Cleanup(func() { e.db.Where("kb_id = ?", kb).Delete(&domain.StatPage{}) })
	rows := make([]*domain.StatPage, 0, statMaxPagesPerHour+20)
	for i := range statMaxPagesPerHour + 10 {
		rows = append(rows, &domain.StatPage{KBID: kb, NodeID: fmt.Sprintf("made-up-%d", i), Scene: domain.StatPageSceneNodeDetail, CreatedAt: utils.GetTimeHourOffset(-1)})
	}
	for range 10 {
		rows = append(rows, &domain.StatPage{KBID: kb, NodeID: "real", Scene: domain.StatPageSceneNodeDetail, CreatedAt: utils.GetTimeHourOffset(-1)})
	}
	must(t, e.db.CreateInBatches(rows, 200).Error)
	if got := mustRet[map[string]int64](t)(stats.GetHotPagesOneHour(e.ctx, kb)); len(got) != statMaxPagesPerHour || got["real"] != 10 {
		t.Fatalf("%d documents in the hourly row, the visited one %d times", len(got), got["real"])
	}
	counts := map[string]int64{"a": 1}
	addCount(counts, "b", 2, 2)
	addCount(counts, "c", 3, 2)
	addCount(counts, "a", 4, 2)
	if fmt.Sprint(counts) != "map[a:5 b:2]" {
		t.Fatalf("limited counts %v", counts)
	}
}

func TestIntegrationStatHourScan(t *testing.T) {
	e := newITEnv(t)
	stats := NewStatRepository(e.db, e.cache)
	kb, other := "kb-hours-"+uuid.NewString(), "kb-hours-"+uuid.NewString()
	t.Cleanup(func() { e.db.Where("kb_id IN ?", []string{kb, other}).Delete(&domain.StatPageHour{}) })
	to := time.Now().Truncate(time.Hour)
	at := func(hours int) time.Time { return to.Add(-time.Duration(hours) * time.Hour) }
	from, until := at(90*24), at(24)
	add := func(kbID string, hour time.Time) {
		t.Helper()
		must(t, stats.CreateStatPageHour(e.ctx, &domain.StatPageHour{KbID: kbID, Hour: hour, IPCount: 1, SessionCount: 2, PageVisitCount: 3, ConversationCount: 4,
			GeoCount: domain.MapStrInt64{"g": 1}, ConversationDistribution: domain.MapStrInt64{"1": 2}, HotRefererHost: domain.MapStrInt64{"r": 3},
			HotPage: domain.MapStrInt64{"p": 4}, HotBrowser: domain.MapStrInt64{"b": 5}, HotOS: domain.MapStrInt64{"o": 6}}))
	}
	// both ends of the period, of the summed part and of the first
	// statements (7 days each)
	inSum := []int{90 * 24, 83*24 + 1, 83 * 24, 83*24 - 1, 76 * 24, 1000, 25}
	countsOnly := []int{24, 23, 1}
	for _, h := range append(append([]int{90*24 + 1, 0}, inSum...), countsOnly...) {
		add(kb, at(h))
	}
	add(other, at(30))

	got := mustRet[*domain.StatHours](t)(stats.SumStatHours(e.ctx, kb, from, until, to))
	n := int64(len(inSum))
	if got.IPCount != n || got.SessionCount != 2*n || got.PageVisitCount != 3*n || got.ConversationCount != 4*n || got.Geo["g"] != n ||
		got.Conversations["1"] != 2*n || got.RefererHosts["r"] != 3*n || got.Pages["p"] != 4*n || got.Browsers["b"] != 5*n || got.OS["o"] != 6*n {
		t.Fatalf("sums of %d hours: %+v", n, got)
	}
	want := append(append([]int{}, inSum...), countsOnly...)
	if len(got.Hours) != len(want) {
		t.Fatalf("%d hours, want %d", len(got.Hours), len(want))
	}
	for i, h := range got.Hours {
		if !h.Hour.Equal(at(want[i])) || h.IPCount != 1 || h.SessionCount != 2 || h.PageVisitCount != 3 || h.ConversationCount != 4 {
			t.Fatalf("hour %d: %+v, want %v", i, h, at(want[i]))
		}
	}
	// one day: nothing to sum, the counts of its hours
	if got := mustRet[*domain.StatHours](t)(stats.SumStatHours(e.ctx, kb, until, until, to)); got.PageVisitCount != 0 || len(got.Hours) != len(countsOnly) {
		t.Fatalf("one day: %+v", got)
	}
}
