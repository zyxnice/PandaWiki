package pg

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/chaitin/panda-wiki/config"
	"github.com/chaitin/panda-wiki/consts"
	"github.com/chaitin/panda-wiki/domain"
	"github.com/chaitin/panda-wiki/log"
)

// reverseProxies returns every reverse_proxy handler of a Caddy
// configuration, with the address it dials.
func reverseProxies(v any, found map[string][]map[string]any) {
	switch v := v.(type) {
	case []any:
		for _, x := range v {
			reverseProxies(x, found)
		}
	case map[string]any:
		if v["handler"] == "reverse_proxy" {
			dial := v["upstreams"].([]any)[0].(map[string]any)["dial"].(string)
			found[dial] = append(found[dial], v)
		}
		for _, x := range v {
			reverseProxies(x, found)
		}
	}
}

// The front end gets the mark, always instead of the client's value, on the
// route of proxyMarkPaths only. Its other route says so (if there is a mark
// at all); the api and the file store never get the header, whoever sent it.
func TestCaddyConfigProxyMark(t *testing.T) {
	cfg := &config.Config{Upstreams: config.UpstreamsConfig{API: "api:1", App: "app:1", StaticFile: "files:1"}}
	for _, mark := range []string{"MARKOFTHISPROCESS", ""} {
		cfg.HTTP.ProxyMark = mark
		body := captureCaddyLoad(t, cfg)
		var parsed map[string]any
		if err := json.Unmarshal([]byte(body), &parsed); err != nil {
			t.Fatal(err)
		}
		found := map[string][]map[string]any{}
		reverseProxies(parsed["apps"], found)
		if len(found["api:1"]) == 0 || len(found["app:1"]) == 0 || len(found["files:1"]) == 0 || len(found) != 3 {
			t.Fatalf("unexpected upstreams: %v", found)
		}
		marked, frontEndOnly := 0, 0
		for dial, handlers := range found {
			for _, h := range handlers {
				got, _ := json.Marshal(h["headers"])
				switch string(got) {
				case `{"request":{"delete":["` + consts.HeaderProxyMark + `"]}}`:
				case `{"request":{"set":{"` + consts.HeaderProxyMark + `":["MARKOFTHISPROCESS"]}}}`:
					marked++
					if dial != "app:1" {
						t.Errorf("%s gets the mark", dial)
					}
				case `{"request":{"set":{"` + consts.HeaderProxyMark + `":["` + consts.ProxyMarkFrontEndOnly + `"]}}}`:
					frontEndOnly++
					if dial != "app:1" {
						t.Errorf("%s gets the value for the front end", dial)
					}
				default:
					t.Errorf("mark %q, %s: headers %s", mark, dial, got)
				}
			}
		}
		routes := markedRoutes(parsed["apps"])
		want := 0
		if mark != "" {
			want = 2 // the site, and the first site again as the default
		}
		if marked != want || len(routes) != want || strings.Count(body, "MARKOFTHISPROCESS") != want {
			t.Errorf("mark %q: set by %d handlers in %d routes, want %d", mark, marked, len(routes), want)
		}
		if frontEndOnly != want {
			t.Errorf("mark %q: %d routes to the front end say that they have none, want %d", mark, frontEndOnly, want)
		}
		for _, m := range routes {
			sets, _ := m.([]any)
			if len(sets) != 1 { // several would be alternatives
				t.Fatalf("a route with the mark matches %v", m)
			}
			set, _ := sets[0].(map[string]any)
			if set["path_regexp"] == nil || set["expression"] == nil {
				t.Errorf("a route with the mark matches %v", set)
			}
		}
		// Caddy's log leaves the header out
		if !strings.Contains(body, `"request\u003eheaders\u003e`+consts.HeaderProxyMark+`":{"filter":"delete"}`) {
			t.Errorf("no log filter for the mark: %s", body)
		}
	}
	if consts.HeaderProxyMark != http.CanonicalHeaderKey(consts.HeaderProxyMark) {
		t.Error("the log filter needs the canonical header name")
	}
}

// markedRoutes returns the matchers of the routes that set the mark
// themselves (not in a route below them).
func markedRoutes(v any) (matchers []any) {
	switch v := v.(type) {
	case []any:
		for _, x := range v {
			matchers = append(matchers, markedRoutes(x)...)
		}
	case map[string]any:
		if handlers, ok := v["handle"].([]any); ok {
			for _, h := range handlers {
				if b, _ := json.Marshal(h.(map[string]any)["headers"]); strings.Contains(string(b), "MARKOFTHISPROCESS") {
					matchers = append(matchers, v["match"])
				}
			}
		}
		for _, x := range v {
			matchers = append(matchers, markedRoutes(x)...)
		}
	}
	return matchers
}

// proxyMarkPaths are the requests web/app/src/proxy.ts passes on to the api
// with the visitor's headers. The rest, /monitoring above all, has no mark.
func TestProxyMarkPaths(t *testing.T) {
	re, pages := regexp.MustCompile(proxyMarkPaths), regexp.MustCompile(proxyMarkPages)
	for want, paths := range map[bool][]string{
		true: {
			"/share/v1/app/web/info", "/share/pro/v1/auth/info", "/docs/share/v1/comment", "/welcome", "/docs/welcome", "/welcome/",
			"/node", "/node/0197c0de", "/docs/node/0197c0de", "/chat", "/chat/0197c0de", "/docs/chat", "/auth/login", "/docs/auth/login",
		},
		false: {
			"/", "/docs", "/monitoring", "/monitoring/", "/Monitoring", "/docs/monitoring", "/share", "/share/",
			"/_next/data/build/monitoring.json", "/panda-wiki-app-assets/_next/data/build/monitoring.json", "/panda-wiki-app-assets/_next/static/a.js",
			// Next.js takes these for the paths above; the api refuses them (frontEndOnlyHeaders)
			"/_next/data/x/share/v1/app/web/info.json", "/_next/data/x/welcome.json", "/welcome.rsc", "/auth/login.json", "/auth/home",
			"/feedback", "/h5-chat", "/widget", "/home", "/welcomes", "/nodes", "/a/b/node", "/monitoring/x/node", "/auth/logout", "node",
		},
	} {
		for _, p := range paths {
			if got := re.MatchString(p); got != want {
				t.Errorf("%s: mark %v, want %v", p, got, want)
			}
			// without the base path nothing may be left in front
			if below := strings.HasPrefix(p, "/docs/"); pages.MatchString(p) != (want && !below) {
				t.Errorf("%s: a page is %v", p, !want || below)
			}
		}
	}
}

// While Caddy and the front end know different base paths, these can be the
// path that the official front end hands over to Sentry.
func TestSentryPath(t *testing.T) {
	re := regexp.MustCompile(sentryPath)
	for want, paths := range map[bool][]string{
		true:  {"/chat/monitoring", "/chat/Monitoring", "/share/monitoring/", "/node/monitoring.rsc", "/docs/chat/monitoring.segments/_tree.segment.rsc", "/monitoring.segments/node/a.segment.rsc"},
		false: {"/chat/0197c0de", "/node/monitoring-guide", "/node/app-monitoring", "/share/v1/app/web/info", "/welcome"},
	} {
		for _, p := range paths {
			if got := re.MatchString(p); got != want {
				t.Errorf("%s: %v, want %v", p, got, want)
			}
		}
	}
}

// The expected values are what web/app/src/utils/getBasePath.ts returns, or ""
// where that is nothing a request can begin with.
func TestFrontEndBasePath(t *testing.T) {
	for baseURL, want := range map[string]string{
		"": "", "https://a.example": "", "https://a.example/": "", "http://a.example:8080?x=/b": "",
		"https://a.example/docs": "/docs", "https://a.example/docs/": "/docs", " https://a.example:8443/chat/ ": "/chat", "HTTPS://A.example/Docs/chat#x": "/Docs/chat",
		"https://a.example/文档": "/%E6%96%87%E6%A1%A3", "https://a.example/%E6%96%87/node": "/%E6%96%87/node", "https://a.example/%e6%96%87": "/%e6%96%87",
		"https://a.example/文档(新)/a b": "/%E6%96%87%E6%A1%A3(%E6%96%B0)/a%20b", "https://a.example/it's[1]": "/it's[1]", "https://a.example/a%28b": "/a%28b",
		`https://a.example/{http.request.host}/"`: "/%7Bhttp.request.host%7D/%22",
		// not URLs: used as they are
		"/chat": "/chat", "chat": "/chat", "a.example/chat": "/a.example/chat",
		"/chat/": "", "//a.example/chat": "", "/文档": "", "/{http.request.host}": "", `/"'\`: "", "https://a.example:x/chat": "", "a.example:8080/chat": "",
		// no request can begin with these
		"https://a.example//chat": "", "https://a.example/docs//": "", "https://a.example/a|b": "",
	} {
		if got := frontEndBasePath(baseURL); got != want {
			t.Errorf("%q: base path %q, want %q", baseURL, got, want)
		}
	}
}

// What Caddy does with these is tested in cmd/api
// (TestIntegrationClientIPChainMarkedPaths).
func TestAmbiguousPath(t *testing.T) {
	re := regexp.MustCompile(ambiguousPath)
	for want, paths := range map[bool][]string{
		true: {
			"/node/a%2Fb/../../monitoring", "/node/a%2fb", "/node/%2E%2e/a", "/node/.%2e/a", "/node/a%5Cb", "/node/a%5cb", `/node/a\b`,
			"//node", "/node//a", "/node/../a", "/node/./a", "/node/..", "/node/.",
		},
		false: {
			"/node", "/node/", "/node/a", "/docs/share/v1/app/web/info", "/node/%E4%B8%AD%E6%96%87", "/%E6%96%87/node", "/node/中文", "/node/a%20b",
			"/node/100%25", "/node/%252e%252e/a", "/node/a..b", "/node/..a", "/node/a..", "/node/...", "/node/.a", "/v1.0/node",
		},
	} {
		for _, p := range paths {
			if got := re.MatchString(p); got != want {
				t.Errorf("%s: ambiguous %v, want %v", p, got, want)
			}
		}
	}
}

// Building the repository, as the consumer and the migration do, touches
// neither the database nor Caddy: a push from there would replace the
// api's mark.
func TestNewKnowledgeBaseRepositoryDoesNotPush(t *testing.T) {
	NewKnowledgeBaseRepository(nil, &config.Config{CaddyAPI: "/nonexistent"}, &log.Logger{Logger: slog.Default()}, nil)
}

// What Caddy answers to a refused configuration is logged without the mark.
func TestRefusedCaddyConfigLogHidesMark(t *testing.T) {
	dir, err := os.MkdirTemp("", "cdy") // unix socket paths are short on macOS
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	cfg := &config.Config{CaddyAPI: filepath.Join(dir, "s")}
	cfg.HTTP.ProxyMark = "MARKOFTHISPROCESS"
	ln, err := net.Listen("unix", cfg.CaddyAPI)
	if err != nil {
		t.Fatal(err)
	}
	srv := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write(append([]byte("refused: "), b...))
	})}
	go func() { _ = srv.Serve(ln) }()
	t.Cleanup(func() { _ = srv.Close() })

	var logs bytes.Buffer
	r := &KnowledgeBaseRepository{config: cfg, logger: &log.Logger{Logger: slog.New(slog.NewTextHandler(&logs, nil))}}
	kb := &domain.KnowledgeBaseListItem{ID: "kb1", AccessSettings: domain.AccessSettings{Hosts: []string{"wiki.example.com"}, Ports: []int{80}}}
	if err := r.SyncKBAccessSettingsToCaddy(context.Background(), []*domain.KnowledgeBaseListItem{kb}); !errors.Is(err, domain.ErrSyncCaddyConfigFailed) {
		t.Fatalf("error %v", err)
	}
	if out := logs.String(); !strings.Contains(out, "refused: ") || strings.Contains(out, "MARKOFTHISPROCESS") {
		t.Errorf("log: %s", out)
	}
}

// Caddy's log leaves out the headers that open something: the proxy mark
// and the share link token (a stock Caddy shows it in
// TestIntegrationClientIPChainLogHidesShareSecrets).
func TestCaddyLoggingHidesSecrets(t *testing.T) {
	b, err := json.Marshal(caddyLogging())
	if err != nil {
		t.Fatal(err)
	}
	var l struct {
		Logs map[string]struct {
			Encoder struct {
				Format string                       `json:"format"`
				Fields map[string]map[string]string `json:"fields"`
			} `json:"encoder"`
		} `json:"logs"`
	}
	if err := json.Unmarshal(b, &l); err != nil {
		t.Fatal(err)
	}
	enc := l.Logs["default"].Encoder
	for _, h := range []string{consts.HeaderProxyMark, domain.HeaderShareToken} {
		if enc.Format != "filter" || enc.Fields["request>headers>"+h]["filter"] != "delete" {
			t.Errorf("%s is logged: %s", h, b)
		}
	}
}
