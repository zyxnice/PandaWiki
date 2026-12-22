//go:build integration

package rag

import (
	"log/slog"
	"strings"
	"testing"

	"github.com/chaitin/panda-wiki/config"
	"github.com/chaitin/panda-wiki/internal/mysqlit"
	"github.com/chaitin/panda-wiki/log"
	"github.com/chaitin/panda-wiki/store/pg"
)

// PW_IT_MYSQL_DSN=... PW_IT_MYSQL_ADMIN_DSN=... go test -tags integration ./store/rag -run RetrievalSchema
//
// The business schema check at start-up does not cover migrations 000100+;
// RAG_PROVIDER=builtin checks the rag_* tables itself and refuses to start
// on a table changed by hand.
func TestIntegrationRetrievalSchemaDriftRefused(t *testing.T) {
	cases := []struct {
		name  string
		alter string
		want  string
	}{
		{"documents keyed by id only (H2 composite key lost)",
			"ALTER TABLE rag_documents DROP PRIMARY KEY, ADD PRIMARY KEY (id)",
			"rag_documents: missing primary key"},
		{"group ids shrunk to TEXT (silent truncation)",
			"ALTER TABLE rag_documents MODIFY group_ids TEXT NULL",
			"rag_documents.group_ids is text, want mediumtext"},
		{"chunk lookup index dropped",
			"ALTER TABLE rag_chunks DROP INDEX idx_rag_chunks_doc",
			"rag_chunks: missing key idx_rag_chunks_doc"},
		{"identifier made case-insensitive",
			"ALTER TABLE rag_models MODIFY id VARCHAR(64) CHARACTER SET utf8mb4 COLLATE utf8mb4_general_ci NOT NULL",
			"rag_models.id has collation"},
	}
	logger := &log.Logger{Logger: slog.Default()}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			name, dsn := mysqlit.NewDatabase(t, "ragdrift")
			cfg := &config.Config{DB: config.DBConfig{Driver: config.DBDriverMySQL, MySQLDSN: dsn, MySQLDatabase: name}}
			db, err := pg.NewDB(cfg)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() {
				if s, err := db.DB.DB(); err == nil {
					_ = s.Close()
				}
			})
			if _, err := NewBuiltinRAG(cfg, logger, db); err != nil {
				t.Fatalf("fresh schema refused: %v", err)
			}
			mysqlit.Exec(t, dsn, c.alter)
			_, err = NewBuiltinRAG(cfg, logger, db)
			if err == nil {
				t.Fatal("drifted retrieval schema was not refused")
			}
			if !strings.Contains(err.Error(), c.want) {
				t.Fatalf("error %q does not mention %q", err, c.want)
			}
		})
	}
}
