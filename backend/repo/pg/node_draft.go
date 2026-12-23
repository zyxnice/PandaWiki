package pg

import (
	"context"
	"fmt"
	"sync"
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
	// otherChanges: the write also changes fields outside the version
	// (emoji, summary), so it is checked against baseVersion even when the
	// title, body and content type stay
	otherChanges bool
	writer       domain.NodeDraftSnapshotWriter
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
	if !res.Changed && c.baseVersion == nil {
		return res, nil
	}

	// the newest snapshot: who last changed the title or body (see
	// domain.NodeDraftSnapshotPolicy), and the snapshot policy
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
	contentEditor := domain.NodeDraftContentEditor(lastSnap)

	// a write that leaves the draft as it is never conflicts (e.g. a retry
	// of a save whose response was lost, or a summary-only update)
	if c.baseVersion != nil && *c.baseVersion != curVersion && (res.Changed || c.otherChanges) {
		conflict := domain.NodeDraftConflict{CurrentVersion: curVersion, EditorID: contentEditor, UpdatedAt: cur.UpdatedAt}
		if contentEditor != "" {
			var accounts []string
			if err := tx.Model(&domain.User{}).Where("id = ?", contentEditor).Limit(1).Pluck("account", &accounts).Error; err != nil {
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

	now := time.Now()
	candidate := domain.NodeDraftSnapshotCandidate{Version: curVersion, Name: cur.Name, Content: cur.Content}
	writer := c.writer
	writer.Name = c.name
	if !domain.NodeDraftSnapshotPolicy(candidate, writer, lastSnap, now) {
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
		EditorID:    contentEditor,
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
	fileKeys := domain.ExtractFileKeys(lo.FromPtr(w.Content))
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
		if w.Content != nil {
			if err := saveDraftFilesTx(tx, cur.KBID, cur.ID, fileKeys, cur.Content, fileWriterFromCtx(ctx, w.UserID)); err != nil {
				return err
			}
		}
		return tx.Model(&domain.Node{}).Where("id = ?", cur.ID).Where("kb_id = ?", cur.KBID).Updates(updates).Error
	})
	if err != nil {
		return nil, err
	}
	return res, nil
}

// RestoreNodeDraftSnapshot copies snapshot r.SnapshotID of the node back
// into its draft (see restoreDraftTx). Errors: gorm.ErrRecordNotFound (no
// such node in r.KBID), domain.ErrNodeDraftSnapshotNotFound, a
// *domain.NodeDraftConflictError, domain.ErrNodeDraftFolder,
// domain.ErrNodeDraftBaseVersionRequired.
func (r *NodeRepository) RestoreNodeDraftSnapshot(ctx context.Context, req *domain.NodeDraftRestore) (*domain.NodeDraftWriteResult, error) {
	return r.restoreDraft(ctx, req, func(tx *gorm.DB) (*draftContent, error) {
		var snaps []domain.NodeDraftSnapshot
		if err := tx.Model(&domain.NodeDraftSnapshot{}).
			Where("id = ?", req.SnapshotID).
			Where("node_id = ?", req.NodeID).
			Where("kb_id = ?", req.KBID).
			Limit(1).
			Find(&snaps).Error; err != nil {
			return nil, err
		}
		if len(snaps) == 0 {
			return nil, domain.ErrNodeDraftSnapshotNotFound
		}
		return &draftContent{name: snaps[0].Name, content: snaps[0].Content, contentType: snaps[0].ContentType}, nil
	})
}

// RestoreNodeDraftFromRelease copies published version req.ReleaseID of
// the node (node_releases) into its draft, the same way as a snapshot
// restore (see restoreDraftTx). Errors: as RestoreNodeDraftSnapshot, with
// domain.ErrNodeReleaseNotFound for a release that is not one of the node.
func (r *NodeRepository) RestoreNodeDraftFromRelease(ctx context.Context, req *domain.NodeDraftReleaseRestore) (*domain.NodeDraftWriteResult, error) {
	restore := &domain.NodeDraftRestore{KBID: req.KBID, NodeID: req.NodeID, UserID: req.UserID, BaseVersion: req.BaseVersion}
	return r.restoreDraft(ctx, restore, func(tx *gorm.DB) (*draftContent, error) {
		var releases []domain.NodeRelease
		if err := tx.Model(&domain.NodeRelease{}).
			Select("name, content, meta").
			Where("id = ?", req.ReleaseID).
			Where("node_id = ?", req.NodeID).
			Where("kb_id = ?", req.KBID).
			Limit(1).
			Find(&releases).Error; err != nil {
			return nil, err
		}
		if len(releases) == 0 {
			return nil, domain.ErrNodeReleaseNotFound
		}
		// a published version also carries its emoji and summary: the
		// whole version comes back, not a mix with the current draft
		rel := releases[0]
		return &draftContent{name: rel.Name, content: rel.Content, contentType: rel.Meta.ContentType,
			emoji: &rel.Meta.Emoji, summary: &rel.Meta.Summary}, nil
	})
}

// draftContent is a title and body to restore, with their content type
// ("" when stored before content types were: HTML), and the emoji and
// summary to restore (nil: the current one stays; draft snapshots have
// none).
type draftContent struct {
	name, content, contentType string
	emoji, summary             *string
}

// restoreDraft writes the title, body, content type and (when set) emoji
// and summary loaded by load into the node's draft after checking
// req.BaseVersion. The replaced title and body are always kept as a
// snapshot (source restore) when they change. Nothing is published; nav,
// parent, position and permissions stay, and the published versions
// (node_releases) are only read.
func (r *NodeRepository) restoreDraft(ctx context.Context, req *domain.NodeDraftRestore, load func(tx *gorm.DB) (*draftContent, error)) (*domain.NodeDraftWriteResult, error) {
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
		src, err := load(tx)
		if err != nil {
			return err
		}
		// body and content type always go together, or one format would be
		// read as the other. "" (stored before content types were) is HTML:
		// it only stays "" on a draft that is "" too, which means the same.
		contentType := src.contentType
		if contentType == "" && cur.Meta.ContentType != "" {
			contentType = domain.ContentTypeHTML
		}
		// meta keys to change, in a fixed order (one JSON set per key)
		metaExpr, metaArgs := "meta", []any{}
		setMeta := func(key, cur string, want *string) {
			if want != nil && *want != cur {
				metaExpr = r.db.JSONSetText(metaExpr, key)
				metaArgs = append(metaArgs, *want)
			}
		}
		setMeta("emoji", cur.Meta.Emoji, src.emoji)
		setMeta("summary", cur.Meta.Summary, src.summary)
		otherChanges := len(metaArgs) > 0
		setMeta("content_type", cur.Meta.ContentType, &contentType)

		c := draftChange{
			name:         src.name,
			content:      src.content,
			contentType:  contentType,
			baseVersion:  &req.BaseVersion,
			otherChanges: otherChanges,
			writer:       domain.NodeDraftSnapshotWriter{UserID: req.UserID, Source: domain.NodeDraftSourceRestore},
		}
		res, err = r.prepareDraftWriteTx(tx, cur, c)
		if err != nil {
			return err
		}
		if !res.Changed && !otherChanges {
			return nil
		}
		updates := draftWriteUpdates(cur, req.UserID, &domain.NodeDraftWriteResult{Changed: true})
		if res.Changed {
			updates["name"] = c.name
			updates["content"] = c.content
			// a restored link allows what it allowed before: whoever restores
			// a version does not vouch for its files
			if err := saveDraftFilesTx(tx, cur.KBID, cur.ID, domain.ExtractFileKeys(c.content), cur.Content, domain.FileWriter{OwnKBOnly: true}); err != nil {
				return err
			}
		}
		if len(metaArgs) > 0 {
			updates["meta"] = gorm.Expr(metaExpr, metaArgs...)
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

// After a node or knowledge base was deleted, its draft snapshots are
// deleted in the background (the delete request does not wait), in the
// same small batches as the expiry, draftSnapshotCleanupPause apart. Snapshots
// left over (the process stopped, the database failed) are unreachable,
// since the snapshot APIs join the live node, and are deleted by the daily
// job (DeleteOrphanNodeDraftSnapshots).
const draftSnapshotCleanupTimeout = 10 * time.Minute

// draftSnapshotCleanupPause: pause between two batches of a background
// cleanup (a variable for tests)
var draftSnapshotCleanupPause = 100 * time.Millisecond

// draftSnapshotCleanups tracks the background cleanups (tests wait for them).
var draftSnapshotCleanups sync.WaitGroup

// nodeDraftCleanupHook (tests only, nil in production) runs at the start of
// a background cleanup.
var nodeDraftCleanupHook func()

func cleanupDraftSnapshotsInBackground(ctx context.Context, run func(ctx context.Context)) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), draftSnapshotCleanupTimeout)
	draftSnapshotCleanups.Add(1)
	go func() {
		defer draftSnapshotCleanups.Done()
		defer cancel()
		if nodeDraftCleanupHook != nil {
			nodeDraftCleanupHook()
		}
		run(ctx)
	}()
}

// cleanupNodeDraftSnapshots deletes, in the background, the snapshots of
// nodes nodeIDs of kbID after their deletion committed. Errors are logged:
// the deletion itself succeeded.
func cleanupNodeDraftSnapshots(ctx context.Context, db *gorm.DB, logger *log.Logger, kbID string, nodeIDs []string) {
	if len(nodeIDs) == 0 {
		return
	}
	cleanupDraftSnapshotsInBackground(ctx, func(ctx context.Context) {
		for _, chunk := range lo.Chunk(nodeIDs, 200) {
			if _, err := deleteNodeDraftSnapshots(ctx, db, func(q *gorm.DB) *gorm.DB {
				return q.Where("node_id IN ?", chunk).Where("kb_id = ?", kbID).Order("id")
			}, 0, draftSnapshotCleanupPause); err != nil {
				logger.Error("delete draft snapshots of deleted nodes failed", log.String("kb_id", kbID), log.Int("nodes", len(nodeIDs)), log.Error(err))
				return
			}
		}
	})
}

// cleanupKBDraftSnapshots deletes, in the background, the snapshots of
// knowledge base kbID after its deletion committed. Errors are logged.
func cleanupKBDraftSnapshots(ctx context.Context, db *gorm.DB, logger *log.Logger, kbID string) {
	if kbID == "" {
		return
	}
	cleanupDraftSnapshotsInBackground(ctx, func(ctx context.Context) {
		if _, err := deleteNodeDraftSnapshots(ctx, db, func(q *gorm.DB) *gorm.DB {
			return q.Where("kb_id = ?", kbID).Order("id")
		}, 0, draftSnapshotCleanupPause); err != nil {
			logger.Error("delete draft snapshots of deleted knowledge base failed", log.String("kb_id", kbID), log.Error(err))
		}
	})
}

// DeleteOrphanNodeDraftSnapshots deletes the snapshots whose node no longer
// exists in their knowledge base (left over when the cleanup after a delete
// did not finish). It walks the table by primary key, draftSnapshotScanRows
// rows per page, at most maxPages pages (<= 0: all), pausing pause after
// each page; the orphans found are deleted in small batches.
func (r *NodeRepository) DeleteOrphanNodeDraftSnapshots(ctx context.Context, maxPages int, pause time.Duration) (int64, error) {
	var deleted int64
	var afterID int64
	for page := 0; maxPages <= 0 || page < maxPages; page++ {
		var rows []domain.NodeDraftSnapshot
		if err := r.db.WithContext(ctx).Model(&domain.NodeDraftSnapshot{}).
			Select("id, kb_id, node_id").
			Where("id > ?", afterID).
			Order("id").
			Limit(draftSnapshotScanRows).
			Find(&rows).Error; err != nil {
			return deleted, err
		}
		if len(rows) == 0 {
			return deleted, nil
		}
		afterID = rows[len(rows)-1].ID
		nodeIDs := lo.Uniq(lo.Map(rows, func(s domain.NodeDraftSnapshot, _ int) string { return s.NodeID }))
		var live []domain.Node
		if err := r.db.WithContext(ctx).Model(&domain.Node{}).
			Select("id, kb_id").
			Where("id IN ?", nodeIDs).
			Find(&live).Error; err != nil {
			return deleted, err
		}
		alive := make(map[string]bool, len(live))
		for _, n := range live {
			alive[n.KBID+"/"+n.ID] = true
		}
		var orphans []int64
		for _, s := range rows {
			if !alive[s.KBID+"/"+s.NodeID] {
				orphans = append(orphans, s.ID)
			}
		}
		if len(orphans) > 0 {
			n, err := deleteNodeDraftSnapshots(ctx, r.db.DB, func(q *gorm.DB) *gorm.DB {
				return q.Where("id IN ?", orphans).Order("id")
			}, 0, pause)
			deleted += n
			if err != nil {
				return deleted, err
			}
		}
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
