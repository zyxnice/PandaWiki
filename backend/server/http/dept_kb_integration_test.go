//go:build integration

package http_test

import (
	"bytes"
	"context"
	"encoding/gob"
	"encoding/json"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/go-playground/validator"
	"github.com/golang-jwt/jwt/v5"
	"github.com/google/uuid"
	"github.com/labstack/echo/v4"
	echomw "github.com/labstack/echo/v4/middleware"

	"github.com/chaitin/panda-wiki/config"
	"github.com/chaitin/panda-wiki/consts"
	"github.com/chaitin/panda-wiki/domain"
	"github.com/chaitin/panda-wiki/handler"
	v1 "github.com/chaitin/panda-wiki/handler/v1"
	"github.com/chaitin/panda-wiki/log"
	"github.com/chaitin/panda-wiki/middleware"
	"github.com/chaitin/panda-wiki/pkg/captcha"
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
	// members: WeCom userid -> still active in the corp
	members fakeMembers
}

type fakeMembers map[string]bool

func (f fakeMembers) ConsoleMemberActive(_ context.Context, id string) bool { return f[id] }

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

	env := &deptEnv{t: t, db: db, rdb: rdb, cfg: cfg, logger: logger,
		kbA: "kb-a-" + uuid.NewString(), kbB: "kb-b-" + uuid.NewString(), users: map[string]string{}, members: fakeMembers{}}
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
		must(db.Create(&domain.App{ID: uuid.NewString(), KBID: kb, Name: "ding", Type: domain.AppTypeDingTalkBot,
			Settings: domain.AppSettings{DingTalkBotClientID: "it-client", DingTalkBotClientSecret: dingSecret}}).Error)
	}

	env.auth = middleware.NewJWTMiddleware(cfg, logger, pgrepo.NewUserAccessRepository(db, logger), pgrepo.NewAPITokenRepo(db, logger, rdb)).
		WithConsoleMemberChecker(env.members)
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
	appUsecase := usecase.NewAppUsecase(pgrepo.NewAppRepository(db, logger), nil, nil, nil, kbRepo, nil, logger, cfg, nil, rdb)
	v1.NewAppHandler(e, env.base, logger, env.auth, appUsecase, nil, nil, cfg)
	userUsecase, err := usecase.NewUserUsecase(userRepo, logger, cfg)
	must(err)
	v1.NewUserHandler(e, env.base, logger, userUsecase, env.auth, cfg, rdb)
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
	env.members[wid] = true
	if r := env.do("wecom", "GET", "/api/v1/knowledge_base/detail?id="+A, ""); !r.Success {
		t.Fatalf("active WeCom member: %s", r.Body)
	}
	env.members[wid] = false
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
	if r := env.do(roleAdmin, "POST", "/api/v1/user/create", `{"account":"wecom:fake","password":"Abcdef123456","role":"user"}`); r.Success {
		t.Fatal("account wecom:fake created by hand")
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
