package v1

import (
	"github.com/labstack/echo/v4"

	v1 "github.com/chaitin/panda-wiki/api/node/v1"
)

// ListNodeReleases
//
//	@Summary		List the published versions of a document
//	@Description	Published versions of a document, newest first (at most 200), without
//	@Description	bodies, with the knowledge base release that first contained each. Only
//	@Description	for document managers of the knowledge base; never shown to visitors.
//	@Tags			node
//	@Produce		json
//	@Security		bearerAuth
//	@Param			param	query		v1.NodeReleaseListReq	true	"document"
//	@Success		200		{object}	domain.PWResponse{data=[]domain.NodeReleaseListItem}
//	@Router			/api/pro/v1/node/release/list [get]
func (h *NodeHandler) ListNodeReleases(c echo.Context) error {
	var req v1.NodeReleaseListReq
	if err := c.Bind(&req); err != nil {
		return h.NewResponseWithError(c, "invalid request", err)
	}
	if err := c.Validate(&req); err != nil {
		return h.NewResponseWithError(c, "validate request failed", err)
	}
	items, err := h.usecase.ListNodeReleases(c.Request().Context(), req.KbID, req.NodeID)
	if err != nil {
		if handled, respErr := h.draftErrorResponse(c, err); handled {
			return respErr
		}
		return h.NewResponseWithError(c, "list node releases failed", err)
	}
	return h.NewResponseWithData(c, items)
}

// GetNodeRelease
//
//	@Summary		Get a published version of a document
//	@Description	One published version of a document with its body. The version must
//	@Description	belong to node_id in kb_id.
//	@Tags			node
//	@Produce		json
//	@Security		bearerAuth
//	@Param			param	query		v1.NodeReleaseDetailReq	true	"version"
//	@Success		200		{object}	domain.PWResponse{data=domain.NodeReleaseDetail}
//	@Router			/api/pro/v1/node/release/detail [get]
func (h *NodeHandler) GetNodeRelease(c echo.Context) error {
	var req v1.NodeReleaseDetailReq
	if err := c.Bind(&req); err != nil {
		return h.NewResponseWithError(c, "invalid request", err)
	}
	if err := c.Validate(&req); err != nil {
		return h.NewResponseWithError(c, "validate request failed", err)
	}
	item, err := h.usecase.GetNodeRelease(c.Request().Context(), req.KbID, req.NodeID, req.ID)
	if err != nil {
		if handled, respErr := h.draftErrorResponse(c, err); handled {
			return respErr
		}
		return h.NewResponseWithError(c, "get node release failed", err)
	}
	return h.NewResponseWithData(c, item)
}
