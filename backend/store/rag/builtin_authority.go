package rag

import (
	"context"
	"fmt"

	"gorm.io/gorm"

	"github.com/chaitin/panda-wiki/consts"
	"github.com/chaitin/panda-wiki/domain"
	"github.com/chaitin/panda-wiki/store/rag/builtin"
)

// releaseAuthority answers from node_releases, nodes and node_auth_groups —
// the records PandaWiki itself serves documents from — which retrieval
// documents are still published and who may see them. The retrieval tables
// are a copy kept in sync by queue messages, and a lost message must not
// leave a deleted or restricted document answerable.
//
// A retrieval document belongs to a node release either through
// node_releases.doc_id or, while the release is being indexed and doc_id is
// not written yet, through its id (documents are keyed by the release id).
// Only the newest indexed release of a node counts; a newer release still
// being indexed does not hide the current one.
type releaseAuthority struct {
	db *gorm.DB
}

var _ builtin.Authority = (*releaseAuthority)(nil)

const authorityBatch = 500

func (a *releaseAuthority) kbID(ctx context.Context, datasetID string) (string, error) {
	var ids []string
	if err := a.db.WithContext(ctx).Model(&domain.KnowledgeBase{}).
		Where("dataset_id = ?", datasetID).Limit(1).Pluck("id", &ids).Error; err != nil {
		return "", fmt.Errorf("find knowledge base of dataset: %w", err)
	}
	if len(ids) == 0 {
		return "", nil
	}
	return ids[0], nil
}

type releaseRow struct {
	ID          string
	DocID       string
	NodeID      string
	Permissions domain.NodePermissions
}

func (a *releaseAuthority) DocACLs(ctx context.Context, datasetID string, docIDs []string) (map[string]builtin.DocACL, error) {
	out := map[string]builtin.DocACL{}
	if len(docIDs) == 0 {
		return out, nil
	}
	kb, err := a.kbID(ctx, datasetID)
	if err != nil || kb == "" {
		return out, err // no knowledge base: nothing is published
	}
	for start := 0; start < len(docIDs); start += authorityBatch {
		batch := docIDs[start:min(start+authorityBatch, len(docIDs))]
		var rows []releaseRow
		if err := a.db.WithContext(ctx).Raw(`
SELECT r.id, r.doc_id, r.node_id, n.permissions
FROM node_releases r JOIN nodes n ON n.id = r.node_id
WHERE r.kb_id = ? AND (r.doc_id IN ? OR r.id IN ?)
  AND NOT EXISTS (
    SELECT 1 FROM node_releases r2
    WHERE r2.node_id = r.node_id AND r2.id <> r.id AND r2.doc_id <> ''
      AND (r2.updated_at > r.updated_at OR (r2.updated_at = r.updated_at AND r2.id > r.id)))`,
			kb, batch, batch).Scan(&rows).Error; err != nil {
			return nil, fmt.Errorf("read published releases: %w", err)
		}
		var partial []string
		for _, r := range rows {
			if r.Permissions.Answerable == consts.NodeAccessPermPartial {
				partial = append(partial, r.NodeID)
			}
		}
		groups := map[string][]int{}
		if len(partial) > 0 {
			var ag []domain.NodeAuthGroup
			// only groups of this knowledge base (a row linking another
			// knowledge base's group grants nothing)
			if err := a.db.WithContext(ctx).Model(&domain.NodeAuthGroup{}).
				Select("node_auth_groups.*").
				Joins("JOIN auth_groups ON auth_groups.id = node_auth_groups.auth_group_id AND auth_groups.kb_id = ?", kb).
				Where("node_auth_groups.node_id IN ? AND node_auth_groups.perm = ?", partial, consts.NodePermNameAnswerable).
				Find(&ag).Error; err != nil {
				return nil, fmt.Errorf("read node groups: %w", err)
			}
			for _, g := range ag {
				groups[g.NodeID] = append(groups[g.NodeID], g.AuthGroupID)
			}
		}
		for _, r := range rows {
			acl := answerableACL(r.Permissions.Answerable, groups[r.NodeID])
			if r.DocID != "" {
				out[r.DocID] = acl
			}
			out[r.ID] = acl
		}
	}
	return out, nil
}

// answerableACL mirrors NodeRepository.GetNodeAuthGroupIdsByNodeId: open is
// everyone, partial is the listed groups, anything else (closed, empty,
// unknown) is nobody.
func answerableACL(perm consts.NodeAccessPerm, groups []int) builtin.DocACL {
	switch perm {
	case consts.NodeAccessPermOpen:
		return builtin.DocACL{Open: true}
	case consts.NodeAccessPermPartial:
		if groups == nil {
			groups = []int{}
		}
		return builtin.DocACL{Groups: groups}
	}
	return builtin.DocACL{Groups: []int{}}
}
