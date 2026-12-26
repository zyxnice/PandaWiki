package usecase

import (
	"context"
	"runtime/debug"
	"sync"
	"time"

	modelkit "github.com/chaitin/ModelKit/v2/usecase"
	"github.com/cloudwego/eino/schema"
	"github.com/google/uuid"
	"gorm.io/gorm"

	"github.com/chaitin/panda-wiki/consts"
	"github.com/chaitin/panda-wiki/domain"
	"github.com/chaitin/panda-wiki/log"
	"github.com/chaitin/panda-wiki/repo/pg"
	"github.com/chaitin/panda-wiki/utils"
)

type ChatUsecase struct {
	llmUsecase          *LLMUsecase
	conversationUsecase *ConversationUsecase
	modelUsecase        *ModelUsecase
	appRepo             *pg.AppRepository
	blockWordRepo       *pg.BlockWordRepo
	kbRepo              *pg.KnowledgeBaseRepository
	nodeRepo            *pg.NodeRepository
	AuthRepo            *pg.AuthRepo
	access              *ShareAccessUsecase
	logger              *log.Logger
	modelkit            *modelkit.ModelKit
	// answering: the questions this process is answering right now
	answering answeringQuestions
}

// answeringQuestions are the ids of the questions being answered. Another
// question of the same conversation asked meanwhile leaves them out of its
// history: given to the model, they would be answered with it. A question
// without an answer that is not being answered (the asker stopped or left,
// the answer failed) stays in the history. Only the questions of this
// process are known: with several api processes, one being answered by
// another process is kept, as before they were recorded.
//
// So that a question being answered is always recorded, has its answer
// saved, or both, things happen in this order (ChatUsecase.Chat):
//
//	start(id) < question saved < answer saved (when there is one) < done()
//
// and a question takes its snapshot() after it is saved and before reading
// its conversation. Any question saved before it is then in the snapshot,
// or has its answer among the messages read, or will have none (stopped,
// failed). A stopped one is no longer in the snapshot either way.
type answeringQuestions struct {
	mu  sync.Mutex
	ids map[string]context.Context // question id -> context of its request
}

// start records id, being answered for the request of ctx, until the
// returned function is called.
func (a *answeringQuestions) start(ctx context.Context, id string) (done func()) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.ids == nil {
		a.ids = map[string]context.Context{}
	}
	a.ids[id] = ctx
	return func() {
		a.mu.Lock()
		defer a.mu.Unlock()
		delete(a.ids, id)
	}
}

// snapshot returns the ids of the questions being answered now. Once its
// request is cancelled (the asker stopped or left) a question no longer is,
// even before its stream got to the end: the next question may be asked
// right away.
func (a *answeringQuestions) snapshot() map[string]bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	ids := make(map[string]bool, len(a.ids))
	for id, ctx := range a.ids {
		if ctx.Err() == nil {
			ids[id] = true
		}
	}
	return ids
}

func NewChatUsecase(llmUsecase *LLMUsecase, kbRepo *pg.KnowledgeBaseRepository, conversationUsecase *ConversationUsecase, modelUsecase *ModelUsecase, appRepo *pg.AppRepository,
	blockWordRepo *pg.BlockWordRepo, nodeRepo *pg.NodeRepository, authRepo *pg.AuthRepo, logger *log.Logger, access *ShareAccessUsecase) (*ChatUsecase, error) {
	modelkit := modelkit.NewModelKit(logger.Logger)
	u := &ChatUsecase{
		llmUsecase:          llmUsecase,
		conversationUsecase: conversationUsecase,
		modelUsecase:        modelUsecase,
		appRepo:             appRepo,
		blockWordRepo:       blockWordRepo,
		kbRepo:              kbRepo,
		nodeRepo:            nodeRepo,
		AuthRepo:            authRepo,
		access:              access,
		logger:              logger.WithModule("usecase.chat"),
		modelkit:            modelkit,
	}
	return u, nil
}

func (u *ChatUsecase) Chat(ctx context.Context, req *domain.ChatRequest) (<-chan domain.SSEEvent, error) {
	eventCh := make(chan domain.SSEEvent, 100)
	go func() {
		defer close(eventCh)
		defer u.recoverStream(ctx, eventCh, "chat")
		// 1. get app detail and validate app
		app, err := u.appRepo.GetOrCreateAppByKBIDAndType(ctx, req.KBID, req.AppType)
		if err != nil {
			eventCh <- domain.SSEEvent{Type: "error", Content: "app not found"}
			return
		}
		req.KBID = app.KBID
		req.AppID = app.ID
		req.AppType = app.Type
		// 2. get model and validate model
		model, err := u.modelUsecase.GetChatModel(ctx)
		if err != nil {
			if err == gorm.ErrRecordNotFound {
				eventCh <- domain.SSEEvent{Type: "error", Content: "请前往管理后台，点击右上角的“系统设置”配置推理大模型。"}
			} else {
				eventCh <- domain.SSEEvent{Type: "error", Content: "模型获取失败"}
			}
			return
		}
		req.ModelInfo = model
		// the asker: web readers are who the share session says they are;
		// widgets and bots act as their knowledge base's own bot identity
		// (open documents only when it has none), never as a bot of another
		// knowledge base
		if req.AppType != domain.AppTypeWeb {
			visitor, err := u.access.BotVisitor(ctx, req.KBID, req.AppType.ToSourceType())
			if err != nil {
				u.logger.Error("failed to get bot identity", log.Error(err))
				eventCh <- domain.SSEEvent{Type: "error", Content: "failed to get auth groupIds"}
				return
			}
			req.Info.UserInfo.AuthUserID = visitor.AuthID
		}
		scope := u.access.AnswerScope(req.KBID, domain.ShareVisitor{AuthID: req.Info.UserInfo.AuthUserID})
		// 3. conversation management
		if req.AppType == domain.AppTypeWechatServiceBot || req.AppType == domain.AppTypeWechatBot || req.AppType == domain.AppTypeWecomAIBot { // wechat service has its own id
			nonce := uuid.New().String()
			eventCh <- domain.SSEEvent{Type: "conversation_id", Content: req.ConversationID}
			eventCh <- domain.SSEEvent{Type: "nonce", Content: nonce}
			err = u.conversationUsecase.CreateConversation(ctx, &domain.Conversation{
				ID:        req.ConversationID,
				Nonce:     nonce,
				AppID:     req.AppID,
				KBID:      req.KBID,
				Subject:   req.Message,
				RemoteIP:  req.RemoteIP,
				Info:      req.Info,
				CreatedAt: time.Now(),
			})
			if err != nil {
				u.logger.Error("failed to create chat conversation", log.Error(err))
				eventCh <- domain.SSEEvent{Type: "error", Content: "failed to create chat conversation"}
				return
			}
		} else if req.ConversationID == "" {
			id, err := uuid.NewV7()
			if err != nil {
				u.logger.Error("failed to generate conversation uuid", log.Error(err))
				id = uuid.New()
			}
			conversationID := id.String()
			req.ConversationID = conversationID
			nonce := uuid.New().String()
			eventCh <- domain.SSEEvent{Type: "conversation_id", Content: conversationID}
			eventCh <- domain.SSEEvent{Type: "nonce", Content: nonce}
			err = u.conversationUsecase.CreateConversation(ctx, &domain.Conversation{
				ID:        conversationID,
				Nonce:     nonce,
				AppID:     req.AppID,
				KBID:      req.KBID,
				Subject:   req.Message,
				RemoteIP:  req.RemoteIP,
				Info:      req.Info,
				CreatedAt: time.Now(),
			})
			if err != nil {
				u.logger.Error("failed to create chat conversation", log.Error(err))
				eventCh <- domain.SSEEvent{Type: "error", Content: "failed to create chat conversation"}
				return
			}
		} else {
			if req.Nonce == "" {
				eventCh <- domain.SSEEvent{Type: "error", Content: "nonce is required"}
				return
			}
			// the conversation must be one of this knowledge base's app and,
			// for a signed-in reader's conversation, the reader's own
			err := u.conversationUsecase.ValidateContinuation(ctx, req.KBID, req.AppID, req.ConversationID, req.Nonce, req.Info.UserInfo.AuthUserID)
			if err != nil {
				u.logger.Error("failed to validate chat conversation nonce", log.Error(err))
				eventCh <- domain.SSEEvent{Type: "error", Content: "validate chat conversation nonce failed"}
				return
			}
		}

		messageId := uuid.New().String()
		eventCh <- domain.SSEEvent{Type: "message_id", Content: messageId}
		userMessageId := uuid.New().String()
		// recorded before the question is saved, so whoever reads it also
		// knows it is being answered; until the stream ends however it ends
		// (answered, refused, failed, cancelled or panicked), which is after
		// its answer, if any, is saved: every path saves it before it
		// returns (see answeringQuestions)
		defer u.answering.start(ctx, userMessageId)()
		// save user question to conversation message
		if err := u.conversationUsecase.CreateChatConversationMessage(ctx, req.KBID, &domain.ConversationMessage{
			ID:             userMessageId,
			ConversationID: req.ConversationID,
			KBID:           req.KBID,
			AppID:          req.AppID,
			Role:           schema.User,
			Content:        req.Message,
			ImagePaths:     req.ImagePaths,
			RemoteIP:       req.RemoteIP,
		}); err != nil {
			u.logger.Error("failed to save user question to conversation message", log.Error(err))
			eventCh <- domain.SSEEvent{Type: "error", Content: "failed to save user question to conversation message"}
			return
		}
		// extra1. if user set question block words then check it
		wordFilter, err := u.blockWordRepo.GetBlockWordFilter(ctx, req.KBID)
		if err != nil {
			u.logger.Error("failed to get question block words", log.Error(err))
			eventCh <- domain.SSEEvent{Type: "error", Content: "failed to get question block words"}
			return
		}
		if wordFilter != nil { // check --> filter
			if err := wordFilter.DFA.Check(req.Message); err != nil { // exist then return err
				answer := domain.BlockedQuestionAnswer
				eventCh <- domain.SSEEvent{Type: "error", Content: answer, Blocked: true}
				// save ai answer and set it err
				if err := u.conversationUsecase.CreateAnswerMessage(context.Background(), &domain.ConversationMessage{
					ID:             messageId,
					ConversationID: req.ConversationID,
					KBID:           req.KBID,
					AppID:          req.AppID,
					Role:           schema.Assistant,
					Content:        answer,
					Provider:       req.ModelInfo.Provider,
					Model:          string(req.ModelInfo.Model),
					RemoteIP:       req.RemoteIP,
					ParentID:       userMessageId,
				}, NewAnswerSources()); err != nil {
					u.logger.Error("failed to save assistant answer to conversation message", log.Error(err))
					eventCh <- domain.SSEEvent{Type: "error", Content: "failed to save assistant answer to conversation message"}
					return
				}
				return
			}
		}

		messages, rankedNodes, sources, err := u.llmUsecase.BuildConversationMessageWithRAG(ctx, req.ConversationID, userMessageId, req.KBID, scope, req.Prompt, wordFilter, u.answering.snapshot)
		if err != nil {
			u.logger.Error("build messages failed", log.Error(err))
			eventCh <- domain.SSEEvent{Type: "error", Content: err.Error()}
			return
		}

		u.logger.Debug("message:", log.Any("schema", messages))
		for _, node := range rankedNodes {
			if node.HideSource {
				continue
			}
			chunkResult := domain.NodeContentChunkSSE{
				NodeID:        node.NodeID,
				Name:          node.NodeName,
				Summary:       node.NodeSummary,
				NodePathNames: node.NodePathNames,
			}
			eventCh <- domain.SSEEvent{Type: "chunk_result", ChunkResult: &chunkResult}
		}
		// 5. LLM inference (streaming callback), message storage, token statistics
		answer := ""
		usage := schema.TokenUsage{}

		modelkitModel, err := req.ModelInfo.ToModelkitModel()
		if err != nil {
			u.logger.Error("failed to convert model to modelkit model", log.Error(err))
			eventCh <- domain.SSEEvent{Type: "error", Content: "failed to convert model to modelkit model"}
			return
		}
		chatModel, err := u.modelkit.GetChatModel(ctx, modelkitModel)

		if err != nil {
			u.logger.Error("failed to get chat model", log.Error(err))
			eventCh <- domain.SSEEvent{Type: "error", Content: "failed to get chat model"}
			return
		}
		// get words
		onChunkAC, flushBuffer := u.CreateAcOnChunk(&answer, eventCh, wordFilter)

		var chatErr error
		thinking := 0
		if req.AppType == domain.AppTypeOpenAIAPI {
			thinking, chatErr = u.chatWithoutThinking(ctx, chatModel, messages, &usage, onChunkAC, eventCh)
		} else {
			chatErr = u.llmUsecase.ChatWithAgent(ctx, chatModel, messages, &usage, onChunkAC)
		}

		// 处理缓冲区中剩余的内容
		if flushBuffer != nil {
			flushBuffer(ctx, "data")
		}
		if thinking > 0 {
			// masking replaces characters one by one, so the count still fits
			answer = string([]rune(answer)[thinking:])
			eventCh <- domain.SSEEvent{Type: "answer", Content: answer}
		}

		// save assistant answer to conversation message

		if err := u.conversationUsecase.CreateAnswerMessage(ctx, &domain.ConversationMessage{
			ID:               messageId,
			ConversationID:   req.ConversationID,
			KBID:             req.KBID,
			AppID:            req.AppID,
			Role:             schema.Assistant,
			Content:          answer,
			Provider:         req.ModelInfo.Provider,
			Model:            string(req.ModelInfo.Model),
			PromptTokens:     usage.PromptTokens,
			CompletionTokens: usage.CompletionTokens,
			TotalTokens:      usage.TotalTokens,
			RemoteIP:         req.RemoteIP,
			ParentID:         userMessageId,
		}, sources); err != nil {
			u.logger.Error("failed to save assistant answer to conversation message", log.Error(err))
			eventCh <- domain.SSEEvent{Type: "error", Content: "failed to save assistant answer to conversation message"}
			return
		}
		// update model usage
		if err := u.modelUsecase.UpdateUsage(ctx, req.ModelInfo.ID, &usage); err != nil {
			u.logger.Error("failed to update model usage", log.Error(err))
			eventCh <- domain.SSEEvent{Type: "error", Content: "failed to update model usage"}
			return
		}

		if chatErr != nil {
			u.logger.Error("对话失败", log.Error(chatErr))
			eventCh <- domain.SSEEvent{Type: "error", Content: "对话失败，请稍后再试"}
			return
		}
		eventCh <- domain.SSEEvent{Type: "done", Usage: &domain.OpenAIUsage{PromptTokens: usage.PromptTokens, CompletionTokens: usage.CompletionTokens, TotalTokens: usage.TotalTokens}}
	}()
	return eventCh, nil
}

func (u *ChatUsecase) ChatRagOnly(ctx context.Context, req *domain.ChatRagOnlyRequest) (<-chan domain.SSEEvent, error) {
	eventCh := make(chan domain.SSEEvent, 100)
	go func() {
		defer close(eventCh)
		defer u.recoverStream(ctx, eventCh, "chat_rag_only")

		// extra1. if user set question block words then check it
		wordFilter, err := u.blockWordRepo.GetBlockWordFilter(ctx, req.KBID)
		if err != nil {
			u.logger.Error("failed to get question block words", log.Error(err))
			eventCh <- domain.SSEEvent{Type: "error", Content: "failed to get question block words"}
			return
		}
		if wordFilter != nil { // check --> filter
			if err := wordFilter.DFA.Check(req.Message); err != nil { // exist then return err
				answer := domain.BlockedQuestionAnswer
				eventCh <- domain.SSEEvent{Type: "error", Content: answer}
				return
			}
		}

		if req.AppType != domain.AppTypeWeb {
			visitor, err := u.access.BotVisitor(ctx, req.KBID, req.AppType.ToSourceType())
			if err != nil {
				u.logger.Error("failed to get bot identity", log.Error(err))
				eventCh <- domain.SSEEvent{Type: "error", Content: "failed to get auth groupIds"}
				return
			}
			req.UserInfo.AuthUserID = visitor.AuthID
		}
		scope := u.access.AnswerScope(req.KBID, domain.ShareVisitor{AuthID: req.UserInfo.AuthUserID})
		groupIds, err := scope.GroupIDs(ctx)
		if err != nil {
			u.logger.Error("failed to get auth groupIds", log.Error(err))
			eventCh <- domain.SSEEvent{Type: "error", Content: "failed to get auth groupIds"}
			return
		}

		// retrieve documents
		kb, err := u.kbRepo.GetKnowledgeBaseByID(ctx, req.KBID)
		if err != nil {
			u.logger.Error("failed to get kb", log.Error(err))
			eventCh <- domain.SSEEvent{Type: "error", Content: "failed to get kb"}
			return
		}
		_, rankedNodes, err := u.llmUsecase.GetRankNodes(ctx, GetRankNodesRequest{
			DatasetID:           kb.DatasetID,
			Question:            req.Message,
			GroupIDs:            groupIds,
			HistoryMessages:     nil,
			SimilarityThreshold: 0,
			MaxChunksPerDoc:     1,
		})
		if err == nil {
			rankedNodes, err = scope.RankedNodes(ctx, rankedNodes)
		}
		if err != nil {
			u.logger.Error("failed to get rank nodes", log.Error(err))
			eventCh <- domain.SSEEvent{Type: "error", Content: "failed to get rank nodes"}
			return
		}
		documents := domain.FormatNodeChunks(rankedNodes, kb.AccessSettings.BaseURL)
		u.logger.Debug("documents", log.String("documents", documents))

		// send only the documents part
		eventCh <- domain.SSEEvent{Type: "data", Content: documents}
		eventCh <- domain.SSEEvent{Type: "done"}
	}()
	return eventCh, nil
}

// streamErrorSendTimeout bounds how long a panicked stream waits to hand
// its error event to a reader that stopped reading.
var streamErrorSendTimeout = 5 * time.Second

// recoverStream is deferred (after close(eventCh)) in the goroutines that
// produce a chat stream: a panic is logged with its stack, the client gets
// a generic error event (never the panic value), and the deferred close
// still runs. The send gives up when the request is cancelled or after
// streamErrorSendTimeout, so a reader that went away cannot leak the
// goroutine.
func (u *ChatUsecase) recoverStream(ctx context.Context, eventCh chan<- domain.SSEEvent, stream string) {
	r := recover()
	if r == nil {
		return
	}
	u.logger.Error("chat stream panicked", log.String("stream", stream), log.Any("panic", r), log.String("stack", string(debug.Stack())))
	t := time.NewTimer(streamErrorSendTimeout)
	defer t.Stop()
	select {
	case eventCh <- domain.SSEEvent{Type: "error", Content: "对话失败，请稍后再试"}:
	case <-ctx.Done():
	case <-t.C:
	}
}

// CreateAcOnChunk returns the callback that sends an answer chunk with the
// words of filter masked, and the one that sends what is held back at the
// end. filter is the list read when the question came in: one answer is
// checked against one list. The last BuffSize-1 characters are held back as
// the model wrote them, so a word split between chunks is still found, also
// when a shorter word inside it was found first.
func (u *ChatUsecase) CreateAcOnChunk(answer *string, eventCh chan<- domain.SSEEvent, filter *utils.DFAInstance) (func(ctx context.Context, dataType, chunk string) error,
	func(ctx context.Context, dataType string)) {
	// 如果用户没有设置敏感词，不需要处理
	if filter == nil {
		onChunk := func(ctx context.Context, dataType, chunk string) error {
			*answer += chunk
			eventCh <- domain.SSEEvent{Type: dataType, Content: chunk}
			return nil
		}
		return onChunk, nil
	}

	var held []rune   // not sent yet; runes, words are counted in characters
	var masked []bool // characters of held that are part of a word
	send := func(dataType string, n int) {
		part := held[:n]
		for i := range part {
			if masked[i] {
				part[i] = '🚫'
			}
		}
		held, masked = held[n:], masked[n:]
		*answer += string(part)
		eventCh <- domain.SSEEvent{Type: dataType, Content: string(part)}
	}

	onChunk := func(ctx context.Context, dataType, chunk string) error {
		held = append(held, []rune(chunk)...)
		masked = append(masked, make([]bool, len(held)-len(masked))...)
		filter.DFA.Mark(held, masked)
		// every word that starts in the part sent now has been seen whole
		if n := len(held) - filter.BuffSize + 1; n > 0 {
			send(dataType, n)
		}
		return nil
	}

	flushBuffer := func(ctx context.Context, dataType string) {
		if len(held) > 0 {
			send(dataType, len(held))
		}
	}

	return onChunk, flushBuffer
}

// WidgetSearch is Search for the widget, which has no login: it searches
// as this knowledge base's widget identity, like widget questions do.
func (u *ChatUsecase) WidgetSearch(ctx context.Context, req *domain.ChatSearchReq) (*domain.ChatSearchResp, error) {
	visitor, err := u.access.BotVisitor(ctx, req.KBID, consts.SourceTypeWidget)
	if err != nil {
		return nil, err
	}
	req.AuthUserID = visitor.AuthID
	return u.Search(ctx, req)
}

// searchMaxDocs is how many documents Search returns at most.
const searchMaxDocs = 10

// Search returns the documents matching the question that the asker may
// open (visitable); the asker is req.AuthUserID (0: anonymous, open
// documents only). Direct matches come first (domain.SearchMatchDirect);
// each document is listed once, and documents the asker may not open
// neither take a place nor show in any other way.
func (u *ChatUsecase) Search(ctx context.Context, req *domain.ChatSearchReq) (*domain.ChatSearchResp, error) {
	nodes, err := u.searchDocs(ctx, req)
	if err != nil {
		return nil, err
	}
	resp := domain.ChatSearchResp{}
	for _, node := range nodes {
		chunkResult := domain.NodeContentChunkSSE{
			NodeID:        node.NodeID,
			Name:          node.NodeName,
			Summary:       node.NodeSummary,
			Emoji:         node.NodeEmoji,
			NodePathNames: node.NodePathNames,
			Match:         node.Match,
		}
		resp.NodeResult = append(resp.NodeResult, chunkResult)
	}
	return &resp, nil
}

// searchDocs finds the documents of Search, with the parts that matched.
func (u *ChatUsecase) searchDocs(ctx context.Context, req *domain.ChatSearchReq) ([]*domain.RankedNodeChunks, error) {
	scope := u.access.AnswerScope(req.KBID, domain.ShareVisitor{AuthID: req.AuthUserID})
	groupIds, err := scope.GroupIDs(ctx)
	if err != nil {
		return nil, utils.AtStep("get user groups", err)
	}
	kb, err := u.kbRepo.GetKnowledgeBaseByID(ctx, req.KBID)
	if err != nil {
		return nil, utils.AtStep("get knowledge base", err)
	}
	_, rankedNodes, err := u.llmUsecase.GetRankNodes(ctx, GetRankNodesRequest{
		DatasetID:           kb.DatasetID,
		Question:            req.Message,
		GroupIDs:            groupIds,
		SimilarityThreshold: 0.2,
		HistoryMessages:     nil,
		ListableDocs:        scope.ListableDocs,
	})
	if err != nil {
		return nil, err
	}
	rankedNodes, err = scope.RankedNodes(ctx, rankedNodes)
	if err != nil {
		return nil, utils.AtStep("check access", err)
	}

	var found []*domain.RankedNodeChunks
	listed := make(map[string]bool)
	for _, node := range rankedNodes {
		if node.HideSource || listed[node.NodeID] { // not visitable; another version of the same document
			continue
		}
		if len(found) == searchMaxDocs {
			break
		}
		listed[node.NodeID] = true
		found = append(found, node)
	}
	return found, nil
}
