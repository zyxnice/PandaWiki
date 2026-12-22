package mcp

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/labstack/echo/v4"

	"github.com/chaitin/panda-wiki/config"
	"github.com/chaitin/panda-wiki/domain"
	"github.com/chaitin/panda-wiki/log"
	"github.com/chaitin/panda-wiki/pkg/ratelimit"
	"github.com/chaitin/panda-wiki/store/cache"
)

func newGuardHandler(cfg config.MCPConfig, hosts ...string) *Handler {
	h := &Handler{cfg: cfg, hosts: map[string]bool{}, origins: map[string]bool{}, logger: log.NewLogger(&config.Config{}),
		slots: make(chan struct{}, 1), slotWait: 50 * time.Millisecond}
	for _, host := range hosts {
		h.hosts[host] = true
	}
	for _, o := range cfg.AllowedOrigins {
		h.origins[o] = true
	}
	return h
}

func run(mw echo.MiddlewareFunc, r *http.Request) (*httptest.ResponseRecorder, bool) {
	e := echo.New()
	rec := httptest.NewRecorder()
	reached := false
	_ = mw(func(c echo.Context) error { reached = true; return c.NoContent(http.StatusOK) })(e.NewContext(r, rec))
	return rec, reached
}

func TestGuard(t *testing.T) {
	h := newGuardHandler(config.MCPConfig{Enabled: true, AllowedOrigins: []string{"https://tools.example.com"}}, "wiki.example.com", "[2001:db8::1]")
	cases := []struct {
		name, method, host, origin string
		want                       int
	}{
		{"configured host", "POST", "wiki.example.com", "", 200},
		{"configured host, default port", "POST", "wiki.example.com:443", "", 200},
		{"host is not case sensitive", "POST", "WIKI.Example.COM", "", 200},
		{"loopback any port", "POST", "127.0.0.1:8000", "", 200},
		{"localhost", "POST", "localhost:3010", "", 200},
		{"ipv6 loopback", "POST", "[::1]:8000", "", 200},
		{"configured ipv6", "POST", "[2001:db8::1]", "", 200},
		{"other host (DNS rebinding)", "POST", "evil.example.net", "", 403},
		{"configured host on another port", "POST", "wiki.example.com:8443", "", 403},
		{"suffix of a configured host", "POST", "xwiki.example.com", "", 403},
		{"allowed origin", "POST", "wiki.example.com", "https://tools.example.com", 200},
		{"allowed origin with slash", "POST", "wiki.example.com", "https://TOOLS.example.com/", 200},
		{"other origin", "POST", "wiki.example.com", "https://evil.example.net", 403},
		{"null origin", "POST", "wiki.example.com", "null", 403},
		{"same-site origin not listed", "POST", "wiki.example.com", "https://wiki.example.com", 403},
		{"GET (event stream) not offered", "GET", "wiki.example.com", "", 405},
		{"DELETE (session) not offered", "DELETE", "wiki.example.com", "", 405},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			r := httptest.NewRequest(tc.method, Path, strings.NewReader("{}"))
			r.Host = tc.host
			if tc.origin != "" {
				r.Header.Set("Origin", tc.origin)
			}
			rec, reached := run(h.guard, r)
			if rec.Code != tc.want || reached != (tc.want == 200) {
				t.Fatalf("status %d reached %v, want %d: %s", rec.Code, reached, tc.want, rec.Body)
			}
			if tc.want == 405 && rec.Header().Get("Allow") != "POST" {
				t.Fatal("405 without Allow: POST")
			}
		})
	}
}

func TestGuardDisabled(t *testing.T) {
	h := newGuardHandler(config.MCPConfig{Enabled: false}, "wiki.example.com")
	r := httptest.NewRequest("POST", Path, strings.NewReader("{}"))
	r.Host = "wiki.example.com"
	rec, reached := run(h.guard, r)
	if rec.Code != http.StatusNotFound || reached {
		t.Fatalf("disabled: %d %v", rec.Code, reached)
	}
}

// Requests beyond the slots wait at most slotWait, then get 503 with
// Retry-After; a slot is released when its request ends.
func TestAcquireBoundsConcurrency(t *testing.T) {
	h := newGuardHandler(config.MCPConfig{Enabled: true})
	h.slots = make(chan struct{}, 2)
	release := make(chan struct{})
	var mu sync.Mutex
	inFlight, maxInFlight := 0, 0
	h.onSlot = func() {
		mu.Lock()
		inFlight++
		maxInFlight = max(maxInFlight, inFlight)
		mu.Unlock()
	}
	e := echo.New()
	slow := h.acquire(func(c echo.Context) error {
		if _, ok := c.Request().Context().Deadline(); !ok {
			t.Error("request runs without a deadline")
		}
		<-release
		mu.Lock()
		inFlight--
		mu.Unlock()
		return c.NoContent(http.StatusOK)
	})
	codes := make(chan int, 5)
	var wg sync.WaitGroup
	for i := 0; i < 5; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			rec := httptest.NewRecorder()
			_ = slow(e.NewContext(httptest.NewRequest("POST", Path, nil), rec))
			if rec.Code == http.StatusServiceUnavailable && rec.Header().Get("Retry-After") != "2" {
				t.Error("503 without Retry-After")
			}
			codes <- rec.Code
		}()
	}
	// three requests find no slot within slotWait
	for i := 0; i < 3; i++ {
		if c := <-codes; c != http.StatusServiceUnavailable {
			t.Fatalf("got %d, want 503", c)
		}
	}
	close(release)
	wg.Wait()
	close(codes)
	for c := range codes {
		if c != http.StatusOK {
			t.Fatalf("got %d", c)
		}
	}
	if maxInFlight != 2 {
		t.Fatalf("max in flight %d, want 2", maxInFlight)
	}
	if len(h.slots) != 0 {
		t.Fatal("slots not released")
	}
}

func newAdmitHandler(t *testing.T) (*Handler, *miniredis.Miniredis) {
	mr := miniredis.RunT(t)
	cfg := &config.Config{Redis: config.RedisConfig{Addr: mr.Addr(), KeyPrefix: "pandawiki:"}}
	c, err := cache.NewCache(cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = c.Close() })
	h := newGuardHandler(config.MCPConfig{Enabled: true})
	h.limiter = ratelimit.NewMCPLimiter(c, ratelimit.MCPLimits{CallsPerMinute: 2, WritesPerMinute: 1, WritesPerDay: 1}, h.logger)
	return h, mr
}

func admitReq(body string) *http.Request {
	r := httptest.NewRequest("POST", Path, strings.NewReader(body))
	r.Header.Set("User-Agent", "claude-code/test")
	return r.WithContext(context.WithValue(r.Context(), domain.CtxMCPAuthInfoKey, &domain.MCPAuthInfo{TokenID: "tok", UserID: "u", KBID: "kb"}))
}

func TestAdmit(t *testing.T) {
	h, mr := newAdmitHandler(t)
	e := echo.New()
	var got *domain.MCPCaller
	var gotBody string
	next := h.admit(func(c echo.Context) error {
		got = callerFrom(c.Request().Context())
		b, _ := io.ReadAll(c.Request().Body)
		gotBody = string(b)
		return c.NoContent(http.StatusOK)
	})
	do := func(r *http.Request) *httptest.ResponseRecorder {
		rec := httptest.NewRecorder()
		_ = next(e.NewContext(r, rec))
		return rec
	}
	// no MCP auth info: never admitted
	if rec := do(httptest.NewRequest("POST", Path, strings.NewReader("{}"))); rec.Code != http.StatusUnauthorized {
		t.Fatalf("without auth: %d", rec.Code)
	}
	// body over the limit
	if rec := do(admitReq(strings.Repeat("x", MaxBodyBytes+1))); rec.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("large body: %d", rec.Code)
	}
	mr.FlushAll()
	if rec := do(admitReq(`{"jsonrpc":"2.0","id":1,"method":"ping"}`)); rec.Code != 200 || got == nil || got.TokenID != "tok" || got.KBID != "kb" ||
		got.UserAgent != "claude-code/test" || gotBody != `{"jsonrpc":"2.0","id":1,"method":"ping"}` {
		t.Fatalf("admitted: %d %+v %q", rec.Code, got, gotBody)
	}
	do(admitReq(`{}`))
	// over the call limit: a tool call gets a tool error with the wait
	rec := do(admitReq(`{"jsonrpc":"2.0","id":"a7","method":"tools/call","params":{"name":"read_doc"}}`))
	var resp struct {
		ID     string `json:"id"`
		Result struct {
			IsError bool `json:"isError"`
			Content []struct {
				Text string `json:"text"`
			} `json:"content"`
		} `json:"result"`
	}
	if rec.Code != 200 || json.Unmarshal(rec.Body.Bytes(), &resp) != nil || resp.ID != "a7" || !resp.Result.IsError ||
		!strings.Contains(resp.Result.Content[0].Text, `"retry_after_seconds"`) || rec.Header().Get("Retry-After") == "" {
		t.Fatalf("limited tool call: %d %s", rec.Code, rec.Body)
	}
	// other messages: 429 with Retry-After
	rec = do(admitReq(`{"jsonrpc":"2.0","id":2,"method":"tools/list"}`))
	if rec.Code != http.StatusTooManyRequests || rec.Header().Get("Retry-After") == "" {
		t.Fatalf("limited list: %d", rec.Code)
	}
	// Redis down: calls pass (writes are refused by the write limit)
	mr.Close()
	if rec := do(admitReq(`{}`)); rec.Code != 200 {
		t.Fatalf("redis down: %d", rec.Code)
	}
}
