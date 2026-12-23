package usecase

import (
	"compress/gzip"
	"encoding/json"
	"os"
	"strings"
	"testing"
)

// mcpRenderRow is one sample of testdata/mcp_markdown_render.json.gz, written
// by web/admin/tests/mcp-markdown/gen.mjs from the editor itself.
type mcpRenderRow struct {
	MD string `json:"md"`
	// Marked: marked (the version the editor locks) with the editor's
	// options (gfm, no breaks, not pedantic)
	Marked string `json:"marked"`
	// Editor: the raw HTML, link and image addresses that marked with the
	// editor's own tokenizers hands to the editor
	Editor string `json:"editor"`
	// DOM: the editor document (getHTML) after loading the Markdown
	DOM string `json:"dom"`
	// Example: a code example that must stay writable
	Example bool `json:"example"`
	// Contribution: written for the check of contributions
	Contribution bool `json:"contribution"`
}

// readRenderRows reads the samples. MCP_MARKDOWN_RENDER names another file
// of the same format, e.g. a large random set from gen.mjs (see
// web/admin/tests/mcp-markdown/README.md).
func readRenderRows(t *testing.T) []mcpRenderRow {
	t.Helper()
	name := "testdata/mcp_markdown_render.json.gz"
	if env := os.Getenv("MCP_MARKDOWN_RENDER"); env != "" {
		name = env
	}
	file, err := os.Open(name)
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	gz, err := gzip.NewReader(file)
	if err != nil {
		t.Fatal(err)
	}
	var f struct {
		Rows []mcpRenderRow `json:"rows"`
	}
	if err := json.NewDecoder(gz).Decode(&f); err != nil {
		t.Fatal(err)
	}
	if len(f.Rows) < 1000 {
		t.Fatalf("only %d samples", len(f.Rows))
	}
	return f.Rows
}

// Every sample the editor would render with something harmful (other
// pages in frames, script addresses, flowchart callbacks: harmfulTag; the
// editor drops scripts and event handlers) must be refused by the Markdown
// check, whatever the two parsers think is code.
func TestMCPMarkdownMatchesEditor(t *testing.T) {
	rows := readRenderRows(t)
	escaped, examples, refused := 0, 0, 0
	for _, r := range rows {
		if r.Contribution {
			continue // nothing harmful in it, only addresses a contribution may not add
		}
		got := CheckMCPContent(true, "", r.MD)
		if len(got) > 0 {
			refused++
		}
		if r.Example {
			examples++
			if len(got) > 0 {
				t.Errorf("code example refused: %q: %v", r.MD, got)
			}
		}
		for name, rendered := range map[string]string{"marked": r.Marked, "editor": r.Editor, "dom": r.DOM} {
			bad := scanHTML(rendered, true)
			if len(bad) > 0 && len(got) == 0 {
				escaped++
				if escaped <= 30 {
					t.Errorf("%s renders %v but the check passes:\n%q\n%s", name, bad, r.MD, strings.TrimSpace(rendered))
				}
			}
		}
	}
	if escaped > 0 {
		t.Errorf("%d renderings with something not allowed passed the check", escaped)
	}
	if examples < 10 {
		t.Errorf("only %d code examples", examples)
	}
	t.Logf("%d samples, %d refused, %d code examples", len(rows), refused, examples)
}
