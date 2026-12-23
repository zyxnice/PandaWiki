package domain

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/chaitin/panda-wiki/consts"
)

// NodeACLInherit records whether a document or folder takes its parent
// folder's permissions (Inherit true) or keeps its own. No row means its own
// ("custom"): documents written before inheritance existed keep their
// permissions. The inherited result is written into nodes.permissions and
// node_auth_groups, so every reader (and an older image) only reads those.
type NodeACLInherit struct {
	NodeID string `json:"node_id" gorm:"primaryKey"`
	KBID   string `json:"kb_id" gorm:"column:kb_id"`
	// Inherit: true = the parent folder's permissions (open at the top
	// level), false = its own
	Inherit   bool      `json:"inherit"`
	UpdatedAt time.Time `json:"updated_at"`
}

func (NodeACLInherit) TableName() string { return "node_acl_inherits" }

// NodePermNames: the three permissions of a document or folder.
var NodePermNames = []consts.NodePermName{consts.NodePermNameVisible, consts.NodePermNameVisitable, consts.NodePermNameAnswerable}

// NodeACL is what a document or folder allows: a level per permission and,
// for the "partial" levels, the user groups granted (sorted, no duplicates;
// none = nobody).
type NodeACL struct {
	Permissions NodePermissions
	Groups      map[consts.NodePermName][]int
}

// Level returns the level of permission name; anything but open, partial
// and closed (empty, unknown) counts as closed.
func (a NodeACL) Level(name consts.NodePermName) consts.NodeAccessPerm {
	var v consts.NodeAccessPerm
	switch name {
	case consts.NodePermNameVisible:
		v = a.Permissions.Visible
	case consts.NodePermNameVisitable:
		v = a.Permissions.Visitable
	case consts.NodePermNameAnswerable:
		v = a.Permissions.Answerable
	}
	switch v {
	case consts.NodeAccessPermOpen, consts.NodeAccessPermPartial:
		return v
	}
	return consts.NodeAccessPermClosed
}

// Normalized returns the ACL with unknown levels closed and groups kept only
// for partial levels, sorted and without duplicates or zeros.
func (a NodeACL) Normalized() NodeACL {
	out := NodeACL{Groups: map[consts.NodePermName][]int{}}
	out.Permissions = NodePermissions{
		Visible:    a.Level(consts.NodePermNameVisible),
		Visitable:  a.Level(consts.NodePermNameVisitable),
		Answerable: a.Level(consts.NodePermNameAnswerable),
	}
	for _, name := range NodePermNames {
		if out.Level(name) != consts.NodeAccessPermPartial {
			continue
		}
		var gs []int
		for _, g := range a.Groups[name] {
			if g != 0 && !slices.Contains(gs, g) {
				gs = append(gs, g)
			}
		}
		slices.Sort(gs)
		if len(gs) > 0 {
			out.Groups[name] = gs
		}
	}
	return out
}

// Equal tells whether two normalized ACLs allow the same.
func (a NodeACL) Equal(b NodeACL) bool {
	if a.Permissions != b.Permissions {
		return false
	}
	for _, name := range NodePermNames {
		if !slices.Equal(a.Groups[name], b.Groups[name]) {
			return false
		}
	}
	return true
}

// Key identifies a normalized ACL (equal ACLs have equal keys).
func (a NodeACL) Key() string {
	return fmt.Sprintf("%s/%s/%s|%v|%v|%v", a.Permissions.Visible, a.Permissions.Visitable, a.Permissions.Answerable,
		a.Groups[consts.NodePermNameVisible], a.Groups[consts.NodePermNameVisitable], a.Groups[consts.NodePermNameAnswerable])
}

// OpenNodeACL: what a top-level document or folder that inherits gets
// (everyone who may enter the knowledge base).
func OpenNodeACL() NodeACL {
	return NodeACL{Permissions: NodePermissions{
		Visible:    consts.NodeAccessPermOpen,
		Visitable:  consts.NodeAccessPermOpen,
		Answerable: consts.NodeAccessPermOpen,
	}, Groups: map[consts.NodePermName][]int{}}
}

// NodeACLImpact describes what a permission change, a move or a new
// inheritance does to the documents and folders below it.
type NodeACLImpact struct {
	// Changed: documents and folders whose permissions change
	Changed int `json:"changed"`
	// Widened: of those, the ones more people may then see, open or ask
	// about (for at least one of the three permissions)
	Widened int `json:"widened"`
	// WidenedNames: names of up to 5 of the widened ones
	WidenedNames []string `json:"widened_names"`
	// Token identifies this widening: which documents and folders widen,
	// from what to what (NodeACLWidenToken). Send it back as confirm_widen
	// to apply the change; if the widening is no longer the same when the
	// change is sent again (documents added to a folder in between, other
	// permissions), the change is refused again with the new impact.
	Token string `json:"token"`
}

// NodeACLWidenToken digests the widened entries of a change (each "node
// id|old ACL key|new ACL key"; the order does not matter).
func NodeACLWidenToken(entries []string) string {
	sorted := slices.Clone(entries)
	sort.Strings(sorted)
	sum := sha256.Sum256([]byte(strings.Join(sorted, "\n")))
	return hex.EncodeToString(sum[:16])
}

// NodeACLChange is the outcome of a change that recomputed permissions:
// the documents and folders whose permissions changed (the retrieval index
// copy of the answerable permission must follow) and the impact.
type NodeACLChange struct {
	ChangedIDs []string
	Impact     NodeACLImpact
}

// NodeACLWidenError: the change would let more people see, open or ask
// about some documents and the caller did not confirm this widening (its
// Impact.Token); nothing was written. Impact says how many.
type NodeACLWidenError struct {
	Impact NodeACLImpact
}

func (e *NodeACLWidenError) Error() string {
	return fmt.Sprintf("permissions of %d documents or folders would widen", e.Impact.Widened)
}

// MaxNodeACLChanges: at most this many documents and folders change
// permissions in one operation that lets more people in
// (ErrNodeACLTooManyChanges). Each change rewrites a nodes row, and MySQL's
// row-based binary log with a full row image logs it twice, body included:
// measured on MySQL 5.7 with 2000 documents of 14 KB, one operation held
// the knowledge base's tree lock for about 1.1-1.4 s and wrote about
// 57 MiB of binary log (repo/pg/node_acl_load_test.go).
//
// A change that only narrows (nobody gets in who could not before) is not
// capped, so taking access back always succeeds in one step, in one
// transaction: its cost grows linearly, measured the same way at about
// 0.5-0.6 ms of tree lock and 28 KiB of binary log per changed 14 KB
// document (5000 documents: 2.3-2.9 s and 141 MiB; 10000: 5.3-6.4 s and
// 284 MiB). Meanwhile the knowledge base's documents cannot be created,
// moved or have their permissions changed, and the binary log gets it as
// one transaction the replicas apply as a whole.
const MaxNodeACLChanges = 2000

// ErrNodeACLTooManyChanges: the change would let more people in and
// rewrite the permissions of more than MaxNodeACLChanges documents and
// folders at once; nothing was written. Returned as *NodeACLTooManyError.
var ErrNodeACLTooManyChanges = errors.New("too many documents change permissions at once")

// NodeACLTooManyError is ErrNodeACLTooManyChanges with the counts: Changed
// documents and folders would change (the number over the limit), Widened
// of them would let more people in. Changed > Widened is a change that
// narrows some and widens others: done as two changes, the narrowing one is
// not limited.
type NodeACLTooManyError struct {
	Changed int
	Widened int
}

func (e *NodeACLTooManyError) Error() string {
	return fmt.Sprintf("%s: %d would change, %d of them widen", ErrNodeACLTooManyChanges, e.Changed, e.Widened)
}

func (e *NodeACLTooManyError) Is(target error) bool { return target == ErrNodeACLTooManyChanges }

// ErrInvalidNodePermission: a permission level other than open, partial or
// closed, or no levels given.
var ErrInvalidNodePermission = errors.New("invalid node permission")

// ErrInvalidCopySource: the node a copy is made from is not one of the
// knowledge base.
var ErrInvalidCopySource = errors.New("invalid copy source")
