//go:build integration

package pg

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"

	"github.com/chaitin/panda-wiki/config"
	"github.com/chaitin/panda-wiki/consts"
	"github.com/chaitin/panda-wiki/domain"
)

// The release history (list and detail of a document's published versions)
// and restoring a version into the draft, on PostgreSQL and MySQL (see
// all_repos_integration_test.go for how to run).

// release stores a published version of node in kb at the given time.
func (f *draftFixture) release(t *testing.T, kb, node, name, content string, meta domain.NodeMeta, editor, publisher string, at time.Time) string {
	t.Helper()
	id := uuid.NewString()
	must(t, f.db.Create(&domain.NodeRelease{ID: id, KBID: kb, NodeID: node, DocID: "doc-" + id, Type: domain.NodeTypeDocument,
		Name: name, Content: content, Meta: meta, EditorId: editor, PublisherId: publisher, CreatedAt: at, UpdatedAt: at}).Error)
	t.Cleanup(func() { f.db.Where("id = ?", id).Delete(&domain.NodeRelease{}) })
	return id
}

// kbRelease stores a knowledge base release containing the given versions.
func (f *draftFixture) kbRelease(t *testing.T, kb, tag, message string, at time.Time, versions map[string]string) string {
	t.Helper()
	id := uuid.NewString()
	must(t, f.db.Create(&domain.KBRelease{ID: id, KBID: kb, Tag: tag, Message: message, CreatedAt: at}).Error)
	for nodeID, versionID := range versions {
		must(t, f.db.Create(&domain.KBReleaseNodeRelease{ID: uuid.NewString(), KBID: kb, ReleaseID: id, NodeID: nodeID,
			NodeReleaseID: versionID, CreatedAt: at}).Error)
	}
	t.Cleanup(func() {
		f.db.Where("release_id = ?", id).Delete(&domain.KBReleaseNodeRelease{})
		f.db.Where("id = ?", id).Delete(&domain.KBRelease{})
	})
	return id
}

func TestIntegrationNodeReleaseHistory(t *testing.T) {
	f := newDraftFixture(t)
	ctx := context.Background()
	d := f.doc(t, f.kb, "标题", "draft", "html", f.userA, domain.NodeStatusDraft)
	other := f.doc(t, f.kb, "别的文档", "x", "html", f.userA, domain.NodeStatusPublished)
	t0 := time.Now().Add(-time.Hour).Truncate(time.Second)
	meta := func(emoji, summary, ct string) domain.NodeMeta {
		return domain.NodeMeta{Emoji: emoji, Summary: summary, ContentType: ct}
	}

	r1 := f.release(t, f.kb, d, "第一版", "<p>1</p>", meta("1️⃣", "摘要一", "html"), f.userA, f.userB, t0)
	// two versions published at the same instant: the larger id is newer
	// (the order that decides the live version)
	r2 := f.release(t, f.kb, d, "第二版", "<p>2</p>", meta("2️⃣", "摘要二", "html"), f.userA, f.userB, t0.Add(time.Second))
	r3 := f.release(t, f.kb, d, "第三版", "# 3", meta("3️⃣", "摘要三", "md"), f.userB, f.userA, t0.Add(time.Second))
	r4 := f.release(t, f.kb, d, "第四版", "<p>4</p>", meta("4️⃣", "", "html"), "", "gone-user", t0.Add(2*time.Second))
	tied := []string{r2, r3}
	if tied[0] < tied[1] {
		tied[0], tied[1] = tied[1], tied[0]
	}
	otherVersion := f.release(t, f.kb, other, "别的文档", "<p>o</p>", meta("", "", "html"), f.userA, f.userA, t0)
	// a version of d recorded under another knowledge base
	otherKB := newTreeKB(t, f.db)
	stray := f.release(t, otherKB, d, "别处", "<p>s</p>", meta("", "", "html"), f.userA, f.userA, t0.Add(3*time.Second))

	// knowledge base releases: r1 first went out with "v1" (and stayed in
	// "v1.1"); r2 was never in a release; r3 and r4 each in one
	f.kbRelease(t, f.kb, "v1", "第一次发布", t0.Add(500*time.Millisecond), map[string]string{d: r1, other: otherVersion})
	f.kbRelease(t, f.kb, "v1.1", "只改了别的文档", t0.Add(700*time.Millisecond), map[string]string{d: r1, other: otherVersion})
	kr3 := f.kbRelease(t, f.kb, "v2", "第三版上线", t0.Add(1500*time.Millisecond), map[string]string{d: r3, other: otherVersion})
	f.kbRelease(t, f.kb, "v3", "", t0.Add(2500*time.Millisecond), map[string]string{d: r4, other: otherVersion})
	// a release of the other knowledge base that names r1 is not ours
	f.kbRelease(t, otherKB, "别处的发布", "", t0.Add(100*time.Millisecond), map[string]string{d: r1})

	list, err := f.repo.ListNodeReleases(ctx, f.kb, d)
	must(t, err)
	gotIDs := make([]string, len(list))
	for i, it := range list {
		gotIDs[i] = it.ID
	}
	if want := []string{r4, tied[0], tied[1], r1}; strings.Join(gotIDs, ",") != strings.Join(want, ",") {
		t.Fatalf("order %v, want %v", gotIDs, want)
	}
	byID := map[string]*domain.NodeReleaseListItem{}
	for _, it := range list {
		byID[it.ID] = it
	}
	if it := byID[r1]; it.ReleaseName != "v1" || it.ReleaseMessage != "第一次发布" || it.Name != "第一版" || it.Meta.Emoji != "1️⃣" ||
		it.Meta.Summary != "摘要一" || it.Meta.ContentType != "html" || it.EditorAccount != f.accountA || it.PublisherAccount != f.accountB ||
		it.CreatorID != f.userA || it.CreatorAccount != f.accountA || it.UpdatedAt.IsZero() || it.NodeID != d {
		t.Errorf("r1 %+v", it)
	}
	if it := byID[r2]; it.ReleaseID != "" || it.ReleaseName != "" || it.ReleaseMessage != "" {
		t.Errorf("r2 was never in a release: %+v", it)
	}
	if it := byID[r3]; it.ReleaseID != kr3 || it.ReleaseName != "v2" || it.Meta.ContentType != "md" || it.EditorAccount != f.accountB {
		t.Errorf("r3 %+v", it)
	}
	if it := byID[r4]; it.ReleaseName != "v3" || it.EditorID != "" || it.EditorAccount != "" || it.PublisherID != "gone-user" || it.PublisherAccount != "" {
		t.Errorf("r4 (no editor, publisher account gone) %+v", it)
	}
	raw, _ := json.Marshal(list)
	if strings.Contains(string(raw), `"content"`) || strings.Contains(string(raw), "<p>1</p>") {
		t.Fatalf("the list carries bodies: %s", raw)
	}

	// detail: the body, only of this node of this knowledge base
	got, err := f.repo.GetNodeRelease(ctx, f.kb, d, r3)
	must(t, err)
	if got.Content != "# 3" || got.Name != "第三版" || got.Meta.ContentType != "md" || got.ReleaseName != "v2" || got.PublisherAccount != f.accountA {
		t.Errorf("detail %+v", got)
	}
	for name, c := range map[string]struct{ kb, node, id string }{
		"another node's version":              {f.kb, d, otherVersion},
		"a version under another kb":          {f.kb, d, stray},
		"via another kb":                      {otherKB, d, stray},
		"this node's version via another kb":  {otherKB, d, r1},
		"the node through the wrong document": {f.kb, other, r1},
		"no such version":                     {f.kb, d, uuid.NewString()},
	} {
		if _, err := f.repo.GetNodeRelease(ctx, c.kb, c.node, c.id); !errors.Is(err, domain.ErrNodeReleaseNotFound) {
			t.Errorf("%s: %v", name, err)
		}
	}
	if _, err := f.repo.ListNodeReleases(ctx, otherKB, d); !errors.Is(err, gorm.ErrRecordNotFound) {
		t.Errorf("list via another kb: %v", err)
	}

	// a deleted document: its versions move to the backup and are gone here,
	// even a version left behind under its id
	gone := f.doc(t, f.kb, "要删除的", "x", "html", f.userA, domain.NodeStatusPublished)
	goneVersion := f.release(t, f.kb, gone, "要删除的", "<p>g</p>", meta("", "", "html"), f.userA, f.userA, t0)
	_, err = f.repo.Delete(ctx, f.kb, []string{gone})
	must(t, err)
	t.Cleanup(func() { f.db.Where("node_id = ?", gone).Delete(&domain.NodeReleaseBackup{}) })
	if _, err := f.repo.ListNodeReleases(ctx, f.kb, gone); !errors.Is(err, gorm.ErrRecordNotFound) {
		t.Errorf("list of a deleted document: %v", err)
	}
	leftover := f.release(t, f.kb, gone, "残留", "<p>l</p>", meta("", "", "html"), f.userA, f.userA, t0)
	for _, id := range []string{goneVersion, leftover} {
		if _, err := f.repo.GetNodeRelease(ctx, f.kb, gone, id); !errors.Is(err, domain.ErrNodeReleaseNotFound) {
			t.Errorf("detail of a deleted document's version %s: %v", id, err)
		}
	}

	// the list shows the stored publish time
	var stored domain.NodeRelease
	must(t, f.db.Where("id = ?", r1).First(&stored).Error)
	if !byID[r1].UpdatedAt.Equal(stored.UpdatedAt) {
		t.Fatalf("r1 listed at %v, stored %v", byID[r1].UpdatedAt, stored.UpdatedAt)
	}
}

// The list stops at the newest domain.NodeReleaseListLimit versions.
func TestIntegrationNodeReleaseHistoryLimit(t *testing.T) {
	f := newDraftFixture(t)
	ctx := context.Background()
	d := f.doc(t, f.kb, "常改的文档", "x", "html", f.userA, domain.NodeStatusPublished)
	t0 := time.Now().Add(-time.Hour).Truncate(time.Second)
	n := domain.NodeReleaseListLimit + 5
	rows := make([]*domain.NodeRelease, n)
	for i := range rows {
		at := t0.Add(time.Duration(i) * time.Second)
		rows[i] = &domain.NodeRelease{ID: uuid.NewString(), KBID: f.kb, NodeID: d, DocID: fmt.Sprintf("doc-%d", i), Type: domain.NodeTypeDocument,
			Name: fmt.Sprintf("版本 %d", i), Content: strings.Repeat("正文", 100), Meta: domain.NodeMeta{ContentType: "html"}, CreatedAt: at, UpdatedAt: at}
	}
	must(t, f.db.CreateInBatches(rows, 50).Error)
	t.Cleanup(func() { f.db.Where("node_id = ?", d).Delete(&domain.NodeRelease{}) })

	list, err := f.repo.ListNodeReleases(ctx, f.kb, d)
	must(t, err)
	if len(list) != domain.NodeReleaseListLimit || list[0].ID != rows[n-1].ID || list[len(list)-1].ID != rows[5].ID {
		t.Fatalf("got %d versions, first %s, last %s", len(list), list[0].Name, list[len(list)-1].Name)
	}
}

// Versions published at the same instant are listed larger id first, the
// order that decides the live version. The ids are inserted middle,
// smallest, largest: neither the insertion order nor its reverse (what a
// plan without the id tiebreak tends to return) is the id order.
func TestIntegrationNodeReleaseHistorySameTime(t *testing.T) {
	f := newDraftFixture(t)
	ctx := context.Background()
	d := f.doc(t, f.kb, "同时发布", "x", "html", f.userA, domain.NodeStatusPublished)
	at := time.Now().Add(-time.Hour).Truncate(time.Second)
	ids := []string{uuid.NewString(), uuid.NewString(), uuid.NewString()}
	sort.Strings(ids)
	for _, id := range []string{ids[1], ids[0], ids[2]} {
		must(t, f.db.Create(&domain.NodeRelease{ID: id, KBID: f.kb, NodeID: d, DocID: "doc-" + id, Type: domain.NodeTypeDocument,
			Name: id, Content: "<p>x</p>", Meta: domain.NodeMeta{ContentType: "html"}, CreatedAt: at, UpdatedAt: at}).Error)
	}
	t.Cleanup(func() { f.db.Where("node_id = ?", d).Delete(&domain.NodeRelease{}) })

	list, err := f.repo.ListNodeReleases(ctx, f.kb, d)
	must(t, err)
	got := make([]string, len(list))
	for i, it := range list {
		got[i] = it.ID
	}
	if want := []string{ids[2], ids[1], ids[0]}; strings.Join(got, ",") != strings.Join(want, ",") {
		t.Fatalf("order %v, want %v", got, want)
	}
}

// Restoring a published version: the whole version (title, body, content
// type, emoji, summary) goes into the draft; position, nav, parent and
// permissions stay; the version itself, and which version is live, do not
// change; publishing again makes the restored content live.
func TestIntegrationNodeReleaseRestoreFlow(t *testing.T) {
	f := newDraftFixture(t)
	ctx := context.Background()
	kbRepo := NewKnowledgeBaseRepository(f.db, &config.Config{}, f.repo.logger, nil)
	parent := f.doc(t, f.kb, "目录", "", "", f.userA, domain.NodeStatusPublished)
	must(t, f.db.Model(&domain.Node{}).Where("id = ?", parent).Update("type", domain.NodeTypeFolder).Error)
	d := f.doc(t, f.kb, "原标题", "<p>原文</p>", "html", f.userA, domain.NodeStatusUnreleased)
	must(t, f.db.Model(&domain.Node{}).Where("id = ?", d).Update("parent_id", parent).Error)
	t.Cleanup(func() {
		f.db.Where("kb_id = ?", f.kb).Delete(&domain.KBReleaseNodeRelease{})
		f.db.Where("kb_id = ?", f.kb).Delete(&domain.KBRelease{})
		f.db.Where("kb_id = ?", f.kb).Delete(&domain.NavRelease{})
		f.db.Where("kb_id = ?", f.kb).Delete(&domain.NodeRelease{})
	})
	publish := func(tag string) string {
		t.Helper()
		ids, err := f.repo.CreateNodeReleases(ctx, f.kb, f.userB, []string{d})
		must(t, err)
		must(t, kbRepo.CreateKBRelease(ctx, &domain.KBRelease{ID: uuid.NewString(), KBID: f.kb, Tag: tag, PublisherId: f.userB, CreatedAt: time.Now()}))
		return ids[0]
	}
	live := func() string {
		t.Helper()
		n, err := f.repo.GetNodeReleaseDetailByKBIDAndID(ctx, f.kb, d)
		must(t, err)
		return n.Name + "|" + n.Content + "|" + n.Meta.Emoji + "|" + n.Meta.Summary
	}
	storedRelease := func(id string) domain.NodeRelease {
		t.Helper()
		var nr domain.NodeRelease
		must(t, f.db.Where("id = ?", id).First(&nr).Error)
		return nr
	}

	// published as v1, then edited (title, body, emoji, summary)
	v1 := publish("v1")
	v1Before := storedRelease(v1)
	time.Sleep(10 * time.Millisecond)
	base := f.version(t, d)
	_, err := f.repo.UpdateNodeContent(ctx, &domain.UpdateNodeReq{ID: d, KBID: f.kb, Name: ptr("新标题"), Content: ptr("<p>改过</p>"),
		Emoji: ptr("✏️"), Summary: ptr("新摘要"), BaseVersion: &base}, f.userA)
	must(t, err)
	v2 := publish("v2")
	if live() != "新标题|<p>改过</p>|✏️|新摘要" {
		t.Fatalf("live after v2: %s", live())
	}
	// a draft edit on top, then the permissions changed after v1
	base = f.version(t, d)
	_, err = f.repo.UpdateNodeContent(ctx, &domain.UpdateNodeReq{ID: d, KBID: f.kb, Content: ptr("<p>没发布的草稿</p>"), BaseVersion: &base}, f.userB)
	must(t, err)
	perms := domain.NodePermissions{Answerable: consts.NodeAccessPermClosed, Visitable: consts.NodeAccessPermPartial, Visible: consts.NodeAccessPermOpen}
	must(t, f.db.Model(&domain.Node{}).Where("id = ?", d).Update("permissions", perms).Error)
	before := f.node(t, d)
	snapsBefore := len(f.snaps(t, d))

	// a stale base: refused, nothing changes
	_, err = f.repo.RestoreNodeDraftFromRelease(ctx, &domain.NodeDraftReleaseRestore{KBID: f.kb, NodeID: d, ReleaseID: v1, UserID: f.userA,
		BaseVersion: domain.NodeDraftVersion("新标题", "<p>改过</p>", "html")})
	wantConflict(t, "stale base", err)
	if n := f.node(t, d); n.Content != before.Content || n.Name != before.Name || n.Meta != before.Meta || !n.UpdatedAt.Equal(before.UpdatedAt) {
		t.Fatalf("refused restore changed the draft: %+v", n)
	}

	res, err := f.repo.RestoreNodeDraftFromRelease(ctx, &domain.NodeDraftReleaseRestore{KBID: f.kb, NodeID: d, ReleaseID: v1, UserID: f.userA,
		BaseVersion: f.version(t, d)})
	must(t, err)
	n := f.node(t, d)
	if n.Name != "原标题" || n.Content != "<p>原文</p>" || n.Meta.ContentType != "html" || n.Meta.Emoji != "📄" || n.Meta.Summary != "摘要" {
		t.Errorf("restored draft %+v", n)
	}
	if n.Status != domain.NodeStatusDraft || n.EditorId != f.userA || !n.EditTime.After(before.EditTime) || res.Version != domain.NodeDraftVersion("原标题", "<p>原文</p>", "html") {
		t.Errorf("draft state after restore: status %d editor %s edit_time %v (result %+v)", n.Status, n.EditorId, n.EditTime, res)
	}
	if n.ParentID != parent || n.Position != before.Position || n.NavId != before.NavId || n.Permissions != perms || n.Type != before.Type {
		t.Errorf("place or permissions changed: %+v", n)
	}
	// the replaced (unpublished) draft was kept
	s := f.snaps(t, d)
	if len(s) != snapsBefore+1 || s[len(s)-1].Content != "<p>没发布的草稿</p>" || s[len(s)-1].Source != domain.NodeDraftSourceRestore || res.SnapshotID != s[len(s)-1].ID {
		t.Errorf("replaced draft not kept: %d -> %d snapshots, result %+v", snapsBefore, len(s), res)
	}
	// the versions are untouched, v2 is still the live one
	if got := storedRelease(v1); !got.UpdatedAt.Equal(v1Before.UpdatedAt) || got.Content != v1Before.Content || got.Name != v1Before.Name || got.Meta != v1Before.Meta {
		t.Errorf("v1 changed: %+v", got)
	}
	if latest, err := f.repo.IsLatestNodeRelease(ctx, d, v2); err != nil || !latest {
		t.Errorf("v2 no longer the latest version: %v %v", latest, err)
	}
	if live() != "新标题|<p>改过</p>|✏️|新摘要" {
		t.Fatalf("restoring changed the live version: %s", live())
	}

	// published again: the restored content goes live as a new version
	v3 := publish("v3")
	if live() != "原标题|<p>原文</p>|📄|摘要" {
		t.Fatalf("live after publishing the restore: %s", live())
	}
	list, err := f.repo.ListNodeReleases(ctx, f.kb, d)
	must(t, err)
	if len(list) != 3 || list[0].ID != v3 || list[0].ReleaseName != "v3" || list[1].ID != v2 || list[2].ID != v1 || list[2].ReleaseName != "v1" {
		t.Errorf("history after publishing the restore: %+v", list)
	}
}

// Restoring a version that differs from the draft only in emoji or summary
// still writes them (and marks the draft changed), and is checked against
// the base version like any restore.
func TestIntegrationNodeReleaseRestoreMetaOnly(t *testing.T) {
	f := newDraftFixture(t)
	ctx := context.Background()
	d := f.doc(t, f.kb, "标题", "<p>正文</p>", "html", f.userA, domain.NodeStatusPublished)
	rel := f.release(t, f.kb, d, "标题", "<p>正文</p>", domain.NodeMeta{Emoji: "🌟", Summary: "发布时的摘要", ContentType: "html"},
		f.userA, f.userA, time.Now().Add(-time.Minute).Truncate(time.Second))
	base := f.version(t, d)

	_, err := f.repo.RestoreNodeDraftFromRelease(ctx, &domain.NodeDraftReleaseRestore{KBID: f.kb, NodeID: d, ReleaseID: rel, UserID: f.userB,
		BaseVersion: domain.NodeDraftVersion("标题", "<p>别的</p>", "html")})
	wantConflict(t, "stale base, emoji and summary differ", err)
	if n := f.node(t, d); n.Meta.Emoji != "📄" || n.Meta.Summary != "摘要" || n.Status != domain.NodeStatusPublished {
		t.Fatalf("refused restore changed the draft: %+v", n)
	}

	res, err := f.repo.RestoreNodeDraftFromRelease(ctx, &domain.NodeDraftReleaseRestore{KBID: f.kb, NodeID: d, ReleaseID: rel, UserID: f.userB, BaseVersion: base})
	must(t, err)
	n := f.node(t, d)
	if n.Meta.Emoji != "🌟" || n.Meta.Summary != "发布时的摘要" || n.Meta.ContentType != "html" || n.Status != domain.NodeStatusDraft || n.EditorId != f.userB {
		t.Fatalf("meta-only restore: %+v", n)
	}
	if res.Changed || res.Version != base || res.SnapshotID != 0 {
		t.Fatalf("result %+v", res)
	}
	// again: nothing left to change, nothing written
	updated := n.UpdatedAt
	_, err = f.repo.RestoreNodeDraftFromRelease(ctx, &domain.NodeDraftReleaseRestore{KBID: f.kb, NodeID: d, ReleaseID: rel, UserID: f.userA, BaseVersion: base})
	must(t, err)
	if n := f.node(t, d); !n.UpdatedAt.Equal(updated) || n.EditorId != f.userB {
		t.Fatalf("an identical restore wrote the node: %+v", n)
	}
}

// A version or snapshot stored before content types were ("") is HTML: it
// comes back as HTML even into a document that is Markdown now, so the body
// is never read in the other format. A draft that is "" itself stays "".
func TestIntegrationNodeReleaseRestoreLegacyType(t *testing.T) {
	f := newDraftFixture(t)
	ctx := context.Background()
	at := time.Now().Add(-time.Minute).Truncate(time.Second)
	legacy := domain.NodeMeta{Emoji: "📄", Summary: "摘要"}

	// a published version without a type, into a Markdown document
	md := f.doc(t, f.kb, "标题", "# now markdown", "md", f.userA, domain.NodeStatusPublished)
	rel := f.release(t, f.kb, md, "标题", "<p>legacy <b>html</b></p>", legacy, f.userA, f.userA, at)
	res, err := f.repo.RestoreNodeDraftFromRelease(ctx, &domain.NodeDraftReleaseRestore{KBID: f.kb, NodeID: md, ReleaseID: rel, UserID: f.userA,
		BaseVersion: f.version(t, md)})
	must(t, err)
	if n := f.node(t, md); n.Content != "<p>legacy <b>html</b></p>" || n.Meta.ContentType != domain.ContentTypeHTML {
		t.Fatalf("legacy version into a Markdown document: type %q body %q", n.Meta.ContentType, n.Content)
	}
	if s := f.snaps(t, md); len(s) != 1 || s[0].Content != "# now markdown" || s[0].ContentType != "md" || res.SnapshotID != s[0].ID {
		t.Errorf("replaced Markdown draft not kept with its type: %+v, result %+v", s, res)
	}

	// a draft snapshot without a type, into a Markdown document
	md2 := f.doc(t, f.kb, "标题", "# md", "md", f.userA, domain.NodeStatusPublished)
	snap := &domain.NodeDraftSnapshot{KBID: f.kb, NodeID: md2, Name: "旧标题", Content: "<p>旧</p>", ContentSize: int64(len("<p>旧</p>")),
		Version: domain.NodeDraftVersion("旧标题", "<p>旧</p>", ""), Source: domain.NodeDraftSourceAdmin, OperatorID: f.userA, CreatedAt: at}
	must(t, f.db.Create(snap).Error)
	_, err = f.repo.RestoreNodeDraftSnapshot(ctx, &domain.NodeDraftRestore{KBID: f.kb, NodeID: md2, SnapshotID: snap.ID, UserID: f.userA,
		BaseVersion: f.version(t, md2)})
	must(t, err)
	if n := f.node(t, md2); n.Content != "<p>旧</p>" || n.Meta.ContentType != domain.ContentTypeHTML {
		t.Fatalf("legacy snapshot into a Markdown document: type %q body %q", n.Meta.ContentType, n.Content)
	}

	// into a document without a type: it stays without one
	old := f.doc(t, f.kb, "标题", "<p>a</p>", "", f.userA, domain.NodeStatusPublished)
	rel = f.release(t, f.kb, old, "标题", "<p>b</p>", legacy, f.userA, f.userA, at)
	_, err = f.repo.RestoreNodeDraftFromRelease(ctx, &domain.NodeDraftReleaseRestore{KBID: f.kb, NodeID: old, ReleaseID: rel, UserID: f.userA,
		BaseVersion: f.version(t, old)})
	must(t, err)
	if n := f.node(t, old); n.Content != "<p>b</p>" || n.Meta.ContentType != "" {
		t.Fatalf("legacy version into a legacy document: type %q body %q", n.Meta.ContentType, n.Content)
	}

	// into an HTML document with the same title and body: nothing to write
	html := f.doc(t, f.kb, "标题", "<p>c</p>", "html", f.userA, domain.NodeStatusPublished)
	rel = f.release(t, f.kb, html, "标题", "<p>c</p>", legacy, f.userA, f.userA, at)
	before := f.node(t, html)
	res, err = f.repo.RestoreNodeDraftFromRelease(ctx, &domain.NodeDraftReleaseRestore{KBID: f.kb, NodeID: html, ReleaseID: rel, UserID: f.userB,
		BaseVersion: f.version(t, html)})
	must(t, err)
	if n := f.node(t, html); res.Changed || !n.UpdatedAt.Equal(before.UpdatedAt) || n.Meta.ContentType != "html" || n.Status != domain.NodeStatusPublished {
		t.Fatalf("legacy version equal to an HTML draft wrote it: %+v, result %+v", n, res)
	}
}
