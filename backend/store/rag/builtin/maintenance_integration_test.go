//go:build integration

package builtin

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
)

// N1: the stale-chunk sweep reads rag_chunks through the covering index
// only (no lookup of the wide rows), removes old stale chunks and keeps
// live ones and young ones (a publish may still be writing them).
func TestIntegrationMySQLStaleChunkSweepIsCovering(t *testing.T) {
	db := openTestDB(t)
	ms := newModelServer(t, 32)
	e, store, models := newMySQLEngine(t, db, Config{})
	ms.configure(t, store, false, false)
	_ = models
	ctx := context.Background()
	ds, err := e.CreateDataset(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.IndexDocument(ctx, IndexRequest{DatasetID: ds, DocID: "live", Title: "live", Markdown: "仍在使用的文档", ACL: DocACL{Open: true}}); err != nil {
		t.Fatal(err)
	}
	stale := func(doc string, gen int64, age string) {
		t.Helper()
		q := "INSERT INTO rag_chunks (dataset_id, doc_id, gen, seq, path, content, embedding_q, q_scale, terms, term_count, term_format, created_at) VALUES (?, ?, ?, 0, '', 'x', x'00', 1, x'00', 0, 1, CURRENT_TIMESTAMP(6) - INTERVAL " + age + ")"
		if err := db.Exec(q, ds, doc, gen).Error; err != nil {
			t.Fatal(err)
		}
	}
	stale("deleted-doc", 1, "2 HOUR") // its document is gone
	stale("live", 1, "2 HOUR")        // dead generation of a live document
	stale("live", 2, "1 MINUTE")      // young: a publish may still be running
	count := func(q string) int {
		var n int
		if err := db.Raw(q, ds).Scan(&n).Error; err != nil {
			t.Fatal(err)
		}
		return n
	}

	// enough rows that the optimizer plans as it would in production
	// (no recursive CTE: production runs MySQL 5.7)
	var values []string
	var args []any
	for i := 0; i < 500; i++ {
		values = append(values, "(?, ?, 1)")
		args = append(args, fmt.Sprintf("filler-%d", i), ds)
	}
	if err := db.Exec("INSERT INTO rag_documents (id, dataset_id, gen) VALUES "+strings.Join(values, ","), args...).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Exec(`INSERT INTO rag_chunks (dataset_id, doc_id, gen, seq, path, content, embedding_q, q_scale, terms, term_count, term_format)
		SELECT dataset_id, id, gen, 0, '', REPEAT('正文', 200), x'00', 1, x'00', 0, 1 FROM rag_documents WHERE dataset_id = ? AND id LIKE 'filler-%'`, ds).Error; err != nil {
		t.Fatal(err)
	}
	before := count("SELECT COUNT(*) FROM rag_chunks WHERE dataset_id = ?")
	if err := db.Exec("ANALYZE TABLE rag_chunks, rag_documents").Error; err != nil {
		t.Fatal(err)
	}
	rows, err := db.Raw("EXPLAIN "+staleChunksSQL, 3600, ds, 0, 1000).Rows()
	if err != nil {
		t.Fatal(err)
	}
	cols, _ := rows.Columns()
	var plan []map[string]string
	for rows.Next() {
		vals := make([]any, len(cols))
		ptrs := make([]any, len(cols))
		for i := range vals {
			ptrs[i] = &vals[i]
		}
		if err := rows.Scan(ptrs...); err != nil {
			t.Fatal(err)
		}
		m := map[string]string{}
		for i, c := range cols {
			if b, ok := vals[i].([]byte); ok {
				m[c] = string(b)
			} else if vals[i] != nil {
				m[c] = fmtAny(vals[i])
			}
		}
		plan = append(plan, m)
	}
	_ = rows.Close()
	for _, p := range plan {
		switch p["table"] {
		case "c":
			// "Using index" exactly (not "Using index condition"): the
			// rows are answered from the index alone
			if p["key"] != "idx_rag_chunks_dataset" || !slices.Contains(strings.Split(p["Extra"], "; "), "Using index") {
				t.Errorf("rag_chunks not read through the covering index: %v", p)
			}
		case "d":
			if p["key"] != "PRIMARY" || p["type"] != "eq_ref" {
				t.Errorf("rag_documents not read by primary key: %v", p)
			}
		default:
			t.Errorf("unexpected plan row: %v", p)
		}
	}
	if len(plan) != 2 {
		t.Fatalf("plan: %v", plan)
	}

	if err := e.PurgeStaleChunks(ctx); err != nil {
		t.Fatal(err)
	}
	after := count("SELECT COUNT(*) FROM rag_chunks WHERE dataset_id = ?")
	if after != before-2 {
		t.Fatalf("chunks %d -> %d, want the two old stale ones removed", before, after)
	}
	if n := count("SELECT COUNT(*) FROM rag_chunks WHERE dataset_id = ? AND doc_id = 'live' AND gen = 2"); n != 1 {
		t.Fatal("young chunk of a running publish removed")
	}
	if _, rs, err := e.Search(ctx, SearchRequest{DatasetID: ds, Query: "仍在使用"}); err != nil || len(rs) == 0 {
		t.Fatalf("live document lost: %v %v", rs, err)
	}
}

// Two publishes of the same document overlap (a redelivered message):
// the first to switch generations wins, the other drops its chunks, and
// the live generation keeps all of its chunks. Also, a publish never
// deletes another publish's young chunks as "leftovers".
func TestIntegrationMySQLConcurrentPublishSameDocument(t *testing.T) {
	db := openTestDB(t)
	ms := newModelServer(t, 32)
	e, store, _ := newMySQLEngine(t, db, Config{})
	ms.configure(t, store, false, false)
	ctx := context.Background()
	ds, err := e.CreateDataset(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.IndexDocument(ctx, IndexRequest{DatasetID: ds, DocID: "d", Title: "d", Markdown: "第一版", ACL: DocACL{Open: true}}); err != nil {
		t.Fatal(err)
	}
	var innerErr error
	store.beforeSwitch = func() {
		store.beforeSwitch = nil
		_, innerErr = e.IndexDocument(ctx, IndexRequest{DatasetID: ds, DocID: "d", Title: "d", Markdown: "第二版\n\n第二版第二段", ACL: DocACL{Open: true}})
	}
	if _, err := e.IndexDocument(ctx, IndexRequest{DatasetID: ds, DocID: "d", Title: "d", Markdown: "落后的一版", ACL: DocACL{Open: true}}); err != nil {
		t.Fatalf("losing publish must not fail the request: %v", err)
	}
	if innerErr != nil {
		t.Fatal(innerErr)
	}
	docs, err := store.GetDocs(ctx, ds, []string{"d"})
	if err != nil || len(docs) != 1 {
		t.Fatal(docs, err)
	}
	d := docs[0]
	var live, all int
	_ = db.Raw("SELECT COUNT(*) FROM rag_chunks WHERE dataset_id = ? AND doc_id = 'd' AND gen = ?", ds, d.Gen).Scan(&live).Error
	_ = db.Raw("SELECT COUNT(*) FROM rag_chunks WHERE dataset_id = ? AND doc_id = 'd'", ds).Scan(&all).Error
	if d.Status != StatusSucceeded || live != d.Chunks || live == 0 || all != live {
		t.Fatalf("status %s, live gen %d chunks (doc says %d), %d chunks in total", d.Status, live, d.Chunks, all)
	}
	var content []string
	_ = db.Raw("SELECT content FROM rag_chunks WHERE dataset_id = ? AND doc_id = 'd'", ds).Scan(&content).Error
	if strings.Contains(strings.Join(content, "|"), "落后") {
		t.Fatalf("losing generation went live: %v", content)
	}

	// a publish running elsewhere has written young chunks of its own
	// generation: the next publish must not take them for leftovers
	if err := db.Exec("INSERT INTO rag_chunks (dataset_id, doc_id, gen, seq, path, content, embedding_q, q_scale, terms, term_count, term_format) VALUES (?, 'd', 42, 0, '', 'x', x'00', 1, x'00', 0, 1)", ds).Error; err != nil {
		t.Fatal(err)
	}
	if _, err := e.IndexDocument(ctx, IndexRequest{DatasetID: ds, DocID: "d", Title: "d", Markdown: "第三版", ACL: DocACL{Open: true}}); err != nil {
		t.Fatal(err)
	}
	var young int
	_ = db.Raw("SELECT COUNT(*) FROM rag_chunks WHERE dataset_id = ? AND doc_id = 'd' AND gen = 42", ds).Scan(&young).Error
	if young != 1 {
		t.Fatal("young chunks of another running publish deleted as leftovers")
	}

	// the compare-and-set itself
	if err := store.PublishDoc(ctx, &DocRecord{ID: "gone", DatasetID: ds, Status: StatusSucceeded}, nil); !errors.Is(err, ErrConcurrentPublish) {
		t.Fatalf("publish of a missing document: %v", err)
	}
}

func fmtAny(v any) string { return strings.TrimSpace(fmt.Sprint(v)) }
