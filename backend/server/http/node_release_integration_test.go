//go:build integration

package http_test

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/chaitin/panda-wiki/consts"
	"github.com/chaitin/panda-wiki/domain"
	v1 "github.com/chaitin/panda-wiki/handler/v1"
	pgrepo "github.com/chaitin/panda-wiki/repo/pg"
	"github.com/chaitin/panda-wiki/usecase"
)

// The release history API (published versions of a document) through the
// real routes and permission checks of the admin console: document managers
// of the knowledge base only, versions of that document of that knowledge
// base only.
func TestIntegrationNodeReleaseHistoryAPI(t *testing.T) {
	env := newDeptEnv(t)
	nodeRepo := pgrepo.NewNodeRepository(env.db, env.logger)
	nodeUsecase := usecase.NewNodeUsecase(nodeRepo, pgrepo.NewNavRepository(env.db, env.logger), nil, nil, nil, nil, nil, nil, env.logger, nil, nil, nil, nil, nil)
	v1.NewNodeHandler(env.base, env.e, nodeUsecase, env.auth, env.logger)

	now := time.Now().Truncate(time.Second)
	doc, other, docB := uuid.NewString(), uuid.NewString(), uuid.NewString()
	for id, kb := range map[string]string{doc: env.kbA, other: env.kbA, docB: env.kbB} {
		env.must(env.db.Create(&domain.Node{ID: id, KBID: kb, Name: "文档", Content: "<p>草稿</p>", Type: domain.NodeTypeDocument,
			Meta: domain.NodeMeta{ContentType: domain.ContentTypeHTML}, CreatorId: env.users[roleFull], EditorId: env.users[roleFull],
			EditTime: now, CreatedAt: now, UpdatedAt: now}).Error)
	}
	version := func(kb, node, content string, at time.Time) string {
		id := uuid.NewString()
		env.must(env.db.Create(&domain.NodeRelease{ID: id, KBID: kb, NodeID: node, Type: domain.NodeTypeDocument, Name: "发布标题",
			Content: content, Meta: domain.NodeMeta{ContentType: domain.ContentTypeHTML, Emoji: "📘", Summary: "摘要"},
			PublisherId: env.users[roleDoc], EditorId: env.users[roleFull], CreatedAt: at, UpdatedAt: at}).Error)
		return id
	}
	old := version(env.kbA, doc, "<p>旧版</p>", now.Add(-time.Minute))
	latest := version(env.kbA, doc, "<p>新版</p>", now)
	otherVersion := version(env.kbA, other, "<p>别的</p>", now)
	versionB := version(env.kbB, docB, "<p>B</p>", now)
	kr := uuid.NewString()
	env.must(env.db.Create(&domain.KBRelease{ID: kr, KBID: env.kbA, Tag: "v2", Message: "改了正文", CreatedAt: now}).Error)
	env.must(env.db.Create(&domain.KBReleaseNodeRelease{ID: uuid.NewString(), KBID: env.kbA, ReleaseID: kr, NodeID: doc, NodeReleaseID: latest, CreatedAt: now}).Error)
	t.Cleanup(func() {
		env.db.Where("node_id IN ?", []string{doc, other, docB}).Delete(&domain.NodeRelease{})
		env.db.Where("release_id = ?", kr).Delete(&domain.KBReleaseNodeRelease{})
		env.db.Where("id = ?", kr).Delete(&domain.KBRelease{})
		env.db.Where("id IN ?", []string{doc, other, docB}).Delete(&domain.Node{})
	})

	listURL := func(kb, node string) string {
		return "/api/pro/v1/node/release/list?kb_id=" + kb + "&node_id=" + node
	}
	detailURL := func(kb, node, id string) string {
		return "/api/pro/v1/node/release/detail?kb_id=" + kb + "&node_id=" + node + "&id=" + id
	}

	// a document manager (and full control) of the knowledge base: newest
	// first, no bodies, the release name
	for _, role := range []string{roleDoc, roleFull, roleAdmin} {
		r := env.do(role, http.MethodGet, listURL(env.kbA, doc), "")
		var list []domain.NodeReleaseListItem
		if !r.Success || json.Unmarshal(r.Data, &list) != nil || len(list) != 2 || list[0].ID != latest || list[1].ID != old ||
			list[0].ReleaseName != "v2" || list[0].ReleaseMessage != "改了正文" || list[0].PublisherAccount == "" || list[0].Meta.Emoji != "📘" {
			t.Fatalf("%s list: %d %s", role, r.Code, r.Body)
		}
		if strings.Contains(string(r.Data), "content\"") || strings.Contains(string(r.Data), "新版") {
			t.Fatalf("the list carries bodies: %s", r.Data)
		}
		r = env.do(role, http.MethodGet, detailURL(env.kbA, doc, old), "")
		var detail domain.NodeReleaseDetail
		if !r.Success || json.Unmarshal(r.Data, &detail) != nil || detail.Content != "<p>旧版</p>" || detail.ID != old || detail.ReleaseName != "" {
			t.Fatalf("%s detail: %d %s", role, r.Code, r.Body)
		}
	}

	// data operation, another knowledge base's manager, no membership: 403
	for _, role := range []string{roleData, roleFullB, roleNoKB} {
		for _, target := range []string{listURL(env.kbA, doc), detailURL(env.kbA, doc, latest)} {
			if r := env.do(role, http.MethodGet, target, ""); r.Code != http.StatusForbidden {
				t.Fatalf("%s GET %s: %d %s", role, target, r.Code, r.Body)
			}
		}
	}
	// not signed in
	if r := env.do("", http.MethodGet, listURL(env.kbA, doc), ""); r.Code != http.StatusUnauthorized {
		t.Fatalf("anonymous list: %d", r.Code)
	}
	// an API token of knowledge base B, used on A: 403; on B it reaches only
	// B's documents
	token := "it" + strings.ReplaceAll(uuid.NewString(), "-", "")
	env.must(env.db.Create(&domain.APIToken{ID: uuid.NewString(), Name: "it", UserID: env.users[roleFullB], Token: token, KbId: env.kbB,
		Permission: consts.UserKBPermissionFullControl, CreatedAt: time.Now(), UpdatedAt: time.Now()}).Error)
	t.Cleanup(func() { env.db.Where("token = ?", token).Delete(&domain.APIToken{}) })
	for _, target := range []string{listURL(env.kbA, doc), detailURL(env.kbA, doc, latest)} {
		if r := env.doBearer(token, http.MethodGet, target, ""); r.Code != http.StatusForbidden {
			t.Fatalf("B's token GET %s: %d %s", target, r.Code, r.Body)
		}
	}
	if r := env.doBearer(token, http.MethodGet, listURL(env.kbB, docB), ""); !r.Success {
		t.Fatalf("B's token on B: %s", r.Body)
	}
	if r := env.doBearer(token, http.MethodGet, listURL(env.kbB, doc), ""); r.Success {
		t.Fatalf("A's document via B: %s", r.Body)
	}

	// versions of another document, of another knowledge base, or asked
	// through the wrong document: not found
	for _, target := range []string{
		detailURL(env.kbA, doc, otherVersion),
		detailURL(env.kbA, doc, versionB),
		detailURL(env.kbA, other, latest),
		detailURL(env.kbB, docB, latest),
	} {
		role := roleDoc
		if strings.Contains(target, env.kbB) {
			role = roleFullB
		}
		r := env.do(role, http.MethodGet, target, "")
		if r.Success || r.Code != http.StatusOK || !strings.Contains(r.Body, "该发布版本不存在") {
			t.Fatalf("GET %s: %d %s", target, r.Code, r.Body)
		}
	}
	// required parameters
	for _, target := range []string{
		"/api/pro/v1/node/release/list?kb_id=" + env.kbA,
		"/api/pro/v1/node/release/detail?kb_id=" + env.kbA + "&id=" + latest,
	} {
		if r := env.do(roleDoc, http.MethodGet, target, ""); r.Success {
			t.Fatalf("GET %s without node_id: %s", target, r.Body)
		}
	}
	// a deleted document: no history
	env.must(env.db.Where("id = ?", other).Delete(&domain.Node{}).Error)
	if r := env.do(roleDoc, http.MethodGet, listURL(env.kbA, other), ""); r.Success || !strings.Contains(r.Body, "文档不存在") {
		t.Fatalf("list of a deleted document: %s", r.Body)
	}
}
