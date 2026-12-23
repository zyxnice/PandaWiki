package pg

import (
	"context"
	"fmt"
	"strconv"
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

// draftWrite is a checked draft write: its result, and what the caller sets
// in nodes.meta together with the draft (setDraftStamp).
type draftWrite struct {
	domain.NodeDraftWriteResult
	// stamp: who wrote the new draft; nil when the draft does not change
	stamp *domain.NodeDraftStamp
	// stamped: the draft before the write is the one its stamp is about
	stamped bool
}

// prepareDraftWriteTx checks the version of the locked draft cur against
// the write and keeps a snapshot of cur when the write replaces it (per
// domain.NodeDraftSnapshotPolicy). The caller then writes the draft and,
// in the same UPDATE, its stamp (setDraftStamp).
func (r *NodeRepository) prepareDraftWriteTx(tx *gorm.DB, cur *domain.Node, c draftChange) (*draftWrite, error) {
	curVersion := domain.NodeDraftVersion(cur.Name, cur.Content, cur.Meta.ContentType)
	newVersion := domain.NodeDraftVersion(c.name, c.content, c.contentType)
	res := &draftWrite{NodeDraftWriteResult: domain.NodeDraftWriteResult{Version: newVersion, Changed: newVersion != curVersion},
		stamped: cur.Meta.Version == curVersion}
	if !res.Changed && c.baseVersion == nil {
		return res, nil
	}

	// the newest snapshot, for the snapshot policy and the author
	lastSnap, err := lastDraftSnapshot(tx, cur.ID)
	if err != nil {
		return nil, err
	}

	// a write that leaves the draft as it is never conflicts (e.g. a retry
	// of a save whose response was lost, or a summary-only update)
	if c.baseVersion != nil && *c.baseVersion != curVersion && (res.Changed || c.otherChanges) {
		conflict, err := draftConflict(tx, cur, curVersion, lastSnap)
		if err != nil {
			return nil, err
		}
		return nil, &domain.NodeDraftConflictError{Conflict: *conflict}
	}
	if nodeDraftCheckedHook != nil {
		nodeDraftCheckedHook()
	}
	if !res.Changed {
		return res, nil
	}

	now := time.Now()
	res.stamp = lo.ToPtr(domain.NewNodeDraftStamp(newVersion, c.writer.UserID, c.writer.Source, now))
	if cur.Type == domain.NodeTypeFolder {
		return res, nil
	}
	candidate := domain.NodeDraftSnapshotCandidate{Version: curVersion, Name: cur.Name, Content: cur.Content}
	writer := c.writer
	writer.Name = c.name
	if !domain.NodeDraftSnapshotPolicy(candidate, writer, lastSnap, now) {
		return res, nil
	}

	author := domain.NodeDraftAuthorOf(cur.Meta.NodeDraftStamp, curVersion, lastSnap)
	snap := &domain.NodeDraftSnapshot{
		KBID:        cur.KBID,
		NodeID:      cur.ID,
		Name:        cur.Name,
		Content:     cur.Content,
		ContentType: cur.Meta.ContentType,
		ContentSize: int64(len(cur.Content)),
		Version:     curVersion,
		EditorID:    author.EditorID,
		EditedAt:    author.EditedAt,
		Source:      c.writer.Source,
		OperatorID:  c.writer.UserID,
		CreatedAt:   now,
	}
	if err := tx.Create(snap).Error; err != nil {
		return nil, fmt.Errorf("save draft snapshot: %w", err)
	}
	res.SnapshotID = snap.ID
	*res.stamp = res.stamp.SnapshotTaken(snap.ID, cur.Meta.NodeDraftStamp, lastSnap)
	if lastSnap == nil {
		res.stamp.FirstSnapshotID, res.stamp.FirstSnapshotSource = strconv.FormatInt(snap.ID, 10), author.Source
	}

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

// lastDraftSnapshot is the newest snapshot of node nodeID without its body,
// nil when it has none.
func lastDraftSnapshot(tx *gorm.DB, nodeID string) (*domain.NodeDraftSnapshot, error) {
	var last []domain.NodeDraftSnapshot
	if err := tx.Model(&domain.NodeDraftSnapshot{}).
		Select("id, version, source, operator_id, created_at").
		Where("node_id = ?", nodeID).
		Order("id DESC").
		Limit(1).
		Find(&last).Error; err != nil {
		return nil, err
	}
	if len(last) == 0 {
		return nil, nil
	}
	return &last[0], nil
}

// draftConflict describes the draft of cur (version curVersion, newest
// snapshot last) to a writer whose base version is out of date.
func draftConflict(tx *gorm.DB, cur *domain.Node, curVersion string, last *domain.NodeDraftSnapshot) (*domain.NodeDraftConflict, error) {
	author := domain.NodeDraftAuthorOf(cur.Meta.NodeDraftStamp, curVersion, last)
	conflict := &domain.NodeDraftConflict{CurrentVersion: curVersion, EditorID: author.EditorID, UpdatedAt: cur.UpdatedAt}
	if author.EditedAt != nil {
		conflict.UpdatedAt = *author.EditedAt
	}
	if author.EditorID != "" {
		var accounts []string
		if err := tx.Model(&domain.User{}).Where("id = ?", author.EditorID).Limit(1).Pluck("account", &accounts).Error; err != nil {
			return nil, err
		}
		if len(accounts) > 0 {
			conflict.EditorAccount = accounts[0]
		}
	}
	return conflict, nil
}

// GetNodeDraftConflict describes the current draft of node nodeID of kbID to
// a writer whose base version is out of date (the same answer as a refused
// UpdateNodeDraft). gorm.ErrRecordNotFound when there is no such node.
func (r *NodeRepository) GetNodeDraftConflict(ctx context.Context, kbID, nodeID string) (*domain.NodeDraftConflict, error) {
	db := r.db.WithContext(ctx)
	var cur domain.Node
	if err := db.Model(&domain.Node{}).
		Where("id = ?", nodeID).
		Where("kb_id = ?", kbID).
		First(&cur).Error; err != nil {
		return nil, err
	}
	last, err := lastDraftSnapshot(db, nodeID)
	if err != nil {
		return nil, err
	}
	return draftConflict(db, &cur, domain.NodeDraftVersion(cur.Name, cur.Content, cur.Meta.ContentType), last)
}

// WroteEarlierDraft reports whether the snapshots of node nodeID of kbID show
// that userID wrote in it: userID replaced a draft, or wrote one that somebody
// else replaced (other than version created, which the node was created with).
// Who wrote the current draft is not in the snapshots but in the node.
func (r *NodeRepository) WroteEarlierDraft(ctx context.Context, kbID, nodeID, userID, created string) (bool, error) {
	var ids []int64
	err := r.db.WithContext(ctx).Model(&domain.NodeDraftSnapshot{}).
		Where("node_id = ? AND kb_id = ?", nodeID, kbID).
		Where("(operator_id = ? OR (editor_id = ? AND version <> ?))", userID, userID, created).
		Limit(1).
		Pluck("id", &ids).Error
	return len(ids) > 0, err
}

// setDraftStamp wraps metaExpr (a nodes.meta expression with its args) so
// that it also records the stamp of dw, a write of cur after which
// nodes.edit_time is editTime. The stamp stays when the draft does not
// change.
func (r *NodeRepository) setDraftStamp(metaExpr string, args []any, cur *domain.Node, dw *draftWrite, editTime time.Time) (string, []any) {
	set := func(key, value string) {
		metaExpr = r.db.JSONSetText(metaExpr, key)
		args = append(args, value)
	}
	stamp := dw.stamp
	if stamp != nil || (dw.stamped && !editTime.Equal(cur.EditTime)) {
		set("draft_row_time", domain.NodeDraftRowTime(editTime))
	}
	if stamp == nil {
		return metaExpr, args
	}
	set("draft_version", stamp.Version)
	set("draft_editor_id", stamp.EditorID)
	set("draft_source", string(stamp.Source))
	set("draft_edited_at", stamp.EditedAt)
	if stamp.FirstSnapshotID != "" {
		set("draft_first_snapshot_id", stamp.FirstSnapshotID)
		set("draft_first_snapshot_source", string(stamp.FirstSnapshotSource))
	}
	if stamp.TimedTo != "" {
		set("draft_timed_from", stamp.TimedFrom)
		set("draft_timed_to", stamp.TimedTo)
	}
	return metaExpr, args
}

// draftWriteUpdates is the column update of a write of cur by userID that
// changes something of it, and nodes.edit_time after it.
func draftWriteUpdates(cur *domain.Node, userID string) (map[string]any, time.Time) {
	updates := map[string]any{"editor_id": userID}
	if cur.Status == domain.NodeStatusUnreleased {
		return updates, cur.EditTime
	}
	// as precise as the column
	now := time.Now().Truncate(time.Microsecond)
	updates["status"] = domain.NodeStatusDraft
	updates["edit_time"] = now
	return updates, now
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
		dw, err := r.prepareDraftWriteTx(tx, cur, c)
		if err != nil {
			return err
		}
		res = &dw.NodeDraftWriteResult
		if !res.Changed {
			return nil
		}
		updates, editTime := draftWriteUpdates(cur, w.UserID)
		updates["name"] = c.name
		updates["content"] = c.content
		if w.Content != nil {
			if err := saveDraftFilesTx(tx, cur.KBID, cur.ID, fileKeys, cur.Content, fileWriterFromCtx(ctx, w.UserID)); err != nil {
				return err
			}
		}
		metaExpr, metaArgs := r.setDraftStamp(r.db.JSONOrEmpty("meta"), nil, cur, dw, editTime)
		updates["meta"] = gorm.Expr(metaExpr, metaArgs...)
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
		metaExpr, metaArgs := r.db.JSONOrEmpty("meta"), []any{}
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
		dw, err := r.prepareDraftWriteTx(tx, cur, c)
		if err != nil {
			return err
		}
		res = &dw.NodeDraftWriteResult
		if !res.Changed && !otherChanges {
			return nil
		}
		updates, editTime := draftWriteUpdates(cur, req.UserID)
		metaExpr, metaArgs = r.setDraftStamp(metaExpr, metaArgs, cur, dw, editTime)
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

// setDraftSnapshotOrigin sets how and when the content of s was saved, as
// far as the node's stamp and prev, the snapshot before s (nil: none),
// tell.
func setDraftSnapshotOrigin(s, prev *domain.NodeDraftSnapshotListItem, stamp domain.NodeDraftStamp) {
	s.ContentSource = domain.NodeDraftContentSource(s, prev, stamp)
	if !stamp.Timed(s.ID) {
		s.EditedAt, s.EditedBefore = nil, s.EditedAt
	}
}

// ListNodeDraftSnapshots lists the snapshots of node nodeID of kbID, newest
// first, without bodies. gorm.ErrRecordNotFound when the node is not one
// of kbID.
func (r *NodeRepository) ListNodeDraftSnapshots(ctx context.Context, kbID, nodeID string) ([]*domain.NodeDraftSnapshotListItem, error) {
	var node domain.Node
	if err := r.db.WithContext(ctx).Model(&domain.Node{}).
		Select("id, meta").
		Where("id = ?", nodeID).Where("kb_id = ?", kbID).
		First(&node).Error; err != nil {
		return nil, err
	}
	items := make([]*domain.NodeDraftSnapshotListItem, 0)
	if err := r.draftSnapshotQuery(ctx, kbID, nodeID).
		Select(draftSnapshotListColumns).
		Order("s.id DESC").
		Limit(draftSnapshotScanRows).
		Scan(&items).Error; err != nil {
		return nil, err
	}
	for i, s := range items {
		var prev *domain.NodeDraftSnapshotListItem
		if i+1 < len(items) {
			prev = items[i+1]
		}
		setDraftSnapshotOrigin(s, prev, node.Meta.NodeDraftStamp)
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
	// what the node and the snapshot before this one say about its content
	var node domain.Node
	if err := r.db.WithContext(ctx).Model(&domain.Node{}).
		Select("id, meta").
		Where("id = ?", nodeID).Where("kb_id = ?", kbID).
		Limit(1).Find(&node).Error; err != nil {
		return nil, err
	}
	var before []*domain.NodeDraftSnapshotListItem
	if err := r.draftSnapshotQuery(ctx, kbID, nodeID).
		Select(draftSnapshotListColumns).
		Where("s.id < ?", id).
		Order("s.id DESC").
		Limit(1).
		Scan(&before).Error; err != nil {
		return nil, err
	}
	var prev *domain.NodeDraftSnapshotListItem
	if len(before) > 0 {
		prev = before[0]
	}
	setDraftSnapshotOrigin(&items[0].NodeDraftSnapshotListItem, prev, node.Meta.NodeDraftStamp)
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
