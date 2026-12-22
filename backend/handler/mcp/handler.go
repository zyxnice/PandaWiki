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
	"strconv"
	"strings"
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
	// requestTimeout bounds a whole request, so a concurrency slot is
	// never held for long.
	requestTimeout = 30 * time.Second
	// defaultSlotWait: how long a request waits for a concurrency slot
	// before it is answered 503.
	defaultSlotWait = 2 * time.Second
)

// Handler serves the MCP endpoint.
type Handler struct {
	cfg     config.MCPConfig
	hosts   map[string]bool
	origins map[string]bool
	server  *server.StreamableHTTPServer
	limiter *ratelimit.MCPLimiter
	logger  *log.Logger
	// slots bounds the requests in flight (see config.MCPConfig.MaxConcurrent)
	slots    chan struct{}
	slotWait time.Duration
	// onSlot (tests only) runs once a request holds a slot
	onSlot func()
}

// NewHandler registers the endpoint. Requests pass, in order: the switch,
// method, Host and Origin checks; a concurrency slot; the MCP token
// (middleware.AuthorizeMCP: checked against the database on every
// request); the body size limit and the per-token call limit; then the MCP
// server, whose tools act on the token's knowledge base only.
func NewHandler(e *echo.Echo, cfg *config.Config, auth middleware.AuthMiddleware, docs *usecase.MCPDocUsecase, c *cache.Cache, logger *log.Logger) *Handler {
	h := &Handler{
		cfg:      cfg.MCP,
		hosts:    map[string]bool{},
		origins:  map[string]bool{},
		limiter:  ratelimit.NewMCPLimiter(c, ratelimit.DefaultMCPLimits, logger),
		logger:   logger.WithModule("handler.mcp"),
		slotWait: defaultSlotWait,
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
	n := cfg.MCP.MaxConcurrent
	if n <= 0 {
		n = 3
	}
	h.slots = make(chan struct{}, n)
	h.server = server.NewStreamableHTTPServer(newMCPServer(docs, h.logger, middleware.ReadOnlyMode()),
		server.WithStateLess(true),
		server.WithEndpointPath(Path),
		server.WithLogger(mcpLogger{h.logger}),
	)
	e.Any(Path, h.serve, h.guard, h.acquire, auth.AuthorizeMCP, h.admit)
	e.GET("/api/v1/mcp_token/service", h.Status, auth.Authorize, middleware.RefuseToken)
	if !cfg.MCP.Enabled {
		h.logger.Info("MCP endpoint disabled (MCP_ENABLED=false)")
	} else if len(h.hosts) == 0 {
		h.logger.Warn("MCP endpoint only answers localhost: set MCP_ALLOWED_HOSTS or WECOM_ADMIN_CONSOLE_URL to the admin console domain")
	}
	return h
}

// SetTestHooks (tests only) sets how long a request waits for a slot and a
// function run once it holds one.
func (h *Handler) SetTestHooks(slotWait time.Duration, onSlot func()) {
	h.slotWait, h.onSlot = slotWait, onSlot
}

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

// acquire holds one of the concurrency slots for the whole request
// (authentication included, since it reads the database), waiting at most
// slotWait; the request then runs under requestTimeout.
func (h *Handler) acquire(next echo.HandlerFunc) echo.HandlerFunc {
	return func(c echo.Context) error {
		t := time.NewTimer(h.slotWait)
		defer t.Stop()
		select {
		case h.slots <- struct{}{}:
		case <-t.C:
			c.Response().Header().Set("Retry-After", "2")
			return jsonRPCError(c, http.StatusServiceUnavailable, -32000, "MCP 服务繁忙，请 2 秒后再试")
		case <-c.Request().Context().Done():
			return c.Request().Context().Err()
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

// admit reads the body (at most MaxBodyBytes) and counts the request
// against the token's call limit. Over the limit, a tool call gets a tool
// error the model can read and other messages 429, both saying when to try
// again; a Redis failure lets the request through (writes are refused by
// their own limit).
func (h *Handler) admit(next echo.HandlerFunc) echo.HandlerFunc {
	return func(c echo.Context) error {
		r := c.Request()
		auth := domain.GetMCPAuthInfoFromCtx(r.Context())
		if auth == nil {
			return jsonRPCError(c, http.StatusUnauthorized, -32600, "需要 MCP 密钥")
		}
		body, err := io.ReadAll(http.MaxBytesReader(c.Response(), r.Body, MaxBodyBytes))
		if err != nil {
			var tooBig *http.MaxBytesError
			if errors.As(err, &tooBig) {
				return jsonRPCError(c, http.StatusRequestEntityTooLarge, -32600, fmt.Sprintf("请求体超过 %d MB 上限；单篇正文最多 1 MB", MaxBodyBytes>>20))
			}
			return jsonRPCError(c, http.StatusBadRequest, -32700, "读取请求体失败")
		}
		d, lerr := h.limiter.AllowCall(r.Context(), auth.TokenID)
		if lerr == nil && !d.Allowed {
			secs := int(d.RetryAfter / time.Second)
			c.Response().Header().Set("Retry-After", strconv.Itoa(secs))
			msg := fmt.Sprintf("调用过于频繁（每个密钥每分钟最多 %d 次），请 %d 秒后再试", ratelimit.DefaultMCPLimits.CallsPerMinute, secs)
			var peek struct {
				ID     json.RawMessage `json:"id"`
				Method string          `json:"method"`
			}
			if json.Unmarshal(body, &peek) == nil && peek.Method == "tools/call" && len(peek.ID) > 0 {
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
		caller := &domain.MCPCaller{TokenID: auth.TokenID, UserID: auth.UserID, KBID: auth.KBID,
			IP: c.RealIP(), UserAgent: r.UserAgent()}
		ctx := context.WithValue(r.Context(), callerKey{}, caller)
		r = r.WithContext(ctx)
		r.Body = io.NopCloser(bytes.NewReader(body))
		r.ContentLength = int64(len(body))
		c.SetRequest(r)
		return next(c)
	}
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
