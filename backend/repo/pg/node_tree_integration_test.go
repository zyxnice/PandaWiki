//go:build integration

package pg

import (
	"context"
	"errors"
	"log/slog"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/chaitin/panda-wiki/domain"
	"github.com/chaitin/panda-wiki/log"
	"github.com/chaitin/panda-wiki/store/pg"
)

type treeFixture struct {
	db   *pg.DB
	repo *NodeRepository
	kb   string
	nav  string // a nav of kb, for Create
}

// newTreeKB creates a knowledge base row (the move lock needs it) and
// removes it and its nodes afterwards.
func newTreeKB(t *testing.T, db *pg.DB) string {
	t.Helper()
	kb := uuid.NewString()
	must(t, db.Create(&domain.KnowledgeBase{ID: kb, Name: "tree", CreatedAt: time.Now(), UpdatedAt: time.Now()}).Error)
	t.Cleanup(func() {
		db.Where("kb_id = ?", kb).Delete(&domain.Node{})
		db.Where("kb_id = ?", kb).Delete(&domain.Nav{})
		db.Where("id = ?", kb).Delete(&domain.KnowledgeBase{})
	})
	return kb
}

func newTreeFixture(t *testing.T) *treeFixture {
	db := newIntegrationDB(t)
	f := &treeFixture{db: db, repo: NewNodeRepository(db, &log.Logger{Logger: slog.Default()}), kb: newTreeKB(t, db), nav: uuid.NewString()}
	must(t, db.Create(&domain.Nav{ID: f.nav, KbID: f.kb, Name: "nav"}).Error)
	return f
}

func (f *treeFixture) node(t *testing.T, kb, parent string, typ domain.NodeType) string {
	t.Helper()
	id := uuid.NewString()
	must(t, f.db.Create(&domain.Node{ID: id, KBID: kb, ParentID: parent, Name: "n", Type: typ, Position: 1, EditTime: time.Now()}).Error)
	return id
}

func (f *treeFixture) parentOf(t *testing.T, id string) string {
	t.Helper()
	var n domain.Node
	must(t, f.db.Select("id", "parent_id").Where("id = ?", id).First(&n).Error)
	return n.ParentID
}

func wantInvalidParent(t *testing.T, what string, err error) {
	t.Helper()
	if !errors.Is(err, domain.ErrInvalidParentNode) {
		t.Errorf("%s: got %v, want ErrInvalidParentNode", what, err)
	}
}

func TestIntegrationNodeParentValidation(t *testing.T) {
	f := newTreeFixture(t)
	ctx := context.Background()
	folder := domain.NodeTypeFolder
	doc := domain.NodeTypeDocument
	f1 := f.node(t, f.kb, "", folder)
	f1child := f.node(t, f.kb, f1, folder)
	f1grandchild := f.node(t, f.kb, f1child, folder)
	f2 := f.node(t, f.kb, "", folder)
	d := f.node(t, f.kb, "", doc)
	otherKB := newTreeKB(t, f.db)
	otherFolder := f.node(t, otherKB, "", folder)

	wantInvalidParent(t, "move under itself", f.repo.MoveNodeBetween(ctx, f1, f1, "", "", f.kb))
	wantInvalidParent(t, "move under its child", f.repo.MoveNodeBetween(ctx, f1, f1child, "", "", f.kb))
	wantInvalidParent(t, "move under its grandchild", f.repo.MoveNodeBetween(ctx, f1, f1grandchild, "", "", f.kb))
	wantInvalidParent(t, "move under a document", f.repo.MoveNodeBetween(ctx, f2, d, "", "", f.kb))
	wantInvalidParent(t, "move under another knowledge base", f.repo.MoveNodeBetween(ctx, f2, otherFolder, "", "", f.kb))
	wantInvalidParent(t, "move under a missing node", f.repo.MoveNodeBetween(ctx, f2, uuid.NewString(), "", "", f.kb))
	// batch: the parent is inside the subtree of one of several moved nodes
	wantInvalidParent(t, "batch move under a moved node's descendant", aclErr(f.repo.BatchMove(ctx, &domain.BatchMoveReq{KBID: f.kb, IDs: []string{f2, f1}, ParentID: f1grandchild})))
	wantInvalidParent(t, "batch move under a moved node", aclErr(f.repo.BatchMove(ctx, &domain.BatchMoveReq{KBID: f.kb, IDs: []string{f2, d}, ParentID: f2})))
	wantInvalidParent(t, "batch move under a document", aclErr(f.repo.BatchMove(ctx, &domain.BatchMoveReq{KBID: f.kb, IDs: []string{f2}, ParentID: d})))
	if got := f.parentOf(t, f1); got != "" {
		t.Fatalf("refused moves changed f1's parent to %q", got)
	}
	// valid moves still work
	must(t, f.repo.MoveNodeBetween(ctx, f2, f1grandchild, "", "", f.kb))
	must(t, aclErr(f.repo.BatchMove(ctx, &domain.BatchMoveReq{KBID: f.kb, IDs: []string{d}, ParentID: f2})))
	must(t, f.repo.MoveNodeBetween(ctx, f2, "", "", "", f.kb))

	create := func(parent string, typ domain.NodeType) error {
		_, err := f.repo.Create(ctx, &domain.CreateNodeReq{KBID: f.kb, NavId: f.nav, ParentID: parent, Type: typ, Name: "c", MaxNode: 1 << 30}, "u")
		return err
	}
	wantInvalidParent(t, "create under a document", create(d, doc))
	wantInvalidParent(t, "create under another knowledge base", create(otherFolder, doc))
	wantInvalidParent(t, "create under a missing node", create(uuid.NewString(), doc))
	must(t, create(f1, doc))
	must(t, create("", folder))

	// the nav must be one of the knowledge base too
	otherNav := uuid.NewString()
	must(t, f.db.Create(&domain.Nav{ID: otherNav, KbID: otherKB, Name: "other"}).Error)
	t.Cleanup(func() { f.db.Where("id = ?", otherNav).Delete(&domain.Nav{}) })
	for _, nav := range []string{otherNav, uuid.NewString()} {
		id, err := f.repo.Create(ctx, &domain.CreateNodeReq{KBID: f.kb, NavId: nav, Type: doc, Name: "c", MaxNode: 1 << 30}, "u")
		if !errors.Is(err, domain.ErrInvalidNav) || id != "" {
			t.Errorf("create with nav %s of another knowledge base: %q %v, want ErrInvalidNav", nav, id, err)
		}
	}
	var withOtherNav int64
	must(t, f.db.Model(&domain.Node{}).Where("nav_id = ?", otherNav).Count(&withOtherNav).Error)
	if withOtherNav != 0 {
		t.Errorf("%d nodes created with another knowledge base's nav", withOtherNav)
	}
}

// Two concurrent moves, X under Y and Y under X. Each is valid against the
// tree it reads; only the lock keeps them from both committing. The hook
// holds each transaction between validation and write until the other one
// also gets there (or 500ms pass): without the lock both get there.
func TestIntegrationNodeConcurrentMovesNoCycle(t *testing.T) {
	f := newTreeFixture(t)
	ctx := context.Background()
	moves := map[string]func(x, y string) error{
		"MoveNodeBetween": func(x, y string) error { return f.repo.MoveNodeBetween(ctx, x, y, "", "", f.kb) },
		"BatchMove": func(x, y string) error {
			return aclErr(f.repo.BatchMove(ctx, &domain.BatchMoveReq{KBID: f.kb, IDs: []string{x}, ParentID: y}))
		},
	}
	for name, move := range moves {
		t.Run(name, func(t *testing.T) {
			x := f.node(t, f.kb, "", domain.NodeTypeFolder)
			y := f.node(t, f.kb, "", domain.NodeTypeFolder)
			var mu sync.Mutex
			arrived := 0
			both := make(chan struct{})
			nodeTreeValidatedHook = func() {
				mu.Lock()
				arrived++
				if arrived == 2 {
					close(both)
				}
				mu.Unlock()
				select {
				case <-both:
				case <-time.After(500 * time.Millisecond):
				}
			}
			t.Cleanup(func() { nodeTreeValidatedHook = nil })

			errs := make([]error, 2)
			var wg sync.WaitGroup
			wg.Add(2)
			go func() { defer wg.Done(); errs[0] = move(x, y) }()
			go func() { defer wg.Done(); errs[1] = move(y, x) }()
			wg.Wait()

			px, py := f.parentOf(t, x), f.parentOf(t, y)
			if px == y && py == x {
				t.Fatalf("cycle: %s is under %s and %s is under %s (errors %v)", x, y, y, x, errs)
			}
			ok, refused := 0, 0
			for _, err := range errs {
				switch {
				case err == nil:
					ok++
				case errors.Is(err, domain.ErrInvalidParentNode):
					refused++
				default:
					t.Errorf("unexpected error: %v", err)
				}
			}
			if ok != 1 || refused != 1 {
				t.Fatalf("%d moves succeeded and %d were refused, want 1 and 1 (%v)", ok, refused, errs)
			}
		})
	}
}

// Loops already in the data must not hang the subtree walk or the parent
// check.
func TestIntegrationNodeTreeExistingLoop(t *testing.T) {
	f := newTreeFixture(t)
	ctx := context.Background()
	x := f.node(t, f.kb, "", domain.NodeTypeFolder)
	y := f.node(t, f.kb, x, domain.NodeTypeFolder)
	child := f.node(t, f.kb, y, domain.NodeTypeDocument)
	self := f.node(t, f.kb, "", domain.NodeTypeFolder)
	// written directly, as broken data would be
	must(t, f.db.Model(&domain.Node{}).Where("id = ?", x).Update("parent_id", y).Error)
	must(t, f.db.Model(&domain.Node{}).Where("id = ?", self).Update("parent_id", self).Error)
	other := f.node(t, f.kb, "", domain.NodeTypeFolder)

	done := make(chan struct{})
	go func() {
		defer close(done)
		got, err := f.repo.collectAllChildNodeIDs(f.db.DB, f.kb, []string{x, self})
		if err != nil || len(got) != 4 {
			t.Errorf("subtree of the loop: %v (%v), want x, y, child and self", got, err)
		}
		// moving into a subtree whose ancestors loop is refused
		wantInvalidParent(t, "move under a looping ancestor", f.repo.MoveNodeBetween(ctx, other, child, "", "", f.kb))
		wantInvalidParent(t, "move under a looping folder", f.repo.MoveNodeBetween(ctx, other, y, "", "", f.kb))
		// deleting the loop terminates
		if _, err := f.repo.Delete(ctx, f.kb, []string{x}); err != nil {
			t.Errorf("delete: %v", err)
		}
	}()
	select {
	case <-done:
	case <-time.After(20 * time.Second):
		t.Fatal("walking a parent_id loop did not terminate")
	}
}
