//go:build integration

package share

import (
	"encoding/json"
	"net/http"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	v1 "github.com/chaitin/panda-wiki/api/share/v1"
	"github.com/chaitin/panda-wiki/consts"
	"github.com/chaitin/panda-wiki/domain"
)

// Contributions submitted by readers (handler/share/contribute.go), with
// the real access check; see access_env_integration_test.go for the data.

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
	return env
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
	env.refused("off by default", env.send(env.k0.ID, "", req), "没有开启文档贡献")
	env.enable(env.k0)
	env.refused("other knowledge base still off", env.send(env.k1.ID, env.login("jia", env.k1.ID, env.auth["jia"]), env.edit("D", "<p>改</p>")), "没有开启文档贡献")

	req.CaptchaToken = "made-up"
	env.refused("made-up captcha", env.send(env.k0.ID, "", req), "验证码")
	req.CaptchaToken = solveCaptcha(t, env.cap)
	env.accepted("anonymous", env.send(env.k0.ID, "", req))
	env.refused("captcha used twice", env.send(env.k0.ID, "", req), "验证码")
	if n := env.count(); n != 1 {
		t.Fatalf("%d contributions", n)
	}
	rec := env.do(http.MethodPost, "/share/pro/v1/contribute/submit", env.k0.ID, "", `{"type":"edit","node_id":"`+env.node["D0"]+`","content":"x","content_type":"html","reason":"r"}`)
	if strings.Contains(rec.Body.String(), `"success":true`) {
		t.Fatalf("no captcha: %s", rec.Body)
	}
	// visitors do not upload files for contributions
	rec = env.do(http.MethodPost, "/share/v1/common/file/upload/url", env.k0.ID, "", `{"url":"https://example.com/a.png","captcha_token":"`+solveCaptcha(t, env.cap)+`"}`)
	if strings.Contains(rec.Body.String(), `"success":true`) || !strings.Contains(rec.Body.String(), "暂不支持上传") {
		t.Fatalf("upload by address: %s", rec.Body)
	}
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
	if got := env.send(env.k0.ID, "", env.edit("P0", "<p>改</p>")); got.Code != domain.ErrCodeNotFound.Code {
		t.Errorf("anonymous, restricted document: %s", got.raw)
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

	id = env.accepted("anonymous", env.send(env.k0.ID, "", env.edit("D0", "<p>改</p>")))
	var anon domain.Contribute
	env.must(env.db.Where("id = ?", id).First(&anon).Error)
	if anon.AuthId != nil || anon.RemoteIP != "203.0.113.7" {
		t.Fatalf("anonymous submitter: %+v", anon)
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
		"new uploaded file":  {image + `<img src="/static-file/` + env.k0.ID + `/other.png">`, "暂不支持新增图片"},
		"new external image": {image + `<img src="https://img.example.com/a.png">`, "暂不支持新增图片"},
		"new flowchart":      {image + `<div data-type="flow" data-code="graph TD;A--&gt;B"></div>`, "投稿暂不支持新增或修改流程图，请在正文里用文字说明"},
		"link to a file":     {image + `<a href="/static-file/` + env.k0.ID + `/other.pdf">x</a>`, "站内文件"},
		"unchanged":          {image, "没有修改"},
		"blank":              {" \n", "不能为空"},
		"too long":           {strings.Repeat("a", 1<<20+1), "1 MB"},
		"request too large":  {strings.Repeat("a", 4<<20), "过大"},
	} {
		env.refused(what, env.send(env.k0.ID, "", env.edit("D0", c.body)), c.want)
	}
	wrongType := env.edit("D0", "# x")
	wrongType.ContentType = "md"
	env.refused("other content type", env.send(env.k0.ID, "", wrongType), "格式")
	long := env.edit("D0", "<p>x</p>")
	long.Reason = strings.Repeat("长", 501)
	if r := env.send(env.k0.ID, "", long); r.Success {
		t.Errorf("long description accepted")
	}
	add := v1.SubmitContributeReq{Type: consts.ContributeTypeAdd, Name: strings.Repeat("长", 256), Content: "x"}
	env.refused("long title", env.send(env.k0.ID, "", add), "标题最多")
	add.Name = " "
	env.refused("no title", env.send(env.k0.ID, "", add), "标题不能为空")
	doc := func(body string) v1.SubmitContributeReq {
		return v1.SubmitContributeReq{Type: consts.ContributeTypeAdd, Name: "新文档", Content: body, ContentType: "md"}
	}
	for what, c := range map[string]struct{ body, want string }{
		"page in a tag with a blank line":      {"<iframe\n\nsrc=\"https://img.example.com/f\"></iframe>", "跨行的标签属性"},
		"flowchart in a tag with a blank line": {"<div\n\ndata-type=\"flow\" data-code=\"graph TD;A--&gt;B\"></div>", "投稿暂不支持新增或修改流程图，请在正文里用文字说明"},
		"image after a vertical tab":           {"![x](\vhttps://img.example.com/a.png)", "特殊写法的图片"},
		"page in a quote after a tag":          {"<br>\n> 示例：\n>\n> ```html\n> <iframe src=\"https://img.example.com/f\"></iframe>\n> ```", "请删除：https://img.example.com/f"},
		"flowchart in a quote after a tag":     {"</div>\n> 示例：\n>\n> ```html\n> <div data-type=\"flow\" data-code=\"graph TD;A--&gt;B\"></div>\n> ```", "投稿暂不支持新增或修改流程图，请在正文里用文字说明"},
		"attribute moved by a list":            {"1. a\n   <img alt=\"\"\n\u3000xsrc=\"https://img.example.com/a.png\">", "跨行的标签属性"},
		"video in a container that goes on":    {":::alert {\n:::youtube {src=\"https://www.youtube.com/watch?v=abcdefghijk\"} :::", "扩展块"},
	} {
		env.refused(what, env.send(env.k0.ID, "", doc(c.body)), c.want)
	}
	slow := doc(strings.Repeat("::: a {", (1<<20)/7))
	slow.CaptchaToken = solveCaptcha(t, env.cap)
	start := time.Now()
	env.refused("many containers", env.send(env.k0.ID, "", slow), "扩展块")
	if d := time.Since(start); d > 5*time.Second {
		t.Errorf("many containers: %s", d)
	}
	if n := env.count(); n != 0 {
		t.Fatalf("%d contributions stored by refused submissions", n)
	}
	for what, body := range map[string]string{
		"code in a numbered list": "1. 写：\n\n   ```html\n   <img src=\"https://img.example.com/a.png\">\n   ```\n2. 保存",
		"code in a nested list":   "- 标签\n  - 图片写成 `<img src=\"https://img.example.com/a.png\">`",
		"code after a comment":    "<!-- 注 -->\n\n```html\n<img src=\"https://img.example.com/a.png\">\n```",
		"code after a link":       "- [图片](https://a.example)：当 a < b 时用`<img src=\"https://img.example.com/a.png\">`",
		"code in a quote":         "> 例：\n>\n> ```html\n> <iframe src=\"https://img.example.com/f\"></iframe>\n> ```",
	} {
		env.accepted(what, env.send(env.k0.ID, "", doc(body)))
	}
	env.accepted("text around the image", env.send(env.k0.ID, "", env.edit("D0", image+`<p>补充 <a href="https://example.com">链接</a></p>`)))
}

func TestIntegrationContributeLimits(t *testing.T) {
	env := newContributeEnv(t)
	env.enable(env.k1, env.k0)
	for range domain.ContributeMaxPendingPerDoc {
		env.accepted("within the limit", env.send(env.k0.ID, "", env.edit("D0", "<p>改</p>")))
	}
	env.refused("one more for the document", env.send(env.k0.ID, "", env.edit("D0", "<p>改</p>")), "已达上限")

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
