package usecase

import (
	"fmt"
	"math"
	"regexp"
	"strconv"
	"strings"
	"unicode"

	xhtml "golang.org/x/net/html"
)

// How much a contribution may contain. With more, the pages of the reviewer,
// the editor or the reader do not respond for a long time once they open it,
// so it can neither be submitted nor approved; an original that is already
// over a limit may stay as it is, or grow a little. Only for contributions:
// what administrators save and what comes from MCP is not limited here.
//
// The length of the text and of each paragraph do most of it, whatever they
// are made of: what is slow takes a time that grows with the square of the
// length of a paragraph. The others are for what shows a lot with few
// characters.
//
// The page of the submitter and that of the reviewer count what the editor
// reads (web/packages/ui/src/contributeCheck/limits.ts, which explains each
// limit), here it is estimated from the source: what is missed cannot be
// approved. Limits and messages are the same in both, and both are tested
// with testdata/contribute_limits.json.
const (
	limLength    = "length"
	limBytes     = "bytes"
	limParagraph = "paragraph" // excess, also of a line of code
	limWord      = "word"      // excess, of letters without a space
	limColumns   = "columns"
	limBlocks    = "blocks"
	limParts     = "parts"
	limObjects   = "objects"
	limDepth     = "depth"
)

type contributeLimit struct {
	key string
	max int
	// excess: what is counted is the sum of all that is over max
	excess bool
	msg    func(contributeAmount) string
}

type contributeAmount struct {
	n       int
	longest int    // when an excess is counted, of the longest
	code    bool   // the longest is a line of code
	where   string // shown as it is
}

const (
	maxContributeLength    = 140_000
	maxContributeBytes     = 240 * 1024
	maxContributeParagraph = 2000
	maxContributeWord      = 100
	maxContributeColumns   = 100
	maxContributeBlocks    = 4000
	maxContributeParts     = 1500
	maxContributeObjects   = 300
	maxContributeDepth     = 100
)

var contributeLimits = []contributeLimit{
	{limLength, maxContributeLength, false, func(a contributeAmount) string {
		return fmt.Sprintf("正文太长：共 %d 字（包括格式的代码），最多 %d 字，请拆成多篇", a.n, maxContributeLength)
	}},
	{limBytes, maxContributeBytes, false, func(a contributeAmount) string {
		return fmt.Sprintf("正文太长：共 %d KB（包括格式的代码），最多 %d KB，请拆成多篇", (a.n+1023)/1024, maxContributeBytes/1024)
	}},
	{limParagraph, maxContributeParagraph, true, func(a contributeAmount) string {
		if a.code {
			return fmt.Sprintf("%s太长：有 %d 字，代码一行最多 %d 字，请换行", a.where, a.longest, maxContributeParagraph)
		}
		return fmt.Sprintf("%s太长：有 %d 字，一段最多 %d 字，请分成几段", a.where, a.longest, maxContributeParagraph)
	}},
	{limWord, maxContributeWord, true, func(a contributeAmount) string {
		return fmt.Sprintf("%s有连续 %d 个字母没有空格，最多 %d 个，请加上空格或分开写", a.where, a.longest, maxContributeWord)
	}},
	{limColumns, maxContributeColumns, false, func(a contributeAmount) string {
		return fmt.Sprintf("%s太宽：有 %d 列，最多 %d 列（跨列的单元格按跨的列数算），请拆成几张表格", a.where, a.n, maxContributeColumns)
	}},
	{limBlocks, maxContributeBlocks, false, func(a contributeAmount) string {
		return fmt.Sprintf("段落、列表项和单元格太多：共 %d 个，最多 %d 个（合并的单元格按展开后算），请拆成多篇", a.n, maxContributeBlocks)
	}},
	{limParts, maxContributeParts, false, func(a contributeAmount) string {
		return fmt.Sprintf("标题、链接和代码块太多：共 %d 个，最多 %d 个，请拆成多篇", a.n, maxContributeParts)
	}},
	{limObjects, maxContributeObjects, false, func(a contributeAmount) string {
		return fmt.Sprintf("图片、公式、附件、流程图、分栏等太多：共 %d 个，最多 %d 个，请拆成多篇", a.n, maxContributeObjects)
	}},
	{limDepth, maxContributeDepth, false, func(a contributeAmount) string {
		return fmt.Sprintf("嵌套太深：有 %d 层，引用、列表、表格等最多套 %d 层，请减少层数", a.n, maxContributeDepth)
	}},
}

type contributeMeasure map[string]contributeAmount

func (m contributeMeasure) add(key string, n int) {
	a := m[key]
	a.n = min(a.n+n, math.MaxInt32)
	m[key] = a
}

func (m contributeMeasure) atLeast(key string, n int, where string) {
	if n > m[key].n {
		m[key] = contributeAmount{n: n, where: where}
	}
}

// checkContributeLimits refuses a body that is over a limit, unless the
// original is as well and has about as much of it.
func checkContributeLimits(markdown bool, base, body string) error {
	length := measureContributeLength(body)
	if err := refuseContributeOver("", length, func() contributeMeasure { return measureContributeLength(base) }); err != nil {
		return err
	}
	if length[limLength].n > maxContributeLength || length[limBytes].n > maxContributeBytes {
		// the original is too long: what is new is limited by itself, so that
		// it cannot be replaced by anything as long
		had := map[string]bool{}
		for _, piece := range contributePieces(base) {
			had[piece] = true
		}
		var added strings.Builder
		for _, piece := range contributePieces(body) {
			if !had[piece] {
				added.WriteString(piece)
			}
		}
		if err := refuseContributeOver("原文已经太长，新写的部分要少一些。", measureContributeLength(added.String()), func() contributeMeasure { return nil }); err != nil {
			return err
		}
	}
	return refuseContributeOver("", measureContribute(markdown, body), func() contributeMeasure { return measureContribute(markdown, base) })
}

// contributePieces are the lines, and the tags and texts, of a body.
func contributePieces(body string) []string {
	return strings.Split(strings.ReplaceAll(body, ">", ">\n"), "\n")
}

func refuseContributeOver(prefix string, now contributeMeasure, original func() contributeMeasure) error {
	var had contributeMeasure
	for _, l := range contributeLimits {
		limit := l.max
		if l.excess {
			limit = 0
		}
		it := now[l.key]
		if it.n <= limit {
			continue
		}
		if had == nil {
			had = original()
		}
		// a few words more are no reason to refuse
		if before := had[l.key].n; before <= limit || it.n > before+l.max/20 {
			return &ContributeRefusal{Msg: "内容太多或太复杂，不能提交：" + prefix + l.msg(it)}
		}
	}
	return nil
}

func measureContributeLength(body string) contributeMeasure {
	return contributeMeasure{limLength: {n: utf16Length(body)}, limBytes: {n: len(body)}}
}

// utf16Length is the length as JavaScript counts.
func utf16Length(s string) int {
	n := 0
	for _, r := range s {
		n++
		if r > 0xffff {
			n++
		}
	}
	return n
}

func measureContribute(markdown bool, body string) contributeMeasure {
	m := contributeMeasure{}
	if markdown {
		scanContributeMarkdown(body, m)
	} else {
		scanContributeHTML(body, m)
	}
	return m
}

// paragraphLengths looks for the longest paragraph, line of code and word.
type paragraphLengths struct {
	m     contributeMeasure
	count int
}

func (p *paragraphLengths) add(lines []string, code bool) {
	p.count++
	for _, line := range lines {
		p.over(limParagraph, maxContributeParagraph, utf16Length(line), line, code)
		start, size := 0, 0
		for i, r := range line {
			if !isSpacedLetter(r) {
				p.over(limWord, maxContributeWord, size, line[start:i], code)
				size = 0
				continue
			}
			if size == 0 {
				start = i
			}
			size++
		}
		p.over(limWord, maxContributeWord, size, line[start:], code)
	}
}

func (p *paragraphLengths) over(key string, limit, size int, text string, code bool) {
	if size <= limit {
		return
	}
	a := p.m[key]
	a.n += size - limit
	if size > a.longest {
		a.longest, a.code = size, code
		a.where = fmt.Sprintf("第 %d 段", p.count)
		if code {
			a.where += "代码里有一行"
		}
		start := []rune(strings.Join(strings.Fields(text), " "))
		if start = start[:min(20, len(start))]; len(start) > 0 {
			a.where += "（开头是“" + string(start) + "”）"
		}
	}
	p.m[key] = a
}

// isSpacedLetter: a letter of a script that has spaces between words, not
// Latin (addresses and codes are long), Chinese, Japanese, Korean, Thai...
func isSpacedLetter(r rune) bool {
	switch {
	case r < 0x250, r >= 0xe00 && r < 0xf00, r >= 0x1000 && r < 0x10a0, r >= 0x1780 && r < 0x1800,
		r >= 0x1950 && r < 0x19e0, r >= 0x1a00 && r < 0x1ab0, r >= 0x2e80 && r < 0xa4d0, r >= 0xa960 && r < 0xaae0,
		r >= 0xac00 && r < 0xd800, r >= 0xf900 && r < 0xfb00, r >= 0xff00 && r < 0xfff0, r >= 0x20000 && r < 0x40000:
		return false
	case r == 0x200c, r == 0x200d:
		return true
	}
	return unicode.In(r, unicode.L, unicode.M)
}

// spanOf is the number a page takes colspan="value" for, at least 1: it may
// be written as 1e3 or 0x64, or have something after it.
func spanOf(value string) int {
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
	return int(min(n, math.MaxInt32))
}

// tableShape measures a table as the editor does when it fills it up.
type tableShape struct {
	number int // which table of the document
	rows   []tableRow
	widths int
}

type tableRow struct {
	// columns of its own cells
	own int
	// its cells reaching into the rows below
	spans []tableSpan
}

type tableSpan struct{ cols, down int }

func (t *tableShape) cell(cols, down, widths int) {
	if len(t.rows) == 0 {
		t.rows = append(t.rows, tableRow{})
	}
	r := &t.rows[len(t.rows)-1]
	r.own += cols
	if down > 1 {
		r.spans = append(r.spans, tableSpan{cols, down})
	}
	t.widths = max(t.widths, widths)
}

func (t *tableShape) measure(m contributeMeasure) {
	n := len(t.rows)
	// columns that reach down from above, how their number changes at a row
	change := make([]int, n+1)
	hanging, width := 0, t.widths
	for i, r := range t.rows {
		hanging += change[i]
		for _, s := range r.spans {
			if i+1 < n {
				change[i+1] += s.cols
				change[min(n, i+s.down)] -= s.cols
			}
		}
		width = max(width, r.own+hanging)
	}
	m.atLeast(limColumns, width, fmt.Sprintf("第 %d 张表格", t.number))
	m.add(limBlocks, width*n)
}

// blockTags end a paragraph.
var blockTags = map[string]bool{}

// unclosedTags have no end, or it may be left out.
var unclosedTags = map[string]bool{}

func init() {
	for _, tag := range strings.Fields("address article aside blockquote center dd details div dl dt fieldset figure footer form h1 h2 h3 h4 h5 h6 header hr li main nav ol p pre section summary table tbody td tfoot th thead tr ul") {
		blockTags[tag] = true
	}
	for _, tag := range strings.Fields("area base br col embed hr img input link meta source track wbr p li td th tr thead tbody tfoot dt dd") {
		unclosedTags[tag] = true
	}
}

func scanContributeHTML(body string, m contributeMeasure) {
	z := xhtml.NewTokenizer(strings.NewReader(body))
	var tables []*tableShape
	paragraphs := paragraphLengths{m: m}
	// the paragraph being read: a tag for it, whether it is the first of a
	// cell, its text
	var opened, inCell, pre bool
	var text strings.Builder
	depth, count := 0, 0
	end := func() {
		written := strings.TrimSpace(text.String()) != ""
		if (opened || written) && !inCell { // cells are counted by the table
			m.add(limBlocks, 1)
		}
		if opened || written {
			inCell = false
			if pre {
				paragraphs.add(strings.Split(text.String(), "\n"), true)
			} else {
				paragraphs.add([]string{text.String()}, false)
			}
		}
		opened = false
		text.Reset()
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
			text.Write(z.Text())
		case xhtml.EndTagToken:
			name, _ := z.TagName()
			tag := string(name)
			if blockTags[tag] {
				end()
			}
			if !unclosedTags[tag] {
				depth = max(0, depth-1)
			}
			switch tag {
			case "pre":
				pre = false
			case "td", "th":
				inCell = false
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
			if !unclosedTags[tag] {
				depth++
				m.atLeast(limDepth, depth, "")
			}
			switch tag {
			case "table":
				count++
				tables = append(tables, &tableShape{number: count})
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
					tables[n-1].cell(spanOf(attrs["colspan"]), spanOf(attrs["rowspan"]), widths)
					inCell = true
				}
			case "h1", "h2", "h3", "h4", "h5", "h6":
				m.add(limParts, 1)
				opened = true
			case "pre":
				m.add(limParts, 1)
				opened, pre = true, true
			case "p", "summary":
				opened = true
			case "hr":
				m.add(limBlocks, 1)
			case "a":
				m.add(limParts, 1)
			case "br":
				text.WriteByte(' ')
			case "img", "video", "audio", "iframe":
				m.add(limObjects, 1)
			}
			switch attrs["data-type"] {
			case "flip-grid", "flow", "inline-math", "block-math", "inline-attachment", "block-attachment":
				m.add(limObjects, 1)
			}
		}
	}
}

var (
	cmFence     = regexp.MustCompile("^[ \\t>]*(?:(?:[-*+]|\\d{1,9}[.)])[ \\t]+)*(`{3,}|~{3,})((?s:.*))$")
	cmPrefix    = regexp.MustCompile(`^[ \t>]*(?:(?:[-*+]|\d{1,9}[.)])[ \t]+)*`)
	cmNew       = regexp.MustCompile(`^[ \t>]*(?:(?:[-*+]|\d{1,9}[.)]|#{1,6})[ \t]|:::|\$\$)`)
	cmHeading   = regexp.MustCompile(`^#{1,6}(?:[ \t]|$)`)
	cmUnderline = regexp.MustCompile(`^(?:=+|-+)[ \t]*$`)
	cmHTML      = regexp.MustCompile(`^<(?:!|[^>]*>)`)
	cmDelimiter = regexp.MustCompile(`^[|: \t-]*-[|: \t-]*$`)
	cmLinks     = []*regexp.Regexp{
		regexp.MustCompile(`\]\(`),
		regexp.MustCompile(`(?im)(?:^|<)https?://`),
		regexp.MustCompile(`(?i)www\.`),
		regexp.MustCompile(`[\w.+-]@[\w-]+\.`),
		regexp.MustCompile(`(?i)<a[ \t\n]`),
	}
	cmLineEnds = strings.NewReplacer("\r\n", "\n", "\r", "\n")
)

// scanContributeMarkdown estimates: a ``` always starts code, and what
// starts with a tag is HTML up to the next blank line.
func scanContributeMarkdown(source string, m contributeMeasure) {
	paragraphs := paragraphLengths{m: m}
	fence := ""
	var text, tables strings.Builder // all of it outside code; without `code` as well
	var lines []string               // of the paragraph or code being read
	columns, count := 0, 0           // of the table being read, 0 outside of one; tables
	inHTML := false
	end := func() {
		switch {
		case fence != "":
			paragraphs.add(lines, true)
		case len(lines) > 0 && !inHTML:
			paragraphs.add([]string{strings.Join(lines, "\n")}, false)
			if columns == 0 {
				m.add(limBlocks, 1)
			}
		}
		lines = nil
	}
	endOfBlock := func() {
		end()
		columns, inHTML = 0, false
	}
	for _, line := range strings.Split(cmLineEnds.Replace(source), "\n") {
		mark, rest := "", ""
		if strings.Contains(line, "```") || strings.Contains(line, "~~~") {
			if f := cmFence.FindStringSubmatch(line); f != nil {
				mark, rest = f[1], f[2]
			}
		}
		if fence != "" {
			if strings.HasPrefix(mark, fence) && strings.TrimSpace(rest) == "" {
				end()
				fence = ""
			} else {
				lines = append(lines, line)
			}
			continue
		}
		if mark != "" && (mark[0] != '`' || !strings.Contains(rest, "`")) {
			endOfBlock()
			fence = mark
			m.add(limParts, 1)
			m.add(limBlocks, 1)
			tables.WriteByte('\n')
			continue
		}
		body := line[len(cmPrefix.FindString(line)):]
		if strings.TrimSpace(body) == "" {
			endOfBlock()
			continue
		}
		text.WriteString(line + "\n")
		if inHTML = inHTML || len(lines) == 0 && cmHTML.MatchString(body); inHTML {
			lines = append(lines, body)
			tables.WriteString(body + "\n")
			continue
		}
		previous := ""
		if len(lines) > 0 {
			previous = lines[len(lines)-1]
		}
		switch {
		case columns > 0:
			end()
			m.add(limBlocks, columns)
		case strings.Contains(previous, "|") && cmDelimiter.MatchString(body):
			columns = strings.Count(strings.TrimSuffix(strings.TrimPrefix(strings.TrimSpace(body), "|"), "|"), "|") + 1
			count++
			m.atLeast(limColumns, columns, fmt.Sprintf("第 %d 张表格", count))
			m.add(limBlocks, columns) // the row of titles
		case cmNew.MatchString(line):
			end()
		}
		if cmHeading.MatchString(body) || previous != "" && columns == 0 && cmUnderline.MatchString(body) {
			m.add(limParts, 1)
		}
		lines = append(lines, body)
		tables.WriteString(withoutCodeSpans(body) + "\n")
	}
	endOfBlock()
	links := 0
	for _, link := range cmLinks {
		links = max(links, len(link.FindAllStringIndex(text.String(), -1)))
	}
	m.add(limParts, links)
	// written in HTML
	if t := tables.String(); strings.Contains(asciiLower(t), "<table") {
		h := contributeMeasure{}
		scanContributeHTML(t, h)
		m.atLeast(limColumns, h[limColumns].n, h[limColumns].where)
		m.add(limBlocks, h[limBlocks].n)
	}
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
