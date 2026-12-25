package domain

import (
	"errors"
	"fmt"
	"time"
)

// MCPReader is a signed-in reader as the login session names them. All three
// have to match the visitor identity (table auths): the id alone can be handed
// out again (AuthRepo.DeleteAuth).
type MCPReader struct {
	KBID        string
	AuthID      uint
	WecomUserID string
}

// MCPReaderToken is a reader's personal key for the read-only MCP service of
// one knowledge base. Only the SHA-256 of the key is stored; the key itself is
// returned once, when it is created.
type MCPReaderToken struct {
	ID     string `json:"id" gorm:"column:id;primaryKey"`
	KBID   string `json:"kb_id" gorm:"column:kb_id"`
	AuthID uint   `json:"-" gorm:"column:auth_id"`
	// WecomUserID: the reader's WeCom userid
	WecomUserID string `json:"wecom_userid" gorm:"column:wecom_userid"`
	// Name: what the reader called it, e.g. "办公电脑"
	Name string `json:"name" gorm:"column:name"`
	// TokenHash: hex SHA-256 of the whole key; never returned
	TokenHash string `json:"-" gorm:"column:token_hash"`
	// TokenPrefix: the first characters of the key, to tell keys apart
	TokenPrefix string `json:"token_prefix" gorm:"column:token_prefix"`
	// ExpiresAt: the key is refused from this moment on
	ExpiresAt time.Time `json:"expires_at" gorm:"column:expires_at"`
	// RevokedAt: when it was revoked; nil while not revoked
	RevokedAt *time.Time `json:"revoked_at" gorm:"column:revoked_at"`
	// RevokedBy: "auth:<id>" for the reader, else the console account; nil
	// when the system did it (reader or knowledge base deleted)
	RevokedBy *string `json:"-" gorm:"column:revoked_by"`
	// LastUsedAt / LastUsedIP: the last accepted request; nil when never used
	LastUsedAt *time.Time `json:"last_used_at" gorm:"column:last_used_at"`
	LastUsedIP *string    `json:"last_used_ip" gorm:"column:last_used_ip"`
	CreatedAt  time.Time  `json:"created_at" gorm:"column:created_at"`
}

// MCPReaderActor names a reader in revoked_by and in the MCP audit log.
func MCPReaderActor(authID uint) string { return fmt.Sprintf("auth:%d", authID) }

// Actor: see MCPReaderActor.
func (t *MCPReaderToken) Actor() string { return MCPReaderActor(t.AuthID) }

func (MCPReaderToken) TableName() string { return "mcp_reader_tokens" }

// Status of the key at now. An active key can still be refused, see
// usecase.MCPReaderUsecase.Authenticate.
func (t *MCPReaderToken) Status(now time.Time) MCPTokenStatus {
	return mcpKeyStatus(t.RevokedAt, t.ExpiresAt, now)
}

// MCPReaderSetting: whether readers may use the read-only MCP service of a
// knowledge base. No row means off.
type MCPReaderSetting struct {
	KBID      string    `gorm:"column:kb_id;primaryKey"`
	Enabled   bool      `gorm:"column:enabled"`
	UpdatedBy string    `gorm:"column:updated_by"`
	UpdatedAt time.Time `gorm:"column:updated_at"`
}

func (MCPReaderSetting) TableName() string { return "mcp_reader_settings" }

// MCPReaderAuthRow is a key with what deciding on a request needs, read in one
// query.
type MCPReaderAuthRow struct {
	MCPReaderToken
	// ReaderFound: the visitor identity still belongs to the same person
	ReaderFound bool
	// Enabled: the switch of the knowledge base
	Enabled bool
	// Access: login settings of the knowledge base; nil once it was deleted
	Access *AccessSettings
}

// MCPReaderCaller is who makes a call of the readers' MCP service. UserID is
// MCPReaderActor(AuthID).
type MCPReaderCaller struct {
	MCPCaller
	AuthID uint
	// BaseURL: address of the knowledge base's site, for links
	BaseURL string
}

// MCPReaderTokenItem is a key as listed (never with the key itself).
type MCPReaderTokenItem struct {
	MCPReaderToken
	// ReaderName: the reader's WeCom name ("" once the identity was deleted)
	ReaderName string `json:"reader_name" gorm:"column:reader_name"`
	// Status: active, expired or revoked at the time of the list
	Status MCPTokenStatus `json:"status" gorm:"-"`
	// MemberInactive: when last checked, the member behind an active key had
	// left the company, was disabled or was not allowed any more; only in the
	// list of the console. false when there was no check.
	MemberInactive bool `json:"member_inactive" gorm:"-"`
}

// MCPReaderKeysResp is what a reader sees of their keys.
type MCPReaderKeysResp struct {
	// Enabled: keys can be created and used now
	Enabled bool `json:"enabled"`
	// HostServed: /mcp accepts keys on the host of this request; if not, use
	// the address in the settings of the knowledge base
	HostServed bool                  `json:"host_served"`
	Keys       []*MCPReaderTokenItem `json:"keys"`
}

// MCPReaderKeyCreateReq creates a key for the signed-in reader.
type MCPReaderKeyCreateReq struct {
	// Name: 1 to 64 characters
	Name string `json:"name"`
	// ExpiresInDays: 30, 60 or 90; 0 or absent means 90
	ExpiresInDays int `json:"expires_in_days" enums:"30,60,90"`
}

// MCPReaderKeyCreateResp is the new key. Token is returned here only: it is
// not stored and cannot be shown again.
type MCPReaderKeyCreateResp struct {
	MCPReaderTokenItem
	// Token: the secret, "pwread_..."
	Token string `json:"token"`
}

// MCPReaderKeyRevokeReq revokes one of the reader's own keys.
type MCPReaderKeyRevokeReq struct {
	ID string `json:"id" validate:"required"`
}

// MCPReaderSettingReq names a knowledge base.
type MCPReaderSettingReq struct {
	KBID string `json:"kb_id" query:"kb_id" validate:"required"`
}

// MCPReaderSettingResp is the switch of a knowledge base.
type MCPReaderSettingResp struct {
	Enabled bool `json:"enabled"`
	// ServiceEnabled: false when the deployment switched it off for every
	// knowledge base (MCP_READER_ENABLED)
	ServiceEnabled bool `json:"service_enabled"`
	// WecomLogin: readers sign in with WeCom, without which it cannot be used
	WecomLogin bool `json:"wecom_login"`
}

// UpdateMCPReaderSettingReq switches it on or off.
type UpdateMCPReaderSettingReq struct {
	KBID    string `json:"kb_id" validate:"required"`
	Enabled *bool  `json:"enabled" validate:"required"`
}

// MCPReaderKBKeysReq lists the keys of every reader of a knowledge base.
type MCPReaderKBKeysReq struct {
	KBID string `json:"kb_id" query:"kb_id" validate:"required"`
	Pager
}

// MCPReaderKBKeysResp is one page of them, usable ones first.
type MCPReaderKBKeysResp struct {
	Data  []*MCPReaderTokenItem `json:"data"`
	Total int64                 `json:"total"`
	// Active: how many are neither revoked nor expired
	Active int64 `json:"active"`
}

// MCPReaderKBRevokeReq revokes one key of a knowledge base.
type MCPReaderKBRevokeReq struct {
	KBID string `json:"kb_id" validate:"required"`
	ID   string `json:"id" validate:"required"`
}

// MCPReaderKBRevokeAllReq revokes every key of a knowledge base.
type MCPReaderKBRevokeAllReq struct {
	KBID string `json:"kb_id" validate:"required"`
}

// Errors shown to the caller as they are.
var (
	ErrMCPReaderOff         = errors.New("管理员已关闭这个功能")
	ErrMCPReaderServiceOff  = errors.New("由部署配置关闭（MCP_READER_ENABLED=false），要开启请联系部署管理员")
	ErrMCPReaderNeedsWecom  = errors.New("需要先在「访问认证」里把登录方式设为企业微信登录，其他登录方式暂不支持")
	ErrMCPReaderNotSignedIn = errors.New("请重新用企业微信登录")
	ErrMCPReaderKeyLimit    = errors.New("最多同时使用 3 把密钥，请先吊销不用的")
	ErrMCPReaderKeyNotFound = errors.New("密钥不存在")
	ErrMCPReaderKeyName     = errors.New("名称须为 1 到 64 个字")
	ErrMCPReaderKeyDays     = errors.New("有效期只能是 30、60 或 90 天")
	ErrMCPReaderKBNotFound  = errors.New("知识库不存在")
)
