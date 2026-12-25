package pg

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"github.com/google/uuid"
	"github.com/lib/pq"
	"github.com/samber/lo"
	"github.com/samber/lo/mutable"

	v1 "github.com/chaitin/panda-wiki/api/node/v1"
	shareV1 "github.com/chaitin/panda-wiki/api/share/v1"
	"github.com/chaitin/panda-wiki/consts"
	"github.com/chaitin/panda-wiki/domain"
	"github.com/chaitin/panda-wiki/log"
	"github.com/chaitin/panda-wiki/store/pg"
)

type NodeRepository struct {
	db     *pg.DB
	logger *log.Logger
}

func NewNodeRepository(db *pg.DB, logger *log.Logger) *NodeRepository {
	return &NodeRepository{db: db, logger: logger.WithModule("repo.pg.node")}
}

func (r *NodeRepository) Create(ctx context.Context, req *domain.CreateNodeReq, userId string) (string, error) {
	return r.createNode(ctx, req, userId, fileWriterFromCtx(ctx, userId), nil)
}

// createNode creates a node by userId; writer is who vouches for the files it
// links to. first (optional) runs at the start of the same transaction with
// the id of the new node.
func (r *NodeRepository) createNode(ctx context.Context, req *domain.CreateNodeReq, userId string, writer domain.FileWriter, first func(tx *gorm.DB, nodeID string) error) (string, error) {
	nodeID, err := uuid.NewV7()
	if err != nil {
		return "", err
	}
	nodeIDStr := nodeID.String()
	fileKeys := domain.ExtractFileKeys(req.Content)
	err = r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if first != nil {
			if err := first(tx, nodeIDStr); err != nil {
				return err
			}
		}
		// Always the tree lock first (lock order: knowledge base, then
		// nodes). The parent cannot be deleted or moved, nor the
		// permissions the new node takes changed, between their read and
		// the insert. Also at the top level: when the positions there are
		// used up, the create renumbers every top-level node from the order
		// it read, which must not undo a move committed meanwhile nor lock
		// those rows against a release or a permission change in another
		// order.
		if err := lockNodeTreeTx(tx, req.KBID); err != nil {
			return err
		}
		// check count
		var count int64
		if err := tx.Model(&domain.Node{}).
			Where("kb_id = ?", req.KBID).
			Count(&count).Error; err != nil {
			return err
		}
		if count >= int64(req.MaxNode) {
			return domain.ErrMaxNodeLimitReached
		}
		// the nav comes from the request: it must be one of the knowledge base
		var navs int64
		if err := tx.Model(&domain.Nav{}).Where("id = ? AND kb_id = ?", req.NavId, req.KBID).Count(&navs).Error; err != nil {
			return err
		}
		if navs == 0 {
			return domain.ErrInvalidNav
		}
		// a new node has no descendants: only the parent itself is checked
		if err := validateParentTx(tx, req.KBID, req.ParentID, nil); err != nil {
			return err
		}
		if req.ParentID != "" && nodeTreeValidatedHook != nil {
			nodeTreeValidatedHook()
		}
		var maxPos float64
		query := tx.WithContext(ctx).
			Model(&domain.Node{}).
			Where("kb_id = ?", req.KBID)

		if req.ParentID == "" {
			query = query.Where("parent_id IS NULL OR parent_id = ''")
		} else {
			query = query.Where("parent_id = ?", req.ParentID)
		}

		if err := query.
			Select("COALESCE(MAX(position), 0)").
			Scan(&maxPos).Error; err != nil {
			return err
		}

		var newPos float64
		if req.Position != nil { // user specify position
			if *req.Position > domain.MaxPosition || *req.Position < 0 {
				return errors.New("specified position is out of range")
			}
			newPos = *req.Position
		} else { // default the last
			newPos = maxPos + (domain.MaxPosition-maxPos)/2.0
			if newPos-maxPos < domain.MinPositionGap {
				if err := r.reorderPositionsByParentID(tx, req.KBID, req.ParentID); err != nil {
					return err
				}
			}
		}

		// permissions: a new node takes its parent folder's (open at the top
		// level) and follows them; a copy of a node that keeps its own
		// permissions keeps the same ones
		acl, inherit := domain.OpenNodeACL(), true
		var src *domain.NodeACL
		if req.CopyFrom != "" {
			s, srcInherits, err := nodeACLTx(tx, req.KBID, req.CopyFrom)
			if err != nil {
				if errors.Is(err, gorm.ErrRecordNotFound) {
					return domain.ErrInvalidCopySource
				}
				return err
			}
			src = &s
			if !srcInherits {
				acl, inherit = s, false
			}
		}
		if inherit {
			parentACL, _, err := nodeACLTx(tx, req.KBID, req.ParentID)
			if err != nil {
				return err
			}
			acl = parentACL
		}
		// a copy (of a node that inherits) that lets more people in than the
		// original, e.g. a document of a restricted folder copied to the top
		// level, needs the same confirmation as a move doing that
		if src != nil && inherit {
			if err := confirmCopyACLTx(tx, req, *src, acl); err != nil {
				return err
			}
		}
		if nodeACLReadHook != nil {
			nodeACLReadHook()
		}

		now := time.Now().Truncate(time.Microsecond) // as precise as the columns
		meta := domain.NodeMeta{Emoji: req.Emoji}
		if req.Summary != nil {
			meta.Summary = *req.Summary
		}
		if req.ContentType != nil {
			meta.ContentType = *req.ContentType
		}
		// the first draft is this user's too
		meta.NodeDraftStamp = domain.NewNodeDraftStamp(domain.NodeDraftVersion(req.Name, req.Content, meta.ContentType), userId, req.Source, now)
		meta.RowTime = domain.NodeDraftRowTime(now)

		node := &domain.Node{
			ID:        nodeIDStr,
			KBID:      req.KBID,
			NavId:     req.NavId,
			Name:      req.Name,
			Content:   req.Content,
			Meta:      meta,
			Type:      req.Type,
			ParentID:  req.ParentID,
			Position:  newPos,
			Status:    domain.NodeStatusUnreleased,
			CreatorId: userId,
			EditorId:  userId,
			CreatedAt: now,
			UpdatedAt: now,
			EditTime:  now,
			RagInfo: domain.RagInfo{
				Status:  consts.NodeRagStatusPending,
				Message: "",
			},
			Permissions: acl.Permissions,
		}

		if err := tx.Create(node).Error; err != nil {
			return err
		}
		if err := saveDraftFilesTx(tx, req.KBID, nodeIDStr, fileKeys, "", writer); err != nil {
			return err
		}
		if err := replaceNodeGrantsTx(tx, []string{nodeIDStr}, func(string) domain.NodeACL { return acl }); err != nil {
			return err
		}
		return writeNodeACLInheritsTx(tx, req.KBID, map[string]bool{nodeIDStr: inherit}, nil)
	})
	if err != nil {
		return "", err
	}

	return nodeIDStr, nil
}

// confirmCopyACLTx refuses (*domain.NodeACLWidenError) a copy of
// req.CopyFrom, whose permissions are src, that would get the wider acl,
// unless req.ConfirmWiden is the token of that widening.
func confirmCopyACLTx(tx *gorm.DB, req *domain.CreateNodeReq, src, acl domain.NodeACL) error {
	gp, err := loadGroupParentsTx(tx, req.KBID)
	if err != nil {
		return err
	}
	if !(&aclTree{groupParent: gp}).widens(src, acl) {
		return nil
	}
	var names []string
	if err := tx.Model(&domain.Node{}).Where("id = ? AND kb_id = ?", req.CopyFrom, req.KBID).Pluck("name", &names).Error; err != nil {
		return err
	}
	impact := domain.NodeACLImpact{Changed: 1, Widened: 1, WidenedNames: names,
		Token: domain.NodeACLWidenToken([]string{"copy:" + widenEntry(req.CopyFrom, src, acl)})}
	if req.ConfirmWiden != impact.Token {
		return &domain.NodeACLWidenError{Impact: impact}
	}
	return nil
}

func (r *NodeRepository) GetList(ctx context.Context, req *domain.GetNodeListReq) ([]*domain.NodeListItemResp, error) {
	var nodes []*domain.NodeListItemResp
	query := r.db.WithContext(ctx).
		Model(&domain.Node{}).
		Joins("LEFT JOIN users cu ON nodes.creator_id = cu.id").
		Joins("LEFT JOIN users eu ON nodes.editor_id = eu.id").
		Where("nodes.kb_id = ?", req.KBID).
		Select("cu.account AS creator, eu.account AS editor, nodes.editor_id, nodes.nav_id, nodes.rag_info, nodes.creator_id, nodes.id, nodes.permissions, nodes.type, nodes.status, nodes.name, nodes.parent_id, nodes.position, nodes.created_at, nodes.edit_time as updated_at, " + r.db.JSONText("nodes.meta", "draft_edited_at") + " as draft_edited_at, " + r.db.JSONText("nodes.meta", "summary") + " as summary, " + r.db.JSONText("nodes.meta", "emoji") + " as emoji, " + r.db.JSONText("nodes.meta", "content_type") + " as content_type")
	if req.Search != "" {
		searchPattern := "%" + req.Search + "%"
		query = query.Where("name LIKE ? OR content LIKE ?", searchPattern, searchPattern)
	}
	if req.NavId != "" {
		query = query.Where("nodes.nav_id = ?", req.NavId)
	}
	if err := r.findWithContentSearch(ctx, query, req.Search, &nodes); err != nil {
		return nil, err
	}
	r.setNodesLastEdited(nodes)
	return nodes, nil
}

// setNodesLastEdited sets UpdatedAt of listed nodes, read from edit_time, to
// when the title or body was last saved if that is later: edit_time used to
// stay the time of the creation until the first publish.
func (r *NodeRepository) setNodesLastEdited(nodes []*domain.NodeListItemResp) {
	for _, n := range nodes {
		saved := domain.NodeDraftStamp{EditedAt: n.DraftEditedAt}.EditedTime()
		if saved == nil {
			continue
		}
		t := *saved
		if !r.db.IsMySQL() {
			// edit_time has no time zone there: the same clock reading
			y, m, d := t.Date()
			t = time.Date(y, m, d, t.Hour(), t.Minute(), t.Second(), t.Nanosecond(), n.UpdatedAt.Location())
		}
		if t.After(n.UpdatedAt) {
			n.UpdatedAt = t
		}
	}
}

func (r *NodeRepository) GetLatestNodeReleaseByNodeIDs(ctx context.Context, kbID string, ids []string) ([]*domain.NodeRelease, error) {
	if r.db.IsMySQL() {
		return latestNodeReleasesMySQL(r.db.WithContext(ctx), []string{"id", "node_id", "kb_id", "doc_id"}, func(q *gorm.DB) *gorm.DB {
			return q.Where("node_id IN ?", ids).Where("kb_id = ?", kbID)
		})
	}
	var nodeReleases []*domain.NodeRelease
	if err := r.db.WithContext(ctx).
		Model(&domain.NodeRelease{}).
		Where("node_id IN ?", ids).
		Where("kb_id = ?", kbID).
		Select("DISTINCT ON (node_id) id, node_id, kb_id, doc_id").
		Order("node_id, updated_at DESC, id DESC").
		Find(&nodeReleases).Error; err != nil {
		return nil, err
	}
	return nodeReleases, nil
}

func (r *NodeRepository) GetNodeReleasePublisherMap(ctx context.Context, kbID string) (map[string]string, error) {
	type Result struct {
		NodeID      string `gorm:"column:node_id"`
		PublisherID string `gorm:"column:publisher_id"`
	}

	var results []Result
	if err := r.db.WithContext(ctx).
		Model(&domain.NodeRelease{}).
		Select("node_id, publisher_id").
		Where("kb_id = ?", kbID).
		Where("node_releases.doc_id != '' ").
		Find(&results).Error; err != nil {
		return nil, err
	}

	publisherMap := make(map[string]string)
	for _, result := range results {
		if result.PublisherID != "" {
			publisherMap[result.NodeID] = result.PublisherID
		}
	}

	return publisherMap, nil
}

// UpdateNodeContent applies an admin editor update. When req.BaseVersion
// is set the title, body and content type must still be that version
// (*domain.NodeDraftConflictError otherwise); a replaced draft is kept as a
// snapshot (domain.NodeDraftSnapshotPolicy) in the same transaction.
func (r *NodeRepository) UpdateNodeContent(ctx context.Context, req *domain.UpdateNodeReq, userId string) (*domain.NodeDraftWriteResult, error) {
	var draftRes *domain.NodeDraftWriteResult
	fileKeys := domain.ExtractFileKeys(lo.FromPtr(req.Content))
	// Use transaction to ensure data consistency
	err := r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		// Get current node data with row-level lock
		cur, err := lockNodeForDraftTx(tx, req.KBID, req.ID)
		if err != nil {
			return err
		}
		currentNode := *cur

		updateMap := make(map[string]any)
		updateStatus := false

		updateMap["editor_id"] = userId

		// Compare and update Name
		if req.Name != nil && *req.Name != currentNode.Name {
			updateMap["name"] = *req.Name
			updateStatus = true
		}

		// Compare and update Content
		if req.Content != nil && *req.Content != currentNode.Content {
			updateMap["content"] = *req.Content
			updateStatus = true
			if err := saveDraftFilesTx(tx, req.KBID, req.ID, fileKeys, currentNode.Content, fileWriterFromCtx(ctx, userId)); err != nil {
				return err
			}
		}

		if req.NavId != nil && *req.NavId != currentNode.NavId {
			updateMap["nav_id"] = *req.NavId
			updateStatus = true
		}

		if req.Position != nil && *req.Position != currentNode.Position { // user specify position
			updateMap["position"] = *req.Position
			if *req.Position > domain.MaxPosition || *req.Position < 0 {
				return errors.New("specified position is out of range")
			}
			updateStatus = true
		}

		// Handle multiple meta field updates
		metaExpr := r.db.JSONOrEmpty("meta")
		var metaArgs []any
		if req.Emoji != nil || req.Summary != nil || req.ContentType != nil {
			metaUpdated := false

			// Compare and update Emoji
			if req.Emoji != nil && *req.Emoji != currentNode.Meta.Emoji {
				metaExpr = r.db.JSONSetText(metaExpr, "emoji")
				metaArgs = append(metaArgs, *req.Emoji) // First parameter for emoji
				metaUpdated = true
			}

			// Compare and update Summary
			if req.Summary != nil && *req.Summary != currentNode.Meta.Summary {
				metaExpr = r.db.JSONSetText(metaExpr, "summary")
				metaArgs = append(metaArgs, *req.Summary) // Second parameter for summary
				metaUpdated = true
			}

			// Compare and update ContentType
			if currentNode.Meta.ContentType == "" { // can only modify content_type if it was empty before
				if req.ContentType != nil && *req.ContentType != currentNode.Meta.ContentType {
					metaExpr = r.db.JSONSetText(metaExpr, "content_type")
					metaArgs = append(metaArgs, *req.ContentType) // Second parameter for content_type
					metaUpdated = true
				}
			}

			if metaUpdated {
				updateStatus = true
			}
		}

		// version check and snapshot of the replaced title/body
		finalContentType := currentNode.Meta.ContentType
		if finalContentType == "" && req.ContentType != nil {
			finalContentType = *req.ContentType
		}
		dw, err := r.prepareDraftWriteTx(tx, &currentNode, draftChange{
			name:        lo.FromPtrOr(req.Name, currentNode.Name),
			content:     lo.FromPtrOr(req.Content, currentNode.Content),
			contentType: finalContentType,
			baseVersion: req.BaseVersion,
			writer:      domain.NodeDraftSnapshotWriter{UserID: userId, Source: domain.NodeDraftSourceAdmin, Force: req.Force},
		})
		if err != nil {
			return err
		}
		draftRes = &dw.NodeDraftWriteResult

		// If any field is updated: the time of it, also before the first
		// publish (the console shows it as when the document was last
		// changed), and if the node is released, set status to draft
		editTime := currentNode.EditTime
		if updateStatus {
			editTime = time.Now().Truncate(time.Microsecond) // as precise as the column
			updateMap["edit_time"] = editTime
			if currentNode.Status != domain.NodeStatusUnreleased {
				updateMap["status"] = domain.NodeStatusDraft
			}
		}
		metaExpr, metaArgs = r.setDraftStamp(metaExpr, metaArgs, &currentNode, dw, editTime)
		if len(metaArgs) > 0 {
			updateMap["meta"] = gorm.Expr(metaExpr, metaArgs...)
		}

		// Perform update if there are changes
		if len(updateMap) > 0 {
			// Use the transaction's DB instance for the update
			return tx.Model(&domain.Node{}).
				Where("id = ?", req.ID).
				Where("kb_id = ?", req.KBID).
				Updates(updateMap).Error
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return draftRes, nil
}

func (r *NodeRepository) GetByID(ctx context.Context, id, kbId string) (*v1.NodeDetailResp, error) {
	var node *v1.NodeDetailResp
	if err := r.db.WithContext(ctx).
		Model(&domain.Node{}).
		Select("nodes.*, creator.id as creator_id, creator.account as creator_account, editor.id as editor_id, editor.account as editor_account").
		Joins("left join users creator on creator.id = nodes.creator_id").
		Joins("left join users editor on editor.id = nodes.editor_id").
		Where("nodes.id = ?", id).
		Where("nodes.kb_id = ?", kbId).
		First(&node).Error; err != nil {
		return nil, err
	}
	return node, nil
}

func (r *NodeRepository) Delete(ctx context.Context, kbID string, ids []string) ([]string, error) {
	docIDs := make([]string, 0)
	var deletedIDs []string
	if err := r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		// the tree lock first (knowledge base, then nodes, like moves): no
		// node can be moved into or out of the subtree while it is
		// collected and deleted
		if err := lockNodeTreeTx(tx, kbID); err != nil {
			return err
		}
		// recursively collect all child node IDs
		allIDs, err := r.collectAllChildNodeIDs(tx, kbID, ids)
		if err != nil {
			return err
		}
		deletedIDs = allIDs
		if nodeDeleteCollectedHook != nil {
			nodeDeleteCollectedHook()
		}
		if err := deleteNodeACLTx(tx, kbID, allIDs); err != nil {
			return err
		}

		if r.db.IsMySQL() {
			nodeDocIDs, err := deleteReturningDocIDsMySQL(tx, &domain.Node{}, "id", allIDs, func(q *gorm.DB) *gorm.DB {
				return q.Where("kb_id = ?", kbID)
			}, nil)
			if err != nil {
				return err
			}
			// back up exactly the release rows that are locked and about to
			// be deleted (a backup read before the lock could miss rows
			// committed in between under READ COMMITTED)
			// ids come from the request and are not checked against the
			// knowledge base: every statement is limited to kb_id
			releaseDocIDs, err := deleteReturningDocIDsMySQL(tx, &domain.NodeRelease{}, "node_id", allIDs, func(q *gorm.DB) *gorm.DB {
				return q.Where("kb_id = ?", kbID)
			},
				func(tx *gorm.DB, lockedIDs []string) error {
					// one small step per batch of rows (content is LONGTEXT)
					for _, chunk := range lo.Chunk(lockedIDs, 50) {
						if err := r.backupNodeReleasesBatchTx(tx, kbID, "id", chunk, 20); err != nil {
							return err
						}
					}
					return nil
				})
			if err != nil {
				return err
			}
			for _, docID := range append(nodeDocIDs, releaseDocIDs...) {
				if docID != "" {
					docIDs = append(docIDs, docID)
				}
			}
			return deleteNodeFileRefsTx(tx, kbID, allIDs)
		}

		var nodes []*domain.Node
		if err := tx.Model(&domain.Node{}).
			Where("id IN ?", allIDs).
			Where("kb_id = ?", kbID).
			Clauses(clause.Returning{Columns: []clause.Column{{Name: "doc_id"}}}).
			Delete(&nodes).Error; err != nil {
			return err
		}
		// backup node releases before deletion
		if err := r.backupNodeReleasesTx(tx, kbID, allIDs); err != nil {
			return err
		}

		// delete node release (ids come from the request: limit to kb_id)
		var nodeReleases []*domain.NodeRelease
		if err := tx.Model(&domain.NodeRelease{}).
			Where("node_id IN ?", allIDs).
			Where("kb_id = ?", kbID).
			Clauses(clause.Returning{Columns: []clause.Column{{Name: "doc_id"}}}).
			Delete(&nodeReleases).Error; err != nil {
			return err
		}
		for _, node := range nodes {
			if node.DocID != "" {
				docIDs = append(docIDs, node.DocID)
			}
		}
		for _, nodeRelease := range nodeReleases {
			if nodeRelease.DocID != "" {
				docIDs = append(docIDs, nodeRelease.DocID)
			}
		}
		return deleteNodeFileRefsTx(tx, kbID, allIDs)
	}); err != nil {
		return nil, err
	}
	// draft snapshots in small batches after the commit, not in the
	// deleting transaction
	cleanupNodeDraftSnapshots(ctx, r.db.DB, r.logger, kbID, deletedIDs)
	return lo.Uniq(docIDs), nil
}

func (r *NodeRepository) backupNodeReleasesTx(tx *gorm.DB, kbID string, nodeIDs []string) error {
	return r.backupNodeReleasesBatchTx(tx, kbID, "node_id", nodeIDs, 500)
}

func (r *NodeRepository) backupNodeReleasesBatchTx(tx *gorm.DB, kbID, column string, values []string, batchSize int) error {
	var nodeReleases []*domain.NodeRelease
	if err := tx.Model(&domain.NodeRelease{}).
		Where(column+" IN ?", values).
		Where("kb_id = ?", kbID).
		Find(&nodeReleases).Error; err != nil {
		return err
	}
	if len(nodeReleases) == 0 {
		return nil
	}
	now := time.Now()
	backups := make([]*domain.NodeReleaseBackup, len(nodeReleases))
	for i, nr := range nodeReleases {
		backups[i] = &domain.NodeReleaseBackup{
			ID:          nr.ID,
			KBID:        nr.KBID,
			PublisherId: nr.PublisherId,
			EditorId:    nr.EditorId,
			NodeID:      nr.NodeID,
			DocID:       nr.DocID,
			Type:        nr.Type,
			Name:        nr.Name,
			Meta:        nr.Meta,
			Content:     nr.Content,
			Position:    nr.Position,
			ParentID:    nr.ParentID,
			DeletedAt:   now,
			CreatedAt:   nr.CreatedAt,
			UpdatedAt:   nr.UpdatedAt,
		}
	}
	return tx.Clauses(clause.OnConflict{DoNothing: true}).CreateInBatches(&backups, batchSize).Error
}

// Test hooks (nil in production):
//   - nodeTreeValidatedHook runs in a move or create transaction after the
//     parent has been validated and before the write;
//   - nodeDeleteCollectedHook runs in a delete transaction after the subtree
//     has been collected and before it is deleted;
//   - kbDeleteNodesHook runs in DeleteKnowledgeBase after the nodes are
//     deleted and before the knowledge base row is;
//   - nodeACLReadHook runs in a create transaction after the permissions
//     the new node takes have been read and before it is written.
var (
	nodeTreeValidatedHook   func()
	nodeDeleteCollectedHook func()
	kbDeleteNodesHook       func()
	nodeACLReadHook         func()
)

// lockNodeTreeTx serializes changes of the parent_id tree of one knowledge
// base by locking its knowledge_bases row until the transaction ends. Under
// READ COMMITTED a read-only cycle check is not enough: "X under Y" and
// "Y under X" could both pass against the old tree and both commit. Every
// move takes this one lock first, so movers cannot deadlock each other.
func lockNodeTreeTx(tx *gorm.DB, kbID string) error {
	var ids []string
	if err := tx.Model(&domain.KnowledgeBase{}).
		Clauses(clause.Locking{Strength: clause.LockingStrengthUpdate}).
		Where("id = ?", kbID).
		Limit(1).
		Pluck("id", &ids).Error; err != nil {
		return err
	}
	if len(ids) == 0 {
		return fmt.Errorf("knowledge base %s: %w", kbID, gorm.ErrRecordNotFound)
	}
	return nil
}

// validateParentTx checks that parentID is empty (root) or a folder of kbID
// that is none of moved and not inside any of their subtrees, i.e. none of
// moved is parentID or one of its ancestors.
func validateParentTx(tx *gorm.DB, kbID, parentID string, moved []string) error {
	if parentID == "" {
		return nil
	}
	isMoved := make(map[string]struct{}, len(moved))
	for _, id := range moved {
		isMoved[id] = struct{}{}
	}
	var parent domain.Node
	if err := tx.Model(&domain.Node{}).
		Where("id = ? AND kb_id = ?", parentID, kbID).
		Select("id", "parent_id", "type").
		First(&parent).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return domain.ErrInvalidParentNode
		}
		return err
	}
	if parent.Type != domain.NodeTypeFolder {
		return domain.ErrInvalidParentNode
	}
	seen := map[string]struct{}{}
	for cur := parent; ; {
		if _, ok := isMoved[cur.ID]; ok {
			return domain.ErrInvalidParentNode
		}
		if _, ok := seen[cur.ID]; ok {
			// the ancestors already form a loop (existing data)
			return domain.ErrInvalidParentNode
		}
		seen[cur.ID] = struct{}{}
		if cur.ParentID == "" {
			return nil
		}
		var next domain.Node
		if err := tx.Model(&domain.Node{}).
			Where("id = ? AND kb_id = ?", cur.ParentID, kbID).
			Select("id", "parent_id").
			First(&next).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return nil // dangling parent_id: the chain ends here
			}
			return err
		}
		cur = next
	}
}

// collectAllChildNodeIDs recursively collects all child node IDs for the
// given parent IDs. A failed query is returned (the caller rolls back): a
// partial list would delete or move only part of a subtree.
func (r *NodeRepository) collectAllChildNodeIDs(tx *gorm.DB, kbID string, parentIDs []string) ([]string, error) {
	allIDs := make([]string, 0)
	allIDs = append(allIDs, parentIDs...)
	// visited guards against parent_id loops left in existing data: each
	// node is expanded once, so the walk always ends
	visited := make(map[string]struct{}, len(parentIDs))
	for _, id := range parentIDs {
		visited[id] = struct{}{}
	}

	currentParentIDs := parentIDs
	for len(currentParentIDs) > 0 {
		var childIDs []string
		if err := tx.Model(&domain.Node{}).
			Where("parent_id IN ?", currentParentIDs).
			Where("kb_id = ?", kbID).
			Select("id").
			Find(&childIDs).Error; err != nil {
			return nil, fmt.Errorf("collect child nodes: %w", err)
		}

		next := make([]string, 0, len(childIDs))
		for _, id := range childIDs {
			if _, seen := visited[id]; seen {
				continue
			}
			visited[id] = struct{}{}
			next = append(next, id)
		}
		allIDs = append(allIDs, next...)
		currentParentIDs = next
	}

	return lo.Uniq(allIDs), nil
}

func (r *NodeRepository) GetNodeByID(ctx context.Context, id string) (*domain.Node, error) {
	var node *domain.Node
	if err := r.db.WithContext(ctx).
		Model(&domain.Node{}).
		Where("id = ?", id).
		First(&node).Error; err != nil {
		return nil, err
	}
	return node, nil
}

// GetNodesByIDs retrieves nodes by their IDs
func (r *NodeRepository) GetNodesByIDs(ctx context.Context, ids []string) (map[string]*domain.Node, error) {
	if len(ids) == 0 {
		return make(map[string]*domain.Node), nil
	}
	var nodes []*domain.Node
	if err := r.db.WithContext(ctx).
		Model(&domain.Node{}).
		Where("id IN ?", ids).
		Find(&nodes).Error; err != nil {
		return nil, err
	}
	nodesMap := make(map[string]*domain.Node, len(nodes))
	for _, node := range nodes {
		nodesMap[node.ID] = node
	}
	return nodesMap, nil
}

// buildNodePath builds the directory path for a node release by traversing up the parent hierarchy (max 5 levels)
func (r *NodeRepository) buildNodePath(ctx context.Context, kbID string, nodeRelease *domain.NodeRelease) (string, error) {
	// Build path by traversing up max 5 levels
	var pathParts []string
	currentParentNodeID := nodeRelease.ParentID

	// Traverse up the parent hierarchy, max 5 levels
	for i := 0; i < 5 && currentParentNodeID != ""; i++ {
		// Get the parent node release (ordered by created time to get the latest)
		var parentNodeRelease domain.NodeRelease
		if err := r.db.WithContext(ctx).
			Model(&domain.NodeRelease{}).
			Where("node_id = ? AND kb_id = ?", currentParentNodeID, kbID).
			Select("id, node_id, parent_id, name, type").
			Order("created_at DESC").
			First(&parentNodeRelease).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				break
			}
			return "", err
		}

		// Prepend current node name to path if it's a folder
		if parentNodeRelease.Type == domain.NodeTypeFolder {
			pathParts = append(pathParts, parentNodeRelease.Name)
		}

		// Move to parent's parent
		currentParentNodeID = parentNodeRelease.ParentID
	}

	// Build the final path
	if len(pathParts) == 0 {
		return "/", nil
	}

	mutable.Reverse(pathParts)
	path := "/" + strings.Join(pathParts, "/") + "/"
	return path, nil
}

// GetNodeNameByNodeIDs returns the names of the nodes of kbID among ids (the
// ids come from page-view records, which the share API accepts as sent).
func (r *NodeRepository) GetNodeNameByNodeIDs(ctx context.Context, kbID string, ids []string) (map[string]string, error) {
	nodesMap := make(map[string]string)
	for _, chunk := range lo.Chunk(ids, 1000) {
		var nodes []*domain.Node
		if err := r.db.WithContext(ctx).
			Model(&domain.Node{}).
			Where("kb_id = ?", kbID).
			Where("id IN ?", chunk).
			Select("id, name").
			Find(&nodes).Error; err != nil {
			return nil, err
		}
		for _, node := range nodes {
			nodesMap[node.ID] = node.Name
		}
	}
	return nodesMap, nil
}

func (r *NodeRepository) GetNodeReleaseByID(ctx context.Context, id string) (*domain.NodeRelease, error) {
	var nodeRelease *domain.NodeRelease
	if err := r.db.WithContext(ctx).
		Model(&domain.NodeRelease{}).
		Where("id = ?", id).
		First(&nodeRelease).Error; err != nil {
		return nil, err
	}
	return nodeRelease, nil
}

func (r *NodeRepository) GetLatestNodeReleaseByNodeID(ctx context.Context, nodeID string) (*domain.NodeRelease, error) {
	var nodeRelease *domain.NodeRelease
	if err := r.db.WithContext(ctx).
		Model(&domain.NodeRelease{}).
		Where("node_id = ?", nodeID).
		Order("updated_at DESC, id DESC").
		First(&nodeRelease).Error; err != nil {
		return nil, err
	}
	return nodeRelease, nil
}

func (r *NodeRepository) GetLatestNodeReleaseWithPublishAccount(ctx context.Context, nodeID string) (*domain.NodeReleaseWithPublisher, error) {
	var nodeRelease *domain.NodeReleaseWithPublisher
	if err := r.db.WithContext(ctx).
		Model(&domain.NodeRelease{}).
		Select("node_releases.id, node_releases.publisher_id, users.account as publisher_account").
		Joins("left join users on users.id = node_releases.publisher_id").
		Where("node_releases.node_id = ?", nodeID).
		Order("node_releases.updated_at DESC, node_releases.id DESC").
		Find(&nodeRelease).Error; err != nil {
		return nil, err
	}
	return nodeRelease, nil
}

// GetNodeReleaseWithDirPathByID gets a node release by ID and includes its directory path
func (r *NodeRepository) GetNodeReleaseWithDirPathByID(ctx context.Context, id string) (*domain.NodeReleaseWithDirPath, error) {
	// First get the node release
	var nodeRelease *domain.NodeRelease
	if err := r.db.WithContext(ctx).
		Model(&domain.NodeRelease{}).
		Where("id = ?", id).
		First(&nodeRelease).Error; err != nil {
		return nil, err
	}
	// don't build path for folders
	if nodeRelease != nil && nodeRelease.Type == domain.NodeTypeFolder {
		return &domain.NodeReleaseWithDirPath{
			NodeRelease: nodeRelease,
		}, nil
	}

	// Build the directory path
	path, err := r.buildNodePath(ctx, nodeRelease.KBID, nodeRelease)
	if err != nil {
		r.logger.Error("failed to build node path", log.String("id", id), log.Error(err))
	}

	// Return the extended struct with path information
	return &domain.NodeReleaseWithDirPath{
		NodeRelease: nodeRelease,
		Path:        path,
	}, nil
}

func (r *NodeRepository) GetNodeReleasesByDocIDs(ctx context.Context, ids []string) (map[string]*domain.NodeRelease, error) {
	var nodeReleases []*domain.NodeRelease
	if err := r.db.WithContext(ctx).
		Model(&domain.NodeRelease{}).
		Where("doc_id IN ?", ids).
		Find(&nodeReleases).Error; err != nil {
		return nil, err
	}
	nodesMap := make(map[string]*domain.NodeRelease)
	for _, nodeRelease := range nodeReleases {
		nodesMap[nodeRelease.DocID] = nodeRelease
	}
	return nodesMap, nil
}

// NodeReleaseWithPath represents a node release with path information
type NodeReleaseWithPath struct {
	*domain.NodeRelease
	PathIDs   []string `json:"path_ids"`
	PathNames []string `json:"path_names"`
	Depth     int      `json:"depth"`
}

// GetNodeReleasesWithPathsByDocIDs retrieving node releases with path information
func (r *NodeRepository) GetNodeReleasesWithPathsByDocIDs(ctx context.Context, ids []string) (map[string]*NodeReleaseWithPath, error) {
	if len(ids) == 0 {
		return make(map[string]*NodeReleaseWithPath), nil
	}

	// 1. 查询节点基本信息
	var nodeReleases []*domain.NodeRelease
	if err := r.db.WithContext(ctx).
		Model(&domain.NodeRelease{}).
		Where("doc_id IN ?", ids).
		Find(&nodeReleases).Error; err != nil {
		return nil, err
	}

	if len(nodeReleases) == 0 {
		return make(map[string]*NodeReleaseWithPath), nil
	}

	docIDs := lo.Map(nodeReleases, func(release *domain.NodeRelease, i int) string {
		return release.DocID
	})

	// 2. 批量查询路径
	paths, err := r.getNodePathsBatch(ctx, docIDs)
	if err != nil {
		return nil, fmt.Errorf("failed to get paths: %w", err)
	}

	// 3. 组装结果
	result := make(map[string]*NodeReleaseWithPath, len(nodeReleases))
	for _, nr := range nodeReleases {
		nrWithPath := &NodeReleaseWithPath{
			NodeRelease: nr,
		}

		if path, ok := paths[nr.DocID]; ok {
			nrWithPath.PathIDs = path.PathIDs
			nrWithPath.PathNames = path.PathNames
			nrWithPath.Depth = path.Depth
		}

		result[nr.DocID] = nrWithPath
	}

	return result, nil
}

// NodePathInfo contains path information for a node
type NodePathInfo struct {
	DocID     string
	PathIDs   []string
	PathNames []string
	Depth     int
}

// getNodePathsBatch batch query node paths
func (r *NodeRepository) getNodePathsBatch(ctx context.Context, docIDs []string) (map[string]*NodePathInfo, error) {
	type pathResult struct {
		DocID     string         `gorm:"column:doc_id"`
		PathIDs   pq.StringArray `gorm:"column:path_ids;type:text[]"`
		PathNames pq.StringArray `gorm:"column:path_names;type:text[]"`
		Depth     int            `gorm:"column:depth"`
	}

	if r.db.IsMySQL() {
		return nodePathsMySQL(ctx, r.db.DB, docIDs)
	}
	var results []pathResult

	query := `
		WITH RECURSIVE node_paths AS (
			SELECT
				node_id,
				parent_id,
				name,
				doc_id as root_doc_id,
				ARRAY[node_id] as path_ids,
				ARRAY[name] as path_names,
				1 as depth
			FROM node_releases
			WHERE doc_id = ANY($1)

			UNION ALL

			SELECT
				n.node_id,
				n.parent_id,
				n.name,
				np.root_doc_id,
				n.node_id || np.path_ids,
				n.name || np.path_names,
				np.depth + 1
			FROM node_releases n
			INNER JOIN node_paths np ON n.node_id = np.parent_id
			WHERE np.depth < 20 AND n.doc_id != ''
		)
		SELECT
			root_doc_id as doc_id,
			path_ids,
			path_names,
			depth
		FROM node_paths
		WHERE parent_id IS NULL OR parent_id = ''
	`

	if err := r.db.WithContext(ctx).
		Raw(query, pq.Array(docIDs)).
		Scan(&results).Error; err != nil {
		return nil, err
	}

	// 转换为map
	pathMap := make(map[string]*NodePathInfo, len(results))
	for _, res := range results {
		pathMap[res.DocID] = &NodePathInfo{
			DocID:     res.DocID,
			PathIDs:   res.PathIDs,
			PathNames: res.PathNames,
			Depth:     res.Depth,
		}
	}

	return pathMap, nil
}

// GetRecommendNodeListByIDs get node list by ids
func (r *NodeRepository) GetRecommendNodeListByIDs(ctx context.Context, kbID string, releaseID string, ids []string) ([]*domain.RecommendNodeListResp, error) {
	var nodes []*domain.RecommendNodeListResp
	if err := r.db.WithContext(ctx).
		Model(&domain.KBReleaseNodeRelease{}).
		Joins("LEFT JOIN node_releases ON node_releases.id = kb_release_node_releases.node_release_id").
		Joins("LEFT JOIN nodes ON nodes.id = node_releases.node_id").
		Where("node_releases.kb_id = ?", kbID).
		Where("kb_release_node_releases.release_id = ?", releaseID).
		Where("node_releases.node_id IN ?", ids).
		Select("node_releases.node_id as id, node_releases.name, node_releases.type, " + r.db.JSONText("node_releases.meta", "summary") + " as summary, " + r.db.JSONText("node_releases.meta", "emoji") + " as emoji, node_releases.parent_id, node_releases.position, nodes.permissions").
		Find(&nodes).Error; err != nil {
		return nil, err
	}
	return nodes, nil
}

// GetRecommendNodeListByNavIDs lists the nodes that release releaseID of
// kbID has in the navs navIds (not where the console has them now)
func (r *NodeRepository) GetRecommendNodeListByNavIDs(ctx context.Context, kbID string, releaseID string, navIds []string) ([]*domain.RecommendNodeListResp, error) {
	var nodes []*domain.RecommendNodeListResp
	if err := r.db.WithContext(ctx).
		Model(&domain.KBReleaseNodeRelease{}).
		Joins("LEFT JOIN node_releases ON node_releases.id = kb_release_node_releases.node_release_id").
		Joins("LEFT JOIN nodes ON nodes.id = node_releases.node_id").
		Where("node_releases.kb_id = ?", kbID).
		Where("kb_release_node_releases.release_id = ?", releaseID).
		Where("kb_release_node_releases.nav_id IN ?", navIds).
		Select("node_releases.node_id as id, node_releases.name, node_releases.type, " + r.db.JSONText("node_releases.meta", "summary") + " as summary, " + r.db.JSONText("node_releases.meta", "emoji") + " as emoji, node_releases.parent_id, node_releases.position, nodes.permissions, kb_release_node_releases.nav_id").
		Order("node_releases.position ASC").
		Find(&nodes).Error; err != nil {
		return nil, err
	}
	return nodes, nil
}

func (r *NodeRepository) GetRecommendNodeListByParentIDs(ctx context.Context, kbID string, releaseID string, parentIDs []string) (map[string][]*domain.RecommendNodeListResp, error) {
	var nodes []*domain.RecommendNodeListResp
	if err := r.db.WithContext(ctx).
		Model(&domain.KBReleaseNodeRelease{}).
		Joins("LEFT JOIN node_releases ON node_releases.id = kb_release_node_releases.node_release_id").
		Joins("LEFT JOIN nodes ON nodes.id = node_releases.node_id").
		Where("node_releases.kb_id = ?", kbID).
		Where("kb_release_node_releases.release_id = ?", releaseID).
		Where("node_releases.parent_id IN ?", parentIDs).
		Where("node_releases.type != ?", domain.NodeTypeFolder).
		Select("node_releases.node_id as id, node_releases.name, node_releases.type, " + r.db.JSONText("node_releases.meta", "summary") + " as summary, " + r.db.JSONText("node_releases.meta", "emoji") + " as emoji, node_releases.parent_id, node_releases.position, nodes.permissions").
		Find(&nodes).Error; err != nil {
		return nil, err
	}
	nodesMap := make(map[string][]*domain.RecommendNodeListResp)
	for _, node := range nodes {
		if _, ok := nodesMap[node.ParentID]; !ok {
			nodesMap[node.ParentID] = make([]*domain.RecommendNodeListResp, 0)
		}
		nodesMap[node.ParentID] = append(nodesMap[node.ParentID], node)
	}
	return nodesMap, nil
}

// GetNodeReleaseListByKBID returns the published nodes of kbID as its latest
// release has them; only the order and the permissions are the live ones.
func (r *NodeRepository) GetNodeReleaseListByKBID(ctx context.Context, kbID string) ([]*domain.ShareNodeListItemResp, error) {
	// get kb release
	var kbRelease *domain.KBRelease
	if err := r.db.WithContext(ctx).
		Model(&domain.KBRelease{}).
		Where("kb_id = ?", kbID).
		Order("created_at DESC").
		First(&kbRelease).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, nil
		}
		return nil, err
	}

	var nodes []*domain.ShareNodeListItemResp
	qs := r.db.WithContext(ctx).
		Model(&domain.KBReleaseNodeRelease{}).
		Joins("LEFT JOIN node_releases ON node_releases.id = kb_release_node_releases.node_release_id").
		Joins("LEFT JOIN nodes ON nodes.id = kb_release_node_releases.node_id").
		Where("kb_release_node_releases.kb_id = ?", kbID).
		Where("kb_release_node_releases.release_id = ?", kbRelease.ID).
		Where(r.db.JSONText("nodes.permissions", "visible")+" != ?", consts.NodeAccessPermClosed).
		Select("node_releases.node_id as id, node_releases.name, node_releases.type, node_releases.parent_id, nodes.position, " + r.db.JSONText("node_releases.meta", "emoji") + " as emoji, node_releases.updated_at, nodes.permissions, node_releases.meta, kb_release_node_releases.nav_id")

	if err := qs.Find(&nodes).Error; err != nil {
		return nil, err
	}
	return nodes, nil
}

// GetNodeReleaseParentsByKBID returns, for every node of kbID's latest
// release (hidden ones too), its parent in that release and its live
// permissions, so the share pages can point a visible node at its nearest
// visible ancestor instead of a hidden folder.
func (r *NodeRepository) GetNodeReleaseParentsByKBID(ctx context.Context, kbID string) (map[string]domain.ShareNodeParent, error) {
	return r.nodeReleaseParents(ctx, kbID, nil)
}

// GetNodeReleaseParentsByIDs is GetNodeReleaseParentsByKBID for the nodes
// ids only (ids not in the latest release are absent).
func (r *NodeRepository) GetNodeReleaseParentsByIDs(ctx context.Context, kbID string, ids []string) (map[string]domain.ShareNodeParent, error) {
	if len(ids) == 0 {
		return map[string]domain.ShareNodeParent{}, nil
	}
	return r.nodeReleaseParents(ctx, kbID, ids)
}

// nodeReleaseParents: see GetNodeReleaseParentsByKBID; ids nil = all nodes.
func (r *NodeRepository) nodeReleaseParents(ctx context.Context, kbID string, ids []string) (map[string]domain.ShareNodeParent, error) {
	var kbRelease domain.KBRelease
	if err := r.db.WithContext(ctx).
		Model(&domain.KBRelease{}).
		Where("kb_id = ?", kbID).
		Order("created_at DESC").
		First(&kbRelease).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return map[string]domain.ShareNodeParent{}, nil
		}
		return nil, err
	}
	out := map[string]domain.ShareNodeParent{}
	read := func(chunk []string) error {
		var rows []struct {
			ID          string
			ParentID    string
			Name        string
			Type        domain.NodeType
			DocID       string
			Permissions domain.NodePermissions
		}
		q := r.db.WithContext(ctx).
			Model(&domain.KBReleaseNodeRelease{}).
			Joins("JOIN node_releases ON node_releases.id = kb_release_node_releases.node_release_id").
			Joins("JOIN nodes ON nodes.id = kb_release_node_releases.node_id").
			Where("kb_release_node_releases.kb_id = ?", kbID).
			Where("kb_release_node_releases.release_id = ?", kbRelease.ID)
		if chunk != nil {
			// not kb_release_node_releases.node_id: by that index MySQL
			// reads the rows of these nodes in all releases ever made
			q = q.Where("node_releases.node_id IN ?", chunk)
		}
		if err := q.Select("node_releases.node_id AS id, node_releases.parent_id, node_releases.name, node_releases.type, node_releases.doc_id, nodes.permissions").
			Find(&rows).Error; err != nil {
			return err
		}
		for _, row := range rows {
			out[row.ID] = domain.ShareNodeParent{ParentID: row.ParentID, Name: row.Name, Type: row.Type, DocID: row.DocID, Permissions: row.Permissions}
		}
		return nil
	}
	if ids == nil {
		return out, read(nil)
	}
	for _, chunk := range lo.Chunk(lo.Uniq(ids), mysqlBatchSize) {
		if err := read(chunk); err != nil {
			return nil, err
		}
	}
	return out, nil
}

func (r *NodeRepository) GetNodeReleaseDetailByKBIDAndID(ctx context.Context, kbID, id string) (*shareV1.ShareNodeDetailResp, error) {
	// get kb release
	var kbRelease *domain.KBRelease
	if err := r.db.WithContext(ctx).
		Model(&domain.KBRelease{}).
		Where("kb_id = ?", kbID).
		Order("created_at DESC").
		First(&kbRelease).Error; err != nil {
		return nil, err
	}

	var node *shareV1.ShareNodeDetailResp
	if err := r.db.WithContext(ctx).
		Model(&domain.KBReleaseNodeRelease{}).
		Select("node_releases.*, nodes.permissions, nodes.creator_id").
		Joins("LEFT JOIN node_releases ON node_releases.id = kb_release_node_releases.node_release_id").
		Joins("LEFT JOIN nodes ON nodes.id = kb_release_node_releases.node_id").
		Where("kb_release_node_releases.release_id = ?", kbRelease.ID).
		Where("node_releases.node_id = ?", id).
		Where("node_releases.kb_id = ?", kbID).
		First(&node).Error; err != nil {
		return nil, err
	}
	return node, nil
}

// MoveNodeBetween moves node id under parentID between prevID and nextID.
// A move that would let more people see, open or ask about the node or its
// inheriting descendants is refused (*domain.NodeACLWidenError, nothing
// written); see MoveNodeBetweenACL.
func (r *NodeRepository) MoveNodeBetween(ctx context.Context, id, parentID, prevID, nextID, kbId string) error {
	_, err := r.MoveNodeBetweenACL(ctx, id, parentID, prevID, nextID, kbId, "")
	return err
}

// MoveNodeBetweenACL is MoveNodeBetween that also applies a move letting
// more people in when confirmWiden is the token of that widening
// (domain.NodeACLImpact.Token). When the parent changes, the node (if it
// inherits) and its inheriting descendants take the new parent's
// permissions, in the same transaction.
func (r *NodeRepository) MoveNodeBetweenACL(ctx context.Context, id, parentID, prevID, nextID, kbId string, confirmWiden string) (*domain.NodeACLChange, error) {
	change := &domain.NodeACLChange{}
	err := r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := lockNodeTreeTx(tx, kbId); err != nil {
			return err
		}
		if err := validateParentTx(tx, kbId, parentID, []string{id}); err != nil {
			return err
		}
		if nodeTreeValidatedHook != nil {
			nodeTreeValidatedHook()
		}
		var prevPos, maxPos float64 = 0, domain.MaxPosition
		if prevID != "" {
			var prevNode *domain.Node
			if err := tx.Model(&domain.Node{}).
				Where("id = ?", prevID).
				Where("kb_id = ?", kbId).
				Where("parent_id = ?", parentID).
				Select("position, parent_id").
				First(&prevNode).Error; err != nil {
				return err
			}
			prevPos = prevNode.Position
		}
		if nextID != "" {
			var nextNode *domain.Node
			if err := tx.Model(&domain.Node{}).
				Where("id = ?", nextID).
				Where("parent_id = ?", parentID).
				Where("kb_id = ?", kbId).
				Select("position, parent_id").
				First(&nextNode).Error; err != nil {
				return err
			}
			maxPos = nextNode.Position
		}

		// the moved node must belong to the knowledge base (the id comes
		// from the request); read it inside the transaction
		var node domain.Node
		if err := tx.Model(&domain.Node{}).
			Where("id = ?", id).
			Where("kb_id = ?", kbId).
			Select("id", "kb_id", "status", "parent_id").
			First(&node).Error; err != nil {
			return err
		}

		newPos := prevPos + (maxPos-prevPos)/2.0
		if newPos-prevPos < domain.MinPositionGap {
			if err := r.reorderPositionsByParentID(tx, kbId, parentID); err != nil {
				return err
			}
		}

		querySet := tx.Model(&domain.Node{}).Where("id = ?", id).Where("kb_id = ?", kbId).Update("position", newPos).Update("parent_id", parentID)

		if node.Status == domain.NodeStatusPublished {
			querySet = querySet.Update("status", domain.NodeStatusDraft)
		}

		if querySet.Error != nil || node.ParentID == parentID {
			return querySet.Error
		}
		c, err := recomputeNodeACLTx(tx, kbId, aclRecompute{starts: []string{id}, confirmWiden: confirmWiden})
		if err != nil {
			return err
		}
		change = c
		return nil
	})
	if err != nil {
		return nil, err
	}
	return change, nil
}

// UpdateNodeDocID update node doc id
func (r *NodeRepository) UpdateNodeDocID(ctx context.Context, id, docID string) error {
	return r.db.WithContext(ctx).
		Model(&domain.Node{}).
		Omit("updated_at").
		Where("id = ?", id).
		Updates(map[string]any{
			"doc_id": docID,
		}).Error
}

// UpdateNodeReleaseDocID update node release doc id
func (r *NodeRepository) UpdateNodeReleaseDocID(ctx context.Context, id, docID string) error {
	return r.db.WithContext(ctx).
		Model(&domain.NodeRelease{}).
		Omit("updated_at").
		Where("id = ?", id).
		Updates(map[string]any{
			"doc_id": docID,
		}).Error
}

func (r *NodeRepository) UpdateNodeSummary(ctx context.Context, kbID, nodeID, summary, contentKey, requestID string) error {
	metaExpr := r.db.JSONSetText(r.db.JSONOrEmpty("meta"), "summary")
	args := []any{summary}
	if contentKey != "" {
		metaExpr = r.db.JSONSetText(metaExpr, "last_summary_content_key")
		args = append(args, contentKey)
	}
	if requestID != "" {
		metaExpr = r.db.JSONSetText(metaExpr, "last_summary_request_id")
		args = append(args, requestID)
	}
	return r.db.WithContext(ctx).
		Model(&domain.Node{}).
		Where("kb_id = ? AND id = ?", kbID, nodeID).
		Updates(map[string]any{
			"meta":   gorm.Expr(metaExpr, args...),
			"status": gorm.Expr("CASE WHEN status = ? THEN ? ELSE status END", domain.NodeStatusPublished, domain.NodeStatusDraft),
		}).Error
}

func (r *NodeRepository) UpdateNodeReleaseVectorState(ctx context.Context, id, contentKey, requestID string) error {
	metaExpr := r.db.JSONOrEmpty("meta")
	args := make([]any, 0, 2)
	if contentKey != "" {
		metaExpr = r.db.JSONSetText(metaExpr, "last_vector_content_key")
		args = append(args, contentKey)
	}
	if requestID != "" {
		metaExpr = r.db.JSONSetText(metaExpr, "last_vector_request_id")
		args = append(args, requestID)
	}
	if len(args) == 0 {
		return nil
	}
	return r.db.WithContext(ctx).
		Model(&domain.NodeRelease{}).
		Omit("updated_at").
		Where("id = ?", id).
		Updates(map[string]any{
			"meta": gorm.Expr(metaExpr, args...),
		}).Error
}

func (r *NodeRepository) IsLatestNodeRelease(ctx context.Context, nodeID, nodeReleaseID string) (bool, error) {
	var latestID string
	if err := r.db.WithContext(ctx).
		Model(&domain.NodeRelease{}).
		Where("node_id = ?", nodeID).
		Order("updated_at DESC, id DESC").
		Limit(1).
		Pluck("id", &latestID).Error; err != nil {
		return false, err
	}
	return latestID == nodeReleaseID, nil
}

// NodeReleaseExists reports whether the release is still there (deleting a
// node deletes its releases).
func (r *NodeRepository) NodeReleaseExists(ctx context.Context, nodeReleaseID string) (bool, error) {
	var n int64
	if err := r.db.WithContext(ctx).Model(&domain.NodeRelease{}).
		Where("id = ?", nodeReleaseID).Limit(1).Count(&n).Error; err != nil {
		return false, err
	}
	return n > 0, nil
}

func (r *NodeRepository) UpdateNodeStatus(ctx context.Context, kbID, nodeID string, nodeStatus domain.NodeStatus) error {
	return r.db.WithContext(ctx).
		Model(&domain.Node{}).
		Where("kb_id = ? AND id = ?", kbID, nodeID).
		Updates(map[string]any{
			"status": nodeStatus,
		}).Error
}

// traverse all nodes by pg cursor
func (r *NodeRepository) TraverseNodesByCursor(ctx context.Context, callback func(*domain.NodeRelease) error) error {
	if r.db.IsMySQL() {
		return traverseLatestNodeReleasesMySQL(ctx, r.db.DB, callback)
	}
	rows, err := r.db.WithContext(ctx).
		Model(&domain.NodeRelease{}).
		Select("DISTINCT ON (node_id) id, node_id, kb_id").
		Order("node_id, updated_at DESC, id DESC").
		Rows()
	if err != nil {
		return err
	}
	defer rows.Close()

	for rows.Next() {
		var nodeRelease domain.NodeRelease
		if err := r.db.ScanRows(rows, &nodeRelease); err != nil {
			return err
		}
		if err := callback(&nodeRelease); err != nil {
			return err
		}
	}

	if err := rows.Err(); err != nil {
		return err
	}

	return nil
}

// CreateNodeReleases creates a version of each of nodeIDs that is in no
// release yet, and thus not on the site. To publish documents use
// KnowledgeBaseRepository.PublishRelease.
func (r *NodeRepository) CreateNodeReleases(ctx context.Context, kbID, userId string, nodeIDs []string) ([]string, error) {
	var releaseIDs []string
	if err := r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) (err error) {
		releaseIDs, err = createNodeReleasesTx(tx, kbID, userId, nodeIDs)
		return err
	}); err != nil {
		return nil, err
	}
	return releaseIDs, nil
}

// createNodeReleasesTx makes the drafts of nodeIDs published versions and
// returns the ids of these versions.
func createNodeReleasesTx(tx *gorm.DB, kbID, userId string, nodeIDs []string) ([]string, error) {
	releaseIDs := make([]string, 0)
	// Take the tree lock first, like moves and permission changes. They
	// update document rows in an order of their own (a moved node,
	// then what inherits from it); a release locking its rows in id
	// order without this lock could hold one of them and wait for
	// another, a deadlock that fails one of the two.
	if err := lockNodeTreeTx(tx, kbID); err != nil {
		return nil, err
	}
	// update node status to published and return node ids
	var updatedNodes []*domain.Node
	if err := tx.Model(&domain.Node{}).
		Where("kb_id = ?", kbID).
		Where("id IN ?", nodeIDs).
		Update("status", domain.NodeStatusPublished).
		Find(&updatedNodes).Error; err != nil {
		return nil, err
	}
	if len(updatedNodes) == 0 {
		return releaseIDs, nil
	}
	nodeReleases := make([]*domain.NodeRelease, len(updatedNodes))
	for i, updatedNode := range updatedNodes {
		// who wrote the draft is about the draft, not its published copy
		meta := updatedNode.Meta
		meta.NodeDraftStamp = domain.NodeDraftStamp{}
		// create node release
		nodeRelease := &domain.NodeRelease{
			ID:          uuid.New().String(),
			KBID:        kbID,
			PublisherId: userId,
			EditorId:    updatedNode.EditorId,
			NodeID:      updatedNode.ID,
			Type:        updatedNode.Type,
			Name:        updatedNode.Name,
			Meta:        meta,
			Content:     updatedNode.Content,
			ParentID:    updatedNode.ParentID,
			Position:    updatedNode.Position,
			CreatedAt:   updatedNode.CreatedAt,
			UpdatedAt:   time.Now(),
		}
		nodeReleases[i] = nodeRelease
		releaseIDs = append(releaseIDs, nodeRelease.ID)
	}

	if err := tx.CreateInBatches(&nodeReleases, 100).Error; err != nil {
		return nil, err
	}
	if err := saveReleaseFilesTx(tx, kbID, nodeReleases); err != nil {
		return nil, err
	}
	return releaseIDs, nil
}

func (r *NodeRepository) GetOldNodeDocIDsByNodeID(ctx context.Context, nodeReleaseID, nodeID string) ([]string, error) {
	var docIDs []string
	if err := r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		// MySQL cannot UPDATE a table that its own subquery reads (error
		// 1093), so it reads the release time first.
		releaseTime := any(gorm.Expr("(SELECT updated_at FROM node_releases WHERE id = ?)", nodeReleaseID))
		if r.db.IsMySQL() {
			var times []time.Time
			if err := tx.Model(&domain.NodeRelease{}).Where("id = ?", nodeReleaseID).Pluck("updated_at", &times).Error; err != nil {
				return err
			}
			if len(times) == 0 {
				return nil // like the subquery: NULL matches nothing
			}
			releaseTime = times[0]
		}
		if r.db.IsMySQL() {
			// lock the rows and clear exactly the locked ones: a plain
			// SELECT followed by an UPDATE by condition could clear a doc_id
			// set (or a row committed) in between, which would then never be
			// returned (under REPEATABLE READ the plain SELECT even reads the
			// snapshot; under READ COMMITTED there are no gap locks)
			var rows []mysqlLockedDocRow
			if err := tx.Model(&domain.NodeRelease{}).
				Clauses(clause.Locking{Strength: clause.LockingStrengthUpdate}).
				Select("id", "doc_id").
				Where("node_id = ?", nodeID).
				Where("id != ?", nodeReleaseID).
				Where("updated_at <= ?", releaseTime).
				Where("doc_id != ''").
				Find(&rows).Error; err != nil {
				return err
			}
			if len(rows) == 0 {
				return nil
			}
			ids := make([]string, len(rows))
			for i, row := range rows {
				ids[i] = row.ID
				docIDs = append(docIDs, row.DocID)
			}
			for _, chunk := range lo.Chunk(ids, mysqlBatchSize) {
				if err := tx.Model(&domain.NodeRelease{}).
					Where("id IN ?", chunk).
					Omit("updated_at").
					Update("doc_id", "").Error; err != nil {
					return err
				}
			}
			return nil
		}
		// get old doc_ids by node_id
		if err := tx.Model(&domain.NodeRelease{}).
			Where("node_id = ?", nodeID).
			Where("id != ?", nodeReleaseID).
			Where("updated_at <= ?", releaseTime).
			Where("doc_id != ''").
			Select("doc_id").
			Find(&docIDs).Error; err != nil {
			return err
		}
		// update node_release.doc_id to ""
		if err := tx.Model(&domain.NodeRelease{}).
			Where("node_id = ?", nodeID).
			Where("id != ?", nodeReleaseID).
			Where("updated_at <= ?", releaseTime).
			Omit("updated_at").
			Update("doc_id", "").Error; err != nil {
			return err
		}
		return nil
	}); err != nil {
		return nil, err
	}
	return docIDs, nil
}

// MoveNodeNav moves nodeIDs and their subtrees to navigation navID; a moved
// node whose parent stays behind goes to the top level, and takes the top
// level's permissions (open) if it inherits. A move letting more people in
// is refused (*domain.NodeACLWidenError, nothing written) unless
// confirmWiden is the token of that widening.
func (r *NodeRepository) MoveNodeNav(ctx context.Context, kbID, navID string, nodeIDs []string, confirmWiden string) (*domain.NodeACLChange, error) {
	change := &domain.NodeACLChange{}
	err := r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		// it rewrites parent_id of a subtree: same lock order as moves
		if err := lockNodeTreeTx(tx, kbID); err != nil {
			return err
		}
		allIDs, err := r.collectAllChildNodeIDs(tx, kbID, nodeIDs)
		if err != nil {
			return err
		}
		// the nodes that go to the top level
		var roots []string
		for _, chunk := range lo.Chunk(allIDs, aclWriteChunk) {
			var ids []string
			if err := tx.Model(&domain.Node{}).
				Where("kb_id = ? AND id IN ?", kbID, chunk).
				Where("parent_id != ''").
				Where("parent_id NOT IN ?", allIDs).
				Pluck("id", &ids).Error; err != nil {
				return err
			}
			roots = append(roots, ids...)
		}
		if err := tx.Model(&domain.Node{}).
			Where("kb_id = ? AND id IN ?", kbID, allIDs).
			Update("nav_id", navID).Error; err != nil {
			return err
		}

		if err := tx.Model(&domain.Node{}).
			Where("kb_id = ? AND id IN ?", kbID, allIDs).
			Where("parent_id != ''").
			Where("parent_id NOT IN ?", allIDs).
			Update("parent_id", "").Error; err != nil {
			return err
		}

		if err := tx.Model(&domain.Node{}).
			Where("kb_id = ? AND id IN ?", kbID, allIDs).
			Where("status = ?", domain.NodeStatusPublished).
			Update("status", domain.NodeStatusDraft).Error; err != nil {
			return err
		}
		if len(roots) == 0 {
			return nil
		}
		c, err := recomputeNodeACLTx(tx, kbID, aclRecompute{starts: roots, confirmWiden: confirmWiden})
		if err != nil {
			return err
		}
		change = c
		return nil
	})
	if err != nil {
		return nil, err
	}
	return change, nil
}

// BatchMove moves req.IDs under req.ParentID; those that inherit, and their
// inheriting descendants, take the new parent's permissions. A move letting
// more people in is refused (*domain.NodeACLWidenError, nothing written)
// unless req.ConfirmWiden is the token of that widening.
func (r *NodeRepository) BatchMove(ctx context.Context, req *domain.BatchMoveReq) (*domain.NodeACLChange, error) {
	change := &domain.NodeACLChange{}
	err := r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := lockNodeTreeTx(tx, req.KBID); err != nil {
			return err
		}
		// the parent must not be any of the moved nodes or inside any of
		// their subtrees
		if err := validateParentTx(tx, req.KBID, req.ParentID, req.IDs); err != nil {
			return err
		}
		if nodeTreeValidatedHook != nil {
			nodeTreeValidatedHook()
		}
		// the ones whose parent changes
		var moved []string
		for _, chunk := range lo.Chunk(lo.Uniq(req.IDs), aclWriteChunk) {
			var ids []string
			if err := tx.Model(&domain.Node{}).
				Where("kb_id = ? AND id IN ?", req.KBID, chunk).
				Where("parent_id IS NULL OR parent_id != ?", req.ParentID).
				Pluck("id", &ids).Error; err != nil {
				return err
			}
			moved = append(moved, ids...)
		}
		// update node parent_id
		if err := tx.WithContext(ctx).Model(&domain.Node{}).
			Where("kb_id = ?", req.KBID).
			Where("id IN ?", req.IDs).
			Update("parent_id", req.ParentID).
			Error; err != nil {
			return err
		}
		if err := tx.WithContext(ctx).Model(&domain.Node{}).
			Where("kb_id = ?", req.KBID).
			Where("id IN ?", req.IDs).
			Where("status = ?", domain.NodeStatusPublished).
			Update("status", domain.NodeStatusDraft).
			Error; err != nil {
			return err
		}
		if len(moved) == 0 {
			return nil
		}
		c, err := recomputeNodeACLTx(tx, req.KBID, aclRecompute{starts: moved, confirmWiden: req.ConfirmWiden})
		if err != nil {
			return err
		}
		change = c
		return nil
	})
	if err != nil {
		return nil, err
	}
	return change, nil
}

// reorderPositionsByParentID 重排所给父节点下的所有子节点
func (r *NodeRepository) reorderPositionsByParentID(tx *gorm.DB, kbID, parentID string) error {
	var nodes []*domain.Node
	if parentID == "" {
		if err := tx.Model(&domain.Node{}).
			Where("kb_id = ?", kbID).
			Where("parent_id IS NULL OR parent_id = ''").
			Order("position").
			Find(&nodes).Error; err != nil {
			return err
		}
	} else {
		if err := tx.Model(&domain.Node{}).
			Where("kb_id = ?", kbID).
			Where("parent_id = ?", parentID).
			Order("position").
			Find(&nodes).Error; err != nil {
			return err
		}
	}
	return r.reorderPositions(tx, nodes)
}

// reorderPositions 重排所给节点
func (r *NodeRepository) reorderPositions(tx *gorm.DB, nodes []*domain.Node) error {
	if len(nodes) == 0 {
		return nil
	}

	basePosition := int64(1000) // 起始位置
	interval := int64(1000)     // 间隔

	updates := make([]map[string]interface{}, len(nodes))
	for i, node := range nodes {
		newPosition := float64(basePosition + int64(i)*interval)
		updates[i] = map[string]interface{}{
			"id":       node.ID,
			"position": newPosition,
		}
	}

	batchSize := 300
	for i := 0; i < len(updates); i += batchSize {
		end := i + batchSize
		if end > len(updates) {
			end = len(updates)
		}
		batch := updates[i:end]

		if r.db.IsMySQL() {
			// no UPDATE ... FROM (VALUES ...) in MySQL: CASE over bound params
			var sb strings.Builder
			args := make([]any, 0, len(batch)*3)
			ids := make([]any, 0, len(batch))
			sb.WriteString("UPDATE nodes SET position = CASE id")
			for _, update := range batch {
				sb.WriteString(" WHEN ? THEN ?")
				args = append(args, update["id"], update["position"])
				ids = append(ids, update["id"])
			}
			sb.WriteString(" ELSE position END WHERE id IN ?")
			args = append(args, ids)
			if err := tx.Exec(sb.String(), args...).Error; err != nil {
				return err
			}
			continue
		}

		values := make([]string, 0, len(batch))
		for _, update := range batch {
			id := update["id"]
			pos := update["position"]
			values = append(values, fmt.Sprintf("('%v', %v)", id, pos))
		}

		sql := fmt.Sprintf("UPDATE nodes SET position = new_values.new_value FROM (VALUES %s) AS new_values(id, new_value) WHERE nodes.id = new_values.id", strings.Join(values, ", "))

		if err := tx.Exec(sql).Error; err != nil {
			return err
		}
	}

	return nil
}

// GetNodeIDsByReleaseID get node IDs by release ID
func (r *NodeRepository) GetNodeIDsByReleaseID(ctx context.Context, releaseID string) ([]string, error) {
	var nodeIDs []string
	if err := r.db.WithContext(ctx).
		Model(&domain.KBReleaseNodeRelease{}).
		Where("release_id = ?", releaseID).
		Select("node_id").
		Find(&nodeIDs).Error; err != nil {
		return nil, err
	}
	return nodeIDs, nil
}
func (r *NodeRepository) UpdateNodeByKbID(ctx context.Context, id, kbId string, updateMap map[string]interface{}) error {
	return r.db.WithContext(ctx).
		Model(&domain.Node{}).
		Where("id = ?", id).
		Where("kb_id = ?", kbId).
		Updates(updateMap).Error
}

func (r *NodeRepository) UpdateNodesByKbID(ctx context.Context, ids []string, kbId string, updateMap map[string]interface{}) error {
	const batchSize = 500 // 批处理大小，避免IN子句过长

	// 如果没有ID需要更新，直接返回
	if len(ids) == 0 {
		return nil
	}

	// 分批处理
	for i := 0; i < len(ids); i += batchSize {
		end := i + batchSize
		if end > len(ids) {
			end = len(ids)
		}

		batch := ids[i:end]
		if err := r.db.WithContext(ctx).
			Model(&domain.Node{}).
			Where("id in (?)", batch).
			Where("kb_id = ?", kbId).
			Updates(updateMap).Error; err != nil {
			return err
		}
	}

	return nil
}

func (r *NodeRepository) UpdateNodeGroupByKbIDAndNodeIds(ctx context.Context, kbID string, nodeIds []string, groupIds []int, perm consts.NodePermName) error {
	const batchSize = 1000 // 批处理大小，避免IN子句过长

	return r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		// group ids come from the request too: only groups of kbID
		if err := authGroupsInKBTx(tx, kbID, groupIds); err != nil {
			return err
		}
		// node ids come from the request: only touch nodes of kbID
		var ownIDs []string
		for _, chunk := range lo.Chunk(nodeIds, batchSize) {
			var ids []string
			if err := tx.Model(&domain.Node{}).
				Where("kb_id = ?", kbID).
				Where("id IN ?", chunk).
				Pluck("id", &ids).Error; err != nil {
				return err
			}
			ownIDs = append(ownIDs, ids...)
		}
		nodeIds = ownIDs

		// 分批删除现有的权限记录，防止nodeIds过长
		for i := 0; i < len(nodeIds); i += batchSize {
			end := i + batchSize
			if end > len(nodeIds) {
				end = len(nodeIds)
			}

			batch := nodeIds[i:end]
			if err := tx.Model(&domain.NodeAuthGroup{}).
				Where("node_id in (?) AND perm = ?", batch, perm).
				Delete(&domain.NodeAuthGroup{}).Error; err != nil {
				return err
			}
		}

		// 如果 groupIds 为空，则只执行删除操作
		if len(groupIds) == 0 {
			return nil
		}

		nodeGroups := make([]domain.NodeAuthGroup, 0)
		for i := range nodeIds {
			// 批量插入新的数据
			for index := range groupIds {
				if groupIds[index] == 0 {
					continue
				}
				nodeGroups = append(nodeGroups, domain.NodeAuthGroup{
					NodeID:      nodeIds[i],
					AuthGroupID: groupIds[index],
					Perm:        perm,
				})
			}
		}

		if len(nodeGroups) != 0 {
			if err := tx.Model(&domain.NodeAuthGroup{}).CreateInBatches(&nodeGroups, 100).Error; err != nil {
				return err
			}
		}
		return nil
	})
}

func (r *NodeRepository) GetNodeGroupByNodeId(ctx context.Context, nodeId string) ([]domain.NodeGroupDetail, error) {
	nodeGroup := make([]domain.NodeGroupDetail, 0)
	if err := r.db.WithContext(ctx).
		Model(&domain.NodeAuthGroup{}).
		Select("node_auth_groups.node_id, node_auth_groups.auth_group_id, node_auth_groups.perm, auth_groups.name, auth_groups.kb_id, auth_groups.auth_ids").
		Joins(nodeGroupSameKBJoin).
		Where("node_auth_groups.node_id = ?", nodeId).
		Scan(&nodeGroup).Error; err != nil {
		return nil, err
	}
	return nodeGroup, nil
}

func (r *NodeRepository) Update(ctx context.Context, id string, m map[string]interface{}) error {
	return r.db.WithContext(ctx).Model(domain.Node{}).Where("id = ?", id).Updates(m).Error
}

func (r *NodeRepository) GetNodeIdByDocId(ctx context.Context, docId string) (string, error) {
	nodeIds := make([]string, 0)
	if err := r.db.WithContext(ctx).Model(domain.NodeRelease{}).
		Where("doc_id = ?", docId).
		Pluck("node_id", &nodeIds).Error; err != nil {
		return "", err
	}
	if len(nodeIds) < 1 {
		return "", fmt.Errorf("node not found for doc_id: %s", docId)
	}
	return nodeIds[0], nil
}

func (r *NodeRepository) GetNodeIdsWithoutStatusByKbId(ctx context.Context, kbId string) ([]string, error) {
	docIds := make([]string, 0)
	if err := r.db.WithContext(ctx).
		Model(&domain.Node{}).
		Joins("left join node_releases on node_releases.node_id = nodes.id").
		Where("("+r.db.JSONText("nodes.rag_info", "status")+" IS NULL OR "+r.db.JSONText("nodes.rag_info", "status")+" = '')").
		Where("nodes.kb_id = ? ", kbId).
		Where("nodes.type = ? ", domain.NodeTypeDocument).
		Where("node_releases.doc_id != '' ").
		Pluck("node_releases.doc_id", &docIds).Error; err != nil {
		return nil, err
	}
	return docIds, nil
}

// GetNodeIdsByDocIds 批量获取 doc_id 到 node_id 的映射
func (r *NodeRepository) GetNodeIdsByDocIds(ctx context.Context, docIds []string) (map[string]string, error) {
	if len(docIds) == 0 {
		return make(map[string]string), nil
	}

	type Result struct {
		DocID  string `gorm:"column:doc_id"`
		NodeID string `gorm:"column:node_id"`
	}

	results := make([]Result, 0)
	if err := r.db.WithContext(ctx).
		Model(&domain.NodeRelease{}).
		Select("doc_id, node_id").
		Where("doc_id IN (?)", docIds).
		Find(&results).Error; err != nil {
		return nil, err
	}

	// 构建 doc_id -> node_id 的映射
	docToNodeMap := make(map[string]string, len(results))
	for _, result := range results {
		docToNodeMap[result.DocID] = result.NodeID
	}

	return docToNodeMap, nil
}

func (r *NodeRepository) DeleteOldNodeReleaseBackups(ctx context.Context, before time.Time) error {
	return r.db.WithContext(ctx).
		Where("deleted_at < ?", before).
		Delete(&domain.NodeReleaseBackup{}).Error
}

func (r *NodeRepository) GetNodeCount(ctx context.Context) (int, error) {
	var count int64
	err := r.db.WithContext(ctx).
		Model(&domain.Node{}).
		Count(&count).Error
	if err != nil {
		return 0, err
	}
	return int(count), nil
}

func (r *NodeRepository) CountNodeByNavId(ctx context.Context, kbId, navId string) (int64, error) {
	var count int64
	if err := r.db.WithContext(ctx).
		Model(&domain.Node{}).
		Where("kb_id = ?", kbId).
		Where("nav_id = ?", navId).
		Count(&count).Error; err != nil {
		return 0, err
	}
	return count, nil
}

func (r *NodeRepository) GetNodeIDsByNavId(ctx context.Context, kbId, navId string) ([]string, error) {
	var ids []string
	if err := r.db.WithContext(ctx).
		Model(&domain.Node{}).
		Where("kb_id = ? AND nav_id = ?", kbId, navId).
		Pluck("id", &ids).Error; err != nil {
		return nil, err
	}
	return ids, nil
}

func (r *NodeRepository) GetNodeListByStatus(ctx context.Context, kbId, status, search string) ([]*domain.NodeListItemResp, error) {
	var nodes []*domain.NodeListItemResp
	query := r.db.WithContext(ctx).
		Model(&domain.Node{}).
		Joins("LEFT JOIN users cu ON nodes.creator_id = cu.id").
		Joins("LEFT JOIN users eu ON nodes.editor_id = eu.id").
		Where("nodes.kb_id = ?", kbId).
		Select("cu.account AS creator, eu.account AS editor, nodes.editor_id, nodes.nav_id, nodes.rag_info, nodes.creator_id, nodes.id, nodes.permissions, nodes.type, nodes.status, nodes.name, nodes.parent_id, nodes.position, nodes.created_at, nodes.edit_time as updated_at, " + r.db.JSONText("nodes.meta", "draft_edited_at") + " as draft_edited_at, " + r.db.JSONText("nodes.meta", "summary") + " as summary, " + r.db.JSONText("nodes.meta", "emoji") + " as emoji, " + r.db.JSONText("nodes.meta", "content_type") + " as content_type")

	if search != "" {
		searchPattern := "%" + search + "%"
		query = query.Where("name LIKE ? OR content LIKE ?", searchPattern, searchPattern)
	}

	switch status {
	// 发布后允许可配置的
	case "released":
		query = query.Where("nodes.status IN ?", []domain.NodeStatus{domain.NodeStatusDraft, domain.NodeStatusPublished})
	case "unpublished":
		query = query.Where("nodes.status IN ?", []domain.NodeStatus{domain.NodeStatusUnreleased, domain.NodeStatusDraft})
	case "unstudied":
		query = query.Where("nodes.type = ?", domain.NodeTypeDocument).
			Where(r.db.JSONText("nodes.rag_info", "status")+" NOT IN ? OR "+r.db.JSONText("nodes.rag_info", "status")+" IS NULL",
				[]string{string(consts.NodeRagStatusSucceeded), string(consts.NodeRagStatusRunning), string(consts.NodeRagStatusReindexing)})
	}

	if err := r.findWithContentSearch(ctx, query, search, &nodes); err != nil {
		return nil, err
	}
	r.setNodesLastEdited(nodes)
	return nodes, nil
}

func (r *NodeRepository) GetNodeStats(ctx context.Context, kbId string) (*v1.NodeStatsResp, error) {
	var stats v1.NodeStatsResp

	// Count unpublished documents (status = 0 or 1)
	unpublishedQuery := r.db.WithContext(ctx).
		Model(&domain.Node{}).
		Where("kb_id = ? AND status IN ?", kbId, []domain.NodeStatus{domain.NodeStatusUnreleased, domain.NodeStatusDraft})

	if err := unpublishedQuery.Count(&stats.UnpublishedCount).Error; err != nil {
		return nil, err
	}

	studiedStatuses := []consts.NodeRagInfoStatus{
		consts.NodeRagStatusSucceeded,
		consts.NodeRagStatusRunning,
		consts.NodeRagStatusReindexing,
	}

	unstudiedQuery := r.db.WithContext(ctx).
		Model(&domain.Node{}).
		Where("kb_id = ?", kbId).
		Where("nodes.type = ?", domain.NodeTypeDocument).
		Where(r.db.JSONText("rag_info", "status")+" NOT IN ? OR "+r.db.JSONText("rag_info", "status")+" IS NULL", studiedStatuses)

	if err := unstudiedQuery.Count(&stats.UnstudiedCount).Error; err != nil {
		return nil, err
	}

	return &stats, nil
}

// ListLatestDocumentReleases pages through the newest release of every
// document node of a knowledge base: one page of document nodes by
// (kb_id, id) on the nodes index, then their releases by node_id on the
// (node_id, updated_at) index. The newest is picked by (updated_at, id), so
// releases sharing a timestamp resolve the same way everywhere. Nodes
// without a release are skipped. next is the cursor for the following
// page, "" after the last one. Plain SQL for PostgreSQL and MySQL 5.7/8.0.
func (r *NodeRepository) ListLatestDocumentReleases(ctx context.Context, kbID, afterNodeID string, limit int) (releases []*domain.NodeRelease, next string, err error) {
	var nodeIDs []string
	if err := r.db.WithContext(ctx).Model(&domain.Node{}).
		Where("kb_id = ? AND type = ? AND id > ?", kbID, domain.NodeTypeDocument, afterNodeID).
		Order("id").Limit(limit).Pluck("id", &nodeIDs).Error; err != nil {
		return nil, "", err
	}
	if len(nodeIDs) == 0 {
		return nil, "", nil
	}
	var rows []*domain.NodeRelease
	if err := r.db.WithContext(ctx).Model(&domain.NodeRelease{}).
		Select("id, node_id, kb_id, doc_id, updated_at").
		Where("node_id IN ?", nodeIDs).
		Find(&rows).Error; err != nil {
		return nil, "", err
	}
	latest := map[string]*domain.NodeRelease{}
	for _, nr := range rows {
		cur, ok := latest[nr.NodeID]
		if !ok || nr.UpdatedAt.After(cur.UpdatedAt) || (nr.UpdatedAt.Equal(cur.UpdatedAt) && nr.ID > cur.ID) {
			latest[nr.NodeID] = nr
		}
	}
	for _, id := range nodeIDs {
		if nr, ok := latest[id]; ok {
			releases = append(releases, nr)
		}
	}
	if len(nodeIDs) == limit {
		next = nodeIDs[len(nodeIDs)-1]
	}
	return releases, next, nil
}
