package usecase

import (
	"context"
	"fmt"

	"github.com/cloudwego/eino/schema"

	"github.com/chaitin/panda-wiki/consts"
	"github.com/chaitin/panda-wiki/domain"
	"github.com/chaitin/panda-wiki/log"
	"github.com/chaitin/panda-wiki/repo/pg"
)

// ShareAccessUsecase is the single place that decides what a front-end
// visitor (web reader, widget, bot) may do with the documents of a
// knowledge base. Every share-side output that names or shows documents
// (recommendations, sitemap, catalogs, comments, citations, conversation
// history) asks it instead of evaluating permissions itself.
//
// Rules, per permission (visible / visitable / answerable):
//   - "open": everyone who passed the knowledge base's login (everyone when
//     the knowledge base has no login);
//   - "partial": only members of a granted user group of the same knowledge
//     base, including members of its sub-groups; no group granted = nobody;
//   - "closed", empty or any unknown value: nobody.
//
// A visitor whose knowledge base login is missing (ShareVisitor.SignedOut)
// gets nothing; an identity of another knowledge base counts as anonymous.
type ShareAccessUsecase struct {
	nodeRepo         *pg.NodeRepository
	authRepo         *pg.AuthRepo
	conversationRepo *pg.ConversationRepository
	logger           *log.Logger
}

func NewShareAccessUsecase(nodeRepo *pg.NodeRepository, authRepo *pg.AuthRepo, conversationRepo *pg.ConversationRepository, logger *log.Logger) *ShareAccessUsecase {
	return &ShareAccessUsecase{
		nodeRepo:         nodeRepo,
		authRepo:         authRepo,
		conversationRepo: conversationRepo,
		logger:           logger.WithModule("usecase.share_access"),
	}
}

// NodeAccessEvaluator decides access for one visitor in one knowledge base
// from node permissions the caller already loaded (from the live nodes
// table). Create it with ShareAccessUsecase.Evaluator.
type NodeAccessEvaluator struct {
	signedOut bool
	// grants: node id -> permissions granted to one of the visitor's groups
	grants map[string]map[consts.NodePermName]bool
}

// Evaluator loads the visitor's group grants in kbID.
func (u *ShareAccessUsecase) Evaluator(ctx context.Context, kbID string, v domain.ShareVisitor) (*NodeAccessEvaluator, error) {
	if v.SignedOut {
		return &NodeAccessEvaluator{signedOut: true}, nil
	}
	groupIDs, err := u.authRepo.GetKBAuthGroupIDsWithParents(ctx, kbID, v.AuthID)
	if err != nil {
		return nil, fmt.Errorf("get visitor groups: %w", err)
	}
	grants, err := u.nodeRepo.GetNodeGrantsForGroups(ctx, kbID, groupIDs)
	if err != nil {
		return nil, fmt.Errorf("get node grants: %w", err)
	}
	return &NodeAccessEvaluator{grants: grants}, nil
}

// Access returns what the visitor may do with node id whose live
// permissions are p. The caller must make sure the node belongs to the
// knowledge base the evaluator was created for.
func (e *NodeAccessEvaluator) Access(id string, p domain.NodePermissions) domain.NodeAccess {
	if e == nil || e.signedOut {
		return domain.NodeAccess{}
	}
	return domain.NodeAccess{
		Visible:    e.allowed(id, p.Visible, consts.NodePermNameVisible),
		Visitable:  e.allowed(id, p.Visitable, consts.NodePermNameVisitable),
		Answerable: e.allowed(id, p.Answerable, consts.NodePermNameAnswerable),
	}
}

func (e *NodeAccessEvaluator) allowed(id string, level consts.NodeAccessPerm, name consts.NodePermName) bool {
	switch level {
	case consts.NodeAccessPermOpen:
		return true
	case consts.NodeAccessPermPartial:
		return e.grants[id][name]
	default: // closed, empty or unknown
		return false
	}
}

// CheckNodes returns the visitor's access to each of nodeIDs in kbID. Ids
// that are not nodes of kbID get the zero NodeAccess (also when absent from
// the map).
func (u *ShareAccessUsecase) CheckNodes(ctx context.Context, kbID string, v domain.ShareVisitor, nodeIDs []string) (map[string]domain.NodeAccess, error) {
	result := make(map[string]domain.NodeAccess, len(nodeIDs))
	if len(nodeIDs) == 0 || v.SignedOut {
		return result, nil
	}
	perms, err := u.nodeRepo.GetNodePermissionsInKB(ctx, kbID, nodeIDs)
	if err != nil {
		return nil, fmt.Errorf("get node permissions: %w", err)
	}
	if len(perms) == 0 {
		return result, nil
	}
	e, err := u.Evaluator(ctx, kbID, v)
	if err != nil {
		return nil, err
	}
	for id, p := range perms {
		result[id] = e.Access(id, p)
	}
	return result, nil
}

// BotVisitor returns the visitor a bot / widget of sourceType acts as in
// kbID: the knowledge base's own bot identity (which an administrator can
// add to user groups), or an anonymous visitor (open documents only) when
// the knowledge base has none. Identities of other knowledge bases are
// never used.
func (u *ShareAccessUsecase) BotVisitor(ctx context.Context, kbID string, sourceType consts.SourceType) (domain.ShareVisitor, error) {
	id, err := u.authRepo.GetKBBotAuthID(ctx, kbID, sourceType)
	if err != nil {
		return domain.ShareVisitor{}, fmt.Errorf("get bot identity: %w", err)
	}
	return domain.ShareVisitor{AuthID: id}, nil
}

// RAGGroupIDs returns the group ids to pass to retrieval for the visitor
// (groups of kbID only).
func (u *ShareAccessUsecase) RAGGroupIDs(ctx context.Context, kbID string, v domain.ShareVisitor) ([]int, error) {
	if v.SignedOut {
		return nil, nil
	}
	ids, err := u.authRepo.GetKBAuthGroupIDsWithParents(ctx, kbID, v.AuthID)
	if err != nil {
		return nil, err
	}
	out := make([]int, 0, len(ids))
	for _, id := range ids {
		out = append(out, int(id))
	}
	return out, nil
}

// UnusableAnswers returns the ids of the assistant messages in msgs that
// the visitor may no longer see or reuse in a follow-up question:
//   - an answer with recorded sources is unusable as soon as one of them is
//     no longer answerable for the visitor;
//   - an answer without recorded sources (written before sources were
//     recorded) is unusable when the knowledge base has any document whose
//     permissions are not all "open", because its sources are unknown.
//
// msgs must all belong to kbID.
func (u *ShareAccessUsecase) UnusableAnswers(ctx context.Context, kbID string, v domain.ShareVisitor, msgs []*domain.ConversationMessage) (map[string]bool, error) {
	answerIDs := make([]string, 0, len(msgs))
	for _, m := range msgs {
		if m.Role == schema.Assistant {
			answerIDs = append(answerIDs, m.ID)
		}
	}
	unusable := make(map[string]bool)
	if len(answerIDs) == 0 {
		return unusable, nil
	}
	if v.SignedOut {
		for _, id := range answerIDs {
			unusable[id] = true
		}
		return unusable, nil
	}
	sources, err := u.conversationRepo.GetMessageSources(ctx, answerIDs)
	if err != nil {
		return nil, fmt.Errorf("get answer sources: %w", err)
	}
	var legacy []string
	var nodeIDs []string
	for _, id := range answerIDs {
		s, ok := sources[id]
		if !ok {
			legacy = append(legacy, id)
			continue
		}
		nodeIDs = append(nodeIDs, s...)
	}
	if len(legacy) > 0 {
		restricted, err := u.nodeRepo.KBHasRestrictedNodes(ctx, kbID)
		if err != nil {
			return nil, fmt.Errorf("check restricted documents: %w", err)
		}
		if restricted {
			for _, id := range legacy {
				unusable[id] = true
			}
		}
	}
	if len(nodeIDs) == 0 {
		return unusable, nil
	}
	access, err := u.CheckNodes(ctx, kbID, v, nodeIDs)
	if err != nil {
		return nil, err
	}
	for id, s := range sources {
		for _, nodeID := range s {
			if !access[nodeID].Answerable {
				unusable[id] = true
				break
			}
		}
	}
	return unusable, nil
}

// AnswerScope limits one answer (a web / widget / bot question) to what
// its asker may use in one knowledge base. Create it with
// ShareAccessUsecase.AnswerScope.
type AnswerScope struct {
	access  *ShareAccessUsecase
	kbID    string
	visitor domain.ShareVisitor
}

func (u *ShareAccessUsecase) AnswerScope(kbID string, v domain.ShareVisitor) *AnswerScope {
	return &AnswerScope{access: u, kbID: kbID, visitor: v}
}

// GroupIDs returns the group ids to pass to retrieval.
func (s *AnswerScope) GroupIDs(ctx context.Context) ([]int, error) {
	return s.access.RAGGroupIDs(ctx, s.kbID, s.visitor)
}

// UnusableAnswers: see ShareAccessUsecase.UnusableAnswers.
func (s *AnswerScope) UnusableAnswers(ctx context.Context, msgs []*domain.ConversationMessage) (map[string]bool, error) {
	return s.access.UnusableAnswers(ctx, s.kbID, s.visitor, msgs)
}

// RankedNodes keeps the retrieved documents the asker may use for an
// answer (answerable) and checks them against the live permissions rather
// than the copy in the retrieval index:
//   - documents that are answerable but not visitable stay in the answer
//     with HideSource set: their title, summary and path are cleared, the
//     prompt shows neither their id nor their link, and they are not cited;
//   - folders of the citation path that the asker cannot see are dropped
//     from NodePathNames.
func (s *AnswerScope) RankedNodes(ctx context.Context, nodes []*domain.RankedNodeChunks) ([]*domain.RankedNodeChunks, error) {
	if len(nodes) == 0 {
		return nodes, nil
	}
	ids := make([]string, 0, len(nodes))
	for _, n := range nodes {
		ids = append(ids, n.NodeID)
		ids = append(ids, n.NodePathIDs...)
	}
	access, err := s.access.CheckNodes(ctx, s.kbID, s.visitor, ids)
	if err != nil {
		return nil, err
	}
	kept := make([]*domain.RankedNodeChunks, 0, len(nodes))
	for _, n := range nodes {
		a := access[n.NodeID]
		if !a.Answerable {
			continue
		}
		if !a.Visitable {
			// keep only what the answer needs; NodeID stays for recording
			// the answer's sources and never leaves the server
			kept = append(kept, &domain.RankedNodeChunks{NodeID: n.NodeID, Chunks: n.Chunks, HideSource: true})
			continue
		}
		kept = append(kept, withVisiblePath(n, access))
	}
	return kept, nil
}

// withVisiblePath returns n with the folders the asker cannot see removed
// from its path (the document itself, the last element, is kept).
func withVisiblePath(n *domain.RankedNodeChunks, access map[string]domain.NodeAccess) *domain.RankedNodeChunks {
	out := *n
	if len(n.NodePathIDs) != len(n.NodePathNames) {
		// path ids unknown: keep only the document's own name
		out.NodePathNames = nil
		if len(n.NodePathNames) > 0 {
			out.NodePathNames = []string{n.NodePathNames[len(n.NodePathNames)-1]}
		}
		out.NodePathIDs = nil
		return &out
	}
	out.NodePathNames = make([]string, 0, len(n.NodePathNames))
	out.NodePathIDs = make([]string, 0, len(n.NodePathIDs))
	for i, id := range n.NodePathIDs {
		if i == len(n.NodePathIDs)-1 || access[id].Visible {
			out.NodePathNames = append(out.NodePathNames, n.NodePathNames[i])
			out.NodePathIDs = append(out.NodePathIDs, id)
		}
	}
	return &out
}

// SourceNodeIDs returns the ids of the documents an answer was built from
// (to be recorded with the answer).
func SourceNodeIDs(nodes []*domain.RankedNodeChunks) []string {
	ids := make([]string, 0, len(nodes))
	for _, n := range nodes {
		ids = append(ids, n.NodeID)
	}
	return ids
}
