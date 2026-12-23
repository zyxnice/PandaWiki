package v1

// NodeReleaseListReq lists the published versions of a document.
type NodeReleaseListReq struct {
	KbID   string `query:"kb_id" json:"kb_id" validate:"required"`
	NodeID string `query:"node_id" json:"node_id" validate:"required"`
}

// NodeReleaseDetailReq reads one published version of a document.
type NodeReleaseDetailReq struct {
	KbID string `query:"kb_id" json:"kb_id" validate:"required"`
	// NodeID: the document the version must belong to
	NodeID string `query:"node_id" json:"node_id" validate:"required"`
	// ID: the version (an id of the list)
	ID string `query:"id" json:"id" validate:"required"`
}
