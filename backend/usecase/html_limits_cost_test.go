//go:build !race

package usecase

// Not with the race detector, which takes many times as long.

import (
	"context"
	"errors"
	"fmt"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/chaitin/panda-wiki/domain"
	"github.com/chaitin/panda-wiki/store/rag"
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
	// lists whose items are missing
	"code in ul":        inLists("<ul>", func(n int) string { return "<pre>" + strings.Repeat("\n", n) + "</pre>" }),
	"code in ol":        inLists("<ol start=99999>", func(n int) string { return "<pre>" + strings.Repeat("\n", n) + "</pre>" }),
	"paragraphs in ul":  inLists("<ul>", func(n int) string { return strings.Repeat("<p>a", n/4) }),
	"paragraphs in ol":  inLists("<ol start=99999>", func(n int) string { return strings.Repeat("<p>a", n/4) }),
	"lines in ul":       inLists("<ul>", func(n int) string { return strings.Repeat("a<br>", n/5) }),
	"lines in ol":       inLists("<ol start=99999>", func(n int) string { return strings.Repeat("a<br>", n/5) }),
	"rules in ul":       inLists("<ul>", func(n int) string { return strings.Repeat("<hr>", n/4) }),
	"empty lists in ul": inLists("<ul>", func(n int) string { return strings.Repeat("<ul></ul>", n/9) }),
	"videos in ul":      inLists("<ul>", func(n int) string { return strings.Repeat("<video src=x></video>", n/21) }),
	"items in ol":       inLists("<ol start=-9223372036854775808>", func(n int) string { return strings.Repeat("<li>a", n/5) }),
	"rules in quotes":   func(n int) string { return strings.Repeat("<blockquote>", 90) + strings.Repeat("<hr>", n/4) },
	"language in quotes": func(n int) string {
		return strings.Repeat("<blockquote>", 90) + "<pre class=language-" + strings.Repeat("a", n) + ">x</pre>"
	},
	"fences in quotes": func(n int) string {
		return strings.Repeat("<blockquote>", 90) + "<pre>" + strings.Repeat("`", n) + "</pre>"
	},
	"fences in a line": func(n int) string { return "<p><code>" + strings.Repeat("`", n) + "</code></p>" },
	"address in quotes": func(n int) string {
		return strings.Repeat("<blockquote>", 90) + "<a href='/" + strings.Repeat("长", n/3) + "'>x</a>"
	},
	"lines in bold heads": func(n int) string { return "<i>" + strings.Repeat("<h1><div>", 45) + strings.Repeat("a<br>", n/5) },
	"brackets in bold ul": func(n int) string { return "<b>" + strings.Repeat("<ul>[</ul>", n/10) + "</b>" },
	"brackets in bold quotes": func(n int) string {
		return "<b>" + strings.Repeat("<blockquote>[</blockquote>", n/26) + "</b>"
	},
	"brackets in menus":    func(n int) string { return strings.Repeat("<menu>[</menu>", n/14) },
	"brackets by comments": func(n int) string { return "<p>" + strings.Repeat("[<!--ul-->", n/10) + "</p>" },
	"texts by links in SVG": func(n int) string {
		return "<svg>" + strings.Repeat("a", n/2) + strings.Repeat("a<link><desc><p></p></desc></link>", n/72) + "</svg>"
	},
	"paragraphs in a cell": func(n int) string {
		return "<table><tr><td>" + strings.Repeat("<p>a", n/8) + "</td></tr>" + strings.Repeat("<tr><td>a", n/18) + "</table>"
	},
	"cells in SVG": func(n int) string {
		return "<table><tr><td><svg>" + strings.Repeat("<tr><td>", 40) + strings.Repeat("a", n) + "</table>"
	},
	"ends without a start": func(n int) string {
		return strings.Repeat("<kbd>", 90) + strings.Repeat("</p>[", n/5)
	},
	"ends in open elements": func(n int) string {
		return strings.Repeat("<kbd>", min(900, n/20)) + strings.Repeat("</p>[", n/5)
	},
	"texts by ends": func(n int) string { return "<p>" + strings.Repeat("a", n/2) + strings.Repeat("a</i>", n/10) },
	"texts by rows": func(n int) string { return "<table>" + strings.Repeat("a", n/2) + strings.Repeat("a<tr>", n/10) },
	"texts by cells": func(n int) string {
		return "<table></table>" + strings.Repeat("a", n/2) + strings.Repeat("a<td>", n/10)
	},
	"texts by forms":       func(n int) string { return "<form>" + strings.Repeat("a", n/2) + strings.Repeat("a<form>", n/14) },
	"texts in a select":    func(n int) string { return "<select>" + strings.Repeat("a", n/2) + strings.Repeat("a<p>", n/8) },
	"spaces in a frameset": func(n int) string { return strings.Repeat(" ", n/2) + strings.Repeat(" <p>", n/8) },
	"formats closed early": func(n int) string { return strings.Repeat("<div>", 80) + strings.Repeat("<b><p></b></p>", n/14) },
	"captions in cells": func(n int) string {
		return inside("<table><tr><td><table><caption>", "</caption><tr><td>y</td></tr></table></td></tr></table>", "<p>"+strings.Repeat("a", n)+"</p>", 10)
	},
	"attributes compared": func(n int) string { return strings.Repeat("<b"+attributes(900)+">", n/6000) },
	"attributes copied":   func(n int) string { return "<b" + attributes(900) + ">" + strings.Repeat("<p>a", n/4) },
	"attributes of roots": func(n int) string { return "<body" + attributes(900) + ">" + strings.Repeat("<body a></body>", n/15) },
	"struck out": func(n int) string {
		return strings.Repeat("<div style='text-decoration: line-through'>", 90) + strings.Repeat("<p>a", n/4)
	},
	"tasks in tasks": func(n int) string {
		return strings.Repeat("<ul data-type=taskList><li data-type=taskItem>", 45) + strings.Repeat("<br>", n/4)
	},
	"alerts, code": func(n int) string {
		return strings.Repeat("<div data-node=alert>", 90) + "<pre>" + strings.Repeat("\n", n) + "</pre>"
	},
}

func attributes(n int) string {
	var b strings.Builder
	for i := range n {
		fmt.Fprintf(&b, " a%x", i)
	}
	return b.String()
}

func inLists(list string, body func(n int) string) func(n int) string {
	return func(n int) string { return strings.Repeat(list, 90) + body(n) }
}

// TestHTMLConversionLimits converts the longest document of each kind that is
// within the limits, for the index and for readers: it takes less than 2
// seconds and 200 MB. The checks of a longer one do as well.
func TestHTMLConversionLimits(t *testing.T) {
	index, reader := rag.NewHTML2MDConverter(), newMCPReaderMarkdown()
	for use, x := range map[string]struct {
		check   func(body string) error
		convert func(body string) error
	}{
		"index": {
			func(body string) error {
				doc, err := rag.ParseHTML(body)
				if err == nil {
					err = rag.CheckHTML(doc, true)
				}
				return err
			},
			func(body string) error { _, err := rag.HTMLToMarkdown(context.Background(), index, body); return err },
		},
		"reader": {
			func(body string) error {
				doc, err := rag.ParseHTML(body)
				if err == nil {
					(&readerHTML{}).rewrite(doc)
					err = rag.CheckHTML(doc, false)
				}
				return err
			},
			func(body string) error {
				_, _, err := reader.convert(context.Background(), body, domain.ContentTypeHTML, "")
				return err
			},
		},
	} {
		for name, make := range limitCases {
			t.Run(use+", "+name, func(t *testing.T) {
				document := func(n int) string { return "<p></p>" + make(n) + "<p></p>" }
				fits := func(n int) bool { return x.check(document(n)) == nil }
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
					t.Fatal("no limit")
				}
				body := document(n)
				took, peak := measure(func() {
					if err := x.convert(body); err != nil && n > 64 {
						t.Error(err)
					}
				})
				// also those refused only after parsing
				var refused time.Duration
				for more := 2 * n; more <= 8<<20; more *= 2 {
					body := document(more)
					took, _ := measure(func() {
						if err := x.convert(body); more > 4<<20 && !errors.Is(err, rag.ErrTooComplex) {
							t.Errorf("%d KB: %v", more>>10, err)
						}
					})
					refused = max(refused, took)
				}
				t.Logf("%5d KB: %4d ms, %3d MB; longer ones refused in %d ms", n>>10, took.Milliseconds(), peak>>20, refused.Milliseconds())
				if took > 2*time.Second || peak > 200<<20 || refused > 2*time.Second {
					t.Error("more than 2 seconds or 200 MB")
				}
			})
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
