package rag

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	raglite "github.com/chaitin/raglite-go-sdk"

	"github.com/chaitin/panda-wiki/log"
)

func inside(start, end, body string, times int) string {
	return strings.Repeat(start, times) + body + strings.Repeat(end, times)
}

// limitCases make documents of about n bytes that cost much for their length.
var limitCases = map[string]func(n int) string{
	"plain text":           func(n int) string { return "<p>" + strings.Repeat("长", n/3) + "</p>" },
	"special characters":   func(n int) string { return "<p>" + strings.Repeat("|", n) + "</p>" },
	"entities":             func(n int) string { return "<p>" + strings.Repeat("&amp;", n/5) + "</p>" },
	"brackets":             func(n int) string { return "<p>" + strings.Repeat("[", n) + "</p>" },
	"brackets in headings": func(n int) string { return "<h1>" + strings.Repeat("<span>[</span><p></p>", n/21) + "</h1>" },
	"line breaks":          func(n int) string { return "<p>" + strings.Repeat("a<br>", n/5) + "</p>" },
	"comments in a text": func(n int) string {
		return "<p>" + strings.Repeat("a", n/2) + strings.Repeat("a<!---->", n/16) + "</p>"
	},
	"attributes":       func(n int) string { return "<p " + strings.Repeat("a ", n/2) + ">x</p>" },
	"empty paragraphs": func(n int) string { return strings.Repeat("<p>", n/3) },
	"nested lists":     func(n int) string { return inside("<ul><li>a", "</li></ul>", "", n/20) },
	"nested quotes":    func(n int) string { return inside("<blockquote><p>a</p>", "</blockquote>", "", n/33) },
	"nested alerts":    func(n int) string { return inside(`<div data-node="alert"><p>a</p>`, "</div>", "", n/37) },
	"nested elements":  func(n int) string { return inside("<div>", "</div>", "a", n/11) },
	"nested marks":     func(n int) string { return "<p>" + inside("<strong><em>", "</em></strong>", "a", n/27) + "</p>" },
	"text in deep quotes": func(n int) string {
		return inside("<blockquote>", "</blockquote>", "<p>"+strings.Repeat("a", n)+"</p>", 90)
	},
	"lines in deep lists": func(n int) string { return inside("<ul><li>", "</li></ul>", strings.Repeat("a<br>", n/5), 45) },
	"code in deep lists": func(n int) string {
		return inside("<ul><li>", "</li></ul>", "<pre>"+strings.Repeat("\n", n)+"</pre>", 45)
	},
	"formats left open": func(n int) string { return strings.Repeat("<b class=x>", n/22) + strings.Repeat("<p>a", n/8) },
	"different formats left open": func(n int) string {
		var b strings.Builder
		for i := 0; b.Len() < n/2; i++ {
			fmt.Fprintf(&b, "<font size=%d>", i)
		}
		return b.String() + strings.Repeat("<p>a", n/8)
	},
	"SVG left open": func(n int) string { return "<svg>" + strings.Repeat("<td>", n/4) },
	"hidden in SVG": func(n int) string { return "<svg><style>" + strings.Repeat("<g>", n/3) + "</style></svg>" },
	"empty cells":   func(n int) string { return "<table><tr>" + strings.Repeat("<td>", n/4) + "</tr></table>" },
	"empty rows":    func(n int) string { return "<table>" + strings.Repeat("<tr>", n/4) + "</table>" },
	"wide row, many rows": func(n int) string {
		return "<table><tr>" + strings.Repeat("<td>", min(900, n/8)) + "</tr>" + strings.Repeat("<tr>", n/8) + "</table>"
	},
	"long cell, many rows": func(n int) string {
		return "<table><tr><td>" + strings.Repeat("a", n/2) + "</td></tr>" + strings.Repeat("<tr><td>a</td></tr>", n/38) + "</table>"
	},
	"long merged cell": func(n int) string {
		return "<table><tr><td colspan=100 rowspan=100>" + strings.Repeat("a", n) + "</td></tr></table>"
	},
	"many merged tables": func(n int) string {
		return strings.Repeat("<table><tr><td colspan=900 rowspan=100>a</td></tr></table>", n/57)
	},
	"many merged cells": func(n int) string {
		return "<table>" + strings.Repeat("<tr><td colspan=2 rowspan=90>a</td><td>b</td></tr>", n/51) + "</table>"
	},
	"nested tables": func(n int) string { return inside("<table><tr><td>", "</td></tr></table>", "a", n/34) },
}

// TestHTMLConversionLimits converts the longest document of each kind that is
// within the limits: it takes less than 2 seconds and 200 MB. The checks of a
// longer one do as well.
func TestHTMLConversionLimits(t *testing.T) {
	conv := NewHTML2MDConverter()
	for name, make := range limitCases {
		fits := func(n int) bool { _, err := ParseHTML(make(n)); return !errors.Is(err, ErrTooComplex) }
		n := 64
		for n < 8<<20 && fits(2*n) {
			n *= 2
		}
		for step := n / 2; step >= n/16 && step > 0; step /= 2 {
			if fits(n + step) {
				n += step
			}
		}
		if n >= 8<<20 {
			t.Errorf("%s: no limit", name)
			continue
		}
		body := make(n)
		took, peak := measure(func() {
			if _, err := HTMLToMarkdown(conv, body); err != nil && n > 64 {
				t.Errorf("%s: %v", name, err)
			}
		})
		refused, _ := measure(func() { _, _ = HTMLToMarkdown(conv, make(8<<20)) })
		t.Logf("%-28s %5d KB: %4d ms, %3d MB; 8 MB refused in %d ms", name, n>>10, took.Milliseconds(), peak>>20, refused.Milliseconds())
		if took > 2*time.Second || peak > 200<<20 || refused > 2*time.Second {
			t.Errorf("%s: %d KB took %v and %d MB, refusing 8 MB %v", name, n>>10, took, peak>>20, refused)
		}
	}
}

// measure returns how long f took and the most memory in use meanwhile.
func measure(f func()) (time.Duration, uint64) {
	runtime.GC()
	stop, peak := make(chan bool), make(chan uint64)
	go func() {
		var m runtime.MemStats
		most := uint64(0)
		for {
			runtime.ReadMemStats(&m)
			most = max(most, m.HeapInuse)
			select {
			case <-stop:
				peak <- most
				return
			case <-time.After(2 * time.Millisecond):
			}
		}
	}()
	start := time.Now()
	f()
	took := time.Since(start)
	stop <- true
	return took, <-peak
}

// Refused before the conversion, whatever their length.
func TestHTMLTooComplex(t *testing.T) {
	cell := func(attrs string) string {
		return "<table><tbody><tr><td " + attrs + "><p>x</p></td></tr></tbody></table>"
	}
	for name, body := range map[string]string{
		"a merged cell":      cell(`colspan="3000" rowspan="3000"`),
		"columns":            cell(`colspan="5000000"`),
		"rows":               cell(`rowspan="99999999999999999999"`),
		"a wide head":        "<table><tr><th colspan=16384>a</th></tr>" + strings.Repeat("<tr><td>a</td></tr>", 300) + "</table>",
		"depth":              inside("<ul><li>a", "</li></ul>", "", 60),
		"a table in a table": inside("<table><tr><td>", "</td></tr></table>", cell("colspan=2000"), 3),
	} {
		if _, err := HTMLToMarkdown(NewHTML2MDConverter(), body); !errors.Is(err, ErrTooComplex) {
			t.Errorf("%s: %v", name, err)
		}
	}
}

// What is within the limits is indexed as before.
func TestIndexMarkdownUnchanged(t *testing.T) {
	raw, err := os.ReadFile("../../usecase/testdata/mcp_reader_editor.json")
	if err != nil {
		t.Fatal(err)
	}
	var docs map[string]string
	if err := json.Unmarshal(raw, &docs); err != nil {
		t.Fatal(err)
	}
	all := ""
	for _, body := range docs {
		all += body
	}
	docs["long"] = strings.Repeat(all, 60)
	docs["a big table"] = "<table><tbody>" + strings.Repeat("<tr>"+strings.Repeat(`<td colspan="1" rowspan="1" style=""><p>内容 [1]</p></td>`, 10)+"</tr>", 2000) + "</tbody></table>"
	docs["a table with merged cells"] = "<table><tbody>" + strings.Repeat(`<tr><td rowspan="3">部门</td><td colspan="2">x</td></tr><tr><td>1</td><td>2</td></tr><tr><td>3</td><td>4</td></tr>`, 1000) + "</tbody></table>"
	docs["pasted text"] = "<p>" + strings.Repeat("一行普通的文字，没有分段。<br>", 5000) + "</p>"
	docs["lists"] = strings.Repeat(inside("<ul><li><p>项</p>", "</li></ul>", "", 12), 300)
	docs["not closed"] = strings.Repeat("<li>a<p>b<b>c</b>", 5000)
	docs["code"] = "<pre><code>" + strings.Repeat("x = [\n  1,\n", 20000) + "</code></pre>"
	docs["icons"] = strings.Repeat(`<p><svg viewBox="0 0 1 1"><title>图标</title><g><path d="M0 0"/><path d="M1 1"/></g></svg>文字</p>`, 3000)
	conv := NewHTML2MDConverter()
	for name, body := range docs {
		want, err := conv.ConvertString(body)
		if err != nil {
			t.Fatal(err)
		}
		if got, err := HTMLToMarkdown(conv, body); err != nil || got != want {
			t.Errorf("%s: changed (%d bytes, before %d): %v", name, len(got), len(want), err)
		}
	}
}

// A document over the limits is indexed as text, and the task succeeds.
func TestIndexTextOfComplex(t *testing.T) {
	body := `<h1>报销 &amp; 标准</h1><script>x()</script><p>差旅<strong>费</strong>每天<br>200 元</p>` +
		`<table><tbody><tr><td colspan="3000" rowspan="3000">住宿</td><td>交通</td></tr></tbody></table><div data-tag="attachment" data-title="模板.docx"></div>`
	const want = "报销 & 标准\n差旅 费 每天\n200 元\n住宿 交通\n模板.docx"
	var sent string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if f, _, err := r.FormFile("file"); err == nil {
			b, _ := io.ReadAll(f)
			sent = string(b)
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"success":true,"data":{"document_id":"d1"}}`))
	}))
	defer server.Close()
	client, err := raglite.NewClient(server.URL)
	if err != nil {
		t.Fatal(err)
	}
	s := &CTRAG{client: client, mdConv: NewHTML2MDConverter(), logger: &log.Logger{}}
	if _, err := s.UpsertRecords(context.Background(), &UpsertRecordsRequest{ID: "r1", DatasetID: "ds", Content: body}); err != nil {
		t.Fatal(err)
	}
	lines := strings.FieldsFunc(sent, func(r rune) bool { return r == '\n' })
	for i := range lines {
		lines[i] = strings.TrimSpace(lines[i])
	}
	lines = slices.DeleteFunc(lines, func(l string) bool { return l == "" })
	if got := strings.Join(lines, "\n"); got != want {
		t.Errorf("indexed %q, want %q", got, want)
	}
}
