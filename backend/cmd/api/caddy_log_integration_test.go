//go:build integration

package main

import (
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/chaitin/panda-wiki/consts"
	"github.com/chaitin/panda-wiki/domain"
)

// TestIntegrationClientIPChainLogHidesShareSecrets: when the front end or
// the api cannot be reached (a restart, a release), stock Caddy logs the
// failed request with its headers. The configuration the api pushes keeps
// the share link token, the share link session and the proxy mark out of
// that log. Needs Docker only:
//
//	PW_IT_CADDY=1 go test -count=1 -tags integration ./cmd/api -run IntegrationClientIPChainLogHidesShareSecrets -v
func TestIntegrationClientIPChainLogHidesShareSecrets(t *testing.T) {
	if os.Getenv("PW_IT_CADDY") == "" && os.Getenv("PW_IT_APP_IMAGE") == "" && os.Getenv("PW_IT_APP_OFFICIAL_IMAGE") == "" {
		t.Skip("PW_IT_CADDY not set (see the comment of this test)")
	}
	const (
		mark    = "MARKOFTHISPROCESS"
		token   = "SHARETOKENOFTHISTEST0123456789ab"
		session = "SESSIONOFTHISTEST.1999999999.signature"
	)
	c := &chain{t: t, prefix: "pw-chain-" + uuid.NewString()[:8], host: chainHost, client: &http.Client{Timeout: 5 * time.Second}}
	t.Cleanup(func() { _, _ = c.tryDocker("rm", "-f", "-v", c.name("pod")) })
	// nothing listens there: every request ends in 502, as while the front
	// end and the api restart
	dir, pushed := pushedConfig(t, mark, "127.0.0.1:9", map[string]string{chainHost: ""})
	file := filepath.Join(dir, "pushed.json")
	if err := os.WriteFile(file, pushed, 0o644); err != nil {
		t.Fatal(err)
	}
	c.docker("create", "--name", c.name("pod"), "-p", "127.0.0.1::80", chainCaddyImage, "caddy", "run", "--config", "/pushed.json")
	c.docker("cp", file, c.name("pod")+":/pushed.json")
	c.docker("start", c.name("pod"))
	c.port = c.hostPort("pod", "80")
	c.eventually("Caddy", 20*time.Second, func() bool {
		r, err := c.client.Get("http://127.0.0.1:" + c.port)
		if err == nil {
			_ = r.Body.Close()
		}
		return err == nil
	})

	own := map[string]string{
		domain.HeaderShareToken: token,
		"Cookie":                domain.ShareLinkCookieName("0197c0de-0000-7000-8000-000000000001") + "=" + session,
		consts.HeaderProxyMark:  "guess",
	}
	for _, uri := range []string{"/share/v1/link/verify", "/share/v1/link/node?id=x", "/share/v1/link/file/x.png", "/node/x"} {
		c.rawGet(uri, own)
	}
	var logs string
	c.eventually("the failures in Caddy's log", 10*time.Second, func() bool {
		logs = c.logs("pod")
		return strings.Count(logs, `"logger":"http.log.error"`) >= 4
	})
	if !strings.Contains(logs, "/share/v1/link/verify") {
		t.Fatalf("the request is not in the log:\n%s", logs)
	}
	for what, secret := range map[string]string{"share link token": token, "share link session": session, "proxy mark": mark} {
		if at := strings.Index(logs, secret); at >= 0 {
			t.Errorf("%s in Caddy's log: ...%s", what, logs[max(0, at-300):at])
		}
	}
}
