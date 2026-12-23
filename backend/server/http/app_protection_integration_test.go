//go:build integration

package http_test

import (
	"encoding/json"
	"net/http"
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
