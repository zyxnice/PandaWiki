package http

import (
	"bytes"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strings"
	"testing"

	"github.com/alicebob/miniredis/v2"
	"github.com/labstack/echo/v4"

	"github.com/chaitin/panda-wiki/config"
	"github.com/chaitin/panda-wiki/consts"
	"github.com/chaitin/panda-wiki/log"
	PWMiddleware "github.com/chaitin/panda-wiki/middleware"
	"github.com/chaitin/panda-wiki/store/cache"
)

// markServer is the api's real echo instance with the production proxy
// list; GET /ip answers with c.RealIP() and the headers the handler sees.
func markServer(t *testing.T, mark string) (*echo.Echo, *bytes.Buffer) {
	t.Helper()
	cfg := &config.Config{Redis: config.RedisConfig{Addr: miniredis.RunT(t).Addr()}}
	cfg.HTTP.ProxyMark = mark
	for _, a := range []string{"172.19.66.29", "172.19.66.30"} { // the ALB
		cfg.HTTP.TrustedProxyCIDRs = append(cfg.HTTP.TrustedProxyCIDRs, netip.PrefixFrom(netip.MustParseAddr(a), 32))
	}
	rdb, err := cache.NewCache(cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = rdb.Close() })
	logs := &bytes.Buffer{}
	logger := &log.Logger{Logger: slog.New(slog.NewTextHandler(logs, &slog.HandlerOptions{Level: slog.LevelDebug}))}
	session, err := PWMiddleware.NewSessionMiddleware(logger, cfg, rdb)
	if err != nil {
		t.Fatal(err)
	}
	e := NewEcho(logger, cfg, PWMiddleware.NewReadonlyMiddleware(logger), session)
	e.GET("/ip", func(c echo.Context) error {
		_ = c.Request().Header.Write(logs)
		if _, ok := c.Request().Header[consts.HeaderProxyMark]; ok {
			t.Error("the handler sees the proxy mark")
		}
		return c.String(http.StatusOK, c.RealIP())
	})
	return e, logs
}

func askIP(t *testing.T, e *echo.Echo, peer string, header http.Header) string {
	t.Helper()
	r := httptest.NewRequest(http.MethodGet, "/ip", nil)
	r.RemoteAddr = peer
	r.Header = header.Clone()
	w := httptest.NewRecorder()
	e.ServeHTTP(w, r)
	b, _ := io.ReadAll(w.Result().Body)
	return string(b)
}

// visitor -> ALB -> Caddy -> front end -> api: the peer is the front end's
// pod. Only the mark that Caddy got from this process makes it a proxy.
func TestClientIPThroughFrontEnd(t *testing.T) {
	const mark = "MARKOFTHISPROCESS"
	const app = "10.86.2.5:40000"
	const intruder = "10.86.7.9:5000"
	e, logs := markServer(t, mark)
	cases := []struct {
		name, peer, xff string
		mark            []string
		want            string
		warns           bool
	}{
		{"visitor", app, "203.0.113.9, 172.19.66.29", []string{mark}, "203.0.113.9", false},
		{"visitor forges X-Forwarded-For", app, "198.51.100.66, 203.0.113.9, 172.19.66.30", []string{mark}, "203.0.113.9", false},
		{"visitor claims to come from the front end", app, "198.51.100.66, 10.86.2.6, 203.0.113.9, 172.19.66.30", []string{mark}, "203.0.113.9", false},
		{"visitor sends garbage", app, "x, 203.0.113.9, 172.19.66.29", []string{mark}, "203.0.113.9", false},
		{"IPv6 visitor", app, "2001:db8::7, 172.19.66.29", []string{mark}, "2001:db8::7", false},
		{"IPv6 front end", "[2001:db8:86::5]:40000", "2001:db8::7, 172.19.66.29", []string{mark}, "2001:db8::7", false},
		{"IPv4 front end on an IPv6 socket", "[::ffff:10.86.2.5]:40000", "203.0.113.9, 172.19.66.29", []string{mark}, "203.0.113.9", false},
		{"two trusted proxies", app, "203.0.113.9, 172.19.66.30, 172.19.66.29", []string{mark}, "203.0.113.9", false},
		{"another proxy that is not listed", app, "203.0.113.9, 192.0.2.80, 172.19.66.29", []string{mark}, "192.0.2.80", false},
		{"no X-Forwarded-For", app, "", []string{mark}, "10.86.2.5", false},

		{"front end without a mark (not through Caddy)", app, "203.0.113.9, 172.19.66.29", nil, "10.86.2.5", true},
		{"mark of the previous api process", app, "203.0.113.9, 172.19.66.29", []string{"MARKOFTHEPREVIOUS"}, "10.86.2.5", true},
		{"empty mark", app, "203.0.113.9, 172.19.66.29", []string{""}, "10.86.2.5", true},
		{"mark cut short", app, "203.0.113.9, 172.19.66.29", []string{mark[:5]}, "10.86.2.5", true},
		{"right mark and another one", app, "203.0.113.9, 172.19.66.29", []string{mark, "x"}, "10.86.2.5", true},
		{"pod straight to the api", intruder, "203.0.113.9, 172.19.66.29", nil, "10.86.7.9", true},
		{"pod straight to the api with a guess", intruder, "203.0.113.9, 172.19.66.29", []string{"guess"}, "10.86.7.9", true},

		// unchanged chains
		{"Caddy or the admin nginx in the pod", "127.0.0.1:40000", "203.0.113.9, 172.19.66.29", nil, "203.0.113.9", false},
		{"in the pod, visitor sends a mark", "127.0.0.1:40000", "198.51.100.66, 203.0.113.9, 172.19.66.29", []string{"guess"}, "203.0.113.9", false},
		{"public address straight to the api", "203.0.113.50:443", "198.51.100.66", []string{"guess"}, "203.0.113.50", false},
	}
	header := func(xff string, mark []string) http.Header {
		h := http.Header{}
		if xff != "" {
			h.Set("X-Forwarded-For", xff)
		}
		if mark != nil {
			h[consts.HeaderProxyMark] = mark
		}
		return h
	}
	for _, c := range cases {
		if got := askIP(t, e, c.peer, header(c.xff, c.mark)); got != c.want {
			t.Errorf("%s: got %s, want %s", c.name, got, c.want)
		}
	}
	// nothing the server logged, and nothing the handler could, has the mark
	if strings.Contains(logs.String(), mark) || strings.Contains(logs.String(), consts.HeaderProxyMark) {
		t.Errorf("the mark is in the log:\n%s", logs)
	}
	// each warning is checked on its own server: they are rate limited
	for _, c := range cases {
		e, logs := markServer(t, mark)
		askIP(t, e, c.peer, header(c.xff, c.mark))
		if got := strings.Contains(logs.String(), "its client address is private"); got != c.warns {
			t.Errorf("%s: warning %v, want %v", c.name, got, c.warns)
		}
	}
}

// Caddy sent the request to the front end only, and Next.js, which knows more
// spellings of a path, passed it on: it must not count as the front end's.
func TestRefuseFrontEndOnly(t *testing.T) {
	h := http.Header{"X-Forwarded-For": {"203.0.113.9, 172.19.66.29"}, consts.HeaderProxyMark: {consts.ProxyMarkFrontEndOnly}}
	const app = "10.86.2.5:40000"
	e, logs := markServer(t, "MARKOFTHISPROCESS")
	handled := false
	e.POST("/share/v1/chat/widget/search", func(c echo.Context) error {
		handled = true
		return c.NoContent(http.StatusOK)
	})
	for _, path := range []string{"/share/v1/chat/widget/search", "/none"} {
		r := httptest.NewRequest(http.MethodPost, path, nil)
		r.RemoteAddr, r.Header = app, h.Clone()
		w := httptest.NewRecorder()
		e.ServeHTTP(w, r)
		if got := strings.TrimSpace(w.Body.String()); w.Code != http.StatusNotFound || got != `{"message":"Not Found"}` {
			t.Errorf("%s: %d %s", path, w.Code, got)
		}
		if len(w.Result().Cookies()) > 0 {
			t.Errorf("%s: a session was started", path)
		}
	}
	if handled {
		t.Error("the handler was called")
	}
	// the log says why, and does not suggest to change the configuration
	if out := logs.String(); strings.Count(out, "msg=REQUEST_ERROR") != 2 || !strings.Contains(out, errFrontEndOnly.Error()) || strings.Contains(out, "its client address is private") {
		t.Errorf("log:\n%s", out)
	}
	// without marks (docker-compose) nothing is refused
	e, _ = markServer(t, "")
	if got := askIP(t, e, app, h); got != "10.86.2.5" {
		t.Errorf("no mark configured: got %s, want the peer", got)
	}
}

// A process without a mark (tests, a configuration built by hand) trusts
// nobody because of the header, in particular not an empty one.
func TestNoProxyMarkConfigured(t *testing.T) {
	e, _ := markServer(t, "")
	for _, sent := range [][]string{nil, {""}, {"x"}} {
		h := http.Header{"X-Forwarded-For": {"203.0.113.9, 172.19.66.29"}}
		if sent != nil {
			h[consts.HeaderProxyMark] = sent
		}
		if got := askIP(t, e, "10.86.2.5:40000", h); got != "10.86.2.5" {
			t.Errorf("mark %q: got %s, want the peer", sent, got)
		}
	}
}

// The warning says what to do: a proxy that is not listed, Caddy with the
// mark of another api process, or a deployment without marks.
func TestWarnMissingProxyAdvice(t *testing.T) {
	const mark = "MARKOFTHISPROCESS"
	for _, c := range []struct{ name, own, peer, xff, mark, want string }{
		{"new ALB address", mark, "10.86.2.5:1", "203.0.113.9, 172.19.66.31", mark, "TRUSTED_PROXY_CIDRS"},
		{"old mark", mark, "10.86.2.5:1", "203.0.113.9, 172.19.66.29", "MARKOFTHEPREVIOUS", "restart the api"},
		{"front end, marks turned off", "", "10.86.2.5:1", "203.0.113.9, 172.19.66.29", "MARKOFTHEPREVIOUS", "PROXY_MARK_ENABLED"},
	} {
		e, logs := markServer(t, c.own)
		askIP(t, e, c.peer, http.Header{"X-Forwarded-For": {c.xff}, consts.HeaderProxyMark: {c.mark}})
		if !strings.Contains(logs.String(), c.want) {
			t.Errorf("%s: no %q in\n%s", c.name, c.want, logs)
		}
		if strings.Contains(logs.String(), c.mark) {
			t.Errorf("%s: the mark is in the log:\n%s", c.name, logs)
		}
	}
}
