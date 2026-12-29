package usecase

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/gomarkdown/markdown"
	"github.com/gomarkdown/markdown/html"
	"github.com/gomarkdown/markdown/parser"
	"github.com/google/uuid"
	"github.com/microcosm-cc/bluemonday"
	"github.com/samber/lo"
	"gorm.io/gorm"

	navV1 "github.com/chaitin/panda-wiki/api/nav/v1"
	v1 "github.com/chaitin/panda-wiki/api/node/v1"
	shareV1 "github.com/chaitin/panda-wiki/api/share/v1"
	"github.com/chaitin/panda-wiki/consts"
	"github.com/chaitin/panda-wiki/domain"
	"github.com/chaitin/panda-wiki/log"
	"github.com/chaitin/panda-wiki/repo/mq"
	"github.com/chaitin/panda-wiki/repo/pg"
	"github.com/chaitin/panda-wiki/store/rag"
	"github.com/chaitin/panda-wiki/store/s3"
	"github.com/chaitin/panda-wiki/utils"
)

type NodeUsecase struct {
	access       *ShareAccessUsecase
	nodeRepo     *pg.NodeRepository
	navRepo      *pg.NavRepository
	appRepo      *pg.AppRepository
	ragRepo      *mq.RAGRepository
	kbRepo       *pg.KnowledgeBaseRepository
	modelRepo    *pg.ModelRepository
	userRepo     *pg.UserRepository
	authRepo     *pg.AuthRepo
	llmUsecase   *LLMUsecase
	logger       *log.Logger
	s3Client     *s3.MinioClient
	rAGService   rag.RAGService
	modelUsecase *ModelUsecase
	fallback     ragFallback
	views        statShare[int64] // see pageViews
	viewSlots    chan struct{}
	resent       resentVersions // see RequeueUnsentVersions
}

func NewNodeUsecase(
	nodeRepo *pg.NodeRepository,
	navRepo *pg.NavRepository,
	appRepo *pg.AppRepository,
	ragRepo *mq.RAGRepository,
	userRepo *pg.UserRepository,
	kbRepo *pg.KnowledgeBaseRepository,
	llmUsecase *LLMUsecase,
	ragService rag.RAGService,
	logger *log.Logger,
	s3Client *s3.MinioClient,
	modelRepo *pg.ModelRepository,
	authRepo *pg.AuthRepo,
	modelUsecase *ModelUsecase,
	access *ShareAccessUsecase,
) *NodeUsecase {
	return &NodeUsecase{
		access:       access,
		nodeRepo:     nodeRepo,
		navRepo:      navRepo,
		rAGService:   ragService,
		appRepo:      appRepo,
		ragRepo:      ragRepo,
		kbRepo:       kbRepo,
		authRepo:     authRepo,
		userRepo:     userRepo,
		llmUsecase:   llmUsecase,
		modelRepo:    modelRepo,
		logger:       logger.WithModule("usecase.node"),
		s3Client:     s3Client,
		modelUsecase: modelUsecase,
		fallback:     ragFallback{nodeRepo: nodeRepo, kbRepo: kbRepo, rag: ragService, logger: logger.WithModule("usecase.node")},
		viewSlots:    make(chan struct{}, nodeViewSlots),
	}
}

const ragSyncChunkSize = 100

func (u *NodeUsecase) Create(ctx context.Context, req *domain.CreateNodeReq, userId string) (string, error) {
	nodeID, err := u.nodeRepo.Create(ctx, req, userId)
	if err != nil {
		return "", err
	}
	return nodeID, nil
}

func (u *NodeUsecase) GetList(ctx context.Context, req *domain.GetNodeListReq) ([]*domain.NodeListItemResp, error) {
	nodes, err := u.nodeRepo.GetList(ctx, req)
	if err != nil {
		return nil, err
	}
	if len(nodes) == 0 {
		return nodes, nil
	}

	publisherMap, err := u.nodeRepo.GetNodeReleasePublisherMap(ctx, req.KBID)
	if err != nil {
		return nil, err
	}

	for _, node := range nodes {
		if publisherID, exists := publisherMap[node.ID]; exists {
			node.PublisherId = publisherID
		}
	}

	return nodes, nil
}

func (u *NodeUsecase) GetNodeByKBID(ctx context.Context, id, kbId, format string) (*v1.NodeDetailResp, error) {
	node, err := u.nodeRepo.GetByID(ctx, id, kbId)
	if err != nil {
		return nil, err
	}

	nodeRelease, err := u.nodeRepo.GetLatestNodeReleaseWithPublishAccount(ctx, node.ID)
	if err != nil {
		return nil, err
	}
	if nodeRelease != nil {
		node.PublisherId = nodeRelease.PublisherId
		node.PublisherAccount = nodeRelease.PublisherAccount
	}

	node.PV = u.pageViews(ctx, kbId, node.ID)
	// of the stored draft, before any format conversion below
	node.Version = domain.NodeDraftVersion(node.Name, node.Content, node.Meta.ContentType)

	if node.Meta.ContentType == domain.ContentTypeMD {
		return node, nil
	}
	if format != "raw" {
		if !utils.IsLikelyHTML(node.Content) {
			node.Content = u.convertMDToHTML(node.Content)
		}
	}
	return node, nil
}

func (u *NodeUsecase) NodeAction(ctx context.Context, req *domain.NodeActionReq) error {
	switch req.Action {
	case "delete":
		docIDs, err := u.nodeRepo.Delete(ctx, req.KBID, req.IDs)
		if err != nil {
			return err
		}
		nodeVectorContentRequests := make([]*domain.NodeReleaseVectorRequest, 0)
		for _, docID := range docIDs {
			nodeVectorContentRequests = append(nodeVectorContentRequests, &domain.NodeReleaseVectorRequest{
				KBID:   req.KBID,
				DocID:  docID,
				Action: "delete",
			})
		}
		if err := u.ragRepo.AsyncUpdateNodeReleaseVector(ctx, nodeVectorContentRequests); err != nil {
			return u.fallback.deleteDocs(ctx, req.KBID, docIDs, err)
		}
	}
	return nil
}

// Update applies an admin editor update; see NodeRepository.UpdateNodeContent
// for the draft version check (req.BaseVersion).
func (u *NodeUsecase) Update(ctx context.Context, req *domain.UpdateNodeReq, userId string) (*domain.NodeDraftWriteResult, error) {
	if req.NavId != nil {
		nav, err := u.navRepo.GetById(ctx, *req.NavId)
		if err != nil || nav.KbID != req.KBID {
			return nil, errors.New("invalid nav_id")
		}
	}
	return u.nodeRepo.UpdateNodeContent(ctx, req, userId)
}

// shareParents points published nodes at their nearest ancestor the
// visitor may see, so a hidden folder's id (and with it its existence) is
// never returned; "" is the top level.
type shareParents struct {
	parents map[string]domain.ShareNodeParent
	e       *NodeAccessEvaluator
}

func (u *NodeUsecase) loadShareParents(ctx context.Context, kbID string, e *NodeAccessEvaluator) (*shareParents, error) {
	parents, err := u.nodeRepo.GetNodeReleaseParentsByKBID(ctx, kbID)
	if err != nil {
		return nil, err
	}
	return &shareParents{parents: parents, e: e}, nil
}

// visibleParent returns the nearest ancestor of id the visitor may see;
// keep is a folder counted as visible (the one being opened).
func (p *shareParents) visibleParent(id, keep string) string {
	seen := map[string]bool{id: true}
	for cur := p.parents[id].ParentID; cur != "" && !seen[cur]; cur = p.parents[cur].ParentID {
		seen[cur] = true
		n, ok := p.parents[cur]
		if !ok {
			return ""
		}
		if cur == keep || p.e.Access(cur, n.Permissions).Visible {
			return cur
		}
	}
	return ""
}

// reparentShareNodes rewrites the parent of the visible nodes whose parent
// the visitor may not see (keep: a folder counted as visible). The parents
// are only read when such a node exists.
func (u *NodeUsecase) reparentShareNodes(ctx context.Context, kbID string, nodes []*domain.ShareNodeListItemResp, e *NodeAccessEvaluator, keep string) error {
	visible := make(map[string]bool, len(nodes))
	for _, n := range nodes {
		visible[n.ID] = true
	}
	var p *shareParents
	for _, n := range nodes {
		if n.ParentID == "" || n.ParentID == keep || visible[n.ParentID] {
			continue
		}
		if p == nil {
			var err error
			if p, err = u.loadShareParents(ctx, kbID, e); err != nil {
				return err
			}
		}
		n.ParentID = p.visibleParent(n.ID, keep)
	}
	return nil
}

// GetShareNodeDetail returns the published node nodeId of kbID for the
// visitor authId (enterprise-login user, 0 without one), with the children
// of a folder. errCode is set instead when the visitor may not open it: not
// found when it is not a published node of kbID or the visitor may neither
// see nor open it (the same answer as for an id that does not exist),
// permission denied when the visitor sees its title but may not open it
// (closed, empty or unknown visitable included). The visitor's groups and
// grants are read once for the node, its parent and the children. The
// parent returned is the nearest folder the visitor may see: the direct
// parent when it is visible (one row read), otherwise found by walking up
// the release, so a hidden folder's id is never returned.
func (u *NodeUsecase) GetShareNodeDetail(ctx context.Context, kbID, nodeId, format string, authId uint) (*shareV1.ShareNodeDetailResp, *domain.PWResponseErrCode, error) {
	e, err := u.access.Evaluator(ctx, kbID, domain.ShareVisitor{AuthID: authId})
	if err != nil {
		u.logger.Error("check node access failed", log.Error(err), log.String("node_id", nodeId))
		return nil, &domain.ErrCodeInternalError, nil
	}
	// the live permissions first, and the body only for who may open it: the
	// time an answer takes must not tell a hidden document from a missing one
	p, access, err := u.shareNodeAccess(ctx, kbID, nodeId, e)
	if err != nil {
		return nil, nil, err
	}
	if p == nil {
		return nil, &domain.ErrCodeNotFound, nil
	}
	if !access.Visitable {
		if !access.Visible {
			return nil, &domain.ErrCodeNotFound, nil
		}
		return nil, &domain.ErrCodePermissionDenied, nil
	}
	node, err := u.nodeRepo.GetNodeReleaseDetailByKBIDAndID(ctx, kbID, nodeId)
	if err != nil {
		return nil, &domain.ErrCodeNotFound, nil
	}
	if node.ParentID != "" {
		direct, err := u.nodeRepo.GetNodeReleaseParentsByIDs(ctx, kbID, []string{node.ParentID})
		if err != nil {
			return nil, nil, err
		}
		if p, ok := direct[node.ParentID]; !ok || !e.Access(node.ParentID, p.Permissions).Visible {
			p, err := u.loadShareParents(ctx, kbID, e)
			if err != nil {
				return nil, nil, err
			}
			node.ParentID = p.visibleParent(nodeId, "")
		}
	}
	if node.Type == domain.NodeTypeFolder {
		if node.List, err = u.releaseListByParent(ctx, kbID, nodeId, e); err != nil {
			return nil, nil, err
		}
	}
	if err := u.fillShareNodeDetail(ctx, kbID, nodeId, format, node); err != nil {
		return nil, nil, err
	}
	return node, nil, nil
}

// shareNodeAccess returns the published node id of kbID (nil when there is
// none) and what the visitor of evaluator e may do with it.
func (u *NodeUsecase) shareNodeAccess(ctx context.Context, kbID, id string, e *NodeAccessEvaluator) (*domain.ShareNodeParent, domain.NodeAccess, error) {
	nodes, err := u.nodeRepo.GetNodeReleaseParentsByIDs(ctx, kbID, []string{id})
	if err != nil {
		return nil, domain.NodeAccess{}, err
	}
	p, ok := nodes[id]
	if !ok {
		return nil, domain.NodeAccess{}, nil
	}
	return &p, e.Access(id, p.Permissions), nil
}

// fillShareNodeDetail adds the accounts, the page views and, unless format
// is "raw", HTML content to node.
func (u *NodeUsecase) fillShareNodeDetail(ctx context.Context, kbID, nodeId, format string, node *shareV1.ShareNodeDetailResp) error {
	userMap, err := u.userRepo.GetUsersAccountMap(ctx)
	if err != nil {
		return err
	}
	if account, ok := userMap[node.CreatorId]; ok {
		node.CreatorAccount = account
	}
	if account, ok := userMap[node.EditorId]; ok {
		node.EditorAccount = account
	}
	if account, ok := userMap[node.PublisherId]; ok {
		node.PublisherAccount = account
	}

	if domain.GetBaseEditionLimitation(ctx).AllowNodeStats {
		webApp, err := u.appRepo.GetOrCreateAppByKBIDAndType(ctx, kbID, domain.AppTypeWeb)
		if err != nil {
			return err
		}

		if webApp.Settings.StatsSetting.PVEnable {
			node.PV = u.pageViews(ctx, kbID, nodeId)
		}
	}

	if node.Meta.ContentType == domain.ContentTypeMD {
		return nil
	}
	// just for info
	if format != "raw" {
		if !utils.IsLikelyHTML(node.Content) {
			node.Content = u.convertMDToHTML(node.Content)
		}
	}
	return nil
}

const (
	nodeViewsAge  = time.Minute
	nodeViewSlots = 2 // documents counted at the same time in this process
	// nodeViewsLimit: a count is given up after this long
	nodeViewsLimit = 10 * time.Second
)

// nodeViewsWait is how long opening a document waits for its page views (a
// variable for the tests).
var nodeViewsWait = 500 * time.Millisecond

// pageViews returns the page views of a document of kbID. Counting reads
// today's visits of the document, so a popular one is not counted every
// time it is opened: its readers share one count, up to nodeViewsAge old.
// The document opens without the number (0) when it cannot be counted
// within nodeViewsWait; a slow count goes on for the readers to come.
func (u *NodeUsecase) pageViews(ctx context.Context, kbID, nodeID string) int64 {
	views, _ := u.views.getSoon(ctx, nodeViewsWait, nodeViewsLimit, u.viewSlots, kbID+"/"+nodeID, nodeViewsAge, func(ctx context.Context) (int64, error) {
		start := time.Now()
		stats, err := u.nodeRepo.GetNodeStatsByNodeId(ctx, kbID, nodeID)
		// here, not below: once per count, not per reader
		if took := time.Since(start); err != nil {
			u.logger.Error("count page views failed", log.Error(err), log.String("node_id", nodeID), log.Any("took", took.String()))
			return 0, err
		} else if took > nodeViewsWait {
			u.logger.Warn("counting page views is slow, the document was opened without them", log.String("node_id", nodeID), log.Any("took", took.String()))
		}
		return stats.PV, nil
	})
	return views
}

func (u *NodeUsecase) MoveNode(ctx context.Context, req *domain.MoveNodeReq) error {
	_, err := u.MoveNodeACL(ctx, req)
	return err
}

// MoveNodeACL moves like MoveNode and returns the permissions it
// recomputed: ChangedIDs are the documents and folders whose permissions
// changed (none when the parent stayed the same).
func (u *NodeUsecase) MoveNodeACL(ctx context.Context, req *domain.MoveNodeReq) (*domain.NodeACLChange, error) {
	change, err := u.nodeRepo.MoveNodeBetweenACL(ctx, req.ID, req.ParentID, req.PrevID, req.NextID, req.KbID, req.ConfirmWiden)
	if err != nil {
		return nil, err
	}
	u.syncACLChange(ctx, req.KbID, change)
	return change, nil
}

// syncACLChange updates the retrieval index copy of the answerable
// permission of the nodes a committed change recomputed. Answers check the
// live permissions, so only a wider permission waits for it; a failure is
// logged (the periodic reconciliation repairs it).
func (u *NodeUsecase) syncACLChange(ctx context.Context, kbID string, change *domain.NodeACLChange) {
	if change == nil || len(change.ChangedIDs) == 0 {
		return
	}
	if err := u.SyncRetrievalGroups(ctx, kbID, change.ChangedIDs); err != nil {
		u.logger.Error("sync retrieval groups after a permission change failed", log.String("kb_id", kbID), log.Int("nodes", len(change.ChangedIDs)), log.Error(err))
	}
}

func (u *NodeUsecase) SummaryNode(ctx context.Context, req *domain.NodeSummaryReq) error {
	_, err := u.modelUsecase.GetChatModel(ctx)
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return domain.ErrModelNotConfigured
		}
		return err
	}
	// async create node summary
	nodeVectorContentRequests := make([]*domain.NodeReleaseVectorRequest, 0)
	for _, id := range req.IDs {
		nodeVectorContentRequests = append(nodeVectorContentRequests, &domain.NodeReleaseVectorRequest{
			KBID:   req.KBID,
			NodeID: id,
			Action: "summary",
			// 用户手动触发生成摘要时即使内容未变也应重新生成。
			Force: true,
		})
	}
	if err := u.ragRepo.AsyncUpdateNodeReleaseVector(ctx, nodeVectorContentRequests); err != nil {
		return err
	}

	return nil
}

func (u *NodeUsecase) StreamSummaryNode(ctx context.Context, req *domain.NodeSummaryReq, onChunk func(ctx context.Context, dataType, chunk string) error) error {
	model, err := u.modelUsecase.GetChatModel(ctx)
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return domain.ErrModelNotConfigured
		}
		return err
	}
	if len(req.IDs) != 1 {
		return fmt.Errorf("stream summary only supports single node")
	}

	// the node id comes from the request: it must belong to req.KBID
	node, err := u.nodeRepo.GetByID(ctx, req.IDs[0], req.KBID)
	if err != nil {
		return fmt.Errorf("get node failed: %w", err)
	}

	if err := u.llmUsecase.StreamSummaryNode(ctx, req.KBID, model, node.Name, node.Content, onChunk); err != nil {
		return fmt.Errorf("summary node failed: %w", err)
	}
	return nil
}

func (u *NodeUsecase) GetRecommendNodeList(ctx context.Context, req *domain.GetRecommendNodeListReq) ([]*domain.RecommendNodeListResp, error) {
	// get latest kb release
	kbRelease, err := u.kbRepo.GetLatestRelease(ctx, req.KBID)
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, nil
		}
		return nil, err
	}

	var nodes []*domain.RecommendNodeListResp

	// 优先通过 NavIds 搜索，如果 NavIds 为空则使用 NodeIDs
	if len(req.NavIds) > 0 {
		nodes, err = u.nodeRepo.GetRecommendNodeListByNavIDs(ctx, req.KBID, kbRelease.ID, req.NavIds)
		if err != nil {
			return nil, err
		}
	} else if len(req.NodeIDs) > 0 {
		nodes, err = u.nodeRepo.GetRecommendNodeListByIDs(ctx, req.KBID, kbRelease.ID, req.NodeIDs)
		if err != nil {
			return nil, err
		}
	}

	if len(nodes) > 0 {
		// 如果是通过 NodeIDs 查询，按照 req.NodeIDs 的顺序排序
		if len(req.NodeIDs) > 0 && len(req.NavIds) == 0 {
			nodesMap := lo.SliceToMap(nodes, func(item *domain.RecommendNodeListResp) (string, *domain.RecommendNodeListResp) {
				return item.ID, item
			})
			nodes = make([]*domain.RecommendNodeListResp, 0)
			for _, id := range req.NodeIDs {
				if node, ok := nodesMap[id]; ok {
					nodes = append(nodes, node)
				}
			}
		}

		// get folder nodes
		folderNodeIds := lo.Filter(nodes, func(item *domain.RecommendNodeListResp, _ int) bool {
			return item.Type == domain.NodeTypeFolder
		})
		if len(folderNodeIds) > 0 {
			parentIDNodeMap, err := u.nodeRepo.GetRecommendNodeListByParentIDs(ctx, req.KBID, kbRelease.ID, lo.Map(folderNodeIds, func(item *domain.RecommendNodeListResp, _ int) string {
				return item.ID
			}))
			if err != nil {
				return nil, err
			}
			for _, node := range nodes {
				if parentNodes, ok := parentIDNodeMap[node.ID]; ok {
					node.RecommendNodes = parentNodes
				}
			}
		}
		return nodes, nil
	}
	return nil, nil
}

func (u *NodeUsecase) BatchMoveNode(ctx context.Context, req *domain.BatchMoveReq) error {
	change, err := u.nodeRepo.BatchMove(ctx, req)
	if err != nil {
		return err
	}
	u.syncACLChange(ctx, req.KBID, change)
	return nil
}

func (u *NodeUsecase) MoveNodeNav(ctx context.Context, req *v1.NodeMoveNavReq) error {
	nav, err := u.navRepo.GetById(ctx, req.NavID)
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return fmt.Errorf("nav not found: %w", err)
		}
		return err
	}
	if nav.KbID != req.KbID {
		return fmt.Errorf("nav does not belong to kb %s", req.KbID)
	}
	change, err := u.nodeRepo.MoveNodeNav(ctx, req.KbID, req.NavID, req.IDs, req.ConfirmWiden)
	if err != nil {
		return err
	}
	u.syncACLChange(ctx, req.KbID, change)
	return nil
}

func (u *NodeUsecase) convertMDToHTML(mdStr string) string { return markdownToSafeHTML(mdStr) }

// markdownToSafeHTML renders Markdown as sanitized HTML, the way published
// documents saved as Markdown in a rich-text document are shown.
func markdownToSafeHTML(mdStr string) string {
	extensions := parser.CommonExtensions & ^parser.Autolink & ^parser.MathJax
	p := parser.NewWithExtensions(extensions)
	doc := p.Parse([]byte(mdStr))

	// create HTML renderer with extensions
	htmlFlags := html.CommonFlags | html.HrefTargetBlank
	opts := html.RendererOptions{Flags: htmlFlags}
	renderer := html.NewRenderer(opts)

	maybeUnsafeHTML := markdown.Render(doc, renderer)
	html := bluemonday.UGCPolicy().SanitizeBytes(maybeUnsafeHTML)
	return string(html)
}

// GetShareNodeList returns the published catalog for a signed-in visitor
// (authId: enterprise-login user, 0 without one): nodes the visitor may see,
// with the summary cleared where the visitor may not open the node.
func (u *NodeUsecase) GetShareNodeList(ctx context.Context, kbId string, authId uint) ([]*shareV1.NodeListGroupNavResp, error) {
	e, err := u.access.Evaluator(ctx, kbId, domain.ShareVisitor{AuthID: authId})
	if err != nil {
		return nil, err
	}
	return u.shareNodeList(ctx, kbId, e)
}

// shareNodeList: GetShareNodeList for the visitor of evaluator e.
func (u *NodeUsecase) shareNodeList(ctx context.Context, kbId string, e *NodeAccessEvaluator) ([]*shareV1.NodeListGroupNavResp, error) {
	nodes, err := u.nodeRepo.GetNodeReleaseListByKBID(ctx, kbId)
	if err != nil {
		return nil, err
	}

	navs, err := u.navRepo.GetReleaseList(ctx, kbId)
	if err != nil {
		return nil, err
	}

	result := make([]*shareV1.NodeListGroupNavResp, 0, len(navs))
	navIndexMap := make(map[string]int, len(navs))
	for _, nav := range navs {
		navIndexMap[nav.ID] = len(result)
		result = append(result, &shareV1.NodeListGroupNavResp{
			NavID:    nav.ID,
			NavName:  nav.Name,
			Position: nav.Position,
			List:     []domain.ShareNodeListItemResp{},
		})
	}

	visible := visibleShareNodes(nodes, e)
	if err := u.reparentShareNodes(ctx, kbId, visible, e, ""); err != nil {
		return nil, err
	}
	for _, node := range visible {
		if idx, ok := navIndexMap[node.NavId]; ok {
			result[idx].List = append(result[idx].List, *node)
			result[idx].Count++
		}
	}

	return result, nil
}

// visibleShareNodes keeps the nodes the visitor may see and clears the
// summary of those it may not open.
func visibleShareNodes(nodes []*domain.ShareNodeListItemResp, e *NodeAccessEvaluator) []*domain.ShareNodeListItemResp {
	out := make([]*domain.ShareNodeListItemResp, 0, len(nodes))
	for _, node := range nodes {
		access := e.Access(node.ID, node.Permissions)
		if !access.Visible {
			continue
		}
		if !access.Visitable {
			node.Meta.Summary = ""
		}
		out = append(out, node)
	}
	return out
}

// releaseListByParent returns the published nodes below folder parentID
// the visitor of evaluator e may see, as a tree.
func (u *NodeUsecase) releaseListByParent(ctx context.Context, kbID, parentID string, e *NodeAccessEvaluator) ([]*domain.ShareNodeDetailItem, error) {
	// 一次性查询所有节点
	allNodes, err := u.nodeRepo.GetNodeReleaseListByKBID(ctx, kbID)
	if err != nil {
		return nil, err
	}

	// 先过滤权限
	visibleNodes := visibleShareNodes(allNodes, e)
	// a visible node below a hidden folder hangs under its nearest visible
	// ancestor (the opened folder counts as visible: it may be one opened
	// by its link)
	if err := u.reparentShareNodes(ctx, kbID, visibleNodes, e, parentID); err != nil {
		return nil, err
	}

	// 构建父子关系映射
	childrenMap := make(map[string][]*domain.ShareNodeListItemResp)
	for _, node := range visibleNodes {
		childrenMap[node.ParentID] = append(childrenMap[node.ParentID], node)
	}

	// 构建树结构
	result := u.buildNodeTree(parentID, childrenMap, map[string]struct{}{})

	return result, nil
}

// buildNodeTree 递归构建节点树结构
// visited holds the nodes already placed in the tree, so a parent_id loop in
// existing data cannot recurse forever.
func (u *NodeUsecase) buildNodeTree(parentID string, childrenMap map[string][]*domain.ShareNodeListItemResp, visited map[string]struct{}) []*domain.ShareNodeDetailItem {
	children := childrenMap[parentID]
	result := make([]*domain.ShareNodeDetailItem, 0, len(children))

	for _, child := range children {
		if _, ok := visited[child.ID]; ok {
			continue
		}
		visited[child.ID] = struct{}{}
		node := &domain.ShareNodeDetailItem{
			ID:        child.ID,
			Name:      child.Name,
			Type:      child.Type,
			ParentID:  child.ParentID,
			Position:  child.Position,
			Meta:      child.Meta,
			Emoji:     child.Emoji,
			UpdatedAt: child.UpdatedAt,
			Children:  make([]*domain.ShareNodeDetailItem, 0),
		}

		// 如果是文件夹，递归构建其子节点
		if child.Type == domain.NodeTypeFolder {
			childNodes := u.buildNodeTree(child.ID, childrenMap, visited)
			if len(childNodes) > 0 {
				node.Children = append(node.Children, childNodes...)
			}
		}

		result = append(result, node)
	}

	return result
}

func (u *NodeUsecase) GetNodeIdsByAuthId(ctx context.Context, authId uint, PermName consts.NodePermName) ([]string, error) {
	authGroups, err := u.authRepo.GetAuthGroupWithParentsByAuthId(ctx, authId)
	if err != nil {
		return nil, err
	}

	authGroupIds := lo.Map(authGroups, func(v domain.AuthGroup, i int) uint {
		return v.ID
	})

	nodeGroupIds := make([]string, 0)
	if len(authGroupIds) != 0 {
		nodeGroups, err := u.nodeRepo.GetNodeGroupsByGroupIdsPerm(ctx, authGroupIds, PermName)
		if err != nil {
			return nil, err
		}

		nodeGroupIds = lo.Map(nodeGroups, func(v domain.NodeAuthGroup, i int) string {
			return v.NodeID
		})
	}

	return nodeGroupIds, nil
}
func (u *NodeUsecase) GetNodePermissionsByID(ctx context.Context, id, kbID string) (*v1.NodePermissionResp, error) {
	node, err := u.nodeRepo.GetByID(ctx, id, kbID)
	if err != nil {
		return nil, err
	}
	resp := &v1.NodePermissionResp{
		ID:               node.ID,
		Name:             node.Name,
		ParentID:         node.ParentID,
		Permissions:      node.Permissions,
		AnswerableGroups: make([]domain.NodeGroupDetail, 0),
		VisitableGroups:  make([]domain.NodeGroupDetail, 0),
		VisibleGroups:    make([]domain.NodeGroupDetail, 0),
	}
	state, err := u.nodeRepo.GetNodeACLState(ctx, kbID, node.ID)
	if err != nil {
		return nil, err
	}
	resp.Inherit = state.Inherit
	if state.Inherit && state.FromID != "" {
		resp.InheritFrom = &v1.NodePermissionSource{ID: state.FromID, Name: state.FromName}
	}

	nodeGroupList, err := u.nodeRepo.GetNodeGroupByNodeId(ctx, node.ID)
	if err != nil {
		return nil, err
	}

	for i, nodeGroup := range nodeGroupList {
		switch nodeGroup.Perm {
		case consts.NodePermNameAnswerable:
			resp.AnswerableGroups = append(resp.AnswerableGroups, nodeGroupList[i])
		case consts.NodePermNameVisitable:
			resp.VisitableGroups = append(resp.VisitableGroups, nodeGroupList[i])
		case consts.NodePermNameVisible:
			resp.VisibleGroups = append(resp.VisibleGroups, nodeGroupList[i])
		}
	}

	return resp, err
}

// NodePermissionsEdit sets the permissions of documents and folders of
// req.KbId: the levels and the groups in one transaction, together with the
// documents and folders below that inherit. Unknown levels are refused; a
// partial level without groups lets nobody in. An edit letting more people
// in is refused with *domain.NodeACLWidenError unless req.ConfirmWiden is
// the token of that widening.
func (u *NodeUsecase) NodePermissionsEdit(ctx context.Context, req v1.NodePermissionEditReq) (*domain.NodeACLChange, error) {
	edit := pg.NodeACLEdit{KBID: req.KbId, IDs: req.IDs, Inherit: req.Inherit, ApplyToChildren: req.ApplyToChildren, ConfirmWiden: req.ConfirmWiden}
	if !req.Inherit {
		if req.Permissions == nil {
			return nil, domain.ErrInvalidNodePermission
		}
		for _, level := range []consts.NodeAccessPerm{req.Permissions.Visible, req.Permissions.Visitable, req.Permissions.Answerable} {
			if !slices.Contains([]consts.NodeAccessPerm{consts.NodeAccessPermOpen, consts.NodeAccessPermPartial, consts.NodeAccessPermClosed}, level) {
				return nil, domain.ErrInvalidNodePermission
			}
		}
		groups := func(g *[]int) []int {
			if g == nil {
				return nil
			}
			return *g
		}
		edit.ACL = domain.NodeACL{Permissions: *req.Permissions, Groups: map[consts.NodePermName][]int{
			consts.NodePermNameVisible:    groups(req.VisibleGroups),
			consts.NodePermNameVisitable:  groups(req.VisitableGroups),
			consts.NodePermNameAnswerable: groups(req.AnswerableGroups),
		}}
	}
	change, err := u.nodeRepo.EditNodeACL(ctx, edit)
	if err != nil {
		return nil, err
	}
	u.syncACLChange(ctx, req.KbId, change)
	return change, nil
}

// SyncRetrievalGroups updates the copy of the answerable permission in the
// retrieval index for the published documents among nodeIDs of kbID, after
// their permissions or grants changed. Answers check the live permissions,
// so a narrower permission is in effect at once; a wider one needs this
// update (sent through the message queue, written directly when sending
// fails).
func (u *NodeUsecase) SyncRetrievalGroups(ctx context.Context, kbID string, nodeIDs []string) error {
	for _, chunk := range lo.Chunk(lo.Uniq(nodeIDs), ragSyncChunkSize) {
		if err := u.syncRetrievalGroups(ctx, kbID, chunk); err != nil {
			return err
		}
	}
	return nil
}

func (u *NodeUsecase) syncRetrievalGroups(ctx context.Context, kbID string, nodeIDs []string) error {
	nodeReleases, err := u.nodeRepo.GetLatestNodeReleaseByNodeIDs(ctx, kbID, nodeIDs)
	if err != nil {
		return fmt.Errorf("get latest node release failed: %w", err)
	}

	if len(nodeReleases) > 0 {
		nodeVectorContentRequests := make([]*domain.NodeReleaseVectorRequest, 0, len(nodeReleases))
		for _, nodeRelease := range nodeReleases {
			if nodeRelease.DocID == "" {
				continue
			}
			nodeVectorContentRequests = append(nodeVectorContentRequests, &domain.NodeReleaseVectorRequest{
				KBID:   kbID,
				NodeID: nodeRelease.NodeID,
				DocID:  nodeRelease.DocID,
				Action: "update_group_ids",
			})
		}

		if len(nodeVectorContentRequests) != 0 {
			if err := u.ragRepo.AsyncUpdateNodeReleaseVector(ctx, nodeVectorContentRequests); err != nil {
				return u.fallback.syncGroups(ctx, kbID, nodeReleases, err)
			}
		}
	}

	return nil
}

func (u *NodeUsecase) SyncRagNodeStatus(ctx context.Context) error {
	kbs, err := u.kbRepo.GetKnowledgeBaseList(ctx)
	if err != nil {
		return err
	}
	for _, kb := range kbs {
		docIds, err := u.nodeRepo.GetNodeIdsWithoutStatusByKbId(ctx, kb.ID)
		if err != nil {
			u.logger.Error("get node ids without status failed",
				log.String("kb_id", kb.ID),
				log.Error(err))
			continue
		}
		if len(docIds) == 0 {
			continue
		}

		chunks := lo.Chunk(docIds, ragSyncChunkSize)
		for _, chunk := range chunks {
			docs, err := u.rAGService.ListDocuments(ctx, kb.DatasetID, chunk)
			if err != nil {
				u.logger.Error("list documents from RAG failed",
					log.String("kb_id", kb.ID),
					log.String("dataset_id", kb.DatasetID),
					log.Error(err))
				continue
			}

			if len(docs) == 0 {
				continue
			}

			docToNodeMap, err := u.nodeRepo.GetNodeIdsByDocIds(ctx, chunk)
			if err != nil {
				u.logger.Error("get node ids by doc ids failed",
					log.String("kb_id", kb.ID),
					log.Error(err))
				continue
			}

			type StatusInfo struct {
				status  string
				message string
			}
			statusGroups := make(map[StatusInfo][]string) // status+message -> []nodeIDs

			for _, doc := range docs {
				nodeID, exists := docToNodeMap[doc.ID]
				if !exists {
					u.logger.Warn("doc_id not found in node_releases",
						log.String("doc_id", doc.ID))
					continue
				}

				statusKey := StatusInfo{
					status:  doc.Status,
					message: doc.ProgressMsg,
				}
				statusGroups[statusKey] = append(statusGroups[statusKey], nodeID)
			}

			for statusInfo, nodeIDs := range statusGroups {
				updateMap := map[string]interface{}{
					"rag_info": domain.RagInfo{
						Status:  consts.NodeRagInfoStatus(statusInfo.status),
						Message: statusInfo.message,
					},
				}

				if err := u.nodeRepo.UpdateNodesByKbID(ctx, nodeIDs, kb.ID, updateMap); err != nil {
					u.logger.Error("batch update node rag status failed",
						log.String("kb_id", kb.ID),
						log.Int("node_count", len(nodeIDs)),
						log.String("status", statusInfo.status),
						log.Error(err))
					continue
				}

				u.logger.Debug("batch updated node rag status",
					log.String("kb_id", kb.ID),
					log.Int("node_count", len(nodeIDs)),
					log.String("status", statusInfo.status))
			}
		}
	}

	return nil
}

func (u *NodeUsecase) NodeRestudy(ctx context.Context, req *v1.NodeRestudyReq) error {
	nodeReleases, err := u.nodeRepo.GetLatestNodeReleaseByNodeIDs(ctx, req.KbId, req.NodeIds)
	if err != nil {
		u.logger.Error("get latest node release failed", log.Error(err))
		return fmt.Errorf("get latest node release failed")
	}

	if len(nodeReleases) == 0 {
		return fmt.Errorf("文档未首次发布，无法重新学习")
	}

	for _, nodeRelease := range nodeReleases {
		if nodeRelease.DocID == "" {
			continue
		}
		if err := u.ragRepo.AsyncUpdateNodeReleaseVector(ctx, []*domain.NodeReleaseVectorRequest{
			{
				KBID:          nodeRelease.KBID,
				NodeReleaseID: nodeRelease.ID,
				Action:        "upsert",
				// 重新学习必须绕过幂等检查，否则会被上一次成功记录直接跳过。
				Force: true,
			},
		}); err != nil {
			u.logger.Error("async update node release vector failed",
				log.String("node_release_id", nodeRelease.ID),
				log.Error(err))
			continue
		}
	}

	return nil
}

func (u *NodeUsecase) GetNodeStats(ctx context.Context, kbId string) (*v1.NodeStatsResp, error) {
	resp, err := u.nodeRepo.GetNodeStats(ctx, kbId)
	if err != nil {
		return nil, err
	}

	navs, err := u.navRepo.GetList(ctx, kbId)
	if err != nil {
		return nil, err
	}

	navsReleased, err := u.navRepo.GetReleaseList(ctx, kbId)
	if err != nil {
		return nil, err
	}

	navsReleasedMap := make(map[string]*navV1.NavListResp, len(navsReleased))
	for _, nr := range navsReleased {
		navsReleasedMap[nr.ID] = &nr
	}

	for _, nav := range navs {
		navsRelease, found := navsReleasedMap[nav.ID]
		if !found || navsRelease.Position != nav.Position || navsRelease.Name != nav.Name {
			resp.UnreleasedNavCount++
		}
	}
	return resp, nil
}

func (u *NodeUsecase) GetNodeListGroupByNav(ctx context.Context, req v1.NodeListGroupNavReq) ([]*v1.NodeListGroupNavResp, error) {
	nodes, err := u.nodeRepo.GetNodeListByStatus(ctx, req.KbId, req.Status, req.Search)
	if err != nil {
		return nil, err
	}

	navs, err := u.navRepo.GetListByIds(ctx, req.KbId, req.NavIds)
	if err != nil {
		return nil, err
	}

	navsReleased, err := u.navRepo.GetReleaseList(ctx, req.KbId)
	if err != nil {
		return nil, err
	}

	navsReleasedMap := make(map[string]*navV1.NavListResp, len(navsReleased))
	for _, nr := range navsReleased {
		navsReleasedMap[nr.ID] = &nr
	}

	// 按 position 顺序预建分组，用 map 做 O(1) 索引
	result := make([]*v1.NodeListGroupNavResp, 0, len(navs))
	navIndexMap := make(map[string]int, len(navs))
	for _, nav := range navs {
		release, found := navsReleasedMap[nav.ID]
		navIndexMap[nav.ID] = len(result)
		result = append(result, &v1.NodeListGroupNavResp{
			NavID:      nav.ID,
			NavName:    nav.Name,
			Position:   nav.Position,
			IsReleased: found && release.Position == nav.Position && release.Name == nav.Name,
			InRelease:  found,
			List:       []domain.NodeListItemResp{},
		})
	}

	for _, node := range nodes {
		if idx, ok := navIndexMap[node.NavId]; ok {
			result[idx].List = append(result[idx].List, *node)
			result[idx].Count++
		}
	}

	// 搜索时过滤掉空分组
	if req.Search != "" {
		filtered := make([]*v1.NodeListGroupNavResp, 0, len(result))
		for _, group := range result {
			if group.Count > 0 {
				filtered = append(filtered, group)
			}
		}
		return filtered, nil
	}

	return result, nil
}

// RequeueUnfinishedVectors re-enqueues the newest release of every
// document that is not searchable yet: never indexed, still pending or
// running in the retrieval store, or missing from it (e.g. after the
// embedding model changed). It exists because the message queue may lose
// its queue on restart (NATS on emptyDir). Failed documents are left for
// the user to re-learn. Returns how many releases were enqueued.
func (u *NodeUsecase) RequeueUnfinishedVectors(ctx context.Context) (int, error) {
	kbs, err := u.kbRepo.GetKnowledgeBaseList(ctx)
	if err != nil {
		return 0, fmt.Errorf("list knowledge bases: %w", err)
	}
	requestID := "requeue-" + uuid.NewString()
	total := 0
	for _, kb := range kbs {
		for after := ""; ; {
			releases, next, err := u.nodeRepo.ListLatestDocumentReleases(ctx, kb.ID, after, ragSyncChunkSize)
			if err != nil {
				return total, fmt.Errorf("list latest releases: %w", err)
			}
			docIDs := make([]string, 0, len(releases))
			for _, r := range releases {
				if r.DocID != "" {
					docIDs = append(docIDs, r.DocID)
				}
			}
			status := map[string]string{}
			if len(docIDs) > 0 {
				docs, err := u.rAGService.ListDocuments(ctx, kb.DatasetID, docIDs)
				if err != nil {
					return total, fmt.Errorf("list rag documents: %w", err)
				}
				for _, d := range docs {
					status[d.ID] = d.Status
				}
			}
			var reqs []*domain.NodeReleaseVectorRequest
			seen := map[string]bool{}
			for _, r := range releases {
				if seen[r.NodeID] {
					continue // two releases with the same timestamp
				}
				seen[r.NodeID] = true
				req := &domain.NodeReleaseVectorRequest{KBID: kb.ID, NodeID: r.NodeID, NodeReleaseID: r.ID, Action: "upsert", RequestID: requestID}
				switch st, ok := status[r.DocID]; {
				case r.DocID == "":
					// never indexed: the normal idempotency check applies
				case !ok, st == string(consts.NodeRagStatusPending), st == string(consts.NodeRagStatusRunning):
					// recorded as indexed, but the store does not have it
					req.Force = true
				default:
					continue
				}
				reqs = append(reqs, req)
			}
			if len(reqs) > 0 {
				if err := u.ragRepo.AsyncUpdateNodeReleaseVector(ctx, reqs); err != nil {
					return total, fmt.Errorf("enqueue vector requests: %w", err)
				}
				total += len(reqs)
			}
			if next == "" {
				break
			}
			after = next
			// a short pause keeps this start-up scan from competing with
			// interactive queries on the shared database
			select {
			case <-ctx.Done():
				return total, ctx.Err()
			case <-time.After(requeuePagePause):
			}
		}
	}
	return total, nil
}

const requeuePagePause = 50 * time.Millisecond
