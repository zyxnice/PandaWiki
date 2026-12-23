//go:build integration

package http_test

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/lib/pq"

	"github.com/chaitin/panda-wiki/domain"
	v1 "github.com/chaitin/panda-wiki/handler/v1"
	ipdbrepo "github.com/chaitin/panda-wiki/repo/ipdb"
	pgrepo "github.com/chaitin/panda-wiki/repo/pg"
	"github.com/chaitin/panda-wiki/store/ipdb"
	"github.com/chaitin/panda-wiki/usecase"
)

// The admin console's side of what readers write: moderating comments and
// reading / deleting document feedback. Both need data operation (or full
// control) of the knowledge base in the request and never touch another
// knowledge base's rows.
func newReaderWritesEnv(t *testing.T) *deptEnv {
	env := newDeptEnv(t)
	nodes := pgrepo.NewNodeRepository(env.db, env.logger)
	auths := pgrepo.NewAuthRepo(env.db, env.logger, env.rdb)
	ips := ipdbrepo.NewIPAddressRepo(ipdb.NewFromBytes(nil, env.logger), env.logger)
	access := usecase.NewShareAccessUsecase(nodes, auths, pgrepo.NewConversationRepository(env.db, env.logger), env.logger)
	v1.NewCommentHandler(env.e, env.base, env.logger, env.auth,
		usecase.NewCommentUsecase(pgrepo.NewCommentRepository(env.db, env.logger), env.logger, nodes, ips, auths, access))
	v1.NewDocFeedbackHandler(env.e, env.base, env.logger, env.auth,
		usecase.NewDocumentFeedbackUsecase(pgrepo.NewDocumentFeedbackRepository(env.db, env.logger), nodes, auths, ips, access, env.logger))
	t.Cleanup(func() {
		for _, m := range []any{&domain.Comment{}, &domain.DocumentFeedback{}, &domain.Node{}, &domain.Auth{}} {
			env.db.Where("kb_id IN ?", []string{env.kbA, env.kbB}).Delete(m)
		}
	})
	return env
}

func (env *deptEnv) refused(what string, r deptResp, message string) {
	env.t.Helper()
	if r.Success || !strings.Contains(r.Message, message) {
		env.t.Errorf("%s: %s, want %q", what, r.Body, message)
	}
}

func TestIntegrationCommentModerateAPI(t *testing.T) {
	env := newReaderWritesEnv(t)
	const target = "/api/pro/v1/comment_moderate"
	add := func(kb string) string {
		id := uuid.NewString()
		env.must(env.db.Create(&domain.Comment{ID: id, KbID: kb, NodeID: "n", Content: "评论", PicUrls: pq.StringArray{"/static-file/a/b.png"}, CreatedAt: time.Now()}).Error)
		return id
	}
	a1, a2, b := add(env.kbA), add(env.kbA), add(env.kbB)
	body := func(kb string, status any, ids ...string) string {
		b, _ := json.Marshal(map[string]any{"kb_id": kb, "ids": ids, "status": status})
		return string(b)
	}
	status := func(id string) domain.CommentStatus {
		t.Helper()
		var c domain.Comment
		env.must(env.db.Where("id = ?", id).First(&c).Error)
		return c.Status
	}
	untouched := func(what string) {
		t.Helper()
		if status(a1) != 0 || status(a2) != 0 || status(b) != 0 {
			t.Fatalf("%s: a comment was changed", what)
		}
	}

	// who may: data operation and full control of the knowledge base
	for _, role := range []string{roleDoc, roleNoKB, roleFullB} {
		if r := env.do(role, http.MethodPost, target, body(env.kbA, 1, a1)); r.Code != http.StatusForbidden {
			t.Errorf("%s: %d %s", role, r.Code, r.Body)
		}
	}
	if r := env.do("", http.MethodPost, target, body(env.kbA, 1, a1)); r.Code != http.StatusUnauthorized {
		t.Errorf("signed out: %d %s", r.Code, r.Body)
	}
	if r := env.do(roleData, http.MethodPost, target, fmt.Sprintf(`{"ids":[%q],"status":1}`, a1)); r.Success {
		t.Errorf("without kb_id: %s", r.Body)
	}
	untouched("refused callers")

	// a batch with a comment of another knowledge base (also for someone
	// who has full control of both), a missing one, bad batches
	env.refused("other knowledge base", env.do(roleData, http.MethodPost, target, body(env.kbA, 1, a1, b)), "不属于本知识库")
	env.refused("other knowledge base (admin)", env.do(roleAdmin, http.MethodPost, target, body(env.kbA, 1, a1, b)), "不属于本知识库")
	env.refused("missing", env.do(roleData, http.MethodPost, target, body(env.kbA, 1, a1, uuid.NewString())), "不属于本知识库")
	many := make([]string, 101)
	for i := range many {
		many[i] = a1
	}
	for name, body := range map[string]string{
		"none": body(env.kbA, 1), "101": body(env.kbA, 1, many...), "empty id": body(env.kbA, 1, a1, ""),
		"back to waiting": body(env.kbA, 0, a1), "unknown status": body(env.kbA, 2, a1), "no status": fmt.Sprintf(`{"kb_id":%q,"ids":[%q]}`, env.kbA, a1),
	} {
		env.refused(name, env.do(roleData, http.MethodPost, target, body), "1 到 100 条评论")
	}
	untouched("refused batches")

	for i := 0; i < 2; i++ { // repeated: same result
		if r := env.do(roleData, http.MethodPost, target, body(env.kbA, 1, a1, a2)); !r.Success || status(a1) != 1 || status(a2) != 1 {
			t.Fatalf("approve %d: %s", i, r.Body)
		}
		if r := env.do(roleFull, http.MethodPost, target, body(env.kbA, -1, a2)); !r.Success || status(a1) != 1 || status(a2) != -1 {
			t.Fatalf("reject %d: %s", i, r.Body)
		}
	}
	// the list filters by status now
	list := func(status string) string {
		return env.do(roleData, http.MethodGet, "/api/v1/comment?page=1&per_page=20&kb_id="+env.kbA+"&status="+status, "").Body
	}
	if l := list("1"); !strings.Contains(l, a1) || strings.Contains(l, a2) || !strings.Contains(l, `"pic_urls":["/static-file/a/b.png"]`) {
		t.Errorf("approved: %s", l)
	}
	if l := list("-1"); strings.Contains(l, a1) || !strings.Contains(l, a2) {
		t.Errorf("rejected: %s", l)
	}
	if status(b) != 0 {
		t.Error("B's comment changed")
	}

	// the admin list says who wrote it (readers do not get the email)
	author := &domain.Auth{KBID: env.kbA, UnionID: uuid.NewString(), SourceType: "github", LastLoginTime: time.Now(), UserInfo: domain.AuthUserInfo{Username: "读者甲", Email: "jia@example.com"}}
	env.must(env.db.Create(author).Error)
	env.must(env.db.Model(&domain.Comment{}).Where("id = ?", a1).Update("info", domain.CommentInfo{AuthUserID: author.ID}).Error)
	if l := list("1"); !strings.Contains(l, fmt.Sprintf(`"auth_user_id":%d,"user_name":"读者甲","email":"jia@example.com"`, author.ID)) {
		t.Errorf("author in the admin list: %s", l)
	}
}

func TestIntegrationDocumentFeedbackAPI(t *testing.T) {
	env := newReaderWritesEnv(t)
	repo := pgrepo.NewDocumentFeedbackRepository(env.db, env.logger)
	doc := uuid.NewString()
	env.must(env.db.Create(&domain.Node{ID: doc, KBID: env.kbA, Name: "现在的标题", Type: domain.NodeTypeDocument, EditTime: time.Now()}).Error)
	reader := &domain.Auth{KBID: env.kbA, UnionID: uuid.NewString(), SourceType: "github", LastLoginTime: time.Now(), UserInfo: domain.AuthUserInfo{Username: "读者甲"}}
	env.must(env.db.Create(reader).Error)
	add := func(kb, node string, authID uint) int64 {
		f := &domain.DocumentFeedback{KbID: kb, NodeID: node, Content: "<b>内容有误</b>", CorrectionSuggestion: "应为 3",
			Info: domain.DocumentFeedbackInfo{AuthUserID: authID, RemoteIP: "10.0.0.8", NodeName: "提交时的标题"}, CreatedAt: time.Now()}
		env.must(repo.CreateDocumentFeedback(t.Context(), f))
		return f.ID
	}
	gone := uuid.NewString()
	f1, f2, fb := add(env.kbA, doc, reader.ID), add(env.kbA, gone, 0), add(env.kbB, doc, 0)

	listURL := func(kb, more string) string {
		return "/api/pro/v1/document/list?page=1&per_page=20&kb_id=" + kb + more
	}
	del := func(role, kb string, ids ...int64) deptResp {
		q := url.Values{"kb_id": {kb}}
		for _, id := range ids {
			q.Add("ids", fmt.Sprint(id))
		}
		return env.do(role, http.MethodDelete, "/api/pro/v1/document/feedback?"+q.Encode(), "")
	}
	type listData struct {
		Total int
		Data  []struct {
			ID, KbID, Content string
			NodeName          string `json:"node_name"`
			NodeDeleted       bool   `json:"node_deleted"`
			Suggestion        string `json:"correction_suggestion"`
			Info              struct {
				UserName string `json:"user_name"`
			}
			IPAddress *domain.IPAddress `json:"ip_address"`
		}
	}
	list := func(role, url string) listData {
		t.Helper()
		r := env.do(role, http.MethodGet, url, "")
		var d listData
		if !r.Success || json.Unmarshal(r.Data, &d) != nil {
			t.Fatalf("%s: %s", url, r.Body)
		}
		return d
	}

	for _, role := range []string{roleDoc, roleNoKB, roleFullB} {
		if r := env.do(role, http.MethodGet, listURL(env.kbA, ""), ""); r.Code != http.StatusForbidden {
			t.Errorf("%s lists: %d %s", role, r.Code, r.Body)
		}
		if r := del(role, env.kbA, f1); r.Code != http.StatusForbidden {
			t.Errorf("%s deletes: %d %s", role, r.Code, r.Body)
		}
	}
	if r := env.do("", http.MethodGet, listURL(env.kbA, ""), ""); r.Code != http.StatusUnauthorized {
		t.Errorf("signed out: %d %s", r.Code, r.Body)
	}

	for _, role := range []string{roleData, roleFull} {
		d := list(role, listURL(env.kbA, ""))
		if d.Total != 2 || len(d.Data) != 2 || d.Data[0].ID != fmt.Sprint(f2) || d.Data[1].ID != fmt.Sprint(f1) {
			t.Fatalf("%s list: %+v", role, d)
		}
		if i := d.Data[0]; !i.NodeDeleted || i.NodeName != "提交时的标题" || i.Info.UserName != "" {
			t.Errorf("deleted document: %+v", i)
		}
		if i := d.Data[1]; i.NodeDeleted || i.NodeName != "现在的标题" || i.Info.UserName != "读者甲" || i.Content != "<b>内容有误</b>" ||
			i.Suggestion != "应为 3" || i.IPAddress == nil || i.IPAddress.IP != "10.0.0.8" {
			t.Errorf("feedback: %+v", i)
		}
	}
	if d := list(roleData, listURL(env.kbA, "&node_id="+gone)); d.Total != 1 || d.Data[0].ID != fmt.Sprint(f2) {
		t.Errorf("one document: %+v", d)
	}
	if r := env.do(roleData, http.MethodGet, "/api/pro/v1/document/list?kb_id="+env.kbA, ""); r.Success {
		t.Errorf("list without page: %s", r.Body)
	}

	// delete: all or nothing, only of this knowledge base, at most 100
	env.refused("other knowledge base", del(roleData, env.kbA, f1, fb), "不属于本知识库")
	env.refused("other knowledge base (admin)", del(roleAdmin, env.kbA, f1, fb), "不属于本知识库")
	env.refused("none", del(roleData, env.kbA), "1 到 100 条反馈")
	many := make([]int64, 101)
	for i := range many {
		many[i] = f1
	}
	env.refused("101", del(roleData, env.kbA, many...), "1 到 100 条反馈")
	if d := list(roleData, listURL(env.kbA, "")); d.Total != 2 {
		t.Fatalf("a refused delete removed something: %+v", d)
	}
	if r := del(roleData, env.kbA, f1, f2); !r.Success {
		t.Fatalf("delete: %s", r.Body)
	}
	if d := list(roleData, listURL(env.kbA, "")); d.Total != 0 || len(d.Data) != 0 {
		t.Fatalf("after delete: %+v", d)
	}
	if d := list(roleFullB, listURL(env.kbB, "")); d.Total != 1 || d.Data[0].NodeName != "提交时的标题" {
		t.Fatalf("B's feedback: %+v", d)
	}
}
