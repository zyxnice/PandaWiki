package v1

import (
	"errors"
	"net/http"
	"strings"

	"github.com/labstack/echo/v4"
	"gorm.io/gorm"

	"github.com/chaitin/panda-wiki/consts"
	"github.com/chaitin/panda-wiki/domain"
	"github.com/chaitin/panda-wiki/handler"
	"github.com/chaitin/panda-wiki/log"
	"github.com/chaitin/panda-wiki/middleware"
	"github.com/chaitin/panda-wiki/usecase"
)

// fileSessionCookie is the attachment cookie of the admin console: image
// requests of the browser cannot carry the bearer token. It is only sent to
// /static-file/, lives for usecase.FileSessionTTL and is renewed by the open
// console.
const fileSessionCookie = "pw_file_session"

type FileAccessHandler struct {
	*handler.BaseHandler
	logger  *log.Logger
	auth    middleware.AuthMiddleware
	usecase *usecase.FileAccessUsecase
}

func NewFileAccessHandler(e *echo.Echo, baseHandler *handler.BaseHandler, logger *log.Logger, auth middleware.AuthMiddleware, usecase *usecase.FileAccessUsecase) *FileAccessHandler {
	h := &FileAccessHandler{
		BaseHandler: baseHandler,
		logger:      logger.WithModule("handler.v1.file_access"),
		auth:        auth,
		usecase:     usecase,
	}
	group := e.Group("/api/v1/file", h.auth.Authorize)
	group.GET("/access", h.GetFileAccess, h.auth.ValidateKBUserPerm(consts.UserKBPermissionDocManage))
	group.PUT("/access", h.UpdateFileAccess, h.auth.ValidateKBUserPerm(consts.UserKBPermissionFullControl))
	// a login, not an API token, opens files in a browser
	group.POST("/session", h.OpenFileSession, middleware.RefuseToken)
	group.DELETE("/session", h.CloseFileSession, middleware.RefuseToken)
	return h
}

// GetFileAccess
//
//	@Summary		附件访问控制设置
//	@Description	知识库附件（/static-file/）的访问控制模式、历史内容补录进度，以及近 7 天被拦截（强制）或本来会被拦截（观察）的次数和原因。需要文档管理权限。
//	@Tags			file
//	@Produce		json
//	@Security		bearerAuth
//	@Param			kb_id	query		string	true	"知识库 ID"
//	@Param			brief	query		bool	false	"只要模式和补录进度，不统计 denied 和 unusable（返回空列表）"
//	@Success		200		{object}	domain.PWResponse{data=domain.FileAccessResp}
//	@Router			/api/v1/file/access [get]
func (h *FileAccessHandler) GetFileAccess(c echo.Context) error {
	var req domain.FileAccessReq
	if err := c.Bind(&req); err != nil {
		return h.NewResponseWithError(c, "request params is invalid", err)
	}
	if err := c.Validate(&req); err != nil {
		return h.NewResponseWithError(c, "validate request failed", err)
	}
	resp, err := h.usecase.GetSetting(c.Request().Context(), req.KBID, req.Brief)
	if err != nil {
		return h.NewResponseWithError(c, "获取附件访问控制设置失败", err)
	}
	return h.NewResponseWithData(c, resp)
}

// UpdateFileAccess
//
//	@Summary		切换附件访问控制模式
//	@Description	off 关闭（有链接即可打开），observe 观察（照常放行，只统计本来会被拦截的次数和原因），enforce 强制（只有能打开引用文档的人才能打开附件）。立即生效，可随时切回。历史内容补录完成前不能切到 enforce；附件不经本服务转发时只能是 off。需要完全控制权限。
//	@Tags			file
//	@Accept			json
//	@Produce		json
//	@Security		bearerAuth
//	@Param			body	body		domain.UpdateFileAccessReq	true	"模式"
//	@Success		200		{object}	domain.PWResponse
//	@Router			/api/v1/file/access [put]
func (h *FileAccessHandler) UpdateFileAccess(c echo.Context) error {
	var req domain.UpdateFileAccessReq
	if err := c.Bind(&req); err != nil {
		return h.NewResponseWithError(c, "request body is invalid", err)
	}
	if err := c.Validate(&req); err != nil {
		return h.NewResponseWithError(c, "validate request failed", err)
	}
	ctx := c.Request().Context()
	userID := ""
	if info := domain.GetAuthInfoFromCtx(ctx); info != nil {
		userID = info.UserId
	}
	err := h.usecase.SetMode(ctx, req.KBID, req.Mode, userID)
	switch {
	case errors.Is(err, usecase.ErrFileBackfillPending):
		return h.NewResponseWithError(c, "历史内容的附件还没有补录完成，暂时不能切换到强制模式", nil)
	case errors.Is(err, usecase.ErrFileAccessUnsupported):
		return h.NewResponseWithError(c, "当前部署的附件不经过 API 服务，不支持附件访问控制", nil)
	case errors.Is(err, gorm.ErrRecordNotFound):
		return h.NewResponseWithError(c, "知识库不存在", nil)
	case err != nil:
		return h.NewResponseWithError(c, "切换附件访问控制模式失败", err)
	}
	return h.NewResponseWithData(c, nil)
}

func bearerToken(c echo.Context) string {
	token, _ := strings.CutPrefix(c.Request().Header.Get(echo.HeaderAuthorization), "Bearer ")
	return token
}

func setFileSessionCookie(c echo.Context, value string, maxAge int) {
	c.SetCookie(&http.Cookie{
		Name:     fileSessionCookie,
		Value:    value,
		Path:     "/" + domain.Bucket + "/",
		MaxAge:   maxAge,
		HttpOnly: true,
		Secure:   true,
		SameSite: http.SameSiteStrictMode,
	})
}

// OpenFileSession
//
//	@Summary		签发附件 cookie
//	@Description	后台页面里的图片请求带不了请求头里的令牌：签发只用于 /static-file/ 的短时 cookie（HttpOnly、Secure、SameSite=Strict，10 分钟）。后台打开期间定时调用续期，同一次登录得到同一个 cookie。不接受 API Token。
//	@Tags			file
//	@Produce		json
//	@Security		bearerAuth
//	@Success		200	{object}	domain.PWResponse
//	@Router			/api/v1/file/session [post]
func (h *FileAccessHandler) OpenFileSession(c echo.Context) error {
	ctx := c.Request().Context()
	token, err := h.usecase.OpenConsoleSession(ctx, bearerToken(c), domain.GetAuthInfoFromCtx(ctx).UserId)
	if err != nil {
		return h.NewResponseWithError(c, "签发附件 cookie 失败", err)
	}
	setFileSessionCookie(c, token, int(usecase.FileSessionTTL.Seconds()))
	return h.NewResponseWithData(c, nil)
}

// CloseFileSession
//
//	@Summary		作废附件 cookie
//	@Description	退出登录时调用：本次登录的附件 cookie 立即失效。
//	@Tags			file
//	@Produce		json
//	@Security		bearerAuth
//	@Success		200	{object}	domain.PWResponse
//	@Router			/api/v1/file/session [delete]
func (h *FileAccessHandler) CloseFileSession(c echo.Context) error {
	setFileSessionCookie(c, "", -1)
	if err := h.usecase.CloseConsoleSession(c.Request().Context(), bearerToken(c)); err != nil {
		return h.NewResponseWithError(c, "作废附件 cookie 失败", err)
	}
	return h.NewResponseWithData(c, nil)
}
