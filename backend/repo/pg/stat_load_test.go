//go:build loadtest && integration

// Cost of the 7/30/90-day statistics on MySQL: one busy knowledge base
// (90 days of hourly rows, each with PW_STAT_DOCS documents, plus
// PW_STAT_RAW page visits in the last 24 hours, a third of them of one
// document) among PW_STAT_KBS others,
// inserted hour by hour like the consumer writes them (several hundred
// thousand hourly rows by default). It prints the time of the first and of
// a repeated run of everything the page asks for, and the plan of every
// statement that takes part in a scan.
//
//	PW_LOAD_MYSQL_DSN='pw:pw@tcp(127.0.0.1:3306)/pandawiki' \
//	go test -tags "integration loadtest" ./repo/pg -run MeasureMySQLStat -v -timeout 30m
//
// PW_STAT_KEEP=1 keeps the rows and uses them again in the next run.
package pg

import (
	"context"
	"fmt"
	"log/slog"
	"math/rand"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"

	"github.com/chaitin/panda-wiki/config"
	"github.com/chaitin/panda-wiki/domain"
	"github.com/chaitin/panda-wiki/log"
	"github.com/chaitin/panda-wiki/store/cache"
	"github.com/chaitin/panda-wiki/store/pg"
	"github.com/chaitin/panda-wiki/utils"
)

const statLoadKB = "load-stat-busy"

func seedStatLoad(t *testing.T, db *pg.DB, kbs, docs, raw int) {
	t.Helper()
	start := time.Now()
	rnd := rand.New(rand.NewSource(1))
	exec := func(sql string, args ...any) {
		t.Helper()
		if err := db.Exec(sql, args...).Error; err != nil {
			t.Fatal(err)
		}
	}
	counts := func(prefix string, pool, n int) string {
		seen := map[int]bool{}
		var parts []string
		for len(parts) < n {
			i := rnd.Intn(pool)
			if seen[i] {
				continue
			}
			seen[i] = true
			parts = append(parts, fmt.Sprintf(`"%s%04d": %d`, prefix, i, 1+rnd.Intn(40)))
		}
		return "{" + strings.Join(parts, ",") + "}"
	}
	const docPrefix = "0198f3b2-7c1e-7a55-9d10-00000000"
	hour0 := utils.GetTimeHourOffset(0)
	insertHours := "INSERT INTO stat_page_hours (kb_id, hour, ip_count, session_count, page_visit_count, conversation_count, geo_count, conversation_distribution, hot_referer_host, hot_page, hot_os, hot_browser, created_at) VALUES "
	for h := 90 * 24; h >= 1; h-- {
		hour := hour0.Add(-time.Duration(h) * time.Hour)
		var rows []string
		var args []any
		for k := 0; k <= kbs; k++ {
			kb, geo, ref, page, osc, br := fmt.Sprintf("load-stat-%04d", k), `{"中国|浙江省|杭州市": 2}`, `{"a.example.com": 1}`, `{"`+docPrefix+`0001": 3}`, `{"macOS": 1}`, `{"Chrome": 2}`
			if k == kbs/2 {
				kb = statLoadKB
				geo, ref, page, osc, br = counts("中国|某某省|城市", 300, 150), counts("host", 50, 10), counts(docPrefix, 2000, docs), counts("os", 12, 10), counts("browser", 15, 10)
			}
			rows = append(rows, "(?,?,?,?,?,?,?,?,?,?,?,?,?)")
			args = append(args, kb, hour, 5+k, 6+k, 9+k, 2, geo, `{"1": 2}`, ref, page, osc, br, hour.Add(time.Hour))
		}
		exec(insertHours+strings.Join(rows, ","), args...)
	}
	insertPages := "INSERT INTO stat_pages (kb_id, node_id, user_id, session_id, scene, ip, ua, browser_name, browser_os, referer, referer_host, created_at) VALUES "
	total := raw + raw/2
	for done := 0; done < total; {
		var rows []string
		var args []any
		for i := 0; i < 1000 && done < total; i++ {
			kb := statLoadKB
			if done%3 == 2 {
				kb = fmt.Sprintf("load-stat-%04d", rnd.Intn(kbs))
			}
			doc := rnd.Intn(2000)
			if done%3 == 0 {
				doc = 1
			}
			at := hour0.Add(-24 * time.Hour).Add(time.Duration(float64(24*time.Hour) * float64(done) / float64(total)))
			rows = append(rows, "(?,?,?,?,?,?,?,?,?,?,?,?)")
			args = append(args, kb, fmt.Sprintf("%s%04d", docPrefix, doc), rnd.Intn(500), fmt.Sprintf("session-%06d", rnd.Intn(8000)), 2,
				fmt.Sprintf("10.%d.%d.%d", rnd.Intn(4), rnd.Intn(30), rnd.Intn(250)), "Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/120.0.0.0 Safari/537.36",
				fmt.Sprintf("browser%04d", rnd.Intn(15)), fmt.Sprintf("os%04d", rnd.Intn(12)), "https://host0001.example.com/some/page", fmt.Sprintf("host%04d", rnd.Intn(50)), at)
			done++
		}
		exec(insertPages+strings.Join(rows, ","), args...)
	}
	for i := range 2000 {
		exec("INSERT INTO nodes (id, kb_id, type, name, content, meta, permissions, rag_info) VALUES (?, ?, 2, 'n', ?, '{}', '{}', '{}')", fmt.Sprintf("%s%04d", docPrefix, i), statLoadKB, strings.Repeat("内容", 2000))
	}
	exec("ANALYZE TABLE nodes")
	exec("ANALYZE TABLE stat_page_hours")
	exec("ANALYZE TABLE stat_pages")
	t.Logf("seeded in %v", time.Since(start).Round(time.Second))
}

func TestMeasureMySQLStat(t *testing.T) {
	dsn := os.Getenv("PW_LOAD_MYSQL_DSN")
	if dsn == "" {
		t.Skip("PW_LOAD_MYSQL_DSN not set")
	}
	db, err := pg.NewDB(&config.Config{DB: config.DBConfig{Driver: config.DBDriverMySQL, MySQLDSN: dsn, MySQLDatabase: mysqlDatabaseOf(t, dsn)}})
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	mr := miniredis.RunT(t)
	rdb, err := cache.NewCache(&config.Config{Redis: config.RedisConfig{Addr: mr.Addr()}})
	if err != nil {
		t.Fatal(err)
	}
	logger := &log.Logger{Logger: slog.Default()}
	stats, convs, nodes := NewStatRepository(db, rdb), NewConversationRepository(db, logger), NewNodeRepository(db, logger)

	var n int64
	must(t, db.Model(&domain.StatPageHour{}).Where("kb_id = ?", statLoadKB).Count(&n).Error)
	if n == 0 {
		seedStatLoad(t, db, envInt("PW_STAT_KBS", 150), envInt("PW_STAT_DOCS", 300), envInt("PW_STAT_RAW", 200000))
	}
	if os.Getenv("PW_STAT_KEEP") == "" {
		t.Cleanup(func() {
			for _, table := range []string{"stat_page_hours", "stat_pages", "nodes"} {
				for {
					res := db.Exec("DELETE FROM " + table + " WHERE kb_id LIKE 'load-stat-%' LIMIT 5000")
					if res.Error != nil || res.RowsAffected == 0 {
						break
					}
				}
			}
		})
	}
	for _, table := range []string{"stat_page_hours", "stat_pages"} {
		var rows int64
		must(t, db.Table(table).Count(&rows).Error)
		t.Logf("%s: %d rows", table, rows)
	}

	run := func(name string, f func() error) {
		t.Helper()
		var took [2]time.Duration
		for i := range took {
			start := time.Now()
			if err := f(); err != nil {
				t.Errorf("%s: %v", name, err)
				return
			}
			took[i] = time.Since(start).Round(time.Millisecond)
		}
		t.Logf("%-42s first %8v  again %8v", name, took[0], took[1])
	}
	run("last 24 hours", func() error { _, err := stats.SumRecentVisits(ctx, statLoadKB); return err })
	run("last 24 hours, load-stat-0001", func() error { _, err := stats.SumRecentVisits(ctx, "load-stat-0001"); return err })
	run("instant count", func() error { _, err := stats.GetInstantCount(ctx, statLoadKB); return err })
	run("instant pages", func() error { _, err := stats.GetInstantPages(ctx, statLoadKB); return err })
	run("node page views", func() error {
		_, err := nodes.GetNodeStatsByNodeId(ctx, statLoadKB, "0198f3b2-7c1e-7a55-9d10-000000000001")
		return err
	})
	run("page views of yesterday, all documents", func() error { _, err := stats.GetYesterdayPVByNode(ctx); return err })
	run("conversations", func() error { _, err := convs.GetConversationDistribution(ctx, statLoadKB); return err })
	for _, kb := range []string{statLoadKB, "load-stat-0001"} {
		for _, day := range []int64{7, 30, 90} {
			run(fmt.Sprintf("%d days of hourly rows, %s", day, kb), func() error {
				_, err := stats.SumStatHours(ctx, kb, utils.GetTimeHourOffset(-day*24), utils.GetTimeHourOffset(-24), utils.GetTimeHourOffset(0))
				return err
			})
		}
	}

	var ids struct{ MinID, MaxID int64 }
	must(t, db.Raw("SELECT MIN(id) AS min_id, MAX(id) AS max_id FROM stat_pages").Scan(&ids).Error)
	explain := func(name, sql string, args ...any) {
		t.Helper()
		var plan []struct {
			Type     string
			Key      string
			KeyLen   string
			Rows     int64
			Filtered float64
			Extra    string `gorm:"column:Extra"`
		}
		must(t, db.Raw("EXPLAIN "+sql, args...).Scan(&plan).Error)
		for _, p := range plan {
			t.Logf("%-42s type=%s key=%s key_len=%s rows=%d filtered=%.0f %s", name, p.Type, p.Key, p.KeyLen, p.Rows, p.Filtered, p.Extra)
		}
	}
	// the newest visits of all knowledge bases do not reach back to the
	// first ones of one with few visits
	old := statMaxVisits
	statMaxVisits = (ids.MaxID - ids.MinID) / 2
	for _, kb := range []string{statLoadKB, "load-stat-0001"} {
		sum, err := stats.SumRecentVisits(ctx, kb)
		must(t, err)
		run("last 24 hours, limited, "+kb, func() error { _, err := stats.SumRecentVisits(ctx, kb); return err })
		t.Logf("%s: %d visits, truncated %v", kb, sum.PageVisitCount, sum.Truncated)
	}
	statMaxVisits = old

	since := utils.GetTimeHourOffset(-24)
	for _, kb := range []string{statLoadKB, "load-stat-0001"} {
		explain("visits before the newest, "+kb, "SELECT node_id, session_id, scene, ip, browser_name, browser_os, referer_host, created_at FROM stat_pages WHERE kb_id = ? AND id <= ? LIMIT 20001",
			kb, (ids.MinID+ids.MaxID)/2)
	}
	explain("page views of yesterday", "SELECT stat_pages.node_id, COUNT(*) AS count FROM stat_pages JOIN nodes ON nodes.id = stat_pages.node_id AND nodes.kb_id = stat_pages.kb_id WHERE stat_pages.created_at < ? AND stat_pages.created_at >= ? GROUP BY stat_pages.node_id",
		since.Add(24*time.Hour), since)
	explain("id range", "SELECT MIN(id), MAX(id) FROM stat_pages")
	explain("visits of one segment", "SELECT node_id, session_id, scene, ip, browser_name, browser_os, referer_host FROM stat_pages WHERE id > ? AND id <= ? AND kb_id = ? AND created_at >= ?",
		ids.MaxID-statVisitSegment, ids.MaxID, statLoadKB, since)
	explain("oldest visit read", "SELECT created_at FROM stat_pages WHERE id <= ? ORDER BY id DESC LIMIT 1", ids.MinID+1000)
	explain("hourly rows of one segment", "SELECT hour, ip_count, geo_count, hot_page FROM stat_page_hours WHERE kb_id = ? AND hour >= ? AND hour < ? ORDER BY hour",
		statLoadKB, since.Add(-statHourSegment), since)
	explain("node page views", "SELECT COUNT(*) FROM (SELECT created_at FROM stat_pages WHERE kb_id = ? AND node_id = ? ORDER BY id DESC LIMIT 20000) AS newest WHERE created_at >= ?",
		statLoadKB, "0198f3b2-7c1e-7a55-9d10-000000000001", since)
}
