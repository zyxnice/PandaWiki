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

type CommentHandler struct {
	*handler.BaseHandler
	logger  *log.Logger
	auth    middleware.AuthMiddleware
	usecase *usecase.CommentUsecase
}

func NewCommentHandler(e *echo.Echo, baseHandler *handler.BaseHandler, logger *log.Logger, auth middleware.AuthMiddleware,
	usecase *usecase.CommentUsecase) *CommentHandler {
	h := &CommentHandler{
		BaseHandler: baseHandler,
		logger:      logger.WithModule("handler.v1.comment"),
		auth:        auth,
		usecase:     usecase,
	}

	group := e.Group("/api/v1/comment", h.auth.Authorize, h.auth.ValidateKBUserPerm(consts.UserKBPermissionDataOperate))
	group.GET("", h.GetCommentModeratedList)
	group.POST("/delete", h.CommentDelete)
	// the path the admin console's request client already uses
	// (implemented here, not by the closed-source pro module)
	e.POST("/api/pro/v1/comment_moderate", h.CommentModerate, h.auth.Authorize, h.auth.ValidateKBUserPerm(consts.UserKBPermissionDataOperate))

	return h
}

type CommentLists = domain.PaginatedResult[[]*domain.CommentListItem]

// GetCommentModeratedList
//
//	@Summary		GetCommentModeratedList
//	@Description	GetCommentModeratedList
//	@Tags			comment
//	@Accept			json
//	@Produce		json
//	@Param			req	query		domain.CommentListReq					true	"CommentListReq"
//	@Success		200	{object}	domain.PWResponse{data=CommentLists}	"conversationList"
//	@Router			/api/v1/comment [get]
func (h *CommentHandler) GetCommentModeratedList(c echo.Context) error {
	var req domain.CommentListReq
	if err := c.Bind(&req); err != nil {
		return h.NewResponseWithError(c, "bind request", err)
	}
	if err := c.Validate(&req); err != nil {
		return h.NewResponseWithError(c, "invalid request", err)
	}

	ctx := c.Request().Context()

	commentList, err := h.usecase.GetCommentListByKbID(ctx, &req, consts.GetLicenseEdition(c))
	if err != nil {
		return h.NewResponseWithError(c, "failed to get comment list KBID", err)
	}
	return h.NewResponseWithData(c, commentList)
}

// CommentDelete
//
//	@Summary		CommentDelete
//	@Description	CommentDelete
//	@Tags			comment
//	@Accept			json
//	@Produce		json
//	@Param			req	body		domain.CommentDeleteReq	true	"CommentDeleteReq"
//	@Success		200	{object}	domain.Response			"total"
//	@Router			/api/v1/comment/delete [post]
func (h *CommentHandler) CommentDelete(c echo.Context) error {
	var req domain.CommentDeleteReq
	if err := c.Bind(&req); err != nil {
		return h.NewResponseWithError(c, "bind request", err)
	}
	if err := c.Validate(&req); err != nil {
		return h.NewResponseWithError(c, "invalid request", err)
	}
	ctx := c.Request().Context()
	err := h.usecase.CommentDelete(ctx, &req)
	if err != nil {
		return h.NewResponseWithError(c, "failed to delete comment list", err)
	}

	// success
	return h.NewResponseWithData(c, nil)
}

// CommentModerate
//
//	@Summary		批量审核评论
//	@Description	通过（status=1）或拒绝（status=-1）本知识库的评论，一次最多 100 条。有任何一条不属于 kb_id（或已被删除）时整批不改；重复提交同一状态结果相同。需要知识库数据运营权限。
//	@Tags			comment
//	@Accept			json
//	@Produce		json
//	@Security		bearerAuth
//	@Param			req	body		domain.CommentModerateListReq	true	"comments and their new status"
//	@Success		200	{object}	domain.PWResponse
//	@Router			/api/pro/v1/comment_moderate [post]
func (h *CommentHandler) CommentModerate(c echo.Context) error {
	var req domain.CommentModerateListReq
	if err := c.Bind(&req); err != nil {
		return h.NewResponseWithError(c, "request body is invalid", err)
	}
	if err := c.Validate(&req); err != nil {
		return h.NewResponseWithError(c, "请选择 1 到 100 条评论，并选择通过或拒绝", err)
	}
	if err := h.usecase.ModerateComments(c.Request().Context(), &req); err != nil {
		if errors.Is(err, domain.ErrCommentNotInKB) {
			return h.NewResponseWithError(c, "有评论已被删除或不属于本知识库，本次没有修改，请刷新后重试", err)
		}
		return h.NewResponseWithError(c, "moderate comments failed", err)
	}
	return h.NewResponseWithData(c, nil)
}
