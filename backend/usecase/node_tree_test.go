package usecase

import (
	"testing"

	"github.com/chaitin/panda-wiki/domain"
)

// A parent_id loop in existing data must not make buildNodeTree recurse
// forever (a stack overflow kills the whole process).
func TestBuildNodeTreeLoop(t *testing.T) {
	folder := func(id, parent string) *domain.ShareNodeListItemResp {
		return &domain.ShareNodeListItemResp{ID: id, ParentID: parent, Type: domain.NodeTypeFolder}
	}
	nodes := []*domain.ShareNodeListItemResp{
		folder("root", ""),
		folder("x", "y"), folder("y", "x"), // loop
		folder("self", "self"), // self loop
		folder("a", "root"), {ID: "d", ParentID: "a", Type: domain.NodeTypeDocument},
	}
	children := map[string][]*domain.ShareNodeListItemResp{}
	for _, n := range nodes {
		children[n.ParentID] = append(children[n.ParentID], n)
	}
	u := &NodeUsecase{}
	for _, start := range []string{"", "x", "self"} {
		tree := u.buildNodeTree(start, children, map[string]struct{}{})
		count := 0
		var walk func([]*domain.ShareNodeDetailItem)
		walk = func(items []*domain.ShareNodeDetailItem) {
			for _, it := range items {
				count++
				walk(it.Children)
			}
		}
		walk(tree)
		if count > len(nodes) {
			t.Fatalf("tree from %q has %d nodes, more than exist", start, count)
		}
	}
	tree := u.buildNodeTree("", children, map[string]struct{}{})
	if len(tree) != 1 || tree[0].ID != "root" || len(tree[0].Children) != 1 || len(tree[0].Children[0].Children) != 1 {
		t.Fatalf("normal tree changed: %+v", tree)
	}
}
