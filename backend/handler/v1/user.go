package v1

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"runtime"
	"time"

	gocap "github.com/ackcoder/go-cap"

	"github.com/google/uuid"
	"github.com/labstack/echo/v4"
	"gorm.io/gorm"

	v1 "github.com/chaitin/panda-wiki/api/user/v1"
	"github.com/chaitin/panda-wiki/config"
	"github.com/chaitin/panda-wiki/consts"
	"github.com/chaitin/panda-wiki/domain"
	"github.com/chaitin/panda-wiki/handler"
	"github.com/chaitin/panda-wiki/log"
	"github.com/chaitin/panda-wiki/middleware"
	"github.com/chaitin/panda-wiki/pkg/captcha"
	"github.com/chaitin/panda-wiki/pkg/ratelimit"
	"github.com/chaitin/panda-wiki/store/cache"
	"github.com/chaitin/panda-wiki/usecase"
)

type UserHandler struct {
	*handler.BaseHandler
	usecase     *usecase.UserUsecase
	logger      *log.Logger
	config      *config.Config
	auth        middleware.AuthMiddleware
	rateLimiter *ratelimit.RateLimiter
	verifier    loginVerifier
	// loginCaptcha is harder than the public pages' captcha (BaseHandler.Captcha)
	loginCaptcha *captcha.Captcha
	// verifySlots bounds concurrent password checks (bcrypt)
	verifySlots chan struct{}
}

// Concurrent password checks per process, and how long a login waits for one.
const verifySlotWait = 10 * time.Second

func newVerifySlots() chan struct{} {
	return make(chan struct{}, min(max(runtime.NumCPU(), 2), 8))
}

func (h *UserHandler) acquireVerifySlot(ctx context.Context) error {
	t := time.NewTimer(verifySlotWait)
	defer t.Stop()
	select {
	case h.verifySlots <- struct{}{}:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return errors.New("timed out waiting for a password check slot")
	}
}

func (h *UserHandler) releaseVerifySlot() { <-h.verifySlots }

var errVerifyBusy = errors.New("password checks busy")

// checkPassword checks the password in one of the bounded slots (bcrypt is
// CPU heavy): waiting is bounded and stops when the request is cancelled.
// The slot is returned even if the check panics.
func (h *UserHandler) checkPassword(ctx context.Context, req v1.LoginReq) (string, error) {
	if err := h.acquireVerifySlot(ctx); err != nil {
		return "", fmt.Errorf("%w: %w", errVerifyBusy, err)
	}
	defer h.releaseVerifySlot()
	return h.verifier.VerifyUserAndGenerateToken(ctx, req)
}

// loginVerifier checks the credentials of a login (UserUsecase).
type loginVerifier interface {
	VerifyUserAndGenerateToken(ctx context.Context, req v1.LoginReq) (string, error)
}

func NewUserHandler(e *echo.Echo, baseHandler *handler.BaseHandler, logger *log.Logger, usecase *usecase.UserUsecase, auth middleware.AuthMiddleware, config *config.Config, cache *cache.Cache) *UserHandler {
	handlerLogger := logger.WithModule("handler.v1.user")
	h := &UserHandler{
		BaseHandler:  baseHandler,
		logger:       handlerLogger,
		usecase:      usecase,
		auth:         auth,
		config:       config,
		rateLimiter:  ratelimit.NewRateLimiter(handlerLogger, cache),
		verifier:     usecase,
		loginCaptcha: captcha.NewLoginCaptcha(),
		verifySlots:  newVerifySlots(),
	}
	group := e.Group("/api/v1/user")
	group.POST("/login", h.Login)
	// captcha for logins of accounts that failed too often; the Cap widget
	// calls <endpoint>challenge and <endpoint>redeem
	group.POST("/login/captcha/challenge", h.LoginCaptchaChallenge)
	group.POST("/login/captcha/redeem", h.LoginCaptchaRedeem)

	group.GET("", h.GetUserInfo, h.auth.Authorize)
	// all accounts: system administrators only (members are added to a
	// knowledge base by WeCom userid, not picked from this list)
	group.GET("/list", h.ListUsers, h.auth.Authorize, h.auth.ValidateUserRole(consts.UserRoleAdmin))
	group.POST("/create", h.CreateUser, h.auth.Authorize, h.auth.ValidateUserRole(consts.UserRoleAdmin), h.Idem.Once(h.createdUnchanged))
	group.PUT("/reset_password", h.ResetPassword, h.auth.Authorize, h.auth.ValidateUserRole(consts.UserRoleAdmin))
	group.DELETE("/delete", h.DeleteUser, h.auth.Authorize, h.auth.ValidateUserRole(consts.UserRoleAdmin))

	return h
}

// CreateUser
//
//	@Summary		CreateUser
//	@Description	CreateUser
//	@Tags			user
//	@Accept			json
//	@Produce		json
//	@Param			Idempotency-Key	header		string				false	"one per submission (16 to 64 letters, digits, - or _): sent again with the same key and content, it is carried out only once, unless what it created has been changed or removed since"
//	@Param			body			body		v1.CreateUserReq	true	"CreateUser Request"
//	@Success		200				{object}	domain.Response{data=v1.CreateUserResp}
//	@Router			/api/v1/user/create [post]
func (h *UserHandler) CreateUser(c echo.Context) error {
	var req v1.CreateUserReq
	if err := c.Bind(&req); err != nil {
		return h.NewResponseWithError(c, "invalid request", err)
	}

	if err := c.Validate(&req); err != nil {
		return h.NewResponseWithError(c, "invalid request", err)
	}

	uid := uuid.New().String()
	err := h.usecase.CreateUser(c.Request().Context(), &domain.User{
		ID:       uid,
		Account:  req.Account,
		Password: req.Password,
		Role:     req.Role,
	}, consts.GetLicenseEdition(c))
	if err != nil {
		if errors.Is(err, domain.ErrWecomAccountPassword) {
			return h.NewResponseWithError(c, "用户名不能以 wecom: 开头，这类账号由企业微信登录创建", nil)
		}
		return h.NewResponseWithError(c, "failed to create user", err)
	}

	middleware.SetCreated(c, uid)
	return h.NewResponseWithData(c, v1.CreateUserResp{ID: uid})
}

// createdUnchanged: the account is there (see middleware.Unchanged).
func (h *UserHandler) createdUnchanged(c echo.Context, id string) (bool, error) {
	_, err := h.usecase.GetUser(c.Request().Context(), id)
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return false, nil
	}
	return err == nil, err
}

// Login
//
//	@Summary		Login
//	@Description	Login
//	@Tags			user
//	@Accept			json
//	@Produce		json
//	@Param			body	body		v1.LoginReq	true	"Login Request"
//	@Success		200		{object}	v1.LoginResp
//	@Router			/api/v1/user/login [post]
func (h *UserHandler) Login(c echo.Context) error {
	var req v1.LoginReq
	if err := c.Bind(&req); err != nil {
		return h.NewResponseWithError(c, "invalid request", err)
	}

	if err := c.Validate(&req); err != nil {
		return h.NewResponseWithError(c, "invalid request", err)
	}

	if h.config.Auth.PasswordLoginDisabled {
		return c.JSON(http.StatusForbidden, domain.PWResponse{Success: false, Message: "后台已关闭密码登录，请使用企业微信登录"})
	}
	ctx := c.Request().Context()
	ip := c.RealIP()
	// Without Redis the limits cannot be enforced: refuse instead of
	// letting unlimited attempts through.
	unavailable := func(err error) error {
		h.logger.Error("login limiter unavailable", log.Error(err))
		return c.JSON(http.StatusServiceUnavailable, domain.PWResponse{Success: false, Message: "登录服务暂时不可用，请稍后重试"})
	}
	// Only a captcha token that validates counts as "with captcha"; the
	// token is single use either way.
	captchaVerified := req.CaptchaToken != "" && h.loginCaptcha.ValidateToken(ctx, req.CaptchaToken)
	// Count the attempt before anything else (see ratelimit.Reserve):
	// concurrent requests cannot all slip through on the same old count.
	attempt, err := h.rateLimiter.Reserve(ctx, ip, req.Account, captchaVerified)
	if err != nil {
		return unavailable(err)
	}
	if attempt.Refused() {
		return c.JSON(http.StatusOK, domain.ErrCodeCaptchaRequired) // not counted
	}
	// releases must not depend on the request still being alive
	release := func(f func(context.Context) error) {
		rctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Second)
		defer cancel()
		if err := f(rctx); err != nil {
			h.logger.Error("release login attempt failed", log.Error(err))
		}
	}

	token, err := h.checkPassword(ctx, req)
	if errors.Is(err, errVerifyBusy) {
		release(attempt.Release) // the password was not checked
		h.logger.Warn("login refused: password checks busy", "ip", ip, log.Error(err))
		return c.JSON(http.StatusServiceUnavailable, domain.PWResponse{Success: false, Message: "登录请求过多，请稍后重试"})
	}
	if err != nil {
		// The attempt stays counted for every error, not only a wrong
		// password: a database failure or a cancelled request may have
		// happened after the password was compared, and taking the attempt
		// back would let a client that cancels on purpose guess for free.
		// Only a wrong account or password extends the counters' expiry;
		// otherwise they expire as planned (1 h / 24 h after they were
		// created or last extended). The worst case is a captcha for the
		// next attempt, never a lockout. (A panic in the check also keeps
		// the attempt counted.)
		if !errors.Is(err, domain.ErrInvalidCredentials) {
			h.logger.Error("login check failed", "ip", ip, log.Error(err))
			return unavailable(err)
		}
		release(attempt.Failed)
		h.logger.Info("login failed", "ip", ip, log.Error(err))
		attempt.LogIfAddressNeedsCaptcha(ip)
		resp := domain.PWResponse{Success: false, Message: "用户名或密码错误"}
		if attempt.NextNeedsCaptcha() {
			resp.Code = domain.ErrCodeCaptchaRequired.Code // the next attempt needs the captcha
		}
		return c.JSON(http.StatusOK, resp)
	}
	release(attempt.Succeeded)

	return h.NewResponseWithData(c, v1.LoginResp{Token: token})
}

// LoginCaptchaChallenge
//
//	@Summary		LoginCaptchaChallenge
//	@Description	captcha challenge for the admin login
//	@Tags			user
//	@Produce		json
//	@Success		201	{object}	gocap.ChallengeData
//	@Router			/api/v1/user/login/captcha/challenge [post]
func (h *UserHandler) LoginCaptchaChallenge(c echo.Context) error {
	data, err := h.loginCaptcha.CreateChallenge(c.Request().Context())
	if err != nil {
		return h.NewResponseWithError(c, "create captcha failed", err)
	}
	return c.JSON(http.StatusCreated, data)
}

// LoginCaptchaRedeem
//
//	@Summary		LoginCaptchaRedeem
//	@Description	redeem the captcha challenge of the admin login
//	@Tags			user
//	@Accept			json
//	@Produce		json
//	@Param			body	body		consts.RedeemCaptchaReq	true	"request"
//	@Success		201		{object}	gocap.VerificationResult
//	@Router			/api/v1/user/login/captcha/redeem [post]
func (h *UserHandler) LoginCaptchaRedeem(c echo.Context) error {
	var req consts.RedeemCaptchaReq
	if err := c.Bind(&req); err != nil {
		return h.NewResponseWithError(c, "request is invalid", err)
	}
	data, err := h.loginCaptcha.RedeemChallenge(c.Request().Context(), req.Token, req.Solutions)
	if err != nil {
		return c.JSON(http.StatusBadRequest, gocap.VerificationResult{Success: false, Message: err.Error()})
	}
	return c.JSON(http.StatusCreated, gocap.VerificationResult{Success: true, TokenData: data})
}

// GetUserInfo
//
//	@Summary		GetUser
//	@Description	GetUser
//	@Tags			user
//	@Accept			json
//	@Success		200	{object}	v1.UserInfoResp
//	@Router			/api/v1/user [get]
func (h *UserHandler) GetUserInfo(c echo.Context) error {
	ctx := c.Request().Context()
	authInfo := domain.GetAuthInfoFromCtx(ctx)
	if authInfo == nil {
		return h.NewResponseWithError(c, "authInfo not found in context", nil)
	}

	user, err := h.usecase.GetUser(c.Request().Context(), authInfo.UserId)
	if err != nil {
		return h.NewResponseWithError(c, "failed to get user", err)
	}

	userInfo := &v1.UserInfoResp{
		ID:         user.ID,
		Account:    user.Account,
		Role:       user.Role,
		IsToken:    authInfo.IsToken,
		LastAccess: &user.LastAccess,
		CreatedAt:  user.CreatedAt,
	}

	return h.NewResponseWithData(c, userInfo)
}

// ListUsers
//
//	@Summary		ListUsers
//	@Description	ListUsers
//	@Tags			user
//	@Accept			json
//	@Produce		json
//	@Success		200	{object}	domain.PWResponse{data=v1.UserListResp}
//	@Router			/api/v1/user/list [get]
func (h *UserHandler) ListUsers(c echo.Context) error {
	var req v1.UserListReq
	if err := c.Bind(&req); err != nil {
		return h.NewResponseWithError(c, "invalid request", err)
	}

	users, err := h.usecase.ListUsers(c.Request().Context())
	if err != nil {
		return h.NewResponseWithError(c, "failed to list users", err)
	}
	return h.NewResponseWithData(c, users)
}

// ResetPassword
//
//	@Summary		ResetPassword
//	@Description	ResetPassword
//	@Tags			user
//	@Accept			json
//	@Produce		json
//	@Param			body	body		v1.ResetPasswordReq	true	"ResetPassword Request"
//	@Success		200		{object}	domain.Response
//	@Router			/api/v1/user/reset_password [put]
func (h *UserHandler) ResetPassword(c echo.Context) error {
	ctx := c.Request().Context()
	var req v1.ResetPasswordReq
	if err := c.Bind(&req); err != nil {
		return h.NewResponseWithError(c, "invalid request", err)
	}

	if err := c.Validate(&req); err != nil {
		return h.NewResponseWithError(c, "invalid request", err)
	}

	authInfo := domain.GetAuthInfoFromCtx(ctx)
	if authInfo == nil {
		return h.NewResponseWithError(c, "authInfo not found in context", nil)
	}

	if authInfo.IsToken {
		return h.NewResponseWithError(c, "this api not support token call", nil)
	}

	user, err := h.usecase.GetUser(ctx, authInfo.UserId)
	if err != nil {
		return h.NewResponseWithError(c, "failed to get user", err)
	}

	if user.Account == "admin" {
		// admin 改不了自己的密码
		if authInfo.UserId == req.ID {
			return h.NewResponseWithError(c, "请修改安装目录下 .env 文件中的 ADMIN_PASSWORD，并重启 panda-wiki-api 容器使更改生效。", nil)
		}
	} else {
		targetUser, err := h.usecase.GetUser(ctx, req.ID)
		if err != nil {
			return h.NewResponseWithError(c, "failed to get target user", err)
		}

		// 超级管理员不能改其他超级管理员密码
		if targetUser.Role == consts.UserRoleAdmin && targetUser.ID != authInfo.UserId {
			return h.NewResponseWithError(c, "无法修改其他超级管理员密码", nil)
		}
	}

	err = h.usecase.ResetPassword(c.Request().Context(), &req)
	if err != nil {
		if errors.Is(err, domain.ErrWecomAccountPassword) {
			return h.NewResponseWithError(c, "企业微信账号只能用企业微信登录，不能设置密码", nil)
		}
		return h.NewResponseWithError(c, "failed to reset password", err)
	}

	return h.NewResponseWithData(c, nil)
}

// DeleteUser
//
//	@Summary		DeleteUser
//	@Description	DeleteUser
//	@Tags			user
//	@Accept			json
//	@Produce		json
//	@Param			params	query		v1.DeleteUserReq	true	"DeleteUser Request"
//	@Success		200		{object}	domain.Response
//	@Router			/api/v1/user/delete [delete]
func (h *UserHandler) DeleteUser(c echo.Context) error {
	ctx := c.Request().Context()

	var req v1.DeleteUserReq
	if err := c.Bind(&req); err != nil {
		return h.NewResponseWithError(c, "invalid request", err)
	}

	authInfo := domain.GetAuthInfoFromCtx(ctx)
	if authInfo == nil {
		return h.NewResponseWithError(c, "authInfo not found in context", nil)
	}

	if authInfo.IsToken {
		return h.NewResponseWithError(c, "this api not support token call", nil)
	}

	if authInfo.UserId == req.UserID {
		return h.NewResponseWithError(c, "cannot delete yourself", nil)
	}

	user, err := h.usecase.GetUser(ctx, authInfo.UserId)
	if err != nil {
		return h.NewResponseWithError(c, "failed to get user", err)
	}

	targetUser, err := h.usecase.GetUser(ctx, req.UserID)
	if err != nil {
		return h.NewResponseWithError(c, "failed to get target user", err)
	}

	if targetUser.Account == "admin" {
		return h.NewResponseWithError(c, "cannot delete admin user", nil)
	}

	// 非admin账号的管理员只能删除普通用户的账户
	if user.Account != "admin" {
		if targetUser.Role != consts.UserRoleUser {
			return h.NewResponseWithError(c, "cannot delete other admin users", nil)
		}
	}

	err = h.usecase.DeleteUser(ctx, req.UserID)
	if err != nil {
		return h.NewResponseWithError(c, "failed to delete user", err)
	}

	return h.NewResponseWithData(c, nil)
}
