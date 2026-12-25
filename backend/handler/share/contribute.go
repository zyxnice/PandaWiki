package share

import (
	"context"
	"errors"
	"net/http"

	"github.com/labstack/echo/v4"

	v1 "github.com/chaitin/panda-wiki/api/share/v1"
	"github.com/chaitin/panda-wiki/consts"
	"github.com/chaitin/panda-wiki/domain"
	"github.com/chaitin/panda-wiki/handler"
	"github.com/chaitin/panda-wiki/log"
	"github.com/chaitin/panda-wiki/middleware"
	"github.com/chaitin/panda-wiki/pkg/ratelimit"
	"github.com/chaitin/panda-wiki/store/cache"
	"github.com/chaitin/panda-wiki/usecase"
)

const (
	// contributeMaxRequestBytes bounds the request before it is parsed: a
	// 1 MiB body, escaped as JSON, and the other fields
	contributeMaxRequestBytes = 3 << 20
	// contributePerMinute: submissions (refused ones too) per person, or per
	// address without a login
	contributePerMinute = 10
)

// ShareContributeHandler takes the contributions of readers, on the path the
// reader's request client already uses (implemented here, not by the
// closed-source pro module). Their review: handler/v1/contribute.go.
type ShareContributeHandler struct {
	*handler.BaseHandler
	logger  *log.Logger
	usecase *usecase.ContributeUsecase
	app     *usecase.AppUsecase
	limit   *ratelimit.MinuteLimiter
}

func NewShareContributeHandler(e *echo.Echo, baseHandler *handler.BaseHandler, logger *log.Logger, contributeUsecase *usecase.ContributeUsecase, app *usecase.AppUsecase, cache *cache.Cache) *ShareContributeHandler {
	h := &ShareContributeHandler{BaseHandler: baseHandler, logger: logger.WithModule("handler.share.contribute"), usecase: contributeUsecase, app: app}
	h.limit = ratelimit.NewMinuteLimiter(cache, "contribute", contributePerMinute, h.logger)
	// nil: the submitter cannot change a contribution afterwards
	e.POST("/share/pro/v1/contribute/submit", h.Submit, h.ShareAuthMiddleware.AuthorizeReader, h.Idem.OnceUpTo(contributeMaxRequestBytes, nil))
	return h
}

// Submit
//
//	@Summary		提交文档贡献
//	@Description	读者提交新文档，或对已发布文档的修改建议，进入后台审核，不会直接上线。
//	@Description	必须先登录（没有登录返回 401）；没有开启登录的知识库不能投稿（返回 403）。
//	@Description	知识库需开启“文档贡献”；每次提交都要验证码，每人每分钟最多 10 次。
//	@Description	带 Idempotency-Key 时，同一次提交重发只存一条，返回第一次的结果，不再检查验证码和次数。
//	@Description	修改：访客必须能打开原文，base_release_id 是文档详情返回的 id，只替换正文。
//	@Description	新增：目录必须是访客可见的已发布文件夹，其他情况统一提示目录不可用。
//	@Description	正文含脚本、事件属性等有害内容时拒绝。
//	@Description	正文太长、页面打开会卡住时也拒绝（例如整篇超过 14 万字、一段或表格的一格超过 2000 字、表格超过 100 列）；原文已经超过的，总数可以多出上限的 5%，太长的段落只能改少量字。
//	@Description	图片、附件、音视频、内嵌页面、流程图、公式、站内文件和特殊样式只能保留原文里已有的，本接口不检查：前台提交前提示，后台审核页面用编辑器核对，有新增就不能采纳。
//	@Description	每人每篇文档最多 3 条待审修改，最多 10 篇待审新文档，合计最多 20 条。
//	@Tags			ShareContribute
//	@Accept			json
//	@Produce		json
//	@Param			X-KB-ID			header		string					true	"kb id"
//	@Param			Idempotency-Key	header		string					false	"16 到 64 位字母、数字、_ 或 -：1 小时内同一浏览器（没有浏览器标识 x-pw-session-id 时不生效）用同一个值再次提交相同内容，返回第一次的结果，不会重复提交，见 docs/adr/ADR-0001-idempotency-key.md"
//	@Param			body			body		v1.SubmitContributeReq	true	"contribution"
//	@Success		200				{object}	domain.PWResponse{data=v1.SubmitContributeResp}
//	@Router			/share/pro/v1/contribute/submit [post]
func (h *ShareContributeHandler) Submit(c echo.Context) error {
	ctx := c.Request().Context()
	kbID := c.Request().Header.Get("X-KB-ID")
	if kbID == "" {
		return h.NewResponseWithError(c, "kb_id is required", nil)
	}

	c.Request().Body = http.MaxBytesReader(c.Response(), c.Request().Body, contributeMaxRequestBytes)
	var req v1.SubmitContributeReq
	if err := c.Bind(&req); err != nil {
		var tooLarge *http.MaxBytesError
		if errors.As(err, &tooLarge) {
			return h.NewResponseWithError(c, "提交的内容过大", nil)
		}
		return h.NewResponseWithError(c, "request body is invalid", err)
	}
	if err := c.Validate(&req); err != nil {
		return h.NewResponseWithError(c, "提交的内容不完整或过长：正文和更新说明必填，更新说明最多 500 字", err)
	}

	appCtx := context.WithValue(ctx, consts.ContextKeyEdition, consts.GetLicenseEdition(c))
	appInfo, err := h.app.GetAppDetailByKBIDAndAppType(appCtx, kbID, domain.AppTypeWeb)
	if err != nil {
		return h.NewResponseWithError(c, "failed to get document contribution settings", err)
	}
	if !appInfo.Settings.ContributeSettings.IsEnable {
		return h.NewResponseWithError(c, "没有开启文档贡献", nil)
	}

	authID, remoteIP := domain.GetAuthID(c), c.RealIP()
	// counted per knowledge base, before the captcha is spent
	if !h.limit.Allow(ctx, kbID+":"+usecase.ContributeSubmitterKey(authID, remoteIP)) {
		middleware.DoNotRemember(c)
		return h.NewResponseWithError(c, "提交过于频繁，请稍后再试", nil)
	}
	if !h.Captcha.ValidateToken(ctx, req.CaptchaToken) {
		middleware.DoNotRemember(c)
		return h.NewResponseWithError(c, "验证码无效或已过期，请重试", nil)
	}

	id, err := h.usecase.Submit(ctx, kbID, authID, remoteIP, &req)
	if err != nil {
		return h.submitError(c, err)
	}
	return h.NewResponseWithData(c, v1.SubmitContributeResp{ID: id})
}

// submitError answers the errors a submitter can act on.
func (h *ShareContributeHandler) submitError(c echo.Context, err error) error {
	var refusal *usecase.ContributeRefusal
	switch {
	case errors.As(err, &refusal):
		return h.NewResponseWithError(c, refusal.Msg, nil)
	case errors.Is(err, domain.ErrContributeNodeNotFound):
		return h.NewResponseWithErrCode(c, domain.ErrCodeNotFound)
	case errors.Is(err, domain.ErrPermissionDenied):
		return h.NewResponseWithErrCode(c, domain.ErrCodePermissionDenied)
	case errors.Is(err, domain.ErrContributeBaseInvalid):
		return h.NewResponseWithError(c, "原文版本无效，请先复制你的内容，再刷新页面重新提交", nil)
	case errors.Is(err, domain.ErrContributeParentInvalid):
		return h.NewResponseWithError(c, "所选目录不可用，请重新选择", nil)
	case errors.Is(err, domain.ErrContributeTooManyPending):
		return h.NewResponseWithError(c, "你待审核的提交已达上限，请等待审核后再提交", nil)
	case errors.Is(err, domain.ErrContributeKBFull):
		return h.NewResponseWithError(c, "待审核的贡献太多，请稍后再提交", nil)
	}
	return h.NewResponseWithError(c, "submit contribution failed", err)
}
