package domain

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"strings"
	"time"

	"github.com/chaitin/panda-wiki/consts"
)

// APIToken lets a program call the admin console's API on one knowledge
// base. It is not a question-answering key (OpenAIAPIBotSettings) and not a
// personal MCP token (MCPToken).
type APIToken struct {
	ID   string `json:"id" gorm:"primaryKey"`
	Name string `json:"name" gorm:"not null"`
	// UserID: the account that created it; the token never does more than
	// this account may do at the time of each request
	UserID string `json:"user_id" gorm:"not null"`
	// Token: StoredAPIToken of the token, never the token itself; only
	// tokens written before hashing are still stored as they are. Never
	// returned.
	Token string `json:"-" gorm:"uniqueIndex;not null"`
	// KbId: the only knowledge base the token is valid for
	KbId string `json:"kb_id" gorm:"not null"`
	// Permission: at most what the creator had when it was set
	Permission consts.UserKBPermission `json:"permission" gorm:"not null"`
	CreatedAt  time.Time               `json:"created_at"`
	UpdatedAt  time.Time               `json:"updated_at"`
}

func (APIToken) TableName() string {
	return "api_tokens"
}

// APITokenUse is the last accepted request of an API token, written at most
// once a minute per token. A token without a row was never used (or only
// before this table existed).
type APITokenUse struct {
	TokenID    string    `gorm:"column:token_id;primaryKey"`
	LastUsedAt time.Time `gorm:"column:last_used_at"`
	LastUsedIP string    `gorm:"column:last_used_ip"`
}

func (APITokenUse) TableName() string { return "api_token_uses" }

const (
	// APITokenPrefix starts every token created by this build.
	APITokenPrefix = "pwapi_"
	// apiTokenHashPrefix starts the stored form of such a token:
	// "sha256.<hex sha-256 of the token>.<its last 4 characters>". The dots
	// matter: an image older than this format takes a bearer with a dot for
	// a login session, so neither a token of this build (not found) nor its
	// stored form (not a session) lets anyone in there.
	apiTokenHashPrefix = "sha256."
	apiTokenTailLen    = 4
)

// IsAPIToken reports whether s looks like a token created by this build.
func IsAPIToken(s string) bool { return strings.HasPrefix(s, APITokenPrefix) }

// StoredAPIToken returns what api_tokens.token holds for the token raw. A
// token without APITokenPrefix was made by an older build and is stored as
// it is.
func StoredAPIToken(raw string) string {
	if !IsAPIToken(raw) {
		return raw
	}
	sum := sha256.Sum256([]byte(raw))
	tail := raw[max(len(APITokenPrefix), len(raw)-apiTokenTailLen):]
	return apiTokenHashPrefix + hex.EncodeToString(sum[:]) + "." + tail
}

// APITokenTail returns the last characters of the token behind a stored
// value, to tell tokens apart, and whether it is stored unhashed (made by
// an older build). Nothing is shown of a short unhashed token.
func APITokenTail(stored string) (tail string, legacy bool) {
	if rest, ok := strings.CutPrefix(stored, apiTokenHashPrefix); ok {
		_, tail, _ = strings.Cut(rest, ".")
		return tail, false
	}
	if len(stored) < 4*apiTokenTailLen {
		return "", true
	}
	return stored[len(stored)-apiTokenTailLen:], true
}

// APITokenGrantable reports whether an API token may carry perm.
func APITokenGrantable(perm consts.UserKBPermission) bool {
	switch perm {
	case consts.UserKBPermissionFullControl, consts.UserKBPermissionDocManage, consts.UserKBPermissionDataOperate:
		return true
	}
	return false
}

// EffectiveAPITokenPerm is what a token carrying token may do while its
// creator has creator on the knowledge base (full control for a system
// administrator, empty when not a member): the lower of the two, and
// nothing when neither covers the other.
func EffectiveAPITokenPerm(token, creator consts.UserKBPermission) consts.UserKBPermission {
	switch {
	case !APITokenGrantable(token) || !APITokenGrantable(creator):
		return consts.UserKBPermissionNull
	case KBPermCovers(creator, token):
		return token
	case token == consts.UserKBPermissionFullControl:
		return creator
	}
	return consts.UserKBPermissionNull
}

// APITokenAuthRow is a token with what deciding on a request needs.
type APITokenAuthRow struct {
	APIToken
	// CreatorPerm: the creator's current permission on the knowledge base
	// (full control for a system administrator; empty when not a member or
	// when the account or the knowledge base no longer exists)
	CreatorPerm consts.UserKBPermission
	// LastUsedAt: nil when never used
	LastUsedAt *time.Time
}

// APITokenListRow is a token with its creator and last use, as read for the
// list.
type APITokenListRow struct {
	APIToken
	CreatorPerm consts.UserKBPermission
	// UserAccount: "" once the account was deleted
	UserAccount string
	// UserName: the creator's WeCom name ("" for local accounts)
	UserName   string
	LastUsedAt *time.Time
	LastUsedIP string
}

// API token errors shown to the caller as they are.
var (
	ErrAPITokenNotFound    = errors.New("API Token 不存在")
	ErrAPITokenLimit       = errors.New("这个知识库的 API Token 已达上限，请先删除不用的")
	ErrAPITokenPermission  = errors.New("API Token 的权限不能超过创建人在该知识库的当前权限")
	ErrAPITokenInvalidPerm = errors.New("API Token 的权限只能是完全控制、文档管理或数据运营")
	ErrAPITokenInvalidName = errors.New("名称须为 1 到 64 个字")
)

// CtxAuthInfo is who sent a request, as the middleware in front found out.
type CtxAuthInfo struct {
	// IsToken: an API token or a personal MCP token, not a login
	IsToken    bool
	Permission consts.UserKBPermission
	// UserId: the account, for a token its creator
	UserId string
	// KBId, TokenID: of tokens only; which knowledge base it is for, and
	// which one of its creator's tokens it is (APIToken.ID, MCPToken.ID)
	KBId    string
	TokenID string
}

type contextKey string

const (
	CtxAuthInfoKey contextKey = "ctx_auth_info"
)

func GetAuthInfoFromCtx(c context.Context) *CtxAuthInfo {
	v := c.Value(CtxAuthInfoKey)
	if v == nil {
		return nil
	}
	ctxAuthInfo, ok := v.(*CtxAuthInfo)
	if !ok {
		return nil
	}
	return ctxAuthInfo
}
