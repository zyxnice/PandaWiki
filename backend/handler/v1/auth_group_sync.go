package v1

import (
	"errors"
	"net/http"

	"github.com/labstack/echo/v4"
	"gorm.io/gorm"

	v1 "github.com/chaitin/panda-wiki/api/auth/v1"
	"github.com/chaitin/panda-wiki/consts"
	"github.com/chaitin/panda-wiki/domain"
	"github.com/chaitin/panda-wiki/handler"
	"github.com/chaitin/panda-wiki/log"
	"github.com/chaitin/panda-wiki/middleware"
	"github.com/chaitin/panda-wiki/usecase"
)

// AuthGroupSyncHandler serves the synchronization of the WeCom departments
// into the user groups of a knowledge base, on the path the admin console's
// request client already uses (implemented here, not by the closed-source
// pro module). All of it needs full control of the knowledge base, and
// changing the groups a signed-in person, no API token (as for groups made
// by hand, auth_group.go). Only names and counts are returned, no mobile,
// email or position.
type AuthGroupSyncHandler struct {
	*handler.BaseHandler
	logger  *log.Logger
	usecase *usecase.WecomDeptSyncUsecase
}

func NewAuthGroupSyncHandler(e *echo.Echo, baseHandler *handler.BaseHandler, logger *log.Logger, auth middleware.AuthMiddleware, usecase *usecase.WecomDeptSyncUsecase) *AuthGroupSyncHandler {
	h := &AuthGroupSyncHandler{BaseHandler: baseHandler, logger: logger.WithModule("handler.v1.auth_group_sync"), usecase: usecase}
	g := e.Group("/api/pro/v1/auth/group/sync", auth.Authorize, auth.ValidateKBUserPerm(consts.UserKBPermissionFullControl))
	g.POST("", h.Sync, middleware.RefuseToken)
	g.GET("/status", h.Status)
	g.PATCH("/setting", h.Setting, middleware.RefuseToken)
	return h
}

// syncError answers the errors an administrator can act on.
func (h *AuthGroupSyncHandler) syncError(c echo.Context, msg string, err error) error {
	switch {
	case errors.Is(err, usecase.ErrWecomDeptSyncTooOften):
		return c.JSON(http.StatusTooManyRequests, domain.PWResponse{Success: false, Message: err.Error()})
	case errors.Is(err, domain.ErrWecomDeptSyncOff):
		return h.NewResponseWithError(c, "请先开启企业微信部门同步", nil)
	case errors.Is(err, usecase.ErrWecomNotEnabledForKB):
		return h.NewResponseWithError(c, "请先为这个知识库开启企业微信登录", nil)
	case errors.Is(err, usecase.ErrWecomDeptSyncRunning), errors.Is(err, usecase.ErrWecomDeptSyncUnavailable), errors.Is(err, usecase.ErrWecomDeptSyncConfirm):
		return h.NewResponseWithError(c, err.Error(), nil)
	case errors.Is(err, gorm.ErrRecordNotFound):
		return h.NewResponseWithError(c, "知识库不存在", nil)
	}
	return h.NewResponseWithError(c, msg, err)
}

// Sync
//
//	@Summary		手动同步企业微信部门
//	@Description	按企业微信部门更新本知识库的同步用户组，后台执行，结果用 status 接口查询。需要知识库完全控制权限，并已开启同步。每个知识库两分钟一次（超出返回 429）；正在同步时拒绝。上次的部门或成员有 30% 以上这次不见了时不写入，差异见 status 的 pending，确认后带上 pending.token 作为 confirm 再调用一次；confirm 和 pending.token 不一致时拒绝，不会同步。需要登录后台，不能使用 API Token 调用。
//	@Tags			AuthGroup
//	@Accept			json
//	@Produce		json
//	@Security		bearerAuth
//	@Param			body	body		v1.AuthGroupSyncReq	true	"sync"
//	@Success		200		{object}	domain.PWResponse
//	@Failure		429		{object}	domain.PWResponse	"synchronized a moment ago"
//	@Router			/api/pro/v1/auth/group/sync [post]
func (h *AuthGroupSyncHandler) Sync(c echo.Context) error {
	var req v1.AuthGroupSyncReq
	if err := c.Bind(&req); err != nil {
		return h.NewResponseWithError(c, "request body is invalid", err)
	}
	if err := c.Validate(&req); err != nil {
		return h.NewResponseWithError(c, "只支持同步企业微信部门", err)
	}
	if err := h.usecase.Sync(c.Request().Context(), req.KBID, req.Confirm); err != nil {
		return h.syncError(c, "同步失败，请稍后再试", err)
	}
	return h.NewResponseWithData(c, nil)
}

// Status
//
//	@Summary		企业微信部门同步状态
//	@Description	本知识库的部门同步开关、最近一次同步的结果和增减数量（或正在排队、同步中）、没有执行的原因，以及等待确认的差异。需要知识库完全控制权限。
//	@Tags			AuthGroup
//	@Accept			json
//	@Produce		json
//	@Security		bearerAuth
//	@Param			param	query		v1.AuthGroupSyncStatusReq	true	"kb"
//	@Success		200		{object}	domain.PWResponse{data=v1.AuthGroupSyncStatusResp}
//	@Router			/api/pro/v1/auth/group/sync/status [get]
func (h *AuthGroupSyncHandler) Status(c echo.Context) error {
	var req v1.AuthGroupSyncStatusReq
	if err := c.Bind(&req); err != nil {
		return h.NewResponseWithError(c, "request params is invalid", err)
	}
	if err := c.Validate(&req); err != nil {
		return h.NewResponseWithError(c, "validate request params failed", err)
	}
	resp, err := h.usecase.Status(c.Request().Context(), req.KBID)
	if err != nil {
		return h.syncError(c, "读取同步状态失败", err)
	}
	return h.NewResponseWithData(c, resp)
}

// Setting
//
//	@Summary		开关企业微信部门同步
//	@Description	默认关闭。开启后马上同步一次（有其他知识库正在同步时排队，status 为 queued，轮到后自动开始），之后每小时一次；已经开启时再开启不会触发同步。关闭会清空所有同步用户组的成员并标记停用，文档授权保留；再次开启后按部门恢复。需要登录后台并有知识库完全控制权限，不能使用 API Token 调用。
//	@Tags			AuthGroup
//	@Accept			json
//	@Produce		json
//	@Security		bearerAuth
//	@Param			body	body		v1.AuthGroupSyncSettingReq	true	"setting"
//	@Success		200		{object}	domain.PWResponse
//	@Router			/api/pro/v1/auth/group/sync/setting [patch]
func (h *AuthGroupSyncHandler) Setting(c echo.Context) error {
	var req v1.AuthGroupSyncSettingReq
	if err := c.Bind(&req); err != nil {
		return h.NewResponseWithError(c, "request body is invalid", err)
	}
	if err := c.Validate(&req); err != nil {
		return h.NewResponseWithError(c, "validate request body failed", err)
	}
	by := ""
	if a := domain.GetAuthInfoFromCtx(c.Request().Context()); a != nil {
		by = a.UserId
	}
	if err := h.usecase.SetEnabled(c.Request().Context(), req.KBID, *req.Enabled, by); err != nil {
		return h.syncError(c, "保存同步开关失败", err)
	}
	return h.NewResponseWithData(c, nil)
}
