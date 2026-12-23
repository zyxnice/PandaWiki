//go:build integration

package http_test

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	nodev1 "github.com/chaitin/panda-wiki/api/node/v1"
	"github.com/chaitin/panda-wiki/domain"
	v1 "github.com/chaitin/panda-wiki/handler/v1"
	pgrepo "github.com/chaitin/panda-wiki/repo/pg"
	"github.com/chaitin/panda-wiki/usecase"
)

// Document and folder permissions through the admin routes: inheritance
// shown on the permission page, a widening edit or move answered with code
// 40010 and the impact (nothing written) until confirmed, invalid levels
// refused, and nodes, groups and copies of another knowledge base refused
// (45).
func TestIntegrationNodeACLAPI(t *testing.T) {
	env := newDeptEnv(t)
	db := env.db
	nodeRepo := pgrepo.NewNodeRepository(db, env.logger)
	navRepo := pgrepo.NewNavRepository(db, env.logger)
	authRepo := pgrepo.NewAuthRepo(db, env.logger, env.rdb)
	nodes := usecase.NewNodeUsecase(nodeRepo, navRepo, nil, nil, nil, nil, nil, nil, env.logger, nil, nil, authRepo, nil, nil)
	v1.NewNodeHandler(env.base, env.e, nodes, env.auth, env.logger)
	navA, navB := uuid.NewString(), uuid.NewString()
	env.must(db.Create(&domain.Nav{ID: navA, KbID: env.kbA, Name: "a"}).Error)
	env.must(db.Create(&domain.Nav{ID: navB, KbID: env.kbB, Name: "b"}).Error)
	devGroup := &domain.AuthGroup{Name: "dev", KbID: env.kbA, CreatedAt: time.Now(), UpdatedAt: time.Now()}
	otherGroup := &domain.AuthGroup{Name: "other", KbID: env.kbB, CreatedAt: time.Now(), UpdatedAt: time.Now()}
	env.must(db.Create(devGroup).Error)
	env.must(db.Create(otherGroup).Error)
	t.Cleanup(func() {
		var ids []string
		db.Model(&domain.Node{}).Where("kb_id IN ?", []string{env.kbA, env.kbB}).Pluck("id", &ids)
		db.Where("node_id IN ?", ids).Delete(&domain.NodeAuthGroup{})
		db.Where("kb_id IN ?", []string{env.kbA, env.kbB}).Delete(&domain.NodeACLInherit{})
		db.Where("kb_id IN ?", []string{env.kbA, env.kbB}).Delete(&domain.Node{})
		db.Where("kb_id IN ?", []string{env.kbA, env.kbB}).Delete(&domain.Nav{})
		db.Where("kb_id IN ?", []string{env.kbA, env.kbB}).Delete(&domain.AuthGroup{})
	})

	call := func(role, method, path string, body any) deptResp {
		t.Helper()
		b := ""
		if body != nil {
			raw, _ := json.Marshal(body)
			b = string(raw)
		}
		return env.do(role, method, path, b)
	}
	code := func(r deptResp) int {
		var c struct {
			Code int `json:"code"`
		}
		_ = json.Unmarshal([]byte(r.Body), &c)
		return c.Code
	}
	ok := func(what string, r deptResp) deptResp {
		t.Helper()
		if !r.Success {
			t.Fatalf("%s: %d %s", what, r.Code, r.Body)
		}
		return r
	}
	create := func(kb, nav, parent string, typ domain.NodeType, copyFrom string) string {
		t.Helper()
		role := roleDoc
		if kb == env.kbB {
			role = roleFullB
		}
		r := ok("create", call(role, http.MethodPost, "/api/v1/node", map[string]any{"kb_id": kb, "nav_id": nav, "parent_id": parent, "type": typ,
			"name": "n", "copy_from": copyFrom}))
		var out struct {
			ID string `json:"id"`
		}
		env.must(json.Unmarshal(r.Data, &out))
		return out.ID
	}
	permission := func(id string) nodev1.NodePermissionResp {
		t.Helper()
		r := ok("permission", call(roleDoc, http.MethodGet, "/api/v1/node/permission?kb_id="+env.kbA+"&id="+id, nil))
		var p nodev1.NodePermissionResp
		env.must(json.Unmarshal(r.Data, &p))
		return p
	}
	widen := func(what string, r deptResp, widened int) domain.NodeACLImpact {
		t.Helper()
		var impact domain.NodeACLImpact
		_ = json.Unmarshal(r.Data, &impact)
		if r.Success || code(r) != domain.ErrCodeNodeACLWiden.Code || impact.Widened != widened || impact.Token == "" {
			t.Fatalf("%s: want 40010 with %d widened: %s", what, widened, r.Body)
		}
		return impact
	}
	all := func(level string) map[string]string {
		return map[string]string{"visible": level, "visitable": level, "answerable": level}
	}
	dev := []uint{devGroup.ID}

	f := create(env.kbA, navA, "", domain.NodeTypeFolder, "")
	d := create(env.kbA, navA, f, domain.NodeTypeDocument, "")
	r := ok("restrict folder", call(roleDoc, http.MethodPatch, "/api/v1/node/permission/edit", map[string]any{"kb_id": env.kbA, "ids": []string{f},
		"permissions": all("partial"), "visible_groups": dev, "visitable_groups": dev, "answerable_groups": dev}))
	if !strings.Contains(string(r.Data), `"changed":2`) {
		t.Errorf("restrict folder: %s", r.Data)
	}
	p := permission(d)
	if !p.Inherit || p.InheritFrom == nil || p.InheritFrom.ID != f || p.Permissions.Visitable != "partial" || len(p.VisitableGroups) != 1 {
		t.Errorf("permission of d: %+v", p)
	}
	if p := permission(f); p.Inherit || p.InheritFrom != nil || p.ParentID != "" || p.Name != "n" {
		t.Errorf("permission of f: %+v", p)
	}
	if p := permission(d); p.ParentID != f {
		t.Errorf("parent of d: %+v", p)
	}

	// widening: 40010 with the impact, nothing written; then confirmed
	r = call(roleDoc, http.MethodPatch, "/api/v1/node/permission/edit", map[string]any{"kb_id": env.kbA, "ids": []string{f}, "permissions": all("open")})
	var impact domain.NodeACLImpact
	_ = json.Unmarshal(r.Data, &impact)
	if r.Success || code(r) != domain.ErrCodeNodeACLWiden.Code || impact.Widened != 2 {
		t.Errorf("widening edit: %s", r.Body)
	}
	if p := permission(d); p.Permissions.Visitable != "partial" {
		t.Errorf("refused edit was written: %+v", p.Permissions)
	}
	for _, m := range []struct {
		path string
		body map[string]any
	}{
		{"/api/v1/node/move", map[string]any{"kb_id": env.kbA, "id": d, "parent_id": ""}},
		{"/api/v1/node/batch_move", map[string]any{"kb_id": env.kbA, "ids": []string{d}, "parent_id": ""}},
		{"/api/v1/node/move/nav", map[string]any{"kb_id": env.kbA, "ids": []string{d}, "nav_id": navA}},
	} {
		r := call(roleDoc, http.MethodPost, m.path, m.body)
		if r.Success || code(r) != domain.ErrCodeNodeACLWiden.Code {
			t.Errorf("%s: %s", m.path, r.Body)
		}
	}
	if p := permission(d); p.Permissions.Visitable != "partial" || !p.Inherit {
		t.Errorf("refused moves were written: %+v", p)
	}
	// a copy of the inheriting document to the top level lets more people
	// in than the original: confirmed like a move
	cp := map[string]any{"kb_id": env.kbA, "nav_id": navA, "type": domain.NodeTypeDocument, "name": "copy", "copy_from": d}
	imp := widen("copy to the top level", call(roleDoc, http.MethodPost, "/api/v1/node", cp), 1)
	cp["confirm_widen"] = imp.Token
	var copied struct {
		ID string `json:"id"`
	}
	env.must(json.Unmarshal(ok("confirmed copy", call(roleDoc, http.MethodPost, "/api/v1/node", cp)).Data, &copied))
	if p := permission(copied.ID); p.Permissions.Visitable != "open" {
		t.Errorf("confirmed copy: %+v", p.Permissions)
	}
	// a copy in the same folder gets the same permissions: no question
	create(env.kbA, navA, f, domain.NodeTypeDocument, d)

	mv := map[string]any{"kb_id": env.kbA, "id": d, "parent_id": ""}
	if r := call(roleDoc, http.MethodPost, "/api/v1/node/move", map[string]any{"kb_id": env.kbA, "id": d, "parent_id": "", "confirm_widen": "made-up"}); code(r) != domain.ErrCodeNodeACLWiden.Code {
		t.Errorf("move with a made-up token: %s", r.Body)
	}
	mv["confirm_widen"] = widen("move", call(roleDoc, http.MethodPost, "/api/v1/node/move", mv), 1).Token
	ok("confirmed move", call(roleDoc, http.MethodPost, "/api/v1/node/move", mv))
	if p := permission(d); p.Permissions.Visitable != "open" {
		t.Errorf("confirmed move: %+v", p.Permissions)
	}
	// the confirmation holds for what was shown: a document added to the
	// folder in between is asked about again
	ed := map[string]any{"kb_id": env.kbA, "ids": []string{f}, "permissions": all("open")}
	ed["confirm_widen"] = widen("open the folder", call(roleDoc, http.MethodPatch, "/api/v1/node/permission/edit", ed), 2).Token
	create(env.kbA, navA, f, domain.NodeTypeDocument, "")
	ed["confirm_widen"] = widen("open the folder, stale confirmation", call(roleDoc, http.MethodPatch, "/api/v1/node/permission/edit", ed), 3).Token
	ok("confirmed edit", call(roleDoc, http.MethodPatch, "/api/v1/node/permission/edit", ed))

	// invalid levels, missing levels
	for _, body := range []map[string]any{
		{"kb_id": env.kbA, "ids": []string{d}, "permissions": map[string]string{"visible": "inherit", "visitable": "open", "answerable": "open"}},
		{"kb_id": env.kbA, "ids": []string{d}},
		{"kb_id": env.kbA, "ids": []string{d}, "permissions": map[string]string{"visible": "open"}},
	} {
		if r := call(roleDoc, http.MethodPatch, "/api/v1/node/permission/edit", body); r.Success || r.Code != http.StatusOK {
			t.Errorf("invalid edit %v: %d %s", body, r.Code, r.Body)
		}
	}

	// 45: another knowledge base's group, node and copy source
	if r := call(roleDoc, http.MethodPatch, "/api/v1/node/permission/edit", map[string]any{"kb_id": env.kbA, "ids": []string{d},
		"permissions": all("partial"), "visitable_groups": []uint{otherGroup.ID}}); r.Success {
		t.Errorf("other knowledge base's group: %s", r.Body)
	}
	nodeB := create(env.kbB, navB, "", domain.NodeTypeDocument, "")
	if r := call(roleDoc, http.MethodPatch, "/api/v1/node/permission/edit", map[string]any{"kb_id": env.kbA, "ids": []string{nodeB},
		"permissions": all("closed")}); r.Success {
		t.Errorf("other knowledge base's node: %s", r.Body)
	}
	var got domain.Node
	env.must(db.Where("id = ?", nodeB).First(&got).Error)
	if got.Permissions.Visitable != "open" {
		t.Errorf("other knowledge base's node changed: %+v", got.Permissions)
	}
	if r := call(roleDoc, http.MethodPost, "/api/v1/node", map[string]any{"kb_id": env.kbA, "nav_id": navA, "type": domain.NodeTypeDocument,
		"name": "x", "copy_from": nodeB}); r.Success {
		t.Errorf("copy of another knowledge base's node: %s", r.Body)
	}
	// a copy of a document with its own permissions keeps them
	ok("close d", call(roleDoc, http.MethodPatch, "/api/v1/node/permission/edit", map[string]any{"kb_id": env.kbA, "ids": []string{d},
		"permissions": all("closed")}))
	c := create(env.kbA, navA, f, domain.NodeTypeDocument, d)
	if p := permission(c); p.Inherit || p.Permissions.Visitable != "closed" {
		t.Errorf("copy: %+v", p)
	}
}
