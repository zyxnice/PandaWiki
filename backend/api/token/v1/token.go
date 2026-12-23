package v1

import (
	"time"

	"github.com/chaitin/panda-wiki/consts"
)

// API tokens let a program call the admin console's API on one knowledge
// base ("Authorization: Bearer pwapi_..."). They are managed by signed-in
// people with full control of the knowledge base, never by a token.

type APITokenCreateReq struct {
	KBID string `json:"kb_id" validate:"required"`
	// Name: 1 to 64 characters, what the token is for
	Name string `json:"name" validate:"required,max=64"`
	// Permission: full_control, doc_manage or data_operate
	Permission consts.UserKBPermission `json:"permission" validate:"required,oneof=full_control doc_manage data_operate"`
}

// APITokenCreateResp is the new token. Token is returned here only: only its
// SHA-256 is stored and it cannot be shown again.
type APITokenCreateResp struct {
	ID    string `json:"id"`
	Token string `json:"token"`
}

type APITokenListReq struct {
	KBID string `json:"kb_id" query:"kb_id" validate:"required"`
}

// APITokenListItem is a token as listed, never with the token itself.
type APITokenListItem struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	// TokenTail: the last 4 characters of the token ("" for a short token
	// made by an older build)
	TokenTail string `json:"token_tail"`
	// Legacy: made by an older build and stored unhashed; it still works, a
	// new one should replace it
	Legacy bool `json:"legacy"`
	// Permission: what the token was given
	Permission consts.UserKBPermission `json:"permission"`
	// EffectivePermission: what it may do now, at most the creator's current
	// permission; "" when it is refused because the creator has none left
	EffectivePermission consts.UserKBPermission `json:"effective_permission"`
	// UserID / UserAccount / UserName: the creator; the account is "" once
	// it was deleted, the name is the WeCom name ("" for local accounts)
	UserID      string `json:"user_id"`
	UserAccount string `json:"user_account"`
	UserName    string `json:"user_name"`
	// LastUsedAt: accurate to a minute; null when never used
	LastUsedAt *time.Time `json:"last_used_at"`
	LastUsedIP string     `json:"last_used_ip"`
	CreatedAt  time.Time  `json:"created_at"`
	UpdatedAt  time.Time  `json:"updated_at"`
}

type APITokenUpdateReq struct {
	ID   string `json:"id" validate:"required"`
	KBID string `json:"kb_id" validate:"required"`
	// Name: 1 to 64 characters; unchanged when absent
	Name *string `json:"name" validate:"omitempty,min=1,max=64"`
	// Permission: at most the creator's current permission; unchanged when
	// absent
	Permission *consts.UserKBPermission `json:"permission" validate:"omitempty,oneof=full_control doc_manage data_operate"`
}

type APITokenDeleteReq struct {
	ID   string `json:"id" query:"id" validate:"required"`
	KBID string `json:"kb_id" query:"kb_id" validate:"required"`
}
