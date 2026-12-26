package pg

import (
	"context"

	"github.com/samber/lo"
	"gorm.io/gorm"

	"github.com/chaitin/panda-wiki/consts"
	"github.com/chaitin/panda-wiki/domain"
	"github.com/chaitin/panda-wiki/log"
	"github.com/chaitin/panda-wiki/store/pg"
)

type CommentRepository struct {
	db     *pg.DB
	logger *log.Logger
}

func NewCommentRepository(db *pg.DB, logger *log.Logger) *CommentRepository {
	return &CommentRepository{db: db, logger: logger.WithModule("repo.pg.comment")}
}

// CreateComment saves comment. fileKeys are the pictures of it that its
// readers may open: files the commenter uploaded (see
// FileAccessUsecase.ClaimVisitorFiles); other links open nothing.
func (r *CommentRepository) CreateComment(ctx context.Context, comment *domain.Comment, fileKeys ...string) error {
	if len(fileKeys) == 0 {
		return r.db.WithContext(ctx).Create(comment).Error
	}
	return r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		// 插入到数据库中
		if err := tx.Create(comment).Error; err != nil {
			return err
		}
		return insertFileRefsTx(tx, fileContent{kbID: comment.KbID, refType: domain.FileRefComment, refID: comment.ID, nodeID: comment.NodeID}, fileKeys)
	})
}

func (r *CommentRepository) GetCommentList(ctx context.Context, kbID, nodeID string) ([]*domain.ShareCommentListItem, int64, error) {
	// 按照时间排序来查询node_id的comments（node_id 来自请求，限定 kb_id）
	var comments []*domain.ShareCommentListItem
	query := r.db.WithContext(ctx).Model(&domain.Comment{}).Where("kb_id = ? AND node_id = ?", kbID, nodeID)

	if domain.GetBaseEditionLimitation(ctx).AllowCommentAudit {
		query = query.Where("status = ?", domain.CommentStatusAccepted) //accepted
	}

	var count int64
	if err := query.Count(&count).Error; err != nil {
		return nil, 0, err
	}

	if err := query.Order("created_at DESC").Find(&comments).Error; err != nil {
		return nil, 0, err
	}

	return comments, count, nil

}

func (r *CommentRepository) GetCommentListByKbID(ctx context.Context, req *domain.CommentListReq, edition consts.LicenseEdition) ([]*domain.CommentListItem, int64, error) {
	comments := []*domain.CommentListItem{}
	query := r.db.WithContext(ctx).Model(&domain.Comment{}).Where("comments.kb_id = ?", req.KbID)
	var count int64
	if req.Status == nil {
		if err := query.Count(&count).Error; err != nil {
			return nil, 0, err
		}
	} else {
		if domain.GetBaseEditionLimitation(ctx).AllowCommentAudit {
			query = query.Where("comments.status = ?", *req.Status)
		}
		// 按照时间排序来查询kb_id的comments ->reject pending accepted
		if err := query.Count(&count).Error; err != nil {
			return nil, 0, err
		}
	}

	// select
	if err := query.
		Joins("left join nodes on comments.node_id = nodes.id").
		Select("comments.*, nodes.name as node_name, nodes.type as app_type").
		Offset(req.Offset()).
		Limit(req.Limit()).
		Order("comments.created_at DESC, comments.id DESC").
		Find(&comments).Error; err != nil {
		return nil, 0, err
	}

	// success
	return comments, count, nil

}

func (r *CommentRepository) CommentDelete(ctx context.Context, kbID string, commentIDs []string) error {
	return r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := tx.Where("kb_id = ? AND id IN (?)", kbID, commentIDs).Delete(&domain.Comment{}).Error; err != nil {
			return err
		}
		return tx.Where("ref_type = ? AND ref_id IN ? AND kb_id = ?", domain.FileRefComment, commentIDs, kbID).Delete(&domain.FileRef{}).Error
	})
}

// ModerateComments sets the status of all commentIDs, or of none of them
// (domain.ErrCommentNotInKB) when any is not a comment of kbID. Setting the
// status a comment already has succeeds as well: RowsAffected counts matched
// rows on both databases (MySQL connects with clientFoundRows).
func (r *CommentRepository) ModerateComments(ctx context.Context, kbID string, commentIDs []string, status domain.CommentStatus) error {
	ids := lo.Uniq(commentIDs)
	return r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		res := tx.Model(&domain.Comment{}).Where("kb_id = ? AND id IN ?", kbID, ids).Update("status", status)
		if res.Error != nil {
			return res.Error
		}
		if res.RowsAffected != int64(len(ids)) {
			return domain.ErrCommentNotInKB
		}
		return nil
	})
}

// CountAcceptedComments returns how many of commentIDs are comments readers
// see on nodeID of kbID.
func (r *CommentRepository) CountAcceptedComments(ctx context.Context, kbID, nodeID string, commentIDs []string) (int64, error) {
	var n int64
	err := r.db.WithContext(ctx).Model(&domain.Comment{}).
		Where("kb_id = ? AND node_id = ? AND status = ? AND id IN ?", kbID, nodeID, domain.CommentStatusAccepted, commentIDs).
		Count(&n).Error
	return n, err
}
