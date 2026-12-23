//go:build integration

package http_test

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/labstack/echo/v4"

	"github.com/chaitin/panda-wiki/consts"
	"github.com/chaitin/panda-wiki/domain"
	v1 "github.com/chaitin/panda-wiki/handler/v1"
	"github.com/chaitin/panda-wiki/usecase"
)

// mcpEnv is the console of deptEnv with the MCP token routes and, as the
// MCP endpoint does not exist yet, a test route behind AuthorizeMCP that
// echoes who the request acts for.
type mcpEnv struct {
	*deptEnv
}

func newMCPEnv(t *testing.T) *mcpEnv {
	env := &mcpEnv{newDeptEnv(t)}
	v1.NewMCPTokenHandler(env.e, env.base, env.logger, env.auth, env.mcp)
	env.e.GET("/api/mcp/it", func(c echo.Context) error {
		a := domain.GetAuthInfoFromCtx(c.Request().Context())
		m := domain.GetMCPAuthInfoFromCtx(c.Request().Context())
		return c.JSON(http.StatusOK, map[string]any{"user_id": a.UserId, "kb_id": a.KBId, "perm": a.Permission,
			"is_token": a.IsToken, "token_id": m.TokenID})
	}, env.auth.AuthorizeMCP)
	return env
}

func (env *mcpEnv) create(role, kb string, perm consts.UserKBPermission, days int) deptResp {
	env.t.Helper()
	return env.do(role, "POST", "/api/v1/mcp_token",
		fmt.Sprintf(`{"kb_id":%q,"name":"it %s","permission":%q,"expires_in_days":%d}`, kb, role, perm, days))
}

// mustCreate creates a token and returns it with its secret.
func (env *mcpEnv) mustCreate(role, kb string, perm consts.UserKBPermission) domain.MCPTokenCreateResp {
	env.t.Helper()
	r := env.create(role, kb, perm, 0)
	var out domain.MCPTokenCreateResp
	if !r.Success || json.Unmarshal(r.Data, &out) != nil || out.Token == "" {
		env.t.Fatalf("create %s token of %s: %s", perm, role, r.Body)
	}
	return out
}

func (env *mcpEnv) call(bearer string) deptResp {
	env.t.Helper()
	return env.doBearer(bearer, "GET", "/api/mcp/it", "")
}

// accepted: the MCP test route let the token through for kb and perm.
func (env *mcpEnv) accepted(bearer, kb string, perm consts.UserKBPermission) bool {
	env.t.Helper()
	r := env.call(bearer)
	if r.Code != http.StatusOK {
		return false
	}
	var got struct {
		KBID    string `json:"kb_id"`
		Perm    string `json:"perm"`
		IsToken bool   `json:"is_token"`
	}
	env.must(json.Unmarshal([]byte(r.Body), &got))
	if got.KBID != kb || got.Perm != string(perm) || !got.IsToken {
		env.t.Fatalf("MCP request acts as %+v", got)
	}
	return true
}

func (env *mcpEnv) list(role, target string) []domain.MCPTokenListItem {
	env.t.Helper()
	r := env.do(role, "GET", target, "")
	var items []domain.MCPTokenListItem
	if !r.Success || json.Unmarshal(r.Data, &items) != nil {
		env.t.Fatalf("%s as %s: %s", target, role, r.Body)
	}
	return items
}

// TestIntegrationMCPTokenCreate: who may create which token, and that the
// token itself is returned once and kept nowhere.
func TestIntegrationMCPTokenCreate(t *testing.T) {
	env := newMCPEnv(t)
	A := env.kbA

	doc := env.mustCreate(roleDoc, A, consts.UserKBPermissionDocManage)
	if !strings.HasPrefix(doc.Token, "pwmcp_") || doc.TokenPrefix != doc.Token[:14] || doc.KBID != A ||
		doc.Status != domain.MCPTokenStatusActive || doc.ExpiresAt.Sub(time.Now().AddDate(0, 0, 30)).Abs() > time.Minute {
		t.Fatalf("created: %+v", doc)
	}
	env.mustCreate(roleFull, A, consts.UserKBPermissionFullControl)
	env.mustCreate(roleAdmin, A, consts.UserKBPermissionFullControl)
	if r := env.create(roleFull, A, consts.UserKBPermissionDocManage, 90); !r.Success {
		t.Fatalf("90 days: %s", r.Body)
	}

	// refused: above the creator's permission, no permission, other
	// knowledge base, data operation, validity
	for _, c := range []struct {
		name, role, kb string
		perm           consts.UserKBPermission
		days           int
		status         int
	}{
		{"full control by a document manager", roleDoc, A, consts.UserKBPermissionFullControl, 30, http.StatusOK},
		{"data operation member", roleData, A, consts.UserKBPermissionDocManage, 30, http.StatusForbidden},
		{"full control of another knowledge base", roleFullB, A, consts.UserKBPermissionDocManage, 30, http.StatusForbidden},
		{"account without knowledge base", roleNoKB, A, consts.UserKBPermissionDocManage, 30, http.StatusForbidden},
		{"data operation token", roleFull, A, consts.UserKBPermissionDataOperate, 30, http.StatusOK},
		{"91 days", roleFull, A, consts.UserKBPermissionDocManage, 91, http.StatusOK},
		{"missing knowledge base", roleAdmin, "kb-missing-" + uuid.NewString(), consts.UserKBPermissionDocManage, 30, http.StatusOK},
	} {
		if r := env.create(c.role, c.kb, c.perm, c.days); r.Success || r.Code != c.status {
			t.Errorf("%s: status %d (%s)", c.name, r.Code, r.Body)
		}
	}

	// neither an API token nor an MCP token can create (or list) tokens
	apiToken := "it" + strings.ReplaceAll(uuid.NewString(), "-", "")
	env.must(env.db.Create(&domain.APIToken{ID: uuid.NewString(), Name: "it", UserID: env.users[roleFull], Token: apiToken, KbId: A,
		Permission: consts.UserKBPermissionFullControl, CreatedAt: time.Now(), UpdatedAt: time.Now()}).Error)
	t.Cleanup(func() { env.db.Where("token = ?", apiToken).Delete(&domain.APIToken{}) })
	body := `{"kb_id":"` + A + `","name":"x","permission":"doc_manage"}`
	if r := env.doBearer(apiToken, "POST", "/api/v1/mcp_token", body); r.Code != http.StatusForbidden {
		t.Errorf("API token creating: status %d (%s)", r.Code, r.Body)
	}
	if r := env.doBearer(apiToken, "GET", "/api/v1/mcp_token/list", ""); r.Code != http.StatusForbidden {
		t.Errorf("API token listing: status %d (%s)", r.Code, r.Body)
	}
	if r := env.doBearer(doc.Token, "POST", "/api/v1/mcp_token", body); r.Code != http.StatusUnauthorized {
		t.Errorf("MCP token creating: status %d (%s)", r.Code, r.Body)
	}

	// the token is stored nowhere: not in any column, not in Redis, not in
	// any list
	secret := doc.Token[len("pwmcp_"):]
	rows, err := env.db.Raw("SELECT * FROM mcp_tokens WHERE id = ?", doc.ID).Rows()
	env.must(err)
	cols, _ := rows.Columns()
	n := 0
	for rows.Next() {
		n++
		vals := make([]sql.RawBytes, len(cols))
		ptrs := make([]any, len(cols))
		for i := range vals {
			ptrs[i] = &vals[i]
		}
		env.must(rows.Scan(ptrs...))
		for i, v := range vals {
			if strings.Contains(string(v), secret) || strings.Contains(string(v), secret[8:]) {
				t.Errorf("column %s holds the token", cols[i])
			}
		}
	}
	_ = rows.Close()
	if n != 1 {
		t.Fatalf("%d rows", n)
	}
	for _, k := range env.mr.Keys() {
		v, _ := env.mr.Get(k)
		if strings.Contains(k, secret) || strings.Contains(v, secret) {
			t.Errorf("Redis key %q holds the token", k)
		}
	}
	for _, target := range []string{"/api/v1/mcp_token/list", "/api/v1/mcp_token/kb/list?kb_id=" + A} {
		r := env.do(roleFull, "GET", target, "")
		if !r.Success || strings.Contains(r.Body, secret[:20]) || strings.Contains(r.Body, `"token"`) {
			t.Errorf("%s: %s", target, r.Body)
		}
	}

	// at most MCPTokenMaxActive valid tokens per account and knowledge base
	var last domain.MCPTokenCreateResp
	for range 5 {
		last = env.mustCreate(roleFull2, A, consts.UserKBPermissionDocManage)
	}
	if r := env.create(roleFull2, A, consts.UserKBPermissionDocManage, 30); r.Success || !strings.Contains(r.Message, "上限") {
		t.Fatalf("sixth token: %s", r.Body)
	}
	if r := env.do(roleFull2, "POST", "/api/v1/mcp_token/revoke", `{"id":"`+last.ID+`"}`); !r.Success {
		t.Fatalf("revoke: %s", r.Body)
	}
	last = env.mustCreate(roleFull2, A, consts.UserKBPermissionDocManage)

	// and at most MCPTokenMaxActivePerUser over all knowledge bases: 4
	// valid tokens on A and 6 on other knowledge bases
	if r := env.do(roleFull2, "POST", "/api/v1/mcp_token/revoke", `{"id":"`+last.ID+`"}`); !r.Success {
		t.Fatalf("revoke: %s", r.Body)
	}
	for i := range usecase.MCPTokenMaxActivePerUser - usecase.MCPTokenMaxActive + 1 {
		id := uuid.NewString()
		env.must(env.db.Create(&domain.MCPToken{ID: id, UserID: env.users[roleFull2], KBID: "kb-elsewhere-" + id, Name: fmt.Sprint("it ", i),
			TokenHash: "it-" + id, TokenPrefix: "pwmcp_" + id[:8], Permission: consts.UserKBPermissionDocManage,
			ExpiresAt: time.Now().Add(time.Hour), CreatedAt: time.Now()}).Error)
	}
	if r := env.create(roleFull2, A, consts.UserKBPermissionDocManage, 30); r.Success || !strings.Contains(r.Message, domain.ErrMCPTokenUserLimit.Error()) {
		t.Fatalf("token over the account limit: %s", r.Body)
	}
}

// TestIntegrationMCPTokenListRevoke: own tokens for everyone, every token of
// a knowledge base for its full-control members and administrators.
func TestIntegrationMCPTokenListRevoke(t *testing.T) {
	env := newMCPEnv(t)
	A, B := env.kbA, env.kbB
	doc := env.mustCreate(roleDoc, A, consts.UserKBPermissionDocManage)
	full := env.mustCreate(roleFull, A, consts.UserKBPermissionFullControl)
	ofB := env.mustCreate(roleFullB, B, consts.UserKBPermissionFullControl)

	if l := env.list(roleDoc, "/api/v1/mcp_token/list"); len(l) != 1 || l[0].ID != doc.ID || l[0].KBName != A || l[0].UserAccount == "" {
		t.Fatalf("doc's tokens: %+v", l)
	}
	ids := func(items []domain.MCPTokenListItem) string {
		var s []string
		for _, it := range items {
			s = append(s, it.ID)
		}
		return strings.Join(s, ",")
	}
	for _, role := range []string{roleFull, roleAdmin} {
		if got := ids(env.list(role, "/api/v1/mcp_token/kb/list?kb_id="+A)); got != full.ID+","+doc.ID {
			t.Errorf("tokens of A for %s: %s", role, got)
		}
	}
	for _, role := range []string{roleDoc, roleData, roleFullB, roleNoKB} {
		if r := env.do(role, "GET", "/api/v1/mcp_token/kb/list?kb_id="+A, ""); r.Code != http.StatusForbidden {
			t.Errorf("tokens of A for %s: status %d", role, r.Code)
		}
	}

	// own tokens only
	if r := env.do(roleDoc, "POST", "/api/v1/mcp_token/revoke", `{"id":"`+full.ID+`"}`); r.Success {
		t.Fatal("doc revoked a token of full")
	}
	// another knowledge base's full control cannot reach A's tokens
	if r := env.do(roleFullB, "POST", "/api/v1/mcp_token/kb/revoke", `{"kb_id":"`+B+`","id":"`+doc.ID+`"}`); r.Success {
		t.Fatal("full control of B revoked a token of A")
	}
	if r := env.do(roleFullB, "POST", "/api/v1/mcp_token/kb/revoke", `{"kb_id":"`+A+`","id":"`+doc.ID+`"}`); r.Code != http.StatusForbidden {
		t.Fatalf("full control of B on A: status %d", r.Code)
	}
	if r := env.do(roleDoc, "POST", "/api/v1/mcp_token/kb/revoke", `{"kb_id":"`+A+`","id":"`+full.ID+`"}`); r.Code != http.StatusForbidden {
		t.Fatalf("doc revoking in A: status %d", r.Code)
	}
	if !env.accepted(doc.Token, A, consts.UserKBPermissionDocManage) || !env.accepted(full.Token, A, consts.UserKBPermissionFullControl) {
		t.Fatal("tokens refused before revocation")
	}

	// full control revokes a member's token; the next request is refused
	if r := env.do(roleFull, "POST", "/api/v1/mcp_token/kb/revoke", `{"kb_id":"`+A+`","id":"`+doc.ID+`"}`); !r.Success {
		t.Fatalf("full revoking doc's token: %s", r.Body)
	}
	if r := env.call(doc.Token); r.Code != http.StatusUnauthorized {
		t.Fatalf("revoked token: status %d", r.Code)
	}
	if l := env.list(roleDoc, "/api/v1/mcp_token/list"); l[0].Status != domain.MCPTokenStatusRevoked || l[0].RevokedAt == nil {
		t.Fatalf("revoked token listed as %+v", l[0])
	}
	// the creator revokes their own
	if r := env.do(roleFull, "POST", "/api/v1/mcp_token/revoke", `{"id":"`+full.ID+`"}`); !r.Success {
		t.Fatalf("own revocation: %s", r.Body)
	}
	if r := env.call(full.Token); r.Code != http.StatusUnauthorized {
		t.Fatalf("revoked own token: status %d", r.Code)
	}
	if !env.accepted(ofB.Token, B, consts.UserKBPermissionFullControl) {
		t.Fatal("token of B refused")
	}
}

// TestIntegrationMCPTokenAuthorize: what the MCP endpoint accepts, and that
// every change to the token or its creator applies to the next request.
func TestIntegrationMCPTokenAuthorize(t *testing.T) {
	env := newMCPEnv(t)
	A, B := env.kbA, env.kbB
	doc := env.mustCreate(roleDoc, A, consts.UserKBPermissionDocManage)

	// the token acts for its creator, knowledge base and permission
	r := env.call(doc.Token)
	var got map[string]any
	env.must(json.Unmarshal([]byte(r.Body), &got))
	if r.Code != http.StatusOK || got["user_id"] != env.users[roleDoc] || got["kb_id"] != A || got["token_id"] != doc.ID {
		t.Fatalf("MCP request: %d %s", r.Code, r.Body)
	}

	// last use: written by the first request, not again within a minute
	lastUse := func() (time.Time, string) {
		var tok domain.MCPToken
		env.must(env.db.Where("id = ?", doc.ID).First(&tok).Error)
		if tok.LastUsedAt == nil || tok.LastUsedIP == nil {
			t.Fatal("last use not recorded")
		}
		return *tok.LastUsedAt, *tok.LastUsedIP
	}
	at, ip := lastUse()
	if ip != "192.0.2.1" {
		t.Fatalf("last ip %q", ip)
	}
	env.call(doc.Token)
	if at2, _ := lastUse(); !at2.Equal(at) {
		t.Fatalf("last use written again: %v -> %v", at, at2)
	}

	// nothing but an MCP token
	apiToken := "it" + strings.ReplaceAll(uuid.NewString(), "-", "")
	env.must(env.db.Create(&domain.APIToken{ID: uuid.NewString(), Name: "it", UserID: env.users[roleFull], Token: apiToken, KbId: A,
		Permission: consts.UserKBPermissionFullControl, CreatedAt: time.Now(), UpdatedAt: time.Now()}).Error)
	t.Cleanup(func() { env.db.Where("token = ?", apiToken).Delete(&domain.APIToken{}) })
	for name, bearer := range map[string]string{
		"admin session":      env.jwt(roleAdmin),
		"API token":          apiToken,
		"none":               "",
		"unknown MCP token":  "pwmcp_" + strings.Repeat("A", 43),
		"truncated":          doc.Token[:30],
		"token with a space": doc.Token + " ",
	} {
		if r := env.call(bearer); r.Code != http.StatusUnauthorized {
			t.Errorf("%s: status %d", name, r.Code)
		}
	}
	// an MCP token is refused by admin routes before any lookup: Redis
	// (where API tokens are cached) never sees it
	before := env.mr.CommandCount()
	for _, target := range []string{"/api/v1/user", "/api/v1/knowledge_base/list", "/api/v1/knowledge_base/detail?id=" + A} {
		if r := env.doBearer(doc.Token, "GET", target, ""); r.Code != http.StatusUnauthorized {
			t.Errorf("MCP token on %s: status %d", target, r.Code)
		}
	}
	if n := env.mr.CommandCount(); n != before {
		t.Errorf("an MCP token reached Redis (%d commands)", n-before)
	}

	// expired
	exp := env.mustCreate(roleDoc, A, consts.UserKBPermissionDocManage)
	if !env.accepted(exp.Token, A, consts.UserKBPermissionDocManage) {
		t.Fatal("token refused before expiry")
	}
	env.must(env.db.Model(&domain.MCPToken{}).Where("id = ?", exp.ID).Update("expires_at", time.Now().Add(-time.Second)).Error)
	if r := env.call(exp.Token); r.Code != http.StatusUnauthorized {
		t.Errorf("expired token: status %d", r.Code)
	}

	// demoted: a full-control token is revoked when its creator becomes a
	// document manager and stays revoked when full control comes back; a
	// document token of the same creator keeps working
	fullTok := env.mustCreate(roleFull2, A, consts.UserKBPermissionFullControl)
	docTok := env.mustCreate(roleFull2, A, consts.UserKBPermissionDocManage)
	if !env.accepted(fullTok.Token, A, consts.UserKBPermissionFullControl) {
		t.Fatal("full-control token refused")
	}
	setPerm := func(perm consts.UserKBPermission) {
		t.Helper()
		if r := env.do(roleAdmin, "PATCH", "/api/v1/knowledge_base/user/update",
			`{"kb_id":"`+A+`","user_id":"`+env.users[roleFull2]+`","perm":"`+string(perm)+`"}`); !r.Success {
			t.Fatalf("set permission %s: %s", perm, r.Body)
		}
	}
	status := func(id string) domain.MCPTokenStatus {
		t.Helper()
		for _, it := range env.list(roleFull2, "/api/v1/mcp_token/list") {
			if it.ID == id {
				return it.Status
			}
		}
		t.Fatalf("token %s not listed", id)
		return ""
	}
	setPerm(consts.UserKBPermissionDocManage)
	if r := env.call(fullTok.Token); r.Code != http.StatusUnauthorized {
		t.Errorf("full-control token of a demoted member: status %d", r.Code)
	}
	if s := status(fullTok.ID); s != domain.MCPTokenStatusRevoked {
		t.Errorf("full-control token of a demoted member listed as %s", s)
	}
	if !env.accepted(docTok.Token, A, consts.UserKBPermissionDocManage) {
		t.Error("document token of a demoted member refused")
	}
	setPerm(consts.UserKBPermissionFullControl)
	if r := env.call(fullTok.Token); r.Code != http.StatusUnauthorized {
		t.Errorf("full-control token revived with the permission: status %d", r.Code)
	}
	// demoted to data operation behind the console's back (no revocation):
	// refused on every request all the same
	env.must(env.db.Model(&domain.KBUsers{}).Where("kb_id = ? AND user_id = ?", A, env.users[roleFull2]).
		Update("perm", consts.UserKBPermissionDataOperate).Error)
	if r := env.call(docTok.Token); r.Code != http.StatusUnauthorized {
		t.Errorf("document token of a data operator: status %d", r.Code)
	}
	env.must(env.db.Model(&domain.KBUsers{}).Where("kb_id = ? AND user_id = ?", A, env.users[roleFull2]).
		Update("perm", consts.UserKBPermissionDocManage).Error)
	if !env.accepted(docTok.Token, A, consts.UserKBPermissionDocManage) {
		t.Fatal("document token refused after the permission came back (it was never revoked)")
	}
	// demoted to data operation through the console: every token revoked
	setPerm(consts.UserKBPermissionDataOperate)
	if s := status(docTok.ID); s != domain.MCPTokenStatusRevoked {
		t.Errorf("document token of a data operator listed as %s", s)
	}
	setPerm(consts.UserKBPermissionDocManage)
	if r := env.call(docTok.Token); r.Code != http.StatusUnauthorized {
		t.Errorf("document token revived with the permission: status %d", r.Code)
	}

	// removed from the knowledge base: refused at once even without the
	// revocation (membership deleted directly), and revoked for good when
	// removed through the console
	if !env.accepted(doc.Token, A, consts.UserKBPermissionDocManage) {
		t.Fatal("token refused before removal")
	}
	env.must(env.db.Where("kb_id = ? AND user_id = ?", A, env.users[roleDoc]).Delete(&domain.KBUsers{}).Error)
	if r := env.call(doc.Token); r.Code != http.StatusUnauthorized {
		t.Errorf("token of a removed member: status %d", r.Code)
	}
	env.must(env.db.Create(&domain.KBUsers{KBId: A, UserId: env.users[roleDoc], Perm: consts.UserKBPermissionDocManage, CreatedAt: time.Now()}).Error)
	if !env.accepted(doc.Token, A, consts.UserKBPermissionDocManage) {
		t.Fatal("token refused after re-adding (it was never revoked)")
	}
	if r := env.do(roleFull, "DELETE", "/api/v1/knowledge_base/user/delete?kb_id="+A+"&user_id="+env.users[roleDoc], ""); !r.Success {
		t.Fatalf("remove member: %s", r.Body)
	}
	env.must(env.db.Create(&domain.KBUsers{KBId: A, UserId: env.users[roleDoc], Perm: consts.UserKBPermissionDocManage, CreatedAt: time.Now()}).Error)
	if r := env.call(doc.Token); r.Code != http.StatusUnauthorized {
		t.Errorf("token of a member removed through the console, then added again: status %d", r.Code)
	}

	// account deleted
	adminTok := env.mustCreate(roleAdmin, B, consts.UserKBPermissionFullControl)
	if !env.accepted(adminTok.Token, B, consts.UserKBPermissionFullControl) {
		t.Fatal("administrator token refused")
	}
	env.must(env.db.Where("id = ?", env.users[roleAdmin]).Delete(&domain.User{}).Error)
	if r := env.call(adminTok.Token); r.Code != http.StatusUnauthorized {
		t.Errorf("token of a deleted account: status %d", r.Code)
	}

	// knowledge base deleted
	bTok := env.mustCreate(roleFullB, B, consts.UserKBPermissionFullControl)
	env.must(env.db.Where("id = ?", B).Delete(&domain.KnowledgeBase{}).Error)
	if r := env.call(bTok.Token); r.Code != http.StatusUnauthorized {
		t.Errorf("token of a deleted knowledge base: status %d", r.Code)
	}

	// WeCom member: re-checked like a console session
	wid := "it-wecom-" + uuid.NewString()[:8]
	uid := env.addWecomUser(wid)
	env.must(env.db.Create(&domain.KBUsers{KBId: A, UserId: uid, Perm: consts.UserKBPermissionDocManage, CreatedAt: time.Now()}).Error)
	env.users["wecom"] = uid
	env.members.active[wid] = true
	wTok := env.mustCreate("wecom", A, consts.UserKBPermissionDocManage)
	t.Cleanup(func() { env.db.Where("user_id = ?", uid).Delete(&domain.MCPToken{}) })
	if !env.accepted(wTok.Token, A, consts.UserKBPermissionDocManage) {
		t.Fatal("token of an active WeCom member refused")
	}
	env.members.down = map[string]bool{wid: true}
	if r := env.call(wTok.Token); r.Code != http.StatusServiceUnavailable {
		t.Errorf("WeCom unreachable: status %d", r.Code)
	}
	env.members.down = nil
	env.members.active[wid] = false
	if r := env.call(wTok.Token); r.Code != http.StatusUnauthorized {
		t.Errorf("token of a WeCom member who left: status %d", r.Code)
	}
}
