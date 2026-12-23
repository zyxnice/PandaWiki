package pg

import (
	"context"
	"errors"
	"strings"

	"gorm.io/gorm"

	"github.com/chaitin/panda-wiki/consts"
	"github.com/chaitin/panda-wiki/domain"
)

// Reads of the MCP document tools (usecase.MCPDocUsecase). Every query is
// limited to one knowledge base and returns a bounded number of rows; none
// reads document bodies except the search snippet.

const mcpBriefColumns = "id, kb_id, nav_id, COALESCE(parent_id, '') AS parent_id, type, status, name, COALESCE(position, 0) AS position, permissions"

// mcpEditedColumns are the columns of domain.MCPNodeEdited.
func (r *NodeRepository) mcpEditedColumns() string {
	return "edit_time, " + r.db.JSONText("meta", "draft_edited_at") + " AS draft_edited_at, " +
		r.db.JSONText("meta", "draft_row_time") + " AS draft_row_time"
}

// GetNodeBriefs returns the nodes ids of kbID without their bodies, by id.
// Ids of other knowledge bases (or of no node) are missing from the map.
func (r *NodeRepository) GetNodeBriefs(ctx context.Context, kbID string, ids []string) (map[string]*domain.MCPNodeBrief, error) {
	out := make(map[string]*domain.MCPNodeBrief, len(ids))
	if len(ids) == 0 {
		return out, nil
	}
	var rows []*domain.MCPNodeBrief
	if err := r.db.WithContext(ctx).Model(&domain.Node{}).
		Select(mcpBriefColumns).
		Where("kb_id = ?", kbID).
		Where("id IN ?", ids).
		Limit(len(ids)).
		Find(&rows).Error; err != nil {
		return nil, err
	}
	for _, n := range rows {
		out[n.ID] = n
	}
	return out, nil
}

// GetNodeGroupedPerms returns, for the nodes ids of kbID, the permissions
// (visible, visitable, answerable) that name at least one user group of
// kbID. A partial permission without any lets nobody in. Nodes without a
// group are missing from the map.
func (r *NodeRepository) GetNodeGroupedPerms(ctx context.Context, kbID string, ids []string) (map[string]map[consts.NodePermName]bool, error) {
	out := map[string]map[consts.NodePermName]bool{}
	if len(ids) == 0 {
		return out, nil
	}
	var rows []domain.NodeAuthGroup
	if err := r.db.WithContext(ctx).Model(&domain.NodeAuthGroup{}).
		Distinct("node_auth_groups.node_id", "node_auth_groups.perm").
		Joins(nodeGroupSameKBJoin).
		Where("nodes.kb_id = ? AND node_auth_groups.node_id IN ?", kbID, ids).
		Find(&rows).Error; err != nil {
		return nil, err
	}
	for _, g := range rows {
		if out[g.NodeID] == nil {
			out[g.NodeID] = map[consts.NodePermName]bool{}
		}
		out[g.NodeID][g.Perm] = true
	}
	return out, nil
}

// ListNodeChildren lists the children of parentID ("" = the root) in kbID,
// ordered by position then id, at most limit rows after cursor (nil = from
// the start). navID, when set, keeps only nodes of that nav. Folders get
// their number of direct children.
func (r *NodeRepository) ListNodeChildren(ctx context.Context, kbID, parentID, navID string, cursor *domain.MCPTreeCursor, limit int) ([]*domain.MCPTreeRow, error) {
	q := r.db.WithContext(ctx).Model(&domain.Node{}).
		Select(mcpBriefColumns+", "+r.mcpEditedColumns()).
		Where("kb_id = ?", kbID)
	q = whereParent(q, parentID)
	if navID != "" {
		q = q.Where("nav_id = ?", navID)
	}
	if cursor != nil {
		q = q.Where("(COALESCE(position, 0) > ? OR (COALESCE(position, 0) = ? AND id > ?))", cursor.Position, cursor.Position, cursor.ID)
	}
	var rows []*domain.MCPTreeRow
	if err := q.Order("COALESCE(position, 0), id").Limit(limit).Find(&rows).Error; err != nil {
		return nil, err
	}
	var folders []string
	for _, n := range rows {
		if n.Type == domain.NodeTypeFolder {
			folders = append(folders, n.ID)
		}
	}
	if len(folders) == 0 {
		return rows, nil
	}
	var counts []struct {
		ParentID string
		N        int64
	}
	if err := r.db.WithContext(ctx).Model(&domain.Node{}).
		Select("parent_id, COUNT(*) AS n").
		Where("kb_id = ?", kbID).
		Where("parent_id IN ?", folders).
		Group("parent_id").
		Find(&counts).Error; err != nil {
		return nil, err
	}
	byParent := make(map[string]int64, len(counts))
	for _, c := range counts {
		byParent[c.ParentID] = c.N
	}
	for _, n := range rows {
		n.ChildCount = byParent[n.ID]
	}
	return rows, nil
}

// whereParent keeps the children of parentID ("" = the root, whose nodes
// have a NULL or empty parent_id); a folder's children use the parent_id
// index.
func whereParent(q *gorm.DB, parentID string) *gorm.DB {
	if parentID == "" {
		return q.Where("(parent_id IS NULL OR parent_id = '')")
	}
	return q.Where("parent_id = ?", parentID)
}

// escapeLike escapes the LIKE wildcards of s (backslash is the default
// escape character of both PostgreSQL and MySQL).
func escapeLike(s string) string {
	return strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`).Replace(s)
}

// SearchNodeDrafts finds the nodes of kbID whose draft title or body
// contains text (case-sensitive, as the admin search), ordered by id, at
// most limit rows with an id above afterID. Each row carries a snippet of
// the body around the first match, cut by the database so bodies are never
// loaded. On MySQL the search takes one of the shared content search slots.
func (r *NodeRepository) SearchNodeDrafts(ctx context.Context, kbID, text, afterID string, limit int) ([]*domain.MCPSearchRow, error) {
	if text == "" {
		return nil, errors.New("empty search")
	}
	snippet := "substr(content, greatest(strpos(content, ?) - 80, 1), 240)"
	if r.db.IsMySQL() {
		snippet = "SUBSTRING(content, GREATEST(LOCATE(?, content) - 80, 1), 240)"
	}
	pattern := "%" + escapeLike(text) + "%"
	q := r.db.WithContext(ctx).Model(&domain.Node{}).
		Select(mcpBriefColumns+", "+r.mcpEditedColumns()+", "+snippet+" AS snippet", text).
		Where("kb_id = ?", kbID).
		Where("(name LIKE ? OR content LIKE ?)", pattern, pattern)
	if afterID != "" {
		q = q.Where("id > ?", afterID)
	}
	q = q.Order("id").Limit(limit)
	var rows []*domain.MCPSearchRow
	if err := r.findWithContentSearch(ctx, q, text, &rows); err != nil {
		return nil, err
	}
	return rows, nil
}

// GetNodeSiblingNeighbor returns the child of parentID ("" = the root) of
// kbID right before (before) or right after anchorID in position order,
// leaving out excludeID; "" when there is none. An empty anchorID stands
// for the end of the list when before is set (the last child) and for its
// start otherwise (the first child). gorm.ErrRecordNotFound when anchorID
// is not a child of parentID in kbID.
func (r *NodeRepository) GetNodeSiblingNeighbor(ctx context.Context, kbID, parentID, anchorID, excludeID string, before bool) (string, error) {
	q := whereParent(r.db.WithContext(ctx).Model(&domain.Node{}).Where("kb_id = ?", kbID), parentID)
	if excludeID != "" {
		q = q.Where("id <> ?", excludeID)
	}
	if anchorID != "" {
		var anchor []domain.MCPNodeBrief
		if err := whereParent(r.db.WithContext(ctx).Model(&domain.Node{}).
			Select(mcpBriefColumns).
			Where("kb_id = ?", kbID).
			Where("id = ?", anchorID), parentID).
			Limit(1).
			Find(&anchor).Error; err != nil {
			return "", err
		}
		if len(anchor) == 0 {
			return "", gorm.ErrRecordNotFound
		}
		p := anchor[0].Position
		if before {
			q = q.Where("(COALESCE(position, 0) < ? OR (COALESCE(position, 0) = ? AND id < ?))", p, p, anchorID)
		} else {
			q = q.Where("(COALESCE(position, 0) > ? OR (COALESCE(position, 0) = ? AND id > ?))", p, p, anchorID)
		}
	}
	order := "COALESCE(position, 0), id"
	if before {
		order = "COALESCE(position, 0) DESC, id DESC"
	}
	var ids []string
	if err := q.Order(order).Limit(1).Pluck("id", &ids).Error; err != nil {
		return "", err
	}
	if len(ids) == 0 {
		return "", nil
	}
	return ids[0], nil
}
