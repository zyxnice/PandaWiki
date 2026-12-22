//go:build integration

package pg

import (
	"context"
	"errors"
	"log/slog"
	"strings"
	"testing"
	"time"

	"gorm.io/gorm"

	"github.com/chaitin/panda-wiki/config"
	"github.com/chaitin/panda-wiki/domain"
	"github.com/chaitin/panda-wiki/log"
)

// exists reports whether node id is still there.
func (f *treeFixture) exists(t *testing.T, id string) bool {
	t.Helper()
	var n int64
	must(t, f.db.Model(&domain.Node{}).Where("id = ?", id).Count(&n).Error)
	return n > 0
}

// pauseFirst runs first and second concurrently: first is paused at its hook
// until second has finished (or 500ms pass), so without a lock second runs
// entirely inside first's transaction.
func pauseFirst(t *testing.T, hook *func(), first, second func() error) (error, error) {
	t.Helper()
	reached := make(chan struct{})
	secondDone := make(chan struct{})
	*hook = func() {
		close(reached)
		select {
		case <-secondDone:
		case <-time.After(500 * time.Millisecond):
		}
	}
	t.Cleanup(func() { *hook = nil })
	var errFirst, errSecond error
	firstDone := make(chan struct{})
	go func() { defer close(firstDone); errFirst = first() }()
	select {
	case <-reached:
	case <-time.After(10 * time.Second):
		t.Fatal("first transaction never reached its hook")
	}
	errSecond = second()
	close(secondDone)
	<-firstDone
	*hook = nil
	return errFirst, errSecond
}

// Deleting a folder and changing its subtree at the same time: the delete
// holds the tree lock from before it collects the subtree until it commits.
func TestIntegrationNodeDeleteConcurrent(t *testing.T) {
	ctx := context.Background()
	folder, doc := domain.NodeTypeFolder, domain.NodeTypeDocument

	t.Run("move into the deleted folder", func(t *testing.T) {
		f := newTreeFixture(t)
		p := f.node(t, f.kb, "", folder)
		x := f.node(t, f.kb, "", doc)
		errDel, errMove := pauseFirst(t, &nodeDeleteCollectedHook,
			func() error { _, err := f.repo.Delete(ctx, f.kb, []string{p}); return err },
			func() error { return f.repo.MoveNodeBetween(ctx, x, p, "", "", f.kb) })
		must(t, errDel)
		if f.exists(t, x) && f.parentOf(t, x) == p {
			t.Fatalf("x was moved under the deleted folder (move: %v)", errMove)
		}
		wantInvalidParent(t, "move into a folder deleted meanwhile", errMove)
	})

	t.Run("move out of the deleted folder", func(t *testing.T) {
		f := newTreeFixture(t)
		p := f.node(t, f.kb, "", folder)
		x := f.node(t, f.kb, p, doc)
		errDel, errMove := pauseFirst(t, &nodeDeleteCollectedHook,
			func() error { _, err := f.repo.Delete(ctx, f.kb, []string{p}); return err },
			func() error { return f.repo.MoveNodeBetween(ctx, x, "", "", "", f.kb) })
		must(t, errDel)
		if errMove == nil && !f.exists(t, x) {
			t.Fatal("x was moved to the root, then deleted with its old folder")
		}
	})

	t.Run("create in the deleted folder", func(t *testing.T) {
		f := newTreeFixture(t)
		p := f.node(t, f.kb, "", folder)
		var created string
		errDel, errCreate := pauseFirst(t, &nodeDeleteCollectedHook,
			func() error { _, err := f.repo.Delete(ctx, f.kb, []string{p}); return err },
			func() error {
				id, err := f.repo.Create(ctx, &domain.CreateNodeReq{KBID: f.kb, NavId: f.nav, ParentID: p, Type: doc, Name: "c", MaxNode: 1 << 30}, "u")
				created = id
				return err
			})
		must(t, errDel)
		if created != "" && f.exists(t, created) {
			t.Fatalf("document created under the deleted folder (create: %v)", errCreate)
		}
		wantInvalidParent(t, "create in a folder deleted meanwhile", errCreate)
	})
}

// Deleting a knowledge base while one of its documents is moved: both take
// the knowledge base row first, so they queue instead of deadlocking.
func TestIntegrationKBDeleteVsMove(t *testing.T) {
	ctx := context.Background()
	f := newTreeFixture(t)
	sock, _ := fakeCaddyAdmin(t)
	// not NewKnowledgeBaseRepository: it would sync every knowledge base
	kbRepo := &KnowledgeBaseRepository{db: f.db, config: &config.Config{CaddyAPI: sock}, logger: &log.Logger{Logger: slog.Default()}}
	p := f.node(t, f.kb, "", domain.NodeTypeFolder)
	x := f.node(t, f.kb, "", domain.NodeTypeDocument)
	errDel, errMove := pauseFirst(t, &kbDeleteNodesHook,
		func() error { return kbRepo.DeleteKnowledgeBase(ctx, f.kb) },
		func() error { return f.repo.MoveNodeBetween(ctx, x, p, "", "", f.kb) })
	for _, err := range []error{errDel, errMove} {
		if err != nil && (strings.Contains(strings.ToLower(err.Error()), "deadlock") || strings.Contains(err.Error(), "40P01")) {
			t.Fatalf("deadlock: delete %v, move %v", errDel, errMove)
		}
	}
	must(t, errDel)
	if !errors.Is(errMove, gorm.ErrRecordNotFound) {
		t.Fatalf("move after the knowledge base was deleted: %v, want not found", errMove)
	}
	if f.exists(t, x) || f.exists(t, p) {
		t.Fatal("nodes of the deleted knowledge base remain")
	}
}

// A failed subtree query is an error, not a shorter list.
func TestIntegrationCollectChildNodesError(t *testing.T) {
	f := newTreeFixture(t)
	p := f.node(t, f.kb, "", domain.NodeTypeFolder)
	f.node(t, f.kb, p, domain.NodeTypeDocument)
	cctx, cancel := context.WithCancel(context.Background())
	cancel()
	ids, err := f.repo.collectAllChildNodeIDs(f.db.WithContext(cctx), f.kb, []string{p})
	if err == nil {
		t.Fatalf("query on a cancelled context returned %v and no error", ids)
	}
}
