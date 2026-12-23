package usecase

import (
	"regexp"
	"strings"
)

// Styles in the body of a contribution.
//
// The editor writes only a few style properties, but it copies some
// attributes (colours, alignment, sizes) into a style as they are, and a
// flowchart can carry its own style sheet (contribute_content_mermaid.go).
// A visitor could use either to place something over the page the reviewer
// works on, or to load an address without an image tag. So only what the
// editor itself writes is accepted: the properties below, values without
// anything that ends the declaration, and functions that only compute a
// colour or a size. Everything else must already be in the original.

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
	// a quadrant chart's name for stroke
	"stroke-color": true,
}

// contributeStyleFuncs: functions that load nothing.
var contributeStyleFuncs = map[string]bool{
	"rgb": true, "rgba": true, "hsl": true, "hsla": true, "hwb": true, "lab": true, "lch": true,
	"oklab": true, "oklch": true, "color": true, "color-mix": true, "light-dark": true, "var": true,
	"calc": true, "min": true, "max": true, "clamp": true,
}

var contributeStyleFunc = regexp.MustCompile(`([A-Za-z0-9_-]+)\(`)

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
