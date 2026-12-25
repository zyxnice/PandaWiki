package v1

import (
	"errors"
	"net/http"

	"github.com/labstack/echo/v4"

	v1 "github.com/chaitin/panda-wiki/api/contribute/v1"
	"github.com/chaitin/panda-wiki/consts"
	"github.com/chaitin/panda-wiki/domain"
	"github.com/chaitin/panda-wiki/handler"
	"github.com/chaitin/panda-wiki/log"
	"github.com/chaitin/panda-wiki/middleware"
	"github.com/chaitin/panda-wiki/usecase"
)

// ContributeHandler reviews the contributions of readers on the paths the
// admin console's request client already uses (implemented here, not by the
// closed-source pro module). Every call needs document management of the
// knowledge base. It keeps working while the switch is off, so what is
// already waiting can be handled.
type ContributeHandler struct {
	*handler.BaseHandler
	logger  *log.Logger
	usecase *usecase.ContributeUsecase
}

func NewContributeHandler(e *echo.Echo, baseHandler *handler.BaseHandler, logger *log.Logger, auth middleware.AuthMiddleware, usecase *usecase.ContributeUsecase) *ContributeHandler {
	h := &ContributeHandler{BaseHandler: baseHandler, logger: logger.WithModule("handler.v1.contribute"), usecase: usecase}
	g := e.Group("/api/pro/v1/contribute", auth.Authorize, auth.ValidateKBUserPerm(consts.UserKBPermissionDocManage))
	g.GET("/list", h.List)
	g.GET("/detail", h.Detail)
	g.POST("/audit", h.Audit, h.Idem.Once(h.auditedUnchanged))
	return h
}

// auditedUnchanged tells whether the document an approval created or changed
// is still there. A contribution is reviewed only once, so asking again never
// creates a second document; this decides what the caller is told: that it is
// approved or, once the document has been deleted, that the contribution has
// been handled already. See middleware.Unchanged.
func (h *ContributeHandler) auditedUnchanged(c echo.Context, nodeID string) (bool, error) {
	var req v1.ContributeAuditReq
	if err := c.Bind(&req); err != nil {
		return false, err
	}
	return h.usecase.NodeExists(c.Request().Context(), req.KbID, nodeID)
}

// contributeError answers the errors a reviewer can act on.
func (h *ContributeHandler) contributeError(c echo.Context, msg string, err error) error {
	var conflict *domain.NodeDraftConflictError
	var refusal *usecase.ContributeRefusal
	switch {
	case errors.As(err, &conflict):
		resp := domain.ErrCodeNodeDraftConflict
		resp.Data = conflict.Conflict
		return c.JSON(http.StatusOK, domain.PWResponse(resp))
	case errors.As(err, &refusal):
		return h.NewResponseWithError(c, refusal.Msg, nil)
	case errors.Is(err, domain.ErrContributeNotFound):
		return h.NewResponseWithError(c, "贡献不存在", nil)
	case errors.Is(err, domain.ErrContributeHandled):
		return h.NewResponseWithError(c, "这条贡献已被处理，请刷新列表", nil)
	case errors.Is(err, domain.ErrContributeNodeDeleted):
		return h.NewResponseWithError(c, "原文已被删除，只能拒绝这条贡献", nil)
	case errors.Is(err, domain.ErrContributeOverwrite):
		return h.NewResponseWithError(c, "当前草稿和提交时依据的发布版本不同，请对比后确认是否覆盖", nil)
	case errors.Is(err, domain.ErrNodeDraftFolder):
		return h.NewResponseWithError(c, "文件夹没有草稿", nil)
	case errors.Is(err, domain.ErrMaxNodeLimitReached):
		return h.NewResponseWithError(c, "已达到最大文档数量限制，请升级到更高版本", nil)
	case errors.Is(err, domain.ErrInvalidParentNode):
		return h.NewResponseWithError(c, "所选目录不存在或已被删除，请重新选择", nil)
	case errors.Is(err, domain.ErrInvalidNav):
		return h.NewResponseWithError(c, "栏目无效：必须是本知识库的栏目", nil)
	}
	return h.NewResponseWithError(c, msg, err)
}

// List
//
//	@Summary		获取贡献列表
//	@Description	读者提交的新文档和修改建议，按提交时间倒序分页（每页最多 100 条），可按状态、文档标题和提交人姓名筛选，不含正文。提交人只返回显示名称。需要知识库文档管理权限。
//	@Tags			Contribute
//	@Produce		json
//	@Security		bearerAuth
//	@Param			param	query		v1.ContributeListReq	true	"filter"
//	@Success		200		{object}	domain.PWResponse{data=v1.ContributeListResp}
//	@Router			/api/pro/v1/contribute/list [get]
func (h *ContributeHandler) List(c echo.Context) error {
	var req v1.ContributeListReq
	if err := c.Bind(&req); err != nil {
		return h.NewResponseWithError(c, "invalid request", err)
	}
	if err := c.Validate(&req); err != nil {
		return h.NewResponseWithError(c, "validate request failed", err)
	}
	resp, err := h.usecase.List(c.Request().Context(), &req)
	if err != nil {
		return h.contributeError(c, "list contributions failed", err)
	}
	return h.NewResponseWithData(c, resp)
}

// Detail
//
//	@Summary		获取贡献详情
//	@Description	一条贡献的正文；修改类同时返回原文当前的草稿、提交时依据的发布版本，以及两者是否不同（conflict：提交后改过，或提交前就有未发布的草稿）。需要知识库文档管理权限。
//	@Tags			Contribute
//	@Produce		json
//	@Security		bearerAuth
//	@Param			param	query		v1.ContributeDetailReq	true	"contribution"
//	@Success		200		{object}	domain.PWResponse{data=v1.ContributeDetailResp}
//	@Router			/api/pro/v1/contribute/detail [get]
func (h *ContributeHandler) Detail(c echo.Context) error {
	var req v1.ContributeDetailReq
	if err := c.Bind(&req); err != nil {
		return h.NewResponseWithError(c, "invalid request", err)
	}
	if err := c.Validate(&req); err != nil {
		return h.NewResponseWithError(c, "validate request failed", err)
	}
	resp, err := h.usecase.Detail(c.Request().Context(), req.KbID, req.ID)
	if err != nil {
		return h.contributeError(c, "get contribution failed", err)
	}
	return h.NewResponseWithData(c, resp)
}

// Audit
//
//	@Summary		审核贡献
//	@Description	通过或拒绝一条待审核的贡献，只生效一次。通过必须带上审核人看到的 content_version，和库里的不一致时拒绝；
//	@Description	通过只写草稿，不发布：
//	@Description	新增类在 parent_id 文件夹（或 nav_id 栏目的顶层）创建草稿文档，权限按目录继承；
//	@Description	修改类替换原文草稿的正文，被替换的草稿存入草稿记录。base_version 是审核人看到的草稿版本，
//	@Description	草稿已不是这个版本时返回 40009（data=domain.NodeDraftConflict）；草稿和提交时依据的发布版本不同时需要
//	@Description	overwrite=true 才会覆盖。拒绝可以带理由。需要知识库文档管理权限。
//	@Description	本接口不检查正文是否新增了图片、内嵌页面、流程图等：后台审核页面用编辑器核对，有新增就不能通过；直接调用时要自己核对。
//	@Description	正文里的站内文件按草稿登记；审核人不为投稿里的链接担保，属于其他知识库的文件不会因此能打开。
//	@Tags			Contribute
//	@Accept			json
//	@Produce		json
//	@Security		bearerAuth
//	@Param			Idempotency-Key	header		string					false	"16 到 64 位字母、数字、_ 或 -：1 小时内用同一个值再次提交相同内容，返回第一次的结果，不会重复创建；写入的文档已被删除时提示已处理，见 docs/adr/ADR-0001-idempotency-key.md"
//	@Param			body			body		v1.ContributeAuditReq	true	"decision"
//	@Success		200				{object}	domain.PWResponse{data=v1.ContributeAuditResp}
//	@Router			/api/pro/v1/contribute/audit [post]
func (h *ContributeHandler) Audit(c echo.Context) error {
	ctx := c.Request().Context()
	authInfo := domain.GetAuthInfoFromCtx(ctx)
	if authInfo == nil {
		return h.NewResponseWithError(c, "authInfo not found in context", nil)
	}
	var req v1.ContributeAuditReq
	if err := c.Bind(&req); err != nil {
		return h.NewResponseWithError(c, "request body is invalid", err)
	}
	if err := c.Validate(&req); err != nil {
		return h.NewResponseWithError(c, "请求无效：拒绝理由最多 500 字", err)
	}
	resp, err := h.usecase.Audit(ctx, &req, authInfo.UserId, domain.GetBaseEditionLimitation(ctx).MaxNode)
	if err != nil {
		return h.contributeError(c, "audit contribution failed", err)
	}
	if resp.NodeID != "" { // a rejection creates nothing
		middleware.SetCreated(c, resp.NodeID)
	}
	return h.NewResponseWithData(c, resp)
}
