package middleware

import (
	"net/http"

	"github.com/getsentry/sentry-go"
	"github.com/labstack/echo-contrib/session"
	"github.com/labstack/echo/v4"

	"github.com/chaitin/panda-wiki/consts"
	"github.com/chaitin/panda-wiki/domain"
	"github.com/chaitin/panda-wiki/log"
	"github.com/chaitin/panda-wiki/usecase"
)

type ShareAuthMiddleware struct {
	logger       *log.Logger
	kbUsecase    *usecase.KnowledgeBaseUsecase
	wecomUsecase *usecase.WecomAuthUsecase
}

func NewShareAuthMiddleware(logger *log.Logger, kbUsecase *usecase.KnowledgeBaseUsecase, wecomUsecase *usecase.WecomAuthUsecase) *ShareAuthMiddleware {
	return &ShareAuthMiddleware{
		logger:       logger.WithModule("middleware.share_auth"),
		kbUsecase:    kbUsecase,
		wecomUsecase: wecomUsecase,
	}
}

func (h *ShareAuthMiddleware) CheckForbidden(next echo.HandlerFunc) echo.HandlerFunc {
	return func(c echo.Context) error {
		kbID := c.Request().Header.Get("X-KB-ID")
		if kbID == "" {
			h.logger.Error("kb_id is empty")
			return c.JSON(http.StatusBadRequest, domain.PWResponse{
				Success: false,
				Message: "kb_id is required",
			})
		}

		kb, err := h.kbUsecase.GetKnowledgeBase(c.Request().Context(), kbID)
		if err != nil {
			h.logger.Error("get knowledge base failed", log.String("kb_id", kbID), log.Error(err))
			sentry.CaptureException(err)
			return c.JSON(http.StatusInternalServerError, domain.PWResponse{
				Success: false,
				Message: "failed to get knowledge base detail",
			})
		}

		if kb.AccessSettings.IsForbidden {
			h.logger.Warn("access forbidden", log.String("kb_id", kbID))
			return c.JSON(http.StatusForbidden, domain.PWResponse{
				Success: false,
				Message: "access is forbidden",
			})
		}

		return next(c)
	}
}

func (h *ShareAuthMiddleware) Authorize(next echo.HandlerFunc) echo.HandlerFunc {
	return func(c echo.Context) error {
		status, userID := h.checkSession(c, true)
		switch status {
		case http.StatusOK:
		case http.StatusForbidden:
			return c.JSON(http.StatusForbidden, domain.PWResponse{
				Success: false,
				Message: "access is forbidden",
			})
		default:
			return c.JSON(http.StatusUnauthorized, domain.PWResponse{
				Success: false,
				Message: "Unauthorized",
			})
		}
		if userID != 0 {
			c.Set("user_id", userID)
		}
		return next(c)
	}
}

// AuthorizeReader is Authorize for what only a signed-in reader may do: it
// also refuses every request of a knowledge base without a login, where
// Authorize lets everybody in. A knowledge base with a shared password counts
// as one with a login, although its readers cannot be told apart
// (domain.GetAuthID is 0 for them).
func (h *ShareAuthMiddleware) AuthorizeReader(next echo.HandlerFunc) echo.HandlerFunc {
	return func(c echo.Context) error {
		status, userID := h.checkSession(c, true)
		if status == http.StatusForbidden {
			return c.JSON(http.StatusForbidden, domain.PWResponse{Message: "access is forbidden"})
		}
		kb, err := h.kbUsecase.GetKnowledgeBase(c.Request().Context(), c.Request().Header.Get("X-KB-ID"))
		if err != nil {
			// (logged by checkSession)
			return c.JSON(http.StatusUnauthorized, domain.PWResponse{Message: "请先登录"})
		}
		if kb.AccessSettings.GetAuthType() == consts.AuthTypeNull {
			// not 401: there is no login page to go to
			return c.JSON(http.StatusForbidden, domain.PWResponse{Message: "请先登录：这个知识库没有开启登录，暂时不能投稿"})
		}
		if status != http.StatusOK {
			return c.JSON(http.StatusUnauthorized, domain.PWResponse{Message: "请先登录"})
		}
		if userID != 0 {
			c.Set("user_id", userID)
		}
		return next(c)
	}
}

// OptionalAuthorize runs the same checks as Authorize but never rejects:
// a request that would get 401 or 403 continues as signed out
// (domain.SetShareSignedOut), so pages every visitor needs (such as the
// login page's site settings) keep working while document data is limited
// to what a signed-out visitor may see.
func (h *ShareAuthMiddleware) OptionalAuthorize(next echo.HandlerFunc) echo.HandlerFunc {
	return func(c echo.Context) error {
		status, userID := h.checkSession(c, false)
		if status != http.StatusOK {
			domain.SetShareSignedOut(c)
			return next(c)
		}
		if userID != 0 {
			c.Set("user_id", userID)
		}
		return next(c)
	}
}

// Visitor returns who a request on the site of the X-KB-ID header comes
// from, like OptionalAuthorize, and whether that knowledge base needs no
// login (open). Without the header the request belongs to no site and the
// visitor is signed out.
func (h *ShareAuthMiddleware) Visitor(c echo.Context) (visitor domain.ShareVisitor, open bool) {
	kbID := c.Request().Header.Get("X-KB-ID")
	if kbID == "" {
		return domain.ShareVisitor{SignedOut: true}, false
	}
	status, userID := h.checkSession(c, false)
	if status != http.StatusOK {
		return domain.ShareVisitor{SignedOut: true}, false
	}
	kb, err := h.kbUsecase.GetKnowledgeBase(c.Request().Context(), kbID)
	if err != nil {
		return domain.ShareVisitor{SignedOut: true}, false
	}
	return domain.ShareVisitor{AuthID: userID},
		!kb.AccessSettings.EnterpriseAuth.Enabled && !kb.AccessSettings.SimpleAuth.Enabled
}

// checkSession checks the knowledge base login of the request. It returns
// http.StatusOK when the request may read the knowledge base (with the
// enterprise-login user id, 0 for no login or a password login),
// http.StatusForbidden when the knowledge base is closed, and
// http.StatusUnauthorized otherwise. logMissing logs a missing or invalid
// session (OptionalAuthorize does not: it is not an error there).
func (h *ShareAuthMiddleware) checkSession(c echo.Context, logMissing bool) (int, uint) {
	kbID := c.Request().Header.Get("X-KB-ID")
	if kbID == "" {
		h.logger.Error("kb_id is empty")
		return http.StatusUnauthorized, 0
	}

	kb, err := h.kbUsecase.GetKnowledgeBase(c.Request().Context(), kbID)
	if err != nil {
		h.logger.Error("get knowledge base failed", log.String("kb_id", kbID), log.Error(err))
		return http.StatusUnauthorized, 0
	}

	if kb.AccessSettings.IsForbidden {
		h.logger.Warn("access forbidden", log.String("kb_id", kbID))
		return http.StatusForbidden, 0
	}

	// 未开启认证
	if !kb.AccessSettings.EnterpriseAuth.Enabled && !kb.AccessSettings.SimpleAuth.Enabled {
		return http.StatusOK, 0
	}

	sess, err := session.Get(domain.SessionName, c)
	if err != nil {
		if logMissing {
			h.logger.Error("session get failed", log.Error(err))
		}
		return http.StatusUnauthorized, 0
	}

	KbIDSess, ok := sess.Values["kb_id"].(string)
	if !ok || kbID == "" || KbIDSess != kb.ID {
		if logMissing {
			h.logger.Error("kb_id valid failed", log.Error(err))
		}
		return http.StatusUnauthorized, 0
	}

	// 企业认证
	if kb.AccessSettings.EnterpriseAuth.Enabled {
		userId, ok := sess.Values["user_id"].(uint)
		if !ok || userId == 0 {
			if logMissing {
				h.logger.Error("session user_id get failed", log.Error(err))
			}
			return http.StatusUnauthorized, 0
		}
		// a WeCom-protected knowledge base only accepts WeCom sessions, so
		// sessions from a previously configured source stop working
		if kb.AccessSettings.SourceType == consts.SourceTypeWeCom {
			src, _ := sess.Values["source_type"].(string)
			wecomUserID, _ := sess.Values[domain.SessionWecomUserIDKey].(string)
			// re-check that the member is still active and still allowed
			// (cached for a few minutes; reset by an api restart)
			if src != string(consts.SourceTypeWeCom) || h.wecomUsecase == nil ||
				!h.wecomUsecase.SessionMemberAllowed(c.Request().Context(), wecomUserID) {
				return http.StatusUnauthorized, 0
			}
		}
		return http.StatusOK, userId
	}

	return http.StatusOK, 0
}
