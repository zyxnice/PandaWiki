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

// The front end gets the mark, always instead of the client's value; the
// api and the file store never get the header, whoever sent it.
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
		for dial, handlers := range found {
			want := map[string]any{"delete": []any{consts.HeaderProxyMark}}
			if dial == "app:1" && mark != "" {
				want = map[string]any{"set": map[string]any{consts.HeaderProxyMark: []any{mark}}}
			}
			wantJSON, _ := json.Marshal(map[string]any{"request": want})
			for _, h := range handlers {
				if got, _ := json.Marshal(h["headers"]); string(got) != string(wantJSON) {
					t.Errorf("mark %q, %s: headers %s, want %s", mark, dial, got, wantJSON)
				}
			}
		}
		if n := strings.Count(body, "MARKOFTHISPROCESS"); n != len(found["app:1"]) && mark != "" {
			t.Errorf("the mark appears %d times, want only the %d routes to the front end", n, len(found["app:1"]))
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
