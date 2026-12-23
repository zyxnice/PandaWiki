package usecase

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/chaitin/panda-wiki/domain"
)

// The advanced settings of the WeCom bots are open in this build; a prompt
// that would not render is refused with a text for the user.
func TestValidateAppSettingsAdvancedBot(t *testing.T) {
	u := &AppUsecase{}
	validate := func(cur, next domain.AppSettings) error {
		return u.validateAppSettings(context.Background(), &domain.App{Settings: cur}, &domain.UpdateAppReq{Settings: &next})
	}
	prompt := func(s string) domain.AppSettings {
		return domain.AppSettings{WeChatAppAdvancedSetting: domain.WeChatAppAdvancedSetting{Prompt: s}}
	}

	all := domain.AppSettings{
		WechatServiceLogo:            "/static-file/logo.png",
		WechatServiceEqualKeywords:   []string{"人工"},
		WechatServiceContainKeywords: []string{"转人工", "投诉"},
		WeChatAppAdvancedSetting: domain.WeChatAppAdvancedSetting{
			TextResponseEnable: true, FeedbackEnable: true, FeedbackType: []string{"内容不准确"},
			DisclaimerContent: "请以正式文件为准", Prompt: "只用一句话回答。",
		},
	}
	if err := validate(domain.AppSettings{}, all); err != nil {
		t.Errorf("advanced settings: %v", err)
	}
	if err := validate(all, domain.AppSettings{}); err != nil {
		t.Errorf("advanced settings cleared: %v", err)
	}

	for name, p := range map[string]string{"empty": "", "blank": " \n ", "built-in": domain.SystemDefaultPrompt, "variables": "今天是 {{.CurrentDate}}"} {
		if err := validate(domain.AppSettings{}, prompt(p)); err != nil {
			t.Errorf("%s prompt: %v", name, err)
		}
	}
	for name, p := range map[string]string{"open braces": "回答 {{.Question", "unknown variable": "{{.Nope}}", "too long": strings.Repeat("长", domain.MaxSystemPromptLength+1)} {
		var refused *domain.QASettingError
		if err := validate(domain.AppSettings{}, prompt(p)); !errors.As(err, &refused) || refused.Message == "" {
			t.Errorf("%s prompt: %v, want a QASettingError", name, err)
		}
		// stored by an older build: other settings can still be saved
		if err := validate(prompt(p), prompt(p)); err != nil {
			t.Errorf("stored %s prompt echoed back: %v", name, err)
		}
	}
}

// The notices of the upstream project cannot be changed, and what an older
// build stored for them survives saving other settings: the admin console
// only gets the notice of the upstream project and sends it back.
func TestValidateAppSettingsKeepsStoredCopyright(t *testing.T) {
	u := &AppUsecase{}
	stored := domain.AppSettings{ConversationSetting: domain.ConversationSetting{CopyrightInfo: "旧的版权文字", CopyrightHideEnabled: true}}

	shown := domain.AppSettings{Title: "新标题", ConversationSetting: domain.ConversationSetting{CopyrightInfo: domain.SettingCopyrightInfo}}
	if err := u.validateAppSettings(context.Background(), &domain.App{Settings: stored}, &domain.UpdateAppReq{Settings: &shown}); err != nil {
		t.Fatalf("other setting: %v", err)
	}
	if shown.ConversationSetting != stored.ConversationSetting || shown.Title != "新标题" {
		t.Errorf("stored copyright was not kept: %+v", shown.ConversationSetting)
	}

	text := domain.AppSettings{ConversationSetting: domain.ConversationSetting{CopyrightInfo: "自己的版权文字"}}
	if err := u.validateAppSettings(context.Background(), &domain.App{}, &domain.UpdateAppReq{Settings: &text}); err != nil {
		t.Fatalf("copyright text: %v", err)
	}
	if text.ConversationSetting.CopyrightInfo != "" {
		t.Errorf("a new copyright text was stored: %q", text.ConversationSetting.CopyrightInfo)
	}

	hide := domain.AppSettings{ConversationSetting: domain.ConversationSetting{CopyrightHideEnabled: true}}
	if err := u.validateAppSettings(context.Background(), &domain.App{}, &domain.UpdateAppReq{Settings: &hide}); !errors.Is(err, domain.ErrPermissionDenied) {
		t.Errorf("hiding the copyright: %v, want ErrPermissionDenied", err)
	}
}
