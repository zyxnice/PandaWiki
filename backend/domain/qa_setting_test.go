package domain

import (
	"errors"
	"strings"
	"testing"

	"github.com/cloudwego/eino/schema"
)

func TestNormalizeBlockWords(t *testing.T) {
	got, err := NormalizeBlockWords([]string{" 甲 ", "", "  ", "乙\r\n丙\n\n甲", "ABC", "abc", "ＡＢＣ", "a b", "乙"})
	if err != nil {
		t.Fatal(err)
	}
	// trimmed, lines split, empty and repeated ones dropped, order kept;
	// case and width are part of the word
	if want := "甲|乙|丙|ABC|abc|ＡＢＣ|a b"; strings.Join(got, "|") != want {
		t.Fatalf("got %q, want %q", strings.Join(got, "|"), want)
	}
	for _, empty := range [][]string{nil, {}, {" ", "\n"}} {
		if got, err := NormalizeBlockWords(empty); err != nil || len(got) != 0 {
			t.Fatalf("%q: %q %v", empty, got, err)
		}
	}

	var refused *QASettingError
	if _, err := NormalizeBlockWords([]string{strings.Repeat("字", MaxBlockWordLength)}); err != nil {
		t.Fatalf("longest word: %v", err)
	}
	if _, err := NormalizeBlockWords([]string{strings.Repeat("字", MaxBlockWordLength+1)}); !errors.As(err, &refused) || !strings.Contains(refused.Message, "51 个字") {
		t.Fatalf("too long: %v", err)
	}
	many := make([]string, 0, MaxBlockWords+1)
	for i := range MaxBlockWords {
		many = append(many, "词"+strings.Repeat("x", i%40)+string(rune('一'+i)))
	}
	if got, err := NormalizeBlockWords(append(many, many...)); err != nil || len(got) != MaxBlockWords {
		t.Fatalf("largest list: %d %v", len(got), err)
	}
	if _, err := NormalizeBlockWords(append(many, "再来一个")); !errors.As(err, &refused) || !strings.Contains(refused.Message, "1000 个") {
		t.Fatalf("too many: %v", err)
	}
}

// The settings page says it: words in single braces are not replaced, also
// those of the default prompt, only the variables in double braces are.
func TestPromptSingleBracesAreText(t *testing.T) {
	render := func(content string) string {
		t.Helper()
		got, err := schema.SystemMessage(content).Format(t.Context(), PromptVars("2026-01-02", "怎么请假", "请假流程"), schema.GoTemplate)
		if err != nil || len(got) != 1 {
			t.Fatalf("%d messages, %v", len(got), err)
		}
		return got[0].Content
	}
	if !strings.Contains(SystemDefaultPrompt, "{用户的问题}") || !strings.Contains(SystemDefaultPrompt, "{文档内容}") {
		t.Fatal("the settings page names {用户的问题} and {文档内容} of the default prompt")
	}
	if got := render(SystemDefaultPrompt); got != SystemDefaultPrompt {
		t.Errorf("the default prompt was changed: %s", got)
	}
	if got := render("{用户的问题} {{.Question}} {文档内容} {{.Documents}} {{.CurrentDate}}"); got != "{用户的问题} 怎么请假 {文档内容} 请假流程 2026-01-02" {
		t.Errorf("got %s", got)
	}
}

func TestCheckSystemPrompt(t *testing.T) {
	for name, content := range map[string]string{
		"built-in":      SystemDefaultPrompt,
		"plain":         "你是助手，用 {变量} 和 }} 也可以",
		"variables":     "问题：{{.Question}}\n文档：{{- .Documents -}}\n日期 {{ .CurrentDate }}",
		"literal":       `要原样写 {{"{{"}}name}} 和 {{` + "`{{x}}`" + `}}`,
		"comment":       "你是助手{{/* 说明 */}}",
		"leading lines": "\n\n你是助手",
	} {
		if err := CheckSystemPrompt(content); err != nil {
			t.Errorf("%s: %v", name, err)
		}
	}
	for name, tc := range map[string]struct{ content, want string }{
		"unclosed":         {"第一行\n第二行 {{.Question", "第 2 行"},
		"stray braces":     {"你是助手\n\n回答 {{用户名}} 的问题", "第 3 行"},
		"unknown variable": {"你是助手\n你好 {{.UserName}}", "第 2 行第 6 个字附近不支持 {{.UserName}}"},
		"nested field":     {"{{.Question.Foo}}", "不支持 {{.Question.Foo}}"},
		"function":         {`{{printf "%1000000d" 1}}`, "不支持 {{printf"},
		"pipeline":         {`{{.Question | len}}`, "不支持"},
		"variable":         {`{{$x := .Question}}{{$x}}`, "不支持"},
		"range":            {"好\n{{range .Documents}}x{{end}}", "第 2 行"},
		"endless range":    {"{{range 1000000000}}x{{end}}", "不支持 {{range"},
		"if":               {"{{if .Documents}}有{{end}}", "不支持 {{if"},
		"with":             {"{{with .Documents}}有{{end}}", "不支持 {{with"},
		"template":         {`{{template "x"}}`, "不支持 {{template"},
		"define":           {`你好{{define "x"}}y{{end}}`, "不支持 {{define}}"},
		"only a comment":   {"{{/* 说明 */}}", "没有内容"},
		"dot":              {"{{.}}", "不支持 {{.}}"},
	} {
		err := CheckSystemPrompt(tc.content)
		var refused *QASettingError
		if !errors.As(err, &refused) || !strings.Contains(refused.Message, tc.want) {
			t.Errorf("%s: got %v, want %q", name, err, tc.want)
		}
	}
}
