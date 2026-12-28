package share

import (
	"github.com/google/wire"

	"github.com/chaitin/panda-wiki/pkg/captcha"
)

type ShareHandler struct {
	ShareNodeHandler         *ShareNodeHandler
	ShareNavHandler          *ShareNavHandler
	ShareAppHandler          *ShareAppHandler
	ShareChatHandler         *ShareChatHandler
	ShareSitemapHandler      *ShareSitemapHandler
	ShareStatHandler         *ShareStatHandler
	ShareCommentHandler      *ShareCommentHandler
	ShareAuthHandler         *ShareAuthHandler
	ShareConversationHandler *ShareConversationHandler
	ShareWechatHandler       *ShareWechatHandler
	ShareCaptchaHandler      *ShareCaptchaHandler
	OpenapiV1Handler         *OpenapiV1Handler
	ShareCommonHandler       *ShareCommonHandler
	ShareWecomAuthHandler    *ShareWecomAuthHandler
	ShareContributeHandler   *ShareContributeHandler
	ShareDocFeedbackHandler  *ShareDocFeedbackHandler
	ShareMCPReaderHandler    *ShareMCPReaderHandler
	ShareLinkHandler         *ShareLinkHandler
}

var ProviderSet = wire.NewSet(
	captcha.NewCaptcha,

	NewShareNodeHandler,
	NewShareNavHandler,
	NewShareAppHandler,
	NewShareChatHandler,
	NewShareSitemapHandler,
	NewShareStatHandler,
	NewShareCommentHandler,
	NewShareAuthHandler,
	NewShareConversationHandler,
	NewShareWechatHandler,
	NewShareCaptchaHandler,
	NewShareCommonHandler,
	NewOpenapiV1Handler,
	NewShareWecomAuthHandler,
	NewShareContributeHandler,
	NewShareDocFeedbackHandler,
	NewShareMCPReaderHandler,
	NewShareLinkHandler,

	wire.Struct(new(ShareHandler), "*"),
)
