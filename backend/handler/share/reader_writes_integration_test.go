//go:build integration

package share

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/lib/pq"

	"github.com/chaitin/panda-wiki/domain"
	pgrepo "github.com/chaitin/panda-wiki/repo/pg"
)

// What readers write about documents: comments (moderation, replies) and
// document feedback, through the real share routes.

// setWeb changes the web app settings of a knowledge base.
func (env *accessEnv) setWeb(kbID string, change func(*domain.AppSettings)) {
	env.t.Helper()
	var app domain.App
	env.must(env.db.Where("kb_id = ? AND type = ?", kbID, domain.AppTypeWeb).First(&app).Error)
	change(&app.Settings)
	env.must(env.db.Model(&domain.App{}).Where("id = ?", app.ID).Update("settings", app.Settings).Error)
}

// draftOnly adds a document to kb that was never published.
func (env *accessEnv) draftOnly(kbID string) string {
	env.t.Helper()
	id := uuid.NewString()
	env.must(env.db.Create(&domain.Node{ID: id, KBID: kbID, Type: domain.NodeTypeDocument, Name: "草稿", Content: "x",
		Permissions: perms(pOpen, pOpen, pOpen), CreatedAt: time.Now(), UpdatedAt: time.Now(), EditTime: time.Now()}).Error)
	return id
}

func (env *accessEnv) comment(who, nodeID, extra string) pwResp {
	env.t.Helper()
	body := fmt.Sprintf(`{"node_id":%q,"content":"c-%s","pic_urls":[],"captcha_token":%q%s}`, nodeID, env.tag, solveCaptcha(env.t, env.cap), extra)
	return decode(env.t, env.do(http.MethodPost, "/share/v1/comment", env.k1.ID, who, body).Body.String())
}

func (env *accessEnv) commentCount(where string, args ...any) int64 {
	env.t.Helper()
	var n int64
	env.must(env.db.Model(&domain.Comment{}).Where("kb_id = ?", env.k1.ID).Where(where, args...).Count(&n).Error)
	return n
}

// With moderation on, a new comment waits: nobody sees it (its author
// neither, the page only says it waits) until it is approved; a rejected
// one disappears again.
func TestIntegrationShareCommentModeration(t *testing.T) {
	env := newAccessEnv(t)
	env.login("yi", env.k1.ID, env.auth["yi"])
	env.login("jia", env.k1.ID, env.auth["jia"])
	repo := pgrepo.NewCommentRepository(env.db, env.logger)
	seen := func(who, id string) bool {
		t.Helper()
		rec := env.do(http.MethodGet, "/share/v1/comment/list?id="+env.node["D"], env.k1.ID, who, "")
		if !decode(t, rec.Body.String()).Success {
			t.Fatalf("list as %s: %s", who, rec.Body.String())
		}
		return strings.Contains(rec.Body.String(), id)
	}
	post := func(who string) string {
		t.Helper()
		r := env.comment(who, env.node["D"], "")
		var id string
		if !r.Success || json.Unmarshal(r.Data, &id) != nil {
			t.Fatalf("comment as %s: %+v", who, r)
		}
		return id
	}

	first := post("jia")
	if !seen("yi", first) {
		t.Fatal("without moderation a comment is shown at once")
	}
	env.setWeb(env.k1.ID, func(s *domain.AppSettings) { s.WebAppCommentSettings.ModerationEnable = true })
	second := post("jia")
	if seen("jia", second) || seen("yi", second) || !seen("yi", first) {
		t.Fatal("a waiting comment is shown")
	}
	env.must(repo.ModerateComments(env.ctx, env.k1.ID, []string{second}, domain.CommentStatusAccepted))
	if !seen("jia", second) || !seen("yi", second) {
		t.Fatal("an approved comment is not shown")
	}
	env.must(repo.ModerateComments(env.ctx, env.k1.ID, []string{second}, domain.CommentStatusReject))
	if seen("jia", second) || seen("yi", second) {
		t.Fatal("a rejected comment is shown")
	}
	// turning moderation off does not publish what waits or was rejected
	waiting := post("yi")
	env.setWeb(env.k1.ID, func(s *domain.AppSettings) { s.WebAppCommentSettings.ModerationEnable = false })
	if seen("yi", waiting) || seen("yi", second) {
		t.Fatal("turning moderation off published unapproved comments")
	}
}

// A reply names comments readers see on the same document only; comments
// of a document that is not published can be neither read nor written.
func TestIntegrationShareCommentReplies(t *testing.T) {
	env := newAccessEnv(t)
	env.login("jia", env.k1.ID, env.auth["jia"])
	add := func(kbID, label string, status domain.CommentStatus) string {
		id := uuid.NewString()
		env.must(env.db.Create(&domain.Comment{ID: id, NodeID: env.node[label], KbID: kbID, Content: "x", Status: status, PicUrls: pq.StringArray{}, CreatedAt: time.Now()}).Error)
		return id
	}
	onD, onR := add(env.k1.ID, "D", domain.CommentStatusAccepted), add(env.k1.ID, "R", domain.CommentStatusAccepted)
	waiting, onK2 := add(env.k1.ID, "D", domain.CommentStatusPending), add(env.k2.ID, "K2D", domain.CommentStatusAccepted)

	for _, field := range []string{"parent_id", "root_id"} {
		for name, id := range map[string]string{"other document": onR, "waiting": waiting, "other knowledge base": onK2, "missing": uuid.NewString()} {
			if r := env.comment("jia", env.node["D"], fmt.Sprintf(`,%q:%q`, field, id)); r.Success || !strings.Contains(r.Message, "回复的评论不存在") {
				t.Errorf("%s %s: %+v", field, name, r)
			}
		}
	}
	if n := env.commentCount("content = ?", "c-"+env.tag); n != 0 {
		t.Fatalf("%d refused replies were stored", n)
	}
	if r := env.comment("jia", env.node["D"], fmt.Sprintf(`,"parent_id":%q,"root_id":%q`, onD, onD)); !r.Success {
		t.Fatalf("reply: %+v", r)
	}
	if n := env.commentCount("parent_id = ? AND root_id = ? AND node_id = ?", onD, onD, env.node["D"]); n != 1 {
		t.Fatalf("%d replies stored", n)
	}

	draft := env.draftOnly(env.k1.ID)
	if r := env.comment("jia", draft, ""); r.Success || env.commentCount("node_id = ?", draft) != 0 {
		t.Fatalf("comment on an unpublished document: %+v", r)
	}
	if r := decode(t, env.do(http.MethodGet, "/share/v1/comment/list?id="+draft, env.k1.ID, "jia", "").Body.String()); r.Success {
		t.Fatal("comments of an unpublished document listed")
	}
}

// Readers never get another reader's full address, however many comments
// come from it.
func TestIntegrationShareCommentAddressMasked(t *testing.T) {
	env := newAccessEnv(t)
	for i := 0; i < 3; i++ {
		env.must(env.db.Create(&domain.Comment{ID: uuid.NewString(), NodeID: env.node["D0"], KbID: env.k0.ID, Content: "x", Status: domain.CommentStatusAccepted,
			Info: domain.CommentInfo{UserName: "访客", RemoteIP: "198.51.100.23"}, PicUrls: pq.StringArray{}, CreatedAt: time.Now()}).Error)
	}
	body := env.do(http.MethodGet, "/share/v1/comment/list?id="+env.node["D0"], env.k0.ID, "", "").Body.String()
	if !decode(t, body).Success || strings.Contains(body, "198.51.100.23") || strings.Count(body, "198.*.*.23") != 6 {
		t.Fatalf("addresses: %s", body)
	}
}

// Readers get the name of who commented, not the author's email address or
// user id, whether they come from the login account or are stored with the
// comment.
func TestIntegrationShareCommentAuthorPrivate(t *testing.T) {
	env := newAccessEnv(t)
	env.login("yi", env.k1.ID, env.auth["yi"])
	account, stored := "account-"+env.tag+"@example.com", "stored-"+env.tag+"@example.com"
	env.must(env.db.Model(&domain.Auth{}).Where("id = ?", env.auth["jia"]).
		Update("user_info", domain.AuthUserInfo{Username: "读者甲", Email: account}).Error)
	for _, info := range []domain.CommentInfo{
		{AuthUserID: env.auth["jia"], RemoteIP: "198.51.100.23"},
		{UserName: "访客", Email: stored},
	} {
		env.must(env.db.Create(&domain.Comment{ID: uuid.NewString(), NodeID: env.node["D"], KbID: env.k1.ID, Content: "x", Status: domain.CommentStatusAccepted,
			Info: info, PicUrls: pq.StringArray{}, CreatedAt: time.Now()}).Error)
	}

	r := decode(t, env.do(http.MethodGet, "/share/v1/comment/list?id="+env.node["D"], env.k1.ID, "yi", "").Body.String())
	var list struct {
		Data []struct{ Info domain.CommentInfo }
	}
	if !r.Success || json.Unmarshal(r.Data, &list) != nil || len(list.Data) != 2 {
		t.Fatalf("list: %+v", r)
	}
	names := map[string]bool{}
	for _, c := range list.Data {
		names[c.Info.UserName] = true
		if c.Info.Email != "" || c.Info.AuthUserID != 0 {
			t.Errorf("readers get %+v", c.Info)
		}
	}
	if !names["读者甲"] || !names["访客"] {
		t.Errorf("names: %v", names)
	}
}

type feedbackEnv struct{ *accessEnv }

func newFeedbackEnv(t *testing.T) feedbackEnv {
	env := feedbackEnv{newAccessEnv(t)}
	on := true
	for _, kb := range []string{env.k1.ID, env.k0.ID} {
		env.setWeb(kb, func(s *domain.AppSettings) { s.DocumentFeedBackIsEnabled = &on })
	}
	return env
}

func (env feedbackEnv) send(kbID, who, nodeID, content, suggestion, token string) *httptest.ResponseRecorder {
	env.t.Helper()
	b, _ := json.Marshal(domain.ShareDocumentFeedbackReq{NodeID: nodeID, Content: content, CorrectionSuggestion: suggestion, CaptchaToken: token})
	return env.do(http.MethodPost, "/share/pro/v1/document/feedback", kbID, who, string(b))
}

func (env feedbackEnv) stored() []domain.DocumentFeedback {
	env.t.Helper()
	var rows []domain.DocumentFeedback
	env.must(env.db.Where("kb_id IN ?", []string{env.k0.ID, env.k1.ID, env.k2.ID}).Order("id").Find(&rows).Error)
	return rows
}

// Only readers who can open the published document may send feedback on it;
// the text is stored as typed with who sent it.
func TestIntegrationShareDocumentFeedbackAccess(t *testing.T) {
	env := newFeedbackEnv(t)
	env.login("yi", env.k1.ID, env.auth["yi"])
	env.login("jia", env.k1.ID, env.auth["jia"])
	env.login("k2", env.k2.ID, env.auth["k2u"])
	k1, k0 := env.k1.ID, env.k0.ID
	try := func(kbID, who, nodeID string) pwResp {
		t.Helper()
		return decode(t, env.send(kbID, who, nodeID, "看不懂", "", solveCaptcha(t, env.cap)).Body.String())
	}

	for name, tc := range map[string]struct{ kb, who, node string }{
		"not granted":                  {k1, "yi", env.node["R"]},
		"closed":                       {k1, "jia", env.node["C"]},
		"visible but not visitable":    {k1, "yi", env.node["V"]},
		"other knowledge base's doc":   {k1, "yi", env.node["K2D"]},
		"unpublished":                  {k1, "jia", env.draftOnly(k1)},
		"missing":                      {k1, "jia", uuid.NewString()},
		"public kb: granted to nobody": {k0, "", env.node["P0"]},
		"public kb: closed":            {k0, "", env.node["C0"]},
	} {
		if r := try(tc.kb, tc.who, tc.node); r.Success || !strings.Contains(r.Message, "文档不存在或没有访问权限") {
			t.Errorf("%s: %+v", name, r)
		}
	}
	// no session, or one of another knowledge base
	for _, who := range []string{"", "k2"} {
		if rec := env.send(k1, who, env.node["D"], "x", "", solveCaptcha(t, env.cap)); rec.Code != http.StatusUnauthorized {
			t.Errorf("session %q: %d %s", who, rec.Code, rec.Body.String())
		}
	}
	if rows := env.stored(); len(rows) != 0 {
		t.Fatalf("refused feedback was stored: %+v", rows)
	}

	text := "第 2 步有误\n<img src=x onerror=alert(1)>"
	if r := decode(t, env.send(k1, "jia", env.node["R"], "  "+text+"\n", "应为 3", solveCaptcha(t, env.cap)).Body.String()); !r.Success {
		t.Fatalf("jia on R: %+v", r)
	}
	if r := try(k0, "", env.node["D0"]); !r.Success {
		t.Fatalf("anonymous on D0: %+v", r)
	}
	rows := env.stored()
	if len(rows) != 2 {
		t.Fatalf("stored %+v", rows)
	}
	if f := rows[0]; f.KbID != k1 || f.NodeID != env.node["R"] || f.Content != text || f.CorrectionSuggestion != "应为 3" ||
		f.Info.AuthUserID != env.auth["jia"] || f.Info.RemoteIP != "203.0.113.7" || f.Info.NodeName != mk(env.tag, "R", "title") {
		t.Fatalf("stored %+v", f)
	}
	if f := rows[1]; f.KbID != k0 || f.Info.AuthUserID != 0 || f.Info.NodeName != mk(env.tag, "D0", "title") {
		t.Fatalf("stored %+v", f)
	}
}

// Off unless the knowledge base turned it on; a captcha per feedback; text
// limits; at most docFeedbackPerMinute per reader and minute.
func TestIntegrationShareDocumentFeedbackLimits(t *testing.T) {
	env := newFeedbackEnv(t)
	k0, d0 := env.k0.ID, env.node["D0"]
	off := false
	for name, v := range map[string]*bool{"never set": nil, "off": &off} {
		env.setWeb(k0, func(s *domain.AppSettings) { s.DocumentFeedBackIsEnabled = v })
		if r := decode(t, env.send(k0, "", d0, "x", "", solveCaptcha(t, env.cap)).Body.String()); r.Success || !strings.Contains(r.Message, "没有开启文档反馈") {
			t.Errorf("%s: %+v", name, r)
		}
	}
	on := true
	env.setWeb(k0, func(s *domain.AppSettings) { s.DocumentFeedBackIsEnabled = &on })

	token := solveCaptcha(t, env.cap)
	if r := decode(t, env.send(k0, "", d0, "x", "", token).Body.String()); !r.Success {
		t.Fatalf("first use of a captcha: %+v", r)
	}
	for name, tok := range map[string]string{"used twice": token, "made up": "a:b", "none": ""} {
		if r := decode(t, env.send(k0, "", d0, "x", "", tok).Body.String()); r.Success {
			t.Errorf("captcha %s accepted", name)
		}
	}
	long := strings.Repeat("字", 1001)
	for name, texts := range map[string][2]string{"empty": {" \n", ""}, "too long": {long, ""}, "suggestion too long": {"x", long}} {
		if r := decode(t, env.send(k0, "", d0, texts[0], texts[1], solveCaptcha(t, env.cap)).Body.String()); r.Success || !strings.Contains(r.Message, "1000") {
			t.Errorf("%s: %+v", name, r)
		}
	}
	if rows := env.stored(); len(rows) != 1 {
		t.Fatalf("%d stored, want 1", len(rows))
	}

	// the count restarts with the clock minute: two full rounds at most
	env.login("yi", env.k1.ID, env.auth["yi"])
	limited := false
	for i := 0; i < 2*docFeedbackPerMinute+1 && !limited; i++ {
		limited = env.send(k0, "", d0, "x", "", "a:b").Code == http.StatusTooManyRequests
	}
	if !limited {
		t.Fatal("no limit per minute")
	}
	// a signed-in reader behind the same address has their own count
	if rec := env.send(env.k1.ID, "yi", env.node["D"], "x", "", solveCaptcha(t, env.cap)); !decode(t, rec.Body.String()).Success {
		t.Fatalf("yi: %s", rec.Body.String())
	}
}

// A reader whose answer was lost clicks again, with a new captcha: stored
// once. Someone else with the same key stores their own.
func TestIntegrationShareWritesOnce(t *testing.T) {
	env := newAccessEnv(t)
	on := true
	env.setWeb(env.k1.ID, func(s *domain.AppSettings) { s.DocumentFeedBackIsEnabled = &on })
	env.setWeb(env.k0.ID, func(s *domain.AppSettings) { s.DocumentFeedBackIsEnabled = &on })
	for _, kb := range []*domain.KnowledgeBase{env.k1, env.k0} {
		env.setWeb(kb.ID, func(s *domain.AppSettings) { s.ContributeSettings.IsEnable = true })
	}
	t.Cleanup(func() {
		env.db.Where("kb_id IN ?", []string{env.k1.ID, env.k0.ID}).Delete(&domain.ContributeReview{})
	})
	env.login("yi", env.k1.ID, env.auth["yi"])
	env.login("jia", env.k1.ID, env.auth["jia"])
	key := uuid.NewString()
	// who: a login, or the browser id of a visitor of the open knowledge base
	post := func(target, who, browser, body, captcha string) *httptest.ResponseRecorder {
		t.Helper()
		kbID := env.k1.ID
		if who == "" {
			kbID = env.k0.ID
		}
		r := httptest.NewRequest(http.MethodPost, target, strings.NewReader(fmt.Sprintf(`{%s,"captcha_token":%q}`, body, captcha)))
		r.Header.Set("Content-Type", "application/json")
		r.Header.Set("X-KB-ID", kbID)
		r.Header.Set("Idempotency-Key", key)
		for _, c := range env.cookies[who] {
			r.AddCookie(c)
		}
		if browser != "" {
			r.AddCookie(&http.Cookie{Name: "x-pw-session-id", Value: browser})
		}
		rec := httptest.NewRecorder()
		env.e.ServeHTTP(rec, r)
		return rec
	}
	stored := func(m any, content string) (n int64) {
		t.Helper()
		env.must(env.db.Model(m).Where("content = ?", content).Count(&n).Error)
		return n
	}

	for name, tc := range map[string]struct {
		target, field string
		model         any
	}{
		"comment":  {"/share/v1/comment", `"node_id":%q,"content":%q,"pic_urls":[]`, &domain.Comment{}},
		"feedback": {"/share/pro/v1/document/feedback", `"node_id":%q,"content":%q`, &domain.DocumentFeedback{}},
		"contribution": {"/share/pro/v1/contribute/submit", `"type":"add","name":"新文档","content_type":"md","reason":"说明","content":%[2]q`,
			&domain.Contribute{}},
	} {
		t.Run(name, func(t *testing.T) {
			content := "once-" + uuid.NewString()
			body := fmt.Sprintf(tc.field, env.node["D"], content)
			// a captcha that is not accepted decides nothing
			if r := decode(t, post(tc.target, "jia", "", body, "wrong").Body.String()); r.Success {
				t.Fatalf("wrong captcha: %+v", r)
			}
			first := post(tc.target, "jia", "", body, solveCaptcha(t, env.cap))
			again := post(tc.target, "jia", "", body, solveCaptcha(t, env.cap))
			if !decode(t, first.Body.String()).Success || again.Body.String() != first.Body.String() {
				t.Fatalf("first %s, again %s", first.Body, again.Body)
			}
			if n := stored(tc.model, content); n != 1 {
				t.Fatalf("stored %d times, want 1", n)
			}
			post(tc.target, "yi", "", body, solveCaptcha(t, env.cap))
			if n := stored(tc.model, content); n != 2 {
				t.Fatalf("stored %d times after another reader, want 2", n)
			}

			// visitors without a login: by browser
			body = fmt.Sprintf(tc.field, env.node["D0"], content)
			a, b := uuid.NewString(), uuid.NewString()
			if name == "contribution" { // only with a login
				rec := post(tc.target, "", a, body, solveCaptcha(t, env.cap))
				if n := stored(tc.model, content); n != 2 || rec.Code != http.StatusForbidden {
					t.Fatalf("visitor: %d %s, stored %d times", rec.Code, rec.Body, n)
				}
				env.db.Where("content = ?", content).Delete(tc.model)
				return
			}
			for _, browser := range []string{a, a, b} {
				if r := decode(t, post(tc.target, "", browser, body, solveCaptcha(t, env.cap)).Body.String()); !r.Success {
					t.Fatalf("visitor: %+v", r)
				}
			}
			if n := stored(tc.model, content); n != 4 {
				t.Fatalf("stored %d times after two visitors, want 4", n)
			}
			// a visitor who cannot be told from others is not protected
			for range 2 {
				post(tc.target, "", "", body, solveCaptcha(t, env.cap))
			}
			if n := stored(tc.model, content); n != 6 {
				t.Fatalf("stored %d times after a visitor without an id, want 6", n)
			}
			env.db.Where("content = ?", content).Delete(tc.model)
		})
	}

	// signed out: no earlier answer
	if rec := post("/share/v1/comment", "nobody", "", `"node_id":"x","content":"y","pic_urls":[]`, "z"); rec.Code != http.StatusUnauthorized {
		t.Fatalf("without a login: %d %s", rec.Code, rec.Body)
	}
}
