// Package mcp serves POST /api/mcp on the admin console domain: an MCP
// server (Streamable HTTP, stateless) with which Claude Code, Codex and
// other MCP clients maintain the drafts of one knowledge base, each person
// with their own MCP token. The question-answering /mcp of the knowledge
// base domains is a different endpoint and is not served here.
package mcp

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/labstack/echo/v4"
	"github.com/mark3labs/mcp-go/server"

	"github.com/chaitin/panda-wiki/config"
	"github.com/chaitin/panda-wiki/domain"
	"github.com/chaitin/panda-wiki/log"
	"github.com/chaitin/panda-wiki/middleware"
	"github.com/chaitin/panda-wiki/pkg/ratelimit"
	"github.com/chaitin/panda-wiki/store/cache"
	"github.com/chaitin/panda-wiki/usecase"
)

// Path is where the endpoint is served.
const Path = "/api/mcp"

const (
	// MaxBodyBytes bounds a request body: a 1 MB document in a JSON string
	// (quotes, backslashes and the like are escaped) plus the envelope.
	MaxBodyBytes = 3 << 20
	// requestTimeout bounds the handling of a request once it holds a
	// concurrency slot, so a slot is never held for long.
	requestTimeout = 30 * time.Second
	// defaultBodyTimeout: the client must have sent the whole body within
	// this time (read before a slot is taken: a slow client holds no slot).
	defaultBodyTimeout = 30 * time.Second
	// defaultSlotWait: how long a request waits for a concurrency slot
	// before it is answered 503.
	defaultSlotWait = 2 * time.Second
	// bodyReadersPerSlot, bodyReadersPerUser: requests reading their
	// bodies at once, in all and per account (whatever its tokens; each
	// body up to MaxBodyBytes in memory); beyond, 503.
	bodyReadersPerSlot = 4
	bodyReadersPerUser = 2
)

// Handler serves the MCP endpoint.
type Handler struct {
	cfg     config.MCPConfig
	hosts   map[string]bool
	origins map[string]bool
	server  *server.StreamableHTTPServer
	limiter *ratelimit.MCPLimiter
	logger  *log.Logger
	docs    *usecase.MCPDocUsecase
	// slots bounds the requests in flight (see config.MCPConfig.MaxConcurrent)
	slots    chan struct{}
	slotWait time.Duration
	// readers bounds the requests reading their bodies, in all and per
	// account (userReader: by user ID)
	readers     chan struct{}
	readersMu   sync.Mutex
	userReader  map[string]int
	bodyTimeout time.Duration
	// maxBody (0: MaxBodyBytes), allowCall (nil: the limit per token): other
	// limits, for the readers' service
	maxBody   int64
	allowCall func(ctx context.Context, auth *domain.MCPAuthInfo) (d ratelimit.MCPDecision, refusal string)
	// onSlot (tests only) runs once a request holds a slot to be handled
	onSlot func()
}

// NewHandler registers the endpoint. Requests pass, in order: the switch,
// method, Host and Origin checks; the MCP token (middleware.AuthorizeMCP:
// checked against the database on every request, in a concurrency slot
// held only for the check); the body, read within bodyTimeout and
// MaxBodyBytes without holding a slot; a concurrency slot for the rest of
// the request; the per-token call limit; then the MCP server, whose tools
// act on the token's knowledge base only.
func NewHandler(e *echo.Echo, cfg *config.Config, auth middleware.AuthMiddleware, docs *usecase.MCPDocUsecase, c *cache.Cache, logger *log.Logger) *Handler {
	h := &Handler{
		cfg:         cfg.MCP,
		hosts:       map[string]bool{},
		origins:     map[string]bool{},
		limiter:     ratelimit.NewMCPLimiter(c, ratelimit.DefaultMCPLimits, logger),
		logger:      logger.WithModule("handler.mcp"),
		docs:        docs,
		slotWait:    defaultSlotWait,
		bodyTimeout: defaultBodyTimeout,
		userReader:  map[string]int{},
	}
	for _, host := range cfg.MCP.AllowedHosts {
		h.hosts[host] = true
	}
	if u, err := url.Parse(cfg.Wecom.AdminConsoleURL); err == nil && u.Host != "" {
		h.hosts[strings.ToLower(u.Host)] = true
	}
	for _, o := range cfg.MCP.AllowedOrigins {
		h.origins[o] = true
	}
	h.setConcurrency(cfg.MCP.MaxConcurrent)
	h.server = server.NewStreamableHTTPServer(newMCPServer(docs, h.logger, middleware.ReadOnlyMode()),
		server.WithStateLess(true),
		server.WithEndpointPath(Path),
		server.WithLogger(mcpLogger{h.logger}),
	)
	e.Any(Path, h.serve, h.chain(auth.AuthorizeMCP)...)
	e.GET("/api/v1/mcp_token/service", h.Status, auth.Authorize, middleware.RefuseToken)
	if !cfg.MCP.Enabled {
		h.logger.Info("MCP endpoint disabled (MCP_ENABLED=false)")
	} else if len(h.hosts) == 0 {
		h.logger.Warn("MCP endpoint only answers localhost: set MCP_ALLOWED_HOSTS or WECOM_ADMIN_CONSOLE_URL to the admin console domain")
	}
	return h
}

// setConcurrency sizes the concurrency slots (n, 3 if not positive) and
// the body readers (bodyReadersPerSlot per slot).
func (h *Handler) setConcurrency(n int) {
	if n <= 0 {
		n = 3
	}
	h.slots = make(chan struct{}, n)
	h.readers = make(chan struct{}, n*bodyReadersPerSlot)
}

// SetTestHooks (tests only) sets how long a request waits for a slot and a
// function run once it holds one to be handled.
func (h *Handler) SetTestHooks(slotWait time.Duration, onSlot func()) {
	h.slotWait, h.onSlot = slotWait, onSlot
}

// SetBodyTimeout (tests only) replaces defaultBodyTimeout.
func (h *Handler) SetBodyTimeout(d time.Duration) { h.bodyTimeout = d }

// jsonRPCError answers status with a JSON-RPC error body (id null).
func jsonRPCError(c echo.Context, status, code int, msg string) error {
	return c.JSON(status, map[string]any{
		"jsonrpc": "2.0",
		"id":      nil,
		"error":   map[string]any{"code": code, "message": msg},
	})
}

// allowedHost: Host is one of the configured hosts or a loopback name.
func (h *Handler) allowedHost(hostport string) bool {
	hp := strings.ToLower(hostport)
	if h.hosts[hp] {
		return true
	}
	host, port, err := net.SplitHostPort(hp)
	if err != nil {
		host, port = hp, ""
	}
	host = strings.TrimSuffix(strings.TrimPrefix(host, "["), "]")
	switch host {
	case "localhost", "127.0.0.1", "::1":
		return true
	}
	if port == "" || port == "80" || port == "443" {
		return h.hosts[host] || (strings.Contains(host, ":") && h.hosts["["+host+"]"])
	}
	return false
}

// guard: the switch, the method (POST only: the server is stateless and
// offers no event stream, so GET and DELETE are 405 as the transport
// specification allows), Host (DNS rebinding) and Origin (browser pages
// of other sites). Nothing here touches the database.
func (h *Handler) guard(next echo.HandlerFunc) echo.HandlerFunc {
	return func(c echo.Context) error {
		r := c.Request()
		if !h.cfg.Enabled {
			return jsonRPCError(c, http.StatusNotFound, -32601, "MCP 服务未开启")
		}
		if !h.allowedHost(r.Host) {
			h.logger.Warn("mcp request with a host not allowed", log.String("host", r.Host), log.String("ip", c.RealIP()))
			return jsonRPCError(c, http.StatusForbidden, -32600, "Host 不在允许范围内")
		}
		if origin := r.Header.Get(echo.HeaderOrigin); origin != "" && !h.origins[strings.TrimRight(strings.ToLower(origin), "/")] {
			h.logger.Warn("mcp request with an origin not allowed", log.String("origin", origin), log.String("ip", c.RealIP()))
			return jsonRPCError(c, http.StatusForbidden, -32600, "Origin 不在允许范围内")
		}
		if r.Method != http.MethodPost {
			c.Response().Header().Set(echo.HeaderAllow, http.MethodPost)
			return jsonRPCError(c, http.StatusMethodNotAllowed, -32600, "只支持 POST（无状态 Streamable HTTP）")
		}
		return next(c)
	}
}

// chain: the endpoint's middlewares, in order, with authorizeMCP checking
// the token (see NewHandler).
func (h *Handler) chain(authorizeMCP echo.MiddlewareFunc) []echo.MiddlewareFunc {
	return []echo.MiddlewareFunc{closeIfRefused(h.guard), closeIfRefused(h.authorize(authorizeMCP)), closeIfRefused(h.readBody), h.acquire, h.admit}
}

// closeIfRefused runs check, a middleware that may answer before the body
// is read (or read to the end), so that its refusal closes the connection
// right after the answer: "Connection: close" (net/http then answers
// without reading the body first), and a read deadline already passed
// (net/http would otherwise read up to 256 KB more of the body after the
// answer, without a deadline). A request check lets through goes on with
// neither.
func closeIfRefused(check echo.MiddlewareFunc) echo.MiddlewareFunc {
	return func(next echo.HandlerFunc) echo.HandlerFunc {
		return func(c echo.Context) error {
			c.Response().Header().Set(echo.HeaderConnection, "close")
			passed := false
			err := check(func(c echo.Context) error {
				passed = true
				c.Response().Header().Del(echo.HeaderConnection)
				return next(c)
			})(c)
			if !passed {
				// fails where the connection takes no deadline (HTTP/2):
				// the server closes the body when the request ends
				_ = http.NewResponseController(c.Response()).SetReadDeadline(time.Now())
			}
			return err
		}
	}
}

// takeSlot waits at most slotWait for a concurrency slot; false: the
// request was answered (503) or gone.
func (h *Handler) takeSlot(c echo.Context) (bool, error) {
	t := time.NewTimer(h.slotWait)
	defer t.Stop()
	select {
	case h.slots <- struct{}{}:
		return true, nil
	case <-t.C:
		c.Response().Header().Set("Retry-After", "2")
		return false, jsonRPCError(c, http.StatusServiceUnavailable, -32000, "MCP 服务繁忙，请 2 秒后再试")
	case <-c.Request().Context().Done():
		return false, c.Request().Context().Err()
	}
}

// authorize runs the token check (mw, AuthorizeMCP) in a concurrency slot,
// since it reads the database, and gives the slot back before the body is
// read. A refused token that exists is audited (once a minute per token
// and reason); unknown tokens are only logged by the check.
func (h *Handler) authorize(mw echo.MiddlewareFunc) echo.MiddlewareFunc {
	return func(next echo.HandlerFunc) echo.HandlerFunc {
		return func(c echo.Context) error {
			ok, err := h.takeSlot(c)
			if !ok {
				return err
			}
			passed := false
			err = mw(func(echo.Context) error { passed = true; return nil })(c)
			if r, isRefusal := c.Get(domain.MCPKeyRefusalKey).(*domain.MCPKeyRefusal); isRefusal && h.docs != nil {
				h.docs.AuditKeyRefusal(c.Request().Context(), &domain.MCPCaller{TokenID: r.TokenID, UserID: r.UserID, KBID: r.KBID,
					IP: c.RealIP(), UserAgent: c.Request().UserAgent()}, domain.MCPAuditToolRequest, r.Reason)
			}
			<-h.slots
			if !passed || err != nil {
				return err
			}
			return next(c)
		}
	}
}

// readBody reads the whole body (at most MaxBodyBytes) within
// bodyTimeout, before the request takes a slot: a client that sends
// slowly holds no slot, only its own connection, and not for longer than
// that (a refusal closes the connection, see closeIfRefused). The
// deadline is set on this request's connection only; net/http removes it
// once the body is read to the end (the response, and the next request on
// the connection, have none, like every other endpoint). Few requests
// read their bodies at once (bodyReadersPerSlot per slot,
// bodyReadersPerUser per account): bodies are held in memory.
func (h *Handler) readBody(next echo.HandlerFunc) echo.HandlerFunc {
	return func(c echo.Context) error {
		r := c.Request()
		auth := domain.GetMCPAuthInfoFromCtx(r.Context())
		if auth == nil {
			return jsonRPCError(c, http.StatusUnauthorized, -32600, "需要 MCP 密钥")
		}
		if !h.startReading(auth.UserID) {
			c.Response().Header().Set("Retry-After", "2")
			return jsonRPCError(c, http.StatusServiceUnavailable, -32000, "MCP 服务繁忙（同时上传的请求太多），请 2 秒后再试")
		}
		body, err := h.readWithin(c, r)
		h.doneReading(auth.UserID)
		if err != nil {
			var tooBig *http.MaxBytesError
			switch {
			case errors.As(err, &tooBig) && h.maxBody > 0:
				return jsonRPCError(c, http.StatusRequestEntityTooLarge, -32600, "请求体太大")
			case errors.As(err, &tooBig):
				return jsonRPCError(c, http.StatusRequestEntityTooLarge, -32600, fmt.Sprintf("请求体超过 %d MB 上限；单篇正文最多 1 MB", MaxBodyBytes>>20))
			case errors.Is(err, os.ErrDeadlineExceeded) || errors.Is(err, errBodyTimeout):
				h.logger.Warn("mcp request body not sent in time", log.String("token_id", auth.TokenID), log.String("ip", c.RealIP()))
				return jsonRPCError(c, http.StatusRequestTimeout, -32600, fmt.Sprintf("请求体没有在 %d 秒内发完", int(h.bodyTimeout/time.Second)))
			}
			return jsonRPCError(c, http.StatusBadRequest, -32700, "读取请求体失败")
		}
		r.Body = io.NopCloser(bytes.NewReader(body))
		r.ContentLength = int64(len(body))
		return next(c)
	}
}

var errBodyTimeout = errors.New("request body not read in time")

// readWithin reads r's body with a deadline on the connection; where the
// connection takes none (HTTP/2 over some proxies, tests), the reading is
// abandoned at the deadline instead (the server closes the body when the
// request ends).
func (h *Handler) readWithin(c echo.Context, r *http.Request) ([]byte, error) {
	limit := h.maxBody
	if limit == 0 {
		limit = MaxBodyBytes
	}
	body := http.MaxBytesReader(c.Response(), r.Body, limit)
	rc := http.NewResponseController(c.Response())
	if err := rc.SetReadDeadline(time.Now().Add(h.bodyTimeout)); err == nil {
		// net/http clears the deadline once the body is read to the end;
		// on errors the connection is closed after the answer
		return io.ReadAll(body)
	}
	type result struct {
		b   []byte
		err error
	}
	done := make(chan result, 1)
	go func() {
		b, err := io.ReadAll(body)
		done <- result{b, err}
	}()
	t := time.NewTimer(h.bodyTimeout)
	defer t.Stop()
	select {
	case res := <-done:
		return res.b, res.err
	case <-t.C:
		return nil, errBodyTimeout
	}
}

func (h *Handler) startReading(userID string) bool {
	h.readersMu.Lock()
	defer h.readersMu.Unlock()
	if h.userReader[userID] >= bodyReadersPerUser {
		return false
	}
	select {
	case h.readers <- struct{}{}:
	default:
		return false
	}
	h.userReader[userID]++
	return true
}

func (h *Handler) doneReading(userID string) {
	h.readersMu.Lock()
	defer h.readersMu.Unlock()
	<-h.readers
	if h.userReader[userID]--; h.userReader[userID] <= 0 {
		delete(h.userReader, userID)
	}
}

// acquire holds one of the concurrency slots for the rest of the request,
// waiting at most slotWait; the request then runs under requestTimeout.
func (h *Handler) acquire(next echo.HandlerFunc) echo.HandlerFunc {
	return func(c echo.Context) error {
		ok, err := h.takeSlot(c)
		if !ok {
			return err
		}
		defer func() { <-h.slots }()
		if h.onSlot != nil {
			h.onSlot()
		}
		ctx, cancel := context.WithTimeout(c.Request().Context(), requestTimeout)
		defer cancel()
		c.SetRequest(c.Request().WithContext(ctx))
		return next(c)
	}
}

type callerKey struct{}

func callerFrom(ctx context.Context) *domain.MCPCaller {
	v, _ := ctx.Value(callerKey{}).(*domain.MCPCaller)
	return v
}

// admit counts the request against the token's call limit. Over the
// limit, a tool call gets a tool error the model can read and other
// messages 429, both saying when to try again (audited once a minute per
// token); a Redis failure lets the request through (writes are refused by
// their own limit).
func (h *Handler) admit(next echo.HandlerFunc) echo.HandlerFunc {
	return func(c echo.Context) error {
		r := c.Request()
		auth := domain.GetMCPAuthInfoFromCtx(r.Context())
		if auth == nil {
			return jsonRPCError(c, http.StatusUnauthorized, -32600, "需要 MCP 密钥")
		}
		body, err := io.ReadAll(r.Body)
		if err != nil {
			return jsonRPCError(c, http.StatusBadRequest, -32700, "读取请求体失败")
		}
		caller := &domain.MCPCaller{TokenID: auth.TokenID, UserID: auth.UserID, KBID: auth.KBID,
			IP: c.RealIP(), UserAgent: r.UserAgent()}
		var peek struct {
			ID     json.RawMessage `json:"id"`
			Method string          `json:"method"`
			Params struct {
				Name string `json:"name"`
			} `json:"params"`
		}
		if json.Unmarshal(body, &peek) != nil {
			// answered by the MCP server (parse error); only logged
			h.logger.Warn("mcp request is not a JSON-RPC message", log.String("token_id", auth.TokenID), log.Int("bytes", len(body)))
		}
		var d ratelimit.MCPDecision
		msg := fmt.Sprintf("调用过于频繁（每个密钥每分钟最多 %d 次）", ratelimit.DefaultMCPLimits.CallsPerMinute)
		if h.allowCall != nil {
			d, msg = h.allowCall(r.Context(), auth)
		} else if d, err = h.limiter.AllowCall(r.Context(), auth.TokenID); err != nil {
			d.Allowed = true
		}
		if !d.Allowed {
			secs := int(d.RetryAfter / time.Second)
			c.Response().Header().Set("Retry-After", strconv.Itoa(secs))
			msg = fmt.Sprintf("%s，请 %d 秒后再试", msg, secs)
			tool := peek.Method
			if peek.Method == "tools/call" && peek.Params.Name != "" {
				tool = peek.Params.Name
			}
			if h.docs != nil {
				h.docs.AuditKeyRefusal(r.Context(), caller, orDefault(tool, domain.MCPAuditToolRequest), domain.MCPAuditReasonRateLimited)
			}
			if peek.Method == "tools/call" && len(peek.ID) > 0 {
				return c.JSON(http.StatusOK, map[string]any{
					"jsonrpc": "2.0",
					"id":      peek.ID,
					"result": map[string]any{
						"isError": true,
						"content": []map[string]any{{"type": "text", "text": toolErrorText(msg, "rate_limited", d.RetryAfter, nil)}},
					},
				})
			}
			return jsonRPCError(c, http.StatusTooManyRequests, -32000, msg)
		}
		ctx := context.WithValue(r.Context(), callerKey{}, caller)
		r = r.WithContext(ctx)
		r.Body = io.NopCloser(bytes.NewReader(body))
		r.ContentLength = int64(len(body))
		c.SetRequest(r)
		return next(c)
	}
}

func orDefault(s, def string) string {
	if s == "" {
		return def
	}
	return s
}

func (h *Handler) serve(c echo.Context) error {
	h.server.ServeHTTP(c.Response(), c.Request())
	return nil
}

// mcpLogger routes the MCP library's log lines to our logger.
type mcpLogger struct{ l *log.Logger }

func (m mcpLogger) Infof(format string, v ...any)  { m.l.Info(fmt.Sprintf(format, v...)) }
func (m mcpLogger) Errorf(format string, v ...any) { m.l.Error(fmt.Sprintf(format, v...)) }

// Status
//
//	@Summary		MCP service status
//	@Description	Whether the document MCP endpoint (POST /api/mcp on the admin console domain) is enabled, and its path. Any signed-in admin-console account.
//	@Tags			mcp_token
//	@Produce		json
//	@Security		bearerAuth
//	@Success		200	{object}	domain.PWResponse{data=domain.MCPServiceStatus}
//	@Router			/api/v1/mcp_token/service [get]
func (h *Handler) Status(c echo.Context) error {
	return c.JSON(http.StatusOK, domain.PWResponse{Success: true, Data: domain.MCPServiceStatus{Enabled: h.cfg.Enabled, Path: Path}})
}
