package pg

import (
	"context"
	"fmt"
	"slices"
	"sort"
	"time"

	"github.com/samber/lo"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"github.com/chaitin/panda-wiki/consts"
	"github.com/chaitin/panda-wiki/domain"
	"github.com/chaitin/panda-wiki/log"
	"github.com/chaitin/panda-wiki/utils"
)

// Registration of the files that documents, site settings and comments link
// to (see domain.FileOwner and domain.FileRef). Everything here runs in the
// transaction that saves the content, so what is saved and what is
// registered never differ. A save that adds no file reads one index range
// and writes nothing.

const (
	// fileRefBatch bounds the ids of one statement
	fileRefBatch = 200
	// fileDeleteRows bounds the rows one statement deletes: a knowledge
	// base has a link for each picture of each published version, and one
	// statement for all of them can run into the statement timeout
	fileDeleteRows = 1000
)

// fileContent is one piece of content whose links are registered.
type fileContent struct {
	kbID    string
	refType domain.FileRefType
	refID   string
	nodeID  string
}

// fileWriterFromCtx is who saves content in this request. Rights in other
// knowledge bases count only for a signed-in console account, never for a
// token of one knowledge base or an unknown caller.
func fileWriterFromCtx(ctx context.Context, userID string) domain.FileWriter {
	info := domain.GetAuthInfoFromCtx(ctx)
	return domain.FileWriter{UserID: userID, OwnKBOnly: info == nil || info.IsToken || info.UserId != userID}
}

// saveFileRefsTx makes the registered links of c exactly keys. Links that
// were there before keep what they allow; for a new one, w must be allowed
// to use the file in c.kbID (attachFilesTx), otherwise the link is recorded
// but opens nothing. before returns the keys the same content linked to
// until now (one of them without a record is content from before
// registration, domain.FileOwnerLegacy); it is only asked when keys has one
// without a record.
func saveFileRefsTx(tx *gorm.DB, c fileContent, keys []string, before func() ([]string, error), w domain.FileWriter) error {
	var known []string
	if err := tx.Model(&domain.FileRef{}).
		Where("ref_type = ? AND ref_id = ?", c.refType, c.refID).
		Pluck("key_hash", &known).Error; err != nil {
		return fmt.Errorf("get file refs: %w", err)
	}
	knownSet := lo.SliceToMap(known, func(h string) (string, bool) { return h, true })
	wanted := make(map[string]bool, len(keys))
	var added, legacy []string
	for _, k := range keys {
		h := domain.FileKeyHash(k)
		if !wanted[h] && !knownSet[h] {
			added = append(added, k)
		}
		wanted[h] = true
	}
	if len(added) > 0 {
		old, err := before()
		if err != nil {
			return err
		}
		oldSet := lo.SliceToMap(old, func(k string) (string, bool) { return k, true })
		legacy, added = lo.FilterReject(added, func(k string, _ int) bool { return oldSet[k] })
	}
	if err := attachFilesTx(tx, c.kbID, added, &w); err != nil {
		return err
	}
	if err := attachFilesTx(tx, c.kbID, legacy, nil); err != nil {
		return err
	}
	if err := insertFileRefsTx(tx, c, append(added, legacy...)); err != nil {
		return err
	}
	gone := lo.Filter(known, func(h string, _ int) bool { return !wanted[h] })
	sort.Strings(gone)
	for _, chunk := range lo.Chunk(gone, fileRefBatch) {
		if err := tx.Where("key_hash IN ? AND ref_type = ? AND ref_id = ?", chunk, c.refType, c.refID).
			Delete(&domain.FileRef{}).Error; err != nil {
			return fmt.Errorf("delete file refs: %w", err)
		}
	}
	return nil
}

// insertFileRefsTx records that c links to keys.
func insertFileRefsTx(tx *gorm.DB, c fileContent, keys []string) error {
	now := time.Now()
	rows := make([]domain.FileRef, 0, len(keys))
	for _, k := range keys {
		rows = append(rows, domain.FileRef{KeyHash: domain.FileKeyHash(k), RefType: c.refType, RefID: c.refID,
			KBID: c.kbID, NodeID: c.nodeID, CreatedAt: now})
	}
	return insertFileRefRowsTx(tx, rows)
}

// insertFileRefRowsTx inserts rows that are not there yet, in primary key
// order (concurrent writers of the same rows then wait for each other
// instead of deadlocking).
func insertFileRefRowsTx(tx *gorm.DB, rows []domain.FileRef) error {
	if len(rows) == 0 {
		return nil
	}
	sort.Slice(rows, func(i, j int) bool {
		a, b := rows[i], rows[j]
		if a.KeyHash != b.KeyHash {
			return a.KeyHash < b.KeyHash
		}
		if a.RefType != b.RefType {
			return a.RefType < b.RefType
		}
		return a.RefID < b.RefID
	})
	if err := tx.Clauses(clause.OnConflict{DoNothing: true}).CreateInBatches(&rows, fileRefBatch).Error; err != nil {
		return fmt.Errorf("insert file refs: %w", err)
	}
	return nil
}

// insertFileOwnersTx inserts owner rows that are not there yet; an existing
// row (who uploaded the file) is never changed.
func insertFileOwnersTx(tx *gorm.DB, rows []domain.FileOwner) error {
	if len(rows) == 0 {
		return nil
	}
	sort.Slice(rows, func(i, j int) bool {
		if rows[i].KeyHash != rows[j].KeyHash {
			return rows[i].KeyHash < rows[j].KeyHash
		}
		return rows[i].KBID < rows[j].KBID
	})
	if err := tx.Clauses(clause.OnConflict{DoNothing: true}).CreateInBatches(&rows, fileRefBatch).Error; err != nil {
		return fmt.Errorf("insert file owners: %w", err)
	}
	return nil
}

// loadFileOwnershipTx returns, for each key, who it belongs to. A knowledge
// base that no longer exists owns nothing, whether or not its rows are
// deleted yet (see deleteKBFileRows); if it enforced until then, the file is
// closed.
func loadFileOwnershipTx(tx *gorm.DB, keys []string) (map[string]domain.FileOwnership, error) {
	out := make(map[string]domain.FileOwnership, len(keys))
	named := map[string]bool{}
	for _, k := range keys {
		if p := domain.FileKeyPrefix(k); utils.IsUUID(p) {
			named[p] = true
		}
	}
	hashes := lo.Map(keys, func(k string, _ int) string { return domain.FileKeyHash(k) })
	var owners []domain.FileOwner
	for _, chunk := range lo.Chunk(hashes, fileRefBatch) {
		var rows []domain.FileOwner
		if err := tx.Model(&domain.FileOwner{}).Where("key_hash IN ?", chunk).Find(&rows).Error; err != nil {
			return nil, fmt.Errorf("get file owners: %w", err)
		}
		owners = append(owners, rows...)
	}
	for _, r := range owners {
		if r.KBID != "" {
			named[r.KBID] = true
		}
	}
	kbs, err := existingKBsTx(tx, lo.Keys(named))
	if err != nil {
		return nil, err
	}
	enforced, err := deletedEnforcingKBsTx(tx, lo.Filter(lo.Keys(named), func(id string, _ int) bool { return !kbs[id] }))
	if err != nil {
		return nil, err
	}
	byHash := map[string][]domain.FileOwner{}
	closed := map[string]bool{}
	for _, r := range owners {
		if r.KBID == "" || kbs[r.KBID] {
			byHash[r.KeyHash] = append(byHash[r.KeyHash], r)
		}
		if enforced[r.KBID] {
			closed[r.KeyHash] = true
		}
	}
	for i, k := range keys {
		p := domain.FileKeyPrefix(k)
		o := domain.FileOwnership{Rows: byHash[hashes[i]], Closed: closed[hashes[i]] || enforced[p]}
		if kbs[p] {
			o.PrefixKB = p
		}
		out[k] = o
	}
	return out, nil
}

// deletedEnforcingKBsTx returns which of ids, knowledge bases that do not
// exist (any more), enforced attachment access when they were deleted (see
// domain.FileAccessSetting).
func deletedEnforcingKBsTx(tx *gorm.DB, ids []string) (map[string]bool, error) {
	enforced := make(map[string]bool, len(ids))
	for _, chunk := range lo.Chunk(ids, fileRefBatch) {
		var found []string
		if err := tx.Model(&domain.FileAccessSetting{}).
			Where("kb_id IN ? AND mode = ?", chunk, domain.FileAccessEnforce).
			Pluck("kb_id", &found).Error; err != nil {
			return nil, fmt.Errorf("get modes of deleted knowledge bases: %w", err)
		}
		for _, id := range found {
			enforced[id] = true
		}
	}
	return enforced, nil
}

// existingKBsTx returns which of the knowledge bases ids exist.
func existingKBsTx(tx *gorm.DB, ids []string) (map[string]bool, error) {
	exist := make(map[string]bool, len(ids))
	for _, chunk := range lo.Chunk(ids, fileRefBatch) {
		var found []string
		if err := tx.Model(&domain.KnowledgeBase{}).Where("id IN ?", chunk).Pluck("id", &found).Error; err != nil {
			return nil, fmt.Errorf("get knowledge bases of files: %w", err)
		}
		for _, id := range found {
			exist[id] = true
		}
	}
	return exist, nil
}

// attachFilesTx makes the files keys belong to kbID where that is allowed.
//
// w saved content with new links to them: a file that belongs to kbID
// already, that w uploaded and no knowledge base uses yet, or that belongs
// to a knowledge base whose documents w manages may be used; a system
// administrator may use any file. Everything else (a file of another
// knowledge base or of a deleted one that enforced, a file nobody
// registered) stays as it is.
//
// w nil: content from before registration links to them, and who wrote it is
// not known. Files uploaded to another existing knowledge base, uploaded
// since registration by someone else, or of a deleted knowledge base that
// enforced stay as they are.
func attachFilesTx(tx *gorm.DB, kbID string, keys []string, w *domain.FileWriter) error {
	if len(keys) == 0 {
		return nil
	}
	owned, err := loadFileOwnershipTx(tx, keys)
	if err != nil {
		return err
	}
	allowed := make(map[string]bool, len(keys))
	var otherKBs []string
	for _, k := range keys {
		o := owned[k]
		if o.BelongsTo(kbID) {
			allowed[k] = true
			continue
		}
		if w == nil {
			registered := slices.ContainsFunc(o.Rows, func(r domain.FileOwner) bool {
				return r.Kind == domain.FileOwnerUpload || r.Kind == domain.FileOwnerVisitor
			})
			if o.PrefixKB == "" && !registered && !o.Closed {
				allowed[k] = true
			}
			continue
		}
		if len(o.KBs()) == 0 && !o.Closed && o.UploadedBy(domain.ConsoleUploader(w.UserID)) {
			allowed[k] = true
			continue
		}
		otherKBs = append(otherKBs, o.KBs()...)
	}
	if w != nil && !w.OwnKBOnly && w.UserID != "" && len(allowed) < len(keys) {
		rights, err := consoleRightsTx(tx, w.UserID, lo.Uniq(otherKBs))
		if err != nil {
			return err
		}
		for _, k := range keys {
			if rights.Admin || slices.ContainsFunc(owned[k].KBs(), rights.ManagesDocs) {
				allowed[k] = true
			}
		}
	}
	kind := domain.FileOwnerContent
	if w == nil {
		kind = domain.FileOwnerLegacy
	}
	now := time.Now()
	rows := make([]domain.FileOwner, 0, len(allowed))
	for k := range allowed {
		if slices.ContainsFunc(owned[k].Rows, func(r domain.FileOwner) bool { return r.KBID == kbID }) {
			continue
		}
		rows = append(rows, domain.FileOwner{KeyHash: domain.FileKeyHash(k), KBID: kbID, Kind: kind, CreatedAt: now})
	}
	return insertFileOwnersTx(tx, rows)
}

// consoleRightsTx returns what admin-console account userID may do in kbIDs.
// An account that does not exist (any more) may do nothing.
func consoleRightsTx(tx *gorm.DB, userID string, kbIDs []string) (domain.ConsoleRights, error) {
	rights := domain.ConsoleRights{Perms: map[string]consts.UserKBPermission{}}
	var roles []consts.UserRole
	if err := tx.Model(&domain.User{}).Where("id = ?", userID).Limit(1).Pluck("role", &roles).Error; err != nil {
		return rights, fmt.Errorf("get user role: %w", err)
	}
	if len(roles) == 0 {
		return rights, nil
	}
	if roles[0] == consts.UserRoleAdmin {
		rights.Admin = true
		return rights, nil
	}
	for _, chunk := range lo.Chunk(kbIDs, fileRefBatch) {
		var rows []domain.KBUsers
		if err := tx.Model(&domain.KBUsers{}).
			Select("kb_id, perm").
			Where("user_id = ? AND kb_id IN ?", userID, chunk).
			Find(&rows).Error; err != nil {
			return rights, fmt.Errorf("get user permissions: %w", err)
		}
		for _, r := range rows {
			rights.Perms[r.KBId] = r.Perm
		}
	}
	return rights, nil
}

// saveDraftFilesTx registers the links keys of a draft body that replaces
// oldContent. The keys are looked for in the new body before its
// transaction (domain.ExtractFileKeys), not while the document is locked.
func saveDraftFilesTx(tx *gorm.DB, kbID, nodeID string, keys []string, oldContent string, w domain.FileWriter) error {
	if len(keys) == 0 && !domain.ContentMayHaveFiles(oldContent) {
		return nil
	}
	return saveFileRefsTx(tx, fileContent{kbID: kbID, refType: domain.FileRefDraft, refID: nodeID, nodeID: nodeID}, keys,
		func() ([]string, error) { return domain.ExtractFileKeys(oldContent), nil }, w)
}

// saveSiteFilesTx registers the links keys of the settings that replace
// those of app appID. It locks the app row; a missing app is left to the
// caller.
func saveSiteFilesTx(ctx context.Context, tx *gorm.DB, appID, kbID string, keys []string) error {
	var apps []domain.App
	if err := tx.Model(&domain.App{}).
		Clauses(clause.Locking{Strength: clause.LockingStrengthUpdate}).
		Where("id = ? AND kb_id = ?", appID, kbID).
		Limit(1).Find(&apps).Error; err != nil {
		return err
	}
	if len(apps) == 0 {
		return gorm.ErrRecordNotFound
	}
	userID := ""
	if info := domain.GetAuthInfoFromCtx(ctx); info != nil {
		userID = info.UserId
	}
	return saveFileRefsTx(tx, fileContent{kbID: kbID, refType: domain.FileRefSite, refID: appID}, keys,
		func() ([]string, error) { return siteFileKeys(&apps[0].Settings) }, fileWriterFromCtx(ctx, userID))
}

func siteFileKeys(settings *domain.AppSettings) ([]string, error) {
	keys, err := domain.ExtractJSONFileKeys(settings)
	if err != nil {
		return nil, fmt.Errorf("read site settings: %w", err)
	}
	return keys, nil
}

// saveReleaseFilesTx registers the links of new published versions. What a
// link allows was decided when the draft was saved, not by the publisher;
// drafts saved before registration are registered here.
func saveReleaseFilesTx(tx *gorm.DB, kbID string, releases []*domain.NodeRelease) error {
	for _, chunk := range lo.Chunk(releases, 50) {
		keys := make(map[string][]string, len(chunk))
		var nodeIDs []string
		for _, r := range chunk {
			if k := domain.ExtractFileKeys(r.Content); len(k) > 0 {
				keys[r.NodeID] = k
				nodeIDs = append(nodeIDs, r.NodeID)
			}
		}
		if len(nodeIDs) == 0 {
			continue
		}
		var drafts []domain.FileRef
		if err := tx.Model(&domain.FileRef{}).
			Where("ref_type = ? AND ref_id IN ?", domain.FileRefDraft, nodeIDs).
			Find(&drafts).Error; err != nil {
			return fmt.Errorf("get draft file refs: %w", err)
		}
		registered := make(map[string]bool, len(drafts))
		for _, d := range drafts {
			registered[d.RefID+"/"+d.KeyHash] = true
		}
		var legacy []string
		var refs []domain.FileRef
		now := time.Now()
		for _, r := range chunk {
			for _, k := range keys[r.NodeID] {
				h := domain.FileKeyHash(k)
				if !registered[r.NodeID+"/"+h] {
					legacy = append(legacy, k)
					refs = append(refs, domain.FileRef{KeyHash: h, RefType: domain.FileRefDraft, RefID: r.NodeID, KBID: kbID, NodeID: r.NodeID, CreatedAt: now})
				}
				refs = append(refs, domain.FileRef{KeyHash: h, RefType: domain.FileRefRelease, RefID: r.ID, KBID: kbID, NodeID: r.NodeID, CreatedAt: now})
			}
		}
		if err := attachFilesTx(tx, kbID, lo.Uniq(legacy), nil); err != nil {
			return err
		}
		if err := insertFileRefRowsTx(tx, refs); err != nil {
			return err
		}
	}
	return nil
}

// deleteNodeFileRefsTx removes the links of deleted documents (drafts,
// published versions, comments). Which knowledge base the files belong to
// stays: its document managers can still open them. Call it after the
// documents were deleted: a save locks the document before its links, and
// the other order would deadlock with it.
func deleteNodeFileRefsTx(tx *gorm.DB, kbID string, nodeIDs []string) error {
	for _, chunk := range lo.Chunk(nodeIDs, fileRefBatch) {
		if err := deleteFileRows(tx, &domain.FileRef{}, func(q *gorm.DB) *gorm.DB {
			return q.Where("kb_id = ? AND node_id IN ?", kbID, chunk)
		}, 0); err != nil {
			return fmt.Errorf("delete file refs of documents: %w", err)
		}
	}
	return nil
}

// deleteFileRows deletes the rows of model selected by scope, at most
// fileDeleteRows with one statement, and pauses after each.
func deleteFileRows(db *gorm.DB, model any, scope func(*gorm.DB) *gorm.DB, pause time.Duration) error {
	for {
		var res *gorm.DB
		if db.Name() == "mysql" {
			res = scope(db).Limit(fileDeleteRows).Delete(model)
		} else {
			// PostgreSQL has no DELETE ... LIMIT
			page := scope(db.Model(model)).Select("ctid").Limit(fileDeleteRows)
			res = db.Where("ctid = ANY(ARRAY(?))", page).Delete(model)
		}
		if res.Error != nil {
			return res.Error
		}
		if res.RowsAffected < fileDeleteRows {
			return nil
		}
		if err := pauseFor(db.Statement.Context, pause); err != nil {
			return err
		}
	}
}

// deleteKBFileSettingTx deletes the attachment access setting of knowledge
// base kbID, which is being deleted or no longer exists, unless it enforces:
// then the setting stays, and with it the owners of its files (see
// domain.FileAccessSetting).
func deleteKBFileSettingTx(tx *gorm.DB, kbID string) error {
	if err := tx.Where("kb_id = ? AND mode <> ?", kbID, domain.FileAccessEnforce).
		Delete(&domain.FileAccessSetting{}).Error; err != nil {
		return fmt.Errorf("delete file access setting: %w", err)
	}
	return nil
}

// deleteKBFileRows deletes the links and owners recorded for knowledge base
// kbID, which no longer exists, in small statements with a pause after
// each. Until they are gone they count for nothing (loadFileOwnershipTx).
// The owners stay when it enforced: they tell which files were its own.
func deleteKBFileRows(db *gorm.DB, kbID string, pause time.Duration) error {
	if kbID == "" {
		// uploads made without a knowledge base
		return nil
	}
	enforced, err := deletedEnforcingKBsTx(db, []string{kbID})
	if err != nil {
		return err
	}
	models := []any{&domain.FileRef{}}
	if !enforced[kbID] {
		models = append(models, &domain.FileOwner{})
	}
	for _, m := range models {
		if err := deleteFileRows(db, m, func(q *gorm.DB) *gorm.DB { return q.Where("kb_id = ?", kbID) }, pause); err != nil {
			return fmt.Errorf("delete files of knowledge base: %w", err)
		}
	}
	return nil
}

func pauseFor(ctx context.Context, pause time.Duration) error {
	if pause <= 0 {
		return nil
	}
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-time.After(pause):
		return nil
	}
}

// cleanupKBFiles deletes, in the background, the links and owners of
// knowledge base kbID after its deletion committed. Rows left over (the
// process stopped, the database failed) are deleted by
// DeleteOrphanFileRows.
func cleanupKBFiles(ctx context.Context, db *gorm.DB, logger *log.Logger, kbID string) {
	cleanupDraftSnapshotsInBackground(ctx, func(ctx context.Context) {
		if err := deleteKBFileRows(db.WithContext(ctx), kbID, fileCleanupPause); err != nil {
			logger.Error("delete files of deleted knowledge base failed", log.String("kb_id", kbID), log.Error(err))
		}
	})
}

// fileCleanupPause: pause between two statements of a background cleanup
const fileCleanupPause = 100 * time.Millisecond

// DeleteOrphanFileRows deletes what is recorded for knowledge bases that no
// longer exist: left over by an interrupted cleanup, or by an older image,
// which deletes a knowledge base without them. Of one that enforced, the
// setting and the owners stay (deleteKBFileSettingTx).
func (r *FileAccessRepository) DeleteOrphanFileRows(ctx context.Context) error {
	db := r.db.WithContext(ctx)
	named := map[string]bool{}
	for _, m := range []any{&domain.FileAccessSetting{}, &domain.FileRef{}, &domain.FileOwner{}} {
		// from one knowledge base to the next in the index on kb_id: there
		// are few of them, and many rows of each
		for after := ""; ; {
			var ids []string
			if err := db.Model(m).Where("kb_id > ?", after).Order("kb_id").Limit(1).Pluck("kb_id", &ids).Error; err != nil {
				return fmt.Errorf("get knowledge bases with files: %w", err)
			}
			if len(ids) == 0 {
				break
			}
			after = ids[0]
			named[after] = true
		}
	}
	// read after the rows: a knowledge base is always there before them
	exist, err := existingKBsTx(db, lo.Keys(named))
	if err != nil {
		return err
	}
	for kbID := range named {
		if exist[kbID] {
			continue
		}
		if err := deleteKBFileSettingTx(db, kbID); err != nil {
			return err
		}
		if err := deleteKBFileRows(db, kbID, fileCleanupPause); err != nil {
			return err
		}
	}
	return nil
}
