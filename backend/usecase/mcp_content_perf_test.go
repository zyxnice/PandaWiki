package usecase

import (
	"strings"
	"testing"
	"time"
)

// Bodies up to the size limit built to make the Markdown check slow (the
// CommonMark parser is quadratic in some inputs) are checked or refused
// quickly; an ordinary large document is checked.
func TestMCPMarkdownCheckIsFast(t *testing.T) {
	fill := func(unit string) string {
		return strings.Repeat(unit, MCPMaxDocBytes/len(unit))
	}
	for _, unit := range []string{
		`<a b="`, "<", "<b>", "`<script>` ", "~ `<b onclick=x>` a\n", "`$", "[a]: javascript:x\n", "[a](javascript:x) ",
		"```\n<script>\n```\n", "\n", "文", ">", "[a](", "![a](", "a*b_", "**a", "~~a", "``a`", "a`b``c", "[a]\n", "[a]:\n",
		"[a]: b\n", "> - > - ", "1. - * + ", "[a](<",
	} {
		body := fill(unit)
		start := time.Now()
		f := CheckMCPContent(true, body, body+"x")
		if d := time.Since(start); d > 3*time.Second*raceSlowdown {
			t.Errorf("%q: %v (%d findings)", unit, d, len(f))
		}
	}
	// an ordinary large document: paragraphs, lists, tables, code
	var b strings.Builder
	for b.Len() < MCPMaxDocBytes-2000 {
		b.WriteString("## 小节\n\n正文 **粗体** 和 *斜体*，链接 [文档](https://example.com/a)，代码 `<script>`。\n\n" +
			"- 列表 ~~删除~~\n- [ ] 任务\n\n| a | b |\n| - | - |\n| `x` | **y** |\n\n```js\nconst a = b[0] * c_d;\n```\n\n")
	}
	if f := CheckMCPContent(true, "", b.String()); len(f) > 0 {
		t.Fatalf("ordinary document refused: %v", f[0])
	}
}

// A body too complex to check is refused even if the old body was too.
func TestMCPMarkdownTooComplex(t *testing.T) {
	complex := strings.Repeat("a*b_", 40000)
	f := CheckMCPContent(true, complex, complex+"<iframe src=\"data:text/html,x\"></iframe>")
	if len(f) != 1 || !strings.Contains(f[0].What, "无法检查") {
		t.Fatalf("findings: %v", f)
	}
	if f := CheckMCPContent(true, "", strings.Repeat("a*b_\n\n", 40000)); len(f) > 0 {
		t.Fatalf("delimiters spread over paragraphs refused: %v", f)
	}
}
