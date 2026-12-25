package share

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/labstack/echo/v4"

	"github.com/chaitin/panda-wiki/domain"
	"github.com/chaitin/panda-wiki/log"
	"github.com/chaitin/panda-wiki/pkg/ratelimit"
	"github.com/chaitin/panda-wiki/usecase"
)

// The question-answering API of a knowledge base in the format of OpenAI's
// chat completions. It answers as the knowledge base's own bot identity
// (ShareAccessUsecase.BotVisitor): documents open to everyone, and those an
// administrator granted to that identity. Nothing in a request changes who
// asks or which knowledge base answers: X-KB-ID is set by the front-end
// proxy from the domain, and the key must be the one of that knowledge base.

const (
	// openAIMaxBodyBytes bounds a request body, openAIMaxMessages the
	// messages in it, openAIMaxQuestionRunes the question.
	openAIMaxBodyBytes     = 1 << 20
	openAIMaxMessages      = 100
	openAIMaxQuestionRunes = 4000
	// statusClientClosedRequest is only seen in the request log.
	statusClientClosedRequest = 499
)

// Time limits (variables for tests).
var (
	// openAIBodyTimeout: the client must have sent the body within this time
	openAIBodyTimeout = 30 * time.Second
	// openAIAnswerTimeout bounds one answer from start to end
	openAIAnswerTimeout = 10 * time.Minute
	// openAIWriteTimeout: the client must take each piece within this time
	openAIWriteTimeout = 30 * time.Second
	// openAIThinkingPing: while a reasoning model thinks, which is not sent,
	// a stream gets an empty piece this often, so that proxies on the way do
	// not end a connection that looks dead
	openAIThinkingPing = 15 * time.Second
)

// openAIFailure is an error answer: the HTTP status, used while nothing was
// sent yet, and OpenAI's error object.
type openAIFailure struct {
	status  int
	message string
	typ     string
	param   string
	code    string
	// retryAfter: seconds, for 429
	retryAfter int
}

const (
	openAIInvalidRequest  = "invalid_request_error"
	openAIPermissionError = "permission_error"
	openAIRequestsLimit   = "requests"
	openAIServerError     = "server_error"
)

var (
	errOpenAIAnswer = &openAIFailure{status: http.StatusInternalServerError, message: "回答生成失败，请稍后再试", typ: openAIServerError, code: "internal_error"}
	errOpenAIBlock  = &openAIFailure{status: http.StatusBadRequest, message: "问题包含敏感词，无法回答", typ: openAIInvalidRequest, param: "messages", code: "content_filter"}
	errOpenAITime   = &openAIFailure{status: http.StatusGatewayTimeout, message: "回答超时，请稍后再试", typ: openAIServerError, code: "timeout"}
)

func (f *openAIFailure) response() domain.OpenAIErrorResponse {
	null := func(s string) *string {
		if s == "" {
			return nil
		}
		return &s
	}
	return domain.OpenAIErrorResponse{Error: domain.OpenAIError{Message: f.message, Type: f.typ, Param: null(f.param), Code: null(f.code)}}
}

// openAIFail answers f: with its status, or, once the stream has started,
// as the error event OpenAI's clients raise.
func (h *ShareChatHandler) openAIFail(c echo.Context, f *openAIFailure) error {
	if c.Response().Committed {
		return h.writeOpenAIEvent(c, f.response())
	}
	if f.retryAfter > 0 {
		c.Response().Header().Set("Retry-After", strconv.Itoa(f.retryAfter))
	}
	return c.JSON(f.status, f.response())
}

// limitCompletions is the per-address limit of the public chat endpoints
// with OpenAI's error format.
func (h *ShareChatHandler) limitCompletions(l *ratelimit.ChatLimiter) echo.MiddlewareFunc {
	return func(next echo.HandlerFunc) echo.HandlerFunc {
		return func(c echo.Context) error {
			if !l.Allow(c.Request().Context(), c.RealIP()) {
				return h.openAIFail(c, openAITooMany("这个地址的请求过于频繁，请稍后再试", 60-time.Now().Second()))
			}
			return next(c)
		}
	}
}

func openAITooMany(message string, retryAfter int) *openAIFailure {
	return &openAIFailure{status: http.StatusTooManyRequests, message: message, typ: openAIRequestsLimit, code: "rate_limit_exceeded", retryAfter: max(retryAfter, 1)}
}

// ChatCompletions OpenAI API compatible chat completions
//
//	@Summary		ChatCompletions
//	@Description	问答机器人 API，兼容 OpenAI 的 chat completions 格式。Authorization 填 Bearer 加问答机器人密钥（后台“设置”里生成，不是 API Token，也不是 MCP 密钥）。只用最后一条 user 消息提问，每次请求互相独立；其他参数接受但不起作用。只根据对所有人开放、或授权给问答机器人的文档回答。不返回推理模型的思考过程，也不单独返回引用来源。每个知识库每分钟最多 60 次、同时最多 5 个，超出返回 429；请求体最大 1 MB，最多 100 条消息，问题最长 4000 字。
//	@Tags			share_chat
//	@Accept			json
//	@Produce		json
//	@Param			X-KB-ID			header		string							true	"Knowledge Base ID"
//	@Param			Authorization	header		string							true	"Bearer pwqa_..."
//	@Param			request			body		domain.OpenAICompletionsRequest	true	"OpenAI API request"
//	@Success		200				{object}	domain.OpenAICompletionsResponse
//	@Failure		400				{object}	domain.OpenAIErrorResponse
//	@Failure		401				{object}	domain.OpenAIErrorResponse
//	@Failure		403				{object}	domain.OpenAIErrorResponse
//	@Failure		413				{object}	domain.OpenAIErrorResponse
//	@Failure		429				{object}	domain.OpenAIErrorResponse
//	@Failure		500				{object}	domain.OpenAIErrorResponse
//	@Failure		504				{object}	domain.OpenAIErrorResponse
//	@Router			/share/v1/chat/completions [post]
func (h *ShareChatHandler) ChatCompletions(c echo.Context) error {
	// get kb id from header
	kbID := c.Request().Header.Get("X-KB-ID")
	if kbID == "" {
		return h.openAIFail(c, &openAIFailure{status: http.StatusBadRequest, message: "缺少 X-KB-ID", typ: openAIInvalidRequest})
	}
	// the key first: nothing of the body is read without it
	if f := h.authenticateOpenAI(c, kbID); f != nil {
		return h.openAIFail(c, f)
	}
	if ok, retry := h.botLimit.Allow(c.Request().Context(), kbID); !ok {
		return h.openAIFail(c, openAITooMany("这个问答机器人密钥的请求过于频繁，请稍后再试", int(retry/time.Second)))
	}
	release, ok := h.botLimit.Acquire(kbID)
	if !ok {
		return h.openAIFail(c, openAITooMany("这个问答机器人密钥同时进行的请求太多，请等前面的回答结束后再试", 2))
	}
	req, question, f := h.readOpenAIRequest(c)
	if f != nil {
		release()
		return h.openAIFail(c, f)
	}

	ctx, cancel := context.WithTimeout(c.Request().Context(), openAIAnswerTimeout)
	eventCh, err := h.chatUsecase.Chat(ctx, &domain.ChatRequest{
		Message:  question,
		KBID:     kbID,
		AppType:  domain.AppTypeOpenAIAPI,
		RemoteIP: c.RealIP(),
	})
	if err != nil {
		cancel()
		release()
		h.logger.Error("openai chat failed", log.String("kb_id", kbID), log.Error(err))
		return h.openAIFail(c, errOpenAIAnswer)
	}
	defer func() {
		// whatever ended the answer (done, an error, the client gone): stop
		// generating, take what is still sent so that the sender can end,
		// and only then give the place back
		cancel()
		go func() {
			defer release()
			for range eventCh {
			}
		}()
	}()
	return h.answerOpenAI(ctx, c, kbID, req, eventCh)
}

// authenticateOpenAI checks the bearer of the request; nil: accepted.
func (h *ShareChatHandler) authenticateOpenAI(c echo.Context, kbID string) *openAIFailure {
	invalid := func(message string) *openAIFailure {
		return &openAIFailure{status: http.StatusUnauthorized, message: message, typ: openAIInvalidRequest, code: "invalid_api_key"}
	}
	key, ok := strings.CutPrefix(c.Request().Header.Get(echo.HeaderAuthorization), "Bearer ")
	switch {
	case !ok || key == "":
		return invalid("缺少问答机器人密钥，请使用 Authorization: Bearer <密钥>")
	case domain.IsAPIToken(key):
		return invalid("这是后台接口用的 API Token，不能用来问答，请改用问答机器人密钥")
	case usecase.IsMCPToken(key):
		return invalid("这是个人 MCP 密钥，不能用来问答，请改用问答机器人密钥")
	case usecase.IsMCPReaderKey(key):
		return invalid("这是读者的只读 MCP 密钥，不能用来问答，请改用问答机器人密钥")
	}
	err := h.appUsecase.AuthenticateOpenAIBot(c.Request().Context(), kbID, key)
	switch {
	case err == nil:
		return nil
	case errors.Is(err, domain.ErrOpenAIBotKeyInvalid):
		h.logger.Info("openai bot key refused", log.String("kb_id", kbID), log.String("ip", c.RealIP()))
		return invalid("问答机器人密钥无效")
	case errors.Is(err, domain.ErrOpenAIBotDisabled):
		return &openAIFailure{status: http.StatusForbidden, message: "这个知识库没有启用问答机器人 API", typ: openAIPermissionError, code: "api_disabled"}
	}
	h.logger.Error("openai bot key check failed", log.String("kb_id", kbID), log.Error(err))
	return &openAIFailure{status: http.StatusInternalServerError, message: "服务暂时不可用，请稍后再试", typ: openAIServerError, code: "internal_error"}
}

// readOpenAIRequest reads and checks the body and returns the question: the
// text of the last user message.
func (h *ShareChatHandler) readOpenAIRequest(c echo.Context) (*domain.OpenAICompletionsRequest, string, *openAIFailure) {
	invalid := func(param, code, format string, args ...any) (*domain.OpenAICompletionsRequest, string, *openAIFailure) {
		return nil, "", &openAIFailure{status: http.StatusBadRequest, message: fmt.Sprintf(format, args...), typ: openAIInvalidRequest, param: param, code: code}
	}
	// net/http removes the deadline once the body is read to the end; where
	// the connection takes none (HTTP/2) the body has none
	_ = http.NewResponseController(c.Response()).SetReadDeadline(time.Now().Add(openAIBodyTimeout))
	body, err := io.ReadAll(http.MaxBytesReader(c.Response(), c.Request().Body, openAIMaxBodyBytes))
	if err != nil {
		var tooBig *http.MaxBytesError
		switch {
		case errors.As(err, &tooBig):
			return nil, "", &openAIFailure{status: http.StatusRequestEntityTooLarge, message: fmt.Sprintf("请求体超过 %d MB 上限", openAIMaxBodyBytes>>20), typ: openAIInvalidRequest, code: "request_too_large"}
		case errors.Is(err, os.ErrDeadlineExceeded):
			return nil, "", &openAIFailure{status: http.StatusRequestTimeout, message: "请求体没有及时发完", typ: openAIInvalidRequest, code: "timeout"}
		}
		return invalid("", "", "读取请求体失败")
	}
	var req domain.OpenAICompletionsRequest
	if err := json.Unmarshal(body, &req); err != nil {
		h.logger.Info("openai request not parsed", log.Error(err))
		return invalid("", "", "请求体不是有效的 JSON，或字段类型不对")
	}
	switch {
	case req.Model == "":
		return invalid("model", "", "缺少 model（可填任意名称，实际模型由后台设置）")
	case len(req.Model) > 128:
		return invalid("model", "", "model 太长，最多 128 个字符")
	case len(req.Messages) == 0:
		return invalid("messages", "", "messages 不能为空")
	case len(req.Messages) > openAIMaxMessages:
		return invalid("messages", "", "messages 最多 %d 条", openAIMaxMessages)
	}
	// use last user message as message
	question := ""
	for i := len(req.Messages) - 1; i >= 0; i-- {
		if m := req.Messages[i]; m.Role == "user" {
			if m.Content != nil {
				if m.Content.HasNonText() {
					return invalid("messages", "", "只支持文字提问，不支持图片等其他内容")
				}
				question = strings.TrimSpace(m.Content.String())
			}
			break
		}
	}
	if question == "" {
		return invalid("messages", "", "没有找到问题：messages 里需要有一条内容不为空的 user 消息")
	}
	if n := len([]rune(question)); n > openAIMaxQuestionRunes {
		return invalid("messages", "context_length_exceeded", "问题太长：%d 字，最多 %d 字", n, openAIMaxQuestionRunes)
	}
	return &req, question, nil
}

// answerOpenAI turns the events of the chat into one JSON answer or a
// stream. A stream starts with the first piece of the answer, or once the
// model has been thinking for openAIThinkingPing, so an error before that
// still gets its own HTTP status. Documents the answer is based on
// ("chunk_result") are not part of OpenAI's format and are not sent.
func (h *ShareChatHandler) answerOpenAI(ctx context.Context, c echo.Context, kbID string, req *domain.OpenAICompletionsRequest, eventCh <-chan domain.SSEEvent) error {
	id := "chatcmpl-" + strings.ReplaceAll(uuid.NewString(), "-", "")
	created := time.Now().Unix()
	sent := time.Now() // the last piece of the stream, or its request
	chunk := func(choices []domain.OpenAIStreamChoice, usage *domain.OpenAIUsage) error {
		sent = time.Now()
		return h.writeOpenAIEvent(c, domain.OpenAIStreamResponse{ID: id, Object: "chat.completion.chunk", Created: created, Model: req.Model, Choices: choices, Usage: usage})
	}
	delta := func(d domain.OpenAIDelta, finish *string) error {
		return chunk([]domain.OpenAIStreamChoice{{Delta: d, FinishReason: finish}}, nil)
	}
	start := func() error {
		if c.Response().Committed {
			return nil
		}
		header := c.Response().Header()
		header.Set("Content-Type", "text/event-stream")
		header.Set("Cache-Control", "no-cache")
		header.Set("Connection", "keep-alive")
		empty := ""
		return delta(domain.OpenAIDelta{Role: "assistant", Content: &empty}, nil)
	}
	// a client that is gone or no longer reads: the rest is dropped
	gone := func(err error) error {
		h.logger.Info("openai client gone", log.String("kb_id", kbID), log.Any("error", err))
		if !c.Response().Committed {
			return c.NoContent(statusClientClosedRequest)
		}
		return nil
	}

	var answer strings.Builder
	for {
		var event domain.SSEEvent
		open := false
		select {
		case <-ctx.Done():
		case event, open = <-eventCh:
		}
		if err := c.Request().Context().Err(); err != nil {
			return gone(err)
		}
		if ctx.Err() != nil {
			h.logger.Warn("openai answer timed out", log.String("kb_id", kbID))
			return h.openAIFail(c, errOpenAITime)
		}
		if !open {
			h.logger.Error("openai answer ended without a result", log.String("kb_id", kbID))
			return h.openAIFail(c, errOpenAIAnswer)
		}
		switch event.Type {
		case "error":
			if event.Blocked {
				return h.openAIFail(c, errOpenAIBlock)
			}
			// the reason may name internals: logged, not sent
			h.logger.Error("openai answer failed", log.String("kb_id", kbID), log.String("reason", event.Content))
			return h.openAIFail(c, errOpenAIAnswer)
		case "data":
			if event.Content == "" {
				continue
			}
			if !req.Stream {
				answer.WriteString(event.Content)
				continue
			}
			err := start()
			if err == nil {
				err = delta(domain.OpenAIDelta{Content: &event.Content}, nil)
			}
			if err != nil {
				return gone(err)
			}
		case "answer":
			// the answer without the thinking it started with, which only
			// showed at its end tag; what a stream has sent stays sent
			answer.Reset()
			answer.WriteString(event.Content)
		case "thinking":
			if !req.Stream || time.Since(sent) < openAIThinkingPing {
				continue
			}
			var err error
			if c.Response().Committed {
				empty := ""
				err = delta(domain.OpenAIDelta{Content: &empty}, nil)
			} else {
				err = start()
			}
			if err != nil {
				return gone(err)
			}
		case "done":
			usage := event.Usage
			if usage == nil {
				usage = &domain.OpenAIUsage{}
			}
			stop := "stop"
			if !req.Stream {
				return c.JSON(http.StatusOK, domain.OpenAICompletionsResponse{
					ID: id, Object: "chat.completion", Created: created, Model: req.Model, Usage: usage,
					Choices: []domain.OpenAIChoice{{
						Message:      domain.OpenAIMessage{Role: "assistant", Content: domain.NewStringContent(answer.String())},
						FinishReason: stop,
					}},
				})
			}
			err := start()
			if err == nil {
				err = delta(domain.OpenAIDelta{}, &stop)
			}
			if err == nil && req.StreamOptions != nil && req.StreamOptions.IncludeUsage {
				err = chunk([]domain.OpenAIStreamChoice{}, usage)
			}
			if err == nil {
				err = h.writeOpenAIData(c, []byte("[DONE]"))
			}
			if err != nil {
				return gone(err)
			}
			return nil
		}
	}
}

func (h *ShareChatHandler) writeOpenAIEvent(c echo.Context, data any) error {
	b, err := json.Marshal(data)
	if err != nil {
		return err
	}
	return h.writeOpenAIData(c, b)
}

// writeOpenAIData sends one event; a client that does not take it within
// openAIWriteTimeout is given up, so it cannot hold a place for long.
func (h *ShareChatHandler) writeOpenAIData(c echo.Context, data []byte) error {
	rc := http.NewResponseController(c.Response())
	_ = rc.SetWriteDeadline(time.Now().Add(openAIWriteTimeout))
	defer func() { _ = rc.SetWriteDeadline(time.Time{}) }()
	if _, err := fmt.Fprintf(c.Response(), "data: %s\n\n", data); err != nil {
		return err
	}
	c.Response().Flush()
	return nil
}
