//go:build integration

package share

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"

	"github.com/chaitin/panda-wiki/consts"
	"github.com/chaitin/panda-wiki/domain"
	v1 "github.com/chaitin/panda-wiki/handler/v1"
	"github.com/chaitin/panda-wiki/log"
	pgrepo "github.com/chaitin/panda-wiki/repo/pg"
	"github.com/chaitin/panda-wiki/store/cache"
	"github.com/chaitin/panda-wiki/store/cache/cachetest"
	"github.com/chaitin/panda-wiki/usecase"
)

// Share links (docs/adr/ADR-0002-external-share-links.md) on the fixed data
// of accessEnv: K1 asks for a login, so whatever an outside visitor sees
// there comes through the link alone.
//
//	PW_IT_PG_DSN=... go test -tags integration ./handler/share -run IntegrationShareLink

// syncBuffer collects the log of the share link routes.
type syncBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (s *syncBuffer) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.Write(p)
}

func (s *syncBuffer) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.String()
}

type shareLinkEnv struct {
	*fileEnv
	// uc: the usecase of the share link routes (the attachment route has
	// env.shareLinks: another instance, as on two servers)
	uc   *usecase.ShareLinkUsecase
	logs *syncBuffer
	// releases: seconds added to the time of each new release, so the
	// newest is always the latest
	releases int
}

const consoleDoc2 = "doc2" // document management of K1 as well

func newShareLinkEnv(t *testing.T) *shareLinkEnv {
	t.Helper()
	env := &shareLinkEnv{fileEnv: newFileEnv(t), logs: &syncBuffer{}, releases: 5}
	lg := &log.Logger{Logger: slog.New(slog.NewTextHandler(env.logs, &slog.HandlerOptions{Level: slog.LevelDebug}))}
	db := env.db
	env.uc = usecase.NewShareLinkUsecase(pgrepo.NewShareLinkRepo(db, lg), env.repo, env.nodes, pgrepo.NewNavRepository(db, lg),
		pgrepo.NewUserRepository(db, lg), env.kbs, pgrepo.NewUserAccessRepository(db, lg), env.rdb, env.cfg, lg)
	NewShareLinkHandler(env.e, env.base, lg, env.uc)
	v1.NewShareLinkHandler(env.e, env.base, lg, env.consoleAuth, env.uc)

	u := &domain.User{ID: uuid.NewString(), Account: "it-doc2-" + env.tag, Role: consts.UserRoleUser, CreatedAt: time.Now(), LastAccess: time.Now()}
	env.must(db.Create(u).Error)
	env.users[consoleDoc2] = u.ID
	env.must(db.Create(&domain.KBUsers{KBId: env.k1.ID, UserId: u.ID, Perm: consts.UserKBPermissionDocManage, CreatedAt: time.Now()}).Error)

	kbIDs := []string{env.k1.ID, env.k2.ID, env.k0.ID}
	t.Cleanup(func() {
		for _, m := range []any{&domain.ShareLinkVisit{}, &domain.ShareLink{}, &domain.ShareLinkSetting{}, &domain.ShareLinkAudit{}} {
			db.Where("kb_id IN ?", kbIDs).Delete(m)
		}
	})
	return env
}

// call sends a console request as role.
func (env *shareLinkEnv) call(role, method, target string, body any) pwResp {
	env.t.Helper()
	b := ""
	if body != nil {
		raw, err := json.Marshal(body)
		env.must(err)
		b = string(raw)
	}
	rec, _ := env.console(env.bearer(role), method, target, b)
	var r pwResp
	_ = json.Unmarshal(rec.Body.Bytes(), &r)
	if rec.Code != http.StatusOK && r.Message == "" {
		r.Message = fmt.Sprintf("HTTP %d", rec.Code)
	}
	return r
}

func (env *shareLinkEnv) ok(what string, r pwResp, v any) {
	env.t.Helper()
	if !r.Success {
		env.t.Fatalf("%s: %s", what, r.Message)
	}
	if v != nil {
		env.must(json.Unmarshal(r.Data, v))
	}
}

func (env *shareLinkEnv) refused(what string, r pwResp, message string) {
	env.t.Helper()
	if r.Success || !strings.Contains(r.Message, message) {
		env.t.Errorf("%s: want refused with %q, got success %v %q", what, message, r.Success, r.Message)
	}
}

func (env *shareLinkEnv) switchOn(role string, kb *domain.KnowledgeBase, on bool) {
	env.t.Helper()
	env.ok("switch", env.call(role, http.MethodPut, "/api/v1/share_link/setting", map[string]any{"kb_id": kb.ID, "enabled": on}), nil)
}

// link is the request to create a link: 7 days with a password unless
// changed.
func link(kb *domain.KnowledgeBase, nodeID string, change func(m map[string]any)) map[string]any {
	m := map[string]any{"kb_id": kb.ID, "node_id": nodeID, "expires_at": time.Now().Add(7 * 24 * time.Hour).UTC().Format(time.RFC3339),
		"access": "password", "password": "it-pass-1"}
	if change != nil {
		change(m)
	}
	return m
}

func anonymous(m map[string]any) { m["access"], m["password"] = "anonymous", "" }

func (env *shareLinkEnv) create(role string, req map[string]any) domain.CreateShareLinkResp {
	env.t.Helper()
	var resp domain.CreateShareLinkResp
	env.ok("create", env.call(role, http.MethodPost, "/api/v1/share_link", req), &resp)
	return resp
}

// release publishes the drafts of labels as the newest release of kb.
func (env *shareLinkEnv) release(kb *domain.KnowledgeBase, labels ...string) {
	env.t.Helper()
	ids := make([]string, len(labels))
	for i, l := range labels {
		ids[i] = env.node[l]
	}
	if len(ids) > 0 {
		_, err := env.nodes.CreateNodeReleases(env.ctx, kb.ID, env.users[consoleDoc], ids)
		env.must(err)
	}
	env.releases++
	env.must(env.kbs.CreateKBRelease(env.ctx, &domain.KBRelease{ID: uuid.NewString(), KBID: kb.ID, Tag: uuid.NewString()[:8], Message: "m",
		CreatedAt: time.Now().Add(time.Duration(env.releases) * time.Second)}))
}

// visitor is a browser of someone outside: its own cookies and address.
type visitor struct {
	ip      string
	ua      string
	cookies map[string]*http.Cookie
}

func newVisitor(ip string) *visitor {
	return &visitor{ip: ip, ua: "Mozilla/5.0 (Windows NT 10.0) AppleWebKit/537.36 Chrome/120.0 Safari/537.36", cookies: map[string]*http.Cookie{}}
}

// send sends a request of v through the site of kb with the token.
func (env *shareLinkEnv) send(v *visitor, kb *domain.KnowledgeBase, token, method, target, body string) *httptest.ResponseRecorder {
	env.t.Helper()
	var req *http.Request
	if body == "" {
		req = httptest.NewRequest(method, target, nil)
	} else {
		req = httptest.NewRequest(method, target, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
	}
	if kb != nil {
		req.Header.Set("X-KB-ID", kb.ID)
	}
	if token != "" {
		req.Header.Set(domain.HeaderShareToken, token)
	}
	req.Header.Set("User-Agent", v.ua)
	req.RemoteAddr = v.ip + ":4000"
	for _, c := range v.cookies {
		req.AddCookie(c)
	}
	rec := httptest.NewRecorder()
	env.e.ServeHTTP(rec, req)
	for _, c := range rec.Result().Cookies() {
		if c.MaxAge < 0 {
			delete(v.cookies, c.Name)
		} else {
			v.cookies[c.Name] = c
		}
	}
	return rec
}

func decodeResp(rec *httptest.ResponseRecorder) pwResp {
	var r pwResp
	_ = json.Unmarshal(rec.Body.Bytes(), &r)
	return r
}

func (env *shareLinkEnv) open(v *visitor, kb *domain.KnowledgeBase, token string) (pwResp, domain.ShareLinkOpenResp) {
	env.t.Helper()
	r := decodeResp(env.send(v, kb, token, http.MethodPost, "/share/v1/link/open", ""))
	var o domain.ShareLinkOpenResp
	if r.Success {
		env.must(json.Unmarshal(r.Data, &o))
	}
	return r, o
}

func (env *shareLinkEnv) verify(v *visitor, kb *domain.KnowledgeBase, token, password string) *httptest.ResponseRecorder {
	env.t.Helper()
	b, _ := json.Marshal(domain.ShareLinkVerifyReq{Password: password})
	return env.send(v, kb, token, http.MethodPost, "/share/v1/link/verify", string(b))
}

func (env *shareLinkEnv) read(v *visitor, kb *domain.KnowledgeBase, token, id string) pwResp {
	env.t.Helper()
	return decodeResp(env.send(v, kb, token, http.MethodGet, "/share/v1/link/node?id="+id, ""))
}

// wantCode: refused with code, and nothing of labels in the answer.
func (env *shareLinkEnv) wantCode(what string, r pwResp, code int, labels ...string) {
	env.t.Helper()
	if r.Success || r.Code != code {
		env.t.Errorf("%s: want code %d, got success %v code %d %q", what, code, r.Success, r.Code, r.Message)
	}
	env.assertNone(what, string(r.Data)+r.Message, labels...)
}

func (env *shareLinkEnv) wantDoc(what string, r pwResp, label string) {
	env.t.Helper()
	var n domain.ShareLinkNodeResp
	if !r.Success || json.Unmarshal(r.Data, &n) != nil || n.ID != env.node[label] || !strings.Contains(n.Content, mk(env.tag, label, "content")) {
		env.t.Errorf("%s: want %s, got %v %d %q %s", what, label, r.Success, r.Code, r.Message, r.Data)
	}
}

func treeIDs(nodes []*domain.ShareLinkTreeNode) map[string]bool {
	out := map[string]bool{}
	var walk func([]*domain.ShareLinkTreeNode)
	walk = func(list []*domain.ShareLinkTreeNode) {
		for _, n := range list {
			out[n.ID] = true
			walk(n.Children)
		}
	}
	walk(nodes)
	return out
}

func (env *shareLinkEnv) row(id string) domain.ShareLink {
	env.t.Helper()
	var l domain.ShareLink
	env.must(env.db.Where("id = ?", id).First(&l).Error)
	return l
}

// TestIntegrationShareLinkVisitor: what an outside visitor gets through a
// link, and everything that ends it.
func TestIntegrationShareLinkVisitor(t *testing.T) {
	env := newShareLinkEnv(t)
	k1, k2 := env.k1, env.k2

	// off by default: nobody creates a link
	env.refused("switch off", env.call(consoleDoc, http.MethodPost, "/api/v1/share_link", link(k1, env.node["D"], nil)), domain.ErrShareLinkOff.Error())
	env.switchOn(consoleFull, k1, true)
	env.switchOn(consoleK2, k2, true)

	folder := env.create(consoleDoc, link(k1, env.node["F"], nil))
	doc := env.create(consoleDoc, link(k1, env.node["D"], anonymous))
	other := env.create(consoleK2, link(k2, env.node["K2D"], anonymous))
	// 7 days: not "expiring" yet (3 days, domain.ShareLinkExpiringSoon)
	if folder.Password != "it-pass-1" || doc.Password != "" || folder.Status != domain.ShareLinkStatusActive {
		t.Fatalf("created: %+v / %+v", folder, doc)
	}

	t.Run("the token", func(t *testing.T) {
		for _, l := range []domain.CreateShareLinkResp{folder, doc, other} {
			if !domain.ValidShareLinkToken(l.Token) || len(l.Token) != 43 || strings.Contains(l.Token, l.NodeID) || strings.Contains(l.Token, l.ID) {
				t.Errorf("token %q of %s", l.Token, l.NodeID)
			}
			// stored as its hash and sealed; the password likewise
			r := env.row(l.ID)
			for _, col := range []string{r.TokenHash, r.TokenCipher, r.PasswordHash, r.PasswordCipher, r.TokenPrefix} {
				if strings.Contains(col, l.Token) || (l.Password != "" && strings.Contains(col, l.Password)) {
					t.Errorf("a column holds the token or the password: %q", col)
				}
			}
			if r.TokenPrefix != l.Token[:domain.ShareLinkTokenPrefixLen] || r.TokenHash != domain.ShareLinkTokenHash(l.Token) {
				t.Errorf("prefix %q hash %q", r.TokenPrefix, r.TokenHash)
			}
		}
		// guessing: another token, one character changed, the id of the
		// link or of the node, malformed ones
		v := newVisitor("198.51.100.1")
		fresh, err := domain.NewShareLinkToken()
		env.must(err)
		changed := []byte(doc.Token)
		changed[10] ^= 1
		if changed[10] == '-' || changed[10] == '_' {
			changed[10] = 'a'
		}
		for _, tok := range []string{fresh, string(changed), doc.ID, env.node["D"], doc.Token + "a", doc.Token[:42], "", "../" + doc.Token[3:]} {
			r, _ := env.open(v, k1, tok)
			env.wantCode("token "+tok, r, domain.ErrCodeShareLinkNotFound.Code, "D")
			env.wantCode("node with token "+tok, env.read(v, k1, tok, env.node["D"]), domain.ErrCodeShareLinkNotFound.Code, "D")
		}
		// through the site of another knowledge base
		r, _ := env.open(v, k2, doc.Token)
		env.wantCode("other site", r, domain.ErrCodeShareLinkNotFound.Code, "D")
		env.wantCode("other site node", env.read(v, k2, doc.Token, env.node["D"]), domain.ErrCodeShareLinkNotFound.Code, "D")
		r, _ = env.open(v, nil, doc.Token)
		env.wantCode("no site", r, domain.ErrCodeShareLinkNotFound.Code, "D")
	})

	t.Run("anonymous document", func(t *testing.T) {
		v := newVisitor("198.51.100.2")
		rec := env.send(v, k1, doc.Token, http.MethodPost, "/share/v1/link/open", "")
		if rec.Header().Get("Cache-Control") != "no-store" || !strings.Contains(rec.Header().Get("X-Robots-Tag"), "noindex") {
			t.Errorf("headers %v", rec.Header())
		}
		var o domain.ShareLinkOpenResp
		r := decodeResp(rec)
		if !r.Success || json.Unmarshal(r.Data, &o) != nil || o.NeedPassword || o.RootID != env.node["D"] || o.RootType != domain.NodeTypeDocument || len(o.Tree) != 0 {
			t.Fatalf("open: %s", rec.Body)
		}
		c := v.cookies[domain.ShareLinkCookieName(doc.ID)]
		if c == nil || !c.HttpOnly || c.SameSite != http.SameSiteLaxMode || c.Path != "/" || c.MaxAge <= 0 || c.MaxAge > int(domain.ShareLinkSessionTTL.Seconds()) {
			t.Fatalf("session cookie %+v", c)
		}
		if strings.Contains(c.Value, doc.Token) {
			t.Error("the session cookie holds the token")
		}
		for _, ck := range rec.Result().Cookies() {
			if ck.Name == domain.SessionName {
				t.Error("the share link wrote the session of the front-end login")
			}
		}
		env.wantDoc("D", env.read(v, k1, doc.Token, env.node["D"]), "D")
		// nothing else of the knowledge base, whatever the id
		for _, l := range []string{"F", "FD", "R", "C", "V", "A", "L", "HD", "BE", "P"} {
			env.wantCode("other node "+l, env.read(v, k1, doc.Token, env.node[l]), domain.ErrCodeShareLinkOutOfScope.Code, l)
		}
		env.wantCode("node of K2", env.read(v, k1, doc.Token, env.node["K2D"]), domain.ErrCodeShareLinkOutOfScope.Code, "K2D")
		env.wantCode("no id", env.read(v, k1, doc.Token, ""), domain.ErrCodeShareLinkOutOfScope.Code)
		// without the token, the session alone opens nothing
		env.wantCode("session without token", env.read(v, k1, "", env.node["D"]), domain.ErrCodeShareLinkNotFound.Code, "D")
	})

	t.Run("the session is no front-end login", func(t *testing.T) {
		v := newVisitor("198.51.100.3")
		env.open(v, k1, doc.Token)
		// the share session and which link is being read (pw_slv), nothing
		// of the front-end login
		if len(v.cookies) != 2 || v.cookies[domain.ShareLinkViewingCookie] == nil || v.cookies[domain.ShareLinkCookieName(doc.ID)] == nil {
			t.Fatalf("cookies %v", v.cookies)
		}
		for _, target := range []string{
			"/share/v1/node/detail?id=" + env.node["D"], "/share/v1/node/list",
			"/share/v1/comment/list?id=" + env.node["D"], "/share/v1/nav/list",
		} {
			rec := env.send(v, k1, doc.Token, http.MethodGet, target, "")
			env.assertNone(target, rec.Body.String(), "D", "F", "FD")
			if rec.Code == http.StatusOK && decodeResp(rec).Success {
				t.Errorf("%s: answered for the share session: %s", target, rec.Body)
			}
		}
		// a front-end login of K1 does not see more through a link
		jia := newVisitor("198.51.100.4")
		for _, c := range env.cookies["jia"] {
			jia.cookies[c.Name] = c
		}
		for name, c := range v.cookies {
			jia.cookies[name] = c
		}
		env.wantCode("logged in, R through link", env.read(jia, k1, doc.Token, env.node["R"]), domain.ErrCodeShareLinkOutOfScope.Code, "R")
	})

	t.Run("folder with a password", func(t *testing.T) {
		v := newVisitor("198.51.100.5")
		r, o := env.open(v, k1, folder.Token)
		if !r.Success || !o.NeedPassword || o.Name != "" || o.RootID != "" || len(o.Tree) != 0 {
			t.Fatalf("before the password: %+v", o)
		}
		env.assertNone("before the password", string(r.Data), "F", "FD", "R", "V")
		if len(v.cookies) != 0 {
			t.Errorf("a session before the password: %v", v.cookies)
		}
		env.wantCode("node before the password", env.read(v, k1, folder.Token, env.node["FD"]), domain.ErrCodeShareLinkNeedPassword.Code, "FD")
		rec := env.verify(v, k1, folder.Token, "wrong-pass")
		env.wantCode("wrong password", decodeResp(rec), domain.ErrCodeShareLinkWrongPassword.Code, "F")
		if len(v.cookies) != 0 {
			t.Errorf("a session after a wrong password: %v", v.cookies)
		}
		if rec := env.verify(v, k1, folder.Token, folder.Password); !decodeResp(rec).Success || v.cookies[domain.ShareLinkCookieName(folder.ID)] == nil {
			t.Fatalf("verify: %s", rec.Body)
		}
		r, o = env.open(v, k1, folder.Token)
		ids := treeIDs(o.Tree)
		if !r.Success || o.NeedPassword || o.RootID != env.node["F"] || o.RootType != domain.NodeTypeFolder || !ids[env.node["FD"]] || len(ids) != 1 {
			t.Fatalf("open: %s", r.Data)
		}
		// R (only for a group) and V (visible, not visitable by everybody)
		// are not shown, not even their names
		env.assertNone("tree", string(r.Data), "R", "V", "D", "C")
		env.wantDoc("FD", env.read(v, k1, folder.Token, env.node["FD"]), "FD")
		var f domain.ShareLinkNodeResp
		env.ok("folder", env.read(v, k1, folder.Token, env.node["F"]), &f)
		if f.Content != "" || len(f.Children) != 1 || f.Children[0].ID != env.node["FD"] {
			t.Errorf("folder: %+v", f)
		}
		for _, l := range []string{"R", "V", "D", "C", "H", "HD", "K2D"} {
			env.wantCode("out of scope "+l, env.read(v, k1, folder.Token, env.node[l]), domain.ErrCodeShareLinkOutOfScope.Code, l)
		}
		// the session of the folder opens no other link: not one of the
		// same knowledge base, nor one named like that link
		pw2 := env.create(consoleDoc, link(k1, env.node["FD"], func(m map[string]any) { m["password"] = "it-pass-2" }))
		env.wantCode("session of another link", env.read(v, k1, pw2.Token, env.node["FD"]), domain.ErrCodeShareLinkNeedPassword.Code, "FD")
		forged := newVisitor("198.51.100.6")
		name := domain.ShareLinkCookieName(pw2.ID)
		forged.cookies[name] = &http.Cookie{Name: name, Value: v.cookies[domain.ShareLinkCookieName(folder.ID)].Value}
		env.wantCode("renamed session", env.read(forged, k1, pw2.Token, env.node["FD"]), domain.ErrCodeShareLinkNeedPassword.Code, "FD")
		forged.cookies[name] = &http.Cookie{Name: name, Value: "1.9999999999.abc"}
		env.wantCode("made-up session", env.read(forged, k1, pw2.Token, env.node["FD"]), domain.ErrCodeShareLinkNeedPassword.Code, "FD")
	})

	t.Run("wrong passwords", func(t *testing.T) {
		locked := env.create(consoleDoc, link(k1, env.node["D"], func(m map[string]any) { m["password"] = "it-locked-1" }))
		a, b := newVisitor("203.0.113.10"), newVisitor("203.0.113.11")
		for i := 0; i < domain.ShareLinkClientFailures; i++ {
			env.wantCode("wrong", decodeResp(env.verify(a, k1, locked.Token, fmt.Sprintf("wrong-%d", i))), domain.ErrCodeShareLinkWrongPassword.Code)
		}
		rec := env.verify(a, k1, locked.Token, "it-locked-1")
		if rec.Code != http.StatusTooManyRequests || rec.Header().Get("Retry-After") == "" || decodeResp(rec).Code != domain.ErrCodeShareLinkTooMany.Code || len(a.cookies) != 0 {
			t.Fatalf("after %d wrong ones: %d %v %s", domain.ShareLinkClientFailures, rec.Code, rec.Header(), rec.Body)
		}
		// another address is not held up by it
		if rec := env.verify(b, k1, locked.Token, "it-locked-1"); !decodeResp(rec).Success {
			t.Fatalf("another address: %s", rec.Body)
		}
		// nor another link from the same address
		if rec := env.verify(a, k1, folder.Token, folder.Password); !decodeResp(rec).Success {
			t.Fatalf("another link: %s", rec.Body)
		}
		// many addresses together: then the link waits for everybody
		for i := 0; i < domain.ShareLinkLinkFailures/domain.ShareLinkClientFailures; i++ {
			c := newVisitor(fmt.Sprintf("203.0.113.%d", 20+i))
			for j := 0; j < domain.ShareLinkClientFailures; j++ {
				env.verify(c, k1, locked.Token, "nope-nope")
			}
		}
		if rec := env.verify(newVisitor("203.0.113.99"), k1, locked.Token, "it-locked-1"); rec.Code != http.StatusTooManyRequests {
			t.Errorf("after %d wrong ones of the link: %d %s", domain.ShareLinkLinkFailures, rec.Code, rec.Body)
		}
		// recorded: counted on the link and listed with the address
		env.uc.FlushVisits()
		if r := env.row(locked.ID); r.PasswordFailures != int64(domain.ShareLinkLinkFailures) || r.VisitCount != 0 {
			t.Errorf("failures %d, visits %d", r.PasswordFailures, r.VisitCount)
		}
		var visits domain.ShareLinkVisitsResp
		env.ok("visits", env.call(consoleFull, http.MethodGet, "/api/v1/share_link/visits?kb_id="+k1.ID+"&id="+locked.ID+"&page=1&per_page=100", nil), &visits)
		if visits.Total != int64(domain.ShareLinkLinkFailures) || len(visits.Data) == 0 || visits.Data[0].Kind != domain.ShareLinkVisitWrongPassword || visits.Data[0].IP == "" {
			t.Errorf("visits: %d %s", visits.Total, env.call(consoleFull, http.MethodGet, "/api/v1/share_link/visits?kb_id="+k1.ID+"&id="+locked.ID, nil).Data)
		}
		// the store of the counters is down: refused, never let through
		env.mr.SetError("down")
		rec = env.verify(newVisitor("203.0.113.100"), k1, folder.Token, folder.Password)
		env.mr.SetError("")
		if decodeResp(rec).Success || len(rec.Result().Cookies()) > 0 {
			t.Errorf("counters down: %d %s", rec.Code, rec.Body)
		}
	})

	t.Run("changes end sessions", func(t *testing.T) {
		l := env.create(consoleDoc, link(k1, env.node["FD"], func(m map[string]any) { m["password"] = "it-change-1" }))
		v := newVisitor("198.51.100.20")
		if !decodeResp(env.verify(v, k1, l.Token, "it-change-1")).Success {
			t.Fatal("verify")
		}
		update := func(change func(m map[string]any)) {
			t.Helper()
			m := map[string]any{"kb_id": k1.ID, "id": l.ID, "expires_at": time.Now().Add(48 * time.Hour).UTC().Format(time.RFC3339), "access": "password"}
			if change != nil {
				change(m)
			}
			env.ok("update", env.call(consoleDoc, http.MethodPost, "/api/v1/share_link/update", m), nil)
		}
		// another expiry only: the session stays
		update(nil)
		env.wantDoc("expiry changed", env.read(v, k1, l.Token, env.node["FD"]), "FD")
		// another password: ended at once
		update(func(m map[string]any) { m["password"] = "it-change-2" })
		env.wantCode("password changed", env.read(v, k1, l.Token, env.node["FD"]), domain.ErrCodeShareLinkNeedPassword.Code, "FD")
		env.wantCode("old password", decodeResp(env.verify(v, k1, l.Token, "it-change-1")), domain.ErrCodeShareLinkWrongPassword.Code)
		if !decodeResp(env.verify(v, k1, l.Token, "it-change-2")).Success {
			t.Fatal("new password")
		}
		env.wantDoc("new password", env.read(v, k1, l.Token, env.node["FD"]), "FD")
		// disabled: nobody, whatever the session
		env.ok("disable", env.call(consoleDoc, http.MethodPost, "/api/v1/share_link/disable", map[string]any{"kb_id": k1.ID, "ids": []string{l.ID}}), nil)
		r, _ := env.open(v, k1, l.Token)
		env.wantCode("disabled", r, domain.ErrCodeShareLinkDisabled.Code, "FD")
		env.wantCode("disabled node", env.read(v, k1, l.Token, env.node["FD"]), domain.ErrCodeShareLinkDisabled.Code, "FD")
		env.wantCode("disabled verify", decodeResp(env.verify(newVisitor("198.51.100.21"), k1, l.Token, "it-change-2")), domain.ErrCodeShareLinkDisabled.Code)
		// enabled again: the sessions from before stay ended
		env.ok("enable", env.call(consoleDoc, http.MethodPost, "/api/v1/share_link/enable", map[string]any{"kb_id": k1.ID, "id": l.ID}), nil)
		if _, o := env.open(v, k1, l.Token); !o.NeedPassword {
			t.Error("enabled again: the old session still works")
		}
		// expired
		if !decodeResp(env.verify(v, k1, l.Token, "it-change-2")).Success {
			t.Fatal("verify again")
		}
		env.must(env.db.Model(&domain.ShareLink{}).Where("id = ?", l.ID).Update("expires_at", time.Now().Add(-time.Minute)).Error)
		r, _ = env.open(v, k1, l.Token)
		env.wantCode("expired", r, domain.ErrCodeShareLinkExpired.Code, "FD")
		env.wantCode("expired node", env.read(v, k1, l.Token, env.node["FD"]), domain.ErrCodeShareLinkExpired.Code, "FD")
		// anonymous now, for two more days
		update(anonymous)
		r, o := env.open(newVisitor("198.51.100.22"), k1, l.Token)
		if !r.Success || o.NeedPassword || o.RootID != env.node["FD"] {
			t.Errorf("anonymous: %s", r.Data)
		}
	})

	t.Run("the switch of the knowledge base", func(t *testing.T) {
		v := newVisitor("198.51.100.30")
		env.verify(v, k1, folder.Token, folder.Password)
		env.wantDoc("before", env.read(v, k1, folder.Token, env.node["FD"]), "FD")
		env.switchOn(consoleFull, k1, false)
		for _, tok := range []string{folder.Token, doc.Token} {
			r, _ := env.open(v, k1, tok)
			env.wantCode("switched off", r, domain.ErrCodeShareLinkDisabled.Code, "F", "D")
		}
		env.wantCode("switched off node", env.read(v, k1, folder.Token, env.node["FD"]), domain.ErrCodeShareLinkDisabled.Code, "FD")
		env.refused("create while off", env.call(consoleDoc, http.MethodPost, "/api/v1/share_link", link(k1, env.node["D"], nil)), domain.ErrShareLinkOff.Error())
		// the links of K2 go on
		if r, _ := env.open(v, k2, other.Token); !r.Success {
			t.Errorf("K2: %s", r.Message)
		}
		env.switchOn(consoleFull, k1, true)
		env.wantDoc("switched on again", env.read(v, k1, folder.Token, env.node["FD"]), "FD")
		// the site closed: like the switch
		closed := k1.AccessSettings
		closed.IsForbidden = true
		env.must(env.db.Model(&domain.KnowledgeBase{}).Where("id = ?", k1.ID).Update("access_settings", closed).Error)
		env.wantCode("site closed", env.read(v, k1, folder.Token, env.node["FD"]), domain.ErrCodeShareLinkDisabled.Code, "FD")
		env.must(env.db.Model(&domain.KnowledgeBase{}).Where("id = ?", k1.ID).Update("access_settings", k1.AccessSettings).Error)
		env.wantDoc("site open again", env.read(v, k1, folder.Token, env.node["FD"]), "FD")
	})

	t.Run("nothing secret in the log", func(t *testing.T) {
		logs := env.logs.String()
		for _, l := range []domain.CreateShareLinkResp{folder, doc, other} {
			if strings.Contains(logs, l.Token) || strings.Contains(logs, l.Token[:12]) {
				t.Errorf("the log holds the token of %s", l.NodeID)
			}
			if !strings.Contains(logs, l.TokenPrefix) {
				t.Errorf("the log does not tell link %s apart", l.ID)
			}
		}
		for _, pw := range []string{"it-pass-1", "it-pass-2", "it-locked-1", "it-change-1", "it-change-2", "wrong-pass", "nope-nope"} {
			if strings.Contains(logs, pw) {
				t.Errorf("the log holds the password %q", pw)
			}
		}
	})
}

// setPerms changes the permissions of a node as an edit in the console
// leaves them (the console asks again before widening them).
func (env *shareLinkEnv) setPerms(id string, p domain.NodePermissions) {
	env.t.Helper()
	env.must(env.db.Model(&domain.Node{ID: id}).Select("permissions").Updates(&domain.Node{Permissions: p}).Error)
}

// TestIntegrationShareLinkContent: what a link shows follows the published
// tree and the permissions, from the next request on.
func TestIntegrationShareLinkContent(t *testing.T) {
	env := newShareLinkEnv(t)
	k1 := env.k1
	env.switchOn(consoleFull, k1, true)
	folder := env.create(consoleDoc, link(k1, env.node["F"], anonymous))
	v := newVisitor("198.51.100.40")
	tree := func() map[string]bool {
		t.Helper()
		r, o := env.open(v, k1, folder.Token)
		if !r.Success {
			t.Fatalf("open: %s", r.Message)
		}
		return treeIDs(o.Tree)
	}
	setPerms := func(label string, p domain.NodePermissions) {
		t.Helper()
		env.setPerms(env.node[label], p)
	}
	create := func(nodeID string, change func(m map[string]any)) pwResp {
		return env.call(consoleDoc, http.MethodPost, "/api/v1/share_link", link(k1, nodeID, change))
	}

	t.Run("what may be shared", func(t *testing.T) {
		var p domain.ShareLinkPreviewResp
		env.ok("preview F", env.call(consoleDoc, http.MethodGet, "/api/v1/share_link/preview?kb_id="+k1.ID+"&node_id="+env.node["F"], nil), &p)
		if !p.Shareable || p.VisibleDocs != 1 || p.ExcludedDocs != 2 {
			t.Errorf("F: %+v", p)
		}
		// closed: nobody; open only to some members: not by document
		// management (TestIntegrationShareLinkPartial)
		for l, reason := range map[string]error{"C": domain.ErrShareLinkRestricted, "L": domain.ErrShareLinkRestricted, "H": domain.ErrShareLinkRestricted,
			"HD": domain.ErrShareLinkRestricted, "R": domain.ErrShareLinkPartialRight, "V": domain.ErrShareLinkPartialRight,
			"A": domain.ErrShareLinkPartialRight, "BE": domain.ErrShareLinkPartialRight, "P": domain.ErrShareLinkPartialRight} {
			env.ok("preview "+l, env.call(consoleDoc, http.MethodGet, "/api/v1/share_link/preview?kb_id="+k1.ID+"&node_id="+env.node[l], nil), &p)
			if p.Shareable || p.Reason != reason.Error() {
				t.Errorf("%s: %+v", l, p)
			}
			env.refused("create "+l, create(env.node[l], nil), reason.Error())
		}
		draft := env.document(k1, "draft only", "<p>x</p>", perms(pOpen, pOpen, pOpen), true)
		env.refused("draft", create(draft, nil), domain.ErrShareLinkUnpublished.Error())
		// a node of another knowledge base, by its id
		env.refused("node of K2", create(env.node["K2D"], nil), domain.ErrShareLinkNodeNotFound.Error())
		// bad requests
		env.refused("short password", create(env.node["D"], func(m map[string]any) { m["password"] = "12345" }), domain.ErrShareLinkPassword.Error())
		env.refused("in the past", create(env.node["D"], func(m map[string]any) {
			m["expires_at"] = time.Now().Add(-time.Hour).UTC().Format(time.RFC3339)
		}), domain.ErrShareLinkExpiry.Error())
		env.refused("both", create(env.node["D"], func(m map[string]any) { m["permanent"] = true }), domain.ErrShareLinkExpiryChoice.Error())
		openForever := func(m map[string]any) { anonymous(m); delete(m, "expires_at"); m["permanent"] = true }
		env.refused("permanent and anonymous", create(env.node["D"], openForever), domain.ErrShareLinkConfirmOpen.Error())
		l := env.create(consoleDoc, link(k1, env.node["D"], func(m map[string]any) { openForever(m); m["confirm_open"] = true }))
		if l.ExpiresAt != nil || !l.Permanent || l.Access != domain.ShareLinkAccessAnonymous {
			t.Errorf("permanent and anonymous: %+v", l)
		}
	})

	t.Run("only the published version", func(t *testing.T) {
		img := env.file(k1)
		env.draft(k1, "FD", img) // not published
		r := env.read(v, k1, folder.Token, env.node["FD"])
		env.wantDoc("draft not shown", r, "FD")
		if strings.Contains(string(r.Data), img) {
			t.Error("the draft is shown")
		}
		env.release(k1, "FD")
		if r = env.read(v, k1, folder.Token, env.node["FD"]); !strings.Contains(string(r.Data), img) {
			t.Errorf("the new version is not shown: %s", r.Data)
		}
	})

	t.Run("documents published below the folder later", func(t *testing.T) {
		later := env.document(k1, "later-"+env.tag, "<p>later-"+env.tag+"</p>", perms(pOpen, pOpen, pOpen), true)
		env.must(env.db.Model(&domain.Node{}).Where("id = ?", later).Update("parent_id", env.node["F"]).Error)
		if tree()[later] {
			t.Fatal("shown before it is published")
		}
		env.wantCode("not published", env.read(v, k1, folder.Token, later), domain.ErrCodeShareLinkOutOfScope.Code)
		env.release(k1, later)
		if !tree()[later] {
			t.Fatal("not shown once published")
		}
		if r := env.read(v, k1, folder.Token, later); !r.Success || !strings.Contains(string(r.Data), "later-"+env.tag) {
			t.Errorf("published later: %s", r.Data)
		}
		// moved out of the folder: gone at once, and once that is published
		env.must(env.nodeUC.MoveNode(env.ctx, &domain.MoveNodeReq{ID: later, KbID: k1.ID, ParentID: ""}))
		if tree()[later] {
			t.Error("moved out, not published: still shown")
		}
		env.wantCode("moved out, not published", env.read(v, k1, folder.Token, later), domain.ErrCodeShareLinkOutOfScope.Code)
		env.release(k1, later)
		if tree()[later] {
			t.Error("moved out and published: still shown")
		}
		env.wantCode("moved out", env.read(v, k1, folder.Token, later), domain.ErrCodeShareLinkOutOfScope.Code)
		// and back in
		env.must(env.nodeUC.MoveNode(env.ctx, &domain.MoveNodeReq{ID: later, KbID: k1.ID, ParentID: env.node["F"]}))
		env.release(k1, later)
		if !tree()[later] {
			t.Error("moved back in: not shown")
		}
		// deleted: gone at once
		_, err := env.nodes.Delete(env.ctx, k1.ID, []string{later})
		env.must(err)
		if tree()[later] {
			t.Error("deleted: still shown")
		}
		env.wantCode("deleted", env.read(v, k1, folder.Token, later), domain.ErrCodeShareLinkOutOfScope.Code)
	})

	t.Run("a link to a document that is gone", func(t *testing.T) {
		gone := env.document(k1, "gone-"+env.tag, "<p>gone-"+env.tag+"</p>", perms(pOpen, pOpen, pOpen), false)
		l := env.create(consoleDoc, link(k1, gone, anonymous))
		if r, _ := env.open(v, k1, l.Token); !r.Success {
			t.Fatalf("open: %s", r.Message)
		}
		// no longer in the latest release
		var latest domain.KBRelease
		env.must(env.db.Where("kb_id = ?", k1.ID).Order("created_at DESC").First(&latest).Error)
		env.must(env.db.Where("release_id = ? AND node_id = ?", latest.ID, gone).Delete(&domain.KBReleaseNodeRelease{}).Error)
		r, _ := env.open(v, k1, l.Token)
		env.wantCode("unpublished", r, domain.ErrCodeShareLinkUnavailable.Code)
		if strings.Contains(r.Message+string(r.Data), "gone-"+env.tag) {
			t.Error("the title of what is gone")
		}
		env.wantCode("unpublished node", env.read(v, k1, l.Token, gone), domain.ErrCodeShareLinkUnavailable.Code)
		// deleted
		l2 := env.create(consoleDoc, link(k1, env.node["D"], anonymous))
		_, err := env.nodes.Delete(env.ctx, k1.ID, []string{env.node["D"]})
		env.must(err)
		r, _ = env.open(v, k1, l2.Token)
		env.wantCode("deleted", r, domain.ErrCodeShareLinkUnavailable.Code, "D")
		var list domain.ShareLinkListResp
		env.ok("list", env.call(consoleDoc, http.MethodGet, "/api/v1/share_link/list?kb_id="+k1.ID+"&status=unavailable&page=1&per_page=50", nil), &list)
		if list.Total != 3 { // with the permanent one of D above
			t.Errorf("unavailable: %d", list.Total)
		}
	})

	t.Run("permissions, from the next request on", func(t *testing.T) {
		if !tree()[env.node["FD"]] {
			t.Fatal("FD")
		}
		setPerms("FD", perms(pOpen, pPartial, pOpen))
		if tree()[env.node["FD"]] {
			t.Error("FD no longer open to everybody: still in the tree")
		}
		env.wantCode("restricted", env.read(v, k1, folder.Token, env.node["FD"]), domain.ErrCodeShareLinkOutOfScope.Code, "FD")
		setPerms("FD", perms(pOpen, pOpen, pOpen))
		env.wantDoc("open again", env.read(v, k1, folder.Token, env.node["FD"]), "FD")
		// the folder itself
		setPerms("F", perms(pClosed, pOpen, pOpen))
		r, _ := env.open(v, k1, folder.Token)
		env.wantCode("folder hidden", r, domain.ErrCodeShareLinkUnavailable.Code, "F", "FD")
		env.wantCode("folder hidden, node", env.read(v, k1, folder.Token, env.node["FD"]), domain.ErrCodeShareLinkUnavailable.Code, "FD")
		setPerms("F", perms(pOpen, pOpen, pOpen))
		setPerms("FD", perms(pOpen, pOpen, pOpen))
		if !tree()[env.node["FD"]] {
			t.Error("folder open again")
		}
	})

	t.Run("links in a document to what is not shared", func(t *testing.T) {
		content := `<p>see <a href="/node/` + env.node["R"] + `">R</a></p>` + mk(env.tag, "FD", "content")
		_, err := env.nodes.UpdateNodeContent(env.ctx, &domain.UpdateNodeReq{ID: env.node["FD"], KBID: k1.ID, Content: &content}, env.users[consoleDoc])
		env.must(err)
		env.release(k1, "FD")
		env.wantDoc("FD", env.read(v, k1, folder.Token, env.node["FD"]), "FD")
		// following the link: the id alone does not open R
		env.wantCode("linked R", env.read(v, k1, folder.Token, env.node["R"]), domain.ErrCodeShareLinkOutOfScope.Code, "R")
	})
}

// TestIntegrationShareLinkFiles: pictures and attachments of the shared
// documents open with the session of the link; nothing else does.
func TestIntegrationShareLinkFiles(t *testing.T) {
	env := newShareLinkEnv(t)
	k1, k2 := env.k1, env.k2
	env.switchOn(consoleFull, k1, true)
	env.switchOn(consoleK2, k2, true)
	env.mode(k1, domain.FileAccessEnforce)
	env.mode(k2, domain.FileAccessEnforce)
	inFD, inR, inD, draftOnly, oldOnly, ofK2 := env.file(k1), env.file(k1), env.file(k1), env.file(k1), env.file(k1), env.file(k2)
	env.draft(k1, "FD", oldOnly)
	env.release(k1, "FD")
	env.draft(k1, "FD", inFD)
	env.draft(k1, "R", inR)
	env.draft(k1, "D", inD)
	env.release(k1, "FD", "R", "D")
	env.draft(k1, "FD", inFD, draftOnly) // not published
	env.draft(k2, "K2D", ofK2)
	env.release(k2, "K2D")

	folder := env.create(consoleDoc, link(k1, env.node["F"], nil))
	doc := env.create(consoleDoc, link(k1, env.node["D"], anonymous))
	other := env.create(consoleK2, link(k2, env.node["K2D"], anonymous))
	get := func(v *visitor, kb *domain.KnowledgeBase, key string) *httptest.ResponseRecorder {
		t.Helper()
		return env.send(v, kb, "", http.MethodGet, "/static-file/"+key, "")
	}
	want := func(what string, v *visitor, kb *domain.KnowledgeBase, key string, code int) {
		t.Helper()
		if got := get(v, kb, key).Code; got != code {
			t.Errorf("%s: %d, want %d", what, got, code)
		}
	}

	nobody := newVisitor("198.51.100.50")
	for _, key := range []string{inFD, inR, inD, draftOnly, oldOnly} {
		want("without a session "+key, nobody, k1, key, http.StatusNotFound)
	}
	v := newVisitor("198.51.100.51")
	env.open(v, k1, folder.Token) // a password: no session yet
	want("before the password", v, k1, inFD, http.StatusNotFound)
	env.verify(v, k1, folder.Token, folder.Password)
	want("in a shared document", v, k1, inFD, http.StatusOK)
	want("only in a document not shared", v, k1, inR, http.StatusNotFound)
	want("in a document of another link", v, k1, inD, http.StatusNotFound)
	want("only in the draft", v, k1, draftOnly, http.StatusNotFound)
	want("only in an older version", v, k1, oldOnly, http.StatusNotFound)
	want("of another knowledge base, through K1", v, k1, ofK2, http.StatusNotFound)
	want("of another knowledge base, through K2", v, k2, ofK2, http.StatusNotFound)
	want("through the site of K2", v, k2, inFD, http.StatusNotFound)
	if cc := get(v, k1, inFD).Header().Get("Cache-Control"); !strings.Contains(cc, "private") {
		t.Errorf("cache of a shared file: %q", cc)
	}

	// two links at once
	env.open(v, k1, doc.Token)
	want("second link", v, k1, inD, http.StatusOK)
	want("first link still", v, k1, inFD, http.StatusOK)
	o := newVisitor("198.51.100.52")
	env.open(o, k2, other.Token)
	want("K2 link", o, k2, ofK2, http.StatusOK)
	want("K2 session on K1", o, k1, inFD, http.StatusNotFound)

	// ended: at once
	env.ok("disable", env.call(consoleDoc, http.MethodPost, "/api/v1/share_link/disable", map[string]any{"kb_id": k1.ID, "ids": []string{folder.ID}}), nil)
	want("disabled", v, k1, inFD, http.StatusNotFound)
	want("the other link goes on", v, k1, inD, http.StatusOK)
	env.switchOn(consoleFull, k1, false)
	want("switched off", v, k1, inD, http.StatusNotFound)
	env.switchOn(consoleFull, k1, true)
	want("switched on", v, k1, inD, http.StatusOK)
	// the document no longer open to everybody: within the short cache
	env.setPerms(env.node["D"], perms(pOpen, pPartial, pOpen))
	deadline := time.Now().Add(5 * time.Second)
	for get(v, k1, inD).Code != http.StatusNotFound {
		if time.Now().After(deadline) {
			t.Fatal("restricted document: its file still opens")
		}
		time.Sleep(200 * time.Millisecond)
	}
}

func (env *shareLinkEnv) list(role, query string) domain.ShareLinkListResp {
	env.t.Helper()
	var l domain.ShareLinkListResp
	env.ok("list "+query, env.call(role, http.MethodGet, "/api/v1/share_link/list?kb_id="+env.k1.ID+"&page=1&per_page=50"+query, nil), &l)
	return l
}

func itemOf(l domain.ShareLinkListResp, id string) *domain.ShareLinkItem {
	for _, it := range l.Data {
		if it.ID == id {
			return it
		}
	}
	return nil
}

// TestIntegrationShareLinkConsole: the overview, who manages which link,
// who sees the addresses, and what is recorded.
func TestIntegrationShareLinkConsole(t *testing.T) {
	env := newShareLinkEnv(t)
	k1, k2 := env.k1, env.k2
	q := "?kb_id=" + k1.ID

	// the switch: full control changes it, document management sees it
	var s domain.ShareLinkSettingResp
	env.ok("setting", env.call(consoleDoc, http.MethodGet, "/api/v1/share_link/setting"+q, nil), &s)
	if s.Enabled || !s.Available || s.CanChange || s.CanSeeIP {
		t.Errorf("doc: %+v", s)
	}
	if r := env.call(consoleDoc, http.MethodPut, "/api/v1/share_link/setting", map[string]any{"kb_id": k1.ID, "enabled": true}); r.Success {
		t.Error("document management switched it on")
	}
	env.switchOn(consoleFull, k1, true)
	env.switchOn(consoleK2, k2, true)
	env.ok("setting", env.call(consoleFull, http.MethodGet, "/api/v1/share_link/setting"+q, nil), &s)
	if !s.Enabled || !s.CanChange || !s.CanSeeIP {
		t.Errorf("full: %+v", s)
	}

	// expiring within 3 days: "即将到期"; the default 7 days is not
	mine := env.create(consoleDoc, link(k1, env.node["FD"], func(m map[string]any) {
		m["expires_at"] = time.Now().Add(48 * time.Hour).UTC().Format(time.RFC3339)
	}))
	theirs := env.create(consoleDoc2, link(k1, env.node["D"], func(m map[string]any) {
		anonymous(m)
		delete(m, "expires_at")
		m["permanent"], m["confirm_open"] = true, true
	}))
	ofFull := env.create(consoleFull, link(k1, env.node["F"], func(m map[string]any) {
		m["expires_at"] = time.Now().Add(30 * 24 * time.Hour).UTC().Format(time.RFC3339)
	}))
	ofK2 := env.create(consoleK2, link(k2, env.node["K2D"], nil))

	t.Run("the overview", func(t *testing.T) {
		l := env.list(consoleDoc2, "")
		if l.Total != 3 || l.Summary.Active != 3 || l.Summary.Anonymous != 1 || l.Summary.Permanent != 1 || l.Summary.OpenForever != 1 || l.Summary.ExpiringSoon != 1 {
			t.Fatalf("summary %+v, total %d", l.Summary, l.Total)
		}
		if len(l.Creators) != 3 {
			t.Errorf("creators %+v", l.Creators)
		}
		for _, it := range l.Data {
			own := it.ID == theirs.ID
			if it.CanManage != own || it.CanChange != own || it.Copyable != own || it.PasswordCopyable || it.KBName != k1.Name || it.CreatorName == "" || it.VisibleDocs != 1 {
				t.Errorf("as seen by doc2: %+v", it)
			}
			if strings.Contains(fmt.Sprint(it), mine.Token) {
				t.Error("the list holds a token")
			}
		}
		raw := env.call(consoleDoc2, http.MethodGet, "/api/v1/share_link/list"+q+"&page=1&per_page=50", nil)
		for _, secret := range []string{mine.Token, theirs.Token, ofFull.Token, mine.Password, ofFull.Password, env.row(mine.ID).TokenHash} {
			if strings.Contains(string(raw.Data), secret) {
				t.Errorf("the list holds %q", secret)
			}
		}
		if it := itemOf(env.list(consoleFull, ""), mine.ID); !it.CanManage || !it.Copyable || !it.PasswordCopyable || !strings.Contains(it.Location, "nav-") || !strings.Contains(it.Location, mk(env.tag, "F", "title")) {
			t.Errorf("as seen by full control: %+v", it)
		}
		// filters, search, order, pages
		if l := env.list(consoleDoc, "&access=anonymous"); l.Total != 1 || l.Data[0].ID != theirs.ID {
			t.Errorf("anonymous: %d", l.Total)
		}
		if l := env.list(consoleDoc, "&creator_id="+env.users[consoleFull]); l.Total != 1 || l.Data[0].ID != ofFull.ID {
			t.Errorf("by creator: %d", l.Total)
		}
		if l := env.list(consoleDoc, "&query="+strings.ToUpper("_fd-title")); l.Total != 1 || l.Data[0].ID != mine.ID {
			t.Errorf("search: %d", l.Total)
		}
		if l := env.list(consoleDoc, "&status=expiring"); l.Total != 1 || l.Data[0].ID != mine.ID {
			t.Errorf("expiring: %d", l.Total)
		}
		if l := env.list(consoleDoc, "&sort=expires_at&order=asc"); l.Data[0].ID != mine.ID || l.Data[2].ID != theirs.ID {
			t.Errorf("by expiry: %s %s %s", l.Data[0].NodeName, l.Data[1].NodeName, l.Data[2].NodeName)
		}
		if l := env.list(consoleDoc, ""); l.Data[0].ID != ofFull.ID {
			t.Errorf("newest first: %s", l.Data[0].NodeName)
		}
		var page domain.ShareLinkListResp
		env.ok("page", env.call(consoleDoc, http.MethodGet, "/api/v1/share_link/list"+q+"&page=2&per_page=2", nil), &page)
		if page.Total != 3 || len(page.Data) != 1 {
			t.Errorf("page 2: %d %d", page.Total, len(page.Data))
		}
		// the links of one node, for the document tree
		if l := env.list(consoleDoc, "&node_id="+env.node["F"]); l.Total != 1 || l.Data[0].ID != ofFull.ID {
			t.Errorf("of F: %d", l.Total)
		}
	})

	t.Run("only the creator and full control manage a link", func(t *testing.T) {
		for name, r := range map[string]pwResp{
			"secret":  env.call(consoleDoc2, http.MethodGet, "/api/v1/share_link/secret"+q+"&id="+mine.ID, nil),
			"update":  env.call(consoleDoc2, http.MethodPost, "/api/v1/share_link/update", map[string]any{"kb_id": k1.ID, "id": mine.ID, "permanent": true, "access": "password"}),
			"enable":  env.call(consoleDoc2, http.MethodPost, "/api/v1/share_link/enable", map[string]any{"kb_id": k1.ID, "id": mine.ID}),
			"delete":  env.call(consoleDoc2, http.MethodPost, "/api/v1/share_link/delete", map[string]any{"kb_id": k1.ID, "id": mine.ID}),
			"visits?": env.call(consoleData, http.MethodGet, "/api/v1/share_link/visits"+q+"&id="+mine.ID+"&page=1&per_page=10", nil),
		} {
			if name == "visits?" {
				if r.Success {
					t.Error("data operation reads the visits")
				}
				continue
			}
			env.refused(name+" of another's link", r, domain.ErrShareLinkNotOwner.Error())
		}
		var batch domain.ShareLinkBatchResp
		env.ok("batch", env.call(consoleDoc2, http.MethodPost, "/api/v1/share_link/disable", map[string]any{"kb_id": k1.ID, "ids": []string{mine.ID, theirs.ID, ofFull.ID, ofK2.ID}}), &batch)
		if batch.Done != 1 || len(batch.Skipped) != 3 {
			t.Fatalf("batch: %+v", batch)
		}
		if env.row(mine.ID).DisabledAt != nil || env.row(theirs.ID).DisabledAt == nil || env.row(ofK2.ID).DisabledAt != nil {
			t.Fatal("batch disabled the wrong ones")
		}
		var secret domain.ShareLinkSecretResp
		env.ok("own secret", env.call(consoleDoc2, http.MethodGet, "/api/v1/share_link/secret"+q+"&id="+theirs.ID, nil), &secret)
		if secret.Token != theirs.Token || secret.Password != "" {
			t.Errorf("secret %+v", secret)
		}
		env.ok("full secret", env.call(consoleFull, http.MethodGet, "/api/v1/share_link/secret"+q+"&id="+mine.ID, nil), &secret)
		if secret.Token != mine.Token || secret.Password != mine.Password {
			t.Errorf("secret %+v", secret)
		}
		// full control: every link of the knowledge base
		env.ok("full enables", env.call(consoleFull, http.MethodPost, "/api/v1/share_link/enable", map[string]any{"kb_id": k1.ID, "id": theirs.ID}), nil)
		if l := env.list(consoleDoc, "&status=disabled"); l.Total != 0 {
			t.Errorf("disabled: %d", l.Total)
		}
	})

	t.Run("other knowledge bases", func(t *testing.T) {
		// the link of K2 by its id, through K1
		for name, r := range map[string]pwResp{
			"secret":  env.call(consoleFull, http.MethodGet, "/api/v1/share_link/secret"+q+"&id="+ofK2.ID, nil),
			"update":  env.call(consoleFull, http.MethodPost, "/api/v1/share_link/update", map[string]any{"kb_id": k1.ID, "id": ofK2.ID, "permanent": true, "access": "password"}),
			"enable":  env.call(consoleFull, http.MethodPost, "/api/v1/share_link/enable", map[string]any{"kb_id": k1.ID, "id": ofK2.ID}),
			"delete":  env.call(consoleFull, http.MethodPost, "/api/v1/share_link/delete", map[string]any{"kb_id": k1.ID, "id": ofK2.ID}),
			"visits":  env.call(consoleFull, http.MethodGet, "/api/v1/share_link/visits"+q+"&id="+ofK2.ID+"&page=1&per_page=10", nil),
			"preview": env.call(consoleFull, http.MethodGet, "/api/v1/share_link/preview"+q+"&node_id="+env.node["K2D"], nil),
		} {
			if r.Success || strings.Contains(string(r.Data), ofK2.Token) {
				t.Errorf("%s of K2 through K1: %s", name, r.Data)
			}
		}
		if r := env.call(consoleFull, http.MethodGet, "/api/v1/share_link/audits?kb_id="+k1.ID+"&link_id="+ofK2.ID+"&page=1&per_page=10", nil); !r.Success || strings.Contains(string(r.Data), ofK2.ID) {
			t.Errorf("audits of K2 through K1: %s", r.Data)
		}
		// nor K2 itself
		for _, role := range []string{consoleFull, consoleDoc} {
			if r := env.call(role, http.MethodGet, "/api/v1/share_link/list?kb_id="+k2.ID+"&page=1&per_page=10", nil); r.Success {
				t.Errorf("%s lists K2", role)
			}
		}
		if r := env.call(consoleK2, http.MethodGet, "/api/v1/share_link/list"+q+"&page=1&per_page=10", nil); r.Success {
			t.Error("full control of K2 lists K1")
		}
		// all of them: system administrators only
		for _, role := range []string{consoleFull, consoleDoc, consoleK2} {
			if r := env.call(role, http.MethodGet, "/api/v1/share_link/all?page=1&per_page=10", nil); r.Success {
				t.Errorf("%s lists every knowledge base", role)
			}
		}
		var all domain.ShareLinkListResp
		env.ok("all", env.call(consoleAdmin, http.MethodGet, "/api/v1/share_link/all?page=1&per_page=100", nil), &all)
		kbsSeen := map[string]bool{}
		for _, it := range all.Data {
			kbsSeen[it.KBID] = true
			if !it.CanManage {
				t.Errorf("admin cannot manage %s", it.ID)
			}
		}
		if !kbsSeen[k1.ID] || !kbsSeen[k2.ID] {
			t.Errorf("all: %v", kbsSeen)
		}
		env.ok("all of K2", env.call(consoleAdmin, http.MethodGet, "/api/v1/share_link/all?kb_id="+k2.ID+"&page=1&per_page=100", nil), &all)
		if all.Total != 1 || all.Data[0].ID != ofK2.ID {
			t.Errorf("all of K2: %d", all.Total)
		}
	})

	t.Run("visits", func(t *testing.T) {
		v := newVisitor("192.0.2.77")
		v.ua = "Mozilla/5.0 (iPhone; CPU iPhone OS 17_0 like Mac OS X) AppleWebKit/605.1.15 Version/17.0 Mobile/15E148 Safari/604.1"
		env.open(v, k1, theirs.Token)
		env.read(v, k1, theirs.Token, env.node["D"])
		env.read(v, k1, theirs.Token, env.node["D"])
		env.read(v, k1, theirs.Token, env.node["R"]) // refused: not counted
		env.verify(v, k1, mine.Token, "wrong-one")
		env.uc.FlushVisits()
		row := env.row(theirs.ID)
		if row.VisitCount != 2 || row.LastVisitedAt == nil || time.Since(*row.LastVisitedAt) > time.Minute {
			t.Errorf("counts: %d %v", row.VisitCount, row.LastVisitedAt)
		}
		if r := env.row(mine.ID); r.PasswordFailures != 1 {
			t.Errorf("failures: %d", r.PasswordFailures)
		}
		var visits domain.ShareLinkVisitsResp
		env.ok("visits", env.call(consoleFull, http.MethodGet, "/api/v1/share_link/visits"+q+"&id="+theirs.ID+"&page=1&per_page=10", nil), &visits)
		if visits.Total != 2 || !visits.IPVisible || visits.Data[0].IP != "192.0.2.77" || visits.Data[0].NodeName != mk(env.tag, "D", "title") ||
			!strings.Contains(visits.Data[0].Browser, "Safari") || !strings.Contains(visits.Data[0].Browser, "手机") {
			t.Errorf("visits for full control: %+v", visits.Data)
		}
		// document management: the visits, not the addresses
		r := env.call(consoleDoc, http.MethodGet, "/api/v1/share_link/visits"+q+"&id="+theirs.ID+"&page=1&per_page=10", nil)
		visits = domain.ShareLinkVisitsResp{}
		env.ok("visits", r, &visits)
		if visits.Total != 2 || visits.IPVisible || visits.Data[0].IP != "" || strings.Contains(string(r.Data), "192.0.2.77") {
			t.Errorf("visits for document management: %s", r.Data)
		}
		var failed domain.ShareLinkVisitsResp
		env.ok("failures", env.call(consoleDoc, http.MethodGet, "/api/v1/share_link/visits"+q+"&id="+mine.ID+"&page=1&per_page=10", nil), &failed)
		if failed.Total != 1 || failed.Data[0].Kind != domain.ShareLinkVisitWrongPassword {
			t.Errorf("wrong password: %+v", failed.Data)
		}
		if it := itemOf(env.list(consoleDoc, "&sort=visit_count"), theirs.ID); it == nil || it.VisitCount != 2 || it.LastVisitedAt == nil {
			t.Errorf("listed: %+v", it)
		}
		if l := env.list(consoleDoc, "&sort=visit_count"); l.Data[0].ID != theirs.ID {
			t.Errorf("most visited first: %s", l.Data[0].NodeName)
		}
	})

	t.Run("what was done stays", func(t *testing.T) {
		env.ok("update", env.call(consoleFull, http.MethodPost, "/api/v1/share_link/update", map[string]any{
			"kb_id": k1.ID, "id": mine.ID, "permanent": true, "access": "password", "password": "it-new-pass"}), nil)
		env.ok("delete", env.call(consoleFull, http.MethodPost, "/api/v1/share_link/delete", map[string]any{"kb_id": k1.ID, "id": mine.ID}), nil)
		env.refused("deleted", env.call(consoleFull, http.MethodGet, "/api/v1/share_link/secret"+q+"&id="+mine.ID, nil), domain.ErrShareLinkNotFound.Error())
		if r, _ := env.open(newVisitor("192.0.2.78"), k1, mine.Token); r.Code != domain.ErrCodeShareLinkNotFound.Code {
			t.Errorf("deleted link opens: %+v", r)
		}
		var audits domain.ShareLinkAuditsResp
		r := env.call(consoleDoc, http.MethodGet, "/api/v1/share_link/audits"+q+"&link_id="+mine.ID+"&page=1&per_page=20", nil)
		env.ok("audits", r, &audits)
		actions := []string{}
		for _, a := range audits.Data {
			actions = append(actions, string(a.Action)+"/"+a.ActorName)
		}
		full, doc := "it-full-"+env.tag, "it-doc-"+env.tag
		want := []string{"delete/" + full, "update/" + full, "create/" + doc}
		if fmt.Sprint(actions) != fmt.Sprint(want) {
			t.Errorf("audits %v, want %v", actions, want)
		}
		if audits.Data[1].Change.Before == nil || !audits.Data[1].Change.PasswordChanged || !audits.Data[1].Change.Permanent || audits.Data[0].TokenPrefix != mine.TokenPrefix || audits.Data[0].NodeName == "" {
			t.Errorf("update recorded as %+v", audits.Data[1].Change)
		}
		var everything domain.ShareLinkAuditsResp
		r2 := env.call(consoleDoc, http.MethodGet, "/api/v1/share_link/audits"+q+"&page=1&per_page=100", nil)
		env.ok("all audits", r2, &everything)
		for _, body := range []string{string(r.Data), string(r2.Data)} {
			for _, secret := range []string{mine.Token, mine.Password, "it-new-pass", theirs.Token, ofFull.Token, ofFull.Password} {
				if secret != "" && strings.Contains(body, secret) {
					t.Errorf("the audits hold %q", secret)
				}
			}
		}
		switched := 0
		for _, a := range everything.Data {
			if a.Action == domain.ShareLinkActionSwitch {
				switched++
			}
		}
		if switched != 1 {
			t.Errorf("switches recorded: %d", switched)
		}
	})
}

// add creates a node of K1 below the node parent ("" = at the top) with
// permissions p, published with the next env.release.
func (env *shareLinkEnv) add(label, parent string, folder bool, p domain.NodePermissions) {
	env.t.Helper()
	var d domain.Node
	env.must(env.db.Where("id = ?", env.node["D"]).First(&d).Error)
	typ := domain.NodeTypeDocument
	if folder {
		typ = domain.NodeTypeFolder
	}
	now := time.Now()
	id := uuid.NewString()
	n := &domain.Node{ID: id, KBID: env.k1.ID, NavId: d.NavId, Type: typ, Name: mk(env.tag, label, "title"), Content: mk(env.tag, label, "content"),
		ParentID: env.node[parent], Position: 100, DocID: "doc-" + id, Permissions: p, CreatedAt: now, UpdatedAt: now, EditTime: now}
	env.must(env.db.Create(n).Error)
	env.node[label] = id
}

// TestIntegrationShareLinkPartial: content open only to some members goes
// out only through a link of full control (or a system administrator) who
// chose it, and only within that link; closed content never.
func TestIntegrationShareLinkPartial(t *testing.T) {
	env := newShareLinkEnv(t)
	k1 := env.k1
	env.switchOn(consoleFull, k1, true)
	env.mode(k1, domain.FileAccessEnforce)
	partial, open, closed := perms(pPartial, pPartial, pPartial), perms(pOpen, pOpen, pOpen), perms(pPartial, pClosed, pClosed)
	// PP (partial) / PF (partial, shared) / PD1, PD2 (partial), PC (closed), PS / PSD
	env.add("PP", "", true, partial)
	env.add("PF", "PP", true, partial)
	env.add("PD1", "PF", false, open)
	env.add("PD2", "PF", false, partial)
	env.add("PC", "PF", false, closed)
	env.add("PS", "PF", true, open)
	env.add("PSD", "PS", false, open)
	imgPD1, imgPSD, imgR, imgFD := env.file(k1), env.file(k1), env.file(k1), env.file(k1)
	// PD1 is nothing but a picture
	only := `<img src="/static-file/` + imgPD1 + `">`
	_, err := env.nodes.UpdateNodeContent(env.ctx, &domain.UpdateNodeReq{ID: env.node["PD1"], KBID: k1.ID, Content: &only}, env.users[consoleDoc])
	env.must(err)
	env.draft(k1, "PSD", imgPSD)
	env.draft(k1, "R", imgR) // F (open) / R (partial)
	env.draft(k1, "FD", imgFD)
	env.release(k1, "PP", "PF", "PD1", "PD2", "PC", "PS", "PSD", "R", "FD")

	q := "?kb_id=" + k1.ID
	preview := func(role, label string) domain.ShareLinkPreviewResp {
		t.Helper()
		var p domain.ShareLinkPreviewResp
		env.ok("preview "+label, env.call(role, http.MethodGet, "/api/v1/share_link/preview"+q+"&node_id="+env.node[label], nil), &p)
		return p
	}
	create := func(role, label string, change func(m map[string]any)) pwResp {
		return env.call(role, http.MethodPost, "/api/v1/share_link", link(k1, env.node[label], change))
	}
	both := func(m map[string]any) { m["include_partial"], m["confirm_partial"] = true, true }
	optionOnly := func(m map[string]any) { m["include_partial"] = true }
	confirmOnly := func(m map[string]any) { m["confirm_partial"] = true }
	wideAnonymous := func(m map[string]any) { anonymous(m); both(m) }
	tree := func(v *visitor, token string) map[string]bool {
		t.Helper()
		r, o := env.open(v, k1, token)
		if !r.Success {
			t.Fatalf("open: %s", r.Message)
		}
		return treeIDs(o.Tree)
	}
	file := func(what string, v *visitor, key string, code int) {
		t.Helper()
		if got := env.send(v, k1, "", http.MethodGet, "/static-file/"+key, "").Code; got != code {
			t.Errorf("%s: %d, want %d", what, got, code)
		}
	}
	update := func(role, id string, change func(m map[string]any)) pwResp {
		m := map[string]any{"kb_id": k1.ID, "id": id, "expires_at": time.Now().Add(5 * 24 * time.Hour).UTC().Format(time.RFC3339), "access": "anonymous"}
		if change != nil {
			change(m)
		}
		return env.call(role, http.MethodPost, "/api/v1/share_link/update", m)
	}

	t.Run("document management is refused, whatever it sends", func(t *testing.T) {
		p := preview(consoleDoc, "PF")
		if p.Shareable || p.Reason != domain.ErrShareLinkPartialRight.Error() || !p.PartialRequired || p.CanIncludePartial ||
			p.PartialVisibleDocs != 3 || p.PartialExcludedDocs != 1 || p.VisibleDocs != 0 {
			t.Errorf("PF: %+v", p)
		}
		for name, change := range map[string]func(map[string]any){"nothing": nil, "option and confirmation": both, "option": optionOnly, "confirmation": confirmOnly} {
			env.refused("PF with "+name, create(consoleDoc, "PF", change), domain.ErrShareLinkPartialRight.Error())
			env.refused("PD1 with "+name, create(consoleDoc, "PD1", change), domain.ErrShareLinkPartialRight.Error())
		}
		// an open folder with such content below: shared without it
		p = preview(consoleDoc, "F")
		if !p.Shareable || p.PartialRequired || p.CanIncludePartial || p.VisibleDocs != 1 || p.ExcludedDocs != 2 || p.PartialVisibleDocs != 3 || p.PartialExcludedDocs != 0 {
			t.Errorf("F: %+v", p)
		}
		env.refused("F with the option", create(consoleDoc, "F", both), domain.ErrShareLinkPartialRight.Error())
		own := env.create(consoleDoc, link(k1, env.node["F"], anonymous))
		if own.IncludePartial || !own.CanChange {
			t.Errorf("own: %+v", own)
		}
		env.refused("turned on by update", update(consoleDoc, own.ID, both), domain.ErrShareLinkPartialRight.Error())
		if env.row(own.ID).IncludePartial {
			t.Error("the option was stored")
		}
	})

	var wide domain.CreateShareLinkResp
	t.Run("full control confirms", func(t *testing.T) {
		for _, role := range []string{consoleFull, consoleAdmin} {
			if p := preview(role, "PF"); !p.Shareable || !p.PartialRequired || !p.CanIncludePartial || p.PartialVisibleDocs != 3 {
				t.Errorf("PF as %s: %+v", role, p)
			}
		}
		for name, change := range map[string]func(map[string]any){"nothing": nil, "option": optionOnly, "confirmation": confirmOnly} {
			env.refused("PF with "+name, create(consoleFull, "PF", change), domain.ErrShareLinkPartial.Error())
		}
		wide = env.create(consoleFull, link(k1, env.node["PF"], wideAnonymous))
		if !wide.IncludePartial || wide.VisibleDocs != 3 || wide.Status != domain.ShareLinkStatusActive {
			t.Errorf("created: %+v", wide)
		}
		v := newVisitor("198.51.100.70")
		got := tree(v, wide.Token)
		for label, want := range map[string]bool{"PD1": true, "PD2": true, "PS": true, "PSD": true, "PC": false} {
			if got[env.node[label]] != want {
				t.Errorf("%s in the tree: %v", label, got[env.node[label]])
			}
		}
		env.wantDoc("partial document", env.read(v, k1, wide.Token, env.node["PD2"]), "PD2")
		env.wantCode("closed document", env.read(v, k1, wide.Token, env.node["PC"]), domain.ErrCodeShareLinkOutOfScope.Code, "PC")
		// created by a system administrator as well
		byAdmin := env.create(consoleAdmin, link(k1, env.node["PD2"], both))
		if !byAdmin.IncludePartial {
			t.Errorf("by the administrator: %+v", byAdmin)
		}
		var audits domain.ShareLinkAuditsResp
		env.ok("audits", env.call(consoleDoc, http.MethodGet, "/api/v1/share_link/audits"+q+"&link_id="+wide.ID+"&page=1&per_page=10", nil), &audits)
		if len(audits.Data) != 1 || audits.Data[0].Action != domain.ShareLinkActionCreate || !audits.Data[0].Change.IncludePartial {
			t.Errorf("audit of the creation: %+v", audits.Data)
		}
	})

	t.Run("links with and without the option do not mix", func(t *testing.T) {
		plain := env.create(consoleDoc, link(k1, env.node["F"], anonymous))
		wideF := env.create(consoleFull, link(k1, env.node["F"], wideAnonymous))
		v := newVisitor("198.51.100.71") // has both
		if got := tree(v, plain.Token); !got[env.node["FD"]] || got[env.node["R"]] || got[env.node["V"]] {
			t.Errorf("plain: %v", got)
		}
		if got := tree(v, wideF.Token); !got[env.node["FD"]] || !got[env.node["R"]] || !got[env.node["V"]] {
			t.Errorf("with the option: %v", got)
		}
		env.wantCode("R through the plain link", env.read(v, k1, plain.Token, env.node["R"]), domain.ErrCodeShareLinkOutOfScope.Code, "R")
		env.wantDoc("R through the link with the option", env.read(v, k1, wideF.Token, env.node["R"]), "R")
		env.wantCode("PD2 through the plain link", env.read(v, k1, plain.Token, env.node["PD2"]), domain.ErrCodeShareLinkOutOfScope.Code, "PD2")
		file("picture of R, both sessions", v, imgR, http.StatusOK)
		p := newVisitor("198.51.100.72") // the plain link only
		tree(p, plain.Token)
		file("picture of FD, plain session", p, imgFD, http.StatusOK)
		file("picture of R, plain session", p, imgR, http.StatusNotFound)

		l := env.list(consoleFull, "&partial=yes")
		if itemOf(l, wideF.ID) == nil || itemOf(l, wide.ID) == nil || itemOf(l, plain.ID) != nil || l.Summary.Partial < 2 {
			t.Errorf("with the option: %d, summary %+v", l.Total, l.Summary)
		}
		l = env.list(consoleFull, "&partial=no")
		if itemOf(l, plain.ID) == nil || itemOf(l, wideF.ID) != nil {
			t.Errorf("without the option: %d", l.Total)
		}
		l = env.list(consoleFull, "")
		if it := itemOf(l, wideF.ID); it.VisibleDocs != 3 || !it.IncludePartial {
			t.Errorf("wide F: %+v", it)
		}
		if it := itemOf(l, plain.ID); it.VisibleDocs != 1 {
			t.Errorf("plain F: %+v", it)
		}
	})

	t.Run("only the address of a picture", func(t *testing.T) {
		v := newVisitor("198.51.100.73")
		tree(v, wide.Token) // a session, no document read
		file("PD1 is a picture only", v, imgPD1, http.StatusOK)
		file("in a folder below", v, imgPSD, http.StatusOK)
		file("not in the scope", v, imgR, http.StatusNotFound)
		file("without a session", newVisitor("198.51.100.74"), imgPD1, http.StatusNotFound)
		p := newVisitor("198.51.100.75")
		tree(p, env.create(consoleDoc, link(k1, env.node["F"], anonymous)).Token)
		file("with the session of a plain link", p, imgPD1, http.StatusNotFound)
	})

	t.Run("closed: never", func(t *testing.T) {
		v := newVisitor("198.51.100.76")
		eventually := func(what, key string, code int) {
			t.Helper()
			deadline := time.Now().Add(5 * time.Second)
			for env.send(v, k1, "", http.MethodGet, "/static-file/"+key, "").Code != code {
				if time.Now().After(deadline) {
					t.Fatalf("%s: not %d", what, code)
				}
				time.Sleep(200 * time.Millisecond)
			}
		}
		tree(v, wide.Token)
		env.setPerms(env.node["PD2"], closed)
		if tree(v, wide.Token)[env.node["PD2"]] {
			t.Error("closed document still in the tree")
		}
		env.wantCode("closed document", env.read(v, k1, wide.Token, env.node["PD2"]), domain.ErrCodeShareLinkOutOfScope.Code, "PD2")
		// a folder within the scope
		env.setPerms(env.node["PS"], perms(pClosed, pOpen, pOpen))
		if tree(v, wide.Token)[env.node["PSD"]] {
			t.Error("below a closed folder: still in the tree")
		}
		env.wantCode("below a closed folder", env.read(v, k1, wide.Token, env.node["PSD"]), domain.ErrCodeShareLinkOutOfScope.Code, "PSD")
		eventually("picture below a closed folder", imgPSD, http.StatusNotFound)
		env.setPerms(env.node["PS"], open)
		env.setPerms(env.node["PD2"], partial)
		eventually("open again", imgPSD, http.StatusOK)
		// a folder above the shared one
		env.setPerms(env.node["PP"], closed)
		r, _ := env.open(v, k1, wide.Token)
		env.wantCode("above the root", r, domain.ErrCodeShareLinkUnavailable.Code, "PF", "PD1")
		env.wantCode("above the root, node", env.read(v, k1, wide.Token, env.node["PD1"]), domain.ErrCodeShareLinkUnavailable.Code, "PD1")
		eventually("picture, above the root", imgPD1, http.StatusNotFound)
		if p := preview(consoleFull, "PF"); p.Shareable || p.Reason != domain.ErrShareLinkRestricted.Error() || p.PartialRequired {
			t.Errorf("preview below a closed folder: %+v", p)
		}
		env.refused("create below a closed folder", create(consoleFull, "PF", both), domain.ErrShareLinkRestricted.Error())
		if it := itemOf(env.list(consoleFull, ""), wide.ID); it.Status != domain.ShareLinkStatusUnavailable {
			t.Errorf("status: %s", it.Status)
		}
		env.setPerms(env.node["PP"], partial)
		if !tree(v, wide.Token)[env.node["PD1"]] {
			t.Error("open again")
		}
	})

	t.Run("who changes a link with the option", func(t *testing.T) {
		// doc2 had full control when creating it, and lost it
		setPerm := func(perm consts.UserKBPermission) {
			env.must(env.db.Model(&domain.KBUsers{}).Where("kb_id = ? AND user_id = ?", k1.ID, env.users[consoleDoc2]).Update("perm", perm).Error)
		}
		setPerm(consts.UserKBPermissionFullControl)
		created := env.create(consoleDoc2, link(k1, env.node["PF"], both))
		setPerm(consts.UserKBPermissionDocManage)

		if it := itemOf(env.list(consoleDoc2, ""), created.ID); !it.CanManage || it.CanChange || it.Copyable || it.PasswordCopyable {
			t.Errorf("as seen by its creator: %+v", it)
		}
		env.refused("secret", env.call(consoleDoc2, http.MethodGet, "/api/v1/share_link/secret"+q+"&id="+created.ID, nil), domain.ErrShareLinkPartialOwner.Error())
		env.refused("update", update(consoleDoc2, created.ID, nil), domain.ErrShareLinkPartialOwner.Error())
		var batch domain.ShareLinkBatchResp
		env.ok("disable", env.call(consoleDoc2, http.MethodPost, "/api/v1/share_link/disable", map[string]any{"kb_id": k1.ID, "ids": []string{created.ID}}), &batch)
		if batch.Done != 1 {
			t.Errorf("disable: %+v", batch)
		}
		env.refused("enable", env.call(consoleDoc2, http.MethodPost, "/api/v1/share_link/enable", map[string]any{"kb_id": k1.ID, "id": created.ID}), domain.ErrShareLinkPartialOwner.Error())
		for _, role := range []string{consoleFull, consoleAdmin} {
			if it := itemOf(env.list(role, ""), created.ID); !it.CanChange || !it.Copyable {
				t.Errorf("as seen by %s: %+v", role, it)
			}
		}
		env.ok("enable by full control", env.call(consoleFull, http.MethodPost, "/api/v1/share_link/enable", map[string]any{"kb_id": k1.ID, "id": created.ID}), nil)
		env.ok("update by the administrator", update(consoleAdmin, created.ID, nil), nil)
		var secret domain.ShareLinkSecretResp
		env.ok("secret by full control", env.call(consoleFull, http.MethodGet, "/api/v1/share_link/secret"+q+"&id="+created.ID, nil), &secret)
		if secret.Token != created.Token {
			t.Error("secret")
		}
		env.ok("delete by its creator", env.call(consoleDoc2, http.MethodPost, "/api/v1/share_link/delete", map[string]any{"kb_id": k1.ID, "id": created.ID}), nil)

		// turned off and on again by full control
		wideF := env.create(consoleFull, link(k1, env.node["F"], wideAnonymous))
		v := newVisitor("198.51.100.77")
		env.wantDoc("R", env.read(v, k1, wideF.Token, env.node["R"]), "R")
		off := func(m map[string]any) { m["include_partial"] = false }
		env.ok("turned off", update(consoleFull, wideF.ID, off), nil)
		env.wantCode("R once turned off", env.read(v, k1, wideF.Token, env.node["R"]), domain.ErrCodeShareLinkOutOfScope.Code, "R")
		if row := env.row(wideF.ID); row.IncludePartial || row.SessionVersion != 2 {
			t.Errorf("turned off: %+v", row)
		}
		env.refused("on again without confirming", update(consoleFull, wideF.ID, optionOnly), domain.ErrShareLinkPartial.Error())
		env.ok("on again", update(consoleFull, wideF.ID, both), nil)
		env.wantDoc("R again", env.read(v, k1, wideF.Token, env.node["R"]), "R")
		var audits domain.ShareLinkAuditsResp
		env.ok("audits", env.call(consoleFull, http.MethodGet, "/api/v1/share_link/audits"+q+"&link_id="+wideF.ID+"&page=1&per_page=10", nil), &audits)
		if len(audits.Data) != 3 {
			t.Fatalf("audits: %d", len(audits.Data))
		}
		on, offed := audits.Data[0].Change, audits.Data[1].Change
		if !on.IncludePartial || on.Before == nil || on.Before.IncludePartial || offed.IncludePartial || offed.Before == nil || !offed.Before.IncludePartial {
			t.Errorf("audits: %+v / %+v", on, offed)
		}
	})

	t.Run("a form opened before the option was turned off", func(t *testing.T) {
		w := env.create(consoleFull, link(k1, env.node["F"], wideAnonymous))
		opened := w.UpdatedAt.UTC().Format(time.RFC3339Nano)
		env.ok("turned off", update(consoleFull, w.ID, func(m map[string]any) { m["include_partial"], m["updated_at"] = false, opened }), nil)
		env.refused("the form opened before", update(consoleFull, w.ID, func(m map[string]any) {
			m["include_partial"], m["confirm_partial"], m["updated_at"] = true, true, opened
		}), domain.ErrShareLinkChanged.Error())
		if env.row(w.ID).IncludePartial {
			t.Error("turned on again by a form opened before")
		}
	})

	// the creation sent again with the same Idempotency-Key after the one
	// who sent it lost full control: not the earlier answer with the token
	// and password of a link they may no longer copy
	t.Run("created again after losing full control", func(t *testing.T) {
		role := "it-full-lost"
		u := &domain.User{ID: uuid.NewString(), Account: "it-full-lost-" + env.tag, Role: consts.UserRoleUser, CreatedAt: time.Now(), LastAccess: time.Now()}
		env.must(env.db.Create(u).Error)
		member := &domain.KBUsers{KBId: k1.ID, UserId: u.ID, Perm: consts.UserKBPermissionFullControl, CreatedAt: time.Now()}
		env.must(env.db.Create(member).Error)
		env.users[role] = u.ID
		key := uuid.NewString()
		body, err := json.Marshal(link(k1, env.node["PF"], func(m map[string]any) { both(m); m["password"] = "it-partial-9" }))
		env.must(err)
		send := func() (*httptest.ResponseRecorder, pwResp) {
			req := httptest.NewRequest(http.MethodPost, "/api/v1/share_link", bytes.NewReader(body))
			req.Header.Set("Content-Type", "application/json")
			req.Header.Set("Authorization", "Bearer "+env.bearer(role))
			req.Header.Set("Idempotency-Key", key)
			req.Header.Set("Idempotency-Retry", "1")
			rec := httptest.NewRecorder()
			env.e.ServeHTTP(rec, req)
			var r pwResp
			env.must(json.Unmarshal(rec.Body.Bytes(), &r))
			return rec, r
		}
		if _, r := send(); !r.Success {
			t.Fatalf("create: %+v", r)
		}
		if rec, r := send(); !r.Success || rec.Header().Get("Idempotency-Replayed") == "" {
			t.Fatalf("sent again with full control: %s", rec.Body)
		}
		env.must(env.db.Model(member).Update("perm", consts.UserKBPermissionDocManage).Error)
		rec, r := send()
		if r.Success || strings.Contains(rec.Body.String(), "it-partial-9") || rec.Header().Get("Idempotency-Replayed") != "" {
			t.Fatalf("sent again without full control: the earlier answer: %s", rec.Body)
		}
		if !strings.HasPrefix(r.Message, domain.ErrShareLinkPartialRight.Error()) {
			t.Errorf("refused with %q", r.Message)
		}
	})
}

// TestIntegrationShareLinkVisitWriteFails: when the visits cannot be
// written, the pages open as before; counting starts again once they can.
func TestIntegrationShareLinkVisitWriteFails(t *testing.T) {
	env := newShareLinkEnv(t)
	k1 := env.k1
	env.switchOn(consoleFull, k1, true)
	l := env.create(consoleDoc, link(k1, env.node["D"], anonymous))
	v := newVisitor("198.51.100.80")
	if r, _ := env.open(v, k1, l.Token); !r.Success {
		t.Fatalf("open: %s", r.Message)
	}
	env.uc.FlushVisits()

	env.must(env.db.Exec("ALTER TABLE share_link_visits RENAME TO share_link_visits_off").Error)
	renamed := true
	t.Cleanup(func() {
		if renamed {
			env.db.Exec("ALTER TABLE share_link_visits_off RENAME TO share_link_visits")
		}
	})
	for i := 0; i < 3; i++ {
		env.wantDoc("while visits cannot be written", env.read(v, k1, l.Token, env.node["D"]), "D")
		env.uc.FlushVisits() // fails
	}
	if !strings.Contains(env.logs.String(), "write share link visits failed") {
		t.Error("the failure is not logged")
	}
	if row := env.row(l.ID); row.VisitCount != 0 {
		t.Errorf("counted %d", row.VisitCount)
	}
	env.must(env.db.Exec("ALTER TABLE share_link_visits_off RENAME TO share_link_visits").Error)
	renamed = false
	env.wantDoc("written again", env.read(v, k1, l.Token, env.node["D"]), "D")
	env.uc.FlushVisits()
	if row := env.row(l.ID); row.VisitCount != 1 {
		t.Errorf("counted %d after the failure", row.VisitCount)
	}
}

// TestIntegrationShareLinkGuessTogether: passwords sent all at once are
// compared no more often than the limits allow one after the other (ADR
// "密码输错限制"). Against a real Redis with PW_IT_REDIS_ADDR (and
// PW_IT_REDIS_PASSWORD), else miniredis.
func TestIntegrationShareLinkGuessTogether(t *testing.T) {
	env := newShareLinkEnv(t)
	k1 := env.k1
	sqlDB, err := env.db.DB.DB()
	env.must(err)
	sqlDB.SetMaxOpenConns(10) // as with MySQL: the tries wait for a connection, not the database
	srv := cachetest.Start(t)
	rdb, err := cache.NewCache(srv.Config("", "", 0, "pwit-guess-"+env.tag+":"))
	env.must(err)
	lg := &log.Logger{Logger: slog.New(slog.NewTextHandler(env.logs, nil))}
	db := env.db
	uc := usecase.NewShareLinkUsecase(pgrepo.NewShareLinkRepo(db, lg), env.repo, env.nodes, pgrepo.NewNavRepository(db, lg),
		pgrepo.NewUserRepository(db, lg), env.kbs, pgrepo.NewUserAccessRepository(db, lg), rdb, env.cfg, lg)
	env.switchOn(consoleFull, k1, true)

	type tally struct{ right, wrong, tooMany int }
	// burst sends n tries at once; try i from ip(i) with password pw(i)
	burst := func(l domain.CreateShareLinkResp, n int, ip func(int) string, pw func(int) string) tally {
		var (
			mu  sync.Mutex
			got tally
			wg  sync.WaitGroup
		)
		start := make(chan struct{})
		for i := 0; i < n; i++ {
			wg.Add(1)
			go func(i int) {
				defer wg.Done()
				<-start
				g, code, _, err := uc.Verify(env.ctx, usecase.ShareLinkRequest{KBID: k1.ID, Token: l.Token,
					Cookie: func(string) string { return "" }, IP: ip(i), UserAgent: "it"}, pw(i))
				mu.Lock()
				defer mu.Unlock()
				switch {
				case err != nil:
					t.Errorf("try %d: %v", i, err)
				case g != nil:
					got.right++
				case code != nil && code.Code == domain.ErrCodeShareLinkWrongPassword.Code:
					got.wrong++
				case code != nil && code.Code == domain.ErrCodeShareLinkTooMany.Code:
					got.tooMany++
				default:
					t.Errorf("try %d: %v", i, code)
				}
			}(i)
		}
		close(start)
		wg.Wait()
		return got
	}
	same := func(ip string) func(int) string { return func(int) string { return ip } }
	wrongOnly := func(i int) string { return fmt.Sprintf("guess-%d", i) }
	// every tenth try has the password
	mixed := func(right string) func(int) string {
		return func(i int) string {
			if i%10 == 0 {
				return right
			}
			return wrongOnly(i)
		}
	}

	t.Run("one address", func(t *testing.T) {
		l := env.create(consoleDoc, link(k1, env.node["D"], func(m map[string]any) { m["password"] = "it-together-1" }))
		if got := burst(l, 200, same("203.0.113.150"), wrongOnly); got.wrong != domain.ShareLinkClientFailures || got.right != 0 {
			t.Fatalf("200 wrong ones at once: %+v, want %d compared", got, domain.ShareLinkClientFailures)
		}
		if got := burst(l, 200, same("203.0.113.150"), mixed("it-together-1")); got.right+got.wrong != 0 {
			t.Errorf("after the limit, with the password among them: %+v", got)
		}
	})

	t.Run("many addresses", func(t *testing.T) {
		l := env.create(consoleDoc, link(k1, env.node["D"], func(m map[string]any) { m["password"] = "it-together-2" }))
		spread := func(i int) string { return fmt.Sprintf("198.18.%d.%d", i/250, 1+i%250) }
		if got := burst(l, 500, spread, wrongOnly); got.wrong != domain.ShareLinkLinkFailures || got.right != 0 {
			t.Fatalf("500 wrong ones at once: %+v, want %d compared", got, domain.ShareLinkLinkFailures)
		}
		if got := burst(l, 500, func(i int) string { return fmt.Sprintf("198.19.%d.%d", i/250, 1+i%250) }, mixed("it-together-2")); got.right+got.wrong != 0 {
			t.Errorf("after the limit, with the password among them: %+v", got)
		}
		uc.FlushVisits()
		if r := env.row(l.ID); r.PasswordFailures != int64(domain.ShareLinkLinkFailures) {
			t.Errorf("recorded %d wrong passwords", r.PasswordFailures)
		}
	})

	t.Run("the right password is not a wrong one", func(t *testing.T) {
		l := env.create(consoleDoc, link(k1, env.node["D"], func(m map[string]any) { m["password"] = "it-together-3" }))
		ip := same("203.0.113.151")
		for i := 0; i < domain.ShareLinkClientFailures-1; i++ {
			if got := burst(l, 1, ip, wrongOnly); got.wrong != 1 {
				t.Fatalf("wrong %d: %+v", i, got)
			}
		}
		for i := 0; i < 3; i++ {
			if got := burst(l, 1, ip, func(int) string { return "it-together-3" }); got.right != 1 {
				t.Fatalf("the password, time %d: %+v", i, got)
			}
		}
		// one try is left: of many at once, one is compared
		if got := burst(l, 50, ip, wrongOnly); got.wrong != 1 || got.right != 0 {
			t.Errorf("then 50 wrong ones at once: %+v, want the last try left compared", got)
		}
		if got := burst(l, 50, ip, mixed("it-together-3")); got.right+got.wrong != 0 {
			t.Errorf("after the limit, with the password among them: %+v", got)
		}
	})

	// people behind one address (an office) typing the password at the same
	// time: the tries being compared hold the places, the others wait for
	// them instead of being told there were too many wrong ones
	t.Run("the right password from many behind one address at once", func(t *testing.T) {
		l := env.create(consoleDoc, link(k1, env.node["D"], func(m map[string]any) { m["password"] = "it-together-4" }))
		for i, n := range []int{6, 20} {
			ip := same(fmt.Sprintf("203.0.113.%d", 160+i))
			if got := burst(l, n, ip, func(int) string { return "it-together-4" }); got.right != n {
				t.Errorf("%d at once: %+v, want all let in", n, got)
			}
		}
		// with one wrong one among them, only the wrong one is not let in
		if got := burst(l, 6, same("203.0.113.170"), func(i int) string {
			if i == 0 {
				return "nope-nope"
			}
			return "it-together-4"
		}); got.right != 5 || got.wrong != 1 {
			t.Errorf("one wrong among 6: %+v", got)
		}
	})
}

// TestIntegrationShareLinkReview: what the review of the first version found
// (docs/adr/ADR-0002-external-share-links.md).
func TestIntegrationShareLinkReview(t *testing.T) {
	env := newShareLinkEnv(t)
	k1 := env.k1
	env.switchOn(consoleFull, k1, true)
	env.mode(k1, domain.FileAccessEnforce)
	open, closed := perms(pOpen, pOpen, pOpen), perms(pPartial, pClosed, pClosed)
	q := "?kb_id=" + k1.ID
	update := func(role string, l domain.CreateShareLinkResp, change func(m map[string]any)) pwResp {
		m := map[string]any{"kb_id": k1.ID, "id": l.ID, "access": "password", "password": "",
			"expires_at": l.ExpiresAt.UTC().Format(time.RFC3339Nano)}
		if change != nil {
			change(m)
		}
		return env.call(role, http.MethodPost, "/api/v1/share_link/update", m)
	}
	list := func(role, query string) domain.ShareLinkListResp {
		t.Helper()
		var r domain.ShareLinkListResp
		env.ok("list", env.call(role, http.MethodGet, "/api/v1/share_link/list"+q+"&page=1&per_page=100"+query, nil), &r)
		return r
	}
	item := func(r domain.ShareLinkListResp, id string) *domain.ShareLinkItem {
		for _, it := range r.Data {
			if it.ID == id {
				return it
			}
		}
		return nil
	}

	t.Run("a form opened before another change saves nothing", func(t *testing.T) {
		l := env.create(consoleDoc, link(k1, env.node["D"], anonymous))
		opened := l.UpdatedAt.UTC().Format(time.RFC3339Nano)
		// full control sets a password meanwhile
		env.ok("password", update(consoleFull, l, func(m map[string]any) { m["password"], m["updated_at"] = "it-tight-1", opened }), nil)
		// the creator saves the form opened before: anonymous again
		env.refused("stale form", update(consoleDoc, l, func(m map[string]any) { m["access"], m["updated_at"] = "anonymous", opened }),
			domain.ErrShareLinkChanged.Error())
		if env.row(l.ID).PasswordHash == "" {
			t.Fatal("the password was undone")
		}
		// with the form opened again it is a choice
		now := env.row(l.ID).UpdatedAt.UTC().Format(time.RFC3339Nano)
		env.ok("fresh form", update(consoleDoc, l, func(m map[string]any) { m["access"], m["updated_at"] = "anonymous", now }), nil)
	})

	// someone changes only the expiry at the moment the link is disabled
	// (after the disabling read it): it is disabled all the same, and the
	// change read before it is not saved over it
	t.Run("disabled while the expiry is changed", func(t *testing.T) {
		l := env.create(consoleFull, link(k1, env.node["D"], anonymous))
		opened := env.row(l.ID).UpdatedAt.UTC().Format(time.RFC3339Nano)
		hook := "it_change_while_disabling_" + env.tag
		armed := true
		env.must(env.db.Callback().Query().After("gorm:query").Register(hook, func(tx *gorm.DB) {
			if !armed || tx.Statement.Table != (domain.ShareLink{}).TableName() {
				return
			}
			armed = false
			env.must(tx.Session(&gorm.Session{NewDB: true}).Exec("UPDATE share_links SET expires_at = ?, updated_at = ? WHERE id = ?",
				time.Now().Add(48*time.Hour), time.Now().Add(time.Second), l.ID).Error)
		}))
		t.Cleanup(func() { _ = env.db.Callback().Query().Remove(hook) })
		env.ok("disable", env.call(consoleFull, http.MethodPost, "/api/v1/share_link/disable", map[string]any{"kb_id": k1.ID, "ids": []string{l.ID}}), nil)
		if armed {
			t.Fatal("the disabling read nothing")
		}
		if env.row(l.ID).DisabledAt == nil {
			t.Fatalf("not disabled: %+v", env.row(l.ID))
		}
		r, _ := env.open(newVisitor("198.18.20.1"), k1, l.Token)
		env.wantCode("open", r, domain.ErrCodeShareLinkDisabled.Code)
		// a form opened before: refused, the link stays disabled
		env.refused("form opened before", update(consoleFull, l, func(m map[string]any) { m["access"], m["confirm_open"], m["updated_at"] = "anonymous", true, opened }),
			domain.ErrShareLinkChanged.Error())
		if env.row(l.ID).DisabledAt == nil {
			t.Fatal("enabled again by a change read before")
		}
		// disabling again is done already
		env.ok("again", env.call(consoleFull, http.MethodPost, "/api/v1/share_link/disable", map[string]any{"kb_id": k1.ID, "ids": []string{l.ID}}), nil)
	})

	t.Run("a new password ends a lock", func(t *testing.T) {
		l := env.create(consoleFull, link(k1, env.node["D"], func(m map[string]any) { m["password"] = "it-locked-2" }))
		for i := 0; i < domain.ShareLinkLinkFailures; i++ {
			env.verify(newVisitor(fmt.Sprintf("198.18.10.%d", i+1)), k1, l.Token, "nope-nope")
		}
		if rec := env.verify(newVisitor("198.18.11.1"), k1, l.Token, "it-locked-2"); rec.Code != http.StatusTooManyRequests {
			t.Fatalf("locked: %d %s", rec.Code, rec.Body)
		}
		env.ok("new password", update(consoleFull, l, func(m map[string]any) { m["password"] = "it-unlocked-2" }), nil)
		for _, ip := range []string{"198.18.11.2", "198.18.10.1"} { // someone new, one who typed a wrong one
			if r := decodeResp(env.verify(newVisitor(ip), k1, l.Token, "it-unlocked-2")); !r.Success {
				t.Errorf("after the new password, from %s: %s", ip, r.Message)
			}
		}
	})

	t.Run("a folder moved below its own, partly published", func(t *testing.T) {
		// G > (U > S, I); then U moves to the top and G below it, and only
		// G is published again: in the release G is below U and U below G
		env.add("G", "", true, open)
		env.add("U", "G", true, open)
		env.add("S", "U", false, open)
		env.add("I", "G", false, open)
		env.release(k1, "G", "U", "S", "I")
		l := env.create(consoleFull, link(k1, env.node["G"], anonymous))
		v := newVisitor("198.51.100.90")
		if r, o := env.open(v, k1, l.Token); !r.Success || !treeIDs(o.Tree)[env.node["S"]] {
			t.Fatalf("before the move: %s", r.Message)
		}
		env.must(env.db.Model(&domain.Node{}).Where("id = ?", env.node["U"]).Update("parent_id", "").Error)
		env.must(env.db.Model(&domain.Node{}).Where("id = ?", env.node["G"]).Update("parent_id", env.node["U"]).Error)
		env.release(k1, "G")
		r, _ := env.open(v, k1, l.Token)
		env.wantCode("G in a loop", r, domain.ErrCodeShareLinkUnavailable.Code, "U", "S")
		env.wantCode("S of the folder above", env.read(v, k1, l.Token, env.node["S"]), domain.ErrCodeShareLinkUnavailable.Code, "S")
		var p domain.ShareLinkPreviewResp
		env.ok("preview", env.call(consoleFull, http.MethodGet, "/api/v1/share_link/preview"+q+"&node_id="+env.node["G"], nil), &p)
		if p.Shareable || p.Reason != domain.ErrShareLinkUnsettled.Error() {
			t.Errorf("preview: %+v", p)
		}
		env.refused("create", env.call(consoleFull, http.MethodPost, "/api/v1/share_link", link(k1, env.node["U"], anonymous)), domain.ErrShareLinkUnsettled.Error())
		// U published too: G is below U, and its link shows G and I only
		env.release(k1, "U")
		r, o := env.open(v, k1, l.Token)
		if !r.Success || !treeIDs(o.Tree)[env.node["I"]] || treeIDs(o.Tree)[env.node["S"]] || treeIDs(o.Tree)[env.node["U"]] {
			t.Errorf("after publishing U: %s %v", r.Message, o.Tree)
		}
		env.wantCode("S after publishing U", env.read(v, k1, l.Token, env.node["S"]), domain.ErrCodeShareLinkOutOfScope.Code, "S")
	})

	// what a link shows is below the shared folder both in the latest
	// release and in the tree as it is now: moved out, it is gone at once;
	// moved in, it is shown once published there
	t.Run("moved out, then only a document of it published", func(t *testing.T) {
		publish := func(labels ...string) {
			t.Helper()
			ids := make([]string, len(labels))
			for i, l := range labels {
				ids[i] = env.node[l]
			}
			_, err := env.kbs.PublishRelease(env.ctx, &domain.KBRelease{ID: uuid.NewString(), KBID: k1.ID, Tag: "v", Message: "m", PublisherId: env.users[consoleDoc]}, nil, ids)
			env.must(err)
		}
		move := func(label, parent string) {
			t.Helper()
			env.must(env.db.Model(&domain.Node{}).Where("id = ?", env.node[label]).Update("parent_id", env.node[parent]).Error)
		}
		img := env.file(k1)
		env.add("MG", "", true, open)
		env.add("MU", "MG", true, open)
		env.add("MX", "MU", false, open)
		env.draft(k1, "MX", img)
		env.add("MO", "MG", false, open) // its own permissions, open
		env.add("MC", "MG", true, closed)
		env.add("MI", "", false, open)
		publish("MG", "MU", "MX", "MO", "MC", "MI")
		l := env.create(consoleFull, link(k1, env.node["MG"], anonymous))
		v := newVisitor("198.51.100.96")
		shown := func(what string) map[string]bool {
			t.Helper()
			r, o := env.open(v, k1, l.Token)
			if !r.Success {
				t.Fatalf("%s: %s", what, r.Message)
			}
			return treeIDs(o.Tree)
		}
		picture := func() int { return env.send(v, k1, "", http.MethodGet, "/static-file/"+img, "").Code }
		if got := shown("before"); !got[env.node["MU"]] || !got[env.node["MX"]] || !got[env.node["MO"]] || got[env.node["MI"]] {
			t.Fatalf("before: %v", got)
		}
		env.wantDoc("MX before", env.read(v, k1, l.Token, env.node["MX"]), "MX")
		if code := picture(); code != http.StatusOK {
			t.Fatalf("picture before: %d", code)
		}

		// MU moved to the top, not published: gone at once with what it holds
		move("MU", "")
		if got := shown("MU moved out"); got[env.node["MU"]] || got[env.node["MX"]] || !got[env.node["MO"]] {
			t.Errorf("MU moved out: %v", got)
		}
		env.wantCode("MX of MU moved out", env.read(v, k1, l.Token, env.node["MX"]), domain.ErrCodeShareLinkOutOfScope.Code, "MX")
		time.Sleep(2100 * time.Millisecond) // what is known of the picture is kept 2 seconds
		if code := picture(); code == http.StatusOK {
			t.Error("the picture of MX after MU moved out")
		}
		// a new document of MU published alone: MU still below MG in the
		// release, not in the tree
		env.add("MN", "MU", false, open)
		publish("MN")
		if got := shown("MN published"); got[env.node["MU"]] || got[env.node["MN"]] || got[env.node["MX"]] {
			t.Errorf("MN published: %v", got)
		}
		env.wantCode("MN", env.read(v, k1, l.Token, env.node["MN"]), domain.ErrCodeShareLinkOutOfScope.Code, "MN")

		// a document with its own permissions moved below the closed MC:
		// gone at once, not only once published
		move("MO", "MC")
		if got := shown("MO below MC"); got[env.node["MO"]] {
			t.Errorf("MO below the closed MC: %v", got)
		}
		env.wantCode("MO", env.read(v, k1, l.Token, env.node["MO"]), domain.ErrCodeShareLinkOutOfScope.Code, "MO")

		// moved in: shown once published there
		move("MI", "MG")
		if got := shown("MI moved in"); got[env.node["MI"]] {
			t.Errorf("MI moved in, not published: %v", got)
		}
		publish("MI")
		if got := shown("MI published"); !got[env.node["MI"]] {
			t.Errorf("MI published below MG: %v", got)
		}
		// moved within the folder and renamed, not published: still shown
		env.add("MW", "MG", true, open)
		publish("MW")
		move("MI", "MW")
		env.must(env.db.Model(&domain.Node{}).Where("id = ?", env.node["MI"]).Update("name", "renamed").Error)
		if got := shown("MI moved within"); !got[env.node["MI"]] {
			t.Errorf("MI moved within MG: %v", got)
		}
		env.wantDoc("MI", env.read(v, k1, l.Token, env.node["MI"]), "MI")
	})

	// tidying up: a document taken out of a folder to the shared folder
	// itself, then that folder moved away (published there or not), stays
	// shown; what was published outside the shared folder is not shown by
	// being moved in
	t.Run("a document taken out of a folder, the folder moved away", func(t *testing.T) {
		publish := func(labels ...string) {
			t.Helper()
			ids := make([]string, len(labels))
			for i, l := range labels {
				ids[i] = env.node[l]
			}
			_, err := env.kbs.PublishRelease(env.ctx, &domain.KBRelease{ID: uuid.NewString(), KBID: k1.ID, Tag: "v", Message: "m", PublisherId: env.users[consoleDoc]}, nil, ids)
			env.must(err)
		}
		move := func(label, parent string) {
			t.Helper()
			env.must(env.db.Model(&domain.Node{}).Where("id = ?", env.node[label]).Update("parent_id", env.node[parent]).Error)
		}
		img := env.file(k1)
		env.add("TG", "", true, open)
		env.add("TU", "TG", true, open)
		env.add("TD", "TU", false, open) // taken out to TG
		env.draft(k1, "TD", img)
		env.add("TE", "TU", false, open) // leaves with TU
		env.add("TF", "TU", true, open)  // a folder taken out to TG
		env.add("TFD", "TF", false, open)
		env.add("TY", "TG", false, open) // published outside, moved back
		env.add("TZ", "", false, open)   // published outside, moved in
		publish("TG", "TU", "TD", "TE", "TF", "TFD", "TY", "TZ")
		l := env.create(consoleFull, link(k1, env.node["TG"], anonymous))
		v := newVisitor("198.51.100.97")
		var top map[string]bool
		shown := func(what string) map[string]bool {
			t.Helper()
			r, o := env.open(v, k1, l.Token)
			if !r.Success {
				t.Fatalf("%s: %s", what, r.Message)
			}
			top = map[string]bool{}
			for _, n := range o.Tree {
				top[n.ID] = true
			}
			return treeIDs(o.Tree)
		}
		want := func(what string, got map[string]bool, in, out []string) {
			t.Helper()
			for _, label := range in {
				if !got[env.node[label]] {
					t.Errorf("%s: %s not shown", what, label)
				}
			}
			for _, label := range out {
				if got[env.node[label]] {
					t.Errorf("%s: %s shown", what, label)
				}
			}
		}
		move("TY", "")
		publish("TY")
		move("TY", "TG")
		move("TZ", "TG")

		move("TD", "TG")
		move("TF", "TG")
		move("TU", "")
		got := shown("TU moved away")
		want("TU moved away", got, []string{"TD", "TF", "TFD"}, []string{"TU", "TE", "TY", "TZ"})
		if !top[env.node["TD"]] || !top[env.node["TF"]] {
			t.Errorf("TU moved away: TD and TF not right below TG: %v", top)
		}
		env.wantDoc("TD", env.read(v, k1, l.Token, env.node["TD"]), "TD")
		env.wantCode("TE", env.read(v, k1, l.Token, env.node["TE"]), domain.ErrCodeShareLinkOutOfScope.Code, "TE")

		publish("TU")
		got = shown("TU published away")
		want("TU published away", got, []string{"TD", "TF", "TFD"}, []string{"TU", "TE", "TY", "TZ"})
		if !top[env.node["TD"]] || !top[env.node["TF"]] {
			t.Errorf("TU published away: TD and TF not right below TG: %v", top)
		}
		env.wantDoc("TD", env.read(v, k1, l.Token, env.node["TD"]), "TD")
		env.wantDoc("TFD", env.read(v, k1, l.Token, env.node["TFD"]), "TFD")
		env.wantCode("TY", env.read(v, k1, l.Token, env.node["TY"]), domain.ErrCodeShareLinkOutOfScope.Code, "TY")
		env.wantCode("TZ", env.read(v, k1, l.Token, env.node["TZ"]), domain.ErrCodeShareLinkOutOfScope.Code, "TZ")
		if code := env.send(v, k1, "", http.MethodGet, "/static-file/"+img, "").Code; code != http.StatusOK {
			t.Errorf("the picture of TD: %d", code)
		}

		// all published: as before
		publish("TD", "TF", "TY", "TZ")
		want("all published", shown("all published"), []string{"TD", "TF", "TFD", "TY", "TZ"}, []string{"TU", "TE"})
	})

	// what was published outside the shared folder, in a folder moved in
	// with it, is shown only once published there: what decides is where
	// its own version was published, not where the folder's was
	t.Run("a folder moved in, with what was published in it outside", func(t *testing.T) {
		publish := func(labels ...string) {
			t.Helper()
			ids := make([]string, len(labels))
			for i, l := range labels {
				ids[i] = env.node[l]
			}
			_, err := env.kbs.PublishRelease(env.ctx, &domain.KBRelease{ID: uuid.NewString(), KBID: k1.ID, Tag: "v", Message: "m", PublisherId: env.users[consoleDoc]}, nil, ids)
			env.must(err)
		}
		move := func(label, parent string) {
			t.Helper()
			env.must(env.db.Model(&domain.Node{}).Where("id = ?", env.node[label]).Update("parent_id", env.node[parent]).Error)
		}
		env.add("XG", "", true, open)
		env.add("XP", "XG", true, open)
		env.add("XU", "XP", true, open)
		env.add("XO", "XU", false, open) // changed outside
		env.add("XX", "", true, open)    // outside
		env.add("XE", "", false, open)   // never below XG
		publish("XG", "XP", "XU", "XO", "XX", "XE")
		l := env.create(consoleFull, link(k1, env.node["XG"], anonymous))
		v := newVisitor("198.51.100.98")
		shown := func(what string) map[string]bool {
			t.Helper()
			r, o := env.open(v, k1, l.Token)
			if !r.Success {
				t.Fatalf("%s: %s", what, r.Message)
			}
			return treeIDs(o.Tree)
		}
		if got := shown("before"); !got[env.node["XO"]] {
			t.Fatalf("before: %v", got)
		}

		// XP moved outside and published there; then, below it, a new
		// document with a picture, a new version of XO and XE moved in,
		// each published there
		move("XP", "XX")
		publish("XP")
		img := env.file(k1)
		env.add("XN", "XU", false, open)
		env.draft(k1, "XN", img)
		changed := "<p>changed-outside-" + env.tag + "</p>"
		_, err := env.nodes.UpdateNodeContent(env.ctx, &domain.UpdateNodeReq{ID: env.node["XO"], KBID: k1.ID, Content: &changed}, env.users[consoleDoc])
		env.must(err)
		move("XE", "XU")
		publish("XN", "XO", "XE")

		// XU moved into XG, not published
		move("XU", "XG")
		got := shown("XU moved in")
		for _, label := range []string{"XN", "XO", "XE"} {
			if got[env.node[label]] {
				t.Errorf("XU moved in, not published: %s shown", label)
			}
			r := env.read(v, k1, l.Token, env.node[label])
			env.wantCode(label+" moved in", r, domain.ErrCodeShareLinkOutOfScope.Code, label)
			if strings.Contains(string(r.Data), "changed-outside") {
				t.Errorf("%s: what was changed outside is shown", label)
			}
		}
		picture := func() int { return env.send(v, k1, "", http.MethodGet, "/static-file/"+img, "").Code }
		if code := picture(); code == http.StatusOK {
			t.Error("the picture of XN before XU is published below XG")
		}

		// published there: shown
		publish("XU", "XN", "XO", "XE")
		got = shown("XU published")
		for _, label := range []string{"XU", "XN", "XO", "XE"} {
			if !got[env.node[label]] {
				t.Errorf("XU published below XG: %s not shown", label)
			}
		}
		env.wantDoc("XN", env.read(v, k1, l.Token, env.node["XN"]), "XN")
		if r := env.read(v, k1, l.Token, env.node["XO"]); !r.Success || !strings.Contains(string(r.Data), "changed-outside") {
			t.Errorf("XO published below XG: %s", r.Data)
		}
		time.Sleep(2100 * time.Millisecond) // what is known of the picture is kept 2 seconds
		if code := picture(); code != http.StatusOK {
			t.Errorf("the picture of XN once published below XG: %d", code)
		}
	})

	// a folder moved out whole and published outside is shown again, with
	// what is in it, only once published back below the shared folder:
	// its own version was published outside
	t.Run("a folder moved out whole, published outside and moved back", func(t *testing.T) {
		publish := func(labels ...string) {
			t.Helper()
			ids := make([]string, len(labels))
			for i, l := range labels {
				ids[i] = env.node[l]
			}
			_, err := env.kbs.PublishRelease(env.ctx, &domain.KBRelease{ID: uuid.NewString(), KBID: k1.ID, Tag: "v", Message: "m", PublisherId: env.users[consoleDoc]}, nil, ids)
			env.must(err)
		}
		move := func(label, parent string) {
			t.Helper()
			env.must(env.db.Model(&domain.Node{}).Where("id = ?", env.node[label]).Update("parent_id", env.node[parent]).Error)
		}
		env.add("WG", "", true, open)
		env.add("WU", "WG", true, open)
		env.add("WD", "WU", false, open)
		env.add("WX", "", true, open) // outside
		publish("WG", "WU", "WD", "WX")
		l := env.create(consoleFull, link(k1, env.node["WG"], anonymous))
		v := newVisitor("198.51.100.97")
		shown := func(what string) map[string]bool {
			t.Helper()
			r, o := env.open(v, k1, l.Token)
			if !r.Success {
				t.Fatalf("%s: %s", what, r.Message)
			}
			return treeIDs(o.Tree)
		}
		move("WU", "WX")
		publish("WU")
		move("WU", "WG")
		if got := shown("moved back"); got[env.node["WU"]] || got[env.node["WD"]] {
			t.Errorf("moved back, not published: %v", got)
		}
		env.wantCode("WD moved back", env.read(v, k1, l.Token, env.node["WD"]), domain.ErrCodeShareLinkOutOfScope.Code, "WD")
		publish("WU") // the folder only
		if got := shown("published back"); !got[env.node["WU"]] || !got[env.node["WD"]] {
			t.Errorf("WU published back: %v", got)
		}
		env.wantDoc("WD", env.read(v, k1, l.Token, env.node["WD"]), "WD")
	})

	t.Run("a folder above that was never published", func(t *testing.T) {
		env.add("NP", "", true, closed) // never published
		env.add("NPD", "NP", false, open)
		env.release(k1, "NPD")
		var p domain.ShareLinkPreviewResp
		env.ok("preview", env.call(consoleFull, http.MethodGet, "/api/v1/share_link/preview"+q+"&node_id="+env.node["NPD"], nil), &p)
		if p.Shareable || p.Reason != domain.ErrShareLinkRestricted.Error() {
			t.Errorf("below a closed folder never published: %+v", p)
		}
		env.setPerms(env.node["NP"], open)
		l := env.create(consoleFull, link(k1, env.node["NPD"], anonymous))
		env.wantDoc("the folder open now", env.read(newVisitor("198.51.100.91"), k1, l.Token, env.node["NPD"]), "NPD")
		env.setPerms(env.node["NP"], closed)
		env.wantCode("closed again", env.read(newVisitor("198.51.100.92"), k1, l.Token, env.node["NPD"]), domain.ErrCodeShareLinkUnavailable.Code, "NPD")
	})

	t.Run("the picture of the link viewing, with many sessions", func(t *testing.T) {
		img := env.file(k1)
		env.add("PIC", "", false, open)
		env.draft(k1, "PIC", img)
		env.release(k1, "PIC")
		v := newVisitor("198.51.100.93")
		for i := 0; i < 2*domain.ShareLinkSessionCookies; i++ {
			l := env.create(consoleDoc, link(k1, env.node["D"], anonymous))
			if r, _ := env.open(v, k1, l.Token); !r.Success {
				t.Fatalf("open %d: %s", i, r.Message)
			}
		}
		pic := env.create(consoleDoc, link(k1, env.node["PIC"], anonymous))
		if r, _ := env.open(v, k1, pic.Token); !r.Success {
			t.Fatalf("open the picture's link: %s", r.Message)
		}
		env.wantDoc("the picture's document", env.read(v, k1, pic.Token, env.node["PIC"]), "PIC")
		for i := 0; i < 20; i++ {
			if code := env.send(v, k1, "", http.MethodGet, "/static-file/"+img, "").Code; code != http.StatusOK {
				t.Fatalf("time %d: %d", i, code)
			}
		}
	})

	t.Run("a browser name that is not UTF-8", func(t *testing.T) {
		l := env.create(consoleDoc, link(k1, env.node["D"], anonymous))
		odd, plain := newVisitor("198.51.100.94"), newVisitor("198.51.100.95")
		odd.ua = "Mozilla/5.0 \xff\xfe\x00(odd)"
		env.uc.FlushVisits()
		env.wantDoc("odd", env.read(odd, k1, l.Token, env.node["D"]), "D")
		env.wantDoc("plain", env.read(plain, k1, l.Token, env.node["D"]), "D")
		env.uc.FlushVisits() // one batch
		var visits []domain.ShareLinkVisit
		env.must(env.db.Where("link_id = ?", l.ID).Order("ip").Find(&visits).Error)
		if len(visits) != 2 || visits[0].UserAgent != "Mozilla/5.0 \uFFFD(odd)" || env.row(l.ID).VisitCount != 2 {
			t.Errorf("visits: %+v", visits)
		}
	})

	t.Run("passwords of more than 72 bytes", func(t *testing.T) {
		env.refused("25 Chinese characters", env.call(consoleDoc, http.MethodPost, "/api/v1/share_link",
			link(k1, env.node["D"], func(m map[string]any) { m["password"] = strings.Repeat("密", 25) })), domain.ErrShareLinkPasswordBytes.Error())
		l := env.create(consoleDoc, link(k1, env.node["D"], func(m map[string]any) { m["password"] = strings.Repeat("密", 24) }))
		if r := decodeResp(env.verify(newVisitor("198.51.100.96"), k1, l.Token, strings.Repeat("密", 24))); !r.Success {
			t.Errorf("24: %s", r.Message)
		}
		env.refused("changed to 25", update(consoleDoc, l, func(m map[string]any) { m["password"] = strings.Repeat("密", 25) }), domain.ErrShareLinkPasswordBytes.Error())
	})

	t.Run("a title of 600 characters", func(t *testing.T) {
		env.add("LONG", "", false, open)
		long := strings.Repeat("长", 600)
		env.must(env.db.Model(&domain.Node{}).Where("id = ?", env.node["LONG"]).Update("name", long).Error)
		env.release(k1, "LONG")
		l := env.create(consoleDoc, link(k1, env.node["LONG"], anonymous))
		if it := item(list(consoleDoc, "&node_id="+env.node["LONG"]), l.ID); it == nil || it.NodeName != long || env.row(l.ID).NodeName != long {
			t.Errorf("item: %+v", it)
		}
		env.ok("disable", env.call(consoleDoc, http.MethodPost, "/api/v1/share_link/disable", map[string]any{"kb_id": k1.ID, "ids": []string{l.ID}}), nil)
	})

	t.Run("creating again after a change", func(t *testing.T) {
		key := uuid.NewString()
		body, err := json.Marshal(link(k1, env.node["D"], nil))
		env.must(err)
		send := func() (*httptest.ResponseRecorder, domain.CreateShareLinkResp) {
			req := httptest.NewRequest(http.MethodPost, "/api/v1/share_link", bytes.NewReader(body))
			req.Header.Set("Content-Type", "application/json")
			req.Header.Set("Authorization", "Bearer "+env.bearer(consoleDoc))
			req.Header.Set("Idempotency-Key", key)
			req.Header.Set("Idempotency-Retry", "1")
			rec := httptest.NewRecorder()
			env.e.ServeHTTP(rec, req)
			var c domain.CreateShareLinkResp
			r := decodeResp(rec)
			if !r.Success {
				t.Fatalf("create: %s", rec.Body)
			}
			env.must(json.Unmarshal(r.Data, &c))
			return rec, c
		}
		_, first := send()
		rec, again := send()
		if rec.Header().Get("Idempotency-Replayed") == "" || again.ID != first.ID || again.Password != first.Password {
			t.Fatalf("sent twice: %s", rec.Body)
		}
		env.ok("new password", update(consoleDoc, first, func(m map[string]any) { m["password"] = "it-changed-3" }), nil)
		// a new link, not the answer about the first with its old password
		rec, after := send()
		if rec.Header().Get("Idempotency-Replayed") != "" || after.ID == first.ID {
			t.Errorf("sent again after a change: the old answer: %s", rec.Body)
		}
	})

	t.Run("a deployment secret that is too short or a placeholder", func(t *testing.T) {
		for _, secret := range []string{"CHANGE_ME", "short-secret", ""} {
			cfg := *env.cfg
			cfg.Auth.JWT.Secret = secret
			lg := &log.Logger{Logger: slog.New(slog.NewTextHandler(env.logs, nil))}
			uc := usecase.NewShareLinkUsecase(pgrepo.NewShareLinkRepo(env.db, lg), env.repo, env.nodes, pgrepo.NewNavRepository(env.db, lg),
				pgrepo.NewUserRepository(env.db, lg), env.kbs, pgrepo.NewUserAccessRepository(env.db, lg), env.rdb, &cfg, lg)
			s, err := uc.Setting(env.ctx, k1.ID, env.users[consoleFull])
			env.must(err)
			if s.Available || !strings.Contains(s.Unavailable, "JWT_SECRET") {
				t.Errorf("%q: %+v", secret, s)
			}
			if err := uc.SetEnabled(env.ctx, k1.ID, true, env.users[consoleFull]); !errors.Is(err, domain.ErrShareLinkNoSecret) {
				t.Errorf("%q: switched on: %v", secret, err)
			}
			if _, err := uc.Create(env.ctx, &domain.CreateShareLinkReq{KBID: k1.ID, NodeID: env.node["D"], Access: domain.ShareLinkAccessAnonymous, Permanent: true, ConfirmOpen: true},
				env.users[consoleFull]); !errors.Is(err, domain.ErrShareLinkNoSecret) {
				t.Errorf("%q: created: %v", secret, err)
			}
		}
		if s, err := env.uc.Setting(env.ctx, k1.ID, env.users[consoleFull]); err != nil || !s.Available || s.Unavailable != "" {
			t.Errorf("the secret of the test: %+v %v", s, err)
		}
	})

	t.Run("creators without access", func(t *testing.T) {
		u := &domain.User{ID: uuid.NewString(), Account: "it-leaving-" + env.tag, Role: consts.UserRoleUser, CreatedAt: time.Now(), LastAccess: time.Now()}
		env.must(env.db.Create(u).Error)
		env.users["leaving"] = u.ID
		env.must(env.db.Create(&domain.KBUsers{KBId: k1.ID, UserId: u.ID, Perm: consts.UserKBPermissionDocManage, CreatedAt: time.Now()}).Error)
		l := env.create("leaving", link(k1, env.node["D"], anonymous))
		if it := item(list(consoleFull, ""), l.ID); it == nil || it.CreatorWithoutAccess || it.CreatorName != u.Account {
			t.Fatalf("still a member: %+v", it)
		}
		before := list(consoleFull, "").Summary.CreatorWithoutAccess
		// no longer a member of the knowledge base
		env.must(env.db.Where("kb_id = ? AND user_id = ?", k1.ID, u.ID).Delete(&domain.KBUsers{}).Error)
		r := list(consoleFull, "")
		if it := item(r, l.ID); it == nil || !it.CreatorWithoutAccess || r.Summary.CreatorWithoutAccess != before+1 {
			t.Errorf("removed: %+v %+v", it, r.Summary)
		}
		lost := list(consoleFull, "&creator_access=lost")
		if item(lost, l.ID) == nil || item(lost, env.create(consoleDoc, link(k1, env.node["D"], anonymous)).ID) != nil {
			t.Errorf("filter: %d", lost.Total)
		}
		// the account deleted: its name stays
		env.must(env.db.Where("id = ?", u.ID).Delete(&domain.User{}).Error)
		if it := item(list(consoleFull, ""), l.ID); it == nil || !it.CreatorWithoutAccess || it.CreatorName != u.Account {
			t.Errorf("deleted: %+v", it)
		}
	})

	// last: the knowledge base goes
	t.Run("visits of links deleted meanwhile", func(t *testing.T) {
		l := env.create(consoleDoc, link(k1, env.node["D"], anonymous))
		v := newVisitor("198.51.100.97")
		env.uc.FlushVisits()
		env.wantDoc("read", env.read(v, k1, l.Token, env.node["D"]), "D")
		env.ok("delete", env.call(consoleFull, http.MethodPost, "/api/v1/share_link/delete", map[string]any{"kb_id": k1.ID, "id": l.ID}), nil)
		env.uc.FlushVisits()
		var n int64
		env.must(env.db.Model(&domain.ShareLinkVisit{}).Where("link_id = ?", l.ID).Count(&n).Error)
		if n != 0 {
			t.Errorf("%d visits of a deleted link", n)
		}
		// the knowledge base deleted
		other := env.create(consoleDoc, link(k1, env.node["D"], anonymous))
		env.wantDoc("read", env.read(v, k1, other.Token, env.node["D"]), "D")
		env.must(env.kbs.DeleteKnowledgeBase(env.ctx, k1.ID))
		env.uc.FlushVisits()
		env.must(env.db.Model(&domain.ShareLinkVisit{}).Where("kb_id = ?", k1.ID).Count(&n).Error)
		if n != 0 {
			t.Errorf("%d visits of a deleted knowledge base", n)
		}
	})
}

// TestIntegrationShareLinkScopeUnknown: a knowledge base whose links cannot
// be worked out just now (looking up where moved documents were published
// fails) does not fail the overview: its links are shown as unknown, not
// with a count too low, and still be disabled; the others as ever.
func TestIntegrationShareLinkScopeUnknown(t *testing.T) {
	env := newShareLinkEnv(t)
	k1, k2 := env.k1, env.k2
	env.switchOn(consoleFull, k1, true)
	env.switchOn(consoleK2, k2, true)
	open := perms(pOpen, pOpen, pOpen)
	publish := func(labels ...string) {
		t.Helper()
		ids := make([]string, len(labels))
		for i, l := range labels {
			ids[i] = env.node[l]
		}
		_, err := env.kbs.PublishRelease(env.ctx, &domain.KBRelease{ID: uuid.NewString(), KBID: k1.ID, Tag: "v", Message: "m", PublisherId: env.users[consoleDoc]}, nil, ids)
		env.must(err)
	}
	move := func(label, parent string) {
		t.Helper()
		env.must(env.db.Model(&domain.Node{}).Where("id = ?", env.node[label]).Update("parent_id", env.node[parent]).Error)
	}
	env.add("SUG", "", true, open)
	env.add("SUU", "SUG", true, open)
	env.add("SUD", "SUU", false, open)
	publish("SUG", "SUU", "SUD")
	l := env.create(consoleFull, link(k1, env.node["SUG"], anonymous))
	l2 := env.create(consoleFull, link(k1, env.node["SUG"], nil))
	other := env.create(consoleK2, link(k2, env.node["K2D"], anonymous))
	// SUD taken out of SUU, SUU moved away and published there: where the
	// version of SUD was published decides, to be looked up
	move("SUD", "SUG")
	move("SUU", "")
	publish("SUU")

	failing := true
	name := "it-fail-first-releases-" + env.tag
	env.must(env.db.Callback().Query().After("gorm:query").Register(name, func(tx *gorm.DB) {
		if !failing || !strings.Contains(tx.Statement.SQL.String(), "kb_releases.created_at") {
			return
		}
		for _, v := range tx.Statement.Vars {
			if v == k1.ID {
				_ = tx.AddError(errors.New("the database went away"))
			}
		}
	}))
	t.Cleanup(func() { _ = env.db.Callback().Query().Remove(name) })
	all := func(what string) domain.ShareLinkListResp {
		t.Helper()
		var r domain.ShareLinkListResp
		env.ok(what, env.call(consoleAdmin, http.MethodGet, "/api/v1/share_link/all?page=1&per_page=100", nil), &r)
		return r
	}

	r := all("failing")
	it, it2, ot := itemOf(r, l.ID), itemOf(r, l2.ID), itemOf(r, other.ID)
	if it == nil || it.Status != domain.ShareLinkStatusUnknown || it.VisibleDocs != 0 || it.NodeName == "" || !it.CanManage {
		t.Fatalf("failing: %+v", it)
	}
	if it2 == nil || it2.Status != domain.ShareLinkStatusUnknown || ot == nil || ot.Status != domain.ShareLinkStatusActive || ot.VisibleDocs != 1 {
		t.Fatalf("failing: the other of K1 %+v, of K2 %+v", it2, ot)
	}
	if r.Summary.Unknown != 2 || r.Summary.Active != 1 {
		t.Fatalf("failing: summary %+v", r.Summary)
	}
	var only domain.ShareLinkListResp
	env.ok("only unknown", env.call(consoleFull, http.MethodGet, "/api/v1/share_link/list?kb_id="+k1.ID+"&page=1&per_page=100&status=unknown", nil), &only)
	if only.Total != 2 {
		t.Fatalf("only unknown: %d", only.Total)
	}
	// disabling still works, and disabled comes first
	env.ok("disable", env.call(consoleFull, http.MethodPost, "/api/v1/share_link/disable", map[string]any{"kb_id": k1.ID, "ids": []string{l2.ID}}), nil)
	r = all("disabled")
	if it2 = itemOf(r, l2.ID); it2.Status != domain.ShareLinkStatusDisabled || r.Summary.Unknown != 1 {
		t.Fatalf("disabled: %s, summary %+v", it2.Status, r.Summary)
	}

	// found again: as ever
	failing = false
	r = all("found")
	if it = itemOf(r, l.ID); it.Status != domain.ShareLinkStatusActive || it.VisibleDocs != 1 || r.Summary.Unknown != 0 || r.Summary.Active != 2 {
		t.Fatalf("found: %s %d, summary %+v", it.Status, it.VisibleDocs, r.Summary)
	}
}
