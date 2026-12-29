package usecase

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"slices"
	"strings"
	"testing"
	"time"

	"golang.org/x/crypto/bcrypt"

	"github.com/chaitin/panda-wiki/consts"
	"github.com/chaitin/panda-wiki/domain"
	"github.com/chaitin/panda-wiki/log"
	"github.com/chaitin/panda-wiki/repo/pg"
)

func shareTreeOf(nodes ...*pg.ShareTreeNode) *shareTree {
	return newShareTree("r", nodes)
}

func treeNode(id, parent string, folder bool, p domain.NodePermissions) *pg.ShareTreeNode {
	typ := domain.NodeTypeDocument
	if folder {
		typ = domain.NodeTypeFolder
	}
	return &pg.ShareTreeNode{ID: id, ParentID: parent, LiveParentID: parent, Name: "name-" + id, Type: typ, Permissions: p, NavID: "nav"}
}

func TestShareTreeScope(t *testing.T) {
	o, p, c := consts.NodeAccessPermOpen, consts.NodeAccessPermPartial, consts.NodeAccessPermClosed
	open := domain.NodePermissions{Visible: o, Visitable: o, Answerable: o}
	partial := domain.NodePermissions{Visible: o, Visitable: p, Answerable: p}
	hidden := domain.NodePermissions{Visible: c, Visitable: o, Answerable: o}
	closedDoc := domain.NodePermissions{Visible: p, Visitable: c, Answerable: c}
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
		treeNode("pf", "top", true, partial), // only with include_partial
		treeNode("pd", "pf", false, open),
		treeNode("pclosed", "pf", false, closedDoc), // never
		// a loop in the data
		treeNode("x", "y", true, open),
		treeNode("y", "x", true, open),
		treeNode("in-loop", "x", false, open),
	)
	s := tree.scope("top", false)
	if s.root == nil || s.docs != 2 || s.excluded != 5 {
		t.Fatalf("top: docs %d, excluded %d", s.docs, s.excluded)
	}
	for id, want := range map[string]bool{"top": true, "a": true, "sub": true, "b": true, "empty": true, "r": false, "closed": false, "c1": false, "c2": false, "x": false, "pf": false, "pd": false} {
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
	if s := tree.scope("c1", false); s.root != nil || s.excluded != 1 {
		t.Errorf("c1: %+v", s)
	}
	if s := tree.scope("closed", false); s.root != nil || s.excluded != 2 || len(s.in) != 0 {
		t.Errorf("closed: %+v", s)
	}
	if s := tree.scope("r", false); s.root != nil {
		t.Error("partial document shared")
	}
	if s := tree.scope("b", false); s.root == nil || s.docs != 1 || len(s.in) != 1 {
		t.Errorf("b: %+v", s)
	}
	if s := tree.scope("gone", false); s.root != nil {
		t.Error("a node not in the release")
	}
	// a loop in the parents: nothing of it is shared (what is below may be
	// what is really above)
	for _, id := range []string{"x", "y", "in-loop"} {
		if s := tree.scope(id, false); s.root != nil || len(s.in) != 0 {
			t.Errorf("%s in a loop: %+v", id, s)
		}
	}

	// include_partial: partial content too, closed never, not even below or
	// above a partial folder
	wide := tree.scope("top", true)
	if wide.root == nil || wide.docs != 4 || wide.excluded != 3 {
		t.Fatalf("top with partial: docs %d, excluded %d", wide.docs, wide.excluded)
	}
	for id, want := range map[string]bool{"a": true, "b": true, "r": true, "pf": true, "pd": true, "pclosed": false, "closed": false, "c1": false} {
		if wide.in[id] != want {
			t.Errorf("%s in the scope with partial: %v", id, wide.in[id])
		}
	}
	if s := tree.scope("pd", false); s.root != nil {
		t.Error("below a partial folder without the option")
	}
	if s := tree.scope("pd", true); s.root == nil || s.docs != 1 {
		t.Errorf("below a partial folder with the option: %+v", s)
	}
	if s := tree.scope("r", true); s.root == nil {
		t.Error("partial document with the option")
	}
	for _, id := range []string{"pclosed", "c1", "closed"} {
		if s := tree.scope(id, true); s.root != nil {
			t.Errorf("%s: closed shown with the option", id)
		}
	}
	// what the option of one link adds is not in the scope of the other
	if s := tree.scope("top", false); s.in["pd"] || s.in["r"] {
		t.Error("the option of another link leaked")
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
	cookies := map[string]string{"pw_sl_not-an-id": "x", "other": "y"}
	var ids []string
	for i := 0; i < 20; i++ {
		id := domain.NewShareLinkID()
		ids = append(ids, id)
		cookies[domain.ShareLinkCookieName(id)] = "v-" + id
	}
	slices.Sort(ids)
	ofIDs := func(list []ShareFileSession) []string {
		var out []string
		for _, s := range list {
			out = append(out, s.LinkID)
		}
		return out
	}
	// the same choice every time: the first ones by name
	first := FileSessions(cookies, "")
	if got := ofIDs(first); !slices.Equal(got, ids[:domain.ShareLinkSessionCookies]) {
		t.Fatalf("without the link viewing: %v", got)
	}
	for i := 0; i < 50; i++ {
		if got := FileSessions(cookies, ""); !slices.Equal(ofIDs(got), ofIDs(first)) {
			t.Fatalf("another choice: %v", ofIDs(got))
		}
	}
	// the link viewing first, also when it is the last by name
	last := ids[len(ids)-1]
	got := FileSessions(cookies, last)
	if len(got) != domain.ShareLinkSessionCookies || got[0].LinkID != last || got[0].Value != "v-"+last ||
		!slices.Equal(ofIDs(got[1:]), ids[:domain.ShareLinkSessionCookies-1]) {
		t.Errorf("viewing the last one: %v", ofIDs(got))
	}
	// a link viewing without a session of its own changes nothing
	if got := FileSessions(cookies, domain.NewShareLinkID()); !slices.Equal(ofIDs(got), ofIDs(first)) {
		t.Errorf("viewing a link without a session: %v", ofIDs(got))
	}
	if got := FileSessions(map[string]string{"pw_sl_x": "1"}, ""); len(got) != 0 {
		t.Errorf("not an id: %v", got)
	}
}

func TestShareLinkPartialRights(t *testing.T) {
	plain := &domain.ShareLink{CreatorID: "doc"}
	partial := &domain.ShareLink{CreatorID: "doc", IncludePartial: true}
	creator := shareLinkRights{userID: "doc"}
	full := shareLinkRights{userID: "boss", full: true}
	other := shareLinkRights{userID: "other"}
	for _, c := range []struct {
		name             string
		r                shareLinkRights
		l                *domain.ShareLink
		manages, changes bool
	}{
		{"creator, plain", creator, plain, true, true},
		// the creator lost full control: may still disable and delete
		{"creator, partial", creator, partial, true, false},
		{"full control, partial", full, partial, true, true},
		{"another document manager", other, plain, false, false},
		{"another document manager, partial", other, partial, false, false},
	} {
		if c.r.manages(c.l) != c.manages || c.r.changes(c.l) != c.changes {
			t.Errorf("%s: manages %v, changes %v", c.name, c.r.manages(c.l), c.r.changes(c.l))
		}
	}
}

func TestShareLinkCheckPartial(t *testing.T) {
	required := func(can bool) *domain.ShareLinkPreviewResp {
		return &domain.ShareLinkPreviewResp{PartialRequired: true, CanIncludePartial: can}
	}
	below := func(can bool) *domain.ShareLinkPreviewResp {
		return &domain.ShareLinkPreviewResp{CanIncludePartial: can}
	}
	for _, c := range []struct {
		name             string
		p                *domain.ShareLinkPreviewResp
		include, confirm bool
		want             error
	}{
		{"open, no option", below(false), false, false, nil},
		// a document manager, however the request is made
		{"document manager, required", required(false), true, true, domain.ErrShareLinkPartialRight},
		{"document manager, required, no option", required(false), false, false, domain.ErrShareLinkPartialRight},
		{"document manager, option below", below(false), true, true, domain.ErrShareLinkPartialRight},
		{"full control, required, no option", required(true), false, false, domain.ErrShareLinkPartial},
		{"full control, required, not confirmed", required(true), true, false, domain.ErrShareLinkPartial},
		{"full control, required, confirmed", required(true), true, true, nil},
		{"full control, option below, not confirmed", below(true), true, false, domain.ErrShareLinkPartial},
		{"full control, option below, confirmed", below(true), true, true, nil},
	} {
		if got := checkPartial(c.p, c.include, c.confirm); got != c.want {
			t.Errorf("%s: %v", c.name, got)
		}
	}
}

// A visitor's page never waits for the visits: when they cannot be written
// as fast as they come, the queue fills and the rest are dropped (counted,
// logged once a minute) instead of holding the request.
func TestShareLinkRecordNeverWaits(t *testing.T) {
	var buf bytes.Buffer
	u := &ShareLinkUsecase{
		visits: make(chan *domain.ShareLinkVisit, 2), // nobody writes them
		logger: &log.Logger{Logger: slog.New(slog.NewTextHandler(&buf, nil))},
		now:    time.Now,
	}
	l := domain.ShareLink{ID: "l", KBID: "kb"}
	done := make(chan struct{})
	go func() {
		for i := 0; i < 50; i++ {
			u.record(l, domain.ShareLinkVisitView, "n", ShareLinkRequest{IP: "10.0.0.1", UserAgent: "ua"})
		}
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("recording a visit waited for the queue")
	}
	if got := u.dropped.Load(); got != 48 {
		t.Errorf("dropped %d, want 48", got)
	}
	if n := strings.Count(buf.String(), "visits dropped"); n != 1 {
		t.Errorf("logged %d times:\n%s", n, buf.String())
	}
}

// A folder moved below one of its own folders, and only some of them
// published since: in the release the parents go round. A link to the moved
// folder must not show the folder that is really above it, nor what that
// holds.
func TestShareTreeScopeMovedPartlyPublished(t *testing.T) {
	open := domain.NodePermissions{Visible: consts.NodeAccessPermOpen, Visitable: consts.NodeAccessPermOpen, Answerable: consts.NodeAccessPermOpen}
	// before: docs > (guide > upper > (secret)); now guide is moved below
	// upper, and only guide was published again
	tree := shareTreeOf(
		treeNode("docs", "", true, open),
		treeNode("guide", "upper", true, open), // published after the move
		treeNode("upper", "guide", true, open), // published before it
		treeNode("secret", "upper", false, open),
		treeNode("intro", "guide", false, open),
	)
	for _, id := range []string{"guide", "upper", "secret", "intro"} {
		if s := tree.scope(id, true); s.root != nil || len(s.in) != 0 {
			t.Errorf("%s: %+v", id, s)
		}
	}
	if s := tree.scope("docs", false); s.root == nil || len(s.in) != 1 {
		t.Errorf("docs: %+v", s)
	}
}

// Folders above that were never published: their permissions as they are
// now apply; a folder above that is gone shares nothing.
func TestShareTreeScopeUnpublishedAbove(t *testing.T) {
	o, p, c := consts.NodeAccessPermOpen, consts.NodeAccessPermPartial, consts.NodeAccessPermClosed
	perms := func(v consts.NodeAccessPerm) domain.NodePermissions {
		return domain.NodePermissions{Visible: o, Visitable: v, Answerable: v}
	}
	tree := shareTreeOf(
		treeNode("d-open", "f-open", false, perms(o)),
		treeNode("d-partial", "f-partial", false, perms(o)),
		treeNode("d-closed", "f-closed", false, perms(o)),
		treeNode("d-deep", "f-mid", false, perms(o)),
		treeNode("d-gone", "f-gone", false, perms(o)),
	)
	tree.above = map[string]*pg.ShareTreeNode{
		"f-open":    treeNode("f-open", "", true, perms(o)),
		"f-partial": treeNode("f-partial", "", true, perms(p)),
		"f-closed":  treeNode("f-closed", "", true, perms(c)),
		"f-mid":     treeNode("f-mid", "f-top", true, perms(o)),
		"f-top":     treeNode("f-top", "", true, perms(c)),
	}
	for id, want := range map[string][2]bool{ // without, with include_partial
		"d-open": {true, true}, "d-partial": {false, true}, "d-closed": {false, false}, "d-deep": {false, false}, "d-gone": {false, false},
	} {
		for i, partial := range []bool{false, true} {
			if got := tree.scope(id, partial).root != nil; got != want[i] {
				t.Errorf("%s (include_partial %v): shared %v", id, partial, got)
			}
		}
	}
}

// Moved since the release: shown only while below the shared folder both in
// the release and now, with the folders between shareable now.
func TestShareTreeScopeMoved(t *testing.T) {
	o, c := consts.NodeAccessPermOpen, consts.NodeAccessPermClosed
	perms := func(v consts.NodeAccessPerm) domain.NodePermissions {
		return domain.NodePermissions{Visible: o, Visitable: v, Answerable: v}
	}
	moved := func(n *pg.ShareTreeNode, now string) *pg.ShareTreeNode {
		n.LiveParentID = now
		return n
	}
	tree := shareTreeOf(
		treeNode("root", "", true, perms(o)),
		treeNode("stay", "root", false, perms(o)),
		moved(treeNode("out", "root", true, perms(o)), ""), // moved to the top
		treeNode("out-doc", "out", false, perms(o)),
		moved(treeNode("in", "", false, perms(o)), "root"), // moved in, not published there
		treeNode("closed", "root", true, perms(c)),
		moved(treeNode("hidden", "root", false, perms(o)), "closed"), // below a closed folder now
		treeNode("sub", "root", true, perms(o)),
		moved(treeNode("within", "root", false, perms(o)), "sub"),    // moved within the folder
		moved(treeNode("new", "root", true, perms(o)), "new-folder"), // below a new folder
		moved(treeNode("lost", "root", false, perms(o)), "gone"),     // below a folder gone since
		moved(treeNode("loop-a", "root", true, perms(o)), "loop-b"),
		moved(treeNode("loop-b", "root", true, perms(o)), "loop-a"),
	)
	tree.above = map[string]*pg.ShareTreeNode{
		"new-folder": treeNode("new-folder", "root", true, perms(o)),
	}
	s := tree.scope("root", true)
	for id, want := range map[string]bool{
		"root": true, "stay": true, "sub": true, "within": true, "new": true,
		"out": false, "out-doc": false, "in": false, "closed": false, "hidden": false, "lost": false, "loop-a": false, "loop-b": false,
	} {
		if s.in[id] != want {
			t.Errorf("%s: shown %v", id, s.in[id])
		}
	}
	// a folder now below a closed one: nothing of it is shared directly
	// either, nor what is now in a loop
	tree.nodes["out"].LiveParentID = "closed"
	for _, id := range []string{"out", "loop-a"} {
		if s := tree.scope(id, true); s.root != nil {
			t.Errorf("%s: %+v", id, s)
		}
	}
	if !tree.settled(tree.nodes["stay"]) || tree.settled(tree.nodes["loop-a"]) || tree.settled(tree.nodes["lost"]) {
		t.Error("settled")
	}
}

// Tidying up: taken out of a folder that was moved away (and published
// there) afterwards, a node stays shown if its version was published below
// the shared folder; never what was published outside it, below a folder
// closed now or gone.
func TestShareTreeScopeTidied(t *testing.T) {
	o, c := consts.NodeAccessPermOpen, consts.NodeAccessPermClosed
	perms := func(v consts.NodeAccessPerm) domain.NodePermissions {
		return domain.NodePermissions{Visible: o, Visitable: v, Answerable: v}
	}
	moved := func(n *pg.ShareTreeNode, now string) *pg.ShareTreeNode {
		n.LiveParentID = now
		return n
	}
	tree := shareTreeOf(
		treeNode("root", "", true, perms(o)),
		treeNode("stay", "root", false, perms(o)),
		treeNode("away", "", true, perms(o)),                    // moved away and published there
		moved(treeNode("doc", "away", false, perms(o)), "root"), // taken out before
		moved(treeNode("dir", "away", true, perms(o)), "root"),
		treeNode("dir-doc", "dir", false, perms(o)),
		treeNode("left", "away", false, perms(o)),                   // left in it
		moved(treeNode("outside", "away", false, perms(o)), "root"), // published below away, outside
		moved(treeNode("in", "", false, perms(o)), "root"),          // published at the top
		treeNode("shut", "", true, perms(c)),                        // closed now
		moved(treeNode("under-shut", "shut", false, perms(o)), "root"),
		moved(treeNode("lost", "away", false, perms(o)), "root"), // published below a folder gone since
		// a folder published below root, moved outside below xp (published
		// there), and moved back in, not published: what decides is where
		// the version of each node in it was published
		treeNode("xp", "", true, perms(o)),
		moved(treeNode("back", "xp", true, perms(o)), "root"),
		treeNode("fresh", "back", false, perms(o)), // published while outside
		treeNode("old", "back", false, perms(o)),   // published below root before
	)
	tree.published = map[string][]string{
		"doc": {"away", "root"}, "dir": {"away", "root"}, "dir-doc": {"dir", "away", "root"}, "outside": {"away", "elsewhere"},
		"in": {}, "under-shut": {"shut", "root"}, "lost": {"gone", "root"},
		"back": {"xp", "root"}, "fresh": {"back", "xp"}, "old": {"back", "xp", "root"},
	}
	s := tree.scope("root", true)
	for id, want := range map[string]bool{
		"root": true, "stay": true, "doc": true, "dir": true, "dir-doc": true, "back": true, "old": true,
		"away": false, "left": false, "outside": false, "in": false, "under-shut": false, "lost": false, "fresh": false, "xp": false,
	} {
		if s.in[id] != want {
			t.Errorf("%s: shown %v", id, s.in[id])
		}
	}
	var kids []string
	for _, n := range s.kids["root"] {
		kids = append(kids, n.ID)
	}
	slices.Sort(kids)
	if !slices.Equal(kids, []string{"back", "dir", "doc", "stay"}) || len(s.kids["dir"]) != 1 || s.kids["dir"][0].ID != "dir-doc" {
		t.Errorf("placed: %v %v", kids, s.kids["dir"])
	}
	// what is below a moved folder, not looked up: not shown
	delete(tree.published, "dir-doc")
	if s := tree.scope("root", true); s.in["dir-doc"] || !s.in["dir"] {
		t.Errorf("not looked up: %v", s.in)
	}
	tree.published["dir-doc"] = []string{"dir", "away", "root"}
	if s.docs != 4 {
		t.Errorf("docs: %d", s.docs)
	}
	// the folder taken out, closed now: nothing of it
	tree.nodes["dir"].Permissions = perms(c)
	if s := tree.scope("root", true); s.in["dir"] || s.in["dir-doc"] || !s.in["doc"] {
		t.Errorf("dir closed: %v", s.in)
	}
}

// A password is compared only if a slot is free in time (the try counts as
// being compared for a while only): otherwise not at all.
func TestShareLinkCheckPasswordInTime(t *testing.T) {
	u := &ShareLinkUsecase{verifySlots: make(chan struct{}, 1)}
	hash, err := bcrypt.GenerateFromPassword([]byte("right-one"), bcrypt.MinCost)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	u.verifySlots <- struct{}{} // busy
	start := time.Now()
	if ok, err := u.checkPassword(ctx, time.Now().Add(50*time.Millisecond), string(hash), "right-one"); ok || !errors.Is(err, context.DeadlineExceeded) || time.Since(start) > time.Second {
		t.Fatalf("no slot in time: %v %v after %v", ok, err, time.Since(start))
	}
	<-u.verifySlots
	if ok, err := u.checkPassword(ctx, time.Now().Add(time.Second), string(hash), "right-one"); !ok || err != nil {
		t.Fatalf("a slot free: %v %v", ok, err)
	}
	if ok, err := u.checkPassword(ctx, time.Now().Add(time.Second), string(hash), "wrong-one"); ok || err != nil {
		t.Fatalf("wrong: %v %v", ok, err)
	}
}
