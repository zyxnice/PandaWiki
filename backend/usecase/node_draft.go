package usecase

import (
	"context"

	v1 "github.com/chaitin/panda-wiki/api/node/v1"
	"github.com/chaitin/panda-wiki/domain"
)

// Draft snapshots of a document (domain/node_draft.go). The handler checks
// the document-management permission on kb_id; every repository query is
// limited to that knowledge base and node.

// ListDraftSnapshots lists the draft snapshots of node nodeID of kbID,
// newest first, without bodies.
func (u *NodeUsecase) ListDraftSnapshots(ctx context.Context, kbID, nodeID string) ([]*domain.NodeDraftSnapshotListItem, error) {
	return u.nodeRepo.ListNodeDraftSnapshots(ctx, kbID, nodeID)
}

// GetDraftSnapshot returns one draft snapshot with its body.
func (u *NodeUsecase) GetDraftSnapshot(ctx context.Context, kbID, nodeID string, id int64) (*domain.NodeDraftSnapshotDetail, error) {
	return u.nodeRepo.GetNodeDraftSnapshot(ctx, kbID, nodeID, id)
}

// RestoreDraftSnapshot copies a snapshot back into the draft (not
// published) after the version check; the replaced draft is kept as a
// snapshot first.
func (u *NodeUsecase) RestoreDraftSnapshot(ctx context.Context, req *v1.NodeDraftSnapshotRestoreReq, userID string) (*v1.NodeDraftSnapshotRestoreResp, error) {
	res, err := u.nodeRepo.RestoreNodeDraftSnapshot(ctx, &domain.NodeDraftRestore{
		KBID:        req.KbID,
		NodeID:      req.NodeID,
		SnapshotID:  req.SnapshotID,
		UserID:      userID,
		BaseVersion: req.BaseVersion,
	})
	if err != nil {
		return nil, err
	}
	return &v1.NodeDraftSnapshotRestoreResp{Version: res.Version, SnapshotID: res.SnapshotID}, nil
}

// RestoreDraftFromRelease copies a published version into the draft (not
// published), with the same version check and snapshot as a snapshot
// restore.
func (u *NodeUsecase) RestoreDraftFromRelease(ctx context.Context, req *v1.NodeDraftReleaseRestoreReq, userID string) (*v1.NodeDraftSnapshotRestoreResp, error) {
	res, err := u.nodeRepo.RestoreNodeDraftFromRelease(ctx, &domain.NodeDraftReleaseRestore{
		KBID:        req.KbID,
		NodeID:      req.NodeID,
		ReleaseID:   req.ReleaseID,
		UserID:      userID,
		BaseVersion: req.BaseVersion,
	})
	if err != nil {
		return nil, err
	}
	return &v1.NodeDraftSnapshotRestoreResp{Version: res.Version, SnapshotID: res.SnapshotID}, nil
}

// ListNodeReleases lists the published versions of node nodeID of kbID,
// newest first (at most domain.NodeReleaseListLimit), without bodies. The
// handler checks the document-management permission on kbID.
func (u *NodeUsecase) ListNodeReleases(ctx context.Context, kbID, nodeID string) ([]*domain.NodeReleaseListItem, error) {
	return u.nodeRepo.ListNodeReleases(ctx, kbID, nodeID)
}

// GetNodeRelease returns one published version of node nodeID of kbID with
// its body.
func (u *NodeUsecase) GetNodeRelease(ctx context.Context, kbID, nodeID, id string) (*domain.NodeReleaseDetail, error) {
	return u.nodeRepo.GetNodeRelease(ctx, kbID, nodeID, id)
}

// WroteEarlierDraft: see NodeRepository.WroteEarlierDraft.
func (u *NodeUsecase) WroteEarlierDraft(ctx context.Context, kbID, nodeID, userID, created string) (bool, error) {
	return u.nodeRepo.WroteEarlierDraft(ctx, kbID, nodeID, userID, created)
}
