package v1

import (
	"errors"
	"net/http"
	"strings"

	"github.com/labstack/echo/v4"

	"github.com/chaitin/panda-wiki/consts"
	"github.com/chaitin/panda-wiki/handler"
	"github.com/chaitin/panda-wiki/log"
	"github.com/chaitin/panda-wiki/usecase"
)

const (
	wecomNonceCookie     = "pw_wecom_login"
	wecomNonceCookiePath = "/api/v1/user/login/wecom"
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
}

func NewWecomLoginHandler(e *echo.Echo, baseHandler *handler.BaseHandler, logger *log.Logger, wecomUsecase *usecase.WecomAuthUsecase) *WecomLoginHandler {
	h := &WecomLoginHandler{
		BaseHandler: baseHandler,
		logger:      logger.WithModule("handler.v1.wecom_login"),
		usecase:     wecomUsecase,
	}
	g := e.Group(wecomNonceCookiePath)
	g.GET("/config", h.Config)
	g.POST("", h.Login)
	g.POST("/exchange", h.Exchange)

	// adding a WeCom member to a knowledge base: system administrators and
	// members with full control of that knowledge base
	// (tests of the login flow build the handler without them)
	if auth := baseHandler.V1Auth; auth != nil {
		e.POST("/api/v1/knowledge_base/user/invite/wecom", h.InviteMember,
			auth.Authorize, auth.ValidateKBUserPerm(consts.UserKBPermissionFullControl))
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
}

// InviteMember adds a member of the corp to a knowledge base by WeCom userid
// (POST /api/v1/knowledge_base/user/invite/wecom, body WecomMemberInviteReq,
// data WecomMemberInviteResp). The member can then sign in to the admin
// console with WeCom as a normal user and sees only the knowledge bases they
// are a member of. Not idempotent: adding a member twice is refused.
// Requires WeCom login to the admin console (WECOM_ADMIN_USERIDS set).
func (h *WecomLoginHandler) InviteMember(c echo.Context) error {
	var req WecomMemberInviteReq
	if err := c.Bind(&req); err != nil {
		return h.NewResponseWithError(c, "invalid request", err)
	}
	if err := c.Validate(&req); err != nil {
		return h.NewResponseWithError(c, "请填写企业微信账号并选择权限", err)
	}
	user, err := h.usecase.InviteConsoleMember(c.Request().Context(), req.KBID, req.WecomUserID, req.Perm)
	if err != nil {
		for _, known := range []error{usecase.ErrWecomAdminDisabled, usecase.ErrWecomInvalidUserID,
			usecase.ErrWecomMemberInactive, usecase.ErrWecomMemberIsAdmin, usecase.ErrWecomMemberExists} {
			if errors.Is(err, known) {
				return h.NewResponseWithError(c, known.Error(), nil)
			}
		}
		return h.NewResponseWithError(c, "添加企业微信成员失败", err)
	}
	return h.NewResponseWithData(c, WecomMemberInviteResp{UserID: user.ID, Account: user.Account})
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
