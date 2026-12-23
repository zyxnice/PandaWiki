package v1

import (
	"errors"
	"strconv"

	"github.com/labstack/echo/v4"

	"github.com/chaitin/panda-wiki/config"
	"github.com/chaitin/panda-wiki/consts"
	"github.com/chaitin/panda-wiki/domain"
	"github.com/chaitin/panda-wiki/handler"
	"github.com/chaitin/panda-wiki/log"
	"github.com/chaitin/panda-wiki/middleware"
	"github.com/chaitin/panda-wiki/usecase"
)

type AppHandler struct {
	*handler.BaseHandler
	logger              *log.Logger
	auth                middleware.AuthMiddleware
	usecase             *usecase.AppUsecase
	modelUsecase        *usecase.ModelUsecase
	conversationUsecase *usecase.ConversationUsecase
	config              *config.Config
}

func NewAppHandler(e *echo.Echo, baseHandler *handler.BaseHandler, logger *log.Logger, auth middleware.AuthMiddleware, usecase *usecase.AppUsecase, modelUsecase *usecase.ModelUsecase, conversationUsecase *usecase.ConversationUsecase, config *config.Config) *AppHandler {
	h := &AppHandler{
		BaseHandler:         baseHandler,
		logger:              logger.WithModule("handler.v1.app"),
		auth:                auth,
		usecase:             usecase,
		modelUsecase:        modelUsecase,
		conversationUsecase: conversationUsecase,
		config:              config,
	}

	group := e.Group("/api/v1/app", h.auth.Authorize)
	group.GET("/detail", h.GetAppDetail, h.auth.ValidateKBUserPerm(consts.UserKBPermissionDocManage))
	group.PUT("", h.UpdateApp, h.auth.ValidateKBUserPerm(consts.UserKBPermissionFullControl))
	group.DELETE("", h.DeleteApp, h.auth.ValidateKBUserPerm(consts.UserKBPermissionFullControl))
	group.POST("/openai_api/reset_secret", h.ResetOpenAIBotKey, h.auth.ValidateKBUserPerm(consts.UserKBPermissionFullControl), middleware.RefuseToken)

	return h
}

// GetAppDetail get app detail
//
//	@Summary		Get app detail
//	@Description	Get app detail
//	@Tags			app
//	@Accept			json
//	@Produce		json
//	@Security		bearerAuth
//	@Param			kb_id	query		string	true	"kb id"
//	@Param			type	query		string	true	"app type"
//	@Success		200		{object}	domain.PWResponse{data=domain.AppDetailResp}
//	@Router			/api/v1/app/detail [get]
func (h *AppHandler) GetAppDetail(c echo.Context) error {
	kbID := c.QueryParam("kb_id")
	if kbID == "" {
		return h.NewResponseWithError(c, "kb id is required", nil)
	}
	appType := c.QueryParam("type")
	if appType == "" {
		return h.NewResponseWithError(c, "type is required", nil)
	}
	appTypeInt, err := strconv.ParseInt(appType, 10, 64)
	if err != nil {
		return h.NewResponseWithError(c, "invalid app type", err)
	}
	ctx := c.Request().Context()
	app, err := h.usecase.GetAppDetailByKBIDAndAppType(ctx, kbID, domain.AppType(appTypeInt))
	if err != nil {
		return h.NewResponseWithError(c, "get app detail failed", err)
	}
	// bot secrets and other settings are only for callers with full control
	// (the route lets document managers read the web app settings)
	perm, err := h.usecase.CallerKBPerm(ctx, kbID)
	if err != nil {
		return h.NewResponseWithError(c, "get app detail failed", err)
	}
	if perm != consts.UserKBPermissionFullControl {
		app = h.usecase.SanitizeAppDetailForDocManage(app)
	}
	// the question-answering key is shown to signed-in people only
	if a := domain.GetAuthInfoFromCtx(ctx); a == nil || a.IsToken {
		app.Settings.OpenAIAPIBotSettings.SecretKey = ""
	}
	return h.NewResponseWithData(c, app)
}

// UpdateApp update app
//
//	@Summary		Update app
//	@Description	Update app
//	@Tags			app
//	@Accept			json
//	@Produce		json
//	@Security		bearerAuth
//	@Param			id	query		string				true	"id"
//	@Param			app	body		domain.UpdateAppReq	true	"app"
//	@Success		200	{object}	domain.Response
//	@Router			/api/v1/app [put]
func (h *AppHandler) UpdateApp(c echo.Context) error {
	id := c.QueryParam("id")
	if id == "" {
		return h.NewResponseWithError(c, "id is required", nil)
	}

	appRequest := domain.UpdateAppReq{}
	if err := c.Bind(&appRequest); err != nil {
		return h.NewResponseWithError(c, "invalid request", err)
	}

	ctx := c.Request().Context()
	app, err := h.usecase.ValidateUpdateApp(ctx, id, &appRequest)
	if err != nil {
		if errors.Is(err, domain.ErrAppNotFound) {
			return h.NewResponseWithError(c, "app not found", nil)
		}
		if errors.Is(err, domain.ErrInvalidAppSetting) {
			return h.NewResponseWithError(c, "水印或内容复制的设置值无效", err)
		}
		if errors.Is(err, domain.ErrOpenAIBotKeyMissing) || errors.Is(err, domain.ErrOpenAIBotKeyReadonly) {
			return h.NewResponseWithError(c, err.Error(), nil)
		}
		var refused *domain.QASettingError
		if errors.As(err, &refused) {
			return h.NewResponseWithError(c, refused.Message, nil)
		}
		// not the settings themselves: they hold bot secrets
		h.logger.Error("UpdateApp", log.String("app_id", id), log.String("kb_id", appRequest.KbID), log.Error(err))
		return h.NewResponseWithErrCode(c, domain.ErrCodePermissionDenied)
	}

	if err := h.usecase.UpdateApp(ctx, app, &appRequest); err != nil {
		if errors.Is(err, domain.ErrOpenAIBotKeyMissing) {
			return h.NewResponseWithError(c, err.Error(), nil)
		}
		return h.NewResponseWithError(c, "update app failed", err)
	}

	return h.NewResponseWithData(c, nil)
}

// OpenAIBotResetKeyReq resets the key of a knowledge base's
// question-answering API.
type OpenAIBotResetKeyReq struct {
	KBID string `json:"kb_id" validate:"required"`
}

// OpenAIBotResetKeyResp is the new key; it stays visible to members with full
// control in the app detail.
type OpenAIBotResetKeyResp struct {
	SecretKey string `json:"secret_key"`
}

// ResetOpenAIBotKey
//
//	@Summary		重置问答机器人密钥
//	@Description	生成或更换本知识库问答机器人 API（POST /share/v1/chat/completions）的密钥，旧密钥从下一次请求起失效；不改变是否启用。需要登录后台并有知识库完全控制权限，不能使用 API Token 调用。
//	@Tags			app
//	@Accept			json
//	@Produce		json
//	@Security		bearerAuth
//	@Param			body	body		OpenAIBotResetKeyReq	true	"knowledge base"
//	@Success		200		{object}	domain.PWResponse{data=OpenAIBotResetKeyResp}
//	@Router			/api/v1/app/openai_api/reset_secret [post]
func (h *AppHandler) ResetOpenAIBotKey(c echo.Context) error {
	var req OpenAIBotResetKeyReq
	if err := c.Bind(&req); err != nil {
		return h.NewResponseWithError(c, "invalid request", err)
	}
	if err := c.Validate(&req); err != nil {
		return h.NewResponseWithError(c, "validate request params failed", err)
	}
	key, err := h.usecase.ResetOpenAIBotKey(c.Request().Context(), callerID(c), req.KBID)
	if err != nil {
		return h.NewResponseWithError(c, "reset openai bot key failed", err)
	}
	return h.NewResponseWithData(c, OpenAIBotResetKeyResp{SecretKey: key})
}

// DeleteApp delete app
//
//	@Summary		Delete app
//	@Description	Delete app
//	@Tags			app
//	@Accept			json
//	@Security		bearerAuth
//	@Param			kb_id	query		string	true	"kb id"
//	@Param			id		query		string	true	"app id"
//	@Success		200		{object}	domain.Response
//	@Router			/api/v1/app [delete]
func (h *AppHandler) DeleteApp(c echo.Context) error {
	id := c.QueryParam("id")
	if id == "" {
		return h.NewResponseWithError(c, "id is required", nil)
	}

	kbID := c.QueryParam("kb_id")
	if kbID == "" {
		return h.NewResponseWithError(c, "kb id is required", nil)
	}

	if err := h.usecase.DeleteApp(c.Request().Context(), id, kbID); err != nil {
		return h.NewResponseWithError(c, "delete app failed", err)
	}

	return h.NewResponseWithData(c, nil)
}
