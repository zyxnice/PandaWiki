package usecase

import (
	"fmt"
	"html"
	"io"
	"maps"
	"path"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"

	xhtml "golang.org/x/net/html"

	"github.com/chaitin/panda-wiki/domain"
	"github.com/chaitin/panda-wiki/utils"
)

// Checks on the body of a contribution, on top of the ones every body
// written from outside the console gets (CheckMCPContent).
//
// A contribution may only keep what the document it changes already has:
//
//   - flowcharts, letter for letter (mermaid rewrites and runs their code,
//     so the code is never judged here);
//   - images, audio, video, embedded pages and attachments, by address (a
//     visitor cannot upload files), and ::: blocks the editor does not know
//     as plain containers;
//   - names of uploaded files (/static-file/...), even in a link or in text;
//   - styles other than the few properties the editor writes.
//
// Ordinary links to other sites are allowed. Code that the editor is sure
// to show as code is left out (contributeCode). In the rest of a Markdown
// body nothing is decided by where a tag begins or ends, which depends on
// everything around it: an attribute counts wherever its name and value
// stand (readAttrs), and what is not written plainly is refused.
// TestContributeMatchesEditor compares the check with the editor.

// contributeFlowRefusal is shown for every flowchart the original does not
// have.
const contributeFlowRefusal = "投稿暂不支持新增或修改流程图，请在正文里用文字说明（原文已有的流程图请原样保留）"

// contributeRefs is what a body draws, loads and names: key -> as named to
// the visitor.
type contributeRefs struct {
	// text: the body without the code certain to be shown as code
	text      string
	flows     map[string]string
	blocks    map[string]string // ::: blocks, images and attributes not written plainly
	resources map[string]string // resourceKey
	files     map[string]string // uploaded files
	styles    map[string]string
	// unfinished: images, attachments and embedded pages of the rich text
	// editor without an address (the file was never uploaded), numbered
	unfinished map[string]string
	count      map[string]int
	// budget bounds the work of checking images, tags and flowcharts
	budget int
}

// checkContributeBody refuses a body with something the original (base; ""
// for a new document) does not have and a contribution may not add.
func checkContributeBody(markdown bool, base, body string) error {
	if why := contributeProblem(markdown, base, body); why != "" {
		return &ContributeRefusal{Msg: why}
	}
	return nil
}

func contributeProblem(markdown bool, base, body string) string {
	if !markdown && !utils.IsLikelyHTML(body) {
		// the pages would turn it into HTML as if it were Markdown
		return "正文不是编辑器生成的格式，请刷新页面后重试"
	}
	now, had := newContributeRefs(markdown, body), newContributeRefs(markdown, base)
	if now.budget < 0 {
		return "图片、标签或流程图太多，无法检查，请拆成多篇"
	}
	if len(addedTo(had.flows, now.flows)) > 0 {
		return contributeFlowRefusal
	}
	if findings := CheckMCPContent(markdown, had.text, now.text); len(findings) > 0 {
		const show = 5
		parts := make([]string, 0, show)
		for _, f := range findings[:min(show, len(findings))] {
			parts = append(parts, f.String())
		}
		more := ""
		if len(findings) > show {
			more = fmt.Sprintf("；另有 %d 处", len(findings)-show)
		}
		return "正文含有不允许的内容：" + strings.Join(parts, "；") + more
	}
	code := ""
	if markdown {
		code = "（如果是代码示例，请放进顶格、前面空一行并且有结束标记的 ``` 代码块）"
	}
	for _, check := range []struct {
		had, now  map[string]string
		what, how string
	}{
		{had.blocks, now.blocks, "不支持这些 ::: 扩展块、跨行的标签属性或特殊写法的图片，只能保留原文里已有的；请删除，或写成一行里的普通写法：", code},
		{had.unfinished, now.unfinished, "暂不支持上传图片、附件、音视频和绘图，以下内容没有文件，请删除后再提交：", code},
		{had.resources, now.resources, "暂不支持新增图片、附件、音视频和内嵌页面，只能保留原文里已有的；请删除：", code},
		{had.files, now.files, "不能引用原文里没有的站内文件；请删除：", ""},
		{had.styles, now.styles, "样式只支持颜色、字体、字号、对齐、缩进和宽度，请删除：", code},
	} {
		if added := addedTo(check.had, check.now); len(added) > 0 {
			return check.what + listAddresses(added) + check.how
		}
	}
	return ""
}

// addedTo returns the names of what is in now but not in had.
func addedTo(had, now map[string]string) []string {
	var out []string
	for key, name := range now {
		if _, ok := had[key]; !ok {
			out = append(out, name)
		}
	}
	return out
}

// listAddresses names at most 5 addresses, shortened.
func listAddresses(list []string) string {
	sort.Strings(list)
	list = slices.Compact(list)
	more := ""
	if len(list) > 5 {
		more = fmt.Sprintf(" 等 %d 处", len(list))
		list = list[:5]
	}
	out := make([]string, 0, len(list))
	for _, a := range list {
		if r := []rune(a); len(r) > 80 {
			a = string(r[:80]) + "…"
		}
		out = append(out, a)
	}
	return strings.Join(out, "、") + more
}

func newContributeRefs(markdown bool, body string) *contributeRefs {
	body = mdNewlines.Replace(body)
	r := &contributeRefs{
		text: body, flows: map[string]string{}, blocks: map[string]string{}, resources: map[string]string{}, budget: mdTagScanBudget,
		files: staticFileKeys(body), styles: map[string]string{}, unfinished: map[string]string{}, count: map[string]int{},
	}
	if !markdown {
		r.readTags()
		return r
	}
	text, definitions := contributeCode(body)
	r.text = text
	r.readImages(definitions)
	r.readAttrs()
	r.readFlowFences(body)
	for _, m := range contributeBlock.FindAllStringSubmatch(r.text, -1) {
		if !contributeContainers[m[1]] {
			r.blocks[m[0]] = m[0]
		}
	}
	return r
}

// contributeBlock: ":::name", with the attributes after it (they may start
// on the next line)
var contributeBlock = regexp.MustCompile(`:::[^\S\n]*([^\s:{}]+)(?:\s*\{[^}]*\})?`)

// contributeContainers: ::: blocks of the editor that only hold other
// content.
var contributeContainers = map[string]bool{"alert": true, "details": true, "detailsSummary": true, "detailsContent": true}

// addResource returns whether there is an address.
func (r *contributeRefs) addResource(address string) bool {
	key := resourceKey(address)
	if key != "" {
		r.resources[key] = address
	}
	return key != ""
}

const (
	contributeSpace   = `[\s\pZ\x{FEFF}]`                                                                       // white space to JavaScript
	contributeOwnItem = contributeSpace + `*(?:\d+\.|[-*+]` + contributeSpace + `+\[[ xX]\])` + contributeSpace // the start of an ordered or task list
)

var (
	// a tag, an escape, brackets, a formula, highlight, a container...: they
	// may take a part of code after them in the same paragraph
	contributeNotPlain = regexp.MustCompile("[<\\\\\\[\\]$~^`\x00]|==|\\+\\+|:::")
	// what goes on over blank lines: HTML blocks (a blank line right after
	// the name of a tag does not end one), formulas, code, definitions
	contributeReadsOn = regexp.MustCompile("(?i)<(?:script|pre|style|textarea|!|\\?)|</?[a-z][a-z0-9]*\\s*$|\\$\\$|```|~~~|^[ \\t>]*\\[[^\\]]*(?:$|\\\\\\]|\\]:)")
	// a link, or a word in brackets
	contributeLink = regexp.MustCompile("(^|[^!\\]])\\[(?:[^\\[\\]\\\\<]*\\]\\([^\\s()\\\\<`]*\\)|[^\\[\\]\\\\<$~^=+:]*\\]([^\\[(:]|$))")
	// an address goes on into the code after it
	contributeRunsOn = regexp.MustCompile("(?i)(?:://|www\\.|@)[^\\s`]*$")
	// code the editor takes apart: at "|" in a table, before a list item, at
	// "$$", up to the next one
	contributeBadCode = regexp.MustCompile("[|\u2028\u2029]|\\]:|\\$\\$|^" + contributeOwnItem)
	// the mark of a quote, and of a list item (with the box of a task)
	contributeQuote    = regexp.MustCompile(`^(?:> ?)?`)
	contributeListItem = regexp.MustCompile(`^((?:[-*+]|\d{1,9}[.)]) {1,4})(\[[ xX]\] +)?`)
	// an item written in another way, with nothing on its line or right after
	// another mark, or a quote not at the start of its line; a list of the
	// editor may also start after one character
	contributeOddItem = regexp.MustCompile(`^(?:[-*+]|\d+[.)])(?:` + contributeSpace + `|$)|^.?` + contributeOwnItem + `|^>|^$`)
	// a list that may start right under a line of text
	contributeStarts  = regexp.MustCompile(`^(?:[-*+]|1[.)])`)
	contributeOrdered = regexp.MustCompile(`^` + contributeSpace + `*\d+\.` + contributeSpace)
)

// contributeLevel is a list item: where its mark and its text begin, and how
// far the editor moves its later lines to the right of the first one.
type contributeLevel struct{ mark, text, moved int }

// contributeCode reads the code of a Markdown body that is written so
// plainly that the editor is sure to show it as code: fenced blocks, and
// inline code in a paragraph that has nothing else than text and links,
// also in lists and quotes. It returns the body with that code blanked, and
// with only the blocks blanked (inline code may stand in a reference
// definition).
func contributeCode(src string) (string, string) {
	lines := strings.Split(src, "\n")
	inline := slices.Clone(lines)
	start, plain := 0, true    // of the paragraph, or of the list with all of its paragraphs
	blank, empty := true, true // the line before; also without the mark of a quote
	quoted, inside := false, false
	// The lists of the editor take a fixed number of characters off the
	// indented lines of an ordered or task item (cut), whatever they are, and
	// all spaces before the first of them. After anything that is not clearly
	// an item, a quote or the end of one, nothing is certain up to an empty
	// line (odd).
	cut, first, odd := 0, false, false
	open := []contributeLevel{{}} // the document, and the items around the line
	for k := 0; k < len(lines); k++ {
		mark := contributeQuote.FindString(lines[k])
		text := strings.TrimLeft(lines[k][len(mark):], " ")
		if text == "" {
			blank, empty = true, empty || mark == ""
			continue
		}
		at := len(lines[k]) - len(mark) - len(text)
		if first {
			open[len(open)-1].moved += max(0, at-cut)
		}
		fits := !first || at <= cut+3 // a closing fence is known after 3 spaces
		item := contributeListItem.FindStringSubmatch(text)
		changed := quoted != (mark != "")
		quoted, first = mark != "", false
		if at == 0 || changed {
			// text may go on in the quote before it, a quote in the list
			odd = !empty && (odd || changed && (!quoted || len(open) > 1))
			cut = 0
			if blank {
				start, plain, open = k, true, open[:1]
			} else if item == nil && len(open) > 1 {
				open = append(open[:1], contributeLevel{}) // text of an item, but on no level
			}
		}
		empty = false
		next := false // to an item before it
		for len(open) > 1 && (item != nil && open[len(open)-1].mark >= at || item == nil && blank && open[len(open)-1].text > at) {
			next = open[len(open)-1].mark == at
			open = open[:len(open)-1]
		}
		in := open[len(open)-1]
		odd = odd || (item != nil || blank) && (at < in.text || at+in.moved > in.text+3)
		if end := contributeFence(lines, k, mark, at, inside, cut > 0); end > 0 && !odd && at >= cut && fits &&
			(blank || plain && (at <= 3 || at == in.text)) {
			if contributeFlowFence(lines[k]) == "" {
				for j := k + 1; j < end; j++ {
					lines[j] = lines[k][:len(mark)+at]
					inline[j] = lines[j]
				}
			}
			k, blank = end, false
			continue
		}
		// (the cut may take the mark of an item too)
		sure := strings.Trim(lines[k][len(mark):][:min(cut, at+len(text))], " -*+.)0123456789") == ""
		if item != nil {
			odd = odd || !blank && !next && !contributeStarts.MatchString(text)
			open = append(open, contributeLevel{at, at + len(item[1]), in.moved})
			if strings.Contains(item[1], ".") || item[2] != "" {
				cut, first = at+2, true
			}
			text = text[len(item[0]):]
		}
		blank = false
		odd = odd || contributeOddItem.MatchString(text) || strings.TrimLeftFunc(text, jsSpace) != text
		if code, ok := contributeInline(text); ok && sure && plain && !odd {
			inline[k] = strings.TrimSuffix(lines[k], text) + code
			continue
		}
		if plain {
			plain = false
			copy(inline[start:k], lines[start:k])
		}
		if contributeReadsOn.MatchString(text) {
			break // nothing after it is certain
		}
		inside = inside || strings.Contains(text, ":::")
	}
	return strings.Join(inline, "\n"), strings.Join(lines, "\n")
}

// contributeInline blanks the inline code of a line without its marks; false
// when the line is not plain.
func contributeInline(l string) (string, bool) {
	parts := strings.Split(l, "`")
	if len(parts)%2 == 0 {
		return l, false
	}
	for i := 1; i < len(parts); i += 2 {
		if parts[i] == "" || contributeBadCode.MatchString(parts[i]) || contributeRunsOn.MatchString(parts[i-1]) {
			return l, false
		}
		parts[i] = "x"
	}
	outside := strings.Join(parts, "")
	for range 2 { // links next to each other overlap
		outside = contributeLink.ReplaceAllString(outside, "${1}x${2}")
	}
	return strings.Join(parts, "`"), !contributeNotPlain.MatchString(outside)
}

// contributeFence returns the closing line of the fenced block that line k
// opens after its quote mark and at spaces, 0 when it is not plain: every
// line in it starts like the first, and none starts with a fence, ends the
// ::: container it may be in, or is an item of the ordered list it is in.
func contributeFence(lines []string, k int, mark string, at int, inside, ordered bool) int {
	prefix := lines[k][:len(mark)+at]
	fence := mdFenceOpen(lines[k][len(prefix):])
	for j := k + 1; fence != "" && j < len(lines); j++ {
		text, ok := strings.CutPrefix(lines[j], prefix)
		if ok && strings.TrimRight(text, " ") == fence {
			return j
		}
		if !ok && strings.TrimRight(lines[j], " ") != strings.TrimRight(mark, " ") || strings.HasPrefix(strings.TrimSpace(text), fence) ||
			inside && strings.Contains(text, ":::") || ordered && contributeOrdered.MatchString(text) {
			break
		}
	}
	return 0
}

// contributeFlowFence returns the fence of a line that could open a block
// the editor draws as a flowchart, "" otherwise (it takes ```mermaid only;
// other cases, escapes and entities are refused too).
func contributeFlowFence(line string) string {
	if !strings.Contains(line, "```") && !strings.Contains(line, "~~~") {
		return ""
	}
	m := mdMermaidOpen.FindStringSubmatch(strings.ToLower(html.UnescapeString(strings.ReplaceAll(line, `\`, ""))))
	if m == nil {
		return ""
	}
	return m[1]
}

// readFlowFences notes every fenced block that could be drawn as a
// flowchart, wherever it is: its source from the opening line to one that
// ends it in the editor too, or to the end. The noted source is never
// shorter than what is drawn.
func (r *contributeRefs) readFlowFences(src string) {
	lines := strings.Split(src, "\n")
	for k, line := range strings.Split(r.text, "\n") { // not in code
		fence := contributeFlowFence(line)
		if fence == "" {
			continue
		}
		before, _, _ := strings.Cut(line, fence)
		closing := strings.Repeat(" ", len(before)) + fence
		end := k + 1
		for ; end < len(lines); end++ {
			l, ends := strings.TrimRight(lines[end], " "), false
			switch {
			case strings.Trim(before, " -*+.)0123456789") != "": // in a quote or after text
			case len(before) > 3:
				// deep in a list the editor may not know the closing line; the
				// list goes on up to a line after it that is not indented
				prev := lines[end-1]
				ends = (prev == "" || prev == closing) && l != "" && l[0] != ' ' && l[0] != '\t'
			default:
				ends = strings.HasPrefix(l, closing) && strings.Trim(l[len(closing):], fence[:1]) == ""
			}
			if ends {
				break
			}
		}
		flow := strings.Join(lines[k:end], "\n")
		if r.budget -= len(flow); r.budget < 0 {
			return
		}
		r.flows["md:"+strings.TrimRight(flow, "\n")] = "流程图"
	}
}

// contributeTextAttrs: attributes that hold text or code, which may look
// like an address or a style without being one.
var contributeTextAttrs = map[string]bool{
	"href": true, "cite": true, "title": true, "alt": true, "class": true, "style": true, "id": true,
	"aria-label": true, "download": true,
	"data-title": true, "data-tooltip": true, "data-code": true, "data-latex": true,
}

// contributeMediaTags: tags that show a file or another page, as named to
// the visitor.
var contributeMediaTags = map[string]string{"img": "图片", "video": "视频", "audio": "音频", "iframe": "内嵌页面"}

var (
	// attributes whose value is loaded or downloaded whatever it looks like
	// (a relative address, for instance)
	contributeLoads = regexp.MustCompile(`(?:^data|src(?:set)?|poster|background|data-url)$`)
	// the attributes the editor reads that could load, draw or place
	// something, with the value: also on the next lines, where a list or
	// quote may take the start off
	contributeAttr = regexp.MustCompile(`(?i)(data-[\w-]+|src(?:set)?|poster|background|style|class|width|height|align|href)[\s>]*(?:\n[^=\n]*)?=[\s>]*("[^"]*"|'[^']*'|[^\s>]*)`)
	// a tag that may have attributes, and what makes a link an attachment
	contributeTagOpen  = regexp.MustCompile(`<[A-Za-z][^\s/>]*(?:[\s/]|$)`)
	contributeDownload = regexp.MustCompile(`(?im)(?:[\s"'/]|^[ \t>]\S*)download(?:[\s=/>]|$)|data-tag`)
)

// readAttrs collects what the attributes in a Markdown body load, draw and
// style, whichever tag they are in, if any. A name counts after white space,
// "/" or a quote, and anywhere in a line whose start the editor may cut off.
func (r *contributeRefs) readAttrs() {
	open := contributeTagOpen.FindStringIndex(r.text)
	if open == nil {
		return
	}
	src := r.text[open[0]:]
	download, charts := contributeDownload.MatchString(src), 0
	for at, line := 0, 0; ; {
		m := contributeAttr.FindStringSubmatchIndex(src[at:])
		if m == nil {
			break
		}
		from := at + m[0]
		written, name, value := src[from:at+m[1]], strings.ToLower(src[from:at+m[3]]), src[at+m[4]:at+m[5]]
		if r.budget -= len(written); r.budget < 0 {
			return
		}
		line = max(line, strings.LastIndexByte(src[at:from], '\n')+1+at)
		at += m[3]
		if from > 0 && !strings.Contains(" \t\f\n\"'/>", src[from-1:from]) && !strings.Contains(" \t>", src[line:line+1]) {
			continue
		}
		name = name[max(0, strings.LastIndex(name, "data-")):]
		if strings.Contains(written, "\n") && name != "data-code" {
			r.blocks[written] = written
			continue
		}
		if value != "" && strings.Contains(`"'`, value[:1]) && len(value) > 1 && value[0] == value[len(value)-1] {
			value = value[1 : len(value)-1]
		}
		value = html.UnescapeString(value)
		if name == "data-code" {
			charts--
		} else if name == "data-type" && contributeIsFlow(value) {
			charts++
		}
		r.readAttr(name, value, src[from:], download)
	}
	if charts > 0 { // one without its code
		r.flows["html:"] = "流程图"
	}
}

func contributeIsFlow(typ string) bool { return strings.EqualFold(strings.TrimSpace(typ), "flow") }

// readTags collects what the tags of an HTML body load, draw and style,
// each "<" read as the start of a tag on its own (so that nothing before
// it can hide it).
func (r *contributeRefs) readTags() {
	for i := 0; i+1 < len(r.text) && r.budget >= 0; i++ {
		if r.text[i] != '<' || !isASCIILetter(r.text[i+1]) {
			continue
		}
		s := r.text[i:]
		if end := strings.IndexByte(s[:min(len(s), 17)], '>'); end > 1 {
			if name := strings.ToLower(s[1:end]); mdPlainTagName(name) && contributeMediaTags[name] == "" {
				continue // no attributes
			}
		}
		// the editor ends a tag that is not finished
		z := xhtml.NewTokenizer(io.MultiReader(strings.NewReader(s), strings.NewReader(">")))
		tt := z.Next()
		r.budget -= len(z.Raw())
		if tt == xhtml.StartTagToken || tt == xhtml.SelfClosingTagToken {
			r.readTag(z, s)
		}
	}
}

// readTag collects what the start tag z has just read (the start of s)
// loads, draws and styles.
func (r *contributeRefs) readTag(z *xhtml.Tokenizer, s string) {
	name, more := z.TagName()
	tag := string(name)
	media := contributeMediaTags[tag]
	var attrs [][2]string
	for more {
		var k, v []byte
		k, v, more = z.TagAttr()
		attrs = append(attrs, [2]string{string(k), string(v)})
	}
	// a link with a download attribute becomes an attachment, whose
	// address may be in href
	_, download := attrValue(attrs, "download")
	if kind, _ := attrValue(attrs, "data-tag"); kind == "attachment" {
		download = true
	}
	if download {
		media = "附件"
		for _, k := range []string{"data-title", "title", "download"} {
			if title, _ := attrValue(attrs, k); title != "" {
				media += " " + title
				break
			}
		}
	}
	typ, _ := attrValue(attrs, "data-type")
	switch _, drawn := attrValue(attrs, "data-code"); {
	case typ == "excalidraw":
		media = "绘图"
	case contributeIsFlow(typ) && !drawn:
		r.flows["html:"] = "流程图"
	}
	address := false
	for _, a := range attrs {
		// only on an ordinary link does href wait for a click
		if r.readAttr(a[0], a[1], s, download || tag != "a") {
			address = true
		}
	}
	if media != "" && !address {
		r.count[media]++
		r.unfinished[media+strconv.Itoa(r.count[media])] = media
	}
}

// readAttr collects what an attribute loads, draws or styles, and returns
// whether it holds an address. s: the source from the attribute or its tag
// on; loads: whether href does.
func (r *contributeRefs) readAttr(k, v, s string, loads bool) bool {
	switch {
	case contributeLoads.MatchString(k), k == "href" && loads:
		return r.addResource(v)
	case k == "href":
		// a browser leaves out line breaks and tabs in an address
		maps.Copy(r.files, staticFileKeys(normalizeURL(v)))
	case k == "data-code":
		r.flows["html:"+v] = "流程图"
	case k == "class" && strings.Contains(strings.ToLower(v), "mermaid"):
		// not drawn today, but the same block in Markdown is
		block, _, _ := strings.Cut(s, "</")
		r.flows["code:"+block] = "流程图"
		r.budget -= len(block)
	case strings.HasSuffix(k, "style"):
		r.readStyle(v)
	case !contributeTextAttrs[k]:
		if looksLikeAddress(v) {
			r.addResource(v)
		}
		// the editor may put the value into a style; it knows no
		// attribute like onclick, @click, :style or v-if
		if !plainStyleValue(v) && !strings.HasPrefix(k, "on") && !strings.HasPrefix(k, "v-") && !strings.ContainsAny(k, "@:#.") {
			r.addStyle(k+"="+v, k+" 的值 "+v)
		}
	}
	return false
}

// contributeStyleProp: the properties the editor writes, and borders. A
// visitor could use others to cover the page the reviewer works on.
var contributeStyleProp = regexp.MustCompile(`^(?:color|background(?:-color)?|font-(?:family|size|style|weight)|line-height|text-(?:align|decoration)|` +
	`vertical-align|margin-left|(?:min-|max-)?width|height|padding|border(?:-(?:color|radius|style|width))?|--default-cell-min-width)$`)

var (
	// functions that load nothing, they only compute a colour or a size
	contributeStyleFunc = regexp.MustCompile(`(?i)(^|[^\w-])(?:rgba?|hsla?|hwb|(?:ok)?lab|(?:ok)?lch|color(?:-mix)?|light-dark|var|calc|min|max|clamp)\(`)
	contributeStyleBad  = regexp.MustCompile(`[;{}\\(]|/\*`)
)

// addStyle notes something that may only be there when the original has it.
func (r *contributeRefs) addStyle(key, what string) {
	r.styles[strings.Join(strings.Fields(strings.ToLower(key)), "")] = what
}

// plainStyleValue: whether v cannot be more than the value of one
// declaration, and loads nothing.
func plainStyleValue(v string) bool {
	return !contributeStyleBad.MatchString(contributeStyleFunc.ReplaceAllString(v, "$1"))
}

// readStyle checks a style attribute.
func (r *contributeRefs) readStyle(style string) {
	for _, decl := range strings.Split(style, ";") {
		if strings.TrimSpace(decl) == "" {
			continue
		}
		prop, value, ok := strings.Cut(decl, ":")
		if !ok || !contributeStyleProp.MatchString(strings.ToLower(strings.TrimSpace(prop))) || !plainStyleValue(value) {
			r.addStyle(decl, "style 里的 "+strings.TrimSpace(decl))
		}
	}
}

const contributeAlt = "^!\\[(?:[^\\[\\]\\\\\n`<]|\\[[^\\[\\]\\\\\n`<]*\\])*\\]" // at most one level of brackets

var (
	// an inline image written plainly on one line, with its address
	contributeImage = regexp.MustCompile(contributeAlt + "\\( *(<[^<>\\\\\n]*>|(?:[^\\s\\pZ\\pC()<>\\\\]|\\([^\\s\\pZ\\pC()<>\\\\]*\\))+)(?: +(?:\"[^\"\\\\\n]*\"|'[^'\\\\\n]*'))? *\\)")
	// text, or an image when the body defines its label
	contributeRefImage = regexp.MustCompile(contributeAlt + "(?:\\[[^\\[\\]\\\\\n`<]*\\])?(?:[^(\\[]|$)")
	// an address that starts on the next line
	contributeNextLine = regexp.MustCompile(`\]:[ \t]*\n.*`)
)

// readImages collects the address of every "![" of the body, wherever it
// is. definitions: the text to look for reference definitions in.
func (r *contributeRefs) readImages(definitions string) {
	byReference := false
	for s := r.text; ; {
		i := strings.Index(s, "![")
		if i < 0 {
			break
		}
		s = s[i:]
		if m := contributeImage.FindStringSubmatch(s); m != nil {
			if !r.addResource(mdAddress(m[1])) {
				r.addResource(m[1])
			}
			s = s[2:]
			continue
		}
		byReference = true
		if contributeRefImage.MatchString(s) {
			s = s[2:]
			continue
		}
		block, rest, _ := strings.Cut(s, "\n\n")
		r.blocks[block], s = block, rest
	}
	if !byReference {
		return
	}
	for _, m := range mdRefDest.FindAllStringSubmatch(definitions, -1) {
		r.addResource(mdAddress(m[1]))
	}
	for _, m := range contributeNextLine.FindAllString(definitions, -1) {
		r.blocks[m] = m
	}
}

// mdAddress is a Markdown link address as the parser reads it (without <>,
// entities decoded, backslash escapes removed).
func mdAddress(dest string) string {
	dest = strings.TrimSuffix(strings.TrimPrefix(dest, "<"), ">")
	return mdBackslashEsc.ReplaceAllString(html.UnescapeString(dest), "$1")
}

// looksLikeAddress: an absolute address or path.
func looksLikeAddress(v string) bool {
	u := strings.ReplaceAll(normalizeURL(v), `\`, "/")
	for _, prefix := range []string{"http:", "https:", "//", "data:", "blob:", "/"} {
		if strings.HasPrefix(u, prefix) {
			return true
		}
	}
	return false
}

// resourceKey identifies an address: the key of an uploaded file wherever
// it is served from (the editor may write it with or without the site's
// base path), otherwise the address without the whitespace and control
// characters a browser ignores. "" for an empty address.
func resourceKey(address string) string {
	if files := staticFileKeys(normalizeURL(address)); len(files) == 1 {
		for key := range files {
			return "file:" + key
		}
	}
	return strings.Map(func(c rune) rune {
		if c <= 0x20 || c == 0x7f {
			return -1
		}
		return c
	}, address)
}

var (
	contributeFile    = regexp.MustCompile(domain.Bucket + `/[a-z0-9/._-]+`)
	contributePercent = regexp.MustCompile(`%[0-9A-Fa-f]{2}`)
)

// staticFileKeys returns the uploaded files s names, with entities,
// percent encoding and backslashes undone, in lower case.
func staticFileKeys(s string) map[string]string {
	for range 6 {
		next := decodeAddressText(s)
		if next == s {
			break
		}
		s = next
	}
	keys := map[string]string{}
	for _, file := range contributeFile.FindAllString(strings.ToLower(s), -1) {
		// path.Clean as a browser resolves "." and ".." in an address; a
		// full stop after the address is not part of it
		key := strings.TrimRight(path.Clean(file), "/.")
		keys[key] = "/" + key
	}
	return keys
}

// decodeAddressText undoes one layer of HTML entities, percent encoding and
// backslashes (removed before punctuation as in Markdown, otherwise read as
// "/" as in an address).
func decodeAddressText(s string) string {
	s = html.UnescapeString(s)
	if strings.IndexByte(s, '\\') >= 0 {
		s = strings.ReplaceAll(mdBackslashEsc.ReplaceAllString(s, "$1"), `\`, "/")
	}
	return contributePercent.ReplaceAllStringFunc(s, func(m string) string {
		n, _ := strconv.ParseUint(m[1:], 16, 8)
		return string([]byte{byte(n)})
	})
}
