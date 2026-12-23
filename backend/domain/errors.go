package domain

import "errors"

var ErrModelNotConfigured = errors.New("model not configured")

var ErrPortHostAlreadyExists = errors.New("port and host already exists")

var ErrSyncCaddyConfigFailed = errors.New("failed to sync caddy config")

var ErrNodeParentIDInIDs = errors.New("node.parent_id in ids, can't delete")

var ErrPermissionDenied = errors.New("permission denied")

var ErrInternalServerError = errors.New("internal server error")

// ErrStatBusy: other statistics scans did not finish in time, try again.
var ErrStatBusy = errors.New("statistics are busy")

var ErrMaxNodeLimitReached = errors.New("max node limit reached")

// ErrInvalidCredentials: unknown account or wrong password (a login
// failure, as opposed to a database error).
var ErrInvalidCredentials = errors.New("invalid account or password")

// ErrInvalidParentNode: the parent must be empty (root) or a folder of the
// same knowledge base that is not the node itself or one of its descendants.
var ErrInvalidParentNode = errors.New("invalid parent node")

// ErrAppNotFound: no app with this id in the requested knowledge base.
var ErrAppNotFound = errors.New("app not found")

// ErrInvalidAppSetting: a setting value that is not one of its allowed
// values (watermark, copy protection).
var ErrInvalidAppSetting = errors.New("invalid app setting")

// ErrInvalidAuthGroup: a user group that is not one of the knowledge base.
var ErrInvalidAuthGroup = errors.New("invalid auth group")

// ErrInvalidNav: a nav that is not one of the knowledge base.
var ErrInvalidNav = errors.New("invalid nav")

// ErrNetworkSettingsAdminOnly: a caller other than a system administrator
// tried to change the domains, ports, certificate, trusted proxies or public
// URL of a knowledge base. These decide how every knowledge base is served
// (shared ports, the default route), so only system administrators change
// them.
var ErrNetworkSettingsAdminOnly = errors.New("network settings can only be changed by system administrators")

// ErrKBMemberChangeDenied: a member with full control tried to change or
// remove a member who also has full control (or themselves); only system
// administrators may do that.
var ErrKBMemberChangeDenied = errors.New("members with full control can only be changed by system administrators")

// ErrWecomAccountPassword: accounts named "wecom:..." belong to WeCom login;
// they cannot be created by hand or get a password.
var ErrWecomAccountPassword = errors.New("wecom accounts sign in with WeCom only")

// User group (auth_groups) errors, returned by the group API with a message
// the administrator can act on.
var (
	// ErrAuthGroupSynced: a group synced from an organization (sync_id set)
	// is read-only (name, members, place); groups cannot be put under it.
	ErrAuthGroupSynced = errors.New("synced auth group is read-only")
	// ErrAuthGroupHasChildren: a group with sub-groups cannot be deleted.
	ErrAuthGroupHasChildren = errors.New("auth group has sub-groups")
	// ErrInvalidAuthGroupParent: the parent is not a group of the knowledge
	// base, or is the group itself or one of its sub-groups.
	ErrInvalidAuthGroupParent = errors.New("invalid auth group parent")
	// ErrInvalidAuthGroupSibling: prev_id / next_id is not a group under the
	// new parent.
	ErrInvalidAuthGroupSibling = errors.New("invalid auth group sibling")
	// ErrInvalidAuthMember: a member id that is not a visitor identity
	// (auths) of the knowledge base.
	ErrInvalidAuthMember = errors.New("invalid auth group member")
	// ErrAuthGroupTooManyMembers: more direct members than
	// MaxAuthGroupMembers.
	ErrAuthGroupTooManyMembers = errors.New("too many auth group members")
)

// ErrCommentNotInKB: some comments of a batch are not comments of the
// knowledge base (or were deleted); nothing was changed.
var ErrCommentNotInKB = errors.New("comment not in the knowledge base")

// ErrDocumentFeedbackNotInKB: some feedback of a batch is not feedback of
// the knowledge base (or was deleted); nothing was changed.
var ErrDocumentFeedbackNotInKB = errors.New("document feedback not in the knowledge base")

// ErrInvalidCommentParent: the comment replied to is not a comment readers
// see on the same document.
var ErrInvalidCommentParent = errors.New("invalid comment parent")

// ErrInvalidAuthGroupName: a user group name that is empty after trimming.
var ErrInvalidAuthGroupName = errors.New("invalid auth group name")
