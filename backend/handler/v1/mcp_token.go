package v1

import (
	"errors"
	"slices"

	"github.com/labstack/echo/v4"

	"github.com/chaitin/panda-wiki/consts"
	"github.com/chaitin/panda-wiki/domain"
	"github.com/chaitin/panda-wiki/handler"
	"github.com/chaitin/panda-wiki/log"
	"github.com/chaitin/panda-wiki/middleware"
	"github.com/chaitin/panda-wiki/usecase"
)

// MCPTokenHandler manages personal MCP tokens ("我的 MCP 密钥"). Every route
// needs an admin-console session: neither API tokens nor MCP tokens can
// make, list or revoke tokens.
type MCPTokenHandler struct {
	*handler.BaseHandler
	logger  *log.Logger
	usecase *usecase.MCPTokenUsecase
}

func NewMCPTokenHandler(e *echo.Echo, baseHandler *handler.BaseHandler, logger *log.Logger, auth middleware.AuthMiddleware, uc *usecase.MCPTokenUsecase) *MCPTokenHandler {
	h := &MCPTokenHandler{
		BaseHandler: baseHandler,
		logger:      logger.WithModule("handler.v1.mcp_token"),
		usecase:     uc,
	}
	g := e.Group("/api/v1/mcp_token", auth.Authorize)
	// creating needs document management or full control of the knowledge
	// base; the usecase checks the requested permission itself
	g.POST("", h.Create, auth.ValidateKBUserPerm(consts.UserKBPermissionDocManage), middleware.RefuseToken, h.Idem.Once(h.createdUnchanged))
	g.GET("/list", h.ListMine, middleware.RefuseToken)
	g.POST("/revoke", h.Revoke, middleware.RefuseToken)
	// every member's tokens: full control of the knowledge base
	g.GET("/kb/list", h.ListKB, auth.ValidateKBUserPerm(consts.UserKBPermissionFullControl), middleware.RefuseToken)
	g.POST("/kb/revoke", h.RevokeInKB, auth.ValidateKBUserPerm(consts.UserKBPermissionFullControl), middleware.RefuseToken)
	return h
}

// mcpTokenErrors are refusals shown to the caller as they are.
var mcpTokenErrors = []error{domain.ErrMCPTokenNotFound, domain.ErrMCPTokenLimit, domain.ErrMCPTokenUserLimit, domain.ErrMCPTokenPermission,
	domain.ErrMCPTokenKBNotFound, domain.ErrMCPTokenInvalidPerm, domain.ErrMCPTokenInvalidValid}

func (h *MCPTokenHandler) fail(c echo.Context, msg string, err error) error {
	for _, known := range mcpTokenErrors {
		if errors.Is(err, known) {
			return h.NewResponseWithError(c, known.Error(), nil)
		}
	}
	return h.NewResponseWithError(c, msg, err)
}

func callerID(c echo.Context) string {
	if a := domain.GetAuthInfoFromCtx(c.Request().Context()); a != nil {
		return a.UserId
	}
	return ""
}

// Create
//
//	@Summary		Create an MCP token
//	@Description	Creates a personal MCP token of the caller for one knowledge base (doc_manage or full_control, at most the caller's own permission; 1 to 90 days, default 30). The token is in the response only and cannot be shown again. Admin-console sessions only (no API token).
//	@Tags			mcp_token
//	@Accept			json
//	@Produce		json
//	@Security		bearerAuth
//	@Param			Idempotency-Key	header		string						false	"one per submission (16 to 64 letters, digits, - or _): sent again with the same key and content, it is carried out only once, unless what it created has been changed or removed since"
//	@Param			body			body		domain.MCPTokenCreateReq	true	"token"
//	@Success		200				{object}	domain.PWResponse{data=domain.MCPTokenCreateResp}
//	@Router			/api/v1/mcp_token [post]
func (h *MCPTokenHandler) Create(c echo.Context) error {
	var req domain.MCPTokenCreateReq
	if err := c.Bind(&req); err != nil {
		return h.NewResponseWithError(c, "request params is invalid", err)
	}
	if err := c.Validate(&req); err != nil {
		return h.NewResponseWithError(c, "validate request params failed", err)
	}
	resp, err := h.usecase.Create(c.Request().Context(), callerID(c), &req)
	if err != nil {
		return h.fail(c, "create mcp token failed", err)
	}
	middleware.SetCreated(c, resp.ID)
	return h.NewResponseWithData(c, resp)
}

// createdUnchanged: the token is not revoked, and the caller still has its
// permission, which the check in front of the route does not ask for: it could
// not be used otherwise (see middleware.Unchanged).
func (h *MCPTokenHandler) createdUnchanged(c echo.Context, id string) (bool, error) {
	var req domain.MCPTokenCreateReq
	if err := c.Bind(&req); err != nil {
		return false, err
	}
	if ok, err := h.usecase.MayCreate(callerID(c), &req); err != nil || !ok {
		return false, err
	}
	items, err := h.usecase.ListMine(c.Request().Context(), callerID(c))
	return slices.ContainsFunc(items, func(t *domain.MCPTokenListItem) bool {
		return t.ID == id && t.RevokedAt == nil
	}), err
}

// ListMine
//
//	@Summary		List my MCP tokens
//	@Description	The caller's MCP tokens on every knowledge base, newest first (at most 200), including revoked and expired ones; never the token itself.
//	@Tags			mcp_token
//	@Produce		json
//	@Security		bearerAuth
//	@Success		200	{object}	domain.PWResponse{data=[]domain.MCPTokenListItem}
//	@Router			/api/v1/mcp_token/list [get]
func (h *MCPTokenHandler) ListMine(c echo.Context) error {
	items, err := h.usecase.ListMine(c.Request().Context(), callerID(c))
	if err != nil {
		return h.NewResponseWithError(c, "list mcp tokens failed", err)
	}
	return h.NewResponseWithData(c, items)
}

// Revoke
//
//	@Summary		Revoke my MCP token
//	@Description	Revokes one of the caller's own MCP tokens; revoking a revoked token succeeds.
//	@Tags			mcp_token
//	@Accept			json
//	@Produce		json
//	@Security		bearerAuth
//	@Param			body	body		domain.MCPTokenRevokeReq	true	"token"
//	@Success		200		{object}	domain.Response
//	@Router			/api/v1/mcp_token/revoke [post]
func (h *MCPTokenHandler) Revoke(c echo.Context) error {
	var req domain.MCPTokenRevokeReq
	if err := c.Bind(&req); err != nil {
		return h.NewResponseWithError(c, "request params is invalid", err)
	}
	if err := c.Validate(&req); err != nil {
		return h.NewResponseWithError(c, "validate request params failed", err)
	}
	if err := h.usecase.Revoke(c.Request().Context(), callerID(c), req.ID); err != nil {
		return h.fail(c, "revoke mcp token failed", err)
	}
	return h.NewResponseWithData(c, nil)
}

// ListKB
//
//	@Summary		List the MCP tokens of a knowledge base
//	@Description	Every member's MCP tokens on the knowledge base, newest first (at most 200), with the creator's account and WeCom name; never the token itself. Full control of the knowledge base or system administrators.
//	@Tags			mcp_token
//	@Produce		json
//	@Security		bearerAuth
//	@Param			kb_id	query		string	true	"knowledge base id"
//	@Success		200		{object}	domain.PWResponse{data=[]domain.MCPTokenListItem}
//	@Router			/api/v1/mcp_token/kb/list [get]
func (h *MCPTokenHandler) ListKB(c echo.Context) error {
	var req domain.MCPTokenKBListReq
	if err := c.Bind(&req); err != nil {
		return h.NewResponseWithError(c, "request params is invalid", err)
	}
	if err := c.Validate(&req); err != nil {
		return h.NewResponseWithError(c, "validate request params failed", err)
	}
	items, err := h.usecase.ListKB(c.Request().Context(), req.KBID)
	if err != nil {
		return h.NewResponseWithError(c, "list mcp tokens failed", err)
	}
	return h.NewResponseWithData(c, items)
}

// RevokeInKB
//
//	@Summary		Revoke an MCP token of a knowledge base
//	@Description	Revokes any member's MCP token on the knowledge base. Full control of the knowledge base or system administrators.
//	@Tags			mcp_token
//	@Accept			json
//	@Produce		json
//	@Security		bearerAuth
//	@Param			body	body		domain.MCPTokenKBRevokeReq	true	"token"
//	@Success		200		{object}	domain.Response
//	@Router			/api/v1/mcp_token/kb/revoke [post]
func (h *MCPTokenHandler) RevokeInKB(c echo.Context) error {
	var req domain.MCPTokenKBRevokeReq
	if err := c.Bind(&req); err != nil {
		return h.NewResponseWithError(c, "request params is invalid", err)
	}
	if err := c.Validate(&req); err != nil {
		return h.NewResponseWithError(c, "validate request params failed", err)
	}
	if err := h.usecase.RevokeInKB(c.Request().Context(), callerID(c), req.KBID, req.ID); err != nil {
		return h.fail(c, "revoke mcp token failed", err)
	}
	return h.NewResponseWithData(c, nil)
}
