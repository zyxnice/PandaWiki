package domain

import (
	"time"
)

// Rows the MCP document tools read (repo NodeRepository, node_mcp.go). They
// never carry document bodies except MCPSearchRow.Snippet, a short excerpt.

// MCPNodeBrief is a node without its body.
type MCPNodeBrief struct {
	ID       string     `gorm:"column:id"`
	KBID     string     `gorm:"column:kb_id"`
	NavID    string     `gorm:"column:nav_id"`
	ParentID string     `gorm:"column:parent_id"`
	Type     NodeType   `gorm:"column:type"`
	Status   NodeStatus `gorm:"column:status"`
	Name     string     `gorm:"column:name"`
	Position float64    `gorm:"column:position"`
	// Permissions: the live permissions (nodes.permissions)
	Permissions NodePermissions `gorm:"column:permissions"`
}

// MCPNodeEdited is when the title or body of a draft was last edited: the
// columns NodeDraftEditedAt takes.
type MCPNodeEdited struct {
	EditTime time.Time `gorm:"column:edit_time"`
	// DraftEditedAt, DraftRowTime: from the NodeDraftStamp in nodes.meta
	DraftEditedAt string `gorm:"column:draft_edited_at"`
	DraftRowTime  string `gorm:"column:draft_row_time"`
}

func (e MCPNodeEdited) EditedAt() time.Time {
	return NodeDraftEditedAt(NodeDraftStamp{EditedAt: e.DraftEditedAt, RowTime: e.DraftRowTime}, e.EditTime)
}

// MCPTreeRow is a child of a folder (or of the root) as listed.
type MCPTreeRow struct {
	MCPNodeBrief
	MCPNodeEdited
	// ChildCount: direct children of a folder; 0 for documents
	ChildCount int64 `gorm:"-"`
}

// MCPTreeCursor continues a listing after the row with this position and id
// (children are ordered by position, then id).
type MCPTreeCursor struct {
	Position float64 `json:"p"`
	ID       string  `json:"id"`
}

// MCPSearchRow is a document or folder whose draft title or body contains
// the search text.
type MCPSearchRow struct {
	MCPNodeBrief
	MCPNodeEdited
	// Snippet: up to 240 characters of the body around the first match
	// (from the start when only the title matched), not cleaned
	Snippet string `gorm:"column:snippet"`
}

// MCPCaller is who makes an MCP tool call: the token (set by the MCP
// authentication middleware) and the client.
type MCPCaller struct {
	TokenID   string
	UserID    string
	KBID      string
	IP        string
	UserAgent string
}

// MCPAuditFinish is the outcome of a write whose audit row was inserted as
// pending.
type MCPAuditFinish struct {
	Result MCPAuditResult
	Reason string
	// NodeID: set when the write created the node ("" keeps the row's)
	NodeID     string
	NewVersion string
}

// Inputs of the MCP document tools (see handler/mcp for their JSON schema).

type MCPSearchDocsReq struct {
	Query  string
	Limit  int
	Cursor string
}

type MCPListTreeReq struct {
	ParentID string
	NavID    string
	Limit    int
	Cursor   string
}

type MCPReadDocReq struct {
	DocID string
	// View: "raw" (default) or "markdown" (HTML documents converted, lossy)
	View     string
	Offset   int
	MaxChars int
}

type MCPCreateDocReq struct {
	Title string
	// ParentID: an existing folder of the knowledge base, or "" for the
	// root; the document gets the folder's nav
	ParentID string
	// NavID: the nav of a document at the root ("" when the knowledge base
	// has exactly one nav); with ParentID it must be the folder's nav
	NavID       string
	Content     string
	ContentType string // "md" (default) or "html"
}

// MCPEdit replaces OldText, which must occur exactly once, with NewText.
type MCPEdit struct {
	OldText string `json:"old_text"`
	NewText string `json:"new_text"`
}

type MCPUpdateDocReq struct {
	DocID       string
	BaseVersion string
	Title       *string
	// Content replaces the whole body; Edits replace parts of it (one of
	// the two at most)
	Content *string
	Edits   []MCPEdit
}

type MCPMoveDocReq struct {
	DocID string
	// ParentID: the target folder ("" = the root); nil keeps the parent
	ParentID *string
	AfterID  string
	BeforeID string
}

type MCPListDraftsReq struct {
	DocID  string
	Limit  int
	Cursor string
}

type MCPRestoreDraftReq struct {
	DocID       string
	DraftID     int64
	BaseVersion string
}

// MCPServiceStatus tells the admin console whether the document MCP
// endpoint is on (GET /api/v1/mcp_token/service).
type MCPServiceStatus struct {
	// Enabled: MCP_ENABLED (default true); when false POST /api/mcp answers
	// 404 and the console hides "我的 MCP 密钥"
	Enabled bool `json:"enabled"`
	// Path: where the endpoint is served on the admin console domain
	// ("/api/mcp")
	Path string `json:"path"`
}
