package pg

import (
	"context"
	"fmt"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"github.com/samber/lo"

	"github.com/chaitin/panda-wiki/domain"
	"github.com/chaitin/panda-wiki/log"
)

// Draft writes with a version check, and draft snapshots (see
// domain/node_draft.go). Every write of a draft's title or body locks the
// node row first (SELECT ... FOR UPDATE), so the version check, the
// snapshot of the replaced draft and the write happen atomically, and the
// snapshots of one node are only ever changed by the holder of its row lock.

// Snapshots are deleted in small statements by primary key, each removing
// at most draftSnapshotDeleteRows rows or draftSnapshotDeleteBytes body
// bytes (bodies are LONGTEXT: undo and row-based binlog carry them whole).
const (
	draftSnapshotDeleteRows  = 100
	draftSnapshotDeleteBytes = 8 << 20
	// draftSnapshotScanRows bounds the per-node retention scan (a node never
	// has more than NodeDraftSnapshotMaxPerNode + 1 snapshots)
	draftSnapshotScanRows = 500
)

// nodeDraftCheckedHook (tests only, nil in production) runs in a draft
// write transaction after the version check passed and before the write.
var nodeDraftCheckedHook func()

// draftChange is a write of a locked node's draft.
type draftChange struct {
	// name, content, contentType: the draft after the write
	name, content, contentType string
	// baseVersion: nil = no check (the admin API without base_version)
	baseVersion *string
	writer      domain.NodeDraftSnapshotWriter
}

// lockNodeForDraftTx locks node nodeID of kbID for a draft write.
func lockNodeForDraftTx(tx *gorm.DB, kbID, nodeID string) (*domain.Node, error) {
	var cur domain.Node
	if err := tx.Model(&domain.Node{}).
		Where("id = ?", nodeID).
		Where("kb_id = ?", kbID).
		Clauses(clause.Locking{Strength: clause.LockingStrengthUpdate}).
		First(&cur).Error; err != nil {
		return nil, err
	}
	return &cur, nil
}

// prepareDraftWriteTx checks the version of the locked draft cur against
// the write and keeps a snapshot of cur when the write replaces it (per
// domain.NodeDraftSnapshotPolicy). The caller then writes the draft.
func (r *NodeRepository) prepareDraftWriteTx(tx *gorm.DB, cur *domain.Node, c draftChange) (*domain.NodeDraftWriteResult, error) {
	curVersion := domain.NodeDraftVersion(cur.Name, cur.Content, cur.Meta.ContentType)
	newVersion := domain.NodeDraftVersion(c.name, c.content, c.contentType)
	res := &domain.NodeDraftWriteResult{Version: newVersion, Changed: newVersion != curVersion}
	// a write that leaves the draft as it is never conflicts (e.g. a retry
	// of a save whose response was lost, or a summary-only update)
	if c.baseVersion != nil && *c.baseVersion != curVersion && res.Changed {
		conflict := domain.NodeDraftConflict{CurrentVersion: curVersion, EditorID: cur.EditorId, UpdatedAt: cur.UpdatedAt}
		if cur.EditorId != "" {
			var accounts []string
			if err := tx.Model(&domain.User{}).Where("id = ?", cur.EditorId).Limit(1).Pluck("account", &accounts).Error; err != nil {
				return nil, err
			}
			if len(accounts) > 0 {
				conflict.EditorAccount = accounts[0]
			}
		}
		return nil, &domain.NodeDraftConflictError{Conflict: conflict}
	}
	if nodeDraftCheckedHook != nil {
		nodeDraftCheckedHook()
	}
	if !res.Changed || cur.Type == domain.NodeTypeFolder {
		return res, nil
	}

	var last []domain.NodeDraftSnapshot
	if err := tx.Model(&domain.NodeDraftSnapshot{}).
		Select("id, version, source, operator_id, created_at").
		Where("node_id = ?", cur.ID).
		Order("id DESC").
		Limit(1).
		Find(&last).Error; err != nil {
		return nil, err
	}
	var lastSnap *domain.NodeDraftSnapshot
	if len(last) > 0 {
		lastSnap = &last[0]
	}
	now := time.Now()
	candidate := domain.NodeDraftSnapshotCandidate{Version: curVersion, Content: cur.Content, EditorID: cur.EditorId}
	if !domain.NodeDraftSnapshotPolicy(candidate, c.writer, lastSnap, now) {
		return res, nil
	}

	snap := &domain.NodeDraftSnapshot{
		KBID:        cur.KBID,
		NodeID:      cur.ID,
		Name:        cur.Name,
		Content:     cur.Content,
		ContentType: cur.Meta.ContentType,
		ContentSize: int64(len(cur.Content)),
		Version:     curVersion,
		EditorID:    cur.EditorId,
		Source:      c.writer.Source,
		OperatorID:  c.writer.UserID,
		CreatedAt:   now,
	}
	if !cur.UpdatedAt.IsZero() {
		editedAt := cur.UpdatedAt
		snap.EditedAt = &editedAt
	}
	if err := tx.Create(snap).Error; err != nil {
		return nil, fmt.Errorf("save draft snapshot: %w", err)
	}
	res.SnapshotID = snap.ID

	// per-node retention: count and total size, oldest first
	var sizes []domain.NodeDraftSnapshotSize
	if err := tx.Model(&domain.NodeDraftSnapshot{}).
		Select("id, content_size").
		Where("node_id = ?", cur.ID).
		Order("id DESC").
		Limit(draftSnapshotScanRows).
		Find(&sizes).Error; err != nil {
		return nil, err
	}
	if drop := domain.NodeDraftSnapshotsToPrune(sizes); len(drop) > 0 {
		if err := tx.Where("id IN ?", drop).Where("node_id = ?", cur.ID).
			Delete(&domain.NodeDraftSnapshot{}).Error; err != nil {
			return nil, fmt.Errorf("prune draft snapshots: %w", err)
		}
	}
	return res, nil
}

// draftWriteUpdates is the column update of a draft write of cur by userID.
func draftWriteUpdates(cur *domain.Node, userID string, res *domain.NodeDraftWriteResult) map[string]any {
	updates := map[string]any{"editor_id": userID}
	if res.Changed && cur.Status != domain.NodeStatusUnreleased {
		updates["status"] = domain.NodeStatusDraft
		updates["edit_time"] = time.Now()
	}
	return updates
}

// UpdateNodeDraft replaces the title and/or body of a node's draft after
// checking w.BaseVersion, keeping a snapshot of the replaced draft (MCP
// write path; the admin editor goes through UpdateNodeContent). Errors:
// gorm.ErrRecordNotFound (no such node in w.KBID), a
// *domain.NodeDraftConflictError, domain.ErrNodeDraftFolder,
// domain.ErrNodeDraftBaseVersionRequired.
func (r *NodeRepository) UpdateNodeDraft(ctx context.Context, w *domain.NodeDraftWrite) (*domain.NodeDraftWriteResult, error) {
	if w.BaseVersion == "" {
		return nil, domain.ErrNodeDraftBaseVersionRequired
	}
	if !w.Source.Valid() || w.Source == domain.NodeDraftSourceRestore {
		return nil, fmt.Errorf("invalid draft write source %q", w.Source)
	}
	var res *domain.NodeDraftWriteResult
	err := r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		cur, err := lockNodeForDraftTx(tx, w.KBID, w.NodeID)
		if err != nil {
			return err
		}
		if cur.Type == domain.NodeTypeFolder && w.Content != nil {
			return domain.ErrNodeDraftFolder
		}
		c := draftChange{
			name:        lo.FromPtrOr(w.Name, cur.Name),
			content:     lo.FromPtrOr(w.Content, cur.Content),
			contentType: cur.Meta.ContentType,
			baseVersion: &w.BaseVersion,
			writer:      domain.NodeDraftSnapshotWriter{UserID: w.UserID, Source: w.Source},
		}
		res, err = r.prepareDraftWriteTx(tx, cur, c)
		if err != nil {
			return err
		}
		if !res.Changed {
			return nil
		}
		updates := draftWriteUpdates(cur, w.UserID, res)
		updates["name"] = c.name
		updates["content"] = c.content
		return tx.Model(&domain.Node{}).Where("id = ?", cur.ID).Where("kb_id = ?", cur.KBID).Updates(updates).Error
	})
	if err != nil {
		return nil, err
	}
	return res, nil
}

// RestoreNodeDraftSnapshot copies snapshot r.SnapshotID of the node back
// into its draft (title, body, and the content type when the snapshot has
// one) after checking r.BaseVersion; the replaced draft is kept as a
// snapshot first. Nothing is published; nav, position, permissions, emoji
// and summary stay. Errors: gorm.ErrRecordNotFound (no such node in
// r.KBID), domain.ErrNodeDraftSnapshotNotFound, a
// *domain.NodeDraftConflictError, domain.ErrNodeDraftFolder,
// domain.ErrNodeDraftBaseVersionRequired.
func (r *NodeRepository) RestoreNodeDraftSnapshot(ctx context.Context, req *domain.NodeDraftRestore) (*domain.NodeDraftWriteResult, error) {
	if req.BaseVersion == "" {
		return nil, domain.ErrNodeDraftBaseVersionRequired
	}
	var res *domain.NodeDraftWriteResult
	err := r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		cur, err := lockNodeForDraftTx(tx, req.KBID, req.NodeID)
		if err != nil {
			return err
		}
		if cur.Type == domain.NodeTypeFolder {
			return domain.ErrNodeDraftFolder
		}
		var snaps []domain.NodeDraftSnapshot
		if err := tx.Model(&domain.NodeDraftSnapshot{}).
			Where("id = ?", req.SnapshotID).
			Where("node_id = ?", req.NodeID).
			Where("kb_id = ?", req.KBID).
			Limit(1).
			Find(&snaps).Error; err != nil {
			return err
		}
		if len(snaps) == 0 {
			return domain.ErrNodeDraftSnapshotNotFound
		}
		snap := snaps[0]
		contentType := cur.Meta.ContentType
		if snap.ContentType != "" {
			// body and content type go together, or Markdown would be
			// read as HTML
			contentType = snap.ContentType
		}
		c := draftChange{
			name:        snap.Name,
			content:     snap.Content,
			contentType: contentType,
			baseVersion: &req.BaseVersion,
			writer:      domain.NodeDraftSnapshotWriter{UserID: req.UserID, Source: domain.NodeDraftSourceRestore},
		}
		res, err = r.prepareDraftWriteTx(tx, cur, c)
		if err != nil {
			return err
		}
		if !res.Changed {
			return nil
		}
		updates := draftWriteUpdates(cur, req.UserID, res)
		updates["name"] = c.name
		updates["content"] = c.content
		if contentType != cur.Meta.ContentType {
			updates["meta"] = gorm.Expr(r.db.JSONSetText("meta", "content_type"), contentType)
		}
		return tx.Model(&domain.Node{}).Where("id = ?", cur.ID).Where("kb_id = ?", cur.KBID).Updates(updates).Error
	})
	if err != nil {
		return nil, err
	}
	return res, nil
}

// draftSnapshotListColumns: everything but the body, with the accounts of
// the editor and the operator ("" when the account is gone).
const draftSnapshotListColumns = "s.id, s.node_id, s.name, s.content_type, s.content_size, s.version, " +
	"s.editor_id, COALESCE(e.account, '') AS editor_account, s.edited_at, " +
	"s.source, s.operator_id, COALESCE(o.account, '') AS operator_account, s.created_at"

func (r *NodeRepository) draftSnapshotQuery(ctx context.Context, kbID, nodeID string) *gorm.DB {
	return r.db.WithContext(ctx).
		Table("node_draft_snapshots AS s").
		Joins("JOIN nodes n ON n.id = s.node_id AND n.kb_id = s.kb_id").
		Joins("LEFT JOIN users e ON e.id = s.editor_id").
		Joins("LEFT JOIN users o ON o.id = s.operator_id").
		Where("s.node_id = ?", nodeID).
		Where("s.kb_id = ?", kbID)
}

// ListNodeDraftSnapshots lists the snapshots of node nodeID of kbID, newest
// first, without bodies. gorm.ErrRecordNotFound when the node is not one
// of kbID.
func (r *NodeRepository) ListNodeDraftSnapshots(ctx context.Context, kbID, nodeID string) ([]*domain.NodeDraftSnapshotListItem, error) {
	var ids []string
	if err := r.db.WithContext(ctx).Model(&domain.Node{}).
		Where("id = ?", nodeID).Where("kb_id = ?", kbID).
		Limit(1).Pluck("id", &ids).Error; err != nil {
		return nil, err
	}
	if len(ids) == 0 {
		return nil, gorm.ErrRecordNotFound
	}
	items := make([]*domain.NodeDraftSnapshotListItem, 0)
	if err := r.draftSnapshotQuery(ctx, kbID, nodeID).
		Select(draftSnapshotListColumns).
		Order("s.id DESC").
		Limit(draftSnapshotScanRows).
		Scan(&items).Error; err != nil {
		return nil, err
	}
	return items, nil
}

// GetNodeDraftSnapshot returns snapshot id of node nodeID of kbID with its
// body; domain.ErrNodeDraftSnapshotNotFound when there is no such snapshot
// (or the node is gone).
func (r *NodeRepository) GetNodeDraftSnapshot(ctx context.Context, kbID, nodeID string, id int64) (*domain.NodeDraftSnapshotDetail, error) {
	var items []*domain.NodeDraftSnapshotDetail
	if err := r.draftSnapshotQuery(ctx, kbID, nodeID).
		Select(draftSnapshotListColumns+", s.content").
		Where("s.id = ?", id).
		Limit(1).
		Scan(&items).Error; err != nil {
		return nil, err
	}
	if len(items) == 0 {
		return nil, domain.ErrNodeDraftSnapshotNotFound
	}
	return items[0], nil
}

// DeleteExpiredNodeDraftSnapshots deletes the snapshots taken before
// before, in small batches by primary key with a pause in between so the
// shared database is never loaded for long. It returns how many rows were
// deleted; snapshots left over (more than maxBatches batches) go the next
// day.
func (r *NodeRepository) DeleteExpiredNodeDraftSnapshots(ctx context.Context, before time.Time, maxBatches int, pause time.Duration) (int64, error) {
	// walk the created_at index, never the whole table
	return deleteNodeDraftSnapshots(ctx, r.db.DB, func(q *gorm.DB) *gorm.DB {
		return q.Where("created_at < ?", before).Order("created_at, id")
	}, maxBatches, pause)
}

// deleteNodeDraftSnapshots deletes the snapshots selected by scope in
// batches of at most draftSnapshotDeleteRows rows / draftSnapshotDeleteBytes
// body bytes, one statement each. scope also orders the rows (the order of
// an index it filters on). maxBatches <= 0: no limit.
func deleteNodeDraftSnapshots(ctx context.Context, db *gorm.DB, scope func(*gorm.DB) *gorm.DB, maxBatches int, pause time.Duration) (int64, error) {
	var deleted int64
	for batch := 0; maxBatches <= 0 || batch < maxBatches; batch++ {
		var rows []domain.NodeDraftSnapshotSize
		if err := scope(db.WithContext(ctx).Model(&domain.NodeDraftSnapshot{})).
			Select("id, content_size").
			Limit(draftSnapshotDeleteRows).
			Find(&rows).Error; err != nil {
			return deleted, err
		}
		if len(rows) == 0 {
			return deleted, nil
		}
		ids := make([]int64, 0, len(rows))
		var size int64
		for i, row := range rows {
			size += row.ContentSize
			if i > 0 && size > draftSnapshotDeleteBytes {
				break
			}
			ids = append(ids, row.ID)
		}
		res := db.WithContext(ctx).Where("id IN ?", ids).Delete(&domain.NodeDraftSnapshot{})
		if res.Error != nil {
			return deleted, res.Error
		}
		deleted += res.RowsAffected
		if pause > 0 {
			select {
			case <-ctx.Done():
				return deleted, ctx.Err()
			case <-time.After(pause):
			}
		}
	}
	return deleted, nil
}

// draftSnapshotCleanupTimeout bounds the cleanup after a node or knowledge
// base was deleted. Whatever is left (or fails) is unreachable, since the
// snapshot APIs join the live node, and expires with the retention period.
const draftSnapshotCleanupTimeout = 10 * time.Minute

// cleanupNodeDraftSnapshots deletes the snapshots of nodes nodeIDs of kbID
// after their deletion committed. Errors are logged: the deletion itself
// succeeded.
func cleanupNodeDraftSnapshots(ctx context.Context, db *gorm.DB, logger *log.Logger, kbID string, nodeIDs []string) {
	if len(nodeIDs) == 0 {
		return
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), draftSnapshotCleanupTimeout)
	defer cancel()
	for _, chunk := range lo.Chunk(nodeIDs, 200) {
		if _, err := deleteNodeDraftSnapshots(ctx, db, func(q *gorm.DB) *gorm.DB {
			return q.Where("node_id IN ?", chunk).Where("kb_id = ?", kbID).Order("id")
		}, 0, 0); err != nil {
			logger.Error("delete draft snapshots of deleted nodes failed", log.String("kb_id", kbID), log.Int("nodes", len(nodeIDs)), log.Error(err))
			return
		}
	}
}

// cleanupKBDraftSnapshots deletes the snapshots of knowledge base kbID after
// its deletion committed. Errors are logged.
func cleanupKBDraftSnapshots(ctx context.Context, db *gorm.DB, logger *log.Logger, kbID string) {
	if kbID == "" {
		return
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), draftSnapshotCleanupTimeout)
	defer cancel()
	if _, err := deleteNodeDraftSnapshots(ctx, db, func(q *gorm.DB) *gorm.DB {
		return q.Where("kb_id = ?", kbID).Order("id")
	}, 0, 0); err != nil {
		logger.Error("delete draft snapshots of deleted knowledge base failed", log.String("kb_id", kbID), log.Error(err))
	}
}
