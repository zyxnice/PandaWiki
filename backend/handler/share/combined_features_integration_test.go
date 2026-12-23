//go:build integration

package share

import (
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/chaitin/panda-wiki/consts"
	"github.com/chaitin/panda-wiki/domain"
	"github.com/chaitin/panda-wiki/pkg/ratelimit"
	"github.com/chaitin/panda-wiki/pkg/wecomauth/wecomtest"
	pgrepo "github.com/chaitin/panda-wiki/repo/pg"
	"github.com/chaitin/panda-wiki/usecase"
)

// Features that were built apart, used together: attachment access with
// comment review, document feedback, department groups and page views; the
// question-answering API with block words, the custom prompt and attachments.

var fileModes = []domain.FileAccessMode{domain.FileAccessOff, domain.FileAccessObserve, domain.FileAccessEnforce}

// openFor checks who of people gets the file key on the site of kb: in mode
// enforce those of may, otherwise everybody, as without the feature.
// Answers given before may be reused for some seconds.
func (env *fileEnv) openFor(what string, mode domain.FileAccessMode, kb *domain.KnowledgeBase, key string, people []string, may ...string) {
	env.t.Helper()
	for _, who := range people {
		site := kb
		if strings.HasPrefix(who, "console:") {
			site = nil // the admin console is another address
		}
		open := mode != domain.FileAccessEnforce || slices.Contains(may, who)
		env.eventually(fmt.Sprintf("%s, %s", what, mode), site, who, key, open, 13*time.Second)
		env.want(fmt.Sprintf("%s, %s", what, mode), site, who, key, open)
	}
}

// The pictures of a comment open for whoever may read the document once the
// comment is approved. While it waits, and after it was refused or deleted,
// only the admin console shows them; whoever uploaded a picture still sees
// their own.
func TestIntegrationFileAccessReviewedComments(t *testing.T) {
	env := newFileEnv(t)
	env.showPageViews()
	doc := env.node["D0"]
	views := env.pageViews(doc)
	env.setWeb(env.k1.ID, func(s *domain.AppSettings) { s.WebAppCommentSettings.ModerationEnable = true })
	comments := pgrepo.NewCommentRepository(env.db, env.logger)
	full, data, k2 := env.openConsole(consoleFull), env.openConsole(consoleData), env.openConsole(consoleK2)
	// jia and wu may read R, yi may not
	people := []string{"wu", "yi", "", "k2u", full, data, k2, "jia"}
	reviewers := []string{full, data, "jia"}

	post := func(label string) (id, key string) {
		t.Helper()
		key = env.upload(env.k1, "jia")
		if msg := env.comment(env.k1, "jia", label, "/static-file/"+key); msg != "" {
			t.Fatalf("comment refused: %s", msg)
		}
		var c domain.Comment
		env.must(env.db.Where("kb_id = ? AND node_id = ?", env.k1.ID, env.node[label]).Order("created_at DESC").First(&c).Error)
		if c.Status != domain.CommentStatusPending || len(c.PicUrls) != 1 || c.PicUrls[0] != "/static-file/"+key {
			t.Fatalf("comment %+v", c)
		}
		return c.ID, key
	}
	review := func(id string, status domain.CommentStatus) {
		t.Helper()
		env.must(comments.ModerateComments(env.ctx, env.k1.ID, []string{id}, status))
	}

	for _, mode := range fileModes {
		env.mode(env.k1, mode)
		onR, key := post("R")
		onD, keyD := post("D")
		env.openFor("waiting", mode, env.k1, key, people, reviewers...)
		env.openFor("waiting, on an open document", mode, env.k1, keyD, people, reviewers...)
		review(onR, domain.CommentStatusAccepted)
		review(onD, domain.CommentStatusAccepted)
		env.openFor("approved", mode, env.k1, key, people, append(reviewers, "wu")...)
		env.openFor("approved, on an open document", mode, env.k1, keyD, people, append(reviewers, "wu", "yi")...)
		review(onR, domain.CommentStatusReject)
		env.openFor("refused later", mode, env.k1, key, people, reviewers...)
		review(onR, domain.CommentStatusAccepted)
		env.openFor("approved again", mode, env.k1, key, people, append(reviewers, "wu")...)
		env.must(comments.CommentDelete(env.ctx, env.k1.ID, []string{onR, onD}))
		env.openFor("deleted", mode, env.k1, key, people, reviewers...)
		env.openFor("deleted, on an open document", mode, env.k1, keyD, people, reviewers...)
	}

	// opening files is not a visit of a document
	pic := env.file(env.k0)
	env.draft(env.k0, "D0", pic)
	env.publish(env.k0, "D0")
	for _, mode := range fileModes {
		env.mode(env.k0, mode)
		env.openFor("picture of an open document", mode, env.k0, pic, []string{""}, "")
	}
	if got := env.pageViews(doc); got != views {
		t.Errorf("%d page views after opening pictures, had %d", got, views)
	}
	var visits int64
	env.must(env.db.Model(&domain.StatPage{}).Where("kb_id IN ?", []string{env.k0.ID, env.k1.ID}).Count(&visits).Error)
	if visits != 0 {
		t.Errorf("%d visits recorded", visits)
	}
}

// Feedback on a document is text: a file named in it, as a link, a picture
// or HTML, is stored as typed, refuses nothing and opens nothing.
func TestIntegrationFileAccessFeedbackText(t *testing.T) {
	env := newFileEnv(t)
	on := true
	env.setWeb(env.k1.ID, func(s *domain.AppSettings) { s.DocumentFeedBackIsEnabled = &on })
	feedback := feedbackEnv{env.accessEnv}
	key := env.file(env.k1)
	env.draft(env.k1, "R", key)
	env.publish(env.k1, "R")
	data := env.openConsole(consoleData)
	people := []string{"jia", "yi", "", data}
	path := "/static-file/" + key
	text := fmt.Sprintf("截图 %s ![图](%s) <img src=%q>", path, path, path)
	for i, mode := range fileModes {
		env.mode(env.k1, mode)
		env.openFor("before the feedback", mode, env.k1, key, people, "jia")
		if r := decode(t, feedback.send(env.k1.ID, "yi", env.node["D"], text, path, solveCaptcha(t, env.cap)).Body.String()); !r.Success {
			t.Fatalf("%s: feedback refused: %+v", mode, r)
		}
		rows := feedback.stored()
		if len(rows) != i+1 || rows[i].Content != text || rows[i].CorrectionSuggestion != path {
			t.Fatalf("%s: stored %+v", mode, rows)
		}
		time.Sleep(3 * time.Second) // refusals are reused for 2 seconds
		env.openFor("named in feedback", mode, env.k1, key, people, "jia")
	}
	var refs int64
	env.must(env.db.Model(&domain.FileRef{}).Where("key_hash = ? AND node_id = ?", domain.FileKeyHash(key), env.node["D"]).Count(&refs).Error)
	if refs != 0 {
		t.Errorf("feedback registered %d links", refs)
	}
}

// The pictures of a document granted to a WeCom department open for its
// members and nobody else, and follow the synchronization: who moves away,
// or whose department is gone, loses them. The question-answering API, whose
// identity is nobody's colleague, does not answer from the document.
func TestIntegrationFileAccessDeptSync(t *testing.T) {
	env := newFileEnv(t)
	kb := env.k1.ID
	key, open := env.file(env.k1), env.file(env.k1)
	env.draft(env.k1, "C", key)
	env.draft(env.k1, "D", open)
	env.publish(env.k1, "C", "D")
	bot := env.enableBot(env.k1)

	env.corp.Update(func(c *wecomtest.Corp) {
		c.Departments[20] = wecomtest.Department{Name: "研发", Parent: 1}
		c.Departments[21] = wecomtest.Department{Name: "后端", Parent: 20}
		c.Departments[30] = wecomtest.Department{Name: "市场", Parent: 1}
		c.Departments[31] = wecomtest.Department{Name: "销售", Parent: 1}
		c.Members["sub"] = &wecomtest.Member{Name: "后端甲", Status: 1, Departments: []int64{21}}
		c.Members["direct"] = &wecomtest.Member{Name: "研发乙", Status: 1, Departments: []int64{20}}
		for i := range 6 {
			c.Members[fmt.Sprintf("m%d", i)] = &wecomtest.Member{Name: "市场", Status: 1, Departments: []int64{30}}
		}
	})
	env.must(env.db.Model(&domain.KnowledgeBase{}).Where("id = ?", kb).
		Update("access_settings", domain.AccessSettings{SourceType: consts.SourceTypeWeCom, EnterpriseAuth: domain.EnterpriseAuth{Enabled: true}}).Error)
	repo := pgrepo.NewWecomDeptSyncRepo(env.db, env.logger)
	sync := usecase.NewWecomDeptSyncTester(repo, env.rdb, env.wecom, env.nodeUC, env.logger)
	t.Cleanup(func() {
		env.db.Where("kb_id = ?", kb).Delete(&domain.WecomDeptSync{})
		env.db.Where("kb_id = ?", kb).Delete(&domain.WecomDeptGroup{})
	})
	_, _, err := repo.SetEnabled(env.ctx, kb, true, "")
	env.must(err)
	round := func(change func(c *wecomtest.Corp)) {
		t.Helper()
		env.corp.Update(change)
		sync.Hourly()
		s, err := sync.Status(env.ctx, kb)
		env.must(err)
		if s.Status != domain.WecomDeptSyncStatusSuccess {
			t.Fatalf("synchronization: %+v", s)
		}
	}
	round(func(*wecomtest.Corp) {})
	var dept domain.AuthGroup
	env.must(env.db.Where("kb_id = ? AND sync_id = '20'", kb).First(&dept).Error)
	doc := env.node["C"]
	env.must(env.db.Model(&domain.Node{}).Where("id = ?", doc).Update("permissions", perms(pPartial, pPartial, pPartial)).Error)
	for _, perm := range domain.NodePermNames {
		env.must(env.db.Create(&domain.NodeAuthGroup{NodeID: doc, AuthGroupID: int(dept.ID), Perm: perm}).Error)
	}
	people := []string{"sub", "direct", "m0", ""}
	for _, p := range people[:3] {
		var a domain.Auth
		env.must(env.db.Where("kb_id = ? AND union_id = ? AND source_type = 'wecom'", kb, p).First(&a).Error)
		env.loginWecom(p, kb, a.ID, p)
	}
	for _, mode := range fileModes {
		env.mode(env.k1, mode)
		env.openFor("granted to the department", mode, env.k1, key, people, "sub", "direct")
		env.openFor("open document", mode, env.k1, open, people, "sub", "direct", "m0")

		if rec := env.complete(kb, bot, askHi); rec.Code != http.StatusOK {
			t.Fatalf("question-answering API: %d %s", rec.Code, rec.Body)
		}
		env.assertHas("question-answering API", env.llm.last(), mk(env.tag, "D", "content"))
		env.assertNone("question-answering API", env.llm.last(), "C")

		round(func(c *wecomtest.Corp) { c.Members["direct"].Departments = []int64{30} })
		env.openFor("moved to another department", mode, env.k1, key, people, "sub")
		round(func(c *wecomtest.Corp) {
			delete(c.Departments, 20)
			c.Departments[21] = wecomtest.Department{Name: "后端", Parent: 1}
		})
		env.openFor("department gone", mode, env.k1, key, people)
		round(func(c *wecomtest.Corp) {
			c.Departments[20] = wecomtest.Department{Name: "研发", Parent: 1}
			c.Departments[21] = wecomtest.Department{Name: "后端", Parent: 20}
			c.Members["direct"].Departments = []int64{20}
		})
		env.openFor("department back", mode, env.k1, key, people, "sub", "direct")
	}
}

// The question-answering API goes through the block words and the custom
// prompt of its knowledge base, with a stream and without.
func TestIntegrationOpenAIQASettings(t *testing.T) {
	env := newAccessEnv(t)
	kb := env.k1.ID
	key, other := env.enableBot(env.k1), env.enableBot(env.k2)
	env.chatH.botLimit = ratelimit.NewBotAPILimiter(env.rdb, ratelimit.BotAPILimits{PerMinute: 1000, Concurrent: 1}, env.logger)
	t.Cleanup(func() { env.db.Where("kb_id = ?", kb).Delete(&domain.Setting{}) })
	env.setting(kb, domain.SettingKeySystemPrompt, `{"content":"接口也用自定义提示词：{{.Question}}｜{{.Documents}}"}`)
	env.must(env.words.SaveBlockWords(env.ctx, kb, []string{"禁用词"}))
	ask := func(kbID, key, question string, stream bool) (code int, answer, body string) {
		t.Helper()
		rec := env.complete(kbID, key, fmt.Sprintf(`{"model":"m","stream":%t,"messages":[{"role":"user","content":"之前的禁用词问题"},{"role":"assistant","content":"之前的回答"},{"role":"user","content":%q}]}`, stream, question))
		env.waitIdle()
		if rec.Code != http.StatusOK {
			return rec.Code, "", rec.Body.String()
		}
		return rec.Code, openAIAnswer(t, stream, rec.Body.String()), rec.Body.String()
	}
	const inPieces, want = "包含禁|用|词的回答", "包含🚫🚫🚫的回答"
	env.llm.answer(strings.Split(inPieces, "|")...)
	for _, stream := range []bool{false, true} {
		calls := env.llm.count()
		if code, _, body := ask(kb, key, "请解释禁用词", stream); code != http.StatusBadRequest || !strings.Contains(body, `"code":"content_filter"`) || env.llm.count() != calls {
			t.Errorf("stream %t, question with a block word: %d %s", stream, code, body)
		}

		// the next request knows nothing of it, nor of the history sent along
		code, answer, body := ask(kb, key, "正常的问题", stream)
		if code != http.StatusOK || answer != want {
			t.Errorf("stream %t: %d %q, want %q: %s", stream, code, answer, want, body)
		}
		prompt := env.llm.last()
		env.assertHas("prompt", prompt, "接口也用自定义提示词：", "正常的问题", mk(env.tag, "D", "content"))
		env.assertNone("prompt", prompt, "R", "C", "BE")
		for what, sent := range map[string]string{"model": prompt, "retrieval": env.rag.lastAsked()} {
			for _, s := range []string{"禁用词", "请解释", "敏感词", "之前的"} {
				if strings.Contains(sent, s) {
					t.Errorf("stream %t: the %s request has %q: %s", stream, what, s, sent)
				}
			}
		}
		var m domain.ConversationMessage
		env.must(env.db.Where("kb_id = ? AND role = ?", kb, "assistant").Order("created_at DESC").First(&m).Error)
		if m.Content != want {
			t.Errorf("stream %t: recorded %q", stream, m.Content)
		}

		// settings of one knowledge base do not reach another
		if code, answer, body := ask(env.k2.ID, other, "请解释禁用词", stream); code != http.StatusOK || answer != strings.ReplaceAll(inPieces, "|", "") {
			t.Errorf("stream %t, other knowledge base: %d %q %s", stream, code, answer, body)
		}
		if strings.Contains(env.llm.last(), "接口也用自定义提示词") {
			t.Error("the prompt of another knowledge base is used")
		}
	}
}

// openAIAnswer puts the answer in a response together.
func openAIAnswer(t *testing.T, stream bool, body string) string {
	t.Helper()
	type choice struct {
		Message, Delta struct{ Content string }
	}
	answer := ""
	add := func(data string) {
		var r struct{ Choices []choice }
		if err := json.Unmarshal([]byte(data), &r); err != nil {
			t.Fatalf("%v: %s", err, data)
		}
		for _, c := range r.Choices {
			answer += c.Message.Content + c.Delta.Content
		}
	}
	if !stream {
		add(body)
		return answer
	}
	for _, e := range strings.Split(strings.TrimSpace(body), "\n\n") {
		if e = strings.TrimPrefix(e, "data: "); e != "[DONE]" {
			add(e)
		}
	}
	return answer
}

// A picture linked in an answer is a link like any other: it opens for
// whoever may read a document that uses it, however the answer was asked
// for. An answer never carries a signed address.
func TestIntegrationFileAccessInAnswers(t *testing.T) {
	env := newFileEnv(t)
	restricted, open := env.file(env.k1), env.file(env.k1)
	env.draft(env.k1, "R", restricted)
	env.draft(env.k1, "D", open)
	env.publish(env.k1, "R", "D")
	bot := env.enableBot(env.k1)
	env.must(env.words.SaveBlockWords(env.ctx, env.k1.ID, []string{"禁用词"}))
	t.Cleanup(func() { env.db.Where("kb_id = ?", env.k1.ID).Delete(&domain.Setting{}) })
	want := fmt.Sprintf("![一](/static-file/%s) 🚫🚫🚫 ![二](/static-file/%s)", restricted, open)
	text := strings.ReplaceAll(want, "🚫🚫🚫", "禁用词")
	cut := strings.Index(text, "用词")
	env.llm.answer(text[:20], text[20:cut], text[cut:])
	people := []string{"jia", "yi", "", "k2u"}
	for _, mode := range fileModes {
		env.mode(env.k1, mode)
		answers := map[string]string{
			"web page": answerOf(env.chat(&domain.ChatRequest{KBID: env.k1.ID, AppType: domain.AppTypeWeb, Message: "q " + uuid.NewString()})),
		}
		for _, stream := range []bool{false, true} {
			rec := env.complete(env.k1.ID, bot, fmt.Sprintf(`{"model":"m","stream":%t,"messages":[{"role":"user","content":"q"}]}`, stream))
			answers[fmt.Sprintf("api, stream %t", stream)] = openAIAnswer(t, stream, rec.Body.String())
			env.waitIdle()
		}
		for name, got := range answers {
			if got != want {
				t.Errorf("%s, %s: %q, want %q", name, mode, got, want)
			}
		}
		env.openFor("restricted picture in an answer", mode, env.k1, restricted, people, "jia")
		env.openFor("picture of an open document in an answer", mode, env.k1, open, people, "jia", "yi")
	}
}
