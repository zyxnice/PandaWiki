package v1

import (
	"errors"
	"slices"
	"strings"

	"github.com/labstack/echo/v4"

	v1 "github.com/chaitin/panda-wiki/api/token/v1"
	"github.com/chaitin/panda-wiki/consts"
	"github.com/chaitin/panda-wiki/domain"
	"github.com/chaitin/panda-wiki/handler"
	"github.com/chaitin/panda-wiki/log"
	"github.com/chaitin/panda-wiki/middleware"
	"github.com/chaitin/panda-wiki/usecase"
)

// APITokenHandler manages the API tokens of a knowledge base on the paths
// the admin console's request client already uses (implemented here, not by
// the closed-source pro module). Every route needs an admin-console session
// with full control of the knowledge base: a token cannot make, list,
// change or delete tokens.
type APITokenHandler struct {
	*handler.BaseHandler
	logger  *log.Logger
	usecase *usecase.APITokenUsecase
}

func NewAPITokenHandler(e *echo.Echo, baseHandler *handler.BaseHandler, logger *log.Logger, auth middleware.AuthMiddleware, uc *usecase.APITokenUsecase) *APITokenHandler {
	h := &APITokenHandler{BaseHandler: baseHandler, logger: logger.WithModule("handler.v1.api_token"), usecase: uc}
	g := e.Group("/api/pro/v1/token", auth.Authorize, auth.ValidateKBUserPerm(consts.UserKBPermissionFullControl), middleware.RefuseToken)
	g.POST("/create", h.Create, h.Idem.Once(h.createdUnchanged))
	g.GET("/list", h.List)
	g.PATCH("/update", h.Update)
	g.DELETE("/delete", h.Delete)
	return h
}

// apiTokenErrors are refusals shown to the caller as they are.
var apiTokenErrors = []error{domain.ErrAPITokenNotFound, domain.ErrAPITokenLimit, domain.ErrAPITokenPermission,
	domain.ErrAPITokenInvalidPerm, domain.ErrAPITokenInvalidName}

func (h *APITokenHandler) fail(c echo.Context, msg string, err error) error {
	for _, known := range apiTokenErrors {
		if errors.Is(err, known) {
			return h.NewResponseWithError(c, known.Error(), nil)
		}
	}
	return h.NewResponseWithError(c, msg, err)
}

// Create
//
//	@Summary		创建 API Token
//	@Description	创建供程序调用后台接口的 API Token，只对这一个知识库有效。完整内容只在这次响应里返回，之后不能再查看。权限不能超过创建人的当前权限；创建人被降级后 Token 随之降级，被移出知识库或账号删除后 Token 被删除。需要登录后台并有知识库完全控制权限，不能使用 API Token 调用。
//	@Tags			ApiToken
//	@Accept			json
//	@Produce		json
//	@Security		bearerAuth
//	@Param			Idempotency-Key	header		string					false	"one per submission (16 to 64 letters, digits, - or _): sent again with the same key and content, it is carried out only once, unless what it created has been changed or removed since"
//	@Param			body			body		v1.APITokenCreateReq	true	"token"
//	@Success		200				{object}	domain.PWResponse{data=v1.APITokenCreateResp}
//	@Router			/api/pro/v1/token/create [post]
func (h *APITokenHandler) Create(c echo.Context) error {
	var req v1.APITokenCreateReq
	if err := c.Bind(&req); err != nil {
		return h.NewResponseWithError(c, "request params is invalid", err)
	}
	if err := c.Validate(&req); err != nil {
		return h.NewResponseWithError(c, "名称须为 1 到 64 个字，权限为完全控制、文档管理或数据运营", err)
	}
	resp, err := h.usecase.Create(c.Request().Context(), callerID(c), &req)
	if err != nil {
		return h.fail(c, "create api token failed", err)
	}
	middleware.SetCreated(c, resp.ID)
	return h.NewResponseWithData(c, resp)
}

// createdUnchanged: the token is there under the name and with the permission
// asked for (see middleware.Unchanged).
func (h *APITokenHandler) createdUnchanged(c echo.Context, id string) (bool, error) {
	var req v1.APITokenCreateReq
	if err := c.Bind(&req); err != nil {
		return false, err
	}
	items, err := h.usecase.List(c.Request().Context(), req.KBID)
	return slices.ContainsFunc(items, func(t *v1.APITokenListItem) bool {
		return t.ID == id && t.Name == strings.TrimSpace(req.Name) && t.EffectivePermission == req.Permission
	}), err
}

// List
//
//	@Summary		API Token 列表
//	@Description	本知识库全部 API Token（最新的在前，最多 200 个），只有名称、末 4 位、权限、当前生效的权限、创建人和最近使用时间，不返回 Token 本身。需要登录后台并有知识库完全控制权限，不能使用 API Token 调用。
//	@Tags			ApiToken
//	@Produce		json
//	@Security		bearerAuth
//	@Param			kb_id	query		string	true	"knowledge base id"
//	@Success		200		{object}	domain.PWResponse{data=[]v1.APITokenListItem}
//	@Router			/api/pro/v1/token/list [get]
func (h *APITokenHandler) List(c echo.Context) error {
	var req v1.APITokenListReq
	if err := c.Bind(&req); err != nil {
		return h.NewResponseWithError(c, "request params is invalid", err)
	}
	if err := c.Validate(&req); err != nil {
		return h.NewResponseWithError(c, "validate request params failed", err)
	}
	items, err := h.usecase.List(c.Request().Context(), req.KBID)
	if err != nil {
		return h.NewResponseWithError(c, "list api tokens failed", err)
	}
	return h.NewResponseWithData(c, items)
}

// Update
//
//	@Summary		修改 API Token
//	@Description	修改名称或权限，下一次请求就生效。权限不能超过创建人的当前权限。需要登录后台并有知识库完全控制权限，不能使用 API Token 调用。
//	@Tags			ApiToken
//	@Accept			json
//	@Produce		json
//	@Security		bearerAuth
//	@Param			body	body		v1.APITokenUpdateReq	true	"token"
//	@Success		200		{object}	domain.PWResponse
//	@Router			/api/pro/v1/token/update [patch]
func (h *APITokenHandler) Update(c echo.Context) error {
	var req v1.APITokenUpdateReq
	if err := c.Bind(&req); err != nil {
		return h.NewResponseWithError(c, "request params is invalid", err)
	}
	if err := c.Validate(&req); err != nil {
		return h.NewResponseWithError(c, "名称须为 1 到 64 个字，权限为完全控制、文档管理或数据运营", err)
	}
	if err := h.usecase.Update(c.Request().Context(), callerID(c), &req); err != nil {
		return h.fail(c, "update api token failed", err)
	}
	return h.NewResponseWithData(c, nil)
}

// Delete
//
//	@Summary		删除 API Token
//	@Description	删除后下一次请求就失效，不能恢复。需要登录后台并有知识库完全控制权限，不能使用 API Token 调用。
//	@Tags			ApiToken
//	@Produce		json
//	@Security		bearerAuth
//	@Param			id		query		string	true	"token id"
//	@Param			kb_id	query		string	true	"knowledge base id"
//	@Success		200		{object}	domain.PWResponse
//	@Router			/api/pro/v1/token/delete [delete]
func (h *APITokenHandler) Delete(c echo.Context) error {
	var req v1.APITokenDeleteReq
	if err := c.Bind(&req); err != nil {
		return h.NewResponseWithError(c, "request params is invalid", err)
	}
	if err := c.Validate(&req); err != nil {
		return h.NewResponseWithError(c, "validate request params failed", err)
	}
	if err := h.usecase.Delete(c.Request().Context(), callerID(c), req.KBID, req.ID); err != nil {
		return h.fail(c, "delete api token failed", err)
	}
	return h.NewResponseWithData(c, nil)
}
