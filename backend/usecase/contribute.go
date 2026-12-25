package usecase

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
	"gorm.io/gorm"

	v1 "github.com/chaitin/panda-wiki/api/contribute/v1"
	shareV1 "github.com/chaitin/panda-wiki/api/share/v1"
	"github.com/chaitin/panda-wiki/consts"
	"github.com/chaitin/panda-wiki/domain"
	"github.com/chaitin/panda-wiki/log"
	"github.com/chaitin/panda-wiki/pkg/ratelimit"
	"github.com/chaitin/panda-wiki/repo/pg"
	"github.com/chaitin/panda-wiki/utils"
)

// ContributeUsecase takes contributions from readers and applies their
// review (see domain/contribute_review.go). Submitting checks the reader's
// access and the body; an approval only writes a draft.
type ContributeUsecase struct {
	repo     *pg.ContributeRepo
	nodeRepo *pg.NodeRepository
	nodes    *NodeUsecase
	access   *ShareAccessUsecase
	logger   *log.Logger
}

func NewContributeUsecase(repo *pg.ContributeRepo, nodeRepo *pg.NodeRepository, nodes *NodeUsecase, access *ShareAccessUsecase, logger *log.Logger) *ContributeUsecase {
	return &ContributeUsecase{repo: repo, nodeRepo: nodeRepo, nodes: nodes, access: access, logger: logger.WithModule("usecase.contribute")}
}

// ContributeRefusal is a refusal shown to the submitter or the reviewer as
// it is (in Chinese).
type ContributeRefusal struct{ Msg string }

func (e *ContributeRefusal) Error() string { return e.Msg }

// contributeRefusal turns the refusal of a shared check (checkTitle,
// checkBodySize) into one of a contribution.
func contributeRefusal(err error) error {
	var refused *MCPToolError
	if errors.As(err, &refused) {
		return &ContributeRefusal{Msg: refused.Msg}
	}
	return err
}

// ContributeSubmitterKey is who a submission counts for: the person behind
// an enterprise login, otherwise the address.
func ContributeSubmitterKey(authID uint, remoteIP string) string {
	if authID != 0 {
		return fmt.Sprintf("auth:%d", authID)
	}
	return ratelimit.ClientKey(remoteIP)
}

// Submit checks a contribution of a visitor of kbID (authID: enterprise
// login, 0 without one) and stores it for review. The caller has checked
// the switch, the rate limit and the captcha. Errors: *ContributeRefusal,
// domain.ErrContributeNodeNotFound, domain.ErrPermissionDenied,
// domain.ErrContributeBaseInvalid, domain.ErrContributeParentInvalid and
// the limits of ContributeRepo.Create.
func (u *ContributeUsecase) Submit(ctx context.Context, kbID string, authID uint, remoteIP string, req *shareV1.SubmitContributeReq) (string, error) {
	if err := checkBodySize(req.Content); err != nil {
		return "", contributeRefusal(err)
	}
	reason := strings.TrimSpace(req.Reason)
	switch {
	case strings.TrimSpace(req.Content) == "":
		return "", &ContributeRefusal{Msg: "正文不能为空"}
	case reason == "":
		return "", &ContributeRefusal{Msg: "请填写更新说明"}
	case !utf8.ValidString(req.Name + req.Emoji + reason):
		return "", &ContributeRefusal{Msg: "内容不是有效的 UTF-8 文本"}
	}
	id, err := uuid.NewV7()
	if err != nil {
		return "", err
	}
	now := time.Now()
	c := &domain.Contribute{
		Id: id.String(), KBId: kbID, Status: consts.ContributeStatusPending, Type: req.Type, Content: req.Content,
		Meta: domain.NodeMeta{ContentType: req.ContentType}, Reason: reason, CreatedAt: now, UpdatedAt: now,
	}
	if authID != 0 {
		v := int64(authID)
		c.AuthId = &v
	} else {
		// the address is only kept where nothing else tells who it was
		c.RemoteIP = remoteIP
	}
	rv := &domain.ContributeReview{ContributeID: c.Id, KBID: kbID, Submitter: ContributeSubmitterKey(authID, remoteIP), CreatedAt: now}

	base := ""
	visitor := domain.ShareVisitor{AuthID: authID}
	if req.Type == consts.ContributeTypeEdit {
		base, err = u.fillEdit(ctx, visitor, req, c, rv)
	} else {
		err = u.fillNew(ctx, visitor, req, c, rv)
	}
	if err != nil {
		return "", err
	}
	if err := checkContributeBody(req.ContentType == domain.ContentTypeMD, base, req.Content); err != nil {
		return "", err
	}
	if err := u.repo.Create(ctx, c, rv); err != nil {
		return "", err
	}
	return c.Id, nil
}

// checkContributeBody refuses a body that no page may show, the same as every
// body written from outside the console (CheckMCPContent); base is the
// original, "" for a new document. It also refuses more than the pages can
// show in a reasonable time (checkContributeLimits). What else a contribution may not add
// (pictures, embedded pages, flowcharts... the original does not have) depends
// on how the editor reads the body, so it is checked with the editor itself:
// for the visitor before submitting, and in the page of the reviewer, who
// cannot approve otherwise (web/packages/ui/src/contributeCheck).
func checkContributeBody(markdown bool, base, body string) error {
	if !markdown && !utils.IsLikelyHTML(body) {
		// the pages would turn it into HTML as if it were Markdown
		return &ContributeRefusal{Msg: "正文不是编辑器生成的格式，请刷新页面后重试"}
	}
	if err := checkContributeLimits(markdown, base, body); err != nil {
		return err
	}
	findings := CheckMCPContent(markdown, base, body)
	if len(findings) == 0 {
		return nil
	}
	const show = 5
	more := ""
	if len(findings) > show {
		more = fmt.Sprintf("；另有 %d 处", len(findings)-show)
		findings = findings[:show]
	}
	list := make([]string, len(findings))
	for i, f := range findings {
		list[i] = f.String()
	}
	return &ContributeRefusal{Msg: "正文含有不允许的内容：" + strings.Join(list, "；") + more}
}

// fillEdit checks that the visitor may read the document to change, exactly
// as its page does, and sets what the change is based on. It returns the
// body the visitor was shown.
func (u *ContributeUsecase) fillEdit(ctx context.Context, visitor domain.ShareVisitor, req *shareV1.SubmitContributeReq, c *domain.Contribute, rv *domain.ContributeReview) (string, error) {
	published, err := u.nodeRepo.GetNodeReleaseParentsByIDs(ctx, c.KBId, []string{req.NodeID})
	if err != nil {
		return "", err
	}
	access, err := u.access.CheckNodes(ctx, c.KBId, visitor, []string{req.NodeID})
	if err != nil {
		return "", err
	}
	a := access[req.NodeID]
	if _, ok := published[req.NodeID]; !ok || !a.Visible && !a.Visitable {
		return "", domain.ErrContributeNodeNotFound
	}
	if !a.Visitable {
		return "", domain.ErrPermissionDenied
	}
	briefs, err := u.nodeRepo.GetNodeBriefs(ctx, c.KBId, []string{req.NodeID})
	if err != nil {
		return "", err
	}
	if b := briefs[req.NodeID]; b == nil || b.Type != domain.NodeTypeDocument {
		return "", &ContributeRefusal{Msg: "只能修改文档，不能修改文件夹"}
	}
	rel, err := u.nodeRepo.GetNodeRelease(ctx, c.KBId, req.NodeID, req.BaseReleaseID)
	if errors.Is(err, domain.ErrNodeReleaseNotFound) {
		return "", domain.ErrContributeBaseInvalid
	}
	if err != nil {
		return "", err
	}
	if (rel.Meta.ContentType == domain.ContentTypeMD) != (req.ContentType == domain.ContentTypeMD) {
		return "", &ContributeRefusal{Msg: "正文格式和原文不同，不能提交"}
	}
	shown := u.shownContent(rel.Content, rel.Meta.ContentType)
	if req.Content == shown || req.Content == rel.Content {
		return "", &ContributeRefusal{Msg: "内容没有修改"}
	}
	// the version is computed here from the stored release, never taken from
	// the request; the title and icon are the document's
	c.NodeId, c.Name, c.Meta.Emoji = req.NodeID, rel.Name, rel.Meta.Emoji
	rv.NodeID, rv.BaseReleaseID = req.NodeID, rel.ID
	rv.BaseVersion = domain.NodeDraftVersion(rel.Name, rel.Content, rel.Meta.ContentType)
	return shown, nil
}

// fillNew checks the title and that the visitor can see the target folder.
func (u *ContributeUsecase) fillNew(ctx context.Context, visitor domain.ShareVisitor, req *shareV1.SubmitContributeReq, c *domain.Contribute, rv *domain.ContributeReview) error {
	name, err := checkTitle(req.Name)
	if err != nil {
		return contributeRefusal(err)
	}
	c.Name, c.Meta.Emoji = name, req.Emoji
	if req.ParentID == "" {
		return nil
	}
	published, err := u.nodeRepo.GetNodeReleaseParentsByIDs(ctx, c.KBId, []string{req.ParentID})
	if err != nil {
		return err
	}
	access, err := u.access.CheckNodes(ctx, c.KBId, visitor, []string{req.ParentID})
	if err != nil {
		return err
	}
	briefs, err := u.nodeRepo.GetNodeBriefs(ctx, c.KBId, []string{req.ParentID})
	if err != nil {
		return err
	}
	// one answer for every reason, see domain.ErrContributeParentInvalid
	_, ok := published[req.ParentID]
	if b := briefs[req.ParentID]; !ok || !access[req.ParentID].Visible || b == nil || b.Type != domain.NodeTypeFolder {
		return domain.ErrContributeParentInvalid
	}
	rv.ParentID = req.ParentID
	return nil
}

// shownContent is a stored body as the pages show it: Markdown stored
// before content types were is turned into HTML.
func (u *ContributeUsecase) shownContent(content, contentType string) string {
	if contentType == domain.ContentTypeMD || utils.IsLikelyHTML(content) {
		return content
	}
	return u.nodes.convertMDToHTML(content)
}

// List returns a page of the contributions of a knowledge base, newest
// first.
func (u *ContributeUsecase) List(ctx context.Context, req *v1.ContributeListReq) (*v1.ContributeListResp, error) {
	rows, total, err := u.repo.List(ctx, domain.ContributeFilter{
		KBID: req.KbID, Status: req.Status, NodeName: strings.TrimSpace(req.NodeName), AuthName: strings.TrimSpace(req.AuthName),
		Offset: req.Offset(), Limit: req.Limit(),
	})
	if err != nil {
		return nil, err
	}
	list := make([]*v1.ContributeItem, 0, len(rows))
	for _, r := range rows {
		list = append(list, contributeItem(r))
	}
	return &v1.ContributeListResp{List: list, Total: total}, nil
}

func contributeItem(r *domain.ContributeRow) *v1.ContributeItem {
	submitter := v1.ContributeSubmitterAnonymous
	if r.AuthID != nil {
		submitter = v1.ContributeSubmitterLeft
		if r.AuthFound {
			submitter = v1.ContributeSubmitterMember
		}
	}
	return &v1.ContributeItem{
		ID: r.ID, Type: r.Type, Status: r.Status, ContributeName: r.Name,
		NodeID: r.NodeID, NodeName: r.NodeName, NodeDeleted: r.NodeID != "" && !r.NodeFound,
		Meta: v1.ContributeMeta{Emoji: r.Emoji, ContentType: r.ContentType}, Reason: r.Reason,
		Submitter: submitter, AuthName: r.AuthName,
		AuditAccount: r.AuditAccount, AuditReason: r.AuditReason, AuditTime: r.AuditTime, CreatedAt: r.CreatedAt,
	}
}

// contributeVersion is the version of what was submitted.
func contributeVersion(c *domain.ContributeDetailRow) string {
	return domain.NodeDraftVersion(c.Name, c.Content, c.ContentType)
}

// Detail returns a contribution with its body and, for a change, the
// document as it is now and as it was when the change was written.
func (u *ContributeUsecase) Detail(ctx context.Context, kbID, id string) (*v1.ContributeDetailResp, error) {
	c, err := u.repo.Get(ctx, kbID, id)
	if err != nil {
		return nil, err
	}
	resp := &v1.ContributeDetailResp{ContributeItem: *contributeItem(&c.ContributeRow), Content: c.Content, ContentVersion: contributeVersion(c)}
	if c.Type != consts.ContributeTypeEdit {
		if c.ParentID == "" {
			return resp, nil
		}
		parents, err := u.nodeRepo.GetNodeBriefs(ctx, kbID, []string{c.ParentID})
		if err != nil {
			return nil, err
		}
		resp.Parent = &v1.ContributeParent{ID: c.ParentID, Deleted: true}
		if p := parents[c.ParentID]; p != nil && p.Type == domain.NodeTypeFolder {
			resp.Parent.Name, resp.Parent.NavID, resp.Parent.Deleted = p.Name, p.NavID, false
		}
		return resp, nil
	}
	node, err := u.nodeRepo.GetByID(ctx, c.NodeID, kbID)
	if errors.Is(err, gorm.ErrRecordNotFound) {
		resp.NodeDeleted = true
		return resp, nil
	}
	if err != nil {
		return nil, err
	}
	resp.OriginalNode = &v1.ContributeOriginalNode{
		ID: node.ID, Name: node.Name, Content: u.shownContent(node.Content, node.Meta.ContentType),
		Meta:    v1.ContributeMeta{Emoji: node.Meta.Emoji, ContentType: node.Meta.ContentType},
		Version: domain.NodeDraftVersion(node.Name, node.Content, node.Meta.ContentType),
	}
	resp.Conflict = c.Status == consts.ContributeStatusPending && node.Content != c.Content &&
		domain.ContributeOutdated(c.BaseVersion, c.Name, node.Content, node.Meta.ContentType)
	rel, err := u.nodeRepo.GetNodeRelease(ctx, kbID, c.NodeID, c.BaseReleaseID)
	if err != nil && !errors.Is(err, domain.ErrNodeReleaseNotFound) {
		return nil, err
	}
	if rel != nil {
		base := u.shownContent(rel.Content, rel.Meta.ContentType)
		resp.BaseContent = &base
	}
	return resp, nil
}

// NodeExists tells whether document nodeID is (still) in kbID.
func (u *ContributeUsecase) NodeExists(ctx context.Context, kbID, nodeID string) (bool, error) {
	briefs, err := u.nodeRepo.GetNodeBriefs(ctx, kbID, []string{nodeID})
	return briefs[nodeID] != nil, err
}

// Audit approves or rejects a pending contribution as userID; maxNode is
// the document limit of the edition. An approval writes a draft and
// nothing else. Errors: *ContributeRefusal and those of ContributeRepo.
func (u *ContributeUsecase) Audit(ctx context.Context, req *v1.ContributeAuditReq, userID string, maxNode int) (*v1.ContributeAuditResp, error) {
	if req.Status == consts.ContributeStatusRejected {
		if err := u.repo.Reject(ctx, req.KbID, req.ID, userID, strings.TrimSpace(req.AuditReason)); err != nil {
			return nil, err
		}
		u.logger.Info("contribution rejected", log.String("kb_id", req.KbID), log.String("id", req.ID), log.String("user_id", userID))
		return &v1.ContributeAuditResp{}, nil
	}
	c, err := u.repo.Get(ctx, req.KbID, req.ID)
	if err != nil {
		return nil, err
	}
	if req.ContentVersion == "" || c.Type == consts.ContributeTypeEdit && req.BaseVersion == "" {
		return nil, &ContributeRefusal{Msg: "请先打开这条贡献，查看原文对照后再通过"}
	}
	// what is written below is c, exactly as the reviewer was shown it
	if req.ContentVersion != contributeVersion(c) {
		return nil, &ContributeRefusal{Msg: "提交的内容和你查看的不一致，请重新查看后再审核"}
	}
	nodeID := c.NodeID
	if c.Type == consts.ContributeTypeEdit {
		_, err = u.repo.ApproveEdit(ctx, &domain.ContributeEditApproval{
			KBID: req.KbID, ContributeID: c.ID, UserID: userID, NodeID: c.NodeID, Name: c.Name, Content: c.Content,
			ContentType: c.ContentType, BaseVersion: c.BaseVersion, DraftVersion: req.BaseVersion, Overwrite: req.Overwrite,
		})
	} else {
		nodeID, err = u.approveNew(ctx, req, c, userID, maxNode)
	}
	if err != nil {
		return nil, err
	}
	u.logger.Info("contribution approved", log.String("kb_id", req.KbID), log.String("id", req.ID), log.String("node_id", nodeID), log.String("user_id", userID))
	return &v1.ContributeAuditResp{NodeID: nodeID}, nil
}

func (u *ContributeUsecase) approveNew(ctx context.Context, req *v1.ContributeAuditReq, c *domain.ContributeDetailRow, userID string, maxNode int) (string, error) {
	navID := req.NavID
	if req.ParentID != "" {
		// a document is in the nav of its folder
		parents, err := u.nodeRepo.GetNodeBriefs(ctx, req.KbID, []string{req.ParentID})
		if err != nil {
			return "", err
		}
		p := parents[req.ParentID]
		if p == nil {
			return "", domain.ErrInvalidParentNode
		}
		if p.NavID != "" {
			navID = p.NavID
		}
	}
	if navID == "" {
		return "", &ContributeRefusal{Msg: "请选择新文档的位置"}
	}
	return u.repo.ApproveNew(ctx, c.ID, &domain.CreateNodeReq{
		KBID: req.KbID, NavId: navID, ParentID: req.ParentID, Type: domain.NodeTypeDocument,
		Name: c.Name, Content: c.Content, Emoji: c.Emoji, ContentType: &c.ContentType, MaxNode: maxNode,
		Source: domain.NodeDraftSourceContribution,
	}, userID)
}
