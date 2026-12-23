package mq

import (
	"github.com/google/wire"

	"github.com/chaitin/panda-wiki/repo/ipdb"
	"github.com/chaitin/panda-wiki/repo/mq"
	"github.com/chaitin/panda-wiki/repo/pg"
	"github.com/chaitin/panda-wiki/store/rag"
	"github.com/chaitin/panda-wiki/store/s3"
	"github.com/chaitin/panda-wiki/usecase"
)

type MQHandlers struct {
	RAGMQHandler        *RAGMQHandler
	RagDocUpdateHandler *RagDocUpdateHandler
	StatCronHandler     *CronHandler
	MCPAuditCron        *MCPAuditCronHandler
	FileBackfill        *FileBackfillHandler
}

var ProviderSet = wire.NewSet(
	pg.ProviderSet,
	rag.ProviderSet,
	mq.ProviderSet,
	ipdb.ProviderSet,
	s3.ProviderSet,

	usecase.NewLLMUsecase,
	usecase.NewStatUseCase,
	usecase.NewNodeUsecase,
	usecase.NewModelUsecase,
	usecase.NewShareAccessUsecase,

	NewRAGMQHandler,
	NewRagDocUpdateHandler,
	NewCronHandler,
	NewMCPAuditCronHandler,
	NewFileBackfillHandler,

	wire.Struct(new(MQHandlers), "*"),
)
