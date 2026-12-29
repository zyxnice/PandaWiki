package domain

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/chaitin/panda-wiki/consts"
)

// Rules of external share links (docs/adr/ADR-0002-external-share-links.md).
// They are kept together here so that they are easy to find and change.
const (
	// ShareLinkPasswordMin / Max: length of a password typed by hand.
	ShareLinkPasswordMin = 6
	ShareLinkPasswordMax = 32
	// ShareLinkPasswordMaxBytes: bcrypt uses no more than 72 bytes (a
	// Chinese character takes 3)
	ShareLinkPasswordMaxBytes = 72
	// ShareLinkSecretMinLen: JWT_SECRET needs at least this many
	// characters for share links (the keys of tokens and sessions)
	ShareLinkSecretMinLen = 32
	// ShareLinkMaxLifetime: the latest expiry that can be chosen.
	ShareLinkMaxLifetime = 10 * 365 * 24 * time.Hour
	// ShareLinkSessionTTL: how long a password (or an anonymous link) is
	// remembered by the browser; never longer than the link lives.
	ShareLinkSessionTTL = 24 * time.Hour
	// ShareLinkExpiringSoon: an active link expiring within this time is
	// shown as "即将到期" (not 7 days: the default link of 7 days would be
	// "expiring" from the start and the warning ignored).
	ShareLinkExpiringSoon = 3 * 24 * time.Hour
	// ShareLinkMaxPerKB: links of one knowledge base (disabled and expired
	// ones included, deleted ones not).
	ShareLinkMaxPerKB = 1000
	// ShareLinkVisitRetention: how long the visits are kept.
	ShareLinkVisitRetention = 90 * 24 * time.Hour
	// Wrong passwords: per client address and link within the first window,
	// per link in total within the second. Beyond, every try is refused
	// until the window passes.
	ShareLinkClientFailures      = 5
	ShareLinkClientFailureWindow = 15 * time.Minute
	ShareLinkLinkFailures        = 30
	ShareLinkLinkFailureWindow   = time.Hour
	// ShareLinkSessionCookies: how many share sessions a request for a file
	// is checked against.
	ShareLinkSessionCookies = 10
)

// ShareLinkReach is how far a published folder or document is open, as far
// as share links care.
type ShareLinkReach int

const (
	// ShareLinkReachOpen: open to everybody in the navigation and to open
	// ("完全开放"); shown by every link
	ShareLinkReachOpen ShareLinkReach = iota
	// ShareLinkReachPartial: open only to some members ("部分开放"), nothing
	// closed; shown only by links with IncludePartial
	ShareLinkReachPartial
	// ShareLinkReachClosed: hidden or closed to everybody ("完全禁止"); never
	// shown to outsiders
	ShareLinkReachClosed
)

// ShareLinkReachOf is the reach of live permissions p: closed when it is
// closed in the navigation or to open, partial when it is partial in either.
func ShareLinkReachOf(p NodePermissions) ShareLinkReach {
	switch {
	case p.Visible == consts.NodeAccessPermClosed || p.Visitable == consts.NodeAccessPermClosed:
		return ShareLinkReachClosed
	case p.Visible == consts.NodeAccessPermOpen && p.Visitable == consts.NodeAccessPermOpen:
		return ShareLinkReachOpen
	case p.Visible == consts.NodeAccessPermPartial || p.Visitable == consts.NodeAccessPermPartial:
		return ShareLinkReachPartial
	}
	return ShareLinkReachClosed // a value this version does not know
}

// ShareLinkShareable reports whether a published folder or document with
// live permissions p may be shown through a link: open ones always, partial
// ones only by a link with includePartial, closed ones never. Everything
// below a folder that is not shown is not shown either.
func ShareLinkShareable(p NodePermissions, includePartial bool) bool {
	switch ShareLinkReachOf(p) {
	case ShareLinkReachOpen:
		return true
	case ShareLinkReachPartial:
		return includePartial
	}
	return false
}

// ShareLink is a link that opens one folder (and what is published below
// it) or one document of a knowledge base without its front-end login.
type ShareLink struct {
	// ID: 32 hex characters; names the session cookie, never the token
	ID   string `json:"id" gorm:"column:id;primaryKey"`
	KBID string `json:"kb_id" gorm:"column:kb_id"`
	// NodeID: the shared folder or document
	NodeID string `json:"node_id" gorm:"column:node_id"`
	// NodeName, NodeType: of the node when the link was created, shown once
	// it is gone
	NodeName string   `json:"node_name" gorm:"column:node_name"`
	NodeType NodeType `json:"node_type" gorm:"column:node_type"`
	// TokenHash: hex SHA-256 of the token; never returned
	TokenHash string `json:"-" gorm:"column:token_hash"`
	// TokenPrefix: the first ShareLinkTokenPrefixLen characters, to tell
	// links apart in lists and logs
	TokenPrefix string `json:"token_prefix" gorm:"column:token_prefix"`
	// TokenCipher: the token sealed with ShareLinkKeys, for copying the link
	// again; "" when it could not be sealed
	TokenCipher string `json:"-" gorm:"column:token_cipher"`
	// PasswordHash: bcrypt of the password; "" = anonymous
	PasswordHash string `json:"-" gorm:"column:password_hash"`
	// PasswordCipher: the password sealed with ShareLinkKeys, for copying it
	// again; "" for anonymous links or when it could not be sealed
	PasswordCipher string `json:"-" gorm:"column:password_cipher"`
	// ExpiresAt: refused from this moment on; nil = permanent
	ExpiresAt *time.Time `json:"expires_at" gorm:"column:expires_at"`
	// IncludePartial: full control (or a system administrator) chose to
	// show content open only to some members ("部分开放") through this link;
	// only its own scope. "完全禁止" is shown by no link. Only full control
	// and system administrators change, enable or copy such a link.
	IncludePartial bool `json:"include_partial" gorm:"column:include_partial"`
	// DisabledAt / DisabledBy: when and by whom it was disabled; nil while
	// enabled
	DisabledAt *time.Time `json:"disabled_at" gorm:"column:disabled_at"`
	DisabledBy string     `json:"-" gorm:"column:disabled_by"`
	// SessionVersion is raised to end every session opened before: on a
	// change of the password or the access, on disabling and enabling.
	SessionVersion int64  `json:"-" gorm:"column:session_version"`
	CreatorID      string `json:"creator_id" gorm:"column:creator_id"`
	// CreatorAccount: the account of the creator when the link was created,
	// shown once the account is deleted
	CreatorAccount string `json:"-" gorm:"column:creator_name"`
	UpdatedBy      string `json:"-" gorm:"column:updated_by"`
	// VisitCount: documents opened through the link
	VisitCount int64 `json:"visit_count" gorm:"column:visit_count"`
	// PasswordFailures: wrong passwords typed
	PasswordFailures int64      `json:"password_failures" gorm:"column:password_failures"`
	LastVisitedAt    *time.Time `json:"last_visited_at" gorm:"column:last_visited_at"`
	CreatedAt        time.Time  `json:"created_at" gorm:"column:created_at"`
	UpdatedAt        time.Time  `json:"updated_at" gorm:"column:updated_at"`
}

func (ShareLink) TableName() string { return "share_links" }

// HasPassword: the link asks for a password.
func (l *ShareLink) HasPassword() bool { return l.PasswordHash != "" }

// Expired: at now.
func (l *ShareLink) Expired(now time.Time) bool {
	return l.ExpiresAt != nil && !now.Before(*l.ExpiresAt)
}

// ShareLinkSetting: whether a knowledge base allows share links. No row
// means off.
type ShareLinkSetting struct {
	KBID      string    `gorm:"column:kb_id;primaryKey"`
	Enabled   bool      `gorm:"column:enabled"`
	UpdatedBy string    `gorm:"column:updated_by"`
	UpdatedAt time.Time `gorm:"column:updated_at"`
}

func (ShareLinkSetting) TableName() string { return "share_link_settings" }

// ShareLinkVisitKind is what a visit was.
type ShareLinkVisitKind string

const (
	// ShareLinkVisitView: a folder or document was opened
	ShareLinkVisitView ShareLinkVisitKind = "view"
	// ShareLinkVisitWrongPassword: a wrong password was typed
	ShareLinkVisitWrongPassword ShareLinkVisitKind = "wrong_password"
)

// ShareLinkVisit is one entry of the visits of a link, kept
// ShareLinkVisitRetention.
type ShareLinkVisit struct {
	ID     int64              `json:"-" gorm:"column:id;primaryKey;autoIncrement"`
	LinkID string             `json:"link_id" gorm:"column:link_id"`
	KBID   string             `json:"-" gorm:"column:kb_id"`
	Kind   ShareLinkVisitKind `json:"kind" gorm:"column:kind"`
	// NodeID: the folder or document opened, "" for a wrong password
	NodeID string `json:"node_id" gorm:"column:node_id"`
	// IP: the client address as the trusted proxies tell it
	IP string `json:"ip,omitempty" gorm:"column:ip"`
	// Browser: ShareLinkBrowser of the User-Agent
	Browser string `json:"browser" gorm:"column:browser"`
	// UserAgent: its first 255 characters
	UserAgent string    `json:"user_agent" gorm:"column:user_agent"`
	CreatedAt time.Time `json:"created_at" gorm:"column:created_at"`
}

func (ShareLinkVisit) TableName() string { return "share_link_visits" }

// ShareLinkAction is what was done to a link.
type ShareLinkAction string

const (
	ShareLinkActionCreate  ShareLinkAction = "create"
	ShareLinkActionUpdate  ShareLinkAction = "update"
	ShareLinkActionDisable ShareLinkAction = "disable"
	ShareLinkActionEnable  ShareLinkAction = "enable"
	ShareLinkActionDelete  ShareLinkAction = "delete"
	// ShareLinkActionSwitch: the switch of the knowledge base (LinkID "")
	ShareLinkActionSwitch ShareLinkAction = "switch"
)

// ShareLinkAudit records who did what to a link; kept after the link is
// deleted. Never holds the token or the password.
type ShareLinkAudit struct {
	ID          string          `json:"id" gorm:"column:id;primaryKey"`
	KBID        string          `json:"kb_id" gorm:"column:kb_id"`
	LinkID      string          `json:"link_id" gorm:"column:link_id"`
	NodeID      string          `json:"node_id" gorm:"column:node_id"`
	NodeName    string          `json:"node_name" gorm:"column:node_name"`
	TokenPrefix string          `json:"token_prefix" gorm:"column:token_prefix"`
	Action      ShareLinkAction `json:"action" gorm:"column:action"`
	// Detail: JSON of a ShareLinkAuditDetail
	Detail    string    `json:"-" gorm:"column:detail"`
	ActorID   string    `json:"actor_id" gorm:"column:actor_id"`
	CreatedAt time.Time `json:"created_at" gorm:"column:created_at"`
}

func (ShareLinkAudit) TableName() string { return "share_link_audits" }

// ShareLinkStatus is the state of a link as the overview shows it.
type ShareLinkStatus string

const (
	ShareLinkStatusActive   ShareLinkStatus = "active"
	ShareLinkStatusExpiring ShareLinkStatus = "expiring"
	ShareLinkStatusExpired  ShareLinkStatus = "expired"
	ShareLinkStatusDisabled ShareLinkStatus = "disabled"
	// ShareLinkStatusSwitchedOff: the knowledge base no longer allows share
	// links (or its site is closed)
	ShareLinkStatusSwitchedOff ShareLinkStatus = "switched_off"
	// ShareLinkStatusUnavailable: the folder or document was deleted, is not
	// published or not shareable any more
	ShareLinkStatusUnavailable ShareLinkStatus = "unavailable"
	// ShareLinkStatusUnknown: what the link shows could not be worked out
	// just now (looking up the documents moved about failed or took too
	// long); VisibleDocs is then 0 and means nothing. Whether the link
	// opens does not depend on it. Disabled, expired and switched off come
	// first.
	ShareLinkStatusUnknown ShareLinkStatus = "unknown"
)

// ShareLinkAccess: how a link is opened.
type ShareLinkAccess string

const (
	ShareLinkAccessPassword  ShareLinkAccess = "password"
	ShareLinkAccessAnonymous ShareLinkAccess = "anonymous"
)

// ---- console requests and responses ----

// ShareLinkKBReq names a knowledge base.
type ShareLinkKBReq struct {
	KBID string `json:"kb_id" query:"kb_id" validate:"required"`
}

// ShareLinkSettingResp is the switch of a knowledge base.
type ShareLinkSettingResp struct {
	// Enabled: share links of the knowledge base open
	Enabled bool `json:"enabled"`
	// Available: false when the JWT_SECRET of the deployment cannot be used
	// (ShareLinkSecretProblem), without which links can neither be created
	// nor opened
	Available bool `json:"available"`
	// Unavailable: why not Available ("" when it is), for the console
	Unavailable string `json:"unavailable"`
	// CanChange: the caller may switch it (full control)
	CanChange bool `json:"can_change"`
	// CanSeeIP: the caller sees the addresses of the visits
	CanSeeIP bool `json:"can_see_ip"`
}

// UpdateShareLinkSettingReq switches share links of a knowledge base on or off.
type UpdateShareLinkSettingReq struct {
	KBID    string `json:"kb_id" validate:"required"`
	Enabled *bool  `json:"enabled" validate:"required"`
}

// ShareLinkPreviewReq asks what sharing node_id would show.
type ShareLinkPreviewReq struct {
	KBID   string `json:"kb_id" query:"kb_id" validate:"required"`
	NodeID string `json:"node_id" query:"node_id" validate:"required"`
}

// ShareLinkPreviewResp is what a link to the node would show now.
type ShareLinkPreviewResp struct {
	NodeID string   `json:"node_id"`
	Name   string   `json:"name"`
	Type   NodeType `json:"type"`
	// Shareable: the caller can create a link; Reason says why not otherwise
	Shareable bool   `json:"shareable"`
	Reason    string `json:"reason"`
	// VisibleDocs: published documents a link without include_partial shows
	// now (0 when PartialRequired)
	VisibleDocs int `json:"visible_docs"`
	// ExcludedDocs: published documents below the folder such a link does
	// not show because they (or a folder above them) are not open to
	// everybody
	ExcludedDocs int `json:"excluded_docs"`
	// PartialRequired: the node or a folder above it is open only to some
	// members; a link needs include_partial and confirm_partial
	PartialRequired bool `json:"partial_required"`
	// PartialVisibleDocs / PartialExcludedDocs: the same for a link with
	// include_partial ("完全禁止" stays excluded). PartialVisibleDocs -
	// VisibleDocs is what the option adds below an open folder.
	PartialVisibleDocs  int `json:"partial_visible_docs"`
	PartialExcludedDocs int `json:"partial_excluded_docs"`
	// CanIncludePartial: the caller may create a link with include_partial
	// (full control or system administrator)
	CanIncludePartial bool `json:"can_include_partial"`
	// SuggestedPassword: a random password (8 characters without
	// look-alikes) the creation form starts with; nothing is stored
	SuggestedPassword string `json:"suggested_password"`
}

// CreateShareLinkReq creates a link. Exactly one of Permanent and ExpiresAt.
type CreateShareLinkReq struct {
	KBID   string `json:"kb_id" validate:"required"`
	NodeID string `json:"node_id" validate:"required"`
	// ExpiresAt: when it stops working (in the future, at most 10 years)
	ExpiresAt *time.Time `json:"expires_at"`
	// Permanent: it never expires
	Permanent bool `json:"permanent"`
	// Access: password or anonymous
	Access ShareLinkAccess `json:"access" validate:"required,oneof=password anonymous"`
	// Password: 6 to 32 characters without spaces, for access password
	Password string `json:"password"`
	// ConfirmOpen: required for a permanent anonymous link
	ConfirmOpen bool `json:"confirm_open"`
	// IncludePartial: show content open only to some members too (full
	// control or system administrator); required when the node or a folder
	// above it is such content
	IncludePartial bool `json:"include_partial"`
	// ConfirmPartial: required with IncludePartial: whoever has the link
	// sees that content
	ConfirmPartial bool `json:"confirm_partial"`
}

// UpdateShareLinkReq changes the expiry and the access of a link. Exactly one
// of Permanent and ExpiresAt.
type UpdateShareLinkReq struct {
	KBID      string          `json:"kb_id" validate:"required"`
	ID        string          `json:"id" validate:"required"`
	ExpiresAt *time.Time      `json:"expires_at"`
	Permanent bool            `json:"permanent"`
	Access    ShareLinkAccess `json:"access" validate:"required,oneof=password anonymous"`
	// Password: the new password; "" keeps the current one (a link that had
	// none needs one)
	Password    string `json:"password"`
	ConfirmOpen bool   `json:"confirm_open"`
	// IncludePartial: nil keeps it; turning it on needs ConfirmPartial and
	// full control as on creation
	IncludePartial *bool `json:"include_partial"`
	ConfirmPartial bool  `json:"confirm_partial"`
	// UpdatedAt: updated_at of the link as the form showed it; when the link
	// was changed since (by someone else), nothing is saved
	// (ErrShareLinkChanged). nil: not checked
	UpdatedAt *time.Time `json:"updated_at"`
}

// ShareLinkIDReq names one link.
type ShareLinkIDReq struct {
	KBID string `json:"kb_id" query:"kb_id" validate:"required"`
	ID   string `json:"id" query:"id" validate:"required"`
}

// ShareLinkIDsReq names links of one knowledge base (1 to 200).
type ShareLinkIDsReq struct {
	KBID string   `json:"kb_id" validate:"required"`
	IDs  []string `json:"ids" validate:"required,min=1,max=200"`
}

// ShareLinkBatchResp: how many were done, and why the others were not.
type ShareLinkBatchResp struct {
	Done    int                   `json:"done"`
	Skipped []ShareLinkBatchError `json:"skipped"`
}

type ShareLinkBatchError struct {
	ID     string `json:"id"`
	Reason string `json:"reason"`
}

// ShareLinkListReq filters, sorts and pages the links of a knowledge base
// (KBID "" in the list of all knowledge bases).
type ShareLinkListReq struct {
	KBID string `json:"kb_id" query:"kb_id"`
	// NodeID: only links of this folder or document
	NodeID string `json:"node_id" query:"node_id"`
	// Status: one of ShareLinkStatus; "" = all
	Status ShareLinkStatus `json:"status" query:"status" validate:"omitempty,oneof=active expiring expired disabled switched_off unavailable unknown"`
	// Access: password or anonymous; "" = both
	Access    ShareLinkAccess `json:"access" query:"access" validate:"omitempty,oneof=password anonymous"`
	CreatorID string          `json:"creator_id" query:"creator_id"`
	// Partial: "yes" only links with include_partial, "no" only without;
	// "" = both
	Partial string `json:"partial" query:"partial" validate:"omitempty,oneof=yes no"`
	// CreatorAccess: "lost" only links whose creator no longer manages
	// documents of the knowledge base (CreatorWithoutAccess); "" = all
	CreatorAccess string `json:"creator_access" query:"creator_access" validate:"omitempty,oneof=lost"`
	// Query: part of the name of the folder or document
	Query string `json:"query" query:"query"`
	// Sort: created_at (default), expires_at (permanent last) or visit_count
	Sort string `json:"sort" query:"sort" validate:"omitempty,oneof=created_at expires_at visit_count"`
	// Order: desc (default) or asc
	Order string `json:"order" query:"order" validate:"omitempty,oneof=asc desc"`
	Pager
}

// ShareLinkItem is a link as listed (never with the token or the password).
type ShareLinkItem struct {
	ShareLink
	KBName string `json:"kb_name"`
	// Location: the folders above the node and the nav it is in
	Location string `json:"location"`
	// Access: password or anonymous
	Access    ShareLinkAccess `json:"access"`
	Permanent bool            `json:"permanent"`
	Status    ShareLinkStatus `json:"status"`
	// VisibleDocs: documents the link shows now
	VisibleDocs int    `json:"visible_docs"`
	CreatorName string `json:"creator_name"`
	// CreatorWithoutAccess: the creator no longer manages documents of the
	// knowledge base (or the account was deleted); the link still works
	CreatorWithoutAccess bool `json:"creator_without_access"`
	// CanManage: the caller may disable and delete it (its creator, full
	// control, system administrator)
	CanManage bool `json:"can_manage"`
	// CanChange: the caller may change and enable it, and copy it; a link
	// with include_partial only full control and system administrators
	CanChange bool `json:"can_change"`
	// Copyable: the token can be shown again; PasswordCopyable likewise
	Copyable         bool `json:"copyable"`
	PasswordCopyable bool `json:"password_copyable"`
}

// ShareLinkSummary counts the links of the list (before filtering).
type ShareLinkSummary struct {
	// Active: links that work now (expiring soon included)
	Active int `json:"active"`
	// Anonymous / Permanent: of the active ones
	Anonymous int `json:"anonymous"`
	Permanent int `json:"permanent"`
	// OpenForever: active, permanent and anonymous
	OpenForever int `json:"open_forever"`
	// ExpiringSoon: active and expiring within 3 days
	// (ShareLinkExpiringSoon)
	ExpiringSoon int `json:"expiring_soon"`
	// Partial: active and with include_partial
	Partial int `json:"partial"`
	// CreatorWithoutAccess: active, and the creator no longer manages
	// documents of the knowledge base
	CreatorWithoutAccess int `json:"creator_without_access"`
	// Unknown: links of status unknown, counted in none of the above
	// (which may then be too low)
	Unknown int `json:"unknown"`
}

// ShareLinkCreator is someone who created links of the list.
type ShareLinkCreator struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

// ShareLinkListResp is one page of links.
type ShareLinkListResp struct {
	Data     []*ShareLinkItem   `json:"data"`
	Total    int                `json:"total"`
	Summary  ShareLinkSummary   `json:"summary"`
	Creators []ShareLinkCreator `json:"creators"`
}

// CreateShareLinkResp is the new link with its secrets.
type CreateShareLinkResp struct {
	ShareLinkItem
	// Token: the part of the address after /s# (never sent to a server)
	Token string `json:"token"`
	// Password: "" for anonymous links
	Password string `json:"password"`
}

// ShareLinkSecretResp: what copying the link needs. Token or Password is ""
// when it cannot be shown again (see ShareLinkItem.Copyable).
type ShareLinkSecretResp struct {
	Token    string `json:"token"`
	Password string `json:"password"`
}

// ShareLinkVisitsReq pages the visits of one link, newest first.
type ShareLinkVisitsReq struct {
	KBID string `json:"kb_id" query:"kb_id" validate:"required"`
	ID   string `json:"id" query:"id" validate:"required"`
	Pager
}

// ShareLinkVisitItem is one visit; IP is "" for callers who may not see it.
type ShareLinkVisitItem struct {
	ShareLinkVisit
	NodeName string `json:"node_name"`
}

type ShareLinkVisitsResp struct {
	Data  []*ShareLinkVisitItem `json:"data"`
	Total int64                 `json:"total"`
	// IPVisible: the caller sees the addresses
	IPVisible bool `json:"ip_visible"`
}

// ShareLinkAuditsReq pages what was done to the links of a knowledge base
// (or of one link), newest first.
type ShareLinkAuditsReq struct {
	KBID   string `json:"kb_id" query:"kb_id" validate:"required"`
	LinkID string `json:"link_id" query:"link_id"`
	Pager
}

// ShareLinkAuditDetail is what an action set (and, for a change, what was
// there before). Never the token or the password.
type ShareLinkAuditDetail struct {
	NodeType  NodeType        `json:"node_type,omitempty"`
	ExpiresAt *time.Time      `json:"expires_at,omitempty"`
	Permanent bool            `json:"permanent,omitempty"`
	Access    ShareLinkAccess `json:"access,omitempty"`
	// PasswordChanged: a new password was set
	PasswordChanged bool `json:"password_changed,omitempty"`
	// IncludePartial: the link shows content open only to some members
	IncludePartial bool `json:"include_partial,omitempty"`
	// Enabled: of ShareLinkActionSwitch
	Enabled *bool                 `json:"enabled,omitempty"`
	Before  *ShareLinkAuditDetail `json:"before,omitempty"`
}

type ShareLinkAuditItem struct {
	ShareLinkAudit
	Change    ShareLinkAuditDetail `json:"change"`
	ActorName string               `json:"actor_name"`
}

type ShareLinkAuditsResp struct {
	Data  []*ShareLinkAuditItem `json:"data"`
	Total int64                 `json:"total"`
}

// ---- front-end (share) requests and responses ----

// HeaderShareToken carries the token of a link on /share/v1/link/*: not in
// the address, which the request log records.
const HeaderShareToken = "X-Share-Token"

// ShareLinkVerifyReq submits the password of a link.
type ShareLinkVerifyReq struct {
	Password string `json:"password"`
}

// ShareLinkOpenResp is what opening a link shows: either that it needs the
// password (nothing about its content), or the shared root and its tree.
type ShareLinkOpenResp struct {
	// LinkID: for ShareLinkViewingCookie, never sent
	LinkID string `json:"-"`
	// NeedPassword: submit it with /share/v1/link/verify, then open again
	NeedPassword bool `json:"need_password"`
	// RootID / RootType / Name: the shared folder or document
	RootID   string   `json:"root_id,omitempty"`
	RootType NodeType `json:"root_type,omitempty"`
	Name     string   `json:"name,omitempty"`
	// Tree: what is shown below a shared folder; empty for a document
	Tree []*ShareLinkTreeNode `json:"tree,omitempty"`
	// ExpiresAt: when the link stops working, nil = permanent
	ExpiresAt *time.Time `json:"expires_at,omitempty"`
}

// ShareLinkTreeNode is a published folder or document of the shared tree.
type ShareLinkTreeNode struct {
	ID       string               `json:"id"`
	Name     string               `json:"name"`
	Type     NodeType             `json:"type"`
	Emoji    string               `json:"emoji,omitempty"`
	Children []*ShareLinkTreeNode `json:"children,omitempty"`
}

// ShareLinkNodeReq names a folder or document of the shared tree.
type ShareLinkNodeReq struct {
	ID string `json:"id" query:"id" validate:"required"`
}

// ShareLinkNodeResp is the published version of a folder or document,
// without who wrote or published it.
type ShareLinkNodeResp struct {
	// LinkID: for ShareLinkViewingCookie, never sent
	LinkID string   `json:"-"`
	ID     string   `json:"id"`
	Name   string   `json:"name"`
	Type   NodeType `json:"type"`
	// Content: HTML, or Markdown when ContentType is "md"
	Content     string    `json:"content"`
	ContentType string    `json:"content_type"`
	Summary     string    `json:"summary"`
	Emoji       string    `json:"emoji"`
	UpdatedAt   time.Time `json:"updated_at"`
	// Children: of a folder, what is shown below it
	Children []*ShareLinkTreeNode `json:"children,omitempty"`
}

// Answers of /share/v1/link/* when the link cannot be used. The messages are
// for the visitor and never name the content.
var (
	ErrCodeShareLinkNotFound      = PWResponseErrCode{"链接不存在或已被删除", false, nil, 40460}
	ErrCodeShareLinkExpired       = PWResponseErrCode{"链接已过期", false, nil, 40461}
	ErrCodeShareLinkDisabled      = PWResponseErrCode{"链接已停用", false, nil, 40462}
	ErrCodeShareLinkUnavailable   = PWResponseErrCode{"分享的内容已删除或不再公开", false, nil, 40463}
	ErrCodeShareLinkOutOfScope    = PWResponseErrCode{"这篇文档不在分享范围内", false, nil, 40464}
	ErrCodeShareLinkNeedPassword  = PWResponseErrCode{"请输入查看密码", false, nil, 40160}
	ErrCodeShareLinkWrongPassword = PWResponseErrCode{"密码错误", false, nil, 40161}
	ErrCodeShareLinkTooMany       = PWResponseErrCode{"密码输错次数过多，请稍后再试", false, nil, 42960}
)

// Console errors shown to the caller as they are.
var (
	ErrShareLinkOff           = errors.New("这个知识库还没有打开「允许对外分享」，请联系完全控制权限的成员在「分享」页打开")
	ErrShareLinkNoSecret      = errors.New("部署的 JWT_SECRET 没有配置、少于 32 个字符或还是模板里的占位值，不能使用对外分享，请联系运维更换")
	ErrShareLinkNotFound      = errors.New("分享链接不存在")
	ErrShareLinkNodeNotFound  = errors.New("文档或目录不存在")
	ErrShareLinkUnpublished   = errors.New("还没有发布，发布后才能对外分享")
	ErrShareLinkRestricted    = errors.New("访问范围是「完全禁止」（或所在目录是），不能对外分享")
	ErrShareLinkUnsettled     = errors.New("所在目录的发布版本前后不一致（例如移动后只发布了一部分），请重新发布所在目录后再分享")
	ErrShareLinkPartialRight  = errors.New("这份内容（或所在目录）在知识库内只给部分成员看，只有完全控制权限的成员或系统管理员可以对外分享，请联系他们")
	ErrShareLinkPartial       = errors.New("这份内容在知识库内只给部分成员看，创建后拿到链接的人都能看到，请勾选确认")
	ErrShareLinkPassword      = errors.New("密码须为 6 到 32 位，不能包含空格")
	ErrShareLinkPasswordBytes = errors.New("密码太长：最多 72 个字节（一个汉字算 3 个字节，最多 24 个汉字）")
	ErrShareLinkExpiry        = errors.New("有效期须晚于现在，最长 10 年")
	ErrShareLinkExpiryChoice  = errors.New("请选择到期时间或永久")
	ErrShareLinkConfirmOpen   = errors.New("永久且匿名的链接任何拿到地址的人都能一直打开，请再次确认")
	ErrShareLinkLimit         = errors.New("每个知识库最多 1000 条分享链接，请先删除不用的")
	ErrShareLinkNotOwner      = errors.New("只能修改、停用或删除自己创建的分享链接")
	ErrShareLinkPartialOwner  = errors.New("这条链接包含只给部分成员看的内容，只有完全控制权限的成员或系统管理员可以修改、恢复或复制")
	ErrShareLinkKBNotFound    = errors.New("知识库不存在")
	ErrShareLinkChanged       = errors.New("分享链接刚被修改过，请刷新后再试")
)

// ---- tokens, sealing and sessions ----

// ShareLinkTokenPrefixLen is how much of a token lists and logs show.
const ShareLinkTokenPrefixLen = 6

var shareLinkTokenRe = regexp.MustCompile(`^[A-Za-z0-9_-]{43}$`)

// NewShareLinkToken returns a new random token (32 bytes, base64url).
func NewShareLinkToken() (string, error) {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(b), nil
}

// ValidShareLinkToken: t looks like a token (checked before any lookup).
func ValidShareLinkToken(t string) bool { return shareLinkTokenRe.MatchString(t) }

// ShareLinkTokenHash is the hex SHA-256 the token is found by.
func ShareLinkTokenHash(t string) string {
	sum := sha256.Sum256([]byte(t))
	return hex.EncodeToString(sum[:])
}

// NewShareLinkID returns a new link id (32 hex characters).
func NewShareLinkID() string {
	b := make([]byte, 16)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

const shareLinkPasswordChars = "ABCDEFGHJKMNPQRSTUVWXYZabcdefghjkmnpqrstuvwxyz23456789"

// ShareLinkPasswordProblem: nil for 6 to 32 printable characters without
// spaces, of at most ShareLinkPasswordMaxBytes bytes.
func ShareLinkPasswordProblem(p string) error {
	n := 0
	for _, r := range p {
		if r <= ' ' || r == 0x7f || r == utf8.RuneError {
			return ErrShareLinkPassword
		}
		n++
	}
	if n < ShareLinkPasswordMin || n > ShareLinkPasswordMax {
		return ErrShareLinkPassword
	}
	if len(p) > ShareLinkPasswordMaxBytes {
		return ErrShareLinkPasswordBytes
	}
	return nil
}

// NewShareLinkPassword returns a random password of n characters without
// look-alikes (0/O, 1/l/I), the one the console suggests.
func NewShareLinkPassword(n int) string {
	out := make([]byte, 0, n)
	// below 256 - 256 % len: every character equally likely
	limit := byte(256 - 256%len(shareLinkPasswordChars))
	b := make([]byte, 2*n)
	for len(out) < n {
		_, _ = rand.Read(b)
		for _, c := range b {
			if c < limit && len(out) < n {
				out = append(out, shareLinkPasswordChars[int(c)%len(shareLinkPasswordChars)])
			}
		}
	}
	return string(out)
}

// ShareLinkKeys seals tokens and passwords and signs sessions with keys
// derived from the service's secret (JWT_SECRET). Without a secret it
// neither seals nor signs anything (Ready is false).
type ShareLinkKeys struct {
	seal []byte
	mac  []byte
}

func NewShareLinkKeys(secret string) ShareLinkKeys {
	if ShareLinkSecretProblem(secret) != "" {
		return ShareLinkKeys{}
	}
	return ShareLinkKeys{
		seal: hmacSHA256([]byte(secret), "panda-wiki/share-link/seal/v1"),
		mac:  hmacSHA256([]byte(secret), "panda-wiki/share-link/session/v1"),
	}
}

// shareLinkSecretPlaceholders are values of deployment templates
// (deploy/ack/secret.example.yaml), compared without case.
var shareLinkSecretPlaceholders = []string{"CHANGE_ME"}

// ShareLinkSameTime: a and b are the same updated_at as the databases keep
// it (microseconds): a client may send back more digits than were stored.
func ShareLinkSameTime(a, b time.Time) bool {
	return a.Truncate(time.Microsecond).Equal(b.Truncate(time.Microsecond))
}

// ShareLinkSecretProblem says why JWT_SECRET cannot be used for share links
// ("" when it can): missing, shorter than ShareLinkSecretMinLen characters,
// or a placeholder of a template. Only share links refuse it; the rest of
// the deployment starts as before.
func ShareLinkSecretProblem(secret string) string {
	s := strings.TrimSpace(secret)
	switch {
	case s == "":
		return "部署没有配置 JWT_SECRET"
	case slices.ContainsFunc(shareLinkSecretPlaceholders, func(p string) bool { return strings.EqualFold(s, p) }):
		return "部署的 JWT_SECRET 还是模板里的占位值"
	case utf8.RuneCountInString(s) < ShareLinkSecretMinLen:
		return fmt.Sprintf("部署的 JWT_SECRET 少于 %d 个字符", ShareLinkSecretMinLen)
	}
	return ""
}

// Ready: there is a secret.
func (k ShareLinkKeys) Ready() bool { return len(k.seal) > 0 }

// Seal encrypts plain (AES-256-GCM, random nonce) as base64url; "" when
// not Ready or plain is "".
func (k ShareLinkKeys) Seal(plain string) (string, error) {
	if !k.Ready() || plain == "" {
		return "", nil
	}
	gcm, err := k.gcm()
	if err != nil {
		return "", err
	}
	nonce := make([]byte, gcm.NonceSize())
	if _, err := io.ReadFull(rand.Reader, nonce); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(gcm.Seal(nonce, nonce, []byte(plain), nil)), nil
}

// Open decrypts what Seal returned; ok is false when it cannot (another
// secret, damaged, empty).
func (k ShareLinkKeys) Open(sealed string) (plain string, ok bool) {
	if !k.Ready() || sealed == "" {
		return "", false
	}
	raw, err := base64.RawURLEncoding.DecodeString(sealed)
	if err != nil {
		return "", false
	}
	gcm, err := k.gcm()
	if err != nil || len(raw) < gcm.NonceSize() {
		return "", false
	}
	out, err := gcm.Open(nil, raw[:gcm.NonceSize()], raw[gcm.NonceSize():], nil)
	if err != nil {
		return "", false
	}
	return string(out), true
}

func (k ShareLinkKeys) gcm() (cipher.AEAD, error) {
	block, err := aes.NewCipher(k.seal)
	if err != nil {
		return nil, err
	}
	return cipher.NewGCM(block)
}

// ShareLinkCookiePrefix starts the name of the session cookie of every link
// ("pw_sl_" + link id).
const ShareLinkCookiePrefix = "pw_sl_"

// ShareLinkViewingCookie names the link a browser opened last (its id, not
// a secret): of many share sessions, a request for a picture or an
// attachment is checked against that link's first.
const ShareLinkViewingCookie = "pw_slv"

// ShareLinkCookieName is the session cookie of link id.
func ShareLinkCookieName(linkID string) string { return ShareLinkCookiePrefix + linkID }

// ShareLinkSession is what a session cookie says.
type ShareLinkSession struct {
	LinkID    string
	Version   int64
	ExpiresAt time.Time
}

func (k ShareLinkKeys) sessionMAC(linkID string, version, expires int64) string {
	return hex.EncodeToString(hmacSHA256(k.mac, fmt.Sprintf("share-link-session\n%s\n%d\n%d", linkID, version, expires)))
}

// SessionValue is the value of the session cookie of s.
func (k ShareLinkKeys) SessionValue(s ShareLinkSession) string {
	if !k.Ready() {
		return ""
	}
	exp := s.ExpiresAt.Unix()
	return fmt.Sprintf("%d.%d.%s", s.Version, exp, k.sessionMAC(s.LinkID, s.Version, exp))
}

// ParseSession checks the value of the cookie of link linkID; ok is false
// when it is not a current signature of this service.
func (k ShareLinkKeys) ParseSession(linkID, value string, now time.Time) (ShareLinkSession, bool) {
	if !k.Ready() || len(value) > 128 {
		return ShareLinkSession{}, false
	}
	parts := strings.Split(value, ".")
	if len(parts) != 3 {
		return ShareLinkSession{}, false
	}
	version, err1 := strconv.ParseInt(parts[0], 10, 64)
	exp, err2 := strconv.ParseInt(parts[1], 10, 64)
	if err1 != nil || err2 != nil || now.Unix() >= exp {
		return ShareLinkSession{}, false
	}
	if !hmac.Equal([]byte(parts[2]), []byte(k.sessionMAC(linkID, version, exp))) {
		return ShareLinkSession{}, false
	}
	return ShareLinkSession{LinkID: linkID, Version: version, ExpiresAt: time.Unix(exp, 0)}, true
}

var shareLinkIDRe = regexp.MustCompile(`^[0-9a-f]{32}$`)

// ValidShareLinkID: id looks like a link id.
func ValidShareLinkID(id string) bool { return shareLinkIDRe.MatchString(id) }

// ShareLinkBrowser names the browser of a User-Agent for the visits: the
// app it runs in (WeCom, WeChat, Feishu, DingTalk) or the browser, and
// whether it is a phone.
func ShareLinkBrowser(ua string) string {
	l := strings.ToLower(ua)
	name := "其他"
	switch {
	case l == "":
		return "未知"
	case strings.Contains(l, "wxwork"):
		name = "企业微信"
	case strings.Contains(l, "micromessenger"):
		name = "微信"
	case strings.Contains(l, "lark") || strings.Contains(l, "feishu"):
		name = "飞书"
	case strings.Contains(l, "dingtalk"):
		name = "钉钉"
	case strings.Contains(l, "edg/") || strings.Contains(l, "edga/") || strings.Contains(l, "edgios/"):
		name = "Edge"
	case strings.Contains(l, "firefox/") || strings.Contains(l, "fxios/"):
		name = "Firefox"
	case strings.Contains(l, "opr/") || strings.Contains(l, "opera"):
		name = "Opera"
	case strings.Contains(l, "chrome/") || strings.Contains(l, "crios/"):
		name = "Chrome"
	case strings.Contains(l, "safari/"):
		name = "Safari"
	case strings.Contains(l, "curl/") || strings.Contains(l, "python") || strings.Contains(l, "wget/") || strings.Contains(l, "go-http-client"):
		name = "脚本"
	}
	if strings.Contains(l, "mobile") || strings.Contains(l, "android") || strings.Contains(l, "iphone") {
		name += "（手机）"
	}
	return name
}

// TruncateRunes cuts s to at most n characters of text a database takes:
// bytes that are not UTF-8 become U+FFFD and NUL is dropped (PostgreSQL
// and MySQL refuse both, and one such header would fail a whole batch of
// visits).
func TruncateRunes(s string, n int) string {
	s = strings.ReplaceAll(strings.ToValidUTF8(s, "\uFFFD"), "\x00", "")
	if len(s) <= n {
		return s
	}
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n])
}
