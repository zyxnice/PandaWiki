//go:build integration

package http_test

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/go-playground/validator"
	"github.com/google/uuid"
	"github.com/labstack/echo/v4"

	"github.com/chaitin/panda-wiki/config"
	"github.com/chaitin/panda-wiki/consts"
	"github.com/chaitin/panda-wiki/domain"
	"github.com/chaitin/panda-wiki/handler"
	v1 "github.com/chaitin/panda-wiki/handler/v1"
	"github.com/chaitin/panda-wiki/pkg/captcha"
	"github.com/chaitin/panda-wiki/pkg/wecomauth"
	pgrepo "github.com/chaitin/panda-wiki/repo/pg"
	pwhttp "github.com/chaitin/panda-wiki/server/http"
	"github.com/chaitin/panda-wiki/usecase"
)

// TestIntegrationDeptKBWecomPicker: picking members from the WeCom directory
// and adding several at once, through the real routes, usecase and
// database, against a fake WeCom: who may use it, that only userid, name
// and department names come back, same names told apart, departments,
// members already added or not active, partial failures and WeCom failures.
func TestIntegrationDeptKBWecomPicker(t *testing.T) {
	env := newDeptEnv(t)
	A := env.kbA
	sfx := strings.ToLower(uuid.NewString()[:8])
	boss, zs1, zs2, li, off, gone, wang := "itboss"+sfx, "itzs1"+sfx, "itzs2"+sfx, "itli"+sfx, "itoff"+sfx, "itgone"+sfx, "itwang"+sfx
	all := []string{boss, zs1, zs2, li, off, gone, wang}
	wc := &fakeWecom{
		status: map[string]int{boss: 1, zs1: 1, zs2: 1, li: 1, off: 2, gone: 5, wang: 1},
		depts: []map[string]any{
			{"id": 1, "name": "示例公司", "parentid": 0, "order": 100},
			{"id": 2, "name": "研发中心", "parentid": 1, "order": 50},
			{"id": 3, "name": "前端组", "parentid": 2, "order": 10},
			{"id": 4, "name": "销售部", "parentid": 1, "order": 40},
		},
		deptMembers: map[string][]string{"1": {boss}, "3": {zs1, off}, "4": {zs2, li, gone, wang}},
		names:       map[string]string{zs1: "张三" + sfx, zs2: "张三" + sfx, off: "张三" + sfx, gone: "张三" + sfx, li: "李四" + sfx, wang: "王五" + sfx, boss: "老板" + sfx},
	}
	srv := wc.serve(t)
	t.Cleanup(func() {
		var ids []string
		accounts := make([]string, 0, len(all))
		for _, id := range all {
			accounts = append(accounts, "wecom:"+id)
		}
		env.db.Model(&domain.User{}).Where("account IN ?", accounts).Pluck("id", &ids)
		env.db.Where("user_id IN ?", ids).Delete(&domain.KBUsers{})
		env.db.Where("user_id IN ?", ids).Delete(&domain.UserIdentity{})
		env.db.Where("id IN ?", ids).Delete(&domain.User{})
	})
	userUsecase, err := usecase.NewUserUsecase(pgrepo.NewUserRepository(env.db, env.logger), env.logger, env.cfg)
	env.must(err)
	repo := pgrepo.NewWecomAuthRepo(env.db, env.logger)
	uc := usecase.NewWecomAuthUsecaseWith(config.WecomConfig{CorpID: "ww1", AgentID: "1000002", Secret: "s", CallbackBaseURL: "https://wiki.it.example",
		AdminConsoleURL: "https://admin.it.example", AdminUserIDs: []string{boss}},
		wecomauth.New("ww1", "1000002", "s", srv.URL, srv.Client()),
		repo, &deptKV{m: map[string]string{}}, pgrepo.NewKnowledgeBaseRepository(env.db, env.cfg, env.logger, nil),
		userUsecase.GenerateToken, env.logger)
	usecase.SetConsoleMemberStoreForTest(uc, repo)
	v1.NewWecomLoginHandler(env.e, env.base, env.logger, uc, env.rdb)

	search := func(by, kb, keyword string, dept int) deptResp {
		q := url.Values{"kb_id": {kb}, "keyword": {keyword}}
		if dept != 0 {
			q.Set("department_id", strconv.Itoa(dept))
		}
		return env.do(by, "GET", "/api/v1/knowledge_base/user/invite/wecom/directory/members?"+q.Encode(), "")
	}
	members := func(r deptResp) v1.WecomDirectoryMembersResp {
		t.Helper()
		var m v1.WecomDirectoryMembersResp
		if !r.Success || json.Unmarshal(r.Data, &m) != nil {
			t.Fatalf("members: %d %s", r.Code, r.Body)
		}
		return m
	}
	// nothing personal beyond userid, name and departments, in any response
	allowed := []string{"wecom_userid", "name", "departments", "added", "admin"}
	noPrivate := func(r deptResp) {
		t.Helper()
		for _, v := range privateFields {
			if strings.Contains(r.Body, v.(string)) {
				t.Fatalf("personal field %q in the response: %s", v, r.Body)
			}
		}
		var raw struct {
			Members []map[string]json.RawMessage `json:"members"`
		}
		_ = json.Unmarshal(r.Data, &raw)
		for _, m := range raw.Members {
			for k := range m {
				if !slices.Contains(allowed, k) {
					t.Fatalf("field %q returned for a member: %s", k, r.Body)
				}
			}
		}
	}

	// only full control of the knowledge base
	for _, by := range []string{roleDoc, roleData, roleFullB, roleNoKB} {
		if r := search(by, A, "张三", 0); r.Code != http.StatusForbidden {
			t.Errorf("%s searching for A: status %d", by, r.Code)
		}
		if r := env.do(by, "GET", "/api/v1/knowledge_base/user/invite/wecom/directory?kb_id="+A, ""); r.Code != http.StatusForbidden {
			t.Errorf("%s reading the directory for A: status %d", by, r.Code)
		}
		if r := env.do(by, "POST", "/api/v1/knowledge_base/user/invite/wecom/batch", `{"kb_id":"`+A+`","wecom_userids":["`+wang+`"],"perm":"doc_manage"}`); r.Code != http.StatusForbidden {
			t.Errorf("%s adding to A: status %d", by, r.Code)
		}
	}
	if r := env.do(roleFull, "POST", "/api/v1/knowledge_base/user/invite/wecom/batch", `{"kb_id":"`+env.kbB+`","wecom_userids":["`+wang+`"],"perm":"doc_manage"}`); r.Code != http.StatusForbidden {
		t.Errorf("full control of A adding to B: status %d", r.Code)
	}

	// the departments
	r := env.do(roleFull, "GET", "/api/v1/knowledge_base/user/invite/wecom/directory?kb_id="+A, "")
	var dir v1.WecomDirectoryResp
	if !r.Success || json.Unmarshal(r.Data, &dir) != nil {
		t.Fatalf("directory: %s", r.Body)
	}
	var depts []string
	for _, d := range dir.Departments {
		depts = append(depts, d.Name+":"+strconv.Itoa(d.MemberCount))
	}
	// counts include the sub-departments
	if !slices.Equal(depts, []string{"示例公司:7", "研发中心:2", "前端组:2", "销售部:4"}) || dir.MemberCount != 7 || dir.AllInRoot {
		t.Fatalf("directory: %+v", dir)
	}
	noPrivate(r)

	// same name: both shown, told apart by department and userid; the
	// disabled one and the one who left are not shown
	r = search(roleFull, A, "张三"+sfx, 0)
	noPrivate(r)
	got := members(r)
	if len(got.Members) != 2 || got.Matched != 4 {
		t.Fatalf("search 张三: %s", r.Body)
	}
	byID := map[string]v1.WecomDirectoryMember{}
	for _, m := range got.Members {
		byID[m.WecomUserID] = m
	}
	if !slices.Equal(byID[zs1].Departments, []string{"研发中心 / 前端组"}) || !slices.Equal(byID[zs2].Departments, []string{"销售部"}) {
		t.Fatalf("departments: %+v", got.Members)
	}
	// by userid, and the administrator marked
	if m := members(search(roleFull, A, strings.ToUpper(boss), 0)); len(m.Members) != 1 || !m.Members[0].Admin || m.Members[0].Added {
		t.Fatalf("administrator: %+v", m)
	}
	// a department
	r = search(roleFull, A, "", 4)
	noPrivate(r)
	var ids []string
	for _, m := range members(r).Members {
		ids = append(ids, m.WecomUserID)
	}
	slices.Sort(ids)
	if want := []string{li, wang, zs2}; !slices.Equal(ids, want) {
		t.Fatalf("department 4: %v, want %v", ids, want)
	}
	// a department whose members are all in a sub-department
	if m := members(search(roleFull, A, "", 2)); len(m.Members) != 1 || m.Members[0].WecomUserID != zs1 || m.Matched != 2 || m.Truncated {
		t.Fatalf("department 2: %+v", m)
	}

	// several at once, one permission; refusals do not stop the others
	body := `{"kb_id":"` + A + `","perm":"doc_manage","wecom_userids":["` + zs1 + `","` + strings.ToUpper(zs1) + `","` + boss + `","` + gone + `","` + off + `","` + zs2 + `"]}`
	r = env.do(roleFull, "POST", "/api/v1/knowledge_base/user/invite/wecom/batch", body)
	noPrivate(r)
	var batch v1.WecomMemberBatchInviteResp
	if !r.Success || json.Unmarshal(r.Data, &batch) != nil {
		t.Fatalf("batch: %s", r.Body)
	}
	type outcome struct {
		id      string
		success bool
		msg     string
	}
	var outcomes []outcome
	for _, res := range batch.Results {
		outcomes = append(outcomes, outcome{res.WecomUserID, res.Success, res.Message})
		if res.Name != wc.name(res.WecomUserID) {
			t.Errorf("name of %s: %q", res.WecomUserID, res.Name)
		}
	}
	want := []outcome{
		{zs1, true, ""},
		{boss, false, usecase.ErrWecomMemberIsAdmin.Error()},
		{gone, false, usecase.ErrWecomMemberInactive.Error()},
		{off, false, usecase.ErrWecomMemberInactive.Error()},
		{zs2, true, ""},
	}
	if !slices.Equal(outcomes, want) {
		t.Fatalf("batch results: %+v", outcomes)
	}
	for _, id := range []string{zs1, zs2} {
		var perm consts.UserKBPermission
		env.db.Raw(`SELECT kb_users.perm FROM kb_users JOIN users ON users.id = kb_users.user_id WHERE users.account = ? AND kb_users.kb_id = ?`, "wecom:"+id, A).Scan(&perm)
		if perm != consts.UserKBPermissionDocManage {
			t.Errorf("%s: perm %q", id, perm)
		}
	}
	var n int64
	env.db.Model(&domain.User{}).Where("account IN ?", []string{"wecom:" + gone, "wecom:" + off}).Count(&n)
	if n != 0 {
		t.Errorf("%d accounts created for members not active", n)
	}
	// added members are marked; adding again is refused for each
	for _, m := range members(search(roleFull, A, "张三"+sfx, 0)).Members {
		if !m.Added {
			t.Errorf("%s not marked as added", m.WecomUserID)
		}
	}
	r = env.do(roleFull, "POST", "/api/v1/knowledge_base/user/invite/wecom/batch", `{"kb_id":"`+A+`","perm":"doc_manage","wecom_userids":["`+zs1+`"]}`)
	if !r.Success || !strings.Contains(r.Body, usecase.ErrWecomMemberExists.Error()) {
		t.Fatalf("adding again: %s", r.Body)
	}

	// sent again with the same key (idempotency_integration_test.go): answered
	// from memory, until someone who was added has been removed
	key, body := uuid.NewString(), `{"kb_id":"`+A+`","perm":"doc_manage","wecom_userids":["`+li+`","`+gone+`"]}`
	invite := func() (string, bool) {
		t.Helper()
		rec := env.keyed(roleFull, key, "/api/v1/knowledge_base/user/invite/wecom/batch", body)
		return rec.Body.String(), rec.Header().Get("Idempotency-Replayed") != ""
	}
	firstAnswer, _ := invite()
	if again, earlier := invite(); !earlier || again != firstAnswer || !strings.Contains(again, `"success":true,"message":""`) {
		t.Fatalf("sent again: %s", again)
	}
	var account domain.User
	env.must(env.db.Where("account = ?", "wecom:"+li).First(&account).Error)
	if r := env.do(roleFull, "DELETE", "/api/v1/knowledge_base/user/delete?kb_id="+A+"&user_id="+account.ID, ""); !r.Success {
		t.Fatalf("remove: %s", r.Body)
	}
	if again, earlier := invite(); earlier || again != firstAnswer {
		t.Fatalf("sent again after the removal: %v %s", earlier, again)
	}

	// at most 50 at once; a permission is required
	many := make([]string, 51)
	for i := range many {
		many[i] = fmt.Sprintf("itmany%s%02d", sfx, i)
	}
	manyJSON, _ := json.Marshal(many)
	if r := env.do(roleFull, "POST", "/api/v1/knowledge_base/user/invite/wecom/batch", `{"kb_id":"`+A+`","perm":"doc_manage","wecom_userids":`+string(manyJSON)+`}`); r.Success || !strings.Contains(r.Message, "50") {
		t.Errorf("51 members: %s", r.Body)
	}
	if r := env.do(roleFull, "POST", "/api/v1/knowledge_base/user/invite/wecom/batch", `{"kb_id":"`+A+`","perm":"admin","wecom_userids":["`+wang+`"]}`); r.Success {
		t.Errorf("unknown permission accepted: %s", r.Body)
	}

	// at most 100 members per caller and minute, counted per member: two
	// full batches pass, the next member is refused; others are not limited.
	// The limit is per calendar minute: start the three batches well inside one.
	if sec := time.Now().Second(); sec >= 50 {
		time.Sleep(time.Duration(61-sec) * time.Second)
	}
	batchOf := func(by string, ids []string) deptResp {
		b, _ := json.Marshal(ids)
		return env.do(by, "POST", "/api/v1/knowledge_base/user/invite/wecom/batch", `{"kb_id":"`+A+`","perm":"doc_manage","wecom_userids":`+string(b)+`}`)
	}
	for i, ids := range [][]string{many[:50], many[1:]} {
		if r := batchOf(roleFull2, ids); !r.Success {
			t.Fatalf("batch %d of 50: %s", i+1, r.Body)
		}
	}
	if r := batchOf(roleFull2, many[:1]); r.Code != http.StatusTooManyRequests || !strings.Contains(r.Message, "100") {
		t.Errorf("101st member in a minute: status %d %s", r.Code, r.Body)
	}
	if r := batchOf(roleFull, many[:1]); !r.Success {
		t.Errorf("another caller limited: %s", r.Body)
	}

	// the directory was read once (kept 10 minutes)
	wc.mu.Lock()
	reads := wc.deptReads
	wc.mu.Unlock()
	if reads != 1 {
		t.Errorf("directory read %d times", reads)
	}

	// WeCom rate-limits the next read: said so, not "nobody found"
	wc.mu.Lock()
	wc.dirErr = 45009
	wc.mu.Unlock()
	uc2 := usecase.NewWecomAuthUsecaseWith(config.WecomConfig{CorpID: "ww1", AgentID: "1000002", Secret: "s", CallbackBaseURL: "https://wiki.it.example",
		AdminConsoleURL: "https://admin.it.example", AdminUserIDs: []string{boss}},
		wecomauth.New("ww1", "1000002", "s", srv.URL, srv.Client()),
		repo, &deptKV{m: map[string]string{}}, pgrepo.NewKnowledgeBaseRepository(env.db, env.cfg, env.logger, nil),
		userUsecase.GenerateToken, env.logger)
	usecase.SetConsoleMemberStoreForTest(uc2, repo)
	e2 := echo.New()
	e2.Binder = &pwhttp.MyBinder{}
	e2.Validator = testValidator{v: validator.New()}
	v1.NewWecomLoginHandler(e2, handler.NewBaseHandler(e2, env.logger, env.cfg, env.auth, nil, captcha.NewCaptcha()), env.logger, uc2, env.rdb)
	req := httptest.NewRequest("GET", "/api/v1/knowledge_base/user/invite/wecom/directory/members?kb_id="+A+"&keyword="+url.QueryEscape("张三"), nil)
	req.Header.Set(echo.HeaderAuthorization, "Bearer "+env.jwt(roleFull))
	rec := httptest.NewRecorder()
	e2.ServeHTTP(rec, req)
	var limited deptResp
	_ = json.Unmarshal(rec.Body.Bytes(), &limited)
	if limited.Success || !strings.HasPrefix(limited.Message, usecase.ErrWecomDirectoryLimited.Error()) {
		t.Fatalf("rate-limited: %s", rec.Body.String())
	}
}
