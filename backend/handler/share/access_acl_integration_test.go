//go:build integration

package share

import (
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"testing"

	"github.com/google/uuid"
	"gorm.io/gorm"

	v1 "github.com/chaitin/panda-wiki/api/node/v1"
	"github.com/chaitin/panda-wiki/consts"
	"github.com/chaitin/panda-wiki/domain"
)

// Document and folder permissions through the front-end exits: what a
// visitor may not see never shows (not even as a parent id), a document the
// visitor may neither see nor open answers like one that does not exist,
// and permission changes (edits, moves) apply to every exit at once.

// listOf returns the catalog as the visitor gets it, and the nodes by id.
func (env *accessEnv) listOf(who string) (string, map[string]domain.ShareNodeListItemResp) {
	body := env.do(http.MethodGet, "/share/v1/node/list", env.k1.ID, who, "").Body.String()
	r := decode(env.t, body)
	var navs []struct {
		Count int64                          `json:"count"`
		List  []domain.ShareNodeListItemResp `json:"list"`
	}
	if err := json.Unmarshal(r.Data, &navs); err != nil {
		env.t.Fatalf("list: %v: %s", err, body)
	}
	nodes := map[string]domain.ShareNodeListItemResp{}
	for _, nav := range navs {
		if int(nav.Count) != len(nav.List) {
			env.t.Errorf("list count %d for %d nodes", nav.Count, len(nav.List))
		}
		for _, n := range nav.List {
			nodes[n.ID] = n
		}
	}
	return body, nodes
}

func (env *accessEnv) search(uid uint) string {
	resp, err := env.chatUC.Search(env.ctx, &domain.ChatSearchReq{KBID: env.k1.ID, Message: "q", AuthUserID: uid})
	env.must(err)
	b, _ := json.Marshal(resp)
	return string(b)
}

// ask asks about the given nodes only and returns the prompt and events.
func (env *accessEnv) ask(uid uint, labels ...string) (string, string) {
	ids := make([]string, 0, len(labels))
	for _, l := range labels {
		ids = append(ids, env.node[l])
	}
	env.rag.retrieveOnly(ids...)
	defer env.rag.retrieveOnly()
	before := env.llm.count()
	req := &domain.ChatRequest{KBID: env.k1.ID, AppType: domain.AppTypeWeb, Message: "q", RemoteIP: "203.0.113.7"}
	req.Info.UserInfo.AuthUserID = uid
	ev := env.chat(req)
	if !hasType(ev, "done") {
		env.t.Fatalf("chat: %s", eventsJSON(ev))
	}
	prompt := ""
	if env.llm.count() > before {
		prompt = env.llm.last()
	}
	return prompt, eventsJSON(ev)
}

// 3, 5, 6: what yi (mkt) and ding (no group) get in the catalog.
func TestIntegrationAccessCatalogPermissions(t *testing.T) {
	env := newAccessEnv(t)
	env.login("yi", env.k1.ID, env.auth["yi"])
	env.login("ding", env.k1.ID, env.auth["ding"])
	for _, who := range []string{"yi", "ding"} {
		body, nodes := env.listOf(who)
		// 3: R (dev only) and its id are absent, and not counted
		env.assertNone("list "+who, body, "R", "C", "P", "BE")
		// 5: V has its title, not its summary
		if _, ok := nodes[env.node["V"]]; !ok {
			t.Errorf("list %s: V missing", who)
		}
		if strings.Contains(body, mk(env.tag, "V", "summary")) {
			t.Errorf("list %s: summary of V returned", who)
		}
		// 6: L is not listed, but opens by its link
		env.assertNone("list "+who, body, "L")
		detail := env.do(http.MethodGet, "/share/v1/node/detail?id="+env.node["L"], env.k1.ID, who, "").Body.String()
		env.assertHas("detail L "+who, detail, mk(env.tag, "L", "content"))
		// 5: V's page is "no permission"
		r := decode(t, env.do(http.MethodGet, "/share/v1/node/detail?id="+env.node["V"], env.k1.ID, who, "").Body.String())
		if r.Success || r.Code != domain.ErrCodePermissionDenied.Code || strings.Contains(string(r.Data), mk(env.tag, "V", "content")) {
			t.Errorf("detail V %s: %+v", who, r)
		}
	}
}

// 4: a document the visitor may neither see nor open answers exactly like
// an id that does not exist.
func TestIntegrationAccessHiddenLikeMissing(t *testing.T) {
	env := newAccessEnv(t)
	env.login("yi", env.k1.ID, env.auth["yi"])
	get := func(id string) (int, pwResp) {
		rec := env.do(http.MethodGet, "/share/v1/node/detail?id="+id, env.k1.ID, "yi", "")
		return rec.Code, decode(t, rec.Body.String())
	}
	missingCode, missing := get("00000000-0000-7000-8000-000000000000")
	if missing.Success || missing.Code != domain.ErrCodeNotFound.Code {
		t.Fatalf("missing id: %+v", missing)
	}
	for _, label := range []string{"R", "C", "P", "BE"} {
		code, r := get(env.node[label])
		if code != missingCode || r.Code != missing.Code || errText(r) != errText(missing) || string(r.Data) != string(missing.Data) {
			t.Errorf("%s: %d %+v, want the same as a missing id: %d %+v", label, code, r, missingCode, missing)
		}
	}
}

// 8, 9: a closed document, and a partial one without groups, reach nobody:
// not the catalog, the page, search or questions, even for jia.
func TestIntegrationAccessClosedAndEmptyGroups(t *testing.T) {
	env := newAccessEnv(t)
	env.login("jia", env.k1.ID, env.auth["jia"])
	body, _ := env.listOf("jia")
	env.assertNone("list", body, "C", "P")
	for _, label := range []string{"C", "P"} {
		r := decode(t, env.do(http.MethodGet, "/share/v1/node/detail?id="+env.node[label], env.k1.ID, "jia", "").Body.String())
		if r.Success || r.Code != domain.ErrCodeNotFound.Code {
			t.Errorf("detail %s: %+v", label, r)
		}
	}
	env.assertNone("search", env.search(env.auth["jia"]), "C", "P")
	prompt, events := env.ask(env.auth["jia"], "C", "P")
	env.assertNone("prompt", prompt, "C", "P")
	env.assertNone("events", events, "C", "P")
}

// A visible document in a folder the visitor may not see hangs under its
// nearest visible ancestor: the hidden folder's id and name never show.
func TestIntegrationAccessHiddenFolderNotReturned(t *testing.T) {
	env := newAccessEnv(t)
	env.login("jia", env.k1.ID, env.auth["jia"])
	// H (hidden, openable by its link) goes into F: F > H > HD
	for _, table := range []string{"nodes", "node_releases"} {
		col := "id"
		if table == "node_releases" {
			col = "node_id"
		}
		env.must(env.db.Exec("UPDATE "+table+" SET parent_id = ? WHERE "+col+" = ?", env.node["F"], env.node["H"]).Error)
	}

	body, nodes := env.listOf("jia")
	env.assertNone("list", body, "H")
	if p := nodes[env.node["HD"]].ParentID; p != env.node["F"] {
		t.Errorf("list: HD's parent %q, want F", p)
	}
	// the folder page of F lists HD among its children
	folder := env.do(http.MethodGet, "/share/v1/node/detail?id="+env.node["F"], env.k1.ID, "jia", "").Body.String()
	env.assertNone("folder F", folder, "H")
	env.assertHas("folder F", folder, mk(env.tag, "HD", "title"))
	// the page of HD names F as its parent
	r := decode(t, env.do(http.MethodGet, "/share/v1/node/detail?id="+env.node["HD"], env.k1.ID, "jia", "").Body.String())
	var d struct {
		ParentID string `json:"parent_id"`
	}
	_ = json.Unmarshal(r.Data, &d)
	if d.ParentID != env.node["F"] {
		t.Errorf("detail HD: parent %q, want F", d.ParentID)
	}
	// H opened by its link still lists its own children
	hidden := env.do(http.MethodGet, "/share/v1/node/detail?id="+env.node["H"], env.k1.ID, "jia", "").Body.String()
	env.assertHas("folder H by link", hidden, mk(env.tag, "HD", "title"))
	// at the top level: H's child hangs at the top
	for _, table := range []string{"nodes", "node_releases"} {
		col := "id"
		if table == "node_releases" {
			col = "node_id"
		}
		env.must(env.db.Exec("UPDATE "+table+" SET parent_id = '' WHERE "+col+" = ?", env.node["H"]).Error)
	}
	body, nodes = env.listOf("jia")
	env.assertNone("list", body, "H")
	if p := nodes[env.node["HD"]].ParentID; p != "" {
		t.Errorf("list: HD's parent %q, want the top level", p)
	}
}

// A document page reads the visitor's groups and grants once (also for a
// folder's children) and, when the direct parent is visible, only that
// parent: the release's parents are walked only below a hidden folder.
func TestIntegrationAccessDetailReadsOnce(t *testing.T) {
	env := newAccessEnv(t)
	env.login("jia", env.k1.ID, env.auth["jia"])
	var grants, walks int
	name := "it_count_share_detail_" + uuid.NewString()[:8]
	count := func(tx *gorm.DB) {
		q := tx.Statement.SQL.String()
		if strings.Contains(q, "node_auth_groups.auth_group_id IN") {
			grants++
		}
		if strings.Contains(q, "kb_release_node_releases") && strings.Contains(q, "node_releases.parent_id") &&
			!strings.Contains(q, "kb_release_node_releases.node_id IN") {
			walks++
		}
	}
	env.must(env.db.Callback().Query().After("gorm:query").Register(name, count))
	t.Cleanup(func() { _ = env.db.Callback().Query().Remove(name) })
	detail := func(what, id string) string {
		t.Helper()
		grants, walks = 0, 0
		r := decode(t, env.do(http.MethodGet, "/share/v1/node/detail?id="+id, env.k1.ID, "jia", "").Body.String())
		var d struct {
			ParentID string `json:"parent_id"`
		}
		_ = json.Unmarshal(r.Data, &d)
		if grants != 1 {
			t.Errorf("%s: grants read %d times, want once", what, grants)
		}
		return d.ParentID
	}
	setParent := func(id, parent string) {
		for _, table := range []string{"nodes", "node_releases"} {
			col := "id"
			if table == "node_releases" {
				col = "node_id"
			}
			env.must(env.db.Exec("UPDATE "+table+" SET parent_id = ? WHERE "+col+" = ?", parent, id).Error)
		}
	}

	// HD directly in the visible folder F: F, without walking the release
	setParent(env.node["HD"], env.node["F"])
	if p := detail("HD in F", env.node["HD"]); p != env.node["F"] || walks != 0 {
		t.Errorf("HD in F: parent %q, %d walks", p, walks)
	}
	// the folder page of F with its children: one read of the grants
	detail("folder F", env.node["F"])
	// F > H (hidden) > HD: the walk finds F, H is never returned
	setParent(env.node["H"], env.node["F"])
	setParent(env.node["HD"], env.node["H"])
	if p := detail("HD in hidden H", env.node["HD"]); p != env.node["F"] || walks != 1 {
		t.Errorf("HD in hidden H: parent %q, %d walks", p, walks)
	}
}

// 39: narrowing a document applies to search and questions at once, also
// with the message queue down.
func TestIntegrationAccessNarrowingAppliesAtOnce(t *testing.T) {
	env := newAccessEnv(t)
	env.assertHas("search before", env.search(env.auth["jia"]), mk(env.tag, "R", "title"))
	closed := domain.NodePermissions{Visible: consts.NodeAccessPermClosed, Visitable: consts.NodeAccessPermClosed, Answerable: consts.NodeAccessPermClosed}
	if _, err := env.nodeUC.NodePermissionsEdit(env.ctx, v1.NodePermissionEditReq{KbId: env.k1.ID, IDs: []string{env.node["R"]}, Permissions: &closed}); err != nil {
		t.Fatal(err)
	}
	env.assertNone("search after", env.search(env.auth["jia"]), "R")
	prompt, events := env.ask(env.auth["jia"], "R")
	env.assertNone("prompt after", prompt, "R")
	env.assertNone("events after", events, "R")
	// the retrieval index copy was updated directly (queue down)
	if g, ok := env.rag.groups["doc-"+env.node["R"]]; !ok || len(g) != 0 {
		t.Errorf("retrieval index copy of R: %v (written: %v)", g, ok)
	}
}

// The document search looks among what may be asked about: a document
// everyone may see and open is not found by those who may not ask about it
// (the permission dialog of the admin console says so).
func TestIntegrationAccessSearchFollowsAnswerable(t *testing.T) {
	env := newAccessEnv(t)
	env.login("yi", env.k1.ID, env.auth["yi"])
	title := mk(env.tag, "D", "title")
	env.assertHas("open", env.search(env.auth["yi"]), title)
	perms := domain.NodePermissions{Visible: consts.NodeAccessPermOpen, Visitable: consts.NodeAccessPermOpen, Answerable: consts.NodeAccessPermPartial}
	edit := func(groups []int) {
		t.Helper()
		if _, err := env.nodeUC.NodePermissionsEdit(env.ctx, v1.NodePermissionEditReq{KbId: env.k1.ID, IDs: []string{env.node["D"]}, Permissions: &perms, AnswerableGroups: &groups}); err != nil {
			t.Fatal(err)
		}
	}
	edit([]int{int(env.group["dev"])}) // jia is in it, yi is not
	env.assertHas("partial, in the group", env.search(env.auth["jia"]), title)
	env.assertNone("partial, not in the group", env.search(env.auth["yi"]), "D")

	perms.Answerable = consts.NodeAccessPermClosed
	edit(nil)
	for _, who := range []string{"jia", "yi"} {
		env.assertNone("closed, "+who, env.search(env.auth[who]), "D")
	}
	// it is still in the navigation and can be opened
	if body, nodes := env.listOf("yi"); nodes[env.node["D"]].ID == "" {
		t.Errorf("D is not listed: %s", body)
	}
	env.assertHas("opened", env.do(http.MethodGet, "/share/v1/node/detail?id="+env.node["D"], env.k1.ID, "yi", "").Body.String(), mk(env.tag, "D", "content"))
}

// Nor is a document found by those who may ask about it but not open it
// (said in the permission dialog as well).
func TestIntegrationAccessSearchFollowsVisitable(t *testing.T) {
	env := newAccessEnv(t)
	dev := []int{int(env.group["dev"])} // jia is in it
	for _, c := range []struct {
		visitable consts.NodeAccessPerm
		found     bool
	}{{consts.NodeAccessPermOpen, true}, {consts.NodeAccessPermClosed, false}} {
		perms := domain.NodePermissions{Visible: consts.NodeAccessPermOpen, Visitable: c.visitable, Answerable: consts.NodeAccessPermPartial}
		if _, err := env.nodeUC.NodePermissionsEdit(env.ctx, v1.NodePermissionEditReq{KbId: env.k1.ID, IDs: []string{env.node["D"]}, Permissions: &perms, AnswerableGroups: &dev}); err != nil {
			t.Fatal(err)
		}
		if found := strings.Contains(env.search(env.auth["jia"]), mk(env.tag, "D", "title")); found != c.found {
			t.Errorf("visitable %s, answerable for the group: found %v, want %v", c.visitable, found, c.found)
		}
	}
}

// 41, 51: an inheriting document moved from an open place into a folder
// restricted to dev is closed to yi in every exit at once; the result is
// in the permission fields every reader (and an older image) uses.
func TestIntegrationAccessMoveIntoRestrictedFolder(t *testing.T) {
	env := newAccessEnv(t)
	env.login("yi", env.k1.ID, env.auth["yi"])
	env.login("jia", env.k1.ID, env.auth["jia"])
	ctx := env.ctx
	// D (top level, open) inherits from now on; F is restricted to dev
	if _, err := env.nodeUC.NodePermissionsEdit(ctx, v1.NodePermissionEditReq{KbId: env.k1.ID, IDs: []string{env.node["D"]}, Inherit: true}); err != nil {
		t.Fatal(err)
	}
	partial := domain.NodePermissions{Visible: consts.NodeAccessPermPartial, Visitable: consts.NodeAccessPermPartial, Answerable: consts.NodeAccessPermPartial}
	dev := []int{int(env.group["dev"])}
	if _, err := env.nodeUC.NodePermissionsEdit(ctx, v1.NodePermissionEditReq{KbId: env.k1.ID, IDs: []string{env.node["F"]}, Permissions: &partial,
		VisibleGroups: &dev, VisitableGroups: &dev, AnswerableGroups: &dev}); err != nil {
		t.Fatal(err)
	}
	env.assertHas("yi sees D before", env.search(env.auth["yi"]), mk(env.tag, "D", "title"))

	if err := env.nodeUC.MoveNode(ctx, &domain.MoveNodeReq{ID: env.node["D"], KbID: env.k1.ID, ParentID: env.node["F"]}); err != nil {
		t.Fatal(err)
	}
	// moving it back out widens: refused without confirmation
	if err := env.nodeUC.MoveNode(ctx, &domain.MoveNodeReq{ID: env.node["D"], KbID: env.k1.ID, ParentID: ""}); !errors.As(err, new(*domain.NodeACLWidenError)) {
		t.Errorf("widening move: %v", err)
	}
	// an older image reads only nodes.permissions and node_auth_groups
	env.must(env.db.Exec("DELETE FROM node_acl_inherits WHERE kb_id = ?", env.k1.ID).Error)

	body, _ := env.listOf("yi")
	env.assertNone("list yi", body, "D")
	r := decode(t, env.do(http.MethodGet, "/share/v1/node/detail?id="+env.node["D"], env.k1.ID, "yi", "").Body.String())
	if r.Success || r.Code != domain.ErrCodeNotFound.Code {
		t.Errorf("detail D yi: %+v", r)
	}
	env.assertNone("search yi", env.search(env.auth["yi"]), "D")
	prompt, events := env.ask(env.auth["yi"], "D")
	env.assertNone("prompt yi", prompt, "D")
	env.assertNone("events yi", events, "D")
	// jia (be, below dev) still gets it
	env.assertHas("detail D jia", env.do(http.MethodGet, "/share/v1/node/detail?id="+env.node["D"], env.k1.ID, "jia", "").Body.String(),
		mk(env.tag, "D", "content"))
}
