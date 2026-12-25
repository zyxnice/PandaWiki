package usecase

import (
	"encoding/json"
	"errors"
	"os"
	"strings"
	"testing"

	"github.com/chaitin/panda-wiki/domain"
	"github.com/chaitin/panda-wiki/store/rag"
)

const readerSite = "https://w.example.com"

// TestMCPReaderMarkdownEditor converts what the editor of the console really
// saves: testdata/mcp_reader_editor.json holds editor.getHTML() of
// @ctzhian/tiptap 3.0.4 (with our patches) for documents with each of its
// nodes and marks, alone and inside each other. What each becomes, after its
// name and what it says is missing, is in mcp_reader_editor.txt.
func TestMCPReaderMarkdownEditor(t *testing.T) {
	raw, err := os.ReadFile("testdata/mcp_reader_editor.json")
	if err != nil {
		t.Fatal(err)
	}
	var samples map[string]string
	if err := json.Unmarshal(raw, &samples); err != nil {
		t.Fatal(err)
	}
	if raw, err = os.ReadFile("testdata/mcp_reader_editor.txt"); err != nil {
		t.Fatal(err)
	}
	conv := newMCPReaderMarkdown()
	sections := strings.Split(strings.TrimSuffix(string(raw), "\n"), "\n######## ")
	for _, s := range sections[1:] {
		head, want, _ := strings.Cut(s, "\n")
		name, wantLost, _ := strings.Cut(head, " | ")
		got, lost, err := conv.convert(samples[name], domain.ContentTypeHTML, readerSite+"/")
		if err != nil {
			t.Fatal(err)
		}
		// (editors remove spaces at the end of a line; two are a line break)
		lines := strings.Split(got, "\n")
		for i, l := range lines {
			trimmed := strings.TrimRight(l, " ")
			if strings.HasSuffix(l, "  ") && strings.Trim(l, " >") != "" {
				trimmed += "␠␠"
			}
			lines[i] = trimmed
		}
		if got = strings.Join(lines, "\n"); got != want || strings.Join(lost, "、") != wantLost {
			t.Errorf("%s (missing %q):\n%s\nwant (missing %q):\n%s", name, lost, got, wantLost, want)
		}
	}
	if len(sections)-1 != len(samples) {
		t.Errorf("%d samples, %d checked", len(samples), len(sections)-1)
	}
}

func TestMCPReaderMarkdownOther(t *testing.T) {
	conv := newMCPReaderMarkdown()
	long := strings.Repeat("长", 3000)
	for _, c := range []struct{ name, body, want string }{
		{"in a table", `<table><tbody><tr><th><p>公式</p></th><th><p>附件</p></th></tr><tr><td><p><span data-type="inline-math" data-latex="|x|"></span></p></td>` +
			`<td><div data-tag="attachment" data-url="/static-file/a" data-title="a|b"></div></td></tr></tbody></table>`,
			"| 公式 | 附件 |\n| --- | --- |\n| $\\|x\\|$ | [附件：a\\|b](https://w.example.com/d$1/static-file/a) |"},
		{"no padding", `<table><tbody><tr><td><p>` + long + `</p></td></tr><tr><td><p>短</p></td><td><p>x</p></td></tr></tbody></table>`,
			"|  |  |\n| --- | --- |\n| " + long + " |  |\n| 短 | x |"},
		{"marks by style", `<p>10<span style="font-size: 9px; vertical-align: super">6</span> H<span style="vertical-align:SUB">2</span>O <span style="text-decoration: underline line-through">旧</span>` +
			`<span style="text-decoration-line:line-through">价</span><sup style="vertical-align: super">1</sup><span style="vertical-align: middle">中</span></p><p style="text-decoration: line-through">作废</p>`,
			"10<sup>6</sup> H<sub>2</sub>O ~~旧价~~<sup>1</sup>中\n\n~~作废~~"},
		{"spaces in code", "<p><code>cut -d  x</code>、<code> a </code>、<code>a </code>、<code>  </code>、<code>`a``</code>、<code>a\n  b<br>c</code></p>",
			"`cut -d  x`、`  a  `、`a `、`  `、``` `a`` ```、`a   b c`"},
		{"code in a table", `<table><tbody><tr><th><code>a  | b</code></th></tr></tbody></table>`, "| `a  \\| b` |\n| --- |"},
		{"a table without cells", `<table><caption>表 2</caption><tbody><tr></tr></tbody></table>`, "表 2"},
		{"a scheme that runs code", `<iframe src="javascript:alert(1)"></iframe>`, "内嵌网页"},
		{"a host without a scheme", `<p><img src="//cdn.example.com/a.png" alt="a"></p>`, "![a](//cdn.example.com/a.png)"},
		{"the header is not first in the source", `<table><caption>表 1</caption><thead><tr><th>a</th></tr></thead><tbody><tr><td>1</td></tr></tbody></table>`,
			"表 1\n\n| a |\n| --- |\n| 1 |"},
		{"Markdown of an old document", "# 标题\n$a$", "# 标题\n$a$"},
	} {
		if got, _, err := conv.convert(c.body, "", "https://w.example.com/d$1"); err != nil || got != c.want {
			t.Errorf("%s: %v\n%s\nwant:\n%s", c.name, err, got, c.want)
		}
	}
}

// A mark on paragraphs or lists is only named, and columns are not aligned: a
// long cell does not count for each row.
func TestMCPReaderMarkdownStyledBlocks(t *testing.T) {
	conv := newMCPReaderMarkdown()
	got, lost, err := conv.convert(`<div style="text-decoration: line-through; vertical-align: sub"><ul><li>a</li></ul></div>`, "", readerSite)
	if want := "整段的删除线、整段的上标或下标"; err != nil || got != "- a" || strings.Join(lost, "、") != want {
		t.Errorf("%q, missing %q, %v", got, lost, err)
	}
	table := "<table><tbody><tr><td>" + strings.Repeat("长", 3000) + "</td></tr>" + strings.Repeat("<tr><td><p>短</p></td><td><p>短</p></td><td><p>短</p></td></tr>", 3000) + "</tbody></table>"
	if got, _, err := conv.convert(table, "", readerSite); err != nil || strings.Count(got, "\n") != 3002 {
		t.Errorf("a long table: %d bytes, %v", len(got), err)
	}
	if _, err := rag.HTMLToMarkdown(rag.NewHTML2MDConverter(), table); !errors.Is(err, rag.ErrTooComplex) {
		t.Errorf("the same for the index: %v", err)
	}
}

// Links in Markdown documents get the address of the site, and nothing in
// their code changes.
func TestMCPReaderMarkdownLinks(t *testing.T) {
	conv := newMCPReaderMarkdown()
	const site = "https://w.example.com/d$1"
	for name, body := range map[string]string{ // ¦: where the site is added
		"links":      "[a](¦/node/1) ![图](¦/static-file/a.png \"t\") [b](<¦/node/2>) [根](¦/)\n\n[ref]: ¦/node/3\n> [r]: <¦/node/4>",
		"others":     "[a](//cdn.example.com/x) [b](https://a.example.com/node/1) [c](node/1) [d](#x) 见 /node/1，x/static-file/c",
		"files":      "¦/static-file/d 见 ¦/static-file/e",
		"HTML":       `<a href="¦/node/1">b</a> <img alt=x src='¦/static-file/b'> <a href="//x.example.com/y">`,
		"fences":     "```md\n[a](/node/1) /static-file/a\n```\n[b](¦/x)\n~~~\n``` \n[a](/node/1)\n~~~\n[c](¦/x)\n````\n```\n[a](/y)\n````\n[d](¦/x)",
		"open fence": "[b](¦/x)\n```\n[a](/node/1)\n",
		"in lists":   "- a\n  ```\n  [a](/node/1)\n  ```\n  [b](¦/x)\n- b\n\n  [c](¦/x)\n\n      [d](/code)\n\n  - e\n\n    [f](¦/x)\n1. > ```\n   > [a](/node/1)\n   > ```\n   > [g](¦/x)",
		"indented":   "段落\n    [a](¦/x)\n\n    [a](/node/1)\n\n\t[b](/node/2)\n\n[c](¦/x)",
		"spans":      "`[a](/x)` [b](¦/x) ``[c](/x) ` /static-file/x`` [`d`](¦/x) ` [e](¦/x)\n\n` [f](¦/x) `` [g](¦/x)",
		"over lines": "`[a](/x)\n[b](/x)` [c](¦/x)",
		"HTML code":  "<pre>\n[a](/x)\n</pre> [b](¦/x) <code>/static-file/x</code> <CODE class=\"x\">[a](/x)</CODE> <code>[c](¦/x)",
		"CRLF":       "```\r\n[a](/x)\r\n```\r\n[b](¦/x)\r\n",
	} {
		plain := strings.ReplaceAll(body, "¦", "")
		if got, lost, err := conv.convert(plain, domain.ContentTypeMD, site+"/"); err != nil || lost != nil || got != strings.ReplaceAll(body, "¦", site) {
			t.Errorf("%s: %v\n%s\nwant:\n%s", name, err, got, body)
		}
	}
}

// A document over the limits is refused by every conversion.
func TestMCPReaderMarkdownTooComplex(t *testing.T) {
	conv := newMCPReaderMarkdown()
	table := `<table><tbody><tr><td colspan="3000" rowspan="3000"><p>x</p></td></tr></tbody></table>`
	for name, c := range map[string][2]string{
		"table":        {table, domain.ContentTypeHTML},
		"alerts":       {strings.Repeat(`<div data-node="alert">`, 90) + strings.Repeat("<p>a</p>", 50_000) + strings.Repeat("</div>", 90), domain.ContentTypeHTML},
		"Markdown":     {strings.Repeat("长", 3<<20), domain.ContentTypeMD},
		"many marks":   {strings.Repeat("` ", 400_000), domain.ContentTypeMD},
		"many of them": {strings.Repeat("[a](/x)", 400_000), domain.ContentTypeMD},
	} {
		if md, _, err := conv.convert(c[0], c[1], readerSite); !errors.Is(err, rag.ErrTooComplex) || md != "" {
			t.Errorf("%s: %d bytes, %v", name, len(md), err)
		}
	}
}
