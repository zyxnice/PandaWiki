//go:build integration

package pg

import (
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"

	"github.com/chaitin/panda-wiki/config"
	"github.com/chaitin/panda-wiki/consts"
	"github.com/chaitin/panda-wiki/domain"
)

// TestIntegrationShareLinkRepo: every method of ShareLinkRepo, and that
// deleting a knowledge base removes its links.
func TestIntegrationShareLinkRepo(t *testing.T) {
	e := newITEnv(t)
	ctx := e.ctx
	sock, _ := fakeCaddyAdmin(t)
	kbs := NewKnowledgeBaseRepository(e.db, &config.Config{CaddyAPI: sock}, e.logger, nil)
	users := NewUserRepository(e.db, e.logger)
	r := NewShareLinkRepo(e.db, e.logger)
	kbA, _, _ := e.newKB(t, kbs, users, "share-a")
	kbB, _, _ := e.newKB(t, kbs, users, "share-b")
	t.Cleanup(func() {
		for _, m := range []any{&domain.ShareLinkVisit{}, &domain.ShareLink{}, &domain.ShareLinkSetting{}, &domain.ShareLinkAudit{}} {
			e.db.Where("kb_id IN ?", []string{kbA, kbB}).Delete(m)
		}
	})
	now := time.Now().UTC().Truncate(time.Second)
	newLink := func(kb string, at time.Time) (*domain.ShareLink, *domain.ShareLinkAudit) {
		token, err := domain.NewShareLinkToken()
		must(t, err)
		l := &domain.ShareLink{ID: domain.NewShareLinkID(), KBID: kb, NodeID: uuid.NewString(), NodeName: "n", NodeType: domain.NodeTypeDocument,
			TokenHash: domain.ShareLinkTokenHash(token), TokenPrefix: token[:6], SessionVersion: 1, CreatorID: "u1", CreatedAt: at, UpdatedAt: at}
		return l, &domain.ShareLinkAudit{ID: uuid.NewString(), KBID: kb, LinkID: l.ID, Action: domain.ShareLinkActionCreate, ActorID: "u1", Detail: "{}", CreatedAt: at}
	}

	// the switch: off without a row, no row for a knowledge base that is not
	if on, err := r.Enabled(ctx, kbA); err != nil || on {
		t.Fatalf("default: %v %v", on, err)
	}
	must(t, r.SetEnabled(ctx, kbA, true, "u1", now))
	must(t, r.SetEnabled(ctx, kbA, true, "u2", now)) // again
	if on, _ := r.Enabled(ctx, kbA); !on {
		t.Fatal("switched on")
	}
	if err := r.SetEnabled(ctx, uuid.NewString(), true, "u1", now); !errors.Is(err, gorm.ErrRecordNotFound) {
		t.Fatalf("no such knowledge base: %v", err)
	}

	// at most limit links, also when created at the same time
	var wg sync.WaitGroup
	var mu sync.Mutex
	created, limited := 0, 0
	for i := 0; i < 6; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			l, a := newLink(kbA, now.Add(time.Duration(i)*time.Second))
			err := r.Create(ctx, l, a, 4)
			mu.Lock()
			defer mu.Unlock()
			switch {
			case err == nil:
				created++
			case errors.Is(err, domain.ErrShareLinkLimit):
				limited++
			default:
				t.Errorf("create: %v", err)
			}
		}(i)
	}
	wg.Wait()
	if created != 4 || limited != 2 {
		t.Fatalf("created %d, limited %d", created, limited)
	}
	l, a := newLink(uuid.NewString(), now)
	if err := r.Create(ctx, l, a, 4); !errors.Is(err, domain.ErrShareLinkKBNotFound) {
		t.Fatalf("no such knowledge base: %v", err)
	}
	lb, ab := newLink(kbB, now)
	must(t, r.Create(ctx, lb, ab, 4))

	all, err := r.List(ctx, kbA)
	must(t, err)
	if len(all) != 4 || all[0].CreatedAt.Before(all[3].CreatedAt) {
		t.Fatalf("list: %d", len(all))
	}
	every, err := r.List(ctx, "")
	must(t, err)
	if len(every) < 5 {
		t.Fatalf("list of all: %d", len(every))
	}
	first := all[0]

	// read by the hash or the id, with the switch and the site
	row, err := r.GetAuthRow(ctx, first.TokenHash)
	must(t, err)
	if row == nil || row.ID != first.ID || !row.Enabled || row.Access == nil {
		t.Fatalf("auth row: %+v", row)
	}
	if row, err := r.GetAuthRow(ctx, domain.ShareLinkTokenHash("nothing")); err != nil || row != nil {
		t.Fatalf("unknown token: %+v %v", row, err)
	}
	if row, err := r.GetAuthRowByID(ctx, lb.ID); err != nil || row == nil || row.KBID != kbB || row.Enabled {
		t.Fatalf("by id: %+v %v", row, err)
	}
	if got, err := r.Get(ctx, kbB, first.ID); err != nil || got != nil {
		t.Fatalf("link of A as one of B: %+v %v", got, err)
	}
	if got, err := r.Get(ctx, kbA, first.ID); err != nil || got == nil || got.TokenHash != first.TokenHash {
		t.Fatalf("get: %+v %v", got, err)
	}

	// changed only while the session version is the one read
	minutes := 0
	audit := func(action domain.ShareLinkAction) *domain.ShareLinkAudit {
		minutes++
		return &domain.ShareLinkAudit{ID: uuid.NewString(), KBID: kbA, LinkID: first.ID, Action: action, ActorID: "u2", Detail: "{}", CreatedAt: now.Add(time.Duration(minutes) * time.Minute)}
	}
	read, err := r.Get(ctx, kbA, first.ID)
	must(t, err)
	if ok, err := r.Update(ctx, kbA, first.ID, 2, read.UpdatedAt, map[string]any{"session_version": 3}, audit(domain.ShareLinkActionUpdate)); err != nil || ok {
		t.Fatalf("stale version: %v %v", ok, err)
	}
	// and while it is as it was read: someone else saved in between
	if ok, err := r.Update(ctx, kbA, first.ID, 1, read.UpdatedAt.Add(-time.Second), map[string]any{"session_version": 2}, audit(domain.ShareLinkActionUpdate)); err != nil || ok {
		t.Fatalf("changed since read: %v %v", ok, err)
	}
	if ok, err := r.Update(ctx, kbB, first.ID, 1, read.UpdatedAt, map[string]any{"session_version": 2}, audit(domain.ShareLinkActionUpdate)); err != nil || ok {
		t.Fatalf("other knowledge base: %v %v", ok, err)
	}
	if ok, err := r.Update(ctx, kbA, first.ID, 1, read.UpdatedAt, map[string]any{"session_version": 2, "disabled_at": now, "updated_at": now.Add(time.Minute)}, audit(domain.ShareLinkActionDisable)); err != nil || !ok {
		t.Fatalf("update: %v %v", ok, err)
	}
	if got, _ := r.Get(ctx, kbA, first.ID); got.SessionVersion != 2 || got.DisabledAt == nil {
		t.Fatalf("updated: %+v", got)
	}
	if ok, err := r.Update(ctx, kbA, first.ID, 2, read.UpdatedAt, map[string]any{"session_version": 3}, audit(domain.ShareLinkActionUpdate)); err != nil || ok {
		t.Fatalf("saved with what was read before the last change: %v %v", ok, err)
	}
	// disabled whatever was saved since it was read; its sessions end, so
	// a change read before cannot be saved over it
	second := all[1]
	readSecond, err := r.Get(ctx, kbA, second.ID)
	must(t, err)
	auditSecond := func(action domain.ShareLinkAction) *domain.ShareLinkAudit {
		a := audit(action)
		a.LinkID = second.ID
		return a
	}
	must(t, e.db.Model(&domain.ShareLink{}).Where("id = ?", second.ID).Update("updated_at", now.Add(time.Hour)).Error)
	if ok, err := r.Disable(ctx, kbB, second.ID, "u2", now, auditSecond(domain.ShareLinkActionDisable)); err != nil || ok {
		t.Fatalf("disable in another knowledge base: %v %v", ok, err)
	}
	if ok, err := r.Disable(ctx, kbA, second.ID, "u2", now, auditSecond(domain.ShareLinkActionDisable)); err != nil || !ok {
		t.Fatalf("disable: %v %v", ok, err)
	}
	if got, _ := r.Get(ctx, kbA, second.ID); got.DisabledAt == nil || got.DisabledBy != "u2" || got.SessionVersion != readSecond.SessionVersion+1 {
		t.Fatalf("disabled: %+v", got)
	}
	if ok, err := r.Disable(ctx, kbA, second.ID, "u2", now, auditSecond(domain.ShareLinkActionDisable)); err != nil || ok {
		t.Fatalf("disabled again: %v %v", ok, err)
	}
	if ok, err := r.Update(ctx, kbA, second.ID, readSecond.SessionVersion, now.Add(time.Hour), map[string]any{"expires_at": now}, auditSecond(domain.ShareLinkActionUpdate)); err != nil || ok {
		t.Fatalf("a change read before the disabling: %v %v", ok, err)
	}
	must(t, r.CreateAudit(ctx, &domain.ShareLinkAudit{ID: uuid.NewString(), KBID: kbA, Action: domain.ShareLinkActionSwitch, ActorID: "u1", Detail: "{}", CreatedAt: now}))

	// visits and their counts; the latest visit wins whatever the order
	visit := func(link *domain.ShareLink, kind domain.ShareLinkVisitKind, at time.Time) *domain.ShareLinkVisit {
		return &domain.ShareLinkVisit{LinkID: link.ID, KBID: link.KBID, Kind: kind, IP: "203.0.113.1", Browser: "Chrome", UserAgent: "ua", CreatedAt: at}
	}
	old := now.Add(-91 * 24 * time.Hour)
	must(t, r.RecordVisits(ctx, []*domain.ShareLinkVisit{visit(first, domain.ShareLinkVisitView, now), visit(first, domain.ShareLinkVisitWrongPassword, now), visit(first, domain.ShareLinkVisitView, old)},
		map[string]ShareLinkCounts{first.ID: {Views: 2, Failures: 1, LastVisit: now}, "gone": {Views: 1, LastVisit: now}}))
	must(t, r.RecordVisits(ctx, []*domain.ShareLinkVisit{visit(lb, domain.ShareLinkVisitView, now)}, map[string]ShareLinkCounts{first.ID: {Views: 1, LastVisit: now.Add(-time.Hour)}}))
	got, _ := r.Get(ctx, kbA, first.ID)
	if got.VisitCount != 3 || got.PasswordFailures != 1 || got.LastVisitedAt == nil || !got.LastVisitedAt.Equal(now) {
		t.Fatalf("counts: %d %d %v", got.VisitCount, got.PasswordFailures, got.LastVisitedAt)
	}
	visits, total, err := r.ListVisits(ctx, kbA, first.ID, domain.Pager{Page: 1, PageSize: 2})
	must(t, err)
	if total != 3 || len(visits) != 2 || visits[0].CreatedAt.Before(visits[1].CreatedAt) {
		t.Fatalf("visits: %d %d", total, len(visits))
	}
	if _, total, _ := r.ListVisits(ctx, kbB, first.ID, domain.Pager{Page: 1, PageSize: 10}); total != 0 {
		t.Fatalf("visits through another knowledge base: %d", total)
	}
	// older than 90 days: removed in batches
	n, err := r.DeleteVisitsBefore(ctx, now.Add(-domain.ShareLinkVisitRetention), 1)
	must(t, err)
	if n != 1 {
		t.Fatalf("old visits deleted: %d", n)
	}
	if n, _ := r.DeleteVisitsBefore(ctx, now.Add(-domain.ShareLinkVisitRetention), 1); n != 0 {
		t.Fatalf("again: %d", n)
	}
	if _, total, _ := r.ListVisits(ctx, kbA, first.ID, domain.Pager{Page: 1, PageSize: 10}); total != 2 {
		t.Fatalf("recent visits: %d", total)
	}

	// deleted with its visits; what was done stays
	if ok, err := r.Delete(ctx, kbB, first.ID, audit(domain.ShareLinkActionDelete)); err != nil || ok {
		t.Fatalf("delete through B: %v %v", ok, err)
	}
	if ok, err := r.Delete(ctx, kbA, first.ID, audit(domain.ShareLinkActionDelete)); err != nil || !ok {
		t.Fatalf("delete: %v %v", ok, err)
	}
	if _, total, _ := r.ListVisits(ctx, kbA, first.ID, domain.Pager{Page: 1, PageSize: 10}); total != 0 {
		t.Fatalf("visits of a deleted link: %d", total)
	}
	audits, total, err := r.ListAudits(ctx, kbA, first.ID, domain.Pager{Page: 1, PageSize: 10})
	must(t, err)
	if total != 3 || audits[0].Action != domain.ShareLinkActionDelete {
		t.Fatalf("audits of the link: %d %+v", total, audits)
	}
	// 4 created, two disabled, the switch, one deleted
	if _, total, _ := r.ListAudits(ctx, kbA, "", domain.Pager{Page: 1, PageSize: 10}); total != 8 {
		t.Fatalf("audits of A: %d", total)
	}

	// nothing published yet
	if release, nodes, err := r.GetShareTree(ctx, kbB); err != nil || release != "" || len(nodes) != 0 {
		t.Fatalf("tree: %q %d %v", release, len(nodes), err)
	}

	// the nodes as they are now (folders above a release that were never in
	// one): of this knowledge base only, missing ones left out
	nodeRepo := NewNodeRepository(e.db, e.logger)
	nav := &domain.Nav{ID: uuid.NewString(), Name: "导航", KbID: kbA}
	must(t, NewNavRepository(e.db, e.logger).Create(ctx, nav, nil))
	newNode := func(name string, typ domain.NodeType, parent string) string {
		return mustRet[string](t)(nodeRepo.Create(ctx, &domain.CreateNodeReq{KBID: kbA, NavId: nav.ID, ParentID: parent, Type: typ, Name: name, MaxNode: 100}, "u1"))
	}
	above := newNode("从未发布的目录", domain.NodeTypeFolder, "")
	below := newNode("文档", domain.NodeTypeDocument, above)
	must(t, e.db.Model(&domain.Node{}).Where("id = ?", above).Update("permissions", domain.NodePermissions{Answerable: consts.NodeAccessPermClosed, Visitable: consts.NodeAccessPermClosed, Visible: consts.NodeAccessPermClosed}).Error)
	live, err := r.GetLiveNodes(ctx, kbA, []string{above, below, uuid.NewString()})
	must(t, err)
	byID := map[string]*ShareTreeNode{}
	for _, n := range live {
		byID[n.ID] = n
	}
	if len(live) != 2 || byID[below].ParentID != above || byID[below].LiveParentID != above || byID[above].Type != domain.NodeTypeFolder || byID[above].Permissions.Visitable != consts.NodeAccessPermClosed {
		t.Fatalf("live nodes: %+v %+v", byID[above], byID[below])
	}
	if live, err := r.GetLiveNodes(ctx, kbB, []string{above, below}); err != nil || len(live) != 0 {
		t.Fatalf("live nodes of another knowledge base: %d %v", len(live), err)
	}
	if live, err := r.GetLiveNodes(ctx, kbA, nil); err != nil || len(live) != 0 {
		t.Fatalf("no ids: %d %v", len(live), err)
	}

	// where a version was published: the release that first had it, and
	// the parents in that release, also after the node was moved and other
	// nodes published
	folder := newNode("目录", domain.NodeTypeFolder, "")
	doc := newNode("移出的文档", domain.NodeTypeDocument, folder)
	publish := func(ids ...string) string {
		rel := &domain.KBRelease{ID: uuid.NewString(), KBID: kbA, Tag: "v", Message: "m", PublisherId: "u1"}
		_ = mustRet[[]string](t)(kbs.PublishRelease(ctx, rel, nil, ids))
		return rel.ID
	}
	published := publish(folder, doc)
	must(t, e.db.Model(&domain.Node{}).Where("id = ?", doc).Update("parent_id", "").Error)
	latest := publish(above)
	release, tree, err := r.GetShareTree(ctx, kbA)
	must(t, err)
	var moved *ShareTreeNode
	for _, n := range tree {
		if n.ID == doc {
			moved = n
		}
	}
	if release != latest || moved == nil || moved.ParentID != folder || moved.LiveParentID != "" || moved.VersionID == "" {
		t.Fatalf("tree: %q %+v", release, moved)
	}
	if got, err := r.GetFirstReleases(ctx, kbA, []*ShareTreeNode{moved}); err != nil || len(got) != 1 || got[moved.VersionID] != published {
		t.Fatalf("first releases: %v %v (want %s)", got, err, published)
	}
	if got, err := r.GetFirstReleases(ctx, kbB, []*ShareTreeNode{moved}); err != nil || len(got) != 0 {
		t.Fatalf("first releases of another knowledge base: %v %v", got, err)
	}
	if got, err := r.GetFirstReleases(ctx, kbA, nil); err != nil || len(got) != 0 {
		t.Fatalf("no versions: %v %v", got, err)
	}
	rows, err := r.GetReleaseParents(ctx, kbA, []string{published, latest}, []string{doc, folder, uuid.NewString()})
	must(t, err)
	parents := map[[2]string]string{}
	for _, row := range rows {
		parents[[2]string{row.ReleaseID, row.NodeID}] = row.ParentID
	}
	// the version of doc is the same in both: where it was published
	if len(rows) != 4 || parents[[2]string{published, doc}] != folder || parents[[2]string{latest, doc}] != folder {
		t.Fatalf("parents: %v", rows)
	}
	if p, ok := parents[[2]string{published, folder}]; !ok || p != "" {
		t.Fatalf("parent of the folder at the top: %q %v", p, ok)
	}
	if rows, err := r.GetReleaseParents(ctx, kbB, []string{published}, []string{doc}); err != nil || len(rows) != 0 {
		t.Fatalf("parents of another knowledge base: %v %v", rows, err)
	}
	if rows, err := r.GetReleaseParents(ctx, kbA, nil, []string{doc}); err != nil || len(rows) != 0 {
		t.Fatalf("no releases: %v %v", rows, err)
	}

	// the knowledge base deleted: nothing of its links is left
	must(t, kbs.DeleteKnowledgeBase(ctx, kbB))
	for _, m := range []any{&domain.ShareLinkVisit{}, &domain.ShareLink{}, &domain.ShareLinkSetting{}, &domain.ShareLinkAudit{}} {
		var n int64
		must(t, e.db.Model(m).Where("kb_id = ?", kbB).Count(&n).Error)
		if n != 0 {
			t.Errorf("%T left of a deleted knowledge base: %d", m, n)
		}
	}
}
