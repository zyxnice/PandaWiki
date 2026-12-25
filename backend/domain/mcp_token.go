package domain

import (
	"context"
	"errors"
	"time"

	"github.com/chaitin/panda-wiki/consts"
)

// MCPToken is a personal token for the MCP endpoint (Claude Code, Codex): it
// acts for one account on one knowledge base. Only the SHA-256 of the token
// is stored; the token itself is returned once, when it is created.
type MCPToken struct {
	// ID: uuid
	ID string `json:"id" gorm:"column:id;primaryKey"`
	// UserID: the account the token acts for (its creator)
	UserID string `json:"user_id" gorm:"column:user_id"`
	// KBID: the only knowledge base the token is valid for
	KBID string `json:"kb_id" gorm:"column:kb_id"`
	// Name: what the creator called it, e.g. "Claude Code 笔记本"
	Name string `json:"name" gorm:"column:name"`
	// TokenHash: hex SHA-256 of the whole token; never returned
	TokenHash string `json:"-" gorm:"column:token_hash"`
	// TokenPrefix: the first characters of the token, to tell tokens apart
	TokenPrefix string `json:"token_prefix" gorm:"column:token_prefix"`
	// Permission: doc_manage or full_control; never more than the creator
	// has on the knowledge base at the time of each request
	Permission consts.UserKBPermission `json:"permission" gorm:"column:permission"`
	// ExpiresAt: the token is refused from this moment on
	ExpiresAt time.Time `json:"expires_at" gorm:"column:expires_at"`
	// RevokedAt: when it was revoked; nil while not revoked
	RevokedAt *time.Time `json:"revoked_at" gorm:"column:revoked_at"`
	// RevokedBy: the account that revoked it; nil when not revoked or revoked
	// by the system (the creator left the corp, was removed from the
	// knowledge base, was deleted, or the knowledge base was deleted)
	RevokedBy *string `json:"-" gorm:"column:revoked_by"`
	// LastUsedAt / LastUsedIP: the last accepted request, written at most
	// once a minute; nil when never used
	LastUsedAt *time.Time `json:"last_used_at" gorm:"column:last_used_at"`
	LastUsedIP *string    `json:"last_used_ip" gorm:"column:last_used_ip"`
	CreatedAt  time.Time  `json:"created_at" gorm:"column:created_at"`
}

func (MCPToken) TableName() string { return "mcp_tokens" }

// MCPTokenStatus is how a token stands at the time of the list.
type MCPTokenStatus string

const (
	MCPTokenStatusActive  MCPTokenStatus = "active"  // neither revoked nor expired
	MCPTokenStatusExpired MCPTokenStatus = "expired" // past expires_at, not revoked
	MCPTokenStatusRevoked MCPTokenStatus = "revoked" // revoked (whether expired or not)
)

// Status of the token at now. An active token can still be refused when its
// creator lost the account or the permission.
func (t *MCPToken) Status(now time.Time) MCPTokenStatus {
	return mcpKeyStatus(t.RevokedAt, t.ExpiresAt, now)
}

func mcpKeyStatus(revokedAt *time.Time, expiresAt, now time.Time) MCPTokenStatus {
	switch {
	case revokedAt != nil:
		return MCPTokenStatusRevoked
	case !now.Before(expiresAt):
		return MCPTokenStatusExpired
	}
	return MCPTokenStatusActive
}

// MCPTokenGrantable reports whether an MCP token may carry perm: document
// management or full control (data operation has no MCP tools).
func MCPTokenGrantable(perm consts.UserKBPermission) bool {
	return perm == consts.UserKBPermissionDocManage || perm == consts.UserKBPermissionFullControl
}

// KBPermCovers reports whether a member with permission have on a knowledge
// base may do what want allows (full control covers every permission).
func KBPermCovers(have, want consts.UserKBPermission) bool {
	if have == consts.UserKBPermissionNull {
		return false
	}
	return have == consts.UserKBPermissionFullControl || have == want
}

// MCPTokenAuthRow is a token with what deciding on a request needs from the
// creator: their role, whether the knowledge base still exists, and their
// permission on it (empty when not a member).
type MCPTokenAuthRow struct {
	MCPToken
	UserFound bool
	UserRole  consts.UserRole
	KBFound   bool
	KBPerm    consts.UserKBPermission
}

// MCPTokenListItem is a token as listed (never with the token itself).
type MCPTokenListItem struct {
	MCPToken
	// KBName: name of the knowledge base ("" once it was deleted)
	KBName string `json:"kb_name" gorm:"column:kb_name"`
	// UserAccount: the creator's account ("" once it was deleted); WeCom
	// accounts are "wecom:<userid>"
	UserAccount string `json:"user_account" gorm:"column:user_account"`
	// UserName: the creator's WeCom name ("" for local accounts)
	UserName string `json:"user_name" gorm:"column:user_name"`
	// Status: active, expired or revoked at the time of the list
	Status MCPTokenStatus `json:"status" gorm:"-"`
}

// MCPTokenCreateReq creates a token for the caller.
type MCPTokenCreateReq struct {
	// KBID: the knowledge base; the caller needs at least Permission on it
	KBID string `json:"kb_id" validate:"required"`
	// Name: 1 to 64 characters
	Name string `json:"name" validate:"required,max=64"`
	// Permission: doc_manage or full_control, at most the caller's own
	Permission consts.UserKBPermission `json:"permission" validate:"required,oneof=doc_manage full_control"`
	// ExpiresInDays: 1 to 90; 0 or absent means 30
	ExpiresInDays int `json:"expires_in_days" validate:"min=0,max=90"`
}

// MCPTokenCreateResp is the new token. Token is returned here only: it is
// not stored and cannot be shown again.
type MCPTokenCreateResp struct {
	MCPTokenListItem
	// Token: the secret, e.g. "pwmcp_..."; sent as "Authorization: Bearer"
	Token string `json:"token"`
}

// MCPTokenRevokeReq revokes one of the caller's own tokens.
type MCPTokenRevokeReq struct {
	ID string `json:"id" validate:"required"`
}

// MCPTokenKBListReq lists every token of a knowledge base (full control or
// system administrators).
type MCPTokenKBListReq struct {
	KBID string `json:"kb_id" query:"kb_id" validate:"required"`
}

// MCPTokenKBRevokeReq revokes any token of a knowledge base (full control or
// system administrators).
type MCPTokenKBRevokeReq struct {
	KBID string `json:"kb_id" validate:"required"`
	ID   string `json:"id" validate:"required"`
}

// MCP token errors shown to the caller as they are.
var (
	ErrMCPTokenNotFound     = errors.New("MCP 密钥不存在")
	ErrMCPTokenLimit        = errors.New("这个知识库下你的有效 MCP 密钥已达上限，请先吊销不用的")
	ErrMCPTokenUserLimit    = errors.New("你在所有知识库的有效 MCP 密钥合计已达上限，请先吊销不用的")
	ErrMCPTokenPermission   = errors.New("MCP 密钥的权限不能超过你在该知识库的当前权限")
	ErrMCPTokenKBNotFound   = errors.New("知识库不存在")
	ErrMCPTokenInvalidPerm  = errors.New("MCP 密钥的权限只能是文档管理或完全控制")
	ErrMCPTokenInvalidValid = errors.New("有效期须为 1 到 90 天")
)

// MCPAuthInfo is the token behind an MCP request, set by the MCP
// authentication middleware next to CtxAuthInfo (for audit).
type MCPAuthInfo struct {
	TokenID    string
	UserID     string
	KBID       string
	Permission consts.UserKBPermission
}

const CtxMCPAuthInfoKey contextKey = "ctx_mcp_auth_info"

// GetMCPAuthInfoFromCtx returns the MCP token of the request, nil outside
// the MCP endpoint.
func GetMCPAuthInfoFromCtx(c context.Context) *MCPAuthInfo {
	v, _ := c.Value(CtxMCPAuthInfoKey).(*MCPAuthInfo)
	return v
}
