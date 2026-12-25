package usecase

import (
	"net/url"
	"regexp"
	"strings"

	"github.com/JohannesKaufmann/dom"
	"github.com/JohannesKaufmann/html-to-markdown/v2/converter"
	"golang.org/x/net/html"

	"github.com/chaitin/panda-wiki/domain"
	"github.com/chaitin/panda-wiki/store/rag"
	"github.com/chaitin/panda-wiki/utils"
)

// Published bodies as Markdown for readers' AI tools. What the converter of the
// retrieval index drops without a word (formulas, attachments on their own
// line, videos, embedded pages) or flattens (task lists, alerts) is kept here;
// that converter stays as it is, a change would change what is indexed.

// mdElement is an element whose attribute "md" is written as it is.
const mdElement = "pw-md"

type mcpReaderMarkdown struct{ conv *converter.Converter }

func newMCPReaderMarkdown() mcpReaderMarkdown {
	conv := rag.NewHTML2MDConverter()
	conv.Register.RendererFor(mdElement, converter.TagTypeInline, func(_ converter.Context, w converter.Writer, n *html.Node) converter.RenderStatus {
		_, _ = w.WriteString(dom.GetAttributeOr(n, "md", ""))
		return converter.RenderSuccess
	}, converter.PriorityEarly)
	return mcpReaderMarkdown{conv}
}

// staticFileLink finds the links to uploaded files in a Markdown body.
var staticFileLink = regexp.MustCompile(`(^|[\s("'<=])(/static-file/)`)

// convert returns body as Markdown whose links work outside the site at
// baseURL.
func (m mcpReaderMarkdown) convert(body, contentType, baseURL string) (string, error) {
	baseURL = strings.TrimSuffix(baseURL, "/")
	if contentType == domain.ContentTypeMD || !utils.IsLikelyHTML(body) { // as the site shows it
		return staticFileLink.ReplaceAllString(body, "${1}"+strings.ReplaceAll(baseURL, "$", "$$")+"${2}"), nil
	}
	doc, err := html.Parse(strings.NewReader(body))
	if err != nil {
		return "", err
	}
	rewriteEditorHTML(doc, baseURL)
	out, err := m.conv.ConvertNode(doc)
	return string(out), err
}

// rewriteEditorHTML makes the elements of our editor below n ones the
// converter knows (usecase/testdata/mcp_reader_editor.json has one of each).
func rewriteEditorHTML(n *html.Node, baseURL string) {
	attr := func(name string) string { return dom.GetAttributeOr(n, name, "") }
	for i, a := range n.Attr {
		if (a.Key == "src" || a.Key == "href" || a.Key == "data-url") && strings.HasPrefix(a.Val, "/") && !strings.HasPrefix(a.Val, "//") {
			n.Attr[i].Val = baseURL + a.Val
		}
	}
	switch {
	case attr("data-type") == "inline-math":
		setMarkdown(n, "$"+oneLine(attr("data-latex"))+"$")
	case attr("data-type") == "block-math":
		setMarkdown(n, "$$\n"+strings.TrimSpace(attr("data-latex"))+"\n$$")
	case attr("data-tag") == "attachment":
		setMarkdown(n, mdLink("附件："+attr("data-title"), attr("data-url")))
	case attr("data-type") == "emoji":
		setMarkdown(n, ":"+attr("data-name")+":")
	case n.Data == "video":
		setMarkdown(n, mdLink("视频", attr("src")))
	case n.Data == "audio":
		setMarkdown(n, mdLink(strings.TrimSuffix("音频："+attr("title"), "："), attr("src")))
	case n.Data == "iframe":
		setMarkdown(n, mdLink("内嵌网页", attr("src")))
	case attr("data-node") == "alert":
		n.Data, n.DataAtom = "blockquote", 0
	case attr("data-type") == "taskList":
		n.Attr = nil // an ordinary list, whose items start with a box
	case attr("data-type") == "taskItem":
		box := "[ ] "
		if attr("data-checked") == "true" {
			box = "[x] "
		}
		if label := dom.FindFirstNode(n, func(c *html.Node) bool { return c.Data == "label" }); label != nil {
			label.Parent.RemoveChild(label)
		}
		first := dom.FindFirstNode(n, func(c *html.Node) bool { return c.Data == "p" })
		if first == nil {
			first = n
		}
		b := &html.Node{Type: html.ElementNode, Data: "span"}
		first.InsertBefore(b, first.FirstChild)
		setMarkdown(b, box)
	}
	for c := n.FirstChild; c != nil; {
		next := c.NextSibling // c may move into a paragraph
		rewriteEditorHTML(c, baseURL)
		c = next
	}
}

// setMarkdown makes n one that is written as md; a block stays one.
func setMarkdown(n *html.Node, md string) {
	for p := n.Parent; p != nil; p = p.Parent {
		if p.Data == "td" || p.Data == "th" {
			md = strings.ReplaceAll(oneLine(md), "|", `\|`)
			break
		}
	}
	block := n.Data != "span" && n.Parent != nil && n.Parent.Data != "p"
	n.Data, n.DataAtom, n.Attr = mdElement, 0, []html.Attribute{{Key: "md", Val: md}}
	// not written, but without it the spaces around an empty element are one
	n.FirstChild, n.LastChild = nil, nil
	n.AppendChild(&html.Node{Type: html.TextNode, Data: "x"})
	if block {
		p := &html.Node{Type: html.ElementNode, Data: "p"}
		n.Parent.InsertBefore(p, n)
		n.Parent.RemoveChild(n)
		p.AppendChild(n)
	}
}

func oneLine(s string) string { return strings.Join(strings.Fields(s), " ") }

var (
	mdLabel = strings.NewReplacer(`\`, `\\`, "[", `\[`, "]", `\]`)
	mdURL   = strings.NewReplacer(" ", "%20", "(", "%28", ")", "%29", "<", "%3C", ">", "%3E", "\n", "")
)

func mdLink(label, link string) string {
	if u, err := url.Parse(link); err != nil || (u.Scheme != "http" && u.Scheme != "https" && u.Scheme != "") {
		return mdLabel.Replace(oneLine(label))
	}
	return "[" + mdLabel.Replace(oneLine(label)) + "](" + mdURL.Replace(link) + ")"
}
