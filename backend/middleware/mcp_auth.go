package middleware

import (
	"context"
	"errors"
	"net/http"
	"strings"

	"github.com/labstack/echo/v4"

	"github.com/chaitin/panda-wiki/domain"
	"github.com/chaitin/panda-wiki/log"
	"github.com/chaitin/panda-wiki/usecase"
)

// MCPTokenAuthenticator decides on personal MCP tokens
// (usecase.MCPTokenUsecase).
type MCPTokenAuthenticator interface {
	Authenticate(ctx context.Context, raw string) (*domain.MCPToken, error)
	Touch(ctx context.Context, t *domain.MCPToken, ip string)
}

// WithMCPTokens sets how MCP tokens are checked; without it AuthorizeMCP
// refuses every request.
func (m *JWTMiddleware) WithMCPTokens(a MCPTokenAuthenticator) *JWTMiddleware {
	m.mcpTokens = a
	return m
}

// AuthorizeMCP admits a request carrying a personal MCP token
// ("Authorization: Bearer pwmcp_...") and nothing else: admin-console
// sessions and API tokens are refused. On every request, without caching,
// the token must exist and be neither revoked nor expired, its creator's
// account and knowledge base must still exist and the creator must still
// have the token's permission there (MCPTokenUsecase.Authenticate); then
// the account is re-checked like an admin-console session (a WeCom member
// that left or was disabled: 401, at most wecomMemberRecheck late; WeCom
// unreachable: 503). The request then carries CtxAuthInfo as a token of
// that knowledge base and permission, and MCPAuthInfo. A refused token
// that exists is left in the echo context (domain.MCPKeyRefusalKey) for
// the endpoint to audit.
func (m *JWTMiddleware) AuthorizeMCP(next echo.HandlerFunc) echo.HandlerFunc {
	return func(c echo.Context) error {
		raw, ok := strings.CutPrefix(c.Request().Header.Get(echo.HeaderAuthorization), "Bearer ")
		if !ok || m.mcpTokens == nil || !usecase.IsMCPToken(raw) {
			return c.JSON(http.StatusUnauthorized, domain.PWResponse{
				Success: false,
				Message: "需要 MCP 密钥",
			})
		}
		ctx := c.Request().Context()
		tok, err := m.mcpTokens.Authenticate(ctx, raw)
		var known *usecase.MCPTokenRefusedError
		if errors.As(err, &known) {
			c.Set(domain.MCPKeyRefusalKey, &known.Refusal)
		}
		if errors.Is(err, usecase.ErrMCPTokenRefused) {
			return c.JSON(http.StatusUnauthorized, domain.PWResponse{
				Success: false,
				Message: "MCP 密钥无效或已失效，请重新创建",
			})
		}
		if err != nil {
			m.logger.Error("mcp token check failed", log.Error(err))
			return c.JSON(http.StatusInternalServerError, domain.PWResponse{
				Success: false,
				Message: "Internal Server Error",
			})
		}
		if err := m.checkAccount(ctx, tok.UserID); err != nil {
			if errors.Is(err, errAccountInactive) {
				c.Set(domain.MCPKeyRefusalKey, &domain.MCPKeyRefusal{TokenID: tok.ID, UserID: tok.UserID, KBID: tok.KBID,
					Reason: domain.MCPAuditReasonAccountInactive})
			}
			return m.refuseInactive(c, tok.UserID, err)
		}
		m.mcpTokens.Touch(ctx, tok, c.RealIP())

		ctx = context.WithValue(ctx, domain.CtxAuthInfoKey, &domain.CtxAuthInfo{
			IsToken:    true,
			Permission: tok.Permission,
			UserId:     tok.UserID,
			KBId:       tok.KBID,
			TokenID:    tok.ID,
		})
		ctx = context.WithValue(ctx, domain.CtxMCPAuthInfoKey, &domain.MCPAuthInfo{
			TokenID:    tok.ID,
			UserID:     tok.UserID,
			KBID:       tok.KBID,
			Permission: tok.Permission,
		})
		c.SetRequest(c.Request().WithContext(ctx))
		return next(c)
	}
}

// RefuseToken admits only admin-console sessions: requests authorised by
// an API token are refused (MCP tokens never pass Authorize). Tokens, keys
// and members are managed by people; a token cannot make or revoke tokens.
func RefuseToken(next echo.HandlerFunc) echo.HandlerFunc {
	return func(c echo.Context) error {
		authInfo := domain.GetAuthInfoFromCtx(c.Request().Context())
		if authInfo == nil {
			return c.JSON(http.StatusUnauthorized, domain.PWResponse{
				Success: false,
				Message: "Unauthorized",
			})
		}
		if authInfo.IsToken {
			return c.JSON(http.StatusForbidden, domain.PWResponse{
				Success: false,
				Message: "请登录后台操作，不能使用 API Token",
			})
		}
		return next(c)
	}
}
