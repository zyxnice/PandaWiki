package v1

import (
	"errors"

	"github.com/labstack/echo/v4"

	"github.com/chaitin/panda-wiki/consts"
	"github.com/chaitin/panda-wiki/domain"
	"github.com/chaitin/panda-wiki/handler"
	"github.com/chaitin/panda-wiki/log"
	"github.com/chaitin/panda-wiki/middleware"
	"github.com/chaitin/panda-wiki/usecase"
)

// QASettingHandler serves the block words and the prompts of a knowledge
// base on the paths the admin console's request client already uses
// (implemented here, not by the closed-source pro module). Reading and
// changing them needs full control of the knowledge base.
type QASettingHandler struct {
	*handler.BaseHandler
	logger  *log.Logger
	usecase *usecase.QASettingUsecase
}

func NewQASettingHandler(e *echo.Echo, baseHandler *handler.BaseHandler, logger *log.Logger, auth middleware.AuthMiddleware, usecase *usecase.QASettingUsecase) *QASettingHandler {
	h := &QASettingHandler{BaseHandler: baseHandler, logger: logger.WithModule("handler.v1.qa_setting"), usecase: usecase}
	g := e.Group("/api/pro/v1", auth.Authorize)
	full := auth.ValidateKBUserPerm(consts.UserKBPermissionFullControl)
	g.GET("/block", h.GetBlockWords, full)
	g.POST("/block", h.SaveBlockWords, full)
	g.GET("/prompt", h.GetPrompt, full)
	g.PUT("/prompt", h.SavePrompt, full)
	return h
}

// settingError shows the administrator why a setting was refused.
func (h *QASettingHandler) settingError(c echo.Context, msg string, err error) error {
	var refused *domain.QASettingError
	if errors.As(err, &refused) {
		return h.NewResponseWithError(c, refused.Message, nil)
	}
	return h.NewResponseWithError(c, msg, err)
}

// GetBlockWords
//
//	@Summary		读取敏感词
//	@Description	读取知识库的敏感词表。需要知识库完全控制权限。
//	@Tags			block
//	@Accept			json
//	@Produce		json
//	@Security		bearerAuth
//	@Param			params	query		domain.BlockWordsReq	true	"params"
//	@Success		200		{object}	domain.PWResponse{data=domain.BlockWordsResp}
//	@Router			/api/pro/v1/block [get]
func (h *QASettingHandler) GetBlockWords(c echo.Context) error {
	var req domain.BlockWordsReq
	if err := c.Bind(&req); err != nil {
		return h.NewResponseWithError(c, "invalid request", err)
	}
	if err := c.Validate(req); err != nil {
		return h.NewResponseWithError(c, "validate request failed", err)
	}
	words, err := h.usecase.GetBlockWords(c.Request().Context(), req.KBID)
	if err != nil {
		return h.NewResponseWithError(c, "读取敏感词失败", err)
	}
	return h.NewResponseWithData(c, domain.BlockWordsResp{Words: words})
}

// SaveBlockWords
//
//	@Summary		保存敏感词
//	@Description	用 block_words 整份替换知识库的敏感词表，空数组表示清空。需要知识库完全控制权限。
//	@Description	保存时去掉空行和重复的词；最多 1000 个，每个最多 50 个字，超出时拒绝保存。返回实际保存的词表。
//	@Description	只作用于 AI 问答：提问包含敏感词时不回答，回答中的敏感词替换为 🚫；区分大小写和全角半角。不过滤搜索、评论和文档。
//	@Description	保存后立即生效；同时运行的其他进程最多 5 秒后生效。
//	@Tags			block
//	@Accept			json
//	@Produce		json
//	@Security		bearerAuth
//	@Param			body	body		domain.SaveBlockWordsReq	true	"body"
//	@Success		200		{object}	domain.PWResponse{data=domain.BlockWordsResp}
//	@Router			/api/pro/v1/block [post]
func (h *QASettingHandler) SaveBlockWords(c echo.Context) error {
	var req domain.SaveBlockWordsReq
	if err := c.Bind(&req); err != nil {
		return h.NewResponseWithError(c, "invalid request", err)
	}
	if err := c.Validate(req); err != nil {
		return h.NewResponseWithError(c, "validate request failed", err)
	}
	words, err := h.usecase.SaveBlockWords(c.Request().Context(), req.KBID, req.BlockWords)
	if err != nil {
		return h.settingError(c, "保存敏感词失败", err)
	}
	return h.NewResponseWithData(c, domain.BlockWordsResp{Words: words})
}

// GetPrompt
//
//	@Summary		读取提示词
//	@Description	读取知识库的智能问答和智能摘要提示词；没有自定义的返回默认提示词。需要知识库完全控制权限。
//	@Tags			prompt
//	@Accept			json
//	@Produce		json
//	@Security		bearerAuth
//	@Param			params	query		domain.GetPromptReq	true	"params"
//	@Success		200		{object}	domain.PWResponse{data=domain.Prompt}
//	@Router			/api/pro/v1/prompt [get]
func (h *QASettingHandler) GetPrompt(c echo.Context) error {
	var req domain.GetPromptReq
	if err := c.Bind(&req); err != nil {
		return h.NewResponseWithError(c, "invalid request", err)
	}
	if err := c.Validate(req); err != nil {
		return h.NewResponseWithError(c, "validate request failed", err)
	}
	prompt, err := h.usecase.GetPrompt(c.Request().Context(), req.KBID)
	if err != nil {
		return h.NewResponseWithError(c, "读取提示词失败", err)
	}
	return h.NewResponseWithData(c, prompt)
}

// SavePrompt
//
//	@Summary		保存提示词
//	@Description	整份替换知识库的提示词设置，返回保存后的内容。需要知识库完全控制权限。
//	@Description	提示词为空（或与默认提示词相同）时恢复默认。智能问答提示词按模板解析，只能使用 {{.Question}}、{{.Documents}}、{{.CurrentDate}}；
//	@Description	保存前会试解析和试渲染，不合法时拒绝保存并说明位置。智能摘要提示词原样发送，不支持变量。
//	@Tags			prompt
//	@Accept			json
//	@Produce		json
//	@Security		bearerAuth
//	@Param			body	body		domain.UpdatePromptReq	true	"body"
//	@Success		200		{object}	domain.PWResponse{data=domain.Prompt}
//	@Router			/api/pro/v1/prompt [put]
func (h *QASettingHandler) SavePrompt(c echo.Context) error {
	var req domain.UpdatePromptReq
	if err := c.Bind(&req); err != nil {
		return h.NewResponseWithError(c, "invalid request", err)
	}
	if err := c.Validate(req); err != nil {
		return h.NewResponseWithError(c, "validate request failed", err)
	}
	prompt, err := h.usecase.SavePrompt(c.Request().Context(), &req)
	if err != nil {
		return h.settingError(c, "保存提示词失败", err)
	}
	return h.NewResponseWithData(c, prompt)
}
