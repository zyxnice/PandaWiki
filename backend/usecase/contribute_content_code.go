package usecase

import (
	"regexp"
	"slices"
	"strings"
)

// The code in a contributed Markdown body, which may name any tag or address.
//
// The editor reads Markdown with marked and with its own rules for lists,
// formulas and ::: containers, which differ from CommonMark in many ways.
// They are not followed here. The reader knows one plain way to write each
// kind of block: paragraphs and fences at the margin, code further in where no
// list is before it, quotes with ">" on every line, items with one space after
// the mark and all of their lines below the text. Anything else ends what it
// takes for code: up to the next empty line, or up to the end when something
// may go on over that.
// TestContributeMatchesEditor compares it with the editor.

const (
	contributeSpace = `[\s\v\pZ\x{FEFF}]` // white space to JavaScript
	// the start of a list item, and of an item of the editor's own lists
	contributeMark = contributeSpace + `*(?:[-*+]|\d+[.)])(?:` + contributeSpace + `|$)`
	contributeOwn  = contributeSpace + `*(?:\d+\.|[-*+]` + contributeSpace + `+\[[ xX]\])(?:` + contributeSpace + `|$)`
	// a tag, an address in <>, the lines of a container or of a ::: block without content
	contributeTag       = "</?[A-Za-z][\\w:-]*(?:[ \t]+[^\\s\"'=<>/`]+(?:=(?:\"[^\"\n]*\"|'[^'\n]*'|[^\\s\"'=<>`]+))?)*[ \t]*/?>"
	contributeAuto      = "<(?:https?://[^\\s<>`\"'\\\\]+|[\\w.+-]+@[\\w.-]+)>"
	contributeContainer = `(?m:^:::(?:(?:alert|details|detailsSummary|detailsContent)?(?: \{[^{}\n]*\})?|[\w-]+(?: \{[^{}\n]*\})? :::) *$)`
)

var (
	contributeListItem = regexp.MustCompile(`^((?:[-*+]|\d{1,9}([.)])) )(?:(\[)[ xX]\] )?(.*)$`)
	contributeStarts   = regexp.MustCompile(`^(?:[-*+]|1[.)]) `) // an item right under a line of text
	contributeQuote    = regexp.MustCompile(`^>[ \t]?`)
	contributeIndented = regexp.MustCompile(`^(?:(?: {4}|\t).*(?:\n|$))+$`)
	contributeOwnItem  = regexp.MustCompile(`(?m)^` + contributeOwn)
	// text of an item that starts another block, and text with a line that may
	// do so (the editor's own lists also start after its first character, and
	// in a list one more to the right goes on over an empty line)
	contributeOddItem = regexp.MustCompile("^(?:$|" + contributeSpace + "|" + contributeMark + "|>|```|~~~|:::)")
	contributeOddText = regexp.MustCompile(`(?m)^(?:[ \t]|` + contributeSpace + `*(?:[<>]|` + contributeMark + `|[^\n#]?` + contributeOwn + `|#(?:\d+\.|[-*+])))|\$\$`)

	// what goes on over an empty line: an HTML block, a formula, a fence, a
	// container or a definition that is not complete on its line, an item that
	// is taken for one until its indentation makes it code
	contributeComplete = regexp.MustCompile(`(<(?i:script|pre|style|textarea)\b)|<!--(?:[^<>\n-]|-+[^<>!\n-])+-->|\$\$[^$\n]+\$\$|` + contributeAuto + `|` + strings.ReplaceAll(contributeTag, "[ \t]", `\s`) + `|` + contributeContainer)
	contributeGoesOn   = regexp.MustCompile("(?im)<[a-z/!?]|\\$\\$|```|~~~|:::|^" + contributeSpace + "*\\[[^\\]\n]*(?:$|\\\\|\\]:)|\n(?: {4}| *\t)" + contributeOwn)
	contributeAttrs    = regexp.MustCompile(`(?m)^` + contributeSpace + `*\{`)
	contributeBlock    = regexp.MustCompile(`:::[^\S\n]*([^\s:{}]*)`)
	// a paragraph that is a comment, a formula, or definitions
	contributeWhole       = regexp.MustCompile(`^(?:<!--(?:[^>-]|-[^>-])(?:[^-]|-+[^>!-])*-->|\$\$[^$]+\$\$) *$`)
	contributeDefinitions = regexp.MustCompile(`^(?:\[[^\[\]\\\n]+\]: *[^\s"'(<\\]\S*(?: +[^\s"'(<\\]\S*)*(?: +"[^"\\\n]*")? *(?:\n|$))+$`)

	// inline code that a definition, a formula or a list would cut (and a
	// table, when a line like this is somewhere)
	contributeBadCode = regexp.MustCompile(`\]:|\$\$|^` + contributeOwn)
	contributeTable   = regexp.MustCompile(`(?m)^[\s>|:-]*(?:-[\s>|:-]*[|:]|[|:][\s>|:-]*-)[\s>|:-]*$`)
	// a link or a word in brackets, a line break, an address, a line of a container
	contributeLink  = regexp.MustCompile("(^|[^!\\]])\\[(?:([^\\[\\]\\\\<]*)\\]\\([^\\s()\\\\<`]*\\)|[^\\[\\]\\\\<$~^=+:`]*\\]([^\\[(:]|$))")
	contributeInert = regexp.MustCompile(`(\S)<br ?/?>|` + contributeAuto + `|` + contributeContainer)
	// what may take a part of the code after it: a tag, an escape, brackets, a
	// tilde or an address next to it, a "<" up to a ">" in the code
	contributeNotPlain = regexp.MustCompile("(?i)<[a-z/!?]|[\\\\\\[\\]\\x00]|:::|~`|`~|(?://|www\\.|@)[^\\s`]*`")
	contributeOver     = regexp.MustCompile("<[^<>`]*`[^<>]*>")
)

// contributeReader reads a body: the lines, split into what lists and quotes
// take of them and the rest.
type contributeReader struct {
	head, text []string
	flows      map[string]string // flowcharts, taken out like code
	table      bool              // there is one
	container  bool              // there was a ::: block
	summary    bool              // in one whose lines are all read as one
}

// contributeLevel is where blocks stand: how deep, and whether in a list and
// in an ordered one, whose lines the editor moves: it cuts two characters off
// them, and all spaces off the first.
type contributeLevel struct {
	depth         int
	list, ordered bool
}

// contributeCode returns src without the code that the editor is sure to show
// as code, and the flowcharts among it.
func contributeCode(src string) (string, map[string]string) {
	c := &contributeReader{text: strings.Split(src, "\n"), flows: map[string]string{}, table: contributeTable.MatchString(src)}
	c.head = make([]string, len(c.text))
	if !strings.ContainsAny(src, "\u2028\u2029") { // the end of a line to some rules
		c.blocks(0, len(c.text), contributeLevel{})
	}
	for i := range c.text {
		c.text[i] = c.head[i] + c.text[i]
	}
	return strings.Join(c.text, "\n"), c.flows
}

// blocks reads the lines up to to. It returns whether the editor may cut the
// start of lines after them: its own lists take a fixed number of characters
// off every indented line up to the next item.
func (c *contributeReader) blocks(from, to int, in contributeLevel) (cuts bool) {
	sure := true      // a block starts at from, the first line not read yet
	under := false    // a list item ends right before it
	plain := !in.list // the last block is no list
	mixed := false    // it is one, not only of tasks
	only := ""        // the kind of item that is not cut
	if in.depth > 20 {
		return true
	}
	for k := from; k <= to; k++ {
		if k == to || contributeBlank(c.text[k]) {
			if code := strings.Join(c.text[from:k], "\n"); plain && contributeIndented.MatchString(code) && !contributeOwnItem.MatchString(code) {
				clear(c.text[from:k])
				from = k
			}
			goesOn, odd := c.paragraph(from, k, sure)
			if goesOn || in.list && (odd || !sure) {
				return true
			}
			if from < k {
				plain, mixed = sure && !odd && !in.list, !sure || odd
			}
			from, sure, under = k+1, true, false
			continue
		}
		l, kind := c.text[k], ""
		item := contributeListItem.FindStringSubmatch(l)
		switch {
		case mdFenceOpen(l) != "", l[0] == '>':
			kind = l[:1]
		case item != nil && item[2] == ".":
			kind = "."
		case item != nil:
			kind = "-" + item[3]
		}
		if only != "" && kind != only {
			return true
		}
		// a list may take an indented line after it
		if sure = sure && (from < k || strings.TrimLeftFunc(l, jsSpace) == l) && (kind != "" || !under); !sure || kind == "" {
			continue
		}
		goesOn, odd := c.paragraph(from, k, true)
		if goesOn {
			return true
		}
		// (the editor drops the line right after the end of a container)
		if odd || from < k && strings.HasPrefix(c.text[k-1], ":::") || kind == ">" && (in.list || under) ||
			item != nil && (contributeOddItem.MatchString(item[4]) || from < k && !contributeStarts.MatchString(l)) {
			from, sure = k, false
			continue
		}
		end := k + 1
		switch {
		case kind == ">":
			for end < to && strings.HasPrefix(c.text[end], ">") {
				end++
			}
			if end < to && !contributeBlank(c.text[end]) {
				sure = false
				continue
			}
			for i := k; i < end; i++ {
				c.cut(i, len(contributeQuote.FindString(c.text[i])))
			}
			c.blocks(k, end, contributeLevel{depth: in.depth + 1})
		case item == nil:
			if end = c.fence(k, to, in.ordered); end == 0 {
				return true
			}
		default:
			margin, most := 0, len(item[1]) // further in, the editor may not see a fence
			if !in.ordered {
				most += 3
			}
			if kind == "." {
				most = min(most, 5)
			} else if kind != "-" && mixed { // its lines stay as they are
				most = min(most, 3)
			}
			for j := end; j < to; j++ {
				if contributeBlank(c.text[j]) {
					continue
				}
				spaces := len(c.text[j]) - len(strings.TrimLeft(c.text[j], " "))
				if spaces < len(item[1]) {
					break
				}
				if end == k+1 || spaces < margin {
					margin = spaces
				}
				end = j + 1
			}
			if margin > most {
				return true
			}
			c.cut(k, len(l)-len(item[4]))
			for i := k + 1; i < end; i++ {
				c.cut(i, margin)
			}
			switch cut := c.blocks(k, end, contributeLevel{in.depth + 1, true, in.ordered || kind == "."}); {
			case !in.list: // the next item is at the margin
			case kind == "." || in.ordered && cut:
				only, cuts = ".", true
			case kind != "-":
				only = kind
			}
		}
		under, plain, mixed = item != nil, item == nil && !in.list, item != nil && (mixed || kind == "-")
		k, from = end-1, end
	}
	return cuts
}

// contributeBlank: (a paragraph goes on over a line with a tab)
func contributeBlank(l string) bool { return strings.Trim(l, " ") == "" }

func (c *contributeReader) cut(i, n int) {
	n = min(n, len(c.text[i]))
	c.head[i], c.text[i] = c.head[i]+c.text[i][:n], c.text[i][n:]
}

// fence takes out the fenced block that line k opens and returns the line
// after it, 0 when it is not plain: no line in it starts with a fence, or
// could start an item of the ordered list it may be in. In a container it may
// also be read as inline code, which "~~~" is not.
func (c *contributeReader) fence(k, to int, ordered bool) int {
	fence := mdFenceOpen(c.text[k])
	for j := k + 1; j < to && !c.summary; j++ {
		l := c.text[j]
		if strings.TrimRight(l, " ") == fence {
			if contributeFlowFence(c.text[k]) {
				c.flows["md:"+strings.Join(c.text[k:j], "\n")] = "流程图"
				c.text[k] = fence
			}
			clear(c.text[k+1 : j])
			return j + 1
		}
		if strings.HasPrefix(strings.TrimSpace(l), fence) || ordered && contributeOwnItem.MatchString(l) ||
			c.container && (fence[0] == '~' || strings.Contains(l, fence) || strings.Contains(l, ":::")) {
			break
		}
	}
	return 0
}

// paragraph reads other text (also a heading or a table) and takes out its
// inline code if a block starts there (sure). It returns whether something in
// it goes on over an empty line, and whether another block starts in it.
func (c *contributeReader) paragraph(from, to int, sure bool) (goesOn, odd bool) {
	text := strings.Join(c.text[from:to], "\n")
	for _, m := range contributeBlock.FindAllStringSubmatch(text, -1) {
		if c.summary && m[1] != "" {
			return true, true
		}
		c.container, c.summary = true, m[1] == "detailsSummary"
	}
	if sure && contributeWhole.MatchString(text) && !strings.Contains(text, ":::") {
		return false, false
	}
	odd = contributeOddText.MatchString(text)
	if contributeDefinitions.MatchString(text) {
		text = strings.ReplaceAll(text, "]:", "]")
	} else if code, ok := c.inline(text); ok && sure && !odd && !c.summary {
		copy(c.text[from:to], strings.Split(code, "\n"))
		text = code
	}
	text = contributeComplete.ReplaceAllString(text, "$1")
	return contributeGoesOn.MatchString(text) || c.container && contributeAttrs.MatchString(text), odd
}

// inline takes the inline code out of a paragraph; false when the
// editor may see other code than between the backticks of each line.
func (c *contributeReader) inline(text string) (string, bool) {
	lines := strings.Split(text, "\n")
	for i, l := range lines {
		parts := strings.Split(l, "`")
		for j := 1; j < len(parts); j += 2 {
			if j == len(parts)-1 || parts[j] == "" || contributeBadCode.MatchString(parts[j]) || c.table && strings.Contains(parts[j], "|") {
				return "", false
			}
			parts[j] = "x"
		}
		lines[i] = strings.Join(parts, "`")
	}
	code := strings.Join(lines, "\n")
	plain := contributeInert.ReplaceAllString(code, "$1")
	for range 2 { // links next to each other overlap
		plain = contributeLink.ReplaceAllString(plain, "${1}x$2$3")
	}
	// marks in pairs: one alone does nothing
	pair := slices.ContainsFunc([]string{"$", "~", "^", "==", "++"}, func(mark string) bool {
		return strings.Contains(plain, mark) && strings.Count(text, mark) > 1
	})
	return code, !pair && !contributeNotPlain.MatchString(plain) && !(strings.Contains(plain, "<") && contributeOver.MatchString(text))
}
