package usecase

import (
	"math"
	"regexp"
	"strconv"
	"strings"

	xhtml "golang.org/x/net/html"
)

// How much a contribution may contain. With more, the pages of the reviewer,
// the editor or the reader do not respond for a long time once they open it,
// so it can neither be submitted nor approved; an original that is already
// over a limit may stay as it is, but not grow. Only for contributions: what
// administrators save and what comes from MCP is not limited here.
//
// The page of the submitter and that of the reviewer count what the editor
// reads (web/packages/ui/src/contributeCheck/limits.ts), here it is estimated
// from the source. Limits, messages and scanMarkdown are the same in both,
// and both are tested with testdata/contribute_limits.json.
const (
	limHidden     = "hidden"     // characters that cannot be seen, except in emoji and between letters
	limSpan       = "span"       // rows or columns of one cell, or widths it lists
	limColumns    = "columns"    // columns of a row, cells reaching down from above included
	limCells      = "cells"      // of all tables, merged ones counted as if they were not
	limHeadings   = "headings"   // titles in the text
	limLinks      = "links"      // links, or addresses that become one
	limCodeBlocks = "codeBlocks" // blocks of code
	limGrids      = "grids"      // columns side by side
	limFlowcharts = "flowcharts" // drawn from their source
	limObjects    = "objects"    // pictures, formulas, files...
	limBlocks     = "blocks"     // paragraphs, list items...
	limMixed      = "mixed"      // sum of length × changes between Chinese and other letters of each paragraph
	limInline     = "inline"     // sum of squares of the pieces (bold, links, line breaks) of each paragraph
	limEmphasis   = "emphasis"   // Markdown: sum of squares of the * and _ of each paragraph
	limBrackets   = "brackets"   // Markdown: the same for ](
	limSyntax     = "syntax"     // Markdown: the same for all signs that may be syntax
	limTags       = "tags"       // Markdown: HTML tags, except in blocks of HTML
)

type contributeLimit struct {
	key string
	max float64
	msg string
}

var contributeLimits = func() []contributeLimit {
	const split = "请拆成多篇"
	n := func(key string, max int, format string) contributeLimit {
		return contributeLimit{key, float64(max), strings.ReplaceAll(format, "%d", strconv.Itoa(max))}
	}
	return []contributeLimit{
		n(limHidden, 5000, "正文里看不见的字符超过 %d 个，请删除"),
		n(limSpan, 100, "表格里一个单元格最多跨 %d 行或 %d 列"),
		n(limColumns, 300, "表格一行合计最多 %d 列"),
		n(limCells, 10_000, "表格太大：合并的单元格展开后，全部表格合计最多 %d 格，"+split),
		n(limHeadings, 1500, "标题超过 %d 个，"+split),
		n(limLinks, 3000, "链接超过 %d 个，"+split),
		n(limCodeBlocks, 1500, "代码块超过 %d 个，"+split),
		n(limGrids, 300, "分栏超过 %d 个，"+split),
		n(limFlowcharts, 100, "流程图超过 %d 个，"+split),
		n(limObjects, 500, "图片、公式、附件等超过 %d 个，"+split),
		n(limBlocks, 40_000, "段落和列表项超过 %d 个，"+split),
		n(limMixed, 1_000_000_000, "有的段落太长，请分成几段"),
		n(limInline, 1_000_000_000, "有的段落里粗体、链接、换行等太多，请分成几段"),
		n(limEmphasis, 16_000_000, "有的段落里 * 或 _ 太多，请分成几段，或者放进 ``` 代码块"),
		n(limBrackets, 1_000_000, "有的段落里链接太多，请分成几段"),
		n(limSyntax, 1_000_000_000, "有的段落里 \\ ` [ : 等符号太多，请分成几段，或者放进 ``` 代码块"),
		n(limTags, 1000, "HTML 标签超过 %d 个，请放进 ``` 代码块，或者拆成多篇"),
	}
}()

type contributeMeasure map[string]float64

func (m contributeMeasure) atLeast(key string, n float64) { m[key] = max(m[key], n) }

// checkContributeLimits refuses a body that is over a limit and has more of
// it than the original.
func checkContributeLimits(markdown bool, base, body string) error {
	now := measureContribute(markdown, body)
	var had contributeMeasure
	for _, l := range contributeLimits {
		if now[l.key] <= l.max {
			continue
		}
		if had == nil {
			had = measureContribute(markdown, base)
		}
		if now[l.key] > had[l.key] {
			return &ContributeRefusal{Msg: "内容太多或太复杂，不能提交：" + l.msg}
		}
	}
	return nil
}

func measureContribute(markdown bool, body string) contributeMeasure {
	m := contributeMeasure{}
	if markdown {
		scanContributeMarkdown(body, m)
	} else {
		scanContributeHTML(body, m)
	}
	m[limHidden] = float64(countHidden(body))
	return m
}

var (
	hiddenRun = regexp.MustCompile(`[\x00-\x08\x0b\x0e-\x1f\x7f-\x{9f}\x{ad}\x{34f}\x{61c}\x{115f}\x{1160}\x{17b4}\x{17b5}\x{180b}-\x{180f}\x{200b}-\x{200f}\x{2028}-\x{202e}\x{2060}-\x{206f}\x{2800}\x{3164}\x{fe00}-\x{fe0f}\x{feff}\x{ffa0}\x{fff0}-\x{fffb}\x{e0000}-\x{e0fff}]+`)
	// joiners and variation selectors after a visible character belong to
	// ordinary writing (emoji, Persian...)
	hiddenJoined = regexp.MustCompile(`^(?:[\x{fe00}-\x{fe0f}]\x{200d}?|[\x{200c}\x{200d}])`)
)

func countHidden(text string) int {
	n := 0
	for _, at := range hiddenRun.FindAllStringIndex(text, -1) {
		run := text[at[0]:at[1]]
		n += len([]rune(run))
		if at[0] > 0 {
			n -= len([]rune(hiddenJoined.FindString(run)))
		}
	}
	return n
}

// mixedText is a paragraph of which browsers lay out each piece in one
// script by itself, going through the whole paragraph for each.
type mixedText struct {
	length, switches float64
	last             int
}

// scriptOf: 1 Latin, 2 Chinese, Japanese, Korean, 3 others, 0 blank.
func scriptOf(r rune) int {
	switch {
	case r <= 0x20:
		return 0
	case r < 0x250:
		return 1
	case r >= 0x2e80 && r < 0xa000, r >= 0xf900 && r < 0xfb00, r >= 0xff00 && r < 0xfff0:
		return 2
	}
	return 3
}

func (m *mixedText) add(text string) {
	for _, r := range text {
		m.length++
		if r > 0xffff {
			m.length++ // as JavaScript counts
		}
		if s := scriptOf(r); s != 0 && s != m.last {
			if m.last != 0 {
				m.switches++
			}
			m.last = s
		}
	}
}

func (m *mixedText) cost() float64 { return m.length * m.switches }

// spanOf is the number a page takes colspan="value" for, at least 1: it may
// be written as 1e3 or 0x64, or have something after it.
func spanOf(value string) float64 {
	value = strings.TrimSpace(value)
	end := 0
	for end < len(value) && value[end] >= '0' && value[end] <= '9' {
		end++
	}
	n := 1.0
	for _, s := range []string{value, value[:end]} {
		if v, err := strconv.ParseFloat(s, 64); err == nil || math.IsInf(v, 1) {
			n = max(n, v) // (NaN is ignored)
		}
	}
	if v, err := strconv.ParseUint(value, 0, 64); err == nil {
		n = max(n, float64(v))
	}
	if math.IsNaN(n) {
		return 1
	}
	return n
}

// tableShape measures a table as the editor does when it fills it up.
type tableShape struct {
	rows []tableRow
}

type tableRow struct {
	// columns of its own cells
	own float64
	// its cells reaching into the rows below
	spans []tableSpan
}

type tableSpan struct{ cols, down float64 }

func (t *tableShape) cell(m contributeMeasure, cols, down, widths float64) {
	if len(t.rows) == 0 {
		t.rows = append(t.rows, tableRow{})
	}
	r := &t.rows[len(t.rows)-1]
	r.own += cols
	if down > 1 {
		r.spans = append(r.spans, tableSpan{cols, down})
	}
	m.atLeast(limSpan, max(cols, down, widths))
}

func (t *tableShape) measure(m contributeMeasure) {
	n := len(t.rows)
	// columns that reach down from above, how their number changes at a row
	change := make([]float64, n+1)
	hanging, width := 0.0, 0.0
	for i, r := range t.rows {
		hanging += change[i]
		for _, s := range r.spans {
			if i+1 < n {
				change[i+1] += s.cols
				change[int(min(float64(n), float64(i)+s.down))] -= s.cols
			}
		}
		width = max(width, r.own+hanging)
	}
	m.atLeast(limColumns, width)
	m[limCells] += width * float64(n)
}

// blockTags end a paragraph.
var blockTags = map[string]bool{}

func init() {
	for _, tag := range strings.Fields("address article aside blockquote center dd details div dl dt fieldset figure footer form h1 h2 h3 h4 h5 h6 header hr li main nav ol p pre section summary table tbody td tfoot th thead tr ul") {
		blockTags[tag] = true
	}
}

func scanContributeHTML(body string, m contributeMeasure) {
	z := xhtml.NewTokenizer(strings.NewReader(body))
	var tables []*tableShape
	// the paragraph being read: a tag for it, text in it, its pieces
	var opened, text, pre bool
	pieces, mixed := 0.0, mixedText{}
	endLine := func() {
		m[limMixed] += mixed.cost()
		mixed = mixedText{}
	}
	end := func() {
		if opened || text {
			m[limBlocks]++
			m[limInline] += pieces * pieces
			endLine()
		}
		opened, text, pieces, mixed = false, false, 0, mixedText{}
	}
	for {
		tt := z.Next()
		switch tt {
		case xhtml.ErrorToken:
			end()
			for _, t := range tables { // not closed
				t.measure(m)
			}
			return
		case xhtml.TextToken:
			t := string(z.Text())
			pieces++
			text = text || strings.TrimSpace(t) != ""
			if !pre {
				mixed.add(t)
				continue
			}
			for i, line := range strings.Split(t, "\n") {
				if i > 0 {
					endLine()
				}
				mixed.add(line)
			}
		case xhtml.EndTagToken:
			name, _ := z.TagName()
			tag := string(name)
			if blockTags[tag] {
				end()
			}
			if tag == "pre" {
				pre = false
			}
			if n := len(tables); tag == "table" && n > 0 {
				tables[n-1].measure(m)
				tables = tables[:n-1]
			}
		case xhtml.StartTagToken, xhtml.SelfClosingTagToken:
			name, more := z.TagName()
			tag := string(name)
			attrs := map[string]string{}
			for more {
				var k, v []byte
				k, v, more = z.TagAttr()
				if _, ok := attrs[string(k)]; !ok {
					attrs[string(k)] = string(v)
				}
			}
			if blockTags[tag] {
				end()
			}
			switch tag {
			case "table":
				tables = append(tables, &tableShape{})
			case "tr":
				if n := len(tables); n > 0 {
					tables[n-1].rows = append(tables[n-1].rows, tableRow{})
				}
			case "td", "th":
				if n := len(tables); n > 0 {
					widths := 0
					if w := attrs["colwidth"]; w != "" {
						widths = strings.Count(w, ",") + 1
					}
					tables[n-1].cell(m, spanOf(attrs["colspan"]), spanOf(attrs["rowspan"]), float64(widths))
				}
			case "h1", "h2", "h3", "h4", "h5", "h6":
				m[limHeadings]++
				opened = true
			case "pre":
				m[limCodeBlocks]++
				opened, pre = true, true
			case "p", "hr", "summary":
				opened = true
			case "a":
				m[limLinks]++
			case "br":
				pieces++
			case "img", "video", "audio", "iframe":
				m[limObjects]++
			}
			switch attrs["data-type"] {
			case "flip-grid":
				m[limGrids]++
			case "flow":
				m[limFlowcharts]++
			case "inline-math", "block-math", "inline-attachment", "block-attachment":
				m[limObjects]++
			}
		}
	}
}

var (
	cmFence     = regexp.MustCompile("^[ \\t>]*(?:(?:[-*+]|\\d{1,9}[.)])[ \\t]+)*(`{3,}|~{3,})((?s:.*))$")
	cmQuote     = regexp.MustCompile(`^(?: {0,3}>[ \t]?)+`)
	cmPrefix    = regexp.MustCompile(`^[ \t>]*(?:(?:[-*+]|\d{1,9}[.)])[ \t]+)*`)
	cmItem      = regexp.MustCompile(`^([ \t]*)(?:[-*+]|(\d{1,9})[.)])(?:[ \t]|$)`)
	cmHeading   = regexp.MustCompile(`^#{1,6}(?:[ \t]|$)`)
	cmUnderline = regexp.MustCompile(`^(?:=+|-+)[ \t]*$`)
	cmDelimiter = regexp.MustCompile(`^[|: \t-]*-[|: \t-]*$`)
	cmHTMLBlock = regexp.MustCompile(`(?i)^</?(?:address|article|aside|blockquote|center|details|div|dl|dt|dd|fieldset|figure|footer|form|h[1-6]|header|hr|li|main|nav|ol|p|section|summary|table|tbody|td|tfoot|th|thead|tr|ul)(?:[ \t>]|/>|$)`)
	cmSpanning  = regexp.MustCompile(`(?i)<(?:[!?]|pre|script|style|textarea)|\$\$|\\\[|^[ \t>]*:::`)
	cmTopFence  = regexp.MustCompile("^ {0,3}[`~]")
	cmTopHash   = regexp.MustCompile(`^ {0,3}#`)
	cmTag       = regexp.MustCompile(`(?i)<[a-z/]`)
	cmLinks     = []*regexp.Regexp{
		regexp.MustCompile(`\]\(`),
		regexp.MustCompile(`://`),
		regexp.MustCompile(`(?i)www\.`),
		regexp.MustCompile(`[\w.+-]@[\w-]+\.`),
		regexp.MustCompile(`(?i)<a[ \t\n]`),
	}
	cmLineEnds = strings.NewReplacer("\r\n", "\n", "\r", "\n")
)

// scanContributeMarkdown: what is not surely another paragraph counts for
// the same one. What is in fenced code does not count, but where a fence may
// be something else the signs the editor cannot be stopped at still do.
func scanContributeMarkdown(source string, m contributeMeasure) {
	fence := ""
	var text, tables strings.Builder // all of it outside code; without `code` as well
	// the paragraph being read
	var stars, links, syntax, lines float64
	mixed := mixedText{}
	var inList, inHTML, raw bool
	// from here on ``` may not be code
	unsure := strings.HasPrefix(source, "---")
	// of the table being read, 0 outside of one
	columns := 0.0
	previous := ""
	addSymbols := func(line string) {
		for i := 0; i < len(line); i++ {
			switch line[i] {
			case '*', '_':
				stars++
			case '<':
				syntax += 2 // each looks for the end of a tag
			case ']':
				if i+1 < len(line) && line[i+1] == '(' {
					links++
				}
				syntax++
			case '\\', '`', '[', '!', ':', '~', '^', '=', '$':
				syntax++
			}
		}
		if strings.HasSuffix(line, "  ") || strings.HasSuffix(line, `\`) {
			syntax += 2
		}
	}
	endOfParagraph := func() {
		m[limEmphasis] += stars * stars
		m[limBrackets] += links * links
		m[limSyntax] += syntax * syntax
		m[limMixed] += mixed.cost()
		if lines > 0 {
			m[limBlocks]++
		}
		stars, links, syntax, lines, mixed = 0, 0, 0, 0, mixedText{}
	}
	endOfBlock := func() {
		endOfParagraph()
		columns, previous = 0, ""
		inList, inHTML, raw = false, false, false
	}
	for _, line := range strings.Split(cmLineEnds.Replace(source), "\n") {
		// (expressions are only used on the few lines that may match: a body
		// has up to a million lines)
		mark, rest := "", ""
		if strings.Contains(line, "```") || strings.Contains(line, "~~~") {
			if f := cmFence.FindStringSubmatch(line); f != nil {
				mark, rest = f[1], f[2]
			}
		}
		if fence != "" {
			if strings.HasPrefix(mark, fence) && strings.TrimSpace(rest) == "" && (unsure || cmTopFence.MatchString(line)) {
				endOfParagraph()
				fence = ""
				continue
			}
			if unsure && strings.TrimSpace(line) != "" {
				addSymbols(line)
			} else {
				endOfParagraph()
			}
			code := mixedText{}
			code.add(line)
			m[limMixed] += code.cost()
			continue
		}
		if mark != "" && (mark[0] != '`' || !strings.Contains(rest, "`")) {
			unsure = unsure || raw || !cmTopFence.MatchString(line)
			endOfBlock()
			fence = mark
			m[limCodeBlocks]++
			tables.WriteByte('\n')
			continue
		}
		start := firstSign(line)
		quoted, body := line, line
		if start == '>' {
			quoted = line[len(cmQuote.FindString(line)):]
		}
		if isMark(start) || line != "" && (line[0] == ' ' || line[0] == '\t') {
			body = line[len(cmPrefix.FindString(line)):]
		}
		if strings.TrimSpace(quoted) == "" {
			endOfBlock()
			continue
		}
		// after an ordinary paragraph an item is one unless it is indented by
		// 4 or does not start with 1
		var item []string
		if isMark(firstSign(quoted)) {
			item = cmItem.FindStringSubmatch(quoted)
		}
		if item != nil {
			number, err := strconv.Atoi(item[2])
			if lines == 0 || inList || len(item[1]) < 4 && !strings.Contains(item[1], "\t") && (err != nil || number == 1) {
				endOfBlock()
				inList = true
			}
		}
		first := firstSign(body)
		if first == '#' && cmHeading.MatchString(body) {
			m[limHeadings]++
			if cmTopHash.MatchString(quoted) {
				endOfBlock()
			}
		} else if previous != "" && (first == '=' || first == '-') && cmUnderline.MatchString(body) {
			m[limHeadings]++
		}
		if columns > 0 {
			endOfParagraph()
			m[limCells] += columns
			m[limBlocks] += columns
		} else if strings.Contains(previous, "|") && strings.Contains(body, "-") && cmDelimiter.MatchString(body) {
			inner := strings.TrimSuffix(strings.TrimPrefix(strings.TrimSpace(body), "|"), "|")
			columns = float64(strings.Count(inner, "|") + 1)
			m.atLeast(limColumns, columns)
			m[limCells] += columns // the row of titles
		}
		unsure = unsure || strings.ContainsAny(line, `<$\:`) && cmSpanning.MatchString(line)
		if lines == 0 {
			raw = strings.HasPrefix(body, "<")
			inHTML = raw && cmHTMLBlock.MatchString(body)
		}
		seen := body
		if !raw {
			seen = withoutCodeSpans(body)
		}
		if !inHTML && strings.Contains(seen, "<") {
			m[limTags] += float64(len(cmTag.FindAllStringIndex(seen, -1)))
		} else if inHTML && lines == 0 {
			m[limTags]++
		}
		lines++
		previous = body
		addSymbols(body)
		mixed.add(body)
		text.WriteString(line + "\n")
		tables.WriteString(seen + "\n")
	}
	endOfBlock()
	for _, link := range cmLinks {
		m.atLeast(limLinks, float64(len(link.FindAllStringIndex(text.String(), -1))))
	}
	// tables written in HTML
	if t := tables.String(); strings.Contains(asciiLower(t), "<table") {
		h := contributeMeasure{}
		scanContributeHTML(t, h)
		m.atLeast(limSpan, h[limSpan])
		m.atLeast(limColumns, h[limColumns])
		m[limCells] += h[limCells]
	}
}

// firstSign is the first character of a line that is not blank, 0 when there
// is none.
func firstSign(line string) byte {
	for i := 0; i < len(line); i++ {
		if line[i] != ' ' && line[i] != '\t' {
			return line[i]
		}
	}
	return 0
}

// isMark: whether a quote or an item may start with c.
func isMark(c byte) bool {
	return c == '>' || c == '-' || c == '*' || c == '+' || c >= '0' && c <= '9'
}

var codeMarks = regexp.MustCompile("`+")

// withoutCodeSpans leaves out the `code` that starts and ends in a line (a
// ` after a backslash does not start one).
func withoutCodeSpans(line string) string {
	if !strings.Contains(line, "`") {
		return line
	}
	runs := codeMarks.FindAllStringIndex(line, -1)
	// for every run of `, the next one of the same length
	next := make([]int, len(runs))
	seen := map[int]int{}
	for i := len(runs) - 1; i >= 0; i-- {
		n := runs[i][1] - runs[i][0]
		next[i] = -1
		if at, ok := seen[n]; ok {
			next[i] = at
		}
		seen[n] = i
	}
	var out strings.Builder
	from := 0
	for i := 0; i < len(runs); i++ {
		at := runs[i][0]
		if next[i] < 0 || at > 0 && line[at-1] == '\\' {
			continue
		}
		out.WriteString(line[from:at] + " ")
		i = next[i]
		from = runs[i][1]
	}
	return out.String() + line[from:]
}
