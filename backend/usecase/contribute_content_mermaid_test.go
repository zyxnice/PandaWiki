package usecase

import (
	"html"
	"strings"
	"testing"
)

const contributeNewImage = "https://img.example.com/a.png"

// contributeFlow is a body with a flowchart, as the editor saves it and as
// Markdown writes it (at the margin, in a list and in a quote).
func contributeFlow(code string) map[string]string {
	fence := "```mermaid\n" + code + "\n```\n"
	return map[string]string{
		"html":     `<div data-type="flow" data-code="` + html.EscapeString(code) + `"></div>`,
		"md":       fence,
		"md list":  "- a\n\n  " + strings.ReplaceAll(fence, "\n", "\n  ") + "\n",
		"md quote": "> " + strings.ReplaceAll(strings.TrimSuffix(fence, "\n"), "\n", "\n> ") + "\n",
	}
}

// Whatever sets a style in a flowchart or loads something is refused when
// it is new, however mermaid lets it be written.
func TestContributeFlowRefuse(t *testing.T) {
	const fixed = "position:fixed"
	for name, code := range map[string]string{
		"theme variables":         `%%{init: {"theme": "base", "themeVariables": {"lineColor": "#f00"}}}%%` + "\ngraph TD\nA",
		"list of theme variables": `%%{init: {"theme": "base", "themeVariables": {"lineColor": ["#f00"]}}}%%` + "\ngraph TD\nA",
		"unknown theme":           `%%{init: {"theme": "other"}}%%` + "\ngraph TD\nA",
		"more than a theme":       `%%{init: {"theme": "dark", "look": "classic"}}%%` + "\ngraph TD\nA",
		"other directive":         `%%{init: {"theme": "dark"}}%% %%{config: {"look": "classic"}}%%` + "\ngraph TD\nA",
		"directive in the middle": "graph TD\nA\n" + `%%{init: {"look": "classic"}}%%`,
		"directive in pieces":     "graph TD\nA\n%{ init",
		"front matter":            "---\nconfig:\n  theme: base\n  themeVariables:\n    lineColor: [red]\n---\ngraph TD\nA",
		"front matter, one line":  "---\nconfig: {look: classic}\n---\ngraph TD\nA",
		"front matter, quoted":    "---\n\"config\":\n  look: classic\n---\ngraph TD\nA",
		"front matter, spaces":    "---  \nconfig:\n  look: classic\n---  \ngraph TD\nA",
		"front matter, CR":        "---\rconfig:\r  look: classic\r---\rgraph TD\rA",
		"front matter, unclosed":  "---\nconfig:\n  look: classic\n",

		"same line":            "stateDiagram-v2 classDef c " + fixed,
		"same line, CR":        "stateDiagram-v2\rs1\rclassDef c " + fixed,
		"after a comment, CR":  "graph TD\rA\r%% x\rclassDef c " + fixed,
		"same line, link":      "flowchart TD\nA-->B linkStyle 0 " + fixed,
		"after a subgraph":     "flowchart TD\nsubgraph x\nA\nend style A " + fixed,
		"after a description":  "flowchart TD\naccDescr { x } style A " + fixed,
		"after a number":       "block-beta\ncolumns 3classDef c " + fixed,
		"next line":            "stateDiagram-v2\ns1\nclassDef c\n" + fixed,
		"names on several":     "stateDiagram-v2\ns1\nstyle s1,\n s2 " + fixed,
		"comment in between":   "stateDiagram-v2\ns1\nclassDef c\n%% x\n" + fixed,
		"space before the end": "erDiagram\nA {\nstring x\n}\nclassDef c \n" + fixed,
		"semicolon":            "erDiagram\nA {\nstring x\n}\nclassDef c fill:red;" + fixed,
		"upper case":           "stateDiagram-v2\ns1\nCLASSDEF c " + fixed,
		"gantt marker":         "gantt\ntodayMarker " + fixed + "\nsection a\nb: 2020-01-01, 1d",
		"braces":               "flowchart TD\nA:::c\nclassDef c fill:red} x{",
		"backslash":            `flowchart TD` + "\nA:::c\n" + `classDef c fill:re\64`,
		"entity":               "stateDiagram-v2\ns1\nclassDef c fill:red#59;" + fixed + ";",
		"placeholder":          "stateDiagram-v2\ns1\nclassDef c fill:redﬂ°°59¶ß" + fixed,
		"class name":           "classDiagram\nclass `a b`\nclassDef default fill:red",
		"class name, braces":   "stateDiagram-v2\ns1\nclassDef c{x} fill:red",
		"other characters":     "stateDiagram-v2\ns1\nclassDef c fill:red @x",
		"very long":            "flowchart TD\nA:::c\nclassDef c fill:red" + strings.Repeat(" ", contributeMaxStatement) + "," + fixed,
		"node data, escaped":   `flowchart TD` + "\n" + `A@{ "\x69mg": "a.png" }`,
		"node data, long key":  "flowchart TD\nA@{\n? img\n: a.png\n}",
		"node data, other key": "flowchart TD\nA@{ other: 1 }",
		"node data, merged":    "flowchart TD\nA@{ shape: *x }",
		"address in a style":   "flowchart TD\nA:::c\nclassDef c fill:url(" + contributeNewImage + ")",
		"address, escaped":     `sequenceDiagram` + "\n" + `rect u\72l(` + contributeNewImage + ")\nA->>B: x\nend",
		"address, spaces":      "sequenceDiagram\nrect url(\" " + contributeNewImage + "\")\nA->>B: x\nend",
		"address, placeholder": "sequenceDiagram\nrect uﬂ°°114¶ßl(" + contributeNewImage + ")\nA->>B: x\nend",
		"image":                "flowchart TD\nA@{ img: \"" + contributeNewImage + "\" }",
		"image, spaces":        "flowchart TD\nA@{ img: \" " + contributeNewImage + "\" }",
		"image in a drawing":   "flowchart TD\nA[\"<svg><image href='" + contributeNewImage + "'></image></svg>\"]",
		"filter in a drawing":  "flowchart TD\nA[\"<svg><feImage href='" + contributeNewImage + "'></feImage></svg>\"]",
		"style in a label":     "sequenceDiagram\nA->>B: <b style='" + fixed + "'>x</b>",
	} {
		for form, body := range contributeFlow(code) {
			if form != "html" && form != "md" && strings.Contains(code, "\r") {
				continue // the list or quote ends there
			}
			md := form != "html"
			if checkContributeRefs(md, "原文\n\n", "原文\n\n"+body) == "" {
				t.Errorf("%s (%s): accepted: %s", name, form, body)
			}
			if why := checkContributeRefs(md, body, "改\n\n"+body); why != "" {
				t.Errorf("%s (%s): already in the original, refused: %s", name, form, why)
			}
		}
	}
	// not a comment: the marker belongs to the code
	if checkContributeRefs(true, "", "- a\n\n  ```mermaid\n  stateDiagram-v2\n  - %% classDef c "+fixed+"\n  ```\n") == "" {
		t.Error("code after a list marker: accepted")
	}
	// a line break as an entity
	for _, first := range []string{"", "%% x&#13;"} {
		body := `<div data-type="flow" data-code="` + first + `stateDiagram-v2&#13;s1&#13;classDef c ` + fixed + `"></div>`
		if checkContributeRefs(false, "", body) == "" {
			t.Errorf("accepted: %s", body)
		}
	}
}

func TestContributeFlowAllow(t *testing.T) {
	for name, code := range map[string]string{
		"theme":              `%%{init: {"theme": "dark"}}%%` + "\ngraph TD\nA-->B",
		"theme, spaces":      "%%{ initialize : { 'theme' : 'forest' } }%%\r\ngraph TD\r\nA-->B",
		"front matter":       "---\ntitle: 流程：第 2 版 [草稿]\nconfig:\n  theme: neutral\n---\nflowchart LR\nA-->B",
		"comments":           "graph TD\n%% style 说明\nA-->B",
		"styles":             "flowchart LR\nA-->B:::hot\nstyle A fill:#f9f,stroke:#333,stroke-width:4px\nclassDef hot,cold fill:rgb(255,0,0),color:white\nlinkStyle 0,1 stroke:#ff3,stroke-width:4px\nlinkStyle default stroke:red",
		"styles on one line": "graph TD;A-->B;style A fill:#f9f,stroke-dasharray: 5\\,5;B-->C;",
		"words in labels":    "flowchart TD\nA[code style guide]-->B(style: 说明)\nB-->style1[样式 style]\nC[\"style (new) {x}\"]",
		"nodes with data":    "flowchart TD\nA@{ shape: rect, label: \"x: y\" }\nB@{ shape: 'cyl' }\ne1@{ animate: true }",
		"state":              "stateDiagram-v2\n[*] --> A\nclassDef bad fill:#f00,color:white,font-weight:bold\nclass A bad\nA --> [*]",
		"class":              "classDiagram\nclass Shape {\n+style: string\n+draw(style) void\n}\nShape <|-- Box\nstyle Box fill:#f9f",
		"class, backquotes":  "classDiagram\nclass `a b`\n`a b` <|-- C",
		"entity relation":    "erDiagram\nA ||--o{ B : has\nA {\nstring style\n}\nstyle A fill:#f9f",
		"sequence":           "sequenceDiagram\nautonumber\nA->>B: 换一种 style 写法: x{y}\nrect rgb(200, 150, 255)\nB-->>A: ok\nend",
		"quadrant":           "quadrantChart\ntitle t\nx-axis a --> b\nA: [0.3, 0.6] color: #ff3300, radius: 10\nB:::c: [0.1, 0.2]\nclassDef c color: #109060, stroke-width: 5px, stroke-color: #310085",
		"gantt":              "gantt\ntodayMarker stroke-width:5px,stroke:#0f0,opacity:0.5\nsection 样式 style\na: a1, 2020-01-01, 3d",
		"gantt, no marker":   "gantt\ntodayMarker off\nsection a\nb: 2020-01-01, 1d",
		"mind map":           "mindmap\n  root((style))\n    样式 style 一\n    b",
		"block":              "block-beta\ncolumns 2\na[\"x\"] b\na --> b\nstyle a fill:#969,stroke:#333",
		"breaks and links":   "flowchart TD\nA[\"一<br>二\"]-->B\nclick B \"https://example.com/\" _blank",
	} {
		for form, body := range contributeFlow(code) {
			if form == "md list" && strings.HasPrefix(code, "---") || form == "md quote" && name != "styles" {
				continue // front matter is only read at the margin, and little of a quote
			}
			if why := checkContributeRefs(form != "html", "", body); why != "" {
				t.Errorf("%s (%s): refused: %s", name, form, why)
			}
		}
	}
}
