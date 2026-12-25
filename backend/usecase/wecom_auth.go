package usecase

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/redis/go-redis/v9"
	"golang.org/x/sync/singleflight"

	"github.com/chaitin/panda-wiki/config"
	"github.com/chaitin/panda-wiki/consts"
	"github.com/chaitin/panda-wiki/domain"
	"github.com/chaitin/panda-wiki/log"
	"github.com/chaitin/panda-wiki/pkg/wecomauth"
	"github.com/chaitin/panda-wiki/repo/pg"
	"github.com/chaitin/panda-wiki/store/cache"
)

const (
	// WecomShareCallbackPath is the knowledge-base login callback. It is the
	// path the open-source web/app request definitions already use.
	WecomShareCallbackPath = "/share/pro/v1/openapi/wecom/callback"
	// WecomAdminCallbackPath is the admin-console login callback. It lives on
	// the knowledge-base host because WeCom accepts a single callback domain.
	WecomAdminCallbackPath = "/share/v1/openapi/wecom/admin/callback"
	// WecomShareTicketPath finishes a knowledge-base login on the
	// knowledge base's own domain when it is not the callback domain.
	WecomShareTicketPath = "/share/pro/v1/auth/wecom/ticket"

	wecomStateKeyPrefix     = "wecom:sso:state:"
	wecomLoginCodeKeyPrefix = "wecom:sso:login:"
	wecomStateTTL           = 10 * time.Minute
	wecomLoginCodeTTL       = 60 * time.Second
	wecomTicketKeyPrefix    = "wecom:sso:ticket:"
	wecomTicketTTL          = 60 * time.Second
	wecomDeptCacheTTL       = 10 * time.Minute

	wecomStateKindKB    = "kb"
	wecomStateKindAdmin = "admin"
)

var (
	ErrWecomDisabled        = errors.New("企业微信登录未配置")
	ErrWecomAdminDisabled   = errors.New("企业微信管理后台登录未配置")
	ErrWecomNotEnabledForKB = errors.New("该知识库未开启企业微信登录")
	ErrWecomInvalidRedirect = errors.New("无效的跳转地址")
	ErrWecomInvalidState    = errors.New("登录已过期，请重新登录")
	ErrWecomForbidden       = errors.New("你没有访问权限，请联系管理员")
	ErrWecomNotMember       = errors.New("仅限本企业成员登录")
	// ErrWecomNotProvisioned: a member of the corp who is neither a system
	// administrator nor a member of any knowledge base (see
	// WecomNotProvisionedError for the userid)
	ErrWecomNotProvisioned = errors.New("你还没有开通，请联系知识库负责人开通")
	// errors of InviteConsoleMember
	ErrWecomInvalidUserID  = errors.New("企业微信账号格式不对，应为成员在企业微信里的“账号”（userid）")
	ErrWecomMemberInactive = errors.New("企业微信里找不到这个账号，或该成员已离职、被禁用")
	ErrWecomMemberIsAdmin  = errors.New("该成员是系统管理员，已能管理所有知识库，无需添加")
	ErrWecomMemberExists   = errors.New("该成员已经在这个知识库里")
)

// WecomNotProvisionedError is ErrWecomNotProvisioned with the WeCom userid of
// the member, which the login page shows so they can send it to whoever adds
// them.
type WecomNotProvisionedError struct{ UserID string }

func (e *WecomNotProvisionedError) Error() string { return ErrWecomNotProvisioned.Error() }
func (e *WecomNotProvisionedError) Unwrap() error { return ErrWecomNotProvisioned }

// consoleMemberStore keeps the admin-console accounts of WeCom members who
// are not system administrators (repo.pg.WecomAuthRepo).
type consoleMemberStore interface {
	LoginConsoleMember(ctx context.Context, wecomUserID, name string) (*domain.User, int64, error)
	AddConsoleMember(ctx context.Context, wecomUserID, name, kbID string, perm consts.UserKBPermission) (*domain.User, error)
	ListConsoleMembersWithKB(ctx context.Context) ([]string, error)
	RemoveConsoleMemberships(ctx context.Context, wecomUserID string) (int64, error)
	KBMemberWecomUserIDs(ctx context.Context, kbID string, wecomUserIDs []string) ([]string, error)
}

// wecomUserIDRe: what a WeCom userid may contain (letters, digits, and
// _ - . @; at most 64 characters).
var wecomUserIDRe = regexp.MustCompile(`^[A-Za-z0-9_.@-]{1,64}$`)

type wecomAPI interface {
	AuthorizeURL(redirectURI, state string, inApp bool) string
	UserIDByCode(ctx context.Context, code string) (string, error)
	GetUser(ctx context.Context, userID string) (*wecomauth.User, error)
	SubDepartmentIDs(ctx context.Context, id int64) ([]int64, error)
}

type wecomAuthStore interface {
	UpsertKBAuth(ctx context.Context, kbID, userID, ip string, info domain.AuthUserInfo) (*domain.Auth, error)
	GetKBAuth(ctx context.Context, kbID string, id uint) (*domain.Auth, error)
	UpsertConsoleUser(ctx context.Context, wecomUserID, name string, role consts.UserRole) (*domain.User, error)
	DemoteConsoleUsersExcept(ctx context.Context, adminUserIDs []string) (int64, error)
}

// oneTimeStore stores short-lived single-use values (OAuth state, login codes).
type oneTimeStore interface {
	Put(ctx context.Context, key, value string, ttl time.Duration) error
	// Take returns and deletes the value; ok is false when it does not exist.
	Take(ctx context.Context, key string) (value string, ok bool, err error)
}

type redisOneTimeStore struct{ c *cache.Cache }

func (s redisOneTimeStore) Put(ctx context.Context, key, value string, ttl time.Duration) error {
	ok, err := s.c.SetNX(ctx, key, value, ttl).Result()
	if err != nil {
		return err
	}
	if !ok {
		return errors.New("one-time key collision")
	}
	return nil
}

func (s redisOneTimeStore) Take(ctx context.Context, key string) (string, bool, error) {
	v, err := s.c.GetDel(ctx, key).Result()
	if errors.Is(err, redis.Nil) {
		return "", false, nil
	}
	if err != nil {
		return "", false, err
	}
	return v, true, nil
}

type wecomState struct {
	Kind        string `json:"kind"`
	KbID        string `json:"kb_id,omitempty"`
	RedirectURL string `json:"redirect_url,omitempty"`
	// Nonce binds the login to the browser that started it (cookie).
	Nonce string `json:"nonce,omitempty"`
	// ReturnOrigin: the knowledge base's own domain the login returns to
	// with a ticket ("" when RedirectURL is on the callback domain).
	ReturnOrigin string `json:"return_origin,omitempty"`
}

// wecomTicket hands a finished knowledge-base login from the callback
// domain to the knowledge base's own domain: single use, wecomTicketTTL,
// valid only for KbID on Origin in the browser holding Nonce (a cookie
// set on that domain when the login started).
type wecomTicket struct {
	KbID        string `json:"kb_id"`
	AuthID      uint   `json:"auth_id"`
	Nonce       string `json:"nonce"`
	Origin      string `json:"origin"`
	RedirectURL string `json:"redirect_url"`
}

type wecomLoginCode struct {
	UserID string `json:"user_id"`
	Nonce  string `json:"nonce"`
}

// WecomAuthUsecase implements WeCom (企业微信) OAuth login for knowledge-base
// access and for the admin console.
type WecomAuthUsecase struct {
	cfg   config.WecomConfig
	api   wecomAPI
	store wecomAuthStore
	kv    oneTimeStore
	kbs   knowledgeBaseLookup
	// members: accounts of members who are not system administrators; nil
	// refuses them (only WECOM_ADMIN_USERIDS can sign in)
	members consoleMemberStore
	sign    func(userID string) (string, error)
	logger  *log.Logger
	now     func() time.Time
	// passwordLogin: account/password login to the admin console is on
	// (ADMIN_PASSWORD_LOGIN)
	passwordLogin bool

	deptMu      sync.Mutex
	deptAllowed map[int64]struct{}
	deptExpires time.Time

	// memberCache holds recent session re-validation results per userid.
	// It lives in memory, so a restart (e.g. after an allow-list change)
	// re-checks every member on the next request.
	memberMu    sync.Mutex
	memberCache map[string]memberCheck
	// consoleCache holds recent ConsoleMemberActive results per userid
	// (guarded by memberMu)
	consoleCache map[string]memberCheck

	// lookups shares concurrent WeCom calls about the same userid;
	// lookupErrs remembers failed ones (see fetchMember)
	lookups    singleflight.Group
	lookupMu   sync.Mutex
	lookupErrs map[string]lookupFailure
	// reconcilePause: wait between WeCom calls of the daily check;
	// reconcileRetryWait: wait before trying a round again that WeCom
	// errors stopped (0: no wait, for tests); sleep waits (replaced in tests)
	reconcilePause     time.Duration
	reconcileRetryWait time.Duration
	sleep              func(ctx context.Context, d time.Duration) error

	// directory: the corp directory, for picking members to add (nil when
	// the WeCom client cannot read it, e.g. in tests)
	directory *wecomDirectory
	// pickerCache holds whether members shown by the picker are active in
	// WeCom (guarded by memberMu)
	pickerCache map[string]memberCheck

	// onKBLogin, when set, is told about every member who signed in to a
	// knowledge base (WecomDeptSyncUsecase corrects their synced groups)
	onKBLogin func(ctx context.Context, kbID string, authID uint, member *wecomauth.User)
}

type memberCheck struct {
	allowed bool
	checked time.Time
}

const (
	// a session member is re-checked against WeCom and the allow list this often
	wecomMemberRecheck = 10 * time.Minute
	// when WeCom is unreachable, a positive result this recent is still trusted
	wecomMemberGrace = 24 * time.Hour
	// the same for admin-console accounts: shorter, an admin-console account
	// can change content; and for readers' MCP keys, which work anywhere
	wecomConsoleGrace = time.Hour
)

func NewWecomAuthUsecase(
	cfg *config.Config,
	logger *log.Logger,
	cache *cache.Cache,
	repo *pg.WecomAuthRepo,
	kbRepo *pg.KnowledgeBaseRepository,
	userUsecase *UserUsecase,
) *WecomAuthUsecase {
	w := cfg.Wecom
	u := newWecomAuthUsecase(w, wecomauth.New(w.CorpID, w.AgentID, w.Secret, "", nil),
		repo, redisOneTimeStore{c: cache}, kbRepo, userUsecase.GenerateToken, logger)
	u.passwordLogin = !cfg.Auth.PasswordLoginDisabled
	u.members = repo
	if w.Enabled() {
		u.logger.Info("wecom sso enabled",
			log.String("corp_id", w.CorpID), log.String("agent_id", w.AgentID),
			log.String("callback_base_url", w.CallbackBaseURL), log.Any("admin_login", w.AdminEnabled()))
	}
	// always run, also when WeCom is switched off: then every WeCom admin is demoted
	u.syncAdminRoles(context.Background())
	if w.Enabled() {
		u.reconcilePause = 200 * time.Millisecond
		u.reconcileRetryWait = wecomReconcileRetryWait
		u.startReconcile()
	}
	return u
}

func newWecomAuthUsecase(cfg config.WecomConfig, api wecomAPI, store wecomAuthStore, kv oneTimeStore, kbs knowledgeBaseLookup, sign func(string) (string, error), logger *log.Logger) *WecomAuthUsecase {
	u := &WecomAuthUsecase{
		cfg:    cfg,
		api:    api,
		store:  store,
		kv:     kv,
		kbs:    kbs,
		sign:   sign,
		logger: logger.WithModule("usecase.wecom_auth"),
		now:    time.Now,

		passwordLogin: true,
		memberCache:   map[string]memberCheck{},
		consoleCache:  map[string]memberCheck{},
		lookupErrs:    map[string]lookupFailure{},
		sleep:         sleepCtx,
		pickerCache:   map[string]memberCheck{},
	}
	if src, ok := api.(wecomauth.DirectorySource); ok {
		u.directory = newWecomDirectory(src, func() time.Time { return u.now() }, u.logger)
	}
	return u
}

func (u *WecomAuthUsecase) Enabled() bool      { return u.cfg.Enabled() }
func (u *WecomAuthUsecase) AdminEnabled() bool { return u.cfg.AdminEnabled() }

// PasswordLoginEnabled reports whether the admin console offers
// account/password login next to WeCom (ADMIN_PASSWORD_LOGIN).
func (u *WecomAuthUsecase) PasswordLoginEnabled() bool { return u.passwordLogin }

// AdminConsoleURL is where admin-console login results are sent.
func (u *WecomAuthUsecase) AdminConsoleURL() string { return u.cfg.AdminConsoleURL }

// syncAdminRoles revokes admin from WeCom users removed from WECOM_ADMIN_USERIDS.
func (u *WecomAuthUsecase) syncAdminRoles(ctx context.Context) {
	var keep []string
	if u.AdminEnabled() {
		keep = u.cfg.AdminUserIDs
	}
	n, err := u.store.DemoteConsoleUsersExcept(ctx, keep)
	if err != nil {
		u.logger.Error("sync wecom admin roles failed", log.Error(err))
		return
	}
	if n > 0 {
		u.logger.Warn("revoked admin role from wecom users not in WECOM_ADMIN_USERIDS", log.Int64("count", n))
	}
}

func (u *WecomAuthUsecase) kbUsesWecom(ctx context.Context, kbID string) (*domain.KnowledgeBase, error) {
	kb, err := u.kbs.GetKnowledgeBaseByID(ctx, kbID)
	if err != nil {
		return nil, fmt.Errorf("get knowledge base: %w", err)
	}
	if !kb.AccessSettings.EnterpriseAuth.Enabled || kb.AccessSettings.SourceType != consts.SourceTypeWeCom {
		return nil, ErrWecomNotEnabledForKB
	}
	return kb, nil
}

// KBUsesWecom reports whether the knowledge base is protected by WeCom login.
func (u *WecomAuthUsecase) KBUsesWecom(ctx context.Context, kbID string) bool {
	_, err := u.kbUsesWecom(ctx, kbID)
	return err == nil
}

// ShareAuthURL starts a knowledge-base login. redirectURL is where the user
// returns after login: on the callback domain (the session cookie is set
// there by ShareCallback), or on one of the knowledge base's own domains
// listed in WECOM_KB_RETURN_HOSTS (the session cookie is set there by
// RedeemShareTicket). Any other address is refused (no open redirect).
// nonce is also set as a cookie on the callback path and on the ticket path
// of the domain the login starts on, and checked by ShareCallback or
// RedeemShareTicket, so neither URL can be replayed in another browser.
func (u *WecomAuthUsecase) ShareAuthURL(ctx context.Context, kbID, redirectURL, nonce string, inApp bool) (string, error) {
	if !u.Enabled() {
		return "", ErrWecomDisabled
	}
	if nonce == "" {
		return "", errors.New("empty nonce")
	}
	kb, err := u.kbUsesWecom(ctx, kbID)
	if err != nil {
		return "", err
	}
	returnOrigin := ""
	if !u.sameOrigin(redirectURL, u.cfg.CallbackBaseURL) {
		origin, ok := u.kbReturnOrigin(kb, redirectURL)
		if !ok {
			return "", ErrWecomInvalidRedirect
		}
		returnOrigin = origin
	}
	state, err := u.putState(ctx, wecomState{Kind: wecomStateKindKB, KbID: kbID, RedirectURL: redirectURL, Nonce: nonce, ReturnOrigin: returnOrigin})
	if err != nil {
		return "", err
	}
	return u.api.AuthorizeURL(u.cfg.CallbackBaseURL+WecomShareCallbackPath, state, inApp), nil
}

// ShareCallback finishes a knowledge-base login and returns the access record
// to put in the session and the URL to send the user back to. For a login
// that returns to another domain the record is nil (no session on the
// callback domain) and the URL carries a ticket for RedeemShareTicket; the
// browser is then checked there, where its nonce cookie is.
func (u *WecomAuthUsecase) ShareCallback(ctx context.Context, hostKbID, code, state, nonce, ip string) (*domain.Auth, string, error) {
	if !u.Enabled() {
		return nil, "", ErrWecomDisabled
	}
	st, err := u.takeState(ctx, state, wecomStateKindKB)
	if err != nil {
		return nil, "", err
	}
	crossDomain := st.ReturnOrigin != ""
	if !crossDomain {
		if !nonceMatches(st.Nonce, nonce) {
			return nil, "", ErrWecomInvalidState
		}
		if hostKbID != "" && hostKbID != st.KbID {
			return nil, "", ErrWecomInvalidState
		}
	}
	if _, err := u.kbUsesWecom(ctx, st.KbID); err != nil {
		return nil, "", err
	}
	member, err := u.resolveMember(ctx, code)
	if err != nil {
		return nil, "", err
	}
	allowed, err := u.memberAllowed(ctx, member)
	if err != nil {
		return nil, "", err
	}
	if !allowed {
		u.logger.Warn("wecom member not in allow list", log.String("kb_id", st.KbID), log.String("userid", member.UserID))
		return nil, "", ErrWecomForbidden
	}
	email := member.BizMail
	if email == "" {
		email = member.Email
	}
	name := member.Name
	if name == "" {
		name = member.UserID
	}
	auth, err := u.store.UpsertKBAuth(ctx, st.KbID, member.UserID, ip, domain.AuthUserInfo{
		Username:  name,
		AvatarUrl: member.Avatar,
		Email:     email,
	})
	if err != nil {
		return nil, "", err
	}
	u.rememberMember(member.UserID, true)
	if u.onKBLogin != nil {
		u.onKBLogin(ctx, st.KbID, auth.ID, member)
	}
	u.logger.Info("wecom kb login", log.String("kb_id", st.KbID), log.String("userid", member.UserID))
	if crossDomain {
		ticket, err := randomToken()
		if err != nil {
			return nil, "", err
		}
		v, _ := json.Marshal(wecomTicket{KbID: st.KbID, AuthID: auth.ID, Nonce: st.Nonce, Origin: st.ReturnOrigin, RedirectURL: st.RedirectURL})
		if err := u.kv.Put(ctx, wecomTicketKeyPrefix+ticket, string(v), wecomTicketTTL); err != nil {
			return nil, "", fmt.Errorf("store ticket: %w", err)
		}
		return nil, st.ReturnOrigin + WecomShareTicketPath + "?ticket=" + ticket, nil
	}
	return auth, st.RedirectURL, nil
}

// RedeemShareTicket finishes, on the knowledge base's own domain, a login
// that ShareCallback handed over with a ticket. hostKbID is the knowledge
// base of the domain the request came to (X-KB-ID, set by the proxy from
// the host), host that domain (with the port unless the default one) and
// nonce the cookie set there when the login started. The ticket is valid
// only on the origin it was issued for. It returns the access record to put
// in the session and where to go.
func (u *WecomAuthUsecase) RedeemShareTicket(ctx context.Context, hostKbID, host, ticket, nonce string) (*domain.Auth, string, error) {
	if !u.Enabled() {
		return nil, "", ErrWecomDisabled
	}
	if ticket == "" {
		return nil, "", ErrWecomInvalidState
	}
	raw, ok, err := u.kv.Take(ctx, wecomTicketKeyPrefix+ticket)
	if err != nil {
		return nil, "", fmt.Errorf("load ticket: %w", err)
	}
	if !ok {
		return nil, "", ErrWecomInvalidState
	}
	var t wecomTicket
	if err := json.Unmarshal([]byte(raw), &t); err != nil {
		return nil, "", ErrWecomInvalidState
	}
	if !nonceMatches(t.Nonce, nonce) || hostKbID == "" || hostKbID != t.KbID || !originHasHost(t.Origin, host) {
		u.logger.Warn("wecom ticket refused", log.String("kb_id", t.KbID), log.String("host_kb_id", hostKbID),
			log.String("origin", t.Origin), log.String("host", host))
		return nil, "", ErrWecomInvalidState
	}
	if _, err := u.kbUsesWecom(ctx, t.KbID); err != nil {
		return nil, "", err
	}
	auth, err := u.store.GetKBAuth(ctx, t.KbID, t.AuthID)
	if err != nil {
		return nil, "", fmt.Errorf("get kb auth: %w", err)
	}
	return auth, t.RedirectURL, nil
}

// kbReturnOrigin returns the origin of redirectURL if a login of kb may
// return there with a ticket: its domain is one of kb's own domains and in
// WECOM_KB_RETURN_HOSTS (with the port, unless the scheme's default), and
// it uses https (http only when the callback domain does too).
func (u *WecomAuthUsecase) kbReturnOrigin(kb *domain.KnowledgeBase, redirectURL string) (string, bool) {
	r, err := url.Parse(redirectURL)
	if err != nil || r.User != nil || r.Hostname() == "" {
		return "", false
	}
	switch r.Scheme {
	case "https":
	case "http":
		if !strings.HasPrefix(u.cfg.CallbackBaseURL, "http://") {
			return "", false
		}
	default:
		return "", false
	}
	host := strings.ToLower(r.Host)
	if p := r.Port(); (r.Scheme == "https" && p == "443") || (r.Scheme == "http" && p == "80") {
		host = strings.ToLower(r.Hostname())
	}
	if !slices.Contains(u.cfg.ReturnHosts, host) {
		return "", false
	}
	name := strings.ToLower(r.Hostname())
	if !slices.ContainsFunc(kb.AccessSettings.Hosts, func(h string) bool { return strings.EqualFold(h, name) }) {
		return "", false
	}
	return r.Scheme + "://" + host, true
}

// ShareAuthInfo returns the WeCom access record of a session.
func (u *WecomAuthUsecase) ShareAuthInfo(ctx context.Context, kbID string, authID uint) (*domain.Auth, error) {
	return u.store.GetKBAuth(ctx, kbID, authID)
}

// AdminAuthURL starts an admin-console login. nonce is also stored in a
// cookie on the admin host and checked by AdminExchange.
func (u *WecomAuthUsecase) AdminAuthURL(ctx context.Context, nonce string, inApp bool) (string, error) {
	if !u.AdminEnabled() {
		return "", ErrWecomAdminDisabled
	}
	if nonce == "" {
		return "", errors.New("empty nonce")
	}
	state, err := u.putState(ctx, wecomState{Kind: wecomStateKindAdmin, Nonce: nonce})
	if err != nil {
		return "", err
	}
	return u.api.AuthorizeURL(u.cfg.CallbackBaseURL+WecomAdminCallbackPath, state, inApp), nil
}

// AdminCallback finishes the WeCom side of an admin-console login and returns
// a single-use login code for AdminExchange.
func (u *WecomAuthUsecase) AdminCallback(ctx context.Context, code, state string) (string, error) {
	if !u.AdminEnabled() {
		return "", ErrWecomAdminDisabled
	}
	st, err := u.takeState(ctx, state, wecomStateKindAdmin)
	if err != nil {
		return "", err
	}
	member, err := u.resolveMember(ctx, code)
	if err != nil {
		return "", err
	}
	userID := member.UserID
	name := member.Name
	if name == "" {
		name = userID
	}
	var user *domain.User
	if slices.Contains(u.cfg.AdminUserIDs, userID) {
		// WECOM_ADMIN_USERIDS alone makes system administrators
		user, err = u.store.UpsertConsoleUser(ctx, userID, name, consts.UserRoleAdmin)
		if err != nil {
			return "", fmt.Errorf("upsert console user: %w", err)
		}
	} else {
		// everybody else signs in only after being added to a knowledge
		// base (InviteConsoleMember), always as role "user"
		user, err = u.loginMember(ctx, userID, name)
		if err != nil {
			return "", err
		}
	}
	loginCode, err := randomToken()
	if err != nil {
		return "", err
	}
	v, _ := json.Marshal(wecomLoginCode{UserID: user.ID, Nonce: st.Nonce})
	if err := u.kv.Put(ctx, wecomLoginCodeKeyPrefix+loginCode, string(v), wecomLoginCodeTTL); err != nil {
		return "", fmt.Errorf("store login code: %w", err)
	}
	u.logger.Info("wecom admin login", log.String("userid", userID), log.String("user_id", user.ID))
	return loginCode, nil
}

// loginMember returns the account of a member who is not a system
// administrator: one added to a knowledge base before. Nothing is created.
func (u *WecomAuthUsecase) loginMember(ctx context.Context, userID, name string) (*domain.User, error) {
	if u.members == nil {
		u.logger.Warn("wecom admin login rejected: not in WECOM_ADMIN_USERIDS", log.String("userid", userID))
		return nil, ErrWecomForbidden
	}
	user, kbs, err := u.members.LoginConsoleMember(ctx, userID, name)
	if err != nil {
		return nil, err
	}
	if user == nil || kbs == 0 {
		u.logger.Warn("wecom console login rejected: not a member of any knowledge base", log.String("userid", userID))
		return nil, &WecomNotProvisionedError{UserID: userID}
	}
	return user, nil
}

// InviteConsoleMember adds a member of the corp, by WeCom userid, to a
// knowledge base with perm; they can then sign in to the admin console with
// WeCom and see only the knowledge bases they are a member of. The caller
// has full control of the knowledge base (checked by the route). The
// member must be active in WeCom; system administrators (WECOM_ADMIN_USERIDS)
// are refused, they manage every knowledge base already. The account
// "wecom:<userid>" is created with role "user" when it does not exist yet.
func (u *WecomAuthUsecase) InviteConsoleMember(ctx context.Context, kbID, wecomUserID string, perm consts.UserKBPermission) (*WecomConsoleMember, error) {
	m, err := u.LookupConsoleMember(ctx, wecomUserID)
	if err != nil {
		return nil, err
	}
	return u.addConsoleMember(ctx, kbID, m, perm)
}

// addConsoleMember adds a member found by LookupConsoleMember.
func (u *WecomAuthUsecase) addConsoleMember(ctx context.Context, kbID string, m *WecomConsoleMember, perm consts.UserKBPermission) (*WecomConsoleMember, error) {
	userID, name := m.WecomUserID, m.Name
	if slices.Contains(u.cfg.AdminUserIDs, userID) {
		return nil, ErrWecomMemberIsAdmin
	}
	user, err := u.members.AddConsoleMember(ctx, userID, name, kbID, perm)
	switch {
	case errors.Is(err, pg.ErrConsoleUserIsAdmin):
		return nil, ErrWecomMemberIsAdmin
	case errors.Is(err, pg.ErrKBMemberExists):
		return nil, ErrWecomMemberExists
	case err != nil:
		return nil, err
	}
	u.logger.Info("wecom member added to knowledge base", log.String("kb_id", kbID), log.String("userid", userID), log.String("perm", string(perm)))
	m.User = user
	return m, nil
}

// WecomConsoleMember is a member of the corp who can be added to a
// knowledge base, as WeCom names them.
type WecomConsoleMember struct {
	// WecomUserID: the userid, lower case
	WecomUserID string
	// Name: the name in WeCom (the userid when WeCom returns none)
	Name string
	// User: the admin-console account, once added
	User *domain.User
}

// LookupConsoleMember returns the WeCom name of a member who can be added
// to a knowledge base, so that whoever adds them can check it is the right
// person (the userid may come from a link anyone can forge). It refuses
// what InviteConsoleMember refuses before adding, except that an
// administrator (WECOM_ADMIN_USERIDS) is looked up like anyone else: the
// answer must not tell who is on that list without asking WeCom.
// Nothing is written.
func (u *WecomAuthUsecase) LookupConsoleMember(ctx context.Context, wecomUserID string) (*WecomConsoleMember, error) {
	if !u.AdminEnabled() || u.members == nil {
		return nil, ErrWecomAdminDisabled
	}
	userID := normalizeUserID(wecomUserID)
	if !wecomUserIDRe.MatchString(userID) {
		return nil, ErrWecomInvalidUserID
	}
	member, err := u.activeMember(ctx, userID)
	if err != nil {
		return nil, fmt.Errorf("get wecom user: %w", err)
	}
	if member == nil {
		return nil, ErrWecomMemberInactive
	}
	name := member.Name
	if name == "" {
		name = userID
	}
	return &WecomConsoleMember{WecomUserID: userID, Name: name}, nil
}

// AdminExchange trades a single-use login code for an admin-console JWT.
func (u *WecomAuthUsecase) AdminExchange(ctx context.Context, loginCode, nonce string) (string, error) {
	if !u.AdminEnabled() {
		return "", ErrWecomAdminDisabled
	}
	if loginCode == "" || nonce == "" {
		return "", ErrWecomInvalidState
	}
	raw, ok, err := u.kv.Take(ctx, wecomLoginCodeKeyPrefix+loginCode)
	if err != nil {
		return "", err
	}
	if !ok {
		return "", ErrWecomInvalidState
	}
	var lc wecomLoginCode
	if err := json.Unmarshal([]byte(raw), &lc); err != nil {
		return "", ErrWecomInvalidState
	}
	if !nonceMatches(lc.Nonce, nonce) {
		return "", ErrWecomInvalidState
	}
	return u.sign(lc.UserID)
}

func (u *WecomAuthUsecase) resolveMember(ctx context.Context, code string) (*wecomauth.User, error) {
	if code == "" {
		return nil, ErrWecomInvalidState
	}
	userID, err := u.api.UserIDByCode(ctx, code)
	if err != nil {
		if errors.Is(err, wecomauth.ErrNotMember) {
			return nil, ErrWecomNotMember
		}
		return nil, fmt.Errorf("get wecom userid: %w", err)
	}
	// asked with the userid exactly as WeCom returned it
	member, _, err := u.fetchMember(ctx, userID)
	if err != nil {
		return nil, fmt.Errorf("get wecom user: %w", err)
	}
	if member == nil {
		return nil, ErrWecomForbidden
	}
	member.UserID = normalizeUserID(userID)
	return member, nil
}

// WeCom userids are case-insensitive.
func normalizeUserID(id string) string { return strings.ToLower(strings.TrimSpace(id)) }

func nonceMatches(want, got string) bool {
	return want != "" && subtle.ConstantTimeCompare([]byte(want), []byte(got)) == 1
}

// SessionMemberAllowed re-checks the WeCom member behind a knowledge-base
// session: still active in WeCom and still allowed by the current allow
// list. Results are cached for wecomMemberRecheck in memory. If WeCom cannot
// be reached, a positive result younger than wecomMemberGrace is trusted;
// otherwise access is denied.
func (u *WecomAuthUsecase) SessionMemberAllowed(ctx context.Context, userID string) bool {
	allowed, err := u.memberStillAllowed(ctx, userID, wecomMemberGrace)
	return allowed && err == nil
}

// MCPReaderAllowed is SessionMemberAllowed for the member behind a reader's
// MCP key: without WeCom a positive result is trusted for wecomConsoleGrace
// only, then ErrWecomUnavailable is returned.
func (u *WecomAuthUsecase) MCPReaderAllowed(ctx context.Context, userID string) (bool, error) {
	return u.memberStillAllowed(ctx, userID, wecomConsoleGrace)
}

// MemberKnownInactive reports whether the last check of the member, if there
// was one in this process, was negative. It does not ask WeCom.
func (u *WecomAuthUsecase) MemberKnownInactive(userID string) bool {
	u.memberMu.Lock()
	defer u.memberMu.Unlock()
	last, checked := u.memberCache[normalizeUserID(userID)]
	return checked && !last.allowed
}

func (u *WecomAuthUsecase) memberStillAllowed(ctx context.Context, userID string, grace time.Duration) (bool, error) {
	userID = normalizeUserID(userID)
	if !u.Enabled() || userID == "" {
		return false, nil
	}
	now := u.now()
	u.memberMu.Lock()
	prev, hasPrev := u.memberCache[userID]
	u.memberMu.Unlock()
	if hasPrev && now.Sub(prev.checked) < wecomMemberRecheck {
		return prev.allowed, nil
	}

	allowed, err := u.checkMember(ctx, userID)
	if err != nil {
		if hasPrev && prev.allowed && now.Sub(prev.checked) < grace {
			u.logger.Warn("wecom member re-check failed, using cached result", log.String("userid", userID), log.Error(err))
			return true, nil
		}
		u.logger.Error("wecom member re-check failed", log.String("userid", userID), log.Error(err))
		return false, fmt.Errorf("%w: %w", ErrWecomUnavailable, err)
	}
	if !allowed {
		u.logger.Warn("wecom session revoked: member no longer allowed", log.String("userid", userID))
	}
	u.rememberMember(userID, allowed)
	return allowed, nil
}

func (u *WecomAuthUsecase) checkMember(ctx context.Context, userID string) (bool, error) {
	member, err := u.activeMember(ctx, userID)
	if err != nil || member == nil {
		return false, err
	}
	return u.memberAllowed(ctx, member)
}

// activeMember returns the member if it is still in the corp and active,
// nil if it left or was disabled (see lookupMember).
func (u *WecomAuthUsecase) activeMember(ctx context.Context, userID string) (*wecomauth.User, error) {
	return u.lookupMember(ctx, userID)
}

// ConsoleMemberActive re-checks the WeCom member behind an admin-console
// account (one created by WeCom login): still in the corp and active. The
// allow lists of knowledge-base access (WECOM_ALLOWED_*) do not apply; what
// the account may do is decided by its role and knowledge base members.
// Results are cached for wecomMemberRecheck in memory. If WeCom cannot be
// reached, a positive result younger than wecomConsoleGrace is trusted;
// otherwise ErrWecomUnavailable is returned: the account is neither allowed
// nor signed out, the request is to be retried later.
// With WeCom login switched off every such account is refused.
func (u *WecomAuthUsecase) ConsoleMemberActive(ctx context.Context, userID string) (bool, error) {
	userID = normalizeUserID(userID)
	if !u.Enabled() || userID == "" {
		return false, nil
	}
	now := u.now()
	u.memberMu.Lock()
	prev, hasPrev := u.consoleCache[userID]
	u.memberMu.Unlock()
	if hasPrev && now.Sub(prev.checked) < wecomMemberRecheck {
		return prev.allowed, nil
	}
	member, err := u.activeMember(ctx, userID)
	if err != nil {
		if hasPrev && prev.allowed && now.Sub(prev.checked) < wecomConsoleGrace {
			u.logger.Warn("wecom console member re-check failed, using cached result", log.String("userid", userID), log.Error(err))
			return true, nil
		}
		u.logger.Error("wecom console member re-check failed", log.String("userid", userID), log.Error(err))
		return false, fmt.Errorf("%w: %w", ErrWecomUnavailable, err)
	}
	active := member != nil
	if !active {
		u.logger.Warn("wecom console account refused: member left the corp or was disabled", log.String("userid", userID))
	}
	u.memberMu.Lock()
	u.consoleCache[userID] = memberCheck{allowed: active, checked: now}
	u.memberMu.Unlock()
	return active, nil
}

func (u *WecomAuthUsecase) rememberMember(userID string, allowed bool) {
	u.memberMu.Lock()
	defer u.memberMu.Unlock()
	u.memberCache[userID] = memberCheck{allowed: allowed, checked: u.now()}
}

// memberAllowed applies WECOM_ALLOWED_USERIDS / WECOM_ALLOWED_DEPARTMENTS.
func (u *WecomAuthUsecase) memberAllowed(ctx context.Context, m *wecomauth.User) (bool, error) {
	if len(u.cfg.AllowedUserIDs) == 0 && len(u.cfg.AllowedDepartments) == 0 {
		return true, nil
	}
	if slices.Contains(u.cfg.AllowedUserIDs, m.UserID) || slices.Contains(u.cfg.AdminUserIDs, m.UserID) {
		return true, nil
	}
	if len(u.cfg.AllowedDepartments) == 0 || len(m.Department) == 0 {
		return false, nil
	}
	allowed, err := u.allowedDepartments(ctx)
	if err != nil {
		return false, err
	}
	for _, d := range m.Department {
		if _, ok := allowed[d]; ok {
			return true, nil
		}
	}
	return false, nil
}

func (u *WecomAuthUsecase) allowedDepartments(ctx context.Context) (map[int64]struct{}, error) {
	u.deptMu.Lock()
	defer u.deptMu.Unlock()
	if u.deptAllowed != nil && u.now().Before(u.deptExpires) {
		return u.deptAllowed, nil
	}
	set := make(map[int64]struct{})
	for _, root := range u.cfg.AllowedDepartments {
		ids, err := u.api.SubDepartmentIDs(ctx, root)
		if err != nil {
			return nil, fmt.Errorf("list sub-departments of %d: %w", root, err)
		}
		for _, id := range ids {
			set[id] = struct{}{}
		}
	}
	u.deptAllowed = set
	u.deptExpires = u.now().Add(wecomDeptCacheTTL)
	return set, nil
}

func (u *WecomAuthUsecase) putState(ctx context.Context, st wecomState) (string, error) {
	state, err := randomToken()
	if err != nil {
		return "", err
	}
	v, _ := json.Marshal(st)
	if err := u.kv.Put(ctx, wecomStateKeyPrefix+state, string(v), wecomStateTTL); err != nil {
		return "", fmt.Errorf("store state: %w", err)
	}
	return state, nil
}

// takeState consumes a state: each state can be used once.
func (u *WecomAuthUsecase) takeState(ctx context.Context, state, kind string) (*wecomState, error) {
	if state == "" {
		return nil, ErrWecomInvalidState
	}
	raw, ok, err := u.kv.Take(ctx, wecomStateKeyPrefix+state)
	if err != nil {
		return nil, fmt.Errorf("load state: %w", err)
	}
	if !ok {
		return nil, ErrWecomInvalidState
	}
	var st wecomState
	if err := json.Unmarshal([]byte(raw), &st); err != nil || st.Kind != kind {
		return nil, ErrWecomInvalidState
	}
	return &st, nil
}

// originHasHost reports whether host (as in a Host header) is the host of
// origin ("https://name[:port]"). Only the host is compared: behind the
// TLS-terminating load balancer the scheme of the request is not known.
func originHasHost(origin, host string) bool {
	o, err := url.Parse(origin)
	if err != nil || o.Host == "" || host == "" {
		return false
	}
	h := strings.ToLower(host)
	switch {
	case o.Scheme == "https" && strings.HasSuffix(h, ":443"):
		h = strings.TrimSuffix(h, ":443")
	case o.Scheme == "http" && strings.HasSuffix(h, ":80"):
		h = strings.TrimSuffix(h, ":80")
	}
	return h == strings.ToLower(o.Host)
}

func (u *WecomAuthUsecase) sameOrigin(raw, origin string) bool {
	r, err := url.Parse(raw)
	if err != nil || r.Host == "" {
		return false
	}
	o, err := url.Parse(origin)
	if err != nil {
		return false
	}
	return r.Scheme == o.Scheme && r.Host == o.Host
}

func randomToken() (string, error) {
	b := make([]byte, 24)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return hex.EncodeToString(b), nil
}

// NewWecomNonce returns a random nonce for the admin login cookie.
func NewWecomNonce() (string, error) { return randomToken() }
