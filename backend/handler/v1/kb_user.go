package v1

import (
	"errors"
	"slices"

	"github.com/labstack/echo/v4"

	v1 "github.com/chaitin/panda-wiki/api/kb/v1"
	"github.com/chaitin/panda-wiki/consts"
	"github.com/chaitin/panda-wiki/domain"
	"github.com/chaitin/panda-wiki/middleware"
)

// KBUserList
//
//	@Summary		KBUserList
//	@Description	KBUserList
//	@Tags			knowledge_base
//	@Accept			json
//	@Produce		json
//	@Security		bearerAuth
//	@Param			kb_id	query		string	true	"Knowledge Base ID"
//	@Success		200		{object}	domain.PWResponse{data=[]v1.KBUserListItemResp}
//	@Router			/api/v1/knowledge_base/user/list [get]
func (h *KnowledgeBaseHandler) KBUserList(c echo.Context) error {
	var req v1.KBUserListReq
	if err := c.Bind(&req); err != nil {
		return h.NewResponseWithError(c, "request params is invalid", err)
	}
	if err := c.Validate(req); err != nil {
		return h.NewResponseWithError(c, "validate request params failed", err)
	}

	resp, err := h.usecase.GetKBUserList(c.Request().Context(), req)
	if err != nil {
		return h.NewResponseWithError(c, "get kb user list failed", err)
	}

	return h.NewResponseWithData(c, resp)
}

// KBUserInvite
//
//	@Summary		KBUserInvite
//	@Description	Invite user to knowledge base
//	@Tags			knowledge_base
//	@Accept			json
//	@Produce		json
//	@Security		bearerAuth
//	@Param			Idempotency-Key	header		string				false	"one per submission (16 to 64 letters, digits, - or _): sent again with the same key and content, it is carried out only once, unless what it created has been changed or removed since"
//	@Param			param			body		v1.KBUserInviteReq	true	"Invite User Request"
//	@Success		200				{object}	domain.Response
//	@Router			/api/v1/knowledge_base/user/invite [post]
func (h *KnowledgeBaseHandler) KBUserInvite(c echo.Context) error {
	var req v1.KBUserInviteReq
	if err := c.Bind(&req); err != nil {
		return h.NewResponseWithError(c, "invalid request", err)
	}
	if err := c.Validate(&req); err != nil {
		return h.NewResponseWithError(c, "validate request failed", err)
	}

	if !domain.GetBaseEditionLimitation(c.Request().Context()).AllowAdminPerm && req.Perm != consts.UserKBPermissionFullControl {
		return h.NewResponseWithError(c, "当前版本不支持管理员分权控制", nil)
	}

	err := h.usecase.KBUserInvite(c.Request().Context(), req)
	if err != nil {
		return h.NewResponseWithError(c, "invite user to kb failed", err)
	}

	middleware.SetCreated(c, req.UserId)
	return h.NewResponseWithData(c, nil)
}

// invitedUnchanged: the user is a member with the permission asked for (see
// middleware.Unchanged).
func (h *KnowledgeBaseHandler) invitedUnchanged(c echo.Context, id string) (bool, error) {
	var req v1.KBUserInviteReq
	if err := c.Bind(&req); err != nil {
		return false, err
	}
	users, err := h.usecase.GetKBUserList(c.Request().Context(), v1.KBUserListReq{KBId: req.KBId})
	return slices.ContainsFunc(users, func(u v1.KBUserListItemResp) bool { return u.ID == id && u.Perm == req.Perm }), err
}

// KBUserUpdate
//
//	@Summary		KBUserUpdate
//	@Description	Update user permission in knowledge base; the member's MCP tokens of it that the new permission does not cover are revoked; their API tokens of it do no more than the new permission
//	@Tags			knowledge_base
//	@Accept			json
//	@Produce		json
//	@Security		bearerAuth
//	@Param			param	body		v1.KBUserUpdateReq	true	"Update User Permission Request"
//	@Success		200		{object}	domain.Response
//	@Router			/api/v1/knowledge_base/user/update [patch]
func (h *KnowledgeBaseHandler) KBUserUpdate(c echo.Context) error {
	var req v1.KBUserUpdateReq
	if err := c.Bind(&req); err != nil {
		return h.NewResponseWithError(c, "invalid request", err)
	}
	if err := c.Validate(&req); err != nil {
		return h.NewResponseWithError(c, "validate request failed", err)
	}

	if !domain.GetBaseEditionLimitation(c.Request().Context()).AllowAdminPerm && req.Perm != consts.UserKBPermissionFullControl {
		return h.NewResponseWithError(c, "当前版本不支持管理员分权控制", nil)
	}

	err := h.usecase.UpdateUserKB(c.Request().Context(), req)
	if err != nil {
		if errors.Is(err, domain.ErrKBMemberChangeDenied) {
			return h.NewResponseWithError(c, "拥有完全控制权限的成员只能由系统管理员修改或移除", nil)
		}
		return h.NewResponseWithError(c, "update user kb permission failed", err)
	}

	return h.NewResponseWithData(c, nil)
}

// KBUserDelete
//
//	@Summary		KBUserDelete
//	@Description	Remove user from knowledge base; the member's MCP tokens of it are revoked and their API tokens of it are deleted
//	@Tags			knowledge_base
//	@Accept			json
//	@Produce		json
//	@Security		bearerAuth
//	@Param			param	query		v1.KBUserDeleteReq	true	"Remove User Request"
//	@Success		200		{object}	domain.Response
//	@Router			/api/v1/knowledge_base/user/delete [delete]
func (h *KnowledgeBaseHandler) KBUserDelete(c echo.Context) error {
	var req v1.KBUserDeleteReq
	if err := c.Bind(&req); err != nil {
		return h.NewResponseWithError(c, "invalid request", err)
	}

	if err := c.Validate(&req); err != nil {
		return h.NewResponseWithError(c, "validate request failed", err)
	}

	err := h.usecase.KBUserDelete(c.Request().Context(), req)
	if err != nil {
		if errors.Is(err, domain.ErrKBMemberChangeDenied) {
			return h.NewResponseWithError(c, "拥有完全控制权限的成员只能由系统管理员修改或移除", nil)
		}
		return h.NewResponseWithError(c, "remove user from kb failed", err)
	}

	return h.NewResponseWithData(c, nil)
}
