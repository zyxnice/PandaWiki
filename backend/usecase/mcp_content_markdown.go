package usecase

import (
	"encoding/json"
	"html"
	"io"
	"regexp"
	"sort"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/yuin/goldmark"
	"github.com/yuin/goldmark/ast"
	"github.com/yuin/goldmark/extension"
	"github.com/yuin/goldmark/text"
	xhtml "golang.org/x/net/html"
)

// Markdown bodies.
//
// The editor turns Markdown into a document with marked (GFM) plus its own
// tokenizers (math, sub/sup, highlight, underline, tooltips, emoji, lists,
// ::: containers); raw HTML in it is parsed as HTML, link and image
// addresses become attributes, ```mermaid code becomes a flowchart. Two
// parsers never agree on everything, so what is code is decided in three
// tiers:
//
//  1. a fenced code block written the plainest way (mdTrustedFences: at
//     the start of a line, closed, at the top level for the CommonMark
//     parser too, nothing before it that marked could still be reading:
//     an HTML block, a ::: container, a $$ formula, a reference title) is
//     not checked;
//  2. other code as the CommonMark parser (goldmark) sees it (inline code,
//     indented code, fences in lists or quotes) is checked for what is
//     harmful wherever it ends up (harmfulTag, harmfulURL), so naming
//     <script> or onclick in an example is fine;
//  3. everything else is checked in full: each "<" as a tag on its own (so
//     nothing before it, such as an unclosed quote, can hide it), every
//     link, image and reference address.
//
// Flowcharts (```mermaid, in any tier) are checked by mermaidProblems.
// This is an early refusal of what is known to be harmful: what the page
// runs is decided by the display layer, which does not trust bodies.
//
// testdata/mcp_markdown_render.json.gz holds Markdown samples with what the
// editor makes of them (web/admin/tests/mcp-markdown); the test requires
// that every sample the editor renders with something harmful is refused.

// mcpMarkdownParser: CommonMark with the GFM extensions except tables. A
// table row gets as many cells as the header row has, so a few kilobytes
// make millions of nodes; without tables a code span in a table may look
// longer than it is, which only moves it to the code checks.
var mcpMarkdownParser = goldmark.New(goldmark.WithExtensions(extension.Strikethrough, extension.Linkify, extension.TaskList)).Parser()

var mdNewlines = strings.NewReplacer("\r\n", "\n", "\r", "\n")

// mdComplexityBudget bounds the work of the CommonMark parser, which takes
// time quadratic in the delimiters (emphasis, brackets, backticks) of a
// paragraph and in the nesting of quotes and lists on a line: the sum of
// their squares, counted per run of lines between blank lines (a paragraph
// never spans a blank line) and per line, must stay below it. 1e9 is
// about half a second of parsing; ordinary documents stay far below.
const mdComplexityBudget = 1e9

// mdMaxWeight bounds the memory the parse of a body takes, in units of
// about 200 bytes: a line weighs 2, plus 5 for each block it may start
// (paragraph, heading, list item, quote...: one, and one more for each
// quote or list marker it starts with) unless it continues a paragraph,
// plus 1 for each emphasis, bracket or backtick (each may become a node),
// plus 1 for each list or quote level open around it (the parser goes
// through them on every line, blank or not). An ordinary document of 1 MB
// weighs well below; one with a block every few dozen bytes, or nested
// dozens of levels deep, may not (it would take about 100 MB).
const mdMaxWeight = 350000

// mdTooComplex: whether parsing src could take too long (slow) or too
// much memory (big).
func mdTooComplex(src string) (slow, big bool) {
	var total, delims, brackets, ticks float64
	flush := func() {
		total += delims*delims + brackets*brackets + ticks*ticks
		delims, brackets, ticks = 0, 0, 0
	}
	// levels: lists and quotes open, as the last line with a marker left
	// them (its indentation in steps of 2, plus its markers); an
	// unindented line after a blank line closes them. fence: a fenced code
	// block opened at the start of a line; its lines open nothing until a
	// blank line in it (before that, if it is not a code block after all,
	// it is in an HTML block, which opens nothing either).
	weight, levels, blankBefore := 0, 0, true
	fence, inCode := "", false
	for rest := src; rest != ""; {
		var line string
		line, rest, _ = strings.Cut(rest, "\n")
		weight += levels
		if fence != "" {
			t := strings.TrimRight(line, " \t")
			if l := strings.TrimLeft(t, " "); len(t)-len(l) <= 3 && len(l) >= len(fence) && strings.Trim(l, fence[:1]) == "" {
				fence = ""
			}
		} else if fence = mdFenceOpen(line); fence != "" {
			inCode = true
		}
		if strings.TrimSpace(line) == "" {
			inCode = false
			flush()
			blankBefore = true
			continue
		}
		nest, indent := 0.0, 0
		for i := 0; i < len(line) && strings.IndexByte(" \t>*+-.)0123456789", line[i]) >= 0; i++ {
			switch {
			case strings.IndexByte(">*+-.)", line[i]) >= 0:
				nest++
			case nest == 0 && line[i] == '\t':
				indent += 4
			case nest == 0 && line[i] == ' ':
				indent++
			}
		}
		total += nest * nest
		switch {
		case nest > 0 && (fence == "" || !inCode):
			levels = indent/2 + int(nest)
		case indent == 0 && blankBefore:
			levels = 0
		}
		if t := strings.TrimLeft(line, " \t"); blankBefore || strings.IndexByte("#>-*+<`~_=0123456789", t[0]) >= 0 {
			weight += 5 * (1 + int(nest))
		}
		weight += 2
		blankBefore = false
		for i := 0; i < len(line); i++ {
			switch line[i] {
			case '*', '_', '~':
				delims++
				weight++
			case '[', ']', '(', ')':
				brackets++
				weight++
			case '`':
				ticks++
				weight++
			}
		}
	}
	flush()
	return total > mdComplexityBudget, weight > mdMaxWeight
}

// mdTagScanBudget bounds the work of checking every "<" on its own.
const mdTagScanBudget = 16 << 20

// mdMaxTags: a Markdown body with more "<" than this is refused before it
// is parsed (each becomes a node and is checked on its own).
const mdMaxTags = 50000

// mdLongTag: a tag that does not end within this many bytes is refused
// (the editor would read everything up to its end as one tag).
const mdLongTag = 64 << 10

// mdRegion: [from, to) of src.
type mdRegion struct{ from, to int }

func scanMCPMarkdown(body string) []MCPContentFinding {
	src := mdNewlines.Replace(body)
	slow, big := mdTooComplex(src)
	if slow {
		return []MCPContentFinding{{Line: 1, always: true, key: "md:complex",
			What: "正文里 * _ ~ [ ] ( ` 等符号或引用、列表嵌套过多，无法检查；请拆成多篇，或把大段代码放进顶格的 ``` 代码块"}}
	}
	if big {
		return []MCPContentFinding{{Line: 1, always: true, key: "md:blocks",
			What: "正文的段落、列表项、行或 * _ [ ] ` 等符号太多，无法检查；请拆成多篇"}}
	}
	if n := strings.Count(src, "<"); n > mdMaxTags {
		return []MCPContentFinding{{Line: 1, always: true, key: "md:tags",
			What: "正文里的 < 太多（超过 50000 个），无法检查；请拆成多篇"}}
	}
	source := []byte(src)
	lines := newLineIndex(src)
	starts := mdLineStarts(src)
	doc := mcpMarkdownParser.Parse(text.NewReader(source))

	var out []MCPContentFinding
	var code []mdRegion
	fences := map[int]int{} // top-level fenced code: content start -> end
	_ = ast.Walk(doc, func(n ast.Node, entering bool) (ast.WalkStatus, error) {
		if !entering {
			return ast.WalkContinue, nil
		}
		var dest string
		switch v := n.(type) {
		case *ast.CodeSpan:
			first, ok1 := v.FirstChild().(*ast.Text)
			last, ok2 := v.LastChild().(*ast.Text)
			if ok1 && ok2 {
				code = append(code, mdRegion{first.Segment.Start, last.Segment.Stop})
			}
			return ast.WalkSkipChildren, nil
		case *ast.FencedCodeBlock, *ast.CodeBlock:
			if l := n.Lines(); l.Len() > 0 {
				r := mdRegion{l.At(0).Start, l.At(l.Len() - 1).Stop}
				code = append(code, r)
				if _, fenced := n.(*ast.FencedCodeBlock); fenced && n.Parent().Kind() == ast.KindDocument {
					fences[r.from] = r.to
				}
			}
			return ast.WalkSkipChildren, nil
		case *ast.Link:
			dest = string(v.Destination)
		case *ast.Image:
			dest = string(v.Destination)
		case *ast.AutoLink:
			dest = string(v.URL(source))
		default:
			return ast.WalkContinue, nil
		}
		if why := mdBadDest(dest); why != "" {
			out = append(out, MCPContentFinding{Line: lines.line(mdNodeOffset(n)), What: "链接地址" + why, key: "md:" + dest})
		}
		return ast.WalkContinue, nil
	})

	masked := []byte(src)
	for _, r := range mdTrustedFences(src, starts, fences) {
		for i := r.from; i < r.to; i++ {
			if masked[i] != '\n' {
				masked[i] = ' '
			}
		}
	}
	// code regions are in document order and do not overlap
	inCode := func(offset int) bool {
		i := sort.Search(len(code), func(i int) bool { return code[i].to > offset })
		return i < len(code) && code[i].from <= offset
	}
	out = append(out, mdScanText(src, string(masked), lines, inCode)...)
	out = append(out, mdScanMermaid(src, starts, lines)...)
	if len(out) > mcpMaxFindings {
		return []MCPContentFinding{mcpTooMany}
	}
	return dedupeFindings(out)
}

// mdCodeHint ends a finding in code the editor might not show as code.
const mdCodeHint = "（在代码里，但编辑器可能不把它当代码显示；示例代码请放进顶格、前面空一行并且有结束标记的 ``` 代码块）"

// mdScanText checks everything in src that masked has not blanked: each
// "<" as a tag or an autolink, and whatever looks like a link address.
// Code (inCode), a "<" escaped with a backslash and one that no parser
// reads as a tag (such as "<b$" in a formula) are checked for what is
// harmful only (tier 2, findings marked soft).
func mdScanText(src, masked string, lines lineIndex, inCode func(int) bool) []MCPContentFinding {
	var out []MCPContentFinding
	hint := func(at int) string {
		if inCode(at) {
			return mdCodeHint
		}
		return ""
	}
	// dest: a link address at offset at
	dest := func(at int, dest, key string) {
		f := MCPContentFinding{Line: lines.line(at), key: "md:" + key, soft: inCode(at)}
		why := ""
		if f.soft {
			if why = harmfulURL(dest); why == "" {
				why = harmfulURL(mdBackslashEsc.ReplaceAllString(html.UnescapeString(dest), "$1"))
			}
		} else {
			why = mdBadDest(dest)
		}
		if why != "" {
			f.What = "链接地址" + why + hint(at)
			out = append(out, f)
		}
	}
	budget := mdTagScanBudget
	for i := 0; i < len(masked); i++ {
		if masked[i] != '<' {
			continue
		}
		if m := mdAutolink.FindStringSubmatchIndex(src[i:]); m != nil {
			dest(i, src[i+m[2]:i+m[3]], src[i:i+m[1]])
			continue
		}
		if i+1 >= len(src) || !isASCIILetter(src[i+1]) {
			// end tags, comments, declarations and text: nothing to check
			continue
		}
		soft := inCode(i) || mdEscaped(src, i) || !mdTagLike(src[i:])
		fs, used := mdScanTag(src[i:], lines.line(i), soft, hint(i))
		out = append(out, fs...)
		budget -= used
		if budget < 0 {
			out = append(out, MCPContentFinding{Line: lines.line(i), What: "标签太多或太长，无法检查", key: "md:budget", always: true})
			return out
		}
		if len(out) > mcpMaxFindings {
			return out
		}
	}
	// matches may overlap ("](\n[x](javascript:…"): the next search starts
	// right after the previous "](" or "]:", not after its address
	for _, re := range []*regexp.Regexp{mdInlineDest, mdRefDest} {
		for at := 0; at < len(masked); {
			m := re.FindStringSubmatchIndex(masked[at:])
			if m == nil {
				break
			}
			for k := range m {
				m[k] += at
			}
			d := strings.TrimSuffix(strings.TrimPrefix(masked[m[2]:m[3]], "<"), ">")
			dest(m[2], d, d)
			if budget -= m[1] - at; budget < 0 {
				return append(out, MCPContentFinding{Line: lines.line(m[0]), What: "链接太多或太长，无法检查", key: "md:budget", always: true})
			}
			at = m[0] + 2
		}
	}
	return out
}

func isASCIILetter(c byte) bool { return c|0x20 >= 'a' && c|0x20 <= 'z' }

// mdEscaped: whether src[i] follows an odd number of backslashes.
func mdEscaped(src string, i int) bool {
	n := 0
	for i-n > 0 && src[i-n-1] == '\\' {
		n++
	}
	return n%2 == 1
}

// mdTagLike: whether s ("<name...") could be read as a tag by marked or
// CommonMark: a name of letters, digits, "_" and "-", then a space, "/",
// ">" or the end.
func mdTagLike(s string) bool {
	j := 1
	for j < len(s) && (isASCIILetter(s[j]) || s[j] >= '0' && s[j] <= '9' || s[j] == '_' || s[j] == '-') {
		j++
	}
	if j == len(s) {
		return true
	}
	r, _ := utf8.DecodeRuneInString(s[j:])
	return r == '>' || r == '/' || r == '\uFEFF' || unicode.IsSpace(r)
}

// mdScanTag checks the tag at the start of s ("<..."), read the way a
// browser reads it, and returns its findings and how many bytes it read.
func mdScanTag(s string, line int, soft bool, suffix string) ([]MCPContentFinding, int) {
	// a tag without attributes ("<b>"), allowed or in code: nothing to
	// check, and no tokenizer (each one allocates a buffer) to start
	if end := strings.IndexByte(s, '>'); end > 1 && end <= 16 {
		name := strings.ToLower(s[1:end])
		if mdPlainTagName(name) && (soft || mcpAllowedTags[name] && !mcpRawTextTags[name] && name != "input") {
			return nil, end + 1
		}
	}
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
			return []MCPContentFinding{{Line: line, What: "标签没有结束（超过 64KB）" + suffix, key: "tag:" + s[:64], soft: soft}}, used
		}
		return nil, used
	}
	if tt != xhtml.StartTagToken && tt != xhtml.SelfClosingTagToken {
		return nil, used
	}
	fs := checkTag(z, raw, line, soft)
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

// mdPlainTagName: whether name is only ASCII letters and digits.
func mdPlainTagName(name string) bool {
	for i := 0; i < len(name); i++ {
		if c := name[i]; (c < 'a' || c > 'z') && (c < '0' || c > '9') {
			return false
		}
	}
	return true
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

// mdTrustedFences returns the content of the fenced code blocks that the
// editor shows as code whatever else is in the document (tier 1). Lines
// are read in order, the way the editor's parser meets them at the top
// level; a block is trusted when, at its opening line:
//
//   - the line starts with ``` or ~~~ (no indentation), and the first
//     later line starting (after spaces) with the same fence is a closing
//     line of fence characters only; the CommonMark parser sees the same
//     block at the top level (fences: content start -> end);
//   - no line since the last blank line (or trusted block) could start a
//     block that marked reads on over a fence: none starts with "<" or
//     "[" (an HTML block or a reference definition the CommonMark parser
//     may not see), also before a blank line right after the name of a tag;
//   - every earlier line that could open or close a fence at the top level
//     (starting with ``` or ~~~ after at most 3 spaces) belongs to a
//     trusted block (a ``` or ~~~ in a list or quote does not matter: a
//     line starting with ``` ends lists and quotes in both parsers);
//   - no fence stands behind a formula or container on its line
//     (mdFenceInLine), no HTML block that runs over blank lines is open (as
//     marked reads them, mdHTMLBlockEnd), no ::: container is open, no $$ formula
//     opened before it ends inside it, and no reference definition before
//     it may run over its line (mdRefDefOpen).
func mdTrustedFences(src string, starts []int, fences map[int]int) []mdRegion {
	var trusted []mdRegion
	var (
		stray      bool   // a fence line outside trusted blocks, or a block marked may read differently
		depth      int    // ::: containers open
		htmlEnd    string // end of an open HTML block
		lastDollar = -1   // the last "$" read
		risky      bool   // a line since the last blank line starts with "<" or "["
		name       bool   // the line before is only the name of a tag, whose block goes on over a blank line
	)
	line := func(k int) string { return mdLine(src, starts, k) }
	for k := 0; k < len(starts); k++ {
		l := line(k)
		if !stray && depth == 0 && htmlEnd == "" && !risky {
			if fence := mdFenceOpen(l); fence != "" {
				if end, ok := mdFenceEnd(src, starts, line, k, fence); ok &&
					!mdMathInto(src, lastDollar, starts[k], starts[end]) {
					from := starts[k] + len(l) + 1
					closer := starts[end]
					if from == closer || fences[from] == closer {
						trusted = append(trusted, mdRegion{from, closer})
						k = end
						continue
					}
				}
			}
		}
		// any other line: read for what could swallow a later block
		if strings.Trim(l, " \t") == "" && htmlEnd == "" {
			risky, name = name, false
			continue
		}
		name = mdTagName.MatchString(l)
		if t := strings.TrimLeft(l, " "); len(l)-len(t) <= 3 {
			if strings.HasPrefix(t, "```") || strings.HasPrefix(t, "~~~") {
				stray = true
			}
			if strings.HasPrefix(t, "<") || strings.HasPrefix(t, "[") {
				risky = true
			}
		}
		if mdRefDefOpen(line, len(starts), k) || mdFenceInLine.MatchString(l) {
			stray = true
		}
		var after bool
		if htmlEnd, after = mdHTMLBlockEnd(l, htmlEnd); after {
			// marked starts a new block after the end of the HTML block
			// on this line, which the CommonMark parser does not
			stray = true
		}
		depth = mdContainerDepth(l, depth)
		if i := strings.LastIndexByte(l, '$'); i >= 0 {
			lastDollar = starts[k] + i
		}
	}
	return trusted
}

var mdTagName = regexp.MustCompile(`^ {0,3}</?[A-Za-z][A-Za-z0-9]*[ \t]*$`)

// mdFenceInLine: a fence right after a $$ formula or a ::: container that
// ends on the same line, where the editor starts a new block
var mdFenceInLine = regexp.MustCompile("(?:\\$\\$|:::)[ \t]*(?:```|~~~)")

// mdLine: line k (without its line break) of src, whose lines start at
// starts.
func mdLine(src string, starts []int, k int) string {
	end := len(src)
	if k+1 < len(starts) {
		end = starts[k+1] - 1
	}
	return strings.TrimSuffix(src[starts[k]:end], "\n")
}

func mdLineStarts(src string) []int {
	starts := make([]int, 1, strings.Count(src, "\n")+1)
	for i := 0; i < len(src); i++ {
		if src[i] == '\n' && i+1 < len(src) {
			starts = append(starts, i+1)
		}
	}
	return starts
}

// mdFenceOpen: the fence ("```", "~~~~"...) if l opens a fenced code block
// at the start of the line, "" otherwise. (With a "$$" on the line the editor
// may read it as text, up to a formula.)
func mdFenceOpen(l string) string {
	if l == "" || (l[0] != '`' && l[0] != '~') {
		return ""
	}
	n := 0
	for n < len(l) && l[n] == l[0] {
		n++
	}
	if n < 3 || (l[0] == '`' && strings.IndexByte(l[n:], '`') >= 0) || strings.Contains(l, "$$") {
		return ""
	}
	return l[:n]
}

// mdFenceEnd finds the line closing the fence opened on line k: the first
// later line starting, after spaces and tabs, with the fence must consist
// of fence characters (at least as many) and spaces only.
func mdFenceEnd(src string, starts []int, line func(int) string, k int, fence string) (int, bool) {
	for j := k + 1; j < len(starts); j++ {
		l := line(j)
		if !strings.HasPrefix(strings.TrimLeft(l, " \t"), fence) {
			continue
		}
		t := strings.TrimRight(l, " ")
		return j, strings.Trim(t, fence[:1]) == "" && len(t) >= len(fence)
	}
	return 0, false
}

// mdMathInto: whether a $$ formula opened at the last "$" read (the
// editor's block formula, $$ then no "$" up to the closing $$) would
// close between the opening line of a block and the end of its closing
// line, taking the block apart.
func mdMathInto(src string, lastDollar, open, closer int) bool {
	if lastDollar < 1 || src[lastDollar-1] != '$' {
		return false
	}
	q := strings.IndexByte(src[open:], '$')
	if q < 0 {
		return false
	}
	q += open
	end := len(src)
	if i := strings.IndexByte(src[closer:], '\n'); i >= 0 {
		end = closer + i
	}
	return q < end && q+1 < len(src) && src[q+1] == '$' && q > lastDollar+1
}

// mdStripContainers removes what could put a line in a list or a quote:
// leading spaces and tabs, ">" and list markers.
func mdStripContainers(l string) string {
	for {
		t := strings.TrimLeft(l, " \t")
		switch {
		case strings.HasPrefix(t, ">"):
			t = t[1:]
		case len(t) > 1 && strings.IndexByte("-*+", t[0]) >= 0 && (t[1] == ' ' || t[1] == '\t'):
			t = t[2:]
		default:
			n := 0
			for n < len(t) && n < 10 && t[n] >= '0' && t[n] <= '9' {
				n++
			}
			if n > 0 && n+1 < len(t) && (t[n] == '.' || t[n] == ')') && (t[n+1] == ' ' || t[n+1] == '\t') {
				t = t[n+2:]
			} else {
				return t
			}
		}
		l = t
	}
}

// mdHTMLBlockEnd follows the HTML blocks that marked reads on over blank
// lines across line l: given what ends the block open before it ("" for
// none), it returns what ends the block open after it, and whether a
// block ended on l before other text (marked reads that text as a new
// block; the CommonMark parser keeps the whole line in the HTML block).
//
// As marked reads them: <script, <pre, <style or <textarea followed by a
// JavaScript space (\s), ">" or the end of the line, up to the end tag of
// the same name; <? up to ?>; <!LETTER up to >; <![CDATA[ up to ]]>; tag
// names in any ASCII case.
func mdHTMLBlockEnd(l, open string) (string, bool) {
	from := 0
	if open == "" {
		t := mdStripContainers(l)
		if !strings.HasPrefix(t, "<") {
			return "", false
		}
		if open, from = mdHTMLBlockOpen(asciiLower(t)); open == "" {
			return "", false
		}
		l = t
	}
	lower := asciiLower(l)
	i := strings.Index(lower[from:], open)
	if i < 0 {
		return open, false
	}
	rest := lower[from+i+len(open):]
	// an end tag takes the rest of its line with it
	return "", !strings.HasPrefix(open, "</") && strings.TrimSpace(rest) != ""
}

// mdHTMLBlockOpen: if t (lower case) starts an HTML block that runs over
// blank lines, what ends it and where to look for that.
func mdHTMLBlockOpen(t string) (string, int) {
	switch {
	case strings.HasPrefix(t, "<?"):
		return "?>", 2
	case strings.HasPrefix(t, "<![cdata["):
		return "]]>", len("<![cdata[")
	case len(t) > 2 && t[1] == '!' && isASCIILetter(t[2]):
		return ">", 2
	}
	for _, name := range []string{"script", "pre", "style", "textarea"} {
		rest, ok := strings.CutPrefix(t[1:], name)
		if !ok {
			continue
		}
		if r, _ := utf8.DecodeRuneInString(rest); rest == "" || r == '>' || jsSpace(r) {
			return "</" + name + ">", 1 + len(name)
		}
	}
	return "", 0
}

// jsSpace: whether r is white space to a JavaScript regular expression (\s).
func jsSpace(r rune) bool { return unicode.IsSpace(r) && r != 0x85 || r == 0xFEFF }

// asciiLower lowers ASCII letters only (as a JavaScript regular expression
// ignoring case does; strings.ToLower also folds other letters to ASCII).
func asciiLower(s string) string {
	b := []byte(s)
	for i, c := range b {
		if c >= 'A' && c <= 'Z' {
			b[i] = c + 'a' - 'A'
		}
	}
	return string(b)
}

// mdRefDefOpen: whether line k may start a reference definition that
// marked reads on past its line (and over blank lines): "[" (after at
// most 3 spaces) with no "]" on the line, or "[label]:", an address (on
// the line or the next) and a title opening with ", ' or ( (there or on
// the next line) whose end is not on the same line.
func mdRefDefOpen(line func(int) string, n, k int) bool {
	l := line(k)
	t := strings.TrimLeft(l, " ")
	if len(l)-len(t) > 3 || !strings.HasPrefix(t, "[") {
		return false
	}
	i := 1
	for ; i < len(t) && t[i] != ']'; i++ {
		switch t[i] {
		case '\\':
			i++
		case '[':
			return false // not a label
		}
	}
	if i >= len(t) {
		return true // the label may go on over the next lines
	}
	s, ok := strings.CutPrefix(t[i+1:], ":")
	if !ok {
		return false
	}
	for j := k + 1; j <= k+2 && j < n; j++ {
		s += "\n" + line(j)
	}
	p := 0
	space := func() { // spaces and tabs, at most one line break
		for p < len(s) && (s[p] == ' ' || s[p] == '\t') {
			p++
		}
		if p < len(s) && s[p] == '\n' {
			p++
			for p < len(s) && (s[p] == ' ' || s[p] == '\t') {
				p++
			}
		}
	}
	space()
	if strings.HasPrefix(s[p:], "<") {
		e := strings.IndexAny(s[p:], ">\n")
		if e < 0 || s[p+e] != '>' {
			return false
		}
		p += e + 1
	} else {
		for p < len(s) {
			r, size := utf8.DecodeRuneInString(s[p:])
			if jsSpace(r) {
				break
			}
			p += size
		}
	}
	space()
	if p >= len(s) || strings.IndexByte(`"'(`, s[p]) < 0 {
		return false
	}
	open := s[p]
	rest, _, _ := strings.Cut(s[p+1:], "\n")
	for j := 0; j < len(rest); j++ {
		switch c := rest[j]; {
		case open == '"' && c == '\\':
			if j+1 < len(rest) && rest[j+1] == '"' {
				j++ // \" does not end it
			}
		case c == open, open == '(' && c == ')':
			return false
		case open == '(' && c == '(':
			return true
		}
	}
	return true
}

// mdContainerDepth follows the editor's ::: containers over line l: a line
// starting with ":::name" opens one, a line ":::" closes the innermost
// (as the editor counts them, a line ":::name ... :::" does neither).
func mdContainerDepth(l string, depth int) int {
	if !strings.HasPrefix(l, ":::") {
		return depth
	}
	rest := l[3:]
	n := 0
	for n < len(rest) && (isASCIILetter(rest[n]) || rest[n] >= '0' && rest[n] <= '9' || rest[n] == '_' || rest[n] == '-') {
		n++
	}
	if after := rest[n:]; after != "" {
		if r, _ := utf8.DecodeRuneInString(after); unicode.IsSpace(r) && strings.HasSuffix(after, ":::") {
			return depth
		}
	}
	if n > 0 {
		return depth + 1
	}
	return max(depth-1, 0)
}

// mdMermaidOpen: a run of three or more backticks or tildes followed on
// the same line by "mermaid", anywhere in the line (a block formula or
// container can end mid-line and the fence start after it).
var mdMermaidOpen = regexp.MustCompile("(`{3,}|~{3,})[^`~\n]*mermaid")

// mdScanMermaid checks every ```mermaid block, wherever it is (a list, a
// quote, inside other code, after other text on its line): the editor
// draws it as a flowchart. A block runs to a closing fence at the start
// of a line, or to the end.
func mdScanMermaid(src string, starts []int, lines lineIndex) []MCPContentFinding {
	var out []MCPContentFinding
	// blocks may overlap (an opener inside another block whose own fence
	// the closer does not end), so each opener is followed on its own,
	// within a bound on the total work
	budget := mdTagScanBudget
	for k := 0; k < len(starts); k++ {
		m := mdMermaidOpen.FindStringSubmatch(strings.ToLower(strings.ReplaceAll(mdLine(src, starts, k), `\`, "")))
		if m == nil {
			continue
		}
		fence := m[1]
		from, to := len(src), len(src)
		if k+1 < len(starts) {
			from = starts[k+1]
		}
		// stripped: the lines without quote and list markers, as a fence in
		// a quote or list item holds them
		var stripped strings.Builder
		j := k + 1
		for ; j < len(starts); j++ {
			raw := mdLine(src, starts, j)
			l := strings.TrimLeft(raw, " ")
			indent := len(raw) - len(l)
			l = strings.TrimRight(l, " ")
			if indent <= 3 && len(l) >= len(fence) && strings.Trim(l, fence[:1]) == "" {
				to = starts[j]
				break
			}
			stripped.WriteString(mdStripContainers(raw) + "\n")
		}
		for _, why := range mermaidProblems(src[from:to] + "\n" + stripped.String()) {
			out = append(out, MCPContentFinding{Line: lines.line(starts[k]), What: "流程图（mermaid）" + why, key: "mermaid:" + why + src[from:to]})
		}
		if budget -= 2*(to-from) + 1; budget < 0 {
			return append(out, MCPContentFinding{Line: lines.line(starts[k]), What: "流程图太多或太长，无法检查", key: "md:mermaid-budget", always: true})
		}
	}
	return out
}

var (
	// click NODE [href] "http(s)://..." ["tooltip"] [_target], and link
	// CLASS "http(s)://..." (class diagrams)
	mermaidLinkOK = regexp.MustCompile(`^(?:click|link)\s+[^\s"]+\s+(?:href\s+)?"https?://[^"]*"(?:\s+"[^"]*")?(?:\s+_(?:blank|self|parent|top))?\s*$`)
	// link ACTOR: label @ http(s)://... (sequence diagrams)
	mermaidActorLinkOK = regexp.MustCompile(`^link\s+[^:]+:[^@]*@\s*https?://\S*\s*$`)
	// links ACTOR: {json} (sequence diagrams)
	mermaidActorLinks = regexp.MustCompile(`^links\s+[^:]+:\s*(\{.*\})\s*$`)
	mermaidData       = regexp.MustCompile(`(?:href|src|data)\s*=\s*["']?\s*(data:[^"'\s>]*)`)
	// mermaid's own entities (#58; #colon;), as it turns them into HTML ones
	mermaidEntity = regexp.MustCompile(`#(\d+|[A-Za-z][A-Za-z0-9]*);`)
)

// mermaidProblems explains what a flowchart (mermaid source) may not
// contain: the editor draws it with mermaid in its loose security mode, so
// click callbacks and links run in the page. Links to http(s) addresses
// are allowed. Entities (mermaid's #58; and HTML's &#58;) are decoded
// first.
func mermaidProblems(code string) []string {
	var out []string
	for range 3 {
		decoded := html.UnescapeString(mermaidEntity.ReplaceAllStringFunc(html.UnescapeString(code), func(m string) string {
			if m[1] >= '0' && m[1] <= '9' {
				return "&#" + m[1:]
			}
			return "&" + m[1:]
		}))
		if decoded == code {
			break
		}
		code = decoded
	}
	norm := normalizeURL(code)
	for _, scheme := range []string{"javascript:", "vbscript:", "livescript:", "data:text/html"} {
		if strings.Contains(norm, scheme) {
			out = append(out, "不能使用 "+scheme+" 地址")
		}
	}
	lower := strings.ToLower(code)
	for _, m := range mermaidData.FindAllStringSubmatch(lower, -1) {
		if why := badURL(m[1]); why != "" {
			out = append(out, "的链接"+why)
			break
		}
	}
	if strings.Contains(norm, "securitylevel") || strings.Contains(norm, "dompurify") {
		out = append(out, "不能修改安全设置（securityLevel、dompurifyConfig）")
	}
	bad := false
	for _, stmt := range strings.FieldsFunc(lower, func(r rune) bool { return r == '\n' || r == ';' }) {
		stmt = strings.TrimSpace(stmt)
		f := strings.Fields(stmt)
		if len(f) == 0 {
			continue
		}
		switch f[0] {
		case "click":
			bad = bad || !mermaidLinkOK.MatchString(stmt)
		case "link":
			bad = bad || !mermaidLinkOK.MatchString(stmt) && !mermaidActorLinkOK.MatchString(stmt)
		case "links":
			bad = bad || !mermaidLinksOK(stmt)
		case "callback":
			bad = true
		}
	}
	if bad {
		out = append(out, "不能有 click 回调，click、link 和 links 只能链接到 http/https 地址")
	}
	return out
}

// mermaidLinksOK: whether a links statement (links ACTOR: {"label":
// "address", ...}) links to http(s) addresses only.
func mermaidLinksOK(stmt string) bool {
	m := mermaidActorLinks.FindStringSubmatch(stmt)
	if m == nil {
		return false
	}
	var links map[string]any
	if json.Unmarshal([]byte(m[1]), &links) != nil {
		return false
	}
	for _, v := range links {
		if s, ok := v.(string); !ok || !httpURL(s) {
			return false
		}
	}
	return true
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
