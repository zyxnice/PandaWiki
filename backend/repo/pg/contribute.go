package pg

import (
	"context"
	"errors"
	"time"

	"gorm.io/gorm"

	"github.com/chaitin/panda-wiki/consts"
	"github.com/chaitin/panda-wiki/domain"
	"github.com/chaitin/panda-wiki/log"
	"github.com/chaitin/panda-wiki/store/pg"
)

// ContributeRepo stores contributions and applies their review (see
// domain/contribute_review.go). Every query is limited to one knowledge
// base.
//
// A review first moves the contribution out of pending with a conditional
// update (claimTx) and writes the draft in the same transaction: of two
// reviews of one contribution the second waits for the first and then finds
// nothing to update, and when the draft cannot be written the contribution
// stays pending. Lock order: contribution, knowledge base, nodes, file links.
type ContributeRepo struct {
	db     *pg.DB
	nodes  *NodeRepository
	logger *log.Logger
}

func NewContributeRepo(db *pg.DB, nodes *NodeRepository, logger *log.Logger) *ContributeRepo {
	return &ContributeRepo{db: db, nodes: nodes, logger: logger.WithModule("repo.pg.contribute")}
}

// contributeMaxPending is how many contributions of the kind of rv its
// submitter may have pending: changes of one document, or new documents.
func contributeMaxPending(rv *domain.ContributeReview) int {
	if rv.NodeID == "" {
		return domain.ContributeMaxPendingNew
	}
	return domain.ContributeMaxPendingPerDoc
}

// Create stores the pending contribution c with its review rv. Errors:
// domain.ErrContributeTooManyPending, domain.ErrContributeKBFull.
//
// The cap per document (and on new documents) is exact: each pending one
// takes a slot 1..max under a unique key, and an insert that loses a slot
// to one sent at the same time tries again. The two totals are counted
// before the insert, so requests sent at the same moment may pass them by a
// few.
func (r *ContributeRepo) Create(ctx context.Context, c *domain.Contribute, rv *domain.ContributeReview) error {
	limit := contributeMaxPending(rv)
	// every lost slot is one more of the submitter's own pending ones, so
	// after limit attempts all of them are taken
	for attempt := 0; attempt <= limit; attempt++ {
		err := r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
			return createContributeTx(tx, c, rv, limit)
		})
		if !errors.Is(err, gorm.ErrDuplicatedKey) {
			return err
		}
	}
	return domain.ErrContributeTooManyPending
}

func createContributeTx(tx *gorm.DB, c *domain.Contribute, rv *domain.ContributeReview, limit int) error {
	// both counts read the unique key only
	pending := func() *gorm.DB {
		return tx.Model(&domain.ContributeReview{}).Where("kb_id = ?", rv.KBID).Where("pending_slot IS NOT NULL")
	}
	var total int64
	if err := pending().Count(&total).Error; err != nil {
		return err
	}
	if total >= domain.ContributeMaxPendingPerKB {
		return domain.ErrContributeKBFull
	}
	var own []domain.ContributeReview
	if err := pending().Select("node_id, pending_slot").
		Where("submitter = ?", rv.Submitter).
		Limit(domain.ContributeMaxPendingPerSubmitter).
		Find(&own).Error; err != nil {
		return err
	}
	if len(own) >= domain.ContributeMaxPendingPerSubmitter {
		return domain.ErrContributeTooManyPending
	}
	used := map[int]bool{}
	for _, o := range own {
		if o.NodeID == rv.NodeID && o.PendingSlot != nil {
			used[*o.PendingSlot] = true
		}
	}
	slot := 0
	for s := 1; s <= limit; s++ {
		if !used[s] {
			slot = s
			break
		}
	}
	if slot == 0 {
		return domain.ErrContributeTooManyPending
	}
	rv.PendingSlot = &slot
	// the review first: a lost slot is noticed before the body is sent
	if err := tx.Create(rv).Error; err != nil {
		return err
	}
	return tx.Create(c).Error
}

// contributeQuery selects the contributions of kbID (c) with their review
// (r), document (n) and submitter (a).
func (r *ContributeRepo) contributeQuery(ctx context.Context, kbID string) *gorm.DB {
	return r.db.WithContext(ctx).
		Table("contributes AS c").
		Joins("LEFT JOIN nodes n ON n.id = c.node_id AND n.kb_id = c.kb_id").
		Joins("LEFT JOIN auths a ON a.id = c.auth_id AND a.kb_id = c.kb_id").
		Where("c.kb_id = ?", kbID)
}

func (r *ContributeRepo) contributeColumns() string {
	return "c.id, c.type, c.status, COALESCE(c.name, '') AS name, COALESCE(c.node_id, '') AS node_id, " +
		"COALESCE(" + r.db.JSONText("c.meta", "emoji") + ", '') AS emoji, " +
		"COALESCE(" + r.db.JSONText("c.meta", "content_type") + ", '') AS content_type, " +
		"c.reason, c.auth_id, COALESCE(" + r.db.JSONText("a.user_info", "username") + ", '') AS auth_name, " +
		"(a.id IS NOT NULL) AS auth_found, COALESCE(n.name, '') AS node_name, (n.id IS NOT NULL) AS node_found, " +
		"COALESCE(u.account, '') AS audit_account, c.audit_time, c.created_at, " +
		"COALESCE(r.parent_id, '') AS parent_id, COALESCE(r.base_release_id, '') AS base_release_id, " +
		"COALESCE(r.base_version, '') AS base_version, COALESCE(r.audit_reason, '') AS audit_reason"
}

// withReview adds what contributeColumns reads besides contributeQuery.
func withReview(q *gorm.DB) *gorm.DB {
	return q.Joins("LEFT JOIN contribute_reviews r ON r.contribute_id = c.id").
		Joins("LEFT JOIN users u ON u.id = c.audit_user_id")
}

// List returns the contributions f selects, newest first, without bodies,
// and how many there are. Ids are time-ordered (UUIDv7) and end the
// (kb_id) index, so a page is read in index order.
func (r *ContributeRepo) List(ctx context.Context, f domain.ContributeFilter) ([]*domain.ContributeRow, int64, error) {
	query := func() *gorm.DB {
		q := r.contributeQuery(ctx, f.KBID)
		if f.Status != "" {
			q = q.Where("c.status = ?", f.Status)
		}
		if f.NodeName != "" {
			p := "%" + escapeLike(f.NodeName) + "%"
			q = q.Where("(c.name LIKE ? OR n.name LIKE ?)", p, p)
		}
		if f.AuthName != "" {
			q = q.Where(r.db.JSONText("a.user_info", "username")+" LIKE ?", "%"+escapeLike(f.AuthName)+"%")
		}
		return q
	}
	var total int64
	if err := query().Count(&total).Error; err != nil {
		return nil, 0, err
	}
	rows := make([]*domain.ContributeRow, 0)
	if total == 0 {
		return rows, 0, nil
	}
	if err := withReview(query()).
		Select(r.contributeColumns()).
		Order("c.id DESC").
		Offset(f.Offset).
		Limit(f.Limit).
		Scan(&rows).Error; err != nil {
		return nil, 0, err
	}
	return rows, total, nil
}

// Get returns contribution id of kbID with its body;
// domain.ErrContributeNotFound when there is none.
func (r *ContributeRepo) Get(ctx context.Context, kbID, id string) (*domain.ContributeDetailRow, error) {
	var rows []*domain.ContributeDetailRow
	if err := withReview(r.contributeQuery(ctx, kbID)).
		Select(r.contributeColumns()+", c.content").
		Where("c.id = ?", id).
		Limit(1).
		Scan(&rows).Error; err != nil {
		return nil, err
	}
	if len(rows) == 0 {
		return nil, domain.ErrContributeNotFound
	}
	return rows[0], nil
}

// claimTx moves contribution id of kbID from pending to status and frees
// its slot. nodeID ("" = unchanged) is the document it became. Errors:
// domain.ErrContributeHandled when it is not pending any more,
// domain.ErrContributeNotFound when there is no such contribution.
func claimTx(tx *gorm.DB, kbID, id string, status consts.ContributeStatus, userID, nodeID, auditReason string) error {
	now := time.Now()
	updates := map[string]any{"status": status, "audit_user_id": userID, "audit_time": now, "updated_at": now}
	if nodeID != "" {
		updates["node_id"] = nodeID
	}
	res := tx.Model(&domain.Contribute{}).
		Where("id = ? AND kb_id = ?", id, kbID).
		Where("status = ?", consts.ContributeStatusPending).
		Updates(updates)
	if res.Error != nil {
		return res.Error
	}
	if res.RowsAffected != 1 {
		var n int64
		if err := tx.Model(&domain.Contribute{}).Where("id = ? AND kb_id = ?", id, kbID).Count(&n).Error; err != nil {
			return err
		}
		if n == 0 {
			return domain.ErrContributeNotFound
		}
		return domain.ErrContributeHandled
	}
	return tx.Model(&domain.ContributeReview{}).
		Where("contribute_id = ? AND kb_id = ?", id, kbID).
		Updates(map[string]any{"pending_slot": nil, "audit_reason": auditReason}).Error
}

// Reject refuses a pending contribution. Errors: see claimTx.
func (r *ContributeRepo) Reject(ctx context.Context, kbID, id, userID, auditReason string) error {
	return r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		return claimTx(tx, kbID, id, consts.ContributeStatusRejected, userID, "", auditReason)
	})
}

// contributionFileWriter: a reader wrote the links of a contribution, and who
// approves it does not vouch for the files, like who restores a version. The
// links are registered like those of any draft, but only open what belongs to
// the knowledge base already: a system administrator, who may use any file,
// must not attach one of another knowledge base by approving.
var contributionFileWriter = domain.FileWriter{OwnKBOnly: true}

// ApproveNew approves the pending new document id and creates it as an
// unpublished document (req, checked and with the permissions of its
// folder as in NodeRepository.Create) by userID. It returns the id of the
// document. Errors: see claimTx and NodeRepository.Create.
func (r *ContributeRepo) ApproveNew(ctx context.Context, id string, req *domain.CreateNodeReq, userID string) (string, error) {
	return r.nodes.createNode(ctx, req, userID, contributionFileWriter, func(tx *gorm.DB, nodeID string) error {
		return claimTx(tx, req.KBID, id, consts.ContributeStatusApproved, userID, nodeID, "")
	})
}

// ApproveEdit approves a pending change and writes its body into the
// document's draft. The title, emoji and everything else of the draft stay;
// the replaced draft is always kept as a snapshot. Errors: see claimTx;
// domain.ErrContributeNodeDeleted, a *domain.NodeDraftConflictError (the
// draft is not a.DraftVersion), domain.ErrContributeOverwrite.
func (r *ContributeRepo) ApproveEdit(ctx context.Context, a *domain.ContributeEditApproval) (*domain.NodeDraftWriteResult, error) {
	if a.DraftVersion == "" {
		return nil, domain.ErrNodeDraftBaseVersionRequired
	}
	fileKeys := domain.ExtractFileKeys(a.Content)
	var res *domain.NodeDraftWriteResult
	err := r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := claimTx(tx, a.KBID, a.ContributeID, consts.ContributeStatusApproved, a.UserID, "", ""); err != nil {
			return err
		}
		cur, err := lockNodeForDraftTx(tx, a.KBID, a.NodeID)
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return domain.ErrContributeNodeDeleted
		}
		if err != nil {
			return err
		}
		if cur.Type == domain.NodeTypeFolder {
			return domain.ErrNodeDraftFolder
		}
		// body and content type go together; "" (stored before content
		// types were) means HTML and stays as it is
		contentType := a.ContentType
		if contentType != domain.ContentTypeMD && cur.Meta.ContentType != domain.ContentTypeMD {
			contentType = cur.Meta.ContentType
		}
		dw, err := r.nodes.prepareDraftWriteTx(tx, cur, draftChange{
			name:        cur.Name,
			content:     a.Content,
			contentType: contentType,
			baseVersion: &a.DraftVersion,
			writer:      domain.NodeDraftSnapshotWriter{UserID: a.UserID, Source: domain.NodeDraftSourceContribution, Force: true},
		})
		if err != nil {
			return err
		}
		res = &dw.NodeDraftWriteResult
		if !res.Changed {
			return nil
		}
		if !a.Overwrite && domain.ContributeOutdated(a.BaseVersion, a.Name, cur.Content, cur.Meta.ContentType) {
			return domain.ErrContributeOverwrite
		}
		if err := saveDraftFilesTx(tx, cur.KBID, cur.ID, fileKeys, cur.Content, contributionFileWriter); err != nil {
			return err
		}
		updates, editTime := draftWriteUpdates(cur, a.UserID)
		updates["content"] = a.Content
		metaExpr, metaArgs := r.db.JSONOrEmpty("meta"), []any{}
		if contentType != cur.Meta.ContentType {
			metaExpr, metaArgs = r.db.JSONSetText(metaExpr, "content_type"), append(metaArgs, contentType)
		}
		metaExpr, metaArgs = r.nodes.setDraftStamp(metaExpr, metaArgs, cur, dw, editTime)
		updates["meta"] = gorm.Expr(metaExpr, metaArgs...)
		return tx.Model(&domain.Node{}).Where("id = ?", cur.ID).Where("kb_id = ?", cur.KBID).Updates(updates).Error
	})
	if err != nil {
		return nil, err
	}
	return res, nil
}
