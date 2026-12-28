package v1

import (
	"github.com/google/wire"

	"github.com/chaitin/panda-wiki/handler"
	"github.com/chaitin/panda-wiki/handler/mcp"
	"github.com/chaitin/panda-wiki/middleware"
	"github.com/chaitin/panda-wiki/usecase"
)

type APIHandlers struct {
	UserHandler          *UserHandler
	KnowledgeBaseHandler *KnowledgeBaseHandler
	NodeHandler          *NodeHandler
	AppHandler           *AppHandler
	FileHandler          *FileHandler
	ModelHandler         *ModelHandler
	ConversationHandler  *ConversationHandler
	CrawlerHandler       *CrawlerHandler
	CreationHandler      *CreationHandler
	StatHandler          *StatHandler
	CommentHandler       *CommentHandler
	AuthV1Handler        *AuthV1Handler
	NavHandler           *NavHandler
	WecomLoginHandler    *WecomLoginHandler
	MCPTokenHandler      *MCPTokenHandler
	MCPReaderHandler     *MCPReaderHandler
	AuthGroupHandler     *AuthGroupHandler
	ContributeHandler    *ContributeHandler
	QASettingHandler     *QASettingHandler
	AuthGroupSyncHandler *AuthGroupSyncHandler
	MCPHandler           *mcp.Handler
	MCPReaderServer      *mcp.ReaderHandler
	DocFeedbackHandler   *DocFeedbackHandler
	APITokenHandler      *APITokenHandler
	FileAccessHandler    *FileAccessHandler
	ShareLinkHandler     *ShareLinkHandler
}

var ProviderSet = wire.NewSet(
	middleware.ProviderSet,
	usecase.ProviderSet,

	handler.NewBaseHandler,
	NewNodeHandler,
	NewAppHandler,
	NewConversationHandler,
	NewUserHandler,
	NewFileHandler,
	NewModelHandler,
	NewKnowledgeBaseHandler,
	NewCrawlerHandler,
	NewCreationHandler,
	NewStatHandler,
	NewCommentHandler,
	NewAuthV1Handler,
	NewNavHandler,
	NewWecomLoginHandler,
	NewMCPTokenHandler,
	NewMCPReaderHandler,
	NewAuthGroupHandler,
	NewContributeHandler,
	NewQASettingHandler,
	NewAuthGroupSyncHandler,
	mcp.NewHandler,
	mcp.NewReaderHandler,
	NewDocFeedbackHandler,
	NewAPITokenHandler,
	NewFileAccessHandler,
	NewShareLinkHandler,

	wire.Struct(new(APIHandlers), "*"),
)
