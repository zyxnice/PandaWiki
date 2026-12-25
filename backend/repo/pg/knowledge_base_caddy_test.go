package pg

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/chaitin/panda-wiki/config"
	"github.com/chaitin/panda-wiki/domain"
	"github.com/chaitin/panda-wiki/log"
)

// captureCaddyLoad serves a fake Caddy admin API on a unix socket and returns
// the JSON body POSTed to /load.
func captureCaddyLoad(t *testing.T, cfg *config.Config, baseURL ...string) string {
	t.Helper()
	// short path: unix socket paths are limited to ~104 bytes on macOS
	dir, err := os.MkdirTemp("", "cdy")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	sock := filepath.Join(dir, "s")
	ln, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	bodies := make(chan string, 1)
	srv := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		bodies <- string(b)
	})}
	go func() { _ = srv.Serve(ln) }()
	t.Cleanup(func() { _ = srv.Close() })

	cfg.CaddyAPI = sock
	r := &KnowledgeBaseRepository{config: cfg, logger: &log.Logger{Logger: slog.Default()}}
	kb := &domain.KnowledgeBaseListItem{ID: "kb1"}
	kb.AccessSettings.Hosts = []string{"wiki.example.com"}
	kb.AccessSettings.Ports = []int{80}
	kb.AccessSettings.BaseURL = strings.Join(baseURL, "")
	if err := r.SyncKBAccessSettingsToCaddy(context.Background(), []*domain.KnowledgeBaseListItem{kb}); err != nil {
		t.Fatal(err)
	}
	return <-bodies
}

func TestCaddyConfigDeniesAnydocUploadAndUsesUpstreams(t *testing.T) {
	body := captureCaddyLoad(t, &config.Config{
		Upstreams: config.UpstreamsConfig{API: "127.0.0.1:8000", App: "panda-wiki-app:3010"},
		S3:        config.S3Config{External: true},
	})
	var parsed map[string]any
	if err := json.Unmarshal([]byte(body), &parsed); err != nil {
		t.Fatal(err)
	}
	routes := parsed["apps"].(map[string]any)["http"].(map[string]any)["servers"].(map[string]any)[":80"].(map[string]any)["routes"].([]any)
	sub := routes[0].(map[string]any)["handle"].([]any)[0].(map[string]any)["routes"].([]any)
	first := sub[0].(map[string]any)
	path := first["match"].([]any)[0].(map[string]any)["path"].([]any)[0]
	handler := first["handle"].([]any)[0].(map[string]any)
	if path != InternalOnlyPathAnydocUpload || handler["handler"] != "static_response" || handler["status_code"] != float64(404) {
		t.Fatalf("first route must deny the anydoc callback, got %v", first)
	}
	for _, want := range []string{`"dial":"127.0.0.1:8000"`, `"dial":"panda-wiki-app:3010"`} {
		if !strings.Contains(body, want) {
			t.Errorf("caddy config missing %s", want)
		}
	}
	if strings.Contains(body, "169.254.15.") {
		t.Error("configured upstreams must replace the fixed IPs")
	}
	// the WeCom domain-ownership file is answered by the api, not the app
	apiRoute, _ := json.Marshal(sub[2])
	if !strings.Contains(string(apiRoute), `"/WW_verify_*"`) || !strings.Contains(string(apiRoute), `"dial":"127.0.0.1:8000"`) {
		t.Errorf("WW_verify_* must be proxied to the api, got %s", apiRoute)
	}
}

func TestCaddyConfigLegacyUpstreams(t *testing.T) {
	body := captureCaddyLoad(t, &config.Config{SubnetPrefix: "169.254.15"})
	for _, want := range []string{`"dial":"169.254.15.2:8000"`, `"dial":"169.254.15.112:3010"`, `"dial":"169.254.15.12:9000"`} {
		if !strings.Contains(body, want) {
			t.Errorf("legacy caddy config missing %s", want)
		}
	}
}

// 37: on the front-end domain the knowledge base of a request is the one
// bound to the domain. Every route to the api or the app overwrites
// ("set", not "add") X-KB-ID, so a client-supplied value never arrives.
func TestCaddyConfigOverwritesClientKBID(t *testing.T) {
	body := captureCaddyLoad(t, &config.Config{
		Upstreams: config.UpstreamsConfig{API: "127.0.0.1:8000", App: "panda-wiki-app:3010"},
		S3:        config.S3Config{External: true},
	})
	var parsed map[string]any
	if err := json.Unmarshal([]byte(body), &parsed); err != nil {
		t.Fatal(err)
	}
	routes := parsed["apps"].(map[string]any)["http"].(map[string]any)["servers"].(map[string]any)[":80"].(map[string]any)["routes"].([]any)
	proxied := 0
	// walk follows subroutes (the route of uploaded files has one)
	var walk func(route map[string]any, setKB bool)
	walk = func(route map[string]any, setKB bool) {
		for _, h := range route["handle"].([]any) {
			h := h.(map[string]any)
			if h["handler"] == "headers" {
				if req, ok := h["request"].(map[string]any); ok {
					if set, ok := req["set"].(map[string]any); ok {
						if v, ok := set["X-KB-ID"].([]any); ok && len(v) == 1 && v[0] == "kb1" {
							setKB = true
						}
					}
				}
			}
			if h["handler"] == "subroute" {
				for _, s := range h["routes"].([]any) {
					walk(s.(map[string]any), setKB)
				}
			}
			if h["handler"] != "reverse_proxy" {
				continue
			}
			b, _ := json.Marshal(h["upstreams"])
			if !strings.Contains(string(b), "127.0.0.1:8000") && !strings.Contains(string(b), "panda-wiki-app:3010") {
				continue
			}
			proxied++
			if !setKB {
				m, _ := json.Marshal(route)
				t.Errorf("route to the api / app does not set X-KB-ID: %s", m)
			}
		}
	}
	for _, r := range routes {
		walk(r.(map[string]any), false)
	}
	// chat, other api paths, uploaded files, app with and without the proxy
	// mark; for the host and by default
	if proxied < 10 {
		t.Fatalf("%d routes to the api or the app found, want at least 10", proxied)
	}
}
