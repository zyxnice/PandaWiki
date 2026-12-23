package usecase

import (
	"runtime"
	"runtime/metrics"
	"sort"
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
		b.WriteString("## 小节\n\n" + strings.Repeat("正文的一句话，**粗体** 和 *斜体*，链接 [文档](https://example.com/a)，代码 `List<String>`。", 3) + "\n\n" +
			"- 列表第一项，说明 ~~删除~~ 的内容\n- [ ] 任务：补充这一节的示例和说明\n\n" +
			"| 名称 | 说明 |\n| --- | --- |\n| `x` | **y** 的取值范围 |\n| `z` | 默认值和单位 |\n\n" +
			"```js\nconst a = b[0] * c_d;\nfunction f(x) {\n  return x + 1;\n}\n```\n\n")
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
	if f := CheckMCPContent(true, "", strings.Repeat("a*b_\n\n", 30000)); len(f) > 0 {
		t.Fatalf("delimiters spread over paragraphs refused: %v", f)
	}
}

// The heap stays small while a body up to the size limit built to make the
// check allocate (many tags, findings, delimiters or nodes) is checked
// against an old body of the same kind.
func TestMCPMarkdownCheckMemory(t *testing.T) {
	if raceSlowdown > 1 {
		t.Skip("the race detector changes allocation")
	}
	units := []string{
		"<b>", "<b onclick=x>", "<x>", "`<b>` ", "`<script>` ", "<iframe src=javascript:x>", "[a](javascript:x) ",
		"[a]: javascript:x\n", "*a* ", "**a** ", "[a](b) ", "- a\n", "> a\n", "| a |\n", "a\n\n", "`a` ", "<!-- -->",
		"```mermaid\nclick A call x\n```\n", "```mermaid\n", "<div data-code=\"click A call x\">", "$a<b$ ", "\\<b> ",
		"# a\n", "1. a\n", "- [ ] a\n", "- - - - a\n", "> > > a\n", "    a\n\n", "<div>\n\n", "---\n", "a\n", "x\n",
		"文\n\n", ":::alert\n:::\n", "$$\na\n$$\n", "[a]: b\n", "![a](b) ", "<https://a.example> ", "www.a.example ",
		"*a* *a* *a*\n\n", "[a](b) [a](b)\n\n", "`a` `a` `a`\n\n", "<b>a</b> <i>b</i>\n\n", "a <b> c\n",
		"- a\n  - b\n\n", "1. a\n\n", "> a\n\n", "# a\n\n",
	}
	// a table: every row has as many cells as the header
	table := strings.Repeat("|a", 300) + "|\n" + strings.Repeat("|-", 300) + "|\n"
	var peakAll uint64
	// each unit repeated as often as the check takes it, up to the size
	// limit: the most it parses
	accepted := func(body string) bool {
		slow, big := mdTooComplex(body)
		return !slow && !big && strings.Count(body, "<") <= mdMaxTags
	}
	for i, unit := range append(units, "x\n", "| a |\n") {
		n := sort.Search(MCPMaxDocBytes/len(unit), func(n int) bool { return !accepted(strings.Repeat(unit, n+1)) })
		body := strings.Repeat(unit, max(n, 1))
		if i >= len(units) {
			body = table + body
		}
		var before, after runtime.MemStats
		runtime.ReadMemStats(&before)
		peak := mcpHeapPeak(func() { CheckMCPContent(true, body, body+"x") })
		runtime.ReadMemStats(&after)
		peakAll = max(peakAll, peak)
		t.Logf("%q × %d: heap peak %.1f MB, allocated %.1f MB", unit, n, float64(peak)/(1<<20), float64(after.TotalAlloc-before.TotalAlloc)/(1<<20))
		if peak > 100<<20 {
			t.Errorf("%q: heap peak %d MB", unit, peak>>20)
		}
	}
	// HTML bodies are tokenized once
	for _, unit := range []string{"<b>", "<x>", "<b onclick=x>", "<div data-code=\"click A call x\">", "<a href=javascript:x>"} {
		body := strings.Repeat(unit, MCPMaxDocBytes/len(unit))
		peak := mcpHeapPeak(func() { CheckMCPContent(false, body, body+"x") })
		peakAll = max(peakAll, peak)
		t.Logf("HTML %q: heap peak %.1f MB", unit, float64(peak)/(1<<20))
		if peak > 100<<20 {
			t.Errorf("HTML %q: heap peak %d MB", unit, peak>>20)
		}
	}
	t.Logf("heap peak %.1f MB", float64(peakAll)/(1<<20))
}

// mcpHeapPeak runs f and returns the largest heap in use while it ran.
func mcpHeapPeak(f func()) uint64 {
	runtime.GC()
	sample := []metrics.Sample{{Name: "/memory/classes/heap/objects:bytes"}}
	read := func() uint64 {
		metrics.Read(sample)
		return sample[0].Value.Uint64()
	}
	peak := read()
	done := make(chan struct{})
	stopped := make(chan struct{})
	go func() {
		defer close(stopped)
		for {
			select {
			case <-done:
				return
			default:
			}
			peak = max(peak, read())
			time.Sleep(100 * time.Microsecond)
		}
	}()
	f()
	close(done)
	<-stopped
	return max(peak, read())
}
