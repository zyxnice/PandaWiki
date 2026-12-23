package share

import (
	"errors"
	"fmt"
	"net/http"

	"github.com/labstack/echo/v4"
	"gorm.io/gorm"

	"github.com/chaitin/panda-wiki/domain"
	"github.com/chaitin/panda-wiki/handler"
	"github.com/chaitin/panda-wiki/log"
	"github.com/chaitin/panda-wiki/pkg/ratelimit"
	"github.com/chaitin/panda-wiki/store/cache"
	"github.com/chaitin/panda-wiki/usecase"
)

// docFeedbackPerMinute feedbacks per reader (signed-in user, otherwise
// address) and minute.
const docFeedbackPerMinute = 10

// ShareDocFeedbackHandler takes readers' feedback on documents.
type ShareDocFeedbackHandler struct {
	*handler.BaseHandler
	logger  *log.Logger
	usecase *usecase.DocumentFeedbackUsecase
	app     *usecase.AppUsecase
	limit   *ratelimit.MinuteLimiter
}

func NewShareDocFeedbackHandler(
	e *echo.Echo,
	baseHandler *handler.BaseHandler,
	logger *log.Logger,
	usecase *usecase.DocumentFeedbackUsecase,
	app *usecase.AppUsecase,
	cache *cache.Cache,
) *ShareDocFeedbackHandler {
	h := &ShareDocFeedbackHandler{
		BaseHandler: baseHandler,
		logger:      logger.WithModule("handler.share.document_feedback"),
		usecase:     usecase,
		app:         app,
	}
	h.limit = ratelimit.NewMinuteLimiter(cache, "doc_feedback", docFeedbackPerMinute, h.logger)
	// the path of the web app's request client (implemented here, not by
	// the closed-source pro module)
	e.POST("/share/pro/v1/document/feedback", h.CreateDocumentFeedback, h.ShareAuthMiddleware.Authorize, h.Idem.Once(nil))
	return h
}

// CreateDocumentFeedback
//
//	@Summary		提交文档反馈
//	@Description	读者对一篇已发布文档提交意见（内容有误、看不懂等）。知识库开启“文档反馈”且读者能打开这篇文档时才接受；每位读者每分钟最多 10 次，需要人机验证。内容按纯文本保存，不支持图片。
//	@Tags			share_document_feedback
//	@Accept			json
//	@Produce		json
//	@Param			X-KB-ID			header		string							true	"kb id"
//	@Param			Idempotency-Key	header		string							false	"one per submission (16 to 64 letters, digits, - or _): sent again with the same key and content, it is carried out only once"
//	@Param			body			body		domain.ShareDocumentFeedbackReq	true	"feedback"
//	@Success		200				{object}	domain.PWResponse
//	@Router			/share/pro/v1/document/feedback [post]
func (h *ShareDocFeedbackHandler) CreateDocumentFeedback(c echo.Context) error {
	ctx := c.Request().Context()
	kbID := c.Request().Header.Get("X-KB-ID")

	var req domain.ShareDocumentFeedbackReq
	if err := c.Bind(&req); err != nil {
		return h.NewResponseWithError(c, "request body is invalid", err)
	}
	req.Normalize()
	if err := c.Validate(&req); err != nil {
		return h.NewResponseWithError(c, "请填写反馈内容，反馈内容和修改建议各不超过 1000 字", err)
	}

	visitor := domain.GetShareVisitor(c)
	who := ratelimit.ClientKey(c.RealIP())
	if visitor.AuthID != 0 {
		who = fmt.Sprintf("auth:%d", visitor.AuthID)
	}
	if !h.limit.Allow(ctx, who) {
		return c.JSON(http.StatusTooManyRequests, domain.PWResponse{Success: false, Message: "提交过于频繁，请稍后再试"})
	}

	app, err := h.app.GetAppDetailByKBIDAndAppType(ctx, kbID, domain.AppTypeWeb)
	if err != nil {
		return h.NewResponseWithError(c, "app info is not found", err)
	}
	if on := app.Settings.DocumentFeedBackIsEnabled; on == nil || !*on {
		return h.NewResponseWithError(c, "本知识库没有开启文档反馈", nil)
	}
	if !h.Captcha.ValidateToken(ctx, req.CaptchaToken) {
		return h.NewResponseWithError(c, "failed to validate captcha token", errCaptchaRejected)
	}

	if err := h.usecase.CreateDocumentFeedback(ctx, kbID, visitor, c.RealIP(), &req); err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return h.NewResponseWithError(c, "文档不存在或没有访问权限", err)
		}
		return h.NewResponseWithError(c, "create document feedback failed", err)
	}
	return h.NewResponseWithData(c, nil)
}
