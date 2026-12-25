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
	// a knowledge base on its own domain, which logs in through the
	// callback domain and returns with a ticket
	tKBB    = "kb-b"
	tKBBURL = "https://wiki-b.example.com"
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
		ReturnHosts: []string{"wiki-b.example.com", "wiki-a.example.com"},
	}}
	logger := log.NewLogger(&config.Config{})
	store := &memStore{}
	kbs := kbMap{
		// wiki-a is in WECOM_KB_RETURN_HOSTS but belongs to this knowledge base
		tKB: {ID: tKB, AccessSettings: domain.AccessSettings{EnterpriseAuth: domain.EnterpriseAuth{Enabled: true}, SourceType: consts.SourceTypeWeCom,
			Hosts: []string{"wiki.example.com", "wiki-a.example.com"}}},
		// wiki-b2 belongs to it but is not in WECOM_KB_RETURN_HOSTS
		tKBB: {ID: tKBB, AccessSettings: domain.AccessSettings{EnterpriseAuth: domain.EnterpriseAuth{Enabled: true}, SourceType: consts.SourceTypeWeCom,
			Hosts: []string{"WIKI-B.example.com", "wiki-b2.example.com"}}},
	}
	uc := usecase.NewWecomAuthUsecaseWith(cfg.Wecom,
		wecomauth.New("ww1", "1000002", "s", wecomSrv.URL, wecomSrv.Client()),
		store, &memKV{}, kbs, func(id string) (string, error) { return "jwt-" + id, nil }, logger)
	for _, opt := range opts {
		opt(uc)
	}

	e := echo.New()
	e.Use(session.Middleware(sessions.NewCookieStore([]byte("0123456789abcdef0123456789abcdef"))))
	base := handler.NewBaseHandler(e, logger, cfg, nil, nil, nil)
	NewShareWecomAuthHandler(e, base, logger, uc, usecase.NewMCPReaderUsecase(nil, nil, cfg, logger), cfg)
	v1.NewWecomLoginHandler(e, base, logger, uc, nil)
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

// A knowledge base on its own domain: WeCom returns to the callback domain,
// which hands the browser a one-time ticket for the knowledge base's domain;
// the session cookie is set there only.
func TestWecomShareLoginOnOwnDomain(t *testing.T) {
	e, store := newWecomTestServer(t)
	hdrB := map[string]string{"X-KB-ID": tKBB}
	start := func(redirect string) (string, *http.Cookie, domain.PWResponse) {
		rec := do(e, http.MethodPost, "/share/pro/v1/auth/wecom", `{"redirect_url":"`+redirect+`"}`, hdrB, nil)
		var resp AuthWecomResp
		r := decodeData(t, rec, &resp)
		return resp.URL, cookieNamed(rec.Result().Cookies(), wecomKBTicketCookie), r
	}

	// only the knowledge base's own domains that are also in
	// WECOM_KB_RETURN_HOSTS, over https
	for _, bad := range []string{
		"https://wiki-a.example.com/",         // in the list, another knowledge base's domain
		"https://wiki-b2.example.com/",        // its domain, not in the list
		"http://wiki-b.example.com/",          // no downgrade
		"https://wiki-b.example.com:8443/",    // another port
		"https://x@wiki-b.example.com/",       // user info
		"https://wiki-b.example.com.evil.io/", // suffix
		"//wiki-b.example.com/",               // no scheme
		"javascript:alert(1)",
	} {
		if _, _, r := start(bad); r.Success {
			t.Errorf("redirect %q accepted", bad)
		}
	}

	authURL, ticketCk, r := start(tKBBURL + ":443/node/1")
	if !r.Success || ticketCk == nil || !ticketCk.HttpOnly || !ticketCk.Secure || ticketCk.Path != usecase.WecomShareTicketPath || ticketCk.Domain != "" {
		t.Fatalf("start = %+v, ticket cookie %+v", r, ticketCk)
	}
	// WeCom only ever redirects to the callback domain (its trusted domain)
	if !strings.Contains(authURL, "redirect_uri="+url.QueryEscape(tCallback+usecase.WecomShareCallbackPath)+"&") {
		t.Fatalf("authorize URL = %s", authURL)
	}

	// the callback domain (here another knowledge base's) sets no session
	// and sends the browser to the knowledge base's domain with a ticket
	callback := func(authURL, code string) *httptest.ResponseRecorder {
		return do(e, http.MethodGet, usecase.WecomShareCallbackPath+"?code="+code+"&state="+stateFrom(t, authURL), "", map[string]string{"X-KB-ID": tKB}, nil)
	}
	rec := callback(authURL, "c-zhangsan")
	loc, _ := url.Parse(rec.Header().Get("Location"))
	if rec.Code != http.StatusFound || loc.Scheme+"://"+loc.Host != tKBBURL || loc.Path != usecase.WecomShareTicketPath || loc.Query().Get("ticket") == "" {
		t.Fatalf("callback = %d %s", rec.Code, loc)
	}
	if cookieNamed(rec.Result().Cookies(), domain.SessionName) != nil {
		t.Fatal("session set on the callback domain")
	}
	// the browser asked for host; Caddy passes it on as X-Forwarded-Host
	redeemOn := func(host, ticket, kb string, ck *http.Cookie) *httptest.ResponseRecorder {
		var cks []*http.Cookie
		if ck != nil {
			cks = []*http.Cookie{ck}
		}
		return do(e, http.MethodGet, usecase.WecomShareTicketPath+"?ticket="+ticket, "", map[string]string{"X-KB-ID": kb, "X-Forwarded-Host": host}, cks)
	}
	redeem := func(ticket, kb string, ck *http.Cookie) *httptest.ResponseRecorder {
		return redeemOn("wiki-b.example.com", ticket, kb, ck)
	}
	noSession := func(name string, rec *httptest.ResponseRecorder) {
		t.Helper()
		if rec.Code != http.StatusForbidden || cookieNamed(rec.Result().Cookies(), domain.SessionName) != nil {
			t.Errorf("%s: %d %v", name, rec.Code, rec.Result().Cookies())
		}
	}
	// another browser (no ticket cookie): refused, and the ticket is burned
	ticket := loc.Query().Get("ticket")
	noSession("ticket without the cookie", redeem(ticket, tKBB, nil))
	noSession("ticket after a failed attempt", redeem(ticket, tKBB, ticketCk))

	// another knowledge base's domain: refused
	authURL, ticketCk, _ = start(tKBBURL + "/node/1")
	loc, _ = url.Parse(callback(authURL, "c-zhangsan").Header().Get("Location"))
	noSession("ticket on another knowledge base", redeem(loc.Query().Get("ticket"), tKB, ticketCk))

	// another domain of the same knowledge base, or no forwarded host: refused
	for _, host := range []string{"wiki-b2.example.com", "wiki-b.example.com:8443", ""} {
		authURL, ticketCk, _ = start(tKBBURL + "/node/1")
		loc, _ = url.Parse(callback(authURL, "c-zhangsan").Header().Get("Location"))
		noSession("ticket on host "+host, redeemOn(host, loc.Query().Get("ticket"), tKBB, ticketCk))
	}
	// the same host, written differently: accepted
	authURL, ticketCk, _ = start(tKBBURL + "/node/1")
	loc, _ = url.Parse(callback(authURL, "c-zhangsan").Header().Get("Location"))
	if rec := redeemOn("WIKI-B.example.com:443, proxy.internal", loc.Query().Get("ticket"), tKBB, ticketCk); rec.Code != http.StatusFound {
		t.Fatalf("ticket on the same host with port and case: %d %s", rec.Code, rec.Body.String())
	}

	// a callback state cannot be used twice, an outsider gets no ticket
	authURL, _, _ = start(tKBBURL + "/node/1")
	if rec := callback(authURL, "c-outsider"); rec.Code != http.StatusForbidden || rec.Header().Get("Location") != "" {
		t.Fatalf("outsider callback = %d %s", rec.Code, rec.Header().Get("Location"))
	}
	if rec := callback(authURL, "c-zhangsan"); rec.Code != http.StatusForbidden {
		t.Fatalf("state reused: %d", rec.Code)
	}

	authURL, ticketCk, _ = start(tKBBURL + "/node/1")
	loc, _ = url.Parse(callback(authURL, "c-zhangsan").Header().Get("Location"))
	ticket = loc.Query().Get("ticket")
	rec = redeem(ticket, tKBB, ticketCk)
	if rec.Code != http.StatusFound || rec.Header().Get("Location") != tKBBURL+"/node/1" {
		t.Fatalf("redeem = %d %s %s", rec.Code, rec.Header().Get("Location"), rec.Body.String())
	}
	if cleared := cookieNamed(rec.Result().Cookies(), wecomKBTicketCookie); cleared == nil || cleared.MaxAge >= 0 {
		t.Fatalf("ticket cookie not cleared: %+v", cleared)
	}
	sessCk := cookieNamed(rec.Result().Cookies(), domain.SessionName)
	if sessCk == nil || sessCk.Domain != "" || !sessCk.HttpOnly || !sessCk.Secure {
		t.Fatalf("session cookie = %+v", sessCk)
	}
	var info AuthInfoResp
	decodeData(t, do(e, http.MethodGet, "/share/pro/v1/auth/info", "", hdrB, []*http.Cookie{sessCk}), &info)
	if info.Username != "成员-zhangsan" || store.auths[len(store.auths)-1].KBID != tKBB {
		t.Fatalf("info = %+v", info)
	}
	if resp := decodeData(t, do(e, http.MethodGet, "/share/pro/v1/auth/info", "", map[string]string{"X-KB-ID": tKB}, []*http.Cookie{sessCk}), nil); resp.Data != "" && resp.Data != "null" {
		t.Fatalf("session used on another knowledge base: %+v", resp)
	}
	noSession("ticket replayed", redeem(ticket, tKBB, ticketCk))
}

// noConsoleMembers: no WeCom member has been added to a knowledge base
type noConsoleMembers struct{}

func (noConsoleMembers) LoginConsoleMember(context.Context, string, string) (*domain.User, int64, error) {
	return nil, 0, nil
}

func (noConsoleMembers) AddConsoleMember(context.Context, string, string, string, consts.UserKBPermission) (*domain.User, error) {
	return nil, errors.New("not used")
}

func (noConsoleMembers) ListConsoleMembersWithKB(context.Context) ([]string, error) { return nil, nil }

func (noConsoleMembers) RemoveConsoleMemberships(context.Context, string) (int64, error) {
	return 0, nil
}

func (noConsoleMembers) KBMemberWecomUserIDs(context.Context, string, []string) ([]string, error) {
	return nil, nil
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
