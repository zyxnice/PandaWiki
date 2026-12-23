package usecase

import (
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	xhtml "golang.org/x/net/html"
)

const contributeOldFile = "/static-file/kb/old.png"

func TestContributeRefusesNewResources(t *testing.T) {
	base := `<p>原文</p><img src="` + contributeOldFile + `"><span data-tag="attachment" data-url="/static-file/kb/old.pdf"></span><iframe src="https://video.example.com/1"></iframe>`
	baseMD := "原文\n\n![图](" + contributeOldFile + ")\n"
	for name, c := range map[string]struct {
		md   bool
		body string
	}{
		"new uploaded image":        {false, `<img src="/static-file/kb/other.png">`},
		"new external image":        {false, `<img src="https://img.example.com/a.png">`},
		"new data image":            {false, `<img src="data:image/png;base64,AAAA">`},
		"srcset":                    {false, `<img src="` + contributeOldFile + `" srcset="https://img.example.com/a.png 2x">`},
		"poster":                    {false, `<video src="` + contributeOldFile + `" poster="https://img.example.com/a.png"></video>`},
		"audio":                     {false, `<audio src="https://img.example.com/a.mp3"></audio>`},
		"iframe":                    {false, `<iframe src="https://video.example.com/2"></iframe>`},
		"inline attachment":         {false, `<span data-tag="attachment" data-url="https://img.example.com/a.zip"></span>`},
		"download link":             {false, `<a href="https://img.example.com/a.zip" download="a">a</a>`},
		"unknown attribute":         {false, `<div data-image="https://img.example.com/a.png"></div>`},
		"link to an uploaded file":  {false, `<a href="/static-file/kb/other.pdf">x</a>`},
		"uploaded file in text":     {false, `<p>/static-file/kb/other.pdf</p>`},
		"percent encoded":           {false, `<a href="/%73tatic-file/kb/other.pdf">x</a>`},
		"encoded twice":             {false, `<a href="/%2573tatic-file/kb/other.pdf">x</a>`},
		"entities":                  {false, `<a href="/&#115;tatic-file/kb/other.pdf">x</a>`},
		"backslashes":               {false, `<a href="\static-file\kb\other.pdf">x</a>`},
		"upper case":                {false, `<a href="/STATIC-FILE/kb/other.pdf">x</a>`},
		"split by a line break":     {false, "<a href=\"/stat\nic-file/kb/other.pdf\">x</a>"},
		"key split by a line break": {false, "<a href=\"/static-file/kb/ot\nher.pdf\">x</a>"},
		"parent directory":          {false, `<a href="/static-file/kb/old.png/../other.pdf">x</a>`},
		"other host":                {false, `<a href="https://wiki.example.com/static-file/kb/other.pdf">x</a>`},

		"md image":                {true, "![x](https://img.example.com/a.png)"},
		"md uploaded image":       {true, "![x](/static-file/kb/other.png)"},
		"md image in brackets":    {true, "![x](<https://img.example.com/a.png>)"},
		"md nested brackets":      {true, "![a [b] c](https://img.example.com/a.png)"},
		"md reference image":      {true, "![x][r]\n\n[r]: https://img.example.com/a.png"},
		"md collapsed reference":  {true, "![r]\n\n[r]: https://img.example.com/a.png"},
		"md html image":           {true, "text <img src=\"https://img.example.com/a.png\"> text"},
		"md html after a quote":   {true, "<p title=\"<img src=https://img.example.com/a.png>"},
		"md link to a file":       {true, "[x](/static-file/kb/other.pdf)"},
		"md escaped file":         {true, `[x](/static\-file/kb/other.pdf)`},
		"md file in a code block": {true, "```\n/static-file/kb/other.pdf\n```\n"},
		"md code in a tag":        {true, "<b>x `<img src=\"https://img.example.com/a.png\">` y</b>"},
		"md address before code":  {true, "https://example.com/`<img src=\"https://img.example.com/a.png\">`"},
		"md tag not finished":     {true, "<img src=https://img.example.com/a.png"},
		// the editor's ordered lists cut two characters off every line of an
		// item, here a backtick, a quote and a bracket
		"md cut code":          {true, "1. a\n\n `<img src=\"https://img.example.com/a.png\">`"},
		"md cut code, quoted":  {true, "\n> 1. a\n>\n>  `<img src=https://img.example.com/a.png>`b"},
		"md formula in code":   {true, "\na `$$x` b\n\n> `![x](https://img.example.com/a.png)$$</b>`"},
		"md cut attribute":     {true, "1. a\n   <img title=\n \"x src=https://img.example.com/a.png\" >"},
		"md cut alt":           {true, "1. a\n   ![a\n ](" + contributeOldFile + ") b](https://img.example.com/a.png)"},
		"md youtube":           {true, ":::youtube {src=\"https://www.youtube.com/watch?v=abcdefghijk\"} :::"},
		"md youtube, 2 lines":  {true, "text\n:::youtube\n{src=\"https://www.youtube.com/watch?v=abcdefghijk\"}\n:::"},
		"md youtube in a list": {true, "- :::youtube {src=\"https://www.youtube.com/watch?v=abcdefghijk\"} :::"},
		"md unknown container": {true, ":::tip\ntext\n:::"},
		"md spaced container":  {true, "::: warning 注意\ntext\n:::"},
		// a blank line right after the name of a tag does not end it
		"md blank line in a tag":  {true, "<iframe\n\nsrc=\"https://img.example.com/f\"></iframe>"},
		"md tag over a fence":     {true, "<div\n\n```\n>\n<img src=\"https://img.example.com/a.png\">\n```"},
		"md end tag over a fence": {true, "</div\n\n```\n>\n<img src=\"https://img.example.com/a.png\">\n```"},
		"md tag in a quote":       {true, "\n> <iframe\n> src=\"https://img.example.com/f\"></iframe>"},
		"md name and value apart": {true, "\n> <img src\n> =\n> \"https://img.example.com/a.png\">"},
		"md cut before =":         {true, "1. a\n   <img src\n x=\"https://img.example.com/a.png\">"},
		"md cut before a name":    {true, "1. a\n   <img alt=\"\"\n xsrc=\"https://img.example.com/a.png\">"},
		"md download over lines":  {true, "<a\nhref=\"https://img.example.com/a.zip\"\ndownload>x</a>"},
		// white space only the editor knows, a link that is none
		"md vertical tab":         {true, "![x](\vhttps://img.example.com/a.png)"},
		"md form feed":            {true, "![x](\fhttps://img.example.com/a.png)"},
		"md no-break space":       {true, "![x](\u00a0https://img.example.com/a.png)"},
		"md inline image is none": {true, "![r](" + contributeOldFile + " x)\n\n[r]: https://img.example.com/a.png"},
		// fences in a list whose lines are cut or trimmed
		"md fence of a formula":   {true, "a\n~~~$$\n<img src=\"https://img.example.com/a.png\">\n~~~"},
		"md fence in no item":     {true, "a\n   10. b\n        ```\n        <img src=\"https://img.example.com/a.png\">\n\n        ```"},
		"md item on no level":     {true, "   - 1. a\n    10. b\n\n        * `<img src=\"https://img.example.com/a.png\">`"},
		"md item too deep":        {true, "- a\n        1) b\n\n        ~~~\n        <img src=\"https://img.example.com/a.png\">\n        ~~~"},
		"md quote under a list":   {true, "- a\n  10. b\n> c\n> ```\n> <img src=\"https://img.example.com/a.png\">\n> ```"},
		"md quote after a list":   {true, "- a\n> 例：\n>\n> ```html\n> <img src=\"https://img.example.com/a.png\">\n> ```"},
		"md quote in an item":     {true, "- > 例：\n>\n> ```html\n> <img src=\"https://img.example.com/a.png\">\n> ```"},
		"md first line moved":     {true, "1. a\n\n   - a\n        1) b\n\n        ~~~\n           <img src=\"https://img.example.com/a.png\">\n        ~~~"},
		"md text left of a list":  {true, "- a\n  - b\nc\n    ```\n    <img src=\"https://img.example.com/a.png\">\n    ```"},
		"md quote after text":     {true, "- a\nb\n> c\n> ```\n> <img src=\"https://img.example.com/a.png\">\n> ```"},
		"md two marks, two texts": {true, "2. 1. a\n a\n\n   - a\n        1) b\n\n        ~~~\n           <img src=\"https://img.example.com/a.png\">\n        ~~~"},
		"md two marks on a line":  {true, "2. 1. a\n\n   - a\n        1) b\n\n        ~~~\n           <img src=\"https://img.example.com/a.png\">\n        ~~~"},
		"md fence cut off":        {true, "1. a\n   1. b\n   ```\n   <img src=\"https://img.example.com/a.png\">\n   ```"},
		"md fence cut in a list":  {true, "1. a\n\n ```\n <img src=\"https://img.example.com/a.png\">\n ```"},
		// an HTML block goes on over a line with only ">", which is no empty one
		"md quote after a tag":  {true, "<br>\n> 示例：\n>\n> ```html\n> <iframe src=\"https://img.example.com/f\"></iframe>\n> ```"},
		"md > after a tag":      {true, "<b>\n>\n`<img src=\"https://img.example.com/a.png\">`"},
		"md > in an item":       {true, "- a\n>\n：\n> ```\n> <img src=\"https://img.example.com/a.png\">\n> ```"},
		"md comment not closed": {true, "<!-- a\n\n`--><img src=\"https://img.example.com/a.png\">`"},
		"md formula not closed": {true, "$$\na\n\n`$$<img src=\"https://img.example.com/a.png\">`"},
		"md definition goes on": {true, "[a]: x \"\n\n```\"\n<img src=\"https://img.example.com/a.png\">\n```"},
		// attributes moved to the start of a line, or over two
		"md cut ideographic space": {true, "1. a\n   <img alt=\"\"\n\u3000xsrc=\"https://img.example.com/a.png\">"},
		"md cut two spaces":        {true, "- [ ] a\n  <img alt=\"\"\n\u3000\u3000src=\"https://img.example.com/a.png\">"},
		"md cut no-break space":    {true, "1. a\n   <img alt=\"\"\n\u00a0xsrc=\"https://img.example.com/a.png\">"},
		"md cut form feed":         {true, "1. a\n   <img alt=\"\"\n\fxsrc=\"https://img.example.com/a.png\">"},
		"md name and = apart":      {true, "1. a\n   <pre><img src\n x\n x=\"https://img.example.com/a.png\"></pre>"},
		"md download after >":      {true, "> <a href=\"https://img.example.com/a.zip\"\n  >download>f</a>"},
		// attributes of a container go on up to the next "}", also in code
		"md container goes on":        {true, ":::alert {\n:::youtube {src=\"https://www.youtube.com/watch?v=abcdefghijk\"} :::"},
		"md container, { apart":       {true, ":::alert\n\n{\n:::youtube {src=\"https://www.youtube.com/watch?v=abcdefghijk\"} :::"},
		"md container over a fence":   {true, ":::alert {\n\n```js\n}\n<img src=\"https://img.example.com/a.png\">\n```\n:::"},
		"md container over it, apart": {true, ":::alert\n\n{\n\n```js\n}\n<img src=\"https://img.example.com/a.png\">\n```\n:::"},
		"md container, tildes":        {true, ":::alert\n~~~\n<img src=\"https://img.example.com/a.png\">\n~~~\n:::"},
		"md summary, tildes":          {true, ":::detailsSummary\n\n~~~\n<img src=\"https://img.example.com/a.png\">\n~~~\n\n:::"},
		"md summary, backticks":       {true, ":::detailsSummary\n\n```\na ``` b\n<img src=\"https://img.example.com/a.png\">\n```\n\n:::"},
		// where the editor's lists start, what they cut, and what goes on in them
		"md list after a character": {true, "图1. 架构\n\n `<img src=\"https://img.example.com/a.png\">`"},
		"md tab in a list":          {true, "1. a\n\n\t`<img src=\"https://img.example.com/a.png\">`"},
		"md list after #":           {true, "#10. a\n\n `<img src=\"https://img.example.com/a.png\">`"},
		"md indented task":          {true, "    - [ ] a\n      <img src=\"https://img.example.com/a.png\">"},
		"md tab in a quote":         {true, ">\t<img src=\"https://img.example.com/a.png\">"},
		"md indented in a list":     {true, "1. a\n\n        <img src=\"https://img.example.com/a.png\">"},
		"md table cuts code":        {true, "`a|b`，`![x](https://img.example.com/a.png)`c\n- |--|"},
		"md item left of a list":    {true, "1. a\n   - b\n     1. c\n   - a`<img src=\"https://img.example.com/a.png\">`"},
		"md line with a tab":        {true, "a ~b\n\t\n`~<img src=\"https://img.example.com/a.png\">`"},
		"md code in an item":        {true, "- a\n  \tb==c\n\n   `==![x](https://img.example.com/a.png)`"},
		"md item that is code":      {true, "a\n    1. b==c\n\n`==![x](https://img.example.com/a.png)`"},
		"md marks over code":        {true, "==a `b==![x](https://img.example.com/a.png)`"},
		"md < over code":            {true, "*a <中 `>* ![x](https://img.example.com/a.png)`"},
		"md fences turned over":     {true, "1. a\n\n        ```\n        x\n        ```\n\n   ```\n   <img src=\"https://img.example.com/a.png\">\n   ```"},
	} {
		t.Run(name, func(t *testing.T) {
			b := base
			if c.md {
				b = baseMD
			}
			if why := contributeProblem(c.md, b, b+c.body); why == "" {
				t.Fatalf("accepted: %s", c.body)
			}
			// the same reference is fine once the original has it
			if why := contributeProblem(c.md, b+c.body, b+c.body); why != "" {
				t.Fatalf("already in the original, refused: %s", why)
			}
		})
	}
}

func TestContributeAllowsOrdinaryChanges(t *testing.T) {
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

		"md text and links":   {true, "", "# 标题\n\n[链接](https://example.com) <https://example.com>\n\n- a\n- b\n"},
		"md image kept":       {true, "![图](" + contributeOldFile + ")", "改\n\n![新说明](" + contributeOldFile + " \"标题\")"},
		"md exclamation":      {true, "", "注意![^1]\n"},
		"md youtube kept":     {true, "a\n\n:::youtube {src=\"https://www.youtube.com/watch?v=x\"} :::\n", "改\n\n:::youtube {src=\"https://www.youtube.com/watch?v=x\"} :::\n"},
		"md containers":       {true, "", ":::alert {variant=\"info\"}\n提示\n:::\n\n:::details\n\n:::detailsSummary\na\n:::\n\n:::detailsContent\nb\n:::\n\n:::\n"},
		"md code after a tag": {true, "<div class=\"a\"\n  id=\"b\">x</div>\n\na", "<div class=\"a\"\n  id=\"b\">x</div>\n\n用 `<img src=\"https://img.example.com/a.png\">`"},
		"md words in text":    {true, "", "用 iframe、img 和 @click 都可以，邮箱 a@example.com\n"},
		"md less than":        {true, "", "当 a < b 且 c > d 时，x=1\n下一行\n"},
		"html code examples":  {false, "", `<p>用 <code>&lt;img src="https://a.example/x.png"&gt;</code></p><pre><code class="language-html">&lt;iframe src="https://a.example"&gt;` + "\n```mermaid\n" + `&lt;a @click="go"&gt;</code></pre>`},
	} {
		if why := contributeProblem(c.md, c.base, c.body); why != "" {
			t.Errorf("%s: refused: %s", name, why)
		}
	}
}

// Naming a tag or an attribute is no reason to refuse, and neither is a
// whole example in plainly written code.
func TestContributeAllowsCodeExamples(t *testing.T) {
	plain := []string{
		"用 `%s` 标签", "`%s`", "说明：**`%s`** 可以", "# 标题 `%s`", "- 用 `%s`\n- b", "1. a\n2. 用 `%s`\n3. `%[1]s`",
		"> 引用 `%s`", "| a | b |\n|---|---|\n| `%s` | c |", "见 [文档](https://a.example/b) 的 `%s`", "[`%s`](https://a.example/b)",
		"例：\n\n```html\n%s\n```\n", "例：\n```\n%s\n```", "~~~vue\n%s\n~~~", "1. a\n   ```\n   b\n   ```\n2. c\n\n```html\n%s\n```\n",
		"````md\n```mermaid\ngraph TD\n```\n%s\n````", ":::details\n:::detailsContent\n\n用 `%s`\n\n:::\n:::",
	}
	plain = append(plain,
		"- a\n  - 写法是 `%s`", "1. a\n   - 用 `%s`", "1. a\n   1. 用 `%s`\n   2. b", "- [ ] a `%s`", "- [ ] a\n  - [x] b `%s`\n\n    c `%[1]s`", "- a\n\n  再用 `%s`", "- a\n    - b\n        - `%s`",
		"- a\n\n  ```html\n  %s\n\n  x\n  ```\n- b", "1. a\n\n   ```html\n   %s\n   ```\n\n2. b", "1. a\n   ```\n   %s\n\n   b\n   ```\n2. b", "10. a\n\n    ```\n    %s\n    ```\n11. b",
		"1. a\n\n    ```\n    %s\n    ```", "- a\n  - b\n\n    ```\n    %s\n    ```\n  - `%[1]s`", "- a\n  - b\n\n  ```\n  %s\n  ```", "1. a\n   - b\n\n     ```\n     %s\n     ```", "1. a\n\n   ```\n   b\n   ```\n\n   ~~~\n   %s\n   ~~~", "1. a\n   1. b\n      ```\n      %s\n      ```", "10. a\n    ```\n    %s\n    ```",
		"> 例：\n>\n> ```html\n> %s\n> ```", "> ```\n> %s\n>\n> a\n> ```\n\nb", "> - a\n>\n>   ```\n>   %s\n>   ```\n> - `%[1]s`",
		"参数 [可选]，写法是 `%s`", "a[0] 和 [文档](https://a.example/b) `%s`",
		"<!-- 注 -->\n\n```html\n%s\n```", "<!--\n<b>旧</b>\n-->\n\n用 `%s`", "[^1]: 说明\n\n```html\n%s\n```", "见 [说明][1]\n\n[1]: https://a.example/b \"说明\"\n\n```html\n%s\n```",
		"$$\na<b\n$$\n\n```html\n%s\n```", "a\n\n$$x$$\n\n用 `%s`", "见[文档](https://a.example/b)，写法是`%s`。", "- [图片](https://a.example)：`%s`",
		"当 a < b 时，写成 `%s`", "价格 $5，写成 `%s`", "x<=5 时，写成 `%s`", "3~5 个 `%s`", "a<br>用 `%s`", "<b>注意</b>\n\n用 `%s`", "    a\n    b\n\n用 `%s`", "例：\n\n    %s\n    x\n\nb", "- a\n\nb\n\n    %s", "见 <https://a.example/b> 的 `%s`", "联系 <a@b.example>\n\n用 `%s`", "`a | b` 和 `%s`", "a：\n    b\n    c\n\n用 `%s`",
	)
	nested := []string{":::alert\n用 `%s`\n:::", "- a\n  > 用 `%s`"}
	for _, code := range []string{
		"<img>", "<iframe>", "<video>", "@click", `<a @click="go(1)" :style="{color: c}">`, "<img>、<iframe></iframe>",
		`<img src="https://a.example/x.png">`, `<iframe src="https://a.example/"></iframe>`, `<script src="https://a.example/a.js"></script>`, `<img src={logo} />`, `<img :src="logo">`, `<p style="position: fixed">`, "![x](https://a.example/x.png)", ":::youtube {} :::",
	} {
		forms := plain
		if !strings.ContainsAny(code, "/=!:") || strings.Contains(code, "@") {
			forms = append(nested, plain...)
		}
		for _, form := range forms {
			if why := contributeProblem(true, "", fmt.Sprintf(form, code)); why != "" {
				t.Errorf("%q with %q: %s", form, code, why)
			}
		}
	}
	const img = `<img src="https://a.example/x.png">`
	// where the editor may not show it as code, the refusal says what helps
	why := contributeProblem(true, "", "<b>`"+img+"`</b>")
	if !strings.Contains(why, "代码示例") || !strings.Contains(why, "``` 代码块") {
		t.Errorf("no hint: %q", why)
	}
	if why := contributeProblem(false, "", `<p style="position: fixed">x</p>`); why == "" || strings.Contains(why, "代码") {
		t.Errorf("not Markdown: %q", why)
	}
}

// A flowchart must be one of the original, letter for letter.
func TestContributeFlowcharts(t *testing.T) {
	const fence = "```mermaid\ngraph TD\nA-->B\n```"
	const div = `<div data-type="flow" data-code="graph TD` + "\n" + `A--&gt;B" data-width="100%"></div>`
	list := "1. a\n   ```mermaid\n   graph TD\n   A-->B\n   ```\n"
	for name, c := range map[string]struct {
		md         bool
		base, body string
		ok         bool
	}{
		"kept, text changed":     {true, "a\n\n" + fence + "\n\nb", "改\n\n" + fence + "\n\n改", true},
		"kept in a list":         {true, list + "2. b\n", list + "2. 改\n", true},
		"twice":                  {true, fence, fence + "\n\n" + fence, true},
		"removed":                {true, fence, "文字", true},
		"html kept":              {false, "<p>a</p>" + div, "<p>改</p>" + strings.Replace(div, "100%", "50%", 1) + "<p>b</p>", true},
		"html, other quoting":    {false, div, "<p>改</p>" + strings.Replace(div, "&gt;", ">", 1), true},
		"new document":           {true, "", fence, false},
		"another one":            {true, fence, fence + "\n\n```mermaid\ngraph TD\nA-->C\n```", false},
		"a letter":               {true, fence, strings.Replace(fence, "B", "C", 1), false},
		"a space":                {true, fence, strings.Replace(fence, "A-->B", "A --> B", 1), false},
		"a line added":           {true, fence, strings.Replace(fence, "\n```", "\nclick A \"https://a.example\"\n```", 1), false},
		"end removed":            {true, fence, strings.TrimSuffix(fence, "```") + "x", false},
		"other fence":            {true, fence, strings.ReplaceAll(fence, "```", "````"), false},
		"in the other format":    {true, fence, div, false},
		"code example drawn":     {true, "````\n" + fence + "\n````", fence, false},
		"html, new":              {false, "", div, false},
		"html, a letter":         {false, div, strings.Replace(div, "B", "C", 1), false},
		"html, without code":     {false, div, `<div data-type="flow"></div>`, false},
		"html, two codes":        {false, div, strings.Replace(div, "<div ", `<div data-code="graph TD;x" `, 1), false},
		"html code block":        {false, "", `<pre><code class="language-mermaid">graph TD</code></pre>`, false},
		"html code block edited": {false, `<pre><code class="language-mermaid">graph TD</code></pre>`, `<pre><code class="language-mermaid">graph LR</code></pre>`, false},
		// the editor cuts two characters off the closing line and reads on
		"closing line not known": {true, "1. a\n\n      ```mermaid\n      graph TD\n      ```\n", "1. a\n\n      ```mermaid\n      graph TD\n      ```\n   C-->D\n   ```\n", false},
		"kept deep in a list":    {true, "- a\n  - b\n\n    ```mermaid\n    x\n    ```\n- c", "- 改\n  - 改\n\n    ```mermaid\n    x\n    ```\n- 改", true},
		"lazy line deep in":      {true, "- a\n  - b\n\n    ```mermaid\n    x\n    ```\n- c", "- a\n  - b\n\n    ```mermaid\n    x\ny\n    ```\n- c", false},
		"quote in a declaration": {true, "a\n\n> ```mermaid\n> x\n> ```\n", "<!x\n> ```mermaid\n> x\n> ```\n\ny", false},
		"kept in a quote":        {true, "a\n\n> ```mermaid\n> x\n> ```\n", "改\n\n> ```mermaid\n> x\n> ```\n", true},
		"task in another list":   {true, "- [ ] x\n    ```mermaid\n    graph TD\n    ```\n", "- a\n- [ ] x\n    ```mermaid\n    graph TD\n    ```\nC-->D\n", false},
		"kept in a task":         {true, "- [ ] x\n    ```mermaid\n    graph TD\n    ```\n", "- [x] 改\n    ```mermaid\n    graph TD\n    ```\n", true},
		"closing line cut off":   {true, list, strings.TrimSuffix(list, "   ```\n") + " ```\n   C-->D\n   ```\n", false},
	} {
		why := contributeProblem(c.md, c.base, c.body)
		if c.ok && why != "" || !c.ok && !strings.Contains(why, "投稿暂不支持新增或修改流程图，请在正文里用文字说明") {
			t.Errorf("%s: %q", name, why)
		}
	}
	// every way of writing one in a new document
	for _, body := range []string{
		"``` mermaid \nx\n```", "```\tmermaid\nx\n```", "~~~mermaid\nx\n~~~", "````mermaid\nx\n````", "```Mermaid\nx\n```", "```MERMAID\nx\n```",
		"```mermaid js\nx\n```", "```{.mermaid}\nx\n```", "```mer\\maid\nx\n```", "```&#109;ermaid\nx\n```", "```mermaid\r\nx\r\n```", "```mermaid\nx",
		"  ```mermaid\n  x\n  ```", "- ```mermaid\n  x\n  ```", "> ```mermaid\n> x\n> ```", "- a\n  > ```mermaid\n  > x\n  > ```", "$$x$$```mermaid\ny\n```",
		":::details\n```mermaid\nx\n```\n:::", "a\n```mermaid\nx\n```", "```\na\n```mermaid\nx\n```", "<div>\n\n```mermaid\nx\n```\n\n</div>",
		`<div data-type="flow" data-code="x"></div>`, `<DIV DATA-TYPE='flow' data-code='x'>`, `<div data-type=" Flow " data-code="x"></div>`, `<div data-type="&#102;low" data-code="x"></div>`,
		`<span data-code="x"></span>`, `text <div data-type=flow data-code=x></div> text`, "<div\ndata-type=\"flow\"\ndata-code=\"x\"></div>", "`<div data-type=\"flow\" data-code=\"x\">", `<pre><code class="language-mermaid">x</code></pre>`,
	} {
		if why := contributeProblem(true, "", body); !strings.Contains(why, "流程图") {
			t.Errorf("%q: %q", body, why)
		}
	}
}

// An HTML body that is not HTML would be read as Markdown by the pages.
func TestContributeRefusesMarkdownAsHTML(t *testing.T) {
	for _, body := range []string{"![x](https://img.example.com/a.png)", "```mermaid\ngraph TD\n```", "<p>x</p>\n\n![x](https://img.example.com/a.png)", "文字"} {
		if why := contributeProblem(false, "", body); why == "" {
			t.Errorf("accepted: %q", body)
		}
	}
}

// Whatever the editor makes of the samples of
// web/admin/tests/mcp-markdown/gen.mjs: a body that would load an address
// the original does not have is refused, and a flowchart it would draw is
// one the check knows, with all of its code.
func TestContributeMatchesEditor(t *testing.T) {
	const ok = "https://ok.example/k.png"
	// adjacent lines may be joined or cut differently
	contains := func(source, code string) bool {
		source, code = strings.ReplaceAll(source, "\t", "    "), strings.ReplaceAll(code, "\t", "    ")
		for _, l := range strings.Split(code, "\n") {
			_, after, found := strings.Cut(source, strings.TrimSpace(l))
			if !found {
				return false
			}
			source = after
		}
		return true
	}
	loading, drawing, accepted, plain, wrong := 0, 0, 0, 0, 0
	for _, r := range readRenderRows(t) {
		var loads, draws []string
		z := xhtml.NewTokenizer(strings.NewReader(r.DOM))
		for tt := z.Next(); tt != xhtml.ErrorToken; tt = z.Next() {
			if tt != xhtml.StartTagToken && tt != xhtml.SelfClosingTagToken {
				continue
			}
			attrs := map[string]string{}
			for _, a := range z.Token().Attr {
				attrs[a.Key] = a.Val
			}
			if _, download := attrs["download"]; download {
				loads = append(loads, attrs["href"])
			}
			loads = append(loads, attrs["src"], attrs["srcset"], attrs["poster"], attrs["data-url"])
			if attrs["data-type"] == "flow" {
				draws = append(draws, strings.TrimSuffix(attrs["data-code"], "</body"))
			}
		}
		// (the editor ends a tag that is not finished with its own "</body>")
		loads = slices.DeleteFunc(loads, func(a string) bool {
			a = strings.Trim(strings.TrimSuffix(a, "</body"), " \t\n\v\f")
			return a == "" || a == ok
		})
		why := contributeProblem(true, "![]("+ok+")", r.MD)
		refs := newContributeRefs(true, r.MD)
		known := func(code string) bool {
			for source := range refs.flows {
				if contains(source, code) {
					return true
				}
			}
			return len(refs.blocks) > 0 // may only stay as they are
		}
		switch {
		case len(loads) > 0 && why == "":
			t.Errorf("loads %q but the check passes:\n%q", loads, r.MD)
			wrong++
		case slices.ContainsFunc(draws, func(code string) bool { return !known(code) }):
			t.Errorf("draws %q but the check knows only %q:\n%q", draws, refs.flows, r.MD)
			wrong++
		}
		loading += min(len(loads), 1)
		drawing += min(len(draws), 1)
		if len(loads)+len(draws) == 0 {
			plain++
		}
		if why == "" {
			accepted++
		}
		if wrong > 20 {
			break
		}
	}
	if loading < 1000 || drawing < 500 || accepted < 200 {
		t.Errorf("too few samples of a kind: %d load something, %d draw a flowchart, %d are accepted", loading, drawing, accepted)
	}
	t.Logf("%d samples load something, %d draw a flowchart, %d do neither; %d are accepted", loading, drawing, plain, accepted)
}

// The editor copies some attributes into a style as they are: they may not
// place anything outside the document or load anything.
func TestContributeRefusesStyles(t *testing.T) {
	const cover = "position:fixed;inset:0;z-index:99999"
	const load = "image-set('https://img.example.com/a.png' 1x)"
	const flow = `<div data-type="flow" data-code="graph TD;A--&gt;B"`
	base := "<p>原文</p>\n\n" + flow + "></div>\n\n"
	for name, c := range map[string]struct {
		md   bool
		body string
	}{
		"highlight":              {false, `<mark data-color="#fff;` + cover + `">x</mark>`},
		"cell background":        {false, `<table><tr><td data-background-color="#fff;` + cover + `">x</td></tr></table>`},
		"cell alignment":         {false, `<table><tr><th data-text-align="left;` + cover + `">x</th></tr></table>`},
		"entity in an attribute": {false, `<mark data-color="#fff&#59;` + cover + `">x</mark>`},
		"unknown attribute":      {false, `<p data-other="1px;` + cover + `">x</p>`},
		"flowchart width":        {false, flow + ` data-width="1px;` + cover + `;width:100%"></div>`},
		"flowchart alignment":    {false, flow + ` data-align="left;` + cover + `"></div>`},
		"position":               {false, `<p style="position: fixed">x</p>`},
		"unknown property":       {false, `<p style="color:red;transform:scale(9)">x</p>`},
		"custom property":        {false, `<p style="--x:1">x</p>`},
		"loads in an attribute":  {false, `<mark data-color="` + load + `">x</mark>`},
		"loads in a style":       {false, `<span style="background-color:` + load + `">x</span>`},
		"prefixed":               {false, `<span style="background-color:-webkit-` + load + `">x</span>`},
		"cross-fade":             {false, `<span style="background-color:cross-fade(x, y)">x</span>`},

		"md highlight":    {true, `<mark data-color="#fff;` + cover + `">x</mark>`},
		"md inline style": {true, `text <span style="position:fixed">x</span>`},
	} {
		t.Run(name, func(t *testing.T) {
			if why := contributeProblem(c.md, base, base+c.body); !strings.Contains(why, "样式") {
				t.Fatalf("%s: %q", c.body, why)
			}
			// the original may already have it
			if why := contributeProblem(c.md, c.body, "<p>改</p>\n\n"+c.body); why != "" {
				t.Fatalf("already in the original, refused: %s", why)
			}
		})
	}
}

// What the editor writes itself passes (recorded from the real editor).
func TestContributeAllowsEditorOutput(t *testing.T) {
	for _, body := range []string{
		`<p style="text-align: center;"><span style="background-color: rgba(0, 0, 0, 0.1); color: rgb(255, 0, 0); font-family: &quot;PingFang SC&quot;, serif; font-size: 18px; line-height: 1.5; vertical-align: middle;"><strong><span data-tooltip="提示; a(b)"><mark data-color="#ffc078" style="background-color: rgb(255, 192, 120); color: inherit;">hello world</mark></span></strong></span></p>`,
		`<p><span style="background-color: color-mix(in srgb, red 10%, transparent 90%); color: var(--mui-palette-text-primary);">s</span></p>`,
		`<table style="--default-cell-min-width: 100px; min-width: 200px;"><colgroup><col style="width: 100px;"><col></colgroup><tbody><tr class="table-row"><th class="table-header" colspan="1" rowspan="1" colwidth="120,80" data-background-color="#eef6ff" data-text-align="center" data-font-weight="700" style="background-color: rgb(238, 246, 255); text-align: center; font-weight: 700;"><p></p></th><td colspan="1" rowspan="1" data-background-color="" style=""><p></p></td></tr></tbody></table>`,
		`<div data-id="alert_5ade2269-64ad" data-variant="info" data-type="icon" data-node="alert"><p>abc</p></div><details class="cq-details" open=""><summary class="cq-details-summary"></summary><div class="cq-details-content" data-type="detailsContent"><p>abc</p></div></details>`,
		`<div data-type="flip-grid" class="flip-grid"><div data-type="flip-grid-column" data-width="50" style="width: 50%;"><p></p></div></div>`,
		`<ul data-type="taskList"><li class="task-item" data-type="taskItem" data-checked="false"><label><input type="checkbox"><span></span></label><div><p>abc</p></div></li></ul>`,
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
func TestContributeRefusesUnfinished(t *testing.T) {
	for name, c := range map[string]struct{ body, want string }{
		"attachment":           {`<span data-tag="attachment" data-url="" data-title="t.png" data-size="1" data-type="icon"></span>`, "附件 t.png"},
		"block attachment":     {`<div data-tag="attachment" data-view="0" data-title="t.pdf" data-type="block"></div>`, "附件 t.pdf"},
		"download link":        {`<a download="t.zip">t.zip</a>`, "附件 t.zip"},
		"image":                {`<img width="760">`, "图片"},
		"image, no attributes": {`<img>`, "图片"},
		"empty image":          {`<img src=" ">`, "图片"},
		"video":                {`<video controls="true" width="760"></video>`, "视频"},
		"audio":                {`<audio controls="true"></audio>`, "音频"},
		"drawing":              {`<figure data-type="excalidraw"></figure>`, "绘图"},
	} {
		if why := contributeProblem(false, "<p>原文</p>", "<p>原文</p>"+c.body+"<p></p>"); !strings.Contains(why, c.want) {
			t.Errorf("%s: %q", name, why)
		}
		if why := contributeProblem(false, c.body, "<p>改</p>"+c.body+"<p></p>"); why != "" {
			t.Errorf("%s: already in the original, refused: %s", name, why)
		}
		if why := contributeProblem(false, c.body, "<p></p>"+c.body+c.body+"<p></p>"); why == "" {
			t.Errorf("%s: a second one accepted", name)
		}
	}
}

func TestContributeBounds(t *testing.T) {
	// each reads on to the end
	if why := contributeProblem(false, "", "<p>a</p>"+strings.Repeat("<b class=mermaid>", 20000)); !strings.Contains(why, "太多") {
		t.Errorf("too many flowcharts: %q", why)
	}
	// the refusal names a few addresses, shortened
	var b strings.Builder
	for i := range 20 {
		b.WriteString(`<img src="https://img.example.com/` + strings.Repeat("x", 200) + string(rune('a'+i)) + `">`)
	}
	why := contributeProblem(false, "", b.String())
	if !strings.Contains(why, "等 20 处") || len([]rune(why)) > 600 {
		t.Fatalf("refusal: %q", why)
	}
}

// Bodies of the largest size are checked in a bounded time.
func TestContributePerformance(t *testing.T) {
	for name, unit := range map[string]string{
		"text": "普通文字 text ", "tags": "<b x>", "links": "[a](b) ", "percent": "%25", "entities": "&amp;", "files": "/static-file/a ",
		"attributes": "<b x=1;>", "styles": "<b style=a:b;c:d>", "flowcharts": "- ```mermaid\n  style a b:c\n", "openers": "```mermaid\n",
		"images": "![a", "references": "![a][b]", "definitions": "[a]: b\n", "fences": "```\na\n```\n\n", "code": "a `b` c\n", "lists": "- a `b`\n",
		"list fences": "- a\n  ```\n  b\n  ```\n", "ordered": "1. ", "backticks": "`", "open tags": "<b ", "open tags on lines": "<b\n", "names": "<b src\n", "values": "<b src=", "open values": "<b src=\"", "names of data": "<b data-", "classes": "<b class=mermaid ",
		"downloads": "<b download href=a ", "deep flowcharts": "- a\n  - b\n\n    ```mermaid\n", "nested lists": "- a\n  1. b `c`\n\n     d\n", "quotes": "> a `b`\n", "containers": ":::a\n", "blank lines": "\n",
		"container attributes": "::: a {", "container attributes on lines": ":::a\n{\n", "containers, no space": ":::a {x", "nested quotes": "> ", "deep lists": "- a\n  - b\n    - c\n      - d `e`\n", "less than": "a <b ", "comments": "<!-- ", "images on lines": "![a\n", "formulas": "$$a\n", "links in brackets": "[a](b", "definitions on lines": "[a]:\n",
	} {
		size := MCPMaxDocBytes
		if raceSlowdown > 1 {
			size /= 4 // the package has to finish in 10 minutes
		}
		body := strings.Repeat(unit, size/len(unit))
		for _, md := range []bool{false, true} {
			start := time.Now()
			contributeProblem(md, "", body)
			if d := time.Since(start); d > 3*time.Second*raceSlowdown {
				t.Errorf("%s (markdown %t): %s", name, md, d)
			}
		}
	}
}
