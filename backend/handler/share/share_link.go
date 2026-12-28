package share

import (
	"net/http"
	"strconv"

	"github.com/labstack/echo/v4"

	"github.com/chaitin/panda-wiki/domain"
	"github.com/chaitin/panda-wiki/handler"
	"github.com/chaitin/panda-wiki/log"
	"github.com/chaitin/panda-wiki/usecase"
)

// ShareLinkHandler serves outside visitors of external share links
// (docs/adr/ADR-0002-external-share-links.md). It does not use the front-end
// login of the knowledge base: the link itself, and for a link with a
// password its own session cookie, are checked on every request by
// usecase.ShareLinkUsecase. The token comes in the X-Share-Token header, never
// in the address (the request log records addresses).
type ShareLinkHandler struct {
	*handler.BaseHandler
	logger  *log.Logger
	usecase *usecase.ShareLinkUsecase
}

func NewShareLinkHandler(e *echo.Echo, baseHandler *handler.BaseHandler, logger *log.Logger, uc *usecase.ShareLinkUsecase) *ShareLinkHandler {
	h := &ShareLinkHandler{BaseHandler: baseHandler, logger: logger.WithModule("handler.share.share_link"), usecase: uc}
	g := e.Group("/share/v1/link", noStore)
	g.POST("/open", h.Open)
	g.POST("/verify", h.Verify)
	g.GET("/node", h.Node)
	return h
}

// noStore keeps answers out of every cache and search engine.
func noStore(next echo.HandlerFunc) echo.HandlerFunc {
	return func(c echo.Context) error {
		c.Response().Header().Set(echo.HeaderCacheControl, "no-store")
		c.Response().Header().Set("X-Robots-Tag", "noindex, nofollow")
		return next(c)
	}
}

func (h *ShareLinkHandler) request(c echo.Context) usecase.ShareLinkRequest {
	return usecase.ShareLinkRequest{
		KBID:  c.Request().Header.Get("X-KB-ID"),
		Token: c.Request().Header.Get(domain.HeaderShareToken),
		Cookie: func(name string) string {
			if ck, err := c.Cookie(name); err == nil {
				return ck.Value
			}
			return ""
		},
		IP:        c.RealIP(),
		UserAgent: c.Request().UserAgent(),
	}
}

func (h *ShareLinkHandler) setSession(c echo.Context, g *usecase.ShareLinkGrant) {
	if g == nil || g.Value == "" {
		return
	}
	c.SetCookie(&http.Cookie{
		Name: g.Name, Value: g.Value, Path: "/", MaxAge: g.MaxAge,
		HttpOnly: true, SameSite: http.SameSiteLaxMode, Secure: c.Scheme() == "https",
	})
}

// viewing remembers the link this browser views now (an id, not a
// secret): its pictures and attachments are checked against its session
// first (usecase.FileSessions), however many links were opened before.
func (h *ShareLinkHandler) viewing(c echo.Context, linkID string) {
	if linkID == "" {
		return
	}
	if ck, err := c.Cookie(domain.ShareLinkViewingCookie); err == nil && ck.Value == linkID {
		return
	}
	c.SetCookie(&http.Cookie{
		Name: domain.ShareLinkViewingCookie, Value: linkID, Path: "/",
		HttpOnly: true, SameSite: http.SameSiteLaxMode, Secure: c.Scheme() == "https",
	})
}

func (h *ShareLinkHandler) failed(c echo.Context, msg string, err error) error {
	// never the token: only that a share link request failed
	h.logger.Error(msg, log.Error(err))
	return c.JSON(http.StatusServiceUnavailable, domain.PWResponse{Message: "暂时无法打开，请稍后再试"})
}

// Open
//
//	@Summary		打开对外分享链接
//	@Description	外部人员打开分享链接：需要密码时只返回 need_password，不返回任何内容；否则返回分享的目录或文档和它下面对外可见的目录树。匿名链接同时设置会话 cookie（用于图片和附件）。链接不可用时 success 为 false，code 见 docs/share-links.md。不需要知识库前台登录。
//	@Tags			share_link
//	@Produce		json
//	@Param			X-KB-ID			header		string	true	"知识库 ID（由前台代理写入）"
//	@Param			X-Share-Token	header		string	true	"链接标识"
//	@Success		200				{object}	domain.PWResponse{data=domain.ShareLinkOpenResp}
//	@Router			/share/v1/link/open [post]
func (h *ShareLinkHandler) Open(c echo.Context) error {
	resp, g, code, err := h.usecase.Open(c.Request().Context(), h.request(c))
	if err != nil {
		return h.failed(c, "open share link failed", err)
	}
	if code != nil {
		return h.NewResponseWithErrCode(c, *code)
	}
	h.setSession(c, g)
	h.viewing(c, resp.LinkID)
	return h.NewResponseWithData(c, resp)
}

// Verify
//
//	@Summary		提交对外分享链接的查看密码
//	@Description	密码正确时设置这条链接的会话 cookie（24 小时，链接先到期则随链接到期），之后再调用 open。同一来源地址 15 分钟内输错 5 次，或这条链接 1 小时内共输错 30 次后，在时间窗内一律返回 code 42960，响应头 Retry-After 是秒数。不需要知识库前台登录。
//	@Tags			share_link
//	@Accept			json
//	@Produce		json
//	@Param			X-KB-ID			header		string						true	"知识库 ID（由前台代理写入）"
//	@Param			X-Share-Token	header		string						true	"链接标识"
//	@Param			body			body		domain.ShareLinkVerifyReq	true	"密码"
//	@Success		200				{object}	domain.PWResponse
//	@Router			/share/v1/link/verify [post]
func (h *ShareLinkHandler) Verify(c echo.Context) error {
	var req domain.ShareLinkVerifyReq
	if err := c.Bind(&req); err != nil {
		return h.NewResponseWithErrCode(c, domain.ErrCodeShareLinkWrongPassword)
	}
	g, code, retryAfter, err := h.usecase.Verify(c.Request().Context(), h.request(c), req.Password)
	if err != nil {
		return h.failed(c, "verify share link password failed", err)
	}
	if code != nil {
		if retryAfter > 0 {
			secs := int(retryAfter.Seconds())
			c.Response().Header().Set("Retry-After", strconv.Itoa(secs))
			resp := *code
			resp.Message = "密码输错次数过多，请 " + strconv.Itoa((secs+59)/60) + " 分钟后再试"
			return c.JSON(http.StatusTooManyRequests, resp)
		}
		return h.NewResponseWithErrCode(c, *code)
	}
	h.setSession(c, g)
	return h.NewResponseWithData(c, nil)
}

// Node
//
//	@Summary		对外分享链接里的一篇文档或一个目录
//	@Description	分享范围内一篇文档的已发布版本（content_type 为 md 时 content 是 Markdown，否则是 HTML），或一个目录和它下面对外可见的内容。范围外、别的知识库、不存在的一律返回 code 40464。不返回作者、发布人等成员信息。需要密码的链接要带 verify 设置的会话 cookie。
//	@Tags			share_link
//	@Produce		json
//	@Param			X-KB-ID			header		string	true	"知识库 ID（由前台代理写入）"
//	@Param			X-Share-Token	header		string	true	"链接标识"
//	@Param			id				query		string	true	"文档或目录 ID"
//	@Success		200				{object}	domain.PWResponse{data=domain.ShareLinkNodeResp}
//	@Router			/share/v1/link/node [get]
func (h *ShareLinkHandler) Node(c echo.Context) error {
	id := c.QueryParam("id")
	if id == "" {
		return h.NewResponseWithErrCode(c, domain.ErrCodeShareLinkOutOfScope)
	}
	resp, code, err := h.usecase.Node(c.Request().Context(), h.request(c), id)
	if err != nil {
		return h.failed(c, "read share link node failed", err)
	}
	if code != nil {
		return h.NewResponseWithErrCode(c, *code)
	}
	h.viewing(c, resp.LinkID)
	return h.NewResponseWithData(c, resp)
}
