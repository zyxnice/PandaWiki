package usecase

import (
	"html"
	"strings"
	"testing"
)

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

// What names an address, loads one or hides one is refused in a new
// flowchart, wherever it stands and however it is spelled; the refusal
// quotes the passage and says what to do.
func TestContributeFlowRefuse(t *testing.T) {
	const (
		address   = "外部地址"
		load      = "url()"
		tag       = "HTML 标签"
		config    = "主题 theme"
		backslash = "反斜杠"
		image     = "不能新增图片"
	)
	for name, c := range map[string]struct{ why, quote, code string }{
		"link":                     {address, `「click A "https://site.example/"」`, "flowchart TD\nA-->B\nclick A \"https://site.example/\""},
		"address in a label":       {address, "https://site.example", "sequenceDiagram\nA->>B: 打开 https://site.example"},
		"address in a comment":     {address, "https://site.example", "graph TD\n%% https://site.example\nA"},
		"address without a scheme": {address, "//site.example", "sequenceDiagram\nproperties A: {\"icon\": \"//site.example/a.png\"}\nA->>B: x"},
		"two slashes missing":      {address, "https:site.example", "sequenceDiagram\nproperties A: {\"icon\": \"https:site.example/a.png\"}\nA->>B: x"},
		"host without a dot":       {address, `"icon": "http:site/a.png"`, "sequenceDiagram\nproperties A: {\"icon\": \"http:site/a.png\"}\nA->>B: x"},
		"one slash missing":        {address, "http:/site.example", "sequenceDiagram\nproperties A: {\"icon\": \"http:/site.example/a.png\"}\nA->>B: x"},
		"one slash too many":       {address, "https:///site.example", "graph TD\nA[https:///site.example]"},
		"address as a number":      {address, "http:3221225985", "graph TD\nA[http:3221225985]"},
		"full-width dot":           {address, "http:site。example", "graph TD\nA[http:site。example]"},
		"entity of mermaid":        {address, "https://site.example", "graph TD\nA[https#58;//site.example]"},
		"entity of HTML":           {address, "https://site.example", "graph TD\nA[https:&#x2f;/site.example]"},
		"entity twice":             {address, "://site.example", "graph TD\nA[https&amp;#58;//site.example]"},
		"placeholder":              {address, "https://site.example", "graph TD\nA[httpsﬂ°°58¶ß//site.example]"},
		"tab in the address":       {address, "", "graph TD\nA[https:/\t/site.example]"},
		"line break in it":         {address, "", "graph TD\nA[https:/\n/site.example]"},
		"around a theme":           {address, "https://site.example", "graph TD\nA[https:/%%{init: {'theme': 'dark'}}%%/site.example]"},
		"semicolon mermaid drops":  {address, "", "graph TD\nstyle A fill:#fff,stroke:a(/;/site.example)"},

		"style that loads":       {load, "", "graph TD\nstyle A fill:url(a.png)"},
		"rectangle that loads":   {load, "", "sequenceDiagram\nrect URL( 'a.png' )\nA->>B: x\nend"},
		"loads, entity":          {load, "「classDef c fill:url(a.png)」", "graph TD\nclassDef c fill:u#114;l(a.png)"},
		"loads, semicolon":       {load, "", "graph TD\nclassDef c stroke:#fff,fill:ur;l(a.png)"},
		"image-set":              {load, "", "graph TD\nstyle A fill:-webkit-image-set('a.png' 1x)"},
		"@import":                {load, "", "graph TD\nstyle A fill:red} @import 'a.css'"},
		"escape in a style":      {backslash, `fill:u\72l(a.png)`, "graph TD\nstyle A fill:u\\72l(a.png)"},
		"escape in node data":    {backslash, "", "graph TD\nA@{ \"\\x69mg\": \"a.png\" }"},
		"escape after a bracket": {backslash, "", "graph TD\nA[\\\\72]"},

		"image":                 {tag, "<img src='a.png'>", "graph TD\nA[\"<img src='a.png'>\"]"},
		"image, entities":       {tag, "", "graph TD\nA[\"#lt;img src='a.png'#gt;\"]"},
		"image over two lines":  {tag, "", "graph TD\nA[\"<img\nsrc='a.png'>\"]"},
		"image, slash":          {tag, "", "graph TD\nA[\"<img/src='a.png'>\"]"},
		"image, semicolon":      {tag, "", "graph TD\nA[\"style x:# <im;g src=a.png>\"]"},
		"image in angles":       {tag, "", "graph TD\nA[\"<<img src='a.png'>>\"]"},
		"bold":                  {tag, "", "graph TD\nA[\"<b>x\"]"},
		"closing tag":           {tag, "", "graph TD\nA[\"x</b >\"]"},
		"style sheet":           {tag, "", "graph TD\nA[\"<style media>*{}\"]"},
		"line break with a tag": {tag, "", "graph TD\nA[\"<br onclick='x'>\"]"},

		"theme variables":         {config, "", `%%{init: {"theme": "base", "themeVariables": {"lineColor": "#f00"}}}%%` + "\ngraph TD\nA"},
		"unknown theme":           {config, "", `%%{init: {"theme": "other"}}%%` + "\ngraph TD\nA"},
		"directive at the end":    {config, "", "graph TD\nA\n%%{ init: {'look': 'classic'"},
		"directive in pieces":     {config, "", "graph TD\nA\n%{ init"},
		"wrap":                    {config, "「%%{wrap}%%」", "%%{wrap}%%\nsequenceDiagram\nA->>B: x"},
		"front matter":            {config, "「themeCSS: a」", "---\nconfig:\n  theme: base\n  themeCSS: a\n---\ngraph TD\nA"},
		"front matter, one line":  {config, "", "---\nconfig: {look: classic}\n---\ngraph TD\nA"},
		"front matter, spaces":    {config, "", "---  \nconfig:\n  look: classic\n---  \ngraph TD\nA"},
		"front matter, CR":        {config, "", "---\rconfig:\r  look: classic\r---\rgraph TD\rA"},
		"front matter, two parts": {config, "", "---\ntitle: a\n ---\nconfig:\n  look: classic\n---\ngraph TD\nA"},

		"image node":           {image, "", "graph TD\nA@{ img: \"a.png\" }"},
		"image node, data":     {image, "", "graph TD\nA@{ img: data:image/png;base64,AAAA }"},
		"image node, long key": {image, "", "graph TD\nA@{\n? img\n: a.png\n}"},
		"image node, block":    {image, "", "graph TD\nA@{\nimg: |\n  /\n  /site.example/a.png\n}"},
	} {
		for form, body := range contributeFlow(c.code) {
			if form != "html" && form != "md" && strings.Contains(c.code, "\r") {
				continue // the list or quote ends there
			}
			md := form != "html"
			why := checkContributeRefs(md, "原文\n\n", "原文\n\n"+body)
			if !strings.Contains(why, "流程图") || !strings.Contains(why, c.why) || !strings.Contains(why, c.quote) {
				t.Errorf("%s (%s): %q", name, form, why)
			}
			if why := checkContributeRefs(md, body, "改\n\n"+body); why != "" {
				t.Errorf("%s (%s): already in the original, refused: %s", name, form, why)
			}
		}
	}
	// a changed one is a new one
	old := contributeFlow("graph TD\nA-->B\nclick A \"https://site.example/\"")["html"]
	if why := checkContributeRefs(false, old, strings.Replace(old, "B", "C", 1)); !strings.Contains(why, address) {
		t.Errorf("changed: %q", why)
	}
	// several passages are named, each once
	why := checkContributeRefs(true, "", strings.Repeat("```mermaid\ngraph TD\nA[https://a.example]-->B[<b>x</b>]\n```\n\n", 2))
	if strings.Count(why, "「") != 2 || !strings.Contains(why, address) || !strings.Contains(why, tag) {
		t.Errorf("two passages: %q", why)
	}
}

func TestContributeFlowAllow(t *testing.T) {
	for name, code := range map[string]string{
		"theme":            `%%{init: {"theme": "dark"}}%%` + "\ngraph TD\nA-->B",
		"theme, spaces":    "%%{ initialize : { 'theme' : 'forest' } }%%\r\ngraph TD\r\nA-->B",
		"front matter":     "---\ntitle: 流程：第 2 版 [草稿]\nconfig:\n  theme: neutral\n---\nflowchart LR\nA-->B",
		"shapes":           "flowchart TD\nA([开始]) --> B[[子程序]] --> C[(数据库)] --> D((圆)) --> E>旗帜]\nE --> F{判断} --> G{{六边形}} --> H[/平行四边形/] --> I[\\反向\\] --> J[/梯形\\] --> K[\\倒梯形/] --> L(((双圆)))",
		"arrows":           "flowchart LR\nA-->B---C-.->D==>E--o F--x G\nG<-->H\nH<-.->I\nI<==>J\nJ-- 文字 -->K\nK-->|是/否|L\nL ~~~ M\nA & B --> C & D",
		"comparisons":      "flowchart TD\nA{i<n} -->|是| B\nA -->|x<=10 && y>2| C\nB{数量 < 100} --> D{a<b?}\nD ==> E{i<j}",
		"subgraphs":        "flowchart TB\nsubgraph one [第一组：前端/后端]\ndirection LR\na1-->a2\nend\none --> two",
		"comments":         "graph TD\n%% style 说明：class 和 icon\nA-->B",
		"styles":           "flowchart LR\nA-->B:::hot\nstyle A fill:#f9f,stroke:#333,stroke-width:4px,stroke-dasharray: 5 5\nclassDef hot,cold fill:rgb(255,0,0),color:white;\nclass A,B cold\nlinkStyle 0,1 stroke:#ff3,stroke-width:4px",
		"one line":         "graph TD;A-->B;style A fill:#f9f;B-->C;",
		"words in labels":  "flowchart TD\nA[code style guide]-->B(style: 说明)\nB-->style1[样式 style]\nC[\"class icon (new) {x}\"]-->D[img: 图片]\nD-->E[调用 getUrl(id) 和 curl(命令)]",
		"line breaks":      "flowchart TD\nA[\"一<br>二<br/>三<BR />四\"]-->B[\"`**粗体** 和 _斜体_`\"]",
		"icons":            "flowchart TD\nA[fa:fa-car 汽车]-->B[\"#9829; #quot;引号#quot; &amp; 符号\"]",
		"protocols":        "flowchart LR\nA[浏览器] -->|HTTPS:443| B[\"HTTP:GET/POST\"]\nB -->|HTTP:8080| C[HTTP:请求]\nC -->|http: 80 端口。| D[读//写]\nD --> E[GET /api/v1/users/:id]",
		"nodes with data":  "flowchart TD\nA@{ shape: rect, label: \"x: y\" }\nB@{ shape: 'cyl' }\ne1@{ animate: true }\nC@{ icon: \"fa:user\", form: square }",
		"sequence":         "sequenceDiagram\nautonumber\nactor U as 用户\nparticipant S as 服务端\nU->>+S: 换一种 style 写法: x{y}; 再试\nS-->>-U: 200 OK (JSON) {\"code\": 0}\nU-)S: 异步\nU--xS: 失败\nU<<->>S: 双向\nNote over U,S: 说明<br/>第二行\nrect rgb(200, 150, 255)\nalt 库存 > 0\nS->>S: getUrl()\nelse 库存 <= 0\nS-->>U: 缺货\nend\nend\nloop i<n\nU->>S: 轮询\nend",
		"state":            "stateDiagram-v2\n[*] --> 待审核\n待审核 --> 已发布: 通过\nstate fork_state <<fork>>\nstate if_state <<choice>>\nif_state --> A: n < 0\nclassDef bad fill:#f00,color:white,font-weight:bold\nclass A bad\nnote right of A\n说明 icon\nend note\nA --> [*]",
		"class":            "classDiagram\nclass Shape {\n<<interface>>\n+String img\n+icon: string\n+List~Map~String, int~~ items\n+draw(style) void\n+getUrl() string\n}\n<<接口>> 图形\nclass Order {\n<<Aggregate Root>>\n}\nShape <|-- Box\nShape <|.. Oval\nBox \"1\" *-- \"*\" Side : has\nA <--> B\nstyle Box fill:#f9f",
		"class, backquote": "classDiagram\nclass `a b`\n`a b` <|-- C\nclassDef default fill:red",
		"entity relation":  "erDiagram\n客户 ||--o{ ORDER : 下单\nORDER ||--|{ LINE-ITEM : contains\nORDER {\nstring style PK \"主键\"\nint img\n}\nA }|..|{ B : uses",
		"gantt":            "gantt\ntitle 计划\ndateFormat YYYY-MM-DD\naxisFormat %m/%d\ntodayMarker stroke-width:5px,stroke:#0f0,opacity:0.5\nsection 样式 style\n设计 :done, a1, 2026-01-01, 3d\n开发 :crit, active, after a1, 5d",
		"pie":              "pie showData title 占比 100%\n\"甲 (50%)\" : 50\n\"乙\" : 50",
		"mind map":         "mindmap\n  root((style))\n    样式 style 一\n      ::icon(fa fa-book)\n    b[方框]\n    c))云((",
		"others":           "timeline\ntitle 历史\n2024 : 立项 : 上线\n2025 : 第二版",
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

// An image node may keep an uploaded file the original has, and no other.
func TestContributeFlowUploadedImage(t *testing.T) {
	node := func(file, label string) string {
		return contributeFlow("flowchart TD\nA@{ img: \"" + file + "\", label: \"" + label + "\" }")["html"]
	}
	base := node(contributeOldFile, "旧")
	if why := checkContributeRefs(false, base, node(contributeOldFile, "新")); why != "" {
		t.Errorf("refused: %s", why)
	}
	if why := checkContributeRefs(false, base, node("/static-file/kb/other.png", "新")); !strings.Contains(why, "站内文件") {
		t.Errorf("another file: %q", why)
	}
}
