//go:build integration

package http_test

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	authv1 "github.com/chaitin/panda-wiki/api/auth/v1"
	"github.com/chaitin/panda-wiki/config"
	"github.com/chaitin/panda-wiki/consts"
	"github.com/chaitin/panda-wiki/domain"
	v1 "github.com/chaitin/panda-wiki/handler/v1"
	"github.com/chaitin/panda-wiki/pkg/wecomauth"
	"github.com/chaitin/panda-wiki/pkg/wecomauth/wecomtest"
	pgrepo "github.com/chaitin/panda-wiki/repo/pg"
	"github.com/chaitin/panda-wiki/usecase"
)

// The department synchronization through the real routes, against a fake
// WeCom: only full control of the knowledge base may switch it, run it or see
// it; synced groups are read-only in every other API; what is shown has no
// private data.
func TestIntegrationDeptSyncAPI(t *testing.T) {
	env := newDeptEnv(t)
	corp := wecomtest.New()
	corp.Update(func(c *wecomtest.Corp) {
		c.Departments[2] = wecomtest.Department{Name: "研发", Parent: 1}
		c.Departments[3] = wecomtest.Department{Name: "后端", Parent: 2}
		for i := range 4 {
			c.Members[fmt.Sprintf("dev%d", i)] = &wecomtest.Member{Name: fmt.Sprintf("研发%d", i), Status: 1, Departments: []int64{2}}
			c.Members[fmt.Sprintf("be%d", i)] = &wecomtest.Member{Name: fmt.Sprintf("后端%d", i), Status: 1, Departments: []int64{3}}
		}
	})
	srv := httptest.NewServer(corp)
	t.Cleanup(srv.Close)
	wecomLogin := domain.AccessSettings{SourceType: consts.SourceTypeWeCom, EnterpriseAuth: domain.EnterpriseAuth{Enabled: true}}
	for _, kb := range []string{env.kbA, env.kbB} {
		env.must(env.db.Model(&domain.KnowledgeBase{}).Where("id = ?", kb).Update("access_settings", wecomLogin).Error)
	}
	nodeRepo := pgrepo.NewNodeRepository(env.db, env.logger)
	authRepo := pgrepo.NewAuthRepo(env.db, env.logger, env.rdb)
	kbRepo := pgrepo.NewKnowledgeBaseRepository(env.db, env.cfg, env.logger, nil)
	nodes := usecase.NewNodeUsecase(nodeRepo, pgrepo.NewNavRepository(env.db, env.logger), nil, nil, nil, nil, nil, nil, env.logger, nil, nil, authRepo, nil, nil)
	v1.NewAuthGroupHandler(env.e, env.base, env.logger, env.auth, usecase.NewAuthGroupUsecase(authRepo, nodes, env.logger))
	wecom := usecase.NewWecomAuthUsecaseWith(config.WecomConfig{CorpID: "ww1", AgentID: "1", Secret: "s", CallbackBaseURL: "https://wiki.it.example"},
		wecomauth.New("ww1", "1", "s", srv.URL, srv.Client()), pgrepo.NewWecomAuthRepo(env.db, env.logger), &deptKV{m: map[string]string{}}, kbRepo, nil, env.logger)
	sync := usecase.NewWecomDeptSyncTester(pgrepo.NewWecomDeptSyncRepo(env.db, env.logger), env.rdb, wecom, nodes, env.logger)
	v1.NewAuthGroupSyncHandler(env.e, env.base, env.logger, env.auth, sync.WecomDeptSyncUsecase)
	auths, err := usecase.NewAuthUsecase(authRepo, env.logger, kbRepo, env.rdb)
	env.must(err)
	v1.NewAuthV1Handler(env.e, env.base, env.logger, auths)
	t.Cleanup(func() {
		sync.Wait()
		for _, m := range []any{&domain.AuthGroup{}, &domain.Auth{}, &domain.WecomDeptSync{}, &domain.WecomDeptGroup{}} {
			env.db.Where("kb_id IN ?", []string{env.kbA, env.kbB}).Delete(m)
		}
	})

	const base = "/api/pro/v1/auth/group"
	send := func(role, method, path string, body map[string]any) deptResp {
		t.Helper()
		b, _ := json.Marshal(body)
		return env.do(role, method, base+path, string(b))
	}
	status := func(role, kb string) (deptResp, authv1.AuthGroupSyncStatusResp) {
		t.Helper()
		r := env.do(role, http.MethodGet, base+"/sync/status?kb_id="+kb, "")
		var s authv1.AuthGroupSyncStatusResp
		if r.Success {
			env.must(json.Unmarshal(r.Data, &s))
		}
		return r, s
	}
	setting := map[string]any{"kb_id": env.kbA, "enabled": true}
	run := map[string]any{"kb_id": env.kbA, "source_type": "wecom"}
	rows := func() int64 {
		var n int64
		env.must(env.db.Model(&domain.WecomDeptSync{}).Where("kb_id = ?", env.kbA).Count(&n).Error)
		return n
	}

	// off by default; nobody without full control switches, runs or sees it
	if r, s := status(roleFull, env.kbA); !r.Success || s.Enabled || !s.Available || s.Status != "" {
		t.Fatalf("before: %s", r.Body)
	}
	for _, role := range []string{roleDoc, roleData, roleFullB, roleNoKB} {
		for what, r := range map[string]deptResp{
			"switch": send(role, http.MethodPatch, "/sync/setting", setting),
			"run":    send(role, http.MethodPost, "/sync", run),
			"status": env.do(role, http.MethodGet, base+"/sync/status?kb_id="+env.kbA, ""),
		} {
			if r.Code != http.StatusForbidden {
				t.Errorf("%s %s: %d %s", role, what, r.Code, r.Body)
			}
		}
	}
	if r := env.do("", http.MethodGet, base+"/sync/status?kb_id="+env.kbA, ""); r.Code != http.StatusUnauthorized {
		t.Errorf("not signed in: %d", r.Code)
	}
	if rows() != 0 {
		t.Fatal("a refused request switched the synchronization on")
	}
	if r := send(roleFull, http.MethodPost, "/sync", run); r.Success || !strings.Contains(r.Message, "请先开启") {
		t.Errorf("run while off: %s", r.Body)
	}
	if r := send(roleFull, http.MethodPost, "/sync", map[string]any{"kb_id": env.kbA, "source_type": "dingtalk"}); r.Success {
		t.Errorf("another source accepted: %s", r.Body)
	}
	if r := send(roleFull, http.MethodPatch, "/sync/setting", map[string]any{"kb_id": env.kbA}); r.Success || rows() != 0 {
		t.Errorf("switch without a value: %s", r.Body)
	}

	// on: the first round runs, the next by hand is limited (HTTP 429)
	if r := send(roleFull, http.MethodPatch, "/sync/setting", setting); !r.Success {
		t.Fatalf("switch on: %s", r.Body)
	}
	sync.Wait()
	r, s := status(roleFull2, env.kbA)
	if s.Status != domain.WecomDeptSyncStatusSuccess || s.Departments != 3 || s.Members != 8 || s.Result.GroupsCreated != 3 || s.Result.MembersJoined != 8 {
		t.Fatalf("first round: %s", r.Body)
	}
	if r := send(roleFull, http.MethodPost, "/sync", run); r.Code != http.StatusTooManyRequests || r.Success {
		t.Errorf("again at once: %d %s", r.Code, r.Body)
	}
	if r := send(roleFull, http.MethodPost, "/sync", map[string]any{"kb_id": env.kbA, "source_type": "wecom", "confirm": "x"}); r.Success || !strings.Contains(r.Message, "重新查看") {
		t.Errorf("confirmed without anything to confirm: %s", r.Body)
	}
	// off and on again at once is not limited: the groups are empty
	if r := send(roleFull, http.MethodPatch, "/sync/setting", map[string]any{"kb_id": env.kbA, "enabled": false}); !r.Success {
		t.Fatalf("switch off: %s", r.Body)
	}
	if r := send(roleFull, http.MethodPatch, "/sync/setting", setting); !r.Success {
		t.Fatalf("switch on again: %s", r.Body)
	}
	sync.Wait()
	if r, s := status(roleFull, env.kbA); s.Status != domain.WecomDeptSyncStatusSuccess || s.Result.GroupsRestored != 3 || s.Result.MembersJoined != 8 {
		t.Fatalf("on again: %s", r.Body)
	}
	if _, s := status(roleFullB, env.kbB); s.Enabled || s.Status != "" {
		t.Errorf("the other knowledge base was switched on: %+v", s)
	}

	// synced groups are read-only everywhere else
	var list authv1.AuthGroupListResp
	env.must(json.Unmarshal(env.do(roleDoc, http.MethodGet, base+"/list?kb_id="+env.kbA, "").Data, &list))
	ids := map[string]uint{}
	for _, g := range list.List {
		ids[g.Name] = g.ID
		if g.SyncID == "" || g.SourceType != consts.SourceTypeWeCom || g.Disabled || g.AuthIDs != nil {
			t.Errorf("listed: %+v", g)
		}
	}
	if len(ids) != 3 || list.List[2].Path != "示例公司/研发/后端" {
		t.Fatalf("groups: %+v", list.List)
	}
	var manual authv1.AuthGroupCreateResp
	env.must(json.Unmarshal(send(roleFull, http.MethodPost, "/create", map[string]any{"kb_id": env.kbA, "name": "手工"}).Data, &manual))
	var someone domain.Auth
	env.must(env.db.Where("kb_id = ? AND union_id = ?", env.kbA, "dev0").First(&someone).Error)
	before := fmt.Sprintf("%+v", groupsOf(t, env, env.kbA))
	for what, r := range map[string]deptResp{
		"rename":              send(roleFull, http.MethodPatch, "/update", map[string]any{"kb_id": env.kbA, "id": ids["研发"], "name": "x"}),
		"add a member":        send(roleFull, http.MethodPatch, "/update", map[string]any{"kb_id": env.kbA, "id": ids["后端"], "add_auth_ids": []uint{someone.ID}}),
		"remove a member":     send(roleFull, http.MethodPatch, "/update", map[string]any{"kb_id": env.kbA, "id": ids["研发"], "remove_auth_ids": []uint{someone.ID}}),
		"replace the members": send(roleFull, http.MethodPatch, "/update", map[string]any{"kb_id": env.kbA, "id": ids["研发"], "auth_ids": []uint{}}),
		"move":                send(roleFull, http.MethodPatch, "/move", map[string]any{"kb_id": env.kbA, "id": ids["后端"]}),
		"move under a manual": send(roleFull, http.MethodPatch, "/move", map[string]any{"kb_id": env.kbA, "id": ids["后端"], "parent_id": manual.ID}),
		"delete":              env.do(roleFull, http.MethodDelete, fmt.Sprintf("%s/delete?kb_id=%s&id=%d", base, env.kbA, ids["后端"]), ""),
		"manual one below":    send(roleFull, http.MethodPatch, "/move", map[string]any{"kb_id": env.kbA, "id": manual.ID, "parent_id": ids["研发"]}),
		"create below":        send(roleFull, http.MethodPost, "/create", map[string]any{"kb_id": env.kbA, "name": "y", "parent_id": ids["研发"]}),
	} {
		if r.Success || !strings.Contains(r.Message, "只读") {
			t.Errorf("%s: %s", what, r.Body)
		}
	}
	if after := fmt.Sprintf("%+v", groupsOf(t, env, env.kbA)); after != before {
		t.Errorf("groups changed:\n%s\n%s", before, after)
	}

	// the members: who never signed in, who is in no department any more
	corp.Update(func(c *wecomtest.Corp) { delete(c.Members, "be3") })
	env.must(env.db.Model(&domain.Auth{}).Where("id = ?", someone.ID).Update("last_login_time", time.Now()).Error)
	sync.Hourly()
	r = env.do(roleFull, http.MethodGet, "/api/v1/auth/get?source_type=wecom&kb_id="+env.kbA, "")
	var got authv1.AuthGetResp
	env.must(json.Unmarshal(r.Data, &got))
	if len(got.Auths) != 8 {
		t.Fatalf("members: %s", r.Body)
	}
	for _, a := range got.Auths {
		if a.NeverLoggedIn != (a.ID != someone.ID) || a.OutOfSync != (a.Account == "be3") || a.Account == "" {
			t.Errorf("member: %+v", a)
		}
	}
	if got.Auths[0].ID != someone.ID {
		t.Error("people who signed in are not listed first")
	}
	_, s = status(roleFull, env.kbA)
	if s.Trigger != domain.WecomDeptSyncTriggerSchedule || s.Result.MembersLeft != 1 {
		t.Errorf("hourly round: %+v", s)
	}
	d := env.do(roleFull, http.MethodGet, fmt.Sprintf("%s/detail?kb_id=%s&id=%d", base, env.kbA, ids["研发"]), "")
	shown := strings.ToLower(r.Body + d.Body)
	for _, a := range got.Auths {
		for _, p := range wecomtest.Private(a.Account) {
			if strings.Contains(shown, p) {
				t.Errorf("%s shown", p)
			}
		}
	}

	// a large reduction, confirmed through the API
	corp.Update(func(c *wecomtest.Corp) {
		delete(c.Departments, 3)
		for i := range 3 {
			delete(c.Members, fmt.Sprintf("be%d", i))
		}
	})
	sync.Hourly()
	r, s = status(roleFull, env.kbA)
	if s.Reason != domain.WecomDeptSyncReasonDrop || s.Pending == nil || s.Pending.RemovedMembers != 3 || s.Message == "" || s.Members != 7 {
		t.Fatalf("held back: %s", r.Body)
	}
	if r := send(roleDoc, http.MethodPost, "/sync", map[string]any{"kb_id": env.kbA, "source_type": "wecom", "confirm": s.Pending.Token}); r.Code != http.StatusForbidden {
		t.Errorf("confirmed without full control: %d", r.Code)
	}
	if r := send(roleFull, http.MethodPost, "/sync", map[string]any{"kb_id": env.kbA, "source_type": "wecom", "confirm": s.Pending.Token}); !r.Success {
		t.Fatalf("confirm: %s", r.Body)
	}
	sync.Wait()
	if r, s = status(roleFull, env.kbA); s.Status != domain.WecomDeptSyncStatusSuccess || s.Result.GroupsDisabled != 1 || s.Pending != nil {
		t.Fatalf("confirmed: %s", r.Body)
	}
	env.must(json.Unmarshal(env.do(roleDoc, http.MethodGet, base+"/list?kb_id="+env.kbA, "").Data, &list))
	for _, g := range list.List {
		if g.Disabled != (g.ID == ids["后端"]) || (g.Disabled && g.Count != 0) {
			t.Errorf("disabled: %+v", g)
		}
	}

	// off again: only full control
	off := map[string]any{"kb_id": env.kbA, "enabled": false}
	if r := send(roleDoc, http.MethodPatch, "/sync/setting", off); r.Code != http.StatusForbidden {
		t.Errorf("switched off without full control: %d", r.Code)
	}
	if r := send(roleFull, http.MethodPatch, "/sync/setting", off); !r.Success {
		t.Fatalf("switch off: %s", r.Body)
	}
	if _, s := status(roleFull, env.kbA); s.Enabled {
		t.Error("still on")
	}
}

func groupsOf(t *testing.T, env *deptEnv, kb string) []domain.AuthGroup {
	t.Helper()
	var groups []domain.AuthGroup
	env.must(env.db.Select("id", "name", "parent_id", "position", "auth_ids").Where("kb_id = ?", kb).Order("id").Find(&groups).Error)
	for i := range groups {
		if p := groups[i].ParentID; p != nil {
			groups[i].Position += float64(*p) * 1e6 // shown by value, not by address
			groups[i].ParentID = nil
		}
	}
	return groups
}
