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

// currentRelease is the id of a knowledge base's current release.
const currentRelease = "(SELECT id FROM kb_releases WHERE kb_id = ? ORDER BY created_at DESC LIMIT 1)"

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

// ListableDocs reads everything with one statement, whatever the number of
// groups. It decides which documents take one of the few places of a search
// result; what is shown is checked once more by the caller
// (usecase.ShareAccessUsecase, whose rules it repeats).
//
// The index hint: for more than some 60 documents MySQL 5.7 reads all
// versions of the knowledge base (idx_node_releases_kb_id) instead, which
// takes longer than looking up 500 documents.
func (a *releaseAuthority) ListableDocs(ctx context.Context, datasetID string, docIDs []string, groups []int) (map[string]bool, error) {
	out := map[string]bool{}
	if len(docIDs) == 0 {
		return out, nil
	}
	kb, err := a.kbID(ctx, datasetID)
	if err != nil || kb == "" {
		return out, err // no knowledge base: nothing is published
	}
	granted := "0"
	var grantArgs []any
	if len(groups) > 0 {
		// 1: answerable, 2: visitable, 3: both; only groups of this
		// knowledge base count
		granted = `(SELECT COALESCE(SUM(DISTINCT CASE g.perm WHEN ? THEN 1 WHEN ? THEN 2 ELSE 0 END), 0)
    FROM node_auth_groups g JOIN auth_groups ag ON ag.id = g.auth_group_id AND ag.kb_id = ?
    WHERE g.node_id = r.node_id AND g.auth_group_id IN ?)`
		grantArgs = []any{consts.NodePermNameAnswerable, consts.NodePermNameVisitable, kb, groups}
	}
	for start := 0; start < len(docIDs); start += authorityBatch {
		batch := docIDs[start:min(start+authorityBatch, len(docIDs))]
		var rows []struct {
			DocID       string
			Permissions domain.NodePermissions
			Granted     int
		}
		args := append(append([]any{}, grantArgs...), kb, batch, kb, kb, kb)
		if err := a.db.WithContext(ctx).Raw(`
SELECT STRAIGHT_JOIN r.doc_id, n.permissions, `+granted+` AS granted
FROM node_releases r FORCE INDEX (idx_node_releases_doc_id) JOIN nodes n ON n.id = r.node_id
WHERE r.kb_id = ? AND r.doc_id IN ?
  AND NOT EXISTS (
    SELECT 1 FROM node_releases r2
    WHERE r2.node_id = r.node_id AND r2.id <> r.id AND r2.doc_id <> ''
      AND (r2.updated_at > r.updated_at OR (r2.updated_at = r.updated_at AND r2.id > r.id)))
  AND (EXISTS (
    SELECT 1 FROM kb_release_node_releases k
    WHERE k.release_id = `+currentRelease+` AND k.node_release_id = r.id)
  OR EXISTS ( -- the release has another version of it; reads a row per release
    SELECT 1 FROM kb_release_node_releases k
    WHERE k.node_id = r.node_id AND k.kb_id = ? AND k.release_id = `+currentRelease+`))`,
			args...).Scan(&rows).Error; err != nil {
			return nil, fmt.Errorf("read listable documents: %w", err)
		}
		for _, r := range rows {
			allowed := func(perm consts.NodeAccessPerm, grant int) bool {
				return perm == consts.NodeAccessPermOpen || perm == consts.NodeAccessPermPartial && r.Granted&grant != 0
			}
			if allowed(r.Permissions.Answerable, 1) && allowed(r.Permissions.Visitable, 2) {
				out[r.DocID] = true
			}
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
