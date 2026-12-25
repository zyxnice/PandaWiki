package rag

import (
	"bytes"
	"errors"
	"slices"
	"strconv"
	"strings"

	"github.com/JohannesKaufmann/dom"
	"github.com/JohannesKaufmann/html-to-markdown/v2/converter"
	"golang.org/x/net/html"
)

// What a published HTML document may be made of to be converted to Markdown:
// the parser and the converter need time and memory out of proportion for some
// structures. The costs are estimated before each step, at most in proportion
// to the length of the document. A conversion within the limits takes less
// than 2 seconds and 200 MB (html_limits_cost_test.go), and documents of any usual
// kind are far below them.
const (
	// elements inside each other, as for contributions
	maxHTMLDepth = 100
	// the same before parsing, where elements that are not closed properly
	// count too much
	maxHTMLOpen = 1000
	// bytes the parsed document takes
	maxHTMLMemory = 120 << 20
	// a table with its merged cells taken apart
	maxHTMLTableColumns = 1000
	maxHTMLTableCells   = 100_000
	// bytes written, counting again what each element around them copies
	maxHTMLWork = 64 << 20
	// steps of what is compared with everything else in its paragraph
	maxHTMLPairs = 1 << 28
)

// ErrTooComplex says that a document is not converted because of its structure.
var ErrTooComplex = errors.New("the structure of the document is too complex to convert")

// ParseHTML parses a document that is to be converted to Markdown, or returns
// ErrTooComplex.
func ParseHTML(body string) (*html.Node, error) {
	if !canParse(body) {
		return nil, ErrTooComplex
	}
	doc, err := html.Parse(strings.NewReader(body))
	if err != nil {
		return nil, err
	}
	var c conversionCost
	var p paragraphCost
	c.add(doc, 0, &p)
	c.endParagraph(&p)
	if c.over || c.pairs > maxHTMLPairs {
		return nil, ErrTooComplex
	}
	return doc, nil
}

// HTMLToMarkdown converts body with conv, or returns ErrTooComplex.
func HTMLToMarkdown(conv *converter.Converter, body string) (string, error) {
	doc, err := ParseHTML(body)
	if err != nil {
		return "", err
	}
	md, err := conv.ConvertNode(doc)
	return string(md), err
}

// indexMarkdown is what is indexed of body: Markdown, or only the text of a
// document that is too complex, so that it can still be found.
func indexMarkdown(conv *converter.Converter, body string) (string, error) {
	md, err := HTMLToMarkdown(conv, body)
	if errors.Is(err, ErrTooComplex) {
		return htmlText(body), nil
	}
	return md, err
}

func tagSet(names string) map[string]bool {
	m := make(map[string]bool)
	for _, n := range strings.Fields(names) {
		m[n] = true
	}
	return m
}

var (
	voidTags       = tagSet("area base basefont bgsound br col embed frame hr img input keygen link meta param source track wbr")
	formattingTags = tagSet("a b big code em font i nobr s small strike strong tt u")
	// closed by the end of what they are in
	impliedTags = tagSet("p li dd dt option optgroup rb rp rt rtc")
	cellTags    = tagSet("td th")
	rowTags     = tagSet("td th tr")
	tableTags   = tagSet("td th tr tbody thead tfoot caption colgroup")
	// a p ends where they start (tables are inside of it without a doctype)
	blockTags = tagSet("address article aside blockquote center details dialog dir div dl fieldset figcaption figure footer form " +
		"h1 h2 h3 h4 h5 h6 header hgroup li dd dt main menu nav ol p pre section summary ul")
	specialTags = tagSet("table td th tr tbody thead tfoot caption colgroup button select object template marquee applet")
	// whose content is not made of elements
	rawTags = tagSet("iframe noembed noframes noscript script style textarea title xmp")
	// in SVG and MathML: elements again
	svgTags     = tagSet("svg math")
	svgHTMLTags = tagSet("mi mo mn ms mtext annotation-xml foreignobject desc title span br hr img embed meta")
)

// openTags follows which elements are open. It may count some that are closed,
// never the other way: only what closes the innermost one is believed.
type openTags struct {
	names      []string
	formatting int
	svg        bool // in the elements of SVG or MathML
	// there was one before: nothing is closed implicitly in them, and where
	// they end is not certain
	strict bool
}

func (o *openTags) top() string {
	if len(o.names) == 0 {
		return ""
	}
	return o.names[len(o.names)-1]
}

func (o *openTags) pop() {
	if formattingTags[o.top()] {
		o.formatting--
	}
	o.names = o.names[:len(o.names)-1]
}

func (o *openTags) start(name string, selfClosing bool) {
	o.strict = o.strict || svgTags[name]
	if !o.strict {
		o.closeImplied(name)
	}
	wasSVG := o.svg
	switch {
	case svgTags[name]:
		o.svg = true
	case blockTags[name] || specialTags[name] || formattingTags[name] || svgHTMLTags[name]:
		o.svg = false
	}
	if (voidTags[name] && (!o.strict || svgHTMLTags[name])) || (selfClosing && o.svg) {
		if wasSVG && !o.svg {
			o.names = append(o.names, "") // not in the SVG again
		}
		return
	}
	o.names = append(o.names, name)
	if formattingTags[name] {
		o.formatting++
	}
}

// closeImplied closes what the start of name ends.
func (o *openTags) closeImplied(name string) {
	if blockTags[name] || tableTags[name] {
		for o.top() == "p" {
			o.pop()
		}
	}
	ends := func(tags map[string]bool) {
		for tags[o.top()] {
			o.pop()
		}
	}
	switch name {
	case "li":
		if o.top() == "li" {
			o.pop()
		}
	case "dd", "dt":
		if o.top() == "dd" || o.top() == "dt" {
			o.pop()
		}
	case "option":
		if o.top() == "option" {
			o.pop()
		}
	case "td", "th":
		ends(cellTags)
	case "tr":
		ends(rowTags)
	case "tbody", "thead", "tfoot", "caption", "colgroup":
		ends(tableTags)
	}
}

func (o *openTags) end(name string) {
	if o.svg && (blockTags[name] || name == "br") {
		o.svg = false
		o.names = append(o.names, "")
	}
	i := len(o.names) - 1
	if !o.strict && (blockTags[name] || specialTags[name]) {
		for i >= 0 && o.names[i] != name && (impliedTags[o.names[i]] || (tableTags[o.names[i]] && (name == "table" || tableTags[name]))) {
			i--
		}
	}
	if i >= 0 && o.names[i] == name {
		for len(o.names) > i {
			o.pop()
		}
		o.svg = o.svg && !svgTags[name] || svgTags[o.top()]
	}
}

// canParse tells whether parsing body is within the limits.
func canParse(body string) bool {
	z := html.NewTokenizer(strings.NewReader(body))
	var open openTags
	svg, raw := false, false // seen an SVG; the last tag was one of rawTags
	memory := 32 * len(body)
	for {
		kind := z.Next()
		switch kind {
		case html.ErrorToken:
			return true
		case html.TextToken, html.CommentToken:
			// The parser reads these as elements inside of SVG. No editor
			// writes them.
			if t := z.Raw(); svg && ((raw && bytes.IndexByte(t, '<') >= 0) || bytes.HasPrefix(t, []byte("<![CDATA["))) {
				return false
			}
			memory += 150
		case html.StartTagToken, html.SelfClosingTagToken, html.EndTagToken:
			b, more := z.TagName()
			name := string(b)
			svg = svg || svgTags[name] || name == "select"
			memory += 300
			for more {
				_, _, more = z.TagAttr()
				memory += 150
			}
			raw = false
			if kind == html.EndTagToken {
				open.end(name)
			} else {
				open.start(name, kind == html.SelfClosingTagToken)
				raw = rawTags[name]
				if svg && name == "plaintext" { // as above
					return false
				}
			}
			if !formattingTags[name] {
				memory += 300 * open.formatting // opened again in the next element
			}
		}
		if len(open.names) > maxHTMLOpen || memory > maxHTMLMemory {
			return false
		}
	}
}

// conversionCost estimates what converting a parsed document costs.
type conversionCost struct {
	work, pairs int
	code        int  // in how many pre and code elements
	heading     bool // in a heading, which is one line whatever is in it
	over        bool
}

// paragraphCost is about the text between two blocks, which becomes a line.
type paragraphCost struct {
	bytes, brackets int
	texts, joined   int // since the last line break: how many, and their bytes
}

func (c *conversionCost) endParagraph(p *paragraphCost) {
	c.endLine(p)
	c.pairs += p.bytes * p.brackets // the end of a link is looked for from each
	*p = paragraphCost{}
}

func (c *conversionCost) endLine(p *paragraphCost) {
	c.pairs += p.joined * p.texts / 8 // may become one text, piece by piece
	p.joined, p.texts = 0, 0
}

// openBrackets counts the brackets of s without an end, and the steps to look
// for the ends of the others.
func openBrackets(s string) (open, steps int) {
	last := 0
	for i := 0; i < len(s); i++ {
		if s[i] == '[' || s[i] == ']' {
			steps += open * (i - last)
			last = i
			if open++; s[i] == ']' {
				open = 0
			}
		}
	}
	return open, steps + open*(len(s)-last)
}

// attributes that may be written
var writtenAttrs = tagSet("href src alt title url data-url data-title data-code data-latex data-tooltip")

// ownSize is about how long n itself is as Markdown.
func ownSize(n *html.Node) (size, lines int) {
	if n.Type == html.TextNode {
		escaped := strings.Count(n.Data, "&") + strings.Count(n.Data, "<") + strings.Count(n.Data, ">")
		return len(n.Data) + 4*escaped, strings.Count(n.Data, "\n")
	}
	size = 8
	for _, a := range n.Attr {
		if writtenAttrs[a.Key] {
			size += len(a.Val)
			lines += strings.Count(a.Val, "\n") + strings.Count(a.Val, `\n`)
		}
	}
	return size, lines
}

// add adds n and what is in it, and returns about how long it is as Markdown.
func (c *conversionCost) add(n *html.Node, depth int, p *paragraphCost) (size, lines int) {
	if depth > maxHTMLDepth {
		c.over = true
	}
	if c.over {
		return 0, 0
	}
	size, lines = ownSize(n)
	p.bytes += size
	if n.Type == html.TextNode {
		p.texts++
		p.joined += len(n.Data)
		if c.code == 0 {
			open, steps := openBrackets(n.Data)
			p.brackets += open
			c.pairs += steps
		}
		return size, lines
	}
	block := (blockTags[n.Data] || n.Data == "table" || n.Data == "tr") && !c.heading
	heading := block && dom.NameIsHeading(n.Data)
	code := n.Data == "pre" || n.Data == "code"
	if block {
		c.endParagraph(p)
		lines += 2
	}
	if code {
		c.code++
	}
	c.heading = c.heading || heading
	if n.Data == "br" {
		lines++
		c.endLine(p)
	}
	for ch := n.FirstChild; ch != nil; ch = ch.NextSibling {
		s, l := c.add(ch, depth+1, p)
		size, lines = size+s, lines+l
	}
	if code {
		c.code--
	}
	c.heading = c.heading && !heading
	if block {
		c.endParagraph(p)
	}
	switch {
	case n.Data == "table":
		size = max(size, c.table(n))
	case n.Data == "li", n.Data == "blockquote", dom.GetAttributeOr(n, "data-node", "") == "alert": // each line is indented
		size += lines * (4 + len(dom.GetAttributeOr(n.Parent, "start", "")))
	}
	c.work += size
	c.over = c.over || c.work > maxHTMLWork || c.pairs > maxHTMLPairs
	return size, lines
}

type cellCost struct{ size, brackets int }

// table returns how long a table is when every row has all columns, each as
// wide as its longest cell, and a merged cell is repeated. It puts the copies
// where the converter does (plugin/table/utils.go).
func (c *conversionCost) table(table *html.Node) int {
	type copied struct {
		y, x int
		cellCost
	}
	var rows [][]cellCost
	var copies [][]copied
	cells, header := 0, -1
	for _, tr := range TableRows(table) {
		var row []cellCost
		var more []copied
		for td := tr.FirstChild; td != nil; td = td.NextSibling {
			if !cellTags[td.Data] {
				continue
			}
			if td.Data == "th" && header < 0 {
				header = len(rows)
			}
			across, down := span(td, "colspan"), span(td, "rowspan")
			if across > maxHTMLTableColumns || down > maxHTMLTableCells {
				c.over = true
				return 0
			}
			if cells += across * down; cells > maxHTMLTableCells {
				c.over = true
				return 0
			}
			cost := cellCost{size: 6}
			for n := range td.Descendants() {
				size, lines := ownSize(n)
				cost.size += size + 6*lines
				if n.Type == html.TextNode {
					open, _ := openBrackets(n.Data)
					cost.brackets += open
				}
			}
			for i := 1; i < across*down; i++ {
				more = append(more, copied{i / across, len(row) + i%across, cost})
			}
			row = append(row, cost)
		}
		rows, copies = append(rows, row), append(copies, more)
	}
	// the first row with a header cell comes first, or an empty one
	if header < 0 {
		rows, copies = slices.Insert(rows, 0, nil), slices.Insert(copies, 0, nil)
	} else {
		rows, copies = moveToFront(rows, header), moveToFront(copies, header)
	}
	for i := len(copies) - 1; i >= 0; i-- {
		for _, m := range copies[i] {
			for len(rows) <= i+m.y {
				rows = append(rows, nil)
			}
			row := rows[i+m.y]
			for len(row) < m.x {
				row = append(row, cellCost{})
			}
			if len(row) >= maxHTMLTableColumns {
				c.over = true
				return 0
			}
			rows[i+m.y] = slices.Insert(row, m.x, m.cellCost)
		}
	}
	var widths []int
	brackets := 0
	for _, row := range rows {
		for i, cell := range row {
			if i == len(widths) {
				widths = append(widths, 0)
			}
			widths[i] = max(widths[i], cell.size)
			brackets += cell.brackets
		}
	}
	width := 0
	for _, w := range widths {
		width += w
	}
	if len(widths) > maxHTMLTableColumns || len(widths)*len(rows) > maxHTMLTableCells {
		c.over = true
		return 0
	}
	c.pairs += brackets * width
	return width * len(rows)
}

func moveToFront[T any](s []T, i int) []T {
	v := s[i]
	return slices.Insert(slices.Delete(s, i, i+1), 0, v)
}

func span(td *html.Node, name string) int {
	n, err := strconv.Atoi(dom.GetAttributeOr(td, name, "1"))
	if errors.Is(err, strconv.ErrRange) {
		return maxHTMLTableCells + 1
	}
	return max(n, 1)
}

// TableRows returns the rows of table, without those of tables in its cells.
func TableRows(table *html.Node) []*html.Node {
	var rows []*html.Node
	for c := table.FirstChild; c != nil; c = c.NextSibling {
		switch c.Data {
		case "tr":
			rows = append(rows, c)
		case "tbody", "thead", "tfoot":
			rows = append(rows, TableRows(c)...)
		}
	}
	return rows
}

// htmlText returns the text of body, a line for each block, reading it once.
func htmlText(body string) string {
	z := html.NewTokenizer(strings.NewReader(body))
	var b strings.Builder
	raw := false
	write := func(s string) {
		for _, w := range strings.Fields(s) {
			b.WriteString(w)
			b.WriteByte(' ')
		}
	}
	for {
		switch kind := z.Next(); kind {
		case html.ErrorToken:
			return strings.TrimSpace(strings.ToValidUTF8(b.String(), ""))
		case html.TextToken:
			if !raw {
				write(string(z.Text()))
			}
		case html.StartTagToken, html.SelfClosingTagToken, html.EndTagToken:
			t := z.Token()
			raw = kind == html.StartTagToken && rawTags[t.Data]
			if blockTags[t.Data] || t.Data == "tr" || t.Data == "br" {
				b.WriteByte('\n')
			}
			for _, a := range t.Attr {
				if a.Key == "alt" || a.Key == "data-title" || a.Key == "data-code" {
					write(a.Val)
				}
			}
		}
	}
}
