package rag

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"strings"
	"testing"

	raglite "github.com/chaitin/raglite-go-sdk"

	"github.com/chaitin/panda-wiki/log"
)

func inside(start, end, body string, times int) string {
	return strings.Repeat(start, times) + body + strings.Repeat(end, times)
}

// Refused before the conversion, whatever their length; the others are a little
// longer than what is converted (see usecase/html_limits_cost_test.go).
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
		"numbers":            strings.Repeat("<ol start=-9223372036854775808>", 90) + strings.Repeat("<li>a", 1000),
		"comments":           "<p>" + strings.Repeat("[<!--ul-->", 9000) + "</p>",
		"links in SVG":       "<svg>" + strings.Repeat("a", 300_000) + strings.Repeat("a<link><desc><p></p></desc></link>", 9000) + "</svg>",
		"headings in italic": "<i>" + strings.Repeat("<h1><div>", 45) + strings.Repeat("a<br>", 24_000),
		"lines in a cell":    "<table><tr><td>" + strings.Repeat("<p>a", 1000) + "</td></tr>" + strings.Repeat("<tr><td>a", 900) + "</table>",
		"a long language":    strings.Repeat("<blockquote>", 90) + "<pre class=language-" + strings.Repeat("a", 900_000) + ">x</pre>",
		"cells in SVG":       "<table><tr><td><svg><tr><td colspan=900 rowspan=900>x",
		"cells in a caption": "<table><caption><svg><tr><td colspan=900 rowspan=900>x",
		"cells in templates": "<table><tr><td><template><tr><td colspan=900 rowspan=900>x",
	} {
		if _, err := HTMLToMarkdown(NewHTML2MDConverter(), body); !errors.Is(err, ErrTooComplex) {
			t.Errorf("%s: %v", name, err)
		}
	}
}

// What the parser would take long for is refused before it is parsed.
func TestHTMLNotParsed(t *testing.T) {
	for name, body := range map[string]string{
		"ends in open elements": strings.Repeat("<kbd>", 900) + strings.Repeat("</p>[", 50_000),
		"texts by ends":         "<p>" + strings.Repeat("a", 500_000) + strings.Repeat("a</i>", 50_000),
	} {
		if canParse(body) {
			t.Error(name)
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
	docs["a table of plain cells"] = "<table>" + strings.Repeat("<tr>"+strings.Repeat("<td>内容和说明</td>", 10)+"</tr>", 5000) + "</table>"
	docs["a table with merged cells"] = "<table><tbody>" + strings.Repeat(`<tr><td rowspan="3">部门</td><td colspan="2">x</td></tr><tr><td>1</td><td>2</td></tr><tr><td>3</td><td>4</td></tr>`, 1000) + "</tbody></table>"
	docs["pasted text"] = "<p>" + strings.Repeat("一行普通的文字，没有分段。<br>", 5000) + "</p>"
	docs["lists"] = strings.Repeat(inside("<ul><li><p>项</p>", "</li></ul>", "", 12), 300)
	docs["not closed"] = strings.Repeat("<li>a<p>b<b>c</b>", 5000)
	docs["code"] = "<pre><code>" + strings.Repeat("x = [\n  1,\n", 20000) + "</code></pre>"
	docs["a page in bold"] = "<b>" + strings.Repeat("<p>见附录 [1]</p><ul><li>项</li></ul>", 2000) + "</b>"
	docs["tables for layout"] = "<table><tr><td>" + docs["a big table"] + "</td><td>x</td></tr></table>"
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
