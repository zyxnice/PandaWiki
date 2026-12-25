package share

import (
	"errors"
	"mime"
	"net/http"
	"net/url"
	"slices"
	"strings"

	"github.com/labstack/echo-contrib/session"
	"github.com/labstack/echo/v4"

	"github.com/chaitin/panda-wiki/domain"
	"github.com/chaitin/panda-wiki/handler"
	"github.com/chaitin/panda-wiki/log"
	"github.com/chaitin/panda-wiki/middleware"
	"github.com/chaitin/panda-wiki/usecase"
)

// ShareMCPReaderHandler: a reader signed in with WeCom manages their own keys
// for the read-only MCP service.
type ShareMCPReaderHandler struct {
	*handler.BaseHandler
	logger   *log.Logger
	usecase  *usecase.MCPReaderUsecase
	readOnly bool
}

func NewShareMCPReaderHandler(e *echo.Echo, baseHandler *handler.BaseHandler, logger *log.Logger, uc *usecase.MCPReaderUsecase) *ShareMCPReaderHandler {
	h := &ShareMCPReaderHandler{BaseHandler: baseHandler, logger: logger.WithModule("handler.share.mcp_reader"), usecase: uc, readOnly: middleware.ReadOnlyMode()}
	g := e.Group("/share/v1/mcp/key", h.ShareAuthMiddleware.Authorize)
	g.GET("", h.List)
	g.POST("", h.Create, sameSiteJSON, h.Idem.Once(h.createdUnchanged))
	g.POST("/revoke", h.Revoke, sameSiteJSON)
	return h
}

// sameSiteJSON admits only JSON sent by a page of the site itself: other sites
// below the same domain get the login cookie as well.
func sameSiteJSON(next echo.HandlerFunc) echo.HandlerFunc {
	return func(c echo.Context) error {
		r := c.Request()
		if ct, _, _ := mime.ParseMediaType(r.Header.Get(echo.HeaderContentType)); ct != echo.MIMEApplicationJSON {
			return c.JSON(http.StatusUnsupportedMediaType, domain.PWResponse{Message: "请求格式不正确"})
		}
		if origin := r.Header.Get(echo.HeaderOrigin); origin != "" {
			if u, err := url.Parse(origin); err != nil || !strings.EqualFold(u.Host, requestHost(r)) {
				return c.JSON(http.StatusForbidden, domain.PWResponse{Message: "请在知识库页面里操作"})
			}
		}
		return next(c)
	}
}

// mcpReader is who the login session of the request belongs to. The WeCom
// userid comes from the session as well: the id alone may have been handed out
// again since. Without a WeCom login it matches nobody.
func mcpReader(c echo.Context) domain.MCPReader {
	r := domain.MCPReader{KBID: c.Request().Header.Get("X-KB-ID"), AuthID: domain.GetAuthID(c)}
	if sess, err := session.Get(domain.SessionName, c); err == nil {
		r.WecomUserID, _ = sess.Values[domain.SessionWecomUserIDKey].(string)
	}
	return r
}

// mcpReaderErrors are refusals shown to the reader as they are.
var mcpReaderErrors = []error{domain.ErrMCPReaderOff, domain.ErrMCPReaderNotSignedIn, domain.ErrMCPReaderKeyLimit,
	domain.ErrMCPReaderKeyNotFound, domain.ErrMCPReaderKeyName, domain.ErrMCPReaderKeyDays}

func (h *ShareMCPReaderHandler) fail(c echo.Context, msg string, err error) error {
	for _, known := range mcpReaderErrors {
		if errors.Is(err, known) {
			return h.NewResponseWithError(c, known.Error(), nil)
		}
	}
	return h.NewResponseWithError(c, msg, err)
}

// List
//
//	@Summary		我的只读 MCP 密钥
//	@Description	当前登录的读者在这个知识库的只读 MCP 密钥，有效的在前，最多 50 把，不返回密钥本身。enabled 为 false 时不能新建和使用，已有的仍可吊销。host_served 为 false 时，当前域名的 /mcp 不接受密钥，要用知识库设置里的网址。
//	@Tags			ShareMCP
//	@Produce		json
//	@Param			X-KB-ID	header		string	true	"kb id"
//	@Success		200		{object}	domain.PWResponse{data=domain.MCPReaderKeysResp}
//	@Router			/share/v1/mcp/key [get]
func (h *ShareMCPReaderHandler) List(c echo.Context) error {
	resp, err := h.usecase.Keys(c.Request().Context(), mcpReader(c), requestHost(c.Request()))
	if err != nil {
		return h.fail(c, "获取密钥失败", err)
	}
	return h.NewResponseWithData(c, resp)
}

// Create
//
//	@Summary		新建只读 MCP 密钥
//	@Description	给当前用企业微信登录的读者新建一把只读 MCP 密钥，只对这个知识库有效。完整密钥只在这次响应里返回，之后不能再查看。每人每个知识库最多同时 3 把有效密钥。知识库没有开启时拒绝。
//	@Tags			ShareMCP
//	@Accept			json
//	@Produce		json
//	@Param			X-KB-ID			header		string							true	"kb id"
//	@Param			Idempotency-Key	header		string							false	"16 到 64 位字母、数字、_ 或 -：1 小时内用同一个值再次提交相同内容，返回第一次的结果，不会重复新建，见 docs/adr/ADR-0001-idempotency-key.md"
//	@Param			body			body		domain.MCPReaderKeyCreateReq	true	"key"
//	@Success		200				{object}	domain.PWResponse{data=domain.MCPReaderKeyCreateResp}
//	@Router			/share/v1/mcp/key [post]
func (h *ShareMCPReaderHandler) Create(c echo.Context) error {
	if h.readOnly {
		return c.JSON(http.StatusServiceUnavailable, domain.PWResponse{Message: "系统维护中，暂时不能新建密钥，已有的密钥可以继续使用"})
	}
	var req domain.MCPReaderKeyCreateReq
	if err := c.Bind(&req); err != nil {
		return h.NewResponseWithError(c, "request body is invalid", err)
	}
	resp, err := h.usecase.Create(c.Request().Context(), mcpReader(c), &req)
	if err != nil {
		middleware.DoNotRemember(c) // the switch, or a key revoked meanwhile
		return h.fail(c, "新建密钥失败", err)
	}
	middleware.SetCreated(c, resp.ID)
	return h.NewResponseWithData(c, resp)
}

// createdUnchanged: the key is not revoked and could be created now (see
// middleware.Unchanged).
func (h *ShareMCPReaderHandler) createdUnchanged(c echo.Context, id string) (bool, error) {
	resp, err := h.usecase.Keys(c.Request().Context(), mcpReader(c), requestHost(c.Request()))
	if err != nil {
		return false, err
	}
	return resp.Enabled && slices.ContainsFunc(resp.Keys, func(t *domain.MCPReaderTokenItem) bool {
		return t.ID == id && t.RevokedAt == nil
	}), nil
}

// Revoke
//
//	@Summary		吊销我的只读 MCP 密钥
//	@Description	吊销当前读者自己的一把密钥，下一次请求起失效，不能恢复。重复吊销也返回成功。
//	@Tags			ShareMCP
//	@Accept			json
//	@Produce		json
//	@Param			X-KB-ID	header		string							true	"kb id"
//	@Param			body	body		domain.MCPReaderKeyRevokeReq	true	"key"
//	@Success		200		{object}	domain.PWResponse
//	@Router			/share/v1/mcp/key/revoke [post]
func (h *ShareMCPReaderHandler) Revoke(c echo.Context) error {
	var req domain.MCPReaderKeyRevokeReq
	if err := c.Bind(&req); err != nil {
		return h.NewResponseWithError(c, "request body is invalid", err)
	}
	if err := c.Validate(&req); err != nil {
		return h.NewResponseWithError(c, "validate request failed", err)
	}
	if err := h.usecase.Revoke(c.Request().Context(), mcpReader(c), req.ID); err != nil {
		return h.fail(c, "吊销密钥失败", err)
	}
	return h.NewResponseWithData(c, nil)
}
