package usecase

import (
	"html"
	"io"
	"regexp"
	"sort"
	"strings"

	"github.com/yuin/goldmark"
	"github.com/yuin/goldmark/ast"
	"github.com/yuin/goldmark/extension"
	"github.com/yuin/goldmark/parser"
	"github.com/yuin/goldmark/text"
	xhtml "golang.org/x/net/html"
)

// Markdown bodies.
//
// The editor turns Markdown into a document with marked (GFM) plus its own
// tokenizers (math $...$ and $$...$$, ~sub~, ^sup^, ==highlight==,
// ++underline++, tooltips, :::containers); raw HTML in it is parsed as
// HTML, link and image addresses become attributes. The check does not try
// to be that parser. It uses a CommonMark parser (goldmark with GFM) only
// to find code, and everything that is not code is checked as if it could
// be HTML or a link:
//
//   - every "<" outside code starts a tag that is checked on its own (so
//     nothing before it, such as an unclosed quote, can hide it);
//   - link, image, autolink and reference addresses are taken from the
//     parse and, again, from anything outside code that looks like one;
//   - code is skipped only when nothing around it could make the editor
//     read it differently (mdTrust.check); otherwise it is checked like
//     the rest, and a finding in it says why.
//
// testdata/mcp_markdown_render.json.gz holds Markdown samples with what the
// editor makes of them (web/admin/tests/mcp-markdown); the test requires
// that every sample the editor renders with something not allowed is
// refused.

var mcpMarkdownParser = goldmark.New(goldmark.WithExtensions(extension.GFM)).Parser()

var mdNewlines = strings.NewReplacer("\r\n", "\n", "\r", "\n")

// mdCode is a code span or block as the CommonMark parser sees it.
type mdCode struct {
	// open: offset of the opening backticks or of the opening fence line
	// (the first content line of an indented block)
	open int
	// from, to: the content
	from, to int
	block    bool
	node     ast.Node
	// why: the reason the code is not trusted ("" when it is)
	why string
}

// mdComplexityBudget bounds the work of the CommonMark parser, which takes
// time quadratic in the delimiters (emphasis, brackets, backticks) of a
// paragraph and in the nesting of quotes and lists on a line: the sum of
// their squares, counted per run of lines between blank lines (a paragraph
// never spans a blank line) and per line, must stay below it. 1e9 is
// about half a second of parsing; ordinary documents stay far below.
const mdComplexityBudget = 1e9

// mdTooComplex: whether parsing src could take too long.
func mdTooComplex(src string) bool {
	var total, delims, brackets, ticks float64
	flush := func() {
		total += delims*delims + brackets*brackets + ticks*ticks
		delims, brackets, ticks = 0, 0, 0
	}
	for _, line := range strings.Split(src, "\n") {
		if strings.TrimSpace(line) == "" {
			flush()
			continue
		}
		nest := 0.0
		for i := 0; i < len(line) && strings.IndexByte(" \t>*+-.)0123456789", line[i]) >= 0; i++ {
			if strings.IndexByte(">*+-.)", line[i]) >= 0 {
				nest++
			}
		}
		total += nest * nest
		for i := 0; i < len(line); i++ {
			switch line[i] {
			case '*', '_', '~':
				delims++
			case '[', ']', '(', ')':
				brackets++
			case '`':
				ticks++
			}
		}
	}
	flush()
	return total > mdComplexityBudget
}

// mdTagScanBudget bounds the work of checking every "<" on its own.
const mdTagScanBudget = 16 << 20

// mdLongTag: a tag that does not end within this many bytes is refused
// (the editor would read everything up to its end as one tag).
const mdLongTag = 64 << 10

func scanMCPMarkdown(body string) []MCPContentFinding {
	src := mdNewlines.Replace(body)
	if mdTooComplex(src) {
		return []MCPContentFinding{{Line: 1, always: true, key: "md:complex",
			What: "正文里 * _ ~ [ ] ( ` 等符号或引用、列表嵌套过多，无法检查；请拆成多篇，或把大段代码放进前后空行隔开的 ``` 代码块"}}
	}
	source := []byte(src)
	lines := newLineIndex(src)
	pc := parser.NewContext()
	doc := mcpMarkdownParser.Parse(text.NewReader(source), parser.WithContext(pc))

	var out []MCPContentFinding
	addURL := func(raw string, offset func() int) {
		if why := mdBadDest(raw); why != "" {
			out = append(out, MCPContentFinding{Line: lines.line(offset()), What: "链接地址" + why, key: "md:" + raw})
		}
	}
	var codes []*mdCode
	_ = ast.Walk(doc, func(n ast.Node, entering bool) (ast.WalkStatus, error) {
		if !entering {
			return ast.WalkContinue, nil
		}
		at := func() int { return mdNodeOffset(n) }
		switch v := n.(type) {
		case *ast.CodeSpan:
			first, ok1 := v.FirstChild().(*ast.Text)
			last, ok2 := v.LastChild().(*ast.Text)
			if ok1 && ok2 {
				// the opening backticks, before the content and at most
				// one space
				open := first.Segment.Start
				if open > 0 && source[open-1] != '`' {
					open--
				}
				for open > 0 && source[open-1] == '`' {
					open--
				}
				codes = append(codes, &mdCode{open: open, from: first.Segment.Start, to: last.Segment.Stop, node: n})
			}
			return ast.WalkSkipChildren, nil
		case *ast.FencedCodeBlock, *ast.CodeBlock:
			if l := n.Lines(); l.Len() > 0 {
				c := &mdCode{from: l.At(0).Start, to: l.At(l.Len() - 1).Stop, block: true, node: n}
				c.open = lineStart(source, c.from)
				if _, fenced := n.(*ast.FencedCodeBlock); fenced {
					c.open = lineStart(source, max(c.open-1, 0))
				}
				codes = append(codes, c)
			}
			return ast.WalkSkipChildren, nil
		case *ast.Link:
			addURL(string(v.Destination), at)
		case *ast.Image:
			addURL(string(v.Destination), at)
		case *ast.AutoLink:
			addURL(string(v.URL(source)), at)
		}
		return ast.WalkContinue, nil
	})
	for _, r := range pc.References() {
		dest := string(r.Destination())
		addURL(dest, func() int {
			if at := strings.Index(src, dest); at >= 0 {
				return at
			}
			return max(strings.Index(src, string(r.Label())), 0)
		})
	}

	// trusted code is blanked; everything else is checked
	t := newMDTrust(src, lines)
	for _, c := range codes {
		c.why = t.check(c)
		if c.why == "" {
			blankBytes(t.masked, c.from, c.to)
		}
	}
	reason := func(offset int) string {
		// codes are in document order and do not overlap
		i := sort.Search(len(codes), func(i int) bool { return codes[i].to > offset })
		if i < len(codes) && codes[i].from <= offset && codes[i].why != "" {
			return "（在代码里，但" + codes[i].why + "，编辑器可能不会把它当代码显示；请改用前后空行隔开的 ``` 代码块）"
		}
		return ""
	}
	out = append(out, mdScanText(src, string(t.masked), lines, reason)...)
	return dedupeFindings(out)
}

// mdScanText checks everything in src that masked has not blanked: each
// "<" as a tag or an autolink, and whatever looks like a link address.
func mdScanText(src, masked string, lines lineIndex, reason func(int) string) []MCPContentFinding {
	var out []MCPContentFinding
	budget := mdTagScanBudget
	for i := 0; i < len(masked); i++ {
		if masked[i] != '<' {
			continue
		}
		if m := mdAutolink.FindStringSubmatchIndex(src[i:]); m != nil {
			if why := mdBadDest(src[i+m[2] : i+m[3]]); why != "" {
				out = append(out, MCPContentFinding{Line: lines.line(i), What: "链接地址" + why + reason(i), key: "md:" + src[i:i+m[1]]})
			}
			continue
		}
		fs, used := mdScanTag(src[i:], lines.line(i), reason(i))
		out = append(out, fs...)
		budget -= used
		if budget < 0 {
			out = append(out, MCPContentFinding{Line: lines.line(i), What: "标签太多或太长，无法检查", key: "md:budget", always: true})
			return out
		}
	}
	for _, re := range []*regexp.Regexp{mdInlineDest, mdRefDest} {
		for _, m := range re.FindAllStringSubmatchIndex(masked, -1) {
			dest := strings.TrimSuffix(strings.TrimPrefix(masked[m[2]:m[3]], "<"), ">")
			if why := mdBadDest(dest); why != "" {
				out = append(out, MCPContentFinding{Line: lines.line(m[0]), What: "链接地址" + why + reason(m[2]), key: "md:" + dest})
			}
		}
	}
	return out
}

// mdScanTag checks the tag at the start of s ("<..."), read the way a
// browser reads it, and returns its findings and how many bytes it read.
func mdScanTag(s string, line int, suffix string) ([]MCPContentFinding, int) {
	limited := s
	if len(limited) > mdLongTag {
		limited = limited[:mdLongTag]
	}
	z := xhtml.NewTokenizer(strings.NewReader(limited))
	tt := z.Next()
	raw := string(z.Raw())
	used := len(raw)
	if tt == xhtml.ErrorToken {
		if z.Err() == io.EOF && len(s) > mdLongTag && len(raw) >= mdLongTag-1 {
			return []MCPContentFinding{{Line: line, What: "标签没有结束（超过 64KB）" + suffix, key: "tag:" + s[:64]}}, used
		}
		return nil, used
	}
	if tt != xhtml.StartTagToken && tt != xhtml.SelfClosingTagToken {
		return nil, used
	}
	fs := checkTag(z, raw, line)
	if len(fs) > 0 && fs[len(fs)-1].rawText {
		// the content of a raw-text element is part of what is compared
		// with the old body
		if z.Next() == xhtml.TextToken {
			text := string(z.Raw())
			used += len(text)
			fs[len(fs)-1].key += text
		}
	}
	for i := range fs {
		fs[i].What += suffix
	}
	return fs, used
}

var (
	// "](dest" of an inline link or image (the destination may follow on
	// the next line, or be enclosed in <>)
	mdInlineDest = regexp.MustCompile(`\]\(\s*(<[^>\n]*>|[^\s)]+)`)
	// "]: dest" of a reference definition (the destination may be on the
	// next line)
	mdRefDest = regexp.MustCompile(`\]:\s*(<[^>\n]*>|\S+)`)
	// an autolink: a scheme of 2 to 32 characters, or an email
	mdAutolink     = regexp.MustCompile(`^<([A-Za-z][A-Za-z0-9+.\-]{1,31}:[^\s<>]*|[A-Za-z0-9.!#$%&'*+/=?^_` + "`" + `{|}~-]+@[A-Za-z0-9](?:[A-Za-z0-9-]{0,61}[A-Za-z0-9])?(?:\.[A-Za-z0-9](?:[A-Za-z0-9-]{0,61}[A-Za-z0-9])?)*)>`)
	mdBackslashEsc = regexp.MustCompile(`\\([!-/:-@\[-` + "`" + `{-~])`)
)

// mdBadDest explains why a link address may not be used, as written or
// as the Markdown parser reads it (entities decoded, backslash escapes
// removed).
func mdBadDest(dest string) string {
	if why := badURL(dest); why != "" {
		return why
	}
	return badURL(mdBackslashEsc.ReplaceAllString(html.UnescapeString(dest), "$1"))
}

// mdStraddle: [open, close] of the inline constructs (of marked and of the
// editor's own tokenizers) that, opened before a code span and closed
// inside it, would take its opening backticks; "<" (a tag, read
// differently by marked and CommonMark) is enough on its own.
var mdStraddle = [][2]string{
	{"~", "~"}, {"^", "^"}, {"==", "=="}, {"++", "++"}, {"$", "$"},
	{"*", "*"}, {"_", "_"}, {"[", "]"}, {"<", ""},
}

// mdTrust decides, code by code in document order, whether the editor
// shows the code as code.
type mdTrust struct {
	src   string
	lines lineIndex
	// masked: src with the code trusted so far blanked
	masked []byte
	// container: offset of the first line starting with ":::" (the
	// editor's containers do not keep code inside them as code)
	container int
	// closers[i]: offsets of mdStraddle[i][1] in src; dollars: of "$"
	closers [][]int
	dollars []int
	// the paragraph (up to a blank line) of the last inline code: where
	// it ends, how far its text before the code has been read, the
	// openers seen there, and whether a code span in it was not trusted
	paraEnd, read int
	openers       map[string]bool
	broken        bool
}

func newMDTrust(src string, lines lineIndex) *mdTrust {
	t := &mdTrust{src: src, lines: lines, masked: []byte(src), container: len(src), paraEnd: -1}
	for at := 0; at < len(src); {
		end := strings.IndexByte(src[at:], '\n')
		if end < 0 {
			end = len(src)
		} else {
			end += at
		}
		if strings.HasPrefix(strings.TrimLeft(src[at:end], " \t>"), ":::") {
			t.container = at
			break
		}
		at = end + 1
	}
	t.closers = make([][]int, len(mdStraddle))
	for i, d := range mdStraddle {
		t.closers[i] = mdIndexAll(src, d[1])
	}
	t.dollars = mdIndexAll(src, "$")
	return t
}

func mdIndexAll(s, sub string) []int {
	if sub == "" {
		return nil
	}
	var out []int
	for at := 0; ; {
		i := strings.Index(s[at:], sub)
		if i < 0 {
			return out
		}
		out = append(out, at+i)
		at += i + 1
	}
}

// within: whether one of offsets is in [from, to).
func within(offsets []int, from, to int) bool {
	i := sort.SearchInts(offsets, from)
	return i < len(offsets) && offsets[i] < to
}

// check explains why the editor might not show c as code ("" when it
// would). Code it might not show as code is checked like any other text,
// so harmless content costs nothing there.
func (t *mdTrust) check(c *mdCode) string {
	src := t.src
	if !c.block {
		why := t.span(c)
		if why != "" {
			// the backticks of later code in the paragraph may pair
			// differently now
			t.broken = true
		}
		return why
	}
	if why := t.around(c); why != "" {
		return why
	}
	if _, ok := c.node.(*ast.FencedCodeBlock); ok {
		opener := strings.TrimLeft(src[c.open:c.open+strings.IndexByte(src[c.open:], '\n')], " \t>")
		n := 0
		for n < len(opener) && opener[n] == opener[0] {
			n++
		}
		fence := opener[:n]
		for _, l := range strings.Split(src[c.from:c.to], "\n") {
			if strings.HasPrefix(strings.TrimLeft(l, " \t>"), fence) {
				return "代码块里有像结束标记的行"
			}
		}
		// the content lines end with their line breaks: the closing fence
		// is the next line
		next := src[c.to:]
		if i := strings.IndexByte(next, '\n'); i >= 0 {
			next = next[:i]
		}
		closer := strings.TrimRight(strings.TrimLeft(next, " \t>"), " \t")
		if !strings.HasPrefix(closer, fence) || strings.Trim(closer, fence[:1]) != "" {
			return "代码块没有结束标记"
		}
		return ""
	}
	if c.node.Parent() == nil || c.node.Parent().Kind() != ast.KindDocument {
		return "缩进代码块在列表或引用里"
	}
	return ""
}

// around: what before c could take its start, for spans and blocks.
func (t *mdTrust) around(c *mdCode) string {
	if t.container < c.to {
		return "前面有 ::: 开头的行"
	}
	// $$...$$ (no $ inside) opened before the code and closed inside it
	// (closed after it, the code is all formula text)
	i := sort.SearchInts(t.dollars, c.open)
	if i > 0 && i < len(t.dollars) {
		before, after := t.dollars[i-1], t.dollars[i]
		if before > 0 && t.src[before-1] == '$' && after < c.to && strings.HasPrefix(t.src[after:], "$$") {
			return "前后有 $$ 公式标记"
		}
	}
	return ""
}

// span checks an inline code span; spans come in document order.
func (t *mdTrust) span(c *mdCode) string {
	src := t.src
	if c.open >= t.paraEnd {
		// a new paragraph: from the blank line before to the blank line
		// after
		t.paraEnd = paragraphEnd(src, c.open)
		t.read = paragraphStart(src, t.lines, c.open)
		t.openers = map[string]bool{}
		t.broken = false
	}
	// the text before the code, with the code trusted so far blanked
	prefix := string(t.masked[t.read:c.open])
	t.read = c.open
	for _, d := range mdStraddle {
		if strings.Contains(prefix, d[0]) {
			t.openers[d[0]] = true
		}
	}
	if t.broken {
		return "同一段前面的行内代码可能不按代码显示"
	}
	if why := t.around(c); why != "" {
		return why
	}
	if strings.Contains(src[c.from:c.to], "|") {
		return "行内代码里有 |"
	}
	// marked writes the description of an image (alt) without escaping
	// code in it
	for p := c.node.Parent(); p != nil; p = p.Parent() {
		if p.Kind() == ast.KindImage {
			return "在图片说明里"
		}
	}
	// closed inside the span, the construct leaves the rest of it outside
	// code; closed after it, the span is inside the construct, still code
	end := c.to
	if end < len(src) && src[end] == ' ' {
		end++
	}
	for end < len(src) && src[end] == '`' {
		end++
	}
	for i, d := range mdStraddle {
		if t.openers[d[0]] && (d[1] == "" || within(t.closers[i], c.open, end)) {
			return "同一段前面的 " + d[0] + " 可能在这段代码里结束"
		}
	}
	return ""
}

// mdNodeOffset is where an inline node starts, as far as its text tells.
func mdNodeOffset(n ast.Node) int {
	for c := n; c != nil; c = c.FirstChild() {
		if t, ok := c.(*ast.Text); ok {
			return t.Segment.Start
		}
	}
	for p := n.Parent(); p != nil; p = p.Parent() {
		if p.Type() == ast.TypeBlock && p.Lines().Len() > 0 {
			return p.Lines().At(0).Start
		}
	}
	return 0
}

func lineStart(source []byte, offset int) int {
	for offset > 0 && source[offset-1] != '\n' {
		offset--
	}
	return offset
}

// paragraphStart: the start of the line after the last blank line before
// offset.
func paragraphStart(src string, lines lineIndex, offset int) int {
	// lines[k] is the line break ending line k+1
	k := sort.SearchInts(lines, offset) - 1
	for ; k >= 0; k-- {
		prev := 0
		if k > 0 {
			prev = lines[k-1] + 1
		}
		if strings.TrimSpace(src[prev:lines[k]]) == "" {
			return lines[k] + 1
		}
	}
	return 0
}

// paragraphEnd: the end of the line before the next blank line after
// offset.
func paragraphEnd(src string, offset int) int {
	for {
		i := strings.IndexByte(src[offset:], '\n')
		if i < 0 {
			return len(src)
		}
		next := offset + i + 1
		j := strings.IndexByte(src[next:], '\n')
		line := src[next:]
		if j >= 0 {
			line = src[next : next+j]
		}
		if strings.TrimSpace(line) == "" {
			return offset + i
		}
		offset = next
	}
}

func blankBytes(b []byte, from, to int) {
	for i := from; i < to; i++ {
		if b[i] != '\n' {
			b[i] = ' '
		}
	}
}

// dedupeFindings drops a finding with the same line and text as an
// earlier one (the parse and the text checks can find the same address).
func dedupeFindings(in []MCPContentFinding) []MCPContentFinding {
	seen := map[string]bool{}
	out := in[:0]
	for _, f := range in {
		k := f.String()
		if seen[k] {
			continue
		}
		seen[k] = true
		out = append(out, f)
	}
	return out
}
