//go:build integration

package share

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/chaitin/panda-wiki/config"
	"github.com/chaitin/panda-wiki/consts"
	"github.com/chaitin/panda-wiki/domain"
	"github.com/chaitin/panda-wiki/handler"
	"github.com/chaitin/panda-wiki/middleware"
	"github.com/chaitin/panda-wiki/pkg/bot/wechat"
	cacherepo "github.com/chaitin/panda-wiki/repo/cache"
	pgrepo "github.com/chaitin/panda-wiki/repo/pg"
	"github.com/chaitin/panda-wiki/usecase"
)

// Settings that this build opens (domain.baseEditionLimitationDefault), from
// the stored value to what a visitor, a WeCom user or a GitHub user gets.

// outside answers the requests this process sends to the hosts named in
// answer (WeCom, GitHub); everything else (the fake model) passes.
func outside(t *testing.T, answer func(r *http.Request) (string, bool)) {
	t.Helper()
	old := http.DefaultTransport
	t.Cleanup(func() { http.DefaultTransport = old })
	http.DefaultTransport = roundTrip(func(r *http.Request) (*http.Response, error) {
		if body, ok := answer(r); ok {
			return &http.Response{StatusCode: http.StatusOK, Header: http.Header{"Content-Type": {"application/json"}},
				Body: io.NopCloser(strings.NewReader(body)), Request: r}, nil
		}
		if ip := r.URL.Hostname(); ip != "127.0.0.1" {
			t.Errorf("request to %s", r.URL.Host)
			return nil, fmt.Errorf("no network in tests: %s", r.URL.Host)
		}
		return old.RoundTrip(r)
	})
}

type roundTrip func(*http.Request) (*http.Response, error)

func (f roundTrip) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

// data decodes the data of a successful response into v.
func (env *accessEnv) data(rec *httptest.ResponseRecorder, v any) {
	env.t.Helper()
	var resp struct {
		Success bool            `json:"success"`
		Data    json.RawMessage `json:"data"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil || !resp.Success {
		env.t.Fatalf("response %d %s", rec.Code, rec.Body)
	}
	env.must(json.Unmarshal(resp.Data, v))
}

func (env *accessEnv) saveApp(kbID string, typ domain.AppType, s domain.AppSettings) {
	env.t.Helper()
	env.must(env.db.Where("kb_id = ? AND type = ?", kbID, typ).Delete(&domain.App{}).Error)
	env.must(env.db.Create(&domain.App{ID: uuid.NewString(), KBID: kbID, Name: "app", Type: typ, Settings: s, CreatedAt: time.Now(), UpdatedAt: time.Now()}).Error)
}

func TestIntegrationAIDisclaimer(t *testing.T) {
	env := newAccessEnv(t)
	text := func(s string) *string { return &s }
	hide := false
	for name, tc := range map[string]struct {
		stored *string
		want   string
	}{
		"own text":   {text("以制度原文为准"), "以制度原文为准"},
		"never set":  {nil, "本回答由 PandaWiki 基于 AI 生成，仅供参考。"},
		"cleared":    {text(""), "本回答由 PandaWiki 基于 AI 生成，仅供参考。"},
		"only space": {text(" \n"), "本回答由 PandaWiki 基于 AI 生成，仅供参考。"},
	} {
		env.saveApp(env.k0.ID, domain.AppTypeWeb, domain.AppSettings{
			DisclaimerSettings:   domain.DisclaimerSettings{Content: tc.stored},
			ConversationSetting:  domain.ConversationSetting{CopyrightInfo: "别的文字", CopyrightHideEnabled: true},
			WebAppCustomSettings: domain.WebAppCustomSettings{ShowBrandInfo: &hide},
		})
		var info domain.AppInfoResp
		env.data(env.do(http.MethodGet, "/share/v1/app/web/info", env.k0.ID, "", ""), &info)
		if got := info.Settings.DisclaimerSettings.Content; got == nil || *got != tc.want {
			t.Errorf("%s: disclaimer %v, want %q", name, got, tc.want)
		}
		// the notices of the upstream project stay, whatever is stored
		if c := info.Settings.ConversationSetting; c.CopyrightHideEnabled || c.CopyrightInfo != domain.SettingCopyrightInfo {
			t.Errorf("%s: copyright %+v", name, c)
		}
		if b := info.Settings.WebAppCustomSettings.ShowBrandInfo; b == nil || !*b {
			t.Errorf("%s: the brand of the upstream project is hidden", name)
		}
	}

	// the widget: its own text, the same notice
	env.saveApp(env.k0.ID, domain.AppTypeWidget, domain.AppSettings{WidgetBotSettings: domain.WidgetBotSettings{
		IsOpen: true, Disclaimer: "挂件的声明", CopyrightInfo: "别的文字", CopyrightHideEnabled: true}})
	var widget domain.AppInfoResp
	env.data(env.do(http.MethodGet, "/share/v1/app/widget/info", env.k0.ID, "", ""), &widget)
	if s := widget.Settings.WidgetBotSettings; s.Disclaimer != "挂件的声明" || s.CopyrightHideEnabled || s.CopyrightInfo != domain.SettingCopyrightInfo {
		t.Errorf("widget settings: %+v", s)
	}
}

// The advanced settings of the WeCom app bot: its own prompt, answers as a
// message or as a card with an answer page, the disclaimer and the rating.
func TestIntegrationWecomBotAdvancedSettings(t *testing.T) {
	env := newAccessEnv(t)
	kb := env.k0.ID
	on := true
	settings := domain.AppSettings{WeChatAppIsEnabled: &on, WeChatAppAdvancedSetting: domain.WeChatAppAdvancedSetting{
		TextResponseEnable: true, FeedbackEnable: true, FeedbackType: []string{"内容不准确"},
		DisclaimerContent: "机器人的声明", Prompt: "只用一句话回答。",
	}}
	env.saveApp(kb, domain.AppTypeWechatBot, settings)

	type message struct {
		MsgType  string `json:"msgtype"`
		Markdown struct {
			Content string `json:"content"`
		} `json:"markdown"`
		TextCard struct {
			Description string `json:"description"`
			URL         string `json:"url"`
		} `json:"textcard"`
	}
	var mu sync.Mutex
	var sent []message
	var hold chan struct{} // the model waits for it before it answers
	outside(t, func(r *http.Request) (string, bool) {
		if r.URL.Host != "qyapi.weixin.qq.com" {
			mu.Lock()
			wait := hold
			mu.Unlock()
			if wait != nil && strings.HasSuffix(r.URL.Path, "/chat/completions") {
				<-wait
			}
			return "", false
		}
		switch r.URL.Path {
		case "/cgi-bin/gettoken":
			return `{"errcode":0,"access_token":"t","expires_in":7200}`, true
		case "/cgi-bin/user/get":
			return `{"errcode":0,"userid":"zhang","name":"张三"}`, true
		case "/cgi-bin/message/send":
			var m message
			_ = json.NewDecoder(r.Body).Decode(&m)
			mu.Lock()
			sent = append(sent, m)
			mu.Unlock()
			return `{"errcode":0}`, true
		}
		t.Errorf("unexpected request %s", r.URL.Path)
		return `{"errcode":1}`, true
	})
	authRepo := pgrepo.NewAuthRepo(env.db, env.logger, env.rdb)
	bot := usecase.NewWechatAppUsecase(env.logger, env.appUC, env.chatUC, pgrepo.NewWechatRepository(env.db, env.logger), authRepo, pgrepo.NewAppRepository(env.db, env.logger))
	ask := func(s domain.AppSettings) message {
		t.Helper()
		conf, err := wechat.NewWechatAppConfig(env.ctx, env.logger, kb, "corp", "token", "key", "secret", "1")
		env.must(err)
		mu.Lock()
		sent = nil
		mu.Unlock()
		env.must(bot.Wechat(env.ctx, &wechat.ReceivedMessage{FromUserName: "zhang", MsgType: "text", Content: "怎么请假"}, conf, kb, &s.WeChatAppAdvancedSetting))
		mu.Lock()
		defer mu.Unlock()
		if len(sent) != 1 {
			t.Fatalf("%d messages: %+v", len(sent), sent)
		}
		return sent[0]
	}

	// as a message: the answer, the disclaimer of the bot and the line of
	// the upstream project
	env.llm.answer("<think>想一想</think>", "在系统里", "提交申请。")
	m := ask(settings)
	if want := "在系统里提交申请。\n机器人的声明\n本回答由 PandaWiki 基于 AI 生成，仅供参考。"; m.MsgType != "markdown" || m.Markdown.Content != want {
		t.Errorf("text answer: %+v, want %q", m, want)
	}
	if p := env.llm.last(); !strings.Contains(p, "只用一句话回答。") {
		t.Errorf("the model did not get the prompt of the bot:\n%s", p)
	}

	// what the answer page asks for
	var info struct {
		FeedbackEnable    bool     `json:"feedback_enable"`
		FeedbackType      []string `json:"feedback_type"`
		DisclaimerContent string   `json:"disclaimer_content"`
	}
	env.data(env.do(http.MethodGet, "/share/v1/app/wechat/info", kb, "", ""), &info)
	if !info.FeedbackEnable || len(info.FeedbackType) != 1 || info.FeedbackType[0] != "内容不准确" || info.DisclaimerContent != "机器人的声明" {
		t.Errorf("answer page settings: %+v", info)
	}

	// as a card, opened while the model answers
	settings.WeChatAppAdvancedSetting.TextResponseEnable = false
	release := make(chan struct{})
	mu.Lock()
	hold = release
	mu.Unlock()
	card := ask(settings)
	link, err := url.Parse(card.TextCard.URL)
	if err != nil || card.MsgType != "textcard" || link.Path != "/h5-chat" || link.Query().Get("source_type") != string(consts.SourceTypeWechatBot) {
		t.Fatalf("card: %+v", card)
	}
	conversation := link.Query().Get("id")
	page := make(chan *httptest.ResponseRecorder)
	opened := make(chan struct{})
	go func() {
		req := httptest.NewRequest(http.MethodGet, "/share/v1/app/wechat/service/answer?id="+conversation, nil)
		req.Header.Set("X-KB-ID", kb)
		rec := &firstWriteRecorder{ResponseRecorder: httptest.NewRecorder(), first: opened}
		env.e.ServeHTTP(rec, req)
		page <- rec.ResponseRecorder
	}()
	// the page has the question once it is open
	select {
	case <-opened:
	case <-time.After(10 * time.Second):
		t.Fatal("the page did not open")
	}
	if _, ok := domain.ConversationManager.Load(conversation); !ok {
		t.Fatal("the answer ended before the page was opened")
	}
	close(release)
	event := func(rec *httptest.ResponseRecorder, typ string) string {
		var text strings.Builder
		for _, line := range strings.Split(sseBody(rec), "\n") {
			var ev domain.SSEEvent
			if json.Unmarshal([]byte(line), &ev) == nil && ev.Type == typ {
				text.WriteString(ev.Content)
			}
		}
		return text.String()
	}
	live := <-page
	id := event(live, "message_id")
	if event(live, "question") != "怎么请假" || !strings.HasSuffix(event(live, "answer"), "在系统里提交申请。") || id == "" {
		t.Fatalf("answer page while the model answers:\n%s", sseBody(live))
	}

	// rate it, then open the page once more
	rate := fmt.Sprintf(`{"conversation_id":%q,"message_id":%q,"score":-1,"type":"内容不准确","feedback_content":"少了一步"}`, conversation, id)
	if rec := env.do(http.MethodPost, "/share/v1/chat/feedback", kb, "", rate); !strings.Contains(rec.Body.String(), `"success":true`) {
		t.Fatalf("rating: %d %s", rec.Code, rec.Body)
	}
	again := env.do(http.MethodGet, "/share/v1/app/wechat/service/answer?id="+conversation, kb, "", "")
	if event(again, "message_id") != id || event(again, "feedback_score") != "-1" {
		t.Errorf("answer page after the rating:\n%s", sseBody(again))
	}
}

// GitHub login from the button to the page behind it; GitHub itself is
// answered by the test.
func TestIntegrationGitHubLogin(t *testing.T) {
	env := newAccessEnv(t)
	kb := env.k1
	authRepo := pgrepo.NewAuthRepo(env.db, env.logger, env.rdb)
	kbRepo := pgrepo.NewKnowledgeBaseRepository(env.db, &config.Config{CaddyAPI: accessFakeCaddy(t)}, env.logger, env.rag)
	kbUC, err := usecase.NewKnowledgeBaseUsecase(kbRepo, pgrepo.NewNodeRepository(env.db, env.logger), pgrepo.NewNavRepository(env.db, env.logger), nil,
		pgrepo.NewUserRepository(env.db, env.logger), env.rag, cacherepo.NewKBRepo(env.rdb), env.logger, &config.Config{})
	env.must(err)
	authUC, err := usecase.NewAuthUsecase(authRepo, env.logger, kbRepo, env.rdb)
	env.must(err)
	base := handler.NewBaseHandler(env.e, env.logger, &config.Config{}, nil, middleware.NewShareAuthMiddleware(env.logger, kbUC, env.wecom), env.cap)
	NewShareAuthHandler(env.e, base, env.logger, kbUC, authUC, env.wecom)
	NewOpenapiV1Handler(env.e, base, env.logger, authUC, env.appUC)

	env.must(env.db.Create(&domain.AuthConfig{KbID: kb.ID, SourceType: consts.SourceTypeGitHub,
		AuthSetting: domain.AuthSetting{ClientID: "client", ClientSecret: "secret"}, CreatedAt: time.Now(), UpdatedAt: time.Now()}).Error)
	t.Cleanup(func() { env.db.Where("kb_id = ?", kb.ID).Delete(&domain.AuthConfig{}) })

	user := `{"id":4242,"login":"octo","avatar_url":"https://example.com/a.png","email":"octo@example.com"}`
	outside(t, func(r *http.Request) (string, bool) {
		switch r.URL.Host + r.URL.Path {
		case "github.com/login/oauth/access_token":
			b, _ := io.ReadAll(r.Body)
			if form, _ := url.ParseQuery(string(b)); form.Get("code") != "good" {
				t.Errorf("code %q", form.Get("code"))
			}
			return `{"access_token":"gho","token_type":"bearer"}`, true
		case "api.github.com/user":
			return user, true
		case "api.github.com/user/emails":
			return `[]`, true
		}
		return "", false
	})

	site := kb.AccessSettings.BaseURL + "/node/" + env.node["D"]
	begin := func() *httptest.ResponseRecorder {
		return env.do(http.MethodPost, "/share/v1/auth/github", kb.ID, "", fmt.Sprintf(`{"redirect_url":%q}`, site))
	}
	stateOf := func(rec *httptest.ResponseRecorder) string {
		t.Helper()
		var resp struct {
			URL string `json:"url"`
		}
		env.data(rec, &resp)
		u, err := url.Parse(resp.URL)
		env.must(err)
		if u.Host != "github.com" || u.Query().Get("client_id") != "client" || u.Query().Get("redirect_uri") != kb.AccessSettings.BaseURL+"/share/v1/openapi/github/callback" {
			t.Fatalf("login page %s", resp.URL)
		}
		return u.Query().Get("state")
	}
	back := func(state string) *httptest.ResponseRecorder {
		return env.do(http.MethodGet, "/share/v1/openapi/github/callback?code=good&state="+state, "", "", "")
	}
	document := func(who string) *httptest.ResponseRecorder {
		return env.do(http.MethodGet, "/share/v1/node/detail?id="+env.node["D"], kb.ID, who, "")
	}
	accounts := func() (n int64) {
		env.must(env.db.Model(&domain.Auth{}).Where("kb_id = ? AND union_id IN ?", kb.ID, []string{"4242", ""}).Count(&n).Error)
		return n
	}

	// not signed in: no document
	env.assertNone("not signed in", document("").Body.String(), "D")

	state := stateOf(begin())
	rec := back(state)
	if rec.Code != http.StatusFound || rec.Header().Get("Location") != site || len(rec.Result().Cookies()) == 0 {
		t.Fatalf("callback: %d %q %s", rec.Code, rec.Header().Get("Location"), rec.Body)
	}
	env.cookies["octo"] = rec.Result().Cookies()
	env.assertHas("signed in", document("octo").Body.String(), mk(env.tag, "D", "content"))
	// a document for a group stays closed to a visitor in no group
	env.assertNone("signed in", env.do(http.MethodGet, "/share/v1/node/detail?id="+env.node["R"], kb.ID, "octo", "").Body.String(), "R")
	// the same user again: the same account
	if rec := back(stateOf(begin())); rec.Code != http.StatusFound {
		t.Fatalf("second login: %d %s", rec.Code, rec.Body)
	}
	if n := accounts(); n != 1 {
		t.Errorf("%d accounts", n)
	}

	refused := func(name string, rec *httptest.ResponseRecorder) {
		t.Helper()
		if rec.Code == http.StatusFound || strings.Contains(rec.Body.String(), "github.com/login") || len(rec.Result().Cookies()) != 0 {
			t.Errorf("%s: %d %s cookies %v", name, rec.Code, rec.Body, rec.Result().Cookies())
		}
	}
	// GitHub does not say who it is
	known := user
	user = `{"message":"API rate limit exceeded"}`
	refused("no user", back(stateOf(begin())))
	user = known
	if n := accounts(); n != 1 {
		t.Errorf("%d accounts after an answer without a user", n)
	}
	refused("made up state", back(uuid.NewString()))
	for name, to := range map[string]string{"another site": "https://evil.example/", "not an address": "http://[::1", "empty": ""} {
		refused(name, env.do(http.MethodPost, "/share/v1/auth/github", kb.ID, "", fmt.Sprintf(`{"redirect_url":%q}`, to)))
	}

	// the settings of GitHub stay stored when the knowledge base changes to
	// another login; they must not open it anymore
	started := stateOf(begin())
	for name, access := range map[string]domain.AccessSettings{
		"password":    {SimpleAuth: domain.SimpleAuth{Enabled: true, Password: "pw"}},
		"public":      {},
		"other login": {EnterpriseAuth: domain.EnterpriseAuth{Enabled: true}, SourceType: consts.SourceTypeWeCom},
		"forbidden":   {IsForbidden: true, EnterpriseAuth: domain.EnterpriseAuth{Enabled: true}, SourceType: consts.SourceTypeGitHub},
	} {
		access.BaseURL, access.Hosts = kb.AccessSettings.BaseURL, kb.AccessSettings.Hosts
		env.must(env.db.Model(&domain.KnowledgeBase{}).Where("id = ?", kb.ID).Update("access_settings", access).Error)
		env.must(cacherepo.NewKBRepo(env.rdb).DeleteKB(context.Background(), kb.ID))
		refused(name+" (start)", begin())
		refused(name+" (callback)", back(started))
	}
}

// firstWriteRecorder closes first at the first write to it.
type firstWriteRecorder struct {
	*httptest.ResponseRecorder
	once  sync.Once
	first chan struct{}
}

func (r *firstWriteRecorder) Write(b []byte) (int, error) {
	n, err := r.ResponseRecorder.Write(b)
	r.once.Do(func() { close(r.first) })
	return n, err
}
