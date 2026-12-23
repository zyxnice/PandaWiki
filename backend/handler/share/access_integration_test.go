//go:build integration

package share

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"hash/fnv"
	"net/http"
	"net/http/httptest"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/lib/pq"
	"gorm.io/gorm"

	"github.com/chaitin/panda-wiki/domain"
	"github.com/chaitin/panda-wiki/pkg/captcha"
)

// Front-end exits of a knowledge base that requires login, checked for the
// five kinds of visitor: not signed in, signed in without permission (yi),
// signed in with permission (jia, through a parent group), signed in to
// another knowledge base (k2u), and a public knowledge base (K0). Numbers
// refer to the access test list of the access-group design.

type pwResp struct {
	Success bool            `json:"success"`
	Message string          `json:"message"`
	Code    int             `json:"code"`
	Data    json.RawMessage `json:"data"`
}

func decode(t *testing.T, body string) pwResp {
	t.Helper()
	var r pwResp
	if err := json.Unmarshal([]byte(body), &r); err != nil {
		t.Fatalf("decode %q: %v", body, err)
	}
	return r
}

// errText drops the random trace id of an error message.
func errText(r pwResp) string {
	if i := strings.Index(r.Message, " [trace_id"); i >= 0 {
		return r.Message[:i]
	}
	return r.Message
}

// 12, 13: home page info. Not signed in: 200 with the site settings but no
// document title, summary or id. Signed in: only what the visitor may see.
func TestIntegrationAccessWebInfo(t *testing.T) {
	env := newAccessEnv(t)
	k1Docs := []string{"D", "R", "C", "V", "L", "F", "FD", "A"}
	env.login("yi", env.k1.ID, env.auth["yi"])
	env.login("jia", env.k1.ID, env.auth["jia"])
	env.login("k2u", env.k2.ID, env.auth["k2u"])

	// not signed in
	rec := env.do(http.MethodGet, "/share/v1/app/web/info", env.k1.ID, "", "")
	if rec.Code != http.StatusOK || !decode(t, rec.Body.String()).Success {
		t.Fatalf("web/info not signed in: %d %s", rec.Code, rec.Body.String())
	}
	env.assertHas("web/info not signed in", rec.Body.String(), "site-"+env.k1.Name)
	env.assertNone("web/info not signed in", rec.Body.String(), k1Docs...)

	// signed in to another knowledge base: same as not signed in
	rec = env.do(http.MethodGet, "/share/v1/app/web/info", env.k1.ID, "k2u", "")
	env.assertHas("web/info other kb", rec.Body.String(), "site-"+env.k1.Name)
	env.assertNone("web/info other kb", rec.Body.String(), k1Docs...)

	// signed in without permission: D, the title of V, folder F with FD
	rec = env.do(http.MethodGet, "/share/v1/app/web/info", env.k1.ID, "yi", "")
	body := rec.Body.String()
	env.assertHas("web/info yi", body, mk(env.tag, "D", "title"), mk(env.tag, "D", "summary"), mk(env.tag, "V", "title"), mk(env.tag, "F", "title"))
	env.assertNone("web/info yi", body, "R", "C", "L")
	if strings.Contains(body, mk(env.tag, "V", "summary")) {
		t.Errorf("web/info yi: summary of V (not visitable) returned")
	}

	// signed in with permission through the parent group
	rec = env.do(http.MethodGet, "/share/v1/app/web/info", env.k1.ID, "jia", "")
	env.assertHas("web/info jia", rec.Body.String(), mk(env.tag, "R", "title"), mk(env.tag, "R", "summary"), mk(env.tag, "V", "summary"))
	env.assertNone("web/info jia", rec.Body.String(), "C", "L")

	// public knowledge base: open documents only, unchanged otherwise
	rec = env.do(http.MethodGet, "/share/v1/app/web/info", env.k0.ID, "", "")
	env.assertHas("web/info public", rec.Body.String(), mk(env.tag, "D0", "title"), mk(env.tag, "D0", "summary"))
	env.assertNone("web/info public", rec.Body.String(), "P0", "C0")
}

// 14: widget info is public (the widget has no login); it returns only
// documents the widget identity may see, and nothing while the widget is off.
func TestIntegrationAccessWidgetInfo(t *testing.T) {
	env := newAccessEnv(t)
	rec := env.do(http.MethodGet, "/share/v1/app/widget/info", env.k1.ID, "", "")
	env.assertHas("widget/info k1", rec.Body.String(), mk(env.tag, "D", "title"))
	env.assertNone("widget/info k1", rec.Body.String(), "R", "C", "L")

	rec = env.do(http.MethodGet, "/share/v1/app/widget/info", env.k0.ID, "", "")
	env.assertHas("widget/info public", rec.Body.String(), mk(env.tag, "D0", "title"))
	env.assertNone("widget/info public", rec.Body.String(), "P0", "C0")

	// widget switched off: no document at all
	env.must(env.db.Exec("UPDATE apps SET settings = ? WHERE kb_id = ? AND type = ?",
		`{"widget_bot_settings":{"is_open":false,"recommend_node_ids":["`+env.node["D"]+`"]}}`, env.k1.ID, domain.AppTypeWidget).Error)
	rec = env.do(http.MethodGet, "/share/v1/app/widget/info", env.k1.ID, "", "")
	env.assertNone("widget/info off", rec.Body.String(), "D")
}

// 26: sitemap. Login required: no document address. Public: only
// documents that are visible and visitable for everyone.
func TestIntegrationAccessSitemap(t *testing.T) {
	env := newAccessEnv(t)
	rec := env.do(http.MethodGet, "/sitemap.xml", env.k1.ID, "", "")
	if rec.Code != http.StatusOK || strings.Contains(rec.Body.String(), "/node/") {
		t.Errorf("sitemap of a login knowledge base lists documents: %s", rec.Body.String())
	}
	rec = env.do(http.MethodGet, "/sitemap.xml", env.k0.ID, "", "")
	env.assertHas("sitemap public", rec.Body.String(), "/node/"+env.node["D0"])
	env.assertNone("sitemap public", rec.Body.String(), "P0", "C0")
}

// 11, 15, 16: catalog, folder details and navigation.
func TestIntegrationAccessCatalog(t *testing.T) {
	env := newAccessEnv(t)
	env.login("yi", env.k1.ID, env.auth["yi"])
	env.login("jia", env.k1.ID, env.auth["jia"])
	env.login("k2u", env.k2.ID, env.auth["k2u"])

	// 11: not signed in, or signed in to another knowledge base: 401
	for _, who := range []string{"", "k2u"} {
		for _, p := range []string{"/share/v1/node/list", "/share/v1/node/detail?id=" + env.node["D"], "/share/v1/nav/list?kb_id=" + env.k1.ID} {
			if rec := env.do(http.MethodGet, p, env.k1.ID, who, ""); rec.Code != http.StatusUnauthorized {
				t.Errorf("%s as %q: %d, want 401", p, who, rec.Code)
			}
		}
	}

	// catalog: V has a title but no summary for yi, R / C / L are absent
	rec := env.do(http.MethodGet, "/share/v1/node/list", env.k1.ID, "yi", "")
	env.assertHas("node/list yi", rec.Body.String(), mk(env.tag, "D", "title"), mk(env.tag, "V", "title"))
	env.assertNone("node/list yi", rec.Body.String(), "R", "C", "L")
	if strings.Contains(rec.Body.String(), mk(env.tag, "V", "summary")) {
		t.Errorf("node/list yi: summary of V returned")
	}
	rec = env.do(http.MethodGet, "/share/v1/node/list", env.k1.ID, "jia", "")
	env.assertHas("node/list jia", rec.Body.String(), mk(env.tag, "R", "title"), mk(env.tag, "V", "summary"))

	// 16: folder details list children with the same rules
	rec = env.do(http.MethodGet, "/share/v1/node/detail?id="+env.node["F"], env.k1.ID, "yi", "")
	env.assertHas("folder yi", rec.Body.String(), mk(env.tag, "FD", "title"), mk(env.tag, "V", "title"))
	env.assertNone("folder yi", rec.Body.String(), "R")
	if strings.Contains(rec.Body.String(), mk(env.tag, "V", "summary")) {
		t.Errorf("folder yi: summary of V returned")
	}
	rec = env.do(http.MethodGet, "/share/v1/node/detail?id="+env.node["F"], env.k1.ID, "jia", "")
	env.assertHas("folder jia", rec.Body.String(), mk(env.tag, "R", "title"), mk(env.tag, "V", "summary"))

	// 15: the navigation of another knowledge base is never returned
	rec = env.do(http.MethodGet, "/share/v1/nav/list?kb_id="+env.k2.ID, env.k1.ID, "jia", "")
	if strings.Contains(rec.Body.String(), "nav-"+env.k2.Name) {
		t.Errorf("nav/list returned another knowledge base's navigation: %s", rec.Body.String())
	}
	rec = env.do(http.MethodGet, "/share/v1/nav/list?kb_id="+env.k1.ID, env.k1.ID, "jia", "")
	env.assertHas("nav/list own", rec.Body.String(), "nav-"+env.k1.Name)

	// public knowledge base: unchanged
	rec = env.do(http.MethodGet, "/share/v1/node/list", env.k0.ID, "", "")
	env.assertHas("node/list public", rec.Body.String(), mk(env.tag, "D0", "title"), mk(env.tag, "D0", "summary"))
	env.assertNone("node/list public", rec.Body.String(), "P0", "C0")
}

// A hidden document is answered with the same work as one that does not
// exist: above all its body, whose size would show in the time the answer
// takes, is not read.
func TestIntegrationAccessHiddenDetailQueries(t *testing.T) {
	env := newAccessEnv(t)
	env.login("yi", env.k1.ID, env.auth["yi"])
	var queries []string
	env.must(env.db.Callback().Query().After("gorm:query").Register("it:record", func(db *gorm.DB) {
		queries = append(queries, db.Statement.SQL.String())
	}))
	t.Cleanup(func() { _ = env.db.Callback().Query().Remove("it:record") })
	detail := func(kb, who, id string) (string, []string) {
		queries = nil
		rec := env.do(http.MethodGet, "/share/v1/node/detail?id="+id, kb, who, "")
		return fmt.Sprintf("%d %s", rec.Code, rec.Body.String()), queries
	}
	for _, c := range []struct{ kb, who, id string }{
		{env.k0.ID, "", env.node["C0"]}, {env.k0.ID, "", env.node["P0"]},
		{env.k1.ID, "yi", env.node["C"]}, {env.k1.ID, "yi", env.node["R"]},
	} {
		detail(c.kb, c.who, uuid.NewString()) // the knowledge base is cached now
		missing, missingQueries := detail(c.kb, c.who, uuid.NewString())
		hidden, hiddenQueries := detail(c.kb, c.who, c.id)
		if hidden != missing {
			t.Errorf("hidden %s, missing %s", hidden, missing)
		}
		if len(missingQueries) == 0 || !slices.Equal(hiddenQueries, missingQueries) {
			t.Errorf("hidden:\n%s\nmissing:\n%s", strings.Join(hiddenQueries, "\n"), strings.Join(missingQueries, "\n"))
		}
	}
	// one that may be seen but not opened says so, also without its body
	denied, deniedQueries := detail(env.k1.ID, "yi", env.node["V"])
	if !strings.Contains(denied, fmt.Sprint(domain.ErrCodePermissionDenied.Code)) || slices.ContainsFunc(deniedQueries, func(q string) bool { return strings.Contains(q, "node_releases.*") }) {
		t.Errorf("not visitable: %s\n%s", denied, strings.Join(deniedQueries, "\n"))
	}
}

// solveCaptcha gets a valid captcha token the way the browser widget does.
func solveCaptcha(t *testing.T, c *captcha.Captcha) string {
	t.Helper()
	ctx := context.Background()
	ch, err := c.CreateChallenge(ctx)
	if err != nil {
		t.Fatal(err)
	}
	prng := func(seed string, length int) string {
		h := fnv.New32a()
		h.Write([]byte(seed))
		state := h.Sum32()
		var sb strings.Builder
		for sb.Len() < length {
			state ^= state << 13
			state ^= state >> 17
			state ^= state << 5
			fmt.Fprintf(&sb, "%08x", state)
		}
		return sb.String()[:length]
	}
	sols := make([]int64, ch.Challenge.C)
	for i := range sols {
		b := []byte(ch.Token)
		b = strconv.AppendInt(b, int64(i+1), 10)
		target := prng(string(b)+"d", ch.Challenge.D)
		salt := prng(string(b), ch.Challenge.S)
		for n := int64(0); ; n++ {
			sum := sha256.Sum256([]byte(salt + strconv.FormatInt(n, 10)))
			if strings.HasPrefix(hex.EncodeToString(sum[:]), target) {
				sols[i] = n
				break
			}
		}
	}
	tok, err := c.RedeemChallenge(ctx, ch.Token, sols)
	if err != nil {
		t.Fatal(err)
	}
	return tok.Token
}

// 25: comments of a document the visitor may not open can be neither read
// nor written.
func TestIntegrationAccessComments(t *testing.T) {
	env := newAccessEnv(t)
	env.login("yi", env.k1.ID, env.auth["yi"])
	env.login("jia", env.k1.ID, env.auth["jia"])
	env.must(env.db.Create(&domain.Comment{ID: uuid.NewString(), NodeID: env.node["R"], KbID: env.k1.ID, Content: "R-comment-" + env.tag, Status: 1, PicUrls: pq.StringArray{}}).Error)
	cap := env.cap
	post := func(who, label string) pwResp {
		body := fmt.Sprintf(`{"node_id":%q,"content":"hello","pic_urls":["/static-file/it.png"],"captcha_token":%q}`, env.node[label], solveCaptcha(t, cap))
		return decode(t, env.do(http.MethodPost, "/share/v1/comment", env.k1.ID, who, body).Body.String())
	}

	rec := env.do(http.MethodGet, "/share/v1/comment/list?id="+env.node["R"], env.k1.ID, "yi", "")
	if strings.Contains(rec.Body.String(), "R-comment-"+env.tag) || decode(t, rec.Body.String()).Success {
		t.Errorf("yi read comments of R: %s", rec.Body.String())
	}
	if r := post("yi", "R"); r.Success {
		t.Errorf("yi commented on R")
	}
	rec = env.do(http.MethodGet, "/share/v1/comment/list?id="+env.node["R"], env.k1.ID, "jia", "")
	env.assertHas("comments jia", rec.Body.String(), "R-comment-"+env.tag)
	if r := post("jia", "R"); !r.Success {
		t.Errorf("jia could not comment on R: %+v", r)
	}
	if r := post("yi", "D"); !r.Success {
		t.Errorf("yi could not comment on D: %+v", r)
	}
	// a document of another knowledge base
	if r := post("jia", "K2D"); r.Success {
		t.Errorf("comment on another knowledge base's document accepted")
	}
}

// 17, 18, 19: web questions. The answer may use what the asker may ask
// about; citations, the prompt's titles and links and citation paths only
// show what the asker may open and see.
func TestIntegrationAccessWebChat(t *testing.T) {
	env := newAccessEnv(t)
	ask := func(kb *domain.KnowledgeBase, authID uint) ([]domain.SSEEvent, string) {
		req := &domain.ChatRequest{KBID: kb.ID, AppType: domain.AppTypeWeb, Message: "question " + uuid.NewString(), RemoteIP: "203.0.113.7"}
		req.Info.UserInfo.AuthUserID = authID
		events := env.chat(req)
		if eventOf(events, "done") == "" && !hasType(events, "done") {
			t.Fatalf("chat did not finish: %s", eventsJSON(events))
		}
		return events, env.llm.last()
	}

	// yi: D and A (answerable) are used, R / C / V are not; A's title,
	// link and id stay out of the prompt and the citations
	events, prompt := ask(env.k1, env.auth["yi"])
	env.assertHas("prompt yi", prompt, mk(env.tag, "D", "content"), mk(env.tag, "A", "content"), mk(env.tag, "D", "title"))
	env.assertNone("prompt yi", prompt, "R", "C", "V")
	for _, m := range []string{mk(env.tag, "A", "title"), env.node["A"]} {
		if strings.Contains(prompt, m) {
			t.Errorf("prompt yi contains %q of A (not visitable)", m)
		}
	}
	cites := chunkResults(events)
	env.assertNone("citations yi", cites, "R", "C", "V", "A")
	env.assertHas("citations yi", cites, mk(env.tag, "D", "title"), mk(env.tag, "HD", "title"))
	// 19: the hidden folder H never appears in a citation path
	if strings.Contains(cites, mk(env.tag, "H", "title")) {
		t.Errorf("citation path shows hidden folder H: %s", cites)
	}

	// jia: R is used and cited
	events, prompt = ask(env.k1, env.auth["jia"])
	env.assertHas("prompt jia", prompt, mk(env.tag, "R", "content"), mk(env.tag, "R", "title"))
	env.assertHas("citations jia", chunkResults(events), mk(env.tag, "R", "title"), mk(env.tag, "A", "title"))

	// an identity of another knowledge base counts as anonymous
	events, prompt = ask(env.k1, env.auth["k2u"])
	env.assertNone("prompt k2u", prompt, "R", "V")
	env.assertNone("citations k2u", chunkResults(events), "R", "V", "A")

	// public knowledge base: unchanged
	events, prompt = ask(env.k0, 0)
	env.assertHas("prompt public", prompt, mk(env.tag, "D0", "content"), mk(env.tag, "D0", "title"))
	env.assertHas("citations public", chunkResults(events), mk(env.tag, "D0", "title"))
	env.assertNone("public", prompt+chunkResults(events), "P0", "C0")

	// 11: the web question endpoint itself requires the login
	rec := env.do(http.MethodPost, "/share/v1/chat/message", env.k1.ID, "", `{"message":"q","app_type":1}`)
	if rec.Code != http.StatusUnauthorized {
		t.Errorf("chat/message not signed in: %d", rec.Code)
	}
}

func hasType(events []domain.SSEEvent, typ string) bool {
	for _, ev := range events {
		if ev.Type == typ {
			return true
		}
	}
	return false
}

func chunkResults(events []domain.SSEEvent) string {
	var parts []string
	for _, ev := range events {
		if ev.Type == "chunk_result" && ev.ChunkResult != nil {
			b, _ := json.Marshal(ev.ChunkResult)
			parts = append(parts, string(b))
		}
	}
	return strings.Join(parts, "\n")
}

// 20, 21, 22, 23: follow-up questions and conversation history are checked
// against the asker's current permissions; a conversation can only be
// continued in its own knowledge base and app, and an enterprise user's
// conversation is only readable by that user.
func TestIntegrationAccessConversation(t *testing.T) {
	env := newAccessEnv(t)
	env.login("jia", env.k1.ID, env.auth["jia"])
	env.login("yi", env.k1.ID, env.auth["yi"])
	env.login("k2u", env.k2.ID, env.auth["k2u"])

	req := &domain.ChatRequest{KBID: env.k1.ID, AppType: domain.AppTypeWeb, Message: "first", RemoteIP: "203.0.113.7"}
	req.Info.UserInfo.AuthUserID = env.auth["jia"]
	events := env.chat(req)
	convID, nonce := eventOf(events, "conversation_id"), eventOf(events, "nonce")
	firstAnswer := fmt.Sprintf("answer-%d", env.llm.count())
	if convID == "" || !strings.Contains(env.llm.last(), mk(env.tag, "R", "content")) {
		t.Fatalf("first question: %s", eventsJSON(events))
	}

	detail := func(who, id string) string {
		return env.do(http.MethodGet, "/share/v1/conversation/detail?id="+id, env.k1.ID, who, "").Body.String()
	}
	if d := detail("jia", convID); !strings.Contains(d, firstAnswer) {
		t.Fatalf("jia's own history lacks the answer: %s", d)
	}

	// 22: another user of the same knowledge base gets what a missing
	// conversation gives
	other, missing := decode(t, detail("yi", convID)), decode(t, detail("yi", uuid.NewString()))
	if other.Success || errText(other) != errText(missing) || strings.Contains(string(other.Data), firstAnswer) {
		t.Errorf("yi reading jia's conversation: %+v, missing gives %+v", other, missing)
	}
	// ... and cannot continue it
	cont := &domain.ChatRequest{KBID: env.k1.ID, AppType: domain.AppTypeWeb, Message: "follow", ConversationID: convID, Nonce: nonce, RemoteIP: "203.0.113.7"}
	cont.Info.UserInfo.AuthUserID = env.auth["yi"]
	before := env.llm.count()
	if ev := env.chat(cont); !hasType(ev, "error") || env.llm.count() != before {
		t.Errorf("yi continued jia's conversation: %s", eventsJSON(ev))
	}
	// 23: a user of another knowledge base with the id and nonce
	cont = &domain.ChatRequest{KBID: env.k2.ID, AppType: domain.AppTypeWeb, Message: "follow", ConversationID: convID, Nonce: nonce, RemoteIP: "203.0.113.7"}
	cont.Info.UserInfo.AuthUserID = env.auth["k2u"]
	if ev := env.chat(cont); !hasType(ev, "error") || env.llm.count() != before {
		t.Errorf("k2 user continued a k1 conversation: %s", eventsJSON(ev))
	}
	if d := env.do(http.MethodGet, "/share/v1/conversation/detail?id="+convID, env.k2.ID, "k2u", "").Body.String(); strings.Contains(d, firstAnswer) {
		t.Errorf("k2 user read a k1 conversation: %s", d)
	}

	// 20, 21: jia leaves the group; the old answer is no longer sent to the
	// model nor shown
	env.must(env.db.Exec("UPDATE auth_groups SET auth_ids = ? WHERE id = ?", "{}", env.group["be"]).Error)
	cont = &domain.ChatRequest{KBID: env.k1.ID, AppType: domain.AppTypeWeb, Message: "follow", ConversationID: convID, Nonce: nonce, RemoteIP: "203.0.113.7"}
	cont.Info.UserInfo.AuthUserID = env.auth["jia"]
	if ev := env.chat(cont); !hasType(ev, "done") {
		t.Fatalf("jia's follow-up failed: %s", eventsJSON(ev))
	}
	if p := env.llm.last(); strings.Contains(p, firstAnswer) || strings.Contains(p, mk(env.tag, "R", "content")) {
		t.Errorf("follow-up prompt still has the old answer / R:\n%s", p)
	}
	d := detail("jia", convID)
	if strings.Contains(d, firstAnswer) || !strings.Contains(d, domain.UnavailableAnswerContent) {
		t.Errorf("history after losing access: %s", d)
	}

	// an anonymous conversation of a public knowledge base can still be
	// opened by its link and continued
	pub := env.chat(&domain.ChatRequest{KBID: env.k0.ID, AppType: domain.AppTypeWeb, Message: "q", RemoteIP: "203.0.113.7"})
	pubID, pubNonce := eventOf(pub, "conversation_id"), eventOf(pub, "nonce")
	pubAnswer := fmt.Sprintf("answer-%d", env.llm.count())
	if d := env.do(http.MethodGet, "/share/v1/conversation/detail?id="+pubID, env.k0.ID, "", "").Body.String(); !strings.Contains(d, pubAnswer) {
		t.Errorf("public conversation history: %s", d)
	}
	ev := env.chat(&domain.ChatRequest{KBID: env.k0.ID, AppType: domain.AppTypeWeb, Message: "q2", ConversationID: pubID, Nonce: pubNonce, RemoteIP: "203.0.113.7"})
	if !hasType(ev, "done") || !strings.Contains(env.llm.last(), pubAnswer) {
		t.Errorf("public follow-up: %s\n%s", eventsJSON(ev), env.llm.last())
	}
}

// Answers saved before sources were recorded: hidden and not reused once
// the knowledge base has restricted documents; kept in a fully open one.
func TestIntegrationAccessLegacyAnswers(t *testing.T) {
	env := newAccessEnv(t)
	env.login("jia", env.k1.ID, env.auth["jia"])
	var nonce string
	legacy := func(kb *domain.KnowledgeBase, appType domain.AppType, owner uint) (string, string) {
		app, err := env.appUC.GetAppDetailByKBIDAndAppType(env.ctx, kb.ID, appType)
		env.must(err)
		nonce = uuid.NewString()
		conv := &domain.Conversation{ID: uuid.NewString(), Nonce: nonce, KBID: kb.ID, AppID: app.ID, Subject: "old"}
		conv.Info.UserInfo.AuthUserID = owner
		env.must(env.db.Create(conv).Error)
		ans := "legacy-answer-" + uuid.NewString()
		env.must(env.db.Create(&domain.ConversationMessage{ID: uuid.NewString(), ConversationID: conv.ID, KBID: kb.ID, AppID: app.ID, Role: "user", Content: "old q", ImagePaths: pq.StringArray{}}).Error)
		env.must(env.db.Create(&domain.ConversationMessage{ID: uuid.NewString(), ConversationID: conv.ID, KBID: kb.ID, AppID: app.ID, Role: "assistant", Content: ans, ImagePaths: pq.StringArray{}}).Error)
		return conv.ID, ans
	}
	id, ans := legacy(env.k1, domain.AppTypeWeb, env.auth["jia"])
	d := env.do(http.MethodGet, "/share/v1/conversation/detail?id="+id, env.k1.ID, "jia", "").Body.String()
	if strings.Contains(d, ans) || !strings.Contains(d, domain.UnavailableAnswerContent) {
		t.Errorf("legacy answer in a restricted knowledge base: %s", d)
	}
	// a knowledge base whose documents are all open keeps old answers
	env.must(env.db.Exec("UPDATE nodes SET permissions = ? WHERE kb_id = ?", `{"visible":"open","visitable":"open","answerable":"open"}`, env.k0.ID).Error)
	id, ans = legacy(env.k0, domain.AppTypeWeb, 0)
	if d := env.do(http.MethodGet, "/share/v1/conversation/detail?id="+id, env.k0.ID, "", "").Body.String(); !strings.Contains(d, ans) {
		t.Errorf("legacy answer in an open knowledge base hidden: %s", d)
	}
	// an answer built on it (it is given to the model as history) is of
	// unknown origin too, whatever was retrieved for it: once the knowledge
	// base has a restricted document again, both are hidden
	env.rag.retrieveOnly(env.node["D0"])
	ev := env.chat(&domain.ChatRequest{KBID: env.k0.ID, AppType: domain.AppTypeWeb, Message: "follow", ConversationID: id, Nonce: nonce, RemoteIP: "203.0.113.7"})
	if !hasType(ev, "done") || !strings.Contains(env.llm.last(), ans) {
		t.Fatalf("follow-up on the legacy answer: %s\n%s", eventsJSON(ev), env.llm.last())
	}
	next := fmt.Sprintf("answer-%d", env.llm.count())
	env.must(env.db.Exec("UPDATE nodes SET permissions = ? WHERE id = ?", `{"visible":"partial","visitable":"partial","answerable":"partial"}`, env.node["P0"]).Error)
	d = env.do(http.MethodGet, "/share/v1/conversation/detail?id="+id, env.k0.ID, "", "").Body.String()
	if strings.Contains(d, ans) || strings.Contains(d, next) {
		t.Errorf("answers of unknown origin shown in a restricted knowledge base: %s", d)
	}
}

// 24: the answer page of WeChat links only serves conversations of the
// WeChat channels of its own knowledge base.
func TestIntegrationAccessWechatAnswer(t *testing.T) {
	env := newAccessEnv(t)
	web := env.chat(&domain.ChatRequest{KBID: env.k1.ID, AppType: domain.AppTypeWeb, Message: "web q", RemoteIP: "203.0.113.7"})
	webID := eventOf(web, "conversation_id")
	webAnswer := fmt.Sprintf("answer-%d", env.llm.count())
	rec := env.do(http.MethodGet, "/share/v1/app/wechat/service/answer?id="+webID, env.k1.ID, "", "")
	if strings.Contains(rec.Body.String(), webAnswer) || strings.Contains(rec.Body.String(), "web q") {
		t.Errorf("wechat answer page served a web conversation: %s", rec.Body.String())
	}

	wxID := uuid.NewString()
	wx := env.chat(&domain.ChatRequest{KBID: env.k1.ID, AppType: domain.AppTypeWechatServiceBot, Message: "wx q", ConversationID: wxID})
	if !hasType(wx, "done") {
		t.Fatalf("wechat question failed: %s", eventsJSON(wx))
	}
	wxAnswer := fmt.Sprintf("answer-%d", env.llm.count())
	rec = env.do(http.MethodGet, "/share/v1/app/wechat/service/answer?id="+wxID, env.k1.ID, "", "")
	env.assertHas("wechat answer own", sseBody(rec), "wx q", wxAnswer)
	rec = env.do(http.MethodGet, "/share/v1/app/wechat/service/answer?id="+wxID, env.k2.ID, "", "")
	if strings.Contains(rec.Body.String(), wxAnswer) {
		t.Errorf("wechat answer served through another knowledge base: %s", rec.Body.String())
	}
}

// 27, 28, 29: widgets and bots act as their own knowledge base's identity:
// open documents only, unless an administrator added that identity to a
// group; an identity of another knowledge base is never used.
func TestIntegrationAccessBotIdentity(t *testing.T) {
	env := newAccessEnv(t)
	bots := []domain.AppType{domain.AppTypeWidget, domain.AppTypeDingTalkBot, domain.AppTypeFeishuBot, domain.AppTypeLarkBot,
		domain.AppTypeDisCordBot, domain.AppTypeWechatBot, domain.AppTypeWechatServiceBot, domain.AppTypeWecomAIBot,
		domain.AppTypeWechatOfficialAccount, domain.AppTypeOpenAIAPI}
	for _, at := range bots {
		t.Run(fmt.Sprint(at), func(t *testing.T) {
			src := at.ToSourceType()
			// K2's identity of this bot type exists first and is in a K2 group
			now := time.Now()
			k2bot := &domain.Auth{KBID: env.k2.ID, UnionID: "k2bot-" + uuid.NewString(), SourceType: src, LastLoginTime: now, CreatedAt: now, UpdatedAt: now, UserInfo: domain.AuthUserInfo{Username: "k2bot"}}
			k1bot := &domain.Auth{KBID: env.k1.ID, UnionID: "k1bot-" + uuid.NewString(), SourceType: src, LastLoginTime: now, CreatedAt: now, UpdatedAt: now, UserInfo: domain.AuthUserInfo{Username: "k1bot"}}
			if at == domain.AppTypeWidget {
				k1bot.ID = env.auth["k1widget"]
				k2bot.ID = env.auth["k2widget"]
			} else {
				env.must(env.db.Create(k2bot).Error)
				env.must(env.db.Create(k1bot).Error)
			}
			ask := func(passed uint) string {
				req := &domain.ChatRequest{KBID: env.k1.ID, AppType: at, Message: "q " + uuid.NewString()}
				switch at {
				case domain.AppTypeWechatBot, domain.AppTypeWechatServiceBot, domain.AppTypeWecomAIBot:
					req.ConversationID = uuid.NewString() // these channels bring their own id
				}
				// what the bot entry points used to pass: the identity found
				// by source type alone (here: K2's)
				req.Info.UserInfo.AuthUserID = passed
				ev := env.chat(req)
				if !hasType(ev, "done") {
					t.Fatalf("bot question failed: %s", eventsJSON(ev))
				}
				return env.llm.last()
			}
			// 27/28: not in a group: open documents only, whatever identity
			// the caller passed
			for _, passed := range []uint{0, k2bot.ID} {
				p := ask(passed)
				env.assertHas("bot open", p, mk(env.tag, "D", "content"))
				env.assertNone("bot open", p, "R", "V")
			}
			// 29: K1's identity added to dev: R can be used; removed: not
			env.must(env.db.Exec("UPDATE auth_groups SET auth_ids = ? WHERE id = ?", fmt.Sprintf("{%d}", k1bot.ID), env.group["dev"]).Error)
			env.assertHas("bot in group", ask(k2bot.ID), mk(env.tag, "R", "content"))
			env.must(env.db.Exec("UPDATE auth_groups SET auth_ids = ? WHERE id = ?", "{}", env.group["dev"]).Error)
			env.assertNone("bot removed", ask(k2bot.ID), "R")
		})
	}
}

// 30: the OpenAI-compatible endpoint takes only its own knowledge base's key.
func TestIntegrationAccessOpenAIKey(t *testing.T) {
	env := newAccessEnv(t)
	for _, kb := range []*domain.KnowledgeBase{env.k1, env.k2} {
		env.must(env.db.Exec("DELETE FROM apps WHERE kb_id = ? AND type = ?", kb.ID, domain.AppTypeOpenAIAPI).Error)
		env.must(env.db.Create(&domain.App{ID: uuid.NewString(), KBID: kb.ID, Name: "api", Type: domain.AppTypeOpenAIAPI,
			Settings: domain.AppSettings{OpenAIAPIBotSettings: domain.OpenAIAPIBotSettings{IsEnabled: true, SecretKey: "key-" + kb.ID}}}).Error)
	}
	call := func(key string) (int, string) {
		req := `{"model":"m","messages":[{"role":"user","content":"hi"}]}`
		rec := env.doWithHeader(http.MethodPost, "/share/v1/chat/completions", env.k1.ID, req, "Authorization", "Bearer "+key)
		return rec.Code, rec.Body.String()
	}
	for _, key := range []string{"key-" + env.k2.ID, "wrong", ""} {
		if code, body := call(key); code == http.StatusOK || strings.Contains(body, "answer-") {
			t.Errorf("key %q accepted: %d %s", key, code, body)
		}
	}
	if code, body := call("key-" + env.k1.ID); code != http.StatusOK || !strings.Contains(body, "answer-") {
		t.Errorf("own key refused: %d %s", code, body)
	}
	// no key configured: an empty key is refused too
	env.must(env.db.Exec("DELETE FROM apps WHERE kb_id = ? AND type = ?", env.k2.ID, domain.AppTypeOpenAIAPI).Error)
	env.must(env.db.Create(&domain.App{ID: uuid.NewString(), KBID: env.k2.ID, Name: "api", Type: domain.AppTypeOpenAIAPI,
		Settings: domain.AppSettings{OpenAIAPIBotSettings: domain.OpenAIAPIBotSettings{IsEnabled: true}}}).Error)
	req := `{"model":"m","messages":[{"role":"user","content":"hi"}]}`
	rec := env.doWithHeader(http.MethodPost, "/share/v1/chat/completions", env.k2.ID, req, "Authorization", "Bearer ")
	if rec.Code == http.StatusOK || strings.Contains(rec.Body.String(), "answer-") {
		t.Errorf("empty key accepted without a configured key: %d %s", rec.Code, rec.Body.String())
	}
}

func (env *accessEnv) doWithHeader(method, target, kbID, body, key, value string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, target, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-KB-ID", kbID)
	req.Header.Set(key, value)
	req.RemoteAddr = "203.0.113.8:1000"
	rec := httptest.NewRecorder()
	env.e.ServeHTTP(rec, req)
	return rec
}

// 17, 19 for document search: only documents the asker may open are
// listed, hidden folders stay out of the paths, and identities of another
// knowledge base count as anonymous. The widget search uses the knowledge
// base's widget identity, like widget questions.
func TestIntegrationAccessSearch(t *testing.T) {
	env := newAccessEnv(t)
	search := func(kb *domain.KnowledgeBase, authID uint) string {
		resp, err := env.chatUC.Search(env.ctx, &domain.ChatSearchReq{KBID: kb.ID, Message: "question", AuthUserID: authID})
		env.must(err)
		b, _ := json.Marshal(resp)
		return string(b)
	}

	got := search(env.k1, env.auth["yi"])
	env.assertHas("search yi", got, mk(env.tag, "D", "title"), mk(env.tag, "HD", "title"))
	// L (hidden from the catalog but open by link) is listed like before:
	// search results follow "visitable"
	env.assertNone("search yi", got, "R", "C", "V", "A")
	if strings.Contains(got, mk(env.tag, "H", "title")) {
		t.Errorf("search path shows hidden folder H: %s", got)
	}

	got = search(env.k1, env.auth["jia"])
	env.assertHas("search jia", got, mk(env.tag, "R", "title"), mk(env.tag, "A", "title"))

	got = search(env.k1, env.auth["k2u"])
	env.assertNone("search k2u", got, "R", "V", "A")

	got = search(env.k0, 0)
	env.assertHas("search public", got, mk(env.tag, "D0", "title"))
	env.assertNone("search public", got, "P0", "C0")

	rec := env.do(http.MethodPost, "/share/v1/chat/widget/search", env.k1.ID, "", `{"message":"question"}`)
	env.assertHas("widget search", rec.Body.String(), mk(env.tag, "D", "title"))
	env.assertNone("widget search", rec.Body.String(), "R", "C", "V", "A")
	// the widget identity of K1 in a group finds that group's documents
	env.must(env.db.Exec("UPDATE auth_groups SET auth_ids = ? WHERE id = ?", fmt.Sprintf("{%d}", env.auth["k1widget"]), env.group["dev"]).Error)
	rec = env.do(http.MethodPost, "/share/v1/chat/widget/search", env.k1.ID, "", `{"message":"question"}`)
	env.assertHas("widget search as a group member", rec.Body.String(), mk(env.tag, "R", "title"))

	// 11: the web search endpoint itself requires the login
	rec = env.do(http.MethodPost, "/share/v1/chat/search", env.k1.ID, "", `{"message":"q"}`)
	if rec.Code != http.StatusUnauthorized {
		t.Errorf("chat/search not signed in: %d", rec.Code)
	}
}

// An answer inherits the sources of the earlier answers given to the model
// (history and question rewriting), and an answer that was given a
// document's title and link is only shown while the reader may still open
// that document.
func TestIntegrationAccessAnswerSources(t *testing.T) {
	env := newAccessEnv(t)
	env.login("jia", env.k1.ID, env.auth["jia"])
	env.login("yi", env.k1.ID, env.auth["yi"])
	ask := func(who, convID, nonce, msg string) (string, string, string) {
		t.Helper()
		req := &domain.ChatRequest{KBID: env.k1.ID, AppType: domain.AppTypeWeb, Message: msg, ConversationID: convID, Nonce: nonce, RemoteIP: "203.0.113.7"}
		req.Info.UserInfo.AuthUserID = env.auth[who]
		ev := env.chat(req)
		if !hasType(ev, "done") {
			t.Fatalf("%s asking %q: %s", who, msg, eventsJSON(ev))
		}
		if convID == "" {
			convID, nonce = eventOf(ev, "conversation_id"), eventOf(ev, "nonce")
		}
		return convID, nonce, fmt.Sprintf("answer-%d", env.llm.count())
	}
	detail := func(who, id string) string {
		return env.do(http.MethodGet, "/share/v1/conversation/detail?id="+id, env.k1.ID, who, "").Body.String()
	}

	// A is answerable for everyone and openable by dev only: jia's answer
	// was given A's title and link, yi's only its content
	env.rag.retrieveOnly(env.node["A"])
	jc, _, ja := ask("jia", "", "", "about A")
	if !strings.Contains(env.llm.last(), mk(env.tag, "A", "title")) {
		t.Fatalf("jia's prompt lacks A's title:\n%s", env.llm.last())
	}
	yc, _, ya := ask("yi", "", "", "about A")
	if strings.Contains(env.llm.last(), mk(env.tag, "A", "title")) {
		t.Fatalf("yi's prompt has A's title:\n%s", env.llm.last())
	}
	// nobody may open A any more; everyone may still ask about it
	env.must(env.db.Exec("UPDATE nodes SET permissions = ? WHERE id = ?", `{"visible":"open","visitable":"closed","answerable":"open"}`, env.node["A"]).Error)
	if d := detail("jia", jc); strings.Contains(d, ja) || !strings.Contains(d, domain.UnavailableAnswerContent) {
		t.Errorf("answer given A's title still shown after A was closed: %s", d)
	}
	if d := detail("yi", yc); !strings.Contains(d, ya) {
		t.Errorf("answer that only used A's content hidden: %s", d)
	}

	// jia asks about R, then asks to repeat it while only D is retrieved:
	// the second answer is built on the first and inherits R
	env.rag.retrieveOnly()
	c, n, a1 := ask("jia", "", "", "first")
	if !strings.Contains(env.llm.last(), mk(env.tag, "R", "content")) {
		t.Fatalf("first prompt lacks R:\n%s", env.llm.last())
	}
	env.rag.retrieveOnly(env.node["D"])
	_, _, a2 := ask("jia", c, n, "repeat the answer above")
	if p := env.llm.last(); !strings.Contains(p, a1) || strings.Contains(p, mk(env.tag, "R", "content")) {
		t.Fatalf("follow-up prompt should have the first answer and no R:\n%s", p)
	}
	// jia leaves the group: neither answer is shown or reused
	env.must(env.db.Exec("UPDATE auth_groups SET auth_ids = ? WHERE id = ?", "{}", env.group["be"]).Error)
	if d := detail("jia", c); strings.Contains(d, a1) || strings.Contains(d, a2) {
		t.Errorf("answers built on R shown after jia lost R: %s", d)
	}
	ask("jia", c, n, "again")
	if p := env.llm.last(); strings.Contains(p, a1) || strings.Contains(p, a2) {
		t.Errorf("answers built on R reused after jia lost R:\n%s", p)
	}
}

// Empty or unknown permission values count as closed in the catalog, the
// document page and questions.
func TestIntegrationAccessUnknownPermissions(t *testing.T) {
	env := newAccessEnv(t)
	env.login("jia", env.k1.ID, env.auth["jia"])
	env.must(env.db.Exec("UPDATE nodes SET permissions = ? WHERE id = ?", `{"visible":"open","visitable":"inherit","answerable":""}`, env.node["D"]).Error)
	env.must(env.db.Exec("UPDATE nodes SET permissions = ? WHERE id = ?", `{"visible":"","visitable":"open","answerable":"open"}`, env.node["FD"]).Error)

	list := env.do(http.MethodGet, "/share/v1/node/list", env.k1.ID, "jia", "").Body.String()
	env.assertHas("list", list, mk(env.tag, "D", "title"), mk(env.tag, "HD", "summary"))
	for _, m := range []string{mk(env.tag, "D", "summary"), mk(env.tag, "FD", "title")} {
		if strings.Contains(list, m) {
			t.Errorf("list shows %q:\n%s", m, list)
		}
	}

	r := decode(t, env.do(http.MethodGet, "/share/v1/node/detail?id="+env.node["D"], env.k1.ID, "jia", "").Body.String())
	if r.Success || r.Code != domain.ErrCodePermissionDenied.Code || strings.Contains(string(r.Data), mk(env.tag, "D", "content")) {
		t.Errorf("detail of a document with an unknown visitable value: %+v", r)
	}

	req := &domain.ChatRequest{KBID: env.k1.ID, AppType: domain.AppTypeWeb, Message: "q", RemoteIP: "203.0.113.7"}
	req.Info.UserInfo.AuthUserID = env.auth["jia"]
	if ev := env.chat(req); !hasType(ev, "done") {
		t.Fatalf("chat: %s", eventsJSON(ev))
	}
	p := env.llm.last()
	env.assertHas("prompt", p, mk(env.tag, "HD", "content"))
	if strings.Contains(p, mk(env.tag, "D", "content")) {
		t.Errorf("document with an empty answerable value used:\n%s", p)
	}
}

// A widget conversation's id and nonce cannot continue it as a web
// conversation of the same knowledge base.
func TestIntegrationAccessContinuationOtherApp(t *testing.T) {
	env := newAccessEnv(t)
	ev := env.chat(&domain.ChatRequest{KBID: env.k1.ID, AppType: domain.AppTypeWidget, Message: "q", RemoteIP: "203.0.113.7"})
	convID, nonce := eventOf(ev, "conversation_id"), eventOf(ev, "nonce")
	if convID == "" || !hasType(ev, "done") {
		t.Fatalf("widget question: %s", eventsJSON(ev))
	}
	before := env.llm.count()
	req := &domain.ChatRequest{KBID: env.k1.ID, AppType: domain.AppTypeWeb, Message: "follow", ConversationID: convID, Nonce: nonce, RemoteIP: "203.0.113.7"}
	req.Info.UserInfo.AuthUserID = env.auth["jia"]
	if ev := env.chat(req); !hasType(ev, "error") || env.llm.count() != before {
		t.Errorf("web continuation of a widget conversation: %s", eventsJSON(ev))
	}
}
