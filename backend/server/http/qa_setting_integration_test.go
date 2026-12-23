//go:build integration

package http_test

import (
	"encoding/json"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/chaitin/panda-wiki/domain"
	v1 "github.com/chaitin/panda-wiki/handler/v1"
	pgrepo "github.com/chaitin/panda-wiki/repo/pg"
	"github.com/chaitin/panda-wiki/usecase"
)

func newQASettingEnv(t *testing.T) *deptEnv {
	env := newDeptEnv(t)
	qa := usecase.NewQASettingUsecase(pgrepo.NewKnowledgeBaseRepository(env.db, env.cfg, env.logger, nil),
		pgrepo.NewBlockWordRepo(env.db, env.logger), pgrepo.NewPromptRepo(env.db, env.logger), env.logger)
	v1.NewQASettingHandler(env.e, env.base, env.logger, env.auth, qa)
	t.Cleanup(func() { env.db.Where("kb_id IN ?", []string{env.kbA, env.kbB}).Delete(&domain.Setting{}) })
	return env
}

func asJSON(v any) string {
	b, _ := json.Marshal(v)
	return string(b)
}

// The block words and prompts API through the real routes and permission
// checks of the admin console: full control of that knowledge base only.
func TestIntegrationQASettingPermissions(t *testing.T) {
	env := newQASettingEnv(t)
	type call struct{ method, target, body string }
	calls := func(kb string) []call {
		return []call{
			{http.MethodPost, "/api/pro/v1/block", asJSON(map[string]any{"kb_id": kb, "block_words": []string{"词"}})},
			{http.MethodGet, "/api/pro/v1/block?kb_id=" + kb, ""},
			{http.MethodPut, "/api/pro/v1/prompt", asJSON(map[string]any{"kb_id": kb, "content": "自定义"})},
			{http.MethodGet, "/api/pro/v1/prompt?kb_id=" + kb, ""},
		}
	}
	for _, c := range calls(env.kbA) {
		for _, role := range []string{roleDoc, roleData, roleFullB, roleNoKB} {
			if r := env.do(role, c.method, c.target, c.body); r.Code != http.StatusForbidden {
				t.Errorf("%s %s %s: %d %s", role, c.method, c.target, r.Code, r.Body)
			}
		}
		if r := env.do("", c.method, c.target, c.body); r.Code != http.StatusUnauthorized {
			t.Errorf("anonymous %s %s: %d", c.method, c.target, r.Code)
		}
	}
	var rows int64
	env.must(env.db.Model(&domain.Setting{}).Where("kb_id = ?", env.kbA).Count(&rows).Error)
	if rows != 0 {
		t.Fatalf("refused requests stored %d settings", rows)
	}
	for _, role := range []string{roleFull, roleAdmin} {
		for _, c := range calls(env.kbA) {
			if r := env.do(role, c.method, c.target, c.body); !r.Success {
				t.Errorf("%s %s %s: %d %s", role, c.method, c.target, r.Code, r.Body)
			}
		}
	}
	// an administrator passes the permission check for any id: nothing is
	// stored for one that is not a knowledge base
	missing := "no-kb-" + uuid.NewString()
	t.Cleanup(func() { env.db.Where("kb_id = ?", missing).Delete(&domain.Setting{}) })
	for _, c := range calls(missing) {
		if c.method == http.MethodGet {
			continue
		}
		if r := env.do(roleAdmin, c.method, c.target, c.body); r.Success {
			t.Errorf("admin %s %s for a missing knowledge base: %s", c.method, c.target, r.Body)
		}
	}
	env.must(env.db.Model(&domain.Setting{}).Where("kb_id = ?", missing).Count(&rows).Error)
	if rows != 0 {
		t.Fatalf("%d settings of a missing knowledge base", rows)
	}
}

func TestIntegrationBlockWordsAPI(t *testing.T) {
	env := newQASettingEnv(t)
	read := func(kb, role string) []string {
		t.Helper()
		r := env.do(role, http.MethodGet, "/api/pro/v1/block?kb_id="+kb, "")
		var got domain.BlockWordsResp
		if !r.Success || json.Unmarshal(r.Data, &got) != nil || got.Words == nil {
			t.Fatalf("read: %d %s", r.Code, r.Body)
		}
		return got.Words
	}
	save := func(body string) (deptResp, []string) {
		t.Helper()
		r := env.do(roleFull, http.MethodPost, "/api/pro/v1/block", body)
		var got domain.BlockWordsResp
		_ = json.Unmarshal(r.Data, &got)
		return r, got.Words
	}

	if got := read(env.kbA, roleFull); len(got) != 0 {
		t.Fatalf("no list saved: %v", got)
	}
	r, got := save(asJSON(map[string]any{"kb_id": env.kbA, "block_words": []string{" 甲 ", "", "乙\n丙", "甲", "Abc", "abc"}}))
	want := []string{"甲", "乙", "丙", "Abc", "abc"}
	if !r.Success || !slices.Equal(got, want) || !slices.Equal(read(env.kbA, roleFull), want) {
		t.Fatalf("saved %v, read %v: %s", got, read(env.kbA, roleFull), r.Body)
	}
	if got := read(env.kbB, roleFullB); len(got) != 0 {
		t.Fatalf("another knowledge base got the list: %v", got)
	}

	// refused, with the reason, and the stored list stays
	many := make([]string, 0, domain.MaxBlockWords+1)
	for range domain.MaxBlockWords + 1 {
		many = append(many, uuid.NewString())
	}
	for name, tc := range map[string]struct{ body, want string }{
		"too long":   {asJSON(map[string]any{"kb_id": env.kbA, "block_words": []string{strings.Repeat("长", domain.MaxBlockWordLength+1)}}), "每个词最多 50 个字"},
		"too many":   {asJSON(map[string]any{"kb_id": env.kbA, "block_words": many}), "敏感词最多 1000 个"},
		"no list":    {asJSON(map[string]any{"kb_id": env.kbA}), "validate request failed"},
		"null":       {`{"kb_id":"` + env.kbA + `","block_words":null}`, "validate request failed"},
		"not a list": {`{"kb_id":"` + env.kbA + `","block_words":"甲"}`, "invalid request"},
	} {
		if r, _ := save(tc.body); r.Success || !strings.Contains(r.Message, tc.want) {
			t.Errorf("%s: %d %s", name, r.Code, r.Body)
		}
	}
	if got := read(env.kbA, roleFull); !slices.Equal(got, want) {
		t.Fatalf("a refused list changed the stored one: %v", got)
	}

	// an empty list clears it
	for _, empty := range []string{`[]`, `[""," \n "]`} {
		save(asJSON(map[string]any{"kb_id": env.kbA, "block_words": []string{"甲"}}))
		if r, got := save(`{"kb_id":"` + env.kbA + `","block_words":` + empty + `}`); !r.Success || len(got) != 0 || len(read(env.kbA, roleFull)) != 0 {
			t.Fatalf("clearing with %s: %s, read %v", empty, r.Body, read(env.kbA, roleFull))
		}
	}
}

func TestIntegrationPromptAPI(t *testing.T) {
	env := newQASettingEnv(t)
	decode := func(r deptResp) domain.Prompt {
		t.Helper()
		var got domain.Prompt
		if !r.Success || json.Unmarshal(r.Data, &got) != nil {
			t.Fatalf("%d %s", r.Code, r.Body)
		}
		return got
	}
	read := func() domain.Prompt {
		t.Helper()
		return decode(env.do(roleFull, http.MethodGet, "/api/pro/v1/prompt?kb_id="+env.kbA, ""))
	}
	put := func(fields map[string]any) deptResp {
		t.Helper()
		fields["kb_id"] = env.kbA
		return env.do(roleFull, http.MethodPut, "/api/pro/v1/prompt", asJSON(fields))
	}
	builtIn := domain.DefaultPromptSetting()
	builtIn.Content, builtIn.SummaryContent = strings.TrimSpace(domain.SystemDefaultPrompt), domain.SystemDefaultSummaryPrompt

	if got := read(); got != builtIn {
		t.Fatalf("never saved: %+v", got)
	}
	custom := domain.Prompt{Content: "第一行\n问题 {{.Question}} 文档 {{ .Documents }} 日期 {{.CurrentDate}} {{\"{{\"}}", SummaryContent: "摘要 {{ 原样",
		EnablePresetAutoLanguage: true, EnablePresetReference: true}
	if got := decode(put(map[string]any{"content": custom.Content, "summary_content": custom.SummaryContent, "enable_preset": false,
		"enable_preset_auto_language": true, "enable_preset_general_info": false, "enable_preset_reference": true})); got != custom || read() != custom {
		t.Fatalf("saved %+v, read %+v", got, read())
	}

	// refused, with the place and the way to write it, and the stored
	// prompts stay
	for name, tc := range map[string]struct {
		fields map[string]any
		want   []string
	}{
		"does not parse":   {map[string]any{"content": "第一行\n第二行 {{ 没有结束"}, []string{"第 2 行", "{{.Question}}"}},
		"unknown variable": {map[string]any{"content": "第一行\n第二行 {{.Name}}"}, []string{"第 2 行", "{{.Name}}"}},
		"function":         {map[string]any{"content": "{{index .Question 9}}"}, []string{"第 1 行"}},
		"loop":             {map[string]any{"content": "{{range .Question}}x{{end}}"}, []string{"第 1 行"}},
		"nothing left":     {map[string]any{"content": "{{/* 注释 */}}"}, []string{"提示词"}},
		"too long":         {map[string]any{"content": strings.Repeat("长", domain.MaxSystemPromptLength+1)}, []string{"最多 10000 个字"}},
		"summary too long": {map[string]any{"summary_content": strings.Repeat("长", domain.MaxSummaryPromptLength+1)}, []string{"摘要", "最多 5000 个字"}},
		// also while the switches are used instead of the text
		"preset": {map[string]any{"content": "{{.Name}}", "enable_preset": true}, []string{"{{.Name}}"}},
	} {
		r := put(tc.fields)
		for _, want := range tc.want {
			if r.Success || !strings.Contains(r.Message, want) {
				t.Errorf("%s: want %q: %d %s", name, want, r.Code, r.Body)
			}
		}
	}
	if got := read(); got != custom {
		t.Fatalf("a refused prompt changed the stored one: %+v", got)
	}

	// empty, blank or the built-in text itself: the default applies, and
	// nothing is stored that would keep it when the built-in text changes
	for name, fields := range map[string]map[string]any{
		"empty":    {"content": "", "summary_content": ""},
		"blank":    {"content": " \n ", "summary_content": "\t"},
		"built-in": {"content": builtIn.Content, "summary_content": builtIn.SummaryContent},
		"left out": {},
	} {
		put(map[string]any{"content": "自定义", "summary_content": "自定义"})
		if got := decode(put(fields)); got != builtIn {
			t.Errorf("%s: %+v", name, got)
		}
		var stored domain.Setting
		env.must(env.db.Where(map[string]any{"kb_id": env.kbA, "key": domain.SettingKeySystemPrompt}).First(&stored).Error)
		var raw domain.Prompt
		env.must(json.Unmarshal(stored.Value, &raw))
		if raw.Content != "" || raw.SummaryContent != "" {
			t.Errorf("%s: stored %s", name, stored.Value)
		}
	}
}
