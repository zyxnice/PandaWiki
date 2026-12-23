package usecase

import (
	"regexp"
	"strconv"
	"strings"
)

// Flowcharts in the body of a contribution.
//
// Mermaid puts a style sheet into the drawing, and a style sheet counts for
// the whole page it is on: text that reaches it can cover the page or load
// an address. What reaches it is the configuration (theme variables, fonts,
// themeCSS), the style statements and, in a class diagram, the names of the
// classes. A drawing also loads the images named in its labels and in
// @{...}. Only what is known to do neither is accepted; everything else
// must already be in the original.
//
// The code is read the way mermaid (11.12) reads it: its line breaks,
// comments and entities, and statements that start in the middle of a line
// or go on over several.

const (
	// contributeMaxStatements: a body whose flowcharts have more style
	// statements and @{...} than this is refused (each is looked at on its
	// own)
	contributeMaxStatements = 4000
	// contributeMaxStatement: the longest one accepted, in bytes
	contributeMaxStatement = 4 << 10

	mermaidThemes = `(?:default|base|dark|forest|neutral)`
	// a key: value of @{...}. The keys cannot be spelled with escapes (an
	// image would go unnoticed), and a value cannot hold what ends it
	// earlier for mermaid.
	mermaidPair = `["']?(?:shape|label|icon|form|pos|img|constraint|w|h|animate|animation|curve|assigned|ticket|priority|type|alias)["']? *: *` +
		`(?:"(?:[^"\\]|\\[^"])*"|'[^'"}]*'|(?:[^\s"'{}\[\],#&*!|>%@` + "`" + `?\\:]|:[^\s"'{}\[\],])(?:[^"'{}\[\],#\\\n:]|:[^\s"'{}\[\],])*)`
)

var (
	// how mermaid spells line breaks, and the placeholders it turns back
	// into entities once the drawing is finished
	mermaidSpelling = strings.NewReplacer("\r\n", "\n", "\r", "\n", "ﬂ°°", "&#", "ﬂ°", "&", "¶ß", ";")

	// the front matter: up to the first line of three dashes
	mermaidFrontMatter   = regexp.MustCompile(`(?s)^---.*?(?:\n--- *(?:\n|$)|$)`)
	mermaidFrontMatterOK = regexp.MustCompile(`^--- *\n(?:title:[^\n]*\n|config: *\n| +theme: *["']?` + mermaidThemes + `["']? *\n)+--- *(?:\n|$)`)
	// a directive, which mermaid also reads unclosed
	mermaidDirective   = regexp.MustCompile(`(?s)%%\{.*?(?:\}%%|$)`)
	mermaidDirectiveOK = regexp.MustCompile(`%%\{\s*init(?:ialize)?\s*:\s*\{\s*["']theme["']\s*:\s*["']` + mermaidThemes + `["']\s*\}\s*\}%%`)
	mermaidComment     = regexp.MustCompile(`(?m)^\s*%%[^\n]*\n?`)

	// what loads an address in CSS besides url()
	contributeStyleLoad = regexp.MustCompile(`(?i)(?:image-set|cross-fade)\(|\b(?:image|src)\(\s*["']|@import|@font-face`)
	// what a flowchart loads besides HTML and Markdown images in its
	// labels: an image shape (img: "address") or a style with url()
	contributeMermaidImage = regexp.MustCompile(`(?i)\bimg["']?\s*:["'\s]*([^"'\s,}]+)|\burl\(["'\s]*([^"'\s)#][^"'\s)]*)`)
	cssEscape              = regexp.MustCompile(`\\(?:([0-9A-Fa-f]{1,6})\s?|([^\n]))`)

	mermaidMeta     = regexp.MustCompile(`^@\{\s*(?:` + mermaidPair + `(?: *[,\n]\s*` + mermaidPair + `)*\s*,?\s*)?\}`)
	mermaidMetaPair = regexp.MustCompile(mermaidPair)

	// the statements that set styles: classDef NAMES STYLES, style NODES
	// STYLES, linkStyle NUMBERS STYLES, todayMarker STYLES
	mermaidStyleWord  = regexp.MustCompile(`(?i)classdef|linkstyle|style|todaymarker`)
	mermaidStatement  = regexp.MustCompile(`^\s+((?:[^\s,]*,\s*)*[^\s,]+)(?:\s+([^\n]*))?`)
	mermaidSpaceBreak = regexp.MustCompile(` \s+`)
	mermaidNames      = regexp.MustCompile(`^[\p{L}\p{N}\s"_,.*-]*$`)
	mermaidStyles     = regexp.MustCompile(`^[\p{L}\p{M}\p{N}\s#%.,:()!/_-]*$`)
	mermaidProp       = regexp.MustCompile(`(?:^|[\s,])(-{0,2}[a-z][a-z-]*)\s*:`)
)

// mermaidKind is what matters here about a type of diagram. For a type that
// is not listed, a statement may start anywhere and go on over line breaks.
type mermaidKind struct {
	// starts: what the code starts with
	starts []string
	// end: what ends a style statement
	end string
	// spaces: a line break after a space does not end it
	spaces bool
	// text: the word style is not a statement
	text bool
	// brackets: a style statement with a bracket is not one
	brackets bool
	// classes: the names of the nodes reach the style sheet
	classes bool
}

var mermaidKinds = []mermaidKind{
	{starts: []string{"graph", "flowchart"}, end: "\n;", brackets: true},
	{starts: []string{"classDiagram"}, end: "\n", classes: true},
	{starts: []string{"erDiagram"}, end: "\n", spaces: true, brackets: true},
	{starts: []string{
		"sequenceDiagram", "gantt", "pie", "journey", "gitGraph", "mindmap", "timeline", "quadrantChart", "sankey",
		"xychart", "kanban", "packet", "radar", "architecture", "treemap", "C4",
	}, text: true},
}

func mermaidKindOf(code string) mermaidKind {
	for _, k := range mermaidKinds {
		for _, s := range k.starts {
			if strings.HasPrefix(code, s) {
				return k
			}
		}
	}
	return mermaidKind{}
}

// mermaidText is code with the line breaks, white space and entities as
// mermaid reads them.
func mermaidText(code string) string {
	return strings.TrimSpace(strings.Map(func(c rune) rune {
		if c != '\n' && jsSpace(c) {
			return ' '
		}
		return c
	}, mermaidSpelling.Replace(code)))
}

// readMermaid collects what the flowchart code loads and styles.
func (r *contributeRefs) readMermaid(code string) {
	r.readMermaidSource(code)
	code = decodeMermaid(mermaidText(code))
	r.readImages(code)
	r.readTags(code)
}

// readMermaidSource is readMermaid without the images and tags in labels.
// The code is looked at as written and with its entities decoded.
func (r *contributeRefs) readMermaidSource(code string) {
	code = mermaidText(code)
	r.readMermaidCode(code)
	if decoded := decodeMermaid(code); decoded != code {
		r.readMermaidCode(mermaidText(decoded))
	}
}

func (r *contributeRefs) readMermaidCode(code string) {
	code = r.readMermaidConfig(code)
	code = strings.TrimSpace(mermaidComment.ReplaceAllString(code, ""))
	r.readMermaidLoads(code)
	r.readMermaidMeta(code)
	r.readMermaidStyles(code)
}

// readMermaidConfig checks the configuration a flowchart brings along and
// returns the code without it. Its values end up in the style sheet, so only
// a theme can be chosen.
func (r *contributeRefs) readMermaidConfig(code string) string {
	refuse := func(config string) {
		r.addStyle("mermaid-config:"+config, "流程图配置（只支持 theme，取值 default、base、dark、forest、neutral）")
	}
	if front := mermaidFrontMatter.FindString(code); front != "" {
		if !mermaidFrontMatterOK.MatchString(front) {
			refuse(front)
		}
		code = code[len(front):]
	}
	code = mermaidDirectiveOK.ReplaceAllString(code, "")
	for _, m := range mermaidDirective.FindAllString(code, -1) {
		refuse(m)
	}
	code = mermaidDirective.ReplaceAllString(code, "")
	// mermaid takes some comments out before it looks for directives: what
	// is left around one could become another
	if strings.Contains(code, "%{") || strings.Contains(code, "}%%") {
		refuse(code)
	}
	return code
}

// readMermaidLoads looks for addresses that are loaded, wherever they are
// and however CSS lets them be spelled.
func (r *contributeRefs) readMermaidLoads(code string) {
	read := func(code string) {
		for _, m := range contributeStyleLoad.FindAllString(code, -1) {
			r.addStyle("mermaid:"+m, "流程图里的 "+m)
		}
		r.readMermaidImages(code)
	}
	read(code)
	if strings.IndexByte(code, '\\') >= 0 {
		read(cssUnescape(code))
	}
}

func (r *contributeRefs) readMermaidImages(code string) {
	for _, m := range contributeMermaidImage.FindAllStringSubmatch(code, -1) {
		r.add(m[1] + m[2])
	}
}

// cssUnescape undoes the escapes of CSS (\75 rl is url).
func cssUnescape(s string) string {
	return cssEscape.ReplaceAllStringFunc(s, func(m string) string {
		sub := cssEscape.FindStringSubmatch(m)
		if sub[1] == "" {
			return sub[2]
		}
		c, _ := strconv.ParseInt(sub[1], 16, 32)
		return string(rune(c))
	})
}

// countStatement counts one more statement to look at, false when there
// are too many.
func (r *contributeRefs) countStatement() bool {
	if r.statements++; r.statements > contributeMaxStatements {
		r.tooMany = true
	}
	return !r.tooMany
}

// readMermaidMeta checks the @{...} of nodes, which mermaid reads as YAML.
func (r *contributeRefs) readMermaidMeta(code string) {
	for at := 0; ; at += 2 {
		i := strings.Index(code[at:], "@{")
		if i < 0 || !r.countStatement() {
			return
		}
		at += i
		s := code[at:min(len(code), at+contributeMaxStatement)]
		if meta := mermaidMeta.FindString(s); meta != "" {
			for _, pair := range mermaidMetaPair.FindAllString(meta, -1) {
				if key, value, _ := strings.Cut(pair, ":"); strings.Trim(key, `"' `) == "img" {
					r.add(strings.Trim(value, `"' `))
				}
			}
			continue
		}
		// up to the first "}" outside double quotes
		quoted := false
		if end := strings.IndexFunc(s, func(c rune) bool {
			if c == '"' {
				quoted = !quoted
			}
			return c == '}' && !quoted
		}); end >= 0 {
			s = s[:end+1]
		}
		r.addStyle("mermaid-meta:"+s, "流程图里的 "+s)
	}
}

// readMermaidStyles checks the style statements, wherever they start.
func (r *contributeRefs) readMermaidStyles(code string) {
	kind := mermaidKindOf(code)
	if kind.spaces {
		code = mermaidSpaceBreak.ReplaceAllString(code, " ")
	}
	styled := false
	for at := 0; ; {
		loc := mermaidStyleWord.FindStringIndex(code[at:])
		if loc == nil {
			break
		}
		from := at + loc[0]
		at += loc[1]
		word := strings.ToLower(code[from:at])
		if word == "style" && from > 0 && (isASCIILetter(code[from-1]) || code[from-1] == '_') {
			continue // part of a longer word
		}
		if at >= len(code) || code[at] != ' ' && code[at] != '\n' {
			continue
		}
		if !r.countStatement() {
			return
		}
		s := code[at:min(len(code), at+contributeMaxStatement)]
		long := len(s) == contributeMaxStatement
		if end := strings.IndexAny(s, kind.end); end >= 0 {
			s, long = s[:end], false
		}
		var names, styles string
		if word == "todaymarker" {
			line, _, more := strings.Cut(strings.TrimLeft(s, " \n"), "\n")
			styles, long = line, long && !more
		} else {
			m := mermaidStatement.FindStringSubmatch(s)
			if m == nil {
				continue // nothing follows
			}
			names, styles = m[1], m[2]
			long = long && len(m[0]) == len(s)
		}
		isStyle := word == "style" || word == "linkstyle"
		switch {
		case isStyle && kind.text:
			continue
		case isStyle && (kind.brackets || kind.classes) && strings.ContainsAny(names, "[](){}<>|"):
			continue // the word in a label
		case isStyle && kind.brackets && strings.ContainsAny(styles, "[](){}<>|") && !startsWithProp(styles):
			continue
		}
		styled = true
		if long || !mermaidNames.MatchString(names) || !plainMermaidStyles(styles) {
			r.addStyle("mermaid-style:"+names+" "+styles, "流程图里的 "+strings.Join(strings.Fields(word+" "+names+" "+styles), " "))
		}
	}
	// a class name in backquotes can hold anything, and is written into
	// the style sheet when the class has a style
	if kind.classes && styled && strings.Contains(code, "`") {
		r.addStyle("mermaid-class:"+code, "流程图里用反引号的类名（不能和 classDef、style 一起用）")
	}
}

func startsWithProp(styles string) bool {
	loc := mermaidProp.FindStringIndex(strings.ToLower(styles))
	return loc != nil && loc[0] == 0
}

// plainMermaidStyles: whether the styles of a statement only set the
// properties shapes are styled with, and load nothing.
func plainMermaidStyles(styles string) bool {
	// "\," is a comma inside a value
	styles = strings.ToLower(strings.ReplaceAll(strings.TrimRight(styles, " ;"), `\,`, ","))
	if !mermaidStyles.MatchString(styles) || !plainStyleValue(styles) {
		return false
	}
	for _, m := range mermaidProp.FindAllStringSubmatch(styles, -1) {
		if !contributeStyleProps[m[1]] {
			return false
		}
	}
	return true
}
