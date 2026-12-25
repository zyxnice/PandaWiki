package rag

import (
	"bytes"
	"context"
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
	// open elements the parser looks at, for all tags
	maxHTMLSteps = 1 << 25
	// bytes it copies to join texts with tags between them that it ignores
	maxHTMLJoined = 4 << 30
	// attributes of an element, which the parser compares with each other
	maxHTMLAttrs = 1000
	// what is converted, each time it is (countConverted)
	maxHTMLConverted = 32 << 20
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
// ErrTooComplex. CheckHTML has to be asked as well before the conversion.
func ParseHTML(body string) (*html.Node, error) {
	if !canParse(body) {
		return nil, ErrTooComplex
	}
	doc, err := html.Parse(strings.NewReader(body))
	if err != nil {
		return nil, err
	}
	if deeper(doc, maxHTMLDepth) {
		return nil, ErrTooComplex
	}
	return doc, nil
}

func deeper(n *html.Node, than int) bool {
	for c := n.FirstChild; c != nil; c = c.NextSibling {
		if than == 0 || deeper(c, than-1) {
			return true
		}
	}
	return false
}

// CheckHTML returns ErrTooComplex when converting doc, as it is given to the
// converter, is over the limits. alignTables: the converter makes the columns
// of a table as wide as their longest cell, and repeats merged cells.
func CheckHTML(doc *html.Node, alignTables bool) error {
	c := conversionCost{alignTables: alignTables, cells: make(map[*html.Node]cellCost)}
	var p paragraphCost
	c.add(doc, &p)
	c.endParagraph(&p)
	if c.over || c.pairs > maxHTMLPairs {
		return ErrTooComplex
	}
	return nil
}

type convertedKey struct{}

// countConverted stops a conversion by ConvertHTML when more is converted than
// any document has that CheckHTML allows, because something is converted again
// and again, or when the caller does not wait for it any more. It has to be the
// first renderer of a converter.
func countConverted(ctx converter.Context, _ converter.Writer, n *html.Node) converter.RenderStatus {
	left, ok := ctx.Value(convertedKey{}).(*int)
	if !ok {
		return converter.RenderTryNext
	}
	*left -= 100
	for _, a := range n.Attr {
		*left -= len(a.Val)
	}
	text := n.ChildNodes()
	if codeTags[n.Data] || dom.GetAttributeOr(n, "data-type", "") == "taskList" { // written at once
		text = n.Descendants()
	}
	for c := range text {
		if c.Type == html.TextNode {
			*left -= len(c.Data)
		}
	}
	if *left < 0 || ctx.Err() != nil {
		return converter.RenderSuccess // without what is in it
	}
	return converter.RenderTryNext
}

// ConvertHTML converts doc, for which CheckHTML has been asked, with conv, one
// of NewHTML2MDConverter. The error is ErrTooComplex or that of ctx.
func ConvertHTML(ctx context.Context, conv *converter.Converter, doc *html.Node) (string, error) {
	return convertHTML(ctx, conv, doc, maxHTMLConverted)
}

func convertHTML(ctx context.Context, conv *converter.Converter, doc *html.Node, left int) (string, error) {
	md, err := conv.ConvertNode(doc, converter.WithContext(context.WithValue(ctx, convertedKey{}, &left)))
	if err == nil {
		err = ctx.Err()
	}
	if err == nil && left < 0 {
		err = ErrTooComplex
	}
	if err != nil {
		return "", err
	}
	return string(md), nil
}

// HTMLToMarkdown converts body with conv, or returns ErrTooComplex.
func HTMLToMarkdown(ctx context.Context, conv *converter.Converter, body string) (string, error) {
	doc, err := ParseHTML(body)
	if err == nil {
		err = CheckHTML(doc, true)
	}
	if err != nil {
		return "", err
	}
	return ConvertHTML(ctx, conv, doc)
}

// indexMarkdown is what is indexed of body: Markdown, or only the text of a
// document that is too complex, so that it can still be found.
func indexMarkdown(ctx context.Context, conv *converter.Converter, body string) (string, error) {
	md, err := HTMLToMarkdown(ctx, conv, body)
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
	// always make an element, which divides the text around it
	dividingTags = tagSet("p div ul ol li blockquote h1 h2 h3 h4 h5 h6 pre br img span code b strong i em s u a")
	// in SVG and MathML: elements again
	svgTags     = tagSet("svg math")
	svgHTMLTags = tagSet("mi mo mn ms mtext annotation-xml foreignobject desc title span br hr img embed meta")
)

// openTags follows which elements are open. It may count some that are closed,
// never the other way: only what closes the innermost one is believed.
type openTags struct {
	names   []string
	formats []int // of formattingTags: the bytes of a copy
	copies  int   // their sum
	svg     bool  // in the elements of SVG or MathML
	// there was one before: nothing is closed implicitly in them, and where
	// they end is not certain
	strict bool
}

func (o *openTags) copy() openTags {
	c := *o
	c.names, c.formats = slices.Clone(o.names), slices.Clone(o.formats)
	return c
}

func (o *openTags) top() string {
	if len(o.names) == 0 {
		return ""
	}
	return o.names[len(o.names)-1]
}

func (o *openTags) pop() {
	if formattingTags[o.top()] {
		o.copies -= o.formats[len(o.formats)-1]
		o.formats = o.formats[:len(o.formats)-1]
	}
	o.names = o.names[:len(o.names)-1]
}

func (o *openTags) start(name string, selfClosing bool, attrs int) {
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
		o.formats = append(o.formats, 300+64*attrs)
		o.copies += 300 + 64*attrs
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

// icon follows an SVG that has nothing in it but its own elements, each closed
// where it should be: only then it is certain where it ends.
type icon struct {
	names  []string // open in it, itself first
	before openTags
}

var iconTexts = tagSet("title desc style")

// tag tells whether the icon goes on, or else whether it has ended well.
func (i *icon) tag(name string, kind html.TokenType) (goesOn, ended bool) {
	last := len(i.names) - 1
	switch {
	case kind == html.EndTagToken:
		if i.names[last] != name {
			return false, false
		}
		i.names = i.names[:last]
		return last > 0, last == 0
	case !iconTexts[name] && (svgTags[name] || blockTags[name] || formattingTags[name] || specialTags[name] || rawTags[name] || voidTags[name] || svgHTMLTags[name]):
		return false, false
	case kind == html.StartTagToken:
		i.names = append(i.names, name)
	}
	return true, false
}

// canParse tells whether parsing body is within the limits.
func canParse(body string) bool {
	z := html.NewTokenizer(strings.NewReader(body))
	var open openTags
	svg, raw := false, false // in an SVG or uncertain; the last tag was one of rawTags
	var in *icon
	roots := make(map[string]int) // html and body with attributes, which are added to the first
	memory := 32 * len(body)
	steps, text, joined := 0, 0, 0
	divides := true // no select or frameset yet, in which tags are ignored
	table := false  // certainly in one, where cells are not ignored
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
			text += len(z.Raw())
			joined += text
		case html.StartTagToken, html.SelfClosingTagToken, html.EndTagToken:
			b, more := z.TagName()
			name := string(b)
			var ended bool
			switch {
			case in != nil:
				goesOn := false
				if goesOn, ended = in.tag(name, kind); !goesOn && !ended {
					in = nil
				}
			case name == "svg" && kind == html.StartTagToken && !svg:
				in = &icon{names: []string{name}, before: open.copy()}
			case name == "svg" && kind == html.SelfClosingTagToken && !svg:
				in, ended = &icon{before: open.copy()}, true
			}
			svg = svg || svgTags[name] || name == "select"
			memory += 300
			steps += len(open.names)
			divides = divides && name != "frameset" && name != "select"
			if name == "table" || name == "template" {
				table = name == "table" && kind != html.EndTagToken
			}
			if divides && !svg && kind != html.EndTagToken && (dividingTags[name] || (table && cellTags[name])) {
				text = 0
			}
			attrs := 0
			for more {
				_, _, more = z.TagAttr()
				memory += 150
				attrs++
			}
			if attrs > maxHTMLAttrs {
				return false
			}
			if attrs > 0 && kind != html.EndTagToken {
				if name == "html" || name == "body" {
					if roots[name]++; roots[name] > 1 {
						return false
					}
				}
				if formattingTags[name] { // compared with those of each that is open
					steps += len(open.formats) * attrs * attrs
				}
			}
			if !formattingTags[name] || (kind == html.EndTagToken && open.top() != name) {
				memory += open.copies // opened again in the next element
			}
			raw = false
			if kind == html.EndTagToken {
				open.end(name)
			} else {
				open.start(name, kind == html.SelfClosingTagToken, attrs)
				raw = rawTags[name]
				if svg && name == "plaintext" { // as above
					return false
				}
			}
			if ended {
				open, svg, in = in.before, false, nil
			}
		}
		if len(open.names) > maxHTMLOpen || memory > maxHTMLMemory || steps > maxHTMLSteps || joined > maxHTMLJoined {
			return false
		}
	}
}

// conversionCost estimates what converting a parsed document costs. It follows
// what the converter does with each element (html-to-markdown v2.3.3).
type conversionCost struct {
	alignTables bool
	work, pairs int
	brackets    int  // see openBrackets
	code        int  // in how many pre and code elements
	inline      int  // in how many of inlineTags
	heading     bool // in a heading, which is one line whatever is in it
	over        bool
	cells       map[*html.Node]cellCost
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

var (
	// attributes that may be written; those of code: its language
	writtenAttrs = tagSet("href src alt title url md data-url data-title data-code")
	codeTags     = tagSet("pre code var samp kbd tt")
	// in these, lists, quotes and code are part of the line
	inlineTags  = tagSet("a b strong i em code")
	inlineLists = tagSet("ul ol li blockquote pre hr")
	// written at both ends of each line; headings are when they are in a line
	lineTags = tagSet("a b strong i em s del strike h1 h2 h3 h4 h5 h6")
	// taken out first, which joins the texts around them
	removedTags = tagSet("#comment head script style link meta iframe noscript input textarea")
)

// written is how long s may be when it is written: some characters are
// escaped, more in addresses.
func written(s string, more int) int {
	size := len(s)
	for i := 0; i < len(s); i++ {
		switch c := s[i]; {
		case c == '&' || c == '<' || c == '>':
			size += 4
		case c == '`' || c == '\n': // a fence is longer than those in it
			size += 2
		case c > ' ' && c < '0' || c > '9' && c < 'A' || c > 'Z' && c < 'a' || c > 'z' && c < 0x7f:
			size += max(1, more)
		case c <= ' ' || c >= 0x7f:
			size += more
		}
	}
	return size
}

// ownSize is about how long n itself is as Markdown.
func ownSize(n *html.Node) (size, lines int) {
	if n.Type == html.TextNode {
		return written(n.Data, 0), strings.Count(n.Data, "\n")
	}
	size = 12
	for _, a := range n.Attr {
		if writtenAttrs[a.Key] || (a.Key == "class" && codeTags[n.Data]) {
			size += written(a.Val, 2)
			lines += strings.Count(a.Val, "\n") + strings.Count(a.Val, `\n`)
		}
	}
	return size, lines
}

// add adds n and what is in it, and returns about how long it is as Markdown.
func (c *conversionCost) add(n *html.Node, p *paragraphCost) (size, lines int) {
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
			c.brackets += open
			c.pairs += steps
		}
		return size, lines
	}
	name := dom.NodeName(n)
	block := dom.NameIsBlockNode(name) || name == "tr"
	// Whether it ends the line; if that is not certain, not.
	ends := block && !c.heading && (c.inline == 0 || !inlineLists[name])
	heading := ends && dom.NameIsHeading(name)
	code := name == "pre" || name == "code"
	if block {
		lines += 2
	}
	if removedTags[name] {
		p = &paragraphCost{} // what is in it does not end the line outside
		defer c.endParagraph(p)
	}
	if ends {
		c.endParagraph(p)
	}
	if code {
		c.code++
	}
	if inlineTags[name] {
		c.inline++
	}
	c.heading = c.heading || heading
	if name == "br" {
		lines++
		c.endLine(p)
	}
	children, brackets := 0, c.brackets
	for ch := n.FirstChild; ch != nil; ch = ch.NextSibling {
		s, l := c.add(ch, p)
		size, lines = size+s, lines+l
		children++
	}
	if code {
		c.code--
	}
	if inlineTags[name] {
		c.inline--
	}
	c.heading = c.heading && !heading
	if ends {
		c.endParagraph(p)
	}
	switch {
	case cellTags[name]:
		c.cells[n] = cellCost{size + 8*lines, c.brackets - brackets} // <br /> for each
	case name == "table":
		size = max(size, c.table(n))
	case name == "ul": // each line is indented, whatever it is in
		size += 4 * lines
	case name == "ol": // as wide as the longest number
		size += lines * (4 + max(len(strconv.Itoa(children)), min(20, len(dom.GetAttributeOr(n, "start", "")))))
	case name == "blockquote" || lineTags[name]:
		size += 4 * lines
	}
	c.work += size
	c.over = c.over || c.work > maxHTMLWork || c.pairs > maxHTMLPairs
	return size, lines
}

type cellCost struct{ size, brackets int }

type copiedCell struct {
	y, x int
	cellCost
}

type tableRow struct {
	cells  []cellCost
	copies []copiedCell
}

// tableRows returns the rows of table as the converter finds them, the header
// first: what is in SVG or a template may have rows and cells in a cell. A
// table with another one in it is not written as one, that is not looked into.
func (c *conversionCost) tableRows(table *html.Node) []*tableRow {
	named := func(name string) func(*html.Node) bool {
		return func(n *html.Node) bool { return dom.NodeName(n) == name }
	}
	var header *html.Node
	if head := dom.FindFirstNode(table, named("thead")); head != nil {
		header = dom.FindFirstNode(head, named("tr"))
	}
	if header == nil {
		if th := dom.FindFirstNode(table, named("th")); th != nil {
			header = th.Parent
		}
	}
	rows, count := []*tableRow{{}}, 0 // the first is empty without a header
	var find func(n *html.Node, in []*tableRow)
	find = func(n *html.Node, in []*tableRow) {
		for ch := n.FirstChild; ch != nil && !c.over; ch = ch.NextSibling {
			name, in := dom.NodeName(ch), in
			if name == "table" {
				continue
			}
			if ch == header {
				in = append(slices.Clip(in), rows[0])
			} else if name == "tr" {
				rows = append(rows, &tableRow{})
				in = append(slices.Clip(in), rows[len(rows)-1])
			}
			if cellTags[name] {
				across, down := span(ch, "colspan"), span(ch, "rowspan")
				for _, row := range in {
					if across > maxHTMLTableColumns || down > maxHTMLTableCells || count+across*down > maxHTMLTableCells {
						c.over = true
						return
					}
					count += across * down
					x := len(row.cells)
					for i := 1; i < across*down; i++ {
						row.copies = append(row.copies, copiedCell{i / across, x + i%across, c.cells[ch]})
					}
					row.cells = append(row.cells, c.cells[ch])
				}
			}
			find(ch, in)
		}
	}
	find(table, nil)
	return rows
}

// table returns how long a table is when every row has all columns, and a
// merged cell is repeated; with alignTables, each column is as wide as its
// longest cell. It puts the copies where the converter does
// (plugin/table/utils.go).
func (c *conversionCost) table(table *html.Node) int {
	rows := c.tableRows(table)
	for i := len(rows) - 1; i >= 0 && !c.over; i-- {
		for _, m := range rows[i].copies {
			for len(rows) <= i+m.y {
				rows = append(rows, &tableRow{})
			}
			row := rows[i+m.y]
			for len(row.cells) < m.x {
				row.cells = append(row.cells, cellCost{})
			}
			if len(row.cells) >= maxHTMLTableColumns {
				c.over = true
				break
			}
			row.cells = slices.Insert(row.cells, m.x, m.cellCost)
		}
	}
	if c.over {
		return 0
	}
	var widths []int
	brackets, size := 0, 0
	for _, row := range rows {
		for i, cell := range row.cells {
			if i == len(widths) {
				widths = append(widths, 0)
			}
			widths[i] = max(widths[i], cell.size)
			brackets += cell.brackets
			size += cell.size
		}
	}
	if len(widths) > maxHTMLTableColumns || len(widths)*len(rows) > maxHTMLTableCells {
		c.over = true
		return 0
	}
	if !c.alignTables {
		return size + 6*len(widths)*len(rows)
	}
	width := 0
	for _, w := range widths {
		width += w
	}
	c.pairs += brackets * width
	return width * len(rows)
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
		switch dom.NodeName(c) {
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
