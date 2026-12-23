package v1

import (
	"errors"
	"net/http"
	"strings"

	"github.com/labstack/echo/v4"

	"github.com/chaitin/panda-wiki/consts"
	"github.com/chaitin/panda-wiki/domain"
	"github.com/chaitin/panda-wiki/handler"
	"github.com/chaitin/panda-wiki/log"
	"github.com/chaitin/panda-wiki/middleware"
	"github.com/chaitin/panda-wiki/pkg/ratelimit"
	"github.com/chaitin/panda-wiki/store/cache"
	"github.com/chaitin/panda-wiki/usecase"
)

const (
	wecomNonceCookie     = "pw_wecom_login"
	wecomNonceCookiePath = "/api/v1/user/login/wecom"
	// looking up WeCom names: per caller and minute; each lookup is a WeCom
	// call, and the answers tell who is in the corp
	wecomLookupPerMinute = 30
	// members added from the directory: per caller and minute, counted per
	// member; two full batches (2 x usecase.WecomBatchInviteMax) fit
	wecomInvitePerMinute = 100
)

type WecomLoginConfigResp struct {
	// Enabled: WeCom login can protect knowledge bases (source_type "wecom").
	Enabled bool `json:"enabled"`
	// AdminEnabled: the admin console offers "企业微信登录".
	AdminEnabled bool `json:"admin_enabled"`
	// PasswordLogin: the admin console offers account/password login
	// (false once ADMIN_PASSWORD_LOGIN=false).
	PasswordLogin bool `json:"password_login"`
}

type WecomLoginReq struct {
	IsApp bool `json:"is_app"`
}

type WecomLoginResp struct {
	URL string `json:"url"`
}

type WecomLoginExchangeReq struct {
	Code string `json:"code" validate:"required"`
}

type WecomLoginExchangeResp struct {
	Token string `json:"token"`
}

// WecomLoginHandler serves WeCom (企业微信) login for the admin console.
type WecomLoginHandler struct {
	*handler.BaseHandler
	logger  *log.Logger
	usecase *usecase.WecomAuthUsecase
	// lookupLimit: wecomLookupPerMinute lookups per caller (nil: no limit)
	lookupLimit *ratelimit.MinuteLimiter
	// inviteLimit: wecomInvitePerMinute members added per caller (nil: no limit)
	inviteLimit *ratelimit.MinuteLimiter
}

func NewWecomLoginHandler(e *echo.Echo, baseHandler *handler.BaseHandler, logger *log.Logger, wecomUsecase *usecase.WecomAuthUsecase, cache *cache.Cache) *WecomLoginHandler {
	h := &WecomLoginHandler{
		BaseHandler: baseHandler,
		logger:      logger.WithModule("handler.v1.wecom_login"),
		usecase:     wecomUsecase,
	}
	if cache != nil {
		h.lookupLimit = ratelimit.NewMinuteLimiter(cache, "wecom_lookup", wecomLookupPerMinute, h.logger)
		h.inviteLimit = ratelimit.NewMinuteLimiter(cache, "wecom_batch_invite", wecomInvitePerMinute, h.logger)
	}
	g := e.Group(wecomNonceCookiePath)
	g.GET("/config", h.Config)
	g.POST("", h.Login)
	g.POST("/exchange", h.Exchange)

	// adding a WeCom member to a knowledge base: system administrators and
	// members with full control of that knowledge base, signed in (no API
	// token)
	// (tests of the login flow build the handler without them)
	if auth := baseHandler.V1Auth; auth != nil {
		e.POST("/api/v1/knowledge_base/user/invite/wecom", h.InviteMember,
			auth.Authorize, auth.ValidateKBUserPerm(consts.UserKBPermissionFullControl), middleware.RefuseToken, h.Idem.Once(h.invitedUnchanged))
		e.GET("/api/v1/knowledge_base/user/invite/wecom/lookup", h.LookupMember,
			auth.Authorize, auth.ValidateKBUserPerm(consts.UserKBPermissionFullControl), middleware.RefuseToken)
		// picking members from the WeCom directory (wecom_member_picker.go)
		e.GET("/api/v1/knowledge_base/user/invite/wecom/directory", h.WecomDirectory,
			auth.Authorize, auth.ValidateKBUserPerm(consts.UserKBPermissionFullControl), middleware.RefuseToken)
		e.POST("/api/v1/knowledge_base/user/invite/wecom/directory/refresh", h.RefreshWecomDirectory,
			auth.Authorize, auth.ValidateKBUserPerm(consts.UserKBPermissionFullControl), middleware.RefuseToken)
		e.GET("/api/v1/knowledge_base/user/invite/wecom/directory/members", h.WecomDirectoryMembers,
			auth.Authorize, auth.ValidateKBUserPerm(consts.UserKBPermissionFullControl), middleware.RefuseToken)
		e.POST("/api/v1/knowledge_base/user/invite/wecom/batch", h.BatchInviteMembers,
			auth.Authorize, auth.ValidateKBUserPerm(consts.UserKBPermissionFullControl), middleware.RefuseToken, h.Idem.Once(h.invitedUnchanged))
	}
	return h
}

// WecomMemberInviteReq adds a member of the corp to a knowledge base.
type WecomMemberInviteReq struct {
	// KBID: the knowledge base (the caller has full control of it)
	KBID string `json:"kb_id" validate:"required"`
	// WecomUserID: the member's WeCom userid ("账号" in the WeCom admin;
	// case-insensitive). The login page shows it to a member who is not
	// added yet.
	WecomUserID string `json:"wecom_userid" validate:"required"`
	// Perm: full_control, doc_manage or data_operate
	Perm consts.UserKBPermission `json:"perm" validate:"required,oneof=full_control doc_manage data_operate"`
}

// WecomMemberInviteResp is the account of the added member.
type WecomMemberInviteResp struct {
	// UserID: the admin-console account (created on the first addition)
	UserID string `json:"user_id"`
	// Account: "wecom:<userid>"
	Account string `json:"account"`
	// WecomUserID: the member's WeCom userid, lower case
	WecomUserID string `json:"wecom_userid"`
	// Name: the member's name in WeCom (the userid when WeCom has none)
	Name string `json:"name"`
}

// WecomMemberLookupReq names a member of the corp to be added to a knowledge
// base.
type WecomMemberLookupReq struct {
	// KBID: the knowledge base (the caller has full control of it)
	KBID string `query:"kb_id" json:"kb_id" validate:"required"`
	// WecomUserID: the member's WeCom userid (case-insensitive)
	WecomUserID string `query:"wecom_userid" json:"wecom_userid" validate:"required"`
}

// WecomMemberLookupResp is the member as WeCom names them.
type WecomMemberLookupResp struct {
	// WecomUserID: the member's WeCom userid, lower case
	WecomUserID string `json:"wecom_userid"`
	// Name: the member's name in WeCom (the userid when WeCom has none)
	Name string `json:"name"`
}

// inviteErrors are the refusals of adding a WeCom member shown as they are.
var inviteErrors = []error{usecase.ErrWecomAdminDisabled, usecase.ErrWecomInvalidUserID,
	usecase.ErrWecomMemberInactive, usecase.ErrWecomMemberIsAdmin, usecase.ErrWecomMemberExists}

func (h *WecomLoginHandler) inviteError(c echo.Context, msg string, err error) error {
	for _, known := range inviteErrors {
		if errors.Is(err, known) {
			return h.NewResponseWithError(c, known.Error(), nil)
		}
	}
	return h.NewResponseWithError(c, msg, err)
}

// LookupMember returns the WeCom name of a member before they are added to a
// knowledge base, so that whoever adds them can check it is the right
// person: the userid often comes from a link the member sent, which anyone
// can forge. Read-only. Members of WECOM_ADMIN_USERIDS are looked up like
// anyone else (adding them is refused). Limited to wecomLookupPerMinute
// lookups per caller and minute (HTTP 429 beyond).
//
//	@Summary		LookupWecomMember
//	@Description	Look up the WeCom name of a member before adding them to a knowledge base (full control of the knowledge base; WeCom login to the admin console configured)
//	@Tags			knowledge_base
//	@Produce		json
//	@Security		bearerAuth
//	@Param			params	query		v1.WecomMemberLookupReq	true	"knowledge base and WeCom userid"
//	@Success		200		{object}	domain.PWResponse{data=v1.WecomMemberLookupResp}
//	@Failure		429		{object}	domain.PWResponse	"too many lookups"
//	@Router			/api/v1/knowledge_base/user/invite/wecom/lookup [get]
func (h *WecomLoginHandler) LookupMember(c echo.Context) error {
	caller := "" // the route requires a signed-in caller (or API token: its creator)
	if info := domain.GetAuthInfoFromCtx(c.Request().Context()); info != nil {
		caller = info.UserId
	}
	if !h.lookupLimit.Allow(c.Request().Context(), caller) {
		return c.JSON(http.StatusTooManyRequests, domain.PWResponse{Success: false, Message: "查询过于频繁，请一分钟后再试"})
	}
	var req WecomMemberLookupReq
	if err := c.Bind(&req); err != nil {
		return h.NewResponseWithError(c, "invalid request", err)
	}
	if err := c.Validate(&req); err != nil {
		return h.NewResponseWithError(c, "请填写企业微信账号", err)
	}
	m, err := h.usecase.LookupConsoleMember(c.Request().Context(), req.WecomUserID)
	if err != nil {
		return h.inviteError(c, "查询企业微信成员失败", err)
	}
	return h.NewResponseWithData(c, WecomMemberLookupResp{WecomUserID: m.WecomUserID, Name: m.Name})
}

// InviteMember adds a member of the corp to a knowledge base by WeCom userid.
// The member can then sign in to the admin console with WeCom as a normal
// user and sees only the knowledge bases they are a member of. Not
// idempotent: adding a member twice is refused. Requires WeCom login to the
// admin console (WECOM_ADMIN_USERIDS set).
//
//	@Summary		InviteWecomMember
//	@Description	Add a WeCom member to a knowledge base by WeCom userid (full control of the knowledge base; WeCom login to the admin console configured). The account is created as a normal user on the first addition.
//	@Tags			knowledge_base
//	@Accept			json
//	@Produce		json
//	@Security		bearerAuth
//	@Param			Idempotency-Key	header		string					false	"one per submission (16 to 64 letters, digits, - or _): sent again with the same key and content, it is carried out only once, unless what it created has been changed or removed since"
//	@Param			param			body		v1.WecomMemberInviteReq	true	"knowledge base, WeCom userid and permission"
//	@Success		200				{object}	domain.PWResponse{data=v1.WecomMemberInviteResp}
//	@Router			/api/v1/knowledge_base/user/invite/wecom [post]
func (h *WecomLoginHandler) InviteMember(c echo.Context) error {
	var req WecomMemberInviteReq
	if err := c.Bind(&req); err != nil {
		return h.NewResponseWithError(c, "invalid request", err)
	}
	if err := c.Validate(&req); err != nil {
		return h.NewResponseWithError(c, "请填写企业微信账号并选择权限", err)
	}
	m, err := h.usecase.InviteConsoleMember(c.Request().Context(), req.KBID, req.WecomUserID, req.Perm)
	if err != nil {
		return h.inviteError(c, "添加企业微信成员失败", err)
	}
	middleware.SetCreated(c, m.WecomUserID)
	return h.NewResponseWithData(c, WecomMemberInviteResp{UserID: m.User.ID, Account: m.User.Account, WecomUserID: m.WecomUserID, Name: m.Name})
}

// invitedUnchanged: everyone who was added (userids joined by commas) still
// is a member (see middleware.Unchanged).
func (h *WecomLoginHandler) invitedUnchanged(c echo.Context, added string) (bool, error) {
	var req struct {
		KBID string `json:"kb_id"` // of both invite routes
	}
	if err := c.Bind(&req); err != nil {
		return false, err
	}
	return h.usecase.AreKBMembers(c.Request().Context(), req.KBID, strings.Split(added, ","))
}

// Config tells the admin console which WeCom features are configured.
func (h *WecomLoginHandler) Config(c echo.Context) error {
	return h.NewResponseWithData(c, WecomLoginConfigResp{
		Enabled:       h.usecase.Enabled(),
		AdminEnabled:  h.usecase.AdminEnabled(),
		PasswordLogin: h.usecase.PasswordLoginEnabled(),
	})
}

// Login starts an admin-console WeCom login and returns the authorize URL.
// A nonce cookie binds the login to this browser.
func (h *WecomLoginHandler) Login(c echo.Context) error {
	var req WecomLoginReq
	if err := c.Bind(&req); err != nil {
		return h.NewResponseWithError(c, "invalid request", err)
	}
	nonce, err := usecase.NewWecomNonce()
	if err != nil {
		return h.NewResponseWithError(c, "企业微信登录失败", err)
	}
	u, err := h.usecase.AdminAuthURL(c.Request().Context(), nonce, req.IsApp)
	if err != nil {
		if errors.Is(err, usecase.ErrWecomAdminDisabled) {
			return h.NewResponseWithError(c, err.Error(), nil)
		}
		return h.NewResponseWithError(c, "企业微信登录失败", err)
	}
	c.SetCookie(h.nonceCookie(nonce, 600))
	return h.NewResponseWithData(c, WecomLoginResp{URL: u})
}

// Exchange trades the single-use code from the WeCom callback for a JWT.
func (h *WecomLoginHandler) Exchange(c echo.Context) error {
	var req WecomLoginExchangeReq
	if err := c.Bind(&req); err != nil {
		return h.NewResponseWithError(c, "invalid request", err)
	}
	nonce := ""
	if ck, err := c.Cookie(wecomNonceCookie); err == nil {
		nonce = ck.Value
	}
	c.SetCookie(h.nonceCookie("", -1))
	token, err := h.usecase.AdminExchange(c.Request().Context(), strings.TrimSpace(req.Code), nonce)
	if err != nil {
		if errors.Is(err, usecase.ErrWecomInvalidState) || errors.Is(err, usecase.ErrWecomAdminDisabled) {
			return h.NewResponseWithError(c, err.Error(), nil)
		}
		return h.NewResponseWithError(c, "企业微信登录失败", err)
	}
	return h.NewResponseWithData(c, WecomLoginExchangeResp{Token: token})
}

func (h *WecomLoginHandler) nonceCookie(value string, maxAge int) *http.Cookie {
	return &http.Cookie{
		Name:     wecomNonceCookie,
		Value:    value,
		Path:     wecomNonceCookiePath,
		MaxAge:   maxAge,
		HttpOnly: true,
		Secure:   strings.HasPrefix(h.usecase.AdminConsoleURL(), "https://"),
		SameSite: http.SameSiteLaxMode,
	}
}
