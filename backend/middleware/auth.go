package middleware

import (
	"context"
	"fmt"

	"github.com/labstack/echo/v4"

	"github.com/chaitin/panda-wiki/config"
	"github.com/chaitin/panda-wiki/consts"
	"github.com/chaitin/panda-wiki/log"
	"github.com/chaitin/panda-wiki/repo/pg"
	"github.com/chaitin/panda-wiki/usecase"
)

type AuthMiddleware interface {
	Authorize(next echo.HandlerFunc) echo.HandlerFunc
	// AuthorizeMCP admits only personal MCP tokens (for the MCP endpoint);
	// Authorize admits everything else and never an MCP token.
	AuthorizeMCP(next echo.HandlerFunc) echo.HandlerFunc
	ValidateUserRole(role consts.UserRole) echo.MiddlewareFunc
	ValidateKBUserPerm(role consts.UserKBPermission) echo.MiddlewareFunc
	ValidateKBUserPermField(role consts.UserKBPermission, field string) echo.MiddlewareFunc
	ValidateKBUserPermScope(role consts.UserKBPermission, scope KBScope) echo.MiddlewareFunc
	// CheckKBPerm checks role on a knowledge base found from stored data
	// (e.g. the one a crawler task was started for).
	CheckKBPerm(c echo.Context, kbID string, role consts.UserKBPermission) error
	// RequireAnyKBPerm: for routes that use no knowledge base (AI writing):
	// a system administrator, or role on at least one knowledge base.
	RequireAnyKBPerm(role consts.UserKBPermission) echo.MiddlewareFunc
	ValidateLicenseEdition(edition ...consts.LicenseEdition) echo.MiddlewareFunc
	MustGetUserID(c echo.Context) (string, bool)
	// AccountActive reports whether admin-console account userID still
	// exists and may sign in, as Authorize checks on every request; for
	// sessions that do not carry the bearer token (attachment cookie).
	AccountActive(ctx context.Context, userID string) bool
}

func NewAuthMiddleware(config *config.Config, logger *log.Logger, userAccessRepo *pg.UserAccessRepository, apiTokenRepo *pg.APITokenRepo, wecom *usecase.WecomAuthUsecase, mcpTokens *usecase.MCPTokenUsecase) (AuthMiddleware, error) {
	switch config.Auth.Type {
	case "jwt":
		return NewJWTMiddleware(config, logger, userAccessRepo, apiTokenRepo).WithConsoleMemberChecker(wecom).WithMCPTokens(mcpTokens), nil
	default:
		return nil, fmt.Errorf("invalid auth type: %s", config.Auth.Type)
	}
}
