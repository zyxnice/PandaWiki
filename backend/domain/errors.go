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

// ErrInvalidAuthGroup: a user group that is not one of the knowledge base.
var ErrInvalidAuthGroup = errors.New("invalid auth group")

// ErrInvalidNav: a nav that is not one of the knowledge base.
var ErrInvalidNav = errors.New("invalid nav")
