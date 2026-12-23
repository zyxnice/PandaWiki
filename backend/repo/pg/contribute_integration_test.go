//go:build integration

package pg

import (
	"context"
	"errors"
	"log/slog"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"

	"github.com/chaitin/panda-wiki/consts"
	"github.com/chaitin/panda-wiki/domain"
	"github.com/chaitin/panda-wiki/log"
)

// Contributions and their review (repo/pg/contribute.go), on PostgreSQL and
// MySQL (see all_repos_integration_test.go for how to run).

type contributeFixture struct {
	*draftFixture
	contributes *ContributeRepo
}

func newContributeFixture(t *testing.T) *contributeFixture {
	t.Helper()
	f := &contributeFixture{draftFixture: newDraftFixture(t)}
	f.contributes = NewContributeRepo(f.db, f.repo, &log.Logger{Logger: slog.Default()})
	f.clean(t, f.kb)
	return f
}

func (f *contributeFixture) clean(t *testing.T, kb string) {
	t.Cleanup(func() {
		f.db.Where("kb_id = ?", kb).Delete(&domain.Contribute{})
		f.db.Where("kb_id = ?", kb).Delete(&domain.ContributeReview{})
		f.db.Where("kb_id = ?", kb).Delete(&domain.Auth{})
		f.db.Where("kb_id = ?", kb).Delete(&domain.NodeACLInherit{})
	})
}

// contribution builds a contribution of kb by submitter; nodeID "" is a new
// document.
func contribution(t *testing.T, kb, submitter, nodeID, name, content string) (*domain.Contribute, *domain.ContributeReview) {
	t.Helper()
	id, err := uuid.NewV7()
	must(t, err)
	now := time.Now()
	typ := consts.ContributeTypeAdd
	if nodeID != "" {
		typ = consts.ContributeTypeEdit
	}
	return &domain.Contribute{
			Id: id.String(), KBId: kb, Status: consts.ContributeStatusPending, Type: typ, NodeId: nodeID, Name: name,
			Content: content, Meta: domain.NodeMeta{ContentType: "html", Emoji: "📝"}, Reason: "说明", CreatedAt: now, UpdatedAt: now,
		}, &domain.ContributeReview{
			ContributeID: id.String(), KBID: kb, Submitter: submitter, NodeID: nodeID, CreatedAt: now,
		}
}

func (f *contributeFixture) submit(t *testing.T, submitter, nodeID, content string) (string, error) {
	t.Helper()
	c, rv := contribution(t, f.kb, submitter, nodeID, "标题", content)
	if nodeID != "" {
		rv.BaseVersion = f.version(t, nodeID)
	}
	return c.Id, f.contributes.Create(context.Background(), c, rv)
}

func (f *contributeFixture) get(t *testing.T, id string) *domain.ContributeDetailRow {
	t.Helper()
	row, err := f.contributes.Get(context.Background(), f.kb, id)
	must(t, err)
	return row
}

// approval approves id (a change of node) as the reviewer who sees the
// document's current draft.
func (f *contributeFixture) approval(t *testing.T, id, node string) *domain.ContributeEditApproval {
	t.Helper()
	c := f.get(t, id)
	return &domain.ContributeEditApproval{
		KBID: f.kb, ContributeID: id, UserID: f.userB, NodeID: c.NodeID, Name: c.Name, Content: c.Content,
		ContentType: c.ContentType, BaseVersion: c.BaseVersion, DraftVersion: f.version(t, node),
	}
}

func TestIntegrationContributePendingLimits(t *testing.T) {
	f := newContributeFixture(t)
	ctx := context.Background()
	d1 := f.doc(t, f.kb, "标题", "v1", "html", f.userA, domain.NodeStatusPublished)
	d2 := f.doc(t, f.kb, "标题", "v1", "html", f.userA, domain.NodeStatusPublished)

	// many at once: never more than the limit
	const senders = 12
	errs := make([]error, senders)
	ids := make([]string, senders)
	var wg sync.WaitGroup
	for i := range senders {
		wg.Add(1)
		go func() {
			defer wg.Done()
			c, rv := contribution(t, f.kb, "auth:1", d1, "标题", "v2")
			ids[i], errs[i] = c.Id, f.contributes.Create(ctx, c, rv)
		}()
	}
	wg.Wait()
	var stored []string
	for i, err := range errs {
		if err == nil {
			stored = append(stored, ids[i])
		} else if !errors.Is(err, domain.ErrContributeTooManyPending) {
			t.Fatalf("concurrent submit: %v", err)
		}
	}
	if len(stored) != domain.ContributeMaxPendingPerDoc {
		t.Fatalf("%d stored, want %d", len(stored), domain.ContributeMaxPendingPerDoc)
	}
	var n int64
	must(t, f.db.Model(&domain.Contribute{}).Where("kb_id = ? AND node_id = ?", f.kb, d1).Count(&n).Error)
	if n != domain.ContributeMaxPendingPerDoc {
		t.Fatalf("%d rows", n)
	}

	// another document and another submitter have their own limit
	_, err := f.submit(t, "auth:1", d2, "v2")
	must(t, err)
	_, err = f.submit(t, "auth:2", d1, "v2")
	must(t, err)

	// a handled one makes room for one more
	must(t, f.contributes.Reject(ctx, f.kb, stored[1], f.userA, "重复"))
	_, err = f.submit(t, "auth:1", d1, "v3")
	must(t, err)
	_, err = f.submit(t, "auth:1", d1, "v4")
	wantErr(t, "limit per document", err, domain.ErrContributeTooManyPending)

	// new documents
	for range domain.ContributeMaxPendingNew {
		_, err = f.submit(t, "auth:3", "", "新")
		must(t, err)
	}
	_, err = f.submit(t, "auth:3", "", "新")
	wantErr(t, "limit of new documents", err, domain.ErrContributeTooManyPending)

	// everything of one submitter: slots of other documents
	for i := range domain.ContributeMaxPendingPerSubmitter - domain.ContributeMaxPendingNew {
		doc := f.doc(t, f.kb, "标题", "v1", "html", f.userA, domain.NodeStatusPublished)
		if _, err = f.submit(t, "auth:3", doc, "v2"); err != nil {
			t.Fatalf("submission %d: %v", i, err)
		}
	}
	_, err = f.submit(t, "auth:3", d1, "v2")
	wantErr(t, "limit per submitter", err, domain.ErrContributeTooManyPending)
}

func TestIntegrationContributeKBLimit(t *testing.T) {
	f := newContributeFixture(t)
	rows := make([]domain.ContributeReview, 0, domain.ContributeMaxPendingPerKB)
	for range domain.ContributeMaxPendingPerKB {
		id := uuid.NewString()
		rows = append(rows, domain.ContributeReview{ContributeID: id, KBID: f.kb, Submitter: id, PendingSlot: ptr(1), CreatedAt: time.Now()})
	}
	must(t, f.db.CreateInBatches(rows[1:], 200).Error)
	id, err := f.submit(t, "auth:1", "", "新")
	must(t, err)
	_, err = f.submit(t, "auth:2", "", "新")
	wantErr(t, "knowledge base limit", err, domain.ErrContributeKBFull)
	// handled ones do not count
	must(t, f.contributes.Reject(context.Background(), f.kb, id, f.userA, ""))
	_, err = f.submit(t, "auth:2", "", "新")
	must(t, err)
}

func TestIntegrationContributeListAndDetail(t *testing.T) {
	f := newContributeFixture(t)
	ctx := context.Background()
	d := f.doc(t, f.kb, "现在的标题", "v1", "html", f.userA, domain.NodeStatusPublished)
	gone := f.doc(t, f.kb, "标题", "v1", "html", f.userA, domain.NodeStatusPublished)
	member := domain.Auth{KBID: f.kb, UnionID: "u-" + uuid.NewString(), SourceType: consts.SourceTypeWeCom, UserInfo: domain.AuthUserInfo{Username: "访客%甲", Email: "a@example.com"}, LastLoginTime: time.Now()}
	must(t, f.db.Create(&member).Error)
	left := int64(member.ID) + 1000000
	memberID := int64(member.ID)

	edit, rv := contribution(t, f.kb, "auth:m", d, "提交时标题", "<p>改</p>")
	edit.AuthId = &memberID
	rv.BaseReleaseID, rv.BaseVersion = "rel", "ver"
	must(t, f.contributes.Create(ctx, edit, rv))
	deleted, rv := contribution(t, f.kb, "auth:l", gone, "已删文档", "x")
	deleted.AuthId = &left
	must(t, f.contributes.Create(ctx, deleted, rv))
	must(t, f.db.Where("id = ?", gone).Delete(&domain.Node{}).Error)
	added, rv := contribution(t, f.kb, "ip:1", "", "新_文档", "y")
	rv.ParentID = "folder"
	must(t, f.contributes.Create(ctx, added, rv))
	// written by another program: no review row
	foreign, _ := contribution(t, f.kb, "", d, "没有审核记录", "z")
	must(t, f.db.Create(foreign).Error)
	// another knowledge base
	otherKB := newTreeKB(t, f.db)
	f.clean(t, otherKB)
	other, rv := contribution(t, otherKB, "auth:m", "", "别的库", "w")
	must(t, f.contributes.Create(ctx, other, rv))

	list := func(what string, filter domain.ContributeFilter, total int64, want ...string) []*domain.ContributeRow {
		t.Helper()
		filter.KBID = f.kb
		if filter.Limit == 0 {
			filter.Limit = 20
		}
		rows, n, err := f.contributes.List(ctx, filter)
		must(t, err)
		got := make([]string, 0, len(rows))
		for _, r := range rows {
			got = append(got, r.ID)
		}
		if n != total || !slices.Equal(got, want) {
			t.Fatalf("%s: total %d, %v; want %d, %v", what, n, got, total, want)
		}
		return rows
	}
	rows := list("all, newest first", domain.ContributeFilter{}, 4, foreign.Id, added.Id, deleted.Id, edit.Id)
	if r := rows[3]; r.AuthName != "访客%甲" || !r.AuthFound || !r.NodeFound || r.NodeName != "现在的标题" || r.Name != "提交时标题" ||
		r.Emoji != "📝" || r.ContentType != "html" || r.BaseVersion != "ver" || r.BaseReleaseID != "rel" || r.Reason != "说明" {
		t.Fatalf("change: %+v", r)
	}
	if r := rows[2]; r.AuthID == nil || r.AuthFound || r.AuthName != "" || r.NodeFound || r.NodeName != "" || r.NodeID != gone {
		t.Fatalf("change of a deleted document by a submitter who left: %+v", r)
	}
	if r := rows[1]; r.AuthID != nil || r.AuthFound || r.NodeFound || r.ParentID != "folder" {
		t.Fatalf("new document: %+v", r)
	}
	list("page 2", domain.ContributeFilter{Offset: 1, Limit: 2}, 4, added.Id, deleted.Id)
	list("by title", domain.ContributeFilter{NodeName: "文档"}, 2, added.Id, deleted.Id)
	list("by current title", domain.ContributeFilter{NodeName: "现在"}, 2, foreign.Id, edit.Id)
	list("wildcards are text", domain.ContributeFilter{NodeName: "_"}, 1, added.Id)
	list("by submitter", domain.ContributeFilter{AuthName: "%甲"}, 1, edit.Id)
	list("page past the end", domain.ContributeFilter{Offset: 40, Limit: 20}, 4)

	must(t, f.contributes.Reject(ctx, f.kb, added.Id, f.userA, "不合适"))
	list("pending", domain.ContributeFilter{Status: consts.ContributeStatusPending}, 3, foreign.Id, deleted.Id, edit.Id)
	rejected := list("rejected", domain.ContributeFilter{Status: consts.ContributeStatusRejected}, 1, added.Id)[0]
	if rejected.AuditAccount != f.accountA || rejected.AuditReason != "不合适" || rejected.AuditTime == nil {
		t.Fatalf("rejected: %+v", rejected)
	}
	list("approved", domain.ContributeFilter{Status: consts.ContributeStatusApproved}, 0)

	if got := f.get(t, edit.Id); got.Content != "<p>改</p>" || got.AuthName != "访客%甲" {
		t.Fatalf("detail: %+v", got)
	}
	_, err := f.contributes.Get(ctx, f.kb, other.Id)
	wantErr(t, "contribution of another knowledge base", err, domain.ErrContributeNotFound)
	wantErr(t, "reject across knowledge bases", f.contributes.Reject(ctx, f.kb, other.Id, f.userA, ""), domain.ErrContributeNotFound)
	must(t, f.contributes.Reject(ctx, f.kb, foreign.Id, f.userA, ""))
}

func TestIntegrationContributeApproveNew(t *testing.T) {
	f := newContributeFixture(t)
	ctx := context.Background()
	folder, err := f.repo.Create(ctx, &domain.CreateNodeReq{KBID: f.kb, NavId: f.nav, Type: domain.NodeTypeFolder, Name: "目录", MaxNode: 1 << 30}, f.userA)
	must(t, err)
	_, err = f.repo.EditNodeACL(ctx, NodeACLEdit{KBID: f.kb, IDs: []string{folder}, ACL: domain.NodeACL{Permissions: domain.NodePermissions{
		Answerable: consts.NodeAccessPermClosed, Visitable: consts.NodeAccessPermClosed, Visible: consts.NodeAccessPermOpen,
	}}})
	must(t, err)
	id, err := f.submit(t, "auth:1", "", "<p>新</p>")
	must(t, err)
	req := &domain.CreateNodeReq{KBID: f.kb, NavId: f.nav, ParentID: folder, Type: domain.NodeTypeDocument, Name: "新文档", Content: "<p>新</p>", ContentType: ptr("html"), MaxNode: 1 << 30}

	// the document cannot be created: the contribution stays pending
	for what, bad := range map[string]func(*domain.CreateNodeReq){
		"nav of another knowledge base": func(r *domain.CreateNodeReq) { r.NavId = uuid.NewString() },
		"deleted folder":                func(r *domain.CreateNodeReq) { r.ParentID = uuid.NewString() },
		"document limit":                func(r *domain.CreateNodeReq) { r.MaxNode = 1 },
	} {
		wrong := *req
		bad(&wrong)
		if _, err := f.contributes.ApproveNew(ctx, id, &wrong, f.userB); err == nil {
			t.Fatalf("%s: approved", what)
		}
		if got := f.get(t, id); got.Status != consts.ContributeStatusPending || got.NodeID != "" {
			t.Fatalf("%s: %+v", what, got)
		}
	}

	// several reviewers at once: one document
	const reviewers = 6
	results := make([]error, reviewers)
	nodes := make([]string, reviewers)
	var wg sync.WaitGroup
	for i := range reviewers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			r := *req
			nodes[i], results[i] = f.contributes.ApproveNew(ctx, id, &r, f.userB)
		}()
	}
	wg.Wait()
	created := ""
	for i, err := range results {
		if err == nil {
			if created != "" {
				t.Fatal("approved twice")
			}
			created = nodes[i]
			continue
		}
		wantErr(t, "second approval", err, domain.ErrContributeHandled)
	}
	var children []domain.Node
	must(t, f.db.Where("kb_id = ? AND parent_id = ?", f.kb, folder).Find(&children).Error)
	if len(children) != 1 || children[0].ID != created {
		t.Fatalf("%d documents created", len(children))
	}
	n := children[0]
	if n.Status != domain.NodeStatusUnreleased || n.CreatorId != f.userB || n.Content != "<p>新</p>" || n.Permissions.Visitable != consts.NodeAccessPermClosed {
		t.Fatalf("created document: %+v", n)
	}
	if c := f.get(t, id); c.Status != consts.ContributeStatusApproved || c.NodeID != created || c.AuditAccount != f.accountB {
		t.Fatalf("contribution: %+v", c)
	}
	wantErr(t, "reject after approval", f.contributes.Reject(ctx, f.kb, id, f.userA, ""), domain.ErrContributeHandled)
}

func TestIntegrationContributeApproveEdit(t *testing.T) {
	f := newContributeFixture(t)
	ctx := context.Background()
	d := f.doc(t, f.kb, "标题", "v1", "html", f.userA, domain.NodeStatusPublished)
	id, err := f.submit(t, "auth:1", d, "v2")
	must(t, err)
	from := time.Now()

	// the draft the reviewer saw is not the current one any more
	a := f.approval(t, id, d)
	a.DraftVersion = domain.NodeDraftVersion("标题", "v0", "html")
	a.Overwrite = true
	_, err = f.contributes.ApproveEdit(ctx, a)
	wantConflict(t, "draft changed after the reviewer read it", err)
	if c := f.get(t, id); c.Status != consts.ContributeStatusPending || f.node(t, d).Content != "v1" || len(f.snaps(t, d)) != 0 {
		t.Fatalf("a refused approval changed something: %+v", c)
	}
	a.DraftVersion = ""
	_, err = f.contributes.ApproveEdit(ctx, a)
	wantErr(t, "no draft version", err, domain.ErrNodeDraftBaseVersionRequired)

	// approved twice at once: written once, with one snapshot
	results := make([]error, 6)
	var wg sync.WaitGroup
	good := f.approval(t, id, d)
	for i := range results {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, results[i] = f.contributes.ApproveEdit(ctx, good)
		}()
	}
	wg.Wait()
	ok := 0
	for _, err := range results {
		if err == nil {
			ok++
			continue
		}
		wantErr(t, "second approval", err, domain.ErrContributeHandled)
	}
	n, snaps := f.node(t, d), f.snaps(t, d)
	if ok != 1 || n.Content != "v2" || n.Name != "标题" || n.Status != domain.NodeStatusDraft || n.EditorId != f.userB || n.Meta.Emoji != "📄" || n.Meta.Summary != "摘要" {
		t.Fatalf("%d approvals, node %+v", ok, n)
	}
	if len(snaps) != 1 || snaps[0].Content != "v1" || snaps[0].Source != domain.NodeDraftSourceContribution || snaps[0].OperatorID != f.userB {
		t.Fatalf("snapshots %+v", snaps)
	}

	// the same reviewer right after: the replaced draft is kept again
	id, err = f.submit(t, "auth:1", d, "v3")
	must(t, err)
	_, err = f.contributes.ApproveEdit(ctx, f.approval(t, id, d))
	must(t, err)
	if snaps := f.snaps(t, d); len(snaps) != 2 || snaps[1].Content != "v2" {
		t.Fatalf("snapshots %+v", snaps)
	}
	// the record of "v2" says that it came from a contribution
	wantAuthor(t, "approved change", f.records(t, d, 2)[0], f.accountB, domain.NodeDraftSourceContribution, from, time.Now())
}

func TestIntegrationContributeApproveChangedDocument(t *testing.T) {
	f := newContributeFixture(t)
	ctx := context.Background()
	d := f.doc(t, f.kb, "标题", "v1", "html", f.userA, domain.NodeStatusPublished)
	id, err := f.submit(t, "auth:1", d, "v2")
	must(t, err)

	// a new title alone is not a change of what the contribution replaces
	must(t, f.db.Model(&domain.Node{}).Where("id = ?", d).Update("name", "新标题").Error)
	if c := f.get(t, id); domain.ContributeOutdated(c.BaseVersion, c.Name, "v1", "html") {
		t.Fatal("a renamed document counts as changed")
	}
	must(t, f.db.Model(&domain.Node{}).Where("id = ?", d).Update("content", "别人的修改").Error)
	a := f.approval(t, id, d)
	_, err = f.contributes.ApproveEdit(ctx, a)
	wantErr(t, "document changed since the submission", err, domain.ErrContributeOverwrite)
	if c := f.get(t, id); c.Status != consts.ContributeStatusPending || f.node(t, d).Content != "别人的修改" || len(f.snaps(t, d)) != 0 {
		t.Fatalf("a refused approval changed something: %+v", c)
	}
	a.Overwrite = true
	_, err = f.contributes.ApproveEdit(ctx, a)
	must(t, err)
	if n, snaps := f.node(t, d), f.snaps(t, d); n.Content != "v2" || n.Name != "新标题" || len(snaps) != 1 || snaps[0].Content != "别人的修改" {
		t.Fatalf("node %+v, snapshots %+v", n, snaps)
	}

	// the document already is what the contribution makes of it: nothing to
	// overwrite, nothing written
	id, err = f.submit(t, "auth:1", d, "v5")
	must(t, err)
	must(t, f.db.Model(&domain.Node{}).Where("id = ?", d).Update("content", "v5").Error)
	_, err = f.contributes.ApproveEdit(ctx, f.approval(t, id, d))
	must(t, err)

	// a contribution of unknown origin needs the confirmation too
	foreign, _ := contribution(t, f.kb, "", d, "新标题", "v6")
	must(t, f.db.Create(foreign).Error)
	_, err = f.contributes.ApproveEdit(ctx, f.approval(t, foreign.Id, d))
	wantErr(t, "unknown base", err, domain.ErrContributeOverwrite)

	// the draft became Markdown meanwhile: body and type are replaced together
	id, err = f.submit(t, "auth:1", d, "<p>v7</p>")
	must(t, err)
	must(t, f.db.Model(&domain.Node{}).Where("id = ?", d).Update("meta", gorm.Expr(f.db.JSONSetText("meta", "content_type"), "md")).Error)
	a = f.approval(t, id, d)
	_, err = f.contributes.ApproveEdit(ctx, a)
	wantErr(t, "other content type", err, domain.ErrContributeOverwrite)
	a.Overwrite = true
	_, err = f.contributes.ApproveEdit(ctx, a)
	must(t, err)
	if n := f.node(t, d); n.Content != "<p>v7</p>" || n.Meta.ContentType != "html" || n.Meta.Emoji != "📄" {
		t.Fatalf("node %+v", n)
	}

	// deleted meanwhile: only a refusal is possible
	id, err = f.submit(t, "auth:2", d, "v8")
	must(t, err)
	a = f.approval(t, id, d)
	must(t, f.db.Where("id = ?", d).Delete(&domain.Node{}).Error)
	_, err = f.contributes.ApproveEdit(ctx, a)
	wantErr(t, "deleted document", err, domain.ErrContributeNodeDeleted)
	must(t, f.contributes.Reject(ctx, f.kb, id, f.userA, "原文已删除"))
	if c := f.get(t, id); c.Status != consts.ContributeStatusRejected || c.NodeFound {
		t.Fatalf("contribution %+v", c)
	}
}
