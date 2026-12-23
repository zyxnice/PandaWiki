package usecase

import (
	"regexp"
	"strings"
)

// Flowcharts in the body of a contribution.
//
// The review shows their code as text; a published page draws them, and
// mermaid loads images and styles before anything can be cleaned up. It
// rewrites the code first and knows many ways to write an image, so its
// syntax is not followed here: whatever could name an address, load one or
// hide one is refused in the code itself, wherever it stands. A flowchart
// the original already has, unchanged, is not looked at.

const (
	// mermaidGap: what may stand inside an address without ending it (a
	// browser leaves out tabs and line breaks, mermaid some semicolons)
	mermaidGap    = `[\t\n;]*`
	mermaidThemes = `(?:default|base|dark|forest|neutral)`
)

var (
	// placeholders mermaid itself turns back into entities at the end
	mermaidPlaceholders = strings.NewReplacer("ﬂ°°", "&#", "ﬂ°", "&", "¶ß", ";")

	// the configuration accepted: a theme, and a title in the front matter
	mermaidFrontLine = regexp.MustCompile(`^[ \t]*(?:---|title:.*|config:|theme: *["']?` + mermaidThemes + `["']?)?[ \t]*$`)
	mermaidThemeInit = regexp.MustCompile(`%%\{\s*init(?:ialize)?\s*:\s*\{\s*["']theme["']\s*:\s*["']` + mermaidThemes + `["']\s*\}\s*\}%%`)
	mermaidConfig    = regexp.MustCompile(`%\{|\}%%`)

	// removed before the rules below are applied: line breaks in labels,
	// annotations (<<interface>>, <<接口>>) and the slanted shapes [\x\]
	// [\x/] [/x\]
	mermaidPlain = regexp.MustCompile(`(?i)</?br\s*/?>|<<\s*(?:[^<>=/\s]+\s+)*[^<>=/\s]+\s*>>`)
	mermaidSlant = strings.NewReplacer(`[\`, "[", `\]`, "]")

	mermaidRules = []struct {
		re  *regexp.Regexp
		why string
	}{
		// "//" and what follows where an address may start, also after a
		// scheme; http: and https: without "//" before a host, which
		// browsers accept too, or as the value of a quoted key
		{regexp.MustCompile(`(?i)(?:^|[^\pL\pN_/])/` + mermaidGap + `/[/\t\n;]*[^\s/;]` +
			`|\bhttps?:` + mermaidGap + `/?` + mermaidGap + `(?:[^\s/"'<>|()\[\]{},]*[.%。．｡][\pL\pN]|0x|\d{6}|\[[0-9a-f]*:)` +
			`|["']\s*:\s*["']\s*https?:\S`),
			"流程图里不能有外部地址，请把链接写到流程图外面的正文里"},
		{regexp.MustCompile(`(?i)(?:^|[^\pL\pN_-])url\(\s*[^\s)]|image-set|@import`),
			"流程图里不能用 url()、image-set、@import 加载内容，请删除"},
		{regexp.MustCompile(`(?i)<(?:/[a-z]|!--|(?:style|script)\b|[a-z][\w:-]*(?:\s*>|\s*/|\s[^>]*=))`),
			"流程图的文字里不能用 HTML 标签，请删除；换行可以写 <br>，小于号后面请加空格"},
		{regexp.MustCompile(`\\`),
			"流程图里不能用反斜杠，请删除；换行请写 <br>，样式里的 \\, 请改成空格"},
	}
	// an image node: @{ img: "address" }. Only an uploaded file fits, and
	// that must be in the original like any other (contributeRefs.files).
	mermaidImage = regexp.MustCompile(`(?i)\bimg["']?\s*:\s*(["']?/[\w.])?`)
)

// addFlow notes the code of a flowchart.
func (r *contributeRefs) addFlow(code string) {
	code = strings.NewReplacer("\r\n", "\n", "\r", "\n").Replace(code)
	if code = strings.TrimFunc(code, jsSpace); code != "" {
		r.flows[code] = true
	}
}

// flowProblems explains, naming the passage, what the code of a flowchart
// may not contain.
func flowProblems(code string) []string {
	var out []string
	refuse := func(text string, at int, why string) {
		out = append(out, "「"+flowPassage(text, at)+"」"+why)
	}
	const config = "流程图的配置只支持标题 title 和主题 theme（default、base、dark、forest、neutral），请删除其他配置"
	if strings.HasPrefix(code, "---") {
		// up to the last line of dashes: which one ends the front matter
		// depends on the indentation
		lines, last := strings.Split(code, "\n"), 0
		for i, line := range lines {
			if strings.TrimFunc(line, jsSpace) == "---" {
				last = i
			}
		}
		for _, line := range lines[:last] {
			if !mermaidFrontLine.MatchString(line) {
				refuse(line, 0, config)
				break
			}
		}
	}
	// mermaid reads the configuration before it decodes anything, and joins
	// what is left around it
	text := decodeMermaid(mermaidPlaceholders.Replace(mermaidThemeInit.ReplaceAllString(code, "")))
	if m := mermaidConfig.FindStringIndex(text); m != nil {
		refuse(text, m[0], config)
	}
	// mermaid leaves out some semicolons: the code is read without them too
	views := []string{text}
	if strings.IndexByte(text, ';') >= 0 {
		views = append(views, decodeMermaid(strings.ReplaceAll(text, ";", "")))
	}
	for i := range views {
		views[i] = mermaidSlant.Replace(mermaidPlain.ReplaceAllString(views[i], " "))
	}
	for _, rule := range mermaidRules {
		for _, view := range views {
			if m := rule.re.FindStringIndex(view); m != nil {
				refuse(view, m[0], rule.why)
				break
			}
		}
	}
	if strings.Contains(text, "@{") {
		for _, m := range mermaidImage.FindAllStringSubmatchIndex(text, -1) {
			if m[2] < 0 {
				refuse(text, m[0], "流程图里不能新增图片，只能用原文里已有的站内图片")
				break
			}
		}
	}
	return out
}

// flowPassage is the line of text at offset at, shortened around it and
// without the markers of a quote.
func flowPassage(text string, at int) string {
	from := strings.LastIndexByte(text[:at], '\n') + 1
	line, _, _ := strings.Cut(text[from:], "\n")
	const before, most = 20, 60
	if head := []rune(text[from:at]); len(head) > before {
		line = "…" + string(head[len(head)-before:]) + line[at-from:]
	}
	if r := []rune(line); len(r) > most {
		line = string(r[:most]) + "…"
	}
	return strings.Trim(line, " \t>")
}
