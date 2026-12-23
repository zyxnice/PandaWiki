package usecase

import (
	"regexp"
	"strings"
)

// Styles in the body of a contribution.
//
// The editor writes only a few style properties, but it copies some
// attributes (colours, alignment, sizes) into a style as they are, and a
// flowchart can carry its own style sheet. A visitor could use either to
// place something over the page the reviewer works on, or to load an
// address without an image tag. So only what the editor itself writes is
// accepted: the properties below, values without anything that ends the
// declaration, and functions that only compute a colour or a size.
// Everything else must already be in the original.

// contributeStyleProps: the properties the editor writes, and the ones
// flowcharts style their shapes with.
var contributeStyleProps = map[string]bool{
	"color": true, "background": true, "background-color": true,
	"font-family": true, "font-size": true, "font-style": true, "font-weight": true, "line-height": true,
	"text-align": true, "text-decoration": true, "vertical-align": true, "margin-left": true,
	"width": true, "min-width": true, "max-width": true, "height": true, "padding": true,
	// written on every table by the editor
	"--default-cell-min-width": true,

	"border": true, "border-color": true, "border-radius": true, "border-style": true, "border-width": true,
	"fill": true, "fill-opacity": true, "opacity": true, "radius": true, "rx": true, "ry": true,
	"stroke": true, "stroke-dasharray": true, "stroke-dashoffset": true, "stroke-linecap": true,
	"stroke-linejoin": true, "stroke-opacity": true, "stroke-width": true,
}

// contributeStyleFuncs: functions that load nothing.
var contributeStyleFuncs = map[string]bool{
	"rgb": true, "rgba": true, "hsl": true, "hsla": true, "hwb": true, "lab": true, "lch": true,
	"oklab": true, "oklch": true, "color": true, "color-mix": true, "light-dark": true, "var": true,
	"calc": true, "min": true, "max": true, "clamp": true,
}

var (
	contributeStyleFunc = regexp.MustCompile(`([A-Za-z0-9_-]+)\(`)
	// what loads an address in CSS besides url(), wherever it is in a
	// flowchart
	contributeStyleLoad = regexp.MustCompile(`(?i)(?:image-set|cross-fade)\(|\b(?:image|src)\(\s*["']|@import|@font-face`)
	// the configuration a flowchart brings along: a directive
	// (%%{init: ...}%%, which mermaid also reads unclosed) and the front
	// matter it starts with
	contributeMermaidDirective   = regexp.MustCompile(`(?s)%%\{(.*?)(?:\}%%|$)`)
	contributeMermaidFrontMatter = regexp.MustCompile(`(?s)^[\s\x{FEFF}]*---(.*?)(?:\n\s*---|$)`)
	contributeMermaidProp        = regexp.MustCompile(`(?:^|[\s,])(-{0,2}[a-z][a-z-]*)\s*:`)
)

// addStyle notes something that may only be there when the original has it:
// key identifies it, what names it to the visitor.
func (r *contributeRefs) addStyle(key, what string) {
	key = strings.Join(strings.Fields(strings.ToLower(key)), "")
	if _, ok := r.styles[key]; !ok {
		r.styles[key] = what
	}
}

// plainStyleValue: whether v cannot be more than the value of one
// declaration, and loads nothing.
func plainStyleValue(v string) bool {
	if strings.ContainsAny(v, `;{}\`) || strings.Contains(v, "/*") {
		return false
	}
	for _, m := range contributeStyleFunc.FindAllStringSubmatch(v, -1) {
		if !contributeStyleFuncs[strings.ToLower(m[1])] {
			return false
		}
	}
	return true
}

// readStyle checks a style attribute.
func (r *contributeRefs) readStyle(style string) {
	for _, decl := range strings.Split(style, ";") {
		if strings.TrimSpace(decl) == "" {
			continue
		}
		prop, value, ok := strings.Cut(decl, ":")
		prop = strings.ToLower(strings.TrimSpace(prop))
		if !ok || !contributeStyleProps[prop] || !plainStyleValue(value) {
			r.addStyle(decl, "style 里的 "+strings.TrimSpace(decl))
		}
	}
}

// readAttrValue checks an attribute that is neither text nor an address:
// the editor may put it into a style.
func (r *contributeRefs) readAttrValue(name, value string) {
	if !plainStyleValue(value) {
		r.addStyle(name+"="+value, name+" 的值 "+value)
	}
}

// readMermaidStyles checks what a flowchart styles itself with. Its code is
// looked at as written and with its entities decoded.
func (r *contributeRefs) readMermaidStyles(code string) {
	r.readMermaidStyle(code)
	if decoded := decodeMermaid(code); decoded != code {
		r.readMermaidStyle(decoded)
	}
}

func (r *contributeRefs) readMermaidStyle(code string) {
	for _, m := range contributeStyleLoad.FindAllString(code, -1) {
		r.addStyle("mermaid:"+m, "流程图里的 "+m)
	}
	for _, re := range []*regexp.Regexp{contributeMermaidDirective, contributeMermaidFrontMatter} {
		for _, m := range re.FindAllStringSubmatch(code, -1) {
			// names can be written with escapes, so none are accepted
			config := strings.ToLower(m[1])
			if strings.Contains(config, "css") || strings.Contains(config, "font") || strings.Contains(config, `\`) {
				r.addStyle("mermaid-config:"+m[1], "流程图配置里的 themeCSS、字体或转义字符")
			}
		}
	}
	for _, stmt := range strings.FieldsFunc(code, func(c rune) bool { return c == '\n' || c == ';' }) {
		// style NODE ..., classDef NAMES ..., linkStyle NUMBERS ...
		f := strings.Fields(strings.ToLower(stmt))
		if len(f) < 3 || f[0] != "style" && f[0] != "classdef" && f[0] != "linkstyle" {
			continue
		}
		// "\," is a comma inside a value
		styles := strings.ReplaceAll(strings.Join(f[2:], " "), `\,`, ",")
		ok := plainStyleValue(styles)
		for _, m := range contributeMermaidProp.FindAllStringSubmatch(styles, -1) {
			ok = ok && contributeStyleProps[m[1]]
		}
		if !ok {
			r.addStyle("mermaid-style:"+styles, "流程图里的 "+strings.TrimSpace(stmt))
		}
	}
}
