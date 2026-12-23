package usecase

import (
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
		"image not finished": {false, "", `<p>新</p><img src="">`},
		"the words alone":    {false, "", `<p>目录 static-file 用来放文件</p>`},
		"new document":       {false, "", `<h1>标题</h1><table><tr><td>1</td></tr></table>`},
		"flowchart":          {false, "", `<div data-type="flow" data-code="graph TD;A--&gt;B"></div>`},

		"md text and links":      {true, "", "# 标题\n\n[链接](https://example.com) <https://example.com>\n\n- a\n- b\n"},
		"md image kept":          {true, "![图](" + contributeOldFile + ")", "改\n\n![新说明](" + contributeOldFile + " \"标题\")"},
		"md image in code block": {true, "", "示例：\n\n```\n![x](https://img.example.com/a.png)\n```\n"},
		"md flowchart":           {true, "", "```mermaid\ngraph TD\nA-->B\n```\n"},
		"md exclamation":         {true, "", "注意![^1]\n"},
	} {
		if why := checkContributeRefs(c.md, c.base, c.body); why != "" {
			t.Errorf("%s: refused: %s", name, why)
		}
	}
}

func TestContributeRefsBounds(t *testing.T) {
	if why := checkContributeRefs(true, "", strings.Repeat("![", contributeMaxImages+1)); !strings.Contains(why, "太多") {
		t.Fatalf("too many images: %q", why)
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
		"images": "![a", "fences": "```\na\n```\n\n",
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
