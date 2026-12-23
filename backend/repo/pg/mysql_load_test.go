//go:build loadtest && integration

// Load test of the repo layer against MySQL, as one api process would use it
// (pool limit from DB_MAX_OPEN_CONNS, default 10). Reports what the shared
// instance sees: QPS, connections, slowest statement.
//
//	PW_LOAD_MYSQL_DSN='pw:pw@tcp(127.0.0.1:3306)/pandawiki' \
//	PW_LOAD_ROOT_DSN='root:rootpw@tcp(127.0.0.1:3306)/' \
//	go test -tags "integration loadtest" ./repo/pg -run LoadMySQL -v -timeout 20m
//
// PW_LOAD_ROOT_DSN (optional) reads global status and performance_schema;
// PandaWiki itself never needs those privileges.
package pg

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"math/rand"
	"os"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/cloudwego/eino/schema"
	_ "github.com/go-sql-driver/mysql"
	"github.com/google/uuid"

	"github.com/chaitin/panda-wiki/config"
	"github.com/chaitin/panda-wiki/consts"
	"github.com/chaitin/panda-wiki/domain"
	"github.com/chaitin/panda-wiki/log"
	"github.com/chaitin/panda-wiki/store/cache"
	"github.com/chaitin/panda-wiki/store/pg"
)

func envInt(name string, def int) int {
	if v, err := strconv.Atoi(os.Getenv(name)); err == nil && v > 0 {
		return v
	}
	return def
}

type opStats struct {
	mu   sync.Mutex
	lat  map[string][]time.Duration
	errs map[string]int
}

func (s *opStats) add(op string, d time.Duration, err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.lat[op] = append(s.lat[op], d)
	if err != nil {
		s.errs[op]++
	}
}

func pct(ds []time.Duration, p float64) time.Duration {
	if len(ds) == 0 {
		return 0
	}
	i := int(float64(len(ds)-1) * p)
	return ds[i]
}

func globalStatus(t *testing.T, root *sql.DB, name string) int64 {
	t.Helper()
	var k string
	var v int64
	if err := root.QueryRow("SHOW GLOBAL STATUS LIKE '"+name+"'").Scan(&k, &v); err != nil {
		t.Fatal(err)
	}
	return v
}

var errSearchShed = errors.New("admin search shed")

func TestLoadMySQL(t *testing.T) {
	dsn := os.Getenv("PW_LOAD_MYSQL_DSN")
	if dsn == "" {
		t.Skip("PW_LOAD_MYSQL_DSN not set")
	}
	docs := envInt("PW_LOAD_DOCS", 2000)
	workers := envInt("PW_LOAD_WORKERS", 32)
	duration := time.Duration(envInt("PW_LOAD_SECONDS", 30)) * time.Second
	rate := envInt("PW_LOAD_RATE", 0) // business operations per second; 0 = as fast as the pool allows

	db, err := pg.NewDB(&config.Config{DB: config.DBConfig{Driver: config.DBDriverMySQL, MySQLDSN: dsn, MySQLDatabase: mysqlDatabaseOf(t, dsn)}})
	if err != nil {
		t.Fatal(err)
	}
	mr := miniredis.RunT(t)
	rdb, err := cache.NewCache(&config.Config{Redis: config.RedisConfig{Addr: mr.Addr()}})
	if err != nil {
		t.Fatal(err)
	}
	logger := &log.Logger{Logger: slog.Default()}
	ctx := context.Background()
	sock, _ := fakeCaddyAdmin(t)
	users := NewUserRepository(db, logger)
	kbRepo := NewKnowledgeBaseRepository(db, &config.Config{CaddyAPI: sock}, logger, nil)
	nodes := NewNodeRepository(db, logger)
	navs := NewNavRepository(db, logger)
	stats := NewStatRepository(db, rdb)
	convs := NewConversationRepository(db, logger)
	wecom := NewWecomAuthRepo(db, logger)
	comments := NewCommentRepository(db, logger)
	tag := strings.ReplaceAll(uuid.NewString(), "-", "")[:8]

	// --- seed: one knowledge base with `docs` published documents ---
	seedStart := time.Now()
	admin := &domain.User{ID: uuid.NewString(), Account: "load-" + tag, Password: "x", Role: consts.UserRoleAdmin}
	must(t, users.CreateUser(ctx, admin, consts.LicenseEditionFree))
	authCtx := context.WithValue(ctx, domain.CtxAuthInfoKey, &domain.CtxAuthInfo{UserId: admin.ID})
	kb := &domain.KnowledgeBase{ID: uuid.NewString(), Name: "load", AccessSettings: domain.AccessSettings{Ports: []int{80}, Hosts: []string{"load-" + tag + ".example.com"}}}
	must(t, kbRepo.CreateKnowledgeBase(authCtx, 1<<20, kb))
	nav := &domain.Nav{ID: uuid.NewString(), Name: "nav", KbID: kb.ID}
	must(t, navs.Create(ctx, nav, nil))
	body := strings.Repeat("PandaWiki 文档内容，用于压测。", 400) // ~12 KB
	folders := make([]string, 0, 20)
	for i := 0; i < 20; i++ {
		id, err := nodes.Create(ctx, &domain.CreateNodeReq{KBID: kb.ID, NavId: nav.ID, Type: domain.NodeTypeFolder, Name: fmt.Sprintf("目录%d", i), MaxNode: 1 << 30}, admin.ID)
		must(t, err)
		folders = append(folders, id)
	}
	docIDs := make([]string, 0, docs)
	for i := 0; i < docs; i++ {
		id, err := nodes.Create(ctx, &domain.CreateNodeReq{KBID: kb.ID, NavId: nav.ID, ParentID: folders[i%len(folders)], Type: domain.NodeTypeDocument,
			Name: fmt.Sprintf("文档 %d", i), Content: body, Summary: ptr("摘要"), MaxNode: 1 << 30}, admin.ID)
		must(t, err)
		docIDs = append(docIDs, id)
	}
	all := append(append([]string{}, folders...), docIDs...)
	for i := 0; i < len(all); i += 100 {
		end := min(i+100, len(all))
		rel, err := nodes.CreateNodeReleases(ctx, kb.ID, admin.ID, all[i:end])
		must(t, err)
		for _, r := range rel {
			must(t, nodes.UpdateNodeReleaseDocID(ctx, r, "d-"+r))
		}
	}
	must(t, kbRepo.CreateKBRelease(ctx, &domain.KBRelease{ID: uuid.NewString(), KBID: kb.ID, Tag: "v1", PublisherId: admin.ID}))
	app, err := NewAppRepository(db, logger).GetOrCreateAppByKBIDAndType(ctx, kb.ID, domain.AppTypeWeb)
	must(t, err)
	t.Logf("seeded %d documents in %s", docs, time.Since(seedStart).Round(time.Millisecond))

	// --- measure ---
	var root *sql.DB
	if r := os.Getenv("PW_LOAD_ROOT_DSN"); r != "" {
		root, err = sql.Open("mysql", r)
		if err != nil {
			t.Fatal(err)
		}
		defer root.Close()
		// test instance only: per-statement maxima and a slow log with the
		// statement text (prepared statements do not show up in the digest
		// summary). PandaWiki never touches global settings.
		for _, q := range []string{
			"TRUNCATE TABLE performance_schema.events_statements_summary_global_by_event_name",
			"SET GLOBAL log_output = 'TABLE'",
			"SET GLOBAL long_query_time = 0.01",
			"SET GLOBAL slow_query_log = 1",
			"TRUNCATE TABLE mysql.slow_log",
		} {
			if _, err := root.Exec(q); err != nil {
				t.Logf("%s: %v", q, err)
			}
		}
		defer func() { _, _ = root.Exec("SET GLOBAL slow_query_log = 0") }()
	}
	var q0 int64
	if root != nil {
		q0 = globalStatus(t, root, "Questions")
	}
	sqlDB, _ := db.DB.DB()

	st := &opStats{lat: map[string][]time.Duration{}, errs: map[string]int{}}
	type op struct {
		name   string
		weight int
		run    func(r *rand.Rand) error
	}
	ops := []op{
		{"share_detail", 35, func(r *rand.Rand) error {
			_, err := nodes.GetNodeReleaseDetailByKBIDAndID(ctx, kb.ID, docIDs[r.Intn(len(docIDs))])
			return err
		}},
		{"stat_page_insert", 25, func(r *rand.Rand) error {
			return stats.CreateStatPage(ctx, &domain.StatPage{KBID: kb.ID, NodeID: docIDs[r.Intn(len(docIDs))], SessionID: strconv.Itoa(r.Intn(1000)),
				Scene: domain.StatPageSceneNodeDetail, IP: fmt.Sprintf("10.0.%d.%d", r.Intn(255), r.Intn(255)), BrowserName: "Chrome", BrowserOS: "Windows", RefererHost: "intranet"})
		}},
		{"share_tree", 5, func(*rand.Rand) error {
			_, err := nodes.GetNodeReleaseListByKBID(ctx, kb.ID)
			return err
		}},
		{"recent_visits", 5, func(*rand.Rand) error {
			_, err := stats.SumRecentVisits(ctx, kb.ID)
			return err
		}},
		// Far more admin searches than real use (1% of 200 ops/s = 2/s). Each
		// scans every document body; contentSearchSlots lets two run at once
		// and the rest wait up to 3s, then are shed (reported, not failures).
		{"admin_node_list_search", 1, func(r *rand.Rand) error {
			sctx, cancel := context.WithTimeout(ctx, 3*time.Second)
			defer cancel()
			_, err := nodes.GetList(sctx, &domain.GetNodeListReq{KBID: kb.ID, Search: fmt.Sprintf("文档 %d", r.Intn(docs))})
			if err != nil && strings.Contains(err.Error(), "document search slot") {
				return errSearchShed
			}
			return err
		}},
		{"latest_releases_50", 5, func(r *rand.Rand) error {
			start := r.Intn(len(docIDs) - 50)
			_, err := nodes.GetLatestNodeReleaseByNodeIDs(ctx, kb.ID, docIDs[start:start+50])
			return err
		}},
		{"wecom_login", 5, func(r *rand.Rand) error {
			_, err := wecom.UpsertKBAuth(ctx, kb.ID, fmt.Sprintf("user%d", r.Intn(500)), "10.1.1.1", domain.AuthUserInfo{Username: "u"})
			return err
		}},
		{"chat_message", 10, func(r *rand.Rand) error {
			c := &domain.Conversation{ID: uuid.NewString(), Nonce: "n", KBID: kb.ID, AppID: app.ID, Subject: "q", CreatedAt: time.Now()}
			if err := convs.CreateConversation(ctx, c); err != nil {
				return err
			}
			return convs.CreateConversationMessage(ctx, &domain.ConversationMessage{ID: uuid.NewString(), ConversationID: c.ID, AppID: app.ID, KBID: kb.ID,
				Role: schema.Assistant, Content: body[:2000], CreatedAt: time.Now()}, []*domain.ConversationReference{{ConversationID: c.ID, AppID: app.ID, NodeID: docIDs[r.Intn(len(docIDs))]}})
		}},
		{"comment_list", 5, func(r *rand.Rand) error {
			_, _, err := comments.GetCommentList(ctx, kb.ID, docIDs[r.Intn(len(docIDs))])
			return err
		}},
	}
	var wheel []int
	for i, o := range ops {
		for j := 0; j < o.weight; j++ {
			wheel = append(wheel, i)
		}
	}

	var maxInUse, maxOpen atomic.Int64
	stop := make(chan struct{})
	var threadsMax int64
	var samplerWG sync.WaitGroup
	samplerWG.Add(1)
	go func() {
		defer samplerWG.Done()
		tk := time.NewTicker(100 * time.Millisecond)
		defer tk.Stop()
		for {
			select {
			case <-stop:
				return
			case <-tk.C:
				s := sqlDB.Stats()
				if int64(s.InUse) > maxInUse.Load() {
					maxInUse.Store(int64(s.InUse))
				}
				if int64(s.OpenConnections) > maxOpen.Load() {
					maxOpen.Store(int64(s.OpenConnections))
				}
				if root != nil {
					if v := globalStatus(t, root, "Threads_connected"); v > threadsMax {
						threadsMax = v
					}
				}
			}
		}
	}()

	deadline := time.Now().Add(duration)
	var tokens chan struct{}
	if rate > 0 {
		tokens = make(chan struct{}, rate)
		go func() {
			tk := time.NewTicker(time.Second / time.Duration(rate))
			defer tk.Stop()
			for time.Now().Before(deadline) {
				<-tk.C
				select {
				case tokens <- struct{}{}:
				default:
				}
			}
			close(tokens)
		}()
	}
	var wg sync.WaitGroup
	var total atomic.Int64
	for w := 0; w < workers; w++ {
		wg.Add(1)
		go func(seed int64) {
			defer wg.Done()
			r := rand.New(rand.NewSource(seed))
			for time.Now().Before(deadline) {
				if tokens != nil {
					if _, ok := <-tokens; !ok {
						return
					}
				}
				o := ops[wheel[r.Intn(len(wheel))]]
				t0 := time.Now()
				err := o.run(r)
				if errors.Is(err, errSearchShed) {
					st.add(o.name+"_shed", time.Since(t0), nil)
				} else {
					st.add(o.name, time.Since(t0), err)
				}
				total.Add(1)
			}
		}(int64(w))
	}
	wg.Wait()
	close(stop)
	samplerWG.Wait()
	elapsed := duration.Seconds()

	var report strings.Builder
	fmt.Fprintf(&report, "\n=== MySQL load test: %d docs, %d workers, rate limit %d ops/s (0 = none), %s, pool max %d ===\n", docs, workers, rate, duration, sqlDB.Stats().MaxOpenConnections)
	fmt.Fprintf(&report, "client ops: %d (%.0f ops/s)\n", total.Load(), float64(total.Load())/elapsed)
	fmt.Fprintf(&report, "%-24s %8s %6s %9s %9s %9s\n", "op", "count", "errors", "p50", "p99", "max")
	names := make([]string, 0, len(st.lat))
	for n := range st.lat {
		names = append(names, n)
	}
	sort.Strings(names)
	failed := 0
	for _, n := range names {
		ds := st.lat[n]
		sort.Slice(ds, func(i, j int) bool { return ds[i] < ds[j] })
		fmt.Fprintf(&report, "%-24s %8d %6d %9s %9s %9s\n", n, len(ds), st.errs[n], pct(ds, .5).Round(10*time.Microsecond), pct(ds, .99).Round(10*time.Microsecond), ds[len(ds)-1].Round(10*time.Microsecond))
		failed += st.errs[n]
	}
	fmt.Fprintf(&report, "pool: max in use %d, max open %d, waits %d, wait time %s\n", maxInUse.Load(), maxOpen.Load(), sqlDB.Stats().WaitCount, sqlDB.Stats().WaitDuration.Round(time.Millisecond))
	if root != nil {
		q1 := globalStatus(t, root, "Questions")
		fmt.Fprintf(&report, "server: %.0f queries/s (Questions), Threads_connected max %d\n", float64(q1-q0)/elapsed, threadsMax)
		rows, err := root.Query(`SELECT EVENT_NAME, COUNT_STAR, ROUND(MAX_TIMER_WAIT/1e9, 2), ROUND(AVG_TIMER_WAIT/1e9, 3)
FROM performance_schema.events_statements_summary_global_by_event_name
WHERE COUNT_STAR > 0 ORDER BY MAX_TIMER_WAIT DESC LIMIT 6`)
		if err == nil {
			fmt.Fprintf(&report, "slowest single statement per type (performance_schema, ms):\n")
			for rows.Next() {
				var name string
				var cnt int64
				var maxMS, avgMS float64
				if err := rows.Scan(&name, &cnt, &maxMS, &avgMS); err == nil {
					fmt.Fprintf(&report, "  %-36s max %8.2f  avg %7.3f  n=%d\n", name, maxMS, avgMS, cnt)
				}
			}
			_ = rows.Close()
		}
		rows, err = root.Query(`SELECT ROUND(TIME_TO_SEC(query_time)*1000 + MICROSECOND(query_time)/1000, 2), rows_examined, LEFT(REPLACE(CONVERT(sql_text USING utf8mb4), '\n', ' '), 220)
FROM mysql.slow_log WHERE sql_text NOT LIKE 'SET GLOBAL%' ORDER BY query_time DESC LIMIT 5`)
		if err == nil {
			fmt.Fprintf(&report, "slow log (>= 10 ms):\n")
			for rows.Next() {
				var ms float64
				var examined int64
				var text string
				if err := rows.Scan(&ms, &examined, &text); err == nil {
					fmt.Fprintf(&report, "  %8.2f ms  rows_examined=%-6d %s\n", ms, examined, text)
				}
			}
			_ = rows.Close()
		} else {
			fmt.Fprintf(&report, "slow log not readable: %v\n", err)
		}
	}
	t.Log(report.String())
	if failed > 0 {
		t.Fatalf("%d operations failed", failed)
	}

	// clean up the knowledge base (batched deletes)
	t0 := time.Now()
	_, err = nodes.Delete(ctx, kb.ID, folders)
	must(t, err)
	must(t, kbRepo.DeleteKnowledgeBase(ctx, kb.ID))
	t.Logf("deleted %d documents in %s", docs, time.Since(t0).Round(time.Millisecond))
}
