//go:build integration

package builtin

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	mysqldriver "github.com/go-sql-driver/mysql"

	"github.com/chaitin/panda-wiki/config"
	"github.com/chaitin/panda-wiki/store/pg"
)

// PW_IT_MYSQL_DSN=user:pass@tcp(host:3306)/db go test -tags integration ./store/rag/builtin -run MySQL
//
// The account only needs privileges on its own database. Migrations of the
// business schema and of the retrieval tables (000100) run first.
func openTestDB(t testing.TB) *pg.DB {
	t.Helper()
	dsn := os.Getenv("PW_IT_MYSQL_DSN")
	if dsn == "" {
		t.Skip("PW_IT_MYSQL_DSN not set")
	}
	db, err := pg.NewDB(&config.Config{DB: config.DBConfig{Driver: config.DBDriverMySQL, MySQLDSN: dsn, MySQLDatabase: mysqlDatabaseOf(t, dsn)}})
	if err != nil {
		t.Fatal(err)
	}
	for _, table := range []string{"rag_chunks", "rag_documents", "rag_datasets", "rag_changes", "rag_models"} {
		if err := db.Exec("DELETE FROM " + table).Error; err != nil {
			t.Fatal(err)
		}
	}
	t.Cleanup(func() {
		if sqlDB, err := db.DB.DB(); err == nil {
			_ = sqlDB.Close()
		}
	})
	return db
}

// modelServer is an OpenAI-compatible mock: /embeddings (hashEmbed),
// /rerank and /chat/completions.
type modelServer struct {
	*httptest.Server
	dim        int
	embedCalls atomic.Int64
	failEmbeds atomic.Int64
	rerankHits atomic.Int64
	rewrite    string
}

func newModelServer(t testing.TB, dim int) *modelServer {
	m := &modelServer{dim: dim}
	m.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasSuffix(r.URL.Path, "/embeddings"):
			m.embedCalls.Add(1)
			if m.failEmbeds.Load() > 0 {
				m.failEmbeds.Add(-1)
				http.Error(w, `{"error":{"message":"overloaded"}}`, http.StatusServiceUnavailable)
				return
			}
			var req struct {
				Input any `json:"input"`
			}
			_ = json.NewDecoder(r.Body).Decode(&req)
			var inputs []string
			switch v := req.Input.(type) {
			case string:
				inputs = []string{v}
			case []any:
				for _, x := range v {
					inputs = append(inputs, fmt.Sprint(x))
				}
			}
			type item struct {
				Object    string    `json:"object"`
				Index     int       `json:"index"`
				Embedding []float32 `json:"embedding"`
			}
			resp := struct {
				Object string         `json:"object"`
				Data   []item         `json:"data"`
				Model  string         `json:"model"`
				Usage  map[string]int `json:"usage"`
			}{Object: "list", Model: "mock-embed", Usage: map[string]int{"prompt_tokens": 1, "total_tokens": 1}}
			for i, in := range inputs {
				resp.Data = append(resp.Data, item{Object: "embedding", Index: i, Embedding: hashEmbed(in, m.dim)})
			}
			_ = json.NewEncoder(w).Encode(resp)
		case strings.HasSuffix(r.URL.Path, "/rerank"):
			m.rerankHits.Add(1)
			var req struct {
				Query     string   `json:"query"`
				Documents []string `json:"documents"`
			}
			_ = json.NewDecoder(r.Body).Decode(&req)
			type res struct {
				Index          int     `json:"index"`
				RelevanceScore float64 `json:"relevance_score"`
			}
			var out []res
			for i, d := range req.Documents {
				out = append(out, res{Index: i, RelevanceScore: Cosine(hashEmbed(req.Query, m.dim), hashEmbed(d, m.dim))})
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"model": "mock-rerank", "results": out})
		case strings.HasSuffix(r.URL.Path, "/chat/completions"):
			_ = json.NewEncoder(w).Encode(map[string]any{
				"id": "x", "object": "chat.completion", "created": 1, "model": "mock-chat",
				"choices": []map[string]any{{"index": 0, "finish_reason": "stop", "message": map[string]any{"role": "assistant", "content": m.rewrite}}},
			})
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(m.Close)
	return m
}

func (m *modelServer) configure(t testing.TB, s Store, withRerank, withChat bool) {
	t.Helper()
	ctx := context.Background()
	save := func(id, typ, model string) {
		if err := s.SaveModel(ctx, &ModelRecord{ID: id, Type: typ, Provider: "OpenAI", Model: model, BaseURL: m.URL + "/v1", APIKey: "sk-test", IsActive: true, IsDefault: true}); err != nil {
			t.Fatal(err)
		}
	}
	save("emb", "embedding", fmt.Sprintf("mock-embed-%d", m.dim))
	if withRerank {
		save("rr", "rerank", "mock-rerank")
	}
	if withChat {
		save("chat", "chat", "mock-chat")
	}
}

func newMySQLEngine(t testing.TB, db *pg.DB, cfg Config) (*Engine, *MySQLStore, Models) {
	store := NewMySQLStore(db.DB, testLogger())
	models := NewStoreModels(store, testLogger())
	if cfg.SyncInterval == 0 {
		cfg.SyncInterval = time.Nanosecond
	}
	if cfg.EmbedBackoff == 0 {
		cfg.EmbedBackoff = 10 * time.Millisecond
	}
	return NewEngine(store, models, testLogger(), cfg), store, models
}

func TestIntegrationMySQLQAPermissionsAndTwoProcesses(t *testing.T) {
	db := openTestDB(t)
	srv := newModelServer(t, 256)
	consumer, store, _ := newMySQLEngine(t, db, Config{})
	srv.configure(t, store, false, true)
	f := loadQA(t)
	ds := indexQA(t, consumer, f)

	// The api process starts later and loads everything from MySQL.
	api, _, apiModels := newMySQLEngine(t, db, Config{LoadBatch: 5})
	if err := api.Warmup(context.Background()); err != nil {
		t.Fatal(err)
	}
	hit1, hit3 := evalQA(t, api, ds, f)
	t.Logf("中文问答样例（MySQL + mock 向量接口）: %d 题, hit@1=%d, hit@3=%d", len(f.Questions), hit1, hit3)
	if hit3 < len(f.Questions)-1 {
		t.Fatalf("hit@3 = %d/%d", hit3, len(f.Questions))
	}
	// with a rerank model configured, it reorders the candidates
	srv.configure(t, store, true, true)
	apiModels.Invalidate()
	hit1, hit3 = evalQA(t, api, ds, f)
	t.Logf("中文问答样例（加 mock 重排模型）: hit@1=%d, hit@3=%d", hit1, hit3)
	if srv.rerankHits.Load() == 0 {
		t.Fatal("rerank model was not used")
	}
	for _, q := range f.ACLQuestions {
		_, rs, err := api.Search(context.Background(), SearchRequest{DatasetID: ds, Query: q.Q, Access: Access{Groups: q.Groups}})
		if err != nil {
			t.Fatal(err)
		}
		if q.Expect != "" && rankOf(rs, q.Expect) == 0 {
			t.Errorf("%q groups %v: want %s, got %v", q.Q, q.Groups, q.Expect, docsOf(rs))
		}
		if q.Forbid != "" && rankOf(rs, q.Forbid) != 0 {
			t.Errorf("%q groups %v: must not see %s", q.Q, q.Groups, q.Forbid)
		}
	}

	// multi-turn: the chat model rewrites the question
	srv.rewrite = "差旅报销 高铁 飞机 交通标准"
	q, rs, err := api.Search(context.Background(), SearchRequest{DatasetID: ds, Query: "那交通呢",
		History: []Turn{{Role: "user", Content: "出差住宿标准"}, {Role: "assistant", Content: "600 元"}}})
	if err != nil || q != srv.rewrite || rankOf(rs, "doc-reimburse") != 1 {
		t.Fatalf("rewrite: %q %v %v", q, err, docsOf(rs))
	}

	// writes by the consumer reach the api through the change log
	ctx := context.Background()
	if _, err := consumer.IndexDocument(ctx, IndexRequest{DatasetID: ds, DocID: "doc-new", Title: "停车场", Markdown: "地下停车场月卡 300 元", ACL: DocACL{Open: true}}); err != nil {
		t.Fatal(err)
	}
	if err := consumer.SetDocumentACL(ctx, ds, "doc-vpn", DocACL{Groups: []int{42}}); err != nil {
		t.Fatal(err)
	}
	if err := consumer.DeleteDocuments(ctx, ds, []string{"doc-wifi"}); err != nil {
		t.Fatal(err)
	}
	// the api's background loop (Start) picks the changes up; run it once
	if err := api.SyncNow(ctx); err != nil {
		t.Fatal(err)
	}
	if _, rs, _ := api.Search(ctx, SearchRequest{DatasetID: ds, Query: "停车场月卡"}); rankOf(rs, "doc-new") != 1 {
		t.Fatalf("new doc: %v", docsOf(rs))
	}
	if _, rs, _ := api.Search(ctx, SearchRequest{DatasetID: ds, Query: "VPN 证书过期"}); rankOf(rs, "doc-vpn") != 0 {
		t.Fatalf("restricted doc leaked: %v", docsOf(rs))
	}
	if _, rs, _ := api.Search(ctx, SearchRequest{DatasetID: ds, Query: "VPN 证书过期", Access: Access{Groups: []int{42}}}); rankOf(rs, "doc-vpn") != 1 {
		t.Fatalf("group 42: %v", docsOf(rs))
	}
	if _, rs, _ := api.Search(ctx, SearchRequest{DatasetID: ds, Query: "访客 WiFi 密码"}); rankOf(rs, "doc-wifi") != 0 {
		t.Fatalf("deleted doc found: %v", docsOf(rs))
	}
	docs, chunks, bytes := api.Stats()
	t.Logf("api index: %d docs, %d chunks, %d bytes", docs, chunks, bytes)
}

func TestIntegrationMySQLGenerationsAndBatches(t *testing.T) {
	db := openTestDB(t)
	srv := newModelServer(t, 64)
	e, store, _ := newMySQLEngine(t, db, Config{Chunking: ChunkOptions{Target: 50, Max: 80, Overlap: 0, MinSection: 0}})
	store.InsertBatch, store.DeleteBatch = 7, 5
	srv.configure(t, store, false, false)
	ctx := context.Background()
	ds, _ := e.CreateDataset(ctx)
	var sb strings.Builder
	for i := 0; i < 40; i++ {
		fmt.Fprintf(&sb, "## 第 %d 节\n\n这是第 %d 节的内容，用来测试分批写入。\n\n", i, i)
	}
	id, err := e.IndexDocument(ctx, IndexRequest{DatasetID: ds, DocID: "big", Title: "长文档", Markdown: sb.String(), ACL: DocACL{Open: true}})
	if err != nil {
		t.Fatal(err)
	}
	count := func(q string, args ...any) int {
		var n int
		if err := db.Raw(q, args...).Scan(&n).Error; err != nil {
			t.Fatal(err)
		}
		return n
	}
	first := count("SELECT COUNT(*) FROM rag_chunks WHERE doc_id = ?", id)
	if first < 20 {
		t.Fatalf("only %d chunks", first)
	}
	// re-index: the old generation is replaced, never mixed
	if _, err := e.IndexDocument(ctx, IndexRequest{DatasetID: ds, DocID: "big", Title: "长文档", Markdown: "只剩一段", ACL: DocACL{Open: true}}); err != nil {
		t.Fatal(err)
	}
	if n := count("SELECT COUNT(*) FROM rag_chunks WHERE doc_id = ?", id); n != 1 {
		t.Fatalf("after re-index: %d chunks", n)
	}
	// stale chunks of a crashed attempt are ignored by the loader and removed on the next publish
	if err := db.Exec("INSERT INTO rag_chunks (dataset_id, doc_id, gen, seq, path, content, embedding_q, q_scale, terms, term_count, term_format) VALUES (?, ?, 1, 0, '', '残留', x'00', 1, x'00', 0, 1)", ds, id).Error; err != nil {
		t.Fatal(err)
	}
	fresh, _, _ := newMySQLEngine(t, db, Config{})
	_, rs, err := fresh.Search(ctx, SearchRequest{DatasetID: ds, Query: "残留"})
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range rs {
		if strings.Contains(r.Content, "残留") {
			t.Fatalf("stale generation visible: %v", rs)
		}
	}
	// ids are case-sensitive (utf8mb4_bin), like PostgreSQL
	if _, err := e.IndexDocument(ctx, IndexRequest{DatasetID: ds, DocID: "BIG", Title: "大写", Markdown: "大写 id 的文档", ACL: DocACL{Open: true}}); err != nil {
		t.Fatal(err)
	}
	if n := count("SELECT COUNT(*) FROM rag_documents WHERE dataset_id = ?", ds); n != 2 {
		t.Fatalf("big/BIG must be two documents, got %d", n)
	}
	// deleting the dataset purges in the background, in batches
	if err := e.DeleteDataset(ctx, ds); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(10 * time.Second)
	for count("SELECT COUNT(*) FROM rag_chunks WHERE dataset_id = ?", ds)+count("SELECT COUNT(*) FROM rag_documents WHERE dataset_id = ?", ds) > 0 {
		if time.Now().After(deadline) {
			t.Fatal("dataset not purged")
		}
		time.Sleep(50 * time.Millisecond)
	}
}

func TestIntegrationMySQLStrictSessionAndFailures(t *testing.T) {
	db := openTestDB(t)
	srv := newModelServer(t, 32)
	e, store, _ := newMySQLEngine(t, db, Config{EmbedAttempts: 2})
	srv.configure(t, store, false, false)
	ctx := context.Background()
	ds, _ := e.CreateDataset(ctx)

	// The instance runs with sql_mode=''; the session must be strict so an
	// oversized value is an error, not silently truncated.
	err := store.SaveDocStatus(ctx, &DocRecord{ID: "d", DatasetID: ds, Status: strings.Repeat("X", 17)})
	if err == nil {
		t.Fatal("oversized status was accepted (truncated?)")
	}
	err = store.SaveDocStatus(ctx, &DocRecord{ID: strings.Repeat("i", 65), DatasetID: ds, Status: StatusPending})
	if err == nil {
		t.Fatal("oversized id was accepted")
	}

	// embedding service failing: retried, then FAILED with the reason
	srv.failEmbeds.Store(1)
	if _, err := e.IndexDocument(ctx, IndexRequest{DatasetID: ds, DocID: "retry", Title: "t", Markdown: "第一次失败第二次成功", ACL: DocACL{Open: true}}); err != nil {
		t.Fatalf("retry: %v", err)
	}
	srv.failEmbeds.Store(100)
	if _, err := e.IndexDocument(ctx, IndexRequest{DatasetID: ds, DocID: "fail", Title: "t", Markdown: "一直失败", ACL: DocACL{Open: true}}); err == nil {
		t.Fatal("expected failure")
	}
	srv.failEmbeds.Store(0)
	docs, _ := e.GetDocuments(ctx, ds, []string{"retry", "fail"})
	st := map[string]string{}
	for _, d := range docs {
		st[d.ID] = d.Status
	}
	if st["retry"] != StatusSucceeded || st["fail"] != StatusFailed {
		t.Fatalf("statuses %v", st)
	}

	// a different embedding model is refused for an existing dataset
	if err := store.SaveModel(ctx, &ModelRecord{ID: "emb", Type: "embedding", Provider: "OpenAI", Model: "other-model", BaseURL: srv.URL + "/v1", IsActive: true, IsDefault: true}); err != nil {
		t.Fatal(err)
	}
	e2, _, _ := newMySQLEngine(t, db, Config{})
	if _, err := e2.IndexDocument(ctx, IndexRequest{DatasetID: ds, DocID: "x", Title: "t", Markdown: "换了模型", ACL: DocACL{Open: true}}); !errors.Is(err, ErrModelMismatch) {
		t.Fatalf("want ErrModelMismatch, got %v", err)
	}
}

func TestIntegrationMySQLConcurrentSearchUsesFewConnections(t *testing.T) {
	db := openTestDB(t)
	srv := newModelServer(t, 128)
	e, store, _ := newMySQLEngine(t, db, Config{SyncInterval: time.Second})
	srv.configure(t, store, false, false)
	ds := indexQA(t, e, loadQA(t))
	sqlDB, _ := db.DB.DB()
	var wg sync.WaitGroup
	var errs atomic.Int64
	for i := 0; i < 50; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if _, _, err := e.Search(context.Background(), SearchRequest{DatasetID: ds, Query: "年假有几天"}); err != nil {
				errs.Add(1)
			}
		}()
	}
	wg.Wait()
	stats := sqlDB.Stats()
	t.Logf("50 concurrent searches: max open connections %d, open now %d, waits %d", stats.MaxOpenConnections, stats.OpenConnections, stats.WaitCount)
	if errs.Load() != 0 {
		t.Fatalf("%d searches failed", errs.Load())
	}
	if stats.OpenConnections > 10 {
		t.Fatalf("pool exceeded its limit: %d", stats.OpenConnections)
	}
}

// mysqlDatabaseOf is the database named in dsn; the application requires it
// explicitly as MYSQL_DATABASE.
func mysqlDatabaseOf(t testing.TB, dsn string) string {
	t.Helper()
	cfg, err := mysqldriver.ParseDSN(dsn)
	if err != nil {
		t.Fatal(err)
	}
	return cfg.DBName
}

// The document search may read the texts of 500 chunks: one statement, and
// every row by its primary key.
func TestIntegrationMySQLChunkTextsByPrimaryKey(t *testing.T) {
	db := openTestDB(t)
	store := NewMySQLStore(db.DB, testLogger())
	ctx := context.Background()
	const rows = 4000
	for from := 0; from < rows; from += 500 {
		values := make([]string, 500)
		args := make([]any, len(values))
		for i := range values {
			values[i] = "('texts', ?, 1, 0, '', REPEAT('正文', 300), x'00', 1, x'00', 0, 1)"
			args[i] = fmt.Sprintf("doc-%d", from+i)
		}
		if err := db.Exec("INSERT INTO rag_chunks (dataset_id, doc_id, gen, seq, path, content, embedding_q, q_scale, terms, term_count, term_format) VALUES "+strings.Join(values, ","), args...).Error; err != nil {
			t.Fatal(err)
		}
	}
	if err := db.Exec("ANALYZE TABLE rag_chunks").Error; err != nil {
		t.Fatal(err)
	}
	var all []int64
	if err := db.Raw("SELECT id FROM rag_chunks ORDER BY id").Scan(&all).Error; err != nil {
		t.Fatal(err)
	}
	var ids []int64
	for i := 0; len(ids) < chunkTextsBatch; i += 7 {
		ids = append(ids, all[i])
	}

	timer := &stmtTimer{}
	if err := timer.install(db.DB); err != nil {
		t.Fatal(err)
	}
	texts, err := store.ChunkTexts(ctx, "texts", ids)
	if err != nil || len(texts) != len(ids) || timer.n != 1 {
		t.Fatalf("%d of %d texts in %d statements: %v", len(texts), len(ids), timer.n, err)
	}
	var plan []struct {
		Key  string `gorm:"column:key"`
		Rows int    `gorm:"column:rows"`
	}
	if err := db.Raw("EXPLAIN "+chunkTextsSQL, ids, "texts").Scan(&plan).Error; err != nil {
		t.Fatal(err)
	}
	if len(plan) != 1 || plan[0].Key != "PRIMARY" || plan[0].Rows > len(ids) {
		t.Fatalf("plan: %+v", plan)
	}
}
