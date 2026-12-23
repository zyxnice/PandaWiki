package usecase

import (
	"context"
	"sort"
	"strings"

	v1 "github.com/chaitin/panda-wiki/api/auth/v1"
	"github.com/chaitin/panda-wiki/consts"
	"github.com/chaitin/panda-wiki/domain"
	"github.com/chaitin/panda-wiki/log"
	"github.com/chaitin/panda-wiki/repo/pg"
)

// AuthGroupUsecase manages the user groups of the visitors of a knowledge
// base (the groups documents are granted to). Groups, members and
// documents of another knowledge base are never read or changed: every
// repository call is limited to the knowledge base of the request.
type AuthGroupUsecase struct {
	authRepo *pg.AuthRepo
	nodes    *NodeUsecase
	logger   *log.Logger
}

func NewAuthGroupUsecase(authRepo *pg.AuthRepo, nodes *NodeUsecase, logger *log.Logger) *AuthGroupUsecase {
	return &AuthGroupUsecase{authRepo: authRepo, nodes: nodes, logger: logger.WithModule("usecase.auth_group")}
}

// groupTree indexes the groups of one knowledge base.
type groupTree struct {
	byID     map[uint]*domain.AuthGroup
	children map[uint][]*domain.AuthGroup // parent id (0: top level) -> children in order
	// bots: bot identity id -> source type (consts.BotSourceTypes)
	bots map[uint]consts.SourceType
	// disabled: synced groups whose department is gone
	disabled map[uint]bool
}

func newGroupTree(groups []domain.AuthGroup) *groupTree {
	t := &groupTree{byID: make(map[uint]*domain.AuthGroup, len(groups)), children: map[uint][]*domain.AuthGroup{}}
	for i := range groups {
		t.byID[groups[i].ID] = &groups[i]
	}
	for i := range groups {
		g := &groups[i]
		t.children[t.parentOf(g)] = append(t.children[t.parentOf(g)], g)
	}
	for _, c := range t.children {
		sort.SliceStable(c, func(i, j int) bool {
			if c[i].Position != c[j].Position {
				return c[i].Position < c[j].Position
			}
			return c[i].ID < c[j].ID
		})
	}
	return t
}

// parentOf returns the parent id, 0 for a top-level group and for a group
// whose parent is missing (shown at the top level rather than lost).
func (t *groupTree) parentOf(g *domain.AuthGroup) uint {
	if g.ParentID == nil || *g.ParentID == 0 || *g.ParentID == g.ID {
		return 0
	}
	if _, ok := t.byID[*g.ParentID]; !ok {
		return 0
	}
	return *g.ParentID
}

// path returns the names from the top-level group down to g, joined by "/"
// (a parent_id loop in stored data ends the path).
func (t *groupTree) path(g *domain.AuthGroup) string {
	names := []string{g.Name}
	seen := map[uint]bool{g.ID: true}
	for p := t.parentOf(g); p != 0 && !seen[p]; p = t.parentOf(t.byID[p]) {
		seen[p] = true
		names = append(names, t.byID[p].Name)
	}
	for i, j := 0, len(names)-1; i < j; i, j = i+1, j-1 {
		names[i], names[j] = names[j], names[i]
	}
	return strings.Join(names, "/")
}

func (t *groupTree) item(g *domain.AuthGroup, withMembers bool) v1.AuthGroupListItem {
	it := v1.AuthGroupListItem{
		ID:         g.ID,
		Name:       g.Name,
		Position:   g.Position,
		Path:       t.path(g),
		Count:      len(g.AuthIDs),
		SyncID:     g.SyncId,
		SourceType: g.SourceType,
		CreatedAt:  g.CreatedAt,
		Disabled:   t.disabled[g.ID],
	}
	if p := t.parentOf(g); p != 0 {
		it.ParentID = &p
	}
	it.Bots = t.subtreeBots(g)
	if withMembers {
		it.AuthIDs = []int64(g.AuthIDs)
		if it.AuthIDs == nil {
			it.AuthIDs = []int64{}
		}
	}
	return it
}

// subtreeBots returns the source types of the bots among the members of g
// and its sub-groups (they get every grant of g), sorted.
func (t *groupTree) subtreeBots(g *domain.AuthGroup) []consts.SourceType {
	found := map[consts.SourceType]bool{}
	seen := map[uint]bool{}
	var walk func(g *domain.AuthGroup)
	walk = func(g *domain.AuthGroup) {
		if seen[g.ID] {
			return
		}
		seen[g.ID] = true
		for _, a := range g.AuthIDs {
			if src, ok := t.bots[uint(a)]; ok {
				found[src] = true
			}
		}
		for _, c := range t.children[g.ID] {
			walk(c)
		}
	}
	walk(g)
	out := make([]consts.SourceType, 0, len(found))
	for src := range found {
		out = append(out, src)
	}
	sort.Slice(out, func(i, j int) bool { return out[i] < out[j] })
	return out
}

// ordered returns the groups depth first in tree order.
func (t *groupTree) ordered() []*domain.AuthGroup {
	out := make([]*domain.AuthGroup, 0, len(t.byID))
	seen := map[uint]bool{}
	var walk func(parent uint)
	walk = func(parent uint) {
		for _, g := range t.children[parent] {
			if seen[g.ID] {
				continue
			}
			seen[g.ID] = true
			out = append(out, g)
			walk(g.ID)
		}
	}
	walk(0)
	return out
}

// loadTree reads the groups and the bot identities of kbID.
func (u *AuthGroupUsecase) loadTree(ctx context.Context, kbID string) (*groupTree, error) {
	groups, err := u.authRepo.ListKBAuthGroups(ctx, kbID)
	if err != nil {
		return nil, err
	}
	t := newGroupTree(groups)
	if t.bots, err = u.authRepo.GetKBBotAuthTypes(ctx, kbID); err != nil {
		return nil, err
	}
	if t.disabled, err = u.authRepo.DisabledGroupIDs(ctx, kbID); err != nil {
		return nil, err
	}
	return t, nil
}

// List returns the groups of kbID depth first in tree order, page by page
// (page 0: all). withMembers: the caller has full control and gets the
// member ids.
func (u *AuthGroupUsecase) List(ctx context.Context, req *v1.AuthGroupListReq, withMembers bool) (*v1.AuthGroupListResp, error) {
	t, err := u.loadTree(ctx, req.KBID)
	if err != nil {
		return nil, err
	}
	all := t.ordered()
	resp := &v1.AuthGroupListResp{List: []v1.AuthGroupListItem{}, Total: len(all)}
	if req.Page > 0 && req.PerPage > 0 {
		start := (req.Page - 1) * req.PerPage
		if start >= len(all) {
			all = nil
		} else {
			all = all[start:min(start+req.PerPage, len(all))]
		}
	}
	for _, g := range all {
		resp.List = append(resp.List, t.item(g, withMembers))
	}
	return resp, nil
}

// Tree returns the groups of kbID as a tree.
func (u *AuthGroupUsecase) Tree(ctx context.Context, kbID string, withMembers bool) (*v1.AuthGroupTreeResp, error) {
	t, err := u.loadTree(ctx, kbID)
	if err != nil {
		return nil, err
	}
	seen := map[uint]bool{}
	var build func(parent uint, level int) []*v1.AuthGroupTreeItem
	build = func(parent uint, level int) []*v1.AuthGroupTreeItem {
		items := []*v1.AuthGroupTreeItem{}
		for _, g := range t.children[parent] {
			if seen[g.ID] {
				continue
			}
			seen[g.ID] = true
			items = append(items, &v1.AuthGroupTreeItem{AuthGroupListItem: t.item(g, withMembers), Level: level, Children: build(g.ID, level+1)})
		}
		return items
	}
	return &v1.AuthGroupTreeResp{List: build(0, 0)}, nil
}

// Detail returns group id of kbID with its parent, sub-groups and the
// number of documents granted to it; the members themselves only when
// withMembers (full control).
func (u *AuthGroupUsecase) Detail(ctx context.Context, kbID string, id uint, withMembers bool) (*v1.AuthGroupDetailResp, error) {
	t, err := u.loadTree(ctx, kbID)
	if err != nil {
		return nil, err
	}
	g, ok := t.byID[id]
	if !ok {
		return nil, domain.ErrInvalidAuthGroup
	}
	resp := &v1.AuthGroupDetailResp{AuthGroupListItem: t.item(g, withMembers), Children: []v1.AuthGroupListItem{}, Auths: []v1.AuthItem{}}
	if p := t.parentOf(g); p != 0 {
		parent := t.item(t.byID[p], withMembers)
		resp.Parent = &parent
	}
	for _, c := range t.children[id] {
		resp.Children = append(resp.Children, t.item(c, withMembers))
	}
	if resp.NodeCount, err = u.authRepo.CountAuthGroupNodes(ctx, kbID, id); err != nil {
		return nil, err
	}
	if !withMembers {
		resp.Auths = nil
		return resp, nil
	}
	ids := make([]uint, 0, len(g.AuthIDs))
	for _, a := range g.AuthIDs {
		ids = append(ids, uint(a))
	}
	auths, err := u.authRepo.GetKBAuthsByIDs(ctx, kbID, ids)
	if err != nil {
		return nil, err
	}
	inSync, err := syncedMembers(ctx, u.authRepo, kbID)
	if err != nil {
		return nil, err
	}
	for _, a := range auths {
		resp.Auths = append(resp.Auths, authItem(a, inSync))
	}
	return resp, nil
}

func (u *AuthGroupUsecase) Create(ctx context.Context, req *v1.AuthGroupCreateReq) (*v1.AuthGroupCreateResp, error) {
	name := strings.TrimSpace(req.Name)
	if name == "" {
		return nil, domain.ErrInvalidAuthGroupName
	}
	g, err := u.authRepo.CreateAuthGroup(ctx, req.KBID, name, req.ParentID, req.IDs)
	if err != nil {
		return nil, err
	}
	u.logger.Info("auth group created", log.String("kb_id", req.KBID), log.Any("id", g.ID), log.Any("parent_id", req.ParentID), log.Int("members", len(g.AuthIDs)))
	return &v1.AuthGroupCreateResp{ID: g.ID}, nil
}

func (u *AuthGroupUsecase) Update(ctx context.Context, req *v1.AuthGroupUpdateReq) error {
	name := strings.TrimSpace(req.Name)
	if req.Name != "" && name == "" {
		return domain.ErrInvalidAuthGroupName
	}
	change := pg.AuthGroupMemberChange{Replace: req.AuthIDs, Add: req.AddAuthIDs, Remove: req.RemoveAuthIDs}
	if err := u.authRepo.UpdateAuthGroup(ctx, req.KBID, req.ID, name, change); err != nil {
		return err
	}
	u.logger.Info("auth group updated", log.String("kb_id", req.KBID), log.Any("id", req.ID), log.Any("renamed", name != ""),
		log.Any("replaced", req.AuthIDs != nil), log.Int("added", len(req.AddAuthIDs)), log.Int("removed", len(req.RemoveAuthIDs)))
	return nil
}

// Move changes the parent and / or the place among the siblings. Members of
// the group then get every grant of the new parent and its ancestors, and
// lose those of the old ones (grants are evaluated when read).
func (u *AuthGroupUsecase) Move(ctx context.Context, req *v1.AuthGroupMoveReq) error {
	if err := u.authRepo.MoveAuthGroup(ctx, req.KBID, req.ID, req.ParentID, req.PrevID, req.NextID); err != nil {
		return err
	}
	u.logger.Info("auth group moved", log.String("kb_id", req.KBID), log.Any("id", req.ID), log.Any("parent_id", req.ParentID))
	return nil
}

// Delete deletes a group without sub-groups and its document grants, and
// updates the retrieval index of the documents that had one. It returns
// how many documents had a grant.
func (u *AuthGroupUsecase) Delete(ctx context.Context, kbID string, id uint) (*v1.AuthGroupDeleteResp, error) {
	nodeIDs, err := u.authRepo.DeleteAuthGroup(ctx, kbID, id)
	if err != nil {
		return nil, err
	}
	u.logger.Info("auth group deleted", log.String("kb_id", kbID), log.Any("id", id), log.Int("nodes", len(nodeIDs)))
	// the grants are gone at once for answers (they read them live); the
	// index copy only narrows, so a failure here is logged, not returned
	if err := u.nodes.SyncRetrievalGroups(ctx, kbID, nodeIDs); err != nil {
		u.logger.Error("sync retrieval groups after group delete", log.String("kb_id", kbID), log.Any("id", id), log.Error(err))
	}
	return &v1.AuthGroupDeleteResp{NodeCount: int64(len(nodeIDs))}, nil
}
