//go:build integration

package pg

import (
	"bytes"
	"context"
	"io"
	"log/slog"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/chaitin/panda-wiki/config"
	"github.com/chaitin/panda-wiki/log"
)

type lockedBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (l *lockedBuffer) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.Write(p)
}

func (l *lockedBuffer) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.String()
}

// StartCaddySync: the sites are in Caddy, with this process's proxy mark,
// when it returns; a Caddy that is away is tried again until it answers,
// one that refuses the configuration is not asked twice.
func TestIntegrationStartCaddySync(t *testing.T) {
	e := newITEnv(t)
	users := NewUserRepository(e.db, e.logger)
	helper, _ := fakeCaddyAdmin(t)
	e.newKB(t, NewKnowledgeBaseRepository(e.db, &config.Config{CaddyAPI: helper}, e.logger, nil), users, "caddy-sync")

	dir, err := os.MkdirTemp("", "cdy") // unix socket paths are short on macOS
	must(t, err)
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	cfg := &config.Config{CaddyAPI: filepath.Join(dir, "s")}
	cfg.HTTP.ProxyMark = "MARKOFTHISPROCESS"
	var logs lockedBuffer
	repo := NewKnowledgeBaseRepository(e.db, cfg, &log.Logger{Logger: slog.New(slog.NewTextHandler(&logs, nil))}, nil)

	var loads atomic.Int32
	var status atomic.Int32
	status.Store(http.StatusOK)
	marked := make(chan bool, 100)
	caddy := func() *http.Server {
		ln, err := net.Listen("unix", cfg.CaddyAPI)
		must(t, err)
		srv := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			b, _ := io.ReadAll(r.Body)
			loads.Add(1)
			w.WriteHeader(int(status.Load()))
			marked <- strings.Contains(string(b), cfg.HTTP.ProxyMark)
		})}
		go func() { _ = srv.Serve(ln) }()
		return srv
	}
	ctx, cancel := context.WithCancel(e.ctx)
	defer cancel()
	const retry = 50 * time.Millisecond

	// away at first: the call returns, the push follows when Caddy is back
	repo.StartCaddySync(ctx, retry)
	if !strings.Contains(logs.String(), "failed to sync kb access settings to caddy") {
		t.Errorf("no error logged: %s", logs.String())
	}
	srv := caddy()
	select {
	case ok := <-marked:
		if !ok {
			t.Error("pushed without the mark")
		}
	case <-time.After(10 * time.Second):
		t.Fatal("not pushed after Caddy came back")
	}
	time.Sleep(6 * retry)
	if n := loads.Load(); n != 1 {
		t.Errorf("%d pushes, want one", n)
	}

	// there: done when the call returns, and only once
	loads.Store(0)
	repo.StartCaddySync(ctx, retry)
	if n := loads.Load(); n != 1 || !<-marked {
		t.Errorf("%d pushes when the call returned", n)
	}
	time.Sleep(6 * retry)
	if n := loads.Load(); n != 1 {
		t.Errorf("%d pushes, want one", n)
	}

	// refused: sending the same again would not help
	loads.Store(0)
	status.Store(http.StatusBadRequest)
	repo.StartCaddySync(ctx, retry)
	time.Sleep(6 * retry)
	if n := loads.Load(); n != 1 {
		t.Errorf("%d pushes of a refused configuration, want one", n)
	}

	// stops with its context
	_ = srv.Close()
	loads.Store(0)
	repo.StartCaddySync(ctx, retry)
	cancel()
	time.Sleep(2 * retry)
	status.Store(http.StatusOK)
	srv = caddy()
	t.Cleanup(func() { _ = srv.Close() })
	time.Sleep(6 * retry)
	if n := loads.Load(); n != 0 {
		t.Errorf("%d pushes after the context ended", n)
	}
}
