package domain

import (
	"context"
	"regexp"
	"strings"
	"text/template"
	"text/template/parse"
	"unicode/utf8"

	"github.com/cloudwego/eino/schema"
)

// Longest prompts that can be saved, in characters.
const (
	MaxSystemPromptLength  = 10000
	MaxSummaryPromptLength = 5000
)

type Prompt struct {
	Content                  string `json:"content"`                     // 智能问答提示词（自定义），按模板解析；没有自定义时是默认提示词
	SummaryContent           string `json:"summary_content"`             // 智能摘要提示词，原样发送给模型；没有自定义时是默认提示词
	EnablePreset             bool   `json:"enable_preset"`               // true：智能问答用下面几个开关组合的提示词，不用 content
	EnablePresetAutoLanguage bool   `json:"enable_preset_auto_language"` // 允许AI自动匹配用户提问的语言进行回复
	EnablePresetGeneralInfo  bool   `json:"enable_preset_general_info"`  // 允许AI结合通用知识进行补充回答
	EnablePresetReference    bool   `json:"enable_preset_reference"`     // 在回答中显示引用来源
}

// DefaultPromptSetting is the setting of a knowledge base that never saved
// one: no custom text (the defaults apply), and the switches as the admin
// console shows them.
func DefaultPromptSetting() Prompt {
	return Prompt{EnablePresetAutoLanguage: true, EnablePresetGeneralInfo: true, EnablePresetReference: true}
}

// GetPromptReq reads the prompts of a knowledge base.
type GetPromptReq struct {
	KBID string `json:"kb_id" query:"kb_id" validate:"required"`
}

// UpdatePromptReq replaces the prompt setting of a knowledge base.
type UpdatePromptReq struct {
	KBID           string `json:"kb_id" validate:"required"`
	Content        string `json:"content"`         // 智能问答提示词，最多 10000 个字；空表示恢复默认
	SummaryContent string `json:"summary_content"` // 智能摘要提示词，最多 5000 个字；空表示恢复默认
	EnablePreset   bool   `json:"enable_preset"`   // 默认 false
	// 以下三个开关不传时为 true
	EnablePresetAutoLanguage *bool `json:"enable_preset_auto_language"`
	EnablePresetGeneralInfo  *bool `json:"enable_preset_general_info"`
	EnablePresetReference    *bool `json:"enable_preset_reference"`
}

// PromptVars are the values a question answering prompt can use.
func PromptVars(currentDate, question, documents string) map[string]any {
	return map[string]any{
		"CurrentDate": currentDate,
		"Question":    question,
		"Documents":   documents,
	}
}

const promptTemplateHint = "可用的变量只有 {{.Question}}、{{.Documents}}、{{.CurrentDate}}；要原样写出 {{ 请写成 {{\"{{\"}}"

var promptParseErrorRe = regexp.MustCompile(`(?s)^template: prompt:(\d+):(?:\d+:)?\s*(.*)$`)

// plainPromptAction: the action prints one of vars ({{.Question}}) or a
// constant ({{"{{"}}).
func plainPromptAction(n *parse.ActionNode, vars map[string]any) bool {
	if len(n.Pipe.Decl) != 0 || len(n.Pipe.Cmds) != 1 || len(n.Pipe.Cmds[0].Args) != 1 {
		return false
	}
	switch arg := n.Pipe.Cmds[0].Args[0].(type) {
	case *parse.StringNode:
		return true
	case *parse.FieldNode:
		if len(arg.Ident) != 1 {
			return false
		}
		_, ok := vars[arg.Ident[0]]
		return ok
	}
	return false
}

// CheckSystemPrompt reports whether content can be used as the question
// answering prompt, which is parsed as a template for every question. Only
// text and the variables of PromptVars are allowed: anything else (loops,
// functions, unknown names) could fail or run away while answering. The
// content is then really rendered, the way a question does it. The error
// says where the problem is.
func CheckSystemPrompt(content string) error {
	tmpl, err := template.New("prompt").Option("missingkey=error").Parse(content)
	if err != nil {
		if m := promptParseErrorRe.FindStringSubmatch(err.Error()); m != nil {
			return qaSettingErrorf("提示词第 %s 行的模板写法有误（%s）。%s", m[1], m[2], promptTemplateHint)
		}
		return qaSettingErrorf("提示词的模板写法有误（%s）。%s", err.Error(), promptTemplateHint)
	}
	refuse := func(node parse.Node) error {
		what, _, _ := strings.Cut(node.String(), "}}")
		what += "}}"
		before := content[:min(int(node.Position()), len(content))]
		line := strings.Count(before, "\n") + 1
		column := utf8.RuneCountInString(before[strings.LastIndex(before, "\n")+1:]) + 1
		return qaSettingErrorf("提示词第 %d 行第 %d 个字附近不支持 %s。%s", line, column, what, promptTemplateHint)
	}
	vars := PromptVars("2006-01-02", "问题", "文档")
	if tmpl.Tree != nil && tmpl.Root != nil {
		for _, node := range tmpl.Root.Nodes {
			switch n := node.(type) {
			case *parse.TextNode, *parse.CommentNode:
			case *parse.ActionNode:
				if !plainPromptAction(n, vars) {
					return refuse(n)
				}
			default: // if, range, with, template, ...
				return refuse(n)
			}
		}
	}
	if len(tmpl.Templates()) > 1 {
		return qaSettingErrorf("提示词不支持 {{define}}。%s", promptTemplateHint)
	}
	messages, err := schema.SystemMessage(content).Format(context.Background(), vars, schema.GoTemplate)
	if err != nil {
		return qaSettingErrorf("提示词试渲染失败（%s）。%s", err.Error(), promptTemplateHint)
	}
	if len(messages) == 0 || strings.TrimSpace(messages[0].Content) == "" {
		return qaSettingErrorf("提示词渲染后没有内容。要恢复默认提示词，请清空后保存")
	}
	return nil
}
