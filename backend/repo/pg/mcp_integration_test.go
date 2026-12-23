//go:build integration

package pg

import (
	"context"
	"errors"
	"log/slog"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
	"gorm.io/gorm"

	"github.com/chaitin/panda-wiki/consts"
	"github.com/chaitin/panda-wiki/domain"
	"github.com/chaitin/panda-wiki/log"
)

// mcpNode creates a node of f.kb (or kb) with a name, body and position.
func (f *treeFixture) mcpNode(t *testing.T, kb, nav, parent string, typ domain.NodeType, name, content string, pos float64) string {
	t.Helper()
	id := uuid.NewString()
	must(t, f.db.Create(&domain.Node{ID: id, KBID: kb, NavId: nav, ParentID: parent, Name: name, Content: content, Type: typ,
		Position: pos, Status: domain.NodeStatusUnreleased, EditTime: time.Now(), CreatedAt: time.Now(), UpdatedAt: time.Now()}).Error)
	return id
}

func treeIDs(rows []*domain.MCPTreeRow) []string {
	out := make([]string, len(rows))
	for i, r := range rows {
		out[i] = r.ID
	}
	return out
}

func TestIntegrationMCPNodeReads(t *testing.T) {
	f := newTreeFixture(t)
	other := newTreeKB(t, f.db)
	ctx := context.Background()
	nav2 := uuid.NewString()
	must(t, f.db.Create(&domain.Nav{ID: nav2, KbID: f.kb, Name: "nav2"}).Error)

	folder := f.mcpNode(t, f.kb, f.nav, "", domain.NodeTypeFolder, "folder", "", 1)
	docA := f.mcpNode(t, f.kb, f.nav, "", domain.NodeTypeDocument, "a", "", 2)
	docB := f.mcpNode(t, f.kb, nav2, "", domain.NodeTypeDocument, "b", "", 2)
	child1 := f.mcpNode(t, f.kb, f.nav, folder, domain.NodeTypeDocument, "c1", "", 5)
	child2 := f.mcpNode(t, f.kb, f.nav, folder, domain.NodeTypeDocument, "c2", "", 3)
	foreign := f.mcpNode(t, other, "", "", domain.NodeTypeDocument, "x", "", 0)
	foreignChild := f.mcpNode(t, other, "", folder, domain.NodeTypeDocument, "y", "", 0)
	// a root node stored with an empty (not NULL) parent
	must(t, f.db.Exec("UPDATE nodes SET parent_id = NULL WHERE id = ?", docA).Error)
	// the live permissions are read with every brief
	limited := domain.NodePermissions{Answerable: consts.NodeAccessPermClosed, Visitable: consts.NodeAccessPermPartial, Visible: consts.NodeAccessPermOpen}
	must(t, f.db.Model(&domain.Node{}).Where("id = ?", child1).UpdateColumn("permissions", limited).Error)

	t.Run("GetNodeBriefs", func(t *testing.T) {
		b, err := f.repo.GetNodeBriefs(ctx, f.kb, []string{folder, docA, child1, foreign, "missing"})
		if err != nil {
			t.Fatal(err)
		}
		if len(b) != 3 || b[foreign] != nil || b["missing"] != nil {
			t.Fatalf("briefs: %v", b)
		}
		if c := b[child1]; c.ParentID != folder || c.KBID != f.kb || c.NavID != f.nav || c.Type != domain.NodeTypeDocument || c.Position != 5 || c.Name != "c1" {
			t.Fatalf("child: %+v", c)
		}
		if c := b[child1]; c.Permissions != limited {
			t.Fatalf("permissions: %+v", c.Permissions)
		}
		if b[docA].ParentID != "" || b[folder].Type != domain.NodeTypeFolder {
			t.Fatalf("root/folder: %+v %+v", b[docA], b[folder])
		}
		if b, err := f.repo.GetNodeBriefs(ctx, f.kb, nil); err != nil || len(b) != 0 {
			t.Fatalf("no ids: %v %v", b, err)
		}
	})

	t.Run("ListNodeChildren", func(t *testing.T) {
		rows, err := f.repo.ListNodeChildren(ctx, f.kb, "", "", nil, 10)
		if err != nil {
			t.Fatal(err)
		}
		// position, then id; the other knowledge base's root is not listed
		wantRoot := []string{folder, docA, docB}
		if docB < docA {
			wantRoot = []string{folder, docB, docA}
		}
		if got := treeIDs(rows); strings.Join(got, ",") != strings.Join(wantRoot, ",") {
			t.Fatalf("root: %v, want %v", got, wantRoot)
		}
		// the folder counts its children in this knowledge base only
		if rows[0].ChildCount != 2 || rows[1].ChildCount != 0 || rows[0].EditTime.IsZero() {
			t.Fatalf("counts: %+v", rows[0])
		}
		// pages: keyset after (position, id)
		page1, err := f.repo.ListNodeChildren(ctx, f.kb, "", "", nil, 2)
		if err != nil || len(page1) != 2 {
			t.Fatal(err, len(page1))
		}
		last := page1[1]
		page2, err := f.repo.ListNodeChildren(ctx, f.kb, "", "", &domain.MCPTreeCursor{Position: last.Position, ID: last.ID}, 2)
		if err != nil || strings.Join(treeIDs(page2), ",") != wantRoot[2] {
			t.Fatalf("page 2: %v %v", treeIDs(page2), err)
		}
		// nav filter
		if rows, _ := f.repo.ListNodeChildren(ctx, f.kb, "", nav2, nil, 10); strings.Join(treeIDs(rows), ",") != docB {
			t.Fatalf("nav: %v", treeIDs(rows))
		}
		if rows, _ := f.repo.ListNodeChildren(ctx, f.kb, folder, "", nil, 10); strings.Join(treeIDs(rows), ",") != child2+","+child1 || rows[1].Permissions != limited {
			t.Fatalf("folder: %v", treeIDs(rows))
		}
		// another knowledge base's node under this folder id is not listed
		if rows, _ := f.repo.ListNodeChildren(ctx, other, folder, "", nil, 10); strings.Join(treeIDs(rows), ",") != foreignChild {
			t.Fatalf("other kb: %v", treeIDs(rows))
		}
	})

	t.Run("GetNodeSiblingNeighbor", func(t *testing.T) {
		got := func(parent, anchor, exclude string, before bool) string {
			t.Helper()
			id, err := f.repo.GetNodeSiblingNeighbor(ctx, f.kb, parent, anchor, exclude, before)
			if err != nil {
				t.Fatal(err)
			}
			return id
		}
		if got(folder, "", "", true) != child1 || got(folder, "", "", false) != child2 {
			t.Fatal("ends of the folder")
		}
		if got(folder, "", child1, true) != child2 {
			t.Fatal("last child, leaving the moved node out")
		}
		if got(folder, child2, "", false) != child1 || got(folder, child1, "", true) != child2 {
			t.Fatal("neighbours")
		}
		if got(folder, child1, "", false) != "" || got(folder, child2, "", true) != "" {
			t.Fatal("no neighbour past the ends")
		}
		if got("", folder, "", false) == "" || got("", "", "", false) != folder {
			t.Fatal("root")
		}
		// an anchor that is not a child of the parent, or of another
		// knowledge base
		for _, anchor := range []string{docA, foreign, "missing"} {
			if _, err := f.repo.GetNodeSiblingNeighbor(ctx, f.kb, folder, anchor, "", false); !errors.Is(err, gorm.ErrRecordNotFound) {
				t.Fatalf("anchor %s: %v", anchor, err)
			}
		}
		if _, err := f.repo.GetNodeSiblingNeighbor(ctx, other, "", docA, "", false); !errors.Is(err, gorm.ErrRecordNotFound) {
			t.Fatalf("anchor of another kb: %v", err)
		}
	})
}

func TestIntegrationMCPSearchNodeDrafts(t *testing.T) {
	f := newTreeFixture(t)
	other := newTreeKB(t, f.db)
	ctx := context.Background()
	long := strings.Repeat("前文", 300) + "目标词" + strings.Repeat("后文", 300)
	byBody := f.mcpNode(t, f.kb, f.nav, "", domain.NodeTypeDocument, "正文命中", long, 1)
	byName := f.mcpNode(t, f.kb, f.nav, "", domain.NodeTypeDocument, "标题有目标词", "<p>别的</p>", 2)
	f.mcpNode(t, f.kb, f.nav, "", domain.NodeTypeDocument, "无关", "没有", 3)
	f.mcpNode(t, other, "", "", domain.NodeTypeDocument, "目标词", "目标词", 1)
	pct := f.mcpNode(t, f.kb, f.nav, "", domain.NodeTypeDocument, "百分比", "100% 完成 a_b", 4)
	closed := domain.NodePermissions{Answerable: consts.NodeAccessPermClosed, Visitable: consts.NodeAccessPermClosed, Visible: consts.NodeAccessPermClosed}
	must(t, f.db.Model(&domain.Node{}).Where("id = ?", byName).UpdateColumn("permissions", closed).Error)

	rows, err := f.repo.SearchNodeDrafts(ctx, f.kb, "目标词", "", 10)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{byBody, byName}
	if byName < byBody {
		want = []string{byName, byBody}
	}
	var got []string
	for _, r := range rows {
		got = append(got, r.ID)
		if r.KBID != f.kb {
			t.Fatalf("row of another kb: %+v", r)
		}
	}
	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Fatalf("search: %v, want %v", got, want)
	}
	for _, r := range rows {
		if r.ID == byBody {
			// the snippet is cut by the database around the match
			if !strings.Contains(r.Snippet, "目标词") || utf8.RuneCountInString(r.Snippet) != 240 {
				t.Fatalf("snippet (%d chars): %q", utf8.RuneCountInString(r.Snippet), r.Snippet)
			}
		}
		if r.ID == byName && (r.Snippet != "<p>别的</p>" || r.Permissions != closed) {
			t.Fatalf("title match: %q %+v", r.Snippet, r.Permissions)
		}
	}
	// pages: by id after the cursor
	page, err := f.repo.SearchNodeDrafts(ctx, f.kb, "目标词", want[0], 10)
	if err != nil || len(page) != 1 || page[0].ID != want[1] {
		t.Fatalf("page 2: %v", page)
	}
	if page, _ := f.repo.SearchNodeDrafts(ctx, f.kb, "目标词", "", 1); len(page) != 1 {
		t.Fatalf("limit: %d", len(page))
	}
	// LIKE wildcards are literal
	for q, n := range map[string]int{"%": 1, "_": 1, "a_b": 1, "a%b": 0, "\\": 0} {
		rows, err := f.repo.SearchNodeDrafts(ctx, f.kb, q, "", 10)
		if err != nil || len(rows) != n || (n == 1 && rows[0].ID != pct) {
			t.Fatalf("%q: %d rows %v", q, len(rows), err)
		}
	}
	if _, err := f.repo.SearchNodeDrafts(ctx, f.kb, "", "", 10); err == nil {
		t.Fatal("empty search accepted")
	}
}

func TestIntegrationMCPAuditLogs(t *testing.T) {
	db := newIntegrationDB(t)
	r := NewMCPAuditRepo(db, &log.Logger{Logger: slog.Default()})
	ctx := context.Background()
	tok := "it-" + uuid.NewString()
	t.Cleanup(func() { db.Where("token_id = ?", tok).Delete(&domain.MCPAuditLog{}) })

	ua := strings.Repeat("界", 85) // 255 bytes
	row := &domain.MCPAuditLog{UserID: "u", TokenID: tok, KBID: "kb", Tool: "update_doc", NodeID: "d", BaseVersion: strings.Repeat("a", 64),
		NewVersion: strings.Repeat("b", 64), Result: domain.MCPAuditPending, IP: "2001:db8::1", UserAgent: ua}
	must(t, r.InsertMCPAuditLog(ctx, row))
	if row.ID == 0 || row.CreatedAt.IsZero() {
		t.Fatalf("inserted: %+v", row)
	}
	must(t, r.FinishMCPAuditLog(ctx, row.ID, domain.MCPAuditFinish{Result: domain.MCPAuditSuccess, NewVersion: "v2"}))
	var got domain.MCPAuditLog
	must(t, db.Where("id = ?", row.ID).First(&got).Error)
	if got.Result != domain.MCPAuditSuccess || got.NewVersion != "v2" || got.NodeID != "d" || got.UserAgent != ua || got.IP != "2001:db8::1" || got.BaseVersion != row.BaseVersion {
		t.Fatalf("finished: %+v", got)
	}
	// finished once only
	if err := r.FinishMCPAuditLog(ctx, row.ID, domain.MCPAuditFinish{Result: domain.MCPAuditError}); err == nil {
		t.Fatal("finished a row that was not pending")
	}
	// a create learns its node id when it finishes
	created := &domain.MCPAuditLog{UserID: "u", TokenID: tok, KBID: "kb", Tool: "create_doc", Result: domain.MCPAuditPending}
	must(t, r.InsertMCPAuditLog(ctx, created))
	must(t, r.FinishMCPAuditLog(ctx, created.ID, domain.MCPAuditFinish{Result: domain.MCPAuditSuccess, NodeID: "new-node", NewVersion: "v1"}))
	got = domain.MCPAuditLog{}
	must(t, db.Where("id = ?", created.ID).First(&got).Error)
	if got.NodeID != "new-node" {
		t.Fatalf("create: %+v", got)
	}

	// retention: rows before the cutoff go in batches, newer ones stay
	old := time.Now().Add(-181 * 24 * time.Hour)
	for i := 0; i < mcpAuditDeleteRows+3; i++ {
		must(t, r.InsertMCPAuditLog(ctx, &domain.MCPAuditLog{UserID: "u", TokenID: tok, KBID: "kb", Tool: "read_doc", Result: domain.MCPAuditSuccess, CreatedAt: old}))
	}
	cutoff := time.Now().Add(-domain.MCPAuditRetention)
	n, err := r.DeleteExpiredMCPAuditLogs(ctx, cutoff, 1, 0)
	if err != nil || n != mcpAuditDeleteRows {
		t.Fatalf("one batch: %d %v", n, err)
	}
	n, err = r.DeleteExpiredMCPAuditLogs(ctx, cutoff, 10, time.Millisecond)
	if err != nil || n < 3 {
		t.Fatalf("rest: %d %v", n, err)
	}
	var left int64
	must(t, db.Model(&domain.MCPAuditLog{}).Where("token_id = ?", tok).Count(&left).Error)
	if left != 2 {
		t.Fatalf("left %d rows, want the 2 recent ones", left)
	}
}

func TestIntegrationMCPNodeGroupedPerms(t *testing.T) {
	g := newGroupFixture(t)
	dev := mustRet[*domain.AuthGroup](t)(g.auths.CreateAuthGroup(g.ctx, g.kb, "dev-"+uuid.NewString()[:8], 0, nil)).ID
	other := newTreeKB(t, g.db)
	foreignGroup := mustRet[*domain.AuthGroup](t)(g.auths.CreateAuthGroup(g.ctx, other, "x-"+uuid.NewString()[:8], 0, nil)).ID

	a := g.create(t, "", domain.NodeTypeDocument, "")
	b := g.create(t, "", domain.NodeTypeDocument, "")
	foreign := g.mcpNode(t, other, "", "", domain.NodeTypeDocument, "x", "", 0)
	// a: visible partial without a group, visitable partial for dev
	_ = mustRet[*domain.NodeACLChange](t)(g.edit(NodeACLEdit{IDs: []string{a}, ACL: domain.NodeACL{
		Permissions: domain.NodePermissions{Visible: pPartial, Visitable: pPartial, Answerable: pClosed},
		Groups:      map[consts.NodePermName][]int{consts.NodePermNameVisitable: {int(dev)}}}}))
	_ = mustRet[*domain.NodeACLChange](t)(g.edit(NodeACLEdit{IDs: []string{b}, ACL: aclOf(pClosed)}))
	// a grant of b to a group of another knowledge base does not count, nor
	// grants of a node of another knowledge base
	must(t, g.db.Create(&domain.NodeAuthGroup{NodeID: b, AuthGroupID: int(foreignGroup), Perm: consts.NodePermNameAnswerable, CreatedAt: time.Now()}).Error)
	must(t, g.db.Create(&domain.NodeAuthGroup{NodeID: foreign, AuthGroupID: int(foreignGroup), Perm: consts.NodePermNameVisible, CreatedAt: time.Now()}).Error)
	t.Cleanup(func() { g.db.Where("auth_group_id = ?", foreignGroup).Delete(&domain.NodeAuthGroup{}) })

	got, err := g.repo.GetNodeGroupedPerms(g.ctx, g.kb, []string{a, b, foreign, "missing"})
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || len(got[a]) != 1 || !got[a][consts.NodePermNameVisitable] {
		t.Fatalf("grouped: %v", got)
	}
	if got, err := g.repo.GetNodeGroupedPerms(g.ctx, other, []string{foreign}); err != nil || len(got[foreign]) != 1 {
		t.Fatalf("in its own knowledge base: %v %v", got, err)
	}
	if got, err := g.repo.GetNodeGroupedPerms(g.ctx, g.kb, nil); err != nil || len(got) != 0 {
		t.Fatalf("no ids: %v %v", got, err)
	}
}
