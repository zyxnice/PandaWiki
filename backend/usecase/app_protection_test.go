package usecase

import (
	"context"
	"errors"
	"testing"

	"github.com/chaitin/panda-wiki/consts"
	"github.com/chaitin/panda-wiki/domain"
)

// The watermark and copy settings may be changed in this build (their
// switches are on), but only to known values; the switches that stay off
// still refuse their settings.
func TestValidateAppSettingsWatermarkAndCopy(t *testing.T) {
	u := &AppUsecase{}
	ctx := context.Background()
	validate := func(cur, next domain.AppSettings) error {
		return u.validateAppSettings(ctx, &domain.App{Settings: cur}, &domain.UpdateAppReq{Settings: &next})
	}

	for _, w := range []consts.WatermarkSetting{consts.WatermarkDisabled, consts.WatermarkHidden, consts.WatermarkVisible} {
		for _, c := range []consts.CopySetting{consts.CopySettingNone, consts.CopySettingAppend, consts.CopySettingDisabled} {
			next := domain.AppSettings{WatermarkSetting: w, WatermarkContent: "仅供内部", CopySetting: c}
			if err := validate(domain.AppSettings{}, next); err != nil {
				t.Errorf("watermark %q copy %q: %v", w, c, err)
			}
		}
	}

	for name, next := range map[string]domain.AppSettings{
		"unknown watermark": {WatermarkSetting: "always"},
		"unknown copy":      {CopySetting: "none"},
		"watermark case":    {WatermarkSetting: "Visible"},
	} {
		if err := validate(domain.AppSettings{}, next); !errors.Is(err, domain.ErrInvalidAppSetting) {
			t.Errorf("%s: %v, want ErrInvalidAppSetting", name, err)
		}
	}
	// a value already stored (by an older build) does not block saving
	// other settings, and can be replaced by a valid one
	stored := domain.AppSettings{WatermarkSetting: "legacy", CopySetting: "legacy"}
	if err := validate(stored, domain.AppSettings{WatermarkSetting: "legacy", CopySetting: "legacy", Title: "新标题"}); err != nil {
		t.Errorf("stored value echoed back: %v", err)
	}
	if err := validate(stored, domain.AppSettings{WatermarkSetting: consts.WatermarkVisible, CopySetting: consts.CopySettingDisabled}); err != nil {
		t.Errorf("stored value replaced: %v", err)
	}

	// comment moderation can be turned on and off
	moderated := domain.AppSettings{WebAppCommentSettings: domain.WebAppCommentSettings{IsEnable: true, ModerationEnable: true}}
	if err := validate(domain.AppSettings{}, moderated); err != nil {
		t.Errorf("comment moderation on: %v", err)
	}
	if err := validate(moderated, domain.AppSettings{}); err != nil {
		t.Errorf("comment moderation off: %v", err)
	}

	// switches that stay off still refuse their settings
	for name, next := range map[string]domain.AppSettings{
		"MCP server":       {MCPServerSettings: domain.MCPServerSettings{IsEnabled: true}},
		"bot API":          {OpenAIAPIBotSettings: domain.OpenAIAPIBotSettings{IsEnabled: true}},
		"custom copyright": {WidgetBotSettings: domain.WidgetBotSettings{CopyrightHideEnabled: true}},
	} {
		if err := validate(domain.AppSettings{}, next); !errors.Is(err, domain.ErrPermissionDenied) {
			t.Errorf("%s: %v, want ErrPermissionDenied", name, err)
		}
	}

	// an injected limitation without the switches (a licensed build) still
	// decides
	limited := context.WithValue(ctx, domain.ContextKeyEditionLimitation, []byte(`{"max_kb":1}`))
	for name, next := range map[string]domain.AppSettings{
		"watermark":  {WatermarkSetting: consts.WatermarkVisible},
		"copy":       {CopySetting: consts.CopySettingDisabled},
		"moderation": {WebAppCommentSettings: domain.WebAppCommentSettings{ModerationEnable: true}},
		"bot logo":   {WechatServiceLogo: "logo.png"},
		"bot text":   {WeChatAppAdvancedSetting: domain.WeChatAppAdvancedSetting{TextResponseEnable: true}},
	} {
		if err := u.validateAppSettings(limited, &domain.App{}, &domain.UpdateAppReq{Settings: &next}); !errors.Is(err, domain.ErrPermissionDenied) {
			t.Errorf("%s without the switch: %v", name, err)
		}
	}
}

func TestWatermarkAndCopySettingValid(t *testing.T) {
	for _, s := range []consts.WatermarkSetting{"", "hidden", "visible"} {
		if !s.Valid() {
			t.Errorf("watermark %q", s)
		}
	}
	for _, s := range []consts.WatermarkSetting{"none", "HIDDEN", " visible"} {
		if s.Valid() {
			t.Errorf("watermark %q accepted", s)
		}
	}
	for _, s := range []consts.CopySetting{"", "append", "disabled"} {
		if !s.Valid() {
			t.Errorf("copy %q", s)
		}
	}
	for _, s := range []consts.CopySetting{"enabled", "Disabled"} {
		if s.Valid() {
			t.Errorf("copy %q accepted", s)
		}
	}
}

// The key of the question-answering API is generated, never typed in, and
// the API is not switched on without one.
func TestValidateOpenAIBot(t *testing.T) {
	bot := func(enabled bool, key string) domain.AppSettings {
		return domain.AppSettings{OpenAIAPIBotSettings: domain.OpenAIAPIBotSettings{IsEnabled: enabled, SecretKey: key}}
	}
	u := &AppUsecase{}
	for _, c := range []struct {
		name      string
		typ       domain.AppType
		cur, next domain.AppSettings
		want      error
	}{
		{"off, no key", domain.AppTypeOpenAIAPI, bot(false, ""), bot(false, ""), nil},
		{"on without a key", domain.AppTypeOpenAIAPI, bot(false, ""), bot(true, ""), domain.ErrOpenAIBotKeyMissing},
		{"stays on without a key", domain.AppTypeOpenAIAPI, bot(true, ""), bot(true, ""), domain.ErrOpenAIBotKeyMissing},
		{"typed-in key", domain.AppTypeOpenAIAPI, bot(false, ""), bot(true, "x"), domain.ErrOpenAIBotKeyReadonly},
		{"another key", domain.AppTypeOpenAIAPI, bot(true, "k"), bot(true, "x"), domain.ErrOpenAIBotKeyReadonly},
		{"on with the key", domain.AppTypeOpenAIAPI, bot(false, "k"), bot(true, "k"), nil},
		{"on, key left out", domain.AppTypeOpenAIAPI, bot(false, "k"), bot(true, ""), nil},
		{"off", domain.AppTypeOpenAIAPI, bot(true, "k"), bot(false, ""), nil},
		{"another app type", domain.AppTypeWeb, bot(false, ""), bot(true, "k"), domain.ErrPermissionDenied},
		{"another app type, key only", domain.AppTypeWeb, bot(false, ""), bot(false, "k"), domain.ErrPermissionDenied},
	} {
		app := &domain.App{Type: c.typ, Settings: c.cur}
		if err := u.validateAppSettings(context.Background(), app, &domain.UpdateAppReq{Settings: &c.next}); !errors.Is(err, c.want) {
			t.Errorf("%s: %v, want %v", c.name, err, c.want)
		}
	}
}
