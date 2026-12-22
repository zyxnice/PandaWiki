//go:build integration

package mq

import (
	"context"
	"encoding/json"
	"log/slog"
	"os"
	"slices"
	"testing"

	mysqldriver "github.com/go-sql-driver/mysql"

	"github.com/google/uuid"

	"github.com/chaitin/panda-wiki/config"
	"github.com/chaitin/panda-wiki/domain"
	"github.com/chaitin/panda-wiki/log"
	"github.com/chaitin/panda-wiki/repo/pg"
	pgstore "github.com/chaitin/panda-wiki/store/pg"
	"github.com/chaitin/panda-wiki/store/rag"
)

// PW_IT_MYSQL_DSN=... go test -tags integration ./handler/mq -run Integration

type recordingRAG struct {
	rag.RAGService
	onUpsert func()
	deleted  []string
}

func (f *recordingRAG) UpsertRecords(_ context.Context, req *rag.UpsertRecordsRequest) (string, error) {
	f.onUpsert()
	return req.ID, nil
}

func (f *recordingRAG) DeleteRecords(_ context.Context, _ string, docIDs []string) error {
	f.deleted = append(f.deleted, docIDs...)
	return nil
}

type testMessage []byte

func (m testMessage) GetData() []byte  { return m }
func (m testMessage) GetTopic() string { return domain.VectorTaskTopic }

// H2: when the node is deleted or republished while its release is being
// indexed, the document just written must be deleted; the delete message
// of an in-flight release carries no doc_id, so nothing else removes it.
func TestIntegrationUpsertRechecksReleaseAfterIndexing(t *testing.T) {
	dsn := os.Getenv("PW_IT_MYSQL_DSN")
	if dsn == "" {
		t.Skip("PW_IT_MYSQL_DSN not set")
	}
	cfg := &config.Config{DB: config.DBConfig{Driver: config.DBDriverMySQL, MySQLDSN: dsn, MySQLDatabase: mysqlDatabaseOf(t, dsn)}}
	db, err := pgstore.NewDB(cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if sqlDB, err := db.DB.DB(); err == nil {
			_ = sqlDB.Close()
		}
	})
	logger := &log.Logger{Logger: slog.Default()}
	ctx := context.Background()
	exec := func(q string, args ...any) {
		t.Helper()
		if err := db.Exec(q, args...).Error; err != nil {
			t.Fatal(err)
		}
	}
	tag := uuid.NewString()[:8]
	kb := "kb-recheck-" + tag
	exec("INSERT INTO knowledge_bases (id, name, dataset_id) VALUES (?, 'recheck', ?)", kb, "ds-"+tag)
	t.Cleanup(func() {
		_ = db.Exec("DELETE FROM node_releases WHERE kb_id = ?", kb).Error
		_ = db.Exec("DELETE FROM nodes WHERE kb_id = ?", kb).Error
		_ = db.Exec("DELETE FROM knowledge_bases WHERE id = ?", kb).Error
	})

	cases := []struct {
		name     string
		during   func(node, release string)
		wantKept bool
	}{
		{"unchanged", func(string, string) {}, true},
		{"node deleted", func(node, _ string) {
			exec("DELETE FROM node_releases WHERE node_id = ?", node)
			exec("DELETE FROM nodes WHERE id = ?", node)
		}, false},
		{"republished", func(node, release string) {
			exec(`INSERT INTO node_releases (id, kb_id, node_id, doc_id, type, name, content, created_at, updated_at)
				VALUES (?, ?, ?, '', 2, 'n', 'v2', NOW(6), NOW(6) + INTERVAL 1 SECOND)`, release+"-v2", kb, node)
		}, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			node, release := "node-"+tag+"-"+tc.name, "rel-"+tag+"-"+tc.name
			exec(`INSERT INTO nodes (id, kb_id, doc_id, type, name, content, created_at, updated_at) VALUES (?, ?, '', 2, 'n', 'v1', NOW(6), NOW(6))`, node, kb)
			exec(`INSERT INTO node_releases (id, kb_id, node_id, doc_id, type, name, content, created_at, updated_at) VALUES (?, ?, ?, '', 2, 'n', 'v1', NOW(6), NOW(6))`, release, kb, node)
			fake := &recordingRAG{onUpsert: func() { tc.during(node, release) }}
			h := &RAGMQHandler{
				logger:   logger,
				rag:      fake,
				nodeRepo: pg.NewNodeRepository(db, logger),
				kbRepo:   pg.NewKnowledgeBaseRepository(db, cfg, logger, fake),
			}
			msg, _ := json.Marshal(domain.NodeReleaseVectorRequest{Action: "upsert", KBID: kb, NodeReleaseID: release, NodeID: node})
			if err := h.HandleNodeContentVectorRequest(ctx, testMessage(msg)); err != nil {
				t.Fatal(err)
			}
			if kept := !slices.Contains(fake.deleted, release); kept != tc.wantKept {
				t.Fatalf("document kept = %v, want %v (deleted %v)", kept, tc.wantKept, fake.deleted)
			}
			var docID string
			if err := db.Raw("SELECT doc_id FROM node_releases WHERE id = ?", release).Scan(&docID).Error; err != nil {
				t.Fatal(err)
			}
			if tc.wantKept != (docID == release) {
				t.Fatalf("node_releases.doc_id = %q", docID)
			}
		})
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
