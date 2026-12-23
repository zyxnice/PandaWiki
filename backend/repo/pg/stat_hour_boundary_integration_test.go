//go:build integration

package pg

import (
	"fmt"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/chaitin/panda-wiki/domain"
	"github.com/chaitin/panda-wiki/utils"
)

// TestIntegrationStatHourBoundaries pins the hourly statistics windows with a
// fixed clock. Rows sit exactly on and one microsecond either side of the hour
// boundaries; the clock is set to the start, inside and the end of the hour, in
// UTC, UTC+8 and UTC-5. Both databases must count exactly the same rows, so a
// time zone or truncation error on MySQL (session time_zone, DATETIME(6),
// DATE_FORMAT buckets) shows up as a wrong count.
func TestIntegrationStatHourBoundaries(t *testing.T) {
	e := newITEnv(t)
	ctx := e.ctx
	stats := NewStatRepository(e.db, e.cache)
	nodes := NewNodeRepository(e.db, e.logger)
	convs := NewConversationRepository(e.db, e.logger)
	t.Cleanup(func() { utils.Now = time.Now })

	const us = time.Microsecond
	zones := []*time.Location{time.UTC, time.FixedZone("UTC+8", 8*3600), time.FixedZone("UTC-5", -5*3600)}
	for _, zone := range zones {
		// 11:00 local time in the zone; the window under test is [10:00, 11:00).
		h := time.Date(2026, 3, 10, 11, 0, 0, 0, zone)
		kbID, otherKB := uuid.NewString(), uuid.NewString()
		web := &domain.App{ID: uuid.NewString(), KBID: kbID, Name: "web", Type: domain.AppTypeWeb}
		must(t, e.db.WithContext(ctx).Create(web).Error)
		n := func(name string) string { return e.id(zone.String() + "-" + name) }
		rows := []struct {
			node string
			at   time.Time
		}{
			{n("y-before"), h.Add(-24*time.Hour - us)}, // outside the 24h window
			{n("y-first"), h.Add(-24 * time.Hour)},     // first instant of the 24h window
			{n("before"), h.Add(-time.Hour - us)},      // last instant of 09:00-10:00
			{n("first"), h.Add(-time.Hour)},            // first instant of 10:00-11:00
			{n("last"), h.Add(-us)},                    // last instant of 10:00-11:00
			{n("current"), h},                          // first instant of 11:00-12:00
		}
		for i, r := range rows {
			must(t, stats.CreateStatPage(ctx, &domain.StatPage{KBID: kbID, NodeID: r.node, SessionID: fmt.Sprint(i), Scene: domain.StatPageSceneNodeDetail,
				IP: fmt.Sprintf("10.1.1.%d", i), BrowserName: r.node, BrowserOS: r.node, RefererHost: r.node, CreatedAt: r.at}))
			must(t, convs.CreateConversation(ctx, &domain.Conversation{ID: uuid.NewString(), Nonce: "n", KBID: kbID, AppID: web.ID, Subject: r.node, CreatedAt: r.at}))
			must(t, e.db.WithContext(ctx).Create(&domain.Node{ID: r.node, KBID: kbID, Name: r.node, Type: domain.NodeTypeDocument, CreatedAt: h, UpdatedAt: h, EditTime: h}).Error)
			// reported by another knowledge base: never a view of this document
			must(t, stats.CreateStatPage(ctx, &domain.StatPage{KBID: otherKB, NodeID: r.node, Scene: domain.StatPageSceneNodeDetail, CreatedAt: r.at}))
		}
		_, _ = e.cache.HIncrBy(ctx, "geo:"+kbID+":"+h.Add(-time.Hour).Format("2006-01-02-15"), "杭州", 3).Result()
		inLastHour := map[string]int64{n("first"): 1, n("last"): 1}

		for _, now := range []time.Time{h, h.Add(us), h.Add(30 * time.Second), h.Add(time.Hour - us)} {
			utils.Now = func() time.Time { return now }
			label := now.Format(time.RFC3339Nano)

			sp := mustRet[*domain.StatPageHour](t)(stats.GetStatPageOneHour(ctx, kbID))
			if sp.PageVisitCount != 2 || sp.IPCount != 2 || sp.SessionCount != 2 {
				t.Fatalf("%s: stat page one hour = %+v, want 2/2/2", label, sp)
			}
			if c := mustRet[int64](t)(stats.GetConversationCountOneHour(ctx, kbID)); c != 2 {
				t.Fatalf("%s: conversations one hour = %d, want 2", label, c)
			}
			if d := mustRet[map[string]int64](t)(stats.GetConversationDistributionOneHour(ctx, kbID)); len(d) != 1 || sumValues(d) != 2 {
				t.Fatalf("%s: conversation distribution one hour = %v", label, d)
			}
			for name, get := range map[string]func() (map[string]int64, error){
				"pages":    func() (map[string]int64, error) { return stats.GetHotPagesOneHour(ctx, kbID) },
				"referers": func() (map[string]int64, error) { return stats.GetHotRefererHostOneHour(ctx, kbID) },
				"browsers": func() (map[string]int64, error) { return stats.GetHotBrowsersOneHour(ctx, kbID) },
				"os":       func() (map[string]int64, error) { return stats.GetHotOSOneHour(ctx, kbID) },
			} {
				if got := mustRet[map[string]int64](t)(get()); !equalCounts(got, inLastHour) {
					t.Fatalf("%s: hot %s one hour = %v, want %v", label, name, got, inLastHour)
				}
			}
			if g := mustRet[map[string]int64](t)(stats.GetGeCountOneHour(ctx, kbID)); g["杭州"] != 3 {
				t.Fatalf("%s: geo one hour = %v", label, g)
			}

			// [now-24h truncated to the hour, now truncated to the hour)
			pv := mustRet[map[string]int64](t)(stats.GetYesterdayPVByNode(ctx))
			for _, r := range rows {
				want := int64(1)
				if r.node == n("y-before") || r.node == n("current") {
					want = 0
				}
				if pv[r.node] != want {
					t.Fatalf("%s: yesterday PV[%s] = %d, want %d", label, r.node, pv[r.node], want)
				}
			}
			// page views of today; yesterday's are in node_stats already
			for _, r := range rows {
				want := int64(1)
				if r.node == n("y-before") || r.node == n("y-first") {
					want = 0
				}
				if ns := mustRet[*domain.NodeStats](t)(nodes.GetNodeStatsByNodeId(ctx, kbID, r.node)); ns.PV != want {
					t.Fatalf("%s: node stats %s = %d, want %d", label, r.node, ns.PV, want)
				}
			}
			if ns := mustRet[*domain.NodeStats](t)(nodes.GetNodeStatsByNodeId(ctx, uuid.NewString(), n("first"))); ns.PV != 0 {
				t.Fatalf("%s: visits of another knowledge base are counted: %d", label, ns.PV)
			}

			// the visits kept one by one: from the first instant of the
			// 24th whole hour before the current one
			recent := mustRet[*domain.StatRecent](t)(stats.SumRecentVisits(ctx, kbID))
			if recent.PageVisitCount != 5 || recent.IPCount != 5 || recent.SessionCount != 5 || recent.Truncated {
				t.Fatalf("%s: recent visits %+v, want 5", label, recent)
			}
			for _, m := range []map[string]int64{recent.Pages, recent.RefererHosts, recent.Browsers, recent.OS} {
				if len(m) != 5 || m[n("y-first")] != 1 || m[n("y-before")] != 0 {
					t.Fatalf("%s: recent visits by name %v", label, m)
				}
			}
			if c := mustRet[int64](t)(convs.GetConversationCount(ctx, kbID)); c != 5 {
				t.Fatalf("%s: recent conversations %d, want 5", label, c)
			}
			if d := mustRet[[]domain.ConversationDistribution](t)(convs.GetConversationDistribution(ctx, kbID)); len(d) != 1 || d[0].Count != 5 {
				t.Fatalf("%s: recent conversations by app %+v, want 5", label, d)
			}

			// Per-minute buckets of the last hour (created_at >= now-1h).
			buckets := map[time.Time]int64{}
			for _, b := range mustRet[[]*domain.InstantCountResp](t)(stats.GetInstantCount(ctx, kbID)) {
				ts, err := time.Parse(time.RFC3339Nano, b.Time)
				if err != nil {
					t.Fatalf("%s: bucket %q: %v", label, b.Time, err)
				}
				buckets[ts.UTC()] += b.Count
			}
			want := map[time.Time]int64{}
			for _, r := range rows {
				if !r.at.Before(now.Add(-time.Hour)) {
					want[r.at.Truncate(time.Minute).UTC()]++
				}
			}
			if fmt.Sprint(buckets) != fmt.Sprint(want) {
				t.Fatalf("%s: instant buckets = %v, want %v", label, buckets, want)
			}
		}

		// The aggregated hour row is matched as an instant, whatever zone the
		// caller's time.Time carries.
		utils.Now = func() time.Time { return h }
		must(t, stats.CreateStatPageHour(ctx, &domain.StatPageHour{KbID: kbID, Hour: utils.GetTimeHourOffset(-1)}))
		if !mustRet[bool](t)(stats.CheckStatPageHourExists(ctx, kbID, h.Add(-time.Hour).UTC())) {
			t.Fatalf("%s: stat page hour not found by its UTC instant", zone)
		}
		if mustRet[bool](t)(stats.CheckStatPageHourExists(ctx, kbID, h)) {
			t.Fatalf("%s: stat page hour found for the current hour", zone)
		}

		// 90-day retention: hour < now-90d is deleted, hour == now-90d is kept.
		must(t, e.db.WithContext(ctx).Create(&domain.StatPageHour{KbID: kbID, Hour: h.AddDate(0, 0, -90).Add(-time.Hour)}).Error)
		must(t, e.db.WithContext(ctx).Create(&domain.StatPageHour{KbID: kbID, Hour: h.AddDate(0, 0, -90)}).Error)
		must(t, stats.CleanupOldHourlyStats(ctx))
		var left int64
		must(t, e.db.WithContext(ctx).Model(&domain.StatPageHour{}).Where("kb_id = ? AND hour < ?", kbID, h.Add(-24*time.Hour)).Count(&left).Error)
		if left != 1 {
			t.Fatalf("%s: %d old hour rows left, want 1", zone, left)
		}

		for _, m := range []any{&domain.StatPage{}, &domain.Conversation{}, &domain.StatPageHour{}, &domain.App{}, &domain.Node{}} {
			must(t, e.db.WithContext(ctx).Where("kb_id IN ?", []string{kbID, otherKB}).Delete(m).Error)
		}
	}
}

func sumValues(m map[string]int64) (s int64) {
	for _, v := range m {
		s += v
	}
	return s
}

func equalCounts(got, want map[string]int64) bool {
	if len(got) != len(want) {
		return false
	}
	for k, v := range want {
		if got[k] != v {
			return false
		}
	}
	return true
}
