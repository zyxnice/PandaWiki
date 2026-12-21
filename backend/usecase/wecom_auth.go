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
	"slices"
	"sync"
	"time"

	"github.com/redis/go-redis/v9"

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

	wecomStateKeyPrefix     = "wecom:sso:state:"
	wecomLoginCodeKeyPrefix = "wecom:sso:login:"
	wecomStateTTL           = 10 * time.Minute
	wecomLoginCodeTTL       = 60 * time.Second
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
)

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
	// Nonce binds an admin login to the browser that started it (cookie).
	Nonce string `json:"nonce,omitempty"`
}

type wecomLoginCode struct {
	UserID string `json:"user_id"`
	Nonce  string `json:"nonce"`
}

// WecomAuthUsecase implements WeCom (企业微信) OAuth login for knowledge-base
// access and for the admin console.
type WecomAuthUsecase struct {
	cfg    config.WecomConfig
	api    wecomAPI
	store  wecomAuthStore
	kv     oneTimeStore
	kbs    knowledgeBaseLookup
	sign   func(userID string) (string, error)
	logger *log.Logger
	now    func() time.Time

	deptMu      sync.Mutex
	deptAllowed map[int64]struct{}
	deptExpires time.Time
}

func NewWecomAuthUsecase(
	cfg *config.Config,
	logger *log.Logger,
	cache *cache.Cache,
	repo *pg.WecomAuthRepo,
	kbRepo *pg.KnowledgeBaseRepository,
	userUsecase *UserUsecase,
) *WecomAuthUsecase {
	w := cfg.Wecom
	u := newWecomAuthUsecase(w, wecomauth.New(w.CorpID, w.AgentID, w.Secret, w.APIBaseURL, nil),
		repo, redisOneTimeStore{c: cache}, kbRepo, userUsecase.GenerateToken, logger)
	if w.Enabled() {
		u.logger.Info("wecom sso enabled",
			log.String("corp_id", w.CorpID), log.String("agent_id", w.AgentID),
			log.String("callback_base_url", w.CallbackBaseURL), log.Any("admin_login", w.AdminEnabled()))
		u.syncAdminRoles(context.Background())
	}
	return u
}

func newWecomAuthUsecase(cfg config.WecomConfig, api wecomAPI, store wecomAuthStore, kv oneTimeStore, kbs knowledgeBaseLookup, sign func(string) (string, error), logger *log.Logger) *WecomAuthUsecase {
	return &WecomAuthUsecase{
		cfg:    cfg,
		api:    api,
		store:  store,
		kv:     kv,
		kbs:    kbs,
		sign:   sign,
		logger: logger.WithModule("usecase.wecom_auth"),
		now:    time.Now,
	}
}

func (u *WecomAuthUsecase) Enabled() bool      { return u.cfg.Enabled() }
func (u *WecomAuthUsecase) AdminEnabled() bool { return u.cfg.AdminEnabled() }

// AdminConsoleURL is where admin-console login results are sent.
func (u *WecomAuthUsecase) AdminConsoleURL() string { return u.cfg.AdminConsoleURL }

// syncAdminRoles revokes admin from WeCom users removed from WECOM_ADMIN_USERIDS.
func (u *WecomAuthUsecase) syncAdminRoles(ctx context.Context) {
	n, err := u.store.DemoteConsoleUsersExcept(ctx, u.cfg.AdminUserIDs)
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
// returns after login; it must be on the callback host, because the session
// cookie is set there.
func (u *WecomAuthUsecase) ShareAuthURL(ctx context.Context, kbID, redirectURL string, inApp bool) (string, error) {
	if !u.Enabled() {
		return "", ErrWecomDisabled
	}
	if _, err := u.kbUsesWecom(ctx, kbID); err != nil {
		return "", err
	}
	if !u.sameOrigin(redirectURL, u.cfg.CallbackBaseURL) {
		return "", ErrWecomInvalidRedirect
	}
	state, err := u.putState(ctx, wecomState{Kind: wecomStateKindKB, KbID: kbID, RedirectURL: redirectURL})
	if err != nil {
		return "", err
	}
	return u.api.AuthorizeURL(u.cfg.CallbackBaseURL+WecomShareCallbackPath, state, inApp), nil
}

// ShareCallback finishes a knowledge-base login and returns the access record
// to put in the session and the URL to send the user back to.
func (u *WecomAuthUsecase) ShareCallback(ctx context.Context, hostKbID, code, state, ip string) (*domain.Auth, string, error) {
	if !u.Enabled() {
		return nil, "", ErrWecomDisabled
	}
	st, err := u.takeState(ctx, state, wecomStateKindKB)
	if err != nil {
		return nil, "", err
	}
	if hostKbID != "" && hostKbID != st.KbID {
		return nil, "", ErrWecomInvalidState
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
	u.logger.Info("wecom kb login", log.String("kb_id", st.KbID), log.String("userid", member.UserID))
	return auth, st.RedirectURL, nil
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
	userID, err := u.api.UserIDByCode(ctx, code)
	if err != nil {
		if errors.Is(err, wecomauth.ErrNotMember) {
			return "", ErrWecomNotMember
		}
		return "", fmt.Errorf("get wecom userid: %w", err)
	}
	if !slices.Contains(u.cfg.AdminUserIDs, userID) {
		u.logger.Warn("wecom admin login rejected: not in WECOM_ADMIN_USERIDS", log.String("userid", userID))
		return "", ErrWecomForbidden
	}
	name := userID
	if member, err := u.api.GetUser(ctx, userID); err == nil && member.Name != "" {
		name = member.Name
	} else if err != nil {
		u.logger.Warn("get wecom user profile failed", log.String("userid", userID), log.Error(err))
	}
	user, err := u.store.UpsertConsoleUser(ctx, userID, name, consts.UserRoleAdmin)
	if err != nil {
		return "", fmt.Errorf("upsert console user: %w", err)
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
	if subtle.ConstantTimeCompare([]byte(lc.Nonce), []byte(nonce)) != 1 {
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
	member, err := u.api.GetUser(ctx, userID)
	if err != nil {
		return nil, fmt.Errorf("get wecom user: %w", err)
	}
	member.UserID = userID
	// 2 disabled, 4 not activated, 5 left the corp (0 = not returned)
	if member.Status != 0 && member.Status != 1 {
		return nil, ErrWecomForbidden
	}
	return member, nil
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
