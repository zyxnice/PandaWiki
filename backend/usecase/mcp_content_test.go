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
<blockquote><p>引用</p></blockquote><hr><ol start="3"><li><p>三</p></li></ol>
<!-- 注释 <script>alert(1)</script> -->`

const editorMarkdown = "# 标题\n\n正文 **粗** *斜* `<script>alert(1)</script>` 和 [链接](https://example.com) ![图](/static-file/a.png)\n\n" +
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
		{"script after a closed fence", "```\ncode\n```\n<script>alert(1)</script>\n", "<script>"},
		{"fence of other char does not close", "~~~\n```\n~~~\n<script>x</script>", "<script>"},
		// the review's cases: lone backticks in two paragraphs, a backtick
		// in an attribute, a fence inside <pre>, a reference address on
		// the next line
		{"lone backticks", "说明：反引号 ` 用来标记代码\n\n<iframe src=\"data:text/html,<script>alert(1)</script>\"></iframe>\n\n再来一个 ` 结束", "data:"},
		{"backtick in attribute", "<p title=\"`\">\n<iframe src=\"javascript:alert(1)\"></iframe>\n<img src=x onerror=alert(1)>\n</p><p title=\"`\">x</p>", "onerror"},
		{"fence in pre", "<pre>\n```\n<img src=y onerror=alert(1)>\n```\n</pre>", "onerror"},
		{"reference on next line", "[x][id]\n\n[id]:\n  javascript:alert(1)", "javascript:"},
		// code the editor does not show as code
		{"sub over backtick", "~a`~ <iframe src=\"data:text/html,x\"></iframe> `", "同一段前面的 ~ 可能在这段代码里结束"},
		{"later span after a broken one", "~a `b~ c` `<script>x</script>`", "同一段前面的行内代码"},
		{"tag before span", "<a_b title=\"`\"> <script>x</script> `", "<script>"},
		{"pipe in table code", "| a |\n| - |\n| `x|<script>x</script>` |", "<script>"},
		{"pipe in code of a table to marked", "a | b\n- | -\n`x | <script>x</script>`", "行内代码里有 |"},
		{"code in image description", "![ `<script>x</script>` ](https://example.com/a.png)", "在图片说明里"},
		{"alert container", ":::alert\n```\n<script>x</script>\n```\n:::", "::: 开头的行"},
		{"math block around fence", "$$\n```\n$$\n<script>x</script>\n```", "$$ 公式标记"},
		{"closer marked accepts", "```\nx\n```~\n<script>x</script>\n```", "像结束标记的行"},
		{"unclosed fence", "```\n<script>x</script>", "没有结束标记"},
		{"indented code in list", "- a\n\n      <script>x</script>", "<script>"},
		{"unclosed quote hides nothing", "<b title='\n\n<iframe src=\"data:text/html,x\"></iframe>", "data:"},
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

// Code examples stay writable: code spans, fenced blocks (also in lists
// and quotes), indented blocks at the top level, code in tables.
func TestMCPContentAllowsMarkdownCode(t *testing.T) {
	for _, body := range []string{
		"用 `<script>` 和 `<iframe src=\"data:text/html,x\">` 演示。",
		"**注意**：不要写 `<a href=\"javascript:x\">`。链接 [文档](https://example.com) 之后的 `<svg onload=x>`",
		"**注意** `<script>` 和 ~~删除~~ 以及 **另一处**",
		"示例：\n\n    <script>alert(1)</script>\n    <iframe src=\"javascript:alert(1)\"></iframe>\n\n结束",
		"1. 第一步\n\n   ```html\n   <script src=\"a.js\"></script>\n   ```\n\n2. 第二步",
		"> 引用：\n>\n> ```\n> <script>x</script>\n> ```",
		"| 标签 | 说明 |\n| --- | --- |\n| `<script>` | 脚本 |",
		"````md\n```\n<script>x</script>\n```\n````",
		"$$E=mc^2$$\n\n```html\n<script>x</script>\n```\n\n$$a$$",
	} {
		if f := CheckMCPContent(true, "", body); len(f) > 0 {
			t.Errorf("%q refused: %v", body, f)
		}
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
