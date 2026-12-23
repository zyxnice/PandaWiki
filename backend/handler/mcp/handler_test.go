package mcp

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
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
		slots: make(chan struct{}, 1), slotWait: 50 * time.Millisecond,
		readers: make(chan struct{}, 4), userReader: map[string]int{}, bodyTimeout: defaultBodyTimeout}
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

// fakeAuth admits a request with "Authorization: Bearer <token id>" as that
// token (no database), of the account named before a ":" in the token id
// (the token id itself without one).
func fakeAuth(next echo.HandlerFunc) echo.HandlerFunc {
	return func(c echo.Context) error {
		tok, ok := strings.CutPrefix(c.Request().Header.Get("Authorization"), "Bearer ")
		if !ok {
			return c.NoContent(http.StatusUnauthorized)
		}
		user, _, _ := strings.Cut(tok, ":")
		c.SetRequest(c.Request().WithContext(context.WithValue(c.Request().Context(), domain.CtxMCPAuthInfoKey,
			&domain.MCPAuthInfo{TokenID: tok, UserID: user, KBID: "kb"})))
		return next(c)
	}
}

// bodyServer serves the endpoint's chain (with fakeAuth) and, on the same
// server, /other: a plain endpoint reading its body, as every other API.
func bodyServer(t *testing.T, h *Handler, handle func(c echo.Context) error) *httptest.Server {
	e := echo.New()
	e.Any(Path, handle, h.chain(fakeAuth)...)
	e.POST("/other", func(c echo.Context) error {
		b, err := io.ReadAll(c.Request().Body)
		if err != nil {
			return c.String(http.StatusBadRequest, err.Error())
		}
		return c.String(http.StatusOK, strconv.Itoa(len(b)))
	})
	srv := httptest.NewServer(e)
	t.Cleanup(srv.Close)
	return srv
}

// rawRequest writes a request with headers saying the body has size bytes
// and sends the first part of it.
func rawRequest(t *testing.T, conn net.Conn, path, token string, size int, part string) {
	t.Helper()
	_, err := fmt.Fprintf(conn, "POST %s HTTP/1.1\r\nHost: localhost\r\nAuthorization: Bearer %s\r\nContent-Type: application/json\r\n"+
		"Accept: application/json, text/event-stream\r\nContent-Length: %d\r\n\r\n%s", path, token, size, part)
	if err != nil {
		t.Fatal(err)
	}
}

func readStatus(t *testing.T, conn net.Conn) (int, string) {
	t.Helper()
	_ = conn.SetReadDeadline(time.Now().Add(10 * time.Second))
	resp, err := http.ReadResponse(bufio.NewReader(conn), nil)
	if err != nil {
		t.Fatalf("no response: %v", err)
	}
	b, _ := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	return resp.StatusCode, string(b)
}

// The body is read, within a deadline that really ends a slow upload,
// before a slot is taken: clients that stall in the middle of their bodies
// hold no slot, and are answered 408. The deadline is this request's
// only: another endpoint on the same server, the next request on the same
// connection and a long handling after the body is read have none.
func TestReadBodyDeadline(t *testing.T) {
	h, _ := newAdmitHandler(t)
	h.slots = make(chan struct{}, 1)
	h.readers = make(chan struct{}, 8)
	h.bodyTimeout = 400 * time.Millisecond
	h.slotWait = 100 * time.Millisecond
	var slow atomic.Bool
	srv := bodyServer(t, h, func(c echo.Context) error {
		if slow.Load() {
			time.Sleep(2 * h.bodyTimeout)
			if err := c.Request().Context().Err(); err != nil {
				return c.String(http.StatusInternalServerError, err.Error())
			}
		}
		b, _ := io.ReadAll(c.Request().Body)
		return c.String(http.StatusOK, string(b))
	})
	addr := strings.TrimPrefix(srv.URL, "http://")
	dial := func() net.Conn {
		conn, err := net.Dial("tcp", addr)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = conn.Close() })
		return conn
	}

	// two clients (two tokens) stall in their bodies; the one slot stays
	// free for others meanwhile
	start := time.Now()
	stalled := []net.Conn{dial(), dial()}
	for i, conn := range stalled {
		rawRequest(t, conn, Path, fmt.Sprintf("slow%d", i), 1000, "0123456789")
	}
	time.Sleep(100 * time.Millisecond)
	ok := dial()
	rawRequest(t, ok, Path, "fast", 2, "{}")
	if code, body := readStatus(t, ok); code != http.StatusOK || body != "{}" {
		t.Fatalf("request beside stalled uploads: %d %s", code, body)
	}
	for _, conn := range stalled {
		if code, body := readStatus(t, conn); code != http.StatusRequestTimeout || !strings.Contains(body, "秒内发完") {
			t.Fatalf("stalled upload: %d %s", code, body)
		}
	}
	if d := time.Since(start); d > 3*h.bodyTimeout {
		t.Fatalf("stalled uploads answered after %s", d)
	}

	// another endpoint: a body sent slower than the deadline is read
	other := dial()
	rawRequest(t, other, "/other", "x", 4, "ab")
	time.Sleep(2 * h.bodyTimeout)
	_, _ = other.Write([]byte("cd"))
	if code, body := readStatus(t, other); code != http.StatusOK || body != "4" {
		t.Fatalf("other endpoint: %d %s", code, body)
	}

	// the same connection after an MCP request: no deadline left
	conn := dial()
	rawRequest(t, conn, Path, "keep", 2, "{}")
	if code, _ := readStatus(t, conn); code != http.StatusOK {
		t.Fatalf("first request: %d", code)
	}
	time.Sleep(2 * h.bodyTimeout)
	rawRequest(t, conn, "/other", "x", 4, "ab")
	time.Sleep(2 * h.bodyTimeout)
	_, _ = conn.Write([]byte("cd"))
	if code, body := readStatus(t, conn); code != http.StatusOK || body != "4" {
		t.Fatalf("next request on the connection: %d %s", code, body)
	}

	// handling longer than the body deadline is not cut
	slow.Store(true)
	long := dial()
	rawRequest(t, long, Path, "long", 2, "{}")
	if code, body := readStatus(t, long); code != http.StatusOK || body != "{}" {
		t.Fatalf("long handling: %d %s", code, body)
	}
}

// Where the connection takes no deadline (here a recorder), reading is
// abandoned at the deadline all the same.
func TestReadBodyDeadlineWithoutConnection(t *testing.T) {
	h := newGuardHandler(config.MCPConfig{Enabled: true})
	h.bodyTimeout = 200 * time.Millisecond
	pr, pw := io.Pipe()
	defer pw.Close()
	go func() { _, _ = pw.Write([]byte("{")) }()
	r := httptest.NewRequest("POST", Path, pr)
	r = r.WithContext(context.WithValue(r.Context(), domain.CtxMCPAuthInfoKey, &domain.MCPAuthInfo{TokenID: "t", UserID: "u"}))
	rec := httptest.NewRecorder()
	start := time.Now()
	reached := false
	done := make(chan struct{})
	go func() {
		defer close(done)
		_ = h.readBody(func(echo.Context) error { reached = true; return nil })(echo.New().NewContext(r, rec))
	}()
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("reading not abandoned")
	}
	if rec.Code != http.StatusRequestTimeout || reached || time.Since(start) > time.Second {
		t.Fatalf("got %d after %s", rec.Code, time.Since(start))
	}
	if len(h.readers) != 0 || len(h.userReader) != 0 {
		t.Fatal("reader not released")
	}
}

// Bodies up to 3 MB are read; larger ones are 413. An account reads at
// most two bodies at once whatever its tokens, all accounts
// bodyReadersPerSlot per slot.
func TestReadBodyLimits(t *testing.T) {
	if MaxBodyBytes != 3*1024*1024 {
		t.Fatalf("MaxBodyBytes %d, want 3 MB", MaxBodyBytes)
	}
	h := newGuardHandler(config.MCPConfig{Enabled: true})
	read := func(user string, body io.Reader) (*httptest.ResponseRecorder, int) {
		r := httptest.NewRequest("POST", Path, body)
		r = r.WithContext(context.WithValue(r.Context(), domain.CtxMCPAuthInfoKey, &domain.MCPAuthInfo{TokenID: "t-" + user, UserID: user}))
		rec := httptest.NewRecorder()
		n := -1
		_ = h.readBody(func(c echo.Context) error {
			b, _ := io.ReadAll(c.Request().Body)
			n = len(b)
			return c.NoContent(http.StatusOK)
		})(echo.New().NewContext(r, rec))
		return rec, n
	}
	if rec, n := read("t", strings.NewReader(strings.Repeat("x", 3*1024*1024))); rec.Code != http.StatusOK || n != 3*1024*1024 {
		t.Fatalf("3 MB: %d %d", rec.Code, n)
	}
	if rec, _ := read("t", strings.NewReader(strings.Repeat("x", 3*1024*1024+1))); rec.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("3 MB + 1: %d", rec.Code)
	}
	if rec, _ := read("", strings.NewReader("{}")); rec.Code != http.StatusOK {
		t.Fatalf("plain: %d", rec.Code)
	}
	r := httptest.NewRequest("POST", Path, strings.NewReader("{}"))
	rec := httptest.NewRecorder()
	_ = h.readBody(func(echo.Context) error { return nil })(echo.New().NewContext(r, rec))
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("without a token: %d", rec.Code)
	}

	// readers: per account and in all
	for i, want := range []bool{true, true, false} {
		if h.startReading("a") != want {
			t.Fatalf("per account: reader %d", i+1)
		}
	}
	for i, user := range []string{"b", "c", "d"} {
		if h.startReading(user) != (i < 2) {
			t.Fatalf("in all: reader %s", user)
		}
	}
	if rec, _ := read("e", strings.NewReader("{}")); rec.Code != http.StatusServiceUnavailable || rec.Header().Get("Retry-After") == "" {
		t.Fatalf("no reader free: %d", rec.Code)
	}
	for _, user := range []string{"a", "a", "b", "c"} {
		h.doneReading(user)
	}
	if len(h.readers) != 0 || len(h.userReader) != 0 {
		t.Fatal("readers left")
	}

	// in all: bodyReadersPerSlot per concurrency slot
	for _, n := range []int{1, 3} {
		h.setConcurrency(n)
		for i := 0; i < n*bodyReadersPerSlot+1; i++ {
			if h.startReading(fmt.Sprint("user", i)) != (i < n*bodyReadersPerSlot) {
				t.Fatalf("%d slots: reader %d", n, i+1)
			}
		}
		for i := 0; i < n*bodyReadersPerSlot; i++ {
			h.doneReading(fmt.Sprint("user", i))
		}
	}
	h.setConcurrency(0)
	if cap(h.slots) != 3 || cap(h.readers) != 3*bodyReadersPerSlot {
		t.Fatalf("default: %d slots, %d readers", cap(h.slots), cap(h.readers))
	}
}

// A request refused before its body is read to the end is answered at
// once, and its connection closed right after the answer: the rest of the
// body is not waited for.
func TestRefusalClosesConnection(t *testing.T) {
	h, _ := newAdmitHandler(t)
	h.slots = make(chan struct{}, 1)
	h.readers = make(chan struct{}, 8)
	h.bodyTimeout = 300 * time.Millisecond
	srv := bodyServer(t, h, func(c echo.Context) error { return c.NoContent(http.StatusOK) })
	addr := strings.TrimPrefix(srv.URL, "http://")
	dial := func() net.Conn {
		conn, err := net.Dial("tcp", addr)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = conn.Close() })
		return conn
	}
	// closed: the answer is followed by the end of the connection, well
	// before the client would send the rest of its body
	closed := func(name string, conn net.Conn, want int) {
		t.Helper()
		start := time.Now()
		_ = conn.SetReadDeadline(time.Now().Add(5 * time.Second))
		br := bufio.NewReader(conn)
		resp, err := http.ReadResponse(br, nil)
		if err != nil {
			t.Fatalf("%s: no answer: %v", name, err)
		}
		_, _ = io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		// (resp.Close: "Connection: close", which ReadResponse removes)
		if resp.StatusCode != want || !resp.Close {
			t.Fatalf("%s: %d, close %v", name, resp.StatusCode, resp.Close)
		}
		if _, err := br.ReadByte(); err != io.EOF {
			t.Fatalf("%s: connection not closed: %v", name, err)
		}
		if d := time.Since(start); d > 3*time.Second {
			t.Fatalf("%s: closed after %s", name, d)
		}
	}

	// the body not sent in time: 408
	slow := dial()
	// (bodies under 256 KB: net/http would read the rest after the answer)
	rawRequest(t, slow, Path, "slow", 100000, "0123456789")
	closed("408", slow, http.StatusRequestTimeout)

	// an account with two bodies in reading: its third request is refused
	// before any of its body is sent
	var stalled []net.Conn
	for i := 0; i < bodyReadersPerUser; i++ {
		conn := dial()
		rawRequest(t, conn, Path, fmt.Sprint("u:", i), 1<<20, "0")
		stalled = append(stalled, conn)
	}
	time.Sleep(50 * time.Millisecond)
	third := dial()
	start := time.Now()
	rawRequest(t, third, Path, "u:third", 100000, "")
	closed("503", third, http.StatusServiceUnavailable)
	if d := time.Since(start); d > h.bodyTimeout {
		t.Fatalf("503 after %s", d)
	}
	// another account is not refused
	other := dial()
	rawRequest(t, other, Path, "v:1", 2, "{}")
	if code, _ := readStatus(t, other); code != http.StatusOK {
		t.Fatalf("another account: %d", code)
	}
	for _, conn := range stalled {
		closed("408 (stalled)", conn, http.StatusRequestTimeout)
	}

	// refused by the token check, or by the method check, the body unsent
	noToken := dial()
	if _, err := fmt.Fprintf(noToken, "POST %s HTTP/1.1\r\nHost: localhost\r\nContent-Length: 100000\r\n\r\n", Path); err != nil {
		t.Fatal(err)
	}
	closed("401", noToken, http.StatusUnauthorized)
	put := dial()
	if _, err := fmt.Fprintf(put, "PUT %s HTTP/1.1\r\nHost: localhost\r\nContent-Length: 100000\r\n\r\n", Path); err != nil {
		t.Fatal(err)
	}
	closed("405", put, http.StatusMethodNotAllowed)

	// a body over the limit: 413
	big := dial()
	rawRequest(t, big, Path, "big", MaxBodyBytes+1, strings.Repeat("x", MaxBodyBytes+1))
	closed("413", big, http.StatusRequestEntityTooLarge)
}
