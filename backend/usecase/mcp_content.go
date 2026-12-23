package usecase

import (
	"fmt"
	"sort"
	"strings"

	xhtml "golang.org/x/net/html"

	"github.com/chaitin/panda-wiki/domain"
)

// Checks on document bodies written through MCP.
//
// Bodies are rendered by the TipTap editor (@ctzhian/tiptap) both in the
// admin console and on the public site: HTML is parsed into the editor's
// schema, Markdown is turned into HTML by the editor's Markdown extension
// first, so HTML inside Markdown takes the same path (Markdown:
// mcp_content_markdown.go). The schema drops
// unknown tags and attributes, but some of its nodes copy attribute values
// as they are into the page (iframe src, link href, image src, video and
// audio src, style), so a body written by a model is checked before it is
// stored. Nothing is ever removed or rewritten: a body with anything not
// allowed is refused as a whole, naming each place (line and what).
//
// Allowed: the tags the editor produces (mcpAllowedTags) with any attribute
// except event handlers (on*) and srcdoc; URLs in attribute values and in
// Markdown links must not use javascript:, vbscript: or data: other than
// raster images; style values must be plain declarations (no url(),
// expression(), @import, escapes or comments); iframe only as the editor
// writes it (http/https src and the editor's own attributes); input only
// as a task-list checkbox. Anything else (script, style elements, object,
// embed, svg, math, form, base, meta, link, unknown tags...) is refused.
//
// What the body already had before the write does not count: only
// findings the new body has more of than the old one are reported, so a
// small edit of an old document is not refused for content it did not
// touch.

// mcpAllowedTags: what the editor writes (StarterKit, tables, task lists,
// details, highlight, sub/sup, images, attachments, video, audio, iframe,
// alerts, flip grids, math, flowcharts) and plain formatting with the same
// meaning.
var mcpAllowedTags = map[string]bool{
	"a": true, "abbr": true, "audio": true, "b": true, "blockquote": true, "br": true,
	"caption": true, "cite": true, "code": true, "col": true, "colgroup": true,
	"dd": true, "del": true, "details": true, "dfn": true, "div": true, "dl": true, "dt": true,
	"em": true, "figcaption": true, "figure": true,
	"h1": true, "h2": true, "h3": true, "h4": true, "h5": true, "h6": true, "hr": true,
	"i": true, "iframe": true, "img": true, "input": true, "ins": true, "kbd": true,
	"label": true, "li": true, "mark": true, "ol": true, "p": true, "pre": true, "q": true,
	"s": true, "samp": true, "small": true, "source": true, "span": true, "strike": true,
	"strong": true, "sub": true, "summary": true, "sup": true,
	"table": true, "tbody": true, "td": true, "tfoot": true, "th": true, "thead": true,
	"time": true, "tr": true, "u": true, "ul": true, "var": true, "video": true, "wbr": true,
}

// mcpIframeAttrs: the attributes the editor's iframe node writes or reads.
var mcpIframeAttrs = map[string]bool{
	"src": true, "width": true, "height": true, "class": true, "data-type": true,
	"data-align": true, "align": true, "frameborder": true, "allowfullscreen": true,
	"autoplay": true, "loop": true,
}

// mcpInputAttrs: a task-list checkbox (<input type="checkbox" checked>).
var mcpInputAttrs = map[string]bool{"type": true, "checked": true, "disabled": true}

// mcpDataImageTypes: the only data: URLs allowed (raster images).
var mcpDataImageTypes = map[string]bool{
	"image/png": true, "image/jpeg": true, "image/jpg": true, "image/gif": true,
	"image/webp": true, "image/bmp": true, "image/avif": true,
}

// mcpRawTextTags: elements whose content the tokenizer returns as one text
// token; the content is part of what is compared with the old body.
var mcpRawTextTags = map[string]bool{
	"script": true, "style": true, "textarea": true, "title": true, "xmp": true,
	"iframe": true, "noembed": true, "noframes": true, "noscript": true, "plaintext": true,
}

// mcpFrameTags: elements that load another page, with the attribute that
// names it.
var mcpFrameTags = map[string]string{"iframe": "src", "frame": "src", "embed": "src", "object": "data"}

// mcpMaxFindings: a body with more findings than this is refused without
// comparing with the old body (and without keeping them all in memory).
const mcpMaxFindings = 10000

// MCPContentRules is the summary of the checks for tool descriptions.
const MCPContentRules = "正文写入检查（发现不允许的内容时整次拒绝，不会删改任何内容）：" +
	"只允许编辑器会生成的标签（p、h1-h6、ul/ol/li、table 系列、a、img、video、audio、iframe、pre/code、blockquote、div、span、details/summary、strong/em/u/s/mark/sub/sup 等）；" +
	"禁止 script、style 元素、object、embed、svg、math、form、base、meta、link 及其他标签；禁止 on 开头的事件属性和 srcdoc；" +
	"链接和资源地址不能用 javascript:、vbscript:，data: 只允许 png/jpeg/gif/webp/bmp/avif 图片；" +
	"style 属性只能是普通样式，不能含 url()、expression()、@import、反斜杠或注释；" +
	"iframe 只能是编辑器生成的形式（src 为 http/https，属性限 width、height、class、data-type、data-align、align、frameborder、allowfullscreen、autoplay、loop）；" +
	"input 只能是任务列表的 checkbox；流程图（mermaid 代码块和 data-code）不能有 click 回调、javascript: 或危险的 data: 地址，不能改安全设置，链接只能是 http/https。" +
	"Markdown 里的 HTML 和链接按同一套规则检查。顶格、有结束标记、不在列表或引用里的 ``` 或 ~~~ 代码块完全不检查；" +
	"其他代码（行内代码、缩进代码、列表或引用里的代码块）只拒绝加载非 http/https 地址的 iframe、embed、object 和 javascript:、vbscript:、data:text/html 地址，这类示例请放进顶格的代码块。" +
	"原文里已有、这次没有改动的内容不受影响。"

// MCPContentFinding is one thing not allowed in a body.
type MCPContentFinding struct {
	// Line: 1-based line of the body where it starts
	Line int
	// What: what is not allowed, in Chinese
	What string
	// key identifies the finding in an old and a new body
	key string
	// rawText: found on an element whose content is raw text (script,
	// style...); the content is added to key
	rawText bool
	// always: reported even if the old body had it too (the body could
	// not be checked at all)
	always bool
	// soft: found where the editor may or may not show it as code (only
	// what is harmful anywhere is reported there, see harmfulTag)
	soft bool
}

// mcpTooMany is the finding of a body with more than mcpMaxFindings.
var mcpTooMany = MCPContentFinding{Line: 1, always: true, key: "too-many",
	What: fmt.Sprintf("不允许的内容超过 %d 处，无法逐一列出；请先改正后再写入", mcpMaxFindings)}

func (f MCPContentFinding) String() string { return fmt.Sprintf("第 %d 行：%s", f.Line, f.What) }

// CheckMCPContent returns what newBody has that is not allowed and that
// oldBody did not already have in a place of the same kind (empty: newBody
// may be stored). markdown selects the Markdown rules (content type "md"),
// HTML otherwise.
//
// A finding of the old body excuses the same finding of the new one where
// it was outside code, or where both are in code (soft); what was code
// and no longer is (an example moved out of a code block) is new.
func CheckMCPContent(markdown bool, oldBody, newBody string) []MCPContentFinding {
	found := scanMCPContent(markdown, newBody)
	if len(found) == 0 {
		return nil
	}
	for _, f := range found {
		if f.always {
			return []MCPContentFinding{f}
		}
	}
	had := map[string]int{}     // outside code
	hadSoft := map[string]int{} // in code
	for _, f := range scanMCPContent(markdown, oldBody) {
		if f.soft {
			hadSoft[f.key]++
		} else {
			had[f.key]++
		}
	}
	var out []MCPContentFinding
	for _, f := range found {
		switch {
		case f.soft && hadSoft[f.key] > 0:
			hadSoft[f.key]--
		case had[f.key] > 0:
			had[f.key]--
		default:
			out = append(out, f)
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].Line < out[j].Line })
	return out
}

func scanMCPContent(markdown bool, body string) []MCPContentFinding {
	if body == "" {
		return nil
	}
	if markdown {
		return scanMCPMarkdown(body)
	}
	return scanMCPHTML(body)
}

type lineIndex []int // byte offsets of the line breaks

func newLineIndex(s string) lineIndex {
	idx := make(lineIndex, 0, strings.Count(s, "\n"))
	for i := 0; i < len(s); i++ {
		if s[i] == '\n' {
			idx = append(idx, i)
		}
	}
	return idx
}

func (l lineIndex) line(offset int) int {
	return sort.SearchInts(l, offset) + 1
}

// scanMCPHTML tokenizes body as a browser would (case, entities, unquoted
// attributes) and reports every tag or attribute not allowed.
func scanMCPHTML(body string) []MCPContentFinding { return scanHTML(body, false) }

// scanHTML: scanMCPHTML; soft: only what is harmful (harmfulTag).
func scanHTML(body string, soft bool) []MCPContentFinding {
	lines := newLineIndex(body)
	z := xhtml.NewTokenizer(strings.NewReader(body))
	var out []MCPContentFinding
	offset := 0
	// the finding of a raw-text element whose text follows
	rawFinding := -1
	for {
		tt := z.Next()
		if tt == xhtml.ErrorToken {
			return out
		}
		raw := string(z.Raw())
		at := offset
		offset += len(raw)
		if tt == xhtml.TextToken && rawFinding >= 0 {
			out[rawFinding].key += raw
		}
		rawFinding = -1
		if tt != xhtml.StartTagToken && tt != xhtml.SelfClosingTagToken {
			continue
		}
		fs := checkTag(z, raw, lines.line(at), soft)
		out = append(out, fs...)
		if len(out) > mcpMaxFindings {
			return []MCPContentFinding{mcpTooMany}
		}
		if len(fs) > 0 && fs[len(fs)-1].rawText {
			rawFinding = len(out) - 1
		}
	}
}

// checkTag reports what is not allowed in the start tag z has just read
// (raw: its source). soft: only what is harmful wherever it ends up
// (harmfulTag), for text the editor may or may not show as code.
func checkTag(z *xhtml.Tokenizer, raw string, line int, soft bool) []MCPContentFinding {
	name, hasAttr := z.TagName()
	tag := string(name)
	var attrs [][2]string
	for hasAttr {
		var k, v []byte
		k, v, hasAttr = z.TagAttr()
		attrs = append(attrs, [2]string{string(k), string(v)})
	}
	var out []MCPContentFinding
	add := func(what string) {
		out = append(out, MCPContentFinding{Line: line, What: what, key: "tag:" + raw, rawText: mcpRawTextTags[tag], soft: soft})
	}
	if soft {
		for _, why := range harmfulTag(tag, attrs) {
			add(why)
		}
		return out
	}
	if !mcpAllowedTags[tag] {
		add(fmt.Sprintf("不允许 <%s> 标签", tag))
		return out
	}
	for _, a := range attrs {
		k, v := a[0], a[1]
		switch {
		case strings.HasPrefix(k, "on"):
			add(fmt.Sprintf("<%s> 不允许事件属性 %s", tag, k))
		case k == "srcdoc":
			add(fmt.Sprintf("<%s> 不允许 srcdoc 属性", tag))
		case k == "style" && badStyle(v) != "":
			add(fmt.Sprintf("<%s> 的 style 不允许%s", tag, badStyle(v)))
		case tag == "iframe" && !mcpIframeAttrs[k]:
			add(fmt.Sprintf("<iframe> 不允许 %s 属性（只允许编辑器生成的形式）", k))
		case tag == "input" && !mcpInputAttrs[k]:
			add(fmt.Sprintf("<input> 不允许 %s 属性（只允许任务列表的勾选框）", k))
		default:
			if why := badURL(v); why != "" {
				add(fmt.Sprintf("<%s> 的 %s %s", tag, k, why))
			}
		}
		if k == "data-code" {
			// a flowchart (the editor's flow node draws it with mermaid)
			for _, why := range mermaidProblems(v) {
				add(fmt.Sprintf("<%s> 的 data-code（流程图）%s", tag, why))
			}
		}
	}
	switch tag {
	case "iframe":
		src, ok := attrValue(attrs, "src")
		if !ok || !httpURL(src) {
			add("<iframe> 的 src 必须是 http 或 https 地址")
		}
	case "input":
		if typ, _ := attrValue(attrs, "type"); !strings.EqualFold(strings.TrimSpace(typ), "checkbox") {
			add("<input> 只允许任务列表的勾选框（type=\"checkbox\"）")
		}
	}
	return out
}

// harmfulTag explains what in a tag runs code or loads a page wherever it
// is shown: an iframe, frame, embed or object loading anything but an
// http(s) address (or with srcdoc), a javascript:, vbscript: or
// data:text/html address in any attribute, and what a flowchart may not
// contain. Merely naming other tags or attributes (<script>, onclick) is
// not.
func harmfulTag(tag string, attrs [][2]string) []string {
	var out []string
	if attr, ok := mcpFrameTags[tag]; ok {
		if v, ok := attrValue(attrs, attr); ok && !httpURL(v) {
			out = append(out, fmt.Sprintf("<%s> 只能加载 http 或 https 地址", tag))
		}
		if _, ok := attrValue(attrs, "srcdoc"); ok {
			out = append(out, fmt.Sprintf("<%s> 不允许 srcdoc 属性", tag))
		}
	}
	for _, a := range attrs {
		if why := harmfulURL(a[1]); why != "" {
			out = append(out, fmt.Sprintf("<%s> 的 %s %s", tag, a[0], why))
		}
		if a[0] == "data-code" {
			for _, why := range mermaidProblems(a[1]) {
				out = append(out, fmt.Sprintf("<%s> 的 data-code（流程图）%s", tag, why))
			}
		}
	}
	return out
}

func attrValue(attrs [][2]string, name string) (string, bool) {
	for _, a := range attrs {
		if a[0] == name {
			return a[1], true
		}
	}
	return "", false
}

// normalizeURL is how a browser sees the scheme of an attribute value:
// leading and embedded ASCII whitespace and control characters are
// ignored, case does not matter.
func normalizeURL(v string) string {
	var b strings.Builder
	for _, r := range v {
		if r <= 0x20 || r == 0x7f {
			continue
		}
		b.WriteRune(r)
	}
	return strings.ToLower(b.String())
}

// badURL explains why v may not be used as an address ("" when it may).
func badURL(v string) string {
	u := normalizeURL(v)
	for _, scheme := range []string{"javascript:", "vbscript:", "livescript:"} {
		if strings.HasPrefix(u, scheme) {
			return "不能使用 " + scheme + " 地址"
		}
	}
	if rest, ok := strings.CutPrefix(u, "data:"); ok {
		mime := rest
		if i := strings.IndexAny(mime, ";,"); i >= 0 {
			mime = mime[:i]
		}
		if !mcpDataImageTypes[mime] {
			return "不能使用 data: 地址（只允许 png/jpeg/gif/webp/bmp/avif 图片）"
		}
	}
	return ""
}

// harmfulURL explains why v runs code or a page when followed ("" when
// it does not): javascript:, vbscript:, livescript: and data:text/html.
func harmfulURL(v string) string {
	u := normalizeURL(v)
	for _, scheme := range []string{"javascript:", "vbscript:", "livescript:", "data:text/html"} {
		if strings.HasPrefix(u, scheme) {
			return "不能使用 " + scheme + " 地址"
		}
	}
	return ""
}

func httpURL(v string) bool {
	u := normalizeURL(v)
	return strings.HasPrefix(u, "https://") || strings.HasPrefix(u, "http://")
}

// badStyle explains why a style attribute value is not allowed ("" when it
// is): the editor only writes plain declarations (colours, sizes,
// alignment), never URLs, expressions, imports, escapes or comments.
func badStyle(v string) string {
	s := normalizeURL(v)
	for _, bad := range []struct{ needle, why string }{
		{"url(", " url()"},
		{"expression(", " expression()"},
		{"@import", " @import"},
		{"javascript:", " javascript:"},
		{"vbscript:", " vbscript:"},
		{"behavior", " behavior"},
		{"-moz-binding", " -moz-binding"},
		{`\`, "反斜杠转义"},
		{"/*", "注释"},
		{"<", " <"},
	} {
		if strings.Contains(s, bad.needle) {
			return bad.why
		}
	}
	return ""
}

// mcpContentError builds the refusal of a body with findings (at most 10
// named).
func mcpContentError(findings []MCPContentFinding) error {
	const show = 10
	parts := make([]string, 0, show)
	for i, f := range findings {
		if i == show {
			break
		}
		parts = append(parts, f.String())
	}
	more := ""
	if len(findings) > show {
		more = fmt.Sprintf("；另有 %d 处", len(findings)-show)
	}
	return &MCPToolError{Reason: domain.MCPAuditReasonHTMLForbidden, Msg: "正文含有不允许的内容，整次写入已拒绝，没有保存任何修改：" + strings.Join(parts, "；") + more + "。" + MCPContentRules}
}
