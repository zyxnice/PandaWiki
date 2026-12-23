//go:build integration

package usecase

import (
	"context"
	"errors"
	"log/slog"
	"os"
	"slices"
	"testing"
	"time"

	"github.com/google/uuid"

	navv1 "github.com/chaitin/panda-wiki/api/nav/v1"
	v1 "github.com/chaitin/panda-wiki/api/node/v1"
	"github.com/chaitin/panda-wiki/config"
	"github.com/chaitin/panda-wiki/consts"
	"github.com/chaitin/panda-wiki/domain"
	"github.com/chaitin/panda-wiki/log"
	"github.com/chaitin/panda-wiki/repo/mq"
	pgrepo "github.com/chaitin/panda-wiki/repo/pg"
	"github.com/chaitin/panda-wiki/store/rag"
)

type brokenProducer struct{}

func (brokenProducer) Produce(context.Context, string, string, []byte) error {
	return errors.New("nats: no responders available")
}

type directRAG struct {
	rag.RAGService
	deleted []string
	groups  map[string][]int
}

func (f *directRAG) DeleteRecords(_ context.Context, _ string, docIDs []string) error {
	f.deleted = append(f.deleted, docIDs...)
	return nil
}

func (f *directRAG) UpdateDocumentGroupIDs(_ context.Context, _ string, docID string, groupIDs []int) error {
	f.groups[docID] = groupIDs
	return nil
}

// H1: when the delete / permission message cannot be sent, the change is
// applied to the retrieval index directly instead of only returning an
// error (the node is already deleted or restricted in the database).
func TestIntegrationRAGFallbackWhenQueueFails(t *testing.T) {
	if os.Getenv("PW_IT_MYSQL_DSN") == "" {
		t.Skip("PW_IT_MYSQL_DSN not set (the fallback does not depend on the database type)")
	}
	db := newE2EDB(t)
	logger := &log.Logger{Logger: slog.Default()}
	ctx := context.Background()
	exec := func(q string, args ...any) {
		t.Helper()
		if err := db.Exec(q, args...).Error; err != nil {
			t.Fatal(err)
		}
	}
	tag := uuid.NewString()[:8]
	kb := "kb-fallback-" + tag
	exec("INSERT INTO knowledge_bases (id, name, dataset_id) VALUES (?, 'fallback', ?)", kb, "ds-"+tag)
	seed := func(name string) (node, doc string) {
		node, doc = name+"-"+tag, "doc-"+name+"-"+tag
		exec(`INSERT INTO nodes (id, kb_id, doc_id, type, name, content, nav_id, permissions, created_at, updated_at) VALUES (?, ?, '', 2, ?, 'c', ?, '{"answerable":"open"}', NOW(6), NOW(6))`, node, kb, name, "nav-"+tag)
		exec(`INSERT INTO node_releases (id, kb_id, node_id, doc_id, type, name, content, created_at, updated_at) VALUES (?, ?, ?, ?, 2, ?, 'c', NOW(6), NOW(6))`, "rel-"+node, kb, node, doc, name)
		return node, doc
	}
	t.Cleanup(func() {
		for _, q := range []string{
			"DELETE FROM node_auth_groups WHERE node_id LIKE ?",
			"DELETE FROM node_releases WHERE node_id LIKE ?",
			"DELETE FROM nodes WHERE id LIKE ?",
		} {
			_ = db.Exec(q, "%-"+tag).Error
		}
		_ = db.Exec("DELETE FROM knowledge_bases WHERE id = ?", kb).Error
	})

	cfg := &config.Config{}
	nodeRepo := pgrepo.NewNodeRepository(db, logger)
	fake := &directRAG{groups: map[string][]int{}}
	kbRepo := pgrepo.NewKnowledgeBaseRepository(db, cfg, logger, fake)
	ragRepo := mq.NewRAGRepository(brokenProducer{})
	nodes := &NodeUsecase{nodeRepo: nodeRepo, ragRepo: ragRepo, kbRepo: kbRepo, rAGService: fake, logger: logger,
		fallback: ragFallback{nodeRepo: nodeRepo, kbRepo: kbRepo, rag: fake, logger: logger}}

	deleted, deletedDoc := seed("deleted")
	if err := nodes.NodeAction(ctx, &domain.NodeActionReq{KBID: kb, IDs: []string{deleted}, Action: "delete"}); err != nil {
		t.Fatalf("delete: %v", err)
	}
	if !slices.Contains(fake.deleted, deletedDoc) {
		t.Errorf("node delete: document not removed directly (deleted %v)", fake.deleted)
	}

	locked, lockedDoc := seed("locked")
	group := &domain.AuthGroup{Name: "fallback-" + tag, KbID: kb, CreatedAt: time.Now(), UpdatedAt: time.Now()}
	if err := db.Create(group).Error; err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Delete(&domain.AuthGroup{}, group.ID).Error })
	groups := []int{int(group.ID)}
	if _, err := nodes.NodePermissionsEdit(ctx, v1.NodePermissionEditReq{KbId: kb, IDs: []string{locked},
		// visible / visitable stay as seeded (empty: closed)
		Permissions:      &domain.NodePermissions{Visible: consts.NodeAccessPermClosed, Visitable: consts.NodeAccessPermClosed, Answerable: consts.NodeAccessPermPartial},
		AnswerableGroups: &groups}); err != nil {
		t.Fatalf("permissions: %v", err)
	}
	if g, ok := fake.groups[lockedDoc]; !ok || !slices.Equal(g, groups) {
		t.Errorf("permission change not applied directly: %v", fake.groups)
	}

	_, navDoc := seed("nav")
	navs := NewNavUsecase(pgrepo.NewNavRepository(db, logger), nodeRepo, ragRepo, kbRepo, fake, logger)
	if err := navs.Delete(ctx, &navv1.NavDeleteReq{KbId: kb, ID: "nav-" + tag}); err != nil {
		t.Fatalf("nav delete: %v", err)
	}
	if !slices.Contains(fake.deleted, navDoc) {
		t.Errorf("nav delete: document not removed directly (deleted %v)", fake.deleted)
	}
}
