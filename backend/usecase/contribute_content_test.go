package usecase

import (
	"html"
	"strings"
	"testing"
	"time"
)

const contributeOldFile = "/static-file/kb/old.png"

func TestContributeRefsRefuseNewResources(t *testing.T) {
	base := `<p>原文</p><img src="` + contributeOldFile + `"><span data-tag="attachment" data-url="/static-file/kb/old.pdf"></span><iframe src="https://video.example.com/1"></iframe>`
	baseMD := "原文\n\n![图](" + contributeOldFile + ")\n"
	for name, c := range map[string]struct {
		md   bool
		body string
	}{
		"new uploaded image":          {false, `<img src="/static-file/kb/other.png">`},
		"new external image":          {false, `<img src="https://img.example.com/a.png">`},
		"new data image":              {false, `<img src="data:image/png;base64,AAAA">`},
		"srcset":                      {false, `<img src="` + contributeOldFile + `" srcset="https://img.example.com/a.png 2x">`},
		"poster":                      {false, `<video src="` + contributeOldFile + `" poster="https://img.example.com/a.png"></video>`},
		"audio":                       {false, `<audio src="https://img.example.com/a.mp3"></audio>`},
		"iframe":                      {false, `<iframe src="https://video.example.com/2"></iframe>`},
		"inline attachment":           {false, `<span data-tag="attachment" data-url="https://img.example.com/a.zip"></span>`},
		"download link":               {false, `<a href="https://img.example.com/a.zip" download="a">a</a>`},
		"unknown attribute":           {false, `<div data-image="https://img.example.com/a.png"></div>`},
		"link to an uploaded file":    {false, `<a href="/static-file/kb/other.pdf">x</a>`},
		"uploaded file in text":       {false, `<p>/static-file/kb/other.pdf</p>`},
		"percent encoded":             {false, `<a href="/%73tatic-file/kb/other.pdf">x</a>`},
		"encoded twice":               {false, `<a href="/%2573tatic-file/kb/other.pdf">x</a>`},
		"entities":                    {false, `<a href="/&#115;tatic-file/kb/other.pdf">x</a>`},
		"backslashes":                 {false, `<a href="\static-file\kb\other.pdf">x</a>`},
		"upper case":                  {false, `<a href="/STATIC-FILE/kb/other.pdf">x</a>`},
		"split by a line break":       {false, "<a href=\"/stat\nic-file/kb/other.pdf\">x</a>"},
		"key split by a line break":   {false, "<a href=\"/static-file/kb/ot\nher.pdf\">x</a>"},
		"parent directory":            {false, `<a href="/static-file/kb/old.png/../other.pdf">x</a>`},
		"other host":                  {false, `<a href="https://wiki.example.com/static-file/kb/other.pdf">x</a>`},
		"flowchart with an image":     {false, `<div data-type="flow" data-code="flowchart TD&#10;A@{ img: &quot;https://img.example.com/a.png&quot; }"></div>`},
		"flowchart with an img label": {false, `<div data-type="flow" data-code="graph TD;A[&lt;img src='https://img.example.com/a.png'&gt;]"></div>`},

		"md image":                {true, "![x](https://img.example.com/a.png)"},
		"md uploaded image":       {true, "![x](/static-file/kb/other.png)"},
		"md image in brackets":    {true, "![x](<https://img.example.com/a.png>)"},
		"md nested brackets":      {true, "![a [b] c](https://img.example.com/a.png)"},
		"md reference image":      {true, "![x][r]\n\n[r]: https://img.example.com/a.png"},
		"md collapsed reference":  {true, "![r]\n\n[r]: https://img.example.com/a.png"},
		"md html image":           {true, "text <img src=\"https://img.example.com/a.png\"> text"},
		"md image in inline code": {true, "`![x](https://img.example.com/a.png)`"},
		"md html after a quote":   {true, "<p title=\"<img src=https://img.example.com/a.png>"},
		"md link to a file":       {true, "[x](/static-file/kb/other.pdf)"},
		"md escaped file":         {true, `[x](/static\-file/kb/other.pdf)`},
		"md mermaid image":        {true, "```mermaid\nflowchart TD\nA@{ img: \"https://img.example.com/a.png\" }\n```\n"},
		"md mermaid in a list":    {true, "- a\n\n  ```mermaid\n  flowchart TD\n  A@{ img: \"https://img.example.com/a.png\" }\n  ```\n"},
		"md file in a code block": {true, "```\n/static-file/kb/other.pdf\n```\n"},
	} {
		t.Run(name, func(t *testing.T) {
			b := base
			if c.md {
				b = baseMD
			}
			if why := checkContributeRefs(c.md, b, b+c.body); why == "" {
				t.Fatalf("accepted: %s", c.body)
			}
			// the same reference is fine once the original has it
			if why := checkContributeRefs(c.md, b+c.body, b+c.body); why != "" {
				t.Fatalf("already in the original, refused: %s", why)
			}
		})
	}
}

func TestContributeRefsAllowOrdinaryChanges(t *testing.T) {
	base := `<p>原文</p><img src="` + contributeOldFile + `" width="100"><p>见 /static-file/kb/old.pdf。</p>`
	for name, c := range map[string]struct {
		md         bool
		base, body string
	}{
		"text and links":     {false, base, base + `<p>新 <a href="https://example.com/a?b=1&amp;c=2" title="https://example.com">链接</a></p>`},
		"image moved":        {false, base, `<img width="50" src="` + contributeOldFile + `"><p>改</p><p>见 /static-file/kb/old.pdf 说明</p>`},
		"with the base path": {false, base, `<img src="/wiki` + contributeOldFile + `">`},
		"image removed":      {false, base, `<p>没有图片</p>`},
		"the words alone":    {false, "", `<p>目录 static-file 用来放文件</p>`},
		"new document":       {false, "", `<h1>标题</h1><table><tr><td>1</td></tr></table>`},
		"flowchart":          {false, "", `<div data-type="flow" data-code="graph TD;A--&gt;B"></div>`},

		"md text and links":      {true, "", "# 标题\n\n[链接](https://example.com) <https://example.com>\n\n- a\n- b\n"},
		"md image kept":          {true, "![图](" + contributeOldFile + ")", "改\n\n![新说明](" + contributeOldFile + " \"标题\")"},
		"md image in code block": {true, "", "示例：\n\n```\n![x](https://img.example.com/a.png)\n```\n"},
		"md flowchart":           {true, "", "```mermaid\ngraph TD\nA-->B\n```\n"},
		"md exclamation":         {true, "", "注意![^1]\n"},
		"md code in a line":      {true, "", "用 `<button onclick=\"submit()\">` 和 `<a @click.prevent=\"go(1)\">` 提交\n"},
		"md code in a list": {
			true, "",
			"- 按钮\n\n  ```html\n  <el-button :style=\"{color: c}\" v-if=\"a; b\" @click=\"remove(row)\">删除</el-button>\n  ```\n",
		},
	} {
		if why := checkContributeRefs(c.md, c.base, c.body); why != "" {
			t.Errorf("%s: refused: %s", name, why)
		}
	}
}

// The editor copies some attributes into a style as they are, and flowchart
// code reaches a style sheet: neither may place anything outside the
// document or load anything.
func TestContributeRefsRefuseStyles(t *testing.T) {
	const cover = "position:fixed;inset:0;z-index:99999"
	const load = "image-set('https://img.example.com/a.png' 1x)"
	flow := func(attrs, code string) string {
		return `<div data-type="flow" ` + attrs + ` data-code="` + html.EscapeString(code) + `"></div>`
	}
	for name, c := range map[string]struct {
		md   bool
		body string
	}{
		"highlight":              {false, `<mark data-color="#fff;` + cover + `">x</mark>`},
		"cell background":        {false, `<table><tr><td data-background-color="#fff;` + cover + `">x</td></tr></table>`},
		"cell alignment":         {false, `<table><tr><th data-text-align="left;` + cover + `">x</th></tr></table>`},
		"entity in an attribute": {false, `<mark data-color="#fff&#59;` + cover + `">x</mark>`},
		"unknown attribute":      {false, `<p data-other="1px;` + cover + `">x</p>`},
		"flowchart width":        {false, flow(`data-width="1px;`+cover+`;width:100%"`, "graph TD;A-->B")},
		"flowchart alignment":    {false, flow(`data-align="left;`+cover+`"`, "graph TD;A-->B")},
		"position":               {false, `<p style="position: fixed">x</p>`},
		"unknown property":       {false, `<p style="color:red;transform:scale(9)">x</p>`},
		"custom property":        {false, `<p style="--x:1">x</p>`},
		"loads in an attribute":  {false, `<mark data-color="` + load + `">x</mark>`},
		"loads in a style":       {false, `<span style="background-color:` + load + `">x</span>`},
		"prefixed":               {false, `<span style="background-color:-webkit-` + load + `">x</span>`},
		"cross-fade":             {false, `<span style="background-color:cross-fade(x, y)">x</span>`},

		"flowchart label style":       {false, flow("", `flowchart TD`+"\n"+`A["<div style='background-image:`+strings.ReplaceAll(load, "'", "&quot;")+`'>x</div>"]`)},
		"flowchart label position":    {false, flow("", `flowchart TD`+"\n"+`A["<div style='position:fixed'>x</div>"]`)},
		"flowchart class":             {false, flow("", "flowchart TD\nA:::c\nclassDef c fill:red,position:fixed")},
		"flowchart style":             {false, flow("", "flowchart TD\nA\nstyle A background-image:"+load)},
		"flowchart link style":        {false, flow("", "flowchart TD\nA-->B;linkStyle 0 stroke:red,transform:none")},
		"flowchart escaped style":     {false, flow("", `flowchart TD`+"\n"+`A`+"\n"+`style A fill:im\61ge-set(x)`)},
		"flowchart themeCSS":          {false, flow("", `%%{init: {"themeCSS": "*{color:red}"}}%%`+"\ngraph TD;A-->B")},
		"flowchart themeCSS, open":    {false, flow("", "graph TD;A-->B\n"+`%%{ initialize: {'themeCSS': '*{color:red}'}`)},
		"flowchart escaped name":      {false, flow("", `%%{init: {"theme\u0043SS": "*{color:red}"}}%%`+"\ngraph TD;A-->B")},
		"flowchart font":              {false, flow("", `%%{init: {"flowchart": {"x": 1}, "fontFamily": "a;b"}}%%`+"\ngraph TD;A-->B")},
		"flowchart front matter":      {false, flow("", "---\nconfig:\n  fontFamily: a\n---\ngraph TD;A-->B")},
		"flowchart front matter name": {false, flow("", "\n---\nconfig:\n  \"theme\\x43SS\": x\n---\ngraph TD;A-->B")},
		"flowchart loads anywhere":    {false, flow("", "flowchart TD\nA["+load+"]")},

		"md highlight":           {true, `<mark data-color="#fff;` + cover + `">x</mark>`},
		"md inline style":        {true, `text <span style="position:fixed">x</span>`},
		"md flowchart":           {true, "```mermaid\nflowchart TD\nA\nclassDef c position:fixed\n```\n"},
		"md flowchart in a list": {true, "- a\n\n  ```mermaid\n  ---\n  config:\n    themeCSS: x\n  ---\n  graph TD\n  A\n  ```\n"},
		"md second in a quote":   {true, "> ```mermaid\n> graph TD\n> A\n> ```\n\n> ```mermaid\n> graph TD\n> style A position:fixed\n> ```\n"},
	} {
		t.Run(name, func(t *testing.T) {
			if why := checkContributeRefs(c.md, "<p>原文</p>\n\n", "<p>原文</p>\n\n"+c.body); why == "" {
				t.Fatalf("accepted: %s", c.body)
			}
			// the original may already have it
			if why := checkContributeRefs(c.md, c.body, "<p>改</p>\n\n"+c.body); why != "" {
				t.Fatalf("already in the original, refused: %s", why)
			}
		})
	}
}

// What the editor writes itself passes (recorded from the real editor).
func TestContributeRefsAllowEditorOutput(t *testing.T) {
	for _, body := range []string{
		`<p style="text-align: center;"><span style="background-color: rgba(0, 0, 0, 0.1); color: rgb(255, 0, 0); font-family: &quot;PingFang SC&quot;, serif; font-size: 18px; line-height: 1.5; vertical-align: middle;"><strong><span data-tooltip="提示; a(b)"><mark data-color="#ffc078" style="background-color: rgb(255, 192, 120); color: inherit;">hello world</mark></span></strong></span></p>`,
		`<p><span style="background-color: color-mix(in srgb, red 10%, transparent 90%); color: var(--mui-palette-text-primary);">s</span></p>`,
		`<table style="--default-cell-min-width: 100px; min-width: 200px;"><colgroup><col style="width: 100px;"><col></colgroup><tbody><tr class="table-row"><th class="table-header" colspan="1" rowspan="1" colwidth="120,80" data-background-color="#eef6ff" data-text-align="center" data-font-weight="700" style="background-color: rgb(238, 246, 255); text-align: center; font-weight: 700;"><p></p></th><td colspan="1" rowspan="1" data-background-color="" style=""><p></p></td></tr></tbody></table>`,
		`<div data-id="alert_5ade2269-64ad" data-variant="info" data-type="icon" data-node="alert"><p>abc</p></div><details class="cq-details" open=""><summary class="cq-details-summary"></summary><div class="cq-details-content" data-type="detailsContent"><p>abc</p></div></details>`,
		`<div data-type="flip-grid" class="flip-grid"><div data-type="flip-grid-column" data-width="50" style="width: 50%;"><p></p></div></div>`,
		`<ul data-type="taskList"><li class="task-item" data-type="taskItem" data-checked="false"><label><input type="checkbox"><span></span></label><div><p>abc</p></div></li></ul>`,
		`<div data-type="flow" data-code="graph TD;` + "\n" + `A[&quot;x;y (z)&quot;]--&gt;B` + "\n" + `style A fill:#f9f,stroke:#333,stroke-width:4px,stroke-dasharray: 5\,5` + "\n" + `classDef hot fill:rgb(255,0,0),color:white;" data-width="100%" data-align="center" class="flow-wrapper"></div>`,
		`<div data-type="flow" data-code="---` + "\n" + `title: 流程（第 2 版）` + "\n" + `---` + "\n" + `%%{init: {'theme': 'base'}}%%` + "\n" + `graph TD;A--&gt;B"></div>`,
		`<p><span data-latex="\frac{a}{b}" data-type="inline-math"></span><span data-name="smile" data-type="emoji">😄</span></p><div data-latex="x;\sum" data-type="block-math"></div>`,
		`<p><a target="_blank" type="icon" title="a;b(c)" href="https://example.com/a?b=1;c=2">a;b(c)</a></p><p data-indent="2" style="text-align: right; margin-left: 64px;">x</p>`,
	} {
		if err := checkContributeBody(false, "", body); err != nil {
			t.Errorf("refused: %v\n%s", err, body)
		}
	}
}

// A picture or attachment without an address is one whose file was never
// uploaded: refused, unless the original has as many.
func TestContributeRefsRefuseUnfinished(t *testing.T) {
	for name, c := range map[string]struct {
		md         bool
		body, want string
	}{
		"attachment":           {false, `<span data-tag="attachment" data-url="" data-title="t.png" data-size="1" data-type="icon"></span>`, "附件 t.png"},
		"block attachment":     {false, `<div data-tag="attachment" data-view="0" data-title="t.pdf" data-type="block"></div>`, "附件 t.pdf"},
		"download link":        {false, `<a download="t.zip">t.zip</a>`, "附件 t.zip"},
		"image":                {false, `<img width="760">`, "图片"},
		"image, no attributes": {true, `text <img> text`, "图片"},
		"empty image":          {false, `<img src=" ">`, "图片"},
		"video":                {false, `<video controls="true" width="760"></video>`, "视频"},
		"audio":                {false, `<audio controls="true"></audio>`, "音频"},
		"embedded page":        {false, `<iframe data-type="bilibili"></iframe>`, "内嵌页面"},
		"drawing":              {false, `<figure data-type="excalidraw"></figure>`, "绘图"},
		"md image":             {true, `![图]()`, "图片"},
	} {
		if why := checkContributeRefs(c.md, "原文 ", "原文 "+c.body); !strings.Contains(why, c.want) {
			t.Errorf("%s: %q", name, why)
		}
		if why := checkContributeRefs(c.md, c.body, "改 "+c.body); why != "" {
			t.Errorf("%s: already in the original, refused: %s", name, why)
		}
		if why := checkContributeRefs(c.md, c.body, c.body+" "+c.body); why == "" {
			t.Errorf("%s: a second one accepted", name)
		}
	}
}

// Code that is not certain to be shown as code is checked like the rest of
// the text: the refusal says where examples go.
func TestContributeRefsCodeHint(t *testing.T) {
	for _, body := range []string{
		"`<img src=\"a.png\">`", "`<img>`", "`<p style=\"position: fixed\">`",
		"- a\n\n  ```mermaid\n  graph TD\n  style A position:fixed\n  ```\n",
	} {
		why := checkContributeRefs(true, "", body)
		if !strings.Contains(why, "代码示例") || !strings.Contains(why, "``` 代码块") {
			t.Errorf("%s: %q", body, why)
		}
		if strings.HasPrefix(body, "`") {
			if why := checkContributeRefs(true, "", "例：\n\n```\n"+body+"\n```\n"); why != "" {
				t.Errorf("%s in a code block: %q", body, why)
			}
		}
	}
	if why := checkContributeRefs(false, "", `<p style="position: fixed">x</p>`); why == "" || strings.Contains(why, "代码") {
		t.Errorf("not Markdown: %q", why)
	}
}

func TestContributeRefsBounds(t *testing.T) {
	for name, body := range map[string]string{
		"images": strings.Repeat("![", contributeMaxImages+1),
		"styles": "```mermaid\ngraph TD\n" + strings.Repeat("style A fill:red\n", contributeMaxStatements+1) + "```\n",
		"nodes":  "```mermaid\ngraph TD\n" + strings.Repeat("A@{ w: 1 }\n", contributeMaxStatements+1) + "```\n",
	} {
		if why := checkContributeRefs(true, "", body); !strings.Contains(why, "太多") {
			t.Errorf("too many %s: %q", name, why)
		}
	}
	// the refusal names a few addresses, shortened
	var b strings.Builder
	for i := range 20 {
		b.WriteString(`<img src="https://img.example.com/` + strings.Repeat("x", 200) + string(rune('a'+i)) + `">`)
	}
	why := checkContributeRefs(false, "", b.String())
	if !strings.Contains(why, "等 20 处") || len([]rune(why)) > 600 {
		t.Fatalf("refusal: %q", why)
	}
}

// Bodies of the largest size are checked in a bounded time.
func TestContributeRefsPerformance(t *testing.T) {
	for name, unit := range map[string]string{
		"text": "普通文字 text ", "tags": "<b x>", "links": "[a](b) ", "percent": "%25", "entities": "&amp;", "files": "/static-file/a ",
		"attributes": "<b x=1;>", "styles": "<b style=a:b;c:d>", "flowcharts": "- ```mermaid\n  style a b:c\n", "openers": "```mermaid\n",
		"flowchart styles": "- ```mermaid\n  style\n  a,\n", "flowchart nodes": "```mermaid\n@{ a\n", "flowchart classes": "```mermaid\nclassDiagram`",
		"directives": "%%{", "images": "![a", "fences": "```\na\n```\n\n",
	} {
		body := strings.Repeat(unit, MCPMaxDocBytes/len(unit))
		for _, md := range []bool{false, true} {
			start := time.Now()
			checkContributeRefs(md, "", body)
			if d := time.Since(start); d > 3*time.Second*raceSlowdown {
				t.Errorf("%s (markdown %t): %s", name, md, d)
			}
		}
	}
}
