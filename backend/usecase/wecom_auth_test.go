package usecase

import (
	"context"
	"errors"
	"net/url"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/chaitin/panda-wiki/config"
	"github.com/chaitin/panda-wiki/consts"
	"github.com/chaitin/panda-wiki/domain"
	"github.com/chaitin/panda-wiki/log"
	"github.com/chaitin/panda-wiki/pkg/wecomauth"
	"github.com/chaitin/panda-wiki/repo/pg"
)

// ---- fakes ----

type fakeWecomAPI struct {
	codes    map[string]string // code -> userid ("" = non-member)
	users    map[string]*wecomauth.User
	subDepts map[int64][]int64
	deptHits int

	getUserHits int
	down        bool             // simulate WeCom being unreachable for GetUser
	errs        map[string]error // GetUser fails for these userids
}

func (f *fakeWecomAPI) AuthorizeURL(redirectURI, state string, inApp bool) string {
	q := url.Values{"redirect_uri": {redirectURI}, "state": {state}}
	if inApp {
		return "https://open.weixin.qq.com/connect/oauth2/authorize?" + q.Encode() + "#wechat_redirect"
	}
	return "https://login.work.weixin.qq.com/wwlogin/sso/login?" + q.Encode()
}

func (f *fakeWecomAPI) UserIDByCode(_ context.Context, code string) (string, error) {
	uid, ok := f.codes[code]
	if !ok {
		return "", &wecomauth.APIError{Code: 40029, Message: "invalid code"}
	}
	if uid == "" {
		return "", wecomauth.ErrNotMember
	}
	return uid, nil
}

func (f *fakeWecomAPI) GetUser(_ context.Context, userID string) (*wecomauth.User, error) {
	f.getUserHits++
	if f.down {
		return nil, errors.New("dial tcp: connection refused")
	}
	if err := f.errs[userID]; err != nil {
		return nil, err
	}
	u, ok := f.users[userID]
	if !ok {
		return nil, &wecomauth.APIError{Code: 60111, Message: "userid not found"}
	}
	cp := *u
	return &cp, nil
}

func (f *fakeWecomAPI) SubDepartmentIDs(_ context.Context, id int64) ([]int64, error) {
	f.deptHits++
	return append([]int64{id}, f.subDepts[id]...), nil
}

type fakeWecomStore struct {
	auths    map[string]*domain.Auth // kb|userid
	nextID   uint
	users    map[string]*domain.User // wecom userid -> user
	demoteOK []string
}

func newFakeWecomStore() *fakeWecomStore {
	return &fakeWecomStore{auths: map[string]*domain.Auth{}, users: map[string]*domain.User{}}
}

func (s *fakeWecomStore) UpsertKBAuth(_ context.Context, kbID, userID, ip string, info domain.AuthUserInfo) (*domain.Auth, error) {
	k := kbID + "|" + userID
	a, ok := s.auths[k]
	if !ok {
		s.nextID++
		a = &domain.Auth{ID: s.nextID, KBID: kbID, UnionID: userID, SourceType: consts.SourceTypeWeCom}
		s.auths[k] = a
	}
	a.IP = ip
	a.UserInfo = info
	return a, nil
}

func (s *fakeWecomStore) GetKBAuth(_ context.Context, kbID string, id uint) (*domain.Auth, error) {
	for _, a := range s.auths {
		if a.ID == id && a.KBID == kbID {
			return a, nil
		}
	}
	return nil, errors.New("not found")
}

func (s *fakeWecomStore) UpsertConsoleUser(_ context.Context, wecomUserID, _ string, role consts.UserRole) (*domain.User, error) {
	u, ok := s.users[wecomUserID]
	if !ok {
		u = &domain.User{ID: "uid-" + wecomUserID, Account: "wecom:" + wecomUserID}
		s.users[wecomUserID] = u
	}
	u.Role = role
	return u, nil
}

func (s *fakeWecomStore) DemoteConsoleUsersExcept(_ context.Context, keep []string) (int64, error) {
	s.demoteOK = keep
	return 0, nil
}

type memOneTime struct {
	mu sync.Mutex
	m  map[string]string
}

func (m *memOneTime) Put(_ context.Context, k, v string, _ time.Duration) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.m == nil {
		m.m = map[string]string{}
	}
	if _, ok := m.m[k]; ok { // as SetNX
		return errors.New("one-time key collision")
	}
	m.m[k] = v
	return nil
}

func (m *memOneTime) Take(_ context.Context, k string) (string, bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	v, ok := m.m[k]
	delete(m.m, k)
	return v, ok, nil
}

type fakeKBs map[string]*domain.KnowledgeBase

func (f fakeKBs) GetKnowledgeBaseByID(_ context.Context, id string) (*domain.KnowledgeBase, error) {
	kb, ok := f[id]
	if !ok {
		return nil, errors.New("record not found")
	}
	return kb, nil
}

// ---- helpers ----

const (
	testKB      = "kb-wecom"
	testKBOther = "kb-public"
	callback    = "https://wiki.example.com"
)

func testWecomConfig() config.WecomConfig {
	return config.WecomConfig{
		CorpID:          "ww123",
		AgentID:         "1000002",
		Secret:          "s",
		CallbackBaseURL: callback,
		AdminConsoleURL: "https://wiki-admin.example.com",
		AdminUserIDs:    []string{"boss"},
	}
}

func newTestWecomUsecase(t *testing.T, cfg config.WecomConfig) (*WecomAuthUsecase, *fakeWecomAPI, *fakeWecomStore) {
	t.Helper()
	api := &fakeWecomAPI{
		codes: map[string]string{"c-zhang": "zhangsan", "c-li": "lisi", "c-boss": "boss", "c-outsider": "", "c-quit": "quit"},
		users: map[string]*wecomauth.User{
			"zhangsan": {UserID: "zhangsan", Name: "张三", Department: []int64{7}, Status: 1, BizMail: "zs@corp.example"},
			"lisi":     {UserID: "lisi", Name: "李四", Department: []int64{3}, Status: 1},
			"boss":     {UserID: "boss", Name: "老板", Department: []int64{1}, Status: 1},
			"quit":     {UserID: "quit", Name: "离职", Department: []int64{7}, Status: 5},
		},
		subDepts: map[int64][]int64{2: {7, 9}},
	}
	store := newFakeWecomStore()
	kbs := fakeKBs{
		testKB:      {ID: testKB, AccessSettings: domain.AccessSettings{EnterpriseAuth: domain.EnterpriseAuth{Enabled: true}, SourceType: consts.SourceTypeWeCom}},
		testKBOther: {ID: testKBOther},
	}
	sign := func(userID string) (string, error) { return "jwt-for-" + userID, nil }
	logger := log.NewLogger(&config.Config{})
	return newWecomAuthUsecase(cfg, api, store, &memOneTime{}, kbs, sign, logger), api, store
}

func stateOf(t *testing.T, authURL string) string {
	t.Helper()
	u, err := url.Parse(authURL)
	if err != nil {
		t.Fatal(err)
	}
	return u.Query().Get("state")
}

// ---- tests ----

func TestWecomShareLoginFlow(t *testing.T) {
	u, _, store := newTestWecomUsecase(t, testWecomConfig())
	ctx := context.Background()

	authURL, err := u.ShareAuthURL(ctx, testKB, callback+"/node/abc?x=1", "n1", false)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(authURL, "https://login.work.weixin.qq.com/") {
		t.Fatalf("desktop should use QR login: %s", authURL)
	}
	pu, _ := url.Parse(authURL)
	if got := pu.Query().Get("redirect_uri"); got != callback+WecomShareCallbackPath {
		t.Fatalf("redirect_uri = %s", got)
	}

	auth, redirect, err := u.ShareCallback(ctx, testKB, "c-zhang", stateOf(t, authURL), "n1", "10.0.0.1")
	if err != nil {
		t.Fatal(err)
	}
	if redirect != callback+"/node/abc?x=1" {
		t.Fatalf("redirect = %s", redirect)
	}
	if auth.KBID != testKB || auth.UnionID != "zhangsan" || auth.UserInfo.Username != "张三" || auth.UserInfo.Email != "zs@corp.example" {
		t.Fatalf("auth = %+v", auth)
	}
	if len(store.auths) != 1 {
		t.Fatalf("auths = %d", len(store.auths))
	}

	// state is single use
	if _, _, err := u.ShareCallback(ctx, testKB, "c-zhang", stateOf(t, authURL), "n1", "10.0.0.1"); !errors.Is(err, ErrWecomInvalidState) {
		t.Fatalf("replayed state err = %v", err)
	}

	// second login reuses the record
	authURL, _ = u.ShareAuthURL(ctx, testKB, callback+"/", "n1", true)
	if !strings.HasSuffix(authURL, "#wechat_redirect") {
		t.Fatalf("in-app should use silent oauth: %s", authURL)
	}
	auth2, _, err := u.ShareCallback(ctx, testKB, "c-zhang", stateOf(t, authURL), "n1", "10.0.0.2")
	if err != nil || auth2.ID != auth.ID {
		t.Fatalf("relogin = %+v, %v", auth2, err)
	}
}

func TestWecomShareAuthURLRejects(t *testing.T) {
	u, _, _ := newTestWecomUsecase(t, testWecomConfig())
	ctx := context.Background()
	cases := []struct {
		name, kb, redirect string
		want               error
	}{
		{"kb without wecom", testKBOther, callback + "/", ErrWecomNotEnabledForKB},
		{"foreign host", testKB, "https://evil.example.net/", ErrWecomInvalidRedirect},
		{"scheme downgrade", testKB, "http://wiki.example.com/", ErrWecomInvalidRedirect},
		{"relative", testKB, "/node/1", ErrWecomInvalidRedirect},
		{"userinfo trick", testKB, "https://wiki.example.com@evil.example.net/", ErrWecomInvalidRedirect},
	}
	for _, tc := range cases {
		if _, err := u.ShareAuthURL(ctx, tc.kb, tc.redirect, "n1", false); !errors.Is(err, tc.want) {
			t.Errorf("%s: err = %v, want %v", tc.name, err, tc.want)
		}
	}

	disabled, _, _ := newTestWecomUsecase(t, config.WecomConfig{})
	if _, err := disabled.ShareAuthURL(ctx, testKB, callback+"/", "n1", false); !errors.Is(err, ErrWecomDisabled) {
		t.Fatalf("disabled err = %v", err)
	}
}

func TestWecomShareCallbackRejects(t *testing.T) {
	cfg := testWecomConfig()
	cfg.AllowedDepartments = []int64{2}
	cfg.AllowedUserIDs = []string{"lisi-not-here"}
	u, api, store := newTestWecomUsecase(t, cfg)
	ctx := context.Background()
	start := func() string {
		authURL, err := u.ShareAuthURL(ctx, testKB, callback+"/", "n1", false)
		if err != nil {
			t.Fatal(err)
		}
		return stateOf(t, authURL)
	}

	if _, _, err := u.ShareCallback(ctx, testKB, "c-outsider", start(), "n1", ""); !errors.Is(err, ErrWecomNotMember) {
		t.Errorf("outsider err = %v", err)
	}
	if _, _, err := u.ShareCallback(ctx, testKB, "c-li", start(), "n1", ""); !errors.Is(err, ErrWecomForbidden) {
		t.Errorf("lisi (dept 3, not under 2) err = %v", err)
	}
	if _, _, err := u.ShareCallback(ctx, testKB, "c-quit", start(), "n1", ""); !errors.Is(err, ErrWecomForbidden) {
		t.Errorf("member who left err = %v", err)
	}
	if _, _, err := u.ShareCallback(ctx, testKBOther, "c-zhang", start(), "n1", ""); !errors.Is(err, ErrWecomInvalidState) {
		t.Errorf("state used on another kb host err = %v", err)
	}
	if _, _, err := u.ShareCallback(ctx, testKB, "c-zhang", "forged", "n1", ""); !errors.Is(err, ErrWecomInvalidState) {
		t.Errorf("forged state err = %v", err)
	}
	if _, _, err := u.ShareCallback(ctx, testKB, "bad-code", start(), "n1", ""); err == nil {
		t.Error("bad code accepted")
	}
	// admin state cannot be used for a kb login
	adminURL, _ := u.AdminAuthURL(ctx, "n", false)
	if _, _, err := u.ShareCallback(ctx, testKB, "c-zhang", stateOf(t, adminURL), "n1", ""); !errors.Is(err, ErrWecomInvalidState) {
		t.Errorf("admin state on kb callback err = %v", err)
	}
	if len(store.auths) != 0 {
		t.Fatalf("rejected logins created auths: %d", len(store.auths))
	}

	// zhangsan is in dept 7, below allowed dept 2; boss is an admin
	for _, code := range []string{"c-zhang", "c-boss"} {
		if _, _, err := u.ShareCallback(ctx, testKB, code, start(), "n1", ""); err != nil {
			t.Errorf("%s err = %v", code, err)
		}
	}
	if api.deptHits != 1 {
		t.Errorf("department tree fetched %d times, want 1 (cached)", api.deptHits)
	}
}

func TestWecomAllowList(t *testing.T) {
	cfg := testWecomConfig()
	cfg.AllowedUserIDs = []string{"lisi"}
	u, _, _ := newTestWecomUsecase(t, cfg)
	ctx := context.Background()
	for code, want := range map[string]error{"c-li": nil, "c-boss": nil, "c-zhang": ErrWecomForbidden} {
		authURL, _ := u.ShareAuthURL(ctx, testKB, callback+"/", "n1", false)
		_, _, err := u.ShareCallback(ctx, testKB, code, stateOf(t, authURL), "n1", "")
		if (want == nil && err != nil) || (want != nil && !errors.Is(err, want)) {
			t.Errorf("%s: err = %v, want %v", code, err, want)
		}
	}
}

func TestWecomAdminLoginFlow(t *testing.T) {
	u, _, store := newTestWecomUsecase(t, testWecomConfig())
	ctx := context.Background()

	authURL, err := u.AdminAuthURL(ctx, "nonce-1", false)
	if err != nil {
		t.Fatal(err)
	}
	pu, _ := url.Parse(authURL)
	if got := pu.Query().Get("redirect_uri"); got != callback+WecomAdminCallbackPath {
		t.Fatalf("redirect_uri = %s", got)
	}

	loginCode, err := u.AdminCallback(ctx, "c-boss", stateOf(t, authURL))
	if err != nil {
		t.Fatal(err)
	}
	if store.users["boss"].Role != consts.UserRoleAdmin {
		t.Fatalf("boss role = %s", store.users["boss"].Role)
	}

	// wrong browser (nonce) fails and burns the code
	if _, err := u.AdminExchange(ctx, loginCode, "other-nonce"); !errors.Is(err, ErrWecomInvalidState) {
		t.Fatalf("wrong nonce err = %v", err)
	}
	if _, err := u.AdminExchange(ctx, loginCode, "nonce-1"); !errors.Is(err, ErrWecomInvalidState) {
		t.Fatalf("burned code err = %v", err)
	}

	authURL, _ = u.AdminAuthURL(ctx, "nonce-2", true)
	loginCode, err = u.AdminCallback(ctx, "c-boss", stateOf(t, authURL))
	if err != nil {
		t.Fatal(err)
	}
	token, err := u.AdminExchange(ctx, loginCode, "nonce-2")
	if err != nil || token != "jwt-for-uid-boss" {
		t.Fatalf("token = %q, %v", token, err)
	}
	if _, err := u.AdminExchange(ctx, loginCode, "nonce-2"); !errors.Is(err, ErrWecomInvalidState) {
		t.Fatalf("code reuse err = %v", err)
	}
	if _, err := u.AdminExchange(ctx, "", ""); !errors.Is(err, ErrWecomInvalidState) {
		t.Fatalf("empty err = %v", err)
	}
}

func TestWecomAdminLoginRejectsNonAdmins(t *testing.T) {
	u, _, store := newTestWecomUsecase(t, testWecomConfig())
	ctx := context.Background()

	authURL, _ := u.AdminAuthURL(ctx, "n", false)
	if _, err := u.AdminCallback(ctx, "c-zhang", stateOf(t, authURL)); !errors.Is(err, ErrWecomForbidden) {
		t.Fatalf("non-admin err = %v", err)
	}
	authURL, _ = u.AdminAuthURL(ctx, "n", false)
	if _, err := u.AdminCallback(ctx, "c-outsider", stateOf(t, authURL)); !errors.Is(err, ErrWecomNotMember) {
		t.Fatalf("outsider err = %v", err)
	}
	// a kb state cannot be used for an admin login
	kbURL, _ := u.ShareAuthURL(ctx, testKB, callback+"/", "n1", false)
	if _, err := u.AdminCallback(ctx, "c-boss", stateOf(t, kbURL)); !errors.Is(err, ErrWecomInvalidState) {
		t.Fatalf("kb state on admin callback err = %v", err)
	}
	if len(store.users) != 0 {
		t.Fatalf("rejected admin logins created users: %v", store.users)
	}

	cfg := testWecomConfig()
	cfg.AdminConsoleURL = ""
	noAdmin, _, _ := newTestWecomUsecase(t, cfg)
	if _, err := noAdmin.AdminAuthURL(ctx, "n", false); !errors.Is(err, ErrWecomAdminDisabled) {
		t.Fatalf("admin disabled err = %v", err)
	}
}

func TestWecomSyncAdminRoles(t *testing.T) {
	u, _, store := newTestWecomUsecase(t, testWecomConfig())
	u.syncAdminRoles(context.Background())
	if len(store.demoteOK) != 1 || store.demoteOK[0] != "boss" {
		t.Fatalf("demote keep = %v", store.demoteOK)
	}
}

func TestWecomShareCallbackRequiresBrowserNonce(t *testing.T) {
	u, _, store := newTestWecomUsecase(t, testWecomConfig())
	ctx := context.Background()
	authURL, _ := u.ShareAuthURL(ctx, testKB, callback+"/", "victim-nonce", false)
	// the attacker's callback URL opened in a browser without the matching cookie
	if _, _, err := u.ShareCallback(ctx, testKB, "c-zhang", stateOf(t, authURL), "", ""); !errors.Is(err, ErrWecomInvalidState) {
		t.Fatalf("missing nonce err = %v", err)
	}
	authURL, _ = u.ShareAuthURL(ctx, testKB, callback+"/", "a", false)
	if _, _, err := u.ShareCallback(ctx, testKB, "c-zhang", stateOf(t, authURL), "b", ""); !errors.Is(err, ErrWecomInvalidState) {
		t.Fatalf("wrong nonce err = %v", err)
	}
	if len(store.auths) != 0 {
		t.Fatal("auth created without nonce")
	}
	if _, err := u.ShareAuthURL(ctx, testKB, callback+"/", "", false); err == nil {
		t.Fatal("empty nonce accepted")
	}
}

func TestWecomSessionMemberRecheck(t *testing.T) {
	cfg := testWecomConfig()
	cfg.AllowedUserIDs = []string{"zhangsan", "lisi"}
	u, api, _ := newTestWecomUsecase(t, cfg)
	ctx := context.Background()
	now := time.Now()
	u.now = func() time.Time { return now }

	if !u.SessionMemberAllowed(ctx, "zhangsan") || !u.SessionMemberAllowed(ctx, "ZhangSan") {
		t.Fatal("allowed member rejected")
	}
	if api.getUserHits != 1 {
		t.Fatalf("GetUser hits = %d, want 1 (cached, case-insensitive)", api.getUserHits)
	}
	if u.SessionMemberAllowed(ctx, "") {
		t.Fatal("empty userid allowed")
	}

	// member leaves the corp: denied after the cache window
	api.users["zhangsan"].Status = 5
	if !u.SessionMemberAllowed(ctx, "zhangsan") {
		t.Fatal("cache not used inside the window")
	}
	now = now.Add(wecomMemberRecheck + time.Second)
	if u.SessionMemberAllowed(ctx, "zhangsan") {
		t.Fatal("member who left still allowed")
	}

	// deleted from the corp (60111)
	if u.SessionMemberAllowed(ctx, "ghost") {
		t.Fatal("deleted member allowed")
	}

	// WeCom outage: a recent positive result is trusted, nothing else
	if !u.SessionMemberAllowed(ctx, "lisi") {
		t.Fatal("lisi rejected")
	}
	api.down = true
	now = now.Add(wecomMemberRecheck + time.Second)
	if !u.SessionMemberAllowed(ctx, "lisi") {
		t.Fatal("outage within grace should keep a verified member")
	}
	now = now.Add(wecomMemberGrace)
	if u.SessionMemberAllowed(ctx, "lisi") {
		t.Fatal("outage beyond grace should deny")
	}
	if u.SessionMemberAllowed(ctx, "boss") {
		t.Fatal("never-verified member allowed during outage")
	}
}

// Readers' MCP keys: like the login of a site, but without WeCom a member
// checked before is let in for an hour only, and nobody after a restart.
func TestWecomMCPReaderAllowed(t *testing.T) {
	cfg := testWecomConfig()
	cfg.AllowedUserIDs = []string{"zhangsan", "lisi"}
	u, api, _ := newTestWecomUsecase(t, cfg)
	now := time.Now()
	u.now = func() time.Time { return now }
	want := func(what string, u *WecomAuthUsecase, id string, want bool, wantErr error) {
		t.Helper()
		if ok, err := u.MCPReaderAllowed(context.Background(), id); ok != want || !errors.Is(err, wantErr) {
			t.Errorf("%s: %v %v", what, ok, err)
		}
	}
	inactive := func(what, id string, want bool) {
		t.Helper()
		if got := u.MemberKnownInactive(id); got != want {
			t.Errorf("%s: known to be inactive %v", what, got)
		}
	}
	inactive("not checked yet", "ghost", false)
	want("allowed", u, "zhangsan", true, nil)
	want("allowed", u, "lisi", true, nil)
	want("no member", u, "ghost", false, nil)
	inactive("no member", "ghost", true)
	inactive("allowed", "lisi", false)
	want("nobody", u, "", false, nil)
	api.users["lisi"].Status = 5
	now = now.Add(wecomMemberRecheck + time.Second)
	inactive("left, not checked again yet", "lisi", false)
	want("left", u, "lisi", false, nil)
	inactive("left", "LiSi", true)

	want("checked just now", u, "zhangsan", true, nil)
	api.down = true
	now = now.Add(59 * time.Minute)
	want("59 minutes without WeCom", u, "zhangsan", true, nil)
	want("left before", u, "lisi", false, ErrWecomUnavailable)
	want("never checked", u, "boss", false, ErrWecomUnavailable)
	now = now.Add(2 * time.Minute)
	want("61 minutes without WeCom", u, "zhangsan", false, ErrWecomUnavailable)
	if !u.SessionMemberAllowed(context.Background(), "zhangsan") {
		t.Error("the site's own login is trusted for a day")
	}
	restarted, api2, _ := newTestWecomUsecase(t, cfg)
	api2.down = true
	want("restarted without WeCom", restarted, "zhangsan", false, ErrWecomUnavailable)
}

// Allow-list changes apply after an api restart (fresh in-memory cache).
func TestWecomSessionRecheckAfterAllowListChange(t *testing.T) {
	cfg := testWecomConfig()
	cfg.AllowedUserIDs = []string{"zhangsan"}
	u, _, _ := newTestWecomUsecase(t, cfg)
	if !u.SessionMemberAllowed(context.Background(), "zhangsan") {
		t.Fatal("zhangsan rejected")
	}
	cfg.AllowedUserIDs = []string{"lisi"}
	restarted, _, _ := newTestWecomUsecase(t, cfg)
	if restarted.SessionMemberAllowed(context.Background(), "zhangsan") {
		t.Fatal("removed member still allowed after restart")
	}
}

func TestWecomAdminCallbackChecksMemberStatus(t *testing.T) {
	cfg := testWecomConfig()
	cfg.AdminUserIDs = []string{"boss", "quit"}
	u, _, store := newTestWecomUsecase(t, cfg)
	ctx := context.Background()
	authURL, _ := u.AdminAuthURL(ctx, "n", false)
	if _, err := u.AdminCallback(ctx, "c-quit", stateOf(t, authURL)); !errors.Is(err, ErrWecomForbidden) {
		t.Fatalf("admin who left err = %v", err)
	}
	if len(store.users) != 0 {
		t.Fatal("user created for an inactive admin")
	}
}

func TestWecomUserIDCaseInsensitive(t *testing.T) {
	cfg := testWecomConfig()
	cfg.AdminUserIDs = []string{"boss"} // config is lower-cased at load
	u, api, store := newTestWecomUsecase(t, cfg)
	api.codes["c-Boss"] = "Boss"
	api.users["Boss"] = &wecomauth.User{UserID: "Boss", Name: "老板", Status: 1}
	ctx := context.Background()
	authURL, _ := u.AdminAuthURL(ctx, "n", false)
	if _, err := u.AdminCallback(ctx, "c-Boss", stateOf(t, authURL)); err != nil {
		t.Fatalf("mixed-case admin rejected: %v", err)
	}
	if _, ok := store.users["boss"]; !ok {
		t.Fatalf("userid not stored lower-case: %v", store.users)
	}
}

func TestWecomDemoteAllWhenDisabled(t *testing.T) {
	cfg := testWecomConfig()
	cfg.AdminConsoleURL = "" // admin login off
	u, _, store := newTestWecomUsecase(t, cfg)
	store.demoteOK = []string{"sentinel"}
	u.syncAdminRoles(context.Background())
	if len(store.demoteOK) != 0 {
		t.Fatalf("keep = %v, want none (demote every WeCom admin)", store.demoteOK)
	}
	off, _, store2 := newTestWecomUsecase(t, config.WecomConfig{})
	store2.demoteOK = []string{"sentinel"}
	off.syncAdminRoles(context.Background())
	if len(store2.demoteOK) != 0 {
		t.Fatalf("keep = %v with WeCom disabled", store2.demoteOK)
	}
}

// Admin-console accounts: re-checked against WeCom membership only (not the
// knowledge-base allow lists), with a shorter grace during an outage.
func TestWecomConsoleMemberActive(t *testing.T) {
	cfg := testWecomConfig()
	cfg.AllowedUserIDs = []string{"zhangsan"} // does not apply to the console
	u, api, _ := newTestWecomUsecase(t, cfg)
	ctx := context.Background()
	now := time.Now()
	u.now = func() time.Time { return now }

	active := func(u *WecomAuthUsecase, id string) bool {
		t.Helper()
		ok, err := u.ConsoleMemberActive(ctx, id)
		if err != nil {
			t.Fatalf("ConsoleMemberActive(%s): %v", id, err)
		}
		return ok
	}

	if !active(u, "lisi") || !active(u, "LiSi") {
		t.Fatal("active member outside the knowledge-base allow list refused")
	}
	if api.getUserHits != 1 {
		t.Fatalf("GetUser hits = %d, want 1 (cached)", api.getUserHits)
	}
	if active(u, "quit") || active(u, "ghost") || active(u, "") {
		t.Fatal("member who left, deleted member or empty userid accepted")
	}

	// leaves the corp: refused after the cache window
	api.users["lisi"].Status = 5
	now = now.Add(wecomMemberRecheck + time.Second)
	if active(u, "lisi") {
		t.Fatal("member who left still accepted")
	}

	// outage: a recent positive result is trusted for wecomConsoleGrace
	if !active(u, "zhangsan") {
		t.Fatal("zhangsan refused")
	}
	api.down = true
	now = now.Add(wecomMemberRecheck + time.Second)
	if !active(u, "zhangsan") {
		t.Fatal("outage within grace refused a verified member")
	}
	// beyond it: neither accepted nor refused, "unavailable"
	now = now.Add(wecomConsoleGrace)
	if ok, err := u.ConsoleMemberActive(ctx, "zhangsan"); ok || !errors.Is(err, ErrWecomUnavailable) {
		t.Fatalf("outage beyond grace = %v %v, want ErrWecomUnavailable", ok, err)
	}
	if ok, err := u.ConsoleMemberActive(ctx, "boss"); ok || !errors.Is(err, ErrWecomUnavailable) {
		t.Fatalf("outage, never checked = %v %v, want ErrWecomUnavailable", ok, err)
	}

	// WeCom login switched off: every WeCom account is refused
	off, _, _ := newTestWecomUsecase(t, config.WecomConfig{})
	if active(off, "boss") {
		t.Fatal("accepted with WeCom switched off")
	}
}

// fakeMembers keeps console accounts of members who are not administrators.
type fakeMembers struct {
	users map[string]*domain.User            // wecom userid -> account
	kbs   map[string]consts.UserKBPermission // account id|kb -> perm
}

func newFakeMembers() *fakeMembers {
	return &fakeMembers{users: map[string]*domain.User{}, kbs: map[string]consts.UserKBPermission{}}
}

func (f *fakeMembers) LoginConsoleMember(_ context.Context, id, _ string) (*domain.User, int64, error) {
	u, ok := f.users[id]
	if !ok {
		return nil, 0, nil
	}
	u.Role = consts.UserRoleUser
	var n int64
	for k := range f.kbs {
		if strings.HasPrefix(k, u.ID+"|") {
			n++
		}
	}
	return u, n, nil
}

func (f *fakeMembers) AddConsoleMember(_ context.Context, id, _, kbID string, perm consts.UserKBPermission) (*domain.User, error) {
	u, ok := f.users[id]
	if !ok {
		u = &domain.User{ID: "uid-" + id, Account: "wecom:" + id, Role: consts.UserRoleUser}
		f.users[id] = u
	}
	if u.Role == consts.UserRoleAdmin {
		return nil, pg.ErrConsoleUserIsAdmin
	}
	if _, ok := f.kbs[u.ID+"|"+kbID]; ok {
		return nil, pg.ErrKBMemberExists
	}
	f.kbs[u.ID+"|"+kbID] = perm
	return u, nil
}

func (f *fakeMembers) ListConsoleMembersWithKB(context.Context) ([]string, error) {
	var ids []string
	for id, u := range f.users {
		if u.Role != consts.UserRoleUser {
			continue
		}
		for k := range f.kbs {
			if strings.HasPrefix(k, u.ID+"|") {
				ids = append(ids, id)
				break
			}
		}
	}
	slices.Sort(ids)
	return ids, nil
}

func (f *fakeMembers) RemoveConsoleMemberships(_ context.Context, id string) (int64, error) {
	u, ok := f.users[id]
	if !ok {
		return 0, nil
	}
	var n int64
	for k := range f.kbs {
		if strings.HasPrefix(k, u.ID+"|") {
			delete(f.kbs, k)
			n++
		}
	}
	return n, nil
}

func (f *fakeMembers) KBMemberWecomUserIDs(_ context.Context, kbID string, ids []string) ([]string, error) {
	out := []string{}
	for _, id := range ids {
		if u, ok := f.users[id]; ok {
			if _, ok := f.kbs[u.ID+"|"+kbID]; ok {
				out = append(out, id)
			}
		}
	}
	slices.Sort(out)
	return out, nil
}

func adminLogin(t *testing.T, u *WecomAuthUsecase, code string) (string, error) {
	t.Helper()
	ctx := context.Background()
	authURL, err := u.AdminAuthURL(ctx, "nonce", false)
	if err != nil {
		t.Fatal(err)
	}
	lc, err := u.AdminCallback(ctx, code, stateOf(t, authURL))
	if err != nil {
		return "", err
	}
	return u.AdminExchange(ctx, lc, "nonce")
}

// Members outside WECOM_ADMIN_USERIDS sign in only after being added to a
// knowledge base, as normal users; nobody else gets an account.
func TestWecomConsoleMemberLogin(t *testing.T) {
	u, api, store := newTestWecomUsecase(t, testWecomConfig())
	members := newFakeMembers()
	SetConsoleMemberStoreForTest(u, members)
	ctx := context.Background()

	// not added yet: refused with the userid, nothing created
	_, err := adminLogin(t, u, "c-zhang")
	var np *WecomNotProvisionedError
	if !errors.As(err, &np) || np.UserID != "zhangsan" || !errors.Is(err, ErrWecomNotProvisioned) {
		t.Fatalf("not added: err = %v", err)
	}
	if len(members.users) != 0 || len(store.users) != 0 {
		t.Fatal("account created for a member who was not added")
	}

	// added by a knowledge base owner: signs in as a normal user
	added, err := u.InviteConsoleMember(ctx, "kb-a", "ZhangSan", consts.UserKBPermissionDocManage)
	if err != nil || added.User.Role != consts.UserRoleUser || added.User.Account != "wecom:zhangsan" ||
		added.WecomUserID != "zhangsan" || added.Name != "张三" {
		t.Fatalf("invite: %+v, %v", added, err)
	}
	tok, err := adminLogin(t, u, "c-zhang")
	if err != nil || tok != "jwt-for-uid-zhangsan" {
		t.Fatalf("added member login: %q, %v", tok, err)
	}
	if store.users["zhangsan"] != nil {
		t.Fatal("the administrator path was used for a normal member")
	}

	// an account that was an administrator is demoted on login
	members.users["zhangsan"].Role = consts.UserRoleAdmin
	if _, err := adminLogin(t, u, "c-zhang"); err != nil || members.users["zhangsan"].Role != consts.UserRoleUser {
		t.Fatalf("demotion on login: role %q, %v", members.users["zhangsan"].Role, err)
	}

	// removed from every knowledge base: refused again
	delete(members.kbs, "uid-zhangsan|kb-a")
	if _, err := adminLogin(t, u, "c-zhang"); !errors.Is(err, ErrWecomNotProvisioned) {
		t.Fatalf("removed member: %v", err)
	}

	// left the corp: refused before anything else
	if _, err := adminLogin(t, u, "c-quit"); !errors.Is(err, ErrWecomForbidden) {
		t.Fatalf("member who left: %v", err)
	}

	// administrators keep their path and role
	if tok, err := adminLogin(t, u, "c-boss"); err != nil || tok != "jwt-for-uid-boss" || store.users["boss"].Role != consts.UserRoleAdmin {
		t.Fatalf("admin login: %q, %v", tok, err)
	}
	_ = api
}

func TestWecomInviteConsoleMember(t *testing.T) {
	u, _, _ := newTestWecomUsecase(t, testWecomConfig())
	members := newFakeMembers()
	SetConsoleMemberStoreForTest(u, members)
	ctx := context.Background()
	full := consts.UserKBPermissionFullControl

	for _, tc := range []struct {
		id   string
		want error
	}{
		{"", ErrWecomInvalidUserID},
		{"bad id", ErrWecomInvalidUserID},
		{"boss", ErrWecomMemberIsAdmin},
		{"quit", ErrWecomMemberInactive},
		{"ghost", ErrWecomMemberInactive},
	} {
		if _, err := u.InviteConsoleMember(ctx, "kb-a", tc.id, full); !errors.Is(err, tc.want) {
			t.Errorf("%q: err = %v, want %v", tc.id, err, tc.want)
		}
		if tc.id == "boss" {
			continue // checked below
		}
		if _, err := u.LookupConsoleMember(ctx, tc.id); !errors.Is(err, tc.want) {
			t.Errorf("lookup %q: err = %v, want %v", tc.id, err, tc.want)
		}
	}
	// an administrator is looked up like anyone else: the answer must not
	// tell who is in WECOM_ADMIN_USERIDS before WeCom is asked; adding is
	// refused (above)
	if m, err := u.LookupConsoleMember(ctx, "boss"); err != nil || m.Name != "老板" {
		t.Fatalf("lookup of an administrator: %+v %v", m, err)
	}
	if len(members.users) != 0 {
		t.Fatal("account created by a refused invitation")
	}
	// the name to confirm before adding; nothing is written
	if m, err := u.LookupConsoleMember(ctx, "LiSi"); err != nil || m.WecomUserID != "lisi" || m.Name != "李四" || m.User != nil {
		t.Fatalf("lookup: %+v %v", m, err)
	}
	if len(members.users) != 0 {
		t.Fatal("lookup created an account")
	}
	if _, err := u.InviteConsoleMember(ctx, "kb-a", "lisi", full); err != nil {
		t.Fatal(err)
	}
	if _, err := u.InviteConsoleMember(ctx, "kb-a", "lisi", full); !errors.Is(err, ErrWecomMemberExists) {
		t.Fatalf("second invitation: %v", err)
	}
	if _, err := u.InviteConsoleMember(ctx, "kb-b", "lisi", full); err != nil {
		t.Fatalf("second knowledge base: %v", err)
	}

	// without WeCom login to the admin console there is nothing to invite to
	cfg := testWecomConfig()
	cfg.AdminUserIDs = nil
	off, _, _ := newTestWecomUsecase(t, cfg)
	SetConsoleMemberStoreForTest(off, newFakeMembers())
	if _, err := off.InviteConsoleMember(ctx, "kb-a", "lisi", full); !errors.Is(err, ErrWecomAdminDisabled) {
		t.Fatalf("admin login disabled: %v", err)
	}
	if _, err := off.LookupConsoleMember(ctx, "lisi"); !errors.Is(err, ErrWecomAdminDisabled) {
		t.Fatalf("lookup, admin login disabled: %v", err)
	}
}
