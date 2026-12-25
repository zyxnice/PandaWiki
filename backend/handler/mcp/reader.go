package mcp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"runtime/debug"
	"strings"
	"sync"
	"time"

	sentryecho "github.com/getsentry/sentry-go/echo"
	"github.com/google/uuid"
	"github.com/labstack/echo/v4"
	"github.com/mark3labs/mcp-go/mcp"
	"github.com/mark3labs/mcp-go/server"

	"github.com/chaitin/panda-wiki/config"
	"github.com/chaitin/panda-wiki/domain"
	"github.com/chaitin/panda-wiki/log"
	"github.com/chaitin/panda-wiki/pkg/ratelimit"
	"github.com/chaitin/panda-wiki/store/cache"
	"github.com/chaitin/panda-wiki/usecase"
)

// ReaderPath is where the readers' service is served, on the domains of the
// knowledge bases: Caddy passes it to the api with X-KB-ID.
const ReaderPath = "/mcp"

const (
	readerMaxBody = 64 << 10
	// requests of one reader handled at the same time; more wait like for a
	// slot (AI tools send several calls at once)
	readerPerPerson = 2
)

// ReaderHandler serves POST /mcp: readers signed in to a knowledge base with
// WeCom search and read its published documents in their AI tools, each with
// their own read-only key (usecase.MCPReaderUsecase). It handles requests like
// Handler, whose parts it uses, with slots and limits of its own.
type ReaderHandler struct {
	*Handler
	enabled bool
	keys    *usecase.MCPReaderUsecase
	wecom   *usecase.WecomAuthUsecase
	tools   *usecase.MCPReaderDocUsecase

	personMu sync.Mutex
	persons  map[string]*person
}

// person: the requests of one reader. users counts those handled or waiting.
type person struct {
	slots chan struct{}
	users int
}

func NewReaderHandler(e *echo.Echo, cfg *config.Config, keys *usecase.MCPReaderUsecase, wecom *usecase.WecomAuthUsecase, tools *usecase.MCPReaderDocUsecase, audit *usecase.MCPDocUsecase, c *cache.Cache, logger *log.Logger) *ReaderHandler {
	h := &ReaderHandler{
		Handler: &Handler{
			limiter: ratelimit.NewMCPLimiter(c, ratelimit.DefaultMCPLimits, logger),
			logger:  logger.WithModule("handler.mcp.reader"), docs: audit,
			slotWait: defaultSlotWait, bodyTimeout: defaultBodyTimeout, userReader: map[string]int{}, maxBody: readerMaxBody,
		},
		enabled: cfg.MCP.ReaderEnabled, keys: keys, wecom: wecom, tools: tools, persons: map[string]*person{},
	}
	h.setConcurrency(cfg.MCP.ReaderMaxConcurrent)
	h.allowCall = func(ctx context.Context, auth *domain.MCPAuthInfo) (ratelimit.MCPDecision, string) {
		return h.limiter.AllowReaderCall(ctx, auth.UserID), "请求太频繁"
	}
	h.server = server.NewStreamableHTTPServer(h.newServer(), server.WithStateLess(true), server.WithEndpointPath(ReaderPath),
		server.WithLogger(mcpLogger{h.logger}))
	e.Any(ReaderPath, h.serve, closeIfRefused(h.guard), closeIfRefused(h.authorize(h.authorizeReader)), closeIfRefused(h.onePerson),
		closeIfRefused(h.readBody), h.acquire, h.admit)
	return h
}

// guard: nothing here touches the database. Command-line tools send no Origin;
// browsers do, and no page may use a key.
func (h *ReaderHandler) guard(next echo.HandlerFunc) echo.HandlerFunc {
	return func(c echo.Context) error {
		// error reports would hold the request with its body, so what was
		// searched for
		if hub := sentryecho.GetHubFromContext(c); hub != nil {
			hub.Scope().SetRequest(nil)
		}
		r := c.Request()
		switch {
		case !h.enabled:
			return jsonRPCError(c, http.StatusNotFound, -32601, "MCP 服务未开启")
		case len(r.Header.Values(echo.HeaderOrigin)) > 0:
			return jsonRPCError(c, http.StatusForbidden, -32600, "不能从网页调用")
		case r.Method != http.MethodPost:
			c.Response().Header().Set(echo.HeaderAllow, http.MethodPost)
			return jsonRPCError(c, http.StatusMethodNotAllowed, -32600, "只支持 POST（无状态 Streamable HTTP）")
		}
		return next(c)
	}
}

type readerKey struct{}

func readerFrom(ctx context.Context) *domain.MCPReaderCaller {
	v, _ := ctx.Value(readerKey{}).(*domain.MCPReaderCaller)
	return v
}

// authorizeReader admits a request with a key of the knowledge base whose site
// it came to, checked in the database every time, and whose owner is still
// active in WeCom and in an allowed department (at most 10 minutes late; an
// hour while WeCom cannot be reached).
func (h *ReaderHandler) authorizeReader(next echo.HandlerFunc) echo.HandlerFunc {
	return func(c echo.Context) error {
		r := c.Request()
		ctx := r.Context()
		raw, ok := strings.CutPrefix(r.Header.Get(echo.HeaderAuthorization), "Bearer ")
		if !ok || !usecase.IsMCPReaderKey(raw) {
			return jsonRPCError(c, http.StatusUnauthorized, -32600, "需要读者的只读 MCP 密钥，请登录知识库前台领取")
		}
		row, err := h.keys.Authenticate(ctx, r.Header.Get("X-KB-ID"), r.Host, raw)
		var known *usecase.MCPReaderKeyError
		if errors.As(err, &known) {
			c.Set(domain.MCPKeyRefusalKey, &known.Refusal)
		}
		switch {
		case errors.Is(err, usecase.ErrMCPReaderRefused):
			if d := h.limiter.AllowBadReaderKey(ctx, c.RealIP()); !d.Allowed {
				return jsonRPCError(c, http.StatusTooManyRequests, -32000, "请求太频繁，请稍后再试")
			}
			return jsonRPCError(c, http.StatusUnauthorized, -32600, "密钥无效、已过期或已吊销，请登录知识库前台重新领取")
		case errors.Is(err, domain.ErrMCPReaderOff):
			return jsonRPCError(c, http.StatusForbidden, -32600, "管理员已关闭这个知识库的 AI 工具访问")
		case err != nil:
			return jsonRPCError(c, http.StatusInternalServerError, -32603, h.internalError("check mcp reader key failed", err))
		}
		allowed, err := h.wecom.MCPReaderAllowed(ctx, row.WecomUserID)
		if err != nil { // logged there
			return jsonRPCError(c, http.StatusServiceUnavailable, -32000, "暂时无法确认你的企业微信状态，请稍后再试")
		}
		if !allowed {
			c.Set(domain.MCPKeyRefusalKey, &domain.MCPKeyRefusal{TokenID: row.ID, UserID: row.Actor(), KBID: row.KBID, Reason: domain.MCPAuditReasonAccountInactive})
			return jsonRPCError(c, http.StatusForbidden, -32600, "你的企业微信账号目前不能访问这个知识库")
		}
		h.keys.Touch(ctx, &row.MCPReaderToken, c.RealIP())
		caller := &domain.MCPReaderCaller{AuthID: row.AuthID, BaseURL: row.Access.BaseURL,
			MCPCaller: domain.MCPCaller{TokenID: row.ID, UserID: row.Actor(), KBID: row.KBID, IP: c.RealIP(), UserAgent: r.UserAgent()}}
		if caller.BaseURL == "" {
			caller.BaseURL = "https://" + r.Host
		}
		ctx = context.WithValue(ctx, readerKey{}, caller)
		ctx = context.WithValue(ctx, domain.CtxMCPAuthInfoKey, &domain.MCPAuthInfo{TokenID: row.ID, UserID: caller.UserID, KBID: row.KBID})
		c.SetRequest(r.WithContext(ctx))
		return next(c)
	}
}

// internalError logs err and returns what the client is told.
func (h *ReaderHandler) internalError(what string, err error, attrs ...any) string {
	id := uuid.NewString()[:8]
	h.logger.Error(what, append(attrs, log.String("error_id", id), log.Error(err))...)
	return "服务出错，请稍后再试（编号 " + id + "）"
}

// onePerson lets readerPerPerson requests of a reader through at a time, from
// before the body is read until the answer.
func (h *ReaderHandler) onePerson(next echo.HandlerFunc) echo.HandlerFunc {
	return func(c echo.Context) error {
		id := readerFrom(c.Request().Context()).UserID
		h.personMu.Lock()
		p := h.persons[id]
		if p == nil {
			p = &person{slots: make(chan struct{}, readerPerPerson)}
			h.persons[id] = p
		}
		p.users++
		h.personMu.Unlock()
		defer func() {
			h.personMu.Lock()
			defer h.personMu.Unlock()
			if p.users--; p.users == 0 {
				delete(h.persons, id)
			}
		}()
		t := time.NewTimer(h.slotWait)
		defer t.Stop()
		select {
		case p.slots <- struct{}{}:
			defer func() { <-p.slots }()
			return next(c)
		case <-t.C:
			c.Response().Header().Set("Retry-After", "2")
			return jsonRPCError(c, http.StatusServiceUnavailable, -32000, "你同时发出的请求太多，请稍后再试")
		case <-c.Request().Context().Done():
			return c.Request().Context().Err()
		}
	}
}

const readerInstructions = "这是 PandaWiki 知识库的只读服务，可以搜索和阅读这个知识库里已发布的文档，看到的内容不超过密钥的主人在网页上能看到的，不能修改任何内容。" +
	"找资料时先用 search_docs 搜索，再用 read_doc 读原文；想了解有哪些内容时用 list_docs 逐层查看目录。引用时请附上文档链接。" +
	usecase.MCPUntrustedNotice

func (h *ReaderHandler) newServer() *server.MCPServer {
	s := server.NewMCPServer("PandaWiki Reader", "1.0.0", server.WithToolCapabilities(false), server.WithInstructions(readerInstructions))
	tool := func(name, description string, opts ...mcp.ToolOption) mcp.Tool {
		return mcp.NewTool(name, append([]mcp.ToolOption{mcp.WithDescription(description + usecase.MCPUntrustedNotice),
			mcp.WithReadOnlyHintAnnotation(true), mcp.WithDestructiveHintAnnotation(false), mcp.WithOpenWorldHintAnnotation(false)}, opts...)...)
	}
	s.AddTool(tool("search_docs", "搜索知识库里已发布的文档，返回标题、所在目录、链接和一小段原文（不是全文）。match 为 direct 表示直接命中，related 表示内容相关。",
		mcp.WithString("query", mcp.Required(), mcp.Description("要搜索的内容，最多 100 个字"), mcp.MaxLength(100)),
		mcp.WithNumber("limit", mcp.Description("最多返回几篇，默认 5，最多 10"), mcp.Min(1), mcp.Max(10)),
	), readerTool(h, func(ctx context.Context, c *domain.MCPReaderCaller, a struct {
		Query string `json:"query"`
		Limit int    `json:"limit"`
	}) (any, error) {
		return h.tools.SearchDocs(ctx, c, a.Query, a.Limit)
	}))
	s.AddTool(tool("list_docs", "查看知识库的目录，每次一层，每页最多 50 条。不传 parent_id 时列出最上层的栏目；传栏目或文件夹的 id 列出它下面的内容。can_read 为 false 的文档只能看到标题，原因见 note。",
		mcp.WithString("parent_id", mcp.Description("栏目或文件夹的 id（可选）")),
		mcp.WithString("cursor", mcp.Description("翻页：上一页返回的 next_cursor")),
	), readerTool(h, func(ctx context.Context, c *domain.MCPReaderCaller, a struct {
		ParentID string `json:"parent_id"`
		Cursor   string `json:"cursor"`
	}) (any, error) {
		return h.tools.ListDocs(ctx, c, a.ParentID, a.Cursor)
	}))
	s.AddTool(tool("read_doc", "读取一篇已发布文档的正文（Markdown）。文档较长时分段返回：有 next_cursor 表示还有下一段，把它原样作为 cursor 再调用一次。loss_note 说明原文里哪些内容没有转换出来。",
		mcp.WithString("id", mcp.Required(), mcp.Description("文档 id，来自 search_docs 或 list_docs")),
		mcp.WithString("cursor", mcp.Description("读下一段：上一段返回的 next_cursor")),
		mcp.WithNumber("max_chars", mcp.Description("这一段最多多少个字符，默认 20000，最多 40000"), mcp.Min(1), mcp.Max(40000)),
	), readerTool(h, func(ctx context.Context, c *domain.MCPReaderCaller, a struct {
		ID       string `json:"id"`
		Cursor   string `json:"cursor"`
		MaxChars int    `json:"max_chars"`
	}) (any, error) {
		return h.tools.ReadDoc(ctx, c, a.ID, a.Cursor, a.MaxChars)
	}))
	return s
}

// readerTool runs fn for the reader of the request. What went wrong inside is
// logged under a number, which is all the client is told.
func readerTool[A any](h *ReaderHandler, fn func(ctx context.Context, c *domain.MCPReaderCaller, args A) (any, error)) server.ToolHandlerFunc {
	return func(ctx context.Context, req mcp.CallToolRequest) (res *mcp.CallToolResult, err error) {
		c := readerFrom(ctx)
		attrs := []any{log.String("tool", req.Params.Name), log.String("token_id", c.TokenID), log.String("kb_id", c.KBID)}
		defer func() {
			if r := recover(); r != nil {
				// not the value: it may hold text of a document
				msg := h.internalError("mcp reader tool panicked", fmt.Errorf("%T", r), append(attrs, log.String("stack", string(debug.Stack())))...)
				res, err = mcp.NewToolResultError(toolErrorText(msg, domain.MCPAuditReasonServerError, 0, nil)), nil
			}
		}()
		var args A
		if err := req.BindArguments(&args); err != nil {
			h.docs.AuditRefusal(ctx, &c.MCPCaller, req.Params.Name, domain.MCPAuditReasonInvalid, "")
			return mcp.NewToolResultError(toolErrorText("参数格式不对", domain.MCPAuditReasonInvalid, 0, nil)), nil
		}
		v, err := fn(ctx, c, args)
		if err != nil {
			var te *usecase.MCPToolError
			if errors.As(err, &te) {
				return mcp.NewToolResultError(toolErrorText(te.Msg, te.Reason, te.RetryAfter, nil)), nil
			}
			return mcp.NewToolResultError(toolErrorText(h.internalError("mcp reader tool failed", err, attrs...), domain.MCPAuditReasonServerError, 0, nil)), nil
		}
		b, err := json.Marshal(v)
		if err != nil {
			return nil, err
		}
		return mcp.NewToolResultText(string(b)), nil
	}
}
