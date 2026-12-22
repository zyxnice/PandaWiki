//go:build integration

package rag

import (
	"context"
	"encoding/json"
	"fmt"
	"hash/fnv"
	"log/slog"
	"math"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	mysqldriver "github.com/go-sql-driver/mysql"

	"github.com/chaitin/panda-wiki/config"
	"github.com/chaitin/panda-wiki/log"
	"github.com/chaitin/panda-wiki/store/pg"
	"github.com/chaitin/panda-wiki/store/rag/builtin"
)

// PW_IT_MYSQL_DSN=... go test -tags integration ./store/rag -run Authority
//
// The retrieval tables are a copy of node_releases / nodes /
// node_auth_groups kept in sync by queue messages. These tests change the
// business tables directly, as if the message had been lost, and expect
// searches to follow the business tables at once and Maintain to repair
// the copy.

func embedServer(t *testing.T) *httptest.Server {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasSuffix(r.URL.Path, "/embeddings") {
			http.NotFound(w, r)
			return
		}
		var req struct {
			Input []string `json:"input"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		data := []map[string]any{}
		for i, in := range req.Input {
			data = append(data, map[string]any{"object": "embedding", "index": i, "embedding": bagOfRunes(in)})
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"object": "list", "model": "m", "data": data, "usage": map[string]int{"prompt_tokens": 1, "total_tokens": 1}})
	}))
	t.Cleanup(srv.Close)
	return srv
}

func bagOfRunes(s string) []float32 {
	v := make([]float32, 64)
	for _, r := range s {
		h := fnv.New32a()
		_, _ = h.Write([]byte(string(r)))
		v[h.Sum32()%64]++
	}
	var n float64
	for _, x := range v {
		n += float64(x * x)
	}
	for i := range v {
		v[i] /= float32(math.Sqrt(n) + 1e-9)
	}
	return v
}

type authorityEnv struct {
	t   *testing.T
	ctx context.Context
	db  *pg.DB
	rag *BuiltinRAG
	ds  string
	kb  string
}

func newAuthorityEnv(t *testing.T) *authorityEnv {
	dsn := os.Getenv("PW_IT_MYSQL_DSN")
	if dsn == "" {
		t.Skip("PW_IT_MYSQL_DSN not set")
	}
	cfg := &config.Config{DB: config.DBConfig{Driver: config.DBDriverMySQL, MySQLDSN: dsn, MySQLDatabase: mysqlDatabaseOf(t, dsn)}}
	db, err := pg.NewDB(cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if sqlDB, err := db.DB.DB(); err == nil {
			_ = sqlDB.Close()
		}
	})
	r, err := NewBuiltinRAG(cfg, &log.Logger{Logger: slog.Default()}, db)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	srv := embedServer(t)
	if err := r.store.SaveModel(ctx, &builtin.ModelRecord{ID: "auth-emb", Type: "embedding", Provider: "OpenAI", Model: "bag-64", BaseURL: srv.URL + "/v1", APIKey: "sk", IsActive: true, IsDefault: true}); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = r.store.DeleteModel(ctx, "auth-emb") })
	ds, err := r.CreateKnowledgeBase(ctx)
	if err != nil {
		t.Fatal(err)
	}
	e := &authorityEnv{t: t, ctx: ctx, db: db, rag: r, ds: ds, kb: "kb-" + ds}
	e.exec("INSERT INTO knowledge_bases (id, name, dataset_id) VALUES (?, 'authority test', ?)", e.kb, ds)
	t.Cleanup(func() {
		for _, q := range []string{
			"DELETE FROM node_auth_groups WHERE node_id IN (SELECT id FROM nodes WHERE kb_id = ?)",
			"DELETE FROM node_releases WHERE kb_id = ?",
			"DELETE FROM nodes WHERE kb_id = ?",
			"DELETE FROM knowledge_bases WHERE id = ?",
		} {
			_ = db.Exec(q, e.kb).Error
		}
		_ = r.DeleteKnowledgeBase(ctx, ds)
	})
	return e
}

func (e *authorityEnv) exec(q string, args ...any) {
	e.t.Helper()
	if err := e.db.Exec(q, args...).Error; err != nil {
		e.t.Fatal(err)
	}
}

// publish creates a node with one release and indexes it like the queue
// consumer: release id as the request id, then doc_id written back.
func (e *authorityEnv) publish(node, answerable, content string) string {
	e.t.Helper()
	rel := "rel-" + node + "-" + e.ds
	e.exec(`INSERT INTO nodes (id, kb_id, type, name, content, permissions, created_at, updated_at) VALUES (?, ?, 2, ?, ?, ?, NOW(6), NOW(6))`,
		node+e.ds, e.kb, node, content, fmt.Sprintf(`{"answerable":%q,"visitable":"open","visible":"open"}`, answerable))
	e.exec(`INSERT INTO node_releases (id, kb_id, node_id, doc_id, type, name, content, created_at, updated_at) VALUES (?, ?, ?, '', 2, ?, ?, NOW(6), NOW(6))`,
		rel, e.kb, node+e.ds, node, content)
	docID, err := e.rag.UpsertRecords(e.ctx, &UpsertRecordsRequest{ID: rel, DatasetID: e.ds, Title: node, Content: content})
	if err != nil {
		e.t.Fatal(err)
	}
	e.exec("UPDATE node_releases SET doc_id = ? WHERE id = ?", docID, rel)
	return docID
}

func (e *authorityEnv) found(query string, groups []int) bool {
	e.t.Helper()
	_, chunks, err := e.rag.QueryRecords(e.ctx, &QueryRecordsRequest{DatasetID: e.ds, Query: query, GroupIDs: groups})
	if err != nil {
		e.t.Fatal(err)
	}
	for _, c := range chunks {
		if strings.Contains(c.Content, query) {
			return true
		}
	}
	return false
}

func (e *authorityEnv) docCount() int {
	e.t.Helper()
	var n int64
	if err := e.db.Raw("SELECT COUNT(*) FROM rag_documents WHERE dataset_id = ?", e.ds).Scan(&n).Error; err != nil {
		e.t.Fatal(err)
	}
	return int(n)
}

// H1: a deleted node and a permission change whose messages were lost are
// enforced from the business tables at search time, and Maintain repairs
// the retrieval tables.
func TestIntegrationAuthorityLostMessages(t *testing.T) {
	e := newAuthorityEnv(t)
	e.publish("gone", "open", "年假申请流程需要直属领导审批")
	e.publish("locked", "open", "服务器机房门禁密码每月更换")
	e.publish("partial", "open", "报销发票抬头写公司全称")
	if !e.found("年假申请流程", nil) || !e.found("机房门禁密码", nil) || !e.found("报销发票抬头", nil) {
		t.Fatal("published documents not found")
	}

	// lost delete message: the node and its releases are gone
	e.exec("DELETE FROM node_releases WHERE node_id = ?", "gone"+e.ds)
	e.exec("DELETE FROM nodes WHERE id = ?", "gone"+e.ds)
	if e.found("年假申请流程", nil) {
		t.Error("deleted node is still answerable")
	}
	// lost permission messages
	e.exec(`UPDATE nodes SET permissions = '{"answerable":"closed"}' WHERE id = ?`, "locked"+e.ds)
	if e.found("机房门禁密码", nil) || e.found("机房门禁密码", []int{1}) {
		t.Error("closed node is still answerable")
	}
	e.exec(`UPDATE nodes SET permissions = '{"answerable":"partial"}' WHERE id = ?`, "partial"+e.ds)
	e.exec("INSERT INTO node_auth_groups (node_id, auth_group_id, perm) VALUES (?, 7, 'answerable')", "partial"+e.ds)
	if e.found("报销发票抬头", nil) || e.found("报销发票抬头", []int{8}) {
		t.Error("partial node is answerable outside its groups")
	}
	if !e.found("报销发票抬头", []int{7}) {
		t.Error("partial node not answerable for its group")
	}

	// Maintain repairs the copy (documents written within the grace period
	// are left alone, so age them first).
	e.exec("UPDATE rag_documents SET updated_at = NOW(6) - INTERVAL 1 HOUR WHERE dataset_id = ?", e.ds)
	if err := e.rag.Maintain(e.ctx); err != nil {
		t.Fatal(err)
	}
	if n := e.docCount(); n != 2 {
		t.Errorf("after Maintain: %d documents, want 2 (deleted node removed)", n)
	}
	docs, err := e.rag.store.GetDocs(e.ctx, e.ds, []string{"rel-locked-" + e.ds, "rel-partial-" + e.ds})
	if err != nil {
		t.Fatal(err)
	}
	for _, d := range docs {
		if d.ACL.Open {
			t.Errorf("%s still open in the retrieval tables after Maintain", d.ID)
		}
	}
}

// H2: indexing the same release twice (a redelivery after a failure that
// happened after the write) keeps one document, and a document whose
// release is gone is removed by Maintain.
func TestIntegrationAuthorityDeterministicIDsAndOrphans(t *testing.T) {
	e := newAuthorityEnv(t)
	req := &UpsertRecordsRequest{ID: "rel-x-" + e.ds, DatasetID: e.ds, Title: "x", Content: "打印机卡纸时先关闭电源"}
	first, err := e.rag.UpsertRecords(e.ctx, req)
	if err != nil {
		t.Fatal(err)
	}
	second, err := e.rag.UpsertRecords(e.ctx, req)
	if err != nil {
		t.Fatal(err)
	}
	if first != second || e.docCount() != 1 {
		t.Fatalf("redelivered indexing: ids %s / %s, %d documents, want one", first, second, e.docCount())
	}
	// No release has this id: an orphan (e.g. the node was deleted while
	// it was being indexed). Hidden at once, removed by Maintain.
	if e.found("打印机卡纸", nil) {
		t.Error("orphan document is answerable")
	}
	e.exec("UPDATE rag_documents SET updated_at = NOW(6) - INTERVAL 1 HOUR WHERE dataset_id = ?", e.ds)
	if err := e.rag.Maintain(e.ctx); err != nil {
		t.Fatal(err)
	}
	if n := e.docCount(); n != 0 {
		t.Errorf("orphan document not removed: %d documents", n)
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
