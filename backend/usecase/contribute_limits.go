package usecase

import (
	"fmt"
	"math"
	"regexp"
	"slices"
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
	limParagraph = "paragraph" // each one, also a line of code
	limWord      = "word"      // each one, of letters without a space
	limAddress   = "address"   // each one, of a link or picture in Markdown
	limLine      = "line"      // each one, of Markdown outside of code
	limColumns   = "columns"
	limBlocks    = "blocks"
	limParts     = "parts"
	limObjects   = "objects"
	limDrawn     = "drawn" // the sources of all flowcharts and formulas together
	limTips      = "tips"  // the pieces of text that have a tooltip
	limDepth     = "depth"
)

type contributeLimit struct {
	key string
	max int
	// each: the length of every single one is compared, not how much there is
	each bool
	msg  func(contributeAmount) string
}

type contributeAmount struct {
	n     int
	where string // shown as it is
	kind  contributeKind
	// those over the limit, when each is compared
	long []contributeLong
}

type contributeKind int

const (
	kindText contributeKind = iota
	kindCell
	kindCode
	kindOther // not in a paragraph: the name of a file, a title...
)

// contributeLong is a single one; n is its length.
type contributeLong struct {
	contributeAmount
	text string
}

const (
	maxContributeLength    = 140_000
	maxContributeBytes     = 240 * 1024
	maxContributeParagraph = 2000
	maxContributeWord      = 100
	maxContributeAddress   = 2000
	maxContributeLine      = 20_000
	maxContributeColumns   = 100
	maxContributeBlocks    = 4000
	maxContributeParts     = 1500
	maxContributeObjects   = 300
	maxContributeDrawn     = 10_000
	maxContributeTips      = 500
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
		how := "一段最多 %d 字，请分成几段"
		switch a.kind {
		case kindCell:
			how = "一格最多 %d 字，请精简，或者拆成几行"
		case kindCode:
			how = "代码一行最多 %d 字，请换行"
		case kindOther:
			how = "最多 %d 字，请精简"
		}
		return fmt.Sprintf("%s太长：有 %d 字，"+how, a.where, a.n, maxContributeParagraph)
	}},
	{limWord, maxContributeWord, true, func(a contributeAmount) string {
		return fmt.Sprintf("%s有连续 %d 个字母没有空格，最多 %d 个，请加上空格或分开写", a.where, a.n, maxContributeWord)
	}},
	{limAddress, maxContributeAddress, true, func(a contributeAmount) string {
		return fmt.Sprintf("%s里有一个链接或图片的地址太长：有 %d 字，最多 %d 字，请换成短一些的地址", a.where, a.n, maxContributeAddress)
	}},
	{limLine, maxContributeLine, true, func(a contributeAmount) string {
		return fmt.Sprintf("%s太长：有 %d 字，源代码一行最多 %d 字，请换行，表格可以拆成几张", a.where, a.n, maxContributeLine)
	}},
	{limColumns, maxContributeColumns, false, func(a contributeAmount) string {
		return fmt.Sprintf("%s太宽：有 %d 列，最多 %d 列（跨列的单元格按跨的列数算），请拆成几张表格", a.where, a.n, maxContributeColumns)
	}},
	{limBlocks, maxContributeBlocks, false, func(a contributeAmount) string {
		return fmt.Sprintf("段落、列表项和单元格太多：共 %d 个，最多 %d 个（合并的单元格按展开后算），请拆成多篇", a.n, maxContributeBlocks)
	}},
	{limParts, maxContributeParts, false, func(a contributeAmount) string {
		return fmt.Sprintf("标题、链接、代码块、提示块和分栏的列太多：共 %d 个，最多 %d 个，请拆成多篇", a.n, maxContributeParts)
	}},
	{limObjects, maxContributeObjects, false, func(a contributeAmount) string {
		return fmt.Sprintf("图片、公式、附件、流程图、分栏、单独成块的链接等太多：共 %d 个，最多 %d 个，请拆成多篇", a.n, maxContributeObjects)
	}},
	{limDrawn, maxContributeDrawn, false, func(a contributeAmount) string {
		return fmt.Sprintf("流程图和公式的源代码太多：共 %d 字，最多 %d 字，请减少一些，或者拆成多篇", a.n, maxContributeDrawn)
	}},
	{limTips, maxContributeTips, false, func(a contributeAmount) string {
		return fmt.Sprintf("带提示的文字太多或太零碎：共 %d 小段，最多 %d 小段（中间有粗体等格式时算好几小段），请减少提示，或者去掉其中的格式", a.n, maxContributeTips)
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
	refuse := func(l contributeLimit, it contributeAmount) error {
		return &ContributeRefusal{Msg: "内容太多或太复杂，不能提交：" + prefix + l.msg(it)}
	}
	for _, l := range contributeLimits {
		it := now[l.key]
		if it.n <= l.max && len(it.long) == 0 {
			continue
		}
		if had == nil {
			had = original()
		}
		before := had[l.key]
		// a few words more are no reason to refuse
		if l.each {
			if added := newContributeLong(it.long, before.long, l.max/20); added != nil {
				return refuse(l, added.contributeAmount)
			}
		} else if before.n <= l.max || it.n > before.n+l.max/20 {
			return refuse(l, it)
		}
	}
	return nil
}

// newContributeLong is one that is neither in the original nor one of it with
// a few letters changed, up to most in all of them; each of the original is
// good for one.
func newContributeLong(now, original []contributeLong, most int) *contributeLong {
	type key struct {
		code bool
		text string
	}
	keyOf := func(l contributeLong) key { return key{l.kind == kindCode, l.text} }
	same := map[key]int{}
	for _, l := range now {
		same[keyOf(l)]++
	}
	var before, left []contributeLong
	for _, l := range original {
		if same[keyOf(l)] > 0 {
			same[keyOf(l)]--
		} else {
			before = append(before, l)
		}
	}
	for _, l := range now {
		if same[keyOf(l)] > 0 {
			same[keyOf(l)]--
			left = append(left, l)
		}
	}
	if len(before) == 0 {
		var longest *contributeLong
		for i := range left {
			if longest == nil || left[i].n > longest.n {
				longest = &left[i]
			}
		}
		return longest
	}
	from := 0
	for i := range left {
		found := false
		for ; from < len(before) && !found; from++ {
			if (left[i].kind == kindCode) != (before[from].kind == kindCode) {
				continue
			}
			if changes := contributeChanges(left[i].text, before[from].text, most); changes <= most {
				most -= changes
				found = true
			}
		}
		if !found {
			return &left[i]
		}
	}
	return nil
}

// contributeChanges is how many letters were added to before, or taken out of
// it if these are more, to get now; one part taken out counts as one however
// long it is. It does not count further than most.
func contributeChanges(nowText, beforeText string, most int) int {
	now, before := []rune(nowText), []rune(beforeText)
	start, end, stop := 0, len(now), len(before)
	for start < end && start < stop && now[start] == before[start] {
		start++
	}
	for end > start && stop > start && now[end-1] == before[stop-1] {
		end--
		stop--
	}
	between := most + 1
	if end-start <= most {
		between = max(end-start, 1)
	}
	// with n letters added and taken out, how far each diagonal k = i - j is
	// reached (the algorithm of Myers)
	width := 2*most + 1
	far := make([]int, 2*width+1)
	for i := range far {
		far[i] = start
	}
	for n := 0; n <= 2*most; n++ {
		for k := -n; k <= n; k += 2 {
			i := start
			if n > 0 {
				less, more := far[width+k-1]+1, far[width+k+1]
				if i = less; k == -n || k != n && less <= more {
					i = more
				}
			}
			for i < end && i-k < stop && now[i] == before[i-k] {
				i++
			}
			far[width+k] = i
			if i >= end && i-k >= stop {
				return min(between, (n+max(end-stop, stop-end))/2)
			}
		}
	}
	return between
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

// paragraphLengths looks for paragraphs, lines of code, words and addresses
// that are too long.
type paragraphLengths struct {
	m     contributeMeasure
	count int
}

// add: cell says in which row of which table the text is, shown is what the
// message has the start of if it is not the text.
func (p *paragraphLengths) add(text string, kind contributeKind, cell, shown string) {
	p.count++
	p.check(text, kind, p.place(cell), shown)
}

// addOther is for text that is not in a paragraph; label is what the message
// calls it.
func (p *paragraphLengths) addOther(text, label string) {
	p.check(text, kindOther, label, "")
}

func (p *paragraphLengths) check(text string, kind contributeKind, place, shown string) {
	lines := []string{text}
	if kind == kindCode {
		lines = strings.Split(text, "\n")
	}
	for _, line := range lines {
		p.over(limParagraph, maxContributeParagraph, utf16Length(line), line, kind, place, shown)
		start, size := 0, 0
		for i, r := range line {
			if !isSpacedLetter(r) {
				p.over(limWord, maxContributeWord, size, line[start:i], kind, place, "")
				size = 0
				continue
			}
			if size == 0 {
				start = i
			}
			size++
		}
		p.over(limWord, maxContributeWord, size, line[start:], kind, place, "")
	}
}

// addMarkdown leaves out the addresses of links and pictures, which have a
// limit of their own.
func (p *paragraphLengths) addMarkdown(source, cell string) {
	kind := kindText
	if cell != "" {
		kind = kindCell
	}
	text, addresses := withoutAddresses(source)
	p.add(text, kind, cell, source)
	for _, address := range addresses {
		p.over(limAddress, maxContributeAddress, utf16Length(address), address, kindText, p.place(cell), "")
	}
}

func (p *paragraphLengths) place(cell string) string {
	if cell != "" {
		return cell
	}
	return fmt.Sprintf("第 %d 段", p.count)
}

func (p *paragraphLengths) over(key string, limit, size int, text string, kind contributeKind, place, shown string) {
	if size <= limit {
		return
	}
	if kind == kindCode {
		place += "代码里有一行"
	}
	if shown == "" {
		shown = text
	}
	start := []rune(strings.Join(strings.Fields(shown), " "))
	if start = start[:min(20, len(start))]; len(start) > 0 {
		place += "（开头是“" + string(start) + "”）"
	}
	a := p.m[key]
	a.long = append(a.long, contributeLong{contributeAmount{n: size, where: place, kind: kind}, text})
	p.m[key] = a
}

func cellPlace(table, row int) string {
	return fmt.Sprintf("第 %d 张表格第 %d 行的一格", table, row)
}

// cmAddress: [text](address or ![text](address, before a ) or a space and a
// title. The address has none of the signs that may make something else of
// it: it is taken for text then.
var cmAddress = regexp.MustCompile("(^|[^\\\\])\\[([^\\[\\]\\\\<>`]*)\\]\\(((?:[^\\s()<>\\[\\]\\\\`*$^{}|]|\\([^\\s()<>\\[\\]\\\\`*$^{}|]*\\))+)([)\\s])")

func withoutAddresses(source string) (string, []string) {
	var addresses []string
	// the second time for a link around a picture: [![text](address)](address)
	for range 2 {
		var out strings.Builder
		from := 0
		for {
			at := cmAddress.FindStringSubmatchIndex(source[from:])
			if at == nil {
				break
			}
			part := func(i int) string { return source[from+at[2*i] : from+at[2*i+1]] }
			// what follows the address may be what the next one starts after
			end := from + at[7]
			if address := part(3); hasMarksInside(address) {
				out.WriteString(source[from:end])
			} else {
				addresses = append(addresses, address)
				out.WriteString(source[from:from+at[0]] + part(1) + part(2) + " ")
			}
			from = end
		}
		source = out.String() + source[from:]
	}
	return source, addresses
}

func hasMarksInside(address string) bool {
	inside := address[:len(address)-1]
	return strings.Contains(inside, "==") || strings.Contains(inside, "++") || strings.Contains(inside, "~~")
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
	m.add(limBlocks, max(width, 1)*n) // a table without cells is one as well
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

// linkText is a link while it is being read. The editor makes one text of all
// there is between <a> and </a>, also of several paragraphs, and shows an
// attribute if there is none.
type linkText struct {
	on    bool
	block bool // on a line of its own
	file  bool // to download
	text  strings.Builder
	attrs map[string]string
	// elements that were opened inside
	blocks, others int
}

// open: whether <a attrs> is a link for the editor.
func (l *linkText) open(attrs map[string]string) {
	_, file := attrs["download"]
	block := attrs["type"] == "block"
	*l = linkText{on: file || block || strings.TrimSpace(attrs["href"]) != "", block: block, file: file, attrs: attrs}
}

// more is what is shown besides the text.
func (l *linkText) more() string {
	text := l.text.String()
	if l.file {
		if name := firstOf(l.attrs["data-title"], l.attrs["title"], l.attrs["aria-label"]); name != text {
			return name
		}
		return ""
	}
	if text != "" {
		return ""
	}
	return firstOf(l.attrs["title"], l.attrs["href"])
}

func firstOf(texts ...string) string {
	for _, text := range texts {
		if text != "" {
			return text
		}
	}
	return ""
}

// languageOf is the xy of class="language-xy".
func languageOf(class string) string {
	for _, name := range strings.Fields(class) {
		if language, ok := strings.CutPrefix(name, "language-"); ok {
			return language
		}
	}
	return ""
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
	var link linkText
	// inside of a formula, a file or the like the editor reads nothing: the
	// tag it is written with, how many of them are open
	atom, atoms := "", 0
	// the <span>s that are open, whether they have a tooltip: every piece of
	// text, picture, link... inside of one is drawn by itself
	var spans []bool
	tip := func(n int) {
		if slices.Contains(spans, true) && !pre && atom == "" {
			m.add(limTips, n)
		}
	}
	end := func() {
		written := strings.TrimSpace(text.String()) != ""
		if (opened || written) && !inCell { // cells are counted by the table
			m.add(limBlocks, 1)
		}
		if opened || written {
			inCell = false
			switch n := len(tables); {
			case pre:
				paragraphs.add(text.String(), kindCode, "", "")
			case n > 0:
				t := tables[n-1]
				paragraphs.add(text.String(), kindCell, cellPlace(t.number, max(1, len(t.rows))), "")
			default:
				paragraphs.add(text.String(), kindText, "", "")
			}
		}
		opened = false
		text.Reset()
	}
	closeLink := func() {
		if !link.on {
			return
		}
		link.on = false
		text.WriteString(link.more())
		if !link.block {
			return
		}
		label := "链接的文字"
		if link.file {
			label = "附件名"
		} else {
			paragraphs.addOther(link.attrs["href"], "链接的地址")
		}
		paragraphs.addOther(text.String(), label)
		if !inCell {
			m.add(limBlocks, 1)
		}
		opened, inCell = false, false
		text.Reset()
	}
	for {
		tt := z.Next()
		switch tt {
		case xhtml.ErrorToken:
			closeLink()
			end()
			for _, t := range tables { // not closed
				t.measure(m)
			}
			return
		case xhtml.TextToken:
			if atom != "" {
				continue
			}
			t := z.Text()
			text.Write(t)
			if link.on {
				link.text.Write(t)
			} else {
				tip(1)
			}
		case xhtml.EndTagToken:
			name, _ := z.TagName()
			tag := string(name)
			if tag == atom {
				if atoms--; atoms == 0 {
					atom = ""
				}
			}
			switch {
			case tag == "a":
				closeLink()
			case link.on && blockTags[tag] && link.blocks > 0:
				link.blocks--
			case blockTags[tag]:
				closeLink() // the element around it ends
				end()
				spans = nil
				if atom == "span" {
					atom = ""
				}
			case link.on:
				link.others = max(0, link.others-1)
			case tag == "span" && len(spans) > 0:
				spans = spans[:len(spans)-1]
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
			if tag == atom {
				atoms++
			}
			_, hasTip := attrs["data-tooltip"]
			switch {
			case tag == "a" && !pre:
				closeLink()
				link.open(attrs)
				if link.block {
					m.add(limObjects, 1)
					end()
				}
			case link.on && blockTags[tag]:
				link.blocks++
			case blockTags[tag]:
				end()
				spans = nil
			case link.on && tag == "img" && !link.block && !link.file && link.blocks+link.others == 0:
				link.on = false // the picture is shown, and the text as usual
			case link.on && !unclosedTags[tag]:
				link.others++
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
				opened, pre = true, !link.on
				paragraphs.addOther(attrs["data-title"], "代码块标题")
			case "code":
				if pre {
					paragraphs.addOther(languageOf(attrs["class"]), "代码语言")
				}
			case "p", "summary":
				opened = true
			case "hr":
				m.add(limBlocks, 1)
			case "a":
				m.add(limParts, 1)
				tip(1)
			case "br":
				if !link.on {
					tip(1)
					text.WriteByte(' ')
				}
			case "img", "video", "audio", "iframe":
				m.add(limObjects, 1)
				if !link.on {
					tip(1)
				}
				switch {
				case tag == "img" && !link.on && !pre && atom == "":
					text.WriteString(attrs["alt"] + " " + attrs["title"])
				case tag == "audio":
					paragraphs.addOther(attrs["title"], "音频标题")
				case tag == "iframe":
					paragraphs.addOther(firstOf(attrs["src"], attrs["data-unsupported-src"]), "内嵌页面的地址")
				}
			}
			switch attrs["data-type"] {
			case "flip-grid-column":
				m.add(limParts, 1)
			case "flip-grid", "flow", "inline-math", "block-math", "inline-attachment", "block-attachment":
				m.add(limObjects, 1)
			}
			if attrs["data-node"] == "alert" {
				m.add(limParts, 1)
			}
			if link.on || pre || atom != "" || tt == xhtml.SelfClosingTagToken && unclosedTags[tag] {
				continue
			}
			if tag == "span" {
				paragraphs.addOther(attrs["data-tooltip"], "文字的提示")
				spans = append(spans, hasTip)
			}
			// what is not in a paragraph, and what is part of one
			shown, label, isAtom := "", "", true
			switch kind := attrs["data-type"]; {
			case attrs["data-tag"] == "attachment":
				shown, label = firstOf(attrs["data-title"], attrs["title"], attrs["aria-label"]), "附件名"
				if tag == "div" {
					paragraphs.addOther(attrs["data-size"], "附件大小")
				}
			case tag == "div" && kind == "flow":
				paragraphs.check(attrs["data-code"], kindCode, "流程图", "")
				m.add(limDrawn, utf16Length(attrs["data-code"]))
			case kind == "inline-math", kind == "block-math":
				shown, label = attrs["data-latex"], "公式"
				m.add(limDrawn, utf16Length(shown))
			case kind == "emoji":
				shown = attrs["data-name"]
			case kind == "upload-progress", kind == "inline-upload-progress":
				shown, label = attrs["data-file-name"], "文件名"
			default:
				isAtom = false
			}
			if isAtom && (tag == "span" || tag == "div") {
				tip(1)
				atom, atoms = tag, 1
				if tag == "span" {
					text.WriteString(shown)
				} else {
					paragraphs.addOther(shown, label)
				}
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
	cmIndented  = regexp.MustCompile(`(?: {5}|\t)[ \t]*$`)
	cmRule      = regexp.MustCompile(`^(?:-[ \t]*(?:-[ \t]*){2,}|_[ \t]*(?:_[ \t]*){2,}|\*[ \t]*(?:\*[ \t]*){2,})$`)
	cmDelimiter = regexp.MustCompile(`^\|? *:?-+:? *(?:\| *:?-+:? *)*\|? *$`)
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
	fence, language := "", ""
	var text, tables strings.Builder // all of it outside code; without `code` as well
	var lines []string               // of the paragraph or code being read
	columns, count := 0, 0           // of the table being read, 0 outside of one; tables
	row, margin := 0, ""             // of that table; the quote signs and spaces before its rows
	// where the text of the list item starts: code is 4 further in, not a table
	last, base, afterBlank, indented := "", 0, true, false
	inHTML := false
	end := func() {
		switch {
		case fence != "":
			code := strings.Join(lines, "\n")
			paragraphs.add(code, kindCode, "", "")
			if language == "mermaid" {
				m.add(limDrawn, utf16Length(code))
			}
		case len(lines) > 0 && !inHTML:
			paragraphs.addMarkdown(strings.Join(lines, "\n"), "")
			m.add(limBlocks, 1)
		}
		lines = nil
	}
	addRow := func(body string) {
		row++
		m.add(limBlocks, columns)
		for _, cell := range cellsOfRow(body) {
			paragraphs.addMarkdown(cell, cellPlace(count, row))
		}
	}
	endOfBlock := func() {
		end()
		columns, inHTML = 0, false
	}
	for i, line := range strings.Split(cmLineEnds.Replace(source), "\n") {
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
			language = strings.TrimSpace(rest)
			paragraphs.addOther(language, "代码语言")
			m.add(limParts, 1)
			m.add(limBlocks, 1)
			tables.WriteByte('\n')
			continue
		}
		paragraphs.over(limLine, maxContributeLine, utf16Length(line), line, kindText, fmt.Sprintf("源代码第 %d 行", i+1), "")
		prefix := cmPrefix.FindString(line)
		body := line[len(prefix):]
		if strings.TrimSpace(body) == "" {
			endOfBlock()
			afterBlank = true
			continue
		}
		wasIndented := indented
		indent := len(strings.ReplaceAll(prefix, "\t", "    "))
		if strings.TrimSpace(prefix) != "" {
			indented = cmIndented.MatchString(prefix)
			base = indent
		} else {
			if afterBlank {
				base = min(base, indent)
			}
			indented = indent >= base+4
		}
		afterBlank = false
		sameQuote := strings.Count(last, ">") == strings.Count(prefix, ">")
		last = prefix
		text.WriteString(line + "\n")
		if inHTML = inHTML || len(lines) == 0 && cmHTML.MatchString(body); inHTML {
			lines = append(lines, body)
			tables.WriteString(body + "\n")
			continue
		}
		if columns > 0 {
			if !cmNew.MatchString(line) && body[0] != '<' && !cmRule.MatchString(body) &&
				strings.TrimSpace(prefix) == strings.TrimSpace(margin) && len(prefix) < len(margin)+4 {
				addRow(body)
				tables.WriteString(withoutCodeSpans(body) + "\n")
				continue
			}
			columns = 0 // the table ends here
		}
		previous := ""
		if len(lines) > 0 {
			previous = lines[len(lines)-1]
		}
		if strings.Contains(previous, "|") && sameQuote && !wasIndented && !indented && cmDelimiter.MatchString(body) {
			if n := len(cellsOfRow(body)); n == len(cellsOfRow(previous)) {
				lines = lines[:len(lines)-1]
				end()
				count++
				columns, row, margin = n, 0, prefix
				m.atLeast(limColumns, columns, fmt.Sprintf("第 %d 张表格", count))
				addRow(previous)
				tables.WriteString(body + "\n")
				continue
			}
		}
		if cmNew.MatchString(line) {
			end()
		}
		if strings.HasPrefix(body, ":::alert") || cmHeading.MatchString(body) || previous != "" && cmUnderline.MatchString(body) {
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
	// written in HTML; what has a tooltip is only roughly counted, as the
	// **signs** that make several pieces of it are not
	if t := tables.String(); strings.Contains(asciiLower(t), "data-tooltip") {
		h := contributeMeasure{}
		scanContributeHTML(t, h)
		m.add(limTips, h[limTips].n)
	}
	if t := tables.String(); strings.Contains(asciiLower(t), "<table") {
		h := contributeMeasure{}
		scanContributeHTML(t, h)
		m.atLeast(limColumns, h[limColumns].n, h[limColumns].where)
		m.add(limBlocks, h[limBlocks].n)
	}
}

// cellsOfRow are the cells of a row of a table: \\| does not end one, the | at
// both ends may be left out.
func cellsOfRow(row string) []string {
	var cells []string
	from, escaped := 0, false
	row = strings.TrimSpace(row)
	for i := 0; i < len(row); i++ {
		if row[i] == '|' && !escaped {
			cells = append(cells, row[from:i])
			from = i + 1
		}
		escaped = row[i] == '\\' && !escaped
	}
	cells = append(cells, row[from:])
	if strings.TrimSpace(cells[0]) == "" {
		cells = cells[1:]
	}
	if n := len(cells); n > 0 && strings.TrimSpace(cells[n-1]) == "" {
		cells = cells[:n-1]
	}
	return cells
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
