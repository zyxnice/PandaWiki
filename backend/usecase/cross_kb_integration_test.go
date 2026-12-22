//go:build integration

package usecase

import (
	"context"
	"log/slog"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/chaitin/panda-wiki/domain"
	"github.com/chaitin/panda-wiki/log"
	pgrepo "github.com/chaitin/panda-wiki/repo/pg"
)

// The middleware checks the kb_id of a request, not the node / nav ids in it:
// a user of knowledge base A must not reach B's data with B's ids.
func TestIntegrationCrossKBUsecaseChecks(t *testing.T) {
	db := newE2EDB(t)
	ctx := context.Background()
	logger := &log.Logger{Logger: slog.Default()}
	nodes := pgrepo.NewNodeRepository(db, logger)
	navs := pgrepo.NewNavRepository(db, logger)
	comments := pgrepo.NewCommentRepository(db, logger)
	kbA, kbB := uuid.NewString(), uuid.NewString()
	nodeA, nodeB := uuid.NewString(), uuid.NewString()
	t.Cleanup(func() {
		db.Where("kb_id IN ?", []string{kbA, kbB}).Delete(&domain.Node{})
		db.Where("kb_id IN ?", []string{kbA, kbB}).Delete(&domain.Nav{})
		db.Where("kb_id IN ?", []string{kbA, kbB}).Delete(&domain.Comment{})
	})
	for _, n := range []*domain.Node{
		{ID: nodeA, KBID: kbA, Name: "a", Type: domain.NodeTypeDocument, EditTime: time.Now()},
		{ID: nodeB, KBID: kbB, Name: "b", Type: domain.NodeTypeDocument, EditTime: time.Now()},
	} {
		if err := db.WithContext(ctx).Create(n).Error; err != nil {
			t.Fatal(err)
		}
	}
	navB := &domain.Nav{ID: uuid.NewString(), Name: "nav-b", KbID: kbB}
	if err := db.WithContext(ctx).Create(navB).Error; err != nil {
		t.Fatal(err)
	}

	// share comments: X-KB-ID=A with B's node is refused, nothing written
	cu := NewCommentUsecase(comments, logger, nodes, nil, nil)
	if _, err := cu.CreateComment(ctx, &domain.CommentReq{NodeID: nodeB, Content: "x"}, kbA, "127.0.0.1", domain.CommentStatusAccepted, 0); err == nil {
		t.Fatal("commenting on another knowledge base's node succeeded")
	}
	var n int64
	if err := db.Model(&domain.Comment{}).Where("node_id = ?", nodeB).Count(&n).Error; err != nil || n != 0 {
		t.Fatalf("%d comments written on B's node (%v)", n, err)
	}

	// editing A's node cannot point it at B's nav
	nu := &NodeUsecase{nodeRepo: nodes, navRepo: navs, logger: logger}
	if err := nu.Update(ctx, &domain.UpdateNodeReq{ID: nodeA, KBID: kbA, NavId: &navB.ID}, "u"); err == nil {
		t.Fatal("setting another knowledge base's nav_id succeeded")
	}
	var got domain.Node
	if err := db.Where("id = ?", nodeA).First(&got).Error; err != nil || got.NavId != "" {
		t.Fatalf("node A nav_id %q (%v)", got.NavId, err)
	}
}
