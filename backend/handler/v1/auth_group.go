package v1

import (
	"errors"
	"slices"
	"strconv"
	"strings"

	"github.com/labstack/echo/v4"
	"github.com/samber/lo"
	"gorm.io/gorm"

	v1 "github.com/chaitin/panda-wiki/api/auth/v1"
	"github.com/chaitin/panda-wiki/consts"
	"github.com/chaitin/panda-wiki/domain"
	"github.com/chaitin/panda-wiki/handler"
	"github.com/chaitin/panda-wiki/log"
	"github.com/chaitin/panda-wiki/middleware"
	"github.com/chaitin/panda-wiki/usecase"
)

// AuthGroupHandler serves the user groups of the visitors of a knowledge
// base on the paths the admin console's request client already uses
// (implemented here, not by the closed-source pro module). Changing groups
// needs full control of the knowledge base; reading them (to grant
// documents) needs document management, and only full control sees who the
// members are.
type AuthGroupHandler struct {
	*handler.BaseHandler
	logger  *log.Logger
	auth    middleware.AuthMiddleware
	usecase *usecase.AuthGroupUsecase
}

func NewAuthGroupHandler(e *echo.Echo, baseHandler *handler.BaseHandler, logger *log.Logger, auth middleware.AuthMiddleware, usecase *usecase.AuthGroupUsecase) *AuthGroupHandler {
	h := &AuthGroupHandler{BaseHandler: baseHandler, logger: logger.WithModule("handler.v1.auth_group"), auth: auth, usecase: usecase}
	g := e.Group("/api/pro/v1/auth/group", auth.Authorize)
	full := auth.ValidateKBUserPerm(consts.UserKBPermissionFullControl)
	doc := auth.ValidateKBUserPerm(consts.UserKBPermissionDocManage)
	// membership is changed by signed-in people only, no API token
	g.POST("/create", h.Create, full, middleware.RefuseToken, h.Idem.Once(h.createdUnchanged))
	g.PATCH("/update", h.Update, full, middleware.RefuseToken)
	g.PATCH("/move", h.Move, full, middleware.RefuseToken)
	g.DELETE("/delete", h.Delete, full, middleware.RefuseToken)
	g.GET("/list", h.List, doc)
	g.GET("/tree", h.Tree, doc)
	g.GET("/detail", h.Detail, doc)
	return h
}

// groupError answers the errors an administrator can act on.
func (h *AuthGroupHandler) groupError(c echo.Context, msg string, err error) error {
	switch {
	case errors.Is(err, gorm.ErrRecordNotFound), errors.Is(err, domain.ErrInvalidAuthGroup):
		return h.NewResponseWithError(c, "用户组不存在", nil)
	case errors.Is(err, domain.ErrAuthGroupSynced):
		return h.NewResponseWithError(c, "同步来的用户组只读：不能修改名称、成员和位置，也不能在它下面添加用户组", nil)
	case errors.Is(err, domain.ErrAuthGroupHasChildren):
		return h.NewResponseWithError(c, "请先删除或移走它的子用户组", nil)
	case errors.Is(err, domain.ErrInvalidAuthGroupParent):
		return h.NewResponseWithError(c, "上级用户组无效：必须是本知识库的用户组，且不能是它自己或它的子用户组", nil)
	case errors.Is(err, domain.ErrInvalidAuthGroupSibling):
		return h.NewResponseWithError(c, "位置无效：前后的用户组必须在同一个上级下", nil)
	case errors.Is(err, domain.ErrInvalidAuthMember):
		return h.NewResponseWithError(c, "成员无效：只能选择本知识库的成员", nil)
	case errors.Is(err, domain.ErrAuthGroupTooManyMembers):
		return h.NewResponseWithError(c, "一个用户组最多 5000 名直属成员，请拆分为子用户组", nil)
	case errors.Is(err, domain.ErrInvalidAuthGroupName):
		return h.NewResponseWithError(c, "用户组名称不能为空", nil)
	}
	return h.NewResponseWithError(c, msg, err)
}

// withMembers: the caller has full control of the knowledge base the
// middleware checked, and may see who the members are.
func (h *AuthGroupHandler) withMembers(c echo.Context, kbID string) bool {
	return h.auth.CheckKBPerm(c, kbID, consts.UserKBPermissionFullControl) == nil
}

// Create
//
//	@Summary		创建用户组
//	@Description	创建手工用户组。需要知识库完全控制权限；上级必须是本知识库的手工用户组，成员必须是本知识库的访客身份。
//	@Tags			AuthGroup
//	@Accept			json
//	@Produce		json
//	@Security		bearerAuth
//	@Param			Idempotency-Key	header		string					false	"one per submission (16 to 64 letters, digits, - or _): sent again with the same key and content, it is carried out only once, unless what it created has been changed or removed since"
//	@Param			body			body		v1.AuthGroupCreateReq	true	"group"
//	@Success		200				{object}	domain.PWResponse{data=v1.AuthGroupCreateResp}
//	@Router			/api/pro/v1/auth/group/create [post]
func (h *AuthGroupHandler) Create(c echo.Context) error {
	var req v1.AuthGroupCreateReq
	if err := c.Bind(&req); err != nil {
		return h.NewResponseWithError(c, "request body is invalid", err)
	}
	if err := c.Validate(&req); err != nil {
		return h.NewResponseWithError(c, "用户组名称为 1 到 100 个字符", err)
	}
	resp, err := h.usecase.Create(c.Request().Context(), &req)
	if err != nil {
		return h.groupError(c, "create auth group failed", err)
	}
	middleware.SetCreated(c, strconv.FormatUint(uint64(resp.ID), 10))
	return h.NewResponseWithData(c, resp)
}

// createdUnchanged: the group is there under the name and in the place asked
// for (see middleware.Unchanged).
func (h *AuthGroupHandler) createdUnchanged(c echo.Context, id string) (bool, error) {
	var req v1.AuthGroupCreateReq
	if err := c.Bind(&req); err != nil {
		return false, err
	}
	groups, err := h.usecase.List(c.Request().Context(), &v1.AuthGroupListReq{KBID: req.KBID}, false)
	if err != nil {
		return false, err
	}
	return slices.ContainsFunc(groups.List, func(g v1.AuthGroupListItem) bool {
		return strconv.FormatUint(uint64(g.ID), 10) == id && g.Name == strings.TrimSpace(req.Name) && lo.FromPtr(g.ParentID) == req.ParentID
	}), nil
}

// Update
//
//	@Summary		更新用户组
//	@Description	修改手工用户组的名称和成员。成员用 add_auth_ids / remove_auth_ids 增减（并发修改不会丢成员），或用 auth_ids 整体替换。同步来的用户组只读。需要知识库完全控制权限。
//	@Tags			AuthGroup
//	@Accept			json
//	@Produce		json
//	@Security		bearerAuth
//	@Param			body	body		v1.AuthGroupUpdateReq	true	"group"
//	@Success		200		{object}	domain.PWResponse
//	@Router			/api/pro/v1/auth/group/update [patch]
func (h *AuthGroupHandler) Update(c echo.Context) error {
	var req v1.AuthGroupUpdateReq
	if err := c.Bind(&req); err != nil {
		return h.NewResponseWithError(c, "request body is invalid", err)
	}
	if err := c.Validate(&req); err != nil {
		return h.NewResponseWithError(c, "用户组名称最多 100 个字符", err)
	}
	if err := h.usecase.Update(c.Request().Context(), &req); err != nil {
		return h.groupError(c, "update auth group failed", err)
	}
	return h.NewResponseWithData(c, nil)
}

// Move
//
//	@Summary		移动用户组
//	@Description	把手工用户组移到 parent_id 下（0 为顶层），放在 prev_id 之后或 next_id 之前。成员会获得新上级组的全部授权。不能移到自己或子用户组下，不能移到同步来的用户组下。需要知识库完全控制权限。
//	@Tags			AuthGroup
//	@Accept			json
//	@Produce		json
//	@Security		bearerAuth
//	@Param			body	body		v1.AuthGroupMoveReq	true	"move"
//	@Success		200		{object}	domain.PWResponse
//	@Router			/api/pro/v1/auth/group/move [patch]
func (h *AuthGroupHandler) Move(c echo.Context) error {
	var req v1.AuthGroupMoveReq
	if err := c.Bind(&req); err != nil {
		return h.NewResponseWithError(c, "request body is invalid", err)
	}
	if err := c.Validate(&req); err != nil {
		return h.NewResponseWithError(c, "validate request body failed", err)
	}
	if err := h.usecase.Move(c.Request().Context(), &req); err != nil {
		return h.groupError(c, "move auth group failed", err)
	}
	return h.NewResponseWithData(c, nil)
}

// Delete
//
//	@Summary		删除用户组
//	@Description	删除没有子用户组的手工用户组，同时删除它的文档授权；返回原来授权给它的文档数。需要知识库完全控制权限。
//	@Tags			AuthGroup
//	@Produce		json
//	@Security		bearerAuth
//	@Param			params	query		v1.AuthGroupDeleteReq	true	"group"
//	@Success		200		{object}	domain.PWResponse{data=v1.AuthGroupDeleteResp}
//	@Router			/api/pro/v1/auth/group/delete [delete]
func (h *AuthGroupHandler) Delete(c echo.Context) error {
	var req v1.AuthGroupDeleteReq
	if err := c.Bind(&req); err != nil {
		return h.NewResponseWithError(c, "request params is invalid", err)
	}
	if err := c.Validate(&req); err != nil {
		return h.NewResponseWithError(c, "validate request params failed", err)
	}
	resp, err := h.usecase.Delete(c.Request().Context(), req.KBID, req.ID)
	if err != nil {
		return h.groupError(c, "delete auth group failed", err)
	}
	return h.NewResponseWithData(c, resp)
}

// List
//
//	@Summary		用户组列表
//	@Description	本知识库的用户组，按树的顺序；path 为从顶层到该组的名称。需要文档管理权限；只有完全控制权限才返回成员 ID。
//	@Tags			AuthGroup
//	@Produce		json
//	@Security		bearerAuth
//	@Param			params	query		v1.AuthGroupListReq	true	"list"
//	@Success		200		{object}	domain.PWResponse{data=v1.AuthGroupListResp}
//	@Router			/api/pro/v1/auth/group/list [get]
func (h *AuthGroupHandler) List(c echo.Context) error {
	var req v1.AuthGroupListReq
	if err := c.Bind(&req); err != nil {
		return h.NewResponseWithError(c, "request params is invalid", err)
	}
	if err := c.Validate(&req); err != nil {
		return h.NewResponseWithError(c, "validate request params failed", err)
	}
	resp, err := h.usecase.List(c.Request().Context(), &req, h.withMembers(c, req.KBID))
	if err != nil {
		return h.groupError(c, "list auth groups failed", err)
	}
	return h.NewResponseWithData(c, resp)
}

// Tree
//
//	@Summary		用户组树
//	@Description	本知识库的用户组树。需要文档管理权限；只有完全控制权限才返回成员 ID。
//	@Tags			AuthGroup
//	@Produce		json
//	@Security		bearerAuth
//	@Param			params	query		v1.AuthGroupTreeReq	true	"tree"
//	@Success		200		{object}	domain.PWResponse{data=v1.AuthGroupTreeResp}
//	@Router			/api/pro/v1/auth/group/tree [get]
func (h *AuthGroupHandler) Tree(c echo.Context) error {
	var req v1.AuthGroupTreeReq
	if err := c.Bind(&req); err != nil {
		return h.NewResponseWithError(c, "request params is invalid", err)
	}
	if err := c.Validate(&req); err != nil {
		return h.NewResponseWithError(c, "validate request params failed", err)
	}
	resp, err := h.usecase.Tree(c.Request().Context(), req.KBID, h.withMembers(c, req.KBID))
	if err != nil {
		return h.groupError(c, "get auth group tree failed", err)
	}
	return h.NewResponseWithData(c, resp)
}

// Detail
//
//	@Summary		用户组详情
//	@Description	用户组、上级、子用户组和授权给它的文档数。需要文档管理权限；只有完全控制权限才返回成员详情，其他人只看到数量。
//	@Tags			AuthGroup
//	@Produce		json
//	@Security		bearerAuth
//	@Param			params	query		v1.AuthGroupDetailReq	true	"group"
//	@Success		200		{object}	domain.PWResponse{data=v1.AuthGroupDetailResp}
//	@Router			/api/pro/v1/auth/group/detail [get]
func (h *AuthGroupHandler) Detail(c echo.Context) error {
	var req v1.AuthGroupDetailReq
	if err := c.Bind(&req); err != nil {
		return h.NewResponseWithError(c, "request params is invalid", err)
	}
	if err := c.Validate(&req); err != nil {
		return h.NewResponseWithError(c, "validate request params failed", err)
	}
	resp, err := h.usecase.Detail(c.Request().Context(), req.KBID, req.ID, h.withMembers(c, req.KBID))
	if err != nil {
		return h.groupError(c, "get auth group failed", err)
	}
	return h.NewResponseWithData(c, resp)
}
