package v1

import (
	"time"

	"github.com/chaitin/panda-wiki/domain"
)

type GetNodeDetailReq struct {
	KbId   string `query:"kb_id" json:"kb_id" validate:"required"`
	ID     string `query:"id" json:"id" validate:"required"`
	Format string `query:"format" json:"format"`
}

type NodeDetailResp struct {
	ID               string                 `json:"id"`
	KbID             string                 `json:"kb_id"`
	NavId            string                 `json:"nav_id"`
	Type             domain.NodeType        `json:"type"`
	Status           domain.NodeStatus      `json:"status"`
	Name             string                 `json:"name"`
	Content          string                 `json:"content"`
	Meta             domain.NodeMeta        `json:"meta"`
	ParentID         string                 `json:"parent_id"`
	CreatedAt        time.Time              `json:"created_at"`
	UpdatedAt        time.Time              `json:"updated_at"`
	Permissions      domain.NodePermissions `json:"permissions"`
	CreatorId        string                 `json:"creator_id"`
	EditorId         string                 `json:"editor_id"`
	PublisherId      string                 `json:"publisher_id" gorm:"-"`
	CreatorAccount   string                 `json:"creator_account"`
	EditorAccount    string                 `json:"editor_account"`
	PublisherAccount string                 `json:"publisher_account" gorm:"-"`
	PV               int64                  `json:"pv" gorm:"-"`
	// Version: draft version of name, content and content type as stored
	// (domain.NodeDraftVersion); send it back as base_version when saving
	Version string `json:"version" gorm:"-"`
	// EditTime: nodes.edit_time, internal (domain.NodeDraftEditedAt)
	EditTime time.Time `json:"-"`
}

type NodePermissionReq struct {
	KbId string `query:"kb_id" json:"kb_id" validate:"required"`
	ID   string `query:"id" json:"id" validate:"required"`
}

type NodePermissionResp struct {
	ID string `json:"id"`
	// Name of the document or folder; the permission dialog shows it as the
	// folder a child inheriting from it follows
	Name string `json:"name"`
	// ParentID is its folder, "" = the top level
	ParentID    string                 `json:"parent_id"`
	Permissions domain.NodePermissions `json:"permissions"`
	// Inherit: the node takes its parent folder's permissions (the values
	// above are the result); false: it keeps its own
	Inherit bool `json:"inherit"`
	// InheritFrom: the folder the permissions come from when Inherit; nil
	// when they come from the top level (open)
	InheritFrom      *NodePermissionSource    `json:"inherit_from,omitempty"`
	AnswerableGroups []domain.NodeGroupDetail `json:"answerable_groups"` // 可被问答
	VisitableGroups  []domain.NodeGroupDetail `json:"visitable_groups"`  // 可被访问
	VisibleGroups    []domain.NodeGroupDetail `json:"visible_groups"`    // 导航内可见
}

// NodePermissionSource is the folder a node's permissions come from.
type NodePermissionSource struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

// NodePermissionEditReq sets the permissions of documents and folders.
// The levels and the groups are written together; the documents and
// folders below that inherit follow at once.
type NodePermissionEditReq struct {
	KbId string   `query:"kb_id" json:"kb_id" validate:"required"`
	IDs  []string `query:"ids" json:"ids" validate:"required,min=1"`
	// Inherit: take the parent folder's permissions (open at the top
	// level) and follow them; Permissions and the groups are then ignored
	Inherit bool `json:"inherit"`
	// Permissions: the nodes' own levels, each open, partial or closed
	// (required unless Inherit)
	Permissions *domain.NodePermissions `json:"permissions"`
	// groups granted for the partial levels (only groups of the knowledge
	// base; none or omitted = nobody); ignored for open and closed
	AnswerableGroups *[]int `json:"answerable_groups"` // 可被问答
	VisitableGroups  *[]int `json:"visitable_groups"`  // 可被访问
	VisibleGroups    *[]int `json:"visible_groups"`    // 导航内可见
	// ApplyToChildren: every document and folder below the given folders is
	// set to inherit (also the ones that had their own permissions)
	ApplyToChildren bool `json:"apply_to_children"`
	// ConfirmWiden: an edit that lets more people see, open or ask about
	// some documents answers code 40010 with the impact
	// (domain.NodeACLImpact) and writes nothing; send it again with the
	// impact's token here to apply it. If the widening differs by then
	// (e.g. documents were added to the folder), it is refused again with
	// the new impact.
	ConfirmWiden string `json:"confirm_widen"`
}

type NodePermissionEditResp struct {
	// Changed: documents and folders whose permissions changed
	Changed int `json:"changed"`
}

type NodeRestudyReq struct {
	NodeIds []string `json:"node_ids" validate:"required,min=1"`
	KbId    string   `json:"kb_id" validate:"required"`
}

type NodeRestudyResp struct {
}

type NodeStatsReq struct {
	KbId string `query:"kb_id" json:"kb_id" validate:"required"`
}

type NodeStatsResp struct {
	UnpublishedCount   int64 `json:"unpublished_count"`    // 未发布的文档数
	UnstudiedCount     int64 `json:"unstudied_count"`      // 未学习的文档数
	UnreleasedNavCount int64 `json:"unreleased_nav_count"` // 未发布目录数量
}

type NodeMoveNavReq struct {
	IDs   []string `json:"ids" query:"[]ids" validate:"required,min=1"`
	KbID  string   `json:"kb_id" validate:"required"`
	NavID string   `json:"nav_id" validate:"required"`
	// ConfirmWiden: see domain.MoveNodeReq.ConfirmWiden (a moved node whose
	// parent stays behind goes to the top level)
	ConfirmWiden string `json:"confirm_widen"`
}

type NodeListGroupNavReq struct {
	KbId   string   `json:"kb_id" query:"kb_id" validate:"required"`
	NavIds []string `json:"nav_ids" query:"nav_ids[]"`
	Search string   `json:"search" query:"search"`
	Status string   `json:"status" query:"status" validate:"omitempty,oneof=released unpublished unstudied"`
}

type NodeListGroupNavResp struct {
	NavName    string                    `json:"nav_name"`
	NavID      string                    `json:"nav_id"`
	Position   float64                   `json:"position"`
	Count      int64                     `json:"count"`
	IsReleased bool                      `json:"is_released"` // on the site as it is now
	InRelease  bool                      `json:"in_release"`  // on the site, maybe still with an earlier name or position
	List       []domain.NodeListItemResp `json:"list"`
}
