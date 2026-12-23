package v1

import (
	"errors"

	"github.com/labstack/echo/v4"

	"github.com/chaitin/panda-wiki/consts"
	"github.com/chaitin/panda-wiki/domain"
	"github.com/chaitin/panda-wiki/handler"
	"github.com/chaitin/panda-wiki/log"
	"github.com/chaitin/panda-wiki/middleware"
	"github.com/chaitin/panda-wiki/usecase"
)

// DocFeedbackHandler lists and deletes readers' feedback on documents
// on the paths the admin console's request client already uses (implemented
// here, not by the closed-source pro module). Same permission as comments.
type DocFeedbackHandler struct {
	*handler.BaseHandler
	logger  *log.Logger
	usecase *usecase.DocumentFeedbackUsecase
}

func NewDocFeedbackHandler(e *echo.Echo, baseHandler *handler.BaseHandler, logger *log.Logger, auth middleware.AuthMiddleware, usecase *usecase.DocumentFeedbackUsecase) *DocFeedbackHandler {
	h := &DocFeedbackHandler{BaseHandler: baseHandler, logger: logger.WithModule("handler.v1.document_feedback"), usecase: usecase}
	g := e.Group("/api/pro/v1/document", auth.Authorize, auth.ValidateKBUserPerm(consts.UserKBPermissionDataOperate))
	g.GET("/list", h.ListDocumentFeedbacks)
	g.DELETE("/feedback", h.DeleteDocumentFeedbacks)
	return h
}

type DocFeedBackLists = domain.PaginatedResult[[]*domain.DocumentFeedbackListItem]

// ListDocumentFeedbacks
//
//	@Summary		文档反馈列表
//	@Description	读者对文档提交的意见，新的在前，每页最多 100 条；node_id 只看一篇文档。文档已删除的也会列出（node_deleted 为 true，标题为提交时的标题）。需要知识库数据运营权限。
//	@Tags			documentFeedback
//	@Produce		json
//	@Security		bearerAuth
//	@Param			req	query		domain.DocumentFeedbackListReq	true	"page"
//	@Success		200	{object}	domain.PWResponse{data=DocFeedBackLists}
//	@Router			/api/pro/v1/document/list [get]
func (h *DocFeedbackHandler) ListDocumentFeedbacks(c echo.Context) error {
	var req domain.DocumentFeedbackListReq
	if err := c.Bind(&req); err != nil {
		return h.NewResponseWithError(c, "invalid request", err)
	}
	if err := c.Validate(&req); err != nil {
		return h.NewResponseWithError(c, "validate request failed", err)
	}
	list, err := h.usecase.ListDocumentFeedbacks(c.Request().Context(), &req)
	if err != nil {
		return h.NewResponseWithError(c, "list document feedback failed", err)
	}
	return h.NewResponseWithData(c, list)
}

// DeleteDocumentFeedbacks
//
//	@Summary		批量删除文档反馈
//	@Description	一次最多 100 条（ids=1&ids=2）。有任何一条不属于 kb_id（或已被删除）时整批不删。需要知识库数据运营权限。
//	@Tags			documentFeedback
//	@Produce		json
//	@Security		bearerAuth
//	@Param			req	query		domain.DocumentFeedbackDeleteReq	true	"feedback to delete"
//	@Success		200	{object}	domain.PWResponse
//	@Router			/api/pro/v1/document/feedback [delete]
func (h *DocFeedbackHandler) DeleteDocumentFeedbacks(c echo.Context) error {
	var req domain.DocumentFeedbackDeleteReq
	if err := c.Bind(&req); err != nil {
		return h.NewResponseWithError(c, "invalid request", err)
	}
	if err := c.Validate(&req); err != nil {
		return h.NewResponseWithError(c, "请选择 1 到 100 条反馈", err)
	}
	if err := h.usecase.DeleteDocumentFeedbacks(c.Request().Context(), &req); err != nil {
		if errors.Is(err, domain.ErrDocumentFeedbackNotInKB) {
			return h.NewResponseWithError(c, "有反馈已被删除或不属于本知识库，本次没有删除，请刷新后重试", err)
		}
		return h.NewResponseWithError(c, "delete document feedback failed", err)
	}
	return h.NewResponseWithData(c, nil)
}
