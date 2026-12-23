//go:build integration

package http_test

import (
	"encoding/json"
	"log/slog"
	"net/http"
	"strings"
	"testing"

	"github.com/chaitin/panda-wiki/consts"
	"github.com/chaitin/panda-wiki/domain"
	v1 "github.com/chaitin/panda-wiki/handler/v1"
)

// TestIntegrationOpenAIBotAdmin: the switch and the key of the
// question-answering API through the admin endpoints. Only signed-in members
// with full control see, reset or switch; the key is never typed in, is not
// returned to an API token, is no admin credential itself, and is not logged.
func TestIntegrationOpenAIBotAdmin(t *testing.T) {
	logs := &lockedBuffer{}
	old := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(logs, &slog.HandlerOptions{Level: slog.LevelDebug})))
	defer slog.SetDefault(old)
	env := newDeptEnv(t)
	A, B := env.kbA, env.kbB
	t.Cleanup(func() {
		env.db.Where("kb_id IN ?", []string{A, B}).Delete(&domain.App{})
		env.db.Where("kb_id IN ?", []string{A, B}).Delete(&domain.Auth{})
	})
	target := "/api/v1/app/detail?kb_id=" + A + "&type=9"
	read := func(r deptResp) domain.AppDetailResp {
		t.Helper()
		var d domain.AppDetailResp
		if err := json.Unmarshal(r.Data, &d); err != nil || !r.Success {
			t.Fatalf("detail: %d %s", r.Code, r.Body)
		}
		return d
	}
	detail := func(role string) domain.AppDetailResp { t.Helper(); return read(env.do(role, "GET", target, "")) }
	reset := func(role, kb string) (string, deptResp) {
		r := env.do(role, "POST", "/api/v1/app/openai_api/reset_secret", `{"kb_id":"`+kb+`"}`)
		var out v1.OpenAIBotResetKeyResp
		_ = json.Unmarshal(r.Data, &out)
		return out.SecretKey, r
	}
	appID := detail(roleFull).ID
	save := func(role string, enabled bool, key string) deptResp {
		b, _ := json.Marshal(domain.UpdateAppReq{KbID: A, Settings: &domain.AppSettings{
			OpenAIAPIBotSettings: domain.OpenAIAPIBotSettings{IsEnabled: enabled, SecretKey: key}}})
		return env.do(role, "PUT", "/api/v1/app?id="+appID, string(b))
	}

	// off and without a key by default; no key, no switching on
	if s := detail(roleFull).Settings.OpenAIAPIBotSettings; s.IsEnabled || s.SecretKey != "" {
		t.Fatalf("default: %+v", s)
	}
	if r := save(roleFull, true, ""); r.Success || !strings.Contains(r.Message, "密钥") {
		t.Fatalf("switched on without a key: %s", r.Body)
	}
	if r := save(roleFull, true, "typed-in-key"); r.Success || !strings.Contains(r.Message, "密钥") {
		t.Fatalf("typed-in key accepted: %s", r.Body)
	}
	if s := detail(roleFull).Settings.OpenAIAPIBotSettings; s.IsEnabled || s.SecretKey != "" {
		t.Fatalf("refused settings stored: %+v", s)
	}

	key, r := reset(roleFull, A)
	if !r.Success || !strings.HasPrefix(key, domain.OpenAIBotKeyPrefix) {
		t.Fatalf("reset: %s", r.Body)
	}
	if r := save(roleFull, true, key); !r.Success {
		t.Fatalf("switch on: %s", r.Body)
	}
	if s := detail(roleFull2).Settings.OpenAIAPIBotSettings; !s.IsEnabled || s.SecretKey != key {
		t.Fatal("full control does not see the key")
	}

	// everybody else: no reset, no switch, no key
	for _, role := range []string{roleDoc, roleData, roleFullB, roleNoKB} {
		if _, r := reset(role, A); r.Code != http.StatusForbidden {
			t.Errorf("%s resets: %d %s", role, r.Code, r.Body)
		}
		if r := save(role, false, ""); r.Code != http.StatusForbidden {
			t.Errorf("%s switches off: %d %s", role, r.Code, r.Body)
		}
		if r := env.do(role, "GET", target, ""); strings.Contains(r.Body, key) {
			t.Errorf("%s sees the key: %s", role, r.Body)
		}
	}
	if s := detail(roleDoc).Settings.OpenAIAPIBotSettings; s.SecretKey != "" {
		t.Error("doc_manage gets a key")
	}
	// an API token with full control neither sees nor resets it, but may
	// switch without losing the key
	token := env.apiToken(roleFull, A, consts.UserKBPermissionFullControl, false)
	if r := env.doBearer(token, "GET", target, ""); !r.Success || strings.Contains(r.Body, key) {
		t.Errorf("API token: %s", r.Body)
	}
	if r := env.doBearer(token, "POST", "/api/v1/app/openai_api/reset_secret", `{"kb_id":"`+A+`"}`); r.Code != http.StatusForbidden {
		t.Errorf("API token resets: %d %s", r.Code, r.Body)
	}
	// the key itself opens no admin endpoint
	if r := env.doBearer(key, "GET", target, ""); r.Code != http.StatusUnauthorized || !strings.Contains(r.Message, "问答机器人密钥") {
		t.Errorf("bot key as admin credential: %d %s", r.Code, r.Body)
	}
	// app of A through B
	b, _ := json.Marshal(domain.UpdateAppReq{KbID: B, Settings: &domain.AppSettings{}})
	if r := env.do(roleFullB, "PUT", "/api/v1/app?id="+appID, string(b)); r.Success {
		t.Errorf("B switches A's API off: %s", r.Body)
	}
	if s := detail(roleFull).Settings.OpenAIAPIBotSettings; !s.IsEnabled || s.SecretKey != key {
		t.Fatalf("changed by a refused request: enabled=%v", s.IsEnabled)
	}

	// reset: another key, the switch stays; a stale page is told
	key2, r := reset(roleFull2, A)
	if !r.Success || key2 == key || key2 == "" {
		t.Fatalf("second reset: %s", r.Body)
	}
	if r := save(roleFull, true, key); r.Success {
		t.Error("a page with the old key saves")
	}
	if s := detail(roleFull).Settings.OpenAIAPIBotSettings; !s.IsEnabled || s.SecretKey != key2 {
		t.Fatalf("after the reset: enabled=%v, new key %v", s.IsEnabled, s.SecretKey == key2)
	}
	if r := save(roleFull, false, ""); !r.Success {
		t.Fatalf("switch off: %s", r.Body)
	}
	if s := detail(roleFull).Settings.OpenAIAPIBotSettings; s.IsEnabled || s.SecretKey != key2 {
		t.Fatalf("switched off: enabled=%v, key kept %v", s.IsEnabled, s.SecretKey == key2)
	}

	// settings refused for another app are not logged either
	webID := read(env.do(roleFull, "GET", "/api/v1/app/detail?kb_id="+A+"&type=1", "")).ID
	b, _ = json.Marshal(domain.UpdateAppReq{KbID: A, Settings: &domain.AppSettings{
		OpenAIAPIBotSettings: domain.OpenAIAPIBotSettings{IsEnabled: true, SecretKey: "typed-in-key"}}})
	if r := env.do(roleFull, "PUT", "/api/v1/app?id="+webID, string(b)); r.Success {
		t.Errorf("API settings saved for the web app: %s", r.Body)
	}

	text := logs.String()
	if !strings.Contains(text, "openai bot key reset") {
		t.Fatal("logs not captured")
	}
	for name, s := range map[string]string{"key": key, "new key": key2, "typed-in key": "typed-in-key", "token": token} {
		if strings.Contains(text, s) {
			t.Errorf("the %s is in the logs", name)
		}
	}
}
