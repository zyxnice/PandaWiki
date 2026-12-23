package v1

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"

	"github.com/labstack/echo/v4"
	"github.com/samber/lo"
	"gorm.io/gorm"

	v1 "github.com/chaitin/panda-wiki/api/node/v1"
	"github.com/chaitin/panda-wiki/consts"
	"github.com/chaitin/panda-wiki/domain"
	"github.com/chaitin/panda-wiki/handler"
	"github.com/chaitin/panda-wiki/log"
	"github.com/chaitin/panda-wiki/middleware"
	"github.com/chaitin/panda-wiki/usecase"
)

type NodeHandler struct {
	*handler.BaseHandler
	logger  *log.Logger
	usecase *usecase.NodeUsecase
	auth    middleware.AuthMiddleware
}

func NewNodeHandler(
	baseHandler *handler.BaseHandler,
	echo *echo.Echo,
	usecase *usecase.NodeUsecase,
	auth middleware.AuthMiddleware,
	logger *log.Logger,
) *NodeHandler {
	h := &NodeHandler{
		BaseHandler: baseHandler,
		logger:      logger.WithModule("handler.v1.node"),
		usecase:     usecase,
		auth:        auth,
	}

	group := echo.Group("/api/v1/node", h.auth.Authorize, h.auth.ValidateKBUserPerm(consts.UserKBPermissionDocManage))
	group.GET("/list", h.GetNodeList)
	group.GET("/list/group/nav", h.NodeListGroupNav)
	group.GET("/stats", h.NodeStats)

	group.POST("", h.CreateNode, h.Idem.Once(h.createdUnchanged))
	group.GET("/detail", h.GetNodeDetail)
	group.PUT("/detail", h.UpdateNodeDetail)
	// draft snapshots (kept before a draft is overwritten)
	group.GET("/draft/snapshot/list", h.ListDraftSnapshots)
	group.GET("/draft/snapshot/detail", h.GetDraftSnapshot)
	group.POST("/draft/snapshot/restore", h.RestoreDraftSnapshot)
	group.POST("/draft/release/restore", h.RestoreDraftFromRelease)
	group.POST("/summary", h.SummaryNode)
	group.POST("/summary/stream", h.SummaryNodeStream)

	group.POST("/action", h.NodeAction)
	group.POST("/move", h.MoveNode)
	group.POST("/move/nav", h.NodeMoveNav)
	group.POST("/batch_move", h.BatchMoveNode)

	group.GET("/recommend_nodes", h.RecommendNodes)
	group.POST("/restudy", h.NodeRestudy)

	// node permission
	group.GET("/permission", h.NodePermission)
	group.PATCH("/permission/edit", h.NodePermissionEdit)

	// release history: the paths the admin console's request client already
	// uses (implemented here, not by the closed-source pro module); restoring
	// a version is POST /api/v1/node/draft/release/restore
	release := echo.Group("/api/pro/v1/node/release", h.auth.Authorize, h.auth.ValidateKBUserPerm(consts.UserKBPermissionDocManage))
	release.GET("/list", h.ListNodeReleases)
	release.GET("/detail", h.GetNodeRelease)

	return h
}

// CreateNode
//
//	@Summary		Create Node
//	@Description	Create Node. A copy (copy_from) that would let more people see, open or
//	@Description	ask about it than the original answers code 40010 with the impact
//	@Description	(domain.NodeACLImpact) and creates nothing; send it again with confirm_widen
//	@Description	set to the impact's token to create it.
//	@Tags			node
//	@Accept			json
//	@Produce		json
//	@Security		bearerAuth
//	@Param			Idempotency-Key		header		string					false	"one per submission (16 to 64 letters, digits, - or _): sent again with the same key and content, it is carried out only once, unless what it created has been changed or removed since"
//	@Param			Idempotency-Retry	header		string					false	"1: another try of the submission with that key, not a new one. What it created is the answer as long as it is there, even if it has been changed since"
//	@Param			body				body		domain.CreateNodeReq	true	"Node"
//	@Success		200					{object}	domain.PWResponse{data=map[string]string}
//	@Router			/api/v1/node [post]
func (h *NodeHandler) CreateNode(c echo.Context) error {
	ctx := c.Request().Context()
	authInfo := domain.GetAuthInfoFromCtx(ctx)
	if authInfo == nil {
		return h.NewResponseWithError(c, "authInfo not found in context", nil)
	}

	req := &domain.CreateNodeReq{}
	if err := c.Bind(req); err != nil {
		return h.NewResponseWithError(c, "request body is invalid", err)
	}
	if err := c.Validate(req); err != nil {
		return h.NewResponseWithError(c, "validate request body failed", err)
	}

	req.MaxNode = domain.GetBaseEditionLimitation(ctx).MaxNode
	// a new document in the console starts empty; one that comes with a
	// body and is not a copy was imported
	req.Source = domain.NodeDraftSourceAdmin
	if req.Content != "" && req.CopyFrom == "" {
		req.Source = domain.NodeDraftSourceImport
	}

	id, err := h.usecase.Create(c.Request().Context(), req, authInfo.UserId)
	if err != nil {
		if errors.Is(err, domain.ErrMaxNodeLimitReached) {
			return h.NewResponseWithError(c, "已达到最大文档数量限制，请升级到更高版本", nil)
		}
		if errors.Is(err, domain.ErrInvalidParentNode) {
			return h.NewResponseWithError(c, "上级目录无效：必须是本知识库中的文件夹，且不能是被移动的文档或其子节点", nil)
		}
		if errors.Is(err, domain.ErrInvalidNav) {
			return h.NewResponseWithError(c, "栏目无效：必须是本知识库的栏目", nil)
		}
		if errors.Is(err, domain.ErrInvalidCopySource) {
			return h.NewResponseWithError(c, "要复制的文档不存在或已被删除", nil)
		}
		if handled, respErr := h.aclErrorResponse(c, err); handled {
			return respErr
		}
		return h.NewResponseWithError(c, "create node failed", err)
	}
	middleware.SetCreated(c, id)
	return h.NewResponseWithData(c, map[string]any{
		"id": id,
	})
}

// createdUnchanged: the document or folder is there, under the name and in
// the place asked for, and the caller has not written in it since, no matter
// who else did afterwards. What only colleagues wrote does not count: the
// caller may not know that it was created at all, and would get a second one.
// For an API token its creator is such a colleague. What the token itself
// wrote is recorded under the creator as well, so nobody's writing counts
// then; a program picks a new key when it means a new document.
// For "再试一次" of the row in the document tree (middleware.IsRetry) it is
// enough that it is there, whatever the caller has done with it.
// See middleware.Unchanged.
func (h *NodeHandler) createdUnchanged(c echo.Context, id string) (bool, error) {
	req := &domain.CreateNodeReq{}
	if err := c.Bind(req); err != nil {
		return false, err
	}
	node, err := h.usecase.GetNodeByKBID(c.Request().Context(), id, req.KBID, "raw")
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if middleware.IsRetry(c) {
		return true, nil
	}
	if node.Name != req.Name || node.ParentID != req.ParentID || node.NavId != req.NavId {
		return false, nil
	}
	if a := domain.GetAuthInfoFromCtx(c.Request().Context()); a != nil && a.IsToken {
		return true, nil
	}
	caller, created := callerID(c), domain.NodeDraftVersion(req.Name, req.Content, lo.FromPtr(req.ContentType))
	// EditorId: who changed anything last; EditorID: who wrote the draft
	if node.Version != created && (node.EditorId == caller || node.Meta.EditorID == caller) {
		return false, nil
	}
	wrote, err := h.usecase.WroteEarlierDraft(c.Request().Context(), req.KBID, id, caller, created)
	return !wrote, err
}

// NodeStats
//
//	@Summary		Get Node Statistics
//	@Description	Get Node Statistics
//	@Tags			node
//	@Accept			json
//	@Produce		json
//	@Security		bearerAuth
//	@Param			kb_id	query		v1.NodeStatsReq	true	"Knowledge Base ID"
//	@Success		200		{object}	domain.PWResponse{data=v1.NodeStatsResp}
//	@Router			/api/v1/node/stats [get]
func (h *NodeHandler) NodeStats(c echo.Context) error {
	var req v1.NodeStatsReq
	if err := c.Bind(&req); err != nil {
		return h.NewResponseWithError(c, "invalid request", err)
	}
	if err := c.Validate(req); err != nil {
		return h.NewResponseWithError(c, "validate request params failed", err)
	}

	ctx := c.Request().Context()
	stats, err := h.usecase.GetNodeStats(ctx, req.KbId)
	if err != nil {
		return h.NewResponseWithError(c, "get node stats failed", err)
	}

	return h.NewResponseWithData(c, stats)
}

// GetNodeList
//
//	@Summary		Get Node List
//	@Description	Get Node List
//	@Tags			node
//	@Accept			json
//	@Produce		json
//	@Security		bearerAuth
//	@Param			params	query		domain.GetNodeListReq	true	"Params"
//	@Success		200		{object}	domain.PWResponse{data=[]domain.NodeListItemResp}
//	@Router			/api/v1/node/list [get]
func (h *NodeHandler) GetNodeList(c echo.Context) error {
	var req domain.GetNodeListReq
	if err := c.Bind(&req); err != nil {
		return h.NewResponseWithError(c, "invalid request", err)
	}
	if err := c.Validate(req); err != nil {
		return h.NewResponseWithError(c, "validate request params failed", err)
	}
	ctx := c.Request().Context()
	nodes, err := h.usecase.GetList(ctx, &req)
	if err != nil {
		return h.NewResponseWithError(c, "get node list failed", err)
	}
	return h.NewResponseWithData(c, nodes)
}

// NodeListGroupNav
//
//	@Summary		Get Node List Grouped by Nav
//	@Description	Get unpublished or unstudied document list grouped by nav
//	@Tags			node
//	@Accept			json
//	@Produce		json
//	@Security		bearerAuth
//	@Param			params	query		v1.NodeListGroupNavReq	true	"Params"
//	@Success		200		{object}	domain.PWResponse{data=[]v1.NodeListGroupNavResp}
//	@Router			/api/v1/node/list/group/nav [get]
func (h *NodeHandler) NodeListGroupNav(c echo.Context) error {
	var req v1.NodeListGroupNavReq
	if err := c.Bind(&req); err != nil {
		return h.NewResponseWithError(c, "invalid request", err)
	}
	if err := c.Validate(req); err != nil {
		return h.NewResponseWithError(c, "validate request params failed", err)
	}
	ctx := c.Request().Context()
	result, err := h.usecase.GetNodeListGroupByNav(ctx, req)
	if err != nil {
		return h.NewResponseWithError(c, "get node list group by nav failed", err)
	}
	return h.NewResponseWithData(c, result)
}

// GetNodeDetail
//
//	@Summary		Get Node Detail
//	@Description	Get Node Detail
//	@Tags			node
//	@Accept			json
//	@Produce		json
//	@Security		bearerAuth
//	@Param			param	query		v1.GetNodeDetailReq	true	"conversation id"
//	@Success		200		{object}	domain.PWResponse{data=v1.NodeDetailResp}
//	@Router			/api/v1/node/detail [get]
func (h *NodeHandler) GetNodeDetail(c echo.Context) error {

	var req v1.GetNodeDetailReq
	if err := c.Bind(&req); err != nil {
		return h.NewResponseWithError(c, "invalid request", err)
	}
	if err := c.Validate(&req); err != nil {
		return h.NewResponseWithError(c, "validate request failed", err)
	}

	node, err := h.usecase.GetNodeByKBID(c.Request().Context(), req.ID, req.KbId, req.Format)
	if err != nil {
		h.logger.Error("get node by kb id failed", log.Error(err))
		return h.NewResponseWithError(c, "get node detail failed", err)
	}
	return h.NewResponseWithData(c, node)
}

// NodeAction
//
//	@Summary		Node Action
//	@Description	Node Action
//	@Tags			node
//	@Accept			json
//	@Produce		json
//	@Security		bearerAuth
//	@Param			action	body		domain.NodeActionReq	true	"Action"
//	@Success		200		{object}	domain.PWResponse{data=map[string]string}
//	@Router			/api/v1/node/action [post]
func (h *NodeHandler) NodeAction(c echo.Context) error {
	req := &domain.NodeActionReq{}
	if err := c.Bind(req); err != nil {
		return h.NewResponseWithError(c, "request body is invalid", err)
	}
	if err := c.Validate(req); err != nil {
		return h.NewResponseWithError(c, "validate request body failed", err)
	}
	ctx := c.Request().Context()
	if err := h.usecase.NodeAction(ctx, req); err != nil {
		return h.NewResponseWithError(c, "node action failed", err)
	}
	return h.NewResponseWithData(c, nil)
}

// UpdateNodeDetail
//
//	@Summary		Update Node Detail
//	@Description	Update Node Detail
//	@Tags			node
//	@Accept			json
//	@Produce		json
//	@Security		bearerAuth
//	@Description	With base_version (the version from GET /api/v1/node/detail or the last
//	@Description	save) the update is refused when the title, body or content type changed
//	@Description	since: success=false, code=40009, data=v1.NodeDraftConflictResp (current
//	@Description	version, last editor and time). force=true with base_version set to that
//	@Description	current version overwrites it. The replaced draft is kept as a draft snapshot.
//	@Param			body	body		domain.UpdateNodeReq	true	"Node"
//	@Success		200		{object}	domain.PWResponse{data=v1.UpdateNodeDetailResp}
//	@Router			/api/v1/node/detail [put]
func (h *NodeHandler) UpdateNodeDetail(c echo.Context) error {
	ctx := c.Request().Context()
	authInfo := domain.GetAuthInfoFromCtx(ctx)
	if authInfo == nil {
		return h.NewResponseWithError(c, "authInfo not found in context", nil)
	}

	req := &domain.UpdateNodeReq{}
	if err := c.Bind(req); err != nil {
		return h.NewResponseWithError(c, "request body is invalid", err)
	}
	if err := c.Validate(req); err != nil {
		return h.NewResponseWithError(c, "validate request body failed", err)
	}

	res, err := h.usecase.Update(ctx, req, authInfo.UserId)
	if err != nil {
		if handled, respErr := h.draftErrorResponse(c, err); handled {
			return respErr
		}
		return h.NewResponseWithError(c, "update node detail failed", err)
	}
	return h.NewResponseWithData(c, v1.UpdateNodeDetailResp{Version: res.Version, Changed: res.Changed})
}

// MoveNode
//
//	@Summary		Move Node
//	@Description	Move Node. When the parent changes, the node (if it inherits) and the
//	@Description	nodes below it that inherit take the new parent's permissions. A move that
//	@Description	lets more people see, open or ask about documents answers code 40010 with
//	@Description	the impact (domain.NodeACLImpact) and changes nothing; send it again with
//	@Description	confirm_widen set to the impact's token to apply it (refused again with the
//	@Description	new impact if the widening is no longer the same).
//	@Tags			node
//	@Accept			json
//	@Produce		json
//	@Security		bearerAuth
//	@Param			body	body		domain.MoveNodeReq	true	"Move Node"
//	@Success		200		{object}	domain.Response
//	@Router			/api/v1/node/move [post]
func (h *NodeHandler) MoveNode(c echo.Context) error {
	req := &domain.MoveNodeReq{}
	if err := c.Bind(req); err != nil {
		return h.NewResponseWithError(c, "request body is invalid", err)
	}
	if err := c.Validate(req); err != nil {
		return h.NewResponseWithError(c, "validate request body failed", err)
	}
	ctx := c.Request().Context()
	if err := h.usecase.MoveNode(ctx, req); err != nil {
		if handled, respErr := h.aclErrorResponse(c, err); handled {
			return respErr
		}
		if errors.Is(err, domain.ErrInvalidParentNode) {
			return h.NewResponseWithError(c, "上级目录无效：必须是本知识库中的文件夹，且不能是被移动的文档或其子节点", nil)
		}
		return h.NewResponseWithError(c, "move node failed", err)
	}
	return h.NewResponseWithData(c, nil)
}

// NodeMoveNav
//
//	@Summary		Move Node to Nav
//	@Description	Move node (and all its descendants if folder) to a different nav. A moved
//	@Description	node whose parent stays behind goes to the top level (open, if it inherits).
//	@Description	A move that widens access answers code 40010 like /api/v1/node/move.
//	@Tags			node
//	@Accept			json
//	@Produce		json
//	@Security		bearerAuth
//	@Param			body	body		v1.NodeMoveNavReq	true	"Move Node Nav"
//	@Success		200		{object}	domain.Response
//	@Router			/api/v1/node/move/nav [post]
func (h *NodeHandler) NodeMoveNav(c echo.Context) error {
	req := &v1.NodeMoveNavReq{}
	if err := c.Bind(req); err != nil {
		return h.NewResponseWithError(c, "request body is invalid", err)
	}
	if err := c.Validate(req); err != nil {
		return h.NewResponseWithError(c, "validate request body failed", err)
	}
	ctx := c.Request().Context()
	if err := h.usecase.MoveNodeNav(ctx, req); err != nil {
		if handled, respErr := h.aclErrorResponse(c, err); handled {
			return respErr
		}
		return h.NewResponseWithError(c, "move node nav failed", err)
	}
	return h.NewResponseWithData(c, nil)
}

// SummaryNode
//
//	@Summary		Summary Node 异步后台生成
//	@Description	Summary Node
//	@Tags			node
//	@Accept			json
//	@Produce		json
//	@Security		bearerAuth
//	@Param			body	body		domain.NodeSummaryReq	true	"Summary Node"
//	@Success		200		{object}	domain.Response
//	@Router			/api/v1/node/summary [post]
func (h *NodeHandler) SummaryNode(c echo.Context) error {
	req := &domain.NodeSummaryReq{}
	if err := c.Bind(req); err != nil {
		return h.NewResponseWithError(c, "request body is invalid", err)
	}
	if err := c.Validate(req); err != nil {
		return h.NewResponseWithError(c, "validate request body failed", err)
	}
	ctx := c.Request().Context()
	err := h.usecase.SummaryNode(ctx, req)
	if err != nil {
		if errors.Is(err, domain.ErrModelNotConfigured) {
			return h.NewResponseWithError(c, "请前往管理后台，点击右上角的“系统设置”配置推理大模型。", err)
		}
		return h.NewResponseWithError(c, "summary node failed", err)
	}
	return h.NewResponseWithData(c, nil)
}

// SummaryNodeStream
//
//	@Summary		Stream Summary Node
//	@Description	Stream Summary Node for single document
//	@Tags			node
//	@Accept			json
//	@Produce		text/event-stream
//	@Security		bearerAuth
//	@Param			body	body		domain.NodeSummaryReq	true	"Summary Node"
//	@Success		200		{string}	string					"SSE stream"
//	@Router			/api/v1/node/summary/stream [post]
func (h *NodeHandler) SummaryNodeStream(c echo.Context) error {
	req := &domain.NodeSummaryReq{}
	if err := c.Bind(req); err != nil {
		return h.NewResponseWithError(c, "request body is invalid", err)
	}
	if err := c.Validate(req); err != nil {
		return h.NewResponseWithError(c, "validate request body failed", err)
	}
	if len(req.IDs) != 1 {
		return h.NewResponseWithError(c, "stream summary only supports single node", nil)
	}
	ctx := c.Request().Context()

	c.Response().Header().Set("Content-Type", "text/event-stream")
	c.Response().Header().Set("Cache-Control", "no-cache")
	c.Response().Header().Set("Connection", "keep-alive")
	c.Response().Header().Set("Transfer-Encoding", "chunked")

	err := h.usecase.StreamSummaryNode(ctx, req, func(ctx context.Context, dataType, chunk string) error {
		return h.writeSSEEvent(c, domain.SSEEvent{Type: dataType, Content: chunk})
	})
	if err != nil {
		msg := "summary node failed"
		if errors.Is(err, domain.ErrModelNotConfigured) {
			msg = "请前往管理后台，点击右上角的“系统设置”配置推理大模型。"
		}
		if writeErr := h.writeSSEEvent(c, domain.SSEEvent{Type: "error", Content: msg, Error: err.Error()}); writeErr != nil {
			return writeErr
		}
		return nil
	}
	return h.writeSSEEvent(c, domain.SSEEvent{Type: "done"})
}

func (h *NodeHandler) writeSSEEvent(c echo.Context, data any) error {
	jsonContent, err := json.Marshal(data)
	if err != nil {
		return err
	}

	sseMessage := fmt.Sprintf("data: %s\n\n", string(jsonContent))
	if _, err := c.Response().Write([]byte(sseMessage)); err != nil {
		return err
	}
	c.Response().Flush()
	return nil
}

// RecommendNodes
//
//	@Summary		Recommend Nodes
//	@Description	Recommend Nodes
//	@Tags			node
//	@Accept			json
//	@Produce		json
//	@Security		bearerAuth
//	@Param			query	query		domain.GetRecommendNodeListReq	true	"Recommend Nodes"
//	@Success		200		{object}	domain.PWResponse{data=[]domain.RecommendNodeListResp}
//	@Router			/api/v1/node/recommend_nodes [get]
func (h *NodeHandler) RecommendNodes(c echo.Context) error {
	var req domain.GetRecommendNodeListReq
	if err := c.Bind(&req); err != nil {
		return h.NewResponseWithError(c, "request params is invalid", err)
	}
	if err := c.Validate(req); err != nil {
		return h.NewResponseWithError(c, "validate request params failed", err)
	}
	if len(req.NodeIDs) == 0 && len(req.NavIds) == 0 {
		return h.NewResponseWithError(c, "node_ids or nav_ids is required", nil)
	}
	ctx := c.Request().Context()
	nodes, err := h.usecase.GetRecommendNodeList(ctx, &req)
	if err != nil {
		return h.NewResponseWithError(c, "get recommend nodes failed", err)
	}
	return h.NewResponseWithData(c, nodes)
}

// BatchMoveNode
//
//	@Summary		Batch Move Node
//	@Description	Batch Move Node. Permissions follow like /api/v1/node/move; a move that
//	@Description	widens access answers code 40010 with the impact unless confirm_widen is
//	@Description	the impact's token.
//	@Tags			node
//	@Accept			json
//	@Produce		json
//	@Security		bearerAuth
//	@Param			body	body		domain.BatchMoveReq	true	"Batch Move Node"
//	@Success		200		{object}	domain.Response
//	@Router			/api/v1/node/batch_move [post]
func (h *NodeHandler) BatchMoveNode(c echo.Context) error {
	req := &domain.BatchMoveReq{}
	if err := c.Bind(req); err != nil {
		return h.NewResponseWithError(c, "request body is invalid", err)
	}
	if err := c.Validate(req); err != nil {
		return h.NewResponseWithError(c, "validate request body failed", err)
	}
	ctx := c.Request().Context()
	if err := h.usecase.BatchMoveNode(ctx, req); err != nil {
		if handled, respErr := h.aclErrorResponse(c, err); handled {
			return respErr
		}
		if errors.Is(err, domain.ErrInvalidParentNode) {
			return h.NewResponseWithError(c, "上级目录无效：必须是本知识库中的文件夹，且不能是被移动的文档或其子节点", nil)
		}
		return h.NewResponseWithError(c, "batch move node failed", err)
	}
	return h.NewResponseWithData(c, nil)
}

// NodePermission 文档授权信息获取
//
//	@Tags			NodePermission
//	@Summary		文档授权信息获取
//	@Description	文档授权信息获取：当前生效的档位和用户组，以及是否继承、继承自哪个文件夹
//	@ID				v1-NodePermission
//	@Accept			json
//	@Produce		json
//	@Security		bearerAuth
//	@Param			param	query		v1.NodePermissionReq	true	"para"
//	@Success		200		{object}	domain.Response{data=v1.NodePermissionResp}
//	@Router			/api/v1/node/permission [get]
func (h *NodeHandler) NodePermission(c echo.Context) error {
	var req v1.NodePermissionReq
	if err := c.Bind(&req); err != nil {
		return h.NewResponseWithError(c, "request params is invalid", err)
	}

	if err := c.Validate(req); err != nil {
		return h.NewResponseWithError(c, "validate request params failed", err)
	}

	ctx := c.Request().Context()
	release, err := h.usecase.GetNodePermissionsByID(ctx, req.ID, req.KbId)
	if err != nil {
		return h.NewResponseWithError(c, "get node permission detail failed", err)
	}
	return h.NewResponseWithData(c, release)
}

// NodePermissionEdit 文档授权信息更新
//
//	@Tags			NodePermission
//	@Summary		文档授权信息更新
//	@Description	设置文档和文件夹的权限（继承上级或自定义）。三项档位和用户组在一个事务里写入，
//	@Description	继承它们的下级同时更新。档位只能是 open、partial、closed；partial 不选用户组表示谁都不能。
//	@Description	访问范围会变大时返回 code 40010 和影响（domain.NodeACLImpact），不做修改；把影响里的 token
//	@Description	放进 confirm_widen 重发才执行。放大的范围和确认时不一致（例如期间文件夹里新增了文档）会再次返回 40010。
//	@Description	只缩小范围的修改不受单次 2000 个的上限限制。
//	@ID				v1-NodePermissionEdit
//	@Accept			json
//	@Produce		json
//	@Security		bearerAuth
//	@Param			param	body		v1.NodePermissionEditReq	true	"para"
//	@Success		200		{object}	domain.Response{data=v1.NodePermissionEditResp}
//	@Router			/api/v1/node/permission/edit [patch]
func (h *NodeHandler) NodePermissionEdit(c echo.Context) error {
	var req v1.NodePermissionEditReq
	if err := c.Bind(&req); err != nil {
		return h.NewResponseWithError(c, "request params is invalid", err)
	}

	if err := c.Validate(req); err != nil {
		return h.NewResponseWithError(c, "validate request params failed", err)
	}

	ctx := c.Request().Context()
	change, err := h.usecase.NodePermissionsEdit(ctx, req)
	if err != nil {
		if handled, respErr := h.aclErrorResponse(c, err); handled {
			return respErr
		}
		if errors.Is(err, domain.ErrInvalidAuthGroup) {
			return h.NewResponseWithError(c, "用户组无效：只能选择本知识库的用户组", nil)
		}
		if errors.Is(err, domain.ErrInvalidNodePermission) {
			return h.NewResponseWithError(c, "权限取值无效：每项须为完全开放、部分开放或完全禁止", nil)
		}
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return h.NewResponseWithError(c, "文档不存在或已被删除", nil)
		}
		return h.NewResponseWithError(c, "update node permission failed", err)
	}
	return h.NewResponseWithData(c, v1.NodePermissionEditResp{Changed: change.Impact.Changed})
}

// aclErrorResponse answers the permission recompute errors a user can act
// on: a change that widens access (code 40010 with the impact, so the page
// can ask for confirmation) and a change touching too many documents.
func (h *NodeHandler) aclErrorResponse(c echo.Context, err error) (bool, error) {
	var widen *domain.NodeACLWidenError
	switch {
	case errors.As(err, &widen):
		resp := domain.ErrCodeNodeACLWiden
		resp.Data = widen.Impact
		return true, c.JSON(http.StatusOK, domain.PWResponse(resp))
	case errors.Is(err, domain.ErrNodeACLTooManyChanges):
		return true, h.NewResponseWithError(c, tooManyACLChangesMessage(err), nil)
	}
	return false, nil
}

// tooManyACLChangesMessage explains a refusal for touching too many
// documents. The limit counts every document the change touches, also the
// narrowed ones, once one of them widens: a mixed change is told so, with
// the way out (narrowing alone is not limited).
func tooManyACLChangesMessage(err error) string {
	var tm *domain.NodeACLTooManyError
	if errors.As(err, &tm) && tm.Widened < tm.Changed {
		return fmt.Sprintf("这次改动共涉及 %d 个文档或文件夹（其中 %d 个访问范围会变大），"+
			"超过了含放大的改动一次最多 %d 个的上限（按总数计，收紧的也算在内）。"+
			"请把收紧和放开分开操作：只收紧的改动不限数量，放开的部分再分批调整。",
			tm.Changed, tm.Widened, domain.MaxNodeACLChanges)
	}
	if tm != nil {
		return fmt.Sprintf("这次改动会放大 %d 个文档或文件夹的访问范围，超过了一次最多 %d 个的上限，请分批调整。",
			tm.Changed, domain.MaxNodeACLChanges)
	}
	return fmt.Sprintf("一次放大访问范围的改动最多涉及 %d 个文档或文件夹，请分批调整。", domain.MaxNodeACLChanges)
}

// NodeRestudy 文档重新学习
//
//	@Tags			Node
//	@Summary		文档重新学习
//	@Description	文档重新学习
//	@ID				v1-NodeRestudy
//	@Accept			json
//	@Produce		json
//	@Security		bearerAuth
//	@Param			param	body		v1.NodeRestudyReq	true	"para"
//	@Success		200		{object}	domain.Response{data=v1.NodeRestudyResp}
//	@Router			/api/v1/node/restudy [post]
func (h *NodeHandler) NodeRestudy(c echo.Context) error {
	var req v1.NodeRestudyReq
	if err := c.Bind(&req); err != nil {
		return h.NewResponseWithError(c, "request params is invalid", err)
	}

	if err := c.Validate(req); err != nil {
		return h.NewResponseWithError(c, "validate request params failed", err)
	}

	if err := h.usecase.NodeRestudy(c.Request().Context(), &req); err != nil {
		return h.NewResponseWithError(c, err.Error(), err)
	}

	return h.NewResponseWithData(c, nil)
}
