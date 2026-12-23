package usecase

import (
	"strings"
	"testing"
)

// editorHTML is what the admin editor (@ctzhian/tiptap) writes for the
// nodes it has: it must pass unchanged.
const editorHTML = `<h1 id="t">标题</h1>
<p style="text-align: center"><span style="color: #ff0000; font-size: 16px">红字</span><mark data-color="#ffe066" style="background-color: #ffe066; color: inherit">高亮</mark><sub>1</sub><sup>2</sup><s>删</s><u>下</u><code>c</code></p>
<p><a target="_blank" rel="noopener noreferrer nofollow" href="https://example.com/a?b=1&amp;c=2">链接</a> <a href="/node/abc">站内</a> <a href="#anchor">锚点</a> <a href="mailto:a@example.com">信</a></p>
<img src="/static-file/a.png" width="300" style="width: 300px" data-align="center"><img src="data:image/png;base64,iVBORw0KGgo=">
<div data-node="alert" data-variant="info" data-type="icon"><p>提示</p></div>
<span data-tag="attachment" data-url="/static-file/x.pdf" data-title="x.pdf" data-size="12KB">x.pdf</span>
<div data-tag="attachment" data-url="https://example.com/x.zip" data-title="x.zip" data-size="1MB" data-view="1"></div>
<div data-type="flip-grid" data-cols="2"><div data-type="flip-grid-column" data-width="50"><p>a</p></div></div>
<table style="min-width: 50px"><colgroup><col style="min-width: 25px"><col></colgroup><tbody><tr><th colspan="1" rowspan="1" data-background-color="#eee"><p>h</p></th></tr><tr><td colspan="2" rowspan="1"><p>c</p></td></tr></tbody></table>
<ul data-type="taskList"><li data-type="taskItem" data-checked="true"><label><input type="checkbox" checked="checked"><span></span></label><div><p>任务</p></div></li></ul>
<details><summary>折叠</summary><div data-type="detailsContent"><p>内容</p></div></details>
<span data-type="inline-math" data-latex="\frac{a}{b}"></span><div data-type="block-math" data-latex="E=mc^2"></div>
<pre><code class="language-go">if a &lt; b { fmt.Println("&lt;script&gt;") }</code></pre>
<iframe src="https://player.bilibili.com/player.html?bvid=BV1" width="100%" height="400" data-type="bilibili" data-align="center" frameborder="0" allowfullscreen="true" autoplay="0" loop="0"></iframe>
<video src="/static-file/v.mp4" controls="true" width="100%"></video><audio src="https://example.com/a.mp3" controls="true"></audio>
<div data-type="flow" data-code="graph TD&#10;A[开始]--&gt;B&#10;click A href &quot;https://example.com&quot; _blank" data-width="100%"></div>
<blockquote><p>引用</p></blockquote><hr><ol start="3"><li><p>三</p></li></ol>
<!-- 注释 <script>alert(1)</script> -->`

const editorMarkdown = "# 标题\n\n正文 **粗** *斜* `List<String>` 和 [链接](https://example.com) ![图](/static-file/a.png)\n\n" +
	"```html\n<script>alert(1)</script>\n<iframe srcdoc=x></iframe>\n```\n\n" +
	"~~~\n<object data=x>\n~~~\n\n" +
	"<https://example.com/auto> <user@example.com>\n\n" +
	"| a | b |\n|---|---|\n| 1 < 2 | 3 > 2 |\n\n" +
	"<div data-node=\"alert\" data-variant=\"warning\"><p>提示</p></div>\n\n" +
	"[ref]: https://example.com/ref\n\n- [ ] 任务\n- [x] 完成\n\n$$E=mc^2$$\n"

func TestMCPContentAllowsEditorOutput(t *testing.T) {
	if f := CheckMCPContent(false, "", editorHTML); len(f) > 0 {
		t.Fatalf("editor HTML refused: %v", f)
	}
	if f := CheckMCPContent(true, "", editorMarkdown); len(f) > 0 {
		t.Fatalf("editor Markdown refused: %v", f)
	}
	if f := CheckMCPContent(false, "", ""); len(f) > 0 {
		t.Fatalf("empty: %v", f)
	}
}

func TestMCPContentRefusesHTML(t *testing.T) {
	for _, c := range []struct{ name, body, want string }{
		{"script", `<p>a</p><script>alert(1)</script>`, "<script>"},
		{"flowchart javascript link", `<div data-type="flow" data-code="graph TD&#10;A[x]&#10;click A href &quot;javascript:alert(1)&quot; _self"></div>`, "data-code（流程图）不能使用 javascript:"},
		{"flowchart callback", `<div data-type="flow" data-code="graph TD&#10;click A call alert(1)"></div>`, "click 回调"},
		{"flowchart security level", `<div data-type="flow" data-code="%%{init: {'securityLevel': 'loose'}}%%&#10;graph TD"></div>`, "安全设置"},
		{"script upper case", `<SCRIPT SRC=//x.example/a.js></SCRIPT>`, "<script>"},
		{"script mixed case", `<ScRiPt>alert(1)</sCrIpT>`, "<script>"},
		{"script nested in its name", `<scr<script>ipt>alert(1)</script>`, "不允许"},
		{"script in a table", `<table><tr><td><script>alert(1)</script></td></tr></table>`, "<script>"},
		{"style element", `<style>body{background:url(javascript:alert(1))}</style>`, "<style>"},
		{"object", `<object data="x.swf"></object>`, "<object>"},
		{"embed", `<embed src="x.swf">`, "<embed>"},
		{"svg onload", `<svg onload=alert(1)>`, "<svg>"},
		{"svg script", `<svg><script>alert(1)</script></svg>`, "<svg>"},
		{"svg animate href", `<svg><a><animate attributeName=href values=javascript:alert(1) /><text>x</text></a></svg>`, "<svg>"},
		{"svg use", `<svg><use href="data:image/svg+xml;base64,PHN2Zz4="/></svg>`, "<svg>"},
		{"math", `<math><mi xlink:href="javascript:alert(1)">x</mi></math>`, "<math>"},
		{"form", `<form action="javascript:alert(1)"><button>x</button></form>`, "<form>"},
		{"base", `<base href="https://evil.example/">`, "<base>"},
		{"meta refresh", `<meta http-equiv="refresh" content="0;url=javascript:alert(1)">`, "<meta>"},
		{"link import", `<link rel="import" href="x">`, "<link>"},
		{"noscript", `<noscript><p title="</noscript><img src=x onerror=alert(1)>"></noscript>`, "<noscript>"},
		{"template", `<template><script>alert(1)</script></template>`, "<template>"},
		{"event attribute", `<img src=x onerror=alert(1)>`, "onerror"},
		{"event attribute upper case", `<IMG SRC=x ONERROR="alert(1)">`, "onerror"},
		{"event attribute after slash", `<img/src="x"/onerror=alert(1)>`, "onerror"},
		{"event on allowed tag", `<p onclick="alert(1)">x</p>`, "onclick"},
		{"event on details", `<details open ontoggle=alert(1)>`, "ontoggle"},
		{"javascript href", `<a href="javascript:alert(1)">x</a>`, "javascript:"},
		{"javascript href upper case", `<a href="JaVaScRiPt:alert(1)">x</a>`, "javascript:"},
		{"javascript href leading space", `<a href="  javascript:alert(1)">x</a>`, "javascript:"},
		{"javascript href tab inside", "<a href=\"java\tscript:alert(1)\">x</a>", "javascript:"},
		{"javascript href decimal entity", `<a href="&#106;avascript:alert(1)">x</a>`, "javascript:"},
		{"javascript href hex entity no semicolon", `<a href="&#x6A&#x61;vascript:alert(1)">x</a>`, "javascript:"},
		{"javascript href named entities", `<a href="javascript&colon;alert&lpar;1&rpar;">x</a>`, "javascript:"},
		{"javascript href entity tab", `<a href="jav&#x09;ascript:alert(1)">x</a>`, "javascript:"},
		{"javascript href newline entity", `<a href="jav&NewLine;ascript:alert(1)">x</a>`, "javascript:"},
		{"javascript unquoted", `<a href=javascript:alert(1)>x</a>`, "javascript:"},
		{"vbscript", `<a href="vbscript:msgbox(1)">x</a>`, "vbscript:"},
		{"javascript in a data attribute", `<span data-tag="attachment" data-url="javascript:alert(1)">x</span>`, "javascript:"},
		{"javascript img src", `<img src="javascript:alert(1)">`, "javascript:"},
		{"javascript video src", `<video src="javascript:alert(1)"></video>`, "javascript:"},
		{"data html link", `<a href="data:text/html;base64,PHNjcmlwdD4=">x</a>`, "data:"},
		{"data svg image", `<img src="data:image/svg+xml;base64,PHN2Zz4=">`, "data:"},
		{"data svg upper case", `<img src="DATA:IMAGE/SVG+XML,<svg onload=alert(1)>">`, "data:"},
		{"data entity encoded", `<img src="&#100;ata:text/html,x">`, "data:"},
		{"srcdoc", `<iframe srcdoc="<script>alert(1)</script>"></iframe>`, "srcdoc"},
		{"iframe javascript", `<iframe src="javascript:alert(1)"></iframe>`, "javascript:"},
		{"iframe data", `<iframe src="data:text/html,<script>alert(1)</script>"></iframe>`, "data:"},
		{"iframe relative", `<iframe src="/admin"></iframe>`, "http 或 https"},
		{"iframe without src", `<iframe></iframe>`, "http 或 https"},
		{"iframe sandbox", `<iframe src="https://example.com" sandbox="allow-scripts"></iframe>`, "sandbox"},
		{"iframe allow", `<iframe src="https://example.com" allow="camera"></iframe>`, "allow"},
		{"iframe style", `<iframe src="https://example.com" style="position:fixed"></iframe>`, "style"},
		{"style url", `<p style="background:url(https://x.example/a.png)">x</p>`, "url()"},
		{"style expression", `<p style="width: expression(alert(1))">x</p>`, "expression()"},
		{"style escape", `<p style="background:\75rl(x)">x</p>`, "反斜杠"},
		{"style comment", `<p style="background:u/**/rl(x)">x</p>`, "注释"},
		{"style entity encoded url", `<p style="background:&#117;rl(x)">x</p>`, "url()"},
		{"style import", `<p style="@import 'x'">x</p>`, "@import"},
		{"input text", `<input type="text" value="x">`, "<input>"},
		{"input image", `<input type="image" src="javascript:alert(1)">`, "<input>"},
		{"unknown tag", `<section><p>x</p></section>`, "<section>"},
		{"textarea", `<textarea><script>alert(1)</script></textarea>`, "<textarea>"},
		{"button", `<button formaction="javascript:alert(1)">x</button>`, "<button>"},
	} {
		f := CheckMCPContent(false, "", c.body)
		if len(f) == 0 {
			t.Errorf("%s: not refused", c.name)
			continue
		}
		joined := ""
		for _, x := range f {
			joined += x.String() + "\n"
		}
		if !strings.Contains(joined, c.want) {
			t.Errorf("%s: findings %q do not mention %q", c.name, joined, c.want)
		}
	}
}

func TestMCPContentRefusesMarkdown(t *testing.T) {
	for _, c := range []struct{ name, body, want string }{
		{"raw script", "# t\n\n<script>alert(1)</script>\n", "<script>"},
		{"script after inline code", "`code` <script>alert(1)</script>", "<script>"},
		{"unclosed inline code is text", "`` x <script>alert(1)</script>", "<script>"},
		{"html block", "<div>\n<img src=x onerror=alert(1)>\n</div>\n", "onerror"},
		{"svg", "<svg><script>alert(1)</script></svg>", "<svg>"},
		{"inline link javascript", "[x](javascript:alert(1))", "javascript:"},
		{"inline link upper case", "[x](JAVASCRIPT:alert(1))", "javascript:"},
		{"inline link entity", "[x](&#106;avascript:alert(1))", "javascript:"},
		{"inline link backslash escape", "[x](javascript\\:alert(1))", "javascript:"},
		{"inline link angle brackets", "[x](<javascript:alert(1)>)", "javascript:"},
		{"nested brackets", "[a [b] c](javascript:alert(1))", "javascript:"},
		{"image data svg", "![x](data:image/svg+xml;base64,PHN2Zz4=)", "data:"},
		{"reference", "[x][r]\n\n[r]: javascript:alert(1)\n", "javascript:"},
		{"autolink", "<javascript:alert(1)>", "javascript:"},
		{"autolink data", "<data:text/html,x>", "data:"},
		{"html link", `<a href="javascript:alert(1)">x</a>`, "javascript:"},
		{"bare iframe", "a <iframe> b", "<iframe> 的 src"},
		{"bare input", "a <input> b", "<input> 只允许"},
		{"script after a closed fence", "```\ncode\n```\n<script>alert(1)</script>\n", "<script>"},
		{"fence of other char does not close", "~~~\n```\n~~~\n<script>x</script>", "<script>"},
		// the review's cases: lone backticks in two paragraphs, a backtick
		// in an attribute, a fence inside <pre>, a reference address on
		// the next line
		{"lone backticks", "说明：反引号 ` 用来标记代码\n\n<iframe src=\"data:text/html,<script>alert(1)</script>\"></iframe>\n\n再来一个 ` 结束", "data:"},
		{"backtick in attribute", "<p title=\"`\">\n<iframe src=\"javascript:alert(1)\"></iframe>\n<img src=x onerror=alert(1)>\n</p><p title=\"`\">x</p>", "onerror"},
		{"fence in pre", "<pre>\n```\n<img src=y onerror=alert(1)>\n```\n</pre>", "onerror"},
		{"reference on next line", "[x][id]\n\n[id]:\n  javascript:alert(1)", "javascript:"},
		// code the editor might not show as code (tier 2): only what is
		// harmful wherever it ends up counts there, and it is refused
		{"tilde before a code span", "用法示例 ~`<iframe src=\"data:text/html,x\"></iframe>`", "<iframe> 只能加载 http 或 https 地址（在代码里"},
		{"dollar tilde before a code span", "$~`<iframe src=\"data:text/html,x\"></iframe>`", "data:text/html"},
		{"code span over an empty list item", "示例代码 `a\n1. \nx <iframe src=\"data:text/html,x\"></iframe> b`", "<iframe>"},
		{"code span over an empty bullet", "示例代码 `a\n* \nx <iframe src=\"data:text/html,x\"></iframe> b`", "<iframe>"},
		{"code span over a tabbed item", "1.  a ``\n \t1. \n  x <iframe src=\"data:text/html,x\"></iframe>\n \tb``", "<iframe>"},
		{"indented line after a quote", "> -\n    <iframe src=\"data:text/html,x\"></iframe>", "<iframe>"},
		{"indented line after a quoted rule", "- a\n> ---\n    <iframe src=\"data:text/html,x\"></iframe>", "<iframe>"},
		{"tab line after a quoted item", "> 1.\n\t<a href=\"javascript:x\">a</a>", "javascript:"},
		{"later span after a broken one", "~a `b~ c` `<iframe src=\"data:text/html,x\"></iframe>`", "<iframe>"},
		{"tag before span", "<a_b title=\"`\"> <iframe src=\"data:text/html,x\"></iframe> `", "data:text/html"},
		{"pipe in table code", "| a |\n| - |\n| `x|<iframe src=\"data:text/html,x\"></iframe>` |", "<iframe>"},
		{"code in image description", "![ `<iframe src=\"data:text/html,x\"></iframe>` ](https://example.com/a.png)", "<iframe>"},
		{"link in code", "`[x](javascript:alert(1))`", "javascript:"},
		{"entity link in code", "`[x](&#106;avascript:alert(1))`", "javascript:"},
		{"autolink in code", "`<vbscript:x>`", "vbscript:"},
		{"javascript href in code", "`<a href=\"javascript:;\">`", "javascript:"},
		{"iframe javascript in code", "`<iframe src=\"javascript:x\"></iframe>`", "<iframe>"},
		{"iframe srcdoc in code", "`<iframe srcdoc=\"x\"></iframe>`", "srcdoc"},
		{"embed in code", "`<embed src=\"data:text/html,x\">`", "<embed>"},
		{"object in code", "    <object data=\"x.swf\"></object>", "<object>"},
		{"flowchart attribute in code", "`<div data-code=\"click A call f()\">`", "click 回调"},
		{"escaped iframe", "\\<iframe src=data:text/html,x>", "<iframe>"},
		{"not a tag name, javascript", "$a<iframe$ src=javascript:x>", "javascript:"},
		{"long tag in code", "`" + `<b title="` + strings.Repeat("x", mdLongTag), "没有结束（超过 64KB）"},
		// fenced code not written the plainest way (tier 2)
		{"alert container", ":::alert\n```\n<iframe src=\"data:text/html,x\"></iframe>\n```\n:::", "<iframe>"},
		{"fence in an open container", ":::alert\n\n```\n<iframe src=\"data:text/html,x\"></iframe>\n```", "<iframe>"},
		{"math block around fence", "$$\n\n```\n$$\n<iframe src=\"data:text/html,x\"></iframe>\n```", "<iframe>"},
		{"closer marked accepts", "```\nx\n```~\n<iframe src=\"data:text/html,x\"></iframe>\n```", "<iframe>"},
		{"unclosed fence", "```\n<iframe src=\"data:text/html,x\"></iframe>", "<iframe>"},
		{"indented fence", " ```\n<iframe src=\"data:text/html,x\"></iframe>\n```", "<iframe>"},
		{"fence in a list", "- a\n\n  ```\n  <iframe src=\"data:text/html,x\"></iframe>\n  ```", "<iframe>"},
		{"fence behind a formula", "$$x$$```js\nfoo\n```\n<iframe src=\"data:text/html,x\"></iframe>\n```", "<iframe>"},
		{"fence behind a container", ":::alert\na\n:::```js\nfoo\n```\n<iframe src=\"data:text/html,x\"></iframe>\n```", "<iframe>"},
		{"fence in an open tag", "<div\n\n```\n>\n<iframe src=\"data:text/html,x\"></iframe>\n```", "<iframe>"},
		{"fence in an open end tag", "a\n</div\n\n```\n>\n<iframe src=\"data:text/html,x\"></iframe>\n```", "<iframe>"},
		{"fence with a formula", "a\n~~~$$\n<iframe src=\"data:text/html,x\"></iframe>\n~~~", "<iframe>"},
		{"fence after a stray fence line", "  ```\n\n```\n<iframe src=\"data:text/html,x\"></iframe>\n```", "<iframe>"},
		{"fence after an open comment", "<!--\n\n```\n<iframe src=\"data:text/html,x\"></iframe>\n```\n\n-->", "<iframe>"},
		{"fence after an open pre", "<pre>\n\n```\n<iframe src=\"data:text/html,x\"></iframe>\n```\n</pre>", "<iframe>"},
		{"closer with a tab", "```\na\n```\t\n\n```\n<iframe src=\"data:text/html,x\"></iframe>\n```", "<iframe>"},
		{"indented code in list", "- a\n\n      <iframe src=\"data:text/html,x\"></iframe>", "<iframe>"},
		// marked reads on over the fence: an HTML block the CommonMark
		// parser does not see, a reference definition over lines
		{"fence after a tag line", "# t\n<a_b>\n```\n<iframe src=\"data:text/html,x\"></iframe>\n```", "<iframe>"},
		{"fence after a processing instruction", "<?x\n\nfoo?>```\n```\n<iframe src=\"data:text/html,x\"></iframe>\n```", "<iframe>"},
		{"fence after the end of an instruction", "<?x\n\nfoo?>```\n\n```\n<iframe src=\"data:text/html,x\"></iframe>\n```", "<iframe>"},
		{"fence after an unended instruction", "<?>\n\n```\n<iframe src=\"data:text/html,x\"></iframe>\n```", "<iframe>"},
		{"fence after a declaration", "<!x\n\n```\n>\n<iframe src=\"data:text/html,x\"></iframe>\n```", "<iframe>"},
		{"fence after CDATA", "<![cdata[\n\n```\n]]>\n<iframe src=\"data:text/html,x\"></iframe>\n```", "<iframe>"},
		{"pre with a form feed", "# 示例\n\n<pre\fa</script>xa\n\n```\n<iframe src=\"data:text/html,x\"></iframe>\n```", "<iframe>"},
		{"pre with a no-break space", "示例 `a\n<pre\u00a0x>`\n\n```\n<iframe src=\"data:text/html,x\"></iframe>\n```", "<iframe>"},
		{"textarea with an ideographic space", "<textarea\u3000x\n\n```\n<iframe src=\"data:text/html,x\"></iframe>\n```", "<iframe>"},
		{"script ended by another name", "<script\v\n</pre>\n\n```\n<iframe src=\"data:text/html,x\"></iframe>\n```", "<iframe>"},
		{"style ended by another name", "<style>\n</pre>\n\n```\n<iframe src=\"data:text/html,x\"></iframe>\n```", "<iframe>"},
		{"title over a blank line", "# 说明\n\n[a]: https://example.com \"\n\n```\"\n<iframe src=\"data:text/html,x\"></iframe>\n```", "<iframe>"},
		{"single quoted title", "[a]: https://example.com '\n```'\n<iframe src=\"data:text/html,x\"></iframe>\n```", "<iframe>"},
		{"parenthesized title on the next line", "[a]:\n  https://example.com\n  (\n\n```)\n<iframe src=\"data:text/html,x\"></iframe>\n```", "<iframe>"},
		{"title with an escaped quote", "[a]: /u \"x\\\\\"\n\n```\"\n<iframe src=\"data:text/html,x\"></iframe>\n```", "<iframe>"},
		{"label over lines", "[a\n```\n]: x\n<iframe src=\"data:text/html,x\"></iframe>\n```", "<iframe>"},
		{"label over a blank line", "[a\n\n```\n]: x\n<iframe src=\"data:text/html,x\"></iframe>\n```", "<iframe>"},
		{"destination on the fence line", "[a]:\n```\n<iframe src=\"data:text/html,x\"></iframe>\n```", "<iframe>"},
		// flowcharts, in any tier
		{"mermaid javascript link", "```mermaid\ngraph TD\nA[x]-->B\nclick A href \"javascript:alert(1)\" _self\n```", "javascript:"},
		{"mermaid callback", "```mermaid\ngraph TD\nA-->B\nclick A call alert(1)\n```", "click 回调"},
		{"mermaid bare callback", "```mermaid\ngraph TD\nA-->B\nclick A alert\n```", "click 回调"},
		{"mermaid statement after ;", "```mermaid\ngraph TD; A-->B; click A call x()\n```", "click 回调"},
		{"mermaid class callback", "```mermaid\nclassDiagram\nclass A\ncallback A \"f\"\n```", "click 回调"},
		{"mermaid security level", "```mermaid\n%%{init: {\"securityLevel\": \"loose\"}}%%\ngraph TD\nA-->B\n```", "安全设置"},
		{"mermaid front matter", "```mermaid\n---\nconfig:\n  securityLevel: loose\n---\ngraph TD\nA-->B\n```", "安全设置"},
		{"mermaid data link", "```mermaid\ngraph TD\nA-->B\nclick A \"data:text/html,x\"\n```", "click"},
		{"mermaid in a list", "- a\n\n  ```mermaid\n  graph TD\n  click A call x()\n  ```", "click 回调"},
		{"mermaid in a quote", "> ```mermaid\n> graph TD\n> click A href \"javascript:x\"\n> ```", "javascript:"},
		{"mermaid unclosed", "```mermaid\ngraph TD\nclick A call x()", "click 回调"},
		{"mermaid with tilde fence", "~~~ mermaid\ngraph TD\nclick A call x()\n~~~", "click 回调"},
		{"mermaid links", "```mermaid\nsequenceDiagram\nparticipant A\nlinks A: {\"打开\": \"javascript#58;x\"}\nA->>B: hi\n```", "javascript:"},
		{"mermaid links not http", "```mermaid\nsequenceDiagram\nlinks A: {\"打开\": \"//example.com\"}\n```", "links"},
		{"mermaid link not http", "```mermaid\nsequenceDiagram\nlink A: 文档 @ ftp://example.com\n```", "links"},
		{"mermaid html entity", "```mermaid\ngraph TD\nA-->B\nclick A \"javascript&#58;x\"\n```", "javascript:"},
		{"mermaid data iframe", "```mermaid\ngraph TD\nA[\"<iframe src='data&colon;text/html,x'>\"]\n```", "data:text/html"},
		{"mermaid data object", "```mermaid\ngraph TD\nA[\"<object data='data:image/svg+xml,x'>\"]\n```", "data:"},
	} {
		f := CheckMCPContent(true, "", c.body)
		if len(f) == 0 {
			t.Errorf("%s: not refused", c.name)
			continue
		}
		joined := ""
		for _, x := range f {
			joined += x.String() + "\n"
		}
		if !strings.Contains(joined, c.want) {
			t.Errorf("%s: findings %q do not mention %q", c.name, joined, c.want)
		}
	}
	// HTML rules also apply in an HTML body to things that only look like
	// Markdown (no masking of backticks there)
	if f := CheckMCPContent(false, "", "`<script>alert(1)</script>`"); len(f) == 0 {
		t.Error("HTML body: backticks hid a script")
	}
}

// Code examples stay writable: anything in a plain top-level fenced block,
// and in other code whatever is not dangerous (unknown tags, generics,
// allowed tags); formulas and escaped "<" are not tags.
func TestMCPContentAllowsMarkdownCode(t *testing.T) {
	for _, body := range []string{
		"```html\n<script>alert(1)</script>\n<iframe src=\"data:text/html,x\"></iframe>\n```",
		"说明\n\n```html\n<script>x</script>\n```\n\n后文 `x` 和\n\n~~~\n<img src=x onerror=alert(1)>\n~~~\n",
		"````md\n```\n<script>x</script>\n```\n````",
		"```\n<script>a</script>\n```\n\n```\n<script>b</script>\n```",
		"$$E=mc^2$$\n\n```html\n<script>x</script>\n```\n\n$$a$$",
		":::alert\n提示\n:::\n\n```html\n<script>x</script>\n```",
		"<!-- 注释 -->\n\n```html\n<script>x</script>\n```",
		"<pre>a</pre>\n\n```html\n<script>x</script>\n```",
		"```js \n<script>x</script>\n```   \n",
		"用 `List<String>` 和 `Map<K, V>` 表示，`<div class=\"x\">` 是容器。",
		"示例：\n\n    List<String> a;\n    <b>粗</b>\n\n结束",
		"1. 第一步\n\n   ```java\n   List<Integer> a = new ArrayList<>();\n   ```\n\n2. 第二步",
		"> 引用：\n>\n> ```\n> <span>x</span>\n> ```",
		"| 类型 | 说明 |\n| --- | --- |\n| `Optional<T>` | 可选 |",
		"公式 $a<b$ 成立，所以 c > d。",
		"用 \\<name> 表示占位，\\<x y=1> 也是。",
		"```mermaid\ngraph TD\nA[开始]-->B{判断}\nclick A href \"https://example.com/a\" _blank\nclick B \"https://example.com/b\" \"提示\"\n```",
		"```mermaid\n%%{init: {\"theme\": \"dark\"}}%%\nsequenceDiagram\nA->>B: hi\n```",
		"```mermaid\nsequenceDiagram\nA->>B: hi\nlink A: 文档 @ https://example.com\nlinks B: {\"仪表盘\": \"https://example.com/d\", \"wiki\": \"http://example.com/w\"}\n```",
		"```mermaid\ngraph LR\nA-->|调用 callback|B\n```",
		// a fence right after a paragraph, a list or a quote
		"text\n```\n<script>x</script>\n```",
		"- a\n```\n<script>x</script>\n```",
		"> a\n```\n<script>x</script>\n```",
		"```\na\n```\n```\n<script>x</script>\n```",
		// a reference definition on one line, a closed HTML block
		"[a]: https://example.com \"标题\"\n[b]: https://example.com/b (说明)\n\n```html\n<script>x</script>\n```",
		"<?xml version=\"1.0\"?>\n\n```html\n<script>x</script>\n```",
		"<!DOCTYPE html>\n\n```html\n<script>x</script>\n```",
		// normal documents the review found refused
		"代码如下：\n```html\n<script src=\"https://cdn.example.com/a.js\"></script>\n<div onclick=\"go()\">x</div>\n```\n",
		"1. 安装依赖\n\n   ```bash\n   npm i\n   ```\n\n2. 完成\n\n```html\n<script src=\"https://cdn.example.com/a.js\"></script>\n<div onclick=\"go()\">x</div>\n```\n",
		"- 第一步\n\n  ```bash\n  npm i\n  ```\n\n```html\n<script src=\"https://cdn.example.com/a.js\"></script>\n<div onclick=\"go()\">x</div>\n```\n",
		"> 提示\n> ```bash\n> npm i\n> ```\n\n```html\n<script src=\"https://cdn.example.com/a.js\"></script>\n<div onclick=\"go()\">x</div>\n```\n",
		"在 head 里加 `<meta charset=\"utf-8\">`",
		"引入 `<link rel=\"stylesheet\" href=\"a.css\">`",
		"使用 `<script>` 标签加载",
		"`<iframe>` 嵌入视频",
		"`<style>` 写样式",
		"`<svg>` 图标",
		"事件 `onclick` 与 `<button onclick=\"f()\">`",
		"- `<script>` 列表里提到",
		"| 标签 | 说明 |\n|---|---|\n| `<script>` | 脚本 |\n",
		"    缩进代码 <script>\n",
		"> **注意**：`<style>` 会被过滤",
		"`<img src=x onerror=alert(1)>` 是 XSS 示例",
		"`<iframe src=\"https://example.com/v\"></iframe>` 和 `<x onclick=alert(1)>`",
		"示例 `<a href=\"https://example.com\">` 和 `<img src=\"data:image/png;base64,AA\">`",
	} {
		if f := CheckMCPContent(true, "", body); len(f) > 0 {
			t.Errorf("%q refused: %v", body, f)
		}
	}
}

// A tag that does not end within 64 KB is refused (the editor would read
// everything after it as part of the tag), in code too; one that ends
// just within is checked as any other.
func TestMCPMarkdownLongTag(t *testing.T) {
	long := func(n int) string { return `<b title="` + strings.Repeat("x", n) }
	for _, body := range []string{long(mdLongTag) + "\n\n后文", "`" + long(mdLongTag) + "`"} {
		f := CheckMCPContent(true, "", body)
		if len(f) != 1 || !strings.Contains(f[0].What, "没有结束（超过 64KB）") {
			t.Errorf("%d bytes: %v", len(body), f)
		}
	}
	within := long(mdLongTag-20) + `">粗</b>`
	if f := CheckMCPContent(true, "", within); len(f) > 0 {
		t.Errorf("tag ending within 64 KB refused: %v", f)
	}
	if f := CheckMCPContent(true, "", long(mdLongTag-40)+`" onclick="x">粗</b>`); len(f) != 1 || !strings.Contains(f[0].What, "onclick") {
		t.Errorf("long tag with a handler: %v", f)
	}
}

// What the body already had is not held against a write; anything new,
// even of the same kind, is.
func TestMCPContentOnlyNewFindings(t *testing.T) {
	old := "<p>a</p>\n<script>track()</script>\n<p>b</p>"
	if f := CheckMCPContent(false, old, strings.Replace(old, "<p>a</p>", "<p>changed</p>", 1)); len(f) > 0 {
		t.Fatalf("untouched old script refused: %v", f)
	}
	if f := CheckMCPContent(false, old, old+"\n<script>track()</script>"); len(f) != 1 {
		t.Fatalf("a second copy of the old script: %v", f)
	}
	f := CheckMCPContent(false, old, strings.Replace(old, "track()", "steal()", 1))
	if len(f) != 1 || f[0].Line != 2 || !strings.Contains(f[0].What, "<script>") {
		t.Fatalf("changed script body: %v", f)
	}
	if f := CheckMCPContent(false, old, strings.Replace(old, "<script>", "<script src=x>", 1)); len(f) != 1 {
		t.Fatalf("changed script tag: %v", f)
	}
	oldMD := "[a](javascript:old())\n\ntext"
	if f := CheckMCPContent(true, oldMD, oldMD+" more"); len(f) > 0 {
		t.Fatalf("untouched old markdown link refused: %v", f)
	}
	if f := CheckMCPContent(true, oldMD, oldMD+"\n[b](javascript:new())"); len(f) != 1 || f[0].Line != 4 {
		t.Fatalf("new markdown link: %v", f)
	}
	// an example in code (tier 2) stays excused while it stays in code;
	// moved out of code it is new
	iframe := `<iframe src="data:text/html,x"></iframe>`
	for _, c := range []struct{ name, old, moved string }{
		{"list fence", "- 示例\n\n  ```html\n  " + iframe + "\n  ```\n", iframe + "\n"},
		{"inline code", "示例 `" + iframe + "`\n", "示例 " + iframe + "\n"},
		{"quote fence", "> ```\n> " + iframe + "\n> ```\n", iframe + "\n"},
		{"escaped", "示例 \\" + iframe + "\n", "示例 " + iframe + "\n"},
	} {
		if f := CheckMCPContent(true, c.old, c.old+"\n后文\n"); len(f) > 0 {
			t.Errorf("%s: untouched old example refused: %v", c.name, f)
		}
		if f := CheckMCPContent(true, c.old, "示例\n\n> `"+iframe+"`\n"); len(f) > 0 {
			t.Errorf("%s: example moved to other code refused: %v", c.name, f)
		}
		if f := CheckMCPContent(true, c.old, c.moved); len(f) == 0 {
			t.Errorf("%s: example moved out of code not refused", c.name)
		}
	}
	// what was outside code may go into code
	if f := CheckMCPContent(true, iframe+"\n", "示例 `"+iframe+"`\n"); len(f) > 0 {
		t.Errorf("old iframe put in code refused: %v", f)
	}
}

func TestMCPContentErrorNamesPlaces(t *testing.T) {
	body := "<p>1</p>\n<p>2</p>\n<img src=x onerror=alert(1)>\n" + strings.Repeat("<script>x</script>\n", 12)
	f := CheckMCPContent(false, "", body)
	if len(f) != 13 || f[0].Line != 3 || f[1].Line != 4 {
		t.Fatalf("findings: %v", f)
	}
	msg := mcpContentError(f).Error()
	for _, want := range []string{"第 3 行", "onerror", "第 4 行", "另有 3 处", "整次写入已拒绝"} {
		if !strings.Contains(msg, want) {
			t.Errorf("message %q lacks %q", msg, want)
		}
	}
}
