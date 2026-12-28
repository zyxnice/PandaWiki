package usecase

import (
	"testing"
	"time"

	"github.com/chaitin/panda-wiki/consts"
	"github.com/chaitin/panda-wiki/domain"
	"github.com/chaitin/panda-wiki/repo/pg"
)

func shareTreeOf(nodes ...*pg.ShareTreeNode) *shareTree {
	t := &shareTree{releaseID: "r", nodes: map[string]*pg.ShareTreeNode{}, children: map[string][]*pg.ShareTreeNode{}}
	for _, n := range nodes {
		t.nodes[n.ID] = n
	}
	for _, n := range nodes {
		if n.ParentID != "" && n.ParentID != n.ID {
			t.children[n.ParentID] = append(t.children[n.ParentID], n)
		}
	}
	return t
}

func treeNode(id, parent string, folder bool, p domain.NodePermissions) *pg.ShareTreeNode {
	typ := domain.NodeTypeDocument
	if folder {
		typ = domain.NodeTypeFolder
	}
	return &pg.ShareTreeNode{ID: id, ParentID: parent, Name: "name-" + id, Type: typ, Permissions: p, NavID: "nav"}
}

func TestShareTreeScope(t *testing.T) {
	o, p, c := consts.NodeAccessPermOpen, consts.NodeAccessPermPartial, consts.NodeAccessPermClosed
	open := domain.NodePermissions{Visible: o, Visitable: o, Answerable: o}
	partial := domain.NodePermissions{Visible: o, Visitable: p, Answerable: p}
	hidden := domain.NodePermissions{Visible: c, Visitable: o, Answerable: o}
	tree := shareTreeOf(
		treeNode("top", "", true, open),
		treeNode("a", "top", false, open),
		treeNode("sub", "top", true, open),
		treeNode("b", "sub", false, open),
		treeNode("r", "top", false, partial),
		treeNode("closed", "top", true, hidden), // its documents are not shown, however open
		treeNode("c1", "closed", false, open),
		treeNode("c2", "closed", false, open),
		treeNode("empty", "top", true, open),
		// a loop in the data
		treeNode("x", "y", true, open),
		treeNode("y", "x", true, open),
		treeNode("in-loop", "x", false, open),
	)
	s := tree.scope("top")
	if s.root == nil || s.docs != 2 || s.excluded != 3 {
		t.Fatalf("top: docs %d, excluded %d", s.docs, s.excluded)
	}
	for id, want := range map[string]bool{"top": true, "a": true, "sub": true, "b": true, "empty": true, "r": false, "closed": false, "c1": false, "c2": false, "x": false} {
		if s.in[id] != want {
			t.Errorf("%s in scope: %v", id, s.in[id])
		}
	}
	below := tree.treeBelow("top", s)
	ids := map[string]bool{}
	var walk func([]*domain.ShareLinkTreeNode)
	walk = func(list []*domain.ShareLinkTreeNode) {
		for _, n := range list {
			ids[n.ID] = true
			walk(n.Children)
		}
	}
	walk(below)
	if len(ids) != 4 || !ids["a"] || !ids["b"] || !ids["sub"] || !ids["empty"] {
		t.Errorf("tree: %v", ids)
	}
	// a document below a folder that is not shareable: not on its own
	// either
	if s := tree.scope("c1"); s.root != nil || s.excluded != 1 {
		t.Errorf("c1: %+v", s)
	}
	if s := tree.scope("closed"); s.root != nil || s.excluded != 2 || len(s.in) != 0 {
		t.Errorf("closed: %+v", s)
	}
	if s := tree.scope("r"); s.root != nil {
		t.Error("partial document shared")
	}
	if s := tree.scope("b"); s.root == nil || s.docs != 1 || len(s.in) != 1 {
		t.Errorf("b: %+v", s)
	}
	if s := tree.scope("gone"); s.root != nil {
		t.Error("a node not in the release")
	}
	// the loop ends
	if s := tree.scope("x"); s.root == nil || s.docs != 1 {
		t.Errorf("x: %+v", s)
	}
	if got := tree.location("b", map[string]string{"nav": "导航"}); got != "导航 / name-top / name-sub" {
		t.Errorf("location: %q", got)
	}
	if got := tree.location("in-loop", nil); got != "name-x / name-y" && got != "name-y / name-x" {
		t.Errorf("location in a loop: %q", got)
	}
}

func TestShareLinkValidExpiry(t *testing.T) {
	now := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	u := &ShareLinkUsecase{now: func() time.Time { return now }}
	in := func(d time.Duration) *time.Time { at := now.Add(d); return &at }
	for name, tc := range map[string]struct {
		permanent bool
		at        *time.Time
		err       error
	}{
		"permanent":     {true, nil, nil},
		"a week":        {false, in(7 * 24 * time.Hour), nil},
		"neither":       {false, nil, domain.ErrShareLinkExpiryChoice},
		"both":          {true, in(time.Hour), domain.ErrShareLinkExpiryChoice},
		"now":           {false, in(0), domain.ErrShareLinkExpiry},
		"past":          {false, in(-time.Hour), domain.ErrShareLinkExpiry},
		"over ten year": {false, in(domain.ShareLinkMaxLifetime + time.Hour), domain.ErrShareLinkExpiry},
	} {
		if _, err := u.validExpiry(tc.permanent, tc.at); err != tc.err {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func TestSortShareLinks(t *testing.T) {
	at := func(h int) *time.Time { x := time.Date(2026, 1, 1, h, 0, 0, 0, time.UTC); return &x }
	item := func(id string, created int, expires *time.Time, visits int64) *domain.ShareLinkItem {
		return &domain.ShareLinkItem{ShareLink: domain.ShareLink{ID: id, CreatedAt: *at(created), ExpiresAt: expires, VisitCount: visits}}
	}
	items := []*domain.ShareLinkItem{item("a", 1, at(5), 3), item("b", 2, nil, 9), item("c", 3, at(4), 1)}
	order := func() string {
		s := ""
		for _, it := range items {
			s += it.ID
		}
		return s
	}
	for _, tc := range []struct {
		by   string
		asc  bool
		want string
	}{
		{"", false, "cba"}, {"created_at", true, "abc"}, {"expires_at", true, "cab"}, {"expires_at", false, "bac"}, {"visit_count", false, "bac"},
	} {
		sortShareLinks(items, tc.by, tc.asc)
		if order() != tc.want {
			t.Errorf("%s asc %v: %s", tc.by, tc.asc, order())
		}
	}
}

func TestShareLinkFileSessions(t *testing.T) {
	id := domain.NewShareLinkID()
	cookies := map[string]string{domain.ShareLinkCookieName(id): "v", "pw_sl_not-an-id": "x", "other": "y"}
	for i := 0; i < 20; i++ {
		cookies[domain.ShareLinkCookieName(domain.NewShareLinkID())] = "z"
	}
	if got := FileSessions(cookies); len(got) != domain.ShareLinkSessionCookies {
		t.Errorf("%d sessions", len(got))
	}
	if got := FileSessions(map[string]string{"pw_sl_x": "1"}); len(got) != 0 {
		t.Errorf("not an id: %v", got)
	}
}
