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
// Ordinary links to other sites are allowed, and so is anything that the
// editor is sure to show as code (contributeCode). In the rest of a Markdown
// body every tag and image counts, whatever is around it, and one that is not
// written plainly on one line is refused.

// contributeFlowRefusal is shown for every flowchart the original does not
// have.
const contributeFlowRefusal = "投稿暂不支持新增或修改流程图，请在正文里用文字说明（原文已有的流程图请原样保留）"

// contributeRefs is what a body draws, loads and names: key -> as named to
// the visitor.
type contributeRefs struct {
	// text: the body without the code certain to be shown as code
	text     string
	markdown bool
	flows    map[string]string
	blocks   map[string]string // ::: blocks, images and attributes not written plainly
	// resourceKey; those of the rich text editor without an address (the
	// file was never uploaded) are numbered with count
	resources map[string]string
	files     map[string]string // uploaded files
	styles    map[string]string
	count     map[string]int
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
		list := make([]string, len(findings))
		for i, f := range findings {
			list[i] = f.String()
		}
		return "正文含有不允许的内容：" + contributeList(list)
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
		{had.resources, now.resources, "暂不支持新增图片、附件、音视频、绘图和内嵌页面，只能保留原文里已有的；请删除：", code},
		{had.files, now.files, "不能引用原文里没有的站内文件；请删除：", ""},
		{had.styles, now.styles, "样式只支持颜色、字体、字号、对齐、缩进和宽度，请删除：", code},
	} {
		if added := addedTo(check.had, check.now); len(added) > 0 {
			return check.what + contributeList(added) + check.how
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
	sort.Strings(out)
	return slices.Compact(out)
}

// contributeList names at most 5 of what is refused, shortened.
func contributeList(list []string) string {
	more := ""
	if len(list) > 5 {
		more = fmt.Sprintf(" 等 %d 处", len(list))
		list = list[:5]
	}
	for i, a := range list {
		if r := []rune(a); len(r) > 80 {
			list[i] = string(r[:80]) + "…"
		}
	}
	return strings.Join(list, "、") + more
}

func newContributeRefs(markdown bool, body string) *contributeRefs {
	body = mdNewlines.Replace(body)
	r := &contributeRefs{
		text: body, markdown: markdown, flows: map[string]string{}, blocks: map[string]string{}, resources: map[string]string{}, budget: mdTagScanBudget,
		files: staticFileKeys(body), styles: map[string]string{}, count: map[string]int{},
	}
	if !markdown {
		r.readTags()
		return r
	}
	r.text, r.flows = contributeCode(body)
	r.readImages()
	r.readTags()
	for i, l := range strings.Split(r.text, "\n") {
		if contributeFlowFence(l) { // it may take in anything after it
			r.flows["md:"+strings.TrimRight(strings.Join(strings.Split(body, "\n")[i:], "\n"), "\n")] = "流程图"
			break
		}
	}
	for _, m := range contributeUnknown.FindAllString(contributeKnown.ReplaceAllString(r.text, ""), -1) {
		r.blocks[m] = m
	}
	return r
}

var (
	// ::: blocks of the editor that only hold other content
	contributeKnown = regexp.MustCompile(`:::(?:alert|details(?:Summary|Content)?)\b`)
	// another one, with its attributes (they may start on a later line)
	contributeUnknown = regexp.MustCompile(`:::[^\S\n]*[^\s:{}]+(?:[\s\v\x{FEFF}]*\{[^}]*(?:\}|$))?`)
)

// addResource returns whether there is an address.
func (r *contributeRefs) addResource(address string) bool {
	key := resourceKey(address)
	if key != "" {
		r.resources[key] = address
	}
	return key != ""
}

// contributeFlowFence: whether a line may open a block the editor draws as a
// flowchart (it takes ```mermaid only; other cases, escapes and entities are
// refused too).
func contributeFlowFence(line string) bool {
	return mdMermaidOpen.MatchString(strings.ToLower(html.UnescapeString(strings.ReplaceAll(line, `\`, ""))))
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
	// an absolute address or path
	contributeAddress = regexp.MustCompile(`^(?:https?:|data:|blob:|[/\\])`)
	// a tag on one line, and one without the value of an attribute
	contributeWholeTag = regexp.MustCompile("^" + contributeTag)
	contributeBareTag  = regexp.MustCompile(`^<[^=>\n]*>`)
)

// addStyle notes a style that may only be there when the original has it.
func (r *contributeRefs) addStyle(key, what string) {
	r.styles[strings.Join(strings.Fields(strings.ToLower(key)), "")] = what
}

// readTags collects what the tags of the body load, draw and style, each "<"
// read as the start of a tag on its own (so that nothing before it can hide
// it). In Markdown the editor may cut the start of a line, or go on over an
// empty one, so a tag that is not on one line may only stay as it is, with the
// rest of its paragraph.
func (r *contributeRefs) readTags() {
	last := strings.LastIndexByte(r.text, '=')
	for i := 0; i+1 < len(r.text) && r.budget >= 0; i++ {
		if r.text[i] != '<' || !isASCIILetter(r.text[i+1]) {
			continue
		}
		s := r.text[i:]
		tag, whole := s, true
		if r.markdown {
			if tag = contributeWholeTag.FindString(s); tag == "" {
				if i > last || contributeBareTag.MatchString(s) {
					continue // no attribute has a value
				}
				tag, whole = s, false
			}
		}
		// the editor ends a tag that is not finished
		z := xhtml.NewTokenizer(io.MultiReader(strings.NewReader(tag), strings.NewReader(">")))
		tt := z.Next()
		read := min(len(z.Raw()), len(s))
		if tt == xhtml.StartTagToken || tt == xhtml.SelfClosingTagToken {
			r.readTag(z, s)
		}
		if !whole {
			if end := strings.Index(s[read:], "\n\n"); end >= 0 {
				read += end
			} else {
				read = len(s)
			}
			r.blocks[s[:read]] = s[:read]
			i += read - 1 // the rest may only stay as it is, too
		}
		r.budget -= read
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
	case strings.EqualFold(strings.TrimSpace(typ), "flow") && !drawn:
		r.flows["html:"] = "流程图"
	}
	address := false
	for _, a := range attrs {
		// only on an ordinary link does href wait for a click
		address = r.readAttr(a[0], a[1], download || tag != "a") || address
	}
	if media != "" && !address && !r.markdown { // the file was never uploaded
		r.count[media]++
		r.resources[media+strconv.Itoa(r.count[media])] = "没有文件的" + media
	}
	if class, _ := attrValue(attrs, "class"); strings.Contains(strings.ToLower(class), "mermaid") {
		// not drawn today, but the same block in Markdown is
		block, _, _ := strings.Cut(s, "</")
		r.flows["code:"+block] = "流程图"
		r.budget -= len(block)
	}
}

// readAttr collects what an attribute loads, draws or styles, and returns
// whether it holds an address. loads: whether href does.
func (r *contributeRefs) readAttr(k, v string, loads bool) bool {
	switch {
	case strings.HasPrefix(k, "on") || strings.HasPrefix(k, "v-") || strings.ContainsAny(k, "@:#."):
		// onclick (refused by CheckMCPContent), @click, :src, v-if: the editor
		// knows none
	case contributeLoads.MatchString(k), k == "href" && loads:
		return r.addResource(v)
	case k == "href":
		// a browser leaves out line breaks and tabs in an address
		maps.Copy(r.files, staticFileKeys(normalizeURL(v)))
	case k == "data-code":
		r.flows["html:"+v] = "流程图"
	case strings.HasSuffix(k, "style"):
		for _, decl := range strings.Split(v, ";") {
			if !contributePlainStyle.MatchString(decl) {
				r.addStyle(decl, "style 里的 "+strings.TrimSpace(decl))
			}
		}
	case !contributeTextAttrs[k]:
		if contributeAddress.MatchString(normalizeURL(v)) {
			r.addResource(v)
		}
		if !contributePlainValue.MatchString(v) { // the editor may put it into a style
			r.addStyle(k+"="+v, k+" 的值 "+v)
		}
	}
	return false
}

// contributeStyleValue: what cannot be more than the value of one
// declaration, and loads nothing (the functions compute a colour or a size).
const contributeStyleValue = `(?:[^;{}\\(]|\b(?:rgba?|hsla?|hwb|(?:ok)?lab|(?:ok)?lch|color(?:-mix)?|light-dark|var|calc|min|max|clamp)\()*$`

var (
	contributePlainValue = regexp.MustCompile(`(?i)^` + contributeStyleValue)
	// the properties the editor writes, and borders: a visitor could use
	// others to cover the page the reviewer works on
	contributePlainStyle = regexp.MustCompile(`(?i)^\s*(?:$|(?:color|background(?:-color)?|font-(?:family|size|style|weight)|line-height|text-(?:align|decoration)|` +
		`vertical-align|margin-left|(?:min-|max-)?width|height|padding|border(?:-(?:color|radius|style|width))?|--default-cell-min-width)\s*:` + contributeStyleValue + `)`)
)

const contributeAlt = "^!\\[(?:[^\\[\\]\\\\\n`<]|\\[[^\\[\\]\\\\\n`<]*\\])*\\]" // at most one level of brackets

var (
	// an inline image written plainly on one line, with its address
	contributeImage = regexp.MustCompile(contributeAlt + "\\( *(<[^<>\\\\\n]*>|(?:[^\\s\\pZ\\pC()<>\\\\]|\\([^\\s\\pZ\\pC()<>\\\\]*\\))+)(?: +(?:\"[^\"\\\\\n]*\"|'[^'\\\\\n]*'))? *\\)")
	// text, or an image when the body defines its label
	contributeRefImage = regexp.MustCompile(contributeAlt + "(?:\\[[^\\[\\]\\\\\n`<]*\\])?(?:[^(\\[]|$)")
	// what may define one, with an address that may be on the next line
	contributeDefinition = regexp.MustCompile(`\]:[^\S\n]*\n?.*`)
)

// readImages collects the address of every "![" of the body, wherever it is.
func (r *contributeRefs) readImages() {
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
	if byReference {
		for _, m := range contributeDefinition.FindAllString(r.text, -1) {
			r.blocks[m] = m
		}
	}
}

// mdAddress is a Markdown link address as the parser reads it (without <>,
// entities decoded, backslash escapes removed).
func mdAddress(dest string) string {
	dest = strings.TrimSuffix(strings.TrimPrefix(dest, "<"), ">")
	return mdBackslashEsc.ReplaceAllString(html.UnescapeString(dest), "$1")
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
	s = strings.ReplaceAll(mdBackslashEsc.ReplaceAllString(html.UnescapeString(s), "$1"), `\`, "/")
	return contributePercent.ReplaceAllStringFunc(s, func(m string) string {
		n, _ := strconv.ParseUint(m[1:], 16, 8)
		return string([]byte{byte(n)})
	})
}
