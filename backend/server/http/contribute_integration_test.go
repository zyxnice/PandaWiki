//go:build integration

package http_test

import (
	"encoding/json"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"

	contributev1 "github.com/chaitin/panda-wiki/api/contribute/v1"
	nodev1 "github.com/chaitin/panda-wiki/api/node/v1"
	"github.com/chaitin/panda-wiki/consts"
	"github.com/chaitin/panda-wiki/domain"
	v1 "github.com/chaitin/panda-wiki/handler/v1"
	cacherepo "github.com/chaitin/panda-wiki/repo/cache"
	mqrepo "github.com/chaitin/panda-wiki/repo/mq"
	pgrepo "github.com/chaitin/panda-wiki/repo/pg"
	"github.com/chaitin/panda-wiki/usecase"
)

// Review of contributions through the admin routes (handler/v1/contribute.go).

type contributeEnv struct {
	*deptEnv
	repo       *pgrepo.ContributeRepo
	navA, navB string
}

func newContributeEnv(t *testing.T) *contributeEnv {
	env := &contributeEnv{deptEnv: newDeptEnv(t), navA: uuid.NewString(), navB: uuid.NewString()}
	db := env.db
	nodeRepo := pgrepo.NewNodeRepository(db, env.logger)
	authRepo := pgrepo.NewAuthRepo(db, env.logger, env.rdb)
	nodes := usecase.NewNodeUsecase(nodeRepo, pgrepo.NewNavRepository(db, env.logger), nil, nil, nil, nil, nil, nil, env.logger, nil, nil, authRepo, nil, nil)
	access := usecase.NewShareAccessUsecase(nodeRepo, authRepo, pgrepo.NewConversationRepository(db, env.logger), env.logger)
	env.repo = pgrepo.NewContributeRepo(db, nodeRepo, env.logger)
	v1.NewNodeHandler(env.base, env.e, nodes, env.auth, env.logger)
	v1.NewContributeHandler(env.e, env.base, env.logger, env.auth, usecase.NewContributeUsecase(env.repo, nodeRepo, nodes, access, env.logger))
	env.must(db.Create(&domain.Nav{ID: env.navA, KbID: env.kbA, Name: "a"}).Error)
	env.must(db.Create(&domain.Nav{ID: env.navB, KbID: env.kbB, Name: "b"}).Error)
	kbs := []string{env.kbA, env.kbB}
	t.Cleanup(func() {
		var ids []string
		db.Model(&domain.Node{}).Where("kb_id IN ?", kbs).Pluck("id", &ids)
		db.Where("node_id IN ?", ids).Delete(&domain.NodeAuthGroup{})
		for _, m := range []any{&domain.Contribute{}, &domain.ContributeReview{}, &domain.NodeACLInherit{}, &domain.NodeRelease{},
			&domain.NodeDraftSnapshot{}, &domain.Node{}, &domain.Nav{}, &domain.AuthGroup{}, &domain.Auth{}} {
			db.Where("kb_id IN ?", kbs).Delete(m)
		}
	})
	return env
}

// call sends body as JSON (nil: none) and returns the answer with its code.
func (env *contributeEnv) call(role, method, target string, body any) (deptResp, int) {
	env.t.Helper()
	b := ""
	if body != nil {
		raw, err := json.Marshal(body)
		env.must(err)
		b = string(raw)
	}
	r := env.do(role, method, target, b)
	var c struct {
		Code int `json:"code"`
	}
	_ = json.Unmarshal([]byte(r.Body), &c)
	return r, c.Code
}

func (env *contributeEnv) audit(role string, req contributev1.ContributeAuditReq) (deptResp, int) {
	env.t.Helper()
	if req.KbID == "" {
		req.KbID = env.kbA
	}
	return env.call(role, http.MethodPost, "/api/pro/v1/contribute/audit", req)
}

func (env *contributeEnv) detail(id string) contributev1.ContributeDetailResp {
	env.t.Helper()
	r, _ := env.call(roleDoc, http.MethodGet, "/api/pro/v1/contribute/detail?kb_id="+env.kbA+"&id="+id, nil)
	var d contributev1.ContributeDetailResp
	if !r.Success || json.Unmarshal(r.Data, &d) != nil {
		env.t.Fatalf("detail: %d %s", r.Code, r.Body)
	}
	return d
}

// approval approves what the reviewer was shown as d.
func approval(d contributev1.ContributeDetailResp) contributev1.ContributeAuditReq {
	req := contributev1.ContributeAuditReq{ID: d.ID, Status: consts.ContributeStatusApproved, ContentVersion: d.ContentVersion}
	if d.OriginalNode != nil {
		req.BaseVersion = d.OriginalNode.Version
	}
	return req
}

func (env *contributeEnv) list(query string) contributev1.ContributeListResp {
	env.t.Helper()
	r, _ := env.call(roleDoc, http.MethodGet, "/api/pro/v1/contribute/list?kb_id="+env.kbA+"&page=1&per_page=20"+query, nil)
	var l contributev1.ContributeListResp
	if !r.Success || json.Unmarshal(r.Data, &l) != nil {
		env.t.Fatalf("list %q: %d %s", query, r.Code, r.Body)
	}
	return l
}

func (env *contributeEnv) refused(what string, r deptResp, needle string) {
	env.t.Helper()
	if r.Success || !strings.Contains(r.Body, needle) {
		env.t.Errorf("%s: want a refusal with %q: %d %s", what, needle, r.Code, r.Body)
	}
}

func (env *contributeEnv) approved(what string, r deptResp) string {
	env.t.Helper()
	var out contributev1.ContributeAuditResp
	if !r.Success || json.Unmarshal(r.Data, &out) != nil || out.NodeID == "" {
		env.t.Fatalf("%s: %d %s", what, r.Code, r.Body)
	}
	return out.NodeID
}

// document creates a published document with that body.
func (env *contributeEnv) document(kb, name, body string) (nodeID, releaseID string) {
	env.t.Helper()
	nav := env.navA
	if kb == env.kbB {
		nav = env.navB
	}
	nodeID, releaseID = uuid.NewString(), uuid.NewString()
	open := domain.NodePermissions{Answerable: consts.NodeAccessPermOpen, Visitable: consts.NodeAccessPermOpen, Visible: consts.NodeAccessPermOpen}
	meta := domain.NodeMeta{ContentType: domain.ContentTypeHTML}
	env.must(env.db.Create(&domain.Node{ID: nodeID, KBID: kb, NavId: nav, Type: domain.NodeTypeDocument, Status: domain.NodeStatusPublished, Name: name, Content: body, Meta: meta,
		Permissions: open, CreatedAt: time.Now(), UpdatedAt: time.Now(), EditTime: time.Now()}).Error)
	env.must(env.db.Create(&domain.NodeRelease{ID: releaseID, KBID: kb, NodeID: nodeID, Type: domain.NodeTypeDocument, Name: name, Content: body, Meta: meta,
		CreatedAt: time.Now(), UpdatedAt: time.Now()}).Error)
	return nodeID, releaseID
}

type submission struct {
	node, release, name, body, base string
	parent                          string
	auth                            *int64
}

func (env *contributeEnv) submit(kb string, s submission) string {
	env.t.Helper()
	id, err := uuid.NewV7()
	env.must(err)
	c := &domain.Contribute{Id: id.String(), KBId: kb, Status: consts.ContributeStatusPending, Type: consts.ContributeTypeAdd, NodeId: s.node, Name: s.name,
		Content: s.body, Meta: domain.NodeMeta{ContentType: domain.ContentTypeHTML, Emoji: "📝"}, Reason: "修正错字", AuthId: s.auth, CreatedAt: time.Now(), UpdatedAt: time.Now()}
	if s.auth == nil {
		c.RemoteIP = "203.0.113.77"
	}
	rv := &domain.ContributeReview{ContributeID: c.Id, KBID: kb, Submitter: "it-" + uuid.NewString(), NodeID: s.node, ParentID: s.parent, BaseReleaseID: s.release, CreatedAt: time.Now()}
	if s.node != "" {
		c.Type = consts.ContributeTypeEdit
		rv.BaseVersion = domain.NodeDraftVersion(s.name, s.base, domain.ContentTypeHTML)
	}
	env.must(env.repo.Create(env.t.Context(), c, rv))
	return c.Id
}

func (env *contributeEnv) node(id string) domain.Node {
	env.t.Helper()
	var n domain.Node
	env.must(env.db.Where("id = ?", id).First(&n).Error)
	return n
}

func (env *contributeEnv) releases(kb string) int64 {
	env.t.Helper()
	var n int64
	env.must(env.db.Model(&domain.NodeRelease{}).Where("kb_id = ?", kb).Count(&n).Error)
	return n
}

// Only document management of the knowledge base reviews, and an id of
// another knowledge base is not found.
func TestIntegrationContributeReviewPermissions(t *testing.T) {
	env := newContributeEnv(t)
	docA, relA := env.document(env.kbA, "甲", "<p>原文</p>")
	docB, relB := env.document(env.kbB, "乙", "<p>乙库原文</p>")
	a := env.submit(env.kbA, submission{node: docA, release: relA, name: "甲", body: "<p>改</p>", base: "<p>原文</p>"})
	b := env.submit(env.kbB, submission{node: docB, release: relB, name: "乙", body: "<p>乙库修改</p>", base: "<p>乙库原文</p>"})

	reject := contributev1.ContributeAuditReq{KbID: env.kbA, ID: a, Status: consts.ContributeStatusRejected}
	for _, role := range []string{"", roleData, roleFullB, roleNoKB} {
		for what, call := range map[string]func() deptResp{
			"list": func() deptResp {
				r, _ := env.call(role, http.MethodGet, "/api/pro/v1/contribute/list?kb_id="+env.kbA+"&page=1&per_page=20", nil)
				return r
			},
			"detail": func() deptResp {
				r, _ := env.call(role, http.MethodGet, "/api/pro/v1/contribute/detail?kb_id="+env.kbA+"&id="+a, nil)
				return r
			},
			"audit": func() deptResp { r, _ := env.audit(role, reject); return r },
		} {
			if r := call(); r.Success || (r.Code != http.StatusForbidden && r.Code != http.StatusUnauthorized) {
				t.Errorf("%q %s: %d %s", role, what, r.Code, r.Body)
			}
		}
	}
	if d := env.detail(a); d.Status != consts.ContributeStatusPending {
		t.Fatalf("handled without permission: %+v", d)
	}

	// knowledge base B's contribution through A
	r, _ := env.call(roleDoc, http.MethodGet, "/api/pro/v1/contribute/detail?kb_id="+env.kbA+"&id="+b, nil)
	env.refused("detail of B", r, "贡献不存在")
	for _, req := range []contributev1.ContributeAuditReq{
		{ID: b, Status: consts.ContributeStatusRejected},
		{ID: b, Status: consts.ContributeStatusApproved, BaseVersion: "x", Overwrite: true},
	} {
		r, _ := env.audit(roleDoc, req)
		env.refused("audit of B", r, "贡献不存在")
	}
	if l := env.list(""); l.Total != 1 || l.List[0].ID != a {
		t.Fatalf("list of A: %+v", l)
	}
	if n := env.node(docB); n.Content != "<p>乙库原文</p>" {
		t.Fatalf("document of B: %s", n.Content)
	}
	for _, role := range []string{roleFull, roleAdmin} {
		if r, _ := env.call(role, http.MethodGet, "/api/pro/v1/contribute/detail?kb_id="+env.kbA+"&id="+a, nil); !r.Success {
			t.Errorf("%s: %s", role, r.Body)
		}
	}
}

// The console gets the submitter's name and nothing else about them, also
// after they left.
func TestIntegrationContributeReviewSubmitter(t *testing.T) {
	env := newContributeEnv(t)
	doc, rel := env.document(env.kbA, "甲", "<p>原文</p>")
	auth := &domain.Auth{KBID: env.kbA, UnionID: "it-union-secret", IP: "203.0.113.88", SourceType: consts.SourceTypeOAuth, LastLoginTime: time.Now(), CreatedAt: time.Now(), UpdatedAt: time.Now(),
		UserInfo: domain.AuthUserInfo{Username: "读者甲", Email: "reader@example.com", AvatarUrl: "https://example.com/a.png"}}
	env.must(env.db.Create(auth).Error)
	authID := int64(auth.ID)
	change := submission{node: doc, release: rel, name: "甲", body: "<p>改</p>", base: "<p>原文</p>"}
	anonymous := env.submit(env.kbA, change)
	change.auth = &authID
	member := env.submit(env.kbA, change)

	private := func(what, body string) {
		t.Helper()
		for _, s := range []string{"203.0.113", "remote_ip", "it-union-secret", "reader@example.com", "a.png", "auth_id", "audit_user_id", env.users[roleDoc]} {
			if strings.Contains(body, s) {
				t.Errorf("%s returns %q: %s", what, s, body)
			}
		}
	}
	r, _ := env.audit(roleDoc, contributev1.ContributeAuditReq{ID: anonymous, Status: consts.ContributeStatusRejected, AuditReason: " 不采用 "})
	if !r.Success {
		t.Fatalf("reject: %s", r.Body)
	}
	list, _ := env.call(roleDoc, http.MethodGet, "/api/pro/v1/contribute/list?kb_id="+env.kbA+"&page=1&per_page=20", nil)
	private("list", list.Body)
	for _, id := range []string{anonymous, member} {
		one, _ := env.call(roleDoc, http.MethodGet, "/api/pro/v1/contribute/detail?kb_id="+env.kbA+"&id="+id, nil)
		private("detail", one.Body)
	}
	if d := env.detail(member); d.Submitter != contributev1.ContributeSubmitterMember || d.AuthName != "读者甲" {
		t.Fatalf("member: %+v", d.ContributeItem)
	}
	d := env.detail(anonymous)
	if d.Submitter != contributev1.ContributeSubmitterAnonymous || d.AuthName != "" || d.AuditReason != "不采用" || d.AuditTime == nil ||
		!strings.HasPrefix(d.AuditAccount, "it-doc-") || d.Conflict {
		t.Fatalf("anonymous, rejected: %+v", d.ContributeItem)
	}

	env.must(env.db.Delete(auth).Error)
	if d := env.detail(member); d.Submitter != contributev1.ContributeSubmitterLeft || d.AuthName != "" {
		t.Fatalf("left: %+v", d.ContributeItem)
	}
	r, _ = env.audit(roleDoc, approval(env.detail(member)))
	env.approved("contribution of somebody who left", r)
}

func TestIntegrationContributeReviewList(t *testing.T) {
	env := newContributeEnv(t)
	doc, rel := env.document(env.kbA, "百分之100%", "<p>原文</p>")
	var ids []string
	for range 3 {
		ids = append(ids, env.submit(env.kbA, submission{node: doc, release: rel, name: "百分之100%", body: "<p>不在列表里的正文</p>", base: "<p>原文</p>"}))
	}
	ids = append(ids, env.submit(env.kbA, submission{name: "新文档", body: "<p>不在列表里的正文</p>"}))
	if r, _ := env.audit(roleDoc, contributev1.ContributeAuditReq{ID: ids[0], Status: consts.ContributeStatusRejected}); !r.Success {
		t.Fatal(r.Body)
	}
	l := env.list("")
	if l.Total != 4 || len(l.List) != 4 || l.List[0].ID != ids[3] || l.List[3].ID != ids[0] {
		t.Fatalf("all: %+v", l)
	}
	for q, want := range map[string]int64{"&status=pending": 3, "&status=rejected": 1, "&status=approved": 0,
		"&node_name=" + url.QueryEscape("100%"): 3, "&node_name=" + url.QueryEscape("新"): 1, "&node_name=" + url.QueryEscape("%"): 3, "&auth_name=x": 0} {
		if l := env.list(q); l.Total != want || int64(len(l.List)) != want {
			t.Errorf("%s: %d of %d, want %d", q, len(l.List), l.Total, want)
		}
	}
	page := func(query string) contributev1.ContributeListResp {
		r, _ := env.call(roleDoc, http.MethodGet, "/api/pro/v1/contribute/list?kb_id="+env.kbA+query, nil)
		var l contributev1.ContributeListResp
		if !r.Success || json.Unmarshal(r.Data, &l) != nil {
			t.Fatalf("%s: %s", query, r.Body)
		}
		if strings.Contains(r.Body, "不在列表里的正文") {
			t.Fatalf("list returns bodies")
		}
		return l
	}
	if l := page("&page=2&per_page=3"); l.Total != 4 || len(l.List) != 1 || l.List[0].ID != ids[0] {
		t.Fatalf("second page: %+v", l)
	}
	for _, q := range []string{"&page=1&per_page=20&status=other", "&per_page=20"} {
		if r, _ := env.call(roleDoc, http.MethodGet, "/api/pro/v1/contribute/list?kb_id="+env.kbA+q, nil); r.Success {
			t.Errorf("%s accepted: %s", q, r.Body)
		}
	}
	for range 97 {
		env.submit(env.kbA, submission{name: "新文档", body: "<p>新</p>"})
	}
	if l := page("&page=1&per_page=100000"); l.Total != 101 || len(l.List) != 100 {
		t.Errorf("large page: %d of %d", len(l.List), l.Total)
	}
}

// An approved change goes into the draft only: nothing is published, the
// title stays, the replaced draft is kept, and it works once.
func TestIntegrationContributeReviewChange(t *testing.T) {
	env := newContributeEnv(t)
	doc, rel := env.document(env.kbA, "甲", "<p>原文</p>")
	change := submission{node: doc, release: rel, name: "甲", body: "<p>读者的修改</p>", base: "<p>原文</p>"}
	first, second := env.submit(env.kbA, change), env.submit(env.kbA, change)
	releases := env.releases(env.kbA)

	d := env.detail(first)
	if d.Conflict || d.OriginalNode == nil || d.OriginalNode.Content != "<p>原文</p>" || d.BaseContent == nil || *d.BaseContent != "<p>原文</p>" || d.Content != change.body {
		t.Fatalf("detail: %+v", d)
	}
	for what, change := range map[string]func(*contributev1.ContributeAuditReq){
		"without the version of the draft": func(req *contributev1.ContributeAuditReq) { req.BaseVersion = "" },
		"without the version of the body":  func(req *contributev1.ContributeAuditReq) { req.ContentVersion = "" },
	} {
		req := approval(d)
		change(&req)
		r, _ := env.audit(roleDoc, req)
		env.refused(what, r, "请先打开这条贡献")
	}
	// the stored body is not the one the reviewer read, by one character
	setBody := func(body string) {
		env.must(env.db.Model(&domain.Contribute{}).Where("id = ?", first).Update("content", body).Error)
	}
	setBody(change.body + "\u200b")
	r, _ := env.audit(roleDoc, approval(d))
	env.refused("body changed after it was shown", r, "和你查看的不一致")
	if n := env.node(doc); n.Content != "<p>原文</p>" || env.detail(first).Status != consts.ContributeStatusPending {
		t.Fatalf("written although refused: %+v", n)
	}
	setBody(change.body)
	long := contributev1.ContributeAuditReq{ID: first, Status: consts.ContributeStatusRejected, AuditReason: strings.Repeat("长", 501)}
	r, _ = env.audit(roleDoc, long)
	env.refused("long reason", r, "500")

	// two reviewers at the same moment
	req := approval(d)
	var wg sync.WaitGroup
	results := make([]deptResp, 4)
	for i := range results {
		wg.Add(1)
		go func() {
			defer wg.Done()
			results[i], _ = env.audit([]string{roleDoc, roleFull}[i%2], req)
		}()
	}
	wg.Wait()
	wins := 0
	for _, r := range results {
		if r.Success {
			wins++
		} else {
			env.refused("handled already", r, "已被处理")
		}
	}
	if wins != 1 {
		t.Fatalf("%d approvals took effect", wins)
	}
	n := env.node(doc)
	if n.Content != change.body || n.Name != "甲" || n.Status != domain.NodeStatusDraft || env.releases(env.kbA) != releases {
		t.Fatalf("after the approval: %+v, %d releases (before: %d)", n, env.releases(env.kbA), releases)
	}
	var snapshots []domain.NodeDraftSnapshot
	env.must(env.db.Where("node_id = ?", doc).Find(&snapshots).Error)
	if len(snapshots) != 1 || snapshots[0].Content != "<p>原文</p>" {
		t.Fatalf("snapshots: %+v", snapshots)
	}

	// the second change has the same body: already in the draft, no conflict
	d = env.detail(second)
	if d.Conflict {
		t.Fatalf("conflict with an equal draft")
	}
	r, _ = env.audit(roleDoc, approval(d))
	env.approved("equal change", r)
}

func TestIntegrationContributeReviewConflict(t *testing.T) {
	env := newContributeEnv(t)
	doc, rel := env.document(env.kbA, "甲", "<p>原文</p>")
	id := env.submit(env.kbA, submission{node: doc, release: rel, name: "甲", body: "<p>读者的修改</p>", base: "<p>原文</p>"})
	before := env.detail(id)

	// somebody edits the document after the submission
	env.must(env.db.Model(&domain.Node{}).Where("id = ?", doc).Updates(map[string]any{"content": "<p>同事的修改</p>", "name": "改名"}).Error)
	req := approval(before)
	req.Overwrite = true
	r, code := env.audit(roleDoc, req)
	if r.Success || code != domain.ErrCodeNodeDraftConflict.Code || !strings.Contains(string(r.Data), "current_version") {
		t.Fatalf("draft the reviewer has not seen: %s", r.Body)
	}
	d := env.detail(id)
	if !d.Conflict || d.OriginalNode.Content != "<p>同事的修改</p>" || d.OriginalNode.Name != "改名" || *d.BaseContent != "<p>原文</p>" {
		t.Fatalf("detail of a conflict: %+v", d)
	}
	req.BaseVersion, req.Overwrite = d.OriginalNode.Version, false
	r, _ = env.audit(roleDoc, req)
	env.refused("conflict not confirmed", r, "确认是否覆盖")
	if n := env.node(doc); n.Content != "<p>同事的修改</p>" || env.detail(id).Status != consts.ContributeStatusPending {
		t.Fatalf("written although refused: %+v", n)
	}
	req.Overwrite = true
	r, _ = env.audit(roleDoc, req)
	env.approved("confirmed", r)
	if n := env.node(doc); n.Content != "<p>读者的修改</p>" || n.Name != "改名" {
		t.Fatalf("after overwriting: %+v", n)
	}
	var kept int64
	env.must(env.db.Model(&domain.NodeDraftSnapshot{}).Where("node_id = ? AND content = ?", doc, "<p>同事的修改</p>").Count(&kept).Error)
	if kept != 1 {
		t.Fatalf("%d snapshots of the overwritten draft", kept)
	}

	// deleted document: shown, can only be rejected
	gone, goneRel := env.document(env.kbA, "将被删除", "<p>原文</p>")
	id = env.submit(env.kbA, submission{node: gone, release: goneRel, name: "将被删除", body: "<p>改</p>", base: "<p>原文</p>"})
	req = approval(env.detail(id))
	req.Overwrite = true
	env.must(env.db.Where("id = ?", gone).Delete(&domain.Node{}).Error)
	env.must(env.db.Where("node_id = ?", gone).Delete(&domain.NodeRelease{}).Error)
	d = env.detail(id)
	if !d.NodeDeleted || d.OriginalNode != nil || d.BaseContent != nil || d.Conflict || d.ContributeName != "将被删除" || d.Content != "<p>改</p>" {
		t.Fatalf("detail of a deleted document: %+v", d)
	}
	r, _ = env.audit(roleDoc, req)
	env.refused("deleted document", r, "已被删除")
	if r, _ = env.audit(roleDoc, contributev1.ContributeAuditReq{ID: id, Status: consts.ContributeStatusRejected}); !r.Success {
		t.Fatalf("reject: %s", r.Body)
	}
}

// An unpublished draft that was there before the submission also needs a
// confirmation, and nothing claims that somebody changed it afterwards.
func TestIntegrationContributeReviewEarlierDraft(t *testing.T) {
	env := newContributeEnv(t)
	doc, rel := env.document(env.kbA, "甲", "<p>已发布</p>")
	env.must(env.db.Model(&domain.Node{}).Where("id = ?", doc).Updates(map[string]any{"content": "<p>未发布的草稿</p>"}).Error)
	id := env.submit(env.kbA, submission{node: doc, release: rel, name: "甲", body: "<p>读者的修改</p>", base: "<p>已发布</p>"})
	d := env.detail(id)
	if !d.Conflict || d.OriginalNode.Content != "<p>未发布的草稿</p>" || *d.BaseContent != "<p>已发布</p>" {
		t.Fatalf("detail: %+v", d)
	}
	r, _ := env.audit(roleDoc, approval(d))
	env.refused("draft not confirmed", r, "和提交时依据的发布版本不同")
	if strings.Contains(string(r.Body), "提交后") {
		t.Fatalf("claims a change after the submission: %s", r.Body)
	}
	if n := env.node(doc); n.Content != "<p>未发布的草稿</p>" {
		t.Fatalf("written although refused: %+v", n)
	}
}

// An approved new document is an unpublished draft with the permissions of
// the folder the reviewer chose.
func TestIntegrationContributeReviewNew(t *testing.T) {
	env := newContributeEnv(t)
	dev := &domain.AuthGroup{Name: "dev", KbID: env.kbA, CreatedAt: time.Now(), UpdatedAt: time.Now()}
	env.must(env.db.Create(dev).Error)
	folder := func(kb, nav, role string) string {
		r, _ := env.call(role, http.MethodPost, "/api/v1/node", map[string]any{"kb_id": kb, "nav_id": nav, "type": domain.NodeTypeFolder, "name": "目录"})
		var out struct {
			ID string `json:"id"`
		}
		if !r.Success || json.Unmarshal(r.Data, &out) != nil {
			t.Fatalf("folder: %s", r.Body)
		}
		return out.ID
	}
	restricted, other := folder(env.kbA, env.navA, roleDoc), folder(env.kbB, env.navB, roleFullB)
	level := map[string]string{"visible": "partial", "visitable": "partial", "answerable": "partial"}
	if r, _ := env.call(roleDoc, http.MethodPatch, "/api/v1/node/permission/edit", map[string]any{"kb_id": env.kbA, "ids": []string{restricted},
		"permissions": level, "visible_groups": []uint{dev.ID}, "visitable_groups": []uint{dev.ID}, "answerable_groups": []uint{dev.ID}}); !r.Success {
		t.Fatal(r.Body)
	}

	id := env.submit(env.kbA, submission{name: "新文档", body: "<p>新</p>", parent: restricted})
	d := env.detail(id)
	if d.Parent == nil || d.Parent.ID != restricted || d.Parent.Name != "目录" || d.Parent.NavID != env.navA || d.Parent.Deleted || d.OriginalNode != nil {
		t.Fatalf("detail: %+v", d)
	}
	r, _ := env.audit(roleDoc, contributev1.ContributeAuditReq{ID: id, Status: consts.ContributeStatusApproved, NavID: env.navA})
	env.refused("without the version of the body", r, "请先打开这条贡献")
	req := approval(d)
	r, _ = env.audit(roleDoc, req)
	env.refused("no place", r, "请选择新文档的位置")
	req.ParentID = other
	r, _ = env.audit(roleDoc, req)
	env.refused("folder of another knowledge base", r, "目录不存在")
	req.ParentID, req.NavID = "", env.navB
	r, _ = env.audit(roleDoc, req)
	env.refused("nav of another knowledge base", r, "栏目无效")
	if d := env.detail(id); d.Status != consts.ContributeStatusPending || d.NodeID != "" {
		t.Fatalf("refused approval was written: %+v", d.ContributeItem)
	}

	req.ParentID, req.NavID = restricted, ""
	r, _ = env.audit(roleDoc, req)
	nodeID := env.approved("new document", r)
	n := env.node(nodeID)
	if n.KBID != env.kbA || n.ParentID != restricted || n.NavId != env.navA || n.Name != "新文档" || n.Content != "<p>新</p>" || n.Meta.Emoji != "📝" ||
		n.Status != domain.NodeStatusUnreleased || n.CreatorId != env.users[roleDoc] || env.releases(env.kbA) != 0 {
		t.Fatalf("new document: %+v", n)
	}
	r, _ = env.call(roleDoc, http.MethodGet, "/api/v1/node/permission?kb_id="+env.kbA+"&id="+nodeID, nil)
	var p nodev1.NodePermissionResp
	if !r.Success || json.Unmarshal(r.Data, &p) != nil || !p.Inherit || p.Permissions.Visitable != consts.NodeAccessPermPartial || len(p.VisitableGroups) != 1 {
		t.Fatalf("permissions of the new document: %s", r.Body)
	}
	if d := env.detail(id); d.Status != consts.ContributeStatusApproved || d.NodeID != nodeID || d.NodeName != "新文档" {
		t.Fatalf("after the approval: %+v", d.ContributeItem)
	}
	r, _ = env.audit(roleDoc, req)
	env.refused("approved twice", r, "已被处理")

	// the folder was deleted: the reviewer chooses another place
	id = env.submit(env.kbA, submission{name: "另一篇", body: "<p>新</p>", parent: uuid.NewString()})
	if d := env.detail(id); d.Parent == nil || !d.Parent.Deleted || d.Parent.Name != "" {
		t.Fatalf("deleted folder: %+v", d.Parent)
	}
	req = approval(env.detail(id))
	req.NavID, req.ParentID = env.navA, env.detail(id).Parent.ID
	r, _ = env.audit(roleDoc, req)
	env.refused("deleted folder", r, "目录不存在")
	req.ParentID = ""
	r, _ = env.audit(roleDoc, req)
	env.approved("top level", r)
}

// auditKeyed is audit with an Idempotency-Key; replayed: the answer was given
// before.
func (env *contributeEnv) auditKeyed(bearer, key string, req contributev1.ContributeAuditReq) (r deptResp, replayed bool) {
	env.t.Helper()
	req.KbID = env.kbA
	b, err := json.Marshal(req)
	env.must(err)
	rec := env.keyedBearer(bearer, key, "/api/pro/v1/contribute/audit", string(b))
	_ = json.Unmarshal(rec.Body.Bytes(), &r)
	r.Code, r.Body = rec.Code, rec.Body.String()
	return r, rec.Header().Get("Idempotency-Replayed") != ""
}

func (env *contributeEnv) documents(name string) (n int64) {
	env.t.Helper()
	env.must(env.db.Model(&domain.Node{}).Where("kb_id = ? AND name = ?", env.kbA, name).Count(&n).Error)
	return n
}

// The reviewer clicks again because the answer was lost: told what was
// decided before, and one document at most, with or without a key.
func TestIntegrationContributeAuditSentAgain(t *testing.T) {
	env := newContributeEnv(t)
	reviewer := env.jwt(roleDoc)
	name := "采纳-" + uuid.NewString()

	add := approval(env.detail(env.submit(env.kbA, submission{name: name, body: "<p>新</p>"})))
	add.NavID = env.navA
	key := uuid.NewString()
	first, _ := env.auditKeyed(reviewer, key, add)
	nodeID := env.approved("new document", first)
	again, replayed := env.auditKeyed(reviewer, key, add)
	if !replayed || again.Body != first.Body {
		t.Errorf("sent again: %s (answered from memory %v), want %s", again.Body, replayed, first.Body)
	}
	// another reviewer, another key and no key at all: too late
	for what, call := range map[string]func() deptResp{
		"another reviewer": func() deptResp { r, _ := env.auditKeyed(env.jwt(roleFull), key, add); return r },
		"another key":      func() deptResp { r, _ := env.auditKeyed(reviewer, uuid.NewString(), add); return r },
		"no key":           func() deptResp { r, _ := env.audit(roleDoc, add); return r },
	} {
		env.refused(what, call(), "已被处理")
	}
	if n := env.documents(name); n != 1 {
		t.Fatalf("%d documents, want 1", n)
	}
	// the document was removed since: said as it is, and not created again
	env.must(env.db.Where("id = ?", nodeID).Delete(&domain.Node{}).Error)
	r, replayed := env.auditKeyed(reviewer, key, add)
	env.refused("document removed", r, "已被处理")
	if replayed || env.documents(name) != 0 {
		t.Errorf("document removed: answered from memory %v, %d documents", replayed, env.documents(name))
	}

	// several at once, with one key and with none
	for _, key := range []string{uuid.NewString(), ""} {
		add := approval(env.detail(env.submit(env.kbA, submission{name: name, body: "<p>新</p>"})))
		add.NavID = env.navA
		before := env.documents(name)
		var wg sync.WaitGroup
		for range 6 {
			wg.Add(1)
			go func() {
				defer wg.Done()
				env.auditKeyed(reviewer, key, add)
			}()
		}
		wg.Wait()
		if n := env.documents(name) - before; n != 1 {
			t.Fatalf("key %q: 6 approvals at once created %d documents, want 1", key, n)
		}
	}

	// a change is written once, with one draft record; a rejection is
	// repeated as well
	doc, rel := env.document(env.kbA, "甲", "<p>原文</p>")
	change := submission{node: doc, release: rel, name: "甲", body: "<p>改</p>", base: "<p>原文</p>"}
	edit := approval(env.detail(env.submit(env.kbA, change)))
	reject := contributev1.ContributeAuditReq{ID: env.submit(env.kbA, change), Status: consts.ContributeStatusRejected, AuditReason: "重复"}
	for what, req := range map[string]contributev1.ContributeAuditReq{"change": edit, "rejection": reject} {
		key := uuid.NewString()
		first, _ := env.auditKeyed(reviewer, key, req)
		again, replayed := env.auditKeyed(reviewer, key, req)
		if !first.Success || !replayed || again.Body != first.Body {
			t.Errorf("%s: first %s, again %s (answered from memory %v)", what, first.Body, again.Body, replayed)
		}
	}
	var records int64
	env.must(env.db.Model(&domain.NodeDraftSnapshot{}).Where("node_id = ?", doc).Count(&records).Error)
	if n := env.node(doc); n.Content != "<p>改</p>" || records != 1 {
		t.Errorf("draft %s with %d records, want the change and 1", n.Content, records)
	}
}

// An API token reviews like a member with its permission, in its knowledge
// base only.
func TestIntegrationContributeAPIToken(t *testing.T) {
	env := newContributeEnv(t)
	doc, rel := env.document(env.kbA, "甲", "<p>原文</p>")
	id := env.submit(env.kbA, submission{node: doc, release: rel, name: "甲", body: "<p>改</p>", base: "<p>原文</p>"})
	_, manage := env.createToken(roleFull, env.kbA, "docs", permDoc)
	_, operate := env.createToken(roleFull, env.kbA, "data", permData)
	_, other := env.createToken(roleFullB, env.kbB, "other", permFull)

	req := approval(env.detail(id))
	list := "/api/pro/v1/contribute/list?kb_id=" + env.kbA + "&page=1&per_page=20"
	detail := "/api/pro/v1/contribute/detail?kb_id=" + env.kbA + "&id=" + id
	for what, bearer := range map[string]string{"data operation": operate, "another knowledge base": other} {
		audited, _ := env.auditKeyed(bearer, "", req)
		for route, r := range map[string]deptResp{"list": env.doBearer(bearer, http.MethodGet, list, ""), "detail": env.doBearer(bearer, http.MethodGet, detail, ""), "audit": audited} {
			if r.Success || r.Code != http.StatusForbidden {
				t.Errorf("token for %s, %s: %d %s", what, route, r.Code, r.Body)
			}
		}
	}
	for _, target := range []string{list, detail} {
		if r := env.doBearer(manage, http.MethodGet, target, ""); !r.Success || !strings.Contains(r.Body, id) {
			t.Errorf("%s: %d %s", target, r.Code, r.Body)
		}
	}
	key := uuid.NewString()
	first, _ := env.auditKeyed(manage, key, req)
	env.approved("by a token", first)
	if again, replayed := env.auditKeyed(manage, key, req); !replayed || again.Body != first.Body {
		t.Errorf("sent again by the token: %s", again.Body)
	}
	// not the answer of the token for its creator
	r, _ := env.auditKeyed(env.jwt(roleFull), key, req)
	env.refused("the creator with the same key", r, "已被处理")
	if n := env.node(doc); n.Content != "<p>改</p>" || n.Meta.EditorID != env.users[roleFull] {
		t.Errorf("draft written by a token: %+v", n)
	}
}

// Files of an approved contribution are registered like those of any draft,
// and with the release that publishes it. Its links were written by a reader:
// approving does not make a file of another knowledge base usable here, not
// even when a system administrator, who may use any file, approves.
func TestIntegrationContributeFilesAndRelease(t *testing.T) {
	env := newContributeEnv(t)
	files := newAttachments(env.deptEnv)
	kbRepo := pgrepo.NewKnowledgeBaseRepository(env.db, env.cfg, env.logger, nil)
	nodeRepo, navRepo := pgrepo.NewNodeRepository(env.db, env.logger), pgrepo.NewNavRepository(env.db, env.logger)
	kbs, err := usecase.NewKnowledgeBaseUsecase(kbRepo, nodeRepo, navRepo, mqrepo.NewRAGRepository(&vectorRecorder{}), pgrepo.NewUserRepository(env.db, env.logger),
		nil, cacherepo.NewKBRepo(env.rdb), env.logger, env.cfg)
	env.must(err)
	v1.NewKnowledgeBaseHandler(env.base, env.e, kbs, nil, env.auth, env.logger)
	t.Cleanup(func() {
		for _, m := range []any{&domain.KBReleaseNodeRelease{}, &domain.KBRelease{}, &domain.NavRelease{}} {
			env.db.Where("kb_id = ?", env.kbA).Delete(m)
		}
	})
	release := func(docs ...string) deptResp {
		t.Helper()
		r, _ := env.call(roleDoc, http.MethodPost, "/api/v1/knowledge_base/release", map[string]any{"kb_id": env.kbA, "tag": "v", "message": "m", "node_ids": docs})
		return r
	}
	usable := func(key string) bool {
		t.Helper()
		var n int64
		env.must(env.db.Model(&domain.FileOwner{}).Where("key_hash = ? AND kb_id = ?", domain.FileKeyHash(key), env.kbA).Count(&n).Error)
		return n > 0
	}

	kept, dropped, foreign := files.upload(env.kbA, "kept"), files.upload(env.kbA, "dropped"), files.upload(env.kbB, "foreign")
	r, _ := env.call(roleDoc, http.MethodPost, "/api/v1/node", map[string]any{"kb_id": env.kbA, "nav_id": env.navA, "type": domain.NodeTypeDocument, "name": "甲", "content": pictures(kept, dropped), "content_type": "html"})
	doc := idOf(r.Data)
	if r := release(doc); !r.Success {
		t.Fatal(r.Body)
	}
	files.wantSite("before", env.kbA, kept, dropped)

	// what the check of submissions keeps out is put in the database here
	change := env.submit(env.kbA, submission{node: doc, name: "甲", body: pictures(kept, foreign), base: pictures(kept, dropped)})
	r, _ = env.audit(roleAdmin, approval(env.detail(change)))
	env.approved("change", r)
	files.wantDraft("change approved", doc, kept, foreign)
	add := approval(env.detail(env.submit(env.kbA, submission{name: "新", body: pictures(kept, foreign)})))
	add.NavID = env.navA
	r, _ = env.audit(roleAdmin, add)
	created := env.approved("new document", r)
	files.wantDraft("new document approved", created, kept, foreign)
	if usable(foreign) {
		t.Fatal("an approval made a file of another knowledge base usable")
	}

	// approving publishes nothing; the release that does is the usual one
	files.wantSite("approved, not released", env.kbA, kept, dropped)
	if n := env.node(created); n.Status != domain.NodeStatusUnreleased {
		t.Fatalf("new document: status %v", n.Status)
	}
	if r := release(doc, created); !r.Success {
		t.Fatal(r.Body)
	}
	for _, id := range []string{doc, created} {
		var published domain.NodeRelease
		env.must(env.db.Where("node_id = ?", id).Order("updated_at DESC, id DESC").First(&published).Error)
		if n := env.node(id); n.Status != domain.NodeStatusPublished || published.Content != pictures(kept, foreign) {
			t.Errorf("released: status %v, content %s", n.Status, published.Content)
		}
	}
	files.wantSite("released", env.kbA, kept, foreign)
	if usable(foreign) {
		t.Fatal("the release made a file of another knowledge base usable")
	}
}
