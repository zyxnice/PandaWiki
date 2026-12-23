//go:build integration

package pg

import (
	"context"
	"errors"
	"log/slog"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"

	"github.com/chaitin/panda-wiki/config"
	"github.com/chaitin/panda-wiki/consts"
	"github.com/chaitin/panda-wiki/domain"
	"github.com/chaitin/panda-wiki/log"
)

// Draft version check, draft snapshots and their retention, on PostgreSQL
// and MySQL (see all_repos_integration_test.go for how to run).

type draftFixture struct {
	*treeFixture
	userA, userB       string
	accountA, accountB string
}

func newDraftFixture(t *testing.T) *draftFixture {
	t.Helper()
	f := &draftFixture{treeFixture: newTreeFixture(t)}
	tag := strings.ReplaceAll(uuid.NewString(), "-", "")[:10]
	f.userA, f.accountA = uuid.NewString(), "it-draft-"+tag+"-a"
	f.userB, f.accountB = uuid.NewString(), "it-draft-"+tag+"-b"
	for id, account := range map[string]string{f.userA: f.accountA, f.userB: f.accountB} {
		must(t, f.db.Create(&domain.User{ID: id, Account: account, Password: "x", Role: consts.UserRoleUser, CreatedAt: time.Now()}).Error)
	}
	kb := f.kb
	t.Cleanup(func() {
		f.db.Where("kb_id = ?", kb).Delete(&domain.NodeDraftSnapshot{})
		f.db.Where("id IN ?", []string{f.userA, f.userB}).Delete(&domain.User{})
	})
	return f
}

// doc creates a document of kb last edited by editor.
func (f *draftFixture) doc(t *testing.T, kb, name, content, contentType, editor string, status domain.NodeStatus) string {
	t.Helper()
	id := uuid.NewString()
	now := time.Now()
	must(t, f.db.Create(&domain.Node{
		ID: id, KBID: kb, NavId: f.nav, Name: name, Content: content, Type: domain.NodeTypeDocument,
		Meta: domain.NodeMeta{ContentType: contentType, Emoji: "📄", Summary: "摘要"}, Position: 7, Status: status,
		CreatorId: editor, EditorId: editor, EditTime: now, CreatedAt: now, UpdatedAt: now,
		Permissions: domain.NodePermissions{Answerable: consts.NodeAccessPermOpen, Visitable: consts.NodeAccessPermClosed, Visible: consts.NodeAccessPermOpen},
	}).Error)
	return id
}

func (f *draftFixture) node(t *testing.T, id string) domain.Node {
	t.Helper()
	var n domain.Node
	must(t, f.db.Where("id = ?", id).First(&n).Error)
	return n
}

func (f *draftFixture) version(t *testing.T, id string) string {
	t.Helper()
	n := f.node(t, id)
	return domain.NodeDraftVersion(n.Name, n.Content, n.Meta.ContentType)
}

func (f *draftFixture) snaps(t *testing.T, nodeID string) []domain.NodeDraftSnapshot {
	t.Helper()
	var out []domain.NodeDraftSnapshot
	must(t, f.db.Where("node_id = ?", nodeID).Order("id").Find(&out).Error)
	return out
}

func (f *draftFixture) save(t *testing.T, id, content, user string, base *string) (*domain.NodeDraftWriteResult, error) {
	t.Helper()
	return f.repo.UpdateNodeContent(context.Background(), &domain.UpdateNodeReq{ID: id, KBID: f.kb, Content: &content, BaseVersion: base}, user)
}

// conflictOf fails the test unless err is a draft conflict, and returns it.
func conflictOf(t *testing.T, what string, err error) *domain.NodeDraftConflictError {
	t.Helper()
	var c *domain.NodeDraftConflictError
	if !errors.As(err, &c) || !errors.Is(err, domain.ErrNodeDraftConflict) {
		t.Fatalf("%s: got %v, want a draft conflict", what, err)
	}
	return c
}

func wantConflict(t *testing.T, what string, err error) {
	t.Helper()
	_ = conflictOf(t, what, err)
}

func TestIntegrationNodeDraftVersionCheck(t *testing.T) {
	f := newDraftFixture(t)
	ctx := context.Background()
	d := f.doc(t, f.kb, "标题", "v1", "html", f.userA, domain.NodeStatusUnreleased)
	base := f.version(t, d)
	if base != domain.NodeDraftVersion("标题", "v1", "html") {
		t.Fatalf("version %s", base)
	}

	res, err := f.save(t, d, "v2", f.userA, &base)
	must(t, err)
	if !res.Changed || res.Version != domain.NodeDraftVersion("标题", "v2", "html") || res.Version != f.version(t, d) {
		t.Fatalf("save result %+v", res)
	}

	// a save based on the old version is refused and changes nothing
	before := f.node(t, d)
	_, err = f.save(t, d, "v3", f.userB, &base)
	c := conflictOf(t, "stale base_version", err)
	if c.Conflict.CurrentVersion != res.Version || c.Conflict.EditorID != f.userA || c.Conflict.EditorAccount != f.accountA || c.Conflict.UpdatedAt.IsZero() {
		t.Fatalf("conflict %+v", c.Conflict)
	}
	if after := f.node(t, d); after.Content != "v2" || after.EditorId != f.userA || !after.UpdatedAt.Equal(before.UpdatedAt) {
		t.Fatalf("draft changed by a refused save: %+v", after)
	}
	// so is a title change, and a forced overwrite that is not based on the
	// current version
	name := "新标题"
	_, err = f.repo.UpdateNodeContent(ctx, &domain.UpdateNodeReq{ID: d, KBID: f.kb, Name: &name, BaseVersion: &base}, f.userB)
	wantConflict(t, "stale title change", err)
	_, err = f.repo.UpdateNodeContent(ctx, &domain.UpdateNodeReq{ID: d, KBID: f.kb, Content: ptr("v3"), BaseVersion: &base, Force: true}, f.userB)
	wantConflict(t, "forced save on a stale base", err)

	// a save that leaves title and body as they are never conflicts (retry
	// of a save whose answer was lost; summary-only updates)
	res2, err := f.save(t, d, "v2", f.userB, &base)
	must(t, err)
	if res2.Changed || res2.Version != res.Version {
		t.Fatalf("idempotent save %+v", res2)
	}
	_, err = f.repo.UpdateNodeContent(ctx, &domain.UpdateNodeReq{ID: d, KBID: f.kb, Summary: ptr("新摘要"), BaseVersion: &base}, f.userB)
	must(t, err)

	// without base_version nothing is checked (older admin consoles)
	_, err = f.save(t, d, "v4", f.userB, nil)
	must(t, err)
	if f.node(t, d).Content != "v4" {
		t.Fatal("unchecked save not applied")
	}

	// the content type is part of the version
	e := f.doc(t, f.kb, "e", "x", "", f.userA, domain.NodeStatusUnreleased)
	eBase := f.version(t, e)
	res3, err := f.repo.UpdateNodeContent(ctx, &domain.UpdateNodeReq{ID: e, KBID: f.kb, ContentType: ptr("md"), BaseVersion: &eBase}, f.userA)
	must(t, err)
	if !res3.Changed || res3.Version != domain.NodeDraftVersion("e", "x", "md") {
		t.Fatalf("content type change %+v", res3)
	}

	// another knowledge base's document
	other := newTreeKB(t, f.db)
	_, err = f.repo.UpdateNodeContent(ctx, &domain.UpdateNodeReq{ID: d, KBID: other, Content: ptr("x"), BaseVersion: &base}, f.userB)
	if !errors.Is(err, gorm.ErrRecordNotFound) {
		t.Fatalf("other knowledge base: %v", err)
	}
}

// Two saves based on the same version at the same time: the row lock makes
// the second wait for the first and then see its version.
func TestIntegrationNodeDraftConcurrentSaves(t *testing.T) {
	f := newDraftFixture(t)
	d := f.doc(t, f.kb, "t", "v1", "html", f.userA, domain.NodeStatusUnreleased)
	base := f.version(t, d)

	reached := make(chan struct{})
	release := make(chan struct{})
	var once sync.Once
	nodeDraftCheckedHook = func() {
		first := false
		once.Do(func() { first = true })
		if first {
			close(reached)
			select {
			case <-release:
			case <-time.After(500 * time.Millisecond):
			}
		}
	}
	t.Cleanup(func() { nodeDraftCheckedHook = nil })

	var errFirst error
	firstDone := make(chan struct{})
	go func() {
		defer close(firstDone)
		_, errFirst = f.save(t, d, "first", f.userA, &base)
	}()
	<-reached
	_, errSecond := f.save(t, d, "second", f.userB, &base)
	close(release)
	<-firstDone
	nodeDraftCheckedHook = nil
	must(t, errFirst)
	wantConflict(t, "second save on the same base", errSecond)
	if got := f.node(t, d).Content; got != "first" {
		t.Fatalf("content %q, want the first save", got)
	}
}

func TestIntegrationNodeDraftSnapshotPolicy(t *testing.T) {
	f := newDraftFixture(t)
	ctx := context.Background()
	d := f.doc(t, f.kb, "t", "c0", "html", f.userA, domain.NodeStatusUnreleased)
	count := func(want int, what string) []domain.NodeDraftSnapshot {
		t.Helper()
		s := f.snaps(t, d)
		if len(s) != want {
			t.Fatalf("%s: %d snapshots, want %d", what, len(s), want)
		}
		return s
	}

	res, err := f.save(t, d, "c1", f.userA, nil)
	must(t, err)
	s := count(1, "first overwrite")
	first := s[0]
	if res.SnapshotID != first.ID || first.Content != "c0" || first.Name != "t" || first.ContentType != "html" ||
		first.ContentSize != 2 || first.Version != domain.NodeDraftVersion("t", "c0", "html") ||
		first.Source != domain.NodeDraftSourceAdmin || first.OperatorID != f.userA || first.EditorID != "" ||
		first.KBID != f.kb || first.EditedAt != nil || first.CreatedAt.IsZero() {
		t.Fatalf("snapshot %+v (result %+v)", first, res)
	}

	// the same person editing on: merged
	res, err = f.save(t, d, "c2", f.userA, nil)
	must(t, err)
	count(1, "same person within the interval")
	if res.SnapshotID != 0 {
		t.Fatalf("merged save reported snapshot %d", res.SnapshotID)
	}
	// another person: kept
	_, err = f.save(t, d, "c3", f.userB, nil)
	must(t, err)
	// (the first snapshot's body editor is not known: no snapshot before it)
	if s := count(2, "another person"); s[1].Content != "c2" || s[1].OperatorID != f.userB || s[1].EditorID != f.userA {
		t.Fatalf("snapshot %+v", s[1])
	}
	_, err = f.save(t, d, "c4", f.userB, nil)
	must(t, err)
	count(2, "B editing on")
	// another source: kept, both ways
	_, err = f.repo.UpdateNodeDraft(ctx, &domain.NodeDraftWrite{KBID: f.kb, NodeID: d, UserID: f.userB, Source: domain.NodeDraftSourceMCP, BaseVersion: f.version(t, d), Content: ptr("c5")})
	must(t, err)
	if s := count(3, "mcp after admin"); s[2].Content != "c4" || s[2].Source != domain.NodeDraftSourceMCP {
		t.Fatalf("snapshot %+v", s[2])
	}
	_, err = f.save(t, d, "c6", f.userB, nil)
	must(t, err)
	count(4, "admin after mcp")
	// the interval passed: kept
	must(t, f.db.Model(&domain.NodeDraftSnapshot{}).Where("node_id = ?", d).
		Update("created_at", time.Now().Add(-domain.NodeDraftSnapshotInterval-time.Minute)).Error)
	_, err = f.save(t, d, "c7", f.userB, nil)
	must(t, err)
	count(5, "after the interval")
	_, err = f.save(t, d, "c8", f.userB, nil)
	must(t, err)
	count(5, "within the new interval")
	// a forced overwrite: kept
	base := f.version(t, d)
	_, err = f.repo.UpdateNodeContent(ctx, &domain.UpdateNodeReq{ID: d, KBID: f.kb, Content: ptr("c9"), BaseVersion: &base, Force: true}, f.userB)
	must(t, err)
	if s := count(6, "forced overwrite"); s[5].Content != "c8" {
		t.Fatalf("snapshot %+v", s[5])
	}
	// unchanged title and body (summary, emoji): nothing
	_, err = f.repo.UpdateNodeContent(ctx, &domain.UpdateNodeReq{ID: d, KBID: f.kb, Summary: ptr("s"), Emoji: ptr("x")}, f.userA)
	must(t, err)
	count(6, "summary only")

	// the draft went back to the newest snapshot: not kept twice
	g := f.doc(t, f.kb, "g", "g0", "html", f.userA, domain.NodeStatusUnreleased)
	_, err = f.save(t, g, "g1", f.userA, nil)
	must(t, err)
	_, err = f.save(t, g, "g0", f.userA, nil) // merged
	must(t, err)
	_, err = f.repo.UpdateNodeContent(ctx, &domain.UpdateNodeReq{ID: g, KBID: f.kb, Content: ptr("g1"), Force: true}, f.userA)
	must(t, err)
	if s := f.snaps(t, g); len(s) != 1 {
		t.Fatalf("duplicate snapshot: %d", len(s))
	}
	// ... unless someone else replaces it: the snapshot records who did
	_, err = f.save(t, g, "g2", f.userB, nil)
	must(t, err)
	if s := f.snaps(t, g); len(s) != 2 || s[1].Content != "g1" || s[1].OperatorID != f.userB || s[1].EditorID != f.userA {
		t.Fatalf("replaced by another person: %+v", s)
	}

	// the last editor of the title or body is the newest snapshot's
	// operator, not nodes.editor_id (a summary or emoji save rewrites it)
	h := f.doc(t, f.kb, "h", "h0", "html", f.userA, domain.NodeStatusUnreleased)
	_, err = f.save(t, h, "h1", f.userA, nil)
	must(t, err)
	_, err = f.repo.UpdateNodeContent(ctx, &domain.UpdateNodeReq{ID: h, KBID: f.kb, Summary: ptr("by B")}, f.userB)
	must(t, err)
	if f.node(t, h).EditorId != f.userB {
		t.Fatal("summary save did not set editor_id (test premise)")
	}
	_, err = f.save(t, h, "h2", f.userA, nil)
	must(t, err)
	if s := f.snaps(t, h); len(s) != 1 {
		t.Fatalf("A editing on after B's summary save: %d snapshots, want 1 (merged)", len(s))
	}
	// B's summary save is the last write: nodes.editor_id is B again
	_, err = f.repo.UpdateNodeContent(ctx, &domain.UpdateNodeReq{ID: h, KBID: f.kb, Summary: ptr("by B again")}, f.userB)
	must(t, err)
	stale := domain.NodeDraftVersion("h", "h0", "html")
	_, err = f.save(t, h, "h3", f.userB, &stale)
	if c := conflictOf(t, "stale save", err); c.Conflict.EditorID != f.userA || c.Conflict.EditorAccount != f.accountA {
		t.Fatalf("conflict names %s/%s, want the body's last editor A", c.Conflict.EditorID, c.Conflict.EditorAccount)
	}
	// B writes the body: kept with A as its author
	_, err = f.save(t, h, "h3", f.userB, nil)
	must(t, err)
	if s := f.snaps(t, h); len(s) != 2 || s[1].Content != "h2" || s[1].EditorID != f.userA {
		t.Fatalf("snapshot of A's body: %+v", s)
	}

	// no snapshot yet: who wrote the body is not known, and nodes.editor_id
	// (B, who only changed the summary) is not named instead
	u := f.doc(t, f.kb, "u", "u0", "html", f.userA, domain.NodeStatusUnreleased)
	_, err = f.repo.UpdateNodeContent(ctx, &domain.UpdateNodeReq{ID: u, KBID: f.kb, Summary: ptr("by B")}, f.userB)
	must(t, err)
	if f.node(t, u).EditorId != f.userB || len(f.snaps(t, u)) != 0 {
		t.Fatal("premise: B's summary save, no snapshot")
	}
	staleU := domain.NodeDraftVersion("u", "older", "html")
	_, err = f.save(t, u, "u1", f.userA, &staleU)
	if c := conflictOf(t, "stale save, no snapshot", err); c.Conflict.EditorID != "" || c.Conflict.EditorAccount != "" {
		t.Fatalf("conflict names %s/%s, want nobody", c.Conflict.EditorID, c.Conflict.EditorAccount)
	}
	_, err = f.save(t, u, "u1", f.userA, nil)
	must(t, err)
	if s := f.snaps(t, u); len(s) != 1 || s[0].Content != "u0" || s[0].EditorID != "" {
		t.Fatalf("first snapshot: %+v", s)
	}

	// restoring twice in a row (same person and source, within the
	// interval): both replaced drafts are kept
	r := f.doc(t, f.kb, "r", "r0", "html", f.userA, domain.NodeStatusUnreleased)
	_, err = f.save(t, r, "r1", f.userA, nil)
	must(t, err)
	r0 := f.snaps(t, r)[0].ID
	_, err = f.repo.RestoreNodeDraftSnapshot(ctx, &domain.NodeDraftRestore{KBID: f.kb, NodeID: r, SnapshotID: r0, UserID: f.userA, BaseVersion: f.version(t, r)})
	must(t, err)
	s = f.snaps(t, r)
	if len(s) != 2 || s[1].Content != "r1" {
		t.Fatalf("first restore: %+v", s)
	}
	_, err = f.repo.RestoreNodeDraftSnapshot(ctx, &domain.NodeDraftRestore{KBID: f.kb, NodeID: r, SnapshotID: s[1].ID, UserID: f.userA, BaseVersion: f.version(t, r)})
	must(t, err)
	if s := f.snaps(t, r); len(s) != 3 || s[2].Content != "r0" || s[2].Source != domain.NodeDraftSourceRestore {
		t.Fatalf("second restore: %+v", s)
	}

	// an empty new document has nothing to keep, unless its title changes;
	// folders have no draft
	e := f.doc(t, f.kb, "e", "", "html", f.userA, domain.NodeStatusUnreleased)
	_, err = f.save(t, e, "first text", f.userB, nil)
	must(t, err)
	if s := f.snaps(t, e); len(s) != 0 {
		t.Fatalf("empty document kept: %d", len(s))
	}
	et := f.doc(t, f.kb, "old title", "", "html", f.userA, domain.NodeStatusUnreleased)
	_, err = f.repo.UpdateNodeContent(ctx, &domain.UpdateNodeReq{ID: et, KBID: f.kb, Name: ptr("new title")}, f.userA)
	must(t, err)
	if s := f.snaps(t, et); len(s) != 1 || s[0].Name != "old title" || s[0].Content != "" {
		t.Fatalf("title change of an empty document: %+v", s)
	}
	folder := f.treeFixture.node(t, f.kb, "", domain.NodeTypeFolder)
	_, err = f.repo.UpdateNodeContent(ctx, &domain.UpdateNodeReq{ID: folder, KBID: f.kb, Name: ptr("renamed")}, f.userB)
	must(t, err)
	if s := f.snaps(t, folder); len(s) != 0 {
		t.Fatalf("folder kept: %d", len(s))
	}
}

// Who wrote in a document, once somebody else has written in it as well.
func TestIntegrationNodeDraftWroteEarlier(t *testing.T) {
	f := newDraftFixture(t)
	ctx := context.Background()
	create := func(content string) (id, version string) {
		t.Helper()
		id, err := f.repo.Create(ctx, &domain.CreateNodeReq{KBID: f.kb, NavId: f.nav, Type: domain.NodeTypeDocument, Name: "d", Content: content, MaxNode: 1000, Source: domain.NodeDraftSourceAdmin}, f.userA)
		must(t, err)
		return id, domain.NodeDraftVersion("d", content, "")
	}
	write := func(id, content, user string) {
		t.Helper()
		_, err := f.save(t, id, content, user, nil)
		must(t, err)
	}
	want := func(what, kb, id, created, user string, want bool) {
		t.Helper()
		if got, err := f.repo.WroteEarlierDraft(ctx, kb, id, user, created); err != nil || got != want {
			t.Errorf("%s: %v (%v), want %v", what, got, err, want)
		}
	}

	d, v := create("")
	want("nobody wrote", f.kb, d, v, f.userA, false)
	write(d, "a", f.userA)
	write(d, "b", f.userB)
	want("A wrote in the empty document, then B", f.kb, d, v, f.userA, true)
	want("another knowledge base", newTreeKB(t, f.db), d, v, f.userA, false)

	d, v = create("imported")
	write(d, "b", f.userB)
	want("only B wrote, A's import was replaced", f.kb, d, v, f.userA, false)
	want("B replaced it", f.kb, d, v, f.userB, true)
	write(d, "a", f.userA)
	write(d, "b", f.userB)
	want("A wrote between two edits of B", f.kb, d, v, f.userA, true)
	other, v := create("imported")
	want("another document", f.kb, other, v, f.userA, false)
}

func TestIntegrationNodeDraftSnapshotRetention(t *testing.T) {
	f := newDraftFixture(t)
	fake := func(nodeID string, n int, size int64, at time.Time) []int64 {
		t.Helper()
		ids := make([]int64, 0, n)
		for i := 0; i < n; i++ {
			s := &domain.NodeDraftSnapshot{KBID: f.kb, NodeID: nodeID, Name: "old", Content: "x", ContentSize: size,
				Version: "v", Source: domain.NodeDraftSourceAdmin, OperatorID: f.userA, CreatedAt: at}
			must(t, f.db.Create(s).Error)
			ids = append(ids, s.ID)
		}
		return ids
	}

	// count: the newest 50 stay
	d := f.doc(t, f.kb, "t", "c0", "html", f.userA, domain.NodeStatusUnreleased)
	old := fake(d, domain.NodeDraftSnapshotMaxPerNode+5, 1, time.Now())
	res, err := f.save(t, d, "c1", f.userB, nil)
	must(t, err)
	s := f.snaps(t, d)
	if len(s) != domain.NodeDraftSnapshotMaxPerNode || s[len(s)-1].ID != res.SnapshotID || s[0].ID != old[6] {
		t.Fatalf("%d snapshots, oldest %d (want %d), newest %d (want %d)", len(s), s[0].ID, old[6], s[len(s)-1].ID, res.SnapshotID)
	}

	// size: at most 64 MiB of bodies, the newest always stays
	e := f.doc(t, f.kb, "e", "e0", "html", f.userA, domain.NodeStatusUnreleased)
	big := fake(e, 3, 30<<20, time.Now())
	_, err = f.save(t, e, "e1", f.userB, nil)
	must(t, err)
	if s := f.snaps(t, e); len(s) != 3 || s[0].ID != big[1] {
		t.Fatalf("size budget: %+v", s)
	}
	g := f.doc(t, f.kb, "g", "g0", "html", f.userA, domain.NodeStatusUnreleased)
	fake(g, 2, 100<<20, time.Now())
	must(t, f.db.Model(&domain.Node{}).Where("id = ?", g).Update("content", strings.Repeat("g", 1000)).Error)
	_, err = f.save(t, g, "g1", f.userB, nil)
	must(t, err)
	if s := f.snaps(t, g); len(s) != 1 || s[0].ContentSize != 1000 {
		t.Fatalf("newest snapshot not kept alone: %+v", s)
	}

	// expiry: small batches by primary key, recent snapshots stay
	h := f.doc(t, f.kb, "h", "h0", "html", f.userA, domain.NodeStatusUnreleased)
	ago := time.Now().Add(-domain.NodeDraftSnapshotRetention - time.Hour)
	fake(h, draftSnapshotDeleteRows+20, 1, ago)
	recent := fake(h, 2, 1, time.Now())
	ctx := context.Background()
	cutoff := time.Now().Add(-domain.NodeDraftSnapshotRetention)
	n, err := f.repo.DeleteExpiredNodeDraftSnapshots(ctx, cutoff, 1, 0)
	must(t, err)
	if n != draftSnapshotDeleteRows {
		t.Fatalf("one batch deleted %d, want %d", n, draftSnapshotDeleteRows)
	}
	_, err = f.repo.DeleteExpiredNodeDraftSnapshots(ctx, cutoff, 0, time.Millisecond)
	must(t, err)
	if s := f.snaps(t, h); len(s) != 2 || s[0].ID != recent[0] || s[1].ID != recent[1] {
		t.Fatalf("after expiry: %+v", s)
	}
	// a batch also stops at draftSnapshotDeleteBytes of bodies
	fake(h, 3, 5<<20, ago)
	n, err = f.repo.DeleteExpiredNodeDraftSnapshots(ctx, cutoff, 1, 0)
	must(t, err)
	if n != 1 {
		t.Fatalf("byte-capped batch deleted %d, want 1", n)
	}
}

func TestIntegrationNodeDraftListGetRestore(t *testing.T) {
	f := newDraftFixture(t)
	ctx := context.Background()
	d := f.doc(t, f.kb, "原标题", "orig", "md", f.userA, domain.NodeStatusPublished)
	_, err := f.save(t, d, "edit1", f.userA, nil)
	must(t, err)
	must(t, f.db.Model(&domain.Node{}).Where("id = ?", d).Update("name", "改过的标题").Error)
	other := f.doc(t, f.kb, "other", "o0", "html", f.userA, domain.NodeStatusUnreleased)
	_, err = f.save(t, other, "o1", f.userB, nil)
	must(t, err)
	otherSnap := f.snaps(t, other)[0]
	otherKB := newTreeKB(t, f.db)

	list, err := f.repo.ListNodeDraftSnapshots(ctx, f.kb, d)
	must(t, err)
	if len(list) != 1 {
		t.Fatalf("list %d", len(list))
	}
	s1 := list[0]
	if s1.Name != "原标题" || s1.ContentType != "md" || s1.ContentSize != 4 || s1.Version != domain.NodeDraftVersion("原标题", "orig", "md") ||
		s1.EditorAccount != "" || s1.OperatorAccount != f.accountA || s1.Source != domain.NodeDraftSourceAdmin || s1.NodeID != d {
		t.Fatalf("list item %+v", s1)
	}
	if _, err := f.repo.ListNodeDraftSnapshots(ctx, otherKB, d); !errors.Is(err, gorm.ErrRecordNotFound) {
		t.Fatalf("list in another knowledge base: %v", err)
	}
	if _, err := f.repo.ListNodeDraftSnapshots(ctx, f.kb, uuid.NewString()); !errors.Is(err, gorm.ErrRecordNotFound) {
		t.Fatalf("list of a missing node: %v", err)
	}

	got, err := f.repo.GetNodeDraftSnapshot(ctx, f.kb, d, s1.ID)
	must(t, err)
	if got.Content != "orig" || got.ID != s1.ID || got.OperatorAccount != f.accountA {
		t.Fatalf("detail %+v", got)
	}
	for what, args := range map[string][3]string{
		"another knowledge base": {otherKB, d, ""},
		"another node":           {f.kb, other, ""},
	} {
		if _, err := f.repo.GetNodeDraftSnapshot(ctx, args[0], args[1], s1.ID); !errors.Is(err, domain.ErrNodeDraftSnapshotNotFound) {
			t.Fatalf("detail via %s: %v", what, err)
		}
	}

	// restore: version checked first
	before := f.node(t, d)
	_, err = f.repo.RestoreNodeDraftSnapshot(ctx, &domain.NodeDraftRestore{KBID: f.kb, NodeID: d, SnapshotID: s1.ID, UserID: f.userB, BaseVersion: domain.NodeDraftVersion("原标题", "edit1", "md")})
	wantConflict(t, "restore on a stale base", err)
	if _, err := f.repo.RestoreNodeDraftSnapshot(ctx, &domain.NodeDraftRestore{KBID: f.kb, NodeID: d, SnapshotID: s1.ID, UserID: f.userB}); !errors.Is(err, domain.ErrNodeDraftBaseVersionRequired) {
		t.Fatalf("restore without base: %v", err)
	}
	base := f.version(t, d)
	if _, err := f.repo.RestoreNodeDraftSnapshot(ctx, &domain.NodeDraftRestore{KBID: f.kb, NodeID: d, SnapshotID: otherSnap.ID, UserID: f.userB, BaseVersion: base}); !errors.Is(err, domain.ErrNodeDraftSnapshotNotFound) {
		t.Fatalf("restore another node's snapshot: %v", err)
	}
	if _, err := f.repo.RestoreNodeDraftSnapshot(ctx, &domain.NodeDraftRestore{KBID: otherKB, NodeID: d, SnapshotID: s1.ID, UserID: f.userB, BaseVersion: base}); !errors.Is(err, gorm.ErrRecordNotFound) {
		t.Fatalf("restore via another knowledge base: %v", err)
	}
	if after := f.node(t, d); after.Content != before.Content || after.Name != before.Name {
		t.Fatalf("refused restores changed the draft: %+v", after)
	}

	res, err := f.repo.RestoreNodeDraftSnapshot(ctx, &domain.NodeDraftRestore{KBID: f.kb, NodeID: d, SnapshotID: s1.ID, UserID: f.userB, BaseVersion: base})
	must(t, err)
	after := f.node(t, d)
	if after.Name != "原标题" || after.Content != "orig" || after.Meta.ContentType != "md" || res.Version != domain.NodeDraftVersion("原标题", "orig", "md") {
		t.Fatalf("restored draft %+v (result %+v)", after, res)
	}
	// only the draft: released -> changed draft; nav, position, permissions,
	// emoji and summary stay
	if after.Status != domain.NodeStatusDraft || after.EditorId != f.userB || after.NavId != before.NavId || after.Position != before.Position ||
		after.ParentID != before.ParentID || after.Permissions != before.Permissions || after.Meta.Emoji != before.Meta.Emoji || after.Meta.Summary != before.Meta.Summary {
		t.Fatalf("restore changed more than the draft: before %+v after %+v", before, after)
	}
	// the replaced draft was kept first
	s := f.snaps(t, d)
	if len(s) != 2 || s[1].ID != res.SnapshotID || s[1].Content != "edit1" || s[1].Name != "改过的标题" || s[1].Source != domain.NodeDraftSourceRestore || s[1].OperatorID != f.userB {
		t.Fatalf("snapshots after restore %+v", s)
	}
	// restoring what is already there changes nothing
	res2, err := f.repo.RestoreNodeDraftSnapshot(ctx, &domain.NodeDraftRestore{KBID: f.kb, NodeID: d, SnapshotID: s1.ID, UserID: f.userB, BaseVersion: "stale"})
	must(t, err)
	if res2.Changed || len(f.snaps(t, d)) != 2 {
		t.Fatalf("no-op restore %+v", res2)
	}

	// a snapshot without a content type keeps the current one
	h := f.doc(t, f.kb, "h", "h0", "", f.userA, domain.NodeStatusUnreleased)
	_, err = f.repo.UpdateNodeContent(ctx, &domain.UpdateNodeReq{ID: h, KBID: f.kb, Content: ptr("h1"), ContentType: ptr("html")}, f.userB)
	must(t, err)
	hs := f.snaps(t, h)
	_, err = f.repo.RestoreNodeDraftSnapshot(ctx, &domain.NodeDraftRestore{KBID: f.kb, NodeID: h, SnapshotID: hs[0].ID, UserID: f.userB, BaseVersion: f.version(t, h)})
	must(t, err)
	if n := f.node(t, h); n.Content != "h0" || n.Meta.ContentType != "html" {
		t.Fatalf("restored %+v", n)
	}

	// a snapshot of another content type brings it back with the body
	// (a Markdown body must not be read as HTML). The API cannot change a
	// set content type; the stored one is changed directly.
	m := f.doc(t, f.kb, "m", "# m0", "md", f.userA, domain.NodeStatusUnreleased)
	_, err = f.repo.UpdateNodeContent(ctx, &domain.UpdateNodeReq{ID: m, KBID: f.kb, Content: ptr("<p>m1</p>")}, f.userB)
	must(t, err)
	must(t, f.db.Model(&domain.Node{}).Where("id = ?", m).Update("meta", domain.NodeMeta{ContentType: "html"}).Error)
	ms := f.snaps(t, m)
	_, err = f.repo.RestoreNodeDraftSnapshot(ctx, &domain.NodeDraftRestore{KBID: f.kb, NodeID: m, SnapshotID: ms[0].ID, UserID: f.userB, BaseVersion: f.version(t, m)})
	must(t, err)
	if n := f.node(t, m); n.Content != "# m0" || n.Meta.ContentType != "md" {
		t.Fatalf("restored %+v", n)
	}

	folder := f.treeFixture.node(t, f.kb, "", domain.NodeTypeFolder)
	if _, err := f.repo.RestoreNodeDraftSnapshot(ctx, &domain.NodeDraftRestore{KBID: f.kb, NodeID: folder, SnapshotID: s1.ID, UserID: f.userB, BaseVersion: "x"}); !errors.Is(err, domain.ErrNodeDraftFolder) {
		t.Fatalf("restore a folder: %v", err)
	}
}

// UpdateNodeDraft: the write path for MCP (version and source required).
func TestIntegrationUpdateNodeDraft(t *testing.T) {
	f := newDraftFixture(t)
	ctx := context.Background()
	d := f.doc(t, f.kb, "t", "c0", "md", f.userA, domain.NodeStatusPublished)
	w := func(mod func(*domain.NodeDraftWrite)) (*domain.NodeDraftWriteResult, error) {
		req := &domain.NodeDraftWrite{KBID: f.kb, NodeID: d, UserID: f.userB, Source: domain.NodeDraftSourceMCP, BaseVersion: f.version(t, d), Content: ptr("c1")}
		mod(req)
		return f.repo.UpdateNodeDraft(ctx, req)
	}
	if _, err := w(func(r *domain.NodeDraftWrite) { r.BaseVersion = "" }); !errors.Is(err, domain.ErrNodeDraftBaseVersionRequired) {
		t.Fatalf("no base: %v", err)
	}
	for _, src := range []domain.NodeDraftSource{"", "x", domain.NodeDraftSourceRestore} {
		if _, err := w(func(r *domain.NodeDraftWrite) { r.Source = src }); err == nil {
			t.Fatalf("source %q accepted", src)
		}
	}
	_, err := w(func(r *domain.NodeDraftWrite) { r.BaseVersion = domain.NodeDraftVersion("t", "older", "md") })
	wantConflict(t, "stale base", err)
	if _, err := w(func(r *domain.NodeDraftWrite) { r.KBID = newTreeKB(t, f.db) }); !errors.Is(err, gorm.ErrRecordNotFound) {
		t.Fatalf("another knowledge base: %v", err)
	}
	if n := f.node(t, d); n.Content != "c0" || n.Status != domain.NodeStatusPublished {
		t.Fatalf("refused writes changed the draft: %+v", n)
	}

	res, err := w(func(r *domain.NodeDraftWrite) { r.Name = ptr("新") })
	must(t, err)
	n := f.node(t, d)
	if n.Name != "新" || n.Content != "c1" || n.Meta.ContentType != "md" || n.Status != domain.NodeStatusDraft || n.EditorId != f.userB ||
		res.Version != domain.NodeDraftVersion("新", "c1", "md") || !res.Changed {
		t.Fatalf("written %+v (result %+v)", n, res)
	}
	s := f.snaps(t, d)
	if len(s) != 1 || s[0].Content != "c0" || s[0].Source != domain.NodeDraftSourceMCP || s[0].OperatorID != f.userB || res.SnapshotID != s[0].ID {
		t.Fatalf("snapshot %+v", s)
	}
	folder := f.treeFixture.node(t, f.kb, "", domain.NodeTypeFolder)
	if _, err := w(func(r *domain.NodeDraftWrite) { r.NodeID = folder; r.BaseVersion = f.version(t, folder) }); !errors.Is(err, domain.ErrNodeDraftFolder) {
		t.Fatalf("folder body: %v", err)
	}
}

// Deleting documents or a knowledge base deletes their snapshots in the
// background: the delete does not wait, and the batches are paused.
func TestIntegrationNodeDraftSnapshotsDeletedWithNodes(t *testing.T) {
	f := newDraftFixture(t)
	ctx := context.Background()
	folder := f.treeFixture.node(t, f.kb, "", domain.NodeTypeFolder)
	inFolder := f.doc(t, f.kb, "a", "a0", "html", f.userA, domain.NodeStatusUnreleased)
	must(t, f.db.Model(&domain.Node{}).Where("id = ?", inFolder).Update("parent_id", folder).Error)
	kept := f.doc(t, f.kb, "b", "b0", "html", f.userA, domain.NodeStatusUnreleased)
	for _, id := range []string{inFolder, kept} {
		_, err := f.save(t, id, "x", f.userB, nil)
		must(t, err)
	}

	// the delete returns while the cleanup has not run yet
	release := make(chan struct{})
	nodeDraftCleanupHook = func() { <-release }
	t.Cleanup(func() { nodeDraftCleanupHook = nil })
	done := make(chan error, 1)
	go func() {
		_, err := f.repo.Delete(ctx, f.kb, []string{folder})
		done <- err
	}()
	select {
	case err := <-done:
		must(t, err)
	case <-time.After(10 * time.Second):
		close(release)
		t.Fatal("the delete waited for the snapshot cleanup")
	}
	if s := f.snaps(t, inFolder); len(s) != 1 {
		t.Fatalf("snapshots before the background cleanup: %d", len(s))
	}
	close(release)
	draftSnapshotCleanups.Wait()
	nodeDraftCleanupHook = nil
	if s := f.snaps(t, inFolder); len(s) != 0 {
		t.Fatalf("snapshots of a deleted document: %d", len(s))
	}
	if s := f.snaps(t, kept); len(s) != 1 {
		t.Fatalf("snapshots of another document: %d", len(s))
	}

	// a knowledge base: batches of draftSnapshotDeleteRows, paused
	sock, _ := fakeCaddyAdmin(t)
	kbRepo := &KnowledgeBaseRepository{db: f.db, config: &config.Config{CaddyAPI: sock}, logger: &log.Logger{Logger: slog.Default()}}
	doomed := newTreeKB(t, f.db)
	gone := f.doc(t, doomed, "c", "c0", "html", f.userA, domain.NodeStatusUnreleased)
	for i := 0; i < 2*draftSnapshotDeleteRows+1; i++ {
		must(t, f.db.Create(&domain.NodeDraftSnapshot{KBID: doomed, NodeID: gone, Content: "c", ContentSize: 1, Version: "v", Source: domain.NodeDraftSourceAdmin, CreatedAt: time.Now()}).Error)
	}
	pause := draftSnapshotCleanupPause
	draftSnapshotCleanupPause = 300 * time.Millisecond
	t.Cleanup(func() { draftSnapshotCleanupPause = pause })
	start := time.Now()
	must(t, kbRepo.DeleteKnowledgeBase(ctx, doomed))
	draftSnapshotCleanups.Wait()
	// three batches, each followed by a pause
	if elapsed := time.Since(start); elapsed < 2*draftSnapshotCleanupPause {
		t.Fatalf("cleanup of 3 batches took %v: not paused", elapsed)
	}
	var left int64
	must(t, f.db.Model(&domain.NodeDraftSnapshot{}).Where("kb_id = ?", doomed).Count(&left).Error)
	if left != 0 {
		t.Fatalf("snapshots of a deleted knowledge base: %d", left)
	}
	if s := f.snaps(t, kept); len(s) != 1 {
		t.Fatalf("snapshots of another knowledge base: %d", len(s))
	}
}

// The daily job deletes snapshots whose node is gone (a cleanup after a
// delete that did not finish), and keeps the others.
func TestIntegrationDeleteOrphanNodeDraftSnapshots(t *testing.T) {
	f := newDraftFixture(t)
	ctx := context.Background()
	live := f.doc(t, f.kb, "a", "a0", "html", f.userA, domain.NodeStatusUnreleased)
	otherKB := newTreeKB(t, f.db)
	snap := func(kb, node string) int64 {
		t.Helper()
		s := &domain.NodeDraftSnapshot{KBID: kb, NodeID: node, Content: "c", ContentSize: 1, Version: "v", Source: domain.NodeDraftSourceAdmin, CreatedAt: time.Now()}
		must(t, f.db.Create(s).Error)
		return s.ID
	}
	keep := snap(f.kb, live)
	gone := snap(f.kb, uuid.NewString())
	wrongKB := snap(otherKB, live)
	n, err := f.repo.DeleteOrphanNodeDraftSnapshots(ctx, 0, 0)
	must(t, err)
	if n < 2 {
		t.Fatalf("deleted %d", n)
	}
	var ids []int64
	must(t, f.db.Model(&domain.NodeDraftSnapshot{}).Where("id IN ?", []int64{keep, gone, wrongKB}).Pluck("id", &ids).Error)
	if len(ids) != 1 || ids[0] != keep {
		t.Fatalf("left %v, want only %d", ids, keep)
	}
}

// Restoring a published version (the release history's "restore") works like
// a snapshot restore: version checked, the replaced draft always kept, only
// the draft changes, and only releases of this node of this knowledge base.
// Unlike a snapshot, the version's emoji and summary come back too (here:
// none).
func TestIntegrationRestoreNodeDraftFromRelease(t *testing.T) {
	f := newDraftFixture(t)
	ctx := context.Background()
	d := f.doc(t, f.kb, "标题", "v0", "html", f.userA, domain.NodeStatusPublished)
	release := func(node, kb, name, content, contentType string) string {
		t.Helper()
		id := uuid.NewString()
		must(t, f.db.Create(&domain.NodeRelease{ID: id, KBID: kb, NodeID: node, Name: name, Content: content,
			Meta: domain.NodeMeta{ContentType: contentType}, CreatedAt: time.Now(), UpdatedAt: time.Now()}).Error)
		t.Cleanup(func() { f.db.Where("id = ?", id).Delete(&domain.NodeRelease{}) })
		return id
	}
	rel := release(d, f.kb, "发布标题", "# released", "md")
	other := f.doc(t, f.kb, "o", "o0", "html", f.userA, domain.NodeStatusUnreleased)
	otherRel := release(other, f.kb, "o", "o", "html")

	// the same person's recent edits: a plain save would merge, the restore
	// keeps the replaced draft anyway
	_, err := f.save(t, d, "v1", f.userA, nil)
	must(t, err)
	_, err = f.save(t, d, "v2", f.userA, nil)
	must(t, err)
	if s := f.snaps(t, d); len(s) != 1 {
		t.Fatalf("premise: %d snapshots", len(s))
	}
	restore := func(r domain.NodeDraftReleaseRestore) (*domain.NodeDraftWriteResult, error) {
		return f.repo.RestoreNodeDraftFromRelease(ctx, &r)
	}
	base := f.version(t, d)
	_, err = restore(domain.NodeDraftReleaseRestore{KBID: f.kb, NodeID: d, ReleaseID: rel, UserID: f.userA, BaseVersion: domain.NodeDraftVersion("标题", "v1", "html")})
	wantConflict(t, "stale base", err)
	if _, err := restore(domain.NodeDraftReleaseRestore{KBID: f.kb, NodeID: d, ReleaseID: rel, UserID: f.userA}); !errors.Is(err, domain.ErrNodeDraftBaseVersionRequired) {
		t.Fatalf("without base: %v", err)
	}
	if _, err := restore(domain.NodeDraftReleaseRestore{KBID: f.kb, NodeID: d, ReleaseID: otherRel, UserID: f.userA, BaseVersion: base}); !errors.Is(err, domain.ErrNodeReleaseNotFound) {
		t.Fatalf("another node's release: %v", err)
	}
	// a release of this node recorded under another knowledge base
	strayRel := release(d, newTreeKB(t, f.db), "别处", "stray", "html")
	if _, err := restore(domain.NodeDraftReleaseRestore{KBID: f.kb, NodeID: d, ReleaseID: strayRel, UserID: f.userA, BaseVersion: base}); !errors.Is(err, domain.ErrNodeReleaseNotFound) {
		t.Fatalf("a release under another knowledge base: %v", err)
	}
	if _, err := restore(domain.NodeDraftReleaseRestore{KBID: newTreeKB(t, f.db), NodeID: d, ReleaseID: rel, UserID: f.userA, BaseVersion: base}); !errors.Is(err, gorm.ErrRecordNotFound) {
		t.Fatalf("via another knowledge base: %v", err)
	}
	before := f.node(t, d)
	res, err := restore(domain.NodeDraftReleaseRestore{KBID: f.kb, NodeID: d, ReleaseID: rel, UserID: f.userA, BaseVersion: base})
	must(t, err)
	after := f.node(t, d)
	if after.Name != "发布标题" || after.Content != "# released" || after.Meta.ContentType != "md" || after.Status != domain.NodeStatusDraft ||
		after.Meta.Summary != "" || after.Meta.Emoji != "" || after.Position != before.Position || after.NavId != before.NavId || after.Permissions != before.Permissions ||
		res.Version != domain.NodeDraftVersion("发布标题", "# released", "md") {
		t.Fatalf("restored %+v (result %+v)", after, res)
	}
	s := f.snaps(t, d)
	if len(s) != 2 || s[1].Content != "v2" || s[1].Source != domain.NodeDraftSourceRestore || res.SnapshotID != s[1].ID {
		t.Fatalf("v2 not kept: %+v", s)
	}
}
