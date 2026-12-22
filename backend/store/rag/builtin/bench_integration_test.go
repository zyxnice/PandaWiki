//go:build integration

package builtin

import (
	"context"
	"database/sql"
	"fmt"
	"math/rand"
	"os"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/go-sql-driver/mysql"
	"gorm.io/gorm"
)

// Load test at the size the deployment is planned for: 10,000 documents,
// 100,000 chunks, 1024-dimensional vectors.
//
//	PW_IT_BENCH=1 PW_IT_MYSQL_DSN=... PW_IT_MYSQL_ADMIN_DSN=root@tcp(...)/ \
//	  go test -tags integration -run Benchmark100k -v -timeout 60m ./store/rag/builtin
//
// The admin DSN (optional) reads server counters (Questions,
// Threads_connected, performance_schema statement digests).
func TestIntegrationBenchmark100k(t *testing.T) {
	if os.Getenv("PW_IT_BENCH") == "" {
		t.Skip("PW_IT_BENCH not set")
	}
	docs := envInt("PW_IT_BENCH_DOCS", 10000)
	perDoc := envInt("PW_IT_BENCH_CHUNKS_PER_DOC", 10)
	dim := envInt("PW_IT_BENCH_DIM", 1024)

	db := openTestDB(t)
	timer := &stmtTimer{}
	if err := timer.install(db.DB); err != nil {
		t.Fatal(err)
	}
	srv := newModelServer(t, dim)
	store := NewMySQLStore(db.DB, testLogger())
	// measures the database, not the production write limit
	store.SetWriteLimit(1<<30, 1<<40)
	srv.configure(t, store, false, false)
	admin := openAdmin(t)
	ctx := context.Background()

	// ---- write ----
	ds := "bench-dataset"
	if _, err := store.ClaimDatasetModel(ctx, ds, "OpenAI|"+fmt.Sprintf("mock-embed-%d", dim)+"|"+srv.URL+"/v1|", dim); err != nil {
		t.Fatal(err)
	}
	r := rand.New(rand.NewSource(7))
	vocab := []rune(benchVocab)
	text := func(n int) string {
		var b strings.Builder
		for i := 0; i < n; i++ {
			if i%20 == 19 {
				b.WriteRune('。')
				continue
			}
			b.WriteRune(vocab[r.Intn(len(vocab))])
		}
		return b.String()
	}
	writeStart := time.Now()
	before := serverCounters(t, admin)
	for d := 0; d < docs; d++ {
		doc := &DocRecord{ID: fmt.Sprintf("doc-%05d", d), DatasetID: ds, Title: "文档 " + strconv.Itoa(d), ACL: DocACL{Open: d%10 != 0, Groups: []int{d % 7}}, Status: StatusRunning}
		if err := store.SaveDocStatus(ctx, doc); err != nil {
			t.Fatal(err)
		}
		chunks := make([]ChunkRecord, perDoc)
		for i := range chunks {
			v := make([]float32, dim)
			for j := range v {
				v[j] = float32(r.NormFloat64())
			}
			unit := append([]float32(nil), v...)
			Normalize(unit)
			q := quantize(unit)
			content := text(600)
			b := newBloom(termSet(doc.Title, content))
			chunks[i] = ChunkRecord{Seq: i, Content: content, Q: q.q, QScale: q.scale, Terms: b.bits, TermCount: int(b.terms), TermFormat: termFormat}
		}
		doc.Status = StatusSucceeded
		if err := store.PublishDoc(ctx, doc, chunks); err != nil {
			t.Fatal(err)
		}
	}
	after := serverCounters(t, admin)
	t.Logf("写入: %d 篇 / %d 分片, 用时 %s, 语句 %d, 平均 %.0f 条/秒",
		docs, docs*perDoc, time.Since(writeStart).Round(time.Second), after.questions-before.questions,
		float64(after.questions-before.questions)/time.Since(writeStart).Seconds())
	logTableSizes(t, admin)

	t.Logf("  写入阶段最慢语句（客户端计时）: %s", timer.take())

	// ---- load (api start) ----
	runtime.GC()
	var m0, m1 runtime.MemStats
	runtime.ReadMemStats(&m0)
	e := NewEngine(store, NewStoreModels(store, testLogger()), testLogger(), Config{SyncInterval: time.Second})
	before = serverCounters(t, admin)
	loadStart := time.Now()
	if err := e.Warmup(ctx); err != nil {
		t.Fatal(err)
	}
	loadTook := time.Since(loadStart)
	after = serverCounters(t, admin)
	runtime.GC()
	runtime.ReadMemStats(&m1)
	nd, nc, ib := e.Stats()
	t.Logf("启动加载: %d 篇 / %d 分片, 用时 %s, MySQL 语句 %d（%.1f 条/秒）, 收到 %.1f MiB, 索引估算 %.1f MiB, Go 堆增加 %.1f MiB",
		nd, nc, loadTook.Round(time.Millisecond), after.questions-before.questions,
		float64(after.questions-before.questions)/loadTook.Seconds(), float64(after.bytesSent-before.bytesSent)/(1<<20),
		float64(ib)/(1<<20), float64(int64(m1.HeapAlloc)-int64(m0.HeapAlloc))/(1<<20))
	t.Logf("  启动加载最慢语句（客户端计时）: %s", timer.take())

	// ---- search ----
	queries := make([]string, 200)
	for i := range queries {
		queries[i] = text(12)
	}
	idx := e.loaded(ds)
	var scan []time.Duration
	for _, q := range queries {
		qv := hashEmbed(q, dim)
		qq := quantize(qv)
		st := time.Now()
		idx.search(&qq, queryTerms(q), Access{Groups: []int{1, 2}}, 60, 60)
		scan = append(scan, time.Since(st))
	}
	t.Logf("进程内扫描（向量+关键词，%d 分片）: p50 %s, p95 %s, p99 %s, GOMAXPROCS=%d", nc, pct(scan, 50), pct(scan, 95), pct(scan, 99), runtime.GOMAXPROCS(0))

	before = serverCounters(t, admin)
	timer.take()
	var lat []time.Duration
	var mu sync.Mutex
	var wg sync.WaitGroup
	start := time.Now()
	maxThreads := 0
	stop := make(chan struct{})
	go func() {
		for {
			select {
			case <-stop:
				return
			case <-time.After(50 * time.Millisecond):
				c := serverCounters(t, admin)
				mu.Lock()
				maxThreads = max(maxThreads, c.threadsConnected)
				mu.Unlock()
			}
		}
	}()
	jobs := make(chan string)
	for w := 0; w < 8; w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for q := range jobs {
				st := time.Now()
				if _, _, err := e.Search(ctx, SearchRequest{DatasetID: ds, Query: q, Access: Access{Groups: []int{1, 2}}, MaxPerDoc: 3}); err != nil {
					t.Error(err)
				}
				mu.Lock()
				lat = append(lat, time.Since(st))
				mu.Unlock()
			}
		}()
	}
	for i := 0; i < 1000; i++ {
		jobs <- queries[i%len(queries)]
	}
	close(jobs)
	wg.Wait()
	close(stop)
	took := time.Since(start)
	after = serverCounters(t, admin)
	stmts := after.questions - before.questions
	t.Logf("检索 1000 次（8 并发，含 mock 向量接口调用）: %.0f 次/秒, p50 %s, p95 %s, p99 %s; MySQL 语句 %d（每次检索 %.1f 条，%.0f 条/秒），服务端连接数峰值 %d",
		1000/took.Seconds(), pct(lat, 50), pct(lat, 95), pct(lat, 99), stmts, float64(stmts)/1000, float64(stmts)/took.Seconds(), maxThreads)
	t.Logf("  检索阶段最慢语句（客户端计时，含网络）: %s", timer.take())
}

// stmtTimer records the slowest statement seen through gorm.
type stmtTimer struct {
	mu  sync.Mutex
	max time.Duration
	sql string
	n   int
}

func (s *stmtTimer) install(db *gorm.DB) error {
	before := func(tx *gorm.DB) { tx.InstanceSet("bench:start", time.Now()) }
	after := func(tx *gorm.DB) {
		v, ok := tx.InstanceGet("bench:start")
		if !ok {
			return
		}
		d := time.Since(v.(time.Time))
		s.mu.Lock()
		s.n++
		if d > s.max {
			s.max, s.sql = d, tx.Statement.SQL.String()
		}
		s.mu.Unlock()
	}
	cb := db.Callback()
	if err := cb.Query().Before("gorm:query").Register("bench:before_query", before); err != nil {
		return err
	}
	if err := cb.Query().After("gorm:query").Register("bench:after_query", after); err != nil {
		return err
	}
	if err := cb.Row().Before("gorm:row").Register("bench:before_row", before); err != nil {
		return err
	}
	if err := cb.Row().After("gorm:row").Register("bench:after_row", after); err != nil {
		return err
	}
	if err := cb.Raw().Before("gorm:raw").Register("bench:before_raw", before); err != nil {
		return err
	}
	return cb.Raw().After("gorm:raw").Register("bench:after_raw", after)
}

func (s *stmtTimer) take() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	sql := s.sql
	if len(sql) > 120 {
		sql = sql[:120] + "…"
	}
	out := fmt.Sprintf("%s（共 %d 条）: %s", s.max.Round(10*time.Microsecond), s.n, sql)
	s.max, s.sql, s.n = 0, "", 0
	return out
}

const benchVocab = "的一是在不了有和人这中大为上个国我以要他时来用们生到作地于出就分对成会可主发年动同工也能下过子说产种面而方后多定行学法所民得经十三之进着等部度家电力里如水化高自二理起小物现实加量都两体制机当使点从业本去把性好应开它合还因由其些然前外天政四日那社义事平形相全表间样与关各重新线内数正心反你明看原又么利比或但质气第向道命此变条只没结解问意建月公无系军很情者最立代想已通并提直题党程展五果料象员革位入常文总次品式活设及管特件长求老头基资边流路级少图山统接知较将组见计别她手角期根论运农指几九区强放决西被干做必战先回则任取据处理府研质"

func envInt(k string, d int) int {
	if v, err := strconv.Atoi(os.Getenv(k)); err == nil && v > 0 {
		return v
	}
	return d
}

func pct(d []time.Duration, p int) time.Duration {
	s := append([]time.Duration(nil), d...)
	sort.Slice(s, func(i, j int) bool { return s[i] < s[j] })
	return s[min(len(s)-1, len(s)*p/100)].Round(10 * time.Microsecond)
}

func openAdmin(t testing.TB) *sql.DB {
	dsn := os.Getenv("PW_IT_MYSQL_ADMIN_DSN")
	if dsn == "" {
		return nil
	}
	db, err := sql.Open("mysql", dsn)
	if err != nil {
		t.Fatal(err)
	}
	db.SetMaxOpenConns(2)
	t.Cleanup(func() { _ = db.Close() })
	return db
}

type counters struct {
	questions, bytesSent int64
	threadsConnected     int
}

func serverCounters(t testing.TB, admin *sql.DB) counters {
	var c counters
	if admin == nil {
		return c
	}
	rows, err := admin.Query("SHOW GLOBAL STATUS WHERE Variable_name IN ('Questions', 'Bytes_sent', 'Threads_connected')")
	if err != nil {
		t.Logf("status: %v", err)
		return c
	}
	defer rows.Close()
	for rows.Next() {
		var k, v string
		_ = rows.Scan(&k, &v)
		n, _ := strconv.ParseInt(v, 10, 64)
		switch k {
		case "Questions":
			c.questions = n
		case "Bytes_sent":
			c.bytesSent = n
		case "Threads_connected":
			c.threadsConnected = int(n)
		}
	}
	return c
}

func logTableSizes(t testing.TB, admin *sql.DB) {
	if admin == nil {
		return
	}
	cfg, err := mysql.ParseDSN(os.Getenv("PW_IT_MYSQL_DSN"))
	if err != nil {
		return
	}
	for _, tbl := range []string{"rag_chunks", "rag_documents", "rag_changes"} {
		// refresh TABLE_ROWS / DATA_LENGTH (estimates otherwise lag behind)
		_, _ = admin.Exec("ANALYZE TABLE `" + cfg.DBName + "`." + tbl)
	}
	rows, err := admin.Query(`SELECT TABLE_NAME, TABLE_ROWS, ROUND((DATA_LENGTH+INDEX_LENGTH)/1048576) FROM information_schema.TABLES
		WHERE TABLE_SCHEMA = ? AND TABLE_NAME LIKE 'rag\_%' ORDER BY TABLE_NAME`, cfg.DBName)
	if err != nil {
		return
	}
	defer rows.Close()
	for rows.Next() {
		var name string
		var n, mb int64
		_ = rows.Scan(&name, &n, &mb)
		t.Logf("  表 %s: 约 %d 行, %d MiB", name, n, mb)
	}
}
