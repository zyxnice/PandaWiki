package usecase

import (
	"bytes"
	"cmp"
	"context"
	"errors"
	"fmt"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/JohannesKaufmann/dom"
	"github.com/JohannesKaufmann/html-to-markdown/v2/converter"
	"github.com/JohannesKaufmann/html-to-markdown/v2/marker"
	"github.com/JohannesKaufmann/html-to-markdown/v2/plugin/strikethrough"
	"golang.org/x/net/html"

	"github.com/chaitin/panda-wiki/domain"
	"github.com/chaitin/panda-wiki/store/rag"
	"github.com/chaitin/panda-wiki/utils"
)

// Published bodies as Markdown for readers' AI tools. What the converter of the
// retrieval index drops without a word (formulas, attachments on their own
// line, videos, embedded pages, struck out text, raised digits) or flattens
// (task lists, alerts, tables with lists) is kept here, and what Markdown
// cannot say is named; that converter stays as it is, a change would change
// what is indexed.

// mdElement is an element whose attribute "md" is written as it is.
const mdElement = "pw-md"

// mcpReaderConvertTime is far more than a document within the limits takes.
const mcpReaderConvertTime = 5 * time.Second

type mcpReaderMarkdown struct {
	conv *converter.Converter
	time time.Duration // how long a conversion may take
}

func newMCPReaderMarkdown() mcpReaderMarkdown {
	conv := rag.NewHTML2MDConverter()
	conv.Register.Plugin(strikethrough.NewStrikethroughPlugin())
	conv.Register.RendererFor(mdElement, converter.TagTypeInline, func(_ converter.Context, w converter.Writer, n *html.Node) converter.RenderStatus {
		_, _ = w.WriteString(dom.GetAttributeOr(n, "md", ""))
		return converter.RenderSuccess
	}, converter.PriorityEarly)
	for _, tag := range []string{"sup", "sub", "u", "mark"} { // part of Markdown as they are
		conv.Register.RendererFor(tag, converter.TagTypeInline, func(ctx converter.Context, w converter.Writer, n *html.Node) converter.RenderStatus {
			_, _ = w.WriteString("<" + tag + ">")
			ctx.RenderChildNodes(ctx, w, n)
			_, _ = w.WriteString("</" + tag + ">")
			return converter.RenderSuccess
		}, converter.PriorityEarly)
	}
	conv.Register.RendererFor("code", converter.TagTypeInline, renderReaderCode, converter.PriorityEarly)
	conv.Register.RendererFor("blockquote", converter.TagTypeBlock, renderReaderQuote, converter.PriorityEarly)
	conv.Register.RendererFor("table", converter.TagTypeBlock, renderReaderTable, converter.PriorityEarly)
	conv.Register.UnEscaper(func(chars []byte, i int) int {
		switch {
		case chars[i] == '$' && i+1 < len(chars) && chars[i+1] != ' ' && chars[i+1] != '\n': // starts a formula
			return 1
		case chars[i] == '=' && i > 1 && chars[i-2] == '\n': // makes a heading of the line above
			return 1
		}
		return -1
	}, converter.PriorityStandard)
	return mcpReaderMarkdown{conv, mcpReaderConvertTime}
}

// convert returns body as Markdown whose links work outside the site at
// baseURL, and what of it Markdown cannot say. The error is rag.ErrTooComplex
// for a document that is not converted because of its structure.
//
// It ends soon after ctx or m.time.
func (m mcpReaderMarkdown) convert(ctx context.Context, body, contentType, baseURL string) (md string, lost []string, err error) {
	baseURL = strings.TrimSuffix(baseURL, "/")
	if contentType == domain.ContentTypeMD || !utils.IsLikelyHTML(body) { // as the site shows it
		md, err = completeMarkdownLinks(body, baseURL)
		return md, nil, err
	}
	doc, err := rag.ParseHTML(body)
	if err != nil {
		return "", nil, err
	}
	e := readerHTML{baseURL: baseURL}
	e.rewrite(doc)
	if err := rag.CheckHTML(doc, false); err != nil {
		return "", nil, err
	}
	limited, cancel := context.WithTimeout(ctx, m.time)
	defer cancel()
	md, err = rag.ConvertHTML(limited, m.conv, doc)
	if errors.Is(err, context.DeadlineExceeded) && ctx.Err() == nil {
		err = rag.ErrTooComplex
	}
	return md, e.lost, err
}

// readerHTML makes the elements of our editor ones the converter knows
// (usecase/testdata/mcp_reader_editor.json has each of them).
type readerHTML struct {
	baseURL string
	lost    []string
	struck  bool // in an element whose style strikes all text in it
}

func (e *readerHTML) lose(what string) {
	if !slices.Contains(e.lost, what) {
		e.lost = append(e.lost, what)
	}
}

var (
	styleColor      = regexp.MustCompile(`(?:^|;)\s*color:\s*(?:[^;\s]*)`)
	styleBackground = regexp.MustCompile(`(?:^|;)\s*background(?:-color)?:`)
	styleStrike     = regexp.MustCompile(`(?i)(?:^|;)\s*text-decoration(?:-line)?\s*:[^;]*\bline-through`)
	styleRaised     = regexp.MustCompile(`(?i)(?:^|;)\s*vertical-align\s*:\s*(super|sub)\b`)
	alertKinds      = map[string]string{"info": "[!NOTE]", "success": "[!TIP]", "warning": "[!WARNING]", "error": "[!CAUTION]"}
)

// rewrite rewrites n and what is below it.
func (e *readerHTML) rewrite(n *html.Node) {
	if n.Type == html.TextNode {
		return
	}
	attr := func(name string) string { return dom.GetAttributeOr(n, name, "") }
	if n.Data == "a" && attr("href") == "" {
		if to := attr("data-unsupported-href"); strings.HasPrefix(to, "/") { // a card of a page of the site
			n.Attr = append(slices.DeleteFunc(n.Attr, func(a html.Attribute) bool { return a.Key == "href" }), html.Attribute{Key: "href", Val: to})
		} else {
			n.Data, n.DataAtom, n.Attr = "span", 0, nil
		}
	}
	for i, a := range n.Attr {
		if (a.Key == "src" || a.Key == "href" || a.Key == "data-url") && strings.HasPrefix(a.Val, "/") && !strings.HasPrefix(a.Val, "//") {
			n.Attr[i].Val = e.baseURL + a.Val
		}
	}
	style := attr("style")
	switch cell := n.Data == "td" || n.Data == "th"; {
	case cell && styleBackground.MatchString(style):
		e.lose("单元格底色")
	case styleBackground.MatchString(style):
		e.lose("文字底色")
	}
	if c := styleColor.FindString(style); c != "" && !strings.HasSuffix(c, "inherit") {
		e.lose("文字颜色")
	}
	if !e.struck && styleStrike.MatchString(style) {
		e.struck = true
		defer func() { e.struck = false }()
		e.strike(n)
	}
	if m := styleRaised.FindStringSubmatch(style); m != nil && n.Data != "sup" && n.Data != "sub" {
		if hasBlock(n) {
			e.lose("整段的上标或下标")
		} else {
			mark(n, map[string]string{"super": "sup", "sub": "sub"}[strings.ToLower(m[1])])
		}
	}
	if indent := attr("data-indent"); indent != "" && indent != "0" {
		e.lose("段落缩进")
	}
	switch kind := attr("data-type"); {
	case kind == "inline-math":
		setMarkdown(n, "$"+oneLine(attr("data-latex"))+"$")
	case kind == "block-math":
		setMarkdown(n, "$$\n"+strings.TrimSpace(attr("data-latex"))+"\n$$")
	case kind == "emoji":
		setMarkdown(n, cmp.Or(oneLine(dom.CollectText(n)), ":"+attr("data-name")+":"))
	case kind == "flow":
		code := &html.Node{Type: html.ElementNode, Data: "code", Attr: []html.Attribute{{Key: "class", Val: "language-mermaid"}}}
		code.AppendChild(&html.Node{Type: html.TextNode, Data: attr("data-code")})
		n.Data, n.DataAtom, n.Attr, n.FirstChild, n.LastChild = "pre", 0, nil, nil, nil
		n.AppendChild(code)
	case kind == "upload-progress" || kind == "inline-upload-progress":
		e.lose("没有上传完的文件")
		setMarkdown(n, mdLabel.Replace("（没有上传完的文件："+oneLine(attr("data-file-name"))+"）"))
	case kind == "taskList":
		n.Attr = nil // an ordinary list, whose items start with a box
	case kind == "taskItem":
		box := "[ ] "
		if attr("data-checked") == "true" {
			box = "[x] "
		}
		if label := firstChild(n); label != nil && label.Data == "label" {
			n.RemoveChild(label)
		}
		first := firstChild(n) // not one of an item in it
		for first != nil && first.Data == "div" {
			first = firstChild(first)
		}
		if first == nil || first.Data != "p" {
			first = n
		}
		insertMarkdown(first, box)
	case attr("data-tag") == "attachment":
		setMarkdown(n, mdLink("附件："+attr("data-title"), attr("data-url")))
	case attr("data-node") == "alert":
		n.Data, n.DataAtom = "blockquote", 0
		if kind := alertKinds[attr("data-variant")]; kind != "" {
			p := &html.Node{Type: html.ElementNode, Data: "p"}
			n.InsertBefore(p, n.FirstChild)
			insertMarkdown(p, kind)
		}
	case attr("data-tooltip") != "":
		if tip := attr("data-tooltip"); !tooltipGoesOn(n, tip) {
			n.AppendChild(&html.Node{Type: html.TextNode, Data: "（提示：" + oneLine(tip) + "）"})
		}
	case n.Data == "video":
		setMarkdown(n, mdLink("视频", attr("src")))
	case n.Data == "audio":
		setMarkdown(n, mdLink(strings.TrimSuffix("音频："+attr("title"), "："), attr("src")))
	case n.Data == "iframe":
		setMarkdown(n, mdLink("内嵌网页", attr("src")))
	case n.Data == "a" && kind == "" && attr("type") == "block" && n.Parent.Data != "p":
		inParagraph(n)
	case n.Data == "pre" && attr("data-title") != "":
		p := &html.Node{Type: html.ElementNode, Data: "p"}
		p.AppendChild(&html.Node{Type: html.TextNode, Data: attr("data-title")})
		n.Parent.InsertBefore(p, n)
	case n.Data == "ol" && attr("type") != "" && attr("type") != "1":
		e.lose("列表的编号样式（这里都写成数字）")
	case n.Data == "strong" || n.Data == "em":
		// the converter makes one of those next to each other, also of a bold
		// and an italic one
		if next := n.NextSibling; next != nil && next.Data != n.Data && (next.Data == "strong" || next.Data == "em") {
			between := &html.Node{Type: html.ElementNode, Data: "span"}
			n.Parent.InsertBefore(between, next)
			setMarkdown(between, "<!-- -->")
		}
	case n.Data == "object" || n.Data == "embed" || n.Data == "canvas" || n.Data == "svg":
		e.lose("嵌入的图形")
	}
	for c := n.FirstChild; c != nil; {
		next := c.NextSibling // c may move into a paragraph
		e.rewrite(c)
		c = next
	}
}

// hasBlock tells whether paragraphs, lists or cells are in n.
func hasBlock(n *html.Node) bool {
	return dom.ContainsNode(n, func(c *html.Node) bool { return isBlock(c) })
}

func isBlock(n *html.Node) bool {
	name := dom.NodeName(n)
	return dom.NameIsBlockNode(name) || name == "tr" || name == "td" || name == "th" || name == "caption"
}

// mark puts what is in n, which has no blocks, into an element of that tag,
// which says the same as the style of n.
func mark(n *html.Node, tag string) {
	if n.FirstChild == nil {
		return
	}
	if n.Data == "span" && !slices.ContainsFunc(n.Attr, func(a html.Attribute) bool { return strings.HasPrefix(a.Key, "data-") }) {
		n.Data, n.DataAtom = tag, 0 // the converter makes one of those next to each other
		return
	}
	markRun(n.FirstChild, nil, tag)
}

// markRun puts first and what is after it, before end, into an element.
func markRun(first, end *html.Node, tag string) {
	m := &html.Node{Type: html.ElementNode, Data: tag}
	first.Parent.InsertBefore(m, first)
	for c := first; c != end; {
		next := c.NextSibling
		c.Parent.RemoveChild(c)
		m.AppendChild(c)
		c = next
	}
}

// strike strikes out the text of n, that of each paragraph in it for itself.
func (e *readerHTML) strike(n *html.Node) {
	if n.Data == "pre" {
		e.lose("代码块的删除线")
		return
	}
	if !hasBlock(n) {
		mark(n, "s")
		return
	}
	var first *html.Node // of what is before the next block
	for c := n.FirstChild; ; c = c.NextSibling {
		block := c != nil && (isBlock(c) || hasBlock(c))
		if first != nil && (c == nil || block) {
			markRun(first, c, "s")
			first = nil
		}
		if c == nil {
			return
		}
		if block {
			e.strike(c)
		} else if first == nil && (c.Type == html.ElementNode || strings.TrimSpace(c.Data) != "") && c.Type != html.CommentNode {
			first = c
		}
	}
}

// tooltipGoesOn tells whether the text after n in its paragraph has the same
// tooltip: other formats divide one into several elements.
func tooltipGoesOn(n *html.Node, tip string) bool {
	for ; n != nil && !dom.NameIsBlockNode(n.Data); n = n.Parent {
		next := n.NextSibling
		for next != nil && next.Type == html.ElementNode && next.FirstChild != nil && dom.GetAttributeOr(next, "data-tooltip", "") == "" {
			next = next.FirstChild
		}
		if next != nil {
			return dom.GetAttributeOr(next, "data-tooltip", "") == tip
		}
	}
	return false
}

// firstChild returns the first element in n.
func firstChild(n *html.Node) *html.Node {
	c := n.FirstChild
	for c != nil && c.Type != html.ElementNode {
		c = c.NextSibling
	}
	return c
}

// insertMarkdown writes md at the start of n.
func insertMarkdown(n *html.Node, md string) {
	b := &html.Node{Type: html.ElementNode, Data: "span"}
	n.InsertBefore(b, n.FirstChild)
	setMarkdown(b, md)
}

// setMarkdown makes n one that is written as md; a block stays one.
func setMarkdown(n *html.Node, md string) {
	for p := n.Parent; p != nil; p = p.Parent {
		if p.Data == "td" || p.Data == "th" {
			md = strings.TrimRight(oneLine(md), " ") + md[len(strings.TrimRight(md, " ")):]
			break
		}
	}
	block := n.Data != "span" && n.Parent != nil && n.Parent.Data != "p"
	n.Data, n.DataAtom, n.Attr = mdElement, 0, []html.Attribute{{Key: "md", Val: md}}
	// not written, but without it the spaces around an empty element are one
	n.FirstChild, n.LastChild = nil, nil
	n.AppendChild(&html.Node{Type: html.TextNode, Data: "x"})
	if block {
		inParagraph(n)
	}
}

func inParagraph(n *html.Node) {
	p := &html.Node{Type: html.ElementNode, Data: "p"}
	n.Parent.InsertBefore(p, n)
	n.Parent.RemoveChild(n)
	p.AppendChild(n)
}

func oneLine(s string) string { return strings.Join(strings.Fields(s), " ") }

var (
	mdLabel = strings.NewReplacer(`\`, `\\`, "[", `\[`, "]", `\]`)
	mdURL   = strings.NewReplacer(" ", "%20", "(", "%28", ")", "%29", "<", "%3C", ">", "%3E", "\n", "")
)

func mdLink(label, link string) string {
	if u, err := url.Parse(link); link == "" || err != nil || (u.Scheme != "http" && u.Scheme != "https" && u.Scheme != "") {
		return mdLabel.Replace(oneLine(label))
	}
	return "[" + mdLabel.Replace(oneLine(label)) + "](" + mdURL.Replace(link) + ")"
}

var emptyLines = regexp.MustCompile(`\n(?:[ \t]*\n){2,}`)

// renderReaderQuote writes a quote; the converter's own lets the code in it
// end the quote.
func renderReaderQuote(ctx converter.Context, w converter.Writer, n *html.Node) converter.RenderStatus {
	var b bytes.Buffer
	ctx.RenderChildNodes(ctx, &b, n)
	text := bytes.TrimSpace(b.Bytes())
	if len(text) == 0 {
		return converter.RenderSuccess
	}
	text = emptyLines.ReplaceAll(text, []byte("\n\n"))
	text = bytes.ReplaceAll(text, []byte("\n"), []byte("\n> "))
	text = bytes.ReplaceAll(text, marker.BytesMarkerCodeBlockNewline, append(slices.Clone(marker.BytesMarkerCodeBlockNewline), "> "...))
	_, _ = w.WriteString("\n\n> " + string(text) + "\n\n")
	return converter.RenderSuccess
}

// renderReaderCode writes code in a line; the converter's own makes the spaces
// in it one.
func renderReaderCode(_ converter.Context, w converter.Writer, n *html.Node) converter.RenderStatus {
	var b strings.Builder
	for c := range n.Descendants() {
		switch {
		case c.Type == html.TextNode:
			b.WriteString(c.Data)
		case c.Data == "br" || c.Data == "div":
			b.WriteByte(' ')
		}
	}
	code := strings.NewReplacer("\r\n", " ", "\n", " ").Replace(b.String())
	longest, run := 0, 0
	for _, c := range code {
		if run++; c != '`' {
			run = 0
		}
		longest = max(longest, run)
	}
	fence := strings.Repeat("`", longest+1)
	if strings.Trim(code, " ") != "" && (code[0] == '`' || code[len(code)-1] == '`' || (code[0] == ' ' && code[len(code)-1] == ' ')) {
		code = " " + code + " " // Markdown takes one away at each end
	}
	_, _ = w.WriteString(fence + code + fence)
	return converter.RenderSuccess
}

// ---- tables ----

type mdCell struct {
	tag, spans, text string
}

var (
	blankLines = regexp.MustCompile(`\s*\n\s*\n`)
	lineEnd    = regexp.MustCompile(` *\n`)
)

// renderReaderTable writes a table with a line for each row, those of a cell
// divided by <br>, or as HTML when it has merged cells or cells with code or
// tables, which that cannot say.
func renderReaderTable(ctx converter.Context, w converter.Writer, table *html.Node) converter.RenderStatus {
	var rows [][]mdCell
	asHTML, columns := false, 0
	for _, tr := range rag.TableRows(table) {
		var row []mdCell
		for td := tr.FirstChild; td != nil; td = td.NextSibling {
			if name := dom.NodeName(td); name != "td" && name != "th" {
				continue
			}
			c := mdCell{tag: td.Data}
			for _, name := range []string{"colspan", "rowspan"} {
				if n, _ := strconv.Atoi(dom.GetAttributeOr(td, name, "")); n > 1 {
					c.spans += fmt.Sprintf(` %s="%d"`, name, n)
				}
			}
			var b bytes.Buffer
			ctx.RenderChildNodes(ctx, &b, td)
			c.text = string(ctx.UnEscapeContent(bytes.TrimSpace(b.Bytes())))
			asHTML = asHTML || c.spans != "" || dom.ContainsNode(td, func(n *html.Node) bool { return dom.NodeName(n) == "pre" || dom.NodeName(n) == "table" })
			row = append(row, c)
		}
		rows, columns = append(rows, row), max(columns, len(row))
	}
	if columns == 0 {
		_, _ = w.WriteString("\n\n")
		ctx.RenderChildNodes(ctx, w, table)
		_, _ = w.WriteString("\n\n")
		return converter.RenderSuccess
	}
	var b strings.Builder
	b.WriteString("\n\n")
	for caption := table.FirstChild; caption != nil; caption = caption.NextSibling { // not that of a table in it
		if dom.NodeName(caption) == "caption" {
			var c bytes.Buffer
			ctx.RenderChildNodes(ctx, &c, caption)
			b.Write(bytes.TrimSpace(c.Bytes()))
			b.WriteString("\n\n")
		}
	}
	if asHTML {
		b.WriteString("<table>\n")
		for _, row := range rows {
			b.WriteString("<tr>")
			for _, c := range row {
				if strings.Contains(c.text, "\n") || bytes.Contains([]byte(c.text), marker.BytesMarkerCodeBlockNewline) {
					c.text = "\n\n" + c.text + "\n\n" // Markdown again
				}
				b.WriteString("<" + c.tag + c.spans + ">" + c.text + "</" + c.tag + ">")
			}
			b.WriteString("</tr>\n")
		}
		b.WriteString("</table>")
	} else {
		if slices.ContainsFunc(rows[0], func(c mdCell) bool { return c.tag != "th" }) {
			rows = slices.Insert(rows, 0, nil) // Markdown has no table without a header
		}
		for i, row := range rows {
			for j := range columns {
				text := ""
				if j < len(row) {
					text = lineEnd.ReplaceAllString(blankLines.ReplaceAllString(row[j].text, "\n"), "<br>")
				}
				b.WriteString("| " + strings.ReplaceAll(text, "|", `\|`) + " ")
			}
			b.WriteString("|\n")
			if i == 0 {
				b.WriteString(strings.Repeat("| --- ", columns) + "|\n")
			}
		}
	}
	b.WriteString("\n\n")
	_, _ = w.WriteString(b.String())
	return converter.RenderSuccess
}

// ---- links of Markdown documents ----

// mdSiteLink finds the links to pages and files of the site in Markdown: a
// target, a definition, an attribute, the bare address of an uploaded file.
var mdSiteLink = regexp.MustCompile(`(?m)(?:\]\(\s*<?|^[ >]*\[[^\]\n]+\]:[ \t]*<?|\b(?i:href|src|poster)\s*=\s*["'])(/)(?:[^/]|$)|(?:^|[\s("'<=])(/)static-file/`)

// Limits for Markdown documents, for the same time and memory as those for HTML
// (see store/rag/html_limits.go). Marks are links, backticks and tags of code.
const (
	maxMarkdownBytes = 3 << 20
	maxMarkdownMarks = 300_000
)

func completeMarkdownLinks(body, baseURL string) (string, error) {
	if len(body) > maxMarkdownBytes {
		return "", rag.ErrTooComplex
	}
	links := mdSiteLink.FindAllStringSubmatchIndex(body, maxMarkdownMarks+1)
	marks := mdCodeSpan.FindAllStringIndex(body, maxMarkdownMarks+1)
	if max(len(links), len(marks)) > maxMarkdownMarks {
		return "", rag.ErrTooComplex
	}
	code := markdownCode(body, marks)
	var b strings.Builder
	last := 0
	for _, m := range links {
		at := max(m[2], m[4])
		for len(code) > 0 && code[0][1] <= at {
			code = code[1:]
		}
		if len(code) > 0 && code[0][0] <= at {
			continue
		}
		b.WriteString(body[last:at])
		b.WriteString(baseURL)
		last = at
	}
	return b.String() + body[last:], nil
}

var (
	mdFence    = regexp.MustCompile("^(?:`{3,}[^`\n]*$|~{3,})")
	mdListItem = regexp.MustCompile(`^(?:[-*+]|\d{1,9}[.)])(?:[ \t]+|$)`)
	mdQuote    = regexp.MustCompile(`^(?: {0,3}> ?)+`)
	mdCodeSpan = regexp.MustCompile("(?i)`+|<(?:pre|code)\\b|</(?:pre|code)>")
)

// markdownCode returns where the code in body is, in order; marks are the
// backticks and tags. Where that is not certain it takes more than there is.
func markdownCode(body string, marks [][]int) (code [][2]int) {
	var paragraph [][]int // marks since the last empty line
	flush := func() {
		code = append(code, codeSpans(body, paragraph)...)
		paragraph = nil
	}
	fence, list, blank := "", 0, true // list: where the text of the list item starts
	for start := 0; start < len(body); {
		// marks in a block of code have no meaning
		for len(marks) > 0 && marks[0][0] < start {
			marks = marks[1:]
		}
		end := len(body)
		if i := strings.IndexByte(body[start:], '\n'); i >= 0 {
			end = start + i + 1
		}
		line := body[start:end]
		line = line[len(mdQuote.FindString(line)):]
		text := strings.TrimLeft(line, " \t")
		indent := len(line) - len(text) + 3*strings.Count(line[:len(line)-len(text)], "\t")
		text = strings.TrimRight(text, " \t\r\n")
		switch {
		case fence != "":
			code = append(code, [2]int{start, end})
			if strings.HasPrefix(text, fence) && strings.Trim(text, fence[:1]) == "" {
				fence, blank = "", true
			}
		case text == "":
			flush()
			blank = true
		case blank && indent >= list+4:
			code = append(code, [2]int{start, end}) // still after an empty line
		default:
			if indent < list && blank {
				list = indent
			}
			for {
				if m := mdListItem.FindString(text); m != "" {
					indent += len(m)
					list, text = indent, text[len(m):]
				} else if m := mdQuote.FindString(text); m != "" { // from where the next lines are measured
					indent, list, text = 0, 0, text[len(m):]
				} else {
					break
				}
			}
			if f := mdFence.FindString(text); f != "" {
				flush()
				fence = f[:len(f)-len(strings.TrimLeft(f, f[:1]))]
				code = append(code, [2]int{start, end})
				break
			}
			for ; len(marks) > 0 && marks[0][0] < end; marks = marks[1:] {
				paragraph = append(paragraph, marks[0])
			}
			blank = false
		}
		start = end
	}
	flush()
	slices.SortFunc(code, func(a, b [2]int) int { return a[0] - b[0] })
	return code
}

// codeSpans matches the backticks and tags of a paragraph.
func codeSpans(body string, marks [][]int) (code [][2]int) {
	closing := func(m []int) string { // what ends it
		s := strings.ToLower(body[m[0]:m[1]])
		if strings.HasPrefix(s, "<") && !strings.HasPrefix(s, "</") {
			return "</" + s[1:] + ">"
		}
		return s
	}
	next := make([]int, len(marks)) // the mark that ends each, or 0
	seen := map[string]int{}
	for i := len(marks) - 1; i >= 0; i-- {
		next[i] = seen[closing(marks[i])]
		seen[strings.ToLower(body[marks[i][0]:marks[i][1]])] = i
	}
	for i := 0; i < len(marks); i++ {
		if j := next[i]; j > 0 && !strings.HasPrefix(body[marks[i][0]:], "</") {
			code = append(code, [2]int{marks[i][0], marks[j][1]})
			i = j
		}
	}
	return code
}
