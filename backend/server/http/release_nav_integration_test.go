//go:build integration

package http_test

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/labstack/echo/v4"

	nodev1 "github.com/chaitin/panda-wiki/api/node/v1"
	"github.com/chaitin/panda-wiki/domain"
	"github.com/chaitin/panda-wiki/handler"
	v1 "github.com/chaitin/panda-wiki/handler/v1"
	"github.com/chaitin/panda-wiki/pkg/captcha"
	cacherepo "github.com/chaitin/panda-wiki/repo/cache"
	mqrepo "github.com/chaitin/panda-wiki/repo/mq"
	pgrepo "github.com/chaitin/panda-wiki/repo/pg"
	"github.com/chaitin/panda-wiki/usecase"
)

// newReleaseEnv is newDeptEnv with the document routes and a release route
// that has a message queue (the environment's own has none).
func newReleaseEnv(t *testing.T) (*deptEnv, *vectorRecorder) {
	t.Helper()
	env := newDeptEnv(t)
	binder, validator := env.e.Binder, env.e.Validator
	env.e = echo.New()
	env.e.Binder, env.e.Validator = binder, validator
	env.base = handler.NewBaseHandler(env.e, env.logger, env.cfg, env.auth, nil, captcha.NewCaptcha())
	nodeRepo, navRepo := pgrepo.NewNodeRepository(env.db, env.logger), pgrepo.NewNavRepository(env.db, env.logger)
	vectors := &vectorRecorder{}
	kbUsecase, err := usecase.NewKnowledgeBaseUsecase(pgrepo.NewKnowledgeBaseRepository(env.db, env.cfg, env.logger, nil), nodeRepo, navRepo,
		mqrepo.NewRAGRepository(vectors), pgrepo.NewUserRepository(env.db, env.logger), nil, cacherepo.NewKBRepo(env.rdb), env.logger, env.cfg)
	env.must(err)
	v1.NewKnowledgeBaseHandler(env.base, env.e, kbUsecase, nil, env.auth, env.logger)
	v1.NewNodeHandler(env.base, env.e, usecase.NewNodeUsecase(nodeRepo, navRepo, nil, nil, nil, nil, nil, nil, env.logger, nil, nil, nil, nil, nil), env.auth, env.logger)
	t.Cleanup(func() {
		kbs := []string{env.kbA, env.kbB}
		for _, m := range []any{&domain.KBReleaseNodeRelease{}, &domain.KBRelease{}, &domain.NavRelease{}, &domain.NodeRelease{}, &domain.Node{}, &domain.Nav{}} {
			env.db.Where("kb_id IN ?", kbs).Delete(m)
		}
	})
	return env, vectors
}

// Choosing the navs of a release through the admin console's routes.
func TestIntegrationReleaseNavAPI(t *testing.T) {
	env, vectors := newReleaseEnv(t)
	nav := map[string]string{}
	for i, name := range []string{"A", "N"} {
		nav[name] = uuid.NewString()
		env.must(env.db.Create(&domain.Nav{ID: nav[name], KbID: env.kbA, Name: name, Position: float64(i + 1)}).Error)
	}
	navB := uuid.NewString()
	env.must(env.db.Create(&domain.Nav{ID: navB, KbID: env.kbB, Name: "B"}).Error)
	doc := map[string]string{}
	for _, name := range []string{"A", "N"} {
		b, _ := json.Marshal(map[string]any{"kb_id": env.kbA, "nav_id": nav[name], "type": domain.NodeTypeDocument, "name": "doc " + name, "content": ""})
		r := env.do(roleDoc, http.MethodPost, "/api/v1/node", string(b))
		var res struct {
			ID string `json:"id"`
		}
		if !r.Success || json.Unmarshal(r.Data, &res) != nil {
			t.Fatalf("create: %s", r.Body)
		}
		doc[name] = res.ID
	}

	release := func(extra map[string]any) deptResp {
		t.Helper()
		body := map[string]any{"kb_id": env.kbA, "tag": "v", "message": "m"}
		for k, v := range extra {
			body[k] = v
		}
		b, _ := json.Marshal(body)
		return env.do(roleDoc, http.MethodPost, "/api/v1/knowledge_base/release", string(b))
	}
	count := func(m any) (n int64) {
		t.Helper()
		env.must(env.db.Model(m).Where("kb_id = ?", env.kbA).Count(&n).Error)
		return n
	}
	// is_released/in_release of the navs in the publish dialog's list
	state := func() string {
		t.Helper()
		r := env.do(roleDoc, http.MethodGet, "/api/v1/node/list/group/nav?status=unpublished&kb_id="+env.kbA, "")
		var groups []nodev1.NodeListGroupNavResp
		if !r.Success || json.Unmarshal(r.Data, &groups) != nil {
			t.Fatalf("group list: %s", r.Body)
		}
		var out []string
		for _, g := range groups {
			s := g.NavName + ":"
			if g.IsReleased {
				s += "released"
			} else if g.InRelease {
				s += "changed"
			} else {
				s += "new"
			}
			out = append(out, s)
		}
		return strings.Join(out, " ")
	}
	if s := state(); s != "A:new N:new" {
		t.Fatalf("before: %s", s)
	}

	// refused with nothing published: another knowledge base's nav; a
	// document whose new nav is not ticked
	for want, body := range map[string]map[string]any{
		"不属于这个知识库": {"node_ids": []string{doc["A"]}, "nav_ids": []string{nav["A"], navB}},
		"「N」":      {"node_ids": []string{doc["A"], doc["N"]}, "nav_ids": []string{nav["A"]}},
	} {
		if r := release(body); r.Success || !strings.Contains(r.Message, want) {
			t.Fatalf("want a refusal with %s: %s", want, r.Body)
		}
	}
	if count(&domain.KBRelease{}) != 0 || count(&domain.NodeRelease{}) != 0 || len(vectors.reqs) != 0 {
		t.Fatal("a refused release published something")
	}

	if r := release(map[string]any{"node_ids": []string{doc["A"]}, "nav_ids": []string{nav["A"]}}); !r.Success {
		t.Fatalf("release: %s", r.Body)
	}
	if s := state(); s != "A:released N:new" || len(vectors.reqs) != 1 {
		t.Fatalf("N not ticked: %s, %d index requests", s, len(vectors.reqs))
	}
	env.must(env.db.Model(&domain.Nav{}).Where("id = ?", nav["A"]).Update("name", "A2").Error)
	if s := state(); s != "A2:changed N:new" {
		t.Fatalf("renamed: %s", s)
	}
	// nothing ticked is not the same as not saying
	if r := release(map[string]any{"nav_ids": []string{}}); !r.Success {
		t.Fatalf("release: %s", r.Body)
	}
	if s := state(); s != "A2:changed N:new" {
		t.Fatalf("nothing ticked: %s", s)
	}
	// an old console, without nav_ids: all navs, as before
	if r := release(map[string]any{"node_ids": []string{doc["N"]}}); !r.Success {
		t.Fatalf("release: %s", r.Body)
	}
	if s := state(); s != "A2:released N:released" {
		t.Fatalf("not said: %s", s)
	}
}
