package usecase

import (
	"context"
	"errors"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/chaitin/panda-wiki/config"
	"github.com/chaitin/panda-wiki/consts"
	"github.com/chaitin/panda-wiki/domain"
	"github.com/chaitin/panda-wiki/log"
	"github.com/chaitin/panda-wiki/pkg/wecomauth"
)

// ---- fakes ----

type fakeWecomAPI struct {
	codes    map[string]string // code -> userid ("" = non-member)
	users    map[string]*wecomauth.User
	subDepts map[int64][]int64
	deptHits int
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

	authURL, err := u.ShareAuthURL(ctx, testKB, callback+"/node/abc?x=1", false)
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

	auth, redirect, err := u.ShareCallback(ctx, testKB, "c-zhang", stateOf(t, authURL), "10.0.0.1")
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
	if _, _, err := u.ShareCallback(ctx, testKB, "c-zhang", stateOf(t, authURL), "10.0.0.1"); !errors.Is(err, ErrWecomInvalidState) {
		t.Fatalf("replayed state err = %v", err)
	}

	// second login reuses the record
	authURL, _ = u.ShareAuthURL(ctx, testKB, callback+"/", true)
	if !strings.HasSuffix(authURL, "#wechat_redirect") {
		t.Fatalf("in-app should use silent oauth: %s", authURL)
	}
	auth2, _, err := u.ShareCallback(ctx, testKB, "c-zhang", stateOf(t, authURL), "10.0.0.2")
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
		if _, err := u.ShareAuthURL(ctx, tc.kb, tc.redirect, false); !errors.Is(err, tc.want) {
			t.Errorf("%s: err = %v, want %v", tc.name, err, tc.want)
		}
	}

	disabled, _, _ := newTestWecomUsecase(t, config.WecomConfig{})
	if _, err := disabled.ShareAuthURL(ctx, testKB, callback+"/", false); !errors.Is(err, ErrWecomDisabled) {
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
		authURL, err := u.ShareAuthURL(ctx, testKB, callback+"/", false)
		if err != nil {
			t.Fatal(err)
		}
		return stateOf(t, authURL)
	}

	if _, _, err := u.ShareCallback(ctx, testKB, "c-outsider", start(), ""); !errors.Is(err, ErrWecomNotMember) {
		t.Errorf("outsider err = %v", err)
	}
	if _, _, err := u.ShareCallback(ctx, testKB, "c-li", start(), ""); !errors.Is(err, ErrWecomForbidden) {
		t.Errorf("lisi (dept 3, not under 2) err = %v", err)
	}
	if _, _, err := u.ShareCallback(ctx, testKB, "c-quit", start(), ""); !errors.Is(err, ErrWecomForbidden) {
		t.Errorf("member who left err = %v", err)
	}
	if _, _, err := u.ShareCallback(ctx, testKBOther, "c-zhang", start(), ""); !errors.Is(err, ErrWecomInvalidState) {
		t.Errorf("state used on another kb host err = %v", err)
	}
	if _, _, err := u.ShareCallback(ctx, testKB, "c-zhang", "forged", ""); !errors.Is(err, ErrWecomInvalidState) {
		t.Errorf("forged state err = %v", err)
	}
	if _, _, err := u.ShareCallback(ctx, testKB, "bad-code", start(), ""); err == nil {
		t.Error("bad code accepted")
	}
	// admin state cannot be used for a kb login
	adminURL, _ := u.AdminAuthURL(ctx, "n", false)
	if _, _, err := u.ShareCallback(ctx, testKB, "c-zhang", stateOf(t, adminURL), ""); !errors.Is(err, ErrWecomInvalidState) {
		t.Errorf("admin state on kb callback err = %v", err)
	}
	if len(store.auths) != 0 {
		t.Fatalf("rejected logins created auths: %d", len(store.auths))
	}

	// zhangsan is in dept 7, below allowed dept 2; boss is an admin
	for _, code := range []string{"c-zhang", "c-boss"} {
		if _, _, err := u.ShareCallback(ctx, testKB, code, start(), ""); err != nil {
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
		authURL, _ := u.ShareAuthURL(ctx, testKB, callback+"/", false)
		_, _, err := u.ShareCallback(ctx, testKB, code, stateOf(t, authURL), "")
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
	kbURL, _ := u.ShareAuthURL(ctx, testKB, callback+"/", false)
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
