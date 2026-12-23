package v1

import (
	"errors"
	"net/http"

	"github.com/labstack/echo/v4"
	"gorm.io/gorm"

	v1 "github.com/chaitin/panda-wiki/api/node/v1"
	"github.com/chaitin/panda-wiki/domain"
)

// draftErrorResponse answers the draft errors a user can act on: a version
// conflict (code 40009 with the current state, so the editor can show who
// changed the document) and missing documents or snapshots.
func (h *NodeHandler) draftErrorResponse(c echo.Context, err error) (bool, error) {
	var conflict *domain.NodeDraftConflictError
	switch {
	case errors.As(err, &conflict):
		resp := domain.ErrCodeNodeDraftConflict
		resp.Data = conflict.Conflict
		return true, c.JSON(http.StatusOK, domain.PWResponse(resp))
	case errors.Is(err, gorm.ErrRecordNotFound):
		return true, h.NewResponseWithError(c, "文档不存在或已被删除", nil)
	case errors.Is(err, domain.ErrNodeDraftSnapshotNotFound):
		return true, h.NewResponseWithError(c, "草稿记录不存在或已过期", nil)
	case errors.Is(err, domain.ErrNodeReleaseNotFound):
		return true, h.NewResponseWithError(c, "该发布版本不存在", nil)
	case errors.Is(err, domain.ErrNodeDraftFolder):
		return true, h.NewResponseWithError(c, "文件夹没有草稿", nil)
	}
	return false, nil
}

// ListDraftSnapshots
//
//	@Summary		List draft snapshots
//	@Description	Draft snapshots of a document, newest first, without bodies. A snapshot
//	@Description	is the draft as it was just before a save replaced it (kept per document:
//	@Description	newest 50, at most 64 MiB, 30 days).
//	@Tags			node
//	@Produce		json
//	@Security		bearerAuth
//	@Param			param	query		v1.NodeDraftSnapshotListReq	true	"document"
//	@Success		200		{object}	domain.PWResponse{data=[]domain.NodeDraftSnapshotListItem}
//	@Router			/api/v1/node/draft/snapshot/list [get]
func (h *NodeHandler) ListDraftSnapshots(c echo.Context) error {
	var req v1.NodeDraftSnapshotListReq
	if err := c.Bind(&req); err != nil {
		return h.NewResponseWithError(c, "invalid request", err)
	}
	if err := c.Validate(&req); err != nil {
		return h.NewResponseWithError(c, "validate request failed", err)
	}
	items, err := h.usecase.ListDraftSnapshots(c.Request().Context(), req.KbID, req.NodeID)
	if err != nil {
		if handled, respErr := h.draftErrorResponse(c, err); handled {
			return respErr
		}
		return h.NewResponseWithError(c, "list draft snapshots failed", err)
	}
	return h.NewResponseWithData(c, items)
}

// GetDraftSnapshot
//
//	@Summary		Get a draft snapshot
//	@Description	One draft snapshot of a document, with its body.
//	@Tags			node
//	@Produce		json
//	@Security		bearerAuth
//	@Param			param	query		v1.NodeDraftSnapshotDetailReq	true	"snapshot"
//	@Success		200		{object}	domain.PWResponse{data=domain.NodeDraftSnapshotDetail}
//	@Router			/api/v1/node/draft/snapshot/detail [get]
func (h *NodeHandler) GetDraftSnapshot(c echo.Context) error {
	var req v1.NodeDraftSnapshotDetailReq
	if err := c.Bind(&req); err != nil {
		return h.NewResponseWithError(c, "invalid request", err)
	}
	if err := c.Validate(&req); err != nil {
		return h.NewResponseWithError(c, "validate request failed", err)
	}
	item, err := h.usecase.GetDraftSnapshot(c.Request().Context(), req.KbID, req.NodeID, req.ID)
	if err != nil {
		if handled, respErr := h.draftErrorResponse(c, err); handled {
			return respErr
		}
		return h.NewResponseWithError(c, "get draft snapshot failed", err)
	}
	return h.NewResponseWithData(c, item)
}

// RestoreDraftSnapshot
//
//	@Summary		Restore a draft snapshot
//	@Description	Copies the snapshot's title, body and content type into the document's
//	@Description	draft. Nothing is published; position, nav, permissions, emoji and summary
//	@Description	stay. The current draft is kept as a snapshot first. Refused with code
//	@Description	40009 (data=v1.NodeDraftConflictResp) when the draft is no longer
//	@Description	base_version.
//	@Tags			node
//	@Accept			json
//	@Produce		json
//	@Security		bearerAuth
//	@Param			body	body		v1.NodeDraftSnapshotRestoreReq	true	"restore"
//	@Success		200		{object}	domain.PWResponse{data=v1.NodeDraftSnapshotRestoreResp}
//	@Router			/api/v1/node/draft/snapshot/restore [post]
func (h *NodeHandler) RestoreDraftSnapshot(c echo.Context) error {
	ctx := c.Request().Context()
	authInfo := domain.GetAuthInfoFromCtx(ctx)
	if authInfo == nil {
		return h.NewResponseWithError(c, "authInfo not found in context", nil)
	}
	var req v1.NodeDraftSnapshotRestoreReq
	if err := c.Bind(&req); err != nil {
		return h.NewResponseWithError(c, "invalid request", err)
	}
	if err := c.Validate(&req); err != nil {
		return h.NewResponseWithError(c, "validate request failed", err)
	}
	res, err := h.usecase.RestoreDraftSnapshot(ctx, &req, authInfo.UserId)
	if err != nil {
		if handled, respErr := h.draftErrorResponse(c, err); handled {
			return respErr
		}
		return h.NewResponseWithError(c, "restore draft snapshot failed", err)
	}
	return h.NewResponseWithData(c, res)
}

// RestoreDraftFromRelease
//
//	@Summary		Restore a published version into the draft
//	@Description	Copies the title, body, content type, emoji and summary of a published
//	@Description	version of the document (node release) into its draft, like a draft
//	@Description	snapshot restore: nothing is published, position, nav and permissions
//	@Description	stay, the current draft is kept as a snapshot first, and the restore is
//	@Description	refused with code 40009 (data=v1.NodeDraftConflictResp) when the draft is
//	@Description	no longer base_version.
//	@Tags			node
//	@Accept			json
//	@Produce		json
//	@Security		bearerAuth
//	@Param			body	body		v1.NodeDraftReleaseRestoreReq	true	"restore"
//	@Success		200		{object}	domain.PWResponse{data=v1.NodeDraftSnapshotRestoreResp}
//	@Router			/api/v1/node/draft/release/restore [post]
func (h *NodeHandler) RestoreDraftFromRelease(c echo.Context) error {
	ctx := c.Request().Context()
	authInfo := domain.GetAuthInfoFromCtx(ctx)
	if authInfo == nil {
		return h.NewResponseWithError(c, "authInfo not found in context", nil)
	}
	var req v1.NodeDraftReleaseRestoreReq
	if err := c.Bind(&req); err != nil {
		return h.NewResponseWithError(c, "invalid request", err)
	}
	if err := c.Validate(&req); err != nil {
		return h.NewResponseWithError(c, "validate request failed", err)
	}
	res, err := h.usecase.RestoreDraftFromRelease(ctx, &req, authInfo.UserId)
	if err != nil {
		if handled, respErr := h.draftErrorResponse(c, err); handled {
			return respErr
		}
		return h.NewResponseWithError(c, "restore release into draft failed", err)
	}
	return h.NewResponseWithData(c, res)
}
