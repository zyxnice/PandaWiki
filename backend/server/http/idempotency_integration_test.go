//go:build integration

package http_test

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/google/uuid"
	"github.com/labstack/echo/v4"

	"github.com/chaitin/panda-wiki/domain"
	v1 "github.com/chaitin/panda-wiki/handler/v1"
	pgrepo "github.com/chaitin/panda-wiki/repo/pg"
	"github.com/chaitin/panda-wiki/usecase"
)

// keyed is do with an Idempotency-Key.
func (env *deptEnv) keyed(role, key, target, body string) *httptest.ResponseRecorder {
	env.t.Helper()
	req := httptest.NewRequest(http.MethodPost, target, strings.NewReader(body))
	req.Header.Set(echo.HeaderContentType, echo.MIMEApplicationJSON)
	req.Header.Set(echo.HeaderAuthorization, "Bearer "+env.jwt(role))
	if key != "" {
		req.Header.Set("Idempotency-Key", key)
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
