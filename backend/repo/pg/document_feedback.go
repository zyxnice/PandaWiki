package pg

import (
	"context"

	"github.com/samber/lo"
	"gorm.io/gorm"

	"github.com/chaitin/panda-wiki/domain"
	"github.com/chaitin/panda-wiki/log"
	"github.com/chaitin/panda-wiki/store/pg"
)

// DocumentFeedbackRepository stores what readers report about documents
// (table document_feedbacks).
type DocumentFeedbackRepository struct {
	db     *pg.DB
	logger *log.Logger
}

func NewDocumentFeedbackRepository(db *pg.DB, logger *log.Logger) *DocumentFeedbackRepository {
	return &DocumentFeedbackRepository{db: db, logger: logger.WithModule("repo.pg.document_feedback")}
}

func (r *DocumentFeedbackRepository) CreateDocumentFeedback(ctx context.Context, f *domain.DocumentFeedback) error {
	return r.db.WithContext(ctx).Create(f).Error
}

// ListDocumentFeedbacks returns one page of the feedback of req.KbID (of
// one document when req.NodeID is set), newest first, and the total. The
// rows are read through the kb_id index in primary key order; feedback on a
// deleted document is included with NodeDeleted set.
func (r *DocumentFeedbackRepository) ListDocumentFeedbacks(ctx context.Context, req *domain.DocumentFeedbackListReq) ([]*domain.DocumentFeedbackListItem, int64, error) {
	query := func() *gorm.DB {
		q := r.db.WithContext(ctx).Table("document_feedbacks AS f").Where("f.kb_id = ?", req.KbID)
		if req.NodeID != "" {
			q = q.Where("f.node_id = ?", req.NodeID)
		}
		return q
	}
	var total int64
	if err := query().Count(&total).Error; err != nil {
		return nil, 0, err
	}
	items := []*domain.DocumentFeedbackListItem{}
	if err := query().
		Joins("LEFT JOIN nodes n ON n.id = f.node_id AND n.kb_id = f.kb_id").
		Select("f.id, f.kb_id, f.node_id, f.content, f.correction_suggestion, f.info, f.created_at, " +
			"COALESCE(n.name, '') AS node_name, n.id IS NULL AS node_deleted").
		Order("f.id DESC").
		Offset(req.Offset()).
		Limit(req.Limit()).
		Find(&items).Error; err != nil {
		return nil, 0, err
	}
	return items, total, nil
}

// DeleteDocumentFeedbacks deletes all of ids, or none of them
// (domain.ErrDocumentFeedbackNotInKB) when any is not feedback of kbID.
func (r *DocumentFeedbackRepository) DeleteDocumentFeedbacks(ctx context.Context, kbID string, ids []int64) error {
	ids = lo.Uniq(ids)
	return r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		res := tx.Where("kb_id = ? AND id IN ?", kbID, ids).Delete(&domain.DocumentFeedback{})
		if res.Error != nil {
			return res.Error
		}
		if res.RowsAffected != int64(len(ids)) {
			return domain.ErrDocumentFeedbackNotInKB
		}
		return nil
	})
}
