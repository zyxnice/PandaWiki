//go:build integration

package http_test

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	authv1 "github.com/chaitin/panda-wiki/api/auth/v1"
	"github.com/chaitin/panda-wiki/consts"
	"github.com/chaitin/panda-wiki/domain"
	v1 "github.com/chaitin/panda-wiki/handler/v1"
	pgrepo "github.com/chaitin/panda-wiki/repo/pg"
	"github.com/chaitin/panda-wiki/usecase"
)

// The user group API through the real routes and permission checks:
//
//  44. only full control changes groups; document management reads them
//     (without the members), data operation gets nothing
//  45. groups, members and documents of another knowledge base are
//     refused and left unchanged
func TestIntegrationAuthGroupAPI(t *testing.T) {
	env := newDeptEnv(t)
	nodeRepo := pgrepo.NewNodeRepository(env.db, env.logger)
	authRepo := pgrepo.NewAuthRepo(env.db, env.logger, env.rdb)
	nodes := usecase.NewNodeUsecase(nodeRepo, pgrepo.NewNavRepository(env.db, env.logger), nil, nil, nil, nil, nil, nil, env.logger, nil, nil, authRepo, nil, nil)
	v1.NewAuthGroupHandler(env.e, env.base, env.logger, env.auth, usecase.NewAuthGroupUsecase(authRepo, nodes, env.logger))
	t.Cleanup(func() {
		env.db.Where("kb_id IN ?", []string{env.kbA, env.kbB}).Delete(&domain.AuthGroup{})
		env.db.Where("kb_id IN ?", []string{env.kbA, env.kbB}).Delete(&domain.Auth{})
	})
	mkAuth := func(kb, name string, src consts.SourceType) uint {
		a := &domain.Auth{KBID: kb, UnionID: name + "-" + kb, SourceType: src, LastLoginTime: time.Now(), UserInfo: domain.AuthUserInfo{Username: name}}
		env.must(env.db.Create(a).Error)
		return a.ID
	}
	alice := mkAuth(env.kbA, "alice", consts.SourceTypeWeCom)
	bot := mkAuth(env.kbA, "bot", consts.SourceTypeDingtalkBot)
	bobB := mkAuth(env.kbB, "bob", consts.SourceTypeWeCom)

	post := func(role, method, path string, body map[string]any) deptResp {
		t.Helper()
		b, _ := json.Marshal(body)
		return env.do(role, method, path, string(b))
	}
	refused := func(what string, r deptResp) {
		t.Helper()
		if r.Success {
			t.Errorf("%s: accepted: %s", what, r.Body)
		}
	}
	ok := func(what string, r deptResp) deptResp {
		t.Helper()
		if !r.Success {
			t.Fatalf("%s: %d %s", what, r.Code, r.Body)
		}
		return r
	}

	// 44: document management and data operation cannot change groups
	for _, role := range []string{roleDoc, roleData, roleNoKB} {
		r := post(role, http.MethodPost, "/api/pro/v1/auth/group/create", map[string]any{"kb_id": env.kbA, "name": "x", "ids": []uint{alice}})
		if r.Code != http.StatusForbidden {
			t.Errorf("%s create: %d %s", role, r.Code, r.Body)
		}
	}
	var created authv1.AuthGroupCreateResp
	r := ok("create", post(roleFull, http.MethodPost, "/api/pro/v1/auth/group/create", map[string]any{"kb_id": env.kbA, "name": "研发", "ids": []uint{alice, bot}}))
	env.must(json.Unmarshal(r.Data, &created))
	dev := created.ID
	r = ok("create child", post(roleFull, http.MethodPost, "/api/pro/v1/auth/group/create", map[string]any{"kb_id": env.kbA, "name": "后端", "parent_id": dev}))
	env.must(json.Unmarshal(r.Data, &created))
	be := created.ID
	for _, c := range []struct {
		role, method, path string
		body               map[string]any
	}{
		{roleDoc, http.MethodPatch, "/api/pro/v1/auth/group/update", map[string]any{"kb_id": env.kbA, "id": dev, "name": "hijack"}},
		{roleDoc, http.MethodPatch, "/api/pro/v1/auth/group/move", map[string]any{"kb_id": env.kbA, "id": be}},
		{roleData, http.MethodPatch, "/api/pro/v1/auth/group/update", map[string]any{"kb_id": env.kbA, "id": dev, "add_auth_ids": []uint{alice}}},
	} {
		if r := post(c.role, c.method, c.path, c.body); r.Code != http.StatusForbidden {
			t.Errorf("%s %s: %d %s", c.role, c.path, r.Code, r.Body)
		}
	}
	if r := env.do(roleDoc, http.MethodDelete, fmt.Sprintf("/api/pro/v1/auth/group/delete?kb_id=%s&id=%d", env.kbA, be), ""); r.Code != http.StatusForbidden {
		t.Errorf("doc delete: %d %s", r.Code, r.Body)
	}
	if r := env.do(roleData, http.MethodGet, "/api/pro/v1/auth/group/list?kb_id="+env.kbA, ""); r.Code != http.StatusForbidden {
		t.Errorf("data list: %d %s", r.Code, r.Body)
	}

	// reading: document management sees the groups and counts, not who
	// the members are
	var list authv1.AuthGroupListResp
	env.must(json.Unmarshal(ok("doc list", env.do(roleDoc, http.MethodGet, "/api/pro/v1/auth/group/list?kb_id="+env.kbA+"&page=1&per_page=100", "")).Data, &list))
	if list.Total != 2 || list.List[0].Path != "研发" || list.List[1].Path != "研发/后端" || list.List[0].Count != 2 || list.List[0].AuthIDs != nil {
		t.Errorf("doc list: %+v", list)
	}
	// the bot in dev is shown to whoever grants documents to dev
	if fmt.Sprint(list.List[0].Bots) != "[dingtalk_bot]" || len(list.List[1].Bots) != 0 {
		t.Errorf("bots: %v / %v", list.List[0].Bots, list.List[1].Bots)
	}
	env.must(json.Unmarshal(ok("full list", env.do(roleFull, http.MethodGet, "/api/pro/v1/auth/group/list?kb_id="+env.kbA, "")).Data, &list))
	if len(list.List[0].AuthIDs) != 2 {
		t.Errorf("full list members: %+v", list.List[0])
	}
	var detail authv1.AuthGroupDetailResp
	env.must(json.Unmarshal(ok("doc detail", env.do(roleDoc, http.MethodGet, fmt.Sprintf("/api/pro/v1/auth/group/detail?kb_id=%s&id=%d", env.kbA, dev), "")).Data, &detail))
	if detail.Auths != nil || detail.Count != 2 || len(detail.Children) != 1 {
		t.Errorf("doc detail: %+v", detail)
	}
	r = ok("full detail", env.do(roleFull, http.MethodGet, fmt.Sprintf("/api/pro/v1/auth/group/detail?kb_id=%s&id=%d", env.kbA, dev), ""))
	env.must(json.Unmarshal(r.Data, &detail))
	if len(detail.Auths) != 2 || !strings.Contains(r.Body, "alice") {
		t.Errorf("full detail: %s", r.Body)
	}
	var tree authv1.AuthGroupTreeResp
	env.must(json.Unmarshal(ok("tree", env.do(roleDoc, http.MethodGet, "/api/pro/v1/auth/group/tree?kb_id="+env.kbA, "")).Data, &tree))
	if len(tree.List) != 1 || len(tree.List[0].Children) != 1 || tree.List[0].Children[0].Level != 1 {
		t.Errorf("tree: %+v", tree)
	}

	// 45: full control of B reaches nothing of A, even with B's kb_id
	if r := env.do(roleFullB, http.MethodGet, "/api/pro/v1/auth/group/list?kb_id="+env.kbA, ""); r.Code != http.StatusForbidden {
		t.Errorf("B lists A: %d", r.Code)
	}
	for _, c := range []struct {
		method, path string
		body         map[string]any
	}{
		{http.MethodPatch, "/api/pro/v1/auth/group/update", map[string]any{"kb_id": env.kbB, "id": dev, "name": "hijack", "add_auth_ids": []uint{bobB}}},
		{http.MethodPatch, "/api/pro/v1/auth/group/move", map[string]any{"kb_id": env.kbB, "id": be}},
		{http.MethodPost, "/api/pro/v1/auth/group/create", map[string]any{"kb_id": env.kbB, "name": "x", "parent_id": dev}},
		{http.MethodPost, "/api/pro/v1/auth/group/create", map[string]any{"kb_id": env.kbB, "name": "x", "ids": []uint{alice}}},
	} {
		refused("B: "+c.path, post(roleFullB, c.method, c.path, c.body))
	}
	refused("B detail", env.do(roleFullB, http.MethodGet, fmt.Sprintf("/api/pro/v1/auth/group/detail?kb_id=%s&id=%d", env.kbB, dev), ""))
	refused("B delete", env.do(roleFullB, http.MethodDelete, fmt.Sprintf("/api/pro/v1/auth/group/delete?kb_id=%s&id=%d", env.kbB, be), ""))
	// A's full control cannot add B's member either
	refused("A adds B's member", post(roleFull, http.MethodPatch, "/api/pro/v1/auth/group/update", map[string]any{"kb_id": env.kbA, "id": dev, "add_auth_ids": []uint{bobB}}))
	var g domain.AuthGroup
	env.must(env.db.Where("id = ?", dev).First(&g).Error)
	if g.Name != "研发" || len(g.AuthIDs) != 2 {
		t.Errorf("A's group changed: %+v", g)
	}
	if err := env.db.Where("id = ?", be).First(&domain.AuthGroup{}).Error; err != nil {
		t.Errorf("A's sub-group deleted: %v", err)
	}

	// changes by full control: members added and removed, moved, deleted
	ok("update", post(roleFull, http.MethodPatch, "/api/pro/v1/auth/group/update", map[string]any{"kb_id": env.kbA, "id": be, "name": "后端组", "add_auth_ids": []uint{alice}}))
	refused("cycle", post(roleFull, http.MethodPatch, "/api/pro/v1/auth/group/move", map[string]any{"kb_id": env.kbA, "id": dev, "parent_id": be}))
	refused("delete with sub-group", env.do(roleFull, http.MethodDelete, fmt.Sprintf("/api/pro/v1/auth/group/delete?kb_id=%s&id=%d", env.kbA, dev), ""))
	ok("move to top", post(roleFull, http.MethodPatch, "/api/pro/v1/auth/group/move", map[string]any{"kb_id": env.kbA, "id": be, "prev_id": dev}))
	var del authv1.AuthGroupDeleteResp
	env.must(json.Unmarshal(ok("delete", env.do(roleFull, http.MethodDelete, fmt.Sprintf("/api/pro/v1/auth/group/delete?kb_id=%s&id=%d", env.kbA, be), "")).Data, &del))
	if del.NodeCount != 0 {
		t.Errorf("delete: %+v", del)
	}
	ok("delete dev", env.do(roleFull, http.MethodDelete, fmt.Sprintf("/api/pro/v1/auth/group/delete?kb_id=%s&id=%d", env.kbA, dev), ""))
}
