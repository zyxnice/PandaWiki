package domain

import (
	"time"
)

// MCPAuditLog is one MCP tool call (table mcp_audit_logs). Document bodies,
// titles and tokens are never stored: only ids, versions and a short reason
// code.
type MCPAuditLog struct {
	ID int64 `json:"id" gorm:"primaryKey;autoIncrement"`
	// UserID, TokenID: the account the token acts for and the token
	UserID  string `json:"user_id"`
	TokenID string `json:"token_id"`
	// KBID: the token's knowledge base (the only one a call can reach)
	KBID string `json:"kb_id"`
	// Tool: the MCP tool name, e.g. "update_doc"
	Tool string `json:"tool"`
	// NodeID: the document (or folder) the call was about; "" for searches
	// and for calls refused before a document was named
	NodeID string `json:"node_id"`
	// BaseVersion: the draft version the client sent (writes) or read
	// (read_doc); NewVersion: the draft version after a successful write;
	// both "" when not applicable
	BaseVersion string `json:"base_version"`
	NewVersion  string `json:"new_version"`
	// Result: see MCPAuditResult
	Result MCPAuditResult `json:"result"`
	// Reason: a short code explaining a refusal, conflict or error (e.g.
	// MCPAuditReasonHTMLForbidden); "" on success
	Reason string `json:"reason"`
	// IP, UserAgent: the client (UserAgent cut to 255 bytes)
	IP        string    `json:"ip"`
	UserAgent string    `json:"user_agent"`
	CreatedAt time.Time `json:"created_at"`
}

func (MCPAuditLog) TableName() string { return "mcp_audit_logs" }

// MCPAuditResult is how a tool call ended.
type MCPAuditResult string

const (
	// MCPAuditPending: a write was about to start. The row is inserted
	// before the write and set to the outcome right after it; a row left
	// pending means the outcome could not be recorded (the write may or may
	// not have happened: compare NewVersion with the document's version).
	MCPAuditPending  MCPAuditResult = "pending"
	MCPAuditSuccess  MCPAuditResult = "success"
	MCPAuditRefused  MCPAuditResult = "refused"  // not allowed, invalid, over a limit, not found
	MCPAuditConflict MCPAuditResult = "conflict" // the draft changed since the client read it
	MCPAuditError    MCPAuditResult = "error"    // the server failed (database, ...)
)

// Reason codes of MCPAuditLog.Reason.
const (
	MCPAuditReasonInvalid       = "invalid_args"
	MCPAuditReasonNotFound      = "not_found"
	MCPAuditReasonHTMLForbidden = "html_forbidden"
	MCPAuditReasonTooLarge      = "too_large"
	MCPAuditReasonRateLimited   = "rate_limited"
	MCPAuditReasonLimiterDown   = "limiter_unavailable"
	MCPAuditReasonNoMatch       = "edit_no_match"
	MCPAuditReasonManyMatches   = "edit_many_matches"
	MCPAuditReasonConflict      = "conflict"
	MCPAuditReasonFolder        = "folder"
	MCPAuditReasonInvalidMove   = "invalid_parent"
	// a move that would let more people see, open or ask about documents
	// (only the console can confirm it)
	MCPAuditReasonAccessWiden = "access_widen"
	MCPAuditReasonNodeLimit   = "node_limit"
	MCPAuditReasonServerError = "server_error"
	// a token refused before its request was read (Tool
	// MCPAuditToolRequest): revoked, expired, its creator no longer has
	// the token's permission in the knowledge base (removed, demoted),
	// the account or the knowledge base is gone
	MCPAuditReasonTokenRevoked    = "token_revoked"
	MCPAuditReasonTokenExpired    = "token_expired"
	MCPAuditReasonNoPermission    = "no_permission"
	MCPAuditReasonAccountInactive = "account_inactive"
	MCPAuditReasonKBDeleted       = "kb_deleted"
	// a reader's key used on another knowledge base, or while its own does
	// not offer the service
	MCPAuditReasonOtherKB    = "other_kb"
	MCPAuditReasonServiceOff = "service_off"
	// a document its readers' AI tools may not read (not answerable)
	MCPAuditReasonNotForAI = "not_for_ai"
)

// MCPAuditToolRequest is the Tool of a request refused before its message
// was read (the token was refused).
const MCPAuditToolRequest = "request"

// MCPKeyRefusal is a refused request whose MCP token is known (an existing
// token row): who it was, for the audit log. Refusals of unknown tokens and
// of malformed requests are only logged.
type MCPKeyRefusal struct {
	TokenID string
	UserID  string
	KBID    string
	// Reason: an MCPAuditReason* code
	Reason string
}

// MCPKeyRefusalKey is the echo context key under which AuthorizeMCP leaves
// an MCPKeyRefusal when it refuses a known token.
const MCPKeyRefusalKey = "mcp_key_refusal"

const (
	// MCPAuditRetention: rows older than this are deleted by the daily
	// cleanup (consumer cron)
	MCPAuditRetention = 180 * 24 * time.Hour
	// MCPAuditUserAgentMax: user agents are cut to this many bytes
	MCPAuditUserAgentMax = 255
)
