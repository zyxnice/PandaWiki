package domain

import "errors"

var ErrModelNotConfigured = errors.New("model not configured")

var ErrPortHostAlreadyExists = errors.New("port and host already exists")

var ErrSyncCaddyConfigFailed = errors.New("failed to sync caddy config")

var ErrNodeParentIDInIDs = errors.New("node.parent_id in ids, can't delete")

var ErrPermissionDenied = errors.New("permission denied")

var ErrInternalServerError = errors.New("internal server error")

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
