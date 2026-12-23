package pg

import (
	"context"
	"errors"
	"sort"
	"time"

	"github.com/samber/lo"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"github.com/chaitin/panda-wiki/consts"
	"github.com/chaitin/panda-wiki/domain"
)

// Permission inheritance. A document or folder either keeps its own
// permissions or takes its parent folder's (node_acl_inherits; at the top
// level: open). The inherited result is written into nodes.permissions and
// node_auth_groups, which are what every reader uses, so readers (and an
// image older than inheritance) need not know about it. Every change that
// can alter an inherited result (create, copy, move, batch move, navigation
// change, permission edit) recomputes it under the knowledge base's tree
// lock (lockNodeTreeTx), in the transaction of the change.

// aclWriteChunk: ids per UPDATE / DELETE of the recompute.
const aclWriteChunk = 500

// maxNodeACLChanges: domain.MaxNodeACLChanges (lowered by tests).
var maxNodeACLChanges = domain.MaxNodeACLChanges

type aclNode struct {
	ID          string
	ParentID    string
	Name        string
	Permissions domain.NodePermissions
}

// aclTree is a knowledge base's node tree as the recompute needs it, read
// inside the tree lock.
type aclTree struct {
	kbID     string
	nodes    map[string]*aclNode
	children map[string][]string
	inherit  map[string]bool
	// groupParent: user group -> its parent (to tell whether a grant to a
	// group is covered by a grant to one of its ancestors)
	groupParent map[int]int
	// grants of the nodes read so far (loadGrants)
	grants map[string]map[consts.NodePermName][]int
}

func loadACLTreeTx(tx *gorm.DB, kbID string) (*aclTree, error) {
	var nodes []*aclNode
	if err := tx.Model(&domain.Node{}).Where("kb_id = ?", kbID).
		Select("id", "parent_id", "name", "permissions").Find(&nodes).Error; err != nil {
		return nil, err
	}
	t := &aclTree{kbID: kbID, nodes: make(map[string]*aclNode, len(nodes)), children: map[string][]string{},
		inherit: map[string]bool{}, groupParent: map[int]int{}, grants: map[string]map[consts.NodePermName][]int{}}
	for _, n := range nodes {
		t.nodes[n.ID] = n
	}
	for _, n := range nodes {
		t.children[n.ParentID] = append(t.children[n.ParentID], n.ID)
	}
	var inherits []string
	if err := tx.Model(&domain.NodeACLInherit{}).Where("kb_id = ? AND inherit = ?", kbID, true).
		Pluck("node_id", &inherits).Error; err != nil {
		return nil, err
	}
	for _, id := range inherits {
		if _, ok := t.nodes[id]; ok {
			t.inherit[id] = true
		}
	}
	gp, err := loadGroupParentsTx(tx, kbID)
	if err != nil {
		return nil, err
	}
	t.groupParent = gp
	return t, nil
}

// loadGroupParentsTx returns user group -> its parent for the groups of
// kbID (top-level groups are absent).
func loadGroupParentsTx(tx *gorm.DB, kbID string) (map[int]int, error) {
	var groups []domain.AuthGroup
	if err := tx.Model(&domain.AuthGroup{}).Where("kb_id = ?", kbID).Select("id", "parent_id").Find(&groups).Error; err != nil {
		return nil, err
	}
	out := map[int]int{}
	for _, g := range groups {
		if g.ParentID != nil && *g.ParentID != 0 {
			out[int(g.ID)] = int(*g.ParentID)
		}
	}
	return out, nil
}

// widenEntry describes the widening of node id from old to new for the
// confirmation token (domain.NodeACLWidenToken).
func widenEntry(id string, old, new domain.NodeACL) string {
	return id + "|" + old.Key() + "|" + new.Key()
}

// loadGrants reads the grants of ids not read yet (only groups of the
// knowledge base count).
func (t *aclTree) loadGrants(tx *gorm.DB, ids []string) error {
	ids = lo.Filter(lo.Uniq(ids), func(id string, _ int) bool {
		_, done := t.grants[id]
		return !done
	})
	for _, id := range ids {
		t.grants[id] = map[consts.NodePermName][]int{}
	}
	for _, chunk := range lo.Chunk(ids, aclWriteChunk) {
		var rows []domain.NodeAuthGroup
		if err := tx.Model(&domain.NodeAuthGroup{}).
			Select("node_auth_groups.node_id", "node_auth_groups.auth_group_id", "node_auth_groups.perm").
			Joins(nodeGroupSameKBJoin).
			Where("nodes.kb_id = ? AND node_auth_groups.node_id IN ?", t.kbID, chunk).
			Find(&rows).Error; err != nil {
			return err
		}
		for _, r := range rows {
			t.grants[r.NodeID][r.Perm] = append(t.grants[r.NodeID][r.Perm], r.AuthGroupID)
		}
	}
	return nil
}

// stored is what node id allows now (normalized); its grants must be loaded.
func (t *aclTree) stored(id string) domain.NodeACL {
	n := t.nodes[id]
	return domain.NodeACL{Permissions: n.Permissions, Groups: t.grants[id]}.Normalized()
}

// covered tells whether a grant to group g is already given by one of
// groups (g itself or one of its ancestors): a grant to a group reaches the
// members of its sub-groups.
func (t *aclTree) covered(g int, groups []int) bool {
	seen := map[int]bool{}
	for cur := g; cur != 0 && !seen[cur]; cur = t.groupParent[cur] {
		seen[cur] = true
		if lo.Contains(groups, cur) {
			return true
		}
	}
	return false
}

// widens tells whether going from old to new (both normalized) lets anyone
// see, open or ask about the node who could not before.
func (t *aclTree) widens(old, new domain.NodeACL) bool {
	for _, name := range domain.NodePermNames {
		o, n := old.Level(name), new.Level(name)
		switch n {
		case consts.NodeAccessPermOpen:
			if o != consts.NodeAccessPermOpen {
				return true
			}
		case consts.NodeAccessPermPartial:
			switch o {
			case consts.NodeAccessPermClosed:
				if len(new.Groups[name]) > 0 {
					return true
				}
			case consts.NodeAccessPermPartial:
				for _, g := range new.Groups[name] {
					if !t.covered(g, old.Groups[name]) {
						return true
					}
				}
			}
		}
	}
	return false
}

// aclRecompute describes one recompute.
type aclRecompute struct {
	// starts: nodes whose result may have changed (moved, edited, or whose
	// inheritance changed); their inheriting descendants follow
	starts []string
	// own: new permissions of nodes that keep their own (an edit)
	own map[string]domain.NodeACL
	// setInherit: new inheritance flags (written with the result)
	setInherit map[string]bool
	// confirmWiden: the token (domain.NodeACLImpact.Token) of the widening
	// the user confirmed. A result that lets more people in is applied only
	// if its own token is this one; otherwise *domain.NodeACLWidenError
	// with the current impact and nothing is written.
	confirmWiden string
}

// recomputeNodeACLTx recomputes, inside the tree lock the caller holds, the
// permissions of the starts and of their inheriting descendants (stopping
// at descendants that keep their own), and writes the changed ones.
func recomputeNodeACLTx(tx *gorm.DB, kbID string, rc aclRecompute) (*domain.NodeACLChange, error) {
	t, err := loadACLTreeTx(tx, kbID)
	if err != nil {
		return nil, err
	}
	for id, inherit := range rc.setInherit {
		if _, ok := t.nodes[id]; !ok {
			continue
		}
		if inherit {
			t.inherit[id] = true
		} else {
			delete(t.inherit, id)
		}
	}

	// the nodes whose result may change: the starts and their inheriting
	// descendants (a node that keeps its own stops the walk, unless it is
	// one being edited)
	affected := []string{}
	seen := map[string]bool{}
	var walk func(id string)
	walk = func(id string) {
		if seen[id] {
			return
		}
		seen[id] = true
		affected = append(affected, id)
		for _, c := range t.children[id] {
			if t.inherit[c] || hasKey(rc.own, c) {
				walk(c)
			}
		}
	}
	for _, id := range rc.starts {
		if _, ok := t.nodes[id]; !ok {
			continue
		}
		if t.inherit[id] || hasKey(rc.own, id) {
			walk(id)
		}
	}

	// the nodes the results come from: for each affected node, the nearest
	// ancestor-or-self that keeps its own
	sources := []string{}
	for _, id := range affected {
		for cur, hops := id, 0; cur != "" && hops <= len(t.nodes); hops++ {
			n, ok := t.nodes[cur]
			if !ok {
				break
			}
			if !t.inherit[cur] {
				sources = append(sources, cur)
				break
			}
			cur = n.ParentID
		}
	}
	if err := t.loadGrants(tx, append(affected, sources...)); err != nil {
		return nil, err
	}

	// desired result, memoized; a parent_id loop in existing data falls
	// back to the node's stored permissions
	desired := map[string]domain.NodeACL{}
	visiting := map[string]bool{}
	var resolve func(id string) domain.NodeACL
	resolve = func(id string) domain.NodeACL {
		if acl, ok := desired[id]; ok {
			return acl
		}
		var acl domain.NodeACL
		switch {
		case hasKey(rc.own, id):
			acl = rc.own[id].Normalized()
		case !t.inherit[id]:
			acl = t.stored(id)
		case visiting[id]:
			acl = t.stored(id)
		default:
			visiting[id] = true
			parent := t.nodes[id].ParentID
			if _, ok := t.nodes[parent]; parent == "" || !ok {
				acl = domain.OpenNodeACL()
			} else {
				acl = resolve(parent)
			}
			delete(visiting, id)
		}
		desired[id] = acl
		return acl
	}

	change := &domain.NodeACLChange{ChangedIDs: []string{}, Impact: domain.NodeACLImpact{WidenedNames: []string{}}}
	byACL := map[string][]string{}
	aclOf := map[string]domain.NodeACL{}
	var widened []string
	for _, id := range affected {
		old, now := t.stored(id), resolve(id)
		if old.Equal(now) {
			continue
		}
		change.ChangedIDs = append(change.ChangedIDs, id)
		if t.widens(old, now) {
			widened = append(widened, widenEntry(id, old, now))
			if len(change.Impact.WidenedNames) < 5 {
				change.Impact.WidenedNames = append(change.Impact.WidenedNames, t.nodes[id].Name)
			}
		}
		key := now.Key()
		byACL[key] = append(byACL[key], id)
		aclOf[key] = now
	}
	change.Impact.Changed = len(change.ChangedIDs)
	change.Impact.Widened = len(widened)
	if len(widened) > 0 {
		// only a change that lets more people in is capped: one that only
		// narrows always goes through in one step (see
		// domain.MaxNodeACLChanges for its lock time and binary log)
		if change.Impact.Changed > maxNodeACLChanges {
			return nil, &domain.NodeACLTooManyError{Changed: change.Impact.Changed, Widened: change.Impact.Widened}
		}
		// the confirmation holds for the widening the user was shown: the
		// same documents widening from and to the same permissions
		change.Impact.Token = domain.NodeACLWidenToken(widened)
		if rc.confirmWiden != change.Impact.Token {
			return nil, &domain.NodeACLWidenError{Impact: change.Impact}
		}
	}

	// write: one UPDATE per distinct result and chunk (updated_at is not
	// touched: the document did not change), then the grants
	keys := lo.Keys(byACL)
	sort.Strings(keys)
	for _, key := range keys {
		acl := aclOf[key]
		for _, chunk := range lo.Chunk(byACL[key], aclWriteChunk) {
			if err := tx.Model(&domain.Node{}).Where("kb_id = ? AND id IN ?", kbID, chunk).
				UpdateColumn("permissions", acl.Permissions).Error; err != nil {
				return nil, err
			}
		}
	}
	if err := replaceNodeGrantsTx(tx, change.ChangedIDs, func(id string) domain.NodeACL { return desired[id] }); err != nil {
		return nil, err
	}
	if err := writeNodeACLInheritsTx(tx, kbID, rc.setInherit, t); err != nil {
		return nil, err
	}
	return change, nil
}

func hasKey[V any](m map[string]V, k string) bool {
	_, ok := m[k]
	return ok
}

// replaceNodeGrantsTx replaces every grant of ids with the groups of their
// ACL (only the partial levels have groups).
func replaceNodeGrantsTx(tx *gorm.DB, ids []string, aclOf func(id string) domain.NodeACL) error {
	now := time.Now()
	for _, chunk := range lo.Chunk(ids, aclWriteChunk) {
		if err := tx.Where("node_id IN ?", chunk).Delete(&domain.NodeAuthGroup{}).Error; err != nil {
			return err
		}
		var rows []domain.NodeAuthGroup
		for _, id := range chunk {
			acl := aclOf(id)
			for _, name := range domain.NodePermNames {
				for _, g := range acl.Groups[name] {
					rows = append(rows, domain.NodeAuthGroup{NodeID: id, AuthGroupID: g, Perm: name, CreatedAt: now})
				}
			}
		}
		if len(rows) > 0 {
			if err := tx.CreateInBatches(&rows, aclWriteChunk).Error; err != nil {
				return err
			}
		}
	}
	return nil
}

// writeNodeACLInheritsTx stores the inheritance flags of nodes of t.
func writeNodeACLInheritsTx(tx *gorm.DB, kbID string, flags map[string]bool, t *aclTree) error {
	if len(flags) == 0 {
		return nil
	}
	now := time.Now()
	rows := make([]domain.NodeACLInherit, 0, len(flags))
	for id, inherit := range flags {
		if t != nil {
			if _, ok := t.nodes[id]; !ok {
				continue
			}
		}
		rows = append(rows, domain.NodeACLInherit{NodeID: id, KBID: kbID, Inherit: inherit, UpdatedAt: now})
	}
	sort.Slice(rows, func(i, j int) bool { return rows[i].NodeID < rows[j].NodeID })
	for _, chunk := range lo.Chunk(rows, aclWriteChunk) {
		if err := tx.Clauses(clause.OnConflict{
			Columns:   []clause.Column{{Name: "node_id"}},
			DoUpdates: clause.AssignmentColumns([]string{"kb_id", "inherit", "updated_at"}),
		}).Create(&chunk).Error; err != nil {
			return err
		}
	}
	return nil
}

// nodeACLTx returns what node id of kbID allows now (normalized) and
// whether it inherits; the top level ("") is open.
func nodeACLTx(tx *gorm.DB, kbID, id string) (domain.NodeACL, bool, error) {
	if id == "" {
		return domain.OpenNodeACL(), false, nil
	}
	var n aclNode
	if err := tx.Model(&domain.Node{}).Where("id = ? AND kb_id = ?", id, kbID).
		Select("id", "parent_id", "name", "permissions").First(&n).Error; err != nil {
		return domain.NodeACL{}, false, err
	}
	t := &aclTree{kbID: kbID, nodes: map[string]*aclNode{id: &n}, grants: map[string]map[consts.NodePermName][]int{}}
	if err := t.loadGrants(tx, []string{id}); err != nil {
		return domain.NodeACL{}, false, err
	}
	var flags []bool
	if err := tx.Model(&domain.NodeACLInherit{}).Where("node_id = ? AND kb_id = ?", id, kbID).
		Pluck("inherit", &flags).Error; err != nil {
		return domain.NodeACL{}, false, err
	}
	return t.stored(id), len(flags) > 0 && flags[0], nil
}

// deleteNodeACLTx removes the inheritance flags and grants of deleted nodes.
func deleteNodeACLTx(tx *gorm.DB, kbID string, ids []string) error {
	for _, chunk := range lo.Chunk(ids, aclWriteChunk) {
		if err := tx.Where("kb_id = ? AND node_id IN ?", kbID, chunk).Delete(&domain.NodeACLInherit{}).Error; err != nil {
			return err
		}
		if err := tx.Where("node_id IN ?", chunk).Delete(&domain.NodeAuthGroup{}).Error; err != nil {
			return err
		}
	}
	return nil
}

// NodeACLEdit is a permission edit of nodes of a knowledge base.
type NodeACLEdit struct {
	KBID string
	IDs  []string
	// Inherit: take the parent folder's permissions (ACL is ignored)
	Inherit bool
	// ACL: the nodes' own permissions (when not Inherit)
	ACL domain.NodeACL
	// ApplyToChildren: every document and folder below the nodes takes
	// them too (they are all set to inherit)
	ApplyToChildren bool
	// ConfirmWiden: the token of the widening the user confirmed (see
	// aclRecompute.confirmWiden)
	ConfirmWiden string
}

// EditNodeACL writes a permission edit, the levels and the groups together,
// and recomputes the documents and folders that inherit from the edited
// ones, all in one transaction under the tree lock. Ids that are not nodes
// of the knowledge base are ignored; groups must be of the knowledge base
// (domain.ErrInvalidAuthGroup). A change that lets more people in returns
// *domain.NodeACLWidenError unless ConfirmWiden is the token of that
// widening.
func (r *NodeRepository) EditNodeACL(ctx context.Context, e NodeACLEdit) (*domain.NodeACLChange, error) {
	var change *domain.NodeACLChange
	err := r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := lockNodeTreeTx(tx, e.KBID); err != nil {
			return err
		}
		var ids []string
		for _, chunk := range lo.Chunk(lo.Uniq(e.IDs), aclWriteChunk) {
			var own []string
			if err := tx.Model(&domain.Node{}).Where("kb_id = ? AND id IN ?", e.KBID, chunk).Pluck("id", &own).Error; err != nil {
				return err
			}
			ids = append(ids, own...)
		}
		if len(ids) == 0 {
			return gorm.ErrRecordNotFound
		}
		rc := aclRecompute{starts: ids, setInherit: map[string]bool{}, confirmWiden: e.ConfirmWiden}
		if e.Inherit {
			for _, id := range ids {
				rc.setInherit[id] = true
			}
		} else {
			acl := e.ACL.Normalized()
			var groups []int
			for _, gs := range acl.Groups {
				groups = append(groups, gs...)
			}
			if err := authGroupsInKBTx(tx, e.KBID, groups); err != nil {
				return err
			}
			rc.own = map[string]domain.NodeACL{}
			for _, id := range ids {
				rc.own[id] = acl
				rc.setInherit[id] = false
			}
		}
		if e.ApplyToChildren {
			below, err := r.collectAllChildNodeIDs(tx, e.KBID, ids)
			if err != nil {
				return err
			}
			for _, id := range below {
				if !lo.Contains(ids, id) {
					rc.setInherit[id] = true
				}
			}
		}
		var err error
		change, err = recomputeNodeACLTx(tx, e.KBID, rc)
		return err
	})
	if err != nil {
		return nil, err
	}
	return change, nil
}

// NodeACLState is a node's inheritance as the permission page shows it.
type NodeACLState struct {
	Inherit bool
	// From: the folder the permissions come from when inheriting ("" = the
	// top level, open)
	FromID   string
	FromName string
}

// GetNodeACLState returns whether node id of kbID inherits and, if so,
// from which folder.
func (r *NodeRepository) GetNodeACLState(ctx context.Context, kbID, id string) (*NodeACLState, error) {
	db := r.db.WithContext(ctx)
	state := &NodeACLState{}
	seen := map[string]bool{}
	for cur := id; cur != "" && !seen[cur]; {
		seen[cur] = true
		var n aclNode
		if err := db.Model(&domain.Node{}).Where("id = ? AND kb_id = ?", cur, kbID).
			Select("id", "parent_id", "name").First(&n).Error; err != nil {
			if cur != id && errors.Is(err, gorm.ErrRecordNotFound) {
				return state, nil // dangling parent: the top level
			}
			return nil, err
		}
		var flags []bool
		if err := db.Model(&domain.NodeACLInherit{}).Where("node_id = ? AND kb_id = ?", cur, kbID).
			Pluck("inherit", &flags).Error; err != nil {
			return nil, err
		}
		inherits := len(flags) > 0 && flags[0]
		if cur == id {
			if !inherits {
				return state, nil
			}
			state.Inherit = true
		} else if !inherits {
			state.FromID, state.FromName = n.ID, n.Name
			return state, nil
		}
		cur = n.ParentID
	}
	return state, nil
}
