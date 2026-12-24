package usecase

import (
	"context"
	"fmt"
	"sort"
	"time"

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
// table). Create it with ShareAccessUsecase.Evaluator, once per request:
// it holds the visitor's groups and their grants.
type NodeAccessEvaluator struct {
	signedOut bool
	// groupIDs: the visitor's groups in the knowledge base, with ancestors
	groupIDs []uint
	// grants: node id -> permissions granted to one of the visitor's groups
	grants map[string]map[consts.NodePermName]bool
}

// Evaluator loads the visitor's groups in kbID and their grants.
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
	return &NodeAccessEvaluator{groupIDs: groupIDs, grants: grants}, nil
}

// GroupIDs returns the visitor's group ids (for retrieval).
func (e *NodeAccessEvaluator) GroupIDs() []int {
	out := make([]int, 0, len(e.groupIDs))
	for _, id := range e.groupIDs {
		out = append(out, int(id))
	}
	return out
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
// that are not in the latest release of kbID get the zero NodeAccess (also
// when absent from the map), like CanOpen. The retrieval index alone does
// not tell: before publishing became one transaction (see
// KnowledgeBaseRepository.PublishRelease) a release that failed halfway
// left new documents in it. This is about documents, not their versions: a
// new version such a release left of a published document is used for
// answers until the next release puts it on the site.
func (u *ShareAccessUsecase) CheckNodes(ctx context.Context, kbID string, v domain.ShareVisitor, nodeIDs []string) (map[string]domain.NodeAccess, error) {
	return u.AnswerScope(kbID, v).CheckNodes(ctx, nodeIDs)
}

// CanOpen reports whether the visitor may open the page of nodeID: it is
// published (in the latest release of kbID) and visitable for the visitor.
// Everything readers write about a document (comments, feedback) asks it.
func (u *ShareAccessUsecase) CanOpen(ctx context.Context, kbID string, v domain.ShareVisitor, nodeID string) (bool, error) {
	published, err := u.nodeRepo.GetNodeReleaseParentsByIDs(ctx, kbID, []string{nodeID})
	if err != nil {
		return false, fmt.Errorf("get published document: %w", err)
	}
	node, ok := published[nodeID]
	if !ok {
		return false, nil
	}
	e, err := u.Evaluator(ctx, kbID, v)
	if err != nil {
		return false, err
	}
	return e.Access(nodeID, node.Permissions).Visitable, nil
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

// UnusableAnswers returns the ids of the assistant messages in msgs that
// the visitor may no longer see or reuse; see AnswerScope.History.
func (u *ShareAccessUsecase) UnusableAnswers(ctx context.Context, kbID string, v domain.ShareVisitor, msgs []*domain.ConversationMessage) (map[string]bool, error) {
	h, err := u.AnswerScope(kbID, v).History(ctx, msgs)
	if err != nil {
		return nil, err
	}
	return h.Unusable, nil
}

// AnswerScope checks documents and earlier answers for one visitor in one
// knowledge base, loading the visitor's groups and grants at most once.
// Create one per request with ShareAccessUsecase.AnswerScope; it is not
// safe for concurrent use.
type AnswerScope struct {
	access  *ShareAccessUsecase
	kbID    string
	visitor domain.ShareVisitor
	e       *NodeAccessEvaluator
}

func (u *ShareAccessUsecase) AnswerScope(kbID string, v domain.ShareVisitor) *AnswerScope {
	return &AnswerScope{access: u, kbID: kbID, visitor: v}
}

func (s *AnswerScope) evaluator(ctx context.Context) (*NodeAccessEvaluator, error) {
	if s.e == nil {
		e, err := s.access.Evaluator(ctx, s.kbID, s.visitor)
		if err != nil {
			return nil, err
		}
		s.e = e
	}
	return s.e, nil
}

// GroupIDs returns the group ids to pass to retrieval (groups of the
// knowledge base only).
func (s *AnswerScope) GroupIDs(ctx context.Context) ([]int, error) {
	e, err := s.evaluator(ctx)
	if err != nil {
		return nil, err
	}
	return e.GroupIDs(), nil
}

// CheckNodes: see ShareAccessUsecase.CheckNodes.
func (s *AnswerScope) CheckNodes(ctx context.Context, nodeIDs []string) (map[string]domain.NodeAccess, error) {
	result := make(map[string]domain.NodeAccess, len(nodeIDs))
	if len(nodeIDs) == 0 || s.visitor.SignedOut {
		return result, nil
	}
	published, err := s.access.nodeRepo.GetNodeReleaseParentsByIDs(ctx, s.kbID, nodeIDs)
	if err != nil {
		return nil, fmt.Errorf("get published documents: %w", err)
	}
	if len(published) == 0 {
		return result, nil
	}
	e, err := s.evaluator(ctx)
	if err != nil {
		return nil, err
	}
	for id, node := range published {
		result[id] = e.Access(id, node.Permissions)
	}
	return result, nil
}

// ListableDocs returns the ids, in the retrieval index, of all documents the
// document search may list for the visitor: published, answerable and
// visitable (rag.QueryRecordsRequest.ListableDocs).
func (s *AnswerScope) ListableDocs(ctx context.Context) (map[string]bool, error) {
	if s.visitor.SignedOut {
		return nil, nil
	}
	docs, err := s.access.nodeRepo.GetPublishedDocs(ctx, s.kbID)
	if err != nil {
		return nil, fmt.Errorf("get published documents: %w", err)
	}
	e, err := s.evaluator(ctx)
	if err != nil {
		return nil, err
	}
	listable := make(map[string]bool, len(docs))
	for _, d := range docs {
		if a := e.Access(d.NodeID, d.Permissions); a.Answerable && a.Visitable {
			listable[d.DocID] = true
		}
	}
	return listable, nil
}

// AnswerSources are the documents an answer was built from, recorded with
// the answer (domain.ConversationMessageSource).
type AnswerSources struct {
	// Unknown: the answer was built on an earlier answer of unknown origin;
	// nothing is recorded and the answer counts as of unknown origin too.
	Unknown bool
	// Nodes: node id -> its title and link were given to the model
	Nodes map[string]bool
}

func NewAnswerSources() *AnswerSources {
	return &AnswerSources{Nodes: map[string]bool{}}
}

func (a *AnswerSources) add(nodeID string, titleShown bool) {
	a.Nodes[nodeID] = a.Nodes[nodeID] || titleShown
}

// AddRanked adds the documents of the prompt (RankedNodes output).
func (a *AnswerSources) AddRanked(nodes []*domain.RankedNodeChunks) {
	for _, n := range nodes {
		a.add(n.NodeID, !n.HideSource)
	}
}

// Rows returns the rows to record for answer messageID: none when the
// origin is unknown, one domain.NoSourceNodeID row when no document was
// used.
func (a *AnswerSources) Rows(messageID, kbID string) []*domain.ConversationMessageSource {
	if a == nil || a.Unknown {
		return nil
	}
	now := time.Now()
	if len(a.Nodes) == 0 {
		return []*domain.ConversationMessageSource{{MessageID: messageID, NodeID: domain.NoSourceNodeID, KBID: kbID, CreatedAt: now}}
	}
	rows := make([]*domain.ConversationMessageSource, 0, len(a.Nodes))
	for id, shown := range a.Nodes {
		rows = append(rows, &domain.ConversationMessageSource{MessageID: messageID, NodeID: id, KBID: kbID, TitleShown: shown, CreatedAt: now})
	}
	sort.Slice(rows, func(i, j int) bool { return rows[i].NodeID < rows[j].NodeID })
	return rows
}

// AnswerHistory is the check of the earlier answers of a conversation.
type AnswerHistory struct {
	// Unusable: ids of answers the visitor may no longer see or reuse
	Unusable map[string]bool
	// Inherited: the sources of the usable answers, which an answer built
	// on them (they are given to the model as history) inherits
	Inherited *AnswerSources
}

// History checks the assistant messages of msgs (all of kbID):
//   - an answer with recorded sources is unusable as soon as one of them is
//     no longer answerable for the visitor (or not released, see
//     CheckNodes), or no longer visitable when its title and link were given
//     to the model;
//   - an answer without recorded sources (unknown origin) is unusable when
//     the knowledge base has any document whose permissions are not all
//     "open", because its sources are unknown;
//   - a visitor without the required login may use no answer.
func (s *AnswerScope) History(ctx context.Context, msgs []*domain.ConversationMessage) (*AnswerHistory, error) {
	h := &AnswerHistory{Unusable: map[string]bool{}, Inherited: NewAnswerSources()}
	answerIDs := make([]string, 0, len(msgs))
	for _, m := range msgs {
		if m.Role == schema.Assistant {
			answerIDs = append(answerIDs, m.ID)
		}
	}
	if len(answerIDs) == 0 {
		return h, nil
	}
	if s.visitor.SignedOut {
		for _, id := range answerIDs {
			h.Unusable[id] = true
		}
		return h, nil
	}
	sources, err := s.access.conversationRepo.GetMessageSources(ctx, answerIDs)
	if err != nil {
		return nil, fmt.Errorf("get answer sources: %w", err)
	}
	var legacy []string
	var nodeIDs []string
	for _, id := range answerIDs {
		rows, ok := sources[id]
		if !ok {
			legacy = append(legacy, id)
			continue
		}
		for _, r := range rows {
			nodeIDs = append(nodeIDs, r.NodeID)
		}
	}
	if len(legacy) > 0 {
		restricted, err := s.access.nodeRepo.KBHasRestrictedNodes(ctx, s.kbID)
		if err != nil {
			return nil, fmt.Errorf("check restricted documents: %w", err)
		}
		for _, id := range legacy {
			if restricted {
				h.Unusable[id] = true
			} else {
				// given to the model as history: whatever builds on it is
				// of unknown origin as well
				h.Inherited.Unknown = true
			}
		}
	}
	access, err := s.CheckNodes(ctx, nodeIDs)
	if err != nil {
		return nil, err
	}
	for id, rows := range sources {
		for _, r := range rows {
			a := access[r.NodeID]
			if !a.Answerable || (r.TitleShown && !a.Visitable) {
				h.Unusable[id] = true
				break
			}
		}
	}
	for id, rows := range sources {
		if h.Unusable[id] {
			continue
		}
		for _, r := range rows {
			h.Inherited.add(r.NodeID, r.TitleShown)
		}
	}
	return h, nil
}

// RankedNodes keeps the retrieved documents the asker may use for an
// answer (answerable, and in the latest release) and checks them against
// the live permissions rather than the copy in the retrieval index:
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
	access, err := s.CheckNodes(ctx, ids)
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
