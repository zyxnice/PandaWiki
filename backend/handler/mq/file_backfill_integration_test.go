//go:build integration

package mq

import (
	"context"
	"fmt"
	"log/slog"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/chaitin/panda-wiki/config"
	"github.com/chaitin/panda-wiki/domain"
	"github.com/chaitin/panda-wiki/log"
	"github.com/chaitin/panda-wiki/repo/pg"
	pgstore "github.com/chaitin/panda-wiki/store/pg"
)

// The task that registers the files of existing content stops when the
// process does and goes on from there in the next one.
func TestIntegrationFileBackfillTaskResumes(t *testing.T) {
	cfg := &config.Config{}
	if dsn := os.Getenv("PW_IT_MYSQL_DSN"); dsn != "" {
		cfg.DB = config.DBConfig{Driver: config.DBDriverMySQL, MySQLDSN: dsn, MySQLDatabase: mysqlDatabaseOf(t, dsn)}
	} else if dsn := os.Getenv("PW_IT_PG_DSN"); dsn != "" {
		// the PG migrations are read from a relative path
		t.Chdir("../../store/pg")
		cfg.PG.DSN = dsn
	} else {
		t.Skip("PW_IT_MYSQL_DSN / PW_IT_PG_DSN not set")
	}
	db, err := pgstore.NewDB(cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if sqlDB, err := db.DB.DB(); err == nil {
			_ = sqlDB.Close()
		}
	})
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	logger := &log.Logger{Logger: slog.Default()}
	repo := pg.NewFileAccessRepository(db, logger)
	ctx := context.Background()

	// documents of before registration: several pages of them
	const docs = 90
	kb := uuid.NewString()
	must(db.Create(&domain.KnowledgeBase{ID: kb, Name: "backfill", DatasetID: "ds-" + kb}).Error)
	nodes := make([]*domain.Node, docs)
	for i := range nodes {
		nodes[i] = &domain.Node{ID: uuid.NewString(), KBID: kb, Name: "n", Type: domain.NodeTypeDocument, EditTime: time.Now(), Content: fmt.Sprintf(`<img src="/static-file/%s/%s.png">`, kb, uuid.NewString())}
	}
	must(db.CreateInBatches(nodes, 50).Error)
	t.Cleanup(func() {
		for _, m := range []any{&domain.FileRef{}, &domain.FileOwner{}, &domain.Node{}} {
			db.Where("kb_id = ?", kb).Delete(m)
		}
		db.Where("id = ?", kb).Delete(&domain.KnowledgeBase{})
	})
	must(db.Model(&domain.FileBackfillState{}).Where("id = 1").Updates(map[string]any{
		"phase": "", "cursor_id": "", "scanned": 0, "cutoff_at": time.Now().Add(time.Minute), "covered_at": nil, "pass_started_at": nil, "finished_at": nil,
	}).Error)
	registered := func() (n int64) {
		t.Helper()
		must(db.Model(&domain.FileRef{}).Where("kb_id = ? AND ref_type = ?", kb, domain.FileRefDraft).Count(&n).Error)
		return n
	}

	// the process is stopped after its first page
	first, stop := context.WithCancel(ctx)
	defer stop()
	go func() {
		for first.Err() == nil {
			if st, err := repo.GetBackfillState(first); err == nil && st.Scanned > 0 {
				stop()
			}
			time.Sleep(5 * time.Millisecond)
		}
	}()
	(&FileBackfillHandler{logger: logger, repo: repo}).pass(first)
	if first.Err() == nil {
		t.Fatal("the pass ended before it was stopped")
	}
	st, err := repo.GetBackfillState(ctx)
	must(err)
	if st.FinishedAt != nil || st.Scanned == 0 || registered() >= docs {
		t.Fatalf("after the stop: %+v, %d registered", st, registered())
	}
	if st.Phase != "draft" || st.CursorID == "" {
		t.Fatalf("stopped position: %+v", st)
	}

	// the next one goes on from that position
	var out strings.Builder
	second := &FileBackfillHandler{logger: &log.Logger{Logger: slog.New(slog.NewTextHandler(&out, nil))}, repo: repo}
	second.pass(ctx)
	st, err = repo.GetBackfillState(ctx)
	must(err)
	if st.FinishedAt == nil || registered() != docs {
		t.Fatalf("after the restart: %+v, %d of %d registered", st, registered(), docs)
	}
	if strings.Contains(out.String(), kb) {
		t.Fatalf("a file or knowledge base in the log: %s", out.String())
	}

	// what is left of knowledge bases that no longer exist goes when the
	// task starts
	deleted := uuid.NewString()
	must(db.Create(&domain.FileOwner{KeyHash: domain.FileKeyHash(deleted), KBID: deleted, Kind: domain.FileOwnerUpload, CreatedAt: time.Now()}).Error)
	t.Cleanup(func() { db.Where("kb_id = ?", deleted).Delete(&domain.FileOwner{}) })
	third, end := context.WithCancel(ctx)
	defer end()
	go second.run(third)
	for deadline := time.Now().Add(20 * time.Second); ; time.Sleep(50 * time.Millisecond) {
		var left int64
		must(db.Model(&domain.FileOwner{}).Where("kb_id = ?", deleted).Count(&left).Error)
		if left == 0 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("rows of a deleted knowledge base were not deleted")
		}
	}
	if registered() != docs {
		t.Fatalf("%d of %d files left", registered(), docs)
	}
}
