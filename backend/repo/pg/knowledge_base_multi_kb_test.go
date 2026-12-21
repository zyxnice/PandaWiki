package pg

import (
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
	"github.com/chaitin/panda-wiki/domain"
	"github.com/chaitin/panda-wiki/log"
)

// With the knowledge-base cap lifted, several knowledge bases share Caddy's
// :80 listener (behind the ALB in deploy/ack) and are told apart by Host.
func TestCaddyConfigRoutesMultipleKnowledgeBasesByHost(t *testing.T) {
	dir, err := os.MkdirTemp("", "cdy") // unix socket paths are short on macOS
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	sock := filepath.Join(dir, "s")
	ln, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	bodies := make(chan []byte, 1)
	srv := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		bodies <- b
	})}
	go func() { _ = srv.Serve(ln) }()
	t.Cleanup(func() { _ = srv.Close() })

	r := &KnowledgeBaseRepository{
		config: &config.Config{CaddyAPI: sock, Upstreams: config.UpstreamsConfig{API: "127.0.0.1:8000", App: "panda-wiki-app:3010"}},
		logger: &log.Logger{Logger: slog.Default()},
	}
	kbs := []*domain.KnowledgeBaseListItem{
		{ID: "kb-a", AccessSettings: domain.AccessSettings{Ports: []int{80}, Hosts: []string{"wiki.example.com"}}},
		{ID: "kb-b", AccessSettings: domain.AccessSettings{Ports: []int{80}, Hosts: []string{"wiki2.example.com"}}},
		{ID: "kb-c", AccessSettings: domain.AccessSettings{Ports: []int{80}, Hosts: []string{"wiki3.example.com"}}},
	}
	if err := r.checkUniquePortHost(kbs); err != nil {
		t.Fatal(err)
	}
	if err := r.SyncKBAccessSettingsToCaddy(context.Background(), kbs); err != nil {
		t.Fatal(err)
	}

	var cfg struct {
		Apps struct {
			HTTP struct {
				Servers map[string]struct {
					Routes []struct {
						Match []struct {
							Host []string `json:"host"`
						} `json:"match"`
						Handle []json.RawMessage `json:"handle"`
					} `json:"routes"`
				} `json:"servers"`
			} `json:"http"`
		} `json:"apps"`
	}
	if err := json.Unmarshal(<-bodies, &cfg); err != nil {
		t.Fatal(err)
	}
	if n := len(cfg.Apps.HTTP.Servers); n != 1 {
		t.Fatalf("want a single :80 server, got %d", n)
	}
	routes := cfg.Apps.HTTP.Servers[":80"].Routes
	if len(routes) != 4 { // one per host + the first knowledge base as catch-all
		t.Fatalf("want 4 routes, got %d", len(routes))
	}

	byHost := map[string]string{}
	var fallback string
	for _, rt := range routes {
		handle := string(rt.Handle[0])
		kbID := ""
		for _, kb := range kbs {
			if strings.Contains(handle, `"X-KB-ID":["`+kb.ID+`"]`) {
				kbID = kb.ID
			}
		}
		if kbID == "" {
			t.Fatalf("route without X-KB-ID: %s", handle)
		}
		if len(rt.Match) == 0 {
			fallback = kbID
			continue
		}
		byHost[rt.Match[0].Host[0]] = kbID
	}
	for _, kb := range kbs {
		if got := byHost[kb.AccessSettings.Hosts[0]]; got != kb.ID {
			t.Errorf("host %s routed to %q, want %q", kb.AccessSettings.Hosts[0], got, kb.ID)
		}
	}
	if fallback != "kb-a" {
		t.Errorf("catch-all route goes to %q, want the first knowledge base", fallback)
	}

	// the same host+port cannot be claimed by two knowledge bases
	dup := append(kbs, &domain.KnowledgeBaseListItem{ID: "kb-d", AccessSettings: domain.AccessSettings{Ports: []int{80}, Hosts: []string{"wiki2.example.com"}}})
	if err := r.checkUniquePortHost(dup); !errors.Is(err, domain.ErrPortHostAlreadyExists) {
		t.Fatalf("duplicate host: got %v", err)
	}
}
