//go:build integration

package pg

import (
	"errors"
	"fmt"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"

	"github.com/chaitin/panda-wiki/consts"
	"github.com/chaitin/panda-wiki/domain"
)

func aclErr(_ *domain.NodeACLChange, err error) error { return err }

const (
	pOpen    = consts.NodeAccessPermOpen
	pPartial = consts.NodeAccessPermPartial
	pClosed  = consts.NodeAccessPermClosed
)

// aclOf builds an ACL with the same level and groups for all three
// permissions.
func aclOf(level consts.NodeAccessPerm, groups ...uint) domain.NodeACL {
	acl := domain.NodeACL{Permissions: domain.NodePermissions{Visible: level, Visitable: level, Answerable: level},
		Groups: map[consts.NodePermName][]int{}}
	for _, name := range domain.NodePermNames {
		for _, g := range groups {
			acl.Groups[name] = append(acl.Groups[name], int(g))
		}
	}
	return acl
}

// create adds a node the way the admin console does (it inherits its
// parent folder's permissions).
func (g *groupFixture) create(t *testing.T, parent string, typ domain.NodeType, copyFrom string) string {
	t.Helper()
	id, err := g.repo.Create(g.ctx, &domain.CreateNodeReq{KBID: g.kb, NavId: g.nav, ParentID: parent, Type: typ, Name: "n-" + uuid.NewString()[:8],
		MaxNode: 1 << 20, CopyFrom: copyFrom}, "u")
	must(t, err)
	return id
}

// aclNow reads what node id allows now and whether it inherits.
func (g *groupFixture) aclNow(t *testing.T, id string) (domain.NodeACL, bool) {
	t.Helper()
	var acl domain.NodeACL
	var inherit bool
	must(t, g.db.Transaction(func(tx *gorm.DB) error {
		var err error
		acl, inherit, err = nodeACLTx(tx, g.kb, id)
		return err
	}))
	return acl, inherit
}

func (g *groupFixture) wantACL(t *testing.T, what, id string, want domain.NodeACL) {
	t.Helper()
	got, _ := g.aclNow(t, id)
	if !got.Equal(want.Normalized()) {
		t.Errorf("%s: %s, want %s", what, got.Key(), want.Normalized().Key())
	}
}

func (g *groupFixture) edit(e NodeACLEdit) (*domain.NodeACLChange, error) {
	e.KBID = g.kb
	return g.repo.EditNodeACL(g.ctx, e)
}

func wantWiden(t *testing.T, what string, err error, widened int) domain.NodeACLImpact {
	t.Helper()
	var w *domain.NodeACLWidenError
	if !errors.As(err, &w) {
		t.Fatalf("%s: got %v, want a widening refusal", what, err)
	}
	if w.Impact.Widened != widened {
		t.Errorf("%s: %+v, want %d widened", what, w.Impact, widened)
	}
	if w.Impact.Token == "" {
		t.Errorf("%s: no token in %+v", what, w.Impact)
	}
	return w.Impact
}

// confirmed runs a change; if it is refused for widening access, it runs
// it again with the token of that widening (what the page does once the
// user confirmed).
func confirmed(t *testing.T, run func(token string) (*domain.NodeACLChange, error)) *domain.NodeACLChange {
	t.Helper()
	c, err := run("")
	var w *domain.NodeACLWidenError
	if errors.As(err, &w) {
		c, err = run(w.Impact.Token)
	}
	must(t, err)
	return c
}

func (g *groupFixture) editConfirmed(t *testing.T, e NodeACLEdit) *domain.NodeACLChange {
	t.Helper()
	return confirmed(t, func(token string) (*domain.NodeACLChange, error) {
		e.ConfirmWiden = token
		return g.edit(e)
	})
}

// Inheritance through creation, folder edits, the stop at nodes with their
// own permissions, and "apply to children".
func TestIntegrationNodeACLInheritance(t *testing.T) {
	g := newGroupFixture(t)
	folder, doc := domain.NodeTypeFolder, domain.NodeTypeDocument
	dev := mustRet[*domain.AuthGroup](t)(g.auths.CreateAuthGroup(g.ctx, g.kb, "dev", 0, nil)).ID
	be := mustRet[*domain.AuthGroup](t)(g.auths.CreateAuthGroup(g.ctx, g.kb, "be", dev, nil)).ID
	mkt := mustRet[*domain.AuthGroup](t)(g.auths.CreateAuthGroup(g.ctx, g.kb, "mkt", 0, nil)).ID

	// top level: open, inheriting
	f := g.create(t, "", folder, "")
	if acl, inherit := g.aclNow(t, f); !inherit || !acl.Equal(domain.OpenNodeACL()) {
		t.Fatalf("new top-level folder: %s inherit=%v", acl.Key(), inherit)
	}
	sub := g.create(t, f, folder, "")
	d := g.create(t, sub, doc, "")
	own := g.create(t, f, folder, "")
	ownChild := g.create(t, own, doc, "")
	_ = mustRet[*domain.NodeACLChange](t)(g.edit(NodeACLEdit{IDs: []string{own}, ACL: aclOf(pClosed)}))

	// narrowing the folder applies at once, down through inheriting
	// folders; the folder with its own permissions and what is below it
	// keep theirs
	c := mustRet[*domain.NodeACLChange](t)(g.edit(NodeACLEdit{IDs: []string{f}, ACL: aclOf(pPartial, dev)}))
	if c.Impact.Changed != 3 || c.Impact.Widened != 0 || len(c.ChangedIDs) != 3 {
		t.Errorf("narrow folder: %+v", c)
	}
	for _, id := range []string{f, sub, d} {
		g.wantACL(t, "after narrowing", id, aclOf(pPartial, dev))
	}
	g.wantACL(t, "own folder", own, aclOf(pClosed))
	g.wantACL(t, "below own folder", ownChild, aclOf(pClosed))

	// a new document in the folder takes its permissions
	d2 := g.create(t, sub, doc, "")
	g.wantACL(t, "new document", d2, aclOf(pPartial, dev))

	// dev -> be is narrower (be's members are dev's); be -> dev wider
	_ = mustRet[*domain.NodeACLChange](t)(g.edit(NodeACLEdit{IDs: []string{f}, ACL: aclOf(pPartial, be)}))
	_, err := g.edit(NodeACLEdit{IDs: []string{f}, ACL: aclOf(pPartial, dev)})
	wantWiden(t, "be -> dev", err, 4)
	// be -> be + mkt is wider; nothing was written by the refusals
	_, err = g.edit(NodeACLEdit{IDs: []string{f}, ACL: aclOf(pPartial, be, mkt)})
	wantWiden(t, "be -> be+mkt", err, 4)
	for _, id := range []string{f, sub, d, d2} {
		g.wantACL(t, "after refusals", id, aclOf(pPartial, be))
	}
	// partial with no group is nobody: not wider than closed
	_ = mustRet[*domain.NodeACLChange](t)(g.edit(NodeACLEdit{IDs: []string{f}, ACL: aclOf(pClosed)}))
	_ = mustRet[*domain.NodeACLChange](t)(g.edit(NodeACLEdit{IDs: []string{f}, ACL: aclOf(pPartial)}))
	g.wantACL(t, "partial without groups", d, aclOf(pPartial))

	// confirmed widening
	c = g.editConfirmed(t, NodeACLEdit{IDs: []string{f}, ACL: aclOf(pOpen)})
	if c.Impact.Widened != 4 || len(c.Impact.WidenedNames) != 4 {
		t.Errorf("confirmed widening: %+v", c.Impact)
	}
	g.wantACL(t, "after widening", d, aclOf(pOpen))
	g.wantACL(t, "own folder after widening", own, aclOf(pClosed))

	// a document set to inherit again takes the folder's; apply to
	// children sets every node below to inherit (also the own folder)
	_ = mustRet[*domain.NodeACLChange](t)(g.edit(NodeACLEdit{IDs: []string{d}, ACL: aclOf(pClosed)}))
	g.wantACL(t, "own document", d, aclOf(pClosed))
	_ = g.editConfirmed(t, NodeACLEdit{IDs: []string{d}, Inherit: true})
	g.wantACL(t, "inherit again", d, aclOf(pOpen))
	_ = g.editConfirmed(t, NodeACLEdit{IDs: []string{f}, ACL: aclOf(pPartial, mkt), ApplyToChildren: true})
	for _, id := range []string{own, ownChild, d} {
		g.wantACL(t, "apply to children", id, aclOf(pPartial, mkt))
	}

	// where the permissions come from
	st := mustRet[*NodeACLState](t)(g.repo.GetNodeACLState(g.ctx, g.kb, d))
	if !st.Inherit || st.FromID != f {
		t.Errorf("state of d: %+v, want inherited from %s", st, f)
	}
	st = mustRet[*NodeACLState](t)(g.repo.GetNodeACLState(g.ctx, g.kb, f))
	if st.Inherit || st.FromID != "" {
		t.Errorf("state of f: %+v", st)
	}
	top := g.create(t, "", doc, "")
	st = mustRet[*NodeACLState](t)(g.repo.GetNodeACLState(g.ctx, g.kb, top))
	if !st.Inherit || st.FromID != "" {
		t.Errorf("state of a top-level document: %+v", st)
	}

	// another knowledge base's group is refused
	otherKB := newTreeKB(t, g.db)
	other := mustRet[*domain.AuthGroup](t)(g.auths.CreateAuthGroup(g.ctx, otherKB, "x", 0, nil)).ID
	t.Cleanup(func() { g.db.Where("kb_id = ?", otherKB).Delete(&domain.AuthGroup{}) })
	if _, err := g.edit(NodeACLEdit{IDs: []string{f}, ACL: aclOf(pPartial, other)}); !errors.Is(err, domain.ErrInvalidAuthGroup) {
		t.Errorf("other knowledge base's group: %v", err)
	}
	// nodes of another knowledge base are not touched
	otherNode := g.node(t, otherKB, "", doc)
	if _, err := g.edit(NodeACLEdit{IDs: []string{otherNode}, ACL: aclOf(pClosed)}); !errors.Is(err, gorm.ErrRecordNotFound) {
		t.Errorf("other knowledge base's node: %v", err)
	}
}

// 40: the levels and the groups are written in one transaction: a failure
// while writing the groups leaves the document as it was.
func TestIntegrationNodeACLEditIsAtomic(t *testing.T) {
	g := newGroupFixture(t)
	dev := mustRet[*domain.AuthGroup](t)(g.auths.CreateAuthGroup(g.ctx, g.kb, "dev", 0, nil)).ID
	d := g.create(t, "", domain.NodeTypeDocument, "")
	_ = mustRet[*domain.NodeACLChange](t)(g.edit(NodeACLEdit{IDs: []string{d}, ACL: aclOf(pClosed)}))

	name := "it_fail_node_auth_groups_" + uuid.NewString()[:8]
	must(t, g.db.Callback().Create().Before("gorm:create").Register(name, func(tx *gorm.DB) {
		if tx.Statement.Table == "node_auth_groups" {
			_ = tx.AddError(errors.New("injected failure"))
		}
	}))
	_, err := g.edit(NodeACLEdit{IDs: []string{d}, ACL: aclOf(pPartial, dev)})
	must(t, g.db.Callback().Create().Remove(name))
	if err == nil {
		t.Fatal("edit with a failing group write succeeded")
	}
	g.wantACL(t, "after the failed edit", d, aclOf(pClosed))
}

// Creating and copying: a copy of a node with its own permissions gets the
// same; a copy of an inheriting node takes its new parent's.
func TestIntegrationNodeACLCreateAndCopy(t *testing.T) {
	g := newGroupFixture(t)
	dev := mustRet[*domain.AuthGroup](t)(g.auths.CreateAuthGroup(g.ctx, g.kb, "dev", 0, nil)).ID
	restricted := g.create(t, "", domain.NodeTypeFolder, "")
	_ = mustRet[*domain.NodeACLChange](t)(g.edit(NodeACLEdit{IDs: []string{restricted}, ACL: aclOf(pPartial, dev)}))
	ownDoc := g.create(t, "", domain.NodeTypeDocument, "")
	_ = mustRet[*domain.NodeACLChange](t)(g.edit(NodeACLEdit{IDs: []string{ownDoc}, ACL: aclOf(pClosed)}))
	inheritingDoc := g.create(t, restricted, domain.NodeTypeDocument, "")

	c1 := g.create(t, "", domain.NodeTypeDocument, ownDoc)
	if acl, inherit := g.aclNow(t, c1); inherit || !acl.Equal(aclOf(pClosed).Normalized()) {
		t.Errorf("copy of a closed document: %s inherit=%v", acl.Key(), inherit)
	}
	c2 := g.create(t, restricted, domain.NodeTypeDocument, ownDoc)
	g.wantACL(t, "copy of a closed document in a folder", c2, aclOf(pClosed))
	c3 := g.create(t, restricted, domain.NodeTypeDocument, inheritingDoc)
	if acl, inherit := g.aclNow(t, c3); !inherit || !acl.Equal(aclOf(pPartial, dev).Normalized()) {
		t.Errorf("copy of an inheriting document: %s inherit=%v", acl.Key(), inherit)
	}
	// a copy of the restricted document at the open top level lets more
	// people in than the original: refused (nothing created) until
	// confirmed with the token of that widening
	copyReq := func(token string) *domain.CreateNodeReq {
		return &domain.CreateNodeReq{KBID: g.kb, NavId: g.nav, Type: domain.NodeTypeDocument, Name: "copy", MaxNode: 1 << 20,
			CopyFrom: inheritingDoc, ConfirmWiden: token}
	}
	var before int64
	must(t, g.db.Model(&domain.Node{}).Where("kb_id = ?", g.kb).Count(&before).Error)
	_, err := g.repo.Create(g.ctx, copyReq(""), "u")
	impact := wantWiden(t, "copy to the top level", err, 1)
	if impact.Changed != 1 || len(impact.WidenedNames) != 1 {
		t.Errorf("copy impact: %+v", impact)
	}
	_, err = g.repo.Create(g.ctx, copyReq("yes"), "u")
	wantWiden(t, "copy with a made-up token", err, 1)
	// moving the original to the top level widens the same document from
	// and to the same permissions; its confirmation is not one for a copy
	_, err = g.repo.MoveNodeBetweenACL(g.ctx, inheritingDoc, "", "", "", g.kb, "")
	moveImpact := wantWiden(t, "move the original to the top level", err, 1)
	if moveImpact.Token == impact.Token {
		t.Error("a move and a copy of the same widening have the same token")
	}
	_, err = g.repo.Create(g.ctx, copyReq(moveImpact.Token), "u")
	wantWiden(t, "copy with the token of a move", err, 1)
	var after int64
	must(t, g.db.Model(&domain.Node{}).Where("kb_id = ?", g.kb).Count(&after).Error)
	if after != before {
		t.Errorf("refused copies created %d nodes", after-before)
	}
	c4 := mustRet[string](t)(g.repo.Create(g.ctx, copyReq(impact.Token), "u"))
	g.wantACL(t, "confirmed copy of an inheriting document at the top level", c4, aclOf(pOpen))
	// the token no longer holds once the original's permissions changed
	_ = mustRet[*domain.NodeACLChange](t)(g.edit(NodeACLEdit{IDs: []string{restricted}, ACL: aclOf(pClosed)}))
	_, err = g.repo.Create(g.ctx, copyReq(impact.Token), "u")
	wantWiden(t, "copy with a stale token", err, 1)

	otherKB := newTreeKB(t, g.db)
	otherNode := g.node(t, otherKB, "", domain.NodeTypeDocument)
	if _, err = g.repo.Create(g.ctx, &domain.CreateNodeReq{KBID: g.kb, NavId: g.nav, Type: domain.NodeTypeDocument, Name: "x", MaxNode: 1 << 20,
		CopyFrom: otherNode}, "u"); !errors.Is(err, domain.ErrInvalidCopySource) {
		t.Errorf("copy from another knowledge base: %v", err)
	}
}

// 41, 42: moves. An inheriting node follows its new folder (narrower: at
// once; wider: only when confirmed, otherwise nothing moves); a node with
// its own permissions keeps them.
func TestIntegrationNodeACLMoves(t *testing.T) {
	g := newGroupFixture(t)
	folder, doc := domain.NodeTypeFolder, domain.NodeTypeDocument
	dev := mustRet[*domain.AuthGroup](t)(g.auths.CreateAuthGroup(g.ctx, g.kb, "dev", 0, nil)).ID
	open := g.create(t, "", folder, "")
	restricted := g.create(t, "", folder, "")
	_ = mustRet[*domain.NodeACLChange](t)(g.edit(NodeACLEdit{IDs: []string{restricted}, ACL: aclOf(pPartial, dev)}))

	// 41: open -> restricted, at once
	d := g.create(t, open, doc, "")
	sub := g.create(t, open, folder, "")
	subDoc := g.create(t, sub, doc, "")
	must(t, g.repo.MoveNodeBetween(g.ctx, d, restricted, "", "", g.kb))
	g.wantACL(t, "moved into a restricted folder", d, aclOf(pPartial, dev))
	c := mustRet[*domain.NodeACLChange](t)(g.repo.BatchMove(g.ctx, &domain.BatchMoveReq{KBID: g.kb, IDs: []string{sub}, ParentID: restricted}))
	if c.Impact.Changed != 2 || !slices.Contains(c.ChangedIDs, subDoc) {
		t.Errorf("batch move into a restricted folder: %+v", c)
	}
	g.wantACL(t, "below a batch-moved folder", subDoc, aclOf(pPartial, dev))

	// back out: wider, refused unless confirmed; nothing moves
	wantWiden(t, "move out", g.repo.MoveNodeBetween(g.ctx, d, open, "", "", g.kb), 1)
	if p := g.parentOf(t, d); p != restricted {
		t.Errorf("refused move still moved the node (parent %s)", p)
	}
	_, err := g.repo.BatchMove(g.ctx, &domain.BatchMoveReq{KBID: g.kb, IDs: []string{sub}, ParentID: ""})
	wantWiden(t, "batch move out", err, 2)
	if p := g.parentOf(t, sub); p != restricted {
		t.Errorf("refused batch move still moved the node (parent %s)", p)
	}
	nav2 := uuid.NewString()
	must(t, g.db.Create(&domain.Nav{ID: nav2, KbID: g.kb, Name: "nav2"}).Error)
	_, err = g.repo.MoveNodeNav(g.ctx, g.kb, nav2, []string{sub}, "")
	wantWiden(t, "navigation change", err, 2)
	if p := g.parentOf(t, sub); p != restricted {
		t.Errorf("refused navigation change still moved the node (parent %s)", p)
	}
	_ = confirmed(t, func(token string) (*domain.NodeACLChange, error) {
		return g.repo.MoveNodeNav(g.ctx, g.kb, nav2, []string{sub}, token)
	})
	g.wantACL(t, "after a confirmed navigation change", subDoc, aclOf(pOpen))
	_ = confirmed(t, func(token string) (*domain.NodeACLChange, error) {
		return g.repo.MoveNodeBetweenACL(g.ctx, d, open, "", "", g.kb, token)
	})
	g.wantACL(t, "confirmed move out", d, aclOf(pOpen))
	// reordering in the same folder recomputes nothing
	c = mustRet[*domain.NodeACLChange](t)(g.repo.MoveNodeBetweenACL(g.ctx, d, open, "", "", g.kb, ""))
	if len(c.ChangedIDs) != 0 {
		t.Errorf("reorder changed permissions: %+v", c)
	}

	// 42: a document with its own permissions keeps them wherever it goes
	own := g.create(t, open, doc, "")
	_ = mustRet[*domain.NodeACLChange](t)(g.edit(NodeACLEdit{IDs: []string{own}, ACL: aclOf(pClosed)}))
	must(t, g.repo.MoveNodeBetween(g.ctx, own, restricted, "", "", g.kb))
	g.wantACL(t, "own permissions moved in", own, aclOf(pClosed))
	_ = mustRet[*domain.NodeACLChange](t)(g.repo.BatchMove(g.ctx, &domain.BatchMoveReq{KBID: g.kb, IDs: []string{own}, ParentID: ""}))
	g.wantACL(t, "own permissions moved out", own, aclOf(pClosed))
	// a node written before inheritance (no record) keeps its own too
	legacy := g.node(t, g.kb, open, doc)
	must(t, g.db.Model(&domain.Node{}).Where("id = ?", legacy).Update("permissions", aclOf(pOpen).Permissions).Error)
	_ = mustRet[*domain.NodeACLChange](t)(g.repo.MoveNodeBetweenACL(g.ctx, legacy, restricted, "", "", g.kb, ""))
	g.wantACL(t, "node without a record", legacy, aclOf(pOpen))

	// deleting removes the records and the grants of the whole subtree
	inside := g.create(t, restricted, doc, "")
	_, err = g.repo.Delete(g.ctx, g.kb, []string{restricted})
	must(t, err)
	var n int64
	must(t, g.db.Model(&domain.NodeACLInherit{}).Where("node_id IN ?", []string{restricted, inside}).Count(&n).Error)
	if n != 0 {
		t.Errorf("%d inheritance records left after the delete", n)
	}
	must(t, g.db.Model(&domain.NodeAuthGroup{}).Where("node_id IN ?", []string{restricted, inside}).Count(&n).Error)
	if n != 0 {
		t.Errorf("%d grants left after the delete", n)
	}
}

// Too many changes at once are refused and nothing is written.
// The limit applies to changes that let more people in; taking access back
// is never refused for its size and is written in one go (all or nothing).
func TestIntegrationNodeACLChangeLimit(t *testing.T) {
	g := newGroupFixture(t)
	dev := mustRet[*domain.AuthGroup](t)(g.auths.CreateAuthGroup(g.ctx, g.kb, "dev", 0, nil)).ID
	f := g.create(t, "", domain.NodeTypeFolder, "")
	var docs []string
	for i := 0; i < 4; i++ {
		docs = append(docs, g.create(t, f, domain.NodeTypeDocument, ""))
	}
	old := maxNodeACLChanges
	maxNodeACLChanges = 3
	t.Cleanup(func() { maxNodeACLChanges = old })

	// narrowing 5 with a limit of 3: applied, every one of them
	c := mustRet[*domain.NodeACLChange](t)(g.edit(NodeACLEdit{IDs: []string{f}, ACL: aclOf(pPartial, dev)}))
	if c.Impact.Changed != 5 || c.Impact.Widened != 0 {
		t.Errorf("narrowing over the limit: %+v", c.Impact)
	}
	for _, id := range append(docs, f) {
		g.wantACL(t, "narrowed over the limit", id, aclOf(pPartial, dev))
	}
	_ = mustRet[*domain.NodeACLChange](t)(g.edit(NodeACLEdit{IDs: []string{f}, ACL: aclOf(pClosed)}))

	// a failure half-way writes nothing (one transaction)
	name := "it_fail_node_acl_chunk_" + uuid.NewString()[:8]
	must(t, g.db.Callback().Create().Before("gorm:create").Register(name, func(tx *gorm.DB) {
		if tx.Statement.Table == "node_auth_groups" {
			_ = tx.AddError(errors.New("injected failure"))
		}
	}))
	_, err := g.edit(NodeACLEdit{IDs: []string{f}, ACL: aclOf(pPartial, dev)})
	must(t, g.db.Callback().Create().Remove(name))
	if err == nil {
		t.Fatal("narrowing with a failing write succeeded")
	}
	for _, id := range append(docs, f) {
		g.wantACL(t, "after the failed narrowing", id, aclOf(pClosed))
	}

	// widening 5 with a limit of 3: refused before any question, and also
	// with a confirmation
	if _, err := g.edit(NodeACLEdit{IDs: []string{f}, ACL: aclOf(pOpen)}); !errors.Is(err, domain.ErrNodeACLTooManyChanges) {
		t.Fatalf("widening 5 with a limit of 3: %v", err)
	}
	maxNodeACLChanges = 5
	_, err = g.edit(NodeACLEdit{IDs: []string{f}, ACL: aclOf(pOpen)})
	token := wantWiden(t, "widening 5 with a limit of 5", err, 5).Token
	maxNodeACLChanges = 3
	if _, err := g.edit(NodeACLEdit{IDs: []string{f}, ACL: aclOf(pOpen), ConfirmWiden: token}); !errors.Is(err, domain.ErrNodeACLTooManyChanges) {
		t.Fatalf("confirmed widening of 5 with a limit of 3: %v", err)
	}
	g.wantACL(t, "after the refusals", f, aclOf(pClosed))

	// a mixed change over the limit (3 narrowed, 1 widened, limit 3) is
	// refused with both counts; done apart, the narrowing goes through and
	// the widening is asked about
	var open []string
	for i := 0; i < 3; i++ {
		open = append(open, g.create(t, "", domain.NodeTypeDocument, ""))
	}
	closed := g.create(t, "", domain.NodeTypeDocument, "")
	_ = mustRet[*domain.NodeACLChange](t)(g.edit(NodeACLEdit{IDs: []string{closed}, ACL: aclOf(pClosed)}))
	_, err = g.edit(NodeACLEdit{IDs: append(slices.Clone(open), closed), ACL: aclOf(pPartial, dev)})
	var tm *domain.NodeACLTooManyError
	if !errors.As(err, &tm) || !errors.Is(err, domain.ErrNodeACLTooManyChanges) || tm.Changed != 4 || tm.Widened != 1 {
		t.Fatalf("mixed change of 4 with a limit of 3: %v", err)
	}
	if c := mustRet[*domain.NodeACLChange](t)(g.edit(NodeACLEdit{IDs: open, ACL: aclOf(pPartial, dev)})); c.Impact.Changed != 3 {
		t.Errorf("the narrowing alone: %+v", c.Impact)
	}
	_, err = g.edit(NodeACLEdit{IDs: []string{closed}, ACL: aclOf(pPartial, dev)})
	wantWiden(t, "the widening alone", err, 1)
}

// 43: a folder's permission edit racing with moves into it and new
// documents in it: in the end every inheriting node has its final parent's
// permissions.
func TestIntegrationNodeACLConcurrent(t *testing.T) {
	g := newGroupFixture(t)
	folder, doc := domain.NodeTypeFolder, domain.NodeTypeDocument
	dev := mustRet[*domain.AuthGroup](t)(g.auths.CreateAuthGroup(g.ctx, g.kb, "dev", 0, nil)).ID
	for round := 0; round < 4; round++ {
		f := g.create(t, "", folder, "")
		var docs []string
		for i := 0; i < 4; i++ {
			docs = append(docs, g.create(t, "", doc, ""))
		}
		var wg sync.WaitGroup
		errs := make(chan error, 16)
		start := make(chan struct{})
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			_, err := g.edit(NodeACLEdit{IDs: []string{f}, ACL: aclOf(pPartial, dev)})
			errs <- err
		}()
		for _, d := range docs {
			wg.Add(1)
			go func(d string) {
				defer wg.Done()
				<-start
				// into a folder that is open or about to be restricted:
				// narrower or the same, never refused
				errs <- g.repo.MoveNodeBetween(g.ctx, d, f, "", "", g.kb)
			}(d)
		}
		created := make(chan string, 4)
		for i := 0; i < 4; i++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				<-start
				id, err := g.repo.Create(g.ctx, &domain.CreateNodeReq{KBID: g.kb, NavId: g.nav, ParentID: f, Type: doc, Name: "c", MaxNode: 1 << 20}, "u")
				errs <- err
				created <- id
			}()
		}
		close(start)
		wg.Wait()
		close(errs)
		close(created)
		for err := range errs {
			must(t, err)
		}
		for id := range created {
			docs = append(docs, id)
		}
		for _, d := range docs {
			g.wantACL(t, fmt.Sprintf("round %d", round), d, aclOf(pPartial, dev))
		}
	}
}

// 43, deterministic: a document is created in a folder while the folder is
// being restricted. The create has read the folder's (open) permissions and
// waits; the edit must wait for it (tree lock) and then restrict the new
// document too.
func TestIntegrationNodeACLCreateRacesEdit(t *testing.T) {
	g := newGroupFixture(t)
	dev := mustRet[*domain.AuthGroup](t)(g.auths.CreateAuthGroup(g.ctx, g.kb, "dev", 0, nil)).ID
	f := g.create(t, "", domain.NodeTypeFolder, "")
	read := make(chan struct{})
	edited := make(chan struct{})
	nodeACLReadHook = func() {
		close(read)
		select {
		case <-edited: // the edit did not wait for the create
		case <-time.After(500 * time.Millisecond):
		}
	}
	t.Cleanup(func() { nodeACLReadHook = nil })
	editErr := make(chan error, 1)
	go func() {
		<-read
		_, err := g.edit(NodeACLEdit{IDs: []string{f}, ACL: aclOf(pPartial, dev)})
		close(edited)
		editErr <- err
	}()
	d := g.create(t, f, domain.NodeTypeDocument, "")
	nodeACLReadHook = nil
	must(t, <-editErr)
	g.wantACL(t, "document created during the edit", d, aclOf(pPartial, dev))
}

// Unknown permission values count as closed for questions too.
func TestIntegrationNodeACLUnknownAnswerable(t *testing.T) {
	g := newGroupFixture(t)
	d := g.node(t, g.kb, "", domain.NodeTypeDocument)
	for _, v := range []string{`{"answerable":""}`, `{"answerable":"inherit"}`, `{}`} {
		must(t, g.db.Exec("UPDATE nodes SET permissions = ? WHERE id = ?", v, d).Error)
		ids, err := g.repo.GetNodeAuthGroupIdsByNodeId(g.ctx, d, consts.NodePermNameAnswerable)
		must(t, err)
		if ids == nil || len(ids) != 0 {
			t.Errorf("%s: %v, want nobody (an empty list)", v, ids)
		}
	}
	must(t, g.db.Exec("UPDATE nodes SET permissions = ? WHERE id = ?", `{"answerable":"open"}`, d).Error)
	if ids, err := g.repo.GetNodeAuthGroupIdsByNodeId(g.ctx, d, consts.NodePermNameAnswerable); err != nil || ids != nil {
		t.Errorf("open: %v %v, want everyone (nil)", ids, err)
	}
}

// The parents of the latest release's nodes, hidden ones included, with
// their live permissions.
func TestIntegrationNodeReleaseParents(t *testing.T) {
	g := newGroupFixture(t)
	if got := mustRet[map[string]domain.ShareNodeParent](t)(g.repo.GetNodeReleaseParentsByKBID(g.ctx, g.kb)); len(got) != 0 {
		t.Fatalf("no release yet: %v", got)
	}
	folder := g.create(t, "", domain.NodeTypeFolder, "")
	_ = mustRet[*domain.NodeACLChange](t)(g.edit(NodeACLEdit{IDs: []string{folder}, ACL: aclOf(pClosed)}))
	doc := g.create(t, folder, domain.NodeTypeDocument, "")
	old := uuid.NewString()
	for i, rel := range []string{old, uuid.NewString()} {
		must(t, g.db.Create(&domain.KBRelease{ID: rel, KBID: g.kb, Tag: fmt.Sprint(i), CreatedAt: time.Now().Add(time.Duration(i) * time.Second)}).Error)
		for _, n := range []struct{ id, parent string }{{folder, ""}, {doc, folder}} {
			if rel == old && n.id == doc {
				continue
			}
			nr := uuid.NewString()
			must(t, g.db.Create(&domain.NodeRelease{ID: nr, KBID: g.kb, NodeID: n.id, ParentID: n.parent, Name: "n", CreatedAt: time.Now(), UpdatedAt: time.Now()}).Error)
			must(t, g.db.Create(&domain.KBReleaseNodeRelease{ID: uuid.NewString(), KBID: g.kb, ReleaseID: rel, NodeID: n.id, NodeReleaseID: nr, CreatedAt: time.Now()}).Error)
		}
	}
	t.Cleanup(func() {
		g.db.Where("kb_id = ?", g.kb).Delete(&domain.KBReleaseNodeRelease{})
		g.db.Where("kb_id = ?", g.kb).Delete(&domain.NodeRelease{})
		g.db.Where("kb_id = ?", g.kb).Delete(&domain.KBRelease{})
	})
	got := mustRet[map[string]domain.ShareNodeParent](t)(g.repo.GetNodeReleaseParentsByKBID(g.ctx, g.kb))
	if len(got) != 2 || got[doc].ParentID != folder || got[folder].ParentID != "" || got[folder].Permissions.Visible != pClosed {
		t.Errorf("parents: %+v", got)
	}
	// only the asked ones; ids not in the latest release (or of another
	// knowledge base) are absent
	otherKB := newTreeKB(t, g.db)
	otherNode := g.node(t, otherKB, "", domain.NodeTypeDocument)
	some := mustRet[map[string]domain.ShareNodeParent](t)(g.repo.GetNodeReleaseParentsByIDs(g.ctx, g.kb, []string{folder, otherNode, uuid.NewString()}))
	if len(some) != 1 || some[folder].ParentID != "" || some[folder].Permissions.Visible != pClosed {
		t.Errorf("parents by ids: %+v", some)
	}
	if none := mustRet[map[string]domain.ShareNodeParent](t)(g.repo.GetNodeReleaseParentsByIDs(g.ctx, g.kb, nil)); len(none) != 0 {
		t.Errorf("parents of no ids: %+v", none)
	}
}

// The confirmation of a widening holds for the widening the user was shown:
// documents added to the folder in between, or other permissions, are
// asked about again (with the new impact); nothing is written until then.
func TestIntegrationNodeACLConfirmBoundToImpact(t *testing.T) {
	g := newGroupFixture(t)
	mkt := mustRet[*domain.AuthGroup](t)(g.auths.CreateAuthGroup(g.ctx, g.kb, "mkt", 0, nil)).ID
	f := g.create(t, "", domain.NodeTypeFolder, "")
	_ = mustRet[*domain.NodeACLChange](t)(g.edit(NodeACLEdit{IDs: []string{f}, ACL: aclOf(pClosed)}))
	g.create(t, f, domain.NodeTypeDocument, "")
	_, err := g.edit(NodeACLEdit{IDs: []string{f}, ACL: aclOf(pOpen)})
	shown := wantWiden(t, "open the folder", err, 2)

	// meanwhile three documents are created in the folder
	var added []string
	for i := 0; i < 3; i++ {
		added = append(added, g.create(t, f, domain.NodeTypeDocument, ""))
	}
	_, err = g.edit(NodeACLEdit{IDs: []string{f}, ACL: aclOf(pOpen), ConfirmWiden: shown.Token})
	now := wantWiden(t, "confirmation of 2 sent for 5", err, 5)
	if now.Token == shown.Token {
		t.Errorf("same token for a different widening: %s", now.Token)
	}
	for _, id := range append(added, f) {
		g.wantACL(t, "after the stale confirmation", id, aclOf(pClosed))
	}
	// the token is for "open", not for another widening of the same nodes
	_, err = g.edit(NodeACLEdit{IDs: []string{f}, ACL: aclOf(pPartial, mkt), ConfirmWiden: now.Token})
	wantWiden(t, "confirmation of open sent for partial", err, 5)
	// a made-up token is no confirmation
	_, err = g.edit(NodeACLEdit{IDs: []string{f}, ACL: aclOf(pOpen), ConfirmWiden: "yes"})
	wantWiden(t, "made-up token", err, 5)

	c := mustRet[*domain.NodeACLChange](t)(g.edit(NodeACLEdit{IDs: []string{f}, ACL: aclOf(pOpen), ConfirmWiden: now.Token}))
	if c.Impact.Changed != 5 || c.Impact.Widened != 5 {
		t.Errorf("confirmed: %+v", c.Impact)
	}
	for _, id := range append(added, f) {
		g.wantACL(t, "after the confirmation", id, aclOf(pOpen))
	}
	// narrowing needs no token
	_ = mustRet[*domain.NodeACLChange](t)(g.edit(NodeACLEdit{IDs: []string{f}, ACL: aclOf(pPartial, mkt)}))
}
