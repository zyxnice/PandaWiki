//go:build integration

package main

import (
	"bufio"
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"io"
	"log/slog"
	"math/big"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/nats-io/nats.go"

	"github.com/chaitin/panda-wiki/config"
	"github.com/chaitin/panda-wiki/consts"
	"github.com/chaitin/panda-wiki/domain"
	"github.com/chaitin/panda-wiki/log"
	repo "github.com/chaitin/panda-wiki/repo/pg"
	"github.com/chaitin/panda-wiki/store/pg"
)

// The client address over the real chain of deploy/ack, in containers:
//
//	test process ("ALB") -> Caddy (shares the api's network, like the pod)
//	  -> front end (its own address) -> api
//
// plus an "intruder" container, another pod of the cluster. The images are
// the ones of the deployment: stock Caddy 2.10, the front end as built by
// web/app/Dockerfile, and the api binary built from this tree.
//
//	cd web/app && pnpm build && docker build -t panda-wiki-app:chain .
//	cd backend && PW_IT_APP_IMAGE=panda-wiki-app:chain \
//	  go test -count=1 -tags integration ./cmd/api -run IntegrationClientIPChain -v
//
// PW_IT_APP_OFFICIAL_IMAGE=<the official image in deploy/ack/kustomization.yaml>
// adds the tests of what that front end sends out of the cluster. Its Sentry
// hosts lead to a container of the test and no other name outside resolves;
// startChain checks that before it starts the front end.
//
// Everything it creates is named pw-chain-<random>-* and removed at the end.
const (
	chainCaddyImage = "caddy:2.10-alpine" // deploy/ack/kustomization.yaml
	chainHost       = "wiki.example.com"
	chainVisitor    = "203.0.113.9"
	chainWarning    = "its client address is private"
	vendorSentry    = "sentry.baizhi.cloud" // where the official front end reports errors
)

type chain struct {
	t      *testing.T
	prefix string
	alb    string // address of the test process as the containers see it
	port   string // published port 80 of the "pod" (Caddy)
	host   string // the site rawGet asks for
	kb     *domain.KnowledgeBase
	base   string // base path of the site
	admin  string // the administrator's password
	db     *pg.DB
	client *http.Client
	seen   bytes.Buffer // every response a browser received
}

func (c *chain) name(s string) string { return c.prefix + "-" + s }

func (c *chain) tryDocker(args ...string) (string, error) {
	out, err := exec.Command("docker", args...).CombinedOutput()
	return strings.TrimSpace(string(out)), err
}

func (c *chain) docker(args ...string) string {
	c.t.Helper()
	out, err := c.tryDocker(args...)
	if err != nil {
		c.t.Fatalf("docker %s: %v\n%s", strings.Join(args, " "), err, out)
	}
	return out
}

func (c *chain) ip(container string) string {
	c.t.Helper()
	return c.docker("inspect", "-f", "{{range .NetworkSettings.Networks}}{{.IPAddress}}{{end}}", c.name(container))
}

func (c *chain) hostPort(container, port string) string {
	c.t.Helper()
	first, _, _ := strings.Cut(c.docker("port", c.name(container), port), "\n")
	_, p, err := net.SplitHostPort(first)
	if err != nil {
		c.t.Fatal(err)
	}
	return p
}

func (c *chain) eventually(what string, limit time.Duration, ok func() bool) {
	c.t.Helper()
	for end := time.Now().Add(limit); !ok(); time.Sleep(200 * time.Millisecond) {
		if time.Now().After(end) {
			logs := ""
			for _, s := range []string{"api", "caddy", "app"} {
				out, _ := c.tryDocker("logs", "--tail", "15", c.name(s))
				logs += "\n--- " + s + "\n" + out
			}
			c.t.Fatalf("timed out: %s%s", what, logs)
		}
	}
}

func buildLinux(t *testing.T, arch, pkg string) string {
	t.Helper()
	out := filepath.Join(t.TempDir(), "bin")
	cmd := exec.Command("go", "build", "-o", out, pkg)
	cmd.Dir = filepath.Join("..", "..")
	cmd.Env = append(os.Environ(), "CGO_ENABLED=0", "GOOS=linux", "GOARCH="+arch)
	if b, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("build %s: %v\n%s", pkg, err, b)
	}
	return out
}

// startChain starts the chain with the front end of appImage and the api
// settings apiEnv ("KEY=value"). reachable are the names of hosts outside
// the cluster that the front end reaches: they lead to the container
// "outside", which logs every request with its headers and body.
func startChain(t *testing.T, appImage string, apiEnv []string, reachable ...string) *chain {
	t.Helper()
	c := &chain{t: t, prefix: "pw-chain-" + uuid.NewString()[:8], host: chainHost, admin: uuid.NewString(), client: &http.Client{
		Timeout:       30 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}}
	t.Cleanup(func() {
		for _, s := range []string{"intruder", "outside", "consumer", "app", "api", "caddy", "pod", "pg", "redis", "nats"} {
			_, _ = c.tryDocker("rm", "-f", "-v", c.name(s))
		}
		_, _ = c.tryDocker("volume", "rm", c.name("run"), c.name("config"))
		_, _ = c.tryDocker("network", "rm", c.prefix)
	})
	arch := c.docker("version", "-f", "{{.Server.Arch}}")
	apiBin, consumerBin := buildLinux(t, arch, "./cmd/api"), buildLinux(t, arch, "./cmd/consumer")
	migrations, err := filepath.Abs(filepath.Join("..", "..", "store", "pg", "migration"))
	if err != nil {
		t.Fatal(err)
	}

	net := []string{"--network", c.prefix}
	run := func(name string, args ...string) {
		t.Helper()
		c.docker(append([]string{"run", "-d", "--name", c.name(name)}, args...)...)
	}
	c.docker("network", "create", c.prefix)
	c.alb = c.docker("network", "inspect", "-f", "{{(index .IPAM.Config 0).Gateway}}", c.prefix)
	run("pg", append(net, "-p", "127.0.0.1::5432", "-e", "POSTGRES_USER=pw", "-e", "POSTGRES_PASSWORD=pw", "-e", "POSTGRES_DB=pw", "postgres:16-alpine")...)
	run("redis", append(net, "redis:6.2", "redis-server", "--requirepass", "pw")...)
	run("nats", append(net, "-p", "127.0.0.1::4222", "nats:2.11-alpine", "-js")...)
	// the pod: Caddy and the api share this container's network
	run("pod", append(net, "-p", "127.0.0.1::80", "-p", "127.0.0.1::8000", chainCaddyImage, "sleep", "3600")...)
	run("intruder", append(net, chainCaddyImage, "sleep", "3600")...)
	c.port = c.hostPort("pod", "80")
	pod := []string{"--network", "container:" + c.name("pod")}

	// one site without login; its trusted proxy is the ALB, as README 6 says
	c.eventually("PostgreSQL", time.Minute, func() bool {
		_, err := c.tryDocker("exec", c.name("pg"), "pg_isready", "-h", "127.0.0.1", "-U", "pw")
		return err == nil
	})
	t.Chdir(filepath.Dir(migrations))
	c.db, err = pg.NewDB(&config.Config{PG: config.PGConfig{DSN: "host=127.0.0.1 port=" + c.hostPort("pg", "5432") + " user=pw password=pw dbname=pw sslmode=disable"}})
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	kb := &domain.KnowledgeBase{ID: uuid.NewString(), Name: "chain", CreatedAt: now, UpdatedAt: now, AccessSettings: domain.AccessSettings{
		Hosts: []string{chainHost}, Ports: []int{80}, TrustedProxies: []string{c.alb + "/32"},
	}}
	if err := c.db.Create(kb).Error; err != nil {
		t.Fatal(err)
	}
	c.kb = kb
	if err := c.db.Create(&domain.App{ID: uuid.NewString(), KBID: kb.ID, Name: "chain", Type: domain.AppTypeWeb, CreatedAt: now, UpdatedAt: now}).Error; err != nil {
		t.Fatal(err)
	}

	// the consumer does not start without the stream of the retrieval service
	c.eventually("NATS", 20*time.Second, func() bool {
		nc, err := nats.Connect("nats://127.0.0.1:" + c.hostPort("nats", "4222"))
		if err != nil {
			return false
		}
		defer nc.Close()
		js, err := nc.JetStream()
		if err != nil {
			return false
		}
		_, err = js.AddStream(&nats.StreamConfig{Name: "raglite", Subjects: []string{"raglite.events.>"}})
		return err == nil
	})

	// Caddy as in deploy/ack/api.yaml
	run("caddy", append(pod, "-v", c.name("run")+":/var/run/caddy", "-v", c.name("config")+":/config",
		"-e", "CADDY_ADMIN=unix//var/run/caddy/caddy-admin.sock",
		chainCaddyImage, "caddy", "run", "--resume", "--config", "/etc/caddy/Caddyfile", "--adapter", "caddyfile")...)
	backend := []string{"-v", c.name("run") + ":/app/run", "-w", "/app",
		"-e", "PG_DSN=host=" + c.name("pg") + " user=pw password=pw dbname=pw sslmode=disable",
		"-e", "REDIS_ADDR=" + c.name("redis") + ":6379", "-e", "REDIS_PASSWORD=pw",
		"-e", "MQ_NATS_SERVER=nats://" + c.name("nats") + ":4222",
		"-e", "S3_EXTERNAL=true", "-e", "S3_ENDPOINT=127.0.0.1:1", "-e", "S3_BUCKET=chain", "-e", "S3_SECRET_KEY=x",
		"-e", "JWT_SECRET=chain", "-e", "ADMIN_PASSWORD=" + c.admin,
		"-e", "SENTRY_ENABLED=false", "-e", "TELEMETRY_ENABLED=false",
		"-e", "UPSTREAM_API=127.0.0.1:8000", "-e", "UPSTREAM_APP=" + c.name("app") + ":3010",
		"-e", "TRUSTED_PROXY_CIDRS=" + c.alb,
	}
	for _, e := range apiEnv {
		backend = append(backend, "-e", e)
	}
	create := func(name, bin string, network []string) {
		t.Helper()
		args := append([]string{"create", "--name", c.name(name)}, network...)
		c.docker(append(append(args, backend...), chainCaddyImage, "/bin/"+name)...)
		c.docker("cp", bin, c.name(name)+":/bin/"+name)
		c.docker("cp", migrations, c.name(name)+":/app/migration")
	}
	c.eventually("Caddy's admin socket", 20*time.Second, func() bool {
		_, err := c.tryDocker("exec", c.name("caddy"), "test", "-S", "/var/run/caddy/caddy-admin.sock")
		return err == nil
	})
	create("api", apiBin, pod)
	create("consumer", consumerBin, net) // started by the test, with Caddy's socket within reach
	c.docker("start", c.name("api"))
	// the names of the containers resolve, no name outside does
	appNet := append(slices.Clone(net), "--dns", "127.0.0.1")
	cert, key := selfSigned(t, reachable)
	if len(reachable) > 0 {
		run("outside", append(net, "--user", "0", "-e", "CERT="+cert, "-e", "KEY="+key, appImage, "node", "-e", outsideServer)...)
		c.eventually("the host outside the cluster", 20*time.Second, func() bool { return strings.Contains(c.logs("outside"), "listening") })
	}
	if !slices.Contains(reachable, vendorSentry) {
		appNet = append(appNet, "--add-host", vendorSentry+":127.0.0.1") // hostAliases in deploy/ack/app.yaml
	}
	for _, host := range reachable {
		appNet = append(appNet, "--add-host", host+":"+c.ip("outside"))
	}
	// checked before the front end runs: it must not reach the real hosts
	for _, host := range []string{vendorSentry, "o1.ingest.sentry.io", "o1.ingest.us.sentry.io", "o2.ingest.sentry.io", "example.com"} {
		out := c.docker(slices.Concat([]string{"run", "--rm"}, appNet, []string{appImage, "node", "-e", "require('dns').lookup('" + host + "', (err, a) => console.log(err ? 'none' : a))"})...)
		if out != "none" && out != "127.0.0.1" && (!slices.Contains(reachable, host) || out != c.ip("outside")) {
			t.Fatalf("the front end would reach the real %s (%s)", host, out)
		}
	}
	c.docker(slices.Concat([]string{"create", "--name", c.name("app"), "-e", "TARGET=http://" + c.name("pod") + ":8000", "-e", "NODE_EXTRA_CA_CERTS=/ca.pem"}, appNet, []string{appImage})...)
	ca := filepath.Join(t.TempDir(), "ca.pem")
	if err := os.WriteFile(ca, []byte(cert), 0o644); err != nil {
		t.Fatal(err)
	}
	c.docker("cp", ca, c.name("app")+":/ca.pem")
	c.docker("start", c.name("app"))
	c.eventually("the site", time.Minute, c.up)
	return c
}

// outsideServer is a host outside the cluster: it logs one JSON line for
// every request.
const outsideServer = `require('https').createServer({cert: process.env.CERT, key: process.env.KEY}, (req, res) => {
  const chunks = [];
  req.on('data', d => chunks.push(d));
  req.on('end', () => {
    let body = Buffer.concat(chunks);
    try { body = require('zlib').unzipSync(body); } catch {}
    console.log(JSON.stringify({host: req.headers.host, url: req.url, headers: req.headers, body: body.toString()}));
    res.end('{}');
  });
}).listen(443, () => console.log('listening'));`

func selfSigned(t *testing.T, hosts []string) (cert, key string) {
	t.Helper()
	k, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	tmpl := &x509.Certificate{SerialNumber: big.NewInt(1), DNSNames: hosts, IsCA: true, BasicConstraintsValid: true,
		NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(24 * time.Hour)}
	c, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &k.PublicKey, k)
	if err != nil {
		t.Fatal(err)
	}
	kb, err := x509.MarshalPKCS8PrivateKey(k)
	if err != nil {
		t.Fatal(err)
	}
	return string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: c})), string(pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: kb}))
}

// up reports whether a request passes the whole chain.
func (c *chain) up() bool {
	r, err := c.request(http.MethodGet, "/share/v1/app/web/info", chainVisitor, nil)
	if err != nil {
		return false
	}
	defer r.Body.Close()
	_, _ = io.Copy(io.Discard, r.Body)
	return r.StatusCode == http.StatusOK
}

// request is what the ALB sends to Caddy: the visitor's own headers, with
// the visitor's address appended to X-Forwarded-For.
func (c *chain) request(method, uri, visitor string, own map[string]string) (*http.Response, error) {
	req, err := http.NewRequest(method, "http://127.0.0.1:"+c.port+uri, nil)
	if err != nil {
		return nil, err
	}
	req.Host = chainHost
	for k, v := range own {
		req.Header.Set(k, v)
	}
	xff := visitor
	if v := own["X-Forwarded-For"]; v != "" {
		xff = v + ", " + visitor
	}
	req.Header.Set("X-Forwarded-For", xff)
	return c.client.Do(req)
}

// browse sends a visitor's request and records everything that came back.
func (c *chain) browse(uri, visitor string, own map[string]string) int {
	c.t.Helper()
	r, err := c.request(http.MethodGet, uri, visitor, own)
	if err != nil {
		c.t.Fatalf("GET %s: %v", uri, err)
	}
	defer r.Body.Close()
	fmt.Fprintf(&c.seen, "\n=== GET %s: %s\n", uri, r.Status)
	_ = r.Header.Write(&c.seen)
	_, _ = io.Copy(&c.seen, r.Body)
	return r.StatusCode
}

// intrude sends a request from another pod straight to target.
func (c *chain) intrude(target, uri string, headers ...string) {
	c.t.Helper()
	args := []string{"exec", c.name("intruder"), "wget", "-q", "-T", "10", "-O", "-",
		"--header", "Host: " + chainHost, "--header", "X-KB-ID: " + c.kb.ID}
	for _, h := range headers {
		args = append(args, "--header", h)
	}
	if out, err := c.tryDocker(append(args, "http://"+c.name(target)+uri)...); err != nil && !strings.Contains(out, "server returned error") {
		c.t.Fatalf("request from the intruder: %v\n%s", err, out)
	}
}

func (c *chain) logs(container string) string {
	c.t.Helper()
	return c.docker("logs", c.name(container))
}

// logged returns c.RealIP() of the request marked with probe, from the
// api's request log.
func (c *chain) logged(probe string) (ip string) {
	c.t.Helper()
	re := regexp.MustCompile(`msg=REQUEST\S* remote_ip=(\S+) .*` + probe)
	c.eventually("request log of "+probe, 10*time.Second, func() bool {
		m := re.FindStringSubmatch(c.logs("api"))
		if m != nil {
			ip = strings.Trim(m[1], `"`)
		}
		return m != nil
	})
	return ip
}

// share is the address the api sees for a browser request to /share/*.
func (c *chain) share(visitor string, own map[string]string) string {
	c.t.Helper()
	probe := uuid.NewString()
	c.browse(c.base+"/share/v1/app/web/info?probe="+probe, visitor, own)
	return c.logged(probe)
}

// page is the address stored for a page view, which the front end reports
// itself.
func (c *chain) page(visitor string, own map[string]string) (ip string) {
	c.t.Helper()
	session := uuid.NewString()
	headers := map[string]string{"Cookie": "x-pw-session-id=" + session}
	for k, v := range own {
		headers[k] = v
	}
	c.browse(c.base+"/welcome", visitor, headers)
	c.eventually("page view of "+session, 10*time.Second, func() bool {
		var rows []domain.StatPage
		if err := c.db.Where("session_id = ?", session).Find(&rows).Error; err != nil {
			c.t.Fatal(err)
		}
		if len(rows) > 0 {
			ip = rows[0].IP
		}
		return len(rows) > 0
	})
	return ip
}

// setBase moves the site below a base path, as an administrator does: the
// api stores it and configures Caddy.
func (c *chain) setBase(path string) {
	c.t.Helper()
	c.base, c.kb.AccessSettings.BaseURL = path, "https://"+chainHost+path
	call := func(method, uri, token string, body any) (data json.RawMessage) {
		c.t.Helper()
		b, err := json.Marshal(body)
		if err != nil {
			c.t.Fatal(err)
		}
		req, err := http.NewRequest(method, "http://127.0.0.1:"+c.hostPort("pod", "8000")+uri, bytes.NewReader(b))
		if err != nil {
			c.t.Fatal(err)
		}
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Authorization", "Bearer "+token)
		r, err := c.client.Do(req)
		if err != nil {
			c.t.Fatal(err)
		}
		defer r.Body.Close()
		var resp struct {
			Success bool
			Message string
			Data    json.RawMessage
		}
		if err := json.NewDecoder(r.Body).Decode(&resp); err != nil || !resp.Success {
			c.t.Fatalf("%s %s: %s %s (%v)", method, uri, r.Status, resp.Message, err)
		}
		return resp.Data
	}
	var login struct{ Token string }
	if err := json.Unmarshal(call(http.MethodPost, "/api/v1/user/login", "", map[string]string{"account": "admin", "password": c.admin}), &login); err != nil {
		c.t.Fatal(err)
	}
	call(http.MethodPut, "/api/v1/knowledge_base/detail", login.Token, domain.UpdateKnowledgeBaseReq{ID: c.kb.ID, AccessSettings: &c.kb.AccessSettings})
}

// mark reads the current proxy mark from the configuration Caddy saved.
func (c *chain) mark() string {
	c.t.Helper()
	saved := c.docker("exec", c.name("caddy"), "cat", "/config/caddy/autosave.json")
	for _, m := range regexp.MustCompile(`"(?i:`+consts.HeaderProxyMark+`)":\["([^"]+)"\]`).FindAllStringSubmatch(saved, -1) {
		if m[1] != consts.ProxyMarkFrontEndOnly {
			return m[1]
		}
	}
	return ""
}

func (c *chain) want(what, got, want string) {
	c.t.Helper()
	if got != want {
		c.t.Errorf("%s: the api sees %s, want %s", what, got, want)
	}
}

// Which requests to the front end a real Caddy marks: only those whose path
// is one of proxyMarkPaths both as the visitor sent it (which is what the
// front end goes by) and decoded, with nothing in it that Caddy and Next.js
// could take differently, and still a page without the base path of the site.
// One container and no front end, so this can try many.
func TestIntegrationClientIPChainMarkedPaths(t *testing.T) {
	if os.Getenv("PW_IT_APP_IMAGE") == "" && os.Getenv("PW_IT_APP_OFFICIAL_IMAGE") == "" {
		t.Skip("PW_IT_APP_IMAGE not set (see the comment in this file)")
	}
	const mark = "MARKOFTHISPROCESS"
	c := &chain{t: t, prefix: "pw-chain-" + uuid.NewString()[:8], client: &http.Client{Timeout: 5 * time.Second}}
	t.Cleanup(func() { _, _ = c.tryDocker("rm", "-f", "-v", c.name("pod")) })
	const chinese = "/%E6%96%87%E6%A1%A3"
	sites := map[string]string{chainHost: ""} // host: base_url
	belowBase := map[string][]string{}        // host: base path, in every way that visitors may send it
	for i, base := range [][]string{
		{"/docs"}, {"/v1.0"}, {"/chat"}, {"/node"}, {"/share"}, {"/docs/chat"}, {"/docs/node"}, {"/docs/share"}, {"/auth"}, {"/monitoring"}, {"/chat/monitoring"}, {chinese, "/文档"}, {chinese + "/chat", "/文档/chat"},
	} {
		host := fmt.Sprintf("kb%d.example.com", i)
		sites[host], belowBase[host] = "https://"+host+base[0], base
	}
	sites["trailing.example.com"], belowBase["trailing.example.com"] = " https://trailing.example.com/chat/ ", []string{"/chat"}
	sites["unencoded.example.com"], belowBase["unencoded.example.com"] = "https://unencoded.example.com/文档/node", []string{chinese + "/node"}
	sites["other.example.com"], belowBase["other.example.com"] = "https://other.example.com/a b", []string{"/a%20b"}
	sites["dots.example.com"] = "https://dots.example.com/x/../docs"
	sites["special.example.com"] = "https://special.example.com/a.*[1]"
	sites["path-only.example.com"], belowBase["path-only.example.com"] = "/chat", []string{"/chat"}
	// nothing that Caddy may refuse, and all other sites with it
	odd := []string{`https://a.example/{http.request.host}/"'\chat`, "/{http.request.host}", "https://a.example:x/chat", "a.example:8080/chat", "chat?x", "https://a.example/%zz"}
	for i, baseURL := range odd {
		sites[fmt.Sprintf("odd%d.example.com", i)] = baseURL
	}
	c.docker("create", "--name", c.name("pod"), "-p", "127.0.0.1::80", chainCaddyImage, "caddy", "run", "--config", "/pushed.json")
	c.docker("cp", echoConfig(t, mark, sites), c.name("pod")+":/pushed.json")
	c.docker("start", c.name("pod"))
	c.port = c.hostPort("pod", "80")
	c.eventually("Caddy", 20*time.Second, func() bool {
		r, err := c.client.Get("http://127.0.0.1:" + c.port)
		if err == nil {
			_ = r.Body.Close()
		}
		return err == nil
	})
	check := func(host, want string, paths ...string) {
		t.Helper()
		c.host = host
		for _, path := range paths {
			if got := c.rawGet(path, map[string]string{consts.HeaderProxyMark: "guess"}); got != want {
				t.Errorf("%s (base_url %q), GET %s: the front end gets %q, want %q", host, sites[host], path, got, want)
			}
		}
	}

	pages := []string{
		"/share/v1/app/web/info", "/share/pro/v1/document/feedback", "/welcome", "/welcome/", "/node", "/node/", "/node/0197c0de", "/chat", "/chat/0197c0de", "/auth/login",
		"/node" + chinese, "/node/文档", "/node/a%20b", "/node/100%25", "/node/a..b", "/node/.a", "/node/a.", "/node/...", "/node/a.b/c",
	}
	marked := slices.Clone(pages)
	for _, path := range pages {
		// the query is not part of the path
		marked = append(marked, path+"?redirect=%2Fnode%2F1", path+`?u=https://a.example//b/../c%2e%2e%5c\..&x={y}`)
	}
	plain := append(monitoringSpellings("build"), "/", "/docs", "/docs/node/1", "/docs/share/v1/app/web/info", chinese, "/docs/home", "/welcomes", "/a/b/node", "/share", "/%73hare/v1/app/web/info",
		"/monitoring?/node/1", "/node/{a%2Fb/../../monitoring?x=}", "http://"+chainHost+"/monitoring",
		"/node/a%2Fb", "/node/a%2fb", "/node/a%5Cb", "/node/a%5cb", `/node/a\b`, "/node/a%2Eb", "/node/a%2eb",
		"/node//a", "//node/a", "/node/a//", "/node/./a", "/node/../node", "/node/a/..", "/node/a/.", "/docs/../node/a", "/share/v1/../v1/app/web/info",
	)
	// The front end may already know another base path than Caddy, or still
	// the old one, while an administrator changes it.
	for _, page := range []string{"/node", "/chat", "/share", "/docs/node", "/docs/chat", "/docs/share"} {
		for _, name := range monitoringNames {
			plain = append(plain, page+name)
		}
	}
	check(chainHost, mark, marked...)
	check(chainHost, consts.ProxyMarkFrontEndOnly, plain...)
	check(chainHost, "", "/share/v1/chat/completions", "/sitemap.xml", "/mcp") // routes to the api itself
	check(chainHost, consts.ProxyMarkFrontEndOnly, "/docs/mcp", "/mcp/x")
	apiPath := func(host, path string) string {
		t.Helper()
		req, err := http.NewRequest("POST", "http://127.0.0.1:"+c.port+path, nil)
		if err != nil {
			t.Fatal(err)
		}
		req.Host = host
		r, err := c.client.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		_ = r.Body.Close()
		return r.Header.Get("X-Echo")
	}

	// characters that mean more to a matcher mean only themselves
	check("special.example.com", "", "/a.*[1]/mcp", "/mcp")
	check("special.example.com", consts.ProxyMarkFrontEndOnly, "/abc1/mcp", "/a.*[1]/mcp/x")

	// the address shown is https://dots.example.com/docs/mcp
	check("dots.example.com", "", "/docs/mcp", "/mcp")
	check("dots.example.com", consts.ProxyMarkFrontEndOnly, "/docs/mcp/x", "/docs/node")
	if got := apiPath("dots.example.com", "/docs/mcp"); got != "dots.example.com /mcp" {
		t.Errorf("the api gets %q", got)
	}

	// The front end takes the base path off first: what is left counts.
	for host, bases := range belowBase {
		for _, base := range bases {
			for _, page := range pages {
				check(host, mark, base+page)
			}
			// the readers' MCP service, with and without the base path
			check(host, "", base+"/mcp", "/mcp")
			for _, path := range []string{base + "/mcp?x=1", "/mcp?x=1"} {
				if got := apiPath(host, path); got != host+" /mcp?x=1" {
					t.Errorf("%s, POST %s: the api gets %q", host, path, got)
				}
			}
			check(host, consts.ProxyMarkFrontEndOnly, base+"/mcp/x", base+"/xmcp")
			check(host, consts.ProxyMarkFrontEndOnly, base, base+"/", base+"/0197c0de", base+"/v1/app/web/info", base+"/login", base+"/_next/data/build/node/1.json")
			for _, name := range slices.Concat(monitoringNames, monitoringSpellings("build")) {
				check(host, consts.ProxyMarkFrontEndOnly, base+name)
			}
		}
		check(host, consts.ProxyMarkFrontEndOnly, monitoringSpellings("build")...)
		// the site also answers without its base path, e.g. WeCom's callback
		for _, page := range pages {
			if !strings.HasPrefix(page+"/", bases[0]+"/") {
				check(host, mark, page)
			}
		}
	}
	for i := range odd {
		check(fmt.Sprintf("odd%d.example.com", i), mark, "/share/v1/app/web/info", "/node/0197c0de")
	}
}

// echoConfig is a file with the configuration that the api would push for
// sites (host: base_url), where every upstream answers with the proxy mark
// it received, and says for which site and path it was in X-Echo.
func echoConfig(t *testing.T, mark string, sites map[string]string) string {
	t.Helper()
	const echo = "127.0.0.1:9000"
	dir, pushed := pushedConfig(t, mark, echo, sites)
	var caddy struct {
		Apps struct {
			HTTP struct {
				Servers map[string]any `json:"servers"`
			} `json:"http"`
		} `json:"apps"`
	}
	if err := json.Unmarshal(pushed, &caddy); err != nil {
		t.Fatal(err)
	}
	caddy.Apps.HTTP.Servers["echo"] = map[string]any{"listen": []string{echo}, "routes": []any{map[string]any{"handle": []any{
		map[string]any{"handler": "static_response", "body": "{http.request.header." + consts.HeaderProxyMark + "}",
			"headers": map[string][]string{"X-Echo": {"{http.request.header.X-KB-ID} {http.request.uri}"}}},
	}}}}
	b, err := json.Marshal(caddy)
	if err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(dir, "pushed.json")
	if err := os.WriteFile(file, b, 0o644); err != nil {
		t.Fatal(err)
	}
	return file
}

// pushedConfig is the configuration that the api would push for sites
// (host: base_url) with every upstream at upstream, and a directory for
// files of the test.
func pushedConfig(t *testing.T, mark, upstream string, sites map[string]string) (dir string, pushed []byte) {
	t.Helper()
	dir, err := os.MkdirTemp("", "cdy") // unix socket paths are short on macOS
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	cfg := &config.Config{CaddyAPI: filepath.Join(dir, "s"), Upstreams: config.UpstreamsConfig{API: upstream, App: upstream, StaticFile: upstream}}
	cfg.HTTP.ProxyMark = mark
	ln, err := net.Listen("unix", cfg.CaddyAPI)
	if err != nil {
		t.Fatal(err)
	}
	got := make(chan []byte, 1)
	srv := &http.Server{Handler: http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		got <- b
	})}
	go func() { _ = srv.Serve(ln) }()
	t.Cleanup(func() { _ = srv.Close() })
	var kbs []*domain.KnowledgeBaseListItem
	for host, baseURL := range sites {
		kbs = append(kbs, &domain.KnowledgeBaseListItem{ID: host, AccessSettings: domain.AccessSettings{Hosts: []string{host}, Ports: []int{80}, BaseURL: baseURL}})
	}
	r := repo.NewKnowledgeBaseRepository(nil, cfg, &log.Logger{Logger: slog.Default()}, nil)
	if err := r.SyncKBAccessSettingsToCaddy(context.Background(), kbs); err != nil {
		t.Fatal(err)
	}
	return dir, <-got
}

// monitoringNames are the plain ones of monitoringSpellings, without anything
// ambiguous.
var monitoringNames = []string{"/monitoring", "/Monitoring", "/monitoring/", "/monitoring.rsc", "/monitoring.json", "/monitoring.segments/_tree.segment.rsc", "/monitoring.segments/node/x.segment.rsc"}

// monitoringSpellings are paths that Next.js takes for /monitoring, which the
// official front end passes on to a Sentry host. Many of them look like a
// page or a /share request once they are decoded, as Caddy matches them:
// an encoded slash is a separator there, so ".." goes up less far.
func monitoringSpellings(build string) []string {
	paths := []string{
		"/monitoring", "/monitoring/", "/Monitoring", "/monitoring.rsc", "/monitoring.segments/node/x.segment.rsc", "/monitoring.segments/share/x.segment.rsc", "//monitoring", "/%6donitoring", "/share/../monitoring", "/node/%2e%2e/monitoring",
		"/node/.%2e/monitoring", "/node/%2e%2e%2fmonitoring", "/node/..%5cmonitoring", "/node//../monitoring",
		"/_next/data/" + build + "/monitoring.json", "/panda-wiki-app-assets/_next/data/" + build + "/monitoring.json",
	}
	for _, page := range []string{"/node", "/chat", "/share/v1", "/docs/node", "/docs/chat", "/docs/share/v1", "/%E6%96%87%E6%A1%A3/node"} {
		depth := strings.Count(page, "/")
		for _, slash := range []string{"%2F", "%2f"} {
			for _, up := range []string{"/..", "/%2e%2e", "/.%2E", "/%2e."} {
				for _, target := range []string{"/monitoring", "/_next/data/" + build + "/monitoring.json"} {
					paths = append(paths, page+"/a"+strings.Repeat(slash+"a", depth)+strings.Repeat(up, depth+1)+target)
				}
			}
		}
		paths = append(paths, page+`/a%2Fa\..\..\monitoring`, page+"/a%5Ca/../../monitoring", page+"/a%2F/../../monitoring", page+"//a%2Fa/../../monitoring")
	}
	return paths
}

func TestIntegrationClientIPChain(t *testing.T) {
	image := os.Getenv("PW_IT_APP_IMAGE")
	if image == "" {
		t.Skip("PW_IT_APP_IMAGE not set (see the comment in this file)")
	}
	c := startChain(t, image, []string{"PROXY_MARK_ENABLED=true"})
	intruder, app := c.ip("intruder"), c.ip("app")
	const forged = "198.51.100.66"

	// 1. visitors
	c.want("/share request", c.share(chainVisitor, nil), chainVisitor)
	c.want("page view", c.page(chainVisitor, nil), chainVisitor)
	c.want("another visitor", c.share("198.51.100.20", nil), "198.51.100.20")
	c.want("IPv6 /share request", c.share("2001:db8::7", nil), "2001:db8::7")
	c.want("IPv6 page view", c.page("2001:db8::7", nil), "2001:db8::7")
	probe := uuid.NewString()
	c.browse("/sitemap.xml?probe="+probe, chainVisitor, map[string]string{"X-Forwarded-For": forged, consts.HeaderProxyMark: "guess"})
	c.want("route from Caddy straight to the api", c.logged(probe), chainVisitor)
	for name, own := range map[string]map[string]string{
		"forged address":         {"X-Forwarded-For": forged, "X-Real-Ip": forged},
		"forged address and own": {"X-Forwarded-For": forged, consts.HeaderProxyMark: "guess"},
		// hop-by-hop removal must not take the mark away
		"mark named in Connection": {"X-Forwarded-For": forged, "Connection": consts.HeaderProxyMark},
	} {
		c.want("/share, "+name, c.share(chainVisitor, own), chainVisitor)
		c.want("page view, "+name, c.page(chainVisitor, own), chainVisitor)
	}
	c.repeatedWrites()
	c.basePaths()
	c.otherSpellings()
	c.attachments()
	if out := c.logs("api"); strings.Contains(out, chainWarning) {
		t.Errorf("warning logged for a correct setup:\n%s", out)
	}
	if t.Failed() {
		return // the rest builds on this
	}

	// 2. other pods cannot claim to be anyone
	first := c.mark()
	if len(first) < 20 {
		t.Fatalf("no usable proxy mark in Caddy's configuration: %d characters", len(first))
	}
	direct := func(target string, headers ...string) string {
		t.Helper()
		probe := uuid.NewString()
		c.intrude(target, "/share/v1/app/web/info?probe="+probe, append(headers, "X-Forwarded-For: "+forged+", "+c.alb)...)
		return c.logged(probe)
	}
	c.want("pod -> api", direct("pod:8000"), intruder)
	c.want("pod -> api with a made-up mark", direct("pod:8000", consts.HeaderProxyMark+": guess"), intruder)
	c.want("pod -> front end", direct("app:3010"), app)
	c.want("pod -> front end with a made-up mark", direct("app:3010", consts.HeaderProxyMark+": guess"), app)
	c.want("pod -> Caddy", direct("pod:80"), intruder)

	// 3. the consumer, with Caddy's socket within reach, leaves the
	// configuration alone
	c.docker("start", c.name("consumer"))
	time.Sleep(5 * time.Second)
	if c.docker("inspect", "-f", "{{.State.Running}}", c.name("consumer")) != "true" {
		t.Fatalf("consumer stopped:\n%s", c.logs("consumer"))
	}
	c.want("/share after the consumer started", c.share(chainVisitor, nil), chainVisitor)

	// 4. the api restarts: a new mark is in Caddy before the first request
	// is answered, the old one is worthless
	c.docker("restart", "-t", "5", c.name("api"))
	c.eventually("the site after the restart", 30*time.Second, c.up)
	second := c.mark()
	if second == "" || second == first {
		t.Fatal("the proxy mark did not change with the restart")
	}
	c.want("/share after the restart", c.share(chainVisitor, nil), chainVisitor)
	c.want("page view after the restart", c.page(chainVisitor, nil), chainVisitor)
	c.want("pod -> api with the old mark", direct("pod:8000", consts.HeaderProxyMark+": "+first), intruder)

	// 5. Caddy is down while the api restarts and comes back with the
	// configuration it saved (the old mark): the api tries again
	c.docker("stop", c.name("caddy"))
	c.docker("restart", "-t", "5", c.name("api"))
	c.eventually("the api without Caddy", 30*time.Second, func() bool {
		return strings.Contains(c.docker("logs", "--tail", "20", c.name("api")), "failed to sync kb access settings to caddy")
	})
	c.docker("start", c.name("caddy"))
	c.eventually("a new mark in Caddy", 40*time.Second, func() bool {
		if _, err := c.tryDocker("exec", c.name("caddy"), "true"); err != nil {
			return false // still starting
		}
		m := c.mark()
		return m != "" && m != second
	})
	third := c.mark()
	c.eventually("the site after both restarted", 30*time.Second, c.up)
	c.want("/share after both restarted", c.share(chainVisitor, nil), chainVisitor)

	// 6. the mark reaches neither a browser nor a log
	for _, uri := range []string{"/", "/welcome", "/node", "/node/none", "/chat", "/auth/login", "/widget", "/nothing/here", "/share/v1/none", "/share/v1/node/detail?id=none", "/%FF"} {
		c.browse(uri, chainVisitor, nil)
	}
	c.browse("/welcome", chainVisitor, map[string]string{"RSC": "1"}) // page data for in-page navigation
	for _, uri := range []string{"/welcome", "/share/v1/app/web/info"} {
		if r, err := c.request(http.MethodTrace, uri, chainVisitor, nil); err == nil {
			_ = r.Header.Write(&c.seen)
			_, _ = io.Copy(&c.seen, r.Body)
			_ = r.Body.Close()
		}
	}
	c.foreignHosts()
	c.abort(biggestChunk(t, c))
	c.docker("stop", "-t", "5", c.name("api"))
	c.browse("/share/v1/app/web/info", chainVisitor, nil) // front end cannot reach the api
	c.browse("/welcome", chainVisitor, nil)
	c.docker("stop", "-t", "5", c.name("app"))
	if code := c.browse("/welcome", chainVisitor, nil); code != http.StatusBadGateway {
		t.Errorf("front end down: status %d", code)
	}
	where := map[string]string{"response": c.seen.String()}
	for _, s := range []string{"api", "app", "caddy", "consumer"} {
		where[s+" log"] = c.logs(s)
	}
	for what, text := range where {
		for i, m := range []string{first, second, third} {
			if at := strings.Index(text, m); at >= 0 {
				t.Errorf("mark %d in the %s: ...%s", i+1, what, strings.ReplaceAll(text[max(0, at-300):at], m, "***"))
			}
		}
	}
}

// officialImage is the front end built upstream, which deploy/ack uses by
// default. Unlike the self-built one it reports to Sentry: its server sends
// errors with all headers of the request to vendorSentry, and /monitoring
// passes a visitor's request on to the Sentry host its query names.
func officialImage(t *testing.T) string {
	t.Helper()
	image := os.Getenv("PW_IT_APP_OFFICIAL_IMAGE")
	if image == "" {
		t.Skip("PW_IT_APP_OFFICIAL_IMAGE not set (see the comment in this file)")
	}
	return image
}

// sentOutside returns the hosts and URLs of the requests with visitor's
// address that reached a host outside the cluster, and fails if any request
// there has the proxy mark (or its header with anything else than what Caddy
// tells the front end about paths without it).
func (c *chain) sentOutside(visitor string) []string {
	c.t.Helper()
	var requests []string
	mark := c.mark()
	for _, line := range strings.Split(c.logs("outside"), "\n") {
		var r struct{ Host, URL string }
		if json.Unmarshal([]byte(line), &r) != nil {
			continue // "listening"
		}
		if strings.Contains(line, visitor) {
			requests = append(requests, r.Host+r.URL)
		}
		if mark != "" {
			line = strings.ReplaceAll(line, `"`+strings.ToLower(consts.HeaderProxyMark)+`":"`+consts.ProxyMarkFrontEndOnly+`"`, "")
		}
		if strings.Contains(strings.ToLower(line), strings.ToLower(consts.HeaderProxyMark)) || (mark != "" && strings.Contains(line, mark)) {
			c.t.Errorf("the proxy mark was sent to %s%s", r.Host, r.URL)
		}
	}
	return requests
}

// deploy/ack with the official front end: it is still told the visitors'
// addresses, and the request it passes on to a Sentry host does not
// contain the mark.
func TestIntegrationClientIPChainOfficialFrontEnd(t *testing.T) {
	const tunnel = "o1.ingest.sentry.io"
	c := startChain(t, officialImage(t), []string{"PROXY_MARK_ENABLED=true"}, tunnel, "o1.ingest.us.sentry.io")
	if c.mark() == "" {
		t.Fatal("no proxy mark in Caddy's configuration")
	}
	c.want("/share request", c.share(chainVisitor, nil), chainVisitor)
	c.want("page view", c.page(chainVisitor, nil), chainVisitor)
	c.basePaths()
	c.otherSpellings()
	c.foreignHosts()
	build := c.docker("exec", c.name("app"), "cat", "/app/app/dist/BUILD_ID")
	paths := append(monitoringSpellings(build),
		// most of these get the mark: Next.js must not decode them once more
		"/node/%252e%252e/monitoring", "/node/a%252Fb/monitoring", "/node/%252e%252e%252fmonitoring", "/node/..;/monitoring", "/monitoring/node", "/monitoring/welcome",
		"/docs/node/%252e%252e/monitoring", "/docs/node/%252e%252e/%252e%252e/monitoring", "/docs/share/%252e%252e/monitoring", "/docs/monitoring")
	type try struct{ site, path string }
	var tries []try
	ask := func(site string, paths []string) {
		t.Helper()
		for _, path := range paths {
			for _, query := range []string{"?o=1&p=%d", "?o=1&p=%d&r=us", "?o=1&p=%d&x=%%zz;"} {
				c.rawGet(path+fmt.Sprintf(query, len(tries)), map[string]string{consts.HeaderProxyMark: "guess"})
			}
			tries = append(tries, try{site, path})
		}
	}
	below := func(base string, paths []string) (all []string) {
		for _, path := range paths {
			all = append(all, base+path)
		}
		return all
	}
	c.setBase("")
	ask("", paths)
	// the front end takes the base path off before it looks at the path
	for _, base := range []string{"/docs", "/chat", "/node", "/share", "/docs/chat", "/docs/node", "/docs/share"} {
		c.setBase(base)
		ask(base, slices.Concat(paths, below(base, monitoringNames), below(base, paths)))
	}
	// an administrator changes the base path, and Caddy is not there yet
	c.setBase("")
	for _, base := range []string{"/chat", "/node", "/share"} {
		settings := c.kb.AccessSettings
		settings.BaseURL += base
		if err := c.db.Model(&domain.KnowledgeBase{}).Where("id = ?", c.kb.ID).Update("access_settings", settings).Error; err != nil {
			t.Fatal(err)
		}
		ask("late "+base, below(base, monitoringNames))
	}
	got := c.sentOutside(chainVisitor)
	outside := map[string]bool{}
	for _, r := range got {
		if parts := strings.Split(r, "/"); len(parts) > 2 { // <host>/api/<p>/envelope
			outside[parts[2]] = true
		}
	}
	passedOn, plain := map[string]int{}, map[string]bool{}
	for i, try := range tries {
		if !outside[strconv.Itoa(i)] {
			continue
		}
		passedOn[try.site]++
		if base := strings.TrimPrefix(try.site, "late "); try.path == base+"/monitoring" {
			plain[try.site] = true
		}
		if try.site == "" || strings.HasSuffix(try.path, "rsc") {
			t.Logf("passed on (p=%d), site %q: %s", i, try.site, try.path)
		}
	}
	t.Logf("%d requests of %d were passed on; paths by site: %v", len(got), 3*len(tries), passedOn)
	if passedOn[""] < 20 {
		t.Error("hardly any path was passed on, so this checks nothing")
	}
	for _, site := range []string{"", "/chat", "/node", "/share", "/docs/chat", "/docs/node", "/docs/share", "late /chat", "late /node", "late /share"} {
		if !plain[site] {
			t.Errorf("site %q: /monitoring below the base path was not passed on, so this checks nothing", site)
		}
	}
}

// basePaths visits the site below base paths, also one that browsers send
// encoded and ones that end like a page.
func (c *chain) basePaths() {
	c.t.Helper()
	for _, base := range []string{"/docs", "/文档", "/chat", "/node", "/share", "/docs/chat"} {
		c.setBase(base)
		c.want("/share request below "+base, c.share(chainVisitor, nil), chainVisitor)
		c.want("page view below "+base, c.page(chainVisitor, nil), chainVisitor)
	}
	c.setBase("")
}

// otherSpellings asks for paths that Next.js takes for one of
// proxyMarkPaths and that do not get the mark: the visitor must not become
// the front end by them, which would hide the address and use another chat
// limit. The api refuses such requests; no page may depend on them.
func (c *chain) otherSpellings() {
	c.t.Helper()
	for _, uri := range []string{"/", "/home", "/welcome", "/node", "/node/none", "/node/中文 文档", "/chat", "/auth/login", "/widget", "/editor", "/feedback", "/h5-chat", "/nothing/here"} {
		c.browse(uri, chainVisitor, nil)
		c.browse(uri+"?redirect=%2Fnode%2F..%2F1&_rsc=1", chainVisitor, map[string]string{"RSC": "1"}) // in-page navigation
	}
	c.share(chainVisitor, nil) // everything before is in the log now
	if out := c.logs("api"); strings.Contains(out, "not in proxyMarkPaths") {
		c.t.Errorf("a request of an ordinary page was refused:\n%s", out)
	}
	build := c.docker("exec", c.name("app"), "cat", "/app/app/dist/BUILD_ID")
	const info = "/share/v1/app/web/info"
	for _, uri := range []string{
		"/_next/data/x" + info + ".json", "/_next/data/" + build + info + ".json", "/_next/data/x/docs" + info + ".json",
		"/_next/data/x%2Fy%2Fz" + info + ".json", "/_next/data/%2e%2e%2f%2e%2e%2fy%2fz" + info + ".json",
		"/share/../_next/data/x" + info + ".json", "/share/../_next/data/%2e%2e%2f%2e%2e%2fy%2fz" + info + ".json",
		"/_next/data/x/welcome.json", "/_next/data/x%2Fy%2Fz/node/1.json", "/_next/data/x/auth/login.json",
		"/welcome.rsc", "/node.rsc", "/chat.rsc", "/auth/login.rsc", "/auth/login.json", "/auth/login.segments/x.segment.rsc",
		"/welcome/home", "/welcome/widget", "/auth/home", "/auth/widget", "/x%2Fy/welcome",
		"/node/a%2Fb/../.." + info, "/chat/a%2fb/%2e%2e/%2e%2e" + info, "/share/v1/x/.." + strings.TrimPrefix(info, "/share/v1"), "/node/a%2Fb/../../welcome",
	} {
		c.rawGet(uri+"?probe=spelling", map[string]string{"Cookie": "x-pw-session-id=" + uuid.NewString()})
	}
	c.share(chainVisitor, nil)
	app, passedOn := c.ip("app"), 0
	for _, line := range regexp.MustCompile(`(?m)^.*msg=REQUEST.*(probe=spelling|/share/v1/stat/page).*$`).FindAllString(c.logs("api"), -1) {
		if !strings.Contains(line, "remote_ip="+app+" ") {
			continue
		}
		passedOn++
		if !strings.Contains(line, "status=404") {
			c.t.Errorf("a visitor's request was accepted as the front end's: %s", line)
		}
	}
	if passedOn == 0 {
		c.t.Error("the front end passed nothing on, so this checks nothing")
	}
	var views int64
	if err := c.db.Model(&domain.StatPage{}).Where("ip = ?", app).Count(&views).Error; err != nil {
		c.t.Fatal(err)
	}
	if views > 0 {
		c.t.Errorf("%d page views are stored with the front end's address", views)
	}
	if strings.Contains(c.logs("api"), chainWarning) {
		c.t.Error("a visitor's request made the api warn about its configuration")
	}
}

// Other deployments, such as docker-compose, do not set PROXY_MARK_ENABLED.
// The official front end can reach vendorSentry there and reports the
// headers of a failed page: there is no mark that it could send, and
// addresses are recorded as without this feature.
func TestIntegrationClientIPChainNoMarkByDefault(t *testing.T) {
	c := startChain(t, officialImage(t), nil, vendorSentry)
	own := map[string]string{consts.HeaderProxyMark: "guess"}
	c.want("/share request", c.share(chainVisitor, own), c.ip("app"))
	c.want("page view", c.page(chainVisitor, own), c.ip("app"))
	probe := uuid.NewString()
	c.browse("/sitemap.xml?probe="+probe, chainVisitor, own)
	c.want("route from Caddy straight to the api", c.logged(probe), chainVisitor)
	if c.mark() != "" {
		t.Error("Caddy has a proxy mark")
	}
	c.docker("stop", "-t", "5", c.name("api"))
	c.eventually("an error report with the headers of a page request", time.Minute, func() bool {
		c.browse("/feedback", chainVisitor, own)
		return len(c.sentOutside(chainVisitor)) > 0
	})
}

// repeatedWrites checks what keeps a reader from submitting something twice
// (docs/adr/ADR-0001-idempotency-key.md): the key and the cookie that tells
// browsers apart reach the api, and the headers of its answer the browser.
// Comments are closed on this site; that answer is repeated like any other.
func (c *chain) repeatedWrites() {
	c.t.Helper()
	comment := func(session, key string) (header http.Header, body string) {
		c.t.Helper()
		req, err := http.NewRequest(http.MethodPost, "http://127.0.0.1:"+c.port+"/share/v1/comment",
			strings.NewReader(`{"node_id":"chain","content":"chain","user_name":"","parent_id":"","root_id":"","pic_urls":[],"captcha_token":"`+uuid.NewString()+`"}`))
		if err != nil {
			c.t.Fatal(err)
		}
		req.Host = chainHost
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-Forwarded-For", chainVisitor)
		req.Header.Set("Cookie", "x-pw-session-id="+session)
		req.Header.Set("Idempotency-Key", key)
		r, err := c.client.Do(req)
		if err != nil {
			c.t.Fatal(err)
		}
		defer r.Body.Close()
		b, err := io.ReadAll(r.Body)
		if err != nil {
			c.t.Fatal(err)
		}
		fmt.Fprintf(&c.seen, "\n=== POST /share/v1/comment: %s\n%s", r.Status, b)
		_ = r.Header.Write(&c.seen)
		return r.Header, string(b)
	}
	session, key := uuid.NewString(), uuid.NewString()
	for _, try := range []struct {
		what, session, replayed string
	}{
		{"first try", session, ""},
		{"second try", session, "true"},
		{"another browser with the same key", uuid.NewString(), ""},
	} {
		header, body := comment(try.session, key)
		if !strings.Contains(body, "comment is open") || header.Get("Idempotency-Supported") != "1" || header.Get("Idempotency-Replayed") != try.replayed {
			c.t.Errorf("comment, %s: Idempotency-Supported %q, Idempotency-Replayed %q (want %q): %s", try.what,
				header.Get("Idempotency-Supported"), header.Get("Idempotency-Replayed"), try.replayed, body)
		}
	}
}

// attachments opens files of the site while it checks who may (attachment
// access control). Caddy sends /static-file/* straight to the api, with the
// site in X-KB-ID and without the proxy mark: the api must still know the
// site, the visitor's address and the visitor's login. No object storage
// runs here, so a file the visitor may have answers 502, any other one 404.
func (c *chain) attachments() {
	c.t.Helper()
	const may, mayNot = http.StatusBadGateway, http.StatusNotFound
	must := func(err error) {
		c.t.Helper()
		if err != nil {
			c.t.Fatal(err)
		}
	}
	now, logger := time.Now(), &log.Logger{Logger: slog.Default()}
	file := func() string {
		key := c.kb.ID + "/" + uuid.NewString() + ".png"
		must(c.db.Create(&domain.FileOwner{KeyHash: domain.FileKeyHash(key), KBID: c.kb.ID, Kind: domain.FileOwnerUpload, CreatedAt: now}).Error)
		return key
	}
	published, unpublished := file(), file()
	nav := &domain.Nav{ID: uuid.NewString(), Name: "chain", KbID: c.kb.ID, CreatedAt: now, UpdatedAt: now}
	must(c.db.Create(nav).Error)
	open := domain.NodePermissions{Visible: consts.NodeAccessPermOpen, Visitable: consts.NodeAccessPermOpen, Answerable: consts.NodeAccessPermOpen}
	node := &domain.Node{ID: uuid.NewString(), KBID: c.kb.ID, NavId: nav.ID, Type: domain.NodeTypeDocument, Name: "chain", Permissions: open,
		Content: `<img src="/static-file/` + published + `">`, CreatedAt: now, UpdatedAt: now, EditTime: now}
	must(c.db.Create(node).Error)
	_, err := repo.NewNodeRepository(c.db, logger).CreateNodeReleases(c.t.Context(), c.kb.ID, "", []string{node.ID})
	must(err)
	must(repo.NewKnowledgeBaseRepository(c.db, &config.Config{}, logger, nil).CreateKBRelease(c.t.Context(),
		&domain.KBRelease{ID: uuid.NewString(), KBID: c.kb.ID, Tag: "chain", Message: "chain", CreatedAt: now}))

	get := func(key, visitor string, own map[string]string) int {
		c.t.Helper()
		return c.browse("/static-file/"+key, visitor, own)
	}
	check := func(what string, got, want int) {
		c.t.Helper()
		if got != want {
			c.t.Errorf("attachment, %s: status %d, want %d", what, got, want)
		}
	}
	check("not checked yet", get(unpublished, chainVisitor, nil), may)
	must(c.db.Create(&domain.FileAccessSetting{KBID: c.kb.ID, Mode: domain.FileAccessEnforce, UpdatedAt: now}).Error)
	c.eventually("the api checking attachments", 10*time.Second, func() bool { return get(unpublished, chainVisitor, nil) == mayNot })

	// a site without login; Caddy replaces or removes what the visitor claims
	for name, own := range map[string]map[string]string{
		"plain":              nil,
		"made-up site":       {"X-KB-ID": uuid.NewString()},
		"made-up mark":       {consts.HeaderProxyMark: "guess"},
		"mark as front end":  {consts.HeaderProxyMark: consts.ProxyMarkFrontEndOnly},
		"made-up everything": {"X-Forwarded-For": "198.51.100.66", "X-Real-Ip": "198.51.100.66", "X-KB-ID": uuid.NewString(), consts.HeaderProxyMark: "guess"},
	} {
		probe := uuid.NewString()
		check(name, get(published+"?probe="+probe, chainVisitor, own), may)
		c.want("attachment, "+name, c.logged(probe), chainVisitor)
		check(name+", unpublished", get(unpublished, chainVisitor, own), mayNot)
	}

	// a site with a password: the login is made through the front end, with
	// the mark, and counts for attachments, which come without it
	c.kb.AccessSettings.SimpleAuth = domain.SimpleAuth{Enabled: true, Password: uuid.NewString()}
	c.setBase("")
	check("not signed in", get(published, chainVisitor, nil), mayNot)
	login := func(password string) (session string) {
		c.t.Helper()
		body, err := json.Marshal(map[string]string{"password": password})
		must(err)
		req, err := http.NewRequest(http.MethodPost, "http://127.0.0.1:"+c.port+"/share/v1/auth/login/simple", bytes.NewReader(body))
		must(err)
		req.Host = chainHost
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-Forwarded-For", chainVisitor)
		r, err := c.client.Do(req)
		must(err)
		defer r.Body.Close()
		for _, cookie := range r.Cookies() { // the front end sets others
			if cookie.Name == domain.SessionName {
				session = cookie.Name + "=" + cookie.Value
			}
		}
		return session
	}
	if got := login("wrong"); got != "" {
		c.t.Error("signed in with a wrong password")
	}
	session := login(c.kb.AccessSettings.SimpleAuth.Password)
	if session == "" {
		c.t.Fatal("not signed in")
	}
	signedIn, someone := map[string]string{"Cookie": session}, map[string]string{"Cookie": domain.SessionName + "=made-up"}
	check("made-up login", get(published, chainVisitor, someone), mayNot)
	probe := uuid.NewString()
	check("signed in", get(published+"?probe="+probe, chainVisitor, signedIn), may)
	c.want("attachment, signed in", c.logged(probe), chainVisitor)
	check("signed in, unpublished", get(unpublished, chainVisitor, signedIn), mayNot)
	check("signed in, made-up site", get(published, chainVisitor, map[string]string{"Cookie": session, "X-KB-ID": uuid.NewString()}), may)

	c.kb.AccessSettings.SimpleAuth = domain.SimpleAuth{}
	c.setBase("")
	must(c.db.Delete(&domain.FileAccessSetting{}, "kb_id = ?", c.kb.ID).Error)
	c.eventually("the api not checking attachments", 10*time.Second, func() bool { return get(unpublished, chainVisitor, nil) == may })
}

// rawGet sends a path to Caddy as it is written and returns the answer.
func (c *chain) rawGet(uri string, own map[string]string) string {
	c.t.Helper()
	conn, err := net.DialTimeout("tcp", "127.0.0.1:"+c.port, 10*time.Second)
	if err != nil {
		c.t.Fatal(err)
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(30 * time.Second))
	req := "GET " + uri + " HTTP/1.1\r\nHost: " + c.host + "\r\nConnection: close\r\nX-Forwarded-For: " + chainVisitor + "\r\n"
	for k, v := range own {
		req += k + ": " + v + "\r\n"
	}
	if _, err := io.WriteString(conn, req+"\r\n"); err != nil {
		c.t.Fatal(err)
	}
	r, err := http.ReadResponse(bufio.NewReader(conn), nil)
	if err != nil {
		c.t.Fatalf("GET %s: %v", uri, err)
	}
	defer r.Body.Close()
	body, _ := io.ReadAll(r.Body)
	return string(body)
}

// foreignHosts asks for pages under the name of a host that listens for
// requests (the intruder): the front end rewrites URLs, and must not send
// the visitor's headers to a host the visitor named.
func (c *chain) foreignHosts() {
	c.t.Helper()
	evil := c.name("intruder")
	c.docker("exec", "-d", evil, "sh", "-c", "while true; do nc -l -p 80 -w 3 >> /tmp/received; done")
	c.eventually("the intruder listening", 10*time.Second, func() bool {
		_, err := c.tryDocker("exec", c.name("app"), "wget", "-q", "-T", "1", "-O", "-", "http://"+evil+"/selftest")
		_ = err // nc never answers; what counts is that the request arrived
		out, _ := c.tryDocker("exec", evil, "cat", "/tmp/received")
		return strings.Contains(out, "/selftest")
	})
	defer c.setBase(c.base)
	c.setBase("/docs") // the front end rewrites /docs/welcome to /welcome
	for _, uri := range []string{"/", "/welcome", "/docs/welcome", "/docs/node/1", "/docs/share/v1/app/web/info", "/node", "/share/v1/app/web/info", "//" + evil + "/node", "/x//" + evil + "/node/1"} {
		for _, header := range []string{"Host", "X-Forwarded-Host"} {
			req, err := http.NewRequest(http.MethodGet, "http://127.0.0.1:"+c.port+uri, nil)
			if err != nil {
				c.t.Fatal(err)
			}
			req.Header.Set("X-Forwarded-For", chainVisitor)
			req.Header.Set(header, evil)
			if req.Host = chainHost; header == "Host" {
				req.Host = evil
			}
			r, err := c.client.Do(req)
			if err != nil {
				c.t.Fatal(err)
			}
			_ = r.Header.Write(&c.seen)
			_, _ = io.Copy(&c.seen, r.Body)
			_ = r.Body.Close()
		}
	}
	if out := c.docker("exec", evil, "cat", "/tmp/received"); strings.Contains(strings.ToLower(out), "x-forwarded-for") {
		c.t.Errorf("a visitor's request was sent to a host named by the visitor:\n%s", regexp.MustCompile(`(?i)`+consts.HeaderProxyMark+`: \S+`).ReplaceAllString(out, consts.HeaderProxyMark+": ***"))
	}
}

// biggestChunk returns the URL path of the largest static file of the
// front end.
func biggestChunk(t *testing.T, c *chain) string {
	t.Helper()
	file, _, _ := strings.Cut(c.docker("exec", c.name("app"), "sh", "-c", "cd /app/app/dist/static && ls -S chunks/*.js"), "\n")
	return "/panda-wiki-app-assets/_next/static/" + file
}

// abort starts a download through Caddy and drops the connection, which
// makes Caddy log the request it sent to the front end. From inside the
// network: the port published by Docker would swallow the whole file.
func (c *chain) abort(uri string) {
	c.t.Helper()
	head := c.docker("exec", c.name("intruder"), "sh", "-c",
		"wget -q -O - --header 'Host: "+chainHost+"' 'http://"+c.name("pod")+uri+"' 2>/dev/null | head -c 100")
	if head == "" {
		c.t.Fatalf("GET %s: no content", uri)
	}
	c.eventually("Caddy noticing the aborted download", 15*time.Second, func() bool {
		return strings.Contains(c.logs("caddy"), "aborting with incomplete response")
	})
}
