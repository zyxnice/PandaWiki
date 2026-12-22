package usecase

import (
	"context"
	"errors"
	"fmt"

	"github.com/chaitin/panda-wiki/consts"
	"github.com/chaitin/panda-wiki/domain"
	"github.com/chaitin/panda-wiki/log"
	"github.com/chaitin/panda-wiki/repo/pg"
	"github.com/chaitin/panda-wiki/store/rag"
)

// ragFallback applies deletions and permission changes to the retrieval
// index directly when their queue message cannot be sent, so a broken
// queue does not leave a deleted or restricted document answerable.
// (Searches also check node_releases and node permissions, and the
// consumer reconciles periodically; this closes the gap sooner.)
type ragFallback struct {
	nodeRepo *pg.NodeRepository
	kbRepo   *pg.KnowledgeBaseRepository
	rag      rag.RAGService
	logger   *log.Logger
}

// deleteDocs is called after sending the delete messages failed with
// sendErr; it returns nil when the direct deletion succeeded.
func (f ragFallback) deleteDocs(ctx context.Context, kbID string, docIDs []string, sendErr error) error {
	if len(docIDs) == 0 {
		return nil
	}
	f.logger.Warn("send retrieval delete messages failed, deleting directly", log.String("kb_id", kbID), log.Int("docs", len(docIDs)), log.Error(sendErr))
	kb, err := f.kbRepo.GetKnowledgeBaseByID(ctx, kbID)
	if err != nil {
		return errors.Join(sendErr, fmt.Errorf("get kb: %w", err))
	}
	if err := f.rag.DeleteRecords(ctx, kb.DatasetID, docIDs); err != nil {
		return errors.Join(sendErr, fmt.Errorf("delete retrieval documents: %w", err))
	}
	return nil
}

// syncGroups is called after sending update_group_ids messages failed; it
// writes each indexed release's current answerable groups directly.
func (f ragFallback) syncGroups(ctx context.Context, kbID string, releases []*domain.NodeRelease, sendErr error) error {
	f.logger.Warn("send retrieval permission messages failed, updating directly", log.String("kb_id", kbID), log.Int("nodes", len(releases)), log.Error(sendErr))
	kb, err := f.kbRepo.GetKnowledgeBaseByID(ctx, kbID)
	if err != nil {
		return errors.Join(sendErr, fmt.Errorf("get kb: %w", err))
	}
	for _, r := range releases {
		if r.DocID == "" {
			continue
		}
		groups, err := f.nodeRepo.GetNodeAuthGroupIdsByNodeId(ctx, r.NodeID, consts.NodePermNameAnswerable)
		if err != nil {
			return errors.Join(sendErr, fmt.Errorf("get node groups: %w", err))
		}
		if err := f.rag.UpdateDocumentGroupIDs(ctx, kb.DatasetID, r.DocID, groups); err != nil {
			return errors.Join(sendErr, fmt.Errorf("update retrieval permissions: %w", err))
		}
	}
	return nil
}
