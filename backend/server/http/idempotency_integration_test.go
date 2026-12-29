//go:build integration

package http_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/labstack/echo/v4"

	"github.com/chaitin/panda-wiki/consts"
	"github.com/chaitin/panda-wiki/domain"
	"github.com/chaitin/panda-wiki/handler"
	v1 "github.com/chaitin/panda-wiki/handler/v1"
	"github.com/chaitin/panda-wiki/pkg/captcha"
	cacherepo "github.com/chaitin/panda-wiki/repo/cache"
	mqrepo "github.com/chaitin/panda-wiki/repo/mq"
	pgrepo "github.com/chaitin/panda-wiki/repo/pg"
	"github.com/chaitin/panda-wiki/store/rag"
	"github.com/chaitin/panda-wiki/usecase"
)

// keyed is do with an Idempotency-Key, and more headers (name, value...).
func (env *deptEnv) keyed(role, key, target, body string, headers ...string) *httptest.ResponseRecorder {
	env.t.Helper()
	return env.keyedBearer(env.jwt(role), key, target, body, headers...)
}

func (env *deptEnv) keyedBearer(bearer, key, target, body string, headers ...string) *httptest.ResponseRecorder {
	env.t.Helper()
	req := httptest.NewRequest(http.MethodPost, target, strings.NewReader(body))
	req.Header.Set(echo.HeaderContentType, echo.MIMEApplicationJSON)
	req.Header.Set(echo.HeaderAuthorization, "Bearer "+bearer)
	if key != "" {
		req.Header.Set("Idempotency-Key", key)
	}
	for i := 0; i+1 < len(headers); i += 2 {
		req.Header.Set(headers[i], headers[i+1])
	}
	rec := httptest.NewRecorder()
	env.e.ServeHTTP(rec, req)
	return rec
}

// What a second click creates when the answer to the first one was lost, on
// the real routes, permission checks and database.
func TestIntegrationIdempotentCreate(t *testing.T) {
	env := newDeptEnv(t)
	nodeRepo, navRepo := pgrepo.NewNodeRepository(env.db, env.logger), pgrepo.NewNavRepository(env.db, env.logger)
	v1.NewNavHandler(env.base, env.e, usecase.NewNavUsecase(navRepo, nodeRepo, nil, nil, nil, env.logger), env.auth, env.logger)
	v1.NewNodeHandler(env.base, env.e, usecase.NewNodeUsecase(nodeRepo, navRepo, nil, nil, nil, nil, nil, nil, env.logger, nil, nil, nil, nil, nil), env.auth, env.logger)
	v1.NewMCPTokenHandler(env.e, env.base, env.logger, env.auth, env.mcp)
	navID := uuid.NewString()
	env.must(env.db.Create(&domain.Nav{ID: navID, KbID: env.kbA, Name: "nav"}).Error)
	t.Cleanup(func() {
		for _, m := range []any{&domain.Node{}, &domain.Nav{}} {
			env.db.Where("kb_id IN ?", []string{env.kbA, env.kbB}).Delete(m)
		}
	})
	count := func(m any, name string) (n int64) {
		t.Helper()
		env.must(env.db.Model(m).Where("name = ?", name).Count(&n).Error)
		return n
	}
	folder := func(name string) string {
		return fmt.Sprintf(`{"kb_id":%q,"nav_id":%q,"type":1,"name":%q,"content":""}`, env.kbA, navID, name)
	}

	// one after the other: the second is answered like the first
	key, name := uuid.NewString(), "folder-"+uuid.NewString()
	first := env.keyed(roleDoc, key, "/api/v1/node", folder(name))
	again := env.keyed(roleDoc, key, "/api/v1/node", folder(name))
	if n := count(&domain.Node{}, name); n != 1 {
		t.Fatalf("the same submission sent twice created %d folders, want 1", n)
	}
	if again.Body.String() != first.Body.String() || !strings.Contains(first.Body.String(), `"id"`) {
		t.Fatalf("first %s, again %s", first.Body, again.Body)
	}

	// at the same moment
	name = "nav-" + uuid.NewString()
	key = uuid.NewString()
	body := fmt.Sprintf(`{"kb_id":%q,"name":%q}`, env.kbA, name)
	var wg sync.WaitGroup
	for range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			env.keyed(roleDoc, key, "/api/v1/nav/add", body)
		}()
	}
	wg.Wait()
	if n := count(&domain.Nav{}, name); n != 1 {
		t.Fatalf("8 submissions at once created %d navs, want 1", n)
	}

	// meant twice: a new key, or a client without keys
	env.keyed(roleDoc, uuid.NewString(), "/api/v1/nav/add", body)
	env.keyed(roleDoc, "", "/api/v1/nav/add", body)
	env.keyed(roleDoc, "", "/api/v1/nav/add", body)
	if n := count(&domain.Nav{}, name); n != 4 {
		t.Fatalf("%d navs, want 4", n)
	}
	// another account with the same key and content is another submission
	env.keyed(roleFull, key, "/api/v1/nav/add", body)
	if n := count(&domain.Nav{}, name); n != 5 {
		t.Fatalf("%d navs, want 5", n)
	}

	// a key shown once: the second answer is the lost one, not another key
	tokenBody := fmt.Sprintf(`{"kb_id":%q,"name":"it","permission":"doc_manage"}`, env.kbA)
	key = uuid.NewString()
	token := func() string {
		t.Helper()
		rec := env.keyed(roleDoc, key, "/api/v1/mcp_token", tokenBody)
		var r struct {
			Data domain.MCPTokenCreateResp `json:"data"`
		}
		env.must(json.Unmarshal(rec.Body.Bytes(), &r))
		if r.Data.Token == "" {
			t.Fatalf("no token: %s", rec.Body)
		}
		return r.Data.Token
	}
	if a, b := token(), token(); a != b {
		t.Fatal("the second answer has another token")
	}
	var tokens int64
	env.must(env.db.Model(&domain.MCPToken{}).Where("user_id = ?", env.users[roleDoc]).Count(&tokens).Error)
	if tokens != 1 {
		t.Fatalf("%d tokens, want 1", tokens)
	}

	// the permission is checked again before anything is answered
	env.must(env.db.Where("kb_id = ? AND user_id = ?", env.kbA, env.users[roleDoc]).Delete(&domain.KBUsers{}).Error)
	if rec := env.keyed(roleDoc, key, "/api/v1/mcp_token", tokenBody); rec.Code != http.StatusForbidden || strings.Contains(rec.Body.String(), "token\":\"") {
		t.Fatalf("after the permission was taken away: %d %s", rec.Code, rec.Body)
	}
}

// A program with an API token is a caller of its own: not its creator, who may
// be logged in at the same time, and not another token of theirs. Each gets
// what it created itself, also when all send the same key and content.
func TestIntegrationIdempotentAPIToken(t *testing.T) {
	env := newDeptEnv(t)
	nodeRepo, navRepo := pgrepo.NewNodeRepository(env.db, env.logger), pgrepo.NewNavRepository(env.db, env.logger)
	v1.NewNodeHandler(env.base, env.e, usecase.NewNodeUsecase(nodeRepo, navRepo, nil, nil, nil, nil, nil, nil, env.logger, nil, nil, nil, nil, nil), env.auth, env.logger)
	nav := uuid.NewString()
	env.must(env.db.Create(&domain.Nav{ID: nav, KbID: env.kbA, Name: "nav"}).Error)
	t.Cleanup(func() {
		for _, m := range []any{&domain.NodeDraftSnapshot{}, &domain.Node{}, &domain.Nav{}} {
			env.db.Where("kb_id = ?", env.kbA).Delete(m)
		}
	})

	// created twice with one key: one token, and its text is in both answers
	key, body := uuid.NewString(), fmt.Sprintf(`{"kb_id":%q,"name":"script","permission":"doc_manage"}`, env.kbA)
	first, again := env.keyed(roleFull, key, "/api/pro/v1/token/create", body), env.keyed(roleFull, key, "/api/pro/v1/token/create", body)
	var created struct {
		Data struct {
			ID, Token string
		}
	}
	env.must(json.Unmarshal(again.Body.Bytes(), &created))
	if created.Data.Token == "" || first.Body.String() != again.Body.String() || again.Header().Get("Idempotency-Replayed") == "" {
		t.Fatalf("first %s, again %s", first.Body, again.Body)
	}
	if n := len(env.listTokens(roleFull, env.kbA)); n != 1 {
		t.Fatalf("%d tokens, want 1", n)
	}
	// somebody else with the same key and content has another one
	if other := env.keyed(roleFull2, key, "/api/pro/v1/token/create", body); other.Header().Get("Idempotency-Replayed") != "" || strings.Contains(other.Body.String(), created.Data.Token) {
		t.Fatalf("another account got %s", other.Body)
	}

	_, second := env.createToken(roleFull, env.kbA, "another script", permDoc)
	key = uuid.NewString()
	doc := fmt.Sprintf(`{"kb_id":%q,"nav_id":%q,"type":2,"name":"by a script","content":"<p>one</p>"}`, env.kbA, nav)
	send := func(bearer string) (id string, replayed bool) {
		t.Helper()
		rec := env.keyedBearer(bearer, key, "/api/v1/node", doc)
		var r deptResp
		env.must(json.Unmarshal(rec.Body.Bytes(), &r))
		if id = idOf(r.Data); id == "" {
			t.Fatalf("%d %s", rec.Code, rec.Body)
		}
		return id, rec.Header().Get("Idempotency-Replayed") != ""
	}
	callers := map[string]string{"the creator": env.jwt(roleFull), "a token": created.Data.Token, "another token of the creator": second}
	ids := map[string]string{}
	for name, bearer := range callers {
		id, replayed := send(bearer)
		if replayed {
			t.Errorf("%s got the answer to somebody else", name)
		}
		ids[name] = id
	}
	for name, bearer := range callers {
		if id, replayed := send(bearer); !replayed || id != ids[name] {
			t.Errorf("%s: sent twice: %s (replayed %v), want %s", name, id, replayed, ids[name])
		}
	}

	// the creator, logged in, writes in the document of the script, which is
	// recorded like what the script writes: the script does not know of it,
	// and must not create a second one
	edit := func(id, fields string) {
		t.Helper()
		if r := env.do(roleFull, http.MethodPut, "/api/v1/node/detail", fmt.Sprintf(`{"id":%q,"kb_id":%q,%s}`, id, env.kbA, fields)); !r.Success {
			t.Fatalf("edit: %s", r.Body)
		}
	}
	edit(ids["a token"], `"content":"<p>by hand</p>"`)
	if id, replayed := send(created.Data.Token); !replayed || id != ids["a token"] {
		t.Errorf("after the creator wrote in it: created again as %s", id)
	}
	edit(ids["a token"], `"name":"another title"`)
	if id, replayed := send(created.Data.Token); replayed || id == ids["a token"] {
		t.Error("renamed, but said to be there as asked for")
	}

	// a deleted token gets nothing, not even an answer it was given before
	if r := env.do(roleFull, http.MethodDelete, "/api/pro/v1/token/delete?kb_id="+env.kbA+"&id="+created.Data.ID, ""); !r.Success {
		t.Fatalf("delete the token: %s", r.Body)
	}
	if rec := env.keyedBearer(created.Data.Token, key, "/api/v1/node", doc); rec.Code != http.StatusUnauthorized || rec.Header().Get("Idempotency-Replayed") != "" {
		t.Errorf("a deleted token: %d %s", rec.Code, rec.Body)
	}
}

// noRAG stands in for the vector store of a new knowledge base.
type noRAG struct{ rag.RAGService }

func (noRAG) CreateKnowledgeBase(context.Context) (string, error) { return "it", nil }
func (noRAG) DeleteKnowledgeBase(context.Context, string) error   { return nil }

// The key of a lost answer is kept for a while. What was created with it may
// have been worked on or removed meanwhile: the same submission is then a new
// one. Answering it like the first would tell that something was created or
// published that was not. Changes to anything else do not matter.
func TestIntegrationIdempotentCreateAfterChanges(t *testing.T) {
	env := newDeptEnv(t)
	// the routes again, with a message queue for releases
	binder, validator := env.e.Binder, env.e.Validator
	env.e = echo.New()
	env.e.Binder, env.e.Validator = binder, validator
	env.base = handler.NewBaseHandler(env.e, env.logger, env.cfg, env.auth, nil, captcha.NewCaptcha())
	nodeRepo, navRepo := pgrepo.NewNodeRepository(env.db, env.logger), pgrepo.NewNavRepository(env.db, env.logger)
	kbRepo, userRepo := pgrepo.NewKnowledgeBaseRepository(env.db, env.cfg, env.logger, nil), pgrepo.NewUserRepository(env.db, env.logger)
	vectors := mqrepo.NewRAGRepository(&vectorRecorder{})
	kbUsecase, err := usecase.NewKnowledgeBaseUsecase(kbRepo, nodeRepo, navRepo, vectors, userRepo, noRAG{}, cacherepo.NewKBRepo(env.rdb), env.logger, env.cfg)
	env.must(err)
	userUsecase, err := usecase.NewUserUsecase(userRepo, env.logger, env.cfg)
	env.must(err)
	nodes := usecase.NewNodeUsecase(nodeRepo, navRepo, nil, vectors, nil, nil, nil, nil, env.logger, nil, nil, nil, nil, nil)
	models := usecase.NewModelUsecase(pgrepo.NewModelRepository(env.db, env.logger), nodeRepo, nil, nil, env.logger, env.cfg, kbRepo, nil)
	v1.NewKnowledgeBaseHandler(env.base, env.e, kbUsecase, nil, env.auth, env.logger)
	v1.NewNodeHandler(env.base, env.e, nodes, env.auth, env.logger)
	v1.NewNavHandler(env.base, env.e, usecase.NewNavUsecase(navRepo, nodeRepo, vectors, nil, nil, env.logger), env.auth, env.logger)
	v1.NewUserHandler(env.e, env.base, env.logger, userUsecase, env.auth, env.cfg, env.rdb)
	v1.NewMCPTokenHandler(env.e, env.base, env.logger, env.auth, env.mcp)
	v1.NewModelHandler(env.e, env.base, env.logger, env.auth, models, nil)
	v1.NewAPITokenHandler(env.e, env.base, env.logger, env.auth, usecase.NewAPITokenUsecase(pgrepo.NewAPITokenRepo(env.db, env.logger, env.rdb), env.logger))
	v1.NewAuthGroupHandler(env.e, env.base, env.logger, env.auth, usecase.NewAuthGroupUsecase(pgrepo.NewAuthRepo(env.db, env.logger, env.rdb), nodes, env.logger))
	contributes := pgrepo.NewContributeRepo(env.db, nodeRepo, env.logger)
	v1.NewContributeHandler(env.e, env.base, env.logger, env.auth, usecase.NewContributeUsecase(contributes, nodeRepo, nodes, nil, env.logger))
	shareLinks := usecase.NewShareLinkUsecase(pgrepo.NewShareLinkRepo(env.db, env.logger), pgrepo.NewFileAccessRepository(env.db, env.logger), nodeRepo, navRepo,
		userRepo, kbRepo, pgrepo.NewUserAccessRepository(env.db, env.logger), env.rdb, env.cfg, env.logger)
	v1.NewShareLinkHandler(env.e, env.base, env.logger, env.auth, shareLinks)
	env.must(shareLinks.SetEnabled(context.Background(), env.kbA, true, env.users[roleFull]))

	kb, tag := env.kbA, uuid.NewString()[:8]
	nav, otherNav, thirdNav := uuid.NewString(), uuid.NewString(), uuid.NewString()
	env.must(env.db.Create(&domain.Nav{ID: nav, KbID: kb, Name: "nav", Position: 1}).Error)
	env.must(env.db.Create(&domain.Nav{ID: otherNav, KbID: kb, Name: "other nav", Position: 2}).Error)
	env.must(env.db.Create(&domain.Nav{ID: thirdNav, KbID: kb, Name: "nav 3", Position: 3}).Error)
	t.Cleanup(func() {
		for _, m := range []any{&domain.KBReleaseNodeRelease{}, &domain.KBRelease{}, &domain.NavRelease{}, &domain.NodeRelease{}, &domain.NodeDraftSnapshot{}, &domain.Node{}, &domain.Nav{}, &domain.AuthGroup{},
			&domain.Contribute{}, &domain.ContributeReview{}, &domain.ShareLink{}, &domain.ShareLinkSetting{}, &domain.ShareLinkAudit{}} {
			env.db.Where("kb_id IN ?", []string{env.kbA, env.kbB}).Delete(m)
		}
		env.db.Where("account LIKE ?", "it-"+tag+"%").Delete(&domain.User{})
		env.db.Where("name LIKE ?", "it-"+tag+"%").Delete(&domain.KnowledgeBase{})
		env.db.Where("model = ?", "it-"+tag).Delete(&domain.Model{})
	})

	post := func(role, target, body string) string { // an id, or ""
		t.Helper()
		r := env.do(role, http.MethodPost, target, body)
		if !r.Success {
			t.Fatalf("%s: %d %s", target, r.Code, r.Body)
		}
		return idOf(r.Data)
	}
	ok := func(r deptResp) {
		t.Helper()
		if !r.Success {
			t.Fatalf("%d %s", r.Code, r.Body)
		}
	}
	node := func(kind int, name, content string) string {
		return fmt.Sprintf(`{"kb_id":%q,"nav_id":%q,"type":%d,"name":%q,"content":%q}`, kb, nav, kind, name, content)
	}
	edit := func(role, id, fields string) {
		t.Helper()
		ok(env.do(role, http.MethodPut, "/api/v1/node/detail", fmt.Sprintf(`{"id":%q,"kb_id":%q,%s}`, id, kb, fields)))
	}
	remove := func(ids ...string) {
		t.Helper()
		b, _ := json.Marshal(map[string]any{"kb_id": kb, "action": "delete", "ids": ids})
		ok(env.do(roleDoc, http.MethodPost, "/api/v1/node/action", string(b)))
	}
	navID := func(name string) string {
		t.Helper()
		var n domain.Nav
		env.must(env.db.Where("kb_id = ? AND name = ?", kb, name).Order("created_at DESC").First(&n).Error)
		return n.ID
	}

	folder := post(roleDoc, "/api/v1/node", node(1, "a folder", ""))
	doc := post(roleDoc, "/api/v1/node", node(2, "to release", "<p>one</p>"))
	unrelated := post(roleDoc, "/api/v1/node", node(2, "unrelated", "<p>one</p>"))
	release := func(tag, more string) string {
		return fmt.Sprintf(`{"kb_id":%q,"tag":%q,"message":"m","node_ids":[%q]%s}`, kb, tag, doc, more)
	}
	// the site is up before
	post(roleDoc, "/api/v1/knowledge_base/release", release("v0", ""))
	member := env.users[roleNoKB]
	invite := fmt.Sprintf(`{"kb_id":%q,"user_id":%q,"perm":"doc_manage"}`, kb, member)
	contributed := &domain.Contribute{Id: uuid.NewString(), KBId: kb, Status: consts.ContributeStatusPending, Type: consts.ContributeTypeAdd,
		Name: "C1", Content: "<p>one</p>", Meta: domain.NodeMeta{ContentType: domain.ContentTypeHTML}, Reason: "r", CreatedAt: time.Now(), UpdatedAt: time.Now()}
	env.must(contributes.Create(context.Background(), contributed, &domain.ContributeReview{ContributeID: contributed.Id, KBID: kb, Submitter: "it-" + tag, CreatedAt: time.Now()}))
	approved := func() string { // the document of the approved contribution
		t.Helper()
		var c domain.Contribute
		env.must(env.db.Where("id = ?", contributed.Id).First(&c).Error)
		return c.NodeId
	}
	apiToken := func(name string) string {
		return fmt.Sprintf(`{"kb_id":%q,"name":%q,"permission":"doc_manage"}`, kb, name)
	}

	for name, tc := range map[string]struct {
		role, target, body string
		// other changes something else, change what was created with id
		other, change func(id string)
		// refused: it cannot be created twice, and is told so
		refused bool
	}{
		"nav, removed": {target: "/api/v1/nav/add", body: fmt.Sprintf(`{"kb_id":%q,"name":"N1"}`, kb),
			other: func(string) {
				post(roleDoc, "/api/v1/nav/add", fmt.Sprintf(`{"kb_id":%q,"name":"N0"}`, kb))
				ok(env.do(roleDoc, http.MethodDelete, "/api/v1/nav/delete?kb_id="+kb+"&id="+navID("N0"), ""))
			},
			change: func(string) {
				ok(env.do(roleDoc, http.MethodDelete, "/api/v1/nav/delete?kb_id="+kb+"&id="+navID("N1"), ""))
			}},
		"nav, renamed": {target: "/api/v1/nav/add", body: fmt.Sprintf(`{"kb_id":%q,"name":"N2"}`, kb),
			change: func(string) {
				ok(env.do(roleDoc, http.MethodPatch, "/api/v1/nav/update", fmt.Sprintf(`{"kb_id":%q,"id":%q,"name":"N3"}`, kb, navID("N2"))))
			}},
		"folder, removed": {target: "/api/v1/node", body: node(1, "F1", ""),
			other:  func(string) { remove(post(roleDoc, "/api/v1/node", node(1, "F0", ""))) },
			change: func(id string) { remove(id) }},
		"folder, renamed": {target: "/api/v1/node", body: node(1, "F2", ""),
			change: func(id string) { edit(roleFull, id, `"name":"F3"`) }},
		"folder, moved": {target: "/api/v1/node", body: node(1, "F4", ""),
			change: func(id string) {
				ok(env.do(roleFull, http.MethodPost, "/api/v1/node/move", fmt.Sprintf(`{"id":%q,"kb_id":%q,"parent_id":%q}`, id, kb, folder)))
			}},
		"document, moved to another nav": {target: "/api/v1/node", body: node(2, "D0", ""),
			change: func(id string) {
				ok(env.do(roleFull, http.MethodPost, "/api/v1/node/move/nav", fmt.Sprintf(`{"ids":[%q],"kb_id":%q,"nav_id":%q}`, id, kb, otherNav)))
			}},
		"document, written": {target: "/api/v1/node", body: node(2, "D1", ""),
			// who created it does not know that a colleague found it
			other:  func(id string) { edit(roleFull, id, `"content":"<p>from a colleague</p>"`) },
			change: func(id string) { edit(roleDoc, id, `"content":"<p>mine</p>"`) }},
		"document, written, then by a colleague": {target: "/api/v1/node", body: node(2, "D2", ""),
			change: func(id string) {
				edit(roleDoc, id, `"content":"<p>mine</p>"`)
				edit(roleFull, id, `"content":"<p>mine!</p>"`)
			}},
		"document, written after a colleague and before another one": {target: "/api/v1/node", body: node(2, "D3", "<p>imported</p>"),
			other: func(id string) {
				edit(roleFull, id, `"content":"<p>from a colleague</p>"`)
				edit(roleFull2, id, `"content":"<p>from another colleague</p>"`)
			},
			change: func(id string) {
				edit(roleDoc, id, `"content":"<p>mine</p>"`)
				edit(roleFull, id, `"content":"<p>from a colleague</p>"`)
			}},
		"document, written, then a colleague's icon": {target: "/api/v1/node", body: node(2, "D4", ""),
			change: func(id string) {
				edit(roleDoc, id, `"content":"<p>mine</p>"`)
				edit(roleFull, id, `"emoji":"x"`)
			}},
		"release, document edited": {target: "/api/v1/knowledge_base/release", body: release("v1", `,"nav_ids":[]`),
			other:  func(string) { edit(roleDoc, unrelated, `"content":"<p>two</p>"`) },
			change: func(string) { edit(roleFull, doc, `"content":"<p>two</p>"`) }},
		"release, nav renamed": {target: "/api/v1/knowledge_base/release", body: release("v2", fmt.Sprintf(`,"nav_ids":[%q]`, nav)),
			other: func(string) {
				ok(env.do(roleDoc, http.MethodPatch, "/api/v1/nav/update", fmt.Sprintf(`{"kb_id":%q,"id":%q,"name":"changed"}`, kb, otherNav)))
			},
			change: func(string) {
				ok(env.do(roleDoc, http.MethodPatch, "/api/v1/nav/update", fmt.Sprintf(`{"kb_id":%q,"id":%q,"name":"renamed"}`, kb, nav)))
			}},
		"release of every nav, nav deleted": {target: "/api/v1/knowledge_base/release", body: release("v2b", ""),
			other: func(string) { // not a change once it is undone
				for _, name := range []string{"to and fro", "nav 3"} {
					ok(env.do(roleDoc, http.MethodPatch, "/api/v1/nav/update", fmt.Sprintf(`{"kb_id":%q,"id":%q,"name":%q}`, kb, thirdNav, name)))
				}
			},
			change: func(string) {
				ok(env.do(roleDoc, http.MethodDelete, "/api/v1/nav/delete?kb_id="+kb+"&id="+thirdNav, ""))
			}},
		"release of every nav, new nav": {target: "/api/v1/knowledge_base/release", body: release("v3", ""),
			change: func(string) {
				post(roleDoc, "/api/v1/nav/add", fmt.Sprintf(`{"kb_id":%q,"name":"new"}`, kb))
			}},
		// reviewed once: never a second document, even when the first is gone
		"contribution approved, document removed": {target: "/api/pro/v1/contribute/audit", refused: true,
			body:   fmt.Sprintf(`{"kb_id":%q,"id":%q,"status":"approved","nav_id":%q,"content_version":%q}`, kb, contributed.Id, nav, domain.NodeDraftVersion("C1", "<p>one</p>", "html")),
			other:  func(string) { edit(roleDoc, approved(), `"content":"<p>two</p>"`) },
			change: func(string) { remove(approved()) }},
		"share link, disabled": {target: "/api/v1/share_link",
			body: fmt.Sprintf(`{"kb_id":%q,"node_id":%q,"expires_at":%q,"access":"password","password":"it-pass-1"}`, kb, doc, time.Now().Add(48*time.Hour).UTC().Format(time.RFC3339)),
			change: func(id string) {
				ok(env.do(roleDoc, http.MethodPost, "/api/v1/share_link/disable", fmt.Sprintf(`{"kb_id":%q,"ids":[%q]}`, kb, id)))
			}},
		"MCP token, revoked": {target: "/api/v1/mcp_token", body: fmt.Sprintf(`{"kb_id":%q,"name":"it","permission":"doc_manage"}`, kb),
			change: func(id string) {
				ok(env.do(roleDoc, http.MethodPost, "/api/v1/mcp_token/revoke", fmt.Sprintf(`{"id":%q}`, id)))
			}},
		"API token, deleted": {role: roleFull, target: "/api/pro/v1/token/create", body: apiToken("T1"),
			other: func(string) { env.createToken(roleFull, kb, "T0", permDoc) },
			change: func(id string) {
				ok(env.do(roleFull, http.MethodDelete, "/api/pro/v1/token/delete?kb_id="+kb+"&id="+id, ""))
			}},
		"API token, renamed": {role: roleFull, target: "/api/pro/v1/token/create", body: apiToken(" T2 "),
			change: func(id string) {
				ok(env.do(roleFull2, http.MethodPatch, "/api/pro/v1/token/update", fmt.Sprintf(`{"kb_id":%q,"id":%q,"name":"T3"}`, kb, id)))
			}},
		"API token, with another permission": {role: roleFull, target: "/api/pro/v1/token/create", body: apiToken("T4"),
			change: func(id string) {
				ok(env.do(roleFull, http.MethodPatch, "/api/pro/v1/token/update", fmt.Sprintf(`{"kb_id":%q,"id":%q,"permission":"data_operate"}`, kb, id)))
			}},
		"user group, removed": {role: roleFull, target: "/api/pro/v1/auth/group/create", body: fmt.Sprintf(`{"kb_id":%q,"name":"G1"}`, kb),
			change: func(id string) {
				ok(env.do(roleFull, http.MethodDelete, "/api/pro/v1/auth/group/delete?kb_id="+kb+"&id="+id, ""))
			}},
		"user group, renamed": {role: roleFull, target: "/api/pro/v1/auth/group/create", body: fmt.Sprintf(`{"kb_id":%q,"name":" G2 "}`, kb),
			change: func(id string) {
				ok(env.do(roleFull, http.MethodPatch, "/api/pro/v1/auth/group/update", fmt.Sprintf(`{"kb_id":%q,"id":%s,"name":"G3"}`, kb, id)))
			}},
		"member, removed": {role: roleFull, target: "/api/v1/knowledge_base/user/invite", body: invite,
			change: func(string) {
				ok(env.do(roleFull, http.MethodDelete, "/api/v1/knowledge_base/user/delete?kb_id="+kb+"&user_id="+member, ""))
			}},
		"account, removed": {role: roleAdmin, target: "/api/v1/user/create", body: fmt.Sprintf(`{"account":"it-%s","password":"it-password","role":"user"}`, tag),
			change: func(id string) {
				ok(env.do(roleAdmin, http.MethodDelete, "/api/v1/user/delete?user_id="+id, ""))
			}},
		"knowledge base, removed": {role: roleAdmin, target: "/api/v1/knowledge_base", body: fmt.Sprintf(`{"name":"it-%s-1","hosts":["%s-1.it.example"],"ports":[18080]}`, tag, tag),
			change: func(id string) {
				ok(env.do(roleAdmin, http.MethodDelete, "/api/v1/knowledge_base/detail?id="+id, ""))
			}},
		"knowledge base, on another port": {role: roleAdmin, target: "/api/v1/knowledge_base", body: fmt.Sprintf(`{"name":"it-%s-2","hosts":["%s-2.it.example"],"ports":[18080,18080]}`, tag, tag),
			change: func(id string) {
				ok(env.do(roleAdmin, http.MethodPut, "/api/v1/knowledge_base/detail", fmt.Sprintf(`{"id":%q,"access_settings":{"hosts":["%s-2.it.example"],"ports":[18081]}}`, id, tag)))
			}},
		"model, changed": {role: roleAdmin, target: "/api/v1/model", refused: true,
			body: fmt.Sprintf(`{"provider":"Other","model":"it-%s","base_url":"https://192.0.2.1/v1","api_key":"one","type":"analysis-vl"}`, tag),
			change: func(id string) {
				env.must(env.db.Model(&domain.Model{}).Where("id = ?", id).Update("api_key", "two").Error)
			}},
	} {
		if tc.role == "" {
			tc.role = roleDoc
		}
		key := uuid.NewString()
		// send tells whether the answer is an earlier one
		send := func() (string, bool) {
			t.Helper()
			rec := env.keyed(tc.role, key, tc.target, tc.body)
			return rec.Body.String(), rec.Header().Get("Idempotency-Replayed") != ""
		}
		first, earlier := send()
		if earlier || !strings.Contains(first, `"success":true`) {
			t.Errorf("%s: first %s", name, first)
			continue
		}
		var r deptResp
		env.must(json.Unmarshal([]byte(first), &r))
		id := idOf(r.Data)
		if again, earlier := send(); !earlier || again != first {
			t.Errorf("%s: nothing changed, but it was carried out again: %s", name, again)
		}
		if tc.other != nil {
			tc.other(id)
			if again, earlier := send(); !earlier || again != first {
				t.Errorf("%s: something else changed, and it was carried out again: %s", name, again)
			}
		}
		tc.change(id)
		anew, earlier := send()
		if earlier || strings.Contains(anew, `"success":true`) == tc.refused {
			t.Errorf("%s: after the change: answered from memory %v, %s", name, earlier, anew)
		}
		if tc.refused {
			continue
		}
		if again, earlier := send(); !earlier || again != anew {
			t.Errorf("%s: the new one was carried out twice: %s", name, again)
		}
	}

	// "再试一次" of a page is not a new submission, whatever was done with the
	// document since: the page says that it creates no second one. Only when
	// there is none any more, one is created.
	for name, tc := range map[string]struct {
		kind   int
		change func(id string)
	}{
		"not changed": {2, func(string) {}},
		"written":     {2, func(id string) { edit(roleDoc, id, `"content":"<p>mine</p>"`) }},
		"written, then by a colleague": {2, func(id string) {
			edit(roleDoc, id, `"content":"<p>mine</p>"`)
			edit(roleFull, id, `"content":"<p>mine!</p>"`)
		}},
		"renamed":        {2, func(id string) { edit(roleDoc, id, `"name":"another name"`) }},
		"folder renamed": {1, func(id string) { edit(roleDoc, id, `"name":"another folder"`) }},
		"moved": {2, func(id string) {
			ok(env.do(roleDoc, http.MethodPost, "/api/v1/node/move", fmt.Sprintf(`{"id":%q,"kb_id":%q,"parent_id":%q}`, id, kb, folder)))
		}},
		"moved to another nav": {2, func(id string) {
			ok(env.do(roleDoc, http.MethodPost, "/api/v1/node/move/nav", fmt.Sprintf(`{"ids":[%q],"kb_id":%q,"nav_id":%q}`, id, kb, otherNav)))
		}},
	} {
		nodes := func() (n int64) {
			t.Helper()
			env.must(env.db.Model(&domain.Node{}).Where("kb_id = ?", kb).Count(&n).Error)
			return n
		}
		key, body := uuid.NewString(), node(tc.kind, "again, "+name, "")
		again := func() (string, bool) {
			t.Helper()
			rec := env.keyed(roleDoc, key, "/api/v1/node", body, "Idempotency-Retry", "1")
			return rec.Body.String(), rec.Header().Get("Idempotency-Replayed") != ""
		}
		before := nodes()
		first := env.keyed(roleDoc, key, "/api/v1/node", body).Body.String()
		var r deptResp
		env.must(json.Unmarshal([]byte(first), &r))
		id := idOf(r.Data)
		tc.change(id)
		if answer, earlier := again(); !earlier || answer != first || nodes() != before+1 {
			t.Errorf("tried again, %s: %d created, want 1; answered from memory: %v, %s", name, nodes()-before, earlier, answer)
		}
		remove(id)
		left := nodes()
		anew, earlier := again()
		if earlier || !strings.Contains(anew, `"success":true`) || nodes() != left+1 {
			t.Errorf("tried again, %s and removed: %d created, want 1; answered from memory: %v, %s", name, nodes()-left, earlier, anew)
		}
		if answer, earlier := again(); !earlier || answer != anew || nodes() != left+1 {
			t.Errorf("tried again after that, %s: %d created, want 1; answered from memory: %v, %s", name, nodes()-left, earlier, answer)
		}
	}

	// what the readers see is the last edit
	var content string
	env.must(env.db.Model(&domain.NodeRelease{}).Where("node_id = ?", doc).Order("updated_at DESC, id DESC").Limit(1).Pluck("content", &content).Error)
	if content != "<p>two</p>" {
		t.Errorf("published: %s", content)
	}

	// a token may only have a permission its creator has now, and the check
	// before the route asks for less than that
	setPerm := func(p consts.UserKBPermission) { // not the way of the console, which revokes the token
		env.must(env.db.Model(&domain.KBUsers{}).Where("kb_id = ? AND user_id = ?", kb, env.users[roleFull]).Update("perm", p).Error)
	}
	key, body := uuid.NewString(), fmt.Sprintf(`{"kb_id":%q,"name":"it","permission":"full_control"}`, kb)
	first := env.keyed(roleFull, key, "/api/v1/mcp_token", body)
	setPerm(consts.UserKBPermissionDocManage)
	lowered := env.keyed(roleFull, key, "/api/v1/mcp_token", body)
	setPerm(consts.UserKBPermissionFullControl)
	if !strings.Contains(first.Body.String(), `"success":true`) || lowered.Header().Get("Idempotency-Replayed") != "" ||
		!strings.Contains(lowered.Body.String(), domain.ErrMCPTokenPermission.Error()) || strings.Contains(lowered.Body.String(), usecase.MCPTokenPrefix) {
		t.Errorf("MCP token after the permission was lowered: %s, then %s", first.Body, lowered.Body)
	}

	// several at once after a change: still only one
	key, body = uuid.NewString(), node(1, "at once", "")
	env.keyed(roleDoc, key, "/api/v1/node", body)
	env.must(env.db.Where("kb_id = ? AND name = ?", kb, "at once").Delete(&domain.Node{}).Error)
	var wg sync.WaitGroup
	for range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			env.keyed(roleDoc, key, "/api/v1/node", body)
		}()
	}
	wg.Wait()
	var n int64
	env.must(env.db.Model(&domain.Node{}).Where("kb_id = ? AND name = ?", kb, "at once").Count(&n).Error)
	if n != 1 {
		t.Errorf("8 submissions at once after it was removed created %d folders, want 1", n)
	}
}

// A release is on the site once its transaction is committed, but answered
// only when its documents were given to the message queue. The user edits and
// saves a document in between and publishes again just like before, as the
// answer to the first try was lost: the edit must be published, not only said
// to be.
func TestIntegrationIdempotentReleaseEditedMeanwhile(t *testing.T) {
	env := newDeptEnv(t)
	binder, validator := env.e.Binder, env.e.Validator
	env.e = echo.New()
	env.e.Binder, env.e.Validator = binder, validator
	env.base = handler.NewBaseHandler(env.e, env.logger, env.cfg, env.auth, nil, captcha.NewCaptcha())
	nodeRepo, navRepo := pgrepo.NewNodeRepository(env.db, env.logger), pgrepo.NewNavRepository(env.db, env.logger)
	between := &betweenSteps{reached: make(chan struct{}), goOn: make(chan struct{})}
	vectors := mqrepo.NewRAGRepository(between)
	kbUsecase, err := usecase.NewKnowledgeBaseUsecase(pgrepo.NewKnowledgeBaseRepository(env.db, env.cfg, env.logger, nil), nodeRepo, navRepo,
		vectors, pgrepo.NewUserRepository(env.db, env.logger), noRAG{}, cacherepo.NewKBRepo(env.rdb), env.logger, env.cfg)
	env.must(err)
	v1.NewKnowledgeBaseHandler(env.base, env.e, kbUsecase, nil, env.auth, env.logger)
	v1.NewNodeHandler(env.base, env.e, usecase.NewNodeUsecase(nodeRepo, navRepo, nil, vectors, nil, nil, nil, nil, env.logger, nil, nil, nil, nil, nil), env.auth, env.logger)
	kb, nav := env.kbA, uuid.NewString()
	env.must(env.db.Create(&domain.Nav{ID: nav, KbID: kb, Name: "nav", Position: 1}).Error)
	t.Cleanup(func() {
		for _, m := range []any{&domain.KBReleaseNodeRelease{}, &domain.KBRelease{}, &domain.NavRelease{}, &domain.NodeRelease{}, &domain.NodeDraftSnapshot{}, &domain.Node{}, &domain.Nav{}} {
			env.db.Where("kb_id = ?", kb).Delete(m)
		}
	})
	created := env.do(roleDoc, http.MethodPost, "/api/v1/node", fmt.Sprintf(`{"kb_id":%q,"nav_id":%q,"type":2,"name":"d","content":"<p>one</p>"}`, kb, nav))
	doc := idOf(created.Data)
	if doc == "" {
		t.Fatalf("no document: %s", created.Body)
	}

	key, body := uuid.NewString(), fmt.Sprintf(`{"kb_id":%q,"tag":"v1","message":"m","node_ids":[%q]}`, kb, doc)
	publish := func() <-chan *httptest.ResponseRecorder {
		answer := make(chan *httptest.ResponseRecorder, 1)
		go func() { answer <- env.keyed(roleDoc, key, "/api/v1/knowledge_base/release", body) }()
		return answer
	}
	releases := func() (n int64) {
		t.Helper()
		env.must(env.db.Model(&domain.KBRelease{}).Where("kb_id = ?", kb).Count(&n).Error)
		return n
	}
	first := publish()
	<-between.reached
	if n := releases(); n != 1 {
		t.Fatalf("%d releases before the message queue, want 1", n)
	}
	if r := env.do(roleDoc, http.MethodPut, "/api/v1/node/detail", fmt.Sprintf(`{"id":%q,"kb_id":%q,"content":"<p>two</p>"}`, doc, kb)); !r.Success {
		t.Fatalf("edit: %s", r.Body)
	}
	second := publish()
	select {
	case r := <-second:
		t.Fatalf("did not wait for the first: %s", r.Body)
	case <-time.After(300 * time.Millisecond):
	}
	close(between.goOn)
	a, b := <-first, <-second
	if !strings.Contains(a.Body.String(), `"success":true`) || !strings.Contains(b.Body.String(), `"success":true`) ||
		a.Body.String() == b.Body.String() || b.Header().Get("Idempotency-Replayed") != "" {
		t.Errorf("first %s, second %s", a.Body, b.Body)
	}
	var content string
	env.must(env.db.Model(&domain.NodeRelease{}).Where("node_id = ?", doc).Order("updated_at DESC, id DESC").Limit(1).Pluck("content", &content).Error)
	if content != "<p>two</p>" {
		t.Errorf("said to be published, but the site shows %s", content)
	}
	// and that one is remembered like any other
	if c := <-publish(); c.Body.String() != b.Body.String() || c.Header().Get("Idempotency-Replayed") == "" {
		t.Errorf("nothing changed, but it was carried out again: %s", c.Body)
	}
	if n := releases(); n != 2 {
		t.Errorf("%d releases, want the first and the edit", n)
	}
}

// betweenSteps is the message queue of a release, which gets the documents
// after the release and before the answer. The first message waits for goOn.
type betweenSteps struct {
	once          sync.Once
	reached, goOn chan struct{}
}

func (b *betweenSteps) Produce(context.Context, string, string, []byte) error {
	b.once.Do(func() {
		close(b.reached)
		<-b.goOn
	})
	return nil
}

// idOf is the id in the data of an answer, "" when there is none.
func idOf(data json.RawMessage) string {
	var res struct {
		ID json.RawMessage `json:"id"`
	}
	_ = json.Unmarshal(data, &res)
	return strings.Trim(string(res.ID), `"`)
}
