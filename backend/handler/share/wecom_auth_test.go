package share

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gorilla/sessions"
	"github.com/labstack/echo-contrib/session"
	"github.com/labstack/echo/v4"

	"github.com/chaitin/panda-wiki/config"
	"github.com/chaitin/panda-wiki/consts"
	"github.com/chaitin/panda-wiki/domain"
	"github.com/chaitin/panda-wiki/handler"
	v1 "github.com/chaitin/panda-wiki/handler/v1"
	"github.com/chaitin/panda-wiki/log"
	"github.com/chaitin/panda-wiki/pkg/wecomauth"
	"github.com/chaitin/panda-wiki/usecase"
)

const (
	tKB       = "kb-1"
	tCallback = "https://wiki.example.com"
	tAdmin    = "https://wiki-admin.example.com"
)

// fake WeCom server: code "c-<userid>" maps to userid, "c-outsider" is a non-member
func newFakeWecomServer(t *testing.T) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/cgi-bin/gettoken":
			_ = json.NewEncoder(w).Encode(map[string]any{"errcode": 0, "access_token": "tok", "expires_in": 7200})
		case "/cgi-bin/auth/getuserinfo":
			code := q.Get("code")
			if code == "c-outsider" {
				_ = json.NewEncoder(w).Encode(map[string]any{"errcode": 0, "openid": "o1"})
				return
			}
			if !strings.HasPrefix(code, "c-") {
				_ = json.NewEncoder(w).Encode(map[string]any{"errcode": 40029, "errmsg": "invalid code"})
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"errcode": 0, "userid": strings.TrimPrefix(code, "c-")})
		case "/cgi-bin/user/get":
			_ = json.NewEncoder(w).Encode(map[string]any{"errcode": 0, "userid": q.Get("userid"), "name": "成员-" + q.Get("userid"), "department": []int{1}, "status": 1})
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	return srv
}

type memKV struct {
	mu sync.Mutex
	m  map[string]string
}

func (m *memKV) Put(_ context.Context, k, v string, _ time.Duration) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.m == nil {
		m.m = map[string]string{}
	}
	m.m[k] = v
	return nil
}

func (m *memKV) Take(_ context.Context, k string) (string, bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	v, ok := m.m[k]
	delete(m.m, k)
	return v, ok, nil
}

type memStore struct {
	auths []*domain.Auth
}

func (s *memStore) UpsertKBAuth(_ context.Context, kbID, userID, ip string, info domain.AuthUserInfo) (*domain.Auth, error) {
	for _, a := range s.auths {
		if a.KBID == kbID && a.UnionID == userID {
			a.UserInfo = info
			return a, nil
		}
	}
	a := &domain.Auth{ID: uint(len(s.auths) + 1), KBID: kbID, UnionID: userID, IP: ip, UserInfo: info, SourceType: consts.SourceTypeWeCom}
	s.auths = append(s.auths, a)
	return a, nil
}

func (s *memStore) GetKBAuth(_ context.Context, kbID string, id uint) (*domain.Auth, error) {
	for _, a := range s.auths {
		if a.KBID == kbID && a.ID == id {
			return a, nil
		}
	}
	return nil, errors.New("not found")
}

func (s *memStore) UpsertConsoleUser(_ context.Context, userID, _ string, role consts.UserRole) (*domain.User, error) {
	return &domain.User{ID: "u-" + userID, Role: role}, nil
}

func (s *memStore) DemoteConsoleUsersExcept(context.Context, []string) (int64, error) { return 0, nil }

type kbMap map[string]*domain.KnowledgeBase

func (m kbMap) GetKnowledgeBaseByID(_ context.Context, id string) (*domain.KnowledgeBase, error) {
	if kb, ok := m[id]; ok {
		return kb, nil
	}
	return nil, errors.New("not found")
}

func newWecomTestServer(t *testing.T, opts ...func(*usecase.WecomAuthUsecase)) (*echo.Echo, *memStore) {
	t.Helper()
	wecomSrv := newFakeWecomServer(t)
	cfg := &config.Config{Wecom: config.WecomConfig{
		CorpID: "ww1", AgentID: "1000002", Secret: "s", CallbackBaseURL: tCallback,
		AdminConsoleURL: tAdmin, AdminUserIDs: []string{"boss"},
		DomainVerifyFile: "WW_verify_abc123.txt", DomainVerifyContent: "abc123",
	}}
	logger := log.NewLogger(&config.Config{})
	store := &memStore{}
	kbs := kbMap{tKB: {ID: tKB, AccessSettings: domain.AccessSettings{EnterpriseAuth: domain.EnterpriseAuth{Enabled: true}, SourceType: consts.SourceTypeWeCom}}}
	uc := usecase.NewWecomAuthUsecaseWith(cfg.Wecom,
		wecomauth.New("ww1", "1000002", "s", wecomSrv.URL, wecomSrv.Client()),
		store, &memKV{}, kbs, func(id string) (string, error) { return "jwt-" + id, nil }, logger)
	for _, opt := range opts {
		opt(uc)
	}

	e := echo.New()
	e.Use(session.Middleware(sessions.NewCookieStore([]byte("0123456789abcdef0123456789abcdef"))))
	base := handler.NewBaseHandler(e, logger, cfg, nil, nil, nil)
	NewShareWecomAuthHandler(e, base, logger, uc, cfg)
	v1.NewWecomLoginHandler(e, base, logger, uc)
	return e, store
}

func do(e *echo.Echo, method, target, body string, hdr map[string]string, cookies []*http.Cookie) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, target, strings.NewReader(body))
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	for k, v := range hdr {
		req.Header.Set(k, v)
	}
	for _, c := range cookies {
		req.AddCookie(c)
	}
	rec := httptest.NewRecorder()
	e.ServeHTTP(rec, req)
	return rec
}

func decodeData(t *testing.T, rec *httptest.ResponseRecorder, out any) domain.PWResponse {
	t.Helper()
	var resp struct {
		domain.PWResponse
		Data json.RawMessage `json:"data"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode %q: %v", rec.Body.String(), err)
	}
	if out != nil && len(resp.Data) > 0 {
		if err := json.Unmarshal(resp.Data, out); err != nil {
			t.Fatal(err)
		}
	}
	resp.PWResponse.Data = string(resp.Data)
	return resp.PWResponse
}

func stateFrom(t *testing.T, raw string) string {
	t.Helper()
	u, err := url.Parse(raw)
	if err != nil {
		t.Fatal(err)
	}
	return u.Query().Get("state")
}

func TestWecomAuthInfoWithoutSessionIsEmptySuccess(t *testing.T) {
	e, _ := newWecomTestServer(t)
	rec := do(e, http.MethodGet, "/share/pro/v1/auth/info", "", map[string]string{"X-KB-ID": tKB}, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d (a 401/403 would break public knowledge bases)", rec.Code)
	}
	resp := decodeData(t, rec, nil)
	if !resp.Success || (resp.Data != "" && resp.Data != "null") {
		t.Fatalf("resp = %+v", resp)
	}
}

func TestWecomShareLoginHandlers(t *testing.T) {
	e, store := newWecomTestServer(t)
	kbHdr := map[string]string{"X-KB-ID": tKB}

	rec := do(e, http.MethodPost, "/share/pro/v1/auth/wecom", `{"redirect_url":"`+tCallback+`/node/1","is_app":true}`, kbHdr, nil)
	var start struct {
		URL string `json:"url"`
	}
	if resp := decodeData(t, rec, &start); !resp.Success || !strings.HasSuffix(start.URL, "#wechat_redirect") {
		t.Fatalf("start = %s", rec.Body.String())
	}

	nonceCk := cookieNamed(rec.Result().Cookies(), wecomKBNonceCookie)
	if nonceCk == nil || !nonceCk.HttpOnly || !nonceCk.Secure || nonceCk.Path != usecase.WecomShareCallbackPath || nonceCk.SameSite != http.SameSiteLaxMode {
		t.Fatalf("kb nonce cookie = %+v", nonceCk)
	}

	// bad redirect
	rec = do(e, http.MethodPost, "/share/pro/v1/auth/wecom", `{"redirect_url":"https://evil.example.net/"}`, kbHdr, nil)
	if resp := decodeData(t, rec, nil); resp.Success || !strings.Contains(resp.Message, "跳转地址") {
		t.Fatalf("bad redirect = %s", rec.Body.String())
	}

	// rejected callback: no session cookie
	rec = do(e, http.MethodGet, usecase.WecomShareCallbackPath+"?code=c-outsider&state="+stateFrom(t, start.URL), "", kbHdr, []*http.Cookie{nonceCk})
	if rec.Code != http.StatusForbidden || cookieNamed(rec.Result().Cookies(), domain.SessionName) != nil || !strings.Contains(rec.Body.String(), "本企业成员") {
		t.Fatalf("outsider callback = %d %v %s", rec.Code, rec.Result().Cookies(), rec.Body.String())
	}

	// login CSRF: a valid callback URL opened in a browser without the nonce cookie
	rec = do(e, http.MethodPost, "/share/pro/v1/auth/wecom", `{"redirect_url":"`+tCallback+`/node/1"}`, kbHdr, nil)
	decodeData(t, rec, &start)
	rec = do(e, http.MethodGet, usecase.WecomShareCallbackPath+"?code=c-zhangsan&state="+stateFrom(t, start.URL), "", kbHdr, nil)
	if rec.Code != http.StatusForbidden || cookieNamed(rec.Result().Cookies(), domain.SessionName) != nil {
		t.Fatalf("callback without nonce cookie = %d %v", rec.Code, rec.Result().Cookies())
	}

	rec = do(e, http.MethodPost, "/share/pro/v1/auth/wecom", `{"redirect_url":"`+tCallback+`/node/1"}`, kbHdr, nil)
	decodeData(t, rec, &start)
	nonceCk = cookieNamed(rec.Result().Cookies(), wecomKBNonceCookie)
	rec = do(e, http.MethodGet, usecase.WecomShareCallbackPath+"?code=c-zhangsan&state="+stateFrom(t, start.URL), "", kbHdr, []*http.Cookie{nonceCk})
	if rec.Code != http.StatusFound || rec.Header().Get("Location") != tCallback+"/node/1" {
		t.Fatalf("callback = %d %s", rec.Code, rec.Header().Get("Location"))
	}
	if cleared := cookieNamed(rec.Result().Cookies(), wecomKBNonceCookie); cleared == nil || cleared.MaxAge >= 0 {
		t.Fatalf("nonce cookie not cleared: %+v", cleared)
	}
	sessCk := cookieNamed(rec.Result().Cookies(), domain.SessionName)
	if sessCk == nil || sessCk.MaxAge != wecomSessionMaxAge || !sessCk.HttpOnly || !sessCk.Secure {
		t.Fatalf("session cookie = %+v", sessCk)
	}
	cookies := []*http.Cookie{sessCk}
	if len(store.auths) != 1 || store.auths[0].UnionID != "zhangsan" {
		t.Fatalf("auths = %+v", store.auths)
	}

	rec = do(e, http.MethodGet, "/share/pro/v1/auth/info", "", kbHdr, cookies)
	var info AuthInfoResp
	decodeData(t, rec, &info)
	if info.Username != "成员-zhangsan" || info.ID != store.auths[0].ID {
		t.Fatalf("info = %+v", info)
	}
	// the session does not apply to another knowledge base
	rec = do(e, http.MethodGet, "/share/pro/v1/auth/info", "", map[string]string{"X-KB-ID": "kb-2"}, cookies)
	if resp := decodeData(t, rec, nil); resp.Data != "" && resp.Data != "null" {
		t.Fatalf("info on other kb = %s", rec.Body.String())
	}

	rec = do(e, http.MethodPost, "/share/pro/v1/auth/logout", "", kbHdr, cookies)
	if rec.Code != http.StatusOK {
		t.Fatalf("logout = %d", rec.Code)
	}
	gone := rec.Result().Cookies()
	if len(gone) == 0 || gone[0].MaxAge >= 0 {
		t.Fatalf("logout cookies = %+v", gone)
	}
}

func TestWecomAdminLoginHandlers(t *testing.T) {
	e, _ := newWecomTestServer(t)

	rec := do(e, http.MethodGet, "/api/v1/user/login/wecom/config", "", nil, nil)
	var cfgResp v1.WecomLoginConfigResp
	decodeData(t, rec, &cfgResp)
	if !cfgResp.Enabled || !cfgResp.AdminEnabled {
		t.Fatalf("config = %+v", cfgResp)
	}

	login := func() (string, []*http.Cookie) {
		rec := do(e, http.MethodPost, "/api/v1/user/login/wecom", `{"is_app":false}`, nil, nil)
		var resp v1.WecomLoginResp
		decodeData(t, rec, &resp)
		cookies := rec.Result().Cookies()
		if len(cookies) != 1 || !cookies[0].HttpOnly || !cookies[0].Secure || cookies[0].Path != "/api/v1/user/login/wecom" {
			t.Fatalf("nonce cookie = %+v", cookies)
		}
		return stateFrom(t, resp.URL), cookies
	}

	// non-admin: back to the console with an error, no code
	state, _ := login()
	rec = do(e, http.MethodGet, usecase.WecomAdminCallbackPath+"?code=c-zhangsan&state="+state, "", nil, nil)
	loc, _ := url.Parse(rec.Header().Get("Location"))
	if rec.Code != http.StatusFound || loc.Host != "wiki-admin.example.com" || loc.Query().Get("wecom_code") != "" || loc.Query().Get("wecom_error") != "forbidden" {
		t.Fatalf("non-admin callback = %d %s", rec.Code, loc)
	}

	state, _ = login()
	rec = do(e, http.MethodGet, usecase.WecomAdminCallbackPath+"?code=c-boss&state="+state, "", nil, nil)
	loc, _ = url.Parse(rec.Header().Get("Location"))
	code := loc.Query().Get("wecom_code")
	if rec.Code != http.StatusFound || loc.Path != "/login" || code == "" {
		t.Fatalf("admin callback = %d %s", rec.Code, loc)
	}

	// without the nonce cookie (another browser) the code is refused and burned
	rec = do(e, http.MethodPost, "/api/v1/user/login/wecom/exchange", `{"code":"`+code+`"}`, nil, nil)
	if resp := decodeData(t, rec, nil); resp.Success {
		t.Fatalf("exchange without cookie = %s", rec.Body.String())
	}

	state, cookies := login()
	rec = do(e, http.MethodGet, usecase.WecomAdminCallbackPath+"?code=c-boss&state="+state, "", nil, nil)
	loc, _ = url.Parse(rec.Header().Get("Location"))
	code = loc.Query().Get("wecom_code")
	rec = do(e, http.MethodPost, "/api/v1/user/login/wecom/exchange", `{"code":"`+code+`"}`, nil, cookies)
	var tok v1.WecomLoginExchangeResp
	if resp := decodeData(t, rec, &tok); !resp.Success || tok.Token != "jwt-u-boss" {
		t.Fatalf("exchange = %s", rec.Body.String())
	}
}

// noConsoleMembers: no WeCom member has been added to a knowledge base
type noConsoleMembers struct{}

func (noConsoleMembers) LoginConsoleMember(context.Context, string, string) (*domain.User, int64, error) {
	return nil, 0, nil
}

func (noConsoleMembers) AddConsoleMember(context.Context, string, string, string, consts.UserKBPermission) (*domain.User, error) {
	return nil, errors.New("not used")
}

// A member who signs in before being added is sent back with their userid,
// which they give to whoever adds them.
func TestWecomAdminLoginNotProvisioned(t *testing.T) {
	e, _ := newWecomTestServer(t, func(uc *usecase.WecomAuthUsecase) {
		usecase.SetConsoleMemberStoreForTest(uc, noConsoleMembers{})
	})
	rec := do(e, http.MethodPost, "/api/v1/user/login/wecom", `{"is_app":false}`, nil, nil)
	var resp v1.WecomLoginResp
	decodeData(t, rec, &resp)
	rec = do(e, http.MethodGet, usecase.WecomAdminCallbackPath+"?code=c-zhangsan&state="+stateFrom(t, resp.URL), "", nil, nil)
	loc, _ := url.Parse(rec.Header().Get("Location"))
	q := loc.Query()
	if rec.Code != http.StatusFound || loc.Host != "wiki-admin.example.com" || q.Get("wecom_code") != "" ||
		q.Get("wecom_error") != "not_provisioned" || q.Get("wecom_userid") != "zhangsan" {
		t.Fatalf("callback = %d %s", rec.Code, loc)
	}
}

func TestWecomDomainVerifyFile(t *testing.T) {
	e, _ := newWecomTestServer(t)
	rec := do(e, http.MethodGet, "/WW_verify_abc123.txt", "", nil, nil)
	if rec.Code != http.StatusOK || rec.Body.String() != "abc123" {
		t.Fatalf("verify = %d %q", rec.Code, rec.Body.String())
	}
}

func cookieNamed(cs []*http.Cookie, name string) *http.Cookie {
	for _, c := range cs {
		if c.Name == name {
			return c
		}
	}
	return nil
}
