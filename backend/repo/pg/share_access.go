package pg

import (
	"context"
	"errors"
	"slices"

	"github.com/samber/lo"
	"gorm.io/gorm"

	"github.com/chaitin/panda-wiki/consts"
	"github.com/chaitin/panda-wiki/domain"
)

// Reads behind the front-end access check (usecase.ShareAccessUsecase).
// Every query is limited to one knowledge base, so a node, group or
// identity of another knowledge base never grants anything.

// GetNodePermissionsInKB returns the live permissions (nodes.permissions)
// of the ids that are nodes of kbID. Ids of other knowledge bases and
// missing ids are absent from the result.
func (r *NodeRepository) GetNodePermissionsInKB(ctx context.Context, kbID string, ids []string) (map[string]domain.NodePermissions, error) {
	type row struct {
		ID          string                 `gorm:"column:id"`
		Permissions domain.NodePermissions `gorm:"column:permissions"`
	}
	result := make(map[string]domain.NodePermissions, len(ids))
	for _, chunk := range lo.Chunk(lo.Uniq(ids), mysqlBatchSize) {
		var rows []row
		if err := r.db.WithContext(ctx).Model(&domain.Node{}).
			Select("id, permissions").
			Where("kb_id = ? AND id IN ?", kbID, chunk).
			Find(&rows).Error; err != nil {
			return nil, err
		}
		for _, n := range rows {
			result[n.ID] = n.Permissions
		}
	}
	return result, nil
}

// GetNodeGrantsForGroups returns, for nodes of kbID, which permissions
// (node_auth_groups.perm) are granted to at least one of groupIDs. Only
// grants whose node and group are both in kbID count.
func (r *NodeRepository) GetNodeGrantsForGroups(ctx context.Context, kbID string, groupIDs []uint) (map[string]map[consts.NodePermName]bool, error) {
	result := make(map[string]map[consts.NodePermName]bool)
	if len(groupIDs) == 0 {
		return result, nil
	}
	type row struct {
		NodeID string              `gorm:"column:node_id"`
		Perm   consts.NodePermName `gorm:"column:perm"`
	}
	for _, chunk := range lo.Chunk(lo.Uniq(groupIDs), mysqlBatchSize) {
		var rows []row
		if err := r.db.WithContext(ctx).Model(&domain.NodeAuthGroup{}).
			Select("node_auth_groups.node_id, node_auth_groups.perm").
			Joins(nodeGroupSameKBJoin).
			Where("nodes.kb_id = ? AND node_auth_groups.auth_group_id IN ?", kbID, chunk).
			Find(&rows).Error; err != nil {
			return nil, err
		}
		for _, g := range rows {
			if result[g.NodeID] == nil {
				result[g.NodeID] = make(map[consts.NodePermName]bool, 3)
			}
			result[g.NodeID][g.Perm] = true
		}
	}
	return result, nil
}

// PublishedDoc is a document of a knowledge base's current release.
type PublishedDoc struct {
	NodeID string
	// DocID: its id in the retrieval index
	DocID       string
	Permissions domain.NodePermissions // live (nodes.permissions)
}

// GetPublishedDocs returns the documents of kbID's current release that are
// in the retrieval index, with one statement: the published version, or
// while that is not indexed the newest version that is.
func (r *NodeRepository) GetPublishedDocs(ctx context.Context, kbID string) ([]PublishedDoc, error) {
	var docs []PublishedDoc
	if err := r.db.WithContext(ctx).Raw(`
SELECT r.node_id, n.permissions,
  CASE WHEN r.doc_id <> '' THEN r.doc_id ELSE COALESCE((
    SELECT o.doc_id FROM node_releases o WHERE o.node_id = r.node_id AND o.doc_id <> ''
    ORDER BY o.updated_at DESC, o.id DESC LIMIT 1), '') END AS doc_id
FROM kb_release_node_releases k
JOIN node_releases r ON r.id = k.node_release_id
JOIN nodes n ON n.id = r.node_id
WHERE k.release_id = (SELECT id FROM kb_releases WHERE kb_id = ? ORDER BY created_at DESC LIMIT 1)
  AND k.kb_id = ? AND r.type = ?`, kbID, kbID, domain.NodeTypeDocument).Scan(&docs).Error; err != nil {
		return nil, err
	}
	return slices.DeleteFunc(docs, func(d PublishedDoc) bool { return d.DocID == "" }), nil
}

// KBHasRestrictedNodes reports whether any node of kbID has a permission
// other than "open" (including an empty or missing value).
func (r *NodeRepository) KBHasRestrictedNodes(ctx context.Context, kbID string) (bool, error) {
	open := string(consts.NodeAccessPermOpen)
	notOpen := func(key string) string {
		return "COALESCE(" + r.db.JSONText("permissions", key) + ", '') <> ?"
	}
	var ids []string
	if err := r.db.WithContext(ctx).Model(&domain.Node{}).
		Where("kb_id = ?", kbID).
		Where("permissions IS NULL OR "+notOpen("visible")+" OR "+notOpen("visitable")+" OR "+notOpen("answerable"), open, open, open).
		Limit(1).
		Pluck("id", &ids).Error; err != nil {
		return false, err
	}
	return len(ids) > 0, nil
}

// GetKBAuthGroupIDsWithParents returns the user groups of kbID that authID
// is a direct member of, plus all their ancestors (a grant to a group covers
// the members of its sub-groups). It returns nothing when authID is 0 or is
// not an identity of kbID.
func (r *AuthRepo) GetKBAuthGroupIDsWithParents(ctx context.Context, kbID string, authID uint) ([]uint, error) {
	if authID == 0 {
		return nil, nil
	}
	var n int64
	if err := r.db.WithContext(ctx).Model(&domain.Auth{}).
		Where("id = ? AND kb_id = ?", authID, kbID).
		Count(&n).Error; err != nil {
		return nil, err
	}
	if n == 0 {
		return nil, nil
	}
	var groups []domain.AuthGroup
	if err := r.db.WithContext(ctx).Model(&domain.AuthGroup{}).
		Select("id, parent_id, auth_ids").
		Where("kb_id = ?", kbID).
		Find(&groups).Error; err != nil {
		return nil, err
	}
	byID := make(map[uint]domain.AuthGroup, len(groups))
	for _, g := range groups {
		byID[g.ID] = g
	}
	result := make(map[uint]struct{})
	for _, g := range groups {
		if !lo.Contains([]int64(g.AuthIDs), int64(authID)) {
			continue
		}
		// walk up to the root; stopping at a group already collected also
		// ends a parent_id loop in stored data
		id := g.ID
		for {
			if _, seen := result[id]; seen {
				break
			}
			cur, ok := byID[id]
			if !ok {
				break
			}
			result[id] = struct{}{}
			if cur.ParentID == nil {
				break
			}
			id = *cur.ParentID
		}
	}
	return lo.Keys(result), nil
}

// GetKBBotAuthID returns auths.id of the bot / widget identity of sourceType
// in kbID, or 0 when the knowledge base has none.
func (r *AuthRepo) GetKBBotAuthID(ctx context.Context, kbID string, sourceType consts.SourceType) (uint, error) {
	if sourceType == "" {
		return 0, nil
	}
	auth, err := r.GetAuthByKBIDAndSourceType(ctx, kbID, sourceType)
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return 0, nil
		}
		return 0, err
	}
	return auth.ID, nil
}
