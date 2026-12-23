//go:build integration

package http_test

import (
	"bytes"
	"encoding/json"
	"log/slog"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"

	tokenv1 "github.com/chaitin/panda-wiki/api/token/v1"
	"github.com/chaitin/panda-wiki/consts"
	"github.com/chaitin/panda-wiki/domain"
	"github.com/chaitin/panda-wiki/usecase"
)

const (
	permFull = consts.UserKBPermissionFullControl
	permDoc  = consts.UserKBPermissionDocManage
	permData = consts.UserKBPermissionDataOperate
)

func (env *deptEnv) createToken(role, kb, name string, perm consts.UserKBPermission) (id, token string) {
	env.t.Helper()
	b, _ := json.Marshal(tokenv1.APITokenCreateReq{KBID: kb, Name: name, Permission: perm})
	r := env.do(role, "POST", "/api/pro/v1/token/create", string(b))
	var resp tokenv1.APITokenCreateResp
	if err := json.Unmarshal(r.Data, &resp); err != nil || !r.Success || !strings.HasPrefix(resp.Token, domain.APITokenPrefix) || resp.ID == "" {
		env.t.Fatalf("%s creating a token: %s", role, r.Body)
	}
	return resp.ID, resp.Token
}

func (env *deptEnv) listTokens(role, kb string) map[string]tokenv1.APITokenListItem {
	env.t.Helper()
	r := env.do(role, "GET", "/api/pro/v1/token/list?kb_id="+kb, "")
	var items []tokenv1.APITokenListItem
	if err := json.Unmarshal(r.Data, &items); err != nil || !r.Success {
		env.t.Fatalf("%s listing tokens: %s", role, r.Body)
	}
	out := map[string]tokenv1.APITokenListItem{}
	for _, it := range items {
		out[it.ID] = it
	}
	return out
}

// TestIntegrationAPITokenManage: full-control members manage the tokens of
// their knowledge base; a token is shown once, stored hashed, and changing
// or deleting it takes effect on the next request.
func TestIntegrationAPITokenManage(t *testing.T) {
	env := newDeptEnv(t)
	A, B := env.kbA, env.kbB
	detail := func(token string) int {
		return env.doBearer(token, "GET", "/api/v1/knowledge_base/detail?id="+A, "").Code
	}
	appDetail := func(token string) deptResp {
		return env.doBearer(token, "GET", "/api/v1/app/detail?kb_id="+A+"&type=3", "")
	}

	id, token := env.createToken(roleFull, A, " 发布脚本 ", permFull)
	if len(token) != len(domain.APITokenPrefix)+43 {
		t.Fatalf("token of %d characters", len(token))
	}
	var row domain.APIToken
	env.must(env.db.Where("id = ?", id).First(&row).Error)
	if strings.Contains(row.Token, token[len(domain.APITokenPrefix):]) || row.UserID != env.users[roleFull] || row.KbId != A {
		t.Fatalf("stored: %+v (%s)", row, row.Token)
	}
	if _, other := env.createToken(roleFull, A, "另一个", permFull); other == token {
		t.Fatal("two tokens are equal")
	}

	// the list: neither the token nor its stored form
	if r := env.do(roleFull2, "GET", "/api/pro/v1/token/list?kb_id="+A, ""); strings.Contains(r.Body, token[8:40]) || strings.Contains(r.Body, "sha256") || strings.Contains(r.Body, row.Token) {
		t.Fatalf("the list returns the token: %s", r.Body)
	}
	it := env.listTokens(roleFull2, A)[id]
	if it.Name != "发布脚本" || it.TokenTail != token[len(token)-4:] || it.Legacy || it.Permission != permFull || it.EffectivePermission != permFull ||
		it.UserID != env.users[roleFull] || !strings.HasPrefix(it.UserAccount, "it-full-") || it.LastUsedAt != nil || time.Since(it.CreatedAt).Abs() > time.Minute {
		t.Fatalf("list item: %+v", it)
	}
	// last use
	if code := detail(token); code != http.StatusOK {
		t.Fatalf("token refused: %d", code)
	}
	it = env.listTokens(roleFull, A)[id]
	if it.LastUsedAt == nil || time.Since(*it.LastUsedAt).Abs() > time.Minute || it.LastUsedIP == "" {
		t.Fatalf("last use not listed: %+v", it)
	}

	// only full control of this knowledge base, only signed in
	body := `{"kb_id":"` + A + `","name":"x","permission":"data_operate"}`
	for _, role := range []string{roleDoc, roleData, roleFullB, roleNoKB} {
		for _, r := range []deptResp{
			env.do(role, "POST", "/api/pro/v1/token/create", body),
			env.do(role, "GET", "/api/pro/v1/token/list?kb_id="+A, ""),
			env.do(role, "PATCH", "/api/pro/v1/token/update", `{"kb_id":"`+A+`","id":"`+id+`","permission":"data_operate"}`),
			env.do(role, "DELETE", "/api/pro/v1/token/delete?kb_id="+A+"&id="+id, ""),
		} {
			if r.Code != http.StatusForbidden {
				t.Errorf("%s: status %d (%s)", role, r.Code, r.Body)
			}
		}
	}
	for _, r := range []deptResp{
		env.doBearer(token, "POST", "/api/pro/v1/token/create", body),
		env.doBearer(token, "GET", "/api/pro/v1/token/list?kb_id="+A, ""),
		env.doBearer(token, "PATCH", "/api/pro/v1/token/update", `{"kb_id":"`+A+`","id":"`+id+`","name":"x"}`),
		env.doBearer(token, "DELETE", "/api/pro/v1/token/delete?kb_id="+A+"&id="+id, ""),
	} {
		if r.Code != http.StatusForbidden || !strings.Contains(r.Message, "API Token") {
			t.Errorf("a token managing tokens: status %d (%s)", r.Code, r.Body)
		}
	}
	// the token of A through B's head
	for _, r := range []deptResp{
		env.do(roleFullB, "PATCH", "/api/pro/v1/token/update", `{"kb_id":"`+B+`","id":"`+id+`","permission":"data_operate"}`),
		env.do(roleFullB, "DELETE", "/api/pro/v1/token/delete?kb_id="+B+"&id="+id, ""),
	} {
		if r.Success || !strings.Contains(r.Message, "不存在") {
			t.Errorf("token of another knowledge base: %s", r.Body)
		}
	}
	if len(env.listTokens(roleFullB, B)) != 0 {
		t.Error("B lists tokens of A")
	}
	// invalid requests
	for _, b := range []string{
		`{"kb_id":"` + A + `","name":"   ","permission":"full_control"}`,
		`{"kb_id":"` + A + `","name":"` + strings.Repeat("长", 65) + `","permission":"full_control"}`,
		`{"kb_id":"` + A + `","name":"x","permission":"not null"}`,
		`{"kb_id":"` + A + `","name":"x","permission":"admin"}`,
		`{"kb_id":"` + A + `","name":"x"}`,
	} {
		if r := env.do(roleFull, "POST", "/api/pro/v1/token/create", b); r.Success {
			t.Errorf("accepted: %s", b)
		}
	}

	// a permission change is effective on the next request
	if r := appDetail(token); !r.Success || !strings.Contains(r.Body, dingSecret) {
		t.Fatalf("full-control token reading the bot settings: %s", r.Body)
	}
	if r := env.do(roleFull2, "PATCH", "/api/pro/v1/token/update", `{"kb_id":"`+A+`","id":"`+id+`","permission":"doc_manage","name":"只管文档"}`); !r.Success {
		t.Fatalf("update: %s", r.Body)
	}
	if r := appDetail(token); !r.Success || strings.Contains(r.Body, dingSecret) {
		t.Fatalf("document token reading the bot settings: %s", r.Body)
	}
	if it := env.listTokens(roleFull, A)[id]; it.Name != "只管文档" || it.Permission != permDoc || it.UserID != env.users[roleFull] {
		t.Fatalf("after the update: %+v", it)
	}
	// and so is a deletion
	if r := env.do(roleFull2, "DELETE", "/api/pro/v1/token/delete?kb_id="+A+"&id="+id, ""); !r.Success {
		t.Fatalf("delete: %s", r.Body)
	}
	if code := detail(token); code != http.StatusUnauthorized {
		t.Fatalf("deleted token: %d", code)
	}
	if _, ok := env.listTokens(roleFull, A)[id]; ok {
		t.Fatal("deleted token listed")
	}

	// nothing is cached: no request under way can bring a token back
	for _, k := range env.mr.Keys() {
		if strings.Contains(k, "api_token") {
			t.Errorf("cached in Redis: %s", k)
		}
	}
}

// TestIntegrationAPITokenImmediate: requests running all the time while a
// token is demoted and deleted; none that starts afterwards is let through.
func TestIntegrationAPITokenImmediate(t *testing.T) {
	env := newDeptEnv(t)
	A := env.kbA
	for _, legacy := range []bool{false, true} {
		token := env.apiToken(roleFull, A, permFull, legacy)
		var id string
		env.must(env.db.Model(&domain.APIToken{}).Where("token = ?", domain.StoredAPIToken(token)).Pluck("id", &id).Error)
		if legacy {
			// a copy an older image left in Redis
			b, _ := json.Marshal(map[string]any{"id": id, "user_id": env.users[roleFull], "token": token, "kb_id": A, "permission": permFull})
			env.must(env.rdb.Set(t.Context(), "api_token:"+token, b, 30*time.Minute).Err())
		}
		var changed, deleted, stop atomic.Bool
		var late atomic.Int32
		var wg sync.WaitGroup
		for range 6 {
			wg.Add(1)
			go func() {
				defer wg.Done()
				for !stop.Load() {
					wasChanged, wasDeleted := changed.Load(), deleted.Load()
					r := env.doBearer(token, "GET", "/api/v1/app/detail?kb_id="+A+"&type=3", "")
					if wasChanged && strings.Contains(r.Body, dingSecret) || wasDeleted && r.Code != http.StatusUnauthorized {
						late.Add(1)
					}
				}
			}()
		}
		time.Sleep(100 * time.Millisecond)
		if r := env.do(roleFull, "PATCH", "/api/pro/v1/token/update", `{"kb_id":"`+A+`","id":"`+id+`","permission":"doc_manage"}`); !r.Success {
			t.Errorf("update: %s", r.Body)
		}
		changed.Store(true)
		time.Sleep(100 * time.Millisecond)
		if r := env.do(roleFull, "DELETE", "/api/pro/v1/token/delete?kb_id="+A+"&id="+id, ""); !r.Success {
			t.Errorf("delete: %s", r.Body)
		}
		deleted.Store(true)
		time.Sleep(100 * time.Millisecond)
		stop.Store(true)
		wg.Wait()
		if n := late.Load(); n != 0 {
			t.Errorf("legacy %v: %d requests used the old token", legacy, n)
		}
	}
}

// TestIntegrationAPITokenCreator: a token follows its creator: demoted with
// them, refused while their WeCom member is inactive, deleted when they are
// removed.
func TestIntegrationAPITokenCreator(t *testing.T) {
	env := newDeptEnv(t)
	A := env.kbA
	id, token := env.createToken(roleFull, A, "it", permFull)
	bot := func() deptResp {
		return env.doBearer(token, "GET", "/api/v1/app/detail?kb_id="+A+"&type=3", "")
	}
	setPerm := func(perm consts.UserKBPermission) {
		t.Helper()
		if r := env.do(roleAdmin, "PATCH", "/api/v1/knowledge_base/user/update", `{"kb_id":"`+A+`","user_id":"`+env.users[roleFull]+`","perm":"`+string(perm)+`"}`); !r.Success {
			t.Fatalf("set %s: %s", perm, r.Body)
		}
	}
	if r := bot(); !strings.Contains(r.Body, dingSecret) {
		t.Fatalf("before the demotion: %s", r.Body)
	}
	// demoted: the token may do what the creator may now, also in what a
	// response contains
	setPerm(permDoc)
	if r := bot(); !r.Success || strings.Contains(r.Body, dingSecret) {
		t.Errorf("token of a demoted creator reads the bot secret: %s", r.Body)
	}
	if r := env.doBearer(token, "GET", "/api/v1/knowledge_base/detail?id="+A, ""); !r.Success || strings.Contains(r.Body, secretPass) {
		t.Errorf("token of a demoted creator reads the site password: %s", r.Body)
	}
	if it := env.listTokens(roleFull2, A)[id]; it.Permission != permFull || it.EffectivePermission != permDoc {
		t.Errorf("list after the demotion: %+v", it)
	}
	// the permission cannot be put above the creator's by someone else
	if r := env.do(roleFull2, "PATCH", "/api/pro/v1/token/update", `{"kb_id":"`+A+`","id":"`+id+`","permission":"data_operate"}`); r.Success || !strings.Contains(r.Message, "创建人") {
		t.Errorf("permission the creator does not have: %s", r.Body)
	}
	setPerm(permData)
	if r := bot(); r.Code != http.StatusForbidden {
		t.Errorf("token of a data operator reading apps: %d", r.Code)
	}
	setPerm(permFull)
	if r := bot(); !strings.Contains(r.Body, dingSecret) {
		t.Errorf("after the permission is given back: %s", r.Body)
	}
	// removed and added again: gone for good
	if r := env.do(roleAdmin, "DELETE", "/api/v1/knowledge_base/user/delete?kb_id="+A+"&user_id="+env.users[roleFull], ""); !r.Success {
		t.Fatalf("remove: %s", r.Body)
	}
	env.must(env.db.Create(&domain.KBUsers{KBId: A, UserId: env.users[roleFull], Perm: permFull, CreatedAt: time.Now()}).Error)
	if r := bot(); r.Code != http.StatusUnauthorized {
		t.Errorf("token of a creator removed and added again: %d", r.Code)
	}

	// a WeCom account: refused while the member is disabled
	wid := "it-tok-" + uuid.NewString()[:8]
	uid := env.addWecomUser(wid)
	env.must(env.db.Create(&domain.KBUsers{KBId: A, UserId: uid, Perm: permFull, CreatedAt: time.Now()}).Error)
	env.users["wecom"] = uid
	env.members.active[wid] = true
	id, token = env.createToken("wecom", A, "it", permFull)
	t.Cleanup(func() { env.db.Where("id = ?", id).Delete(&domain.APIToken{}) })
	if r := bot(); !r.Success {
		t.Fatalf("token of an active member: %s", r.Body)
	}
	if it := env.listTokens(roleFull2, A)[id]; it.UserName != wid {
		t.Errorf("creator's WeCom name: %+v", it)
	}
	env.members.active[wid] = false
	if r := bot(); r.Code != http.StatusUnauthorized {
		t.Errorf("token of a disabled member: %d", r.Code)
	}
}

// TestIntegrationAPITokenLimitAndLogs: the number of tokens per knowledge
// base is limited, and no token is ever logged.
func TestIntegrationAPITokenLimitAndLogs(t *testing.T) {
	var logs lockedBuffer
	old := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&logs, &slog.HandlerOptions{Level: slog.LevelDebug})))
	defer slog.SetDefault(old)
	env := newDeptEnv(t)
	A := env.kbA

	id, token := env.createToken(roleFull, A, "it", permDoc)
	legacy := env.apiToken(roleFull, A, permFull, true)
	secrets := []string{token, token[len(domain.APITokenPrefix):], legacy}
	for _, bearer := range []string{token, legacy, token + "x", legacy + "x"} {
		env.doBearer(bearer, "GET", "/api/v1/knowledge_base/detail?id="+A, "")
		env.doBearer(bearer, "GET", "/api/v1/knowledge_base/detail?id="+env.kbB, "")
		env.doBearer(bearer, "GET", "/api/pro/v1/token/list?kb_id="+A, "")
	}
	env.do(roleFull, "PATCH", "/api/pro/v1/token/update", `{"kb_id":"`+A+`","id":"`+id+`","permission":"data_operate"}`)
	env.do(roleFull, "DELETE", "/api/pro/v1/token/delete?kb_id="+A+"&id="+id, "")
	if !strings.Contains(logs.String(), "api token created") {
		t.Fatal("logs not captured")
	}
	for _, s := range secrets {
		if strings.Contains(logs.String(), s) {
			t.Errorf("a token is in the logs")
		}
	}

	for i := len(env.listTokens(roleFull, A)); i < usecase.APITokenMaxPerKB; i++ {
		env.apiToken(roleFull, A, permData, false)
	}
	r := env.do(roleFull, "POST", "/api/pro/v1/token/create", `{"kb_id":"`+A+`","name":"x","permission":"data_operate"}`)
	if r.Success || !strings.Contains(r.Message, "上限") {
		t.Errorf("token over the limit: %s", r.Body)
	}
	env.createToken(roleFullB, env.kbB, "B has its own limit", permFull)
}

// lockedBuffer collects logs written by several goroutines.
type lockedBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (l *lockedBuffer) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.Write(p)
}

func (l *lockedBuffer) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.String()
}
