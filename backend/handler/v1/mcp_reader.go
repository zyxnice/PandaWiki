package v1

import (
	"errors"
	"net/http"

	"github.com/labstack/echo/v4"

	"github.com/chaitin/panda-wiki/consts"
	"github.com/chaitin/panda-wiki/domain"
	"github.com/chaitin/panda-wiki/handler"
	"github.com/chaitin/panda-wiki/log"
	"github.com/chaitin/panda-wiki/middleware"
	"github.com/chaitin/panda-wiki/usecase"
)

// MCPReaderHandler: whether the readers of a knowledge base may use the
// read-only MCP service, and their keys. Full control of the knowledge base,
// signed in to the console.
type MCPReaderHandler struct {
	*handler.BaseHandler
	logger  *log.Logger
	usecase *usecase.MCPReaderUsecase
	wecom   *usecase.WecomAuthUsecase
}

func NewMCPReaderHandler(e *echo.Echo, baseHandler *handler.BaseHandler, logger *log.Logger, auth middleware.AuthMiddleware, uc *usecase.MCPReaderUsecase, wecom *usecase.WecomAuthUsecase) *MCPReaderHandler {
	h := &MCPReaderHandler{BaseHandler: baseHandler, logger: logger.WithModule("handler.v1.mcp_reader"), usecase: uc, wecom: wecom}
	g := e.Group("/api/v1/mcp_reader", auth.Authorize, auth.ValidateKBUserPerm(consts.UserKBPermissionFullControl), middleware.RefuseToken)
	g.GET("/setting", h.GetSetting)
	g.PUT("/setting", h.UpdateSetting)
	g.GET("/keys", h.ListKeys)
	g.POST("/keys/revoke", h.RevokeKey)
	g.POST("/keys/revoke_all", h.RevokeAllKeys)
	return h
}

// mcpReaderErrors are refusals shown to the caller as they are.
var mcpReaderErrors = []error{domain.ErrMCPReaderKBNotFound, domain.ErrMCPReaderServiceOff, domain.ErrMCPReaderNeedsWecom, domain.ErrMCPReaderKeyNotFound}

func (h *MCPReaderHandler) fail(c echo.Context, msg string, err error) error {
	for _, known := range mcpReaderErrors {
		if errors.Is(err, known) {
			return h.NewResponseWithError(c, known.Error(), nil)
		}
	}
	return h.NewResponseWithError(c, msg, err)
}

// bind reads and checks the request; false when it was answered.
func (h *MCPReaderHandler) bind(c echo.Context, req any) (bool, error) {
	if err := c.Bind(req); err != nil {
		return false, h.NewResponseWithError(c, "request params is invalid", err)
	}
	if err := c.Validate(req); err != nil {
		return false, h.NewResponseWithError(c, "validate request failed", err)
	}
	return true, nil
}

// GetSetting
//
//	@Summary		读者只读 MCP 的开关
//	@Description	这个知识库是否允许读者领取和使用只读 MCP 密钥（默认关闭），以及打开的前提：部署总开关（service_enabled）和企业微信登录（wecom_login）。需要登录后台并有完全控制权限，不接受 API Token。
//	@Tags			mcp_reader
//	@Produce		json
//	@Security		bearerAuth
//	@Param			kb_id	query		string	true	"知识库 ID"
//	@Success		200		{object}	domain.PWResponse{data=domain.MCPReaderSettingResp}
//	@Router			/api/v1/mcp_reader/setting [get]
func (h *MCPReaderHandler) GetSetting(c echo.Context) error {
	var req domain.MCPReaderSettingReq
	if ok, err := h.bind(c, &req); !ok {
		return err
	}
	resp, err := h.usecase.Setting(c.Request().Context(), req.KBID)
	if err != nil {
		return h.fail(c, "获取设置失败", err)
	}
	return h.NewResponseWithData(c, resp)
}

// UpdateSetting
//
//	@Summary		打开或关闭读者只读 MCP
//	@Description	关闭后，全部读者密钥从下一次请求起不能使用，但不会删除，重新打开后未过期的可以继续用。只有开启了企业微信登录的知识库可以打开；只读维护期间只能关闭。需要登录后台并有完全控制权限，不接受 API Token。
//	@Tags			mcp_reader
//	@Accept			json
//	@Produce		json
//	@Security		bearerAuth
//	@Param			body	body		domain.UpdateMCPReaderSettingReq	true	"开关"
//	@Success		200		{object}	domain.PWResponse
//	@Router			/api/v1/mcp_reader/setting [put]
func (h *MCPReaderHandler) UpdateSetting(c echo.Context) error {
	var req domain.UpdateMCPReaderSettingReq
	if ok, err := h.bind(c, &req); !ok {
		return err
	}
	if *req.Enabled && middleware.ReadOnlyMode() {
		return c.JSON(http.StatusServiceUnavailable, domain.PWResponse{Message: "系统维护中，暂时只能关闭，不能打开"})
	}
	if err := h.usecase.SetEnabled(c.Request().Context(), req.KBID, *req.Enabled, callerID(c)); err != nil {
		return h.fail(c, "保存设置失败", err)
	}
	return h.NewResponseWithData(c, nil)
}

// ListKeys
//
//	@Summary		读者的只读 MCP 密钥列表
//	@Description	这个知识库全部读者的只读 MCP 密钥，有效的在前，再按创建时间从新到旧；不返回密钥本身。active 是未吊销且未过期的数量。member_inactive 表示上次检查时这位成员已离职、停用或不在允许范围内，没有检查过时为 false。需要登录后台并有完全控制权限，不接受 API Token。
//	@Tags			mcp_reader
//	@Produce		json
//	@Security		bearerAuth
//	@Param			kb_id		query		string	true	"知识库 ID"
//	@Param			page		query		int		true	"第几页，从 1 开始"
//	@Param			per_page	query		int		true	"每页几条"
//	@Success		200			{object}	domain.PWResponse{data=domain.MCPReaderKBKeysResp}
//	@Router			/api/v1/mcp_reader/keys [get]
func (h *MCPReaderHandler) ListKeys(c echo.Context) error {
	var req domain.MCPReaderKBKeysReq
	if ok, err := h.bind(c, &req); !ok {
		return err
	}
	resp, err := h.usecase.ListKB(c.Request().Context(), req.KBID, req.Pager)
	if err != nil {
		return h.fail(c, "获取密钥失败", err)
	}
	for _, k := range resp.Data {
		k.MemberInactive = k.Status == domain.MCPTokenStatusActive && h.wecom.MemberKnownInactive(k.WecomUserID)
	}
	return h.NewResponseWithData(c, resp)
}

// RevokeKey
//
//	@Summary		吊销一把读者只读 MCP 密钥
//	@Description	下一次请求起失效，不能恢复。重复吊销也返回成功。需要登录后台并有完全控制权限，不接受 API Token。
//	@Tags			mcp_reader
//	@Accept			json
//	@Produce		json
//	@Security		bearerAuth
//	@Param			body	body		domain.MCPReaderKBRevokeReq	true	"密钥"
//	@Success		200		{object}	domain.PWResponse
//	@Router			/api/v1/mcp_reader/keys/revoke [post]
func (h *MCPReaderHandler) RevokeKey(c echo.Context) error {
	var req domain.MCPReaderKBRevokeReq
	if ok, err := h.bind(c, &req); !ok {
		return err
	}
	if err := h.usecase.RevokeInKB(c.Request().Context(), req.KBID, req.ID, callerID(c)); err != nil {
		return h.fail(c, "吊销密钥失败", err)
	}
	return h.NewResponseWithData(c, nil)
}

// RevokeAllKeys
//
//	@Summary		吊销全部读者只读 MCP 密钥
//	@Description	吊销这个知识库全部读者的密钥，下一次请求起失效，不能恢复。需要登录后台并有完全控制权限，不接受 API Token。
//	@Tags			mcp_reader
//	@Accept			json
//	@Produce		json
//	@Security		bearerAuth
//	@Param			body	body		domain.MCPReaderKBRevokeAllReq	true	"知识库"
//	@Success		200		{object}	domain.PWResponse
//	@Router			/api/v1/mcp_reader/keys/revoke_all [post]
func (h *MCPReaderHandler) RevokeAllKeys(c echo.Context) error {
	var req domain.MCPReaderKBRevokeAllReq
	if ok, err := h.bind(c, &req); !ok {
		return err
	}
	if err := h.usecase.RevokeAll(c.Request().Context(), req.KBID, callerID(c)); err != nil {
		return h.fail(c, "吊销密钥失败", err)
	}
	return h.NewResponseWithData(c, nil)
}
