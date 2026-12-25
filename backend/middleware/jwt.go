package middleware

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/golang-jwt/jwt/v5"
	echoMiddleware "github.com/labstack/echo-jwt/v4"
	"github.com/labstack/echo/v4"

	"github.com/chaitin/panda-wiki/config"
	"github.com/chaitin/panda-wiki/consts"
	"github.com/chaitin/panda-wiki/domain"
	"github.com/chaitin/panda-wiki/log"
	"github.com/chaitin/panda-wiki/repo/pg"
	"github.com/chaitin/panda-wiki/usecase"
)

type JWTMiddleware struct {
	config         *config.Config
	jwtMiddleware  echo.MiddlewareFunc
	logger         *log.Logger
	userAccessRepo *pg.UserAccessRepository
	apiTokenRepo   *pg.APITokenRepo
	// members re-checks accounts created by WeCom login; nil refuses them
	members ConsoleMemberChecker
	// mcpTokens decides on MCP tokens (AuthorizeMCP); nil refuses them
	mcpTokens MCPTokenAuthenticator
}

// ConsoleMemberChecker reports whether the WeCom member behind an
// admin-console account is still an active member of the corp. An error
// means WeCom could not be asked: the request is refused for now, the
// account stays signed in.
type ConsoleMemberChecker interface {
	ConsoleMemberActive(ctx context.Context, wecomUserID string) (bool, error)
}

// WithConsoleMemberChecker sets how accounts created by WeCom login are
// re-checked; without it they are refused.
func (m *JWTMiddleware) WithConsoleMemberChecker(c ConsoleMemberChecker) *JWTMiddleware {
	m.members = c
	return m
}

// errAccountInactive: the account behind a token was deleted, or its WeCom
// member left the corp or was disabled.
var errAccountInactive = errors.New("account is no longer active")

// errMemberCheckUnavailable: whether the WeCom member is still active could
// not be checked (WeCom unreachable).
var errMemberCheckUnavailable = errors.New("wecom member check unavailable")

// checkAccount re-checks, for every request, the account a token was issued
// to (or an API token was created by): a token outlives the deletion of its
// account and the departure of its WeCom member otherwise (it is valid for
// 24 hours and cannot be revoked).
func (m *JWTMiddleware) checkAccount(ctx context.Context, userID string) error {
	found, wecomUserID, err := m.userAccessRepo.GetConsoleAccount(ctx, userID)
	if err != nil {
		return err
	}
	if !found {
		return errAccountInactive
	}
	if wecomUserID == "" {
		return nil
	}
	if m.members == nil {
		return errAccountInactive
	}
	active, err := m.members.ConsoleMemberActive(ctx, wecomUserID)
	if err != nil {
		return fmt.Errorf("%w: %w", errMemberCheckUnavailable, err)
	}
	if !active {
		return errAccountInactive
	}
	return nil
}

// AccountActive reports whether userID passes checkAccount. An account that
// cannot be checked right now does not.
func (m *JWTMiddleware) AccountActive(ctx context.Context, userID string) bool {
	err := m.checkAccount(ctx, userID)
	if err != nil {
		m.logger.Warn("account of an attachment session refused", log.String("user_id", userID), log.Error(err))
	}
	return err == nil
}

// refuseInactive answers a request whose account failed checkAccount.
func (m *JWTMiddleware) refuseInactive(c echo.Context, userID string, err error) error {
	if errors.Is(err, errAccountInactive) {
		m.logger.Warn("token of an inactive account refused", log.String("user_id", userID))
		return c.JSON(http.StatusUnauthorized, domain.PWResponse{
			Success: false,
			Message: "登录已失效，请重新登录",
		})
	}
	if errors.Is(err, errMemberCheckUnavailable) {
		// 503, not 401: the admin console keeps its token and does not go
		// to the login page; signing in again would fail the same way
		m.logger.Warn("wecom member check unavailable", log.String("user_id", userID), log.Error(err))
		return c.JSON(http.StatusServiceUnavailable, domain.PWResponse{
			Success: false,
			Message: "企业微信暂时无法连接，请稍后再试",
		})
	}
	m.logger.Error("check account failed", log.String("user_id", userID), log.Error(err))
	return c.JSON(http.StatusInternalServerError, domain.PWResponse{
		Success: false,
		Message: "Internal Server Error",
	})
}

func NewJWTMiddleware(config *config.Config, logger *log.Logger, userAccessRepo *pg.UserAccessRepository, apiTokenRepo *pg.APITokenRepo) *JWTMiddleware {
	jwtMiddleware := echoMiddleware.WithConfig(echoMiddleware.Config{
		SigningKey: []byte(config.Auth.JWT.Secret),
		ErrorHandler: func(c echo.Context, err error) error {
			logger.Error("jwt auth failed", log.Error(err))
			return c.JSON(http.StatusUnauthorized, domain.PWResponse{
				Success: false,
				Message: "Unauthorized",
			})
		},
	})
	return &JWTMiddleware{
		config:         config,
		jwtMiddleware:  jwtMiddleware,
		logger:         logger.WithModule("middleware.jwt"),
		userAccessRepo: userAccessRepo,
		apiTokenRepo:   apiTokenRepo,
	}
}

func (m *JWTMiddleware) Authorize(next echo.HandlerFunc) echo.HandlerFunc {
	return func(c echo.Context) error {
		authHeader := c.Request().Header.Get("Authorization")
		if strings.HasPrefix(authHeader, "Bearer ") {
			token := strings.TrimPrefix(authHeader, "Bearer ")

			if !strings.Contains(token, ".") {
				if usecase.IsMCPToken(token) {
					// MCP tokens are for the MCP endpoint only; refused
					// before any lookup
					return c.JSON(http.StatusUnauthorized, domain.PWResponse{
						Success: false,
						Message: "MCP 密钥只能用于 MCP 服务",
					})
				}
				if usecase.IsMCPReaderKey(token) {
					return c.JSON(http.StatusUnauthorized, domain.PWResponse{
						Success: false,
						Message: "读者的只读 MCP 密钥不能用于后台接口",
					})
				}
				if domain.IsOpenAIBotKey(token) {
					return c.JSON(http.StatusUnauthorized, domain.PWResponse{
						Success: false,
						Message: "问答机器人密钥只能用于问答机器人 API，调用后台接口请使用 API Token",
					})
				}
				return m.validateAPIToken(c, token, next)
			}
		}

		return m.jwtMiddleware(func(c echo.Context) error {
			userID, ok := m.MustGetUserID(c)
			if !ok || userID == "" {
				return c.JSON(http.StatusUnauthorized, domain.PWResponse{
					Success: false,
					Message: "Unauthorized",
				})
			}
			if err := m.checkAccount(c.Request().Context(), userID); err != nil {
				return m.refuseInactive(c, userID, err)
			}
			ctx := context.WithValue(c.Request().Context(), domain.CtxAuthInfoKey, &domain.CtxAuthInfo{
				IsToken:    false,
				Permission: consts.UserKBPermissionNull,
				UserId:     userID,
			})

			req := c.Request().WithContext(ctx)
			c.SetRequest(req)

			m.userAccessRepo.UpdateAccessTime(userID)
			return next(c)
		})(c)
	}
}

// apiTokenTouchInterval: the last use of an API token is written at most
// this often per token, not on every request.
const apiTokenTouchInterval = time.Minute

// validateAPIToken validates API token and sets user context. Nothing is
// cached: on every request the token must exist, its creator's account must
// still be active, and the token gets at most what the creator may do on
// the knowledge base now (domain.EffectiveAPITokenPerm) - demoting the
// creator demotes the token, and a token left with nothing is refused.
func (m *JWTMiddleware) validateAPIToken(c echo.Context, token string, next echo.HandlerFunc) error {
	if m.apiTokenRepo == nil {
		m.logger.Debug("API token repository not available")
		return c.JSON(http.StatusUnauthorized, domain.PWResponse{
			Success: false,
			Message: "Unauthorized",
		})
	}

	ctx := c.Request().Context()
	apiToken, err := m.apiTokenRepo.GetAuthRow(ctx, token)
	if err != nil {
		m.logger.Error("failed to get API token", log.Error(err))
		return c.JSON(http.StatusInternalServerError, domain.PWResponse{
			Success: false,
			Message: "Internal Server Error",
		})
	}
	if apiToken == nil {
		m.logger.Info("API token refused: unknown token")
		return c.JSON(http.StatusUnauthorized, domain.PWResponse{
			Success: false,
			Message: "API Token 无效或已删除",
		})
	}

	if err := m.checkAccount(ctx, apiToken.UserID); err != nil {
		return m.refuseInactive(c, apiToken.UserID, err)
	}

	perm := domain.EffectiveAPITokenPerm(apiToken.Permission, apiToken.CreatorPerm)
	if perm == consts.UserKBPermissionNull {
		m.logger.Info("API token refused: creator lacks the permission", log.String("id", apiToken.ID),
			log.String("kb_id", apiToken.KbId), log.String("user_id", apiToken.UserID))
		return c.JSON(http.StatusForbidden, domain.PWResponse{
			Success: false,
			Message: "API Token 的创建人已没有该知识库的对应权限",
		})
	}

	now := time.Now()
	if apiToken.LastUsedAt == nil || now.Sub(*apiToken.LastUsedAt) >= apiTokenTouchInterval {
		// a failure is logged and does not refuse the request
		if err := m.apiTokenRepo.TouchLastUsed(ctx, apiToken.ID, c.RealIP(), apiToken.LastUsedAt, now, now.Add(-apiTokenTouchInterval)); err != nil {
			m.logger.Warn("record API token use failed", log.String("id", apiToken.ID), log.Error(err))
		}
	}

	ctx = context.WithValue(ctx, domain.CtxAuthInfoKey, &domain.CtxAuthInfo{
		IsToken:    true,
		Permission: perm,
		UserId:     apiToken.UserID,
		KBId:       apiToken.KbId,
		TokenID:    apiToken.ID,
	})

	req := c.Request().WithContext(ctx)
	c.SetRequest(req)

	return next(c)
}

func (m *JWTMiddleware) ValidateUserRole(role consts.UserRole) echo.MiddlewareFunc {
	return func(next echo.HandlerFunc) echo.HandlerFunc {
		return func(c echo.Context) error {
			authInfo := domain.GetAuthInfoFromCtx(c.Request().Context())
			if authInfo == nil {
				return c.JSON(http.StatusUnauthorized, domain.PWResponse{
					Success: false,
					Message: "Unauthorized",
				})
			}

			if authInfo.IsToken {
				// token 视为普通用户 没有管理员相关权限
				if role == consts.UserRoleAdmin {
					return c.JSON(http.StatusUnauthorized, domain.PWResponse{
						Success: false,
						Message: "token not support admin role",
					})
				}
			} else {
				valid, err := m.userAccessRepo.ValidateRole(authInfo.UserId, role)

				if err != nil || !valid {
					m.logger.Error("ValidateRole check", log.Any("user_id", authInfo.UserId), log.Any("valid", valid))
					return c.JSON(http.StatusForbidden, domain.PWResponse{
						Success: false,
						Message: "StatusForbidden ValidateRole",
					})
				}
			}

			return next(c)
		}
	}
}

// ValidateKBUserPerm checks perm on the knowledge base in the request's
// kb_id field (see ValidateKBUserPermField).
func (m *JWTMiddleware) ValidateKBUserPerm(perm consts.UserKBPermission) echo.MiddlewareFunc {
	return m.ValidateKBUserPermField(perm, KBFieldKBID)
}

// ValidateKBUserPermField checks perm on the knowledge base in the request
// field the route's handler reads it from. The id is read with ResolveKBID:
// a request without exactly one unambiguous id is rejected, never let
// through.
func (m *JWTMiddleware) ValidateKBUserPermField(perm consts.UserKBPermission, field string) echo.MiddlewareFunc {
	return m.ValidateKBUserPermScope(perm, KBScope{Field: field})
}

// ValidateKBUserPermScope checks perm on the knowledge base read from the
// request as described by scope, and stores it for CheckedKBID.
func (m *JWTMiddleware) ValidateKBUserPermScope(perm consts.UserKBPermission, scope KBScope) echo.MiddlewareFunc {
	return func(next echo.HandlerFunc) echo.HandlerFunc {
		return func(c echo.Context) error {
			authInfo := domain.GetAuthInfoFromCtx(c.Request().Context())
			if authInfo == nil {
				return c.JSON(http.StatusUnauthorized, domain.PWResponse{
					Success: false,
					Message: "Unauthorized",
				})
			}
			if scope.Multipart {
				// a request replaced by WithContext is not the one the
				// server cleans up: remove the temporary files here
				defer func() {
					if f := c.Request().MultipartForm; f != nil {
						_ = f.RemoveAll()
					}
				}()
			}

			kbId, err := resolveKBID(c, scope)
			if scope.Optional && errors.Is(err, ErrKBMissing) {
				// without a knowledge base: the same permission on some
				// knowledge base (not every signed-in account)
				return m.RequireAnyKBPerm(perm)(next)(c)
			}
			if err != nil {
				status := http.StatusBadRequest
				var kbErr *kbIDError
				if errors.As(err, &kbErr) {
					status = kbErr.status
				}
				return c.JSON(status, domain.PWResponse{
					Success: false,
					Message: err.Error(),
				})
			}
			if err := m.CheckKBPerm(c, kbId, perm); err != nil {
				return c.JSON(http.StatusForbidden, domain.PWResponse{
					Success: false,
					Message: err.Error(),
				})
			}
			c.Set(CtxKeyKBID, kbId)
			return next(c)
		}
	}
}

// CheckKBPerm reports whether the caller (user or API token) has perm on
// kbId; for handlers that learn the knowledge base only from stored data.
func (m *JWTMiddleware) CheckKBPerm(c echo.Context, kbId string, perm consts.UserKBPermission) error {
	authInfo := domain.GetAuthInfoFromCtx(c.Request().Context())
	if authInfo == nil || kbId == "" {
		return errors.New("unauthorized")
	}
	if authInfo.IsToken {
		if authInfo.KBId != kbId {
			m.logger.Error("ValidateKBUserPerm ValidateTokenKBPerm kbId", "authInfo.KBId", authInfo.KBId, "kbId", kbId)
			return errors.New("unauthorized: token knowledge base")
		}
		if perm == consts.UserKBPermissionNotNull {
			if authInfo.Permission == consts.UserKBPermissionNull {
				return errors.New("unauthorized: token permission")
			}
		} else if authInfo.Permission != consts.UserKBPermissionFullControl && authInfo.Permission != perm {
			return errors.New("unauthorized: token permission")
		}
		// never more than its creator has now: removing or demoting the
		// creator takes effect on their tokens at once
		if valid, err := m.userAccessRepo.ValidateKBPerm(kbId, authInfo.UserId, perm); err != nil || !valid {
			m.logger.Info("API token refused: creator lacks the permission", log.String("kb_id", kbId), log.String("user_id", authInfo.UserId))
			return errors.New("unauthorized: token creator permission")
		}
		return nil
	}
	// 正常用户请求
	valid, err := m.userAccessRepo.ValidateKBPerm(kbId, authInfo.UserId, perm)
	if err != nil || !valid {
		if err != nil {
			m.logger.Error("ValidateKBUserPerm ValidateKBPerm failed", log.Error(err))
		} else {
			m.logger.Info("ValidateKBUserPerm ValidateKBPerm failed", log.String("kb_id", kbId), log.String("user_id", authInfo.UserId))
		}
		return errors.New("unauthorized: knowledge base permission")
	}
	return nil
}

// RequireAnyKBPerm lets through a system administrator or a caller with perm
// (or full control) on at least one knowledge base; an API token only with
// perm on its own knowledge base. For routes that use no knowledge base but
// should not be open to every signed-in account (AI writing, uploads
// without a knowledge base): e.g. a data operator or an account without a
// knowledge base is refused document-management features.
func (m *JWTMiddleware) RequireAnyKBPerm(perm consts.UserKBPermission) echo.MiddlewareFunc {
	return func(next echo.HandlerFunc) echo.HandlerFunc {
		return func(c echo.Context) error {
			authInfo := domain.GetAuthInfoFromCtx(c.Request().Context())
			if authInfo == nil {
				return c.JSON(http.StatusUnauthorized, domain.PWResponse{
					Success: false,
					Message: "Unauthorized",
				})
			}
			var err error
			if authInfo.IsToken {
				err = m.CheckKBPerm(c, authInfo.KBId, perm)
			} else {
				var ok bool
				ok, err = m.userAccessRepo.HasAnyKBPerm(c.Request().Context(), authInfo.UserId, perm)
				if err == nil && !ok {
					err = errors.New("unauthorized: knowledge base permission")
				}
			}
			if err != nil {
				m.logger.Info("RequireAnyKBPerm refused", log.String("user_id", authInfo.UserId), log.Error(err))
				return c.JSON(http.StatusForbidden, domain.PWResponse{
					Success: false,
					Message: "unauthorized: knowledge base permission",
				})
			}
			return next(c)
		}
	}
}

func (m *JWTMiddleware) ValidateLicenseEdition(needEditions ...consts.LicenseEdition) echo.MiddlewareFunc {
	return func(next echo.HandlerFunc) echo.HandlerFunc {
		return func(c echo.Context) error {

			edition, ok := c.Get("edition").(consts.LicenseEdition)
			if !ok {
				return c.JSON(http.StatusForbidden, domain.PWResponse{
					Success: false,
					Message: "Unauthorized ValidateLicenseEdition",
				})
			}

			if !slices.Contains(needEditions, edition) {
				return c.JSON(http.StatusForbidden, domain.PWResponse{
					Success: false,
					Message: "Unauthorized ValidateLicenseEdition",
				})
			}

			return next(c)
		}
	}
}

func (m *JWTMiddleware) MustGetUserID(c echo.Context) (string, bool) {
	user, ok := c.Get("user").(*jwt.Token)
	if !ok || user == nil {
		return "", false
	}
	claims, ok := user.Claims.(jwt.MapClaims)
	if !ok {
		return "", false
	}
	id, ok := claims["id"].(string)
	return id, ok
}
