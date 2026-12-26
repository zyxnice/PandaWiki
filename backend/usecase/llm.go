package usecase

import (
	"context"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	modelkit "github.com/chaitin/ModelKit/v2/usecase"
	"github.com/cloudwego/eino-ext/components/model/deepseek"
	"github.com/cloudwego/eino/components/model"
	"github.com/cloudwego/eino/components/prompt"
	"github.com/cloudwego/eino/schema"
	"github.com/pkoukk/tiktoken-go"
	"github.com/samber/lo"

	"github.com/chaitin/panda-wiki/config"
	"github.com/chaitin/panda-wiki/domain"
	"github.com/chaitin/panda-wiki/log"
	"github.com/chaitin/panda-wiki/repo/pg"
	"github.com/chaitin/panda-wiki/store/rag"
	"github.com/chaitin/panda-wiki/utils"
)

type LLMUsecase struct {
	rag              rag.RAGService
	conversationRepo *pg.ConversationRepository
	kbRepo           *pg.KnowledgeBaseRepository
	nodeRepo         *pg.NodeRepository
	modelRepo        *pg.ModelRepository
	promptRepo       *pg.PromptRepo
	config           *config.Config
	logger           *log.Logger
	modelkit         *modelkit.ModelKit
}

const (
	summaryChunkTokenLimit = 30720 // 30KB tokens per chunk
	summaryMaxChunks       = 4     // max chunks to process for summary
)

func NewLLMUsecase(config *config.Config, rag rag.RAGService, conversationRepo *pg.ConversationRepository, kbRepo *pg.KnowledgeBaseRepository, nodeRepo *pg.NodeRepository, modelRepo *pg.ModelRepository, promptRepo *pg.PromptRepo, logger *log.Logger) *LLMUsecase {
	tiktoken.SetBpeLoader(&utils.Localloader{})
	modelkit := modelkit.NewModelKit(logger.Logger)
	return &LLMUsecase{
		config:           config,
		rag:              rag,
		conversationRepo: conversationRepo,
		kbRepo:           kbRepo,
		nodeRepo:         nodeRepo,
		modelRepo:        modelRepo,
		promptRepo:       promptRepo,
		logger:           logger.WithModule("usecase.llm"),
		modelkit:         modelkit,
	}
}

// BuildConversationMessageWithRAG builds the prompt for the question
// questionID of the conversation within scope (the asker's documents and
// earlier answers). It returns the messages, the documents in the prompt and
// the sources to record with the answer. The history is put together by
// conversationHistory, with wordFilter (nil: no words) and the questions
// answering (nil: none) returns as being answered.
func (u *LLMUsecase) BuildConversationMessageWithRAG(
	ctx context.Context,
	conversationID string,
	questionID string,
	kbID string,
	scope *AnswerScope,
	systemPrompt string,
	wordFilter *utils.DFAInstance,
	answering func() map[string]bool,
) ([]*schema.Message, []*domain.RankedNodeChunks, *AnswerSources, error) {
	messages := make([]*schema.Message, 0)
	rankedNodes := make([]*domain.RankedNodeChunks, 0)
	sources := NewAnswerSources()

	// what is being answered is taken once, before the messages are read,
	// and nothing else decides it below (history and the rewritten query
	// alike). A question answered in between has its answer among the
	// messages read (it is saved before its question is no longer
	// recorded); looking afterwards would find it neither recorded nor
	// answered, and give it to the model as a question without answer.
	var beingAnswered map[string]bool
	if answering != nil {
		beingAnswered = answering()
	}
	all, err := u.conversationRepo.GetConversationMessagesByID(ctx, conversationID)
	if err != nil {
		u.logger.Error("get conversation messages failed", log.Error(err))
		return nil, nil, nil, errors.New("get conversation messages failed")
	}
	current, msgs := conversationHistory(all, questionID, wordFilter, beingAnswered)
	if current == nil {
		u.logger.Error("question not in its conversation", log.String("conversation_id", conversationID), log.String("question_id", questionID))
		return nil, nil, nil, errors.New("get conversation messages failed")
	}
	// the question last: what comes before it is its history
	msgs = append(msgs, current)
	if len(msgs) > 0 {
		// earlier answers built from documents the asker may no longer use
		// (or whose sources are unknown) are not fed back to the model; the
		// others are (as history and for rewriting the question), so the
		// new answer inherits their sources
		history, err := scope.History(ctx, msgs)
		if err != nil {
			u.logger.Error("check history answers failed", log.Error(err))
			return nil, nil, nil, errors.New("check history answers failed")
		}
		unusable := history.Unusable
		sources = history.Inherited
		groupIDs, err := scope.GroupIDs(ctx)
		if err != nil {
			u.logger.Error("get auth groupIds failed", log.Error(err))
			return nil, nil, nil, errors.New("failed to get auth groupIds")
		}
		historyMessages := make([]*schema.Message, 0)
		for _, msg := range msgs {
			switch msg.Role {
			case schema.Assistant:
				content := msg.Content
				if unusable[msg.ID] {
					content = domain.UnavailableAnswerContent
				}
				historyMessages = append(historyMessages, schema.AssistantMessage(content, nil))
			case schema.User:
				content := u.formatMessageWithImages(msg.Content, msg.ImagePaths)
				historyMessages = append(historyMessages, schema.UserMessage(content))
			default:
				continue
			}
		}
		if len(historyMessages) > 0 {
			question := historyMessages[len(historyMessages)-1].Content
			var rewrittenQuery string
			systemPrompt = u.usableSystemPrompt(ctx, kbID, systemPrompt)

			template := prompt.FromMessages(schema.GoTemplate,
				schema.SystemMessage(systemPrompt),
				schema.UserMessage(domain.UserQuestionFormatter),
			)
			kb, err := u.kbRepo.GetKnowledgeBaseByID(ctx, kbID)
			if err != nil {
				u.logger.Error("get kb failed", log.Error(err))
				return nil, nil, nil, errors.New("get kb failed")
			}
			rewrittenQuery, rankedNodes, err = u.GetRankNodes(ctx, GetRankNodesRequest{
				DatasetID:           kb.DatasetID,
				Question:            question,
				GroupIDs:            groupIDs,
				SimilarityThreshold: 0.2,
				HistoryMessages:     historyMessages[:len(historyMessages)-1],
			})
			if err != nil {
				u.logger.Error("get rank nodes failed", log.Error(err))
				return nil, nil, nil, errors.New("get rank nodes failed")
			}
			rankedNodes, err = scope.RankedNodes(ctx, rankedNodes)
			if err != nil {
				u.logger.Error("check rank nodes access failed", log.Error(err))
				return nil, nil, nil, errors.New("get rank nodes failed")
			}
			sources.AddRanked(rankedNodes)
			documents := domain.FormatNodeChunks(rankedNodes, kb.AccessSettings.BaseURL)
			u.logger.Debug("documents", log.String("documents", documents))

			formattedMessages, err := template.Format(ctx, domain.PromptVars(time.Now().Format("2006-01-02"), rewrittenQuery, documents))
			if err != nil {
				u.logger.Error("format messages failed", log.Error(err))
				return nil, nil, nil, errors.New("format messages failed")
			}
			messages = slices.Insert(formattedMessages, 1, historyMessages[:len(historyMessages)-1]...)
		}
	}
	return messages, rankedNodes, sources, nil
}

// conversationHistory returns the question questionID among the messages
// of its conversation (all, as read: oldest first) and its history, what is
// given to the model before it (nil, nil when it is not there):
//   - only questions saved before it: several questions of a conversation can
//     be asked at once (two tabs, a bot receiving messages in quick
//     succession), the later ones and their answers are not its history;
//   - each question followed by its own answers (by their parent), though
//     another question may have been answered first;
//   - without the questions with a word of filter (nil: no words) or refused
//     for one (answered with domain.BlockedQuestionAnswer, whatever the list
//     is now), and their answers: given as history they would be answered
//     with the next question;
//   - without the questions being answered when it was asked, and their
//     answers: those with no answer saved before it that were answered only
//     after it was saved, or are in answering (taken before all was read);
//     they too would be answered with it;
//   - without empty answers (a failed answer is saved empty), which some
//     models refuse; their question stays, like the questions without an
//     answer that is not coming (the asker stopped or left, the answer
//     failed): the next question may build on them.
//
// Answers saved without their question (older versions) answer the question
// before them; with none before them, or a question that is not there, they
// stay where they are.
func conversationHistory(all []*domain.ConversationMessage, questionID string, filter *utils.DFAInstance, answering map[string]bool) (*domain.ConversationMessage, []*domain.ConversationMessage) {
	at := -1
	for i, msg := range all {
		if msg.ID == questionID && msg.Role == schema.User {
			at = i
			break
		}
	}
	if at < 0 {
		return nil, nil
	}
	// the question of every answer, and what is known of every question;
	// all questions are checked first: an answer may come before its
	// question (both saved at the same time, by rows written before the
	// order was fixed)
	owner := make([]string, len(all))
	isQuestion := make(map[string]bool)
	blocked := make(map[string]bool)
	answeredBefore := make(map[string]bool)
	answeredAfter := make(map[string]bool)
	answers := make(map[string][]*domain.ConversationMessage)
	question := ""
	for i, msg := range all {
		switch msg.Role {
		case schema.User:
			question = msg.ID
			isQuestion[msg.ID] = true
			if filter != nil && filter.DFA.Check(msg.Content) != nil {
				blocked[msg.ID] = true
			}
		case schema.Assistant:
			owner[i] = answeredQuestion(msg, question)
			if msg.Content == domain.BlockedQuestionAnswer {
				blocked[owner[i]] = true
			}
			if i < at {
				answeredBefore[owner[i]] = true
				answers[owner[i]] = append(answers[owner[i]], msg)
			} else {
				answeredAfter[owner[i]] = true
			}
		}
	}
	usable := func(answer *domain.ConversationMessage) bool {
		return answer.Content != domain.BlockedQuestionAnswer && strings.TrimSpace(answer.Content) != ""
	}
	history := make([]*domain.ConversationMessage, 0, at)
	for i, msg := range all[:at] {
		switch msg.Role {
		case schema.User:
			if blocked[msg.ID] || (!answeredBefore[msg.ID] && (answeredAfter[msg.ID] || answering[msg.ID])) {
				continue
			}
			history = append(history, msg)
			for _, answer := range answers[msg.ID] {
				if usable(answer) {
					history = append(history, answer)
				}
			}
		case schema.Assistant:
			// with its question (or left out with it)
			if isQuestion[owner[i]] {
				continue
			}
			if usable(msg) {
				history = append(history, msg)
			}
		default:
			history = append(history, msg)
		}
	}
	return all[at], history
}

// answeredQuestion is the id of the question answer answers; before saves
// recorded it (older versions), the question before it, previous.
func answeredQuestion(answer *domain.ConversationMessage, previous string) string {
	if answer.ParentID != "" {
		return answer.ParentID
	}
	return previous
}

// usableSystemPrompt returns the question answering prompt: given (a prompt
// of the bot itself), else the one saved for the knowledge base, else the
// default. One that cannot be read or would not render (saved before it was
// checked, or changed in the database) is logged and replaced by the
// default, so it never fails the answer.
func (u *LLMUsecase) usableSystemPrompt(ctx context.Context, kbID, given string) string {
	content := given
	if content == "" {
		saved, err := u.promptRepo.GetPromptContent(ctx, kbID)
		if err != nil {
			u.logger.Error("get prompt from settings failed, using the default prompt", log.String("kb_id", kbID), log.Error(err))
		}
		content = saved
	}
	if strings.TrimSpace(content) == "" {
		return domain.SystemDefaultPrompt
	}
	if err := domain.CheckSystemPrompt(content); err != nil {
		u.logger.Error("question answering prompt is unusable, using the default prompt", log.String("kb_id", kbID), log.Error(err))
		return domain.SystemDefaultPrompt
	}
	return content
}

// ChatWithAgent streams the answer of chatModel to onChunk. Thinking that the
// provider returns apart (DeepSeek) is written as <think>...</think> in
// front of the text that follows it, which our pages fold.
func (u *LLMUsecase) ChatWithAgent(
	ctx context.Context,
	chatModel model.BaseChatModel,
	messages []*schema.Message,
	usage *schema.TokenUsage,
	onChunk func(ctx context.Context, dataType, chunk string) error,
) error {
	thinking := false
	return u.streamAnswer(ctx, chatModel, messages, usage, func(chunk string) error {
		if !thinking {
			thinking = true
			chunk = "<think>" + chunk
		}
		return onChunk(ctx, "data", chunk)
	}, func(chunk string) error {
		if thinking {
			thinking = false
			chunk = "</think>\n" + chunk
		}
		return onChunk(ctx, "data", chunk)
	})
}

// streamAnswer reads the answer of chatModel: thinking that the provider
// returns apart goes to onThinking, the text to onText, in the order they
// come in. One piece can carry the end of one and the start of the other.
func (u *LLMUsecase) streamAnswer(
	ctx context.Context,
	chatModel model.BaseChatModel,
	messages []*schema.Message,
	usage *schema.TokenUsage,
	onThinking, onText func(chunk string) error,
) error {
	resp, err := chatModel.Stream(ctx, messages)
	if err != nil {
		return fmt.Errorf("stream failed: %w", err)
	}

	for {
		msg, err := resp.Recv()
		if err == io.EOF {
			break
		}
		if err != nil {
			return fmt.Errorf("recv failed: %w", err)
		}
		// set to usage
		if msg.ResponseMeta != nil && msg.ResponseMeta.Usage != nil {
			*usage = *msg.ResponseMeta.Usage
		}
		if reasoning, ok := deepseek.GetReasoningContent(msg); ok {
			if err := onThinking(reasoning); err != nil {
				return fmt.Errorf("on chunk reasoning: %w", err)
			}
			if msg.Content == "" {
				continue
			}
		}
		if err := onText(msg.Content); err != nil {
			return fmt.Errorf("on chunk data: %w", err)
		}
	}

	return nil
}

func (u *LLMUsecase) Generate(
	ctx context.Context,
	chatModel model.BaseChatModel,
	messages []*schema.Message,
) (string, error) {
	resp, err := chatModel.Generate(ctx, messages)
	if err != nil {
		return "", fmt.Errorf("generate failed: %w", err)
	}
	return resp.Content, nil
}

func (u *LLMUsecase) SummaryNode(ctx context.Context, kbID string, model *domain.Model, name, content string) (string, error) {
	modelkitModel, err := model.ToModelkitModel()
	if err != nil {
		return "", err
	}
	chatModel, err := u.modelkit.GetChatModel(ctx, modelkitModel)
	if err != nil {
		return "", err
	}

	chunks, err := u.SplitByTokenLimit(content, summaryChunkTokenLimit)
	if err != nil {
		return "", err
	}
	if len(chunks) > summaryMaxChunks {
		u.logger.Debug("trim summary chunks for large document", log.String("node", name), log.Int("original_chunks", len(chunks)), log.Int("used_chunks", summaryMaxChunks))
		chunks = chunks[:summaryMaxChunks]
	}

	summaries := make([]string, 0, len(chunks))
	for idx, chunk := range chunks {
		summary, err := u.requestSummary(ctx, kbID, chatModel, name, chunk)
		if err != nil {
			u.logger.Error("Failed to generate summary for chunk", log.Int("chunk_index", idx), log.Error(err))
			continue
		}
		if summary == "" {
			u.logger.Warn("Empty summary returned for chunk", log.Int("chunk_index", idx))
			continue
		}
		summaries = append(summaries, summary)
	}

	if len(summaries) == 0 {
		return "", fmt.Errorf("failed to generate summary for document %s", name)
	}
	if len(summaries) == 1 {
		return summaries[0], nil
	}

	// Join all summaries and generate final summary
	joined := strings.Join(summaries, "\n\n")
	finalSummary, err := u.requestSummary(ctx, kbID, chatModel, name, joined)
	if err != nil {
		u.logger.Error("Failed to generate final summary, using aggregated summaries", log.Error(err))
		// Fallback: return the joined summaries directly
		if len(joined) > 500 {
			return joined[:500] + "...", nil
		}
		return joined, nil
	}
	return finalSummary, nil
}

func (u *LLMUsecase) StreamSummaryNode(
	ctx context.Context,
	kbID string,
	model *domain.Model,
	name, content string,
	onChunk func(ctx context.Context, dataType, chunk string) error,
) error {
	modelkitModel, err := model.ToModelkitModel()
	if err != nil {
		return err
	}
	chatModel, err := u.modelkit.GetChatModel(ctx, modelkitModel)
	if err != nil {
		return err
	}

	chunks, err := u.SplitByTokenLimit(content, summaryChunkTokenLimit)
	if err != nil {
		return err
	}
	if len(chunks) > summaryMaxChunks {
		u.logger.Debug("trim summary chunks for large document", log.String("node", name), log.Int("original_chunks", len(chunks)), log.Int("used_chunks", summaryMaxChunks))
		chunks = chunks[:summaryMaxChunks]
	}

	if len(chunks) == 1 {
		return u.streamSummary(ctx, kbID, chatModel, name, chunks[0], onChunk)
	}

	summaries := make([]string, 0, len(chunks))
	for idx, chunk := range chunks {
		summary, summaryErr := u.requestSummary(ctx, kbID, chatModel, name, chunk)
		if summaryErr != nil {
			u.logger.Error("Failed to generate summary for chunk", log.Int("chunk_index", idx), log.Error(summaryErr))
			continue
		}
		if summary == "" {
			u.logger.Warn("Empty summary returned for chunk", log.Int("chunk_index", idx))
			continue
		}
		summaries = append(summaries, summary)
	}

	if len(summaries) == 0 {
		return fmt.Errorf("failed to generate summary for document %s", name)
	}
	if len(summaries) == 1 {
		if err := onChunk(ctx, "data", summaries[0]); err != nil {
			return fmt.Errorf("on chunk data: %w", err)
		}
		return nil
	}

	joined := strings.Join(summaries, "\n\n")
	if err := u.streamSummary(ctx, kbID, chatModel, name, joined, onChunk); err != nil {
		u.logger.Error("Failed to generate final summary, using aggregated summaries", log.Error(err))
		if len(joined) > 500 {
			joined = joined[:500] + "..."
		}
		if chunkErr := onChunk(ctx, "data", joined); chunkErr != nil {
			return fmt.Errorf("on chunk data: %w", chunkErr)
		}
	}
	return nil
}

func (u *LLMUsecase) trimThinking(summary string) string {
	if !strings.HasPrefix(summary, "<think>") {
		return summary
	}
	endIndex := strings.Index(summary, "</think>")
	if endIndex == -1 {
		return summary
	}
	return strings.TrimSpace(summary[endIndex+len("</think>"):])
}

func (u *LLMUsecase) requestSummary(ctx context.Context, kbID string, chatModel model.BaseChatModel, name, content string) (string, error) {
	summaryPrompt, err := u.promptRepo.GetSummaryPrompt(ctx, kbID)
	if err != nil {
		return "", err
	}

	summary, err := u.Generate(ctx, chatModel, []*schema.Message{
		{
			Role:    "system",
			Content: summaryPrompt,
		},
		{
			Role:    "user",
			Content: fmt.Sprintf("文档名称：%s\n文档内容：%s", name, content),
		},
	})
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(u.trimThinking(summary)), nil
}

func (u *LLMUsecase) streamSummary(
	ctx context.Context,
	kbID string,
	chatModel model.BaseChatModel,
	name, content string,
	onChunk func(ctx context.Context, dataType, chunk string) error,
) error {
	summaryPrompt, err := u.promptRepo.GetSummaryPrompt(ctx, kbID)
	if err != nil {
		return err
	}

	usage := schema.TokenUsage{}
	filter := newThinkingStreamFilter()
	err = u.streamAnswer(ctx, chatModel, []*schema.Message{
		{
			Role:    "system",
			Content: summaryPrompt,
		},
		{
			Role:    "user",
			Content: fmt.Sprintf("文档名称：%s\n文档内容：%s", name, content),
		},
	}, &usage, func(string) error {
		filter.ThinkingApart()
		return nil
	}, func(chunk string) error {
		cleaned := filter.Append(chunk)
		if cleaned == "" {
			return nil
		}
		return onChunk(ctx, "data", cleaned)
	})
	if err != nil {
		return err
	}
	if rest := filter.Flush(); rest != "" {
		return onChunk(ctx, "data", rest)
	}
	return nil
}

// thinkingStreamFilter leaves out the thinking a streamed answer starts with:
// <think>...</think>, written by the model itself. The tags may arrive in
// pieces. Later tags are part of the answer.
type thinkingStreamFilter struct {
	state   thinkingState
	held    string // received, not decided yet
	thought bool   // there was thinking, left out here or returned apart
}

type thinkingState int

const (
	// no answer yet: nothing but white space, or the beginning of <think>,
	// since the start or the last thinking
	thinkingUndecided thinkingState = iota
	thinkingInside
	thinkingNone // the answer itself
)

func newThinkingStreamFilter() *thinkingStreamFilter {
	return &thinkingStreamFilter{}
}

// ThinkingApart: the provider returned thinking apart from the text. The
// text may still start with more of it, in tags.
func (f *thinkingStreamFilter) ThinkingApart() {
	f.thought = true
	if f.state == thinkingUndecided {
		f.held = strings.TrimLeftFunc(f.held, unicode.IsSpace)
	}
}

// Append returns what of the answer can be passed on after chunk.
func (f *thinkingStreamFilter) Append(chunk string) string {
	const open, end = "<think>", "</think>"
	f.held += chunk
	for f.state != thinkingNone {
		if f.state == thinkingInside {
			i := strings.Index(f.held, end)
			if i < 0 {
				// from here on only the beginning of the end tag matters
				f.held = f.held[max(0, len(f.held)-len(end)+1):]
				return ""
			}
			f.held, f.state = f.held[i+len(end):], thinkingUndecided
		}
		s := strings.TrimLeftFunc(f.held, unicode.IsSpace)
		if f.thought {
			f.held = s // the white space only set the thinking apart
		}
		switch {
		case strings.HasPrefix(s, open):
			f.held, f.state, f.thought = s[len(open):], thinkingInside, true
		case strings.HasPrefix(open, s):
			return ""
		default:
			f.state = thinkingNone
		}
	}
	return f.take()
}

// Flush returns what is still held when the answer has ended: all of it if
// it only looked like the beginning of <think>.
func (f *thinkingStreamFilter) Flush() string {
	if f.state != thinkingUndecided {
		return ""
	}
	return f.take()
}

// loneThinkingEnd returns how many characters of a complete answer are
// thinking that ends with </think> but starts without <think>: some models
// are given the start tag in their prompt and only write the end tag. 0:
// there is no such thinking. While such an answer streams, nothing tells its
// thinking from the answer.
func loneThinkingEnd(answer string) int {
	before, rest, ok := strings.Cut(answer, "</think>")
	if !ok || strings.Contains(before, "<think>") {
		return 0
	}
	rest = strings.TrimLeftFunc(rest, unicode.IsSpace)
	return utf8.RuneCountInString(answer) - utf8.RuneCountInString(rest)
}

func (f *thinkingStreamFilter) take() string {
	s := f.held
	f.held = ""
	return s
}

func (u *LLMUsecase) SplitByTokenLimit(text string, maxTokens int) ([]string, error) {
	if maxTokens <= 0 {
		return nil, fmt.Errorf("maxTokens must be greater than 0")
	}
	encoding, err := tiktoken.GetEncoding("cl100k_base")
	if err != nil {
		return nil, fmt.Errorf("failed to get encoding: %w", err)
	}
	tokens := encoding.Encode(text, nil, nil)
	if len(tokens) <= maxTokens {
		return []string{text}, nil
	}

	// 预先计算需要的片段数量并分配空间
	numChunks := (len(tokens) + maxTokens - 1) / maxTokens // 向上取整
	result := make([]string, 0, numChunks)

	for i := 0; i < len(tokens); i += maxTokens {
		end := i + maxTokens
		if end > len(tokens) {
			end = len(tokens)
		}

		chunk := tokens[i:end]
		decodedChunk := encoding.Decode(chunk)
		result = append(result, decodedChunk)
	}

	return result, nil
}

type GetRankNodesRequest struct {
	DatasetID           string
	Question            string
	GroupIDs            []int
	SimilarityThreshold float64
	HistoryMessages     []*schema.Message
	MaxChunksPerDoc     int
	// ListableDocs: see rag.QueryRecordsRequest; never set for answers
	ListableDocs func(ctx context.Context) (map[string]bool, error)
}

func (u *LLMUsecase) GetRankNodes(ctx context.Context, req GetRankNodesRequest) (string, []*domain.RankedNodeChunks, error) {
	var rankedNodes []*domain.RankedNodeChunks
	// get related documents from raglite
	rewrittenQuery, records, err := u.rag.QueryRecords(ctx, &rag.QueryRecordsRequest{
		DatasetID:           req.DatasetID,
		Query:               req.Question,
		GroupIDs:            req.GroupIDs,
		SimilarityThreshold: req.SimilarityThreshold,
		HistoryMsgs:         req.HistoryMessages,
		MaxChunksPerDoc:     req.MaxChunksPerDoc,
		ListableDocs:        req.ListableDocs,
	})
	if err != nil {
		return "", nil, utils.AtStep("get records from raglite failed", err)
	}
	u.logger.Info("get related documents from raglite", log.Any("record_count", len(records)))
	rankedNodesMap := make(map[string]*domain.RankedNodeChunks)
	// get raw node by doc_id
	if len(records) > 0 {
		docIDs := lo.Uniq(lo.Map(records, func(item *domain.NodeContentChunk, _ int) string {
			return item.DocID
		}))
		u.logger.Info("node chunk doc ids", log.Any("docIDs", docIDs))
		docIDNode, err := u.nodeRepo.GetNodeReleasesWithPathsByDocIDs(ctx, docIDs)
		if err != nil {
			return "", nil, utils.AtStep("get nodes by ids failed", err)
		}
		u.logger.Info("get node release by doc ids", log.Any("docIDNode", lo.Keys(docIDNode)))
		for _, record := range records {
			if nodeChunk, ok := rankedNodesMap[record.DocID]; !ok {
				if docNode, ok := docIDNode[record.DocID]; ok {
					rankNodeChunk := &domain.RankedNodeChunks{
						NodeID:        docNode.NodeID,
						NodeName:      docNode.Name,
						NodeSummary:   docNode.Meta.Summary,
						NodeEmoji:     docNode.Meta.Emoji,
						NodePathNames: docNode.PathNames,
						NodePathIDs:   docNode.PathIDs,
						Chunks:        []*domain.NodeContentChunk{record},
						Match:         record.Match,
					}
					rankedNodes = append(rankedNodes, rankNodeChunk)
					rankedNodesMap[record.DocID] = rankNodeChunk
				}
			} else {
				nodeChunk.Chunks = append(nodeChunk.Chunks, record)
			}
		}
	}
	return rewrittenQuery, rankedNodes, nil
}

// formatMessageWithImages converts image paths to markdown format and appends to message
func (u *LLMUsecase) formatMessageWithImages(message string, imagePaths []string) string {
	if len(imagePaths) == 0 {
		return message
	}
	var builder strings.Builder
	builder.WriteString(message)
	for _, path := range imagePaths {
		builder.WriteString("\n")
		fmt.Fprintf(&builder, "![](%s)", path)
	}
	return builder.String()
}
