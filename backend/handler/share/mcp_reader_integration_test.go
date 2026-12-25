//go:build integration

package share

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	stdlog "log"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"

	"github.com/chaitin/panda-wiki/config"
	"github.com/chaitin/panda-wiki/consts"
	"github.com/chaitin/panda-wiki/domain"
	"github.com/chaitin/panda-wiki/log"
	"github.com/chaitin/panda-wiki/pkg/wecomauth/wecomtest"
	cacherepo "github.com/chaitin/panda-wiki/repo/cache"
	pgrepo "github.com/chaitin/panda-wiki/repo/pg"
	"github.com/chaitin/panda-wiki/store/pg"
	"github.com/chaitin/panda-wiki/usecase"
)

// readerKeyEnv: K1 and K2 use WeCom login and are switched on; jia and yi are
// signed in to K1, jia2 is the same member signed in to K2.
type readerKeyEnv struct {
	*accessEnv
	uc *usecase.MCPReaderUsecase
	// logged: the logs of the usecase and the handler, and every statement
	logged *lockedBuffer
}

func newReaderKeyEnv(t *testing.T) *readerKeyEnv {
	env := &readerKeyEnv{accessEnv: newAccessEnv(t), logged: &lockedBuffer{}}
	for _, kb := range []*domain.KnowledgeBase{env.k1, env.k2} {
		env.access(kb, func(s *domain.AccessSettings) { s.SourceType = consts.SourceTypeWeCom })
	}
	env.corp.Update(func(c *wecomtest.Corp) {
		for _, m := range []string{"jia", "yi"} {
			c.Members[m] = &wecomtest.Member{Name: m, Status: 1, Departments: []int64{1}}
		}
	})
	env.signIn("jia", "jia", env.k1)
	env.signIn("yi", "yi", env.k1)
	env.signIn("jia2", "jia", env.k2)

	logs := &log.Logger{Logger: slog.New(slog.NewTextHandler(env.logged, &slog.HandlerOptions{Level: slog.LevelDebug}))}
	statements := logger.New(stdlog.New(env.logged, "", 0), logger.Config{LogLevel: logger.Info})
	db := &pg.DB{DB: env.db.Session(&gorm.Session{Logger: statements})}
	cfg := &config.Config{}
	cfg.MCP.ReaderEnabled = true
	env.uc = usecase.NewMCPReaderUsecase(pgrepo.NewMCPReaderRepo(db, logs), pgrepo.NewKnowledgeBaseRepository(db, env.cfg, logs, env.rag), cfg, logs)
	NewShareMCPReaderHandler(env.e, env.base, logs, env.uc)
	NewShareWecomAuthHandler(env.e, env.base, logs, env.wecom, env.uc, cfg)
	kbs := []string{env.k1.ID, env.k2.ID, env.k0.ID}
	t.Cleanup(func() {
		env.db.Where("kb_id IN ?", kbs).Delete(&domain.MCPReaderToken{})
		env.db.Where("kb_id IN ?", kbs).Delete(&domain.MCPReaderSetting{})
	})
	env.on(env.k1, true)
	env.on(env.k2, true)
	return env
}

// access changes the login settings of kb.
func (env *readerKeyEnv) access(kb *domain.KnowledgeBase, change func(*domain.AccessSettings)) {
	env.t.Helper()
	change(&kb.AccessSettings)
	env.must(env.db.Model(&domain.KnowledgeBase{}).Where("id = ?", kb.ID).Update("access_settings", kb.AccessSettings).Error)
	env.must(cacherepo.NewKBRepo(env.rdb).DeleteKB(env.ctx, kb.ID))
}

func (env *readerKeyEnv) on(kb *domain.KnowledgeBase, on bool) {
	env.t.Helper()
	env.must(env.uc.SetEnabled(env.ctx, kb.ID, on, "adm"))
}

func (env *readerKeyEnv) signIn(label, member string, kb *domain.KnowledgeBase) uint {
	env.t.Helper()
	now := time.Now()
	a := &domain.Auth{KBID: kb.ID, UnionID: member, SourceType: consts.SourceTypeWeCom, LastLoginTime: now, CreatedAt: now, UpdatedAt: now}
	env.must(env.db.Create(a).Error)
	env.auth[label] = a.ID
	env.loginWecom(label, kb.ID, a.ID, member)
	return a.ID
}

type readerKeyResp struct {
	contributeResp
	header http.Header
}

const readerKeyPath = "/share/v1/mcp/key"

// send sends a request of a page of the site; header overrides ("" removes).
func (env *readerKeyEnv) send(method, path string, kb *domain.KnowledgeBase, who, body string, header ...string) readerKeyResp {
	env.t.Helper()
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	req.Host = kb.AccessSettings.Hosts[0]
	req.Header.Set("X-KB-ID", kb.ID)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Origin", "https://"+req.Host)
	for i := 0; i < len(header); i += 2 {
		req.Header.Del(header[i])
		if header[i+1] != "" {
			req.Header.Set(header[i], header[i+1])
		}
	}
	for _, c := range env.cookies[who] {
		req.AddCookie(c)
	}
	rec := httptest.NewRecorder()
	env.e.ServeHTTP(rec, req)
	out := readerKeyResp{contributeResp: contributeResp{raw: rec.Body.String(), status: rec.Code}, header: rec.Header()}
	_ = json.Unmarshal(rec.Body.Bytes(), &out.contributeResp)
	return out
}

const newKeyBody = `{"name":"办公电脑"}`

func (env *readerKeyEnv) newKey(kb *domain.KnowledgeBase, who string) domain.MCPReaderKeyCreateResp {
	env.t.Helper()
	r := env.send("POST", readerKeyPath, kb, who, newKeyBody)
	var out domain.MCPReaderKeyCreateResp
	if !r.Success || json.Unmarshal(r.Data, &out) != nil || !strings.HasPrefix(out.Token, "pwread_") {
		env.t.Fatalf("new key of %s: %d %s", who, r.status, r.raw)
	}
	return out
}

func (env *readerKeyEnv) keys(kb *domain.KnowledgeBase, who string) domain.MCPReaderKeysResp {
	env.t.Helper()
	r := env.send("GET", readerKeyPath, kb, who, "")
	var out domain.MCPReaderKeysResp
	if !r.Success || json.Unmarshal(r.Data, &out) != nil {
		env.t.Fatalf("keys of %s: %d %s", who, r.status, r.raw)
	}
	return out
}

// accepted: the key may be used on kb now; it stands for who.
func (env *readerKeyEnv) accepted(kb *domain.KnowledgeBase, key, who string) error {
	env.t.Helper()
	k, err := env.uc.Authenticate(env.ctx, kb.ID, kb.AccessSettings.Hosts[0], key)
	if err == nil && (k.AuthID != env.auth[who] || k.KBID != kb.ID) {
		env.t.Fatalf("the key stands for %+v, want %s", k, who)
	}
	return err
}

// TestIntegrationMCPReaderKeySecret: the key is in the answer to its creation
// and nowhere else.
func TestIntegrationMCPReaderKeySecret(t *testing.T) {
	env := newReaderKeyEnv(t)
	k := env.newKey(env.k1, "jia")
	if k.TokenPrefix != k.Token[:15] || len(k.Token) != 50 || k.ExpiresAt.Sub(time.Now().AddDate(0, 0, 90)).Abs() > time.Minute {
		t.Fatalf("created: %+v", k)
	}
	env.must(env.accepted(env.k1, k.Token, "jia"))
	if err := env.accepted(env.k1, k.Token+"x", "jia"); !errors.Is(err, usecase.ErrMCPReaderRefused) {
		t.Fatalf("changed key: %v", err)
	}
	list := env.send("GET", readerKeyPath, env.k1, "jia", "")
	admin, err := env.uc.ListKB(env.ctx, env.k1.ID, domain.Pager{Page: 1, PageSize: 10})
	env.must(err)
	adminJSON, err := json.Marshal(admin)
	env.must(err)

	var row domain.MCPReaderToken
	env.must(env.db.Where("id = ?", k.ID).First(&row).Error)
	places := map[string]string{"row": fmt.Sprintf("%+v", row), "own list": list.raw, "list of the console": string(adminJSON), "logs": env.logged.String()}
	for _, name := range env.mr.Keys() {
		v, _ := env.mr.Get(name)
		places["Redis "+name] = name + v
	}
	if !strings.Contains(places["logs"], k.ID) || !strings.Contains(places["logs"], "INSERT INTO") {
		t.Fatal("nothing was logged")
	}
	for where, text := range places {
		if strings.Contains(text, k.Token[15:]) {
			t.Errorf("%s: holds the key", where)
		}
		if where != "row" && strings.Contains(text, row.TokenHash) {
			t.Errorf("%s: holds the hash", where)
		}
	}
}

// TestIntegrationMCPReaderKeyLimits: at most 3, validity, name, one's own
// only, and once per Idempotency-Key.
func TestIntegrationMCPReaderKeyLimits(t *testing.T) {
	env := newReaderKeyEnv(t)
	first := env.newKey(env.k1, "jia")
	env.newKey(env.k1, "jia")
	env.newKey(env.k1, "jia")
	if r := env.send("POST", readerKeyPath, env.k1, "jia", newKeyBody); r.Success || !strings.HasPrefix(r.Message, domain.ErrMCPReaderKeyLimit.Error()) {
		t.Fatalf("fourth key: %s", r.raw)
	}
	yi := env.newKey(env.k1, "yi")
	env.newKey(env.k2, "jia2")

	revoke := func(kb *domain.KnowledgeBase, who, id string) readerKeyResp {
		return env.send("POST", readerKeyPath+"/revoke", kb, who, `{"id":"`+id+`"}`)
	}
	for _, c := range []struct {
		kb  *domain.KnowledgeBase
		who string
	}{{env.k1, "yi"}, {env.k2, "jia2"}} {
		if r := revoke(c.kb, c.who, first.ID); r.Success || !strings.HasPrefix(r.Message, domain.ErrMCPReaderKeyNotFound.Error()) {
			t.Fatalf("%s revokes a key of jia: %s", c.who, r.raw)
		}
	}
	env.must(env.accepted(env.k1, first.Token, "jia"))
	if r := revoke(env.k1, "jia", first.ID); !r.Success {
		t.Fatalf("revoke: %s", r.raw)
	}
	if err := env.accepted(env.k1, first.Token, "jia"); !errors.Is(err, usecase.ErrMCPReaderRefused) {
		t.Fatalf("revoked key: %v", err)
	}
	if l := env.keys(env.k1, "jia"); !l.Enabled || len(l.Keys) != 3 || l.Keys[2].ID != first.ID || l.Keys[2].Status != domain.MCPTokenStatusRevoked {
		t.Fatalf("keys of jia: %+v", l)
	}
	if l := env.keys(env.k1, "yi"); len(l.Keys) != 1 || l.Keys[0].ID != yi.ID {
		t.Fatalf("keys of yi: %+v", l)
	}

	for body, want := range map[string]error{
		`{"name":" "}`: domain.ErrMCPReaderKeyName,
		`{"name":"` + strings.Repeat("长", 65) + `"}`: domain.ErrMCPReaderKeyName,
		`{"name":"x","expires_in_days":91}`:          domain.ErrMCPReaderKeyDays,
		`{"name":"x","expires_in_days":-30}`:         domain.ErrMCPReaderKeyDays,
	} {
		if r := env.send("POST", readerKeyPath, env.k1, "yi", body); r.Success || !strings.HasPrefix(r.Message, want.Error()) {
			t.Errorf("%.40s: %s", body, r.raw)
		}
	}

	// sent again with the same Idempotency-Key: the same key, until it is
	// revoked or the service is switched off
	id := uuid.NewString()
	again := func() readerKeyResp {
		return env.send("POST", readerKeyPath, env.k1, "yi", newKeyBody, "Idempotency-Key", id)
	}
	one, two := again(), again()
	if !one.Success || one.raw != two.raw || two.header.Get("Idempotency-Replayed") == "" || len(env.keys(env.k1, "yi").Keys) != 2 {
		t.Fatalf("sent twice: %s, then %s", one.raw, two.raw)
	}
	var made domain.MCPReaderKeyCreateResp
	env.must(json.Unmarshal(one.Data, &made))
	env.on(env.k1, false)
	if r := again(); r.Success || strings.Contains(r.raw, "pwread_") {
		t.Fatalf("sent again after switching off: %s", r.raw)
	}
	env.on(env.k1, true)
	one = again()
	env.must(json.Unmarshal(one.Data, &made))
	revoke(env.k1, "yi", made.ID)
	if r := again(); !r.Success || r.raw == one.raw || r.header.Get("Idempotency-Replayed") != "" {
		t.Fatalf("sent again after revoking: %s", r.raw)
	}
}

// TestIntegrationMCPReaderKeyWho: only readers signed in with WeCom get keys,
// from a page of the site, and only for their own knowledge base.
func TestIntegrationMCPReaderKeyWho(t *testing.T) {
	env := newReaderKeyEnv(t)
	env.login("password", env.k1.ID, 0)
	env.login("github", env.k1.ID, env.auth["yi"])
	for _, who := range []string{"", "password", "github", "jia2"} {
		for _, c := range [][2]string{{"GET", readerKeyPath}, {"POST", readerKeyPath}, {"POST", readerKeyPath + "/revoke"}} {
			if r := env.send(c[0], c[1], env.k1, who, newKeyBody); r.status != http.StatusUnauthorized {
				t.Errorf("%s %s by %q: %d %s", c[0], c[1], who, r.status, r.raw)
			}
		}
	}
	// no login at all
	if r := env.send("POST", readerKeyPath, env.k0, "", newKeyBody); r.Success || !strings.HasPrefix(r.Message, domain.ErrMCPReaderOff.Error()) {
		t.Errorf("knowledge base without a login: %d %s", r.status, r.raw)
	}

	host := env.k1.AccessSettings.Hosts[0]
	for name, c := range map[string]struct {
		status int
		header []string
	}{
		"another site":             {http.StatusForbidden, []string{"Origin", "https://" + env.k2.AccessSettings.Hosts[0]}},
		"no origin (sandboxed)":    {http.StatusForbidden, []string{"Origin", "null"}},
		"a form":                   {http.StatusUnsupportedMediaType, []string{"Content-Type", "text/plain"}},
		"through the front end":    {http.StatusOK, []string{"Origin", "https://" + host, "X-Forwarded-Host", host}},
		"front end, another site":  {http.StatusForbidden, []string{"X-Forwarded-Host", "other.example.com"}},
		"without an Origin header": {http.StatusOK, []string{"Origin", ""}},
	} {
		for _, path := range []string{readerKeyPath, readerKeyPath + "/revoke"} {
			body := newKeyBody
			if path != readerKeyPath {
				body = `{"id":"none"}`
			}
			if r := env.send("POST", path, env.k1, "jia", body, c.header...); r.status != c.status {
				t.Errorf("%s, %s: %d %s", name, path, r.status, r.raw)
			}
		}
	}

	// the reader was deleted and the id belongs to somebody else now, while
	// the old login still names it
	env.newKey(env.k1, "yi")
	env.must(env.db.Model(&domain.Auth{}).Where("id = ?", env.auth["yi"]).Update("union_id", "bing").Error)
	if r := env.send("POST", readerKeyPath, env.k1, "yi", newKeyBody); r.Success || !strings.HasPrefix(r.Message, domain.ErrMCPReaderNotSignedIn.Error()) {
		t.Errorf("key for the next owner of the id: %s", r.raw)
	}
	env.corp.Update(func(c *wecomtest.Corp) {
		c.Members["bing"] = &wecomtest.Member{Name: "bing", Status: 1, Departments: []int64{1}}
	})
	env.loginWecom("bing", env.k1.ID, env.auth["yi"], "bing")
	if l := env.keys(env.k1, "bing"); len(l.Keys) != 0 {
		t.Errorf("the next owner of the id sees %+v", l.Keys)
	}
}

// TestIntegrationMCPReaderEntry: the site shows the way to the keys only to a
// reader who can create one now, and the address only where it works.
func TestIntegrationMCPReaderEntry(t *testing.T) {
	env := newReaderKeyEnv(t)
	shown := func(what, who string, want string) {
		t.Helper()
		var info map[string]any
		r := env.send("GET", "/share/pro/v1/auth/info", env.k1, who, "")
		if !r.Success {
			t.Errorf("%s: %s", what, r.raw)
		}
		_ = json.Unmarshal(r.Data, &info) // no data when not signed in
		if got := fmt.Sprint(info["mcp_reader_enabled"]); got != want {
			t.Errorf("%s: %s, want %s: %s", what, got, want, r.raw)
		}
	}
	env.login("password", env.k1.ID, 0)
	env.login("github", env.k1.ID, env.auth["yi"])
	shown("signed in", "jia", "true")
	for _, who := range []string{"", "password", "github", "jia2"} {
		shown("not signed in here with WeCom: "+who, who, "<nil>")
	}
	env.on(env.k1, false)
	shown("switched off", "jia", "false")
	env.on(env.k1, true)
	env.access(env.k1, func(s *domain.AccessSettings) { s.SourceType = consts.SourceTypeGitHub })
	shown("another login", "jia", "false")
	env.access(env.k1, func(s *domain.AccessSettings) { s.SourceType = consts.SourceTypeWeCom })
	shown("on again", "jia", "true")
	env.must(env.db.Migrator().RenameTable("mcp_reader_settings", "mcp_reader_settings_gone"))
	t.Cleanup(func() { _ = env.db.Migrator().RenameTable("mcp_reader_settings_gone", "mcp_reader_settings") })
	shown("the switch cannot be read", "jia", "false")
	env.must(env.db.Migrator().RenameTable("mcp_reader_settings_gone", "mcp_reader_settings"))

	served := func(want bool, header ...string) {
		t.Helper()
		var l domain.MCPReaderKeysResp
		r := env.send("GET", readerKeyPath, env.k1, "jia", "", header...)
		if env.must(json.Unmarshal(r.Data, &l)); !l.Enabled || l.HostServed != want {
			t.Errorf("%v: %s, want host_served %v", header, r.raw, want)
		}
	}
	served(true)
	served(true, "X-Forwarded-Host", env.k1.AccessSettings.Hosts[0]+":8443")
	// Caddy sends domains of nobody to the first knowledge base
	served(false, "X-Forwarded-Host", "login.example.com")
}

// TestIntegrationMCPReaderKeyUse: where and when a key is accepted.
func TestIntegrationMCPReaderKeyUse(t *testing.T) {
	env := newReaderKeyEnv(t)
	k := env.newKey(env.k1, "jia")
	refused := func(what string, want error) {
		t.Helper()
		if err := env.accepted(env.k1, k.Token, "jia"); !errors.Is(err, want) {
			t.Errorf("%s: %v, want %v", what, err, want)
		}
	}
	works := func(what string) {
		t.Helper()
		if err := env.accepted(env.k1, k.Token, "jia"); err != nil {
			t.Fatalf("%s: %v", what, err)
		}
	}
	works("new")
	// the same member has an access to K2 as well
	if err := env.accepted(env.k2, k.Token, "jia2"); !errors.Is(err, usecase.ErrMCPReaderRefused) {
		t.Errorf("on another knowledge base: %v", err)
	}

	cannot := func(what string) {
		t.Helper()
		if l := env.keys(env.k1, "jia"); l.Enabled || len(l.Keys) != 1 {
			t.Errorf("%s: list %+v", what, l)
		}
		if r := env.send("POST", readerKeyPath, env.k1, "jia", newKeyBody); r.Success || !strings.HasPrefix(r.Message, domain.ErrMCPReaderOff.Error()) {
			t.Errorf("%s: new key %s", what, r.raw)
		}
	}
	env.on(env.k1, false)
	refused("switched off", domain.ErrMCPReaderOff)
	cannot("switched off")
	env.on(env.k1, true)
	works("switched on again")

	env.access(env.k1, func(s *domain.AccessSettings) { s.IsForbidden = true })
	refused("closed", domain.ErrMCPReaderOff)
	env.access(env.k1, func(s *domain.AccessSettings) { s.IsForbidden = false; s.SourceType = consts.SourceTypeGitHub })
	refused("another login", domain.ErrMCPReaderOff)
	cannot("another login")
	if err := env.uc.SetEnabled(env.ctx, env.k1.ID, true, "adm"); !errors.Is(err, domain.ErrMCPReaderNeedsWecom) {
		t.Errorf("switching on without WeCom login: %v", err)
	}
	env.access(env.k1, func(s *domain.AccessSettings) {
		s.EnterpriseAuth.Enabled = false
		s.SourceType = consts.SourceTypeWeCom
	})
	refused("no login", domain.ErrMCPReaderOff)
	env.access(env.k1, func(s *domain.AccessSettings) { s.EnterpriseAuth.Enabled = true })
	works("WeCom login again")

	// MCP_READER_ENABLED=false
	off := usecase.NewMCPReaderUsecase(pgrepo.NewMCPReaderRepo(env.db, env.logger), pgrepo.NewKnowledgeBaseRepository(env.db, env.cfg, env.logger, env.rag), &config.Config{}, env.logger)
	if _, err := off.Authenticate(env.ctx, env.k1.ID, env.k1.AccessSettings.Hosts[0], k.Token); !errors.Is(err, domain.ErrMCPReaderOff) {
		t.Errorf("service off: %v", err)
	}
	if err := off.SetEnabled(env.ctx, env.k1.ID, true, "adm"); !errors.Is(err, domain.ErrMCPReaderServiceOff) {
		t.Errorf("switching on while the service is off: %v", err)
	}
	if s, err := off.Setting(env.ctx, env.k1.ID); err != nil || !s.Enabled || s.ServiceEnabled || !s.WecomLogin {
		t.Errorf("setting: %+v %v", s, err)
	}

	env.must(env.db.Model(&domain.MCPReaderToken{}).Where("id = ?", k.ID).Update("expires_at", time.Now().Add(-time.Second)).Error)
	refused("expired", usecase.ErrMCPReaderRefused)
	env.must(env.db.Model(&domain.MCPReaderToken{}).Where("id = ?", k.ID).Update("expires_at", time.Now().Add(time.Hour)).Error)
	works("not expired")

	// the id handed out again to somebody else
	env.must(env.db.Model(&domain.Auth{}).Where("id = ?", env.auth["jia"]).Update("union_id", "bing").Error)
	refused("id of somebody else", usecase.ErrMCPReaderRefused)
	env.must(env.db.Model(&domain.Auth{}).Where("id = ?", env.auth["jia"]).Update("union_id", "jia").Error)
	works("own id")
	env.must(pgrepo.NewAuthRepo(env.db, env.logger, env.rdb).DeleteAuth(env.ctx, env.k1.ID, int64(env.auth["jia"])))
	refused("reader deleted", usecase.ErrMCPReaderRefused)
}

// TestIntegrationMCPReaderKeyReadOnly: while READONLY is set no key is made,
// but keys can be revoked.
func TestIntegrationMCPReaderKeyReadOnly(t *testing.T) {
	t.Setenv("READONLY", "1")
	env := newReaderKeyEnv(t)
	if r := env.send("POST", readerKeyPath, env.k1, "jia", newKeyBody); r.status != http.StatusServiceUnavailable || !strings.Contains(r.Message, "维护") {
		t.Fatalf("new key: %d %s", r.status, r.raw)
	}
	k, err := env.uc.Create(env.ctx, domain.MCPReader{KBID: env.k1.ID, AuthID: env.auth["jia"], WecomUserID: "jia"}, &domain.MCPReaderKeyCreateReq{Name: "x"})
	env.must(err)
	if r := env.send("POST", readerKeyPath+"/revoke", env.k1, "jia", `{"id":"`+k.ID+`"}`); !r.Success {
		t.Fatalf("revoke: %s", r.raw)
	}
}

// lockedBuffer collects logs of several goroutines.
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
