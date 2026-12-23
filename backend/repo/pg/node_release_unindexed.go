package pg

import (
	"context"
	"fmt"
	"time"

	"github.com/chaitin/panda-wiki/domain"
)

// UnindexedVersion is a node version of a live release that the retrieval
// index does not have.
type UnindexedVersion struct {
	ID        string
	KBID      string
	UpdatedAt time.Time // when it was published
	// RagInfo of the node: what the consumer last reported, maybe about an
	// earlier version
	RagInfo domain.RagInfo
}

// ListUnindexedVersions lists the document versions published after since
// and before before that are in the live release of their knowledge base and
// were never indexed (no doc_id). Knowledge bases without a release after
// since are not looked at.
func (r *NodeRepository) ListUnindexedVersions(ctx context.Context, since, before time.Time) ([]UnindexedVersion, error) {
	db := r.db.WithContext(ctx)
	var releases []domain.KBRelease
	if err := db.Model(&domain.KBRelease{}).
		Select("id, kb_id").
		Where("created_at > ?", since).
		Order("created_at").
		Find(&releases).Error; err != nil {
		return nil, fmt.Errorf("list releases: %w", err)
	}
	live := map[string]string{} // knowledge base -> its newest release
	for _, release := range releases {
		live[release.KBID] = release.ID
	}
	var out []UnindexedVersion
	for _, releaseID := range live {
		var versions []UnindexedVersion
		if err := db.Model(&domain.KBReleaseNodeRelease{}).
			Joins("JOIN node_releases ON node_releases.id = kb_release_node_releases.node_release_id").
			Joins("JOIN nodes ON nodes.id = node_releases.node_id").
			Where("kb_release_node_releases.release_id = ?", releaseID).
			Where("node_releases.type = ?", domain.NodeTypeDocument).
			Where("node_releases.doc_id = ''").
			Where("node_releases.updated_at > ? AND node_releases.updated_at < ?", since, before).
			Select("node_releases.id, node_releases.kb_id, node_releases.updated_at, nodes.rag_info").
			Find(&versions).Error; err != nil {
			return nil, fmt.Errorf("list versions of release %s: %w", releaseID, err)
		}
		out = append(out, versions...)
	}
	return out, nil
}
