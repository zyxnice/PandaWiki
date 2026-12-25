package share

import (
	"errors"
	"html"
	"net/http"
	"net/url"
	"strings"

	"github.com/gorilla/sessions"
	"github.com/labstack/echo-contrib/session"
	"github.com/labstack/echo/v4"

	"github.com/chaitin/panda-wiki/config"
	"github.com/chaitin/panda-wiki/consts"
	"github.com/chaitin/panda-wiki/domain"
	"github.com/chaitin/panda-wiki/handler"
	"github.com/chaitin/panda-wiki/log"
	"github.com/chaitin/panda-wiki/usecase"
)

// wecomSessionMaxAge bounds a knowledge-base WeCom session. The member is
// also re-checked (status + allow list) on requests, see
// WecomAuthUsecase.SessionMemberAllowed.
const wecomSessionMaxAge = 7 * 86400

// wecomKBNonceCookie binds a knowledge-base login to the browser that
// started it (login CSRF protection); scoped to the callback path.
const wecomKBNonceCookie = "pw_wecom_kb_login"

// wecomKBTicketCookie binds a login that returns to the knowledge base's
// own domain (not the callback domain) to the browser that started it;
// scoped to the ticket path of that domain.
const wecomKBTicketCookie = "pw_wecom_kb_ticket"

type AuthWecomReq struct {
	RedirectURL string `json:"redirect_url"`
	IsApp       bool   `json:"is_app"`
}

type AuthWecomResp struct {
	URL string `json:"url"`
}

type AuthInfoResp struct {
	ID        uint   `json:"id"`
	Username  string `json:"username"`
	AvatarURL string `json:"avatar_url"`
	Email     string `json:"email"`
	// MCPReaderEnabled: this reader can create keys for the read-only MCP
	// service now; the page shows the way there only then
	MCPReaderEnabled bool `json:"mcp_reader_enabled"`
}

// ShareWecomAuthHandler serves WeCom (企业微信) login for knowledge bases and
// the WeCom callbacks. Paths under /share/pro/v1 match the request
// definitions shipped in the open-source web/app, so the official app image
// works unchanged.
type ShareWecomAuthHandler struct {
	*handler.BaseHandler
	logger  *log.Logger
	usecase *usecase.WecomAuthUsecase
	mcp     *usecase.MCPReaderUsecase
	// secure marks cookies Secure when the callback origin is https
	secure bool
}

func NewShareWecomAuthHandler(
	e *echo.Echo,
	baseHandler *handler.BaseHandler,
	logger *log.Logger,
	wecomUsecase *usecase.WecomAuthUsecase,
	mcp *usecase.MCPReaderUsecase,
	cfg *config.Config,
) *ShareWecomAuthHandler {
	h := &ShareWecomAuthHandler{
		BaseHandler: baseHandler,
		logger:      logger.WithModule("handler.share.wecom_auth"),
		usecase:     wecomUsecase,
		mcp:         mcp,
		secure:      strings.HasPrefix(cfg.Wecom.CallbackBaseURL, "https://"),
	}

	g := e.Group("/share/pro/v1/auth")
	g.POST("/wecom", h.AuthWecom)
	g.GET("/info", h.AuthInfo)
	g.POST("/logout", h.AuthLogout)
	e.GET(usecase.WecomShareCallbackPath, h.ShareCallback)
	g.GET("/wecom/ticket", h.ShareTicket)
	e.GET(usecase.WecomAdminCallbackPath, h.AdminCallback)

	if f := cfg.Wecom.DomainVerifyFile; f != "" {
		content := cfg.Wecom.DomainVerifyContent
		e.GET("/"+f, func(c echo.Context) error {
			return c.String(http.StatusOK, content)
		})
	}
	return h
}

// AuthWecom returns the WeCom authorize URL for a knowledge base.
func (h *ShareWecomAuthHandler) AuthWecom(c echo.Context) error {
	ctx := c.Request().Context()
	kbID := c.Request().Header.Get("X-KB-ID")
	if kbID == "" {
		return h.NewResponseWithError(c, "kb_id is required", nil)
	}
	var req AuthWecomReq
	if err := c.Bind(&req); err != nil {
		return h.NewResponseWithError(c, "invalid request", err)
	}
	nonce, err := usecase.NewWecomNonce()
	if err != nil {
		return h.wecomError(c, err)
	}
	u, err := h.usecase.ShareAuthURL(ctx, kbID, req.RedirectURL, nonce, req.IsApp)
	if err != nil {
		return h.wecomError(c, err)
	}
	c.SetCookie(h.kbNonceCookie(nonce, 600))
	// for a login that returns to this domain with a ticket (this domain
	// is not the callback domain); unused otherwise
	c.SetCookie(h.kbTicketCookie(nonce, 600))
	return h.NewResponseWithData(c, AuthWecomResp{URL: u})
}

// AuthInfo returns the WeCom member of the current session. It returns
// success with no data when there is none: the app calls it on every page,
// and a 401/403 there would redirect or block public knowledge bases.
func (h *ShareWecomAuthHandler) AuthInfo(c echo.Context) error {
	kbID := c.Request().Header.Get("X-KB-ID")
	sess, err := session.Get(domain.SessionName, c)
	if kbID == "" || err != nil {
		return h.NewResponseWithData(c, nil)
	}
	sessKb, _ := sess.Values["kb_id"].(string)
	src, _ := sess.Values["source_type"].(string)
	authID, _ := sess.Values["user_id"].(uint)
	wecomUserID, _ := sess.Values[domain.SessionWecomUserIDKey].(string)
	if sessKb != kbID || src != string(consts.SourceTypeWeCom) || authID == 0 ||
		!h.usecase.SessionMemberAllowed(c.Request().Context(), wecomUserID) {
		return h.NewResponseWithData(c, nil)
	}
	auth, err := h.usecase.ShareAuthInfo(c.Request().Context(), kbID, authID)
	if err != nil {
		return h.NewResponseWithData(c, nil)
	}
	err = h.mcp.Open(c.Request().Context(), kbID)
	if err != nil && !errors.Is(err, domain.ErrMCPReaderOff) {
		h.logger.Error("read mcp reader setting failed", log.String("kb_id", kbID), log.Error(err))
	}
	return h.NewResponseWithData(c, AuthInfoResp{
		ID:               auth.ID,
		Username:         auth.UserInfo.Username,
		AvatarURL:        auth.UserInfo.AvatarUrl,
		Email:            auth.UserInfo.Email,
		MCPReaderEnabled: err == nil,
	})
}

// AuthLogout drops the knowledge-base session.
func (h *ShareWecomAuthHandler) AuthLogout(c echo.Context) error {
	sess, err := session.Get(domain.SessionName, c)
	if err == nil && !sess.IsNew {
		sess.Options = &sessions.Options{Path: "/", MaxAge: -1, HttpOnly: true}
		sess.Values = map[any]any{}
		if err := sess.Save(c.Request(), c.Response()); err != nil {
			h.logger.Error("drop session failed", log.Error(err))
		}
	}
	return h.NewResponseWithData(c, nil)
}

// ShareCallback is the WeCom redirect target of a knowledge-base login.
func (h *ShareWecomAuthHandler) ShareCallback(c echo.Context) error {
	ctx := c.Request().Context()
	code := c.QueryParam("code")
	state := c.QueryParam("state")
	nonce := ""
	if ck, err := c.Cookie(wecomKBNonceCookie); err == nil {
		nonce = ck.Value
	}
	c.SetCookie(h.kbNonceCookie("", -1))
	auth, redirectURL, err := h.usecase.ShareCallback(ctx, c.Request().Header.Get("X-KB-ID"), code, state, nonce, c.RealIP())
	if err != nil {
		h.logger.Warn("wecom kb login failed", log.Error(err))
		return c.HTML(http.StatusForbidden, wecomErrorPage(userMessage(err), "/auth/login"))
	}
	if auth == nil {
		// the knowledge base's own domain, with a ticket (ShareTicket)
		return c.Redirect(http.StatusFound, redirectURL)
	}
	return h.startKBSession(c, auth, redirectURL)
}

// ShareTicket finishes a knowledge-base login on the knowledge base's own
// domain: the callback domain sent the browser here with a one-time ticket.
//
//	@Summary		WecomShareTicket
//	@Description	Finish a WeCom login on the knowledge base's own domain with the one-time ticket from the callback domain: valid once, for 60 seconds, on the domain it was issued for and in the browser holding the cookie set when the login started. Redirects to the page the login started from, or shows an error page (403).
//	@Tags			share_auth
//	@Produce		html
//	@Param			X-KB-ID	header	string	true	"kb id"
//	@Param			ticket	query	string	true	"one-time ticket"
//	@Success		302
//	@Failure		403	{string}	string	"error page"
//	@Router			/share/pro/v1/auth/wecom/ticket [get]
func (h *ShareWecomAuthHandler) ShareTicket(c echo.Context) error {
	nonce := ""
	if ck, err := c.Cookie(wecomKBTicketCookie); err == nil {
		nonce = ck.Value
	}
	c.SetCookie(h.kbTicketCookie("", -1))
	auth, redirectURL, err := h.usecase.RedeemShareTicket(c.Request().Context(), c.Request().Header.Get("X-KB-ID"), requestHost(c.Request()), c.QueryParam("ticket"), nonce)
	if err != nil {
		h.logger.Warn("wecom kb ticket failed", log.Error(err))
		return c.HTML(http.StatusForbidden, wecomErrorPage(userMessage(err), "/auth/login"))
	}
	return h.startKBSession(c, auth, redirectURL)
}

// requestHost is the domain the browser asked for. The api is reached
// through Caddy (which sets X-Forwarded-Host from the Host it received and
// drops one sent by the client) and the front-end app, whose fetch replaces
// Host with the api's address; so X-Forwarded-Host comes first (its first
// value), Host when there is none (direct access).
func requestHost(r *http.Request) string {
	if fh := r.Header.Get("X-Forwarded-Host"); fh != "" {
		first, _, _ := strings.Cut(fh, ",")
		return strings.TrimSpace(first)
	}
	return r.Host
}

// startKBSession puts the WeCom access record in a new session on the
// domain of the request (the cookie has no Domain attribute, so it is not
// sent to other knowledge bases' domains) and redirects.
func (h *ShareWecomAuthHandler) startKBSession(c echo.Context, auth *domain.Auth, redirectURL string) error {
	s := c.Get(domain.SessionCacheKey)
	store, ok := s.(sessions.Store)
	if !ok {
		return h.NewResponseWithError(c, "session store unavailable", nil)
	}
	sess := sessions.NewSession(store, domain.SessionName)
	sess.IsNew = true
	sess.Options = &sessions.Options{Path: "/", MaxAge: wecomSessionMaxAge, HttpOnly: true, SameSite: http.SameSiteLaxMode, Secure: h.secure}
	sess.Values["user_id"] = auth.ID
	sess.Values["kb_id"] = auth.KBID
	sess.Values["source_type"] = string(consts.SourceTypeWeCom)
	sess.Values[domain.SessionWecomUserIDKey] = auth.UnionID
	if err := sess.Save(c.Request(), c.Response()); err != nil {
		h.logger.Error("save session failed", log.Error(err))
		return h.NewResponseWithError(c, "save session failed", nil)
	}
	return c.Redirect(http.StatusFound, redirectURL)
}

// AdminCallback is the WeCom redirect target of an admin-console login. It
// sends the browser back to the admin console with a single-use code.
func (h *ShareWecomAuthHandler) AdminCallback(c echo.Context) error {
	ctx := c.Request().Context()
	target := h.usecase.AdminConsoleURL() + "/login"
	if !h.usecase.AdminEnabled() {
		return c.HTML(http.StatusNotFound, wecomErrorPage(userMessage(usecase.ErrWecomAdminDisabled), ""))
	}
	loginCode, err := h.usecase.AdminCallback(ctx, c.QueryParam("code"), c.QueryParam("state"))
	if err != nil {
		h.logger.Warn("wecom admin login failed", log.Error(err))
		q := "?wecom_error=" + errorCode(err)
		var np *usecase.WecomNotProvisionedError
		if errors.As(err, &np) {
			// shown to the member so they can send it to whoever adds them
			q += "&wecom_userid=" + url.QueryEscape(np.UserID)
		}
		return c.Redirect(http.StatusFound, target+q)
	}
	return c.Redirect(http.StatusFound, target+"?wecom_code="+url.QueryEscape(loginCode))
}

func (h *ShareWecomAuthHandler) wecomError(c echo.Context, err error) error {
	msg := userMessage(err)
	if msg == genericWecomError {
		return h.NewResponseWithError(c, msg, err)
	}
	return h.NewResponseWithError(c, msg, nil)
}

const genericWecomError = "企业微信登录失败，请稍后重试"

// userMessage maps usecase errors to messages safe to show to users.
func userMessage(err error) string {
	for _, known := range []error{
		usecase.ErrWecomDisabled, usecase.ErrWecomAdminDisabled, usecase.ErrWecomNotEnabledForKB,
		usecase.ErrWecomInvalidRedirect, usecase.ErrWecomInvalidState, usecase.ErrWecomForbidden,
		usecase.ErrWecomNotMember,
	} {
		if errors.Is(err, known) {
			return known.Error()
		}
	}
	return genericWecomError
}

// errorCode maps usecase errors to the fixed codes the admin login page
// translates (it never displays text taken from the URL).
func errorCode(err error) string {
	switch {
	case errors.Is(err, usecase.ErrWecomForbidden):
		return "forbidden"
	case errors.Is(err, usecase.ErrWecomNotProvisioned):
		return "not_provisioned"
	case errors.Is(err, usecase.ErrWecomNotMember):
		return "not_member"
	case errors.Is(err, usecase.ErrWecomInvalidState):
		return "expired"
	case errors.Is(err, usecase.ErrWecomAdminDisabled), errors.Is(err, usecase.ErrWecomDisabled):
		return "disabled"
	}
	return "failed"
}

func (h *ShareWecomAuthHandler) kbNonceCookie(value string, maxAge int) *http.Cookie {
	return &http.Cookie{
		Name:     wecomKBNonceCookie,
		Value:    value,
		Path:     usecase.WecomShareCallbackPath,
		MaxAge:   maxAge,
		HttpOnly: true,
		Secure:   h.secure,
		SameSite: http.SameSiteLaxMode,
	}
}

func (h *ShareWecomAuthHandler) kbTicketCookie(value string, maxAge int) *http.Cookie {
	return &http.Cookie{
		Name:     wecomKBTicketCookie,
		Value:    value,
		Path:     usecase.WecomShareTicketPath,
		MaxAge:   maxAge,
		HttpOnly: true,
		Secure:   h.secure,
		SameSite: http.SameSiteLaxMode,
	}
}

func wecomErrorPage(msg, back string) string {
	link := ""
	if back != "" {
		link = `<p><a href="` + back + `">返回登录</a></p>`
	}
	return `<!doctype html><html lang="zh-CN"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1"><title>登录失败</title></head>` +
		`<body style="font-family:sans-serif;text-align:center;padding-top:20vh"><h3>` + html.EscapeString(msg) + `</h3>` + link + `</body></html>`
}
