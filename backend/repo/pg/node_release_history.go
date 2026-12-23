package pg

import (
	"context"
	"time"

	"github.com/samber/lo"
	"gorm.io/gorm"

	"github.com/chaitin/panda-wiki/domain"
)

// Release history of a document (domain/node_release_history.go). Both
// queries are limited to the knowledge base and the document, and join the
// live document: versions of a deleted document (moved to
// node_release_backup) or recorded under another knowledge base are never
// returned. Nothing here writes node_releases.

// nodeReleaseColumns: everything but the body. NULL columns of old rows
// read as "".
const nodeReleaseColumns = "nr.id, nr.node_id, COALESCE(nr.name, '') AS name, nr.meta, " +
	"COALESCE(nr.editor_id, '') AS editor_id, COALESCE(e.account, '') AS editor_account, " +
	"COALESCE(nr.publisher_id, '') AS publisher_id, COALESCE(p.account, '') AS publisher_account, " +
	"COALESCE(n.creator_id, '') AS creator_id, COALESCE(c.account, '') AS creator_account, nr.updated_at"

func (r *NodeRepository) nodeReleaseQuery(ctx context.Context, kbID, nodeID string) *gorm.DB {
	return r.db.WithContext(ctx).
		Table("node_releases AS nr").
		Joins("JOIN nodes n ON n.id = nr.node_id AND n.kb_id = nr.kb_id").
		Joins("LEFT JOIN users e ON e.id = nr.editor_id").
		Joins("LEFT JOIN users p ON p.id = nr.publisher_id").
		Joins("LEFT JOIN users c ON c.id = n.creator_id").
		Where("nr.node_id = ?", nodeID).
		Where("nr.kb_id = ?", kbID)
}

// ListNodeReleases lists the newest domain.NodeReleaseListLimit published
// versions of node nodeID of kbID, newest first (updated_at, then id, both
// descending: the order that decides the live version), without bodies.
// gorm.ErrRecordNotFound when the node is not one of kbID.
func (r *NodeRepository) ListNodeReleases(ctx context.Context, kbID, nodeID string) ([]*domain.NodeReleaseListItem, error) {
	var ids []string
	if err := r.db.WithContext(ctx).Model(&domain.Node{}).
		Where("id = ?", nodeID).Where("kb_id = ?", kbID).
		Limit(1).Pluck("id", &ids).Error; err != nil {
		return nil, err
	}
	if len(ids) == 0 {
		return nil, gorm.ErrRecordNotFound
	}
	items := make([]*domain.NodeReleaseListItem, 0)
	// index (node_id, updated_at): reads only the newest rows of this node
	if err := r.nodeReleaseQuery(ctx, kbID, nodeID).
		Select(nodeReleaseColumns).
		Order("nr.updated_at DESC, nr.id DESC").
		Limit(domain.NodeReleaseListLimit).
		Scan(&items).Error; err != nil {
		return nil, err
	}
	if err := r.fillNodeReleaseNames(ctx, kbID, nodeID, items); err != nil {
		return nil, err
	}
	return items, nil
}

// GetNodeRelease returns published version id of node nodeID of kbID with
// its body; domain.ErrNodeReleaseNotFound when it is not a version of that
// node in that knowledge base (or the node is gone).
func (r *NodeRepository) GetNodeRelease(ctx context.Context, kbID, nodeID, id string) (*domain.NodeReleaseDetail, error) {
	var items []*domain.NodeReleaseDetail
	if err := r.nodeReleaseQuery(ctx, kbID, nodeID).
		Select(nodeReleaseColumns+", COALESCE(nr.content, '') AS content").
		Where("nr.id = ?", id).
		Limit(1).
		Scan(&items).Error; err != nil {
		return nil, err
	}
	if len(items) == 0 {
		return nil, domain.ErrNodeReleaseNotFound
	}
	if err := r.fillNodeReleaseNames(ctx, kbID, nodeID, []*domain.NodeReleaseListItem{&items[0].NodeReleaseListItem}); err != nil {
		return nil, err
	}
	return items[0], nil
}

// fillNodeReleaseNames sets the name and message of the knowledge base
// release that first contained each version. Two queries whatever the
// number of versions: kb_release_node_releases has one row per document
// per knowledge base release, so the rows of this node are read through
// its node_id index and the earliest one per version is kept; then the
// releases by primary key.
func (r *NodeRepository) fillNodeReleaseNames(ctx context.Context, kbID, nodeID string, items []*domain.NodeReleaseListItem) error {
	if len(items) == 0 {
		return nil
	}
	versionIDs := lo.Map(items, func(it *domain.NodeReleaseListItem, _ int) string { return it.ID })
	var links []struct {
		NodeReleaseID string
		ReleaseID     string
		CreatedAt     *time.Time
	}
	if err := r.db.WithContext(ctx).Model(&domain.KBReleaseNodeRelease{}).
		Select("node_release_id, release_id, created_at").
		Where("node_id = ?", nodeID).
		Where("kb_id = ?", kbID).
		Where("node_release_id IN ?", versionIDs).
		Find(&links).Error; err != nil {
		return err
	}
	// the earliest link per version (no created_at: after every dated one;
	// ties: the smaller release id, so the answer never changes)
	first := make(map[string]int, len(links))
	for i, l := range links {
		j, ok := first[l.NodeReleaseID]
		if !ok || linkBefore(l.CreatedAt, l.ReleaseID, links[j].CreatedAt, links[j].ReleaseID) {
			first[l.NodeReleaseID] = i
		}
	}
	if len(first) == 0 {
		return nil
	}
	releaseIDs := lo.Uniq(lo.MapToSlice(first, func(_ string, i int) string { return links[i].ReleaseID }))
	var releases []domain.KBRelease
	if err := r.db.WithContext(ctx).Model(&domain.KBRelease{}).
		Select("id, tag, message").
		Where("id IN ?", releaseIDs).
		Where("kb_id = ?", kbID).
		Find(&releases).Error; err != nil {
		return err
	}
	byID := lo.SliceToMap(releases, func(kr domain.KBRelease) (string, domain.KBRelease) { return kr.ID, kr })
	for _, it := range items {
		i, ok := first[it.ID]
		if !ok {
			continue
		}
		if kr, ok := byID[links[i].ReleaseID]; ok {
			it.ReleaseID, it.ReleaseName, it.ReleaseMessage = kr.ID, kr.Tag, kr.Message
		}
	}
	return nil
}

// linkBefore orders the links of a version: by time (unknown last), then by
// release id.
func linkBefore(at *time.Time, releaseID string, otherAt *time.Time, otherReleaseID string) bool {
	switch {
	case at != nil && otherAt != nil && !at.Equal(*otherAt):
		return at.Before(*otherAt)
	case at != nil && otherAt == nil:
		return true
	case at == nil && otherAt != nil:
		return false
	}
	return releaseID < otherReleaseID
}
