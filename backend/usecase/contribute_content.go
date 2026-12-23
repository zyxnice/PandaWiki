package usecase

import (
	"fmt"
	"html"
	"path"
	"regexp"
	"slices"
	"sort"
	"strings"

	"github.com/yuin/goldmark/ast"
	"github.com/yuin/goldmark/text"
	xhtml "golang.org/x/net/html"

	"github.com/chaitin/panda-wiki/domain"
)

// Checks on the body of a contribution, on top of the ones every body
// written from outside the console gets (CheckMCPContent).
//
// A visitor cannot upload files for a contribution (there is no record of
// who uploaded a file, so "their own upload" could not be told from
// somebody else's). A contribution may therefore only load, embed or offer
// for download what the document it changes already does:
//
//   - images, audio, video, embedded pages and attachments, from any
//     address, must be in the original;
//   - uploaded files (/static-file/...) may not be named anywhere, not even
//     in a link or in text, unless the original names them;
//   - a style may not load or cover anything (contribute_content_style.go);
//   - a flowchart may not name an address, load anything or bring its own
//     styles and tags along (contribute_content_mermaid.go).
//
// An image or attachment without an address is one whose file was never
// uploaded: it is refused too, so that nothing is lost silently.
//
// Ordinary links to other sites are allowed. Where the editor and this
// check could read a body differently, the check assumes the reading that
// refuses.

// contributeMaxImages: a Markdown body with more "![" than this is refused
// (each is looked at on its own).
const contributeMaxImages = 2000

// contributeRefs is what a body loads and names.
type contributeRefs struct {
	// resources: address (resourceKey) -> as written, of everything the
	// page loads, embeds or offers for download
	resources map[string]string
	// files: keys of uploaded files named anywhere in the source
	files map[string]bool
	// split: how often an uploaded file is only named when tabs and line
	// breaks are left out, as a browser does in an address
	split int
	// styles: what only the original may style (readStyle, readAttrValue),
	// named for the visitor
	styles map[string]string
	// flows: the code of every flowchart
	flows map[string]bool
	// unfinished: images, attachments and embedded pages without an
	// address: what it is -> how many
	unfinished map[string]int
	// tooMany: more images, tags or flowcharts than can be checked
	tooMany bool
}

func (r *contributeRefs) add(address string) {
	if key := resourceKey(address); key != "" {
		r.resources[key] = address
	}
}

// checkContributeRefs explains what body loads or names that base (the
// original; "" for a new document) does not ("" when nothing).
func checkContributeRefs(markdown bool, base, body string) string {
	now := newContributeRefs(markdown, body)
	if now.tooMany {
		return "图片、标签或流程图太多，无法检查，请拆成多篇"
	}
	had := newContributeRefs(markdown, base)
	// the editor may not show other code as code, so it is checked too
	code := ""
	if markdown {
		code = "（如果是代码示例，请放进顶格、前面空一行并且有结束标记的 ``` 代码块）"
	}
	var added []string
	// first: some of a flowchart in a list or quote is also read as text below
	for flow := range now.flows {
		if !had.flows[flow] {
			added = append(added, flowProblems(flow)...)
		}
	}
	if len(added) > 0 {
		slices.Sort(added)
		added = slices.Compact(added)
		return strings.Join(added[:min(len(added), 3)], "；")
	}
	for what, n := range now.unfinished {
		if n > had.unfinished[what] {
			added = append(added, what)
		}
	}
	if len(added) > 0 {
		return "暂不支持上传图片、附件、音视频和绘图，以下内容没有文件，请删除后再提交：" + listAddresses(added) + code
	}
	for key, address := range now.resources {
		if _, ok := had.resources[key]; !ok {
			added = append(added, address)
		}
	}
	if len(added) > 0 {
		return "暂不支持新增图片、附件、音视频和内嵌页面，只能保留原文里已有的；请删除：" + listAddresses(added) + code
	}
	for key := range now.files {
		if !had.files[key] {
			added = append(added, "/"+domain.Bucket+"/"+key)
		}
	}
	if len(added) > 0 {
		return "不能引用原文里没有的站内文件；请删除：" + listAddresses(added)
	}
	if now.split > had.split {
		return "站内文件的地址不能换行或含有制表符"
	}
	for key, what := range now.styles {
		if _, ok := had.styles[key]; !ok {
			added = append(added, what)
		}
	}
	if len(added) > 0 {
		return "样式只支持颜色、字体、字号、对齐、缩进和宽度，请删除：" + listAddresses(added) + code
	}
	return ""
}

// listAddresses names at most 5 addresses, shortened.
func listAddresses(list []string) string {
	sort.Strings(list)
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
	r := &contributeRefs{resources: map[string]string{}, styles: map[string]string{}, flows: map[string]bool{}, unfinished: map[string]int{}}
	r.files, r.split = staticFileKeys(body)
	if markdown {
		r.readMarkdown(mdNewlines.Replace(body))
	} else {
		z := xhtml.NewTokenizer(strings.NewReader(body))
		for tt := z.Next(); tt != xhtml.ErrorToken; tt = z.Next() {
			if tt == xhtml.StartTagToken || tt == xhtml.SelfClosingTagToken {
				r.readTag(z)
			}
		}
	}
	return r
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

// readTag collects what the start tag z has just read loads and styles.
func (r *contributeRefs) readTag(z *xhtml.Tokenizer) {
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
	if typ, _ := attrValue(attrs, "data-type"); typ == "excalidraw" {
		media = "绘图"
	}
	address := false
	for _, a := range attrs {
		k, v := a[0], a[1]
		switch {
		case contributeLoadAttrs[k], k == "href" && (download || tag != "a"):
			// only on an ordinary link does href wait for a click (an
			// <image> in a flowchart label loads it)
			r.add(v)
			address = address || resourceKey(v) != ""
		case k == "style":
			r.readStyle(v)
		case k == "data-code":
			r.addFlow(v)
		case !contributeTextAttrs[k]:
			if looksLikeAddress(v) {
				r.add(v)
			}
			if editorAttr(k) {
				r.readAttrValue(k, v)
			}
		}
	}
	if media != "" && !address {
		r.unfinished[media]++
	}
}

// editorAttr: whether the editor could read an attribute of this name. It
// knows none like onclick, @click, :style or v-if, which only stand in
// examples of code.
func editorAttr(name string) bool {
	return !strings.HasPrefix(name, "on") && !strings.HasPrefix(name, "v-") && !strings.ContainsAny(name, "@:#.")
}

// contributeInlineImage: an inline image, "![alt](address", alt with at
// most one level of brackets
var contributeInlineImage = regexp.MustCompile(`^!\[(?:[^\[\]\\]|\\.|\[(?:[^\[\]\\]|\\.)*\])*\]\(\s*(<[^>\n]*>|[^\s)]+)`)

// readMarkdown collects the images (as the CommonMark parser sees them, and
// every "![" outside top-level code blocks whatever it is), the HTML tags
// and the flowcharts of src.
func (r *contributeRefs) readMarkdown(src string) {
	starts := mdLineStarts(src)
	masked := []byte(src)
	// a body too large to parse is refused by CheckMCPContent; of an
	// original like that only the text is read
	if slow, big := mdTooComplex(src); !slow && !big {
		source := []byte(src)
		fences := map[int]int{}
		_ = ast.Walk(mcpMarkdownParser.Parse(text.NewReader(source)), func(n ast.Node, entering bool) (ast.WalkStatus, error) {
			if !entering {
				return ast.WalkContinue, nil
			}
			switch v := n.(type) {
			case *ast.Image:
				if len(v.Destination) == 0 {
					r.unfinished[contributeMediaTags["img"]]++
				}
				r.add(mdAddress(string(v.Destination)))
			case *ast.FencedCodeBlock:
				if l := v.Lines(); l.Len() > 0 && v.Parent().Kind() == ast.KindDocument {
					fences[l.At(0).Start] = l.At(l.Len() - 1).Stop
				}
			}
			return ast.WalkContinue, nil
		})
		for _, f := range mdTrustedFences(src, starts, fences) {
			if from := strings.LastIndexByte(src[:max(f.from-1, 0)], '\n') + 1; strings.Contains(strings.ToLower(strings.ReplaceAll(src[from:f.from], `\`, "")), "mermaid") {
				r.addFlow(src[f.from:f.to])
			}
			for i := f.from; i < f.to; i++ {
				if masked[i] != '\n' {
					masked[i] = ' '
				}
			}
		}
	}
	body := string(masked)
	r.readImages(body)
	r.readTags(body)
	// flowcharts in a list, a quote or any other untrusted block, with and
	// without the markers of the list or quote
	left := 2 * MCPMaxDocBytes // blocks that are not closed overlap
	if !mdMermaidBlocks(body, starts, func(_ int, code, stripped string) {
		if left -= len(code); left < 0 {
			r.tooMany = true
			return
		}
		r.addFlow(code)
		r.addFlow(stripped)
	}) {
		r.tooMany = true
	}
}

// readTags collects what the HTML tags in body load, each "<" read as the
// start of a tag on its own.
func (r *contributeRefs) readTags(body string) {
	budget := mdTagScanBudget
	for i := 0; i < len(body); i++ {
		if body[i] != '<' || i+1 >= len(body) || !isASCIILetter(body[i+1]) {
			continue
		}
		s := body[i:min(len(body), i+mdLongTag)]
		if end := strings.IndexByte(s, '>'); end > 1 && end <= 16 {
			if name := strings.ToLower(s[1:end]); mdPlainTagName(name) && contributeMediaTags[name] == "" {
				continue // no attributes
			}
		}
		z := xhtml.NewTokenizer(strings.NewReader(s))
		tt := z.Next()
		if budget -= len(z.Raw()); budget < 0 {
			r.tooMany = true
			return
		}
		if tt == xhtml.StartTagToken || tt == xhtml.SelfClosingTagToken {
			r.readTag(z)
		}
	}
}

// readImages collects the address of every "![" of body.
func (r *contributeRefs) readImages(body string) {
	const window = 4 << 10
	n, byReference := 0, false
	for at := 0; ; at += 2 {
		i := strings.Index(body[at:], "![")
		if i < 0 {
			break
		}
		at += i
		if n++; n > contributeMaxImages {
			r.tooMany = true
			return
		}
		s := body[at:min(len(body), at+window)]
		if m := contributeInlineImage.FindStringSubmatch(s); m != nil {
			r.add(mdAddress(m[1]))
			continue
		}
		// a reference image, deeper brackets, or just text: the next
		// address of the paragraph and every reference address may be it
		byReference = true
		paragraph, _, _ := strings.Cut(s, "\n\n")
		if m := mdInlineDest.FindStringSubmatch(paragraph); m != nil {
			r.add(mdAddress(m[1]))
		}
	}
	if byReference {
		for _, m := range mdRefDest.FindAllStringSubmatch(body, -1) {
			r.add(mdAddress(m[1]))
		}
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
	files, _ := staticFileKeys(normalizeURL(address))
	if len(files) == 1 {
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

// staticFileKeys returns the keys of the uploaded files s names (after
// "static-file/"), with entities, percent encoding and backslashes undone,
// in lower case, and how many more it names once tabs and line breaks are
// left out.
func staticFileKeys(s string) (map[string]bool, int) {
	for range 6 {
		next := decodeAddressText(s)
		if next == s {
			break
		}
		s = next
	}
	s = strings.ToLower(s)
	joined := strings.NewReplacer("\t", "", "\n", "", "\r", "").Replace(s)
	keys := map[string]bool{}
	n := 0
	for rest := s; ; {
		_, after, ok := strings.Cut(rest, domain.Bucket)
		if !ok {
			break
		}
		n++
		rest = after
		end := strings.IndexFunc(after, func(c rune) bool {
			return (c < 'a' || c > 'z') && (c < '0' || c > '9') && !strings.ContainsRune("/._-", c)
		})
		if end < 0 {
			end = len(after)
		}
		// path.Clean as a browser resolves "." and ".." in an address; a
		// full stop after the address is not part of it
		if key := strings.Trim(path.Clean("/"+after[:end]), "/."); key != "" && strings.HasPrefix(after, "/") {
			keys[key] = true
		}
	}
	return keys, strings.Count(joined, domain.Bucket) - n
}

// decodeAddressText undoes one layer of HTML entities, percent encoding and
// backslashes (removed before punctuation as in Markdown, otherwise read as
// "/" as in an address).
func decodeAddressText(s string) string {
	s = html.UnescapeString(s)
	if strings.IndexByte(s, '\\') >= 0 {
		s = strings.ReplaceAll(mdBackslashEsc.ReplaceAllString(s, "$1"), `\`, "/")
	}
	if strings.IndexByte(s, '%') < 0 {
		return s
	}
	var b strings.Builder
	b.Grow(len(s))
	for i := 0; i < len(s); i++ {
		if s[i] == '%' && i+2 < len(s) {
			if hi, lo := unhex(s[i+1]), unhex(s[i+2]); hi >= 0 && lo >= 0 {
				b.WriteByte(byte(hi<<4 | lo))
				i += 2
				continue
			}
		}
		b.WriteByte(s[i])
	}
	return b.String()
}

func unhex(c byte) int {
	switch {
	case c >= '0' && c <= '9':
		return int(c - '0')
	case c|0x20 >= 'a' && c|0x20 <= 'f':
		return int(c|0x20-'a') + 10
	}
	return -1
}
