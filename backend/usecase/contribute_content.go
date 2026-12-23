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
// to show as code is left out (contributeCode); wherever the editor and
// this check could read a body differently, the check assumes the reading
// that refuses. TestContributeMatchesEditor compares both.

// contributeFlowRefusal is shown for every flowchart the original does not
// have.
const contributeFlowRefusal = "投稿暂不支持新增或修改流程图，请在正文里用文字说明（原文已有的流程图请原样保留）"

// contributeRefs is what a body draws, loads and names: key -> as named to
// the visitor.
type contributeRefs struct {
	// text: the body without the code certain to be shown as code
	text      string
	flows     map[string]string
	blocks    map[string]string // ::: blocks, tags and images over several lines
	resources map[string]string // resourceKey
	files     map[string]string // uploaded files
	styles    map[string]string
	// unfinished: images, attachments and embedded pages of the rich text
	// editor without an address (the file was never uploaded), numbered
	unfinished map[string]string
	count      map[string]int
	// tooMany: more images, tags or flowcharts than can be checked
	tooMany bool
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
	if now.tooMany {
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
		{had.blocks, now.blocks, "不支持这些 ::: 扩展块、跨行的 HTML 标签或跨行的图片地址，只能保留原文里已有的；请删除，或写在一行里：", code},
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
		text: body, flows: map[string]string{}, blocks: map[string]string{}, resources: map[string]string{},
		files: staticFileKeys(body), styles: map[string]string{}, unfinished: map[string]string{}, count: map[string]int{},
	}
	if !markdown {
		r.readTags(false)
		return r
	}
	text, definitions := contributeCode(body)
	r.text = text
	r.readImages(definitions)
	r.readTags(true)
	r.readFlowFences(body)
	for _, m := range contributeBlock.FindAllStringSubmatch(r.text, -1) {
		if !contributeContainers[m[1]] {
			r.blocks[m[0]] = m[0]
		}
	}
	return r
}

// contributeRawBlock starts an HTML block that reads on over blank lines.
var contributeRawBlock = regexp.MustCompile(`(?i)^<(?:script|pre|style|textarea|!|\?)`)

// contributeBlankLine ends a paragraph (a line with a tab does not).
var contributeBlankLine = regexp.MustCompile(`\n *\n`)

// contributeBlock: ":::name", with the attributes after it (they may start
// on the next line)
var contributeBlock = regexp.MustCompile(`:::[^\S\n]*([^\s:{}]+)(?:\s*\{[^}]*\})?`)

// contributeContainers: ::: blocks of the editor that only hold other
// content.
var contributeContainers = map[string]bool{"alert": true, "details": true, "detailsSummary": true, "detailsContent": true}

func (r *contributeRefs) addResource(address string) {
	if key := resourceKey(address); key != "" {
		r.resources[key] = address
	}
}

var (
	// a tag, an escape, brackets, a formula, highlight, a container...: they
	// may take a part of code after them in the same paragraph
	contributeNotPlain = regexp.MustCompile("[<\\\\\\[\\]$~^`\x00]|==|\\+\\+|:::")
	// what goes on over blank lines: HTML blocks, formulas, code,
	// definitions
	contributeReadsOn = regexp.MustCompile("(?i)<(?:script|pre|style|textarea|!|\\?)|\\$\\$|```|~~~|^[ \\t>]*\\[[^\\]]*(?:$|\\\\\\]|\\]:)")
	contributeLink    = regexp.MustCompile("(^|[^!\\]])\\[[^\\[\\]\\\\<]*\\]\\([^\\s()\\\\<`]*\\)")
	// an address goes on into the code after it
	contributeRunsOn = regexp.MustCompile("(?i)(?:://|www\\.|@)[^\\s`]*$")
	contributeQuote  = regexp.MustCompile("^(?:> ?)*")
	// code the editor takes apart: at "|" in a table, before a list item, at
	// "$$", up to the next one
	contributeBadCode = regexp.MustCompile("[|\u2028\u2029]|\\]:|\\$\\$|^[\\s\\pZ\\x{FEFF}]*(?:\\d+\\.|[-*+][\\s\\pZ\\x{FEFF}]+\\[[ xX]\\])[\\s\\pZ\\x{FEFF}]")
)

// contributeCode reads the code of a Markdown body that is written so
// plainly that the editor is sure to show it as code: fenced blocks at the
// start of a line, and inline code in a paragraph that has nothing else
// than text and links. Code in lists that are not that plain, for instance,
// is left to the checks. It returns the body with that code blanked, and
// with only the blocks blanked (inline code may stand in a reference
// definition).
func contributeCode(src string) (string, string) {
	lines := strings.Split(src, "\n")
	inline := slices.Clone(lines)
	start, plain := 0, true // of the paragraph
	inside := false         // a ::: container may be open
	for k := 0; k < len(lines); k++ {
		if strings.Trim(lines[k], " ") == "" {
			start, plain = k+1, true
			continue
		}
		end := contributeFence(lines, k, inside)
		nested := strings.TrimLeft(lines[k], " >") != lines[k]
		if end > 0 && plain && !nested {
			if contributeFlowFence(lines[k]) == "" {
				clear(lines[k+1 : end])
				clear(inline[k+1 : end])
			}
			k, start = end, end+1
			continue
		}
		if text, ok := contributeInline(lines[k]); ok && plain {
			inline[k] = text
			continue
		}
		if plain {
			plain = false
			copy(inline[start:k], lines[start:k])
		}
		if end > 0 && nested {
			k = end // whatever it is, nothing after it depends on it
		} else if contributeReadsOn.MatchString(lines[k]) {
			break // nothing after it is certain
		}
		inside = inside || strings.Contains(lines[k], ":::")
	}
	return strings.Join(inline, "\n"), strings.Join(lines, "\n")
}

// contributeInline blanks the inline code of a line; false when the line is
// not plain. The editor's lists cut the start off indented lines, also in
// quotes.
func contributeInline(l string) (string, bool) {
	parts := strings.Split(l, "`")
	text := l[len(contributeQuote.FindString(l)):]
	if len(parts)%2 == 0 || strings.TrimLeftFunc(text, jsSpace) != text {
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
		outside = contributeLink.ReplaceAllString(outside, "${1}x")
	}
	return strings.Join(parts, "`"), !contributeNotPlain.MatchString(outside)
}

// contributeFence returns the closing line of the fenced block that line k
// opens, 0 when it is not plain: every line in it is indented and quoted like
// the first, none starts with a fence, or ends the ::: container it may be
// in.
func contributeFence(lines []string, k int, inside bool) int {
	prefix := lines[k][:len(lines[k])-len(strings.TrimLeft(lines[k], " >"))]
	fence := mdFenceOpen(lines[k][len(prefix):])
	for j := k + 1; fence != "" && j < len(lines); j++ {
		text, ok := strings.CutPrefix(lines[j], prefix)
		if ok && strings.TrimRight(text, " ") == fence {
			return j
		}
		if !ok && strings.Trim(lines[j], " ") != "" || strings.HasPrefix(strings.TrimSpace(text), fence) || inside && strings.Contains(text, ":::") {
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

// contributeContainer: what a list or quote puts before its content on a
// line
var contributeContainer = regexp.MustCompile(`^[ \t]*(?:(?:>|(?:[-*+]|\d{1,9}[.)])[ \t])[ \t]*)*`)

// readFlowFences notes every fenced block that could be drawn as a
// flowchart, wherever it is: its source from the opening line to a line
// that closes it in the editor too (at the start of the line, or indented
// and quoted exactly like the opening one), or to the end. Any other
// closing line is read over, so the noted source is never shorter than
// what is drawn.
func (r *contributeRefs) readFlowFences(src string) {
	lines, budget := strings.Split(src, "\n"), mdTagScanBudget
	for k, line := range strings.Split(r.text, "\n") { // not in code
		fence := contributeFlowFence(line)
		if fence == "" {
			continue
		}
		// what stands before a closing line in the same list item or quote
		same := ""
		if prefix := contributeContainer.FindString(line); strings.HasPrefix(line[len(prefix):], fence) {
			same = strings.Map(func(c rune) rune {
				if c == '>' || c == '\t' {
					return c
				}
				return ' '
			}, prefix)
		}
		end := k + 1
		for ; end < len(lines); end++ {
			l := strings.TrimRight(lines[end], " ")
			if strings.Contains(same, ">") && !strings.HasPrefix(l, strings.TrimRight(same, " ")) {
				same = "" // the quote may go on, with its marks in the code
			}
			if l = strings.TrimPrefix(l, same); len(l) >= len(fence) && strings.Trim(l, fence[:1]) == "" {
				break
			}
		}
		flow := strings.Join(lines[k:end], "\n")
		if budget -= len(flow); budget < 0 {
			r.tooMany = true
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

// contributeLoadAttrs: attributes whose value is loaded or downloaded
// whatever it looks like (a relative address, for instance).
var contributeLoadAttrs = map[string]bool{
	"src": true, "srcset": true, "poster": true, "background": true, "data": true,
	"data-src": true, "data-url": true, "data-unsupported-src": true,
}

// contributeMediaTags: tags that show a file or another page, as named to
// the visitor.
var contributeMediaTags = map[string]string{"img": "图片", "video": "视频", "audio": "音频", "iframe": "内嵌页面"}

// readTags collects what the HTML tags of the body load, draw and style,
// each "<" read as the start of a tag on its own (so that nothing before
// it can hide it).
func (r *contributeRefs) readTags(markdown bool) {
	budget, readsOn := mdTagScanBudget, false
	for i := 0; i < len(r.text); i++ {
		if r.text[i] != '<' || i+1 >= len(r.text) {
			continue
		}
		s := r.text[i:]
		readsOn = readsOn || contributeRawBlock.MatchString(s)
		if !isASCIILetter(s[1]) {
			continue
		}
		if end := strings.IndexByte(s[:min(len(s), 17)], '>'); end > 1 {
			if name := strings.ToLower(s[1:end]); mdPlainTagName(name) && contributeMediaTags[name] == "" {
				continue // no attributes
			}
		}
		if markdown {
			s = s[:min(len(s), mdLongTag)]
			if m := contributeBlankLine.FindStringIndex(s); m != nil && !readsOn {
				s = s[:m[0]]
			}
		}
		// the editor ends a tag that is not finished
		z := xhtml.NewTokenizer(io.MultiReader(strings.NewReader(s), strings.NewReader(">")))
		tt := z.Next()
		raw := s[:min(len(z.Raw()), len(s))]
		if budget -= len(raw); budget < 0 {
			r.tooMany = true
			return
		}
		if markdown && strings.Contains(raw, "\n") && strings.Contains(s, "=") {
			// a list or quote takes the start off the other lines, which
			// may move the quotes of the attributes
			r.blocks[raw] = raw
		}
		if tt != xhtml.StartTagToken && tt != xhtml.SelfClosingTagToken {
			continue
		}
		r.readTag(z, s, markdown)
	}
}

// readTag collects what the start tag z has just read (the start of s)
// loads, draws and styles.
func (r *contributeRefs) readTag(z *xhtml.Tokenizer, s string, markdown bool) {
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
	case strings.EqualFold(strings.TrimSpace(typ), "flow") && !drawn:
		r.flows["html:"] = "流程图"
	}
	address := false
	for _, a := range attrs {
		k, v := a[0], a[1]
		switch {
		case contributeLoadAttrs[k], k == "href" && (download || tag != "a"):
			// only on an ordinary link does href wait for a click
			r.addResource(v)
			address = address || resourceKey(v) != ""
		case k == "href":
			// a browser leaves out line breaks and tabs in an address
			maps.Copy(r.files, staticFileKeys(normalizeURL(v)))
		case k == "data-code":
			r.flows["html:"+v] = "流程图"
		case (tag == "pre" || tag == "code") && strings.Contains(strings.ToLower(v), "mermaid"):
			// not drawn today, but the same block in Markdown is
			block, _, _ := strings.Cut(s, "</"+tag)
			r.flows["code:"+block] = "流程图"
		case k == "style":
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
	}
	if media != "" && !address && !markdown {
		r.count[media]++
		r.unfinished[media+strconv.Itoa(r.count[media])] = media
	}
}

// contributeStyleProp: the properties the editor writes, and borders. A
// visitor could use others to cover the page the reviewer works on.
var contributeStyleProp = regexp.MustCompile(`^(?:color|background(?:-color)?|font-(?:family|size|style|weight)|line-height|text-(?:align|decoration)|` +
	`vertical-align|margin-left|(?:min-|max-)?width|height|padding|border(?:-(?:color|radius|style|width))?|--default-cell-min-width)$`)

// contributeStyleFunc: a function; one of contributeStyleFuncs loads
// nothing, it only computes a colour or a size.
var (
	contributeStyleFunc  = regexp.MustCompile(`[\w-]+\(`)
	contributeStyleFuncs = regexp.MustCompile(`(?i)^(?:rgba?|hsla?|hwb|(?:ok)?lab|(?:ok)?lch|color(?:-mix)?|light-dark|var|calc|min|max|clamp)\($`)
)

// addStyle notes something that may only be there when the original has it.
func (r *contributeRefs) addStyle(key, what string) {
	r.styles[strings.Join(strings.Fields(strings.ToLower(key)), "")] = what
}

// plainStyleValue: whether v cannot be more than the value of one
// declaration, and loads nothing.
func plainStyleValue(v string) bool {
	return !strings.ContainsAny(v, `;{}\`) && !strings.Contains(v, "/*") &&
		!slices.ContainsFunc(contributeStyleFunc.FindAllString(v, -1), func(f string) bool { return !contributeStyleFuncs.MatchString(f) })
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

var (
	// an inline image up to its address, "![alt](", or a reference image
	// (or just text), "![alt]" or "![alt][label]", on one line, alt without
	// code and tags and with at most one level of brackets
	contributeImage = regexp.MustCompile("^!\\[(?:[^\\[\\]\\\\\n`<]|\\\\.|\\[(?:[^\\[\\]\\\\\n`<]|\\\\.)*\\])*\\](?:(\\()[ \\t]*[^ \\t\n]|[^(]|$)")
	// an address that starts on the next line
	contributeNextLine = regexp.MustCompile(`\][(:][ \t]*\n.*`)
)

// readImages collects the address of every "![" of the body, wherever it
// is. definitions: the text to look for reference definitions in.
func (r *contributeRefs) readImages(definitions string) {
	byReference := false
	for at := 0; ; at += 2 {
		i := strings.Index(r.text[at:], "![")
		if i < 0 {
			break
		}
		at += i
		line, _, _ := strings.Cut(r.text[at:], "\n")
		m := contributeImage.FindStringSubmatchIndex(line)
		if m != nil && m[2] >= 0 {
			r.addResource(mdAddress(mdDestination(strings.TrimLeft(line[m[3]:], " \t"))))
			continue
		}
		byReference = true
		if m == nil {
			// it may go on over the next lines and end at any address
			for _, m := range mdInlineDest.FindAllStringSubmatchIndex(r.text[at:], -1) {
				r.addResource(mdAddress(mdDestination(r.text[at+m[2]:])))
			}
			break
		}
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

// mdDestination is the address at the start of s: in <>, or up to white
// space or the ")" that ends the link.
func mdDestination(s string) string {
	if strings.HasPrefix(s, "<") {
		if end := strings.IndexAny(s, ">\n"); end > 0 && s[end] == '>' {
			return s[:end+1]
		}
	}
	depth := 0
	for i := 0; i < len(s); i++ {
		switch c := s[i]; {
		case c == '\\':
			i++
		case c == '(':
			depth++
		case c == ')':
			if depth--; depth < 0 {
				return s[:i]
			}
		case c <= ' ':
			return s[:i]
		}
	}
	return s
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
