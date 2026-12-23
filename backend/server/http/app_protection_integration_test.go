//go:build integration

package http_test

import (
	"encoding/json"
	"net/http"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/chaitin/panda-wiki/consts"
	"github.com/chaitin/panda-wiki/domain"
)

// Watermark and copy protection through PUT /api/v1/app: full control of
// the knowledge base saves the three values of each, unknown values are
// refused, other members cannot change them, and settings whose switches
// stay off are still refused.
func TestIntegrationAppWatermarkAndCopySettings(t *testing.T) {
	env := newDeptEnv(t)
	appID := uuid.NewString()
	env.must(env.db.Create(&domain.App{ID: appID, KBID: env.kbA, Name: "web", Type: domain.AppTypeWeb,
		Settings: domain.AppSettings{Title: "站点"}, CreatedAt: time.Now(), UpdatedAt: time.Now()}).Error)
	t.Cleanup(func() { env.db.Where("id = ?", appID).Delete(&domain.App{}) })

	stored := func() domain.AppSettings {
		t.Helper()
		var app domain.App
		env.must(env.db.Where("id = ?", appID).First(&app).Error)
		return app.Settings
	}
	put := func(role string, change func(*domain.AppSettings)) deptResp {
		t.Helper()
		s := stored()
		change(&s)
		b, _ := json.Marshal(domain.UpdateAppReq{KbID: env.kbA, Settings: &s})
		return env.do(role, http.MethodPut, "/api/v1/app?id="+appID, string(b))
	}

	for _, w := range []consts.WatermarkSetting{consts.WatermarkVisible, consts.WatermarkHidden, consts.WatermarkDisabled} {
		r := put(roleFull, func(s *domain.AppSettings) { s.WatermarkSetting, s.WatermarkContent = w, "内部资料" })
		if !r.Success || stored().WatermarkSetting != w {
			t.Fatalf("watermark %q: %s", w, r.Body)
		}
	}
	for _, c := range []consts.CopySetting{consts.CopySettingAppend, consts.CopySettingDisabled, consts.CopySettingNone} {
		r := put(roleFull, func(s *domain.AppSettings) { s.CopySetting = c })
		if !r.Success || stored().CopySetting != c {
			t.Fatalf("copy %q: %s", c, r.Body)
		}
	}
	if r := put(roleFull, func(s *domain.AppSettings) {
		s.WatermarkSetting, s.CopySetting = consts.WatermarkVisible, consts.CopySettingDisabled
	}); !r.Success {
		t.Fatalf("both on: %s", r.Body)
	}

	// unknown values: refused with a message, nothing stored
	for name, change := range map[string]func(*domain.AppSettings){
		"watermark": func(s *domain.AppSettings) { s.WatermarkSetting = "always" },
		"copy":      func(s *domain.AppSettings) { s.CopySetting = "readonly" },
	} {
		r := put(roleFull, change)
		if r.Success || !strings.Contains(r.Body, "设置值无效") {
			t.Fatalf("unknown %s value: %s", name, r.Body)
		}
	}
	if s := stored(); s.WatermarkSetting != consts.WatermarkVisible || s.CopySetting != consts.CopySettingDisabled {
		t.Fatalf("refused values were stored: %+v", s)
	}

	// only full control of this knowledge base
	for _, role := range []string{roleDoc, roleData, roleFullB, roleNoKB} {
		r := put(role, func(s *domain.AppSettings) {
			s.WatermarkSetting, s.CopySetting = consts.WatermarkDisabled, consts.CopySettingNone
		})
		if r.Code != http.StatusForbidden {
			t.Fatalf("%s: %d %s", role, r.Code, r.Body)
		}
	}
	if s := stored(); s.WatermarkSetting != consts.WatermarkVisible || s.CopySetting != consts.CopySettingDisabled {
		t.Fatalf("a refused member changed the settings: %+v", s)
	}

	// comment moderation and document feedback
	on := true
	if r := put(roleFull, func(s *domain.AppSettings) {
		s.WebAppCommentSettings = domain.WebAppCommentSettings{IsEnable: true, ModerationEnable: true}
		s.DocumentFeedBackIsEnabled = &on
	}); !r.Success {
		t.Fatalf("comment moderation and document feedback: %s", r.Body)
	}
	if s := stored(); !s.WebAppCommentSettings.ModerationEnable || s.DocumentFeedBackIsEnabled == nil || !*s.DocumentFeedBackIsEnabled {
		t.Fatalf("comment moderation or document feedback not stored: %+v", s)
	}

	// the switches that stay off
	for name, change := range map[string]func(*domain.AppSettings){
		"MCP server": func(s *domain.AppSettings) { s.MCPServerSettings.IsEnabled = true },
		"bot API":    func(s *domain.AppSettings) { s.OpenAIAPIBotSettings.IsEnabled = true },
	} {
		r := put(roleFull, change)
		if r.Success {
			t.Fatalf("%s saved: %s", name, r.Body)
		}
	}
}

// The advanced settings of the WeCom bots and the disclaimer through
// PUT /api/v1/app: saved as they are, a prompt that does not render is
// refused with its reason, and the notices of the upstream project can
// neither be hidden nor replaced.
func TestIntegrationAppAdvancedBotSettings(t *testing.T) {
	env := newDeptEnv(t)
	create := func(typ domain.AppType, s domain.AppSettings) string {
		id := uuid.NewString()
		env.must(env.db.Create(&domain.App{ID: id, KBID: env.kbA, Name: "app", Type: typ, Settings: s, CreatedAt: time.Now(), UpdatedAt: time.Now()}).Error)
		t.Cleanup(func() { env.db.Where("id = ?", id).Delete(&domain.App{}) })
		return id
	}
	stored := func(id string) domain.AppSettings {
		t.Helper()
		var app domain.App
		env.must(env.db.Where("id = ?", id).First(&app).Error)
		return app.Settings
	}
	put := func(id string, change func(*domain.AppSettings)) deptResp {
		t.Helper()
		s := stored(id)
		change(&s)
		b, _ := json.Marshal(domain.UpdateAppReq{KbID: env.kbA, Settings: &s})
		return env.do(roleFull, http.MethodPut, "/api/v1/app?id="+id, string(b))
	}

	bot := create(domain.AppTypeWechatBot, domain.AppSettings{})
	want := domain.WeChatAppAdvancedSetting{TextResponseEnable: true, FeedbackEnable: true, FeedbackType: []string{"内容不准确", "其他"},
		DisclaimerContent: "以制度原文为准", Prompt: "只用一句话回答，今天是 {{.CurrentDate}}。"}
	if r := put(bot, func(s *domain.AppSettings) { s.WeChatAppAdvancedSetting = want }); !r.Success {
		t.Fatalf("WeCom bot: %s", r.Body)
	}
	if got := stored(bot).WeChatAppAdvancedSetting; !reflect.DeepEqual(got, want) {
		t.Fatalf("WeCom bot stored %+v", got)
	}
	r := put(bot, func(s *domain.AppSettings) { s.WeChatAppAdvancedSetting.Prompt = "回答 {{.Question" })
	if r.Success || !strings.Contains(r.Body, "提示词第 1 行的模板写法有误") {
		t.Fatalf("prompt that does not render: %s", r.Body)
	}
	if got := stored(bot).WeChatAppAdvancedSetting.Prompt; got != want.Prompt {
		t.Fatalf("a refused prompt was stored: %q", got)
	}
	// back to the prompt of the knowledge base: nothing is filled in
	if r := put(bot, func(s *domain.AppSettings) { s.WeChatAppAdvancedSetting = domain.WeChatAppAdvancedSetting{} }); !r.Success || stored(bot).WeChatAppAdvancedSetting.Prompt != "" {
		t.Fatalf("WeCom bot cleared: %s, stored %+v", r.Body, stored(bot).WeChatAppAdvancedSetting)
	}

	service := create(domain.AppTypeWechatServiceBot, domain.AppSettings{})
	if r := put(service, func(s *domain.AppSettings) {
		s.WechatServiceEqualKeywords, s.WechatServiceContainKeywords, s.WechatServiceLogo = []string{"人工"}, []string{"投诉"}, "/static-file/logo.png"
	}); !r.Success {
		t.Fatalf("customer service bot: %s", r.Body)
	}
	if s := stored(service); !slices.Equal(s.WechatServiceEqualKeywords, []string{"人工"}) || !slices.Equal(s.WechatServiceContainKeywords, []string{"投诉"}) || s.WechatServiceLogo == "" {
		t.Fatalf("customer service bot stored %+v", s)
	}

	text := "以制度原文为准"
	old := domain.ConversationSetting{CopyrightInfo: "旧的版权文字", CopyrightHideEnabled: true}
	web := create(domain.AppTypeWeb, domain.AppSettings{Title: "站点", ConversationSetting: old})
	if r := put(web, func(s *domain.AppSettings) {
		s.DisclaimerSettings.Content = &text
		// what the admin console got for the stored copyright
		s.ConversationSetting = domain.ConversationSetting{CopyrightInfo: domain.SettingCopyrightInfo}
	}); !r.Success {
		t.Fatalf("disclaimer: %s", r.Body)
	}
	if s := stored(web); s.DisclaimerSettings.Content == nil || *s.DisclaimerSettings.Content != text || s.ConversationSetting != old {
		t.Fatalf("disclaimer stored %+v, copyright %+v", s.DisclaimerSettings, s.ConversationSetting)
	}
	env.must(env.db.Where("id = ?", web).Delete(&domain.App{}).Error)
	web = create(domain.AppTypeWeb, domain.AppSettings{Title: "站点"})
	if r := put(web, func(s *domain.AppSettings) { s.ConversationSetting.CopyrightHideEnabled = true }); r.Success {
		t.Fatalf("copyright hidden: %s", r.Body)
	}
	widget := create(domain.AppTypeWidget, domain.AppSettings{})
	if r := put(widget, func(s *domain.AppSettings) { s.WidgetBotSettings.Disclaimer = text }); !r.Success || stored(widget).WidgetBotSettings.Disclaimer != text {
		t.Fatalf("widget disclaimer: %s", r.Body)
	}
	if r := put(widget, func(s *domain.AppSettings) { s.WidgetBotSettings.CopyrightInfo = "别的文字" }); r.Success {
		t.Fatalf("widget copyright replaced: %s", r.Body)
	}
}
