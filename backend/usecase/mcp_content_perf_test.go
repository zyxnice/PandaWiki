package usecase

import (
	"fmt"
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
	// an outline: lists six levels deep, a list in a quote
	b.Reset()
	for b.Len() < MCPMaxDocBytes-3000 {
		b.WriteString("## 小节\n\n说明文字，包含 **粗体** 和 `code`。\n\n")
		for l := range 6 {
			b.WriteString(strings.Repeat("  ", l) + "- 这一层的条目：说明文字，长度和正常文档差不多。\n")
		}
		b.WriteString("\n> 提示：\n> - 引用里的列表\n>   - 第二层\n\n")
	}
	if f := CheckMCPContent(true, "", b.String()); len(f) > 0 {
		t.Fatalf("outline refused: %v", f[0])
	}
	// configuration examples: list markers in fenced code open no lists
	b.Reset()
	for b.Len() < MCPMaxDocBytes/2 {
		b.WriteString("配置示例：\n\n```yaml\nservices:\n  app:\n    ports:\n" + strings.Repeat("      - \"8080:80\"\n", 20) + "```\n\n")
	}
	if f := CheckMCPContent(true, "", b.String()); len(f) > 0 {
		t.Fatalf("configuration examples refused: %v", f[0])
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
		body += "x" // as the check below gets it
		slow, big := mdTooComplex(body)
		return !slow && !big && strings.Count(body, "<") <= mdMaxTags
	}
	measure := func(name, body string) {
		var before, after runtime.MemStats
		runtime.ReadMemStats(&before)
		peak := mcpHeapPeak(func() { CheckMCPContent(true, body, body+"x") })
		runtime.ReadMemStats(&after)
		peakAll = max(peakAll, peak)
		t.Logf("%s (%d KB): heap peak %.1f MB, allocated %.1f MB", name, len(body)>>10, float64(peak)/(1<<20), float64(after.TotalAlloc-before.TotalAlloc)/(1<<20))
		if peak > 100<<20 {
			t.Errorf("%s: heap peak %d MB", name, peak>>20)
		}
	}
	for i, unit := range append(units, "x\n", "| a |\n") {
		n := sort.Search(MCPMaxDocBytes/len(unit), func(n int) bool { return !accepted(strings.Repeat(unit, n+1)) })
		body := strings.Repeat(unit, max(n, 1))
		if i >= len(units) {
			body = table + body
		}
		measure(fmt.Sprintf("%q × %d", unit, n), body)
	}
	// lists and quotes nested deep: line i is indented i % depth levels
	nested := func(depth int, unit string, lines int) string {
		var b strings.Builder
		for i := range lines {
			b.WriteString(strings.Repeat("  ", i%depth) + unit)
		}
		return b.String()
	}
	for _, depth := range []int{4, 10, 40, 80, 300} {
		for _, unit := range []string{"- a\n", "- a\n\n", "> - a\n", "1. a\n\n", "- [ ] a\n"} {
			n := sort.Search(MCPMaxDocBytes/len(unit), func(n int) bool {
				body := nested(depth, unit, n+1)
				return len(body) > MCPMaxDocBytes || !accepted(body)
			})
			measure(fmt.Sprintf("%q nested %d deep × %d", unit, depth, n), nested(depth, unit, max(n, 1)))
		}
	}
	// the same after a fence that is no code block (it ends with the HTML
	// block it is in)
	const notCode = "<div>\n```\n\n"
	n := sort.Search(MCPMaxDocBytes, func(n int) bool {
		body := notCode + nested(40, "- a\n\n", n+1)
		return len(body) > MCPMaxDocBytes || !accepted(body)
	})
	measure(fmt.Sprintf("nested after a fence in HTML × %d", n), notCode+nested(40, "- a\n\n", max(n, 1)))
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
