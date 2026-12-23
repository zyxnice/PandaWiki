package pg

import (
	"context"
	"fmt"
	"time"

	"github.com/samber/lo"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"github.com/chaitin/panda-wiki/domain"
	"github.com/chaitin/panda-wiki/log"
	"github.com/chaitin/panda-wiki/store/pg"
)

// FileAccessRepository reads what is registered about uploaded files and
// keeps the attachment access settings. Every query is bounded and uses the
// primary key or an index.
type FileAccessRepository struct {
	db     *pg.DB
	logger *log.Logger
}

func NewFileAccessRepository(db *pg.DB, logger *log.Logger) *FileAccessRepository {
	return &FileAccessRepository{db: db, logger: logger.WithModule("repo.pg.file_access")}
}

// RegisterUpload records that object key was just uploaded: to which
// knowledge base ("" for none), how, and by whom.
func (r *FileAccessRepository) RegisterUpload(ctx context.Context, key, kbID string, kind domain.FileOwnerKind, uploader string) error {
	return insertFileOwnersTx(r.db.WithContext(ctx), []domain.FileOwner{{
		KeyHash: domain.FileKeyHash(key), KBID: kbID, Kind: kind, Uploader: uploader, CreatedAt: time.Now(),
	}})
}

// GetModes returns the knowledge bases whose mode is not off, and those that
// were deleted while they enforced.
func (r *FileAccessRepository) GetModes(ctx context.Context) (domain.FileAccessModes, error) {
	var rows []struct {
		KBID    string `gorm:"column:kb_id"`
		Mode    domain.FileAccessMode
		Deleted bool
	}
	if err := r.db.WithContext(ctx).Table("file_access_settings AS s").
		Select("s.kb_id, s.mode, kb.id IS NULL AS deleted").
		Joins("LEFT JOIN knowledge_bases kb ON kb.id = s.kb_id").
		Where("s.mode <> ?", domain.FileAccessOff).
		Scan(&rows).Error; err != nil {
		return domain.FileAccessModes{}, fmt.Errorf("get file access modes: %w", err)
	}
	modes := domain.FileAccessModes{KBs: map[string]domain.FileAccessMode{}, Deleted: map[string]bool{}}
	for _, row := range rows {
		switch {
		case !row.Deleted:
			modes.KBs[row.KBID] = row.Mode
		case row.Mode == domain.FileAccessEnforce:
			modes.Deleted[row.KBID] = true
		}
	}
	return modes, nil
}

// SetMode switches the mode of knowledge base kbID; gorm.ErrRecordNotFound
// when there is no such knowledge base.
func (r *FileAccessRepository) SetMode(ctx context.Context, kbID string, mode domain.FileAccessMode, userID string) error {
	return r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		// lock the row so a deletion cannot leave a setting behind
		var ids []string
		if err := tx.Model(&domain.KnowledgeBase{}).
			Clauses(clause.Locking{Strength: clause.LockingStrengthUpdate}).
			Where("id = ?", kbID).Limit(1).Pluck("id", &ids).Error; err != nil {
			return err
		}
		if len(ids) == 0 {
			return gorm.ErrRecordNotFound
		}
		return tx.Clauses(clause.OnConflict{
			Columns:   []clause.Column{{Name: "kb_id"}},
			DoUpdates: clause.AssignmentColumns([]string{"mode", "updated_by", "updated_at"}),
		}).Create(&domain.FileAccessSetting{KBID: kbID, Mode: mode, UpdatedBy: userID, UpdatedAt: time.Now()}).Error
	})
}

// GetOwnership returns who the file of object key belongs to.
func (r *FileAccessRepository) GetOwnership(ctx context.Context, key string) (domain.FileOwnership, error) {
	owned, err := loadFileOwnershipTx(r.db.WithContext(ctx), []string{key})
	if err != nil {
		return domain.FileOwnership{}, err
	}
	return owned[key], nil
}

// GetOwnerships is GetOwnership for several keys, with the same few
// queries.
func (r *FileAccessRepository) GetOwnerships(ctx context.Context, keys []string) (map[string]domain.FileOwnership, error) {
	return loadFileOwnershipTx(r.db.WithContext(ctx), keys)
}

// GetConsoleRights returns what admin-console account userID may do in
// kbIDs.
func (r *FileAccessRepository) GetConsoleRights(ctx context.Context, userID string, kbIDs []string) (domain.ConsoleRights, error) {
	return consoleRightsTx(r.db.WithContext(ctx), userID, kbIDs)
}

// UsedBySite reports whether the settings of a site of one of kbIDs use the
// file.
func (r *FileAccessRepository) UsedBySite(ctx context.Context, keyHash string, kbIDs []string) (bool, error) {
	if len(kbIDs) == 0 {
		return false, nil
	}
	var ids []string
	if err := r.db.WithContext(ctx).Model(&domain.FileRef{}).
		Where("key_hash = ? AND ref_type = ? AND kb_id IN ?", keyHash, domain.FileRefSite, kbIDs).
		Limit(1).Pluck("ref_id", &ids).Error; err != nil {
		return false, fmt.Errorf("get site file refs: %w", err)
	}
	return len(ids) > 0, nil
}

// PublishedFileRef is a published version that uses a file.
type PublishedFileRef struct {
	RefID  string
	NodeID string
}

// GetPublishedRefs returns up to limit documents of kbID whose version in
// release releaseID uses the file, ordered by version id, after afterRefID.
func (r *FileAccessRepository) GetPublishedRefs(ctx context.Context, kbID, releaseID, keyHash, afterRefID string, limit int) ([]PublishedFileRef, error) {
	var refs []PublishedFileRef
	if err := r.db.WithContext(ctx).Table("file_refs AS r").
		Select("r.ref_id, r.node_id").
		Joins("JOIN kb_release_node_releases k ON k.release_id = ? AND k.node_release_id = r.ref_id", releaseID).
		Where("r.key_hash = ? AND r.ref_type = ? AND r.ref_id > ? AND r.kb_id = ?", keyHash, domain.FileRefRelease, afterRefID, kbID).
		Order("r.ref_id").
		Limit(limit).
		Scan(&refs).Error; err != nil {
		return nil, fmt.Errorf("get published file refs: %w", err)
	}
	return refs, nil
}

// GetCommentNodes returns up to limit documents of kbID that have a comment
// with the file as a picture which readers of the document see (the same
// comments as CommentRepository.GetCommentList).
func (r *FileAccessRepository) GetCommentNodes(ctx context.Context, kbID, keyHash string, limit int) ([]string, error) {
	query := r.db.WithContext(ctx).Table("file_refs AS r").
		Joins("JOIN comments c ON c.id = r.ref_id AND c.kb_id = r.kb_id AND c.node_id = r.node_id").
		Where("r.key_hash = ? AND r.ref_type = ? AND r.kb_id = ?", keyHash, domain.FileRefComment, kbID)
	if domain.GetBaseEditionLimitation(ctx).AllowCommentAudit {
		query = query.Where("c.status = ?", domain.CommentStatusAccepted)
	}
	var ids []string
	if err := query.Order("r.ref_id").Limit(limit).Pluck("r.node_id", &ids).Error; err != nil {
		return nil, fmt.Errorf("get comment file refs: %w", err)
	}
	return ids, nil
}

// GetUnusableNodes returns up to limit documents of kbID whose draft or
// version in release releaseID links to files the knowledge base may not
// use, those with most such files first.
func (r *FileAccessRepository) GetUnusableNodes(ctx context.Context, kbID, releaseID string, limit int) ([]domain.FileUnusableNode, error) {
	nodes := make([]domain.FileUnusableNode, 0)
	// by document and by the latest release, not by the references of kbID:
	// those include every version ever published. Only indexes are read.
	if err := r.db.WithContext(ctx).Raw(`SELECT u.node_id, COUNT(DISTINCT u.key_hash) AS files FROM (
			SELECT n.id AS node_id, r.key_hash FROM nodes n
			JOIN file_refs r ON r.ref_type = ? AND r.ref_id = n.id
			LEFT JOIN file_owners o ON o.key_hash = r.key_hash AND o.kb_id = ?
			WHERE n.kb_id = ? AND o.key_hash IS NULL
			UNION ALL
			SELECT k.node_id, r.key_hash FROM kb_release_node_releases k
			JOIN file_refs r ON r.ref_type = ? AND r.ref_id = k.node_release_id
			LEFT JOIN file_owners o ON o.key_hash = r.key_hash AND o.kb_id = ?
			WHERE k.release_id = ? AND o.key_hash IS NULL
		) u GROUP BY u.node_id ORDER BY files DESC, u.node_id LIMIT ?`,
		domain.FileRefDraft, kbID, kbID, domain.FileRefRelease, kbID, releaseID, limit).
		Scan(&nodes).Error; err != nil {
		return nil, fmt.Errorf("get documents with unusable files: %w", err)
	}
	if len(nodes) == 0 {
		return nodes, nil
	}
	var names []domain.Node
	if err := r.db.WithContext(ctx).Model(&domain.Node{}).Select("id, name").
		Where("kb_id = ? AND id IN ?", kbID, lo.Map(nodes, func(n domain.FileUnusableNode, _ int) string { return n.NodeID })).
		Find(&names).Error; err != nil {
		return nil, fmt.Errorf("get document names: %w", err)
	}
	byID := lo.KeyBy(names, func(n domain.Node) string { return n.ID })
	for i := range nodes {
		nodes[i].Name = byID[nodes[i].NodeID].Name
	}
	return nodes, nil
}
