package v1

import (
	"time"

	"github.com/chaitin/panda-wiki/consts"
)

// User groups (auth_groups) of the visitors of one knowledge base. A grant to
// a group covers the members of its sub-groups too; a visitor in several
// groups gets the union. Every id in a request must belong to kb_id.
// Synced groups (sync_id not empty) are read-only.

type AuthGroupCreateReq struct {
	KBID string `json:"kb_id" validate:"required"`
	// Name: 1 to 100 characters
	Name string `json:"name" validate:"required,min=1,max=100"`
	// ParentID: a manual (not synced) group of the knowledge base; empty or 0
	// for a top-level group
	ParentID uint `json:"parent_id"`
	// IDs: the direct members, visitor identities (auths.id) of the
	// knowledge base, at most domain.MaxAuthGroupMembers
	IDs []uint `json:"ids"`
}

type AuthGroupCreateResp struct {
	ID uint `json:"id"`
}

// AuthGroupUpdateReq changes the name and / or the members of a manual group.
// The place in the tree is changed with the move API.
//
// Members: add_auth_ids / remove_auth_ids change the current members, so two
// administrators adding different members at the same time both keep theirs;
// auth_ids replaces the whole list (when sent, add / remove are ignored).
type AuthGroupUpdateReq struct {
	ID   uint   `json:"id" validate:"required"`
	KBID string `json:"kb_id" validate:"required"`
	// Name: unchanged when empty
	Name string `json:"name" validate:"omitempty,max=100"`
	// AuthIDs: the new full member list; null keeps the members
	AuthIDs *[]uint `json:"auth_ids"`
	// AddAuthIDs: members to add (already members are skipped)
	AddAuthIDs []uint `json:"add_auth_ids"`
	// RemoveAuthIDs: members to remove (non-members are skipped)
	RemoveAuthIDs []uint `json:"remove_auth_ids"`
}

// AuthGroupMoveReq puts a manual group under parent_id (0 or empty: top
// level), between prev_id and next_id (0 or empty: at that end). Members of
// the group then get every grant of the new parent and its ancestors.
type AuthGroupMoveReq struct {
	ID       uint   `json:"id" validate:"required"`
	KBID     string `json:"kb_id" validate:"required"`
	ParentID uint   `json:"parent_id"`
	PrevID   uint   `json:"prev_id"`
	NextID   uint   `json:"next_id"`
}

type AuthGroupDeleteReq struct {
	ID   uint   `query:"id" json:"id" validate:"required"`
	KBID string `query:"kb_id" json:"kb_id" validate:"required"`
}

type AuthGroupDeleteResp struct {
	// NodeCount: documents and folders that had a grant to the group (the
	// grants are deleted with it)
	NodeCount int64 `json:"node_count"`
}

type AuthGroupListReq struct {
	KBID    string `query:"kb_id" json:"kb_id" validate:"required"`
	Page    int    `query:"page" json:"page" validate:"omitempty,min=1"`
	PerPage int    `query:"per_page" json:"per_page" validate:"omitempty,min=1"`
}

type AuthGroupListItem struct {
	ID       uint    `json:"id"`
	Name     string  `json:"name"`
	ParentID *uint   `json:"parent_id"`
	Position float64 `json:"position"`
	// Path: names from the top-level group down to this one, joined by "/"
	Path string `json:"path"`
	// Count: number of direct members
	Count int `json:"count"`
	// AuthIDs: the direct members; only for callers with full control of
	// the knowledge base (others get null)
	AuthIDs []int64 `json:"auth_ids"`
	// Bots: the bot, widget and API identities (their source types) among
	// the members of the group and of its sub-groups. Whoever can use one of
	// them gets what the group may read or ask about.
	Bots []consts.SourceType `json:"bots"`
	// SyncID: id in the synced organization; empty for a manual group
	SyncID     string            `json:"sync_id"`
	SourceType consts.SourceType `json:"source_type"`
	CreatedAt  time.Time         `json:"created_at"`
	// Disabled: a synced group whose department is gone, or whose
	// synchronization is off: it has no members, its grants let nobody in
	Disabled bool `json:"disabled"`
}

type AuthGroupListResp struct {
	List  []AuthGroupListItem `json:"list"`
	Total int                 `json:"total"`
}

type AuthGroupTreeReq struct {
	KBID string `query:"kb_id" json:"kb_id" validate:"required"`
}

type AuthGroupTreeItem struct {
	AuthGroupListItem
	// Level: depth, 0 for a top-level group
	Level    int                  `json:"level"`
	Children []*AuthGroupTreeItem `json:"children"`
}

type AuthGroupTreeResp struct {
	List []*AuthGroupTreeItem `json:"list"`
}

type AuthGroupDetailReq struct {
	ID   uint   `query:"id" json:"id" validate:"required"`
	KBID string `query:"kb_id" json:"kb_id" validate:"required"`
}

type AuthGroupDetailResp struct {
	AuthGroupListItem
	// Auths: the direct members; only for callers with full control of the
	// knowledge base (others get the count only)
	Auths    []AuthItem          `json:"auths"`
	Parent   *AuthGroupListItem  `json:"parent"`
	Children []AuthGroupListItem `json:"children"`
	// NodeCount: documents and folders with a grant to this group
	NodeCount int64 `json:"node_count"`
}
