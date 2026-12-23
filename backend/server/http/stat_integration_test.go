//go:build integration

package http_test

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	statv1 "github.com/chaitin/panda-wiki/api/stat/v1"
	"github.com/chaitin/panda-wiki/domain"
	v1 "github.com/chaitin/panda-wiki/handler/v1"
	cacherepo "github.com/chaitin/panda-wiki/repo/cache"
	ipdbrepo "github.com/chaitin/panda-wiki/repo/ipdb"
	pgrepo "github.com/chaitin/panda-wiki/repo/pg"
	"github.com/chaitin/panda-wiki/store/ipdb"
	"github.com/chaitin/panda-wiki/usecase"
	"github.com/chaitin/panda-wiki/utils"
)

// The statistics page through the real routes and permission checks: 24
// hours from single visits, 7, 30 and 90 days with the hourly rows, and the
// trend by calendar day.

type statEnv struct {
	*deptEnv
	stats *pgrepo.StatRepository
	convs *pgrepo.ConversationRepository
	now   time.Time
}

func newStatEnv(t *testing.T) *statEnv {
	env := &statEnv{deptEnv: newDeptEnv(t)}
	env.stats = pgrepo.NewStatRepository(env.db, env.rdb)
	env.convs = pgrepo.NewConversationRepository(env.db, env.logger)
	// 02:30 UTC is 10:30 in UTC+8: the calendar days of the two differ from
	// 16:00 UTC on
	today := time.Now().UTC()
	env.now = time.Date(today.Year(), today.Month(), today.Day(), 2, 30, 0, 0, time.UTC)
	utils.Now = func() time.Time { return env.now }
	stat := usecase.NewStatUseCase(env.stats, pgrepo.NewNodeRepository(env.db, env.logger), env.convs, pgrepo.NewAppRepository(env.db, env.logger),
		ipdbrepo.NewIPAddressRepo(ipdb.NewFromBytes(nil, env.logger), env.logger),
		cacherepo.NewGeoCache(env.rdb, env.db, env.logger), pgrepo.NewAuthRepo(env.db, env.logger, env.rdb), pgrepo.NewKnowledgeBaseRepository(env.db, env.cfg, env.logger, nil), env.logger)
	v1.NewStatHandler(env.base, env.e, stat, env.logger, env.auth)
	t.Cleanup(func() {
		utils.Now = time.Now
		for _, m := range []any{&domain.StatPage{}, &domain.StatPageHour{}, &domain.Conversation{}, &domain.Node{}} {
			env.db.Where("kb_id IN ?", []string{env.kbA, env.kbB}).Delete(m)
		}
	})
	return env
}

func (env *statEnv) visit(kb, node, ip, host string, at time.Time) {
	env.t.Helper()
	env.must(env.stats.CreateStatPage(env.t.Context(), &domain.StatPage{KBID: kb, NodeID: node, SessionID: "s-" + ip, Scene: domain.StatPageSceneNodeDetail,
		IP: ip, BrowserName: "Chrome", BrowserOS: "macOS", RefererHost: host, CreatedAt: at}))
}

// hour stores an hourly row with n of everything.
func (env *statEnv) hour(kb string, at time.Time, n int64, node string) {
	env.t.Helper()
	env.must(env.stats.CreateStatPageHour(env.t.Context(), &domain.StatPageHour{KbID: kb, Hour: at, IPCount: n, SessionCount: n, PageVisitCount: n, ConversationCount: n,
		GeoCount: domain.MapStrInt64{"中国|浙江省|杭州市": n}, ConversationDistribution: domain.MapStrInt64{"1": n, "bad": 1}, HotRefererHost: domain.MapStrInt64{"hour.example.com": n, "": 50},
		HotPage: domain.MapStrInt64{node: n}, HotBrowser: domain.MapStrInt64{"Chrome": n, "": 50}, HotOS: domain.MapStrInt64{"Linux": n}, CreatedAt: at}))
}

var statPaths = []string{"count", "geo_count", "conversation_distribution", "hot_pages", "referer_hosts", "browsers", "trend"}

func statURL(path, kb string, day int) string {
	return fmt.Sprintf("/api/v1/stat/%s?kb_id=%s&day=%d", path, kb, day)
}

// Data operation (and full control) of that knowledge base only.
func TestIntegrationStatPermissions(t *testing.T) {
	env := newStatEnv(t)
	for _, path := range statPaths {
		for _, day := range []int{7, 30, 90} {
			target := statURL(path, env.kbA, day)
			for _, role := range []string{roleData, roleFull, roleAdmin} {
				if r := env.do(role, http.MethodGet, target, ""); !r.Success {
					t.Errorf("%s GET %s: %d %s", role, target, r.Code, r.Body)
				}
			}
			for _, role := range []string{roleDoc, roleFullB, roleNoKB} {
				if r := env.do(role, http.MethodGet, target, ""); r.Code != http.StatusForbidden {
					t.Errorf("%s GET %s: %d %s", role, target, r.Code, r.Body)
				}
			}
			if r := env.do("", http.MethodGet, target, ""); r.Code != http.StatusUnauthorized {
				t.Errorf("anonymous GET %s: %d", target, r.Code)
			}
		}
		for _, day := range []int{0, 2, 91, 100000, -7} {
			if r := env.do(roleData, http.MethodGet, statURL(path, env.kbA, day), ""); r.Success {
				t.Errorf("%s of %d days: %s", path, day, r.Body)
			}
		}
	}
	for _, offset := range []string{"-721", "841", "x"} {
		if r := env.do(roleData, http.MethodGet, statURL("trend", env.kbA, 7)+"&tz_offset="+offset, ""); r.Success {
			t.Errorf("trend with tz_offset %s: %s", offset, r.Body)
		}
	}
}

func TestIntegrationStatPeriods(t *testing.T) {
	env := newStatEnv(t)
	hour0 := env.now.Truncate(time.Hour)
	docA, docB, gone := uuid.NewString(), uuid.NewString(), uuid.NewString()
	for id, name := range map[string]string{docA: "文档甲", docB: "文档乙"} {
		env.must(env.db.Create(&domain.Node{ID: id, KBID: env.kbA, Name: name, Type: domain.NodeTypeDocument, CreatedAt: env.now, UpdatedAt: env.now, EditTime: env.now}).Error)
	}
	web := &domain.App{ID: uuid.NewString(), KBID: env.kbA, Name: "web", Type: domain.AppTypeWeb}
	env.must(env.db.Create(web).Error)

	// the last 24 hours, visit by visit
	env.visit(env.kbA, docA, "10.0.0.1", "now.example.com", env.now)
	env.visit(env.kbA, docA, "10.0.0.1", "now.example.com", hour0.Add(-24*time.Hour))
	env.visit(env.kbA, docB, "10.0.0.2", "", env.now)
	env.must(env.convs.CreateConversation(t.Context(), &domain.Conversation{ID: uuid.NewString(), Nonce: "n", KBID: env.kbA, AppID: web.ID, CreatedAt: hour0.Add(-24 * time.Hour)}))
	env.must(env.rdb.HIncrBy(t.Context(), "geo:"+env.kbA+":"+time.Now().Add(-24*time.Hour).Format("2006-01-02-15"), "中国|上海市|上海市", 2).Err())
	// the same visits as an hourly row: not counted twice
	env.hour(env.kbA, hour0.Add(-24*time.Hour), 1000, docA)
	// earlier hours, one in each period
	env.hour(env.kbA, hour0.Add(-25*time.Hour), 10, docB)
	env.hour(env.kbA, hour0.Add(-20*24*time.Hour), 100, gone)
	env.hour(env.kbA, hour0.Add(-80*24*time.Hour), 7, docA)
	// another knowledge base
	env.visit(env.kbB, docA, "10.0.0.9", "other.example.com", env.now)
	env.hour(env.kbB, hour0.Add(-30*time.Hour), 5000, docA)

	for _, tc := range []struct {
		day   int
		older int64 // of the hourly rows in the period
		pages string
	}{
		{1, 0, "文档甲=2 文档乙=1"},
		{7, 10, "文档乙=11 文档甲=2"},
		{30, 110, "已删除或不存在的文档=100 文档乙=11 文档甲=2"},
		{90, 117, "已删除或不存在的文档=100 文档乙=11 文档甲=9"},
	} {
		get := func(path string, v any) {
			t.Helper()
			r := env.do(roleData, http.MethodGet, statURL(path, env.kbA, tc.day), "")
			if !r.Success || json.Unmarshal(r.Data, v) != nil {
				t.Fatalf("%s of %d days: %d %s", path, tc.day, r.Code, r.Body)
			}
		}
		var count statv1.StatCountResp
		get("count", &count)
		if want := (statv1.StatCountResp{IPCount: 2 + tc.older, SessionCount: 2 + tc.older, PageVisitCount: 3 + tc.older, ConversationCount: 1 + tc.older}); count != want {
			t.Errorf("%d days: count %+v, want %+v", tc.day, count, want)
		}
		var pages []domain.HotPage
		get("hot_pages", &pages)
		var got []string
		for _, p := range pages {
			got = append(got, fmt.Sprintf("%s=%d", p.NodeName, p.Count))
		}
		if strings.Join(got, " ") != tc.pages {
			t.Errorf("%d days: pages %v, want %s", tc.day, got, tc.pages)
		}
		var hosts []domain.HotRefererHost
		get("referer_hosts", &hosts)
		want := "[{now.example.com 2}]"
		if tc.older > 0 {
			want = fmt.Sprintf("[{hour.example.com %d} {now.example.com 2}]", tc.older)
		}
		if fmt.Sprint(hosts) != want {
			t.Errorf("%d days: referer hosts %v, want %s", tc.day, hosts, want)
		}
		var browsers domain.HotBrowser
		get("browsers", &browsers)
		want = "{[{macOS 3}] [{Chrome 3}]}"
		if tc.older > 0 {
			want = fmt.Sprintf("{[{Linux %d} {macOS 3}] [{Chrome %d}]}", tc.older, tc.older+3)
		}
		if fmt.Sprint(browsers) != want {
			t.Errorf("%d days: browsers %v, want %s", tc.day, browsers, want)
		}
		geo := map[string]int64{}
		get("geo_count", &geo)
		if geo["中国|浙江省|杭州市"] != tc.older || geo["中国|上海市|上海市"] != 2 {
			t.Errorf("%d days: geo %v", tc.day, geo)
		}
		var apps []statv1.StatConversationDistributionResp
		get("conversation_distribution", &apps)
		if len(apps) != 1 || apps[0].AppType != domain.AppTypeWeb || apps[0].Count != 1+tc.older {
			t.Errorf("%d days: conversations by app %+v", tc.day, apps)
		}
	}
}

// A visit whose document has no title to show says why, without telling the
// former title of a deleted document, or that of another knowledge base.
func TestIntegrationStatPagesWithoutTitle(t *testing.T) {
	env := newStatEnv(t)
	nodes := pgrepo.NewNodeRepository(env.db, env.logger)
	doc := func(kb, name string) string {
		id := uuid.NewString()
		env.must(env.db.Create(&domain.Node{ID: id, KBID: kb, Name: name, Type: domain.NodeTypeDocument, CreatedAt: env.now, UpdatedAt: env.now, EditTime: env.now}).Error)
		env.must(env.db.Create(&domain.NodeRelease{ID: uuid.NewString(), KBID: kb, NodeID: id, Name: name, Type: domain.NodeTypeDocument, CreatedAt: env.now, UpdatedAt: env.now}).Error)
		return id
	}
	t.Cleanup(func() {
		for _, m := range []any{&domain.NodeRelease{}, &domain.NodeReleaseBackup{}} {
			env.db.Where("kb_id IN ?", []string{env.kbA, env.kbB}).Delete(m)
		}
	})
	kept, deleted, untitled := doc(env.kbA, "在的文档"), doc(env.kbA, "删掉的机密"), doc(env.kbA, "")
	foreign := doc(env.kbB, "别的库的机密")
	for i, id := range []string{kept, deleted, untitled, foreign, "mistyped"} {
		for range 5 - i {
			env.visit(env.kbA, id, "10.0.0.1", "", env.now)
		}
	}
	_, err := nodes.Delete(t.Context(), env.kbA, []string{deleted})
	env.must(err)
	// it is still known for a while under its title, which is not told
	var backups int64
	env.must(env.db.Model(&domain.NodeReleaseBackup{}).Where("node_id = ? AND name = ?", deleted, "删掉的机密").Count(&backups).Error)
	if backups != 1 {
		t.Fatalf("%d backups of the deleted document", backups)
	}

	r := env.do(roleData, http.MethodGet, statURL("hot_pages", env.kbA, 1), "")
	var pages []domain.HotPage
	if !r.Success || json.Unmarshal(r.Data, &pages) != nil {
		t.Fatalf("hot pages: %d %s", r.Code, r.Body)
	}
	var got []string
	for _, p := range pages {
		got = append(got, fmt.Sprintf("%s=%d", p.NodeName, p.Count))
	}
	if want := "在的文档=5 已删除或不存在的文档=4 （无标题）=3 已删除或不存在的文档=2 已删除或不存在的文档=1"; strings.Join(got, " ") != want {
		t.Errorf("hot pages %v, want %s", got, want)
	}
	if strings.Contains(r.Body, "机密") {
		t.Errorf("a title of a deleted document or of another knowledge base: %s", r.Body)
	}

	// the latest visits, one by one
	env.must(env.db.Where("kb_id = ?", env.kbA).Delete(&domain.StatPage{}).Error)
	env.must(env.stats.CreateStatPage(t.Context(), &domain.StatPage{KBID: env.kbA, SessionID: "s", Scene: domain.StatPageSceneWelcome, CreatedAt: env.now}))
	for i, id := range []string{"", kept, deleted, untitled, foreign} {
		env.visit(env.kbA, id, "10.0.0.1", "", env.now.Add(-time.Duration(i+1)*time.Minute))
	}
	r = env.do(roleData, http.MethodGet, "/api/v1/stat/instant_pages?kb_id="+env.kbA, "")
	var visits []domain.InstantPageResp
	if !r.Success || json.Unmarshal(r.Data, &visits) != nil {
		t.Fatalf("instant pages: %d %s", r.Code, r.Body)
	}
	got = nil
	for _, v := range visits {
		got = append(got, v.NodeName)
	}
	if want := "欢迎页||在的文档|已删除或不存在的文档|（无标题）|已删除或不存在的文档"; strings.Join(got, "|") != want || strings.Contains(r.Body, "机密") {
		t.Errorf("instant pages %v, want %s: %s", got, want, r.Body)
	}
}

func TestIntegrationStatTrend(t *testing.T) {
	env := newStatEnv(t)
	hour0 := env.now.Truncate(time.Hour) // 02:00 UTC, 10:00 in UTC+8
	trend := func(kb string, day, offset int) []statv1.StatTrendDay {
		t.Helper()
		r := env.do(roleFullB, http.MethodGet, statURL("trend", kb, day)+fmt.Sprintf("&tz_offset=%d", offset), "")
		var days []statv1.StatTrendDay
		if !r.Success || json.Unmarshal(r.Data, &days) != nil || len(days) != day {
			t.Fatalf("trend: %d %s", r.Code, r.Body)
		}
		return days
	}
	show := func(d statv1.StatTrendDay) string {
		n := func(v *int64) string {
			if v == nil {
				return "null"
			}
			return fmt.Sprint(*v)
		}
		return fmt.Sprintf("%s %d/%d pv=%s sv=%s ip=%s qa=%s", d.Date, d.Hours, d.ExpectedHours, n(d.PageVisitCount), n(d.SessionCount), n(d.IPCount), n(d.ConversationCount))
	}
	date := func(daysAgo int) string { return env.now.AddDate(0, 0, -daysAgo).Format(time.DateOnly) } // the same in both zones at this time

	kb := env.kbB
	// an hour without visits is recorded with 0: that is data
	env.hour(kb, hour0.Add(-time.Hour), 0, "doc")    // today in both zones
	env.hour(kb, hour0.Add(-11*time.Hour), 4, "doc") // 15:00 UTC: yesterday, 23:00 yesterday in UTC+8
	env.hour(kb, hour0.Add(-10*time.Hour), 5, "doc") // 16:00 UTC: yesterday, today in UTC+8
	env.hour(kb, hour0.Add(-49*time.Hour), 6, "doc") // 01:00 UTC two days ago
	env.hour(kb, hour0, 1000, "doc")                 // the current hour never counts

	for offset, want := range map[int][]string{
		0: {
			date(3) + " 0/24 pv=null sv=null ip=null qa=null",
			date(2) + " 1/24 pv=6 sv=6 ip=6 qa=6",
			date(1) + " 2/24 pv=9 sv=9 ip=9 qa=9",
			date(0) + " 1/2 pv=0 sv=0 ip=0 qa=0",
		},
		480: {
			date(3) + " 0/24 pv=null sv=null ip=null qa=null",
			date(2) + " 1/24 pv=6 sv=6 ip=6 qa=6",
			date(1) + " 1/24 pv=4 sv=4 ip=4 qa=4",
			date(0) + " 2/10 pv=5 sv=5 ip=5 qa=5",
		},
		// it is 21:30 yesterday
		-300: {
			date(3) + " 1/24 pv=6 sv=6 ip=6 qa=6",
			date(2) + " 0/24 pv=null sv=null ip=null qa=null",
			date(1) + " 3/21 pv=9 sv=9 ip=9 qa=9",
		},
		// 07:30: hours start at half past, 16:00 UTC is 21:30 yesterday
		330: {
			date(1) + " 2/24 pv=9 sv=9 ip=9 qa=9",
			date(0) + " 1/7 pv=0 sv=0 ip=0 qa=0",
		},
	} {
		days := trend(kb, 7, offset)
		for i, w := range want {
			if got := show(days[len(days)-len(want)+i]); got != w {
				t.Errorf("UTC%+d minutes: %s, want %s", offset, got, w)
			}
		}
	}
	// 90 days: one entry per day, all of them without data are null
	days := trend(kb, 90, 480)
	seen := map[string]bool{}
	for _, d := range days {
		seen[d.Date] = true
		if (d.Hours == 0) != (d.PageVisitCount == nil) {
			t.Errorf("%s", show(d))
		}
	}
	if len(seen) != 90 || days[0].Date != date(89) || days[89].Date != date(0) {
		t.Fatalf("%d dates from %s to %s", len(seen), days[0].Date, days[89].Date)
	}
	r := env.do(roleFullB, http.MethodGet, statURL("trend", kb, 7), "")
	if !strings.Contains(string(r.Data), `"page_visit_count":null`) {
		t.Fatalf("a day without data must be null: %s", r.Data)
	}
}
