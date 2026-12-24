//go:build integration

package pg

import (
	"context"
	"strings"
	"testing"
	"time"

	"gorm.io/gorm"

	"github.com/chaitin/panda-wiki/domain"
)

// Who wrote the content of a draft record, when and how (domain.NodeDraftStamp),
// as opposed to the write that replaced it. PostgreSQL and MySQL.

// create makes a document through the repository, as the callers do.
func (f *draftFixture) create(t *testing.T, name, content, user string, source domain.NodeDraftSource) string {
	t.Helper()
	id, err := f.repo.Create(context.Background(), &domain.CreateNodeReq{KBID: f.kb, NavId: f.nav, Type: domain.NodeTypeDocument,
		Name: name, Content: content, Source: source, MaxNode: 1 << 20}, user)
	must(t, err)
	return id
}

// records lists the draft records of id, newest first, and checks that the
// detail of each says the same.
func (f *draftFixture) records(t *testing.T, id string, want int) []*domain.NodeDraftSnapshotListItem {
	t.Helper()
	list, err := f.repo.ListNodeDraftSnapshots(context.Background(), f.kb, id)
	must(t, err)
	if len(list) != want {
		t.Fatalf("%d draft records, want %d", len(list), want)
	}
	for _, s := range list {
		d, err := f.repo.GetNodeDraftSnapshot(context.Background(), f.kb, id, s.ID)
		must(t, err)
		if d.EditorID != s.EditorID || d.EditorAccount != s.EditorAccount || d.ContentSource != s.ContentSource || d.Source != s.Source ||
			(d.EditedAt == nil) != (s.EditedAt == nil) || (d.EditedAt != nil && !d.EditedAt.Equal(*s.EditedAt)) {
			t.Fatalf("detail %+v, list %+v", d.NodeDraftSnapshotListItem, s)
		}
	}
	return list
}

// wantAuthor checks who wrote s, how, and that it was between from and to.
func wantAuthor(t *testing.T, what string, s *domain.NodeDraftSnapshotListItem, account string, source domain.NodeDraftSource, from, to time.Time) {
	t.Helper()
	if s.EditorAccount != account || s.ContentSource != source {
		t.Fatalf("%s: written by %q through %q, want %q through %q", what, s.EditorAccount, s.ContentSource, account, source)
	}
	// the columns keep microseconds
	if s.EditedAt == nil || s.EditedAt.Before(from.Add(-time.Millisecond)) || s.EditedAt.After(to.Add(time.Millisecond)) {
		t.Fatalf("%s: written at %v, want between %v and %v", what, s.EditedAt, from, to)
	}
}

func TestIntegrationNodeDraftRecordAuthor(t *testing.T) {
	f := newDraftFixture(t)
	ctx := context.Background()
	gap := func() { time.Sleep(20 * time.Millisecond) }

	// new empty document, a save, then another: the record holds the first
	// save, by its writer at its time, whatever was written in between
	d := f.create(t, "d", "", f.userA, domain.NodeDraftSourceAdmin)
	gap()
	t0 := time.Now()
	_, err := f.save(t, d, "一句", f.userA, nil)
	must(t, err)
	t1 := time.Now()
	gap()
	_, err = f.repo.UpdateNodeContent(ctx, &domain.UpdateNodeReq{ID: d, KBID: f.kb, Summary: ptr("B 的摘要"), Emoji: ptr("x")}, f.userB)
	must(t, err)
	_, err = f.repo.CreateNodeReleases(ctx, f.kb, f.userB, []string{d})
	must(t, err)
	gap()
	t2 := time.Now()
	_, err = f.save(t, d, "一句 二句", f.userB, nil)
	must(t, err)
	t3 := time.Now()
	s := f.records(t, d, 1)[0]
	wantAuthor(t, "first record", s, f.accountA, domain.NodeDraftSourceAdmin, t0, t1)
	if s.OperatorAccount != f.accountB || s.Source != domain.NodeDraftSourceAdmin || s.CreatedAt.Before(t2.Add(-time.Millisecond)) {
		t.Fatalf("replaced by: %+v", s)
	}
	// a published copy does not carry it
	var releases []domain.NodeRelease
	must(t, f.db.Where("node_id = ?", d).Find(&releases).Error)
	if len(releases) != 1 || releases[0].Meta.NodeDraftStamp != (domain.NodeDraftStamp{}) || releases[0].Meta.Summary != "B 的摘要" {
		t.Fatalf("release %+v", releases)
	}

	// a restore replaces B's draft: B's record is still "admin"; the next
	// one, whose content came from the restore, says so
	gap()
	t4 := time.Now()
	_, err = f.repo.RestoreNodeDraftSnapshot(ctx, &domain.NodeDraftRestore{KBID: f.kb, NodeID: d, SnapshotID: s.ID, UserID: f.userA, BaseVersion: f.version(t, d)})
	must(t, err)
	t5 := time.Now()
	list := f.records(t, d, 2)
	wantAuthor(t, "replaced by the restore", list[0], f.accountB, domain.NodeDraftSourceAdmin, t2, t3)
	if list[0].Source != domain.NodeDraftSourceRestore || list[0].OperatorAccount != f.accountA {
		t.Fatalf("replaced by the restore: %+v", list[0])
	}
	_, err = f.repo.UpdateNodeDraft(ctx, &domain.NodeDraftWrite{KBID: f.kb, NodeID: d, UserID: f.userB, Source: domain.NodeDraftSourceMCP, BaseVersion: f.version(t, d), Content: ptr("mcp")})
	must(t, err)
	list = f.records(t, d, 3)
	wantAuthor(t, "restored content", list[0], f.accountA, domain.NodeDraftSourceRestore, t4, t5)
	wantAuthor(t, "first record later", list[2], f.accountA, domain.NodeDraftSourceAdmin, t0, t1)
	_, err = f.save(t, d, "admin after mcp", f.userA, nil)
	must(t, err)
	list = f.records(t, d, 4)
	wantAuthor(t, "mcp content", list[0], f.accountB, domain.NodeDraftSourceMCP, t5, time.Now())

	// merged saves (same person): the record has the time of the last one
	_, err = f.save(t, d, "still A", f.userA, nil)
	must(t, err)
	gap()
	t6 := time.Now()
	_, err = f.save(t, d, "still A, later", f.userA, nil)
	must(t, err)
	t7 := time.Now()
	_, err = f.save(t, d, "B", f.userB, nil)
	must(t, err)
	wantAuthor(t, "merged saves", f.records(t, d, 5)[0], f.accountA, domain.NodeDraftSourceAdmin, t6, t7)

	// all records expired: the author of the draft is still known, its source
	// too; a conflict names the same person and time
	must(t, f.db.Where("node_id = ?", d).Delete(&domain.NodeDraftSnapshot{}).Error)
	_, err = f.repo.UpdateNodeContent(ctx, &domain.UpdateNodeReq{ID: d, KBID: f.kb, Summary: ptr("A 的摘要")}, f.userA)
	must(t, err)
	stale := "stale"
	_, err = f.save(t, d, "x", f.userA, &stale)
	c := conflictOf(t, "stale save", err).Conflict
	if c.EditorAccount != f.accountB || c.UpdatedAt.Before(t7.Add(-time.Millisecond)) || !c.UpdatedAt.Before(f.node(t, d).UpdatedAt) {
		t.Fatalf("conflict %+v", c)
	}
	if c2, err := f.repo.GetNodeDraftConflict(ctx, f.kb, d); err != nil || c2.EditorID != c.EditorID || c2.EditorAccount != c.EditorAccount ||
		c2.CurrentVersion != c.CurrentVersion || !c2.UpdatedAt.Equal(c.UpdatedAt) {
		t.Fatalf("GetNodeDraftConflict %+v (%v), want %+v", c2, err, c)
	}
	_, err = f.save(t, d, "after expiry", f.userA, nil)
	must(t, err)
	wantAuthor(t, "after expiry", f.records(t, d, 1)[0], f.accountB, domain.NodeDraftSourceAdmin, t7, time.Now())

	// created with a body: by MCP, by an import, and by a caller that does
	// not say how (then the source is not shown)
	for _, source := range []domain.NodeDraftSource{domain.NodeDraftSourceMCP, domain.NodeDraftSourceImport, ""} {
		from := time.Now()
		id := f.create(t, "n", "body", f.userB, source)
		to := time.Now()
		_, err = f.save(t, id, "body 2", f.userA, nil)
		must(t, err)
		wantAuthor(t, "created: "+string(source), f.records(t, id, 1)[0], f.accountB, source, from, to)
	}
}

// Drafts written before there was a stamp, or by a version without it (a
// rollback, replicas during an upgrade): what is not recorded is not
// guessed from the document's last write of any kind.
func TestIntegrationNodeDraftRecordOldData(t *testing.T) {
	f := newDraftFixture(t)
	ctx := context.Background()

	// no record, no stamp
	d := f.doc(t, f.kb, "d", "old", "html", f.userA, domain.NodeStatusUnreleased)
	_, err := f.save(t, d, "new", f.userB, nil)
	must(t, err)
	s := f.records(t, d, 1)[0]
	if s.EditorID != "" || s.EditorAccount != "" || s.EditedAt != nil || s.ContentSource != "" || s.OperatorAccount != f.accountB {
		t.Fatalf("old data: %+v", s)
	}
	// ... from here on it is recorded
	_, err = f.save(t, d, "newer", f.userA, nil)
	must(t, err)
	wantAuthor(t, "next record", f.records(t, d, 2)[0], f.accountB, domain.NodeDraftSourceAdmin, s.CreatedAt, time.Now())

	// a version without stamps replaced the draft: it left a record of who,
	// and the old stamp stays in meta but is about another draft
	must(t, f.db.Create(&domain.NodeDraftSnapshot{KBID: f.kb, NodeID: d, Name: "d", Content: "newer", Version: f.version(t, d), EditorID: f.userA,
		Source: domain.NodeDraftSourceMCP, OperatorID: f.userB, CreatedAt: time.Now()}).Error)
	must(t, f.db.Model(&domain.Node{}).Where("id = ?", d).Update("content", "by the old version").Error)
	if f.node(t, d).Meta.EditorID != f.userA {
		t.Fatal("premise: the stamp still names A")
	}
	_, err = f.save(t, d, "newest", f.userA, nil)
	must(t, err)
	if s := f.records(t, d, 4)[0]; s.EditorAccount != f.accountB || s.ContentSource != domain.NodeDraftSourceMCP || s.EditedAt != nil {
		t.Fatalf("after the old version: %+v", s)
	}

	// a document without meta at all gets a stamp too
	n := f.doc(t, f.kb, "n", "old", "", f.userA, domain.NodeStatusUnreleased)
	must(t, f.db.Exec("UPDATE nodes SET meta = NULL WHERE id = ?", n).Error)
	_, err = f.save(t, n, "a", f.userA, nil)
	must(t, err)
	_, err = f.repo.UpdateNodeDraft(ctx, &domain.NodeDraftWrite{KBID: f.kb, NodeID: n, UserID: f.userB, Source: domain.NodeDraftSourceMCP, BaseVersion: f.version(t, n), Content: ptr("b")})
	must(t, err)
	wantAuthor(t, "no meta", f.records(t, n, 2)[0], f.accountA, domain.NodeDraftSourceAdmin, s.CreatedAt, time.Now())
	if !strings.HasPrefix(f.node(t, n).Meta.EditedAt, time.Now().UTC().Format("2006-")) {
		t.Fatalf("meta %+v", f.node(t, n).Meta)
	}
}

// oldRecord is a record as left by a version without stamps: its editor is
// the operator of the record before it, its time that of the document's last
// write of any kind.
func (f *draftFixture) oldRecord(t *testing.T, id, editor, operator, content string, at time.Time) {
	t.Helper()
	must(t, f.db.Create(&domain.NodeDraftSnapshot{KBID: f.kb, NodeID: id, Name: "d", Content: content, Version: domain.NodeDraftVersion("d", content, "md"),
		EditorID: editor, EditedAt: &at, Source: domain.NodeDraftSourceAdmin, OperatorID: operator, CreatedAt: at.Add(time.Second)}).Error)
}

// The time in a record of a version without stamps may be that of a publish
// or a summary: it is never given as the time the content was saved.
func TestIntegrationNodeDraftRecordOldTime(t *testing.T) {
	f := newDraftFixture(t)
	d := f.doc(t, f.kb, "d", "v3", "md", f.userB, domain.NodeStatusDraft)
	at := time.Now().Add(-time.Hour).Truncate(time.Millisecond)
	f.oldRecord(t, d, "", f.userA, "v1", at)
	f.oldRecord(t, d, f.userA, f.userB, "v2", at.Add(time.Minute))
	wantOld := func(what string, s *domain.NodeDraftSnapshotListItem, editor string, before time.Time) {
		t.Helper()
		if s.EditorID != editor || s.EditedAt != nil {
			t.Fatalf("%s: editor %s, saved at %v, want %s and no time", what, s.EditorID, s.EditedAt, editor)
		}
		// the column has no time zone on PostgreSQL
		if s.EditedBefore == nil || s.EditedBefore.Format(time.TimeOnly) != before.In(s.EditedBefore.Location()).Format(time.TimeOnly) {
			t.Fatalf("%s: saved before %v, want %v", what, s.EditedBefore, before)
		}
	}
	list := f.records(t, d, 2)
	wantOld("first", list[1], "", at)
	wantOld("second", list[0], f.userA, at.Add(time.Minute))

	// records of this version have exact times; the old ones stay as they are
	save := func(content, user string) (from, to time.Time) {
		t.Helper()
		from = time.Now()
		_, err := f.save(t, d, content, user, nil)
		must(t, err)
		return from, time.Now()
	}
	from, to := save("v4", f.userA)
	save("v5", f.userB)
	list = f.records(t, d, 4)
	wantAuthor(t, "v4", list[0], f.accountA, domain.NodeDraftSourceAdmin, from, to)
	if s := list[1]; s.EditorID != f.userB || s.EditedAt != nil || s.EditedBefore != nil {
		t.Fatalf("v3, written by the old version: %+v", s)
	}
	wantOld("second, later", list[2], f.userA, at.Add(time.Minute))

	// rolled back: records of the old version among ours
	at = time.Now().Add(time.Second).Truncate(time.Millisecond)
	f.oldRecord(t, d, f.userB, f.userA, "v5", at)
	must(t, f.db.Model(&domain.Node{}).Where("id = ?", d).Update("content", "v6").Error)
	list = f.records(t, d, 5)
	wantOld("rolled back", list[0], f.userB, at)
	wantAuthor(t, "v4 after the roll back", list[1], f.accountA, domain.NodeDraftSourceAdmin, from, to)
	save("v7", f.userB)
	from, to = save("v8", f.userA)
	save("v9", f.userB)
	list = f.records(t, d, 8)
	wantAuthor(t, "v8", list[0], f.accountA, domain.NodeDraftSourceAdmin, from, to)
	wantOld("rolled back, later", list[3], f.userB, at)
}

// The document list says when each document was last changed, also before it
// is published for the first time (it used to say when it was created).
func TestIntegrationNodeListLastEdited(t *testing.T) {
	f := newDraftFixture(t)
	ctx := context.Background()
	// as listed, in both lists; at is only compared with other values of it
	at := func(id string) time.Time {
		t.Helper()
		all, err := f.repo.GetList(ctx, &domain.GetNodeListReq{KBID: f.kb})
		must(t, err)
		byStatus, err := f.repo.GetNodeListByStatus(ctx, f.kb, "", "")
		must(t, err)
		var got []time.Time
		for _, n := range append(all, byStatus...) {
			if n.ID == id {
				got = append(got, n.UpdatedAt)
			}
		}
		if len(got) != 2 || !got[0].Equal(got[1]) {
			t.Fatalf("%s: listed at %v", id, got)
		}
		return got[0]
	}
	d := f.create(t, "文档", "v1", f.userA, domain.NodeDraftSourceAdmin)
	last := at(d)
	later := func(what string, write func() error) {
		t.Helper()
		time.Sleep(20 * time.Millisecond)
		must(t, write())
		now := at(d)
		if gone := now.Sub(last); gone < 20*time.Millisecond || gone > time.Minute {
			t.Errorf("%s: listed at %v, %v after the change before", what, now, gone)
		}
		last = now
	}
	same := func(what string, write func() error) {
		t.Helper()
		time.Sleep(20 * time.Millisecond)
		must(t, write())
		if now := at(d); !now.Equal(last) {
			t.Errorf("%s: listed at %v, want %v", what, now, last)
		}
	}
	update := func(req domain.UpdateNodeReq) func() error {
		return func() error {
			req.ID, req.KBID = d, f.kb
			_, err := f.repo.UpdateNodeContent(ctx, &req, f.userA)
			return err
		}
	}
	draft := func(content string) func() error {
		return func() error {
			_, err := f.repo.UpdateNodeDraft(ctx, &domain.NodeDraftWrite{KBID: f.kb, NodeID: d, Content: &content, UserID: f.userA, Source: domain.NodeDraftSourceMCP, BaseVersion: f.version(t, d)})
			return err
		}
	}
	later("never published, saved", update(domain.UpdateNodeReq{Content: ptr("v2")}))
	if n := f.node(t, d); n.Status != domain.NodeStatusUnreleased {
		t.Fatalf("status %d of a document that was never published", n.Status)
	}
	later("never published, renamed", update(domain.UpdateNodeReq{Name: ptr("改名")}))
	later("never published, icon", update(domain.UpdateNodeReq{Emoji: ptr("x")}))
	later("never published, MCP", draft("v3"))
	same("saved without a change", update(domain.UpdateNodeReq{Content: ptr("v3")}))
	same("published", func() error {
		_, err := f.repo.CreateNodeReleases(ctx, f.kb, f.userA, []string{d})
		return err
	})
	t.Cleanup(func() { f.db.Where("node_id = ?", d).Delete(&domain.NodeRelease{}) })
	later("published, saved", update(domain.UpdateNodeReq{Content: ptr("v4")}))
	if n := f.node(t, d); n.Status != domain.NodeStatusDraft {
		t.Fatalf("status %d of a published document after a save", n.Status)
	}
	later("published, MCP", draft("v5"))

	// saved before edit_time was written: only the draft stamp knows, and it is
	// listed as it is there (edit_time is taken later in the same write, as
	// much as the database needs in between)
	want := f.node(t, d).Meta.EditedTime()
	if want == nil {
		t.Fatal("the last write left no stamp")
	}
	must(t, f.db.Model(&domain.Node{}).Where("id = ?", d).Update("edit_time", gorm.Expr("created_at")).Error)
	// the column has no time zone on PostgreSQL: the same clock reading
	const clock = "2006-01-02 15:04:05.999999999"
	if got := at(d).Format(clock); got != want.Format(clock) {
		t.Errorf("saved by an older version: listed at %s, want %s", got, want.Format(clock))
	}
}
