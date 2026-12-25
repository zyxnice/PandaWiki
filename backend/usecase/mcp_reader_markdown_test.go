package usecase

import (
	"encoding/json"
	"os"
	"strings"
	"testing"

	"github.com/chaitin/panda-wiki/domain"
)

// TestMCPReaderMarkdownEditor converts what the editor of the console really
// saves: testdata/mcp_reader_editor.json holds editor.getHTML() of
// @ctzhian/tiptap 3.0.4 (with our patches) after its own commands made each
// element.
func TestMCPReaderMarkdownEditor(t *testing.T) {
	raw, err := os.ReadFile("testdata/mcp_reader_editor.json")
	if err != nil {
		t.Fatal(err)
	}
	var samples map[string]string
	if err := json.Unmarshal(raw, &samples); err != nil {
		t.Fatal(err)
	}
	const site = "https://wiki.example.com"
	want := map[string]string{
		"math": "勾股定理 $a^2+b^2=c^2 < 9$ 成立。\n\n$$\n\\int_0^1 x\\,dx = \\frac{1}{2} \\text{且 } a<b\n$$",
		"attachments": `报销单见 [附件：报销单\[2026\].xlsx](` + site + "/static-file/kb/a%20b.xlsx) 。\n\n" +
			"[附件：制度.pdf](" + site + "/static-file/kb/guide.pdf)",
		"media": "[视频](" + site + "/static-file/kb/v.mp4)\n\n[音频：录音](" + site + "/static-file/kb/a.mp3)\n\n" +
			"[内嵌网页](https://player.example.com/embed/1?a=1&b=2)\n\n![流程截图](" + site + "/static-file/kb/p.png)",
		"tasks": `- [ ] 看 [报销制度](` + site + `/node/1 "报销制度")$n+1$` + "\n- [x] 第二项\n\n  - [ ] **子任务**\n- [ ] 附\n\n" +
			"  [附件：模板.docx](" + site + "/static-file/kb/t.docx)",
		"alert":  `> 注意 [制度](` + site + `/node/2 "制度")` + "\n>\n> - 第一条",
		"flow":   "```mermaid\ngraph TD\n  A[开始] -->|\"是\"| B{通过?}\n  B --> C\n```",
		"table":  "| 项目 | 额度       | 说明  |\n|----|----------|-----|\n| 交通 | 100\\|200 | 第一行 |\n| 住宿 | 住宿       | x   |",
		"other":  "## 标题\n\n折叠标题\n\n折叠内容正文**粗体**\n\n```go\nfmt.Println(\"<a>\")\n// 第二行\n```\n\n左栏\n\n右栏",
		"inline": "H2O :smile: 下划线`a_b*c`  \n换行 5 * 3 &lt;x&gt; \\[y]\n\n* * *",
		"links":  `普通 [链接](` + site + `/x "链接")` + "\n\n[行内卡片](https://a.example.com/ \"行内卡片\")\n\n[链接卡片](https://b.example.com/ \"链接卡片\")",
	}
	conv := newMCPReaderMarkdown()
	for name, body := range samples {
		got, err := conv.convert(body, domain.ContentTypeHTML, site+"/")
		if err != nil {
			t.Fatal(err)
		}
		lines := strings.Split(got, "\n")
		for i := range lines {
			if !strings.HasSuffix(lines[i], "  ") || strings.TrimSpace(lines[i]) == "" { // (a line break)
				lines[i] = strings.TrimRight(lines[i], " ")
			}
		}
		if got = strings.Join(lines, "\n"); got != want[name] {
			t.Errorf("%s:\n%s\nwant:\n%s", name, got, want[name])
		}
	}
	if len(samples) != len(want) {
		t.Errorf("%d samples, %d checked", len(samples), len(want))
	}
}

func TestMCPReaderMarkdownOther(t *testing.T) {
	conv := newMCPReaderMarkdown()
	for _, c := range []struct{ name, contentType, body, want string }{
		{"in a table", "", `<table><tbody><tr><th><p>公式</p></th><th><p>附件</p></th></tr><tr><td><p><span data-type="inline-math" data-latex="|x|"></span></p></td>` +
			`<td><div data-tag="attachment" data-url="/static-file/a" data-title="a|b"></div></td></tr></tbody></table>`,
			"| $\\|x\\|$ | [附件：a\\|b](https://w.example.com/d$1/static-file/a) |"},
		{"Markdown", domain.ContentTypeMD, "![图](/static-file/a.png) <a href=\"/static-file/b\">b</a> x/static-file/c\n/static-file/d",
			"![图](https://w.example.com/d$1/static-file/a.png) <a href=\"https://w.example.com/d$1/static-file/b\">b</a> x/static-file/c\nhttps://w.example.com/d$1/static-file/d"},
		{"Markdown of an old document", "", "# 标题\n$a$", "# 标题\n$a$"},
		{"a scheme that runs code", "", `<iframe src="javascript:alert(1)"></iframe>`, "内嵌网页"},
		{"a host without a scheme", "", `<p><img src="//cdn.example.com/a.png" alt="a"></p>`, "![a](//cdn.example.com/a.png)"},
	} {
		got, err := conv.convert(c.body, c.contentType, "https://w.example.com/d$1")
		if err != nil || !strings.Contains(got, c.want) {
			t.Errorf("%s: %v\n%s\nwant:\n%s", c.name, err, got, c.want)
		}
	}
}
