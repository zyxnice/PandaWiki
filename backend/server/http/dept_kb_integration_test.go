//go:build integration

package http_test

import (
	"bytes"
	"context"
	"encoding/gob"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"mime/multipart"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/go-playground/validator"
	"github.com/golang-jwt/jwt/v5"
	"github.com/google/uuid"
	"github.com/labstack/echo/v4"
	echomw "github.com/labstack/echo/v4/middleware"

	kbv1 "github.com/chaitin/panda-wiki/api/kb/v1"
	"github.com/chaitin/panda-wiki/config"
	"github.com/chaitin/panda-wiki/consts"
	"github.com/chaitin/panda-wiki/domain"
	"github.com/chaitin/panda-wiki/handler"
	v1 "github.com/chaitin/panda-wiki/handler/v1"
	"github.com/chaitin/panda-wiki/log"
	"github.com/chaitin/panda-wiki/middleware"
	"github.com/chaitin/panda-wiki/pkg/captcha"
	"github.com/chaitin/panda-wiki/pkg/wecomauth"
	cacherepo "github.com/chaitin/panda-wiki/repo/cache"
	pgrepo "github.com/chaitin/panda-wiki/repo/pg"
	pwhttp "github.com/chaitin/panda-wiki/server/http"
	"github.com/chaitin/panda-wiki/store/cache"
	"github.com/chaitin/panda-wiki/store/pg"
	"github.com/chaitin/panda-wiki/usecase"
)

// deptEnv is the admin console of two knowledge bases A and B with one
// account per role: a system administrator, members of A with each of the
// three permissions (and a second full-control member), a full-control
// member of B and a user without any knowledge base.
type deptEnv struct {
	t      *testing.T
	db     *pg.DB
	rdb    *cache.Cache
	cfg    *config.Config
	logger *log.Logger
	e      *echo.Echo
	auth   middleware.AuthMiddleware
	base   *handler.BaseHandler

	kbA, kbB string
	users    map[string]string // role name -> user id
	// members: whether a WeCom member is still active in the corp
	members *consoleMembers
	// mcp: personal MCP tokens (AuthorizeMCP of auth uses it)
	mcp *usecase.MCPTokenUsecase
	mr  *miniredis.Miniredis
}

// consoleMembers is the WeCom membership check of the test console: a fixed
// answer per userid, or the WeCom usecase once delegate is set.
type consoleMembers struct {
	active map[string]bool
	// down: WeCom cannot be reached for these userids
	down     map[string]bool
	delegate middleware.ConsoleMemberChecker
}

func (m *consoleMembers) ConsoleMemberActive(ctx context.Context, id string) (bool, error) {
	if m.delegate != nil {
		return m.delegate.ConsoleMemberActive(ctx, id)
	}
	if m.down[id] {
		return false, errors.New("wecom unreachable")
	}
	return m.active[id], nil
}

const (
	roleAdmin  = "admin"
	roleFull   = "full"  // full control of A
	roleFull2  = "full2" // full control of A as well
	roleDoc    = "doc"   // document management of A
	roleData   = "data"  // data operation of A
	roleFullB  = "fullB" // full control of B
	roleNoKB   = "nokb"  // no knowledge base
	secretKey  = "-----BEGIN PRIVATE KEY-----it-----END PRIVATE KEY-----"
	secretPass = "it-site-password"
	dingSecret = "it-dingtalk-client-secret"
)

func fakeCaddySock(t *testing.T) string {
	t.Helper()
	dir, err := os.MkdirTemp("", "cdy")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	sock := filepath.Join(dir, "s")
	ln, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	srv := &http.Server{Handler: http.HandlerFunc(func(http.ResponseWriter, *http.Request) {})}
	go func() { _ = srv.Serve(ln) }()
	t.Cleanup(func() { _ = srv.Close() })
	return sock
}

func newDeptEnv(t *testing.T) *deptEnv {
	t.Helper()
	db := newKBScopeDB(t)
	mr := miniredis.RunT(t)
	rdb, err := cache.NewCache(&config.Config{Redis: config.RedisConfig{Addr: mr.Addr()}})
	if err != nil {
		t.Fatal(err)
	}
	logger := &log.Logger{Logger: slog.Default()}
	cfg := &config.Config{CaddyAPI: fakeCaddySock(t)}
	cfg.Auth.JWT.Secret = "it-secret-" + uuid.NewString()

	env := &deptEnv{t: t, db: db, rdb: rdb, cfg: cfg, logger: logger, mr: mr,
		kbA: "kb-a-" + uuid.NewString(), kbB: "kb-b-" + uuid.NewString(), users: map[string]string{}, members: &consoleMembers{active: map[string]bool{}}}
	for _, r := range []string{roleAdmin, roleFull, roleFull2, roleDoc, roleData, roleFullB, roleNoKB} {
		env.users[r] = uuid.NewString()
	}
	ids := make([]string, 0, len(env.users))
	for _, id := range env.users {
		ids = append(ids, id)
	}
	kbs := []string{env.kbA, env.kbB}
	t.Cleanup(func() {
		db.Where("id IN ?", ids).Delete(&domain.User{})
		db.Where("user_id IN ?", ids).Delete(&domain.KBUsers{})
		db.Where("kb_id IN ?", kbs).Delete(&domain.KBUsers{})
		db.Where("id IN ?", kbs).Delete(&domain.KnowledgeBase{})
		db.Where("kb_id IN ?", kbs).Delete(&domain.App{})
		db.Where("user_id IN ?", ids).Delete(&domain.MCPToken{})
		db.Where("token_id IN (?)", db.Model(&domain.APIToken{}).Select("id").Where("user_id IN ?", ids)).Delete(&domain.APITokenUse{})
		db.Where("user_id IN ?", ids).Delete(&domain.APIToken{})
	})
	must := env.must
	for r, id := range env.users {
		role := consts.UserRoleUser
		if r == roleAdmin {
			role = consts.UserRoleAdmin
		}
		must(db.Create(&domain.User{ID: id, Account: "it-" + r + "-" + id[:8], Role: role, CreatedAt: time.Now(), LastAccess: time.Now()}).Error)
	}
	for r, perm := range map[string]consts.UserKBPermission{
		roleFull: consts.UserKBPermissionFullControl, roleFull2: consts.UserKBPermissionFullControl,
		roleDoc: consts.UserKBPermissionDocManage, roleData: consts.UserKBPermissionDataOperate,
	} {
		must(db.Create(&domain.KBUsers{KBId: env.kbA, UserId: env.users[r], Perm: perm, CreatedAt: time.Now()}).Error)
	}
	must(db.Create(&domain.KBUsers{KBId: env.kbB, UserId: env.users[roleFullB], Perm: consts.UserKBPermissionFullControl, CreatedAt: time.Now()}).Error)
	for i, kb := range kbs {
		must(db.Create(&domain.KnowledgeBase{ID: kb, Name: kb, AccessSettings: domain.AccessSettings{
			Ports:      []int{18000 + i},
			Hosts:      []string{kb + ".it.example"},
			PublicKey:  "it-cert",
			PrivateKey: secretKey,
			SimpleAuth: domain.SimpleAuth{Enabled: true, Password: secretPass},
		}, CreatedAt: time.Now(), UpdatedAt: time.Now()}).Error)
		// disabled: the app usecase would otherwise start the bot, which
		// connects to DingTalk
		off := false
		must(db.Create(&domain.App{ID: uuid.NewString(), KBID: kb, Name: "ding", Type: domain.AppTypeDingTalkBot,
			Settings: domain.AppSettings{DingTalkBotIsEnabled: &off, DingTalkBotClientID: "it-client", DingTalkBotClientSecret: dingSecret}}).Error)
	}

	userAccess := pgrepo.NewUserAccessRepository(db, logger)
	env.mcp = usecase.NewMCPTokenUsecase(pgrepo.NewMCPTokenRepo(db, logger), pgrepo.NewKnowledgeBaseRepository(db, cfg, logger, nil), userAccess, logger)
	env.auth = middleware.NewJWTMiddleware(cfg, logger, userAccess, pgrepo.NewAPITokenRepo(db, logger, rdb)).
		WithConsoleMemberChecker(env.members).WithMCPTokens(env.mcp)
	e := echo.New()
	e.Binder = &pwhttp.MyBinder{}
	e.Validator = testValidator{v: validator.New()}
	// a handler built without its usecase panics when reached: the
	// permission checks in front of it let the request through
	e.Use(echomw.Recover())
	env.e = e
	env.base = handler.NewBaseHandler(e, logger, cfg, env.auth, nil, captcha.NewCaptcha())

	kbRepo := pgrepo.NewKnowledgeBaseRepository(db, cfg, logger, nil)
	userRepo := pgrepo.NewUserRepository(db, logger)
	kbUsecase, err := usecase.NewKnowledgeBaseUsecase(kbRepo, pgrepo.NewNodeRepository(db, logger), pgrepo.NewNavRepository(db, logger), nil, userRepo, nil, cacherepo.NewKBRepo(rdb), logger, cfg)
	must(err)
	v1.NewKnowledgeBaseHandler(env.base, e, kbUsecase, nil, env.auth, logger)
	nodeRepo := pgrepo.NewNodeRepository(db, logger)
	authRepo := pgrepo.NewAuthRepo(db, logger, rdb)
	shareAccess := usecase.NewShareAccessUsecase(nodeRepo, authRepo, pgrepo.NewConversationRepository(db, logger), logger)
	appUsecase := usecase.NewAppUsecase(pgrepo.NewAppRepository(db, logger), authRepo, nil, nodeRepo, kbRepo, nil, logger, cfg, nil, rdb, shareAccess)
	v1.NewAppHandler(e, env.base, logger, env.auth, appUsecase, nil, nil, cfg)
	userUsecase, err := usecase.NewUserUsecase(userRepo, logger, cfg)
	must(err)
	v1.NewUserHandler(e, env.base, logger, userUsecase, env.auth, cfg, rdb)
	v1.NewAPITokenHandler(e, env.base, logger, env.auth, usecase.NewAPITokenUsecase(pgrepo.NewAPITokenRepo(db, logger, rdb), logger))
	return env
}

func (env *deptEnv) must(err error) {
	env.t.Helper()
	if err != nil {
		env.t.Fatal(err)
	}
}

func (env *deptEnv) jwt(role string) string {
	env.t.Helper()
	s, err := jwt.NewWithClaims(jwt.SigningMethodHS256, jwt.MapClaims{"id": env.users[role], "exp": time.Now().Add(time.Hour).Unix()}).SignedString([]byte(env.cfg.Auth.JWT.Secret))
	env.must(err)
	return s
}

// apiToken stores an API token of kb created by role and returns it; legacy:
// as an older build did, unhashed.
func (env *deptEnv) apiToken(role, kb string, perm consts.UserKBPermission, legacy bool) string {
	env.t.Helper()
	token := strings.ReplaceAll(uuid.NewString(), "-", "")
	if !legacy {
		token = domain.APITokenPrefix + token
	}
	env.must(env.db.Create(&domain.APIToken{ID: uuid.NewString(), Name: "it", UserID: env.users[role], Token: domain.StoredAPIToken(token), KbId: kb,
		Permission: perm, CreatedAt: time.Now(), UpdatedAt: time.Now()}).Error)
	return token
}

type deptResp struct {
	Code    int             `json:"-"` // HTTP status
	Success bool            `json:"success"`
	Message string          `json:"message"`
	Data    json.RawMessage `json:"data"`
	Body    string
}

func (env *deptEnv) do(role, method, target, body string) deptResp {
	env.t.Helper()
	bearer := ""
	if role != "" {
		bearer = env.jwt(role)
	}
	return env.doBearer(bearer, method, target, body)
}

func (env *deptEnv) doBearer(bearer, method, target, body string) deptResp {
	env.t.Helper()
	var req *http.Request
	if body == "" {
		req = httptest.NewRequest(method, target, nil)
	} else {
		req = httptest.NewRequest(method, target, strings.NewReader(body))
		req.Header.Set(echo.HeaderContentType, echo.MIMEApplicationJSON)
	}
	if bearer != "" {
		req.Header.Set(echo.HeaderAuthorization, "Bearer "+bearer)
	}
	rec := httptest.NewRecorder()
	env.e.ServeHTTP(rec, req)
	r := deptResp{Code: rec.Code, Body: rec.Body.String()}
	_ = json.Unmarshal(rec.Body.Bytes(), &r)
	return r
}

// TestIntegrationDeptKBSecrets: the TLS key and the site password are only
// returned to those who manage them, bot secrets only to full control.
func TestIntegrationDeptKBSecrets(t *testing.T) {
	env := newDeptEnv(t)

	for _, role := range []string{roleAdmin, roleFull, roleDoc, roleData} {
		r := env.do(role, "GET", "/api/v1/knowledge_base/list", "")
		if !r.Success {
			t.Fatalf("%s: list failed: %s", role, r.Body)
		}
		hasKey := strings.Contains(r.Body, secretKey)
		hasPass := strings.Contains(r.Body, secretPass)
		if role == roleAdmin {
			if !hasKey || !hasPass {
				t.Errorf("admin: list without the key or the password")
			}
		} else if hasKey || hasPass {
			t.Errorf("%s: list returns the TLS key (%v) or the site password (%v)", role, hasKey, hasPass)
		}

		r = env.do(role, "GET", "/api/v1/knowledge_base/detail?id="+env.kbA, "")
		if !r.Success {
			t.Fatalf("%s: detail failed: %s", role, r.Body)
		}
		hasKey = strings.Contains(r.Body, secretKey)
		hasPass = strings.Contains(r.Body, secretPass)
		wantKey := role == roleAdmin
		wantPass := role == roleAdmin || role == roleFull
		if hasKey != wantKey || hasPass != wantPass {
			t.Errorf("%s: detail key %v (want %v), password %v (want %v)", role, hasKey, wantKey, hasPass, wantPass)
		}
	}

	for _, role := range []string{roleAdmin, roleFull, roleDoc} {
		r := env.do(role, "GET", "/api/v1/app/detail?kb_id="+env.kbA+"&type=3", "")
		if !r.Success {
			t.Fatalf("%s: app detail failed: %s", role, r.Body)
		}
		got := strings.Contains(r.Body, dingSecret)
		want := role != roleDoc
		if got != want {
			t.Errorf("%s: app detail returns the bot secret: %v, want %v", role, got, want)
		}
	}
	// data operation cannot read app settings at all
	if r := env.do(roleData, "GET", "/api/v1/app/detail?kb_id="+env.kbA+"&type=3", ""); r.Code != http.StatusForbidden {
		t.Errorf("data: app detail status %d, want 403", r.Code)
	}
}

func (env *deptEnv) perm(kb, role string) consts.UserKBPermission {
	env.t.Helper()
	var ku domain.KBUsers
	err := env.db.Where("kb_id = ? AND user_id = ?", kb, env.users[role]).First(&ku).Error
	if err != nil {
		return consts.UserKBPermissionNull
	}
	return ku.Perm
}

// TestIntegrationDeptKBMembers: a member with full control manages the other
// members of the knowledge base, but not the other full-control members.
func TestIntegrationDeptKBMembers(t *testing.T) {
	env := newDeptEnv(t)
	A := env.kbA
	update := func(by, target string, perm consts.UserKBPermission) deptResp {
		return env.do(by, "PATCH", "/api/v1/knowledge_base/user/update",
			`{"kb_id":"`+A+`","user_id":"`+env.users[target]+`","perm":"`+string(perm)+`"}`)
	}
	remove := func(by, target string) deptResp {
		return env.do(by, "DELETE", "/api/v1/knowledge_base/user/delete?kb_id="+A+"&user_id="+env.users[target], "")
	}

	// the department head removes a data operator ...
	if r := remove(roleFull, roleData); !r.Success {
		t.Fatalf("full control removing a data operator: %s", r.Body)
	}
	if p := env.perm(A, roleData); p != consts.UserKBPermissionNull {
		t.Fatalf("data still has %q", p)
	}
	// ... but not another full-control member, nor themselves
	for _, target := range []string{roleFull2, roleFull} {
		if r := update(roleFull, target, consts.UserKBPermissionFullControl); r.Success {
			t.Errorf("full control changed full-control member %s", target)
		}
		if r := remove(roleFull, target); r.Success {
			t.Errorf("full control removed full-control member %s", target)
		}
		if p := env.perm(A, target); p != consts.UserKBPermissionFullControl {
			t.Errorf("%s now has %q", target, p)
		}
	}
	// and can promote a document manager
	if r := update(roleFull, roleDoc, consts.UserKBPermissionFullControl); !r.Success {
		t.Fatalf("full control changing a document manager: %s", r.Body)
	}
	if p := env.perm(A, roleDoc); p != consts.UserKBPermissionFullControl {
		t.Fatalf("doc now has %q", p)
	}
	// a member without full control cannot manage members at all
	env.must(env.db.Create(&domain.KBUsers{KBId: A, UserId: env.users[roleData], Perm: consts.UserKBPermissionDataOperate, CreatedAt: time.Now()}).Error)
	if r := update(roleData, roleFull2, consts.UserKBPermissionFullControl); r.Code != http.StatusForbidden {
		t.Errorf("non-full-control member update: status %d", r.Code)
	}
	// B's owner cannot touch A's members
	if r := update(roleFullB, roleDoc, consts.UserKBPermissionFullControl); r.Code != http.StatusForbidden {
		t.Errorf("B's owner updating A's member: status %d", r.Code)
	}
	// an API token manages no members at all, also one created by the system
	// administrator
	token := "it" + strings.ReplaceAll(uuid.NewString(), "-", "")
	env.must(env.db.Create(&domain.APIToken{ID: uuid.NewString(), Name: "it", UserID: env.users[roleAdmin], Token: token, KbId: A,
		Permission: consts.UserKBPermissionFullControl, CreatedAt: time.Now(), UpdatedAt: time.Now()}).Error)
	t.Cleanup(func() { env.db.Where("token = ?", token).Delete(&domain.APIToken{}) })
	for target, perm := range map[string]consts.UserKBPermission{roleFull: consts.UserKBPermissionFullControl,
		roleFull2: consts.UserKBPermissionFullControl, roleData: consts.UserKBPermissionDataOperate} {
		if r := env.doBearer(token, "PATCH", "/api/v1/knowledge_base/user/update",
			`{"kb_id":"`+A+`","user_id":"`+env.users[target]+`","perm":"doc_manage"}`); r.Code != http.StatusForbidden {
			t.Errorf("API token changing member %s: status %d (%s)", target, r.Code, r.Body)
		}
		if r := env.doBearer(token, "DELETE", "/api/v1/knowledge_base/user/delete?kb_id="+A+"&user_id="+env.users[target], ""); r.Code != http.StatusForbidden {
			t.Errorf("API token removing member %s: status %d (%s)", target, r.Code, r.Body)
		}
		if p := env.perm(A, target); p != perm {
			t.Errorf("%s now has %q after API token calls", target, p)
		}
	}
	for _, r := range []deptResp{
		env.doBearer(token, "POST", "/api/v1/knowledge_base/user/invite", `{"kb_id":"`+A+`","user_id":"`+env.users[roleNoKB]+`","perm":"doc_manage"}`),
		env.doBearer(token, "GET", "/api/v1/knowledge_base/user/list?kb_id="+A, ""),
	} {
		if r.Code != http.StatusForbidden || strings.Contains(r.Body, env.users[roleFull]) {
			t.Errorf("API token adding or listing members: status %d (%s)", r.Code, r.Body)
		}
	}
	// the system administrator can change full-control members
	if r := remove(roleAdmin, roleFull); !r.Success {
		t.Fatalf("admin changing a full-control member: %s", r.Body)
	}
	if r := remove(roleAdmin, roleFull2); !r.Success {
		t.Fatalf("admin removing a member: %s", r.Body)
	}
}

// TestIntegrationDeptKBNetworkSettings: members with full control manage the
// login of their knowledge base but not domains, ports, certificate,
// trusted proxies or the public URL.
func TestIntegrationDeptKBNetworkSettings(t *testing.T) {
	env := newDeptEnv(t)
	A := env.kbA
	stored := func() domain.AccessSettings {
		var kb domain.KnowledgeBase
		env.must(env.db.Where("id = ?", A).First(&kb).Error)
		return kb.AccessSettings
	}
	// what the settings page sends: the detail as read, with a change
	detail := func(role string) domain.AccessSettings {
		r := env.do(role, "GET", "/api/v1/knowledge_base/detail?id="+A, "")
		var d domain.KnowledgeBaseDetail
		env.must(json.Unmarshal(r.Data, &d))
		return d.AccessSettings
	}
	put := func(role string, as domain.AccessSettings) deptResp {
		b, _ := json.Marshal(domain.UpdateKnowledgeBaseReq{ID: A, AccessSettings: &as})
		return env.do(role, "PUT", "/api/v1/knowledge_base/detail", string(b))
	}

	// changing the site password keeps the TLS key the member never saw
	as := detail(roleFull)
	as.SimpleAuth.Password = "new-password"
	if r := put(roleFull, as); !r.Success {
		t.Fatalf("full control changing the login: %s", r.Body)
	}
	if s := stored(); s.SimpleAuth.Password != "new-password" || s.PrivateKey != secretKey || s.PublicKey != "it-cert" {
		t.Fatalf("after the login change: password %q, key kept %v, cert %q", s.SimpleAuth.Password, s.PrivateKey == secretKey, s.PublicKey)
	}

	changes := map[string]func(*domain.AccessSettings){
		"hosts":           func(a *domain.AccessSettings) { a.Hosts = []string{"*"} },
		"ports":           func(a *domain.AccessSettings) { a.Ports = []int{80} },
		"ssl ports":       func(a *domain.AccessSettings) { a.SSLPorts = []int{443} },
		"trusted proxies": func(a *domain.AccessSettings) { a.TrustedProxies = []string{"0.0.0.0/0"} },
		"base url":        func(a *domain.AccessSettings) { a.BaseURL = "https://evil.example" },
		"private key":     func(a *domain.AccessSettings) { a.PrivateKey = "other" },
		"certificate":     func(a *domain.AccessSettings) { a.PublicKey = "other" },
	}
	for name, change := range changes {
		as := detail(roleFull)
		change(&as)
		if r := put(roleFull, as); r.Success {
			t.Errorf("full control changed the %s", name)
		} else if !strings.Contains(r.Message, "系统管理员") {
			t.Errorf("%s: message %q", name, r.Message)
		}
	}
	if s := stored(); len(s.Hosts) != 1 || s.Hosts[0] != A+".it.example" || len(s.Ports) != 1 || s.BaseURL != "" || len(s.TrustedProxies) != 0 || s.PrivateKey != secretKey {
		t.Fatalf("network settings changed: %+v", s)
	}

	// the system administrator changes them
	as = detail(roleAdmin)
	as.BaseURL = "https://wiki-a.it.example"
	if r := put(roleAdmin, as); !r.Success {
		t.Fatalf("admin changing the public url: %s", r.Body)
	}
	if s := stored(); s.BaseURL != "https://wiki-a.it.example" || s.PrivateKey != secretKey {
		t.Fatalf("after the admin change: %+v", s)
	}
}

// addWecomUser creates an account as WeCom login does (account "wecom:<id>"
// linked in user_identities) and returns its id.
func (env *deptEnv) addWecomUser(wecomID string) string {
	env.t.Helper()
	id := uuid.NewString()
	env.must(env.db.Create(&domain.User{ID: id, Account: pgrepo.WecomConsoleAccountPrefix + wecomID, Role: consts.UserRoleUser, CreatedAt: time.Now(), LastAccess: time.Now()}).Error)
	env.must(env.db.Create(&domain.UserIdentity{UserID: id, SourceType: consts.SourceTypeWeCom, UnionID: wecomID, Name: wecomID}).Error)
	env.t.Cleanup(func() {
		env.db.Where("user_id = ?", id).Delete(&domain.UserIdentity{})
		env.db.Where("id = ?", id).Delete(&domain.User{})
		env.db.Where("user_id = ?", id).Delete(&domain.KBUsers{})
	})
	return id
}

// TestIntegrationDeptKBAccountRecheck: a token stops working as soon as its
// account is deleted or its WeCom member leaves; an API token never does
// more than its creator can do now.
func TestIntegrationDeptKBAccountRecheck(t *testing.T) {
	env := newDeptEnv(t)
	A := env.kbA

	// deleted account: "login only" routes refuse the old token
	tok := env.jwt(roleNoKB)
	if r := env.doBearer(tok, "GET", "/api/v1/user", ""); !r.Success {
		t.Fatalf("user info before deletion: %s", r.Body)
	}
	env.must(env.db.Where("id = ?", env.users[roleNoKB]).Delete(&domain.User{}).Error)
	for _, target := range []string{"/api/v1/user", "/api/v1/user/list", "/api/v1/knowledge_base/list"} {
		if r := env.doBearer(tok, "GET", target, ""); r.Code != http.StatusUnauthorized {
			t.Errorf("deleted account %s: status %d (%s)", target, r.Code, r.Body)
		}
	}

	// WeCom account: refused once the member left the corp
	wid := "it-wecom-" + uuid.NewString()[:8]
	uid := env.addWecomUser(wid)
	env.must(env.db.Create(&domain.KBUsers{KBId: A, UserId: uid, Perm: consts.UserKBPermissionDocManage, CreatedAt: time.Now()}).Error)
	env.users["wecom"] = uid
	env.members.active[wid] = true
	if r := env.do("wecom", "GET", "/api/v1/knowledge_base/detail?id="+A, ""); !r.Success {
		t.Fatalf("active WeCom member: %s", r.Body)
	}
	// WeCom unreachable: 503, not 401 (the console keeps its token)
	env.members.down = map[string]bool{wid: true}
	if r := env.do("wecom", "GET", "/api/v1/knowledge_base/detail?id="+A, ""); r.Code != http.StatusServiceUnavailable ||
		!strings.Contains(r.Body, "稍后再试") {
		t.Errorf("WeCom unreachable: status %d (%s)", r.Code, r.Body)
	}
	env.members.down = nil
	env.members.active[wid] = false
	for _, target := range []string{"/api/v1/user", "/api/v1/knowledge_base/detail?id=" + A} {
		if r := env.do("wecom", "GET", target, ""); r.Code != http.StatusUnauthorized {
			t.Errorf("WeCom member who left %s: status %d (%s)", target, r.Code, r.Body)
		}
	}

	// API token: limited by the creator's current permission
	token := "it" + strings.ReplaceAll(uuid.NewString(), "-", "")
	env.must(env.db.Create(&domain.APIToken{ID: uuid.NewString(), Name: "it", UserID: env.users[roleDoc], Token: token, KbId: A,
		Permission: consts.UserKBPermissionFullControl, CreatedAt: time.Now(), UpdatedAt: time.Now()}).Error)
	t.Cleanup(func() { env.db.Where("token = ?", token).Delete(&domain.APIToken{}) })
	if r := env.doBearer(token, "GET", "/api/v1/app/detail?kb_id="+A+"&type=1", ""); !r.Success {
		t.Fatalf("token within the creator's permission: %s", r.Body)
	}
	if r := env.doBearer(token, "GET", "/api/v1/knowledge_base/user/list?kb_id="+A, ""); r.Code != http.StatusForbidden {
		t.Errorf("full-control token of a document manager listing members: status %d", r.Code)
	}
	env.must(env.db.Where("kb_id = ? AND user_id = ?", A, env.users[roleDoc]).Delete(&domain.KBUsers{}).Error)
	if r := env.doBearer(token, "GET", "/api/v1/app/detail?kb_id="+A+"&type=1", ""); r.Code != http.StatusForbidden {
		t.Errorf("token of a removed member: status %d", r.Code)
	}
	env.must(env.db.Where("id = ?", env.users[roleDoc]).Delete(&domain.User{}).Error)
	if r := env.doBearer(token, "GET", "/api/v1/app/detail?kb_id="+A+"&type=1", ""); r.Code != http.StatusUnauthorized {
		t.Errorf("token of a deleted account: status %d", r.Code)
	}
}

// TestIntegrationDeptKBWecomAccountPassword: a WeCom account never gets a
// password, and nobody can create one by hand.
func TestIntegrationDeptKBWecomAccountPassword(t *testing.T) {
	env := newDeptEnv(t)
	uid := env.addWecomUser("it-pw-" + uuid.NewString()[:8])
	if r := env.do(roleAdmin, "PUT", "/api/v1/user/reset_password", `{"id":"`+uid+`","new_password":"Abcdef123456"}`); r.Success {
		t.Fatal("password set on a WeCom account")
	}
	var u domain.User
	env.must(env.db.Where("id = ?", uid).First(&u).Error)
	if u.Password != "" {
		t.Fatal("password stored")
	}
	for _, account := range []string{"wecom:fake", "WeCom:fake", "WECOM:fake"} {
		if r := env.do(roleAdmin, "POST", "/api/v1/user/create", `{"account":"`+account+`","password":"Abcdef123456","role":"user"}`); r.Success {
			t.Fatalf("account %s created by hand", account)
		}
	}
	// the prefix is reserved whatever its case
	legacy := uuid.NewString()
	env.must(env.db.Create(&domain.User{ID: legacy, Account: "WeCom:it-" + legacy[:8], Role: consts.UserRoleUser, CreatedAt: time.Now()}).Error)
	t.Cleanup(func() { env.db.Where("id = ?", legacy).Delete(&domain.User{}) })
	if r := env.do(roleAdmin, "PUT", "/api/v1/user/reset_password", `{"id":"`+legacy+`","new_password":"Abcdef123456"}`); r.Success {
		t.Fatal("password set on a WeCom: account")
	}
}

// TestIntegrationDeptKBSessions: changing the login of A signs out A's
// visitors, not B's.
func TestIntegrationDeptKBSessions(t *testing.T) {
	env := newDeptEnv(t)
	sess := func(kb string) string {
		var buf bytes.Buffer
		env.must(gob.NewEncoder(&buf).Encode(map[any]any{"kb_id": kb, "user_id": uint(1)}))
		return buf.String()
	}
	env.must(env.rdb.Set(context.Background(), "session_it_a", sess(env.kbA), 0).Err())
	env.must(env.rdb.Set(context.Background(), "session_it_b", sess(env.kbB), 0).Err())

	r := env.do(roleFull, "GET", "/api/v1/knowledge_base/detail?id="+env.kbA, "")
	var d domain.KnowledgeBaseDetail
	env.must(json.Unmarshal(r.Data, &d))
	d.AccessSettings.SimpleAuth.Password = "changed"
	b, _ := json.Marshal(domain.UpdateKnowledgeBaseReq{ID: env.kbA, AccessSettings: &d.AccessSettings})
	if r := env.do(roleFull, "PUT", "/api/v1/knowledge_base/detail", string(b)); !r.Success {
		t.Fatalf("update: %s", r.Body)
	}
	n, err := env.rdb.Exists(context.Background(), "session_it_a", "session_it_b").Result()
	env.must(err)
	if a, _ := env.rdb.Exists(context.Background(), "session_it_a").Result(); a != 0 {
		t.Error("A's visitor session survived the change of A's login")
	}
	if n != 1 {
		t.Errorf("B's visitor session deleted by the change of A's login (%d left)", n)
	}
}

// TestIntegrationDeptKBThreePermissions: the three member permissions can be
// granted (the open-source build used to refuse all but full control).
func TestIntegrationDeptKBThreePermissions(t *testing.T) {
	env := newDeptEnv(t)
	A := env.kbA
	for _, by := range []string{roleFull, roleAdmin} {
		env.must(env.db.Where("kb_id = ? AND user_id = ?", A, env.users[roleNoKB]).Delete(&domain.KBUsers{}).Error)
		if r := env.do(by, "POST", "/api/v1/knowledge_base/user/invite", `{"kb_id":"`+A+`","user_id":"`+env.users[roleNoKB]+`","perm":"doc_manage"}`); !r.Success {
			t.Fatalf("%s inviting a document manager: %s", by, r.Body)
		}
		if p := env.perm(A, roleNoKB); p != consts.UserKBPermissionDocManage {
			t.Fatalf("invited with %q", p)
		}
		if r := env.do(by, "PATCH", "/api/v1/knowledge_base/user/update", `{"kb_id":"`+A+`","user_id":"`+env.users[roleNoKB]+`","perm":"data_operate"}`); !r.Success {
			t.Fatalf("%s changing to data operation: %s", by, r.Body)
		}
		if p := env.perm(A, roleNoKB); p != consts.UserKBPermissionDataOperate {
			t.Fatalf("changed to %q", p)
		}
	}
	// unknown permissions are refused
	if r := env.do(roleFull, "PATCH", "/api/v1/knowledge_base/user/update", `{"kb_id":"`+A+`","user_id":"`+env.users[roleNoKB]+`","perm":"admin"}`); r.Success {
		t.Fatal("unknown permission accepted")
	}
}

// fakeWecom is the WeCom API: code "c-<userid>" signs in <userid>; members
// have a status (1 active, 5 left) or do not exist (60111). The directory:
// depts and their members (deptMembers); dirErr makes department/list fail
// with that errcode. Profiles and member lists carry personal fields
// (privateFields) that must never reach the admin console.
type fakeWecom struct {
	mu          sync.Mutex
	status      map[string]int
	depts       []map[string]any
	deptMembers map[string][]string // department id -> userids
	names       map[string]string   // userid -> name (default "成员<userid>")
	dirErr      int
	deptReads   int
}

// privateFields: what WeCom may return about a member besides userid, name
// and departments.
var privateFields = map[string]any{"mobile": "13800000000", "email": "it-private@corp.example", "biz_mail": "it-biz@corp.example",
	"position": "it-private-position", "avatar": "https://wework.example/it-avatar.png", "telephone": "010-00000000", "address": "it-private-address"}

func (f *fakeWecom) name(id string) string {
	if n, ok := f.names[id]; ok {
		return n
	}
	return "成员" + id
}

func (f *fakeWecom) set(id string, status int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.status[id] = status
}

func (f *fakeWecom) serve(t *testing.T) *httptest.Server {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		w.Header().Set("Content-Type", "application/json")
		enc := json.NewEncoder(w)
		switch r.URL.Path {
		case "/cgi-bin/gettoken":
			_ = enc.Encode(map[string]any{"errcode": 0, "access_token": "tok", "expires_in": 7200})
		case "/cgi-bin/auth/getuserinfo":
			_ = enc.Encode(map[string]any{"errcode": 0, "userid": strings.TrimPrefix(q.Get("code"), "c-")})
		case "/cgi-bin/user/get":
			f.mu.Lock()
			st, ok := f.status[q.Get("userid")]
			f.mu.Unlock()
			if !ok {
				_ = enc.Encode(map[string]any{"errcode": 60111, "errmsg": "userid not found"})
				return
			}
			resp := map[string]any{"errcode": 0, "userid": q.Get("userid"), "name": f.name(q.Get("userid")), "department": []int{1}, "status": st}
			for k, v := range privateFields {
				resp[k] = v
			}
			_ = enc.Encode(resp)
		case "/cgi-bin/department/list":
			f.mu.Lock()
			defer f.mu.Unlock()
			f.deptReads++
			if f.dirErr != 0 {
				_ = enc.Encode(map[string]any{"errcode": f.dirErr, "errmsg": "it failure"})
				return
			}
			_ = enc.Encode(map[string]any{"errcode": 0, "department": f.depts})
		case "/cgi-bin/user/simplelist":
			f.mu.Lock()
			defer f.mu.Unlock()
			var list []map[string]any
			for _, id := range f.deptMembers[q.Get("department_id")] {
				m := map[string]any{"userid": id, "name": f.name(id), "department": []json.Number{json.Number(q.Get("department_id"))}}
				for k, v := range privateFields {
					m[k] = v
				}
				list = append(list, m)
			}
			_ = enc.Encode(map[string]any{"errcode": 0, "userlist": list})
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	return srv
}

type deptKV struct {
	mu sync.Mutex
	m  map[string]string
}

func (m *deptKV) Put(_ context.Context, k, v string, _ time.Duration) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.m[k] = v
	return nil
}

func (m *deptKV) Take(_ context.Context, k string) (string, bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	v, ok := m.m[k]
	delete(m.m, k)
	return v, ok, nil
}

// TestIntegrationDeptKBWecomLogin: WeCom login to the admin console for the
// administrators of WECOM_ADMIN_USERIDS (unchanged), members added to a
// knowledge base (normal users, only their knowledge bases), members not
// added (refused, no account), removed members, members who left the corp,
// and an administrator removed from the list.
func TestIntegrationDeptKBWecomLogin(t *testing.T) {
	env := newDeptEnv(t)
	A, B := env.kbA, env.kbB
	suffix := strings.ToLower(uuid.NewString()[:8])
	boss, zhang, li, ghost := "itboss"+suffix, "itzhang"+suffix, "itli"+suffix, "itghost"+suffix
	wc := &fakeWecom{status: map[string]int{boss: 1, zhang: 1, li: 1}}
	srv := wc.serve(t)
	t.Cleanup(func() {
		var ids []string
		env.db.Model(&domain.User{}).Where("account IN ?", []string{"wecom:" + boss, "wecom:" + zhang, "wecom:" + li, "wecom:" + ghost}).Pluck("id", &ids)
		env.db.Where("user_id IN ?", ids).Delete(&domain.KBUsers{})
		env.db.Where("user_id IN ?", ids).Delete(&domain.UserIdentity{})
		env.db.Where("id IN ?", ids).Delete(&domain.User{})
	})

	wcfg := config.WecomConfig{CorpID: "ww1", AgentID: "1000002", Secret: "s", CallbackBaseURL: "https://wiki.it.example",
		AdminConsoleURL: "https://admin.it.example", AdminUserIDs: []string{boss}}
	userUsecase, err := usecase.NewUserUsecase(pgrepo.NewUserRepository(env.db, env.logger), env.logger, env.cfg)
	env.must(err)
	newUC := func(cfg config.WecomConfig) *usecase.WecomAuthUsecase {
		repo := pgrepo.NewWecomAuthRepo(env.db, env.logger)
		uc := usecase.NewWecomAuthUsecaseWith(cfg, wecomauth.New("ww1", "1000002", "s", srv.URL, srv.Client()),
			repo, &deptKV{m: map[string]string{}}, pgrepo.NewKnowledgeBaseRepository(env.db, env.cfg, env.logger, nil),
			userUsecase.GenerateToken, env.logger)
		usecase.SetConsoleMemberStoreForTest(uc, repo)
		return uc
	}
	uc := newUC(wcfg)
	env.members.delegate = uc
	v1.NewWecomLoginHandler(env.e, env.base, env.logger, uc, env.rdb)

	ctx := context.Background()
	login := func(uc *usecase.WecomAuthUsecase, id string) (string, error) {
		u, err := uc.AdminAuthURL(ctx, "nonce", false)
		env.must(err)
		pu, err := url.Parse(u)
		env.must(err)
		code, err := uc.AdminCallback(ctx, "c-"+id, pu.Query().Get("state"))
		if err != nil {
			return "", err
		}
		return uc.AdminExchange(ctx, code, "nonce")
	}
	account := func(id string) *domain.User {
		var u domain.User
		if err := env.db.Where("account = ?", "wecom:"+id).First(&u).Error; err != nil {
			return nil
		}
		return &u
	}
	kbIDs := func(tok string) []string {
		r := env.doBearer(tok, "GET", "/api/v1/knowledge_base/list", "")
		if !r.Success {
			t.Fatalf("list: %s", r.Body)
		}
		var items []domain.KnowledgeBaseListItem
		env.must(json.Unmarshal(r.Data, &items))
		var ids []string
		for _, it := range items {
			if it.ID == A || it.ID == B {
				ids = append(ids, it.ID)
			}
		}
		return ids
	}
	invite := func(by, kb, id, perm string) deptResp {
		return env.do(by, "POST", "/api/v1/knowledge_base/user/invite/wecom", `{"kb_id":"`+kb+`","wecom_userid":"`+id+`","perm":"`+perm+`"}`)
	}

	// administrator in the list: unchanged, sees everything
	tok, err := login(uc, boss)
	if err != nil {
		t.Fatalf("admin login: %v", err)
	}
	if u := account(boss); u == nil || u.Role != consts.UserRoleAdmin {
		t.Fatalf("admin account: %+v", u)
	}
	if got := kbIDs(tok); len(got) != 2 {
		t.Fatalf("admin sees %v", got)
	}

	// not added: refused with the userid, no account
	_, err = login(uc, zhang)
	var np *usecase.WecomNotProvisionedError
	if !errors.As(err, &np) || np.UserID != zhang {
		t.Fatalf("member not added: %v", err)
	}
	if account(zhang) != nil {
		t.Fatal("account created for a member who was not added")
	}

	// who may add whom
	for _, c := range []struct {
		by, kb, id, perm string
		code             int
		ok               bool
	}{
		{roleDoc, A, zhang, "doc_manage", http.StatusForbidden, false},   // not full control
		{roleData, A, zhang, "doc_manage", http.StatusForbidden, false},  // not full control
		{roleFullB, A, zhang, "doc_manage", http.StatusForbidden, false}, // another knowledge base
		{roleFull, B, zhang, "doc_manage", http.StatusForbidden, false},  // another knowledge base
		{roleFull, A, boss, "doc_manage", http.StatusOK, false},          // a system administrator
		{roleFull, A, ghost, "doc_manage", http.StatusOK, false},         // not in the corp
		{roleFull, A, "bad id", "doc_manage", http.StatusOK, false},      // not a userid
		{roleFull, A, zhang, "admin", http.StatusOK, false},              // not a permission
		{roleFull, A, strings.ToUpper(zhang), "doc_manage", http.StatusOK, true},
		{roleFull, A, zhang, "doc_manage", http.StatusOK, false}, // already a member
	} {
		r := invite(c.by, c.kb, c.id, c.perm)
		if r.Code != c.code || r.Success != c.ok {
			t.Errorf("%s adds %s to %s: status %d success %v (%s)", c.by, c.id, c.kb, r.Code, r.Success, r.Body)
		}
		if r.Success {
			// the WeCom name, shown as "已添加：name（userid）"
			var added v1.WecomMemberInviteResp
			env.must(json.Unmarshal(r.Data, &added))
			if added.Name != "成员"+zhang || added.WecomUserID != zhang || added.Account != "wecom:"+zhang {
				t.Errorf("invite response: %+v", added)
			}
		}
	}

	// the WeCom name to confirm before adding: full control of the
	// knowledge base, the same refusals as adding, nothing written
	lookup := func(by, kb, id string) deptResp {
		return env.do(by, "GET", "/api/v1/knowledge_base/user/invite/wecom/lookup?kb_id="+kb+"&wecom_userid="+url.QueryEscape(id), "")
	}
	for _, by := range []string{roleDoc, roleFullB} {
		if r := lookup(by, A, li); r.Code != http.StatusForbidden {
			t.Errorf("%s looking up a member for A: status %d", by, r.Code)
		}
	}
	for _, id := range []string{ghost, "bad id"} {
		if r := lookup(roleFull, A, id); r.Success {
			t.Errorf("lookup of %q accepted: %s", id, r.Body)
		}
	}
	// an administrator is looked up like anyone else (adding is refused)
	if r := lookup(roleFull, A, boss); !r.Success {
		t.Errorf("lookup of an administrator: %s", r.Body)
	}
	// at most 30 lookups per caller and minute
	for i := 0; i < 30; i++ {
		if r := lookup(roleAdmin, A, li); !r.Success {
			t.Fatalf("lookup %d: %s", i+1, r.Body)
		}
	}
	if r := lookup(roleAdmin, A, li); r.Code != http.StatusTooManyRequests {
		t.Errorf("31st lookup in a minute: status %d", r.Code)
	}
	if r := lookup(roleFull, A, li); !r.Success {
		t.Errorf("another caller limited too: %s", r.Body)
	}
	r := lookup(roleFull, A, strings.ToUpper(li))
	var found v1.WecomMemberLookupResp
	if !r.Success || json.Unmarshal(r.Data, &found) != nil || found.Name != "成员"+li || found.WecomUserID != li {
		t.Fatalf("lookup: %s", r.Body)
	}
	if account(li) != nil {
		t.Fatal("lookup created an account")
	}
	if account(ghost) != nil {
		t.Fatal("account created for a userid not in the corp")
	}
	if u := account(boss); u == nil || u.Role != consts.UserRoleAdmin {
		t.Fatalf("admin account after invitation attempt: %+v", u)
	}

	// the member list shows the WeCom name next to the account
	r = env.do(roleFull, "GET", "/api/v1/knowledge_base/user/list?kb_id="+A, "")
	var listed []kbv1.KBUserListItemResp
	env.must(json.Unmarshal(r.Data, &listed))
	names := map[string]string{}
	for _, it := range listed {
		names[it.Account] = it.Name
	}
	if n, ok := names["wecom:"+zhang]; !ok || n != "成员"+zhang {
		t.Errorf("WeCom member in the list: %q (%v)", n, names)
	}
	var docAccount string
	env.must(env.db.Model(&domain.User{}).Where("id = ?", env.users[roleDoc]).Pluck("account", &docAccount).Error)
	if n, ok := names[docAccount]; !ok || n != "" {
		t.Errorf("local account in the list: %q %v", n, ok)
	}

	// added: a normal user who sees only A
	tok, err = login(uc, zhang)
	if err != nil {
		t.Fatalf("added member login: %v", err)
	}
	if u := account(zhang); u == nil || u.Role != consts.UserRoleUser {
		t.Fatalf("member account: %+v", u)
	}
	if got := kbIDs(tok); len(got) != 1 || got[0] != A {
		t.Fatalf("member sees %v", got)
	}
	if r := env.doBearer(tok, "GET", "/api/v1/app/detail?kb_id="+A+"&type=1", ""); !r.Success {
		t.Errorf("member reading A: %s", r.Body)
	}
	if r := env.doBearer(tok, "GET", "/api/v1/app/detail?kb_id="+B+"&type=1", ""); r.Code != http.StatusForbidden {
		t.Errorf("member reading B: status %d", r.Code)
	}
	if r := env.doBearer(tok, "GET", "/api/v1/knowledge_base/user/list?kb_id="+A, ""); r.Code != http.StatusForbidden {
		t.Errorf("document manager listing members: status %d", r.Code)
	}

	// removed from A: the token loses A at once, a new login is refused
	zid := account(zhang).ID
	if r := env.do(roleFull, "DELETE", "/api/v1/knowledge_base/user/delete?kb_id="+A+"&user_id="+zid, ""); !r.Success {
		t.Fatalf("remove: %s", r.Body)
	}
	if got := kbIDs(tok); len(got) != 0 {
		t.Errorf("removed member sees %v", got)
	}
	if r := env.doBearer(tok, "GET", "/api/v1/app/detail?kb_id="+A+"&type=1", ""); r.Code != http.StatusForbidden {
		t.Errorf("removed member reading A: status %d", r.Code)
	}
	if _, err := login(uc, zhang); !errors.Is(err, usecase.ErrWecomNotProvisioned) {
		t.Errorf("removed member login: %v", err)
	}

	// left the corp: the token stops working, a new login is refused
	if r := invite(roleFull, A, li, "data_operate"); !r.Success {
		t.Fatalf("add li: %s", r.Body)
	}
	tokLi, err := login(uc, li)
	if err != nil {
		t.Fatalf("li login: %v", err)
	}
	wc.set(li, 5)
	if r := env.doBearer(tokLi, "GET", "/api/v1/user", ""); r.Code != http.StatusUnauthorized {
		t.Errorf("member who left: status %d", r.Code)
	}
	if _, err := login(uc, li); !errors.Is(err, usecase.ErrWecomForbidden) {
		t.Errorf("login of a member who left: %v", err)
	}

	// administrator removed from the list: demoted, and refused without a
	// knowledge base
	cfg2 := wcfg
	cfg2.AdminUserIDs = []string{"someone-else"}
	uc2 := newUC(cfg2)
	if _, err := login(uc2, boss); !errors.Is(err, usecase.ErrWecomNotProvisioned) {
		t.Errorf("former admin login: %v", err)
	}
	if u := account(boss); u == nil || u.Role != consts.UserRoleUser {
		t.Errorf("former admin account: %+v", u)
	}
}

// Who may call an admin route, by the caller's standing on knowledge base A.
const (
	needAdmin  = "admin"  // system administrator
	needFull   = "full"   // full control of A
	needDoc    = "doc"    // document management of A (or full control)
	needData   = "data"   // data operation of A (or full control)
	needMember = "member" // any permission on A
	needAnyDoc = "anydoc" // document management or full control of some knowledge base
	needLogin  = "login"  // any signed-in account
	// needSession, appended to another need: and only with an admin-console
	// session (API tokens are refused)
	needSession = "+session"
)

// allowedOnA reports whether role passes need for knowledge base A in the
// fixture: full, doc and data are members of A, fullB has full control of B
// only, nokb is a member of nothing.
func allowedOnA(role, need string) bool {
	if role == roleAdmin || need == needLogin {
		return true
	}
	switch need {
	case needFull:
		return role == roleFull
	case needDoc:
		return role == roleFull || role == roleDoc
	case needData:
		return role == roleFull || role == roleData
	case needMember:
		return role == roleFull || role == roleDoc || role == roleData
	case needAnyDoc:
		return role == roleFull || role == roleDoc || role == roleFullB
	}
	return false
}

// TestIntegrationDeptKBRouteMatrix: every admin route against the three
// permissions of knowledge base A, a full-control member of knowledge base
// B (cross knowledge base), an account without a knowledge base and a
// system administrator. The handlers are built without their usecases: a
// request the permission checks let through panics in the handler (500 by
// Recover) or fails validation, a refused one gets 401/403.
// asNobody: a caller no admin route may let through (an MCP token).
const asNobody = "nobody"

func TestIntegrationDeptKBRouteMatrix(t *testing.T) {
	env := newDeptEnv(t)
	A := env.kbA
	e := echo.New()
	e.Logger.SetOutput(io.Discard) // the recovered panics
	e.Binder = &pwhttp.MyBinder{}
	e.Validator = testValidator{v: validator.New()}
	e.Use(echomw.Recover())
	base := handler.NewBaseHandler(e, env.logger, env.cfg, env.auth, nil, captcha.NewCaptcha())
	v1.NewAppHandler(e, base, env.logger, env.auth, nil, nil, nil, env.cfg)
	v1.NewAuthV1Handler(e, base, env.logger, nil)
	v1.NewCommentHandler(e, base, env.logger, env.auth, nil)
	v1.NewConversationHandler(e, base, env.logger, env.auth, nil)
	v1.NewCrawlerHandler(e, base, env.auth, env.logger, env.cfg, nil, nil)
	v1.NewCreationHandler(e, base, env.logger, nil)
	v1.NewFileHandler(e, base, env.logger, env.auth, nil, env.cfg, nil, nil, nil)
	v1.NewFileAccessHandler(e, base, env.logger, env.auth, nil)
	v1.NewKnowledgeBaseHandler(base, e, nil, nil, env.auth, env.logger)
	v1.NewModelHandler(e, base, env.logger, env.auth, nil, nil)
	v1.NewNavHandler(base, e, nil, env.auth, env.logger)
	v1.NewNodeHandler(base, e, nil, env.auth, env.logger)
	v1.NewStatHandler(base, e, nil, env.logger, env.auth)
	v1.NewUserHandler(e, base, env.logger, nil, env.auth, env.cfg, env.rdb)
	v1.NewWecomLoginHandler(e, base, env.logger, nil, nil)
	v1.NewMCPTokenHandler(e, base, env.logger, env.auth, nil)
	v1.NewMCPReaderHandler(e, base, env.logger, env.auth, nil, nil)
	v1.NewShareLinkHandler(e, base, env.logger, env.auth, nil)
	v1.NewAuthGroupHandler(e, base, env.logger, env.auth, nil)
	v1.NewAuthGroupSyncHandler(e, base, env.logger, env.auth, nil)
	v1.NewDocFeedbackHandler(e, base, env.logger, env.auth, nil)
	v1.NewQASettingHandler(e, base, env.logger, env.auth, nil)
	v1.NewContributeHandler(e, base, env.logger, env.auth, nil)
	v1.NewAPITokenHandler(e, base, env.logger, env.auth, nil)

	kbBody := `{"kb_id":"` + A + `"}`
	q := "?kb_id=" + A
	routes := []struct{ method, path, body, need string }{
		{"GET", "/api/v1/app/detail" + q + "&type=1", "", needDoc},
		{"PUT", "/api/v1/app?id=x", kbBody, needFull},
		{"DELETE", "/api/v1/app" + q + "&id=x", "", needFull},
		{"POST", "/api/v1/app/openai_api/reset_secret", kbBody, needFull + needSession},
		{"GET", "/api/v1/auth/get" + q, "", needFull},
		{"POST", "/api/v1/auth/set", kbBody, needFull},
		{"DELETE", "/api/v1/auth/delete" + q, "", needFull + needSession},
		{"GET", "/api/v1/comment" + q, "", needData},
		{"POST", "/api/v1/comment/delete", kbBody, needData},
		{"GET", "/api/v1/conversation" + q, "", needData},
		{"GET", "/api/v1/conversation/detail" + q + "&id=x", "", needData},
		{"GET", "/api/v1/conversation/message/list" + q, "", needData},
		{"GET", "/api/v1/conversation/message/detail" + q + "&id=x", "", needData},
		{"POST", "/api/v1/crawler/parse", kbBody, needDoc},
		{"POST", "/api/v1/crawler/export", kbBody, needDoc},
		// crawler results: checked against the task's knowledge base
		// (TestIntegrationKBScope* in kb_scope_upload_integration_test.go)
		{"POST", "/api/v1/creation/text", `{"text":"x"}`, needAnyDoc},
		{"POST", "/api/v1/creation/tab-complete", `{"prefix":"x"}`, needAnyDoc},
		{"POST", "/api/v1/file/upload/url", kbBody, needDoc},
		{"POST", "/api/v1/file/upload/url", `{"url":"https://example.com/a.png"}`, needAnyDoc},
		{"GET", "/api/v1/file/access" + q, "", needDoc},
		{"PUT", "/api/v1/file/access", kbBody, needFull},
		{"POST", "/api/v1/file/session", "", needLogin + needSession},
		{"DELETE", "/api/v1/file/session", "", needLogin + needSession},
		{"POST", "/api/v1/knowledge_base", kbBody, needAdmin},
		{"GET", "/api/v1/knowledge_base/list", "", needLogin},
		{"GET", "/api/v1/knowledge_base/detail?id=" + A, "", needMember},
		{"PUT", "/api/v1/knowledge_base/detail", `{"id":"` + A + `"}`, needFull},
		{"DELETE", "/api/v1/knowledge_base/detail?id=" + A, "", needAdmin},
		{"GET", "/api/v1/knowledge_base/user/list" + q, "", needFull + needSession},
		{"POST", "/api/v1/knowledge_base/user/invite", kbBody, needFull + needSession},
		{"PATCH", "/api/v1/knowledge_base/user/update", kbBody, needFull + needSession},
		{"DELETE", "/api/v1/knowledge_base/user/delete" + q, "", needFull + needSession},
		{"POST", "/api/v1/knowledge_base/user/invite/wecom", kbBody, needFull + needSession},
		{"GET", "/api/v1/knowledge_base/user/invite/wecom/lookup" + q + "&wecom_userid=x", "", needFull + needSession},
		{"GET", "/api/v1/knowledge_base/user/invite/wecom/directory" + q, "", needFull + needSession},
		{"POST", "/api/v1/knowledge_base/user/invite/wecom/directory/refresh", kbBody, needFull + needSession},
		{"GET", "/api/v1/knowledge_base/user/invite/wecom/directory/members" + q + "&keyword=x", "", needFull + needSession},
		{"POST", "/api/v1/knowledge_base/user/invite/wecom/batch", kbBody, needFull + needSession},
		{"POST", "/api/v1/knowledge_base/release", kbBody, needDoc},
		{"GET", "/api/v1/knowledge_base/release/list" + q, "", needDoc},
		{"GET", "/api/v1/model/list", "", needAdmin},
		{"POST", "/api/v1/model", "{}", needAdmin},
		{"POST", "/api/v1/model/check", "{}", needAdmin},
		{"POST", "/api/v1/model/provider/supported", "{}", needAdmin},
		{"PUT", "/api/v1/model", "{}", needAdmin},
		{"POST", "/api/v1/model/switch-mode", "{}", needAdmin},
		{"GET", "/api/v1/model/mode-setting", "", needAdmin},
		{"GET", "/api/v1/nav/list" + q, "", needDoc},
		{"POST", "/api/v1/nav/add", kbBody, needDoc},
		{"DELETE", "/api/v1/nav/delete" + q, "", needDoc},
		{"PATCH", "/api/v1/nav/update", kbBody, needDoc},
		{"POST", "/api/v1/nav/move", kbBody, needDoc},
		{"GET", "/api/v1/node/list" + q, "", needDoc},
		{"GET", "/api/v1/node/list/group/nav" + q, "", needDoc},
		{"GET", "/api/v1/node/stats" + q, "", needDoc},
		{"POST", "/api/v1/node", kbBody, needDoc},
		{"GET", "/api/v1/node/detail" + q + "&id=x", "", needDoc},
		{"PUT", "/api/v1/node/detail", kbBody, needDoc},
		{"POST", "/api/v1/node/summary", kbBody, needDoc},
		{"POST", "/api/v1/node/summary/stream", kbBody, needDoc},
		{"POST", "/api/v1/node/action", kbBody, needDoc},
		{"POST", "/api/v1/node/move", kbBody, needDoc},
		{"POST", "/api/v1/node/move/nav", kbBody, needDoc},
		{"POST", "/api/v1/node/batch_move", kbBody, needDoc},
		{"GET", "/api/v1/node/recommend_nodes" + q, "", needDoc},
		{"POST", "/api/v1/node/restudy", kbBody, needDoc},
		{"GET", "/api/v1/node/permission" + q + "&id=x", "", needDoc},
		{"PATCH", "/api/v1/node/permission/edit", kbBody, needDoc},
		{"GET", "/api/v1/stat/instant_count" + q, "", needData},
		{"GET", "/api/v1/stat/instant_pages" + q, "", needData},
		{"GET", "/api/v1/stat/count" + q, "", needData},
		{"GET", "/api/v1/stat/geo_count" + q, "", needData},
		{"GET", "/api/v1/stat/conversation_distribution" + q, "", needData},
		{"GET", "/api/v1/stat/hot_pages" + q, "", needData},
		{"GET", "/api/v1/stat/referer_hosts" + q, "", needData},
		{"GET", "/api/v1/stat/browsers" + q, "", needData},
		{"GET", "/api/v1/stat/trend" + q, "", needData},
		{"GET", "/api/v1/node/draft/snapshot/list" + q, "", needDoc},
		{"GET", "/api/v1/node/draft/snapshot/detail" + q, "", needDoc},
		{"POST", "/api/v1/node/draft/snapshot/restore", kbBody, needDoc},
		{"POST", "/api/v1/node/draft/release/restore", kbBody, needDoc},
		{"GET", "/api/pro/v1/node/release/list" + q, "", needDoc},
		{"GET", "/api/pro/v1/node/release/detail" + q, "", needDoc},
		{"POST", "/api/pro/v1/auth/group/sync", kbBody, needFull + needSession},
		{"GET", "/api/pro/v1/auth/group/sync/status" + q, "", needFull},
		{"PATCH", "/api/pro/v1/auth/group/sync/setting", kbBody, needFull + needSession},
		{"POST", "/api/pro/v1/comment_moderate", kbBody, needData},
		{"GET", "/api/pro/v1/document/list" + q, "", needData},
		{"DELETE", "/api/pro/v1/document/feedback" + q, "", needData},
		{"GET", "/api/pro/v1/block" + q, "", needFull},
		{"POST", "/api/pro/v1/block", kbBody, needFull},
		{"GET", "/api/pro/v1/prompt" + q, "", needFull},
		{"PUT", "/api/pro/v1/prompt", kbBody, needFull},
		{"GET", "/api/pro/v1/contribute/list" + q, "", needDoc},
		{"GET", "/api/pro/v1/contribute/detail" + q + "&id=x", "", needDoc},
		{"POST", "/api/pro/v1/contribute/audit", kbBody, needDoc},
		{"GET", "/api/v1/user", "", needLogin},
		{"GET", "/api/v1/user/list", "", needAdmin},
		{"POST", "/api/v1/user/create", "{}", needAdmin},
		{"PUT", "/api/v1/user/reset_password", "{}", needAdmin},
		{"DELETE", "/api/v1/user/delete?id=x", "", needAdmin},
		{"POST", "/api/v1/mcp_token", kbBody, needDoc + needSession},
		{"GET", "/api/v1/mcp_token/list", "", needLogin + needSession},
		{"POST", "/api/v1/mcp_token/revoke", `{"id":"x"}`, needLogin + needSession},
		{"GET", "/api/v1/mcp_token/kb/list" + q, "", needFull + needSession},
		{"POST", "/api/v1/mcp_token/kb/revoke", `{"kb_id":"` + A + `","id":"x"}`, needFull + needSession},
		{"GET", "/api/v1/mcp_reader/setting" + q, "", needFull + needSession},
		{"PUT", "/api/v1/mcp_reader/setting", kbBody, needFull + needSession},
		{"GET", "/api/v1/mcp_reader/keys" + q, "", needFull + needSession},
		{"POST", "/api/v1/mcp_reader/keys/revoke", kbBody, needFull + needSession},
		{"POST", "/api/v1/mcp_reader/keys/revoke_all", kbBody, needFull + needSession},
		// share links: who manages which link, IP addresses and the list of
		// every knowledge base: TestIntegrationShareLinkConsole
		{"GET", "/api/v1/share_link/setting" + q, "", needDoc + needSession},
		{"PUT", "/api/v1/share_link/setting", kbBody, needFull + needSession},
		{"GET", "/api/v1/share_link/preview" + q + "&node_id=x", "", needDoc + needSession},
		{"POST", "/api/v1/share_link", kbBody, needDoc + needSession},
		{"GET", "/api/v1/share_link/list" + q, "", needDoc + needSession},
		{"GET", "/api/v1/share_link/all", "", needAdmin + needSession},
		{"GET", "/api/v1/share_link/secret" + q + "&id=x", "", needDoc + needSession},
		{"POST", "/api/v1/share_link/update", kbBody, needDoc + needSession},
		{"POST", "/api/v1/share_link/disable", kbBody, needDoc + needSession},
		{"POST", "/api/v1/share_link/enable", kbBody, needDoc + needSession},
		{"POST", "/api/v1/share_link/delete", kbBody, needDoc + needSession},
		{"GET", "/api/v1/share_link/visits" + q + "&id=x", "", needDoc + needSession},
		{"GET", "/api/v1/share_link/audits" + q, "", needDoc + needSession},
		{"POST", "/api/pro/v1/token/create", kbBody, needFull + needSession},
		{"GET", "/api/pro/v1/token/list" + q, "", needFull + needSession},
		{"PATCH", "/api/pro/v1/token/update", kbBody, needFull + needSession},
		{"DELETE", "/api/pro/v1/token/delete" + q + "&id=x", "", needFull + needSession},
		{"POST", "/api/pro/v1/auth/group/create", kbBody, needFull + needSession},
		{"PATCH", "/api/pro/v1/auth/group/update", kbBody, needFull + needSession},
		{"PATCH", "/api/pro/v1/auth/group/move", kbBody, needFull + needSession},
		{"DELETE", "/api/pro/v1/auth/group/delete" + q + "&id=1", "", needFull + needSession},
		{"GET", "/api/pro/v1/auth/group/list" + q, "", needDoc},
		{"GET", "/api/pro/v1/auth/group/tree" + q, "", needDoc},
		{"GET", "/api/pro/v1/auth/group/detail" + q + "&id=1", "", needDoc},
	}
	// a route added without a line above fails here
	elsewhere := map[string]bool{
		// signing in: no account yet
		"POST /api/v1/user/login": true, "POST /api/v1/user/login/captcha/challenge": true, "POST /api/v1/user/login/captcha/redeem": true,
		"GET /api/v1/user/login/wecom/config": true, "POST /api/v1/user/login/wecom": true, "POST /api/v1/user/login/wecom/exchange": true,
		// upload callback of the crawler, with its own token (not an account)
		"POST /api/v1/file/upload/anydoc": true,
		// below, and crawler results (see above)
		"POST /api/v1/file/upload": true, "GET /api/v1/crawler/result": true, "POST /api/v1/crawler/results": true,
	}
	// nor may a route have two lines (left by a merge, say) unless their
	// bodies differ: the query is not compared
	listed, lines := map[string]bool{}, map[string]bool{}
	for _, r := range routes {
		path, _, _ := strings.Cut(r.path, "?")
		k := r.method + " " + path
		if lines[k+r.body] {
			t.Errorf("%s is in the route matrix twice", k)
		}
		listed[k], lines[k+r.body] = true, true
	}
	registered := map[string]bool{}
	for _, rt := range e.Routes() {
		k := rt.Method + " " + rt.Path
		registered[k] = true
		if strings.HasPrefix(rt.Path, "/api/") && rt.Method != echo.RouteNotFound && !listed[k] && !elsewhere[k] {
			t.Errorf("%s is not in the route matrix", k)
		}
	}
	for k := range elsewhere {
		if !registered[k] {
			t.Errorf("%s is no route", k)
		}
	}
	// callers: the accounts, and API tokens of A (created by a member with
	// full control) that may do what a member with their permission may
	type caller struct {
		name, bearer, as string
		token            bool // an API token: refused where needSession
	}
	var callers []caller
	for _, role := range []string{roleAdmin, roleFull, roleDoc, roleData, roleFullB, roleNoKB} {
		callers = append(callers, caller{name: role, bearer: env.jwt(role), as: role})
	}
	const full, doc, data = consts.UserKBPermissionFullControl, consts.UserKBPermissionDocManage, consts.UserKBPermissionDataOperate
	for _, c := range []struct {
		creator, kb string
		perm        consts.UserKBPermission
		legacy      bool
		as          string
	}{
		{roleFull, A, full, false, roleFull}, {roleFull, A, doc, false, roleDoc}, {roleFull, A, data, false, roleData},
		{roleFull, A, full, true, roleFull}, // made by an older build
		// of an administrator: never more than its own permission
		{roleAdmin, A, full, false, roleFull}, {roleAdmin, A, data, false, roleData},
		// the creator was demoted since: the lower of the two
		{roleDoc, A, full, false, roleDoc}, {roleData, A, full, false, roleData},
		{roleData, A, doc, false, asNobody}, {roleDoc, A, data, false, asNobody},
		// the creator is not a member (any more)
		{roleNoKB, A, full, false, asNobody}, {roleFullB, A, full, false, asNobody},
		// of knowledge base B
		{roleFullB, env.kbB, full, false, roleFullB}, {roleAdmin, env.kbB, full, false, roleFullB},
	} {
		callers = append(callers, caller{name: fmt.Sprintf("token(%s of %s, legacy %v, own %v)", c.perm, c.creator, c.legacy, c.kb == A),
			bearer: env.apiToken(c.creator, c.kb, c.perm, c.legacy), as: c.as, token: true})
	}
	// an MCP token (full control of A, created by a full-control member):
	// refused by every admin route
	mcpTok, err := env.mcp.Create(context.Background(), env.users[roleFull], &domain.MCPTokenCreateReq{KBID: A, Name: "it", Permission: consts.UserKBPermissionFullControl})
	env.must(err)
	callers = append(callers, caller{name: "mcp token", bearer: mcpTok.Token, as: asNobody})
	// a reader's key: refused as well, even if an API token looked like one
	readerKey := usecase.MCPReaderKeyPrefix + strings.Repeat("a", 43)
	env.must(env.db.Create(&domain.APIToken{ID: uuid.NewString(), Name: "it", UserID: env.users[roleFull], Token: readerKey, KbId: A,
		Permission: consts.UserKBPermissionFullControl, CreatedAt: time.Now(), UpdatedAt: time.Now()}).Error)
	callers = append(callers, caller{name: "reader's key", bearer: readerKey, as: asNobody})
	serve := func(req *http.Request) int {
		rec := httptest.NewRecorder()
		e.ServeHTTP(rec, req)
		return rec.Code
	}
	check := func(name string, who caller, need string, code int) {
		refused := code == http.StatusUnauthorized || code == http.StatusForbidden
		need, sessionOnly := strings.CutSuffix(need, needSession)
		want := who.as != asNobody && allowedOnA(who.as, need) && (!sessionOnly || !who.token)
		if want == refused {
			t.Errorf("%s as %s: status %d, want allowed=%v", name, who.name, code, want)
		}
	}
	for _, r := range routes {
		for _, who := range callers {
			var body io.Reader
			if r.body != "" {
				body = strings.NewReader(r.body)
			}
			req := httptest.NewRequest(r.method, r.path, body)
			if r.body != "" {
				req.Header.Set(echo.HeaderContentType, echo.MIMEApplicationJSON)
			}
			req.Header.Set(echo.HeaderAuthorization, "Bearer "+who.bearer)
			check(r.method+" "+r.path, who, r.need, serve(req))
		}
		// without a token
		if code := serve(httptest.NewRequest(r.method, r.path, nil)); code != http.StatusUnauthorized && code != http.StatusBadRequest {
			t.Errorf("%s %s without a token: status %d", r.method, r.path, code)
		}
	}

	// file upload (multipart), with and without a knowledge base
	upload := func(bearer, kb string) int {
		var buf bytes.Buffer
		w := multipart.NewWriter(&buf)
		if kb != "" {
			env.must(w.WriteField("kb_id", kb))
		}
		fw, err := w.CreateFormFile("file", "a.png")
		env.must(err)
		_, _ = fw.Write([]byte("png"))
		env.must(w.Close())
		req := httptest.NewRequest("POST", "/api/v1/file/upload", &buf)
		req.Header.Set(echo.HeaderContentType, w.FormDataContentType())
		req.Header.Set(echo.HeaderAuthorization, "Bearer "+bearer)
		return serve(req)
	}
	for _, who := range callers {
		check("upload to A", who, needDoc, upload(who.bearer, A))
		check("upload without a knowledge base", who, needAnyDoc, upload(who.bearer, ""))
	}
}
