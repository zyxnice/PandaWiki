package domain

import (
	"database/sql/driver"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/lib/pq"

	"github.com/chaitin/panda-wiki/consts"
)

const (
	MaxPosition    float64 = 1e38
	MinPositionGap float64 = 1e-5
)

type NodeType uint16

const (
	NodeTypeFolder   NodeType = 1
	NodeTypeDocument NodeType = 2
)

type NodeStatus uint16

const (
	NodeStatusUnreleased NodeStatus = 0 // 草稿
	NodeStatusDraft      NodeStatus = 1 // 更新未发布
	NodeStatusPublished  NodeStatus = 2 // 已发布
)

const (
	ContentTypeMD   string = "md"
	ContentTypeHTML string = "html"
)

// table: nodes
type Node struct {
	ID          string          `json:"id" gorm:"primaryKey"`
	KBID        string          `json:"kb_id" gorm:"index"`
	NavId       string          `json:"nav_id"`
	Type        NodeType        `json:"type"`
	Status      NodeStatus      `json:"status"`
	RagInfo     RagInfo         `json:"rag_info" gorm:"type:jsonb"`
	Name        string          `json:"name"`
	Content     string          `json:"content"`
	Meta        NodeMeta        `json:"meta" gorm:"type:jsonb"` // summary
	ParentID    string          `json:"parent_id"`
	Position    float64         `json:"position"`
	DocID       string          `json:"doc_id"` // DEPRECATED: for rag service
	CreatorId   string          `json:"creator_id"`
	EditorId    string          `json:"editor_id"`
	EditTime    time.Time       `json:"edit_time"`
	Permissions NodePermissions `json:"permissions" gorm:"type:jsonb"`
	CreatedAt   time.Time       `json:"created_at"`
	UpdatedAt   time.Time       `json:"updated_at"`
}

func (Node) TableName() string {
	return "nodes"
}

type RagInfo struct {
	Status   consts.NodeRagInfoStatus `json:"status"`
	Message  string                   `json:"message"`
	SyncedAt time.Time                `json:"synced_at"`
}

func (d RagInfo) Value() (driver.Value, error) {
	return json.Marshal(d)
}

func (d *RagInfo) Scan(value any) error {
	if value == nil {
		return nil
	}
	bytes, ok := value.([]byte)
	if !ok {
		return errors.New(fmt.Sprint("invalid node meta type:", value))
	}
	return json.Unmarshal(bytes, d)
}

type NodePermissions struct {
	Answerable consts.NodeAccessPerm `json:"answerable"` // 可被问答
	Visitable  consts.NodeAccessPerm `json:"visitable"`  // 可被访问
	Visible    consts.NodeAccessPerm `json:"visible"`    // 导航内可见
}

func (s *NodePermissions) Scan(value any) error {
	if value == nil {
		return nil
	}
	bytes, ok := value.([]byte)
	if !ok {
		return errors.New(fmt.Sprint("invalid permissions type:", value))
	}
	return json.Unmarshal(bytes, s)
}

func (s NodePermissions) Value() (driver.Value, error) {
	return json.Marshal(s)
}

type NodeAuthGroup struct {
	ID          uint                `json:"id"`
	NodeID      string              `json:"node_id" `
	AuthGroupID int                 `json:"auth_group_id"`
	Perm        consts.NodePermName `json:"perm"`
	CreatedAt   time.Time           `json:"created_at"`
}

func (NodeAuthGroup) TableName() string {
	return "node_auth_groups"
}

type NodeGroupDetail struct {
	NodeID      string              `json:"node_id" `
	AuthGroupId int                 `json:"auth_group_id"`
	Perm        consts.NodePermName `json:"perm"`
	Name        string              `json:"name" gorm:"uniqueIndex;size:100;not null"`
	KbID        string              `gorm:"column:kb_id;not null" json:"kb_id,omitempty"`
	AuthIDs     pq.Int64Array       `json:"auth_ids" gorm:"type:int[]"`
}

type NodeMeta struct {
	Summary               string `json:"summary"`
	Emoji                 string `json:"emoji"`
	ContentType           string `json:"content_type"`
	LastSummaryContentKey string `json:"-"`
	LastSummaryRequestID  string `json:"-"`
	LastVectorContentKey  string `json:"-"`
	LastVectorRequestID   string `json:"-"`
	// NodeDraftStamp: who last wrote the draft (nodes only); internal state,
	// not part of the API
	NodeDraftStamp `json:"-"`
}

// nodeMetaFields 是 NodeMeta 的持久化形态。幂等标记属于内部状态，不进入 API/Swagger。
type nodeMetaFields struct {
	Summary               string `json:"summary"`
	Emoji                 string `json:"emoji"`
	ContentType           string `json:"content_type"`
	LastSummaryContentKey string `json:"last_summary_content_key,omitempty"`
	LastSummaryRequestID  string `json:"last_summary_request_id,omitempty"`
	LastVectorContentKey  string `json:"last_vector_content_key,omitempty"`
	LastVectorRequestID   string `json:"last_vector_request_id,omitempty"`
	NodeDraftStamp
}

func (d NodeMeta) Value() (driver.Value, error) {
	return json.Marshal(nodeMetaFields(d))
}

func (d *NodeMeta) Scan(value any) error {
	if value == nil {
		return nil
	}
	bytes, ok := value.([]byte)
	if !ok {
		return errors.New(fmt.Sprint("invalid node meta type:", value))
	}
	var fields nodeMetaFields
	if err := json.Unmarshal(bytes, &fields); err != nil {
		return err
	}
	*d = NodeMeta(fields)
	return nil
}

type CreateNodeReq struct {
	KBID        string   `json:"kb_id" validate:"required"`
	NavId       string   `json:"nav_id" validate:"required"`
	ParentID    string   `json:"parent_id"`
	Type        NodeType `json:"type" validate:"required,oneof=1 2"`
	Name        string   `json:"name" validate:"required"`
	Content     string   `json:"content"`
	Emoji       string   `json:"emoji"`
	Summary     *string  `json:"summary"`
	ContentType *string  `json:"content_type"`
	MaxNode     int      `json:"-"`
	Position    *float64 `json:"position"`
	// CopyFrom: id of the node this one is a copy of (same knowledge base).
	// A copy of a node that keeps its own permissions gets the same ones;
	// otherwise (and without CopyFrom) the new node takes its parent
	// folder's permissions (open at the top level) and follows them.
	CopyFrom string `json:"copy_from"`
	// Source: how the first draft is written, for the draft records (set by
	// the caller, not the request); "" = not recorded
	Source NodeDraftSource `json:"-"`
	// ConfirmWiden: a copy whose permissions (its parent folder's) let more
	// people in than the original's answers code 40010 with the impact and
	// creates nothing; see MoveNodeReq.ConfirmWiden
	ConfirmWiden string `json:"confirm_widen"`
}

type GetNodeListReq struct {
	KBID   string `json:"kb_id" query:"kb_id" validate:"required"`
	NavId  string `query:"nav_id" json:"nav_id"`
	Search string `json:"search" query:"search"`
}

type NodeListItemResp struct {
	ID          string          `json:"id"`
	NavId       string          `json:"nav_id"`
	Type        NodeType        `json:"type"`
	Status      NodeStatus      `json:"status"`
	RagInfo     RagInfo         `json:"rag_info"`
	Name        string          `json:"name"`
	Summary     string          `json:"summary"`
	Emoji       string          `json:"emoji"`
	ContentType string          `json:"content_type"`
	Position    float64         `json:"position"`
	ParentID    string          `json:"parent_id"`
	CreatedAt   time.Time       `json:"created_at"`
	UpdatedAt   time.Time       `json:"updated_at"`
	CreatorId   string          `json:"creator_id"`
	EditorId    string          `json:"editor_id"`
	Creator     string          `json:"creator"`
	Editor      string          `json:"editor"`
	PublisherId string          `json:"publisher_id" gorm:"-"`
	Permissions NodePermissions `json:"permissions" gorm:"type:jsonb"`

	// DraftEditedAt: NodeDraftStamp.EditedAt, internal. UpdatedAt, when the
	// document was last changed, is that or nodes.edit_time
	DraftEditedAt string `json:"-" gorm:"column:draft_edited_at"`
}

type NodeContentChunk struct {
	ID    string `json:"id"`
	KBID  string `json:"kb_id"`
	DocID string `json:"doc_id"`

	Seq     uint   `json:"seq"`
	Name    string `json:"name"`
	Content string `json:"content"`

	// Match: SearchMatchDirect or SearchMatchRelated, set by the document
	// search when the retrieval service can tell
	Match string `json:"-"`
}

// How a document found by the document search matches the search text.
const (
	SearchMatchDirect  = "direct"  // its title or text contains (about half of) it
	SearchMatchRelated = "related" // it is only similar
)

type RankedNodeChunks struct {
	NodeID        string
	NodeName      string
	NodeSummary   string
	NodeEmoji     string
	NodePathNames []string
	// NodePathIDs are the node ids of NodePathNames (root first, the
	// document itself last).
	NodePathIDs []string
	Chunks      []*NodeContentChunk
	// HideSource: the asker may use the content but may not open the
	// document, so its id, title and link stay out of the prompt and it is
	// not cited.
	HideSource bool
	// Match: see NodeContentChunk.Match (that of the document's first chunk)
	Match string
}

func (n *RankedNodeChunks) GetURL(baseURL string) string {
	return fmt.Sprintf("%s/node/%s", baseURL, n.NodeID)
}

type ChunkListItemResp struct {
	ID      string `json:"id"`
	Seq     uint   `json:"seq"`
	Name    string `json:"name"`
	Content string `json:"content"`
}

type NodeContentChunkSSE struct {
	NodeID        string   `json:"node_id"`
	Name          string   `json:"name"`
	Summary       string   `json:"summary"`
	Emoji         string   `json:"emoji"`
	NodePathNames []string `json:"node_path_names"`
	// Match, in the results of the document search: "direct" = the title or
	// the text contains (about half of) the search text, "related" = only similar.
	// Left out when the retrieval service (RAG_PROVIDER=ct) cannot tell.
	Match string `json:"match,omitempty" enums:"direct,related"`
}

type RecommendNodeListResp struct {
	ID             string                   `json:"id"`
	NavId          string                   `json:"nav_id"`
	NavName        string                   `json:"nav_name"`
	Name           string                   `json:"name"`
	Type           NodeType                 `json:"type"`
	Summary        string                   `json:"summary"`
	ParentID       string                   `json:"parent_id"`
	Position       float64                  `json:"position"`
	Emoji          string                   `json:"emoji"`
	RecommendNodes []*RecommendNodeListResp `json:"recommend_nodes,omitempty" gorm:"-"`
	Permissions    NodePermissions          `json:"permissions" gorm:"type:jsonb"`
}

type NodeActionReq struct {
	IDs    []string `json:"ids" validate:"required"`
	KBID   string   `json:"kb_id" validate:"required"`
	Action string   `json:"action" validate:"required,oneof=delete"`
}

type UpdateNodeReq struct {
	ID          string   `json:"id" validate:"required"`
	KBID        string   `json:"kb_id" validate:"required"`
	Name        *string  `json:"name"`
	Content     *string  `json:"content"`
	Emoji       *string  `json:"emoji"`
	Summary     *string  `json:"summary"`
	Position    *float64 `json:"position"`
	ContentType *string  `json:"content_type"`
	NavId       *string  `json:"nav_id"`
	// BaseVersion: the draft version (NodeDraftVersion) the editor loaded or
	// last saved. When set, the update is refused with a conflict if the
	// title, body or content type changed since then (unless it leaves them
	// exactly as they are). Omitted: no check, as before.
	BaseVersion *string `json:"base_version"`
	// Force: the editor saw the conflict and chose to overwrite with its own
	// content. BaseVersion must then be the conflict's current_version; the
	// replaced draft is always kept as a snapshot.
	Force bool `json:"force"`
}

type ShareNodeListItemResp struct {
	ID          string          `json:"id"`
	Name        string          `json:"name"`
	Type        NodeType        `json:"type"`
	ParentID    string          `json:"parent_id"`
	NavId       string          `json:"nav_id"`
	Position    float64         `json:"position"`
	Emoji       string          `json:"emoji"`
	Meta        NodeMeta        `json:"meta"`
	UpdatedAt   time.Time       `json:"updated_at"`
	Permissions NodePermissions `json:"permissions" gorm:"type:jsonb"`
}

// ShareNodeParent is a published node's parent and live permissions.
type ShareNodeParent struct {
	ParentID string
	// Name, Type, DocID: of the published version; DocID, its id in the
	// retrieval index, is "" until it is indexed
	Name        string
	Type        NodeType
	DocID       string
	Permissions NodePermissions
}

type ShareNodeDetailItem struct {
	ID          string                 `json:"id"`
	Name        string                 `json:"name"`
	Type        NodeType               `json:"type"`
	ParentID    string                 `json:"parent_id"`
	Position    float64                `json:"position"`
	Emoji       string                 `json:"emoji"`
	Meta        NodeMeta               `json:"meta"`
	UpdatedAt   time.Time              `json:"updated_at"`
	Permissions NodePermissions        `json:"permissions" gorm:"type:jsonb"`
	Children    []*ShareNodeDetailItem `json:"children,omitempty"`
}

func (n *ShareNodeListItemResp) GetURL(baseURL string) string {
	return fmt.Sprintf("%s/node/%s", baseURL, n.ID)
}

type MoveNodeReq struct {
	ID       string `json:"id" validate:"required"`
	KbID     string `json:"kb_id" validate:"required"`
	ParentID string `json:"parent_id"`
	PrevID   string `json:"prev_id"`
	NextID   string `json:"next_id"`
	// ConfirmWiden: a move that lets more people see, open or ask about
	// documents answers code 40010 with the impact (NodeACLImpact) and
	// writes nothing; send it again with the impact's token here to apply
	// it. If the widening differs by then, it is refused again with the
	// new impact.
	ConfirmWiden string `json:"confirm_widen"`
}

type NodeSummaryReq struct {
	IDs  []string `json:"ids" validate:"required"`
	KBID string   `json:"kb_id" validate:"required"`
}

type GetRecommendNodeListReq struct {
	KBID    string   `json:"kb_id" validate:"required" query:"kb_id"`
	NodeIDs []string `json:"node_ids" query:"node_ids[]"`
	NavIds  []string `json:"nav_ids" query:"nav_ids[]"`
}

// table: node_releases
type NodeRelease struct {
	ID          string `json:"id" gorm:"primaryKey"`
	KBID        string `json:"kb_id" gorm:"index"`
	PublisherId string `json:"publisher_id"`
	EditorId    string `json:"editor_id"`
	NodeID      string `json:"node_id" gorm:"index"`
	DocID       string `json:"doc_id" gorm:"index"` // for rag service

	Type NodeType `json:"type"`

	Name    string   `json:"name"`
	Meta    NodeMeta `json:"meta" gorm:"type:jsonb"`
	Content string   `json:"content"`

	Position float64 `json:"position"`
	ParentID string  `json:"parent_id"`

	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`
}

func (NodeRelease) TableName() string {
	return "node_releases"
}

// table: node_release_backup
type NodeReleaseBackup struct {
	ID          string    `json:"id" gorm:"primaryKey"`
	KBID        string    `json:"kb_id" gorm:"index"`
	PublisherId string    `json:"publisher_id"`
	EditorId    string    `json:"editor_id"`
	NodeID      string    `json:"node_id" gorm:"index"`
	DocID       string    `json:"doc_id"`
	Type        NodeType  `json:"type"`
	Name        string    `json:"name"`
	Meta        NodeMeta  `json:"meta" gorm:"type:jsonb"`
	Content     string    `json:"content"`
	Position    float64   `json:"position"`
	ParentID    string    `json:"parent_id"`
	DeletedAt   time.Time `json:"deleted_at"`
	CreatedAt   time.Time `json:"created_at"`
	UpdatedAt   time.Time `json:"updated_at"`
}

func (NodeReleaseBackup) TableName() string {
	return "node_release_backup"
}

// NodeReleaseWithDirPath extends NodeRelease with directory path information
type NodeReleaseWithDirPath struct {
	*NodeRelease
	Path string `json:"path"`
}

type BatchMoveReq struct {
	IDs      []string `json:"ids" validate:"required"`
	KBID     string   `json:"kb_id" validate:"required"`
	ParentID string   `json:"parent_id"`
	// ConfirmWiden: see MoveNodeReq.ConfirmWiden
	ConfirmWiden string `json:"confirm_widen"`
}

type NodeCreateInfo struct {
	ID        string `json:"id"`
	Account   string `json:"account"`
	CreatorId string `json:"creator_id"`
}

type NodeReleaseWithPublisher struct {
	ID               string `json:"id" gorm:"primaryKey"`
	PublisherId      string `json:"publisher_id"`
	PublisherAccount string `json:"publisher_account"`
}
