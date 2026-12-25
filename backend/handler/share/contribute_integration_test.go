//go:build integration

package share

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"

	v1 "github.com/chaitin/panda-wiki/api/share/v1"
	"github.com/chaitin/panda-wiki/consts"
	"github.com/chaitin/panda-wiki/domain"
	cacherepo "github.com/chaitin/panda-wiki/repo/cache"
)

// Contributions submitted by readers (handler/share/contribute.go), with
// the real access check; see access_env_integration_test.go for the data.
// Only signed-in readers contribute: k0 has a password here, and "reader" has
// entered it (TestIntegrationContributeNeedsLogin has the refusals).

type contributeEnv struct {
	*accessEnv
}

type contributeResp struct {
	Success bool            `json:"success"`
	Message string          `json:"message"`
	Code    int             `json:"code"`
	Data    json.RawMessage `json:"data"`
	raw     string
	status  int
}

func newContributeEnv(t *testing.T) *contributeEnv {
	env := &contributeEnv{newAccessEnv(t)}
	kbs := []string{env.k1.ID, env.k2.ID, env.k0.ID}
	t.Cleanup(func() {
		env.db.Where("kb_id IN ?", kbs).Delete(&domain.Contribute{})
		env.db.Where("kb_id IN ?", kbs).Delete(&domain.ContributeReview{})
	})
	env.setAccess(env.k0, domain.AccessSettings{SimpleAuth: domain.SimpleAuth{Enabled: true, Password: "pw"}})
	env.login("reader", env.k0.ID, 0)
	return env
}

func (env *contributeEnv) setAccess(kb *domain.KnowledgeBase, access domain.AccessSettings) {
	env.t.Helper()
	env.must(env.db.Model(&domain.KnowledgeBase{}).Where("id = ?", kb.ID).Update("access_settings", access).Error)
	env.must(cacherepo.NewKBRepo(env.rdb).DeleteKB(env.ctx, kb.ID))
}

func (env *contributeEnv) enable(kbs ...*domain.KnowledgeBase) {
	env.t.Helper()
	for _, kb := range kbs {
		var app domain.App
		env.must(env.db.Where("kb_id = ? AND type = ?", kb.ID, domain.AppTypeWeb).First(&app).Error)
		app.Settings.ContributeSettings.IsEnable = true
		env.must(env.db.Model(&domain.App{}).Where("id = ?", app.ID).Update("settings", app.Settings).Error)
	}
}

// send submits req as who with a fresh captcha (unless one is given) and a
// fresh rate limit.
func (env *contributeEnv) send(kbID, who string, req v1.SubmitContributeReq) contributeResp {
	env.t.Helper()
	env.must(env.rdb.DeleteKeysWithPrefix(env.ctx, "contribute:"))
	return env.sendLimited(kbID, who, req)
}

func (env *contributeEnv) sendLimited(kbID, who string, req v1.SubmitContributeReq) contributeResp {
	env.t.Helper()
	if req.CaptchaToken == "" {
		req.CaptchaToken = solveCaptcha(env.t, env.cap)
	}
	if req.Reason == "" {
		req.Reason = "说明"
	}
	if req.ContentType == "" {
		req.ContentType = "html"
	}
	b, err := json.Marshal(req)
	env.must(err)
	rec := env.do(http.MethodPost, "/share/pro/v1/contribute/submit", kbID, who, string(b))
	out := contributeResp{raw: rec.Body.String(), status: rec.Code}
	_ = json.Unmarshal(rec.Body.Bytes(), &out)
	return out
}

// release returns the published version id of a node.
func (env *contributeEnv) release(label string) string {
	env.t.Helper()
	var rel domain.NodeRelease
	env.must(env.db.Where("node_id = ?", env.node[label]).First(&rel).Error)
	return rel.ID
}

func (env *contributeEnv) edit(label, content string) v1.SubmitContributeReq {
	return v1.SubmitContributeReq{Type: consts.ContributeTypeEdit, NodeID: env.node[label], BaseReleaseID: env.release(label), Content: content}
}

func (env *contributeEnv) count() int64 {
	env.t.Helper()
	var n, reviews int64
	kbs := []string{env.k1.ID, env.k2.ID, env.k0.ID}
	env.must(env.db.Model(&domain.Contribute{}).Where("kb_id IN ?", kbs).Count(&n).Error)
	env.must(env.db.Model(&domain.ContributeReview{}).Where("kb_id IN ?", kbs).Count(&reviews).Error)
	if n != reviews {
		env.t.Fatalf("%d contributions, %d reviews", n, reviews)
	}
	return n
}

func (env *contributeEnv) refused(what string, r contributeResp, needle string) {
	env.t.Helper()
	if r.Success || !strings.Contains(r.raw, needle) {
		env.t.Errorf("%s: want a refusal with %q: %d %s", what, needle, r.status, r.raw)
	}
}

func (env *contributeEnv) accepted(what string, r contributeResp) string {
	env.t.Helper()
	var out v1.SubmitContributeResp
	if !r.Success || json.Unmarshal(r.Data, &out) != nil || out.ID == "" {
		env.t.Fatalf("%s: %d %s", what, r.status, r.raw)
	}
	return out.ID
}

var traceID = regexp.MustCompile(` ?\[trace_id: [^\]]*\]`)

// answer is a response without its trace id.
func (r contributeResp) answer() string { return traceID.ReplaceAllString(r.raw, "") }

func TestIntegrationContributeSwitchAndCaptcha(t *testing.T) {
	env := newContributeEnv(t)
	req := env.edit("D0", "<p>改</p>")
	env.refused("off by default", env.send(env.k0.ID, "reader", req), "没有开启文档贡献")
	env.enable(env.k0)
	env.refused("other knowledge base still off", env.send(env.k1.ID, env.login("jia", env.k1.ID, env.auth["jia"]), env.edit("D", "<p>改</p>")), "没有开启文档贡献")

	req.CaptchaToken = "made-up"
	env.refused("made-up captcha", env.send(env.k0.ID, "reader", req), "验证码")
	req.CaptchaToken = solveCaptcha(t, env.cap)
	env.accepted("with the password", env.send(env.k0.ID, "reader", req))
	env.refused("captcha used twice", env.send(env.k0.ID, "reader", req), "验证码")
	if n := env.count(); n != 1 {
		t.Fatalf("%d contributions", n)
	}
	rec := env.do(http.MethodPost, "/share/pro/v1/contribute/submit", env.k0.ID, "reader", `{"type":"edit","node_id":"`+env.node["D0"]+`","content":"x","content_type":"html","reason":"r"}`)
	if strings.Contains(rec.Body.String(), `"success":true`) {
		t.Fatalf("no captcha: %s", rec.Body)
	}
	// visitors do not upload files for contributions
	rec = env.do(http.MethodPost, "/share/v1/common/file/upload/url", env.k0.ID, "reader", `{"url":"https://example.com/a.png","captcha_token":"`+solveCaptcha(t, env.cap)+`"}`)
	if strings.Contains(rec.Body.String(), `"success":true`) || !strings.Contains(rec.Body.String(), "暂不支持上传") {
		t.Fatalf("upload by address: %s", rec.Body)
	}
}

// Only signed-in readers contribute, whoever calls the interface directly and
// whatever the switch says; nothing is stored and no captcha used up.
func TestIntegrationContributeNeedsLogin(t *testing.T) {
	env := newContributeEnv(t)
	password := domain.AccessSettings{SimpleAuth: domain.SimpleAuth{Enabled: true, Password: "pw"}}
	env.enable(env.k0, env.k1)
	jia := env.login("jia", env.k1.ID, env.auth["jia"])
	webInfo := func() (settings struct {
		ContributeSettings struct {
			IsEnable bool `json:"is_enable"`
		} `json:"contribute_settings"`
		NeedsLogin bool `json:"contribute_needs_login"`
	}) {
		t.Helper()
		rec := env.do(http.MethodGet, "/share/v1/app/web/info", env.k0.ID, "", "")
		var out struct {
			Data struct {
				Settings json.RawMessage `json:"settings"`
			} `json:"data"`
		}
		env.must(json.Unmarshal(rec.Body.Bytes(), &out))
		env.must(json.Unmarshal(out.Data.Settings, &settings))
		return settings
	}
	add := func() v1.SubmitContributeReq {
		return v1.SubmitContributeReq{Type: consts.ContributeTypeAdd, Name: "新文档", Content: "<p>新</p>"}
	}
	both := func(what, kbID, who, label string, status int, needle string) {
		t.Helper()
		for kind, req := range map[string]v1.SubmitContributeReq{"add": add(), "edit": env.edit(label, "<p>改</p>")} {
			captcha := solveCaptcha(t, env.cap)
			req.CaptchaToken = captcha
			r := env.send(kbID, who, req)
			env.refused(what+", "+kind, r, needle)
			if r.status != status {
				t.Errorf("%s, %s: status %d, want %d", what, kind, r.status, status)
			}
			if n := env.count(); n != 0 {
				t.Fatalf("%s, %s: %d contributions", what, kind, n)
			}
			// refused before anything is used up
			if !env.cap.ValidateToken(env.ctx, captcha) {
				t.Errorf("%s, %s: the captcha is used up", what, kind)
			}
		}
	}

	both("enterprise login, signed out", env.k1.ID, "", "D", http.StatusUnauthorized, "请先登录")
	both("password, signed out", env.k0.ID, "", "D0", http.StatusUnauthorized, "请先登录")
	both("signed in to another knowledge base", env.k0.ID, jia, "D0", http.StatusUnauthorized, "请先登录")
	if s := webInfo(); !s.ContributeSettings.IsEnable || s.NeedsLogin {
		t.Errorf("with a login: %+v", s)
	}

	// the switch stays on when the login is turned off later
	for what, access := range map[string]domain.AccessSettings{
		"no login": {}, "password without one": {SimpleAuth: domain.SimpleAuth{Enabled: true}},
	} {
		env.setAccess(env.k0, access)
		both(what, env.k0.ID, "", "D0", http.StatusForbidden, "没有开启登录")
		both(what+", signed in before", env.k0.ID, "reader", "D0", http.StatusForbidden, "没有开启登录")
		if s := webInfo(); s.ContributeSettings.IsEnable || !s.NeedsLogin {
			t.Errorf("%s: %+v", what, s)
		}
	}
	// neither does a key make a difference
	env.setAccess(env.k0, domain.AccessSettings{})
	for range 2 {
		req := add()
		req.CaptchaToken, req.Reason, req.ContentType = solveCaptcha(t, env.cap), "说明", "html"
		b, err := json.Marshal(req)
		env.must(err)
		r := httptest.NewRequest(http.MethodPost, "/share/pro/v1/contribute/submit", strings.NewReader(string(b)))
		r.Header.Set("Content-Type", "application/json")
		r.Header.Set("X-KB-ID", env.k0.ID)
		r.Header.Set("Idempotency-Key", uuid.NewString())
		r.AddCookie(&http.Cookie{Name: "x-pw-session-id", Value: uuid.NewString()})
		rec := httptest.NewRecorder()
		env.e.ServeHTTP(rec, r)
		if rec.Code != http.StatusForbidden || !strings.Contains(rec.Body.String(), "没有开启登录") {
			t.Errorf("with a key: %d %s", rec.Code, rec.Body)
		}
	}
	if n := env.count(); n != 0 {
		t.Fatalf("%d contributions", n)
	}

	env.setAccess(env.k0, password)
	env.accepted("signed in", env.send(env.k0.ID, "reader", env.edit("D0", "<p>改</p>")))
}

func TestIntegrationContributeEditAccess(t *testing.T) {
	env := newContributeEnv(t)
	env.enable(env.k1, env.k2, env.k0)
	jia := env.login("jia", env.k1.ID, env.auth["jia"])
	yi := env.login("yi", env.k1.ID, env.auth["yi"])

	if r := env.send(env.k1.ID, "", env.edit("D", "<p>改</p>")); r.Success {
		t.Fatalf("signed out: %s", r.raw)
	}
	// a document the visitor must not know about answers like one that
	// does not exist
	missing := env.edit("D", "<p>改</p>")
	missing.NodeID = uuid.NewString()
	want := env.send(env.k1.ID, yi, missing)
	if want.Code != domain.ErrCodeNotFound.Code {
		t.Fatalf("missing document: %s", want.raw)
	}
	unpublished := uuid.NewString()
	env.must(env.db.Create(&domain.Node{ID: unpublished, KBID: env.k1.ID, Type: domain.NodeTypeDocument, Name: "草稿", Content: "x",
		Permissions: perms(pOpen, pOpen, pOpen), EditTime: time.Now()}).Error)
	env.node["U"] = unpublished
	for _, label := range []string{"R", "C", "BE", "P", "K2D"} {
		if got := env.send(env.k1.ID, yi, env.edit(label, "<p>改</p>")); got.answer() != want.answer() {
			t.Errorf("%s: %s, want %s", label, got.raw, want.raw)
		}
	}
	draft := missing
	draft.NodeID = unpublished
	if got := env.send(env.k1.ID, yi, draft); got.answer() != want.answer() {
		t.Errorf("unpublished document: %s", got.raw)
	}
	if got := env.send(env.k1.ID, yi, env.edit("V", "<p>改</p>")); got.Code != domain.ErrCodePermissionDenied.Code {
		t.Errorf("visible but not readable: %s", got.raw)
	}
	if got := env.send(env.k0.ID, "reader", env.edit("P0", "<p>改</p>")); got.Code != domain.ErrCodeNotFound.Code {
		t.Errorf("with the password, restricted document: %s", got.raw)
	}
	env.refused("folder", env.send(env.k1.ID, jia, env.edit("F", "<p>改</p>")), "不能修改文件夹")
	if n := env.count(); n != 0 {
		t.Fatalf("%d contributions stored by refused submissions", n)
	}

	// readable: also a document that is only left out of the catalog
	for _, label := range []string{"R", "V", "L"} {
		env.accepted(label, env.send(env.k1.ID, jia, env.edit(label, "<p>改</p>")))
	}

	// the base must be a version of this document
	req := env.edit("D", "<p>改</p>")
	req.BaseReleaseID = env.release("R")
	env.refused("version of another document", env.send(env.k1.ID, yi, req), "原文版本无效")
	req.BaseReleaseID = ""
	env.refused("no version", env.send(env.k1.ID, yi, req), "原文版本无效")
}

func TestIntegrationContributeNewDocumentFolder(t *testing.T) {
	env := newContributeEnv(t)
	env.enable(env.k1, env.k2)
	yi := env.login("yi", env.k1.ID, env.auth["yi"])
	add := func(parent string) contributeResp {
		return env.send(env.k1.ID, yi, v1.SubmitContributeReq{Type: consts.ContributeTypeAdd, Name: "新文档", Content: "<p>新</p>", ParentID: parent})
	}
	// folders of another knowledge base and unpublished ones
	other, unpublished := uuid.NewString(), uuid.NewString()
	for id, kb := range map[string]string{other: env.k2.ID, unpublished: env.k1.ID} {
		env.must(env.db.Create(&domain.Node{ID: id, KBID: kb, Type: domain.NodeTypeFolder, Name: "目录", Permissions: perms(pOpen, pOpen, pOpen), EditTime: time.Now()}).Error)
	}
	want := add(uuid.NewString())
	env.refused("missing folder", want, "所选目录不可用")
	for what, parent := range map[string]string{
		"hidden folder": env.node["H"], "folder of another knowledge base": other, "unpublished folder": unpublished,
		"document": env.node["D"], "hidden document": env.node["C"],
	} {
		if got := add(parent); got.answer() != want.answer() {
			t.Errorf("%s: %s, want the answer for a missing folder", what, got.raw)
		}
	}
	if n := env.count(); n != 0 {
		t.Fatalf("%d contributions", n)
	}
	id := env.accepted("visible folder", add(env.node["F"]))
	env.accepted("top level", add(""))
	var rv domain.ContributeReview
	env.must(env.db.Where("contribute_id = ?", id).First(&rv).Error)
	if rv.ParentID != env.node["F"] || rv.BaseVersion != "" {
		t.Fatalf("review %+v", rv)
	}
}

func TestIntegrationContributeStored(t *testing.T) {
	env := newContributeEnv(t)
	env.enable(env.k1, env.k0)
	jia := env.login("jia", env.k1.ID, env.auth["jia"])
	var rel domain.NodeRelease
	env.must(env.db.Where("node_id = ?", env.node["D"]).First(&rel).Error)

	req := env.edit("D", "<p>改过的正文</p>")
	req.Name, req.Emoji, req.Reason = "别的标题", "🚀", "  修正错字  "
	id := env.accepted("change", env.send(env.k1.ID, jia, req))
	var c domain.Contribute
	var rv domain.ContributeReview
	env.must(env.db.Where("id = ?", id).First(&c).Error)
	env.must(env.db.Where("contribute_id = ?", id).First(&rv).Error)
	if c.AuthId == nil || *c.AuthId != int64(env.auth["jia"]) || c.RemoteIP != "" {
		t.Fatalf("submitter with a login: %+v", c)
	}
	// the title and icon stay the document's
	if c.Name != rel.Name || c.Meta.Emoji != rel.Meta.Emoji || c.Content != "<p>改过的正文</p>" || c.Reason != "修正错字" || c.Status != consts.ContributeStatusPending {
		t.Fatalf("contribution: %+v", c)
	}
	if rv.BaseReleaseID != rel.ID || rv.BaseVersion != domain.NodeDraftVersion(rel.Name, rel.Content, rel.Meta.ContentType) {
		t.Fatalf("base of the change: %+v", rv)
	}

	// a password does not tell who it is: kept as the address
	id = env.accepted("with the password", env.send(env.k0.ID, "reader", env.edit("D0", "<p>改</p>")))
	var anon domain.Contribute
	env.must(env.db.Where("id = ?", id).First(&anon).Error)
	if anon.AuthId != nil || anon.RemoteIP != "203.0.113.7" {
		t.Fatalf("submitter with the password: %+v", anon)
	}
	// nothing went into the document
	var n domain.Node
	env.must(env.db.Where("id = ?", env.node["D"]).First(&n).Error)
	if n.Content != rel.Content {
		t.Fatalf("draft changed: %s", n.Content)
	}
}

func TestIntegrationContributeContent(t *testing.T) {
	env := newContributeEnv(t)
	env.enable(env.k0)
	image := `<p>原文</p><img src="/static-file/` + env.k0.ID + `/a.png">`
	env.must(env.db.Model(&domain.NodeRelease{}).Where("node_id = ?", env.node["D0"]).Update("content", image).Error)

	for what, c := range map[string]struct{ body, want string }{
		"script":             {image + `<script>alert(1)</script>`, "不允许"},
		"event attribute":    {image + `<p onclick="alert(1)">x</p>`, "不允许"},
		"javascript address": {image + `<a href="java&#10;script:alert(1)">x</a>`, "不允许"},
		"not HTML":           {"![x](https://img.example.com/a.png)", "不是编辑器生成的格式"},
		"unchanged":          {image, "没有修改"},
		"blank":              {" \n", "不能为空"},
		"too long":           {strings.Repeat("a", 1<<20+1), "1 MB"},
		"request too large":  {strings.Repeat("a", 4<<20), "过大"},
	} {
		env.refused(what, env.send(env.k0.ID, "reader", env.edit("D0", c.body)), c.want)
	}
	wrongType := env.edit("D0", "# x")
	wrongType.ContentType = "md"
	env.refused("other content type", env.send(env.k0.ID, "reader", wrongType), "格式")
	long := env.edit("D0", "<p>x</p>")
	long.Reason = strings.Repeat("长", 501)
	if r := env.send(env.k0.ID, "reader", long); r.Success {
		t.Errorf("long description accepted")
	}
	add := v1.SubmitContributeReq{Type: consts.ContributeTypeAdd, Name: strings.Repeat("长", 256), Content: "x"}
	env.refused("long title", env.send(env.k0.ID, "reader", add), "标题最多")
	add.Name = " "
	env.refused("no title", env.send(env.k0.ID, "reader", add), "标题不能为空")
	doc := func(body string) v1.SubmitContributeReq {
		return v1.SubmitContributeReq{Type: consts.ContributeTypeAdd, Name: "新文档", Content: body, ContentType: "md"}
	}
	env.refused("script address in Markdown", env.send(env.k0.ID, "reader", doc("a\n\n[x](javascript:alert(1))")), "不允许")
	if n := env.count(); n != 0 {
		t.Fatalf("%d contributions stored by refused submissions", n)
	}
	slow := doc(strings.Repeat("::: a {", 20_000))
	slow.CaptchaToken = solveCaptcha(t, env.cap)
	start := time.Now()
	env.refused("many containers", env.send(env.k0.ID, "reader", slow), "一段最多 2000 字")
	if d := time.Since(start); d > 5*time.Second {
		t.Errorf("many containers: %s", d)
	}
	env.refused("a cell over many columns", env.send(env.k0.ID, "reader", env.edit("D0", image+`<table><tbody><tr><td colspan="99999"><p>x</p></td></tr></tbody></table>`)), "最多 100 列")
	env.refused("characters nobody sees", env.send(env.k0.ID, "reader", env.edit("D0", image+"<p>"+strings.Repeat("\u200b", 6000)+"</p>")), "一段最多 2000 字")
	if n := env.count(); n != 0 {
		t.Fatalf("%d contributions stored by refused submissions", n)
	}
	for what, body := range map[string]string{
		// only the editor knows what is shown: the page of the reviewer
		// offers no approval for these two
		"picture":                 "![x](https://img.example.com/a.png)",
		"flowchart":               "```mermaid\ngraph TD\nA-->B\n```",
		"code in a numbered list": "1. 写：\n\n   ```html\n   <img src=\"https://img.example.com/a.png\">\n   ```\n2. 保存",
		"code in a nested list":   "- 标签\n  - 图片写成 `<img src=\"https://img.example.com/a.png\">`",
		"code after a comment":    "<!-- 注 -->\n\n```html\n<img src=\"https://img.example.com/a.png\">\n```",
		"code after a link":       "- [图片](https://a.example)：当 a < b 时用`<img src=\"https://img.example.com/a.png\">`",
		"code in a quote":         "> 例：\n>\n> ```html\n> <iframe src=\"https://img.example.com/f\"></iframe>\n> ```",
	} {
		env.accepted(what, env.send(env.k0.ID, "reader", doc(body)))
	}
	env.accepted("text around the image", env.send(env.k0.ID, "reader", env.edit("D0", image+`<p>补充 <a href="https://example.com">链接</a></p>`)))
}

func TestIntegrationContributeLimits(t *testing.T) {
	env := newContributeEnv(t)
	env.enable(env.k1, env.k0)
	for range domain.ContributeMaxPendingPerDoc {
		env.accepted("within the limit", env.send(env.k0.ID, "reader", env.edit("D0", "<p>改</p>")))
	}
	env.refused("one more for the document", env.send(env.k0.ID, "reader", env.edit("D0", "<p>改</p>")), "已达上限")

	// per minute: refused submissions count too, and per person
	jia := env.login("jia", env.k1.ID, env.auth["jia"])
	env.must(env.rdb.DeleteKeysWithPrefix(env.ctx, "contribute:"))
	bad := env.edit("D", "<p>改</p>")
	bad.CaptchaToken = "x"
	if s := time.Now().Second(); s > 40 { // counted per calendar minute
		time.Sleep(time.Duration(61-s) * time.Second)
	}
	for range contributePerMinute {
		env.refused("captcha", env.sendLimited(env.k1.ID, jia, bad), "验证码")
	}
	env.refused("too many a minute", env.sendLimited(env.k1.ID, jia, env.edit("D", "<p>改</p>")), "过于频繁")
	env.accepted("somebody else", env.sendLimited(env.k1.ID, env.login("yi", env.k1.ID, env.auth["yi"]), env.edit("D", "<p>改</p>")))
}

// One submission sent more than once (the answer was lost, the browser sent
// it again by itself, several at the same moment): one contribution, and no
// complaint about a captcha that is used up by now. See
// TestIntegrationShareWritesOnce for who counts as the same submitter.
func TestIntegrationContributeSentAgain(t *testing.T) {
	env := newContributeEnv(t)
	env.enable(env.k0, env.k1)
	env.must(env.rdb.DeleteKeysWithPrefix(env.ctx, "contribute:"))
	browser := uuid.NewString()
	send := func(key string, req v1.SubmitContributeReq) (contributeResp, bool) {
		t.Helper()
		if req.Reason == "" {
			req.Reason = "说明"
		}
		req.ContentType = "html"
		b, err := json.Marshal(req)
		env.must(err)
		r := httptest.NewRequest(http.MethodPost, "/share/pro/v1/contribute/submit", strings.NewReader(string(b)))
		r.Header.Set("Content-Type", "application/json")
		r.Header.Set("X-KB-ID", env.k0.ID)
		r.Header.Set("Idempotency-Key", key)
		r.RemoteAddr = "203.0.113.7:1000"
		r.AddCookie(&http.Cookie{Name: "x-pw-session-id", Value: browser})
		for _, c := range env.cookies["reader"] {
			r.AddCookie(c)
		}
		rec := httptest.NewRecorder()
		env.e.ServeHTTP(rec, r)
		out := contributeResp{raw: rec.Body.String(), status: rec.Code}
		_ = json.Unmarshal(rec.Body.Bytes(), &out)
		return out, rec.Header().Get("Idempotency-Replayed") != ""
	}
	want := func(n int64, what string) {
		t.Helper()
		if got := env.count(); got != n {
			t.Fatalf("%s: %d contributions, want %d", what, got, n)
		}
	}

	// longer than what other forms of readers are protected for
	long := strings.Repeat("<p>"+strings.Repeat("正文", 1000)+"</p>", 40)
	req := v1.SubmitContributeReq{Type: consts.ContributeTypeAdd, Name: "长文档", Content: long, CaptchaToken: solveCaptcha(t, env.cap)}
	key := uuid.NewString()
	first, replayed := send(key, req)
	id := env.accepted("first", first)
	if replayed {
		t.Fatal("the first one was answered from memory")
	}
	for what, captcha := range map[string]string{"by the browser, with the used captcha": req.CaptchaToken, "by another click": solveCaptcha(t, env.cap)} {
		again := req
		again.CaptchaToken = captcha
		r, replayed := send(key, again)
		if got := env.accepted(what, r); got != id || !replayed {
			t.Errorf("sent again %s: contribution %s (answered from memory %v), want %s", what, got, replayed, id)
		}
	}
	want(1, "sent three times")

	// not the same content: another submission, and its captcha counts
	other := req
	other.Content = "<p>另一篇</p>"
	r, _ := send(key, other)
	env.refused("other content with the used captcha", r, "验证码")
	// a captcha that was refused decides nothing about the next try
	other.CaptchaToken = solveCaptcha(t, env.cap)
	r, _ = send(key, other)
	env.accepted("other content", r)
	want(2, "other content")

	// at the same moment, every click with its own captcha
	at := v1.SubmitContributeReq{Type: consts.ContributeTypeEdit, NodeID: env.node["D0"], BaseReleaseID: env.release("D0"), Content: "<p>同时</p>"}
	key = uuid.NewString()
	answers := make([]contributeResp, 5)
	var wg sync.WaitGroup
	for i := range answers {
		mine := at
		mine.CaptchaToken = solveCaptcha(t, env.cap)
		wg.Add(1)
		go func() {
			defer wg.Done()
			answers[i], _ = send(key, mine)
		}()
	}
	wg.Wait()
	ids := map[string]bool{}
	for _, r := range answers {
		ids[env.accepted("at once", r)] = true
	}
	if len(ids) != 1 {
		t.Errorf("answers with %d different contributions", len(ids))
	}
	want(3, "five at once")

	// over the limit per minute: an answer that was lost is still given, and
	// a refusal is not kept
	if s := time.Now().Second(); s > 40 { // counted per calendar minute
		time.Sleep(time.Duration(61-s) * time.Second)
	}
	for range contributePerMinute {
		bad := other
		bad.Name, bad.CaptchaToken = "x", "x"
		send(uuid.NewString(), bad)
	}
	at.Content, at.CaptchaToken = "<p>同时</p>", solveCaptcha(t, env.cap)
	if r, replayed := send(key, at); !r.Success || !replayed {
		t.Errorf("sent again over the limit: %s", r.raw)
	}
	at.Content = "<p>超限</p>"
	key = uuid.NewString()
	r, _ = send(key, at)
	env.refused("over the limit", r, "过于频繁")
	env.must(env.rdb.DeleteKeysWithPrefix(env.ctx, "contribute:"))
	r, replayed = send(key, at)
	env.accepted("a minute later", r)
	if replayed {
		t.Error("a refusal was answered as a success from memory")
	}
	want(4, "after the limit")
}
