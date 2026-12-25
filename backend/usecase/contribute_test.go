package usecase

import (
	"errors"
	"strings"
	"testing"
)

func TestContributeBodyRefused(t *testing.T) {
	const frame = `<iframe src="data:text/html,x"></iframe>`
	for name, c := range map[string]struct {
		md         bool
		base, body string
		want       string
	}{
		"text as HTML":           {false, "", "文字", "不是编辑器生成的格式"},
		"Markdown as HTML":       {false, "", "![x](https://img.example.com/a.png)", "不是编辑器生成的格式"},
		"Markdown after HTML":    {false, "", "<p>x</p>\n\n```mermaid\ngraph TD\n```", "不是编辑器生成的格式"},
		"script":                 {false, "", `<p>x</p><script>alert(1)</script>`, "第 1 行"},
		"event handler":          {false, "", `<p onclick="alert(1)">x</p>`, "第 1 行"},
		"frame with a document":  {false, "", "<p>x</p>\n" + frame, "第 2 行"},
		"md link to a script":    {true, "", "a\n\n[x](javascript:alert(1))", "第 3 行"},
		"md frame":               {true, "", frame, "iframe"},
		"md frame behind a code": {true, "", "$$x$$```js\nfoo\n```\n" + frame + "\n```", "iframe"},
		"many":                   {true, "", strings.Repeat(frame+"\n\n", 20), "；另有 35 处"},
		"another one":            {true, frame, frame + "\n\n" + strings.Replace(frame, ",x", ",y", 1), "iframe"},
	} {
		err := checkContributeBody(c.md, c.base, c.body)
		var refused *ContributeRefusal
		if !errors.As(err, &refused) || !strings.Contains(refused.Msg, c.want) {
			t.Errorf("%s: %v", name, err)
		} else if n := len([]rune(refused.Msg)); n > 600 {
			t.Errorf("%s: %d characters", name, n)
		}
	}
}

// What only the editor can tell (a new picture, a flowchart) is not judged
// here, and neither are signs that look like tags.
func TestContributeBodyAccepted(t *testing.T) {
	for name, c := range map[string]struct {
		md         bool
		base, body string
	}{
		"HTML":              {false, "", `<h1>标题</h1><p>新 <a href="https://example.com/a?b=1&amp;c=2">链接</a></p>`},
		"already there":     {true, "a\n\n[x](javascript:alert(1))", "改\n\n[x](javascript:alert(1))"},
		"picture":           {true, "", "![x](https://img.example.com/a.png)"},
		"flowchart":         {true, "", "```mermaid\ngraph TD\nA-->B\n```"},
		"less than":         {true, "", "for (i=0; i<n; i++)，a<b 且 c > d，x<=5\n"},
		"address":           {true, "", "见 <https://a.example/b?id=1&x=2>\n"},
		"tags in code":      {true, "", "用 `<img>`、`<iframe src=\"https://a.example\">` 和 `<a @click=\"go(1)\">`\n\n```html\n<script src=\"a.js\"></script>\n<iframe></iframe>\n```\n"},
		"tags in a list":    {true, "", "1. a\n\n   ```vue\n   <a @click=\"go\">\n   <iframe src=\"https://a.example\"></iframe>\n   ```\n2. `<iframe>`\n"},
		"tags in HTML code": {false, "", `<pre><code class="language-html">&lt;iframe src="https://a.example"&gt; &lt;a @click="go"&gt;</code></pre>`},
	} {
		if err := checkContributeBody(c.md, c.base, c.body); err != nil {
			t.Errorf("%s: %v", name, err)
		}
	}
}
