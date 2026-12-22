package v1

import "github.com/chaitin/panda-wiki/domain"

// UpdateNodeDetailResp is the draft after PUT /api/v1/node/detail.
type UpdateNodeDetailResp struct {
	// Version: draft version after the update; use it as the next
	// base_version (only meaningful when base_version was sent: without it
	// the update was not checked and the draft may contain other people's
	// changes the caller has not seen)
	Version string `json:"version"`
	// Changed: the title, body or content type changed
	Changed bool `json:"changed"`
}

// NodeDraftConflictResp is the data of a conflict response
// (code domain.ErrCodeNodeDraftConflict).
type NodeDraftConflictResp = domain.NodeDraftConflict

type NodeDraftSnapshotListReq struct {
	KbID   string `query:"kb_id" json:"kb_id" validate:"required"`
	NodeID string `query:"node_id" json:"node_id" validate:"required"`
}

type NodeDraftSnapshotDetailReq struct {
	KbID   string `query:"kb_id" json:"kb_id" validate:"required"`
	NodeID string `query:"node_id" json:"node_id" validate:"required"`
	// ID: snapshot id
	ID int64 `query:"id" json:"id" validate:"required,min=1"`
}

type NodeDraftSnapshotRestoreReq struct {
	KbID   string `json:"kb_id" validate:"required"`
	NodeID string `json:"node_id" validate:"required"`
	// SnapshotID: id of the snapshot to restore (an item of the list)
	SnapshotID int64 `json:"snapshot_id" validate:"required,min=1"`
	// BaseVersion: the draft version the caller last read; the restore is
	// refused with a conflict when the draft changed since
	BaseVersion string `json:"base_version" validate:"required"`
}

type NodeDraftReleaseRestoreReq struct {
	KbID   string `json:"kb_id" validate:"required"`
	NodeID string `json:"node_id" validate:"required"`
	// ReleaseID: id of the published version (node release) to restore
	ReleaseID string `json:"release_id" validate:"required"`
	// BaseVersion: the draft version the caller last read; the restore is
	// refused with a conflict when the draft changed since
	BaseVersion string `json:"base_version" validate:"required"`
}

// NodeDraftSnapshotRestoreResp is the draft after a restore.
type NodeDraftSnapshotRestoreResp struct {
	// Version: draft version after the restore
	Version string `json:"version"`
	// SnapshotID: the snapshot taken of the replaced draft (0 when the draft
	// already was the restored content, or already kept)
	SnapshotID int64 `json:"snapshot_id"`
}
